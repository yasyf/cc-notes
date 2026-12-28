package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/fold"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

// AnswerMatchRow retains ranking inputs and the exact source tip without answer bodies.
type AnswerMatchRow struct {
	ID         model.EntityID
	Tip        model.SHA
	UpdatedAt  int64
	Labels     []string
	TokenCount int
	Version    int
	Binding    string
	Deleted    bool
	Superseded bool
	StaleAt    int64
	SkippedOps int `json:"skipped_ops"`
}

// AnswerMatchPosting records one selected answer's frequency for a matched term.
type AnswerMatchPosting struct {
	Row       int
	Frequency int
}

// AnswerMatchCorpus holds compact cohort rows and requested-term postings for BM25 ranking.
type AnswerMatchCorpus struct {
	Answers     []AnswerMatchRow
	Postings    map[string][]AnswerMatchPosting
	TotalTokens int
}

func answerMatchRow(row queryMetadata) AnswerMatchRow {
	return AnswerMatchRow{
		ID: row.ID, Tip: row.Tip, UpdatedAt: row.UpdatedAt, Labels: row.Labels,
		TokenCount: row.AnswerTokenCount, Version: row.Version, Binding: row.Binding, Deleted: row.Deleted,
		Superseded: len(row.SupersededBy) != 0, StaleAt: row.StaleAt, SkippedOps: row.SkippedOps,
	}
}

func encodeAnswerTermPosting(id model.EntityID, count int) []byte {
	value := strconv.AppendInt(make([]byte, 0, len(id)+12), int64(count), 10)
	value = append(value, 0)
	return append(value, id...)
}

func decodeAnswerTermPosting(value []byte) ([]byte, int, error) {
	sep := bytes.IndexByte(value, 0)
	if sep <= 0 || sep+1 >= len(value) {
		return nil, 0, fmt.Errorf("invalid answer term posting")
	}
	count, err := strconv.Atoi(string(value[:sep]))
	if err != nil || count <= 0 {
		return nil, 0, fmt.Errorf("invalid answer term count")
	}
	return value[sep+1:], count, nil
}

func (q queryMetadataSource) matchValues(tx *bolt.Tx, index, prefix []byte, visit func([]byte) error) error {
	if q.retained != nil {
		return q.retained.prefix(queryPostingKey(index, prefix), visit)
	}
	binding := queryMetadataBinding(tx, q.binding)
	if binding == nil {
		return nil
	}
	cursor := binding.Bucket(index).Cursor()
	for key, value := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, value = cursor.Next() {
		if err := visit(value); err != nil {
			return err
		}
	}
	return nil
}

func (q queryMetadataSource) rowBytes(
	tx *bolt.Tx, bucket []byte, id model.EntityID,
) ([]byte, error) {
	if q.retained != nil {
		return q.retained.get(queryPostingKey(bucket, []byte(id)))
	}
	return queryMetadataBinding(tx, q.binding).Bucket(bucket).Get([]byte(id)), nil
}

func decodeAnswerMatchRow(
	tx *bolt.Tx, source queryMetadataSource, data []byte,
) (AnswerMatchRow, error) {
	var row AnswerMatchRow
	if err := json.Unmarshal(data, &row); err != nil {
		return AnswerMatchRow{}, err
	}
	tip, err := queryMetadataRowTip(tx, source, row.ID)
	if err != nil {
		return AnswerMatchRow{}, err
	}
	if row.Version != queryMetadataVersion(source.kind) ||
		row.Binding != source.binding || row.Tip == "" || row.Tip != tip {
		return AnswerMatchRow{}, fmt.Errorf(
			"answer ranking metadata differs from captured %s", row.ID,
		)
	}
	return row, nil
}

// IndexedAnswerMatches selects compact rows and intersects requested postings at one generation.
func (s *Store) IndexedAnswerMatches(ctx context.Context, labels, asked []string) (AnswerMatchCorpus, error) {
	corpus, hit, err := indexedMetadataQuery(ctx, s, model.KindAnswer, func(tx *bolt.Tx, source queryMetadataSource) (AnswerMatchCorpus, error) {
		corpus := AnswerMatchCorpus{Postings: make(map[string][]AnswerMatchPosting, len(asked))}
		selected := make(map[model.EntityID]int)
		add := func(data []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			row, err := decodeAnswerMatchRow(tx, source, data)
			if err != nil {
				return err
			}
			if row.Deleted || row.Superseded || row.StaleAt != 0 {
				return nil
			}
			for _, label := range labels {
				if !slices.Contains(row.Labels, label) {
					return nil
				}
			}
			selected[row.ID] = len(corpus.Answers)
			corpus.Answers = append(corpus.Answers, row)
			corpus.TotalTokens += row.TokenCount
			return nil
		}
		var err error
		if len(labels) == 0 {
			err = source.matchValues(tx, queryMetadataAnswerRankingBucket, nil, add)
		} else {
			prefix := append(queryMetadataLabelPrefix(model.KindAnswer, labels[0]), 0)
			err = source.matchValues(tx, queryMetadataLabelsBucket, prefix, func(id []byte) error {
				data, err := source.rowBytes(
					tx, queryMetadataAnswerRankingBucket, model.EntityID(id),
				)
				if err != nil {
					return err
				}
				return add(data)
			})
		}
		if err != nil {
			return corpus, err
		}
		seen := make(map[string]struct{}, len(asked))
		for _, term := range asked {
			if _, dup := seen[term]; dup {
				continue
			}
			seen[term] = struct{}{}
			prefix := append(queryMetadataLabelPrefix(model.KindAnswer, term), 0)
			var postings []AnswerMatchPosting
			if err := source.matchValues(tx, queryMetadataAnswerTermsBucket, prefix, func(value []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				id, count, err := decodeAnswerTermPosting(value)
				if err != nil {
					return err
				}
				position, ok := selected[model.EntityID(id)]
				if !ok {
					return nil
				}
				postings = append(postings, AnswerMatchPosting{Row: position, Frequency: count})
				return nil
			}); err != nil {
				return corpus, err
			}
			if len(postings) > 0 {
				corpus.Postings[term] = postings
			}
		}
		return corpus, ctx.Err()
	})
	if err != nil {
		return AnswerMatchCorpus{}, err
	}
	if !hit {
		return s.unindexedAnswerMatches(ctx, labels, asked)
	}
	return corpus, nil
}

func (s *Store) unindexedAnswerMatches(ctx context.Context, labels, asked []string) (AnswerMatchCorpus, error) {
	answers, err := s.ListAnswers(ctx, false, false)
	if err != nil {
		return AnswerMatchCorpus{}, err
	}
	binding := s.queryMetadataBindingName(model.KindAnswer)
	unique := make([]string, 0, len(asked))
	seen := make(map[string]struct{}, len(asked))
	for _, term := range asked {
		if _, dup := seen[term]; dup {
			continue
		}
		seen[term] = struct{}{}
		unique = append(unique, term)
	}
	corpus := AnswerMatchCorpus{Postings: make(map[string][]AnswerMatchPosting, len(unique))}
	for _, answer := range answers {
		if err := ctx.Err(); err != nil {
			return AnswerMatchCorpus{}, err
		}
		if answer.StaleAt != 0 {
			continue
		}
		matched := true
		for _, label := range labels {
			if !slices.Contains(answer.Tags, label) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		row := projectQueryMetadata(binding, answer.Head, answer)
		position := len(corpus.Answers)
		corpus.Answers = append(corpus.Answers, answerMatchRow(row))
		corpus.TotalTokens += row.AnswerTokenCount
		for _, term := range unique {
			if count := row.AnswerTerms[term]; count > 0 {
				corpus.Postings[term] = append(corpus.Postings[term], AnswerMatchPosting{Row: position, Frequency: count})
			}
		}
	}
	return corpus, ctx.Err()
}

// MaterializeAnswerMatches folds only final hits at their captured ranking tips.
func (s *Store) MaterializeAnswerMatches(ctx context.Context, rows []AnswerMatchRow) ([]model.Answer, error) {
	if err := s.CheckRecords(); err != nil {
		return nil, err
	}
	entries := make([]tipEntry, len(rows))
	for i, row := range rows {
		entries[i] = tipEntry{ref: refs.For(model.KindAnswer, row.ID), tip: row.Tip}
	}
	return foldAll(ctx, s, entries, fold.Answer)
}
