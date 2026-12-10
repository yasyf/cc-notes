package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/fold"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/render"
	"github.com/yasyf/cc-notes/model"
)

var (
	answerFeedEpochKey      = []byte("epoch")
	answerFeedWriterKey     = []byte("writer")
	answerFeedGenerationKey = []byte("generation")
	answerFeedEntriesBucket = []byte("entries")
	answerFeedWriterVersion = []byte("11.1")
	answerFeedCap           = uint64(10000)
	writeAnswerFeed         = appendAnswerFeed
)

// AnswerFeedCursor marks a position in the answer change feed.
type AnswerFeedCursor struct {
	Epoch string
	Seq   uint64
}

// AnswerChange describes the current membership and rendered text of one
// changed answer.
type AnswerChange struct {
	ID         string
	Member     bool
	TextDigest string
	Title      string
	Body       string
	Text       string
}

type answerFeedMetadataRow struct {
	Version      int              `json:"version"`
	Binding      string           `json:"binding"`
	Tip          model.SHA        `json:"tip"`
	ID           model.EntityID   `json:"id"`
	Kind         model.Kind       `json:"kind"`
	Deleted      bool             `json:"deleted"`
	Labels       []string         `json:"labels"`
	Anchors      []model.Anchor   `json:"anchors"`
	SupersededBy []model.EntityID `json:"superseded_by"`
	TextDigest   string           `json:"text_digest"`
}

type answerFeedEntry struct {
	id         model.EntityID
	member     bool
	tip        model.SHA
	textDigest string
}

type answerFeedSnapshot struct {
	entries []answerFeedEntry
	next    AnswerFeedCursor
	reset   bool
}

// AnswerChanges returns answer membership and rendered text changes written
// since since under the filter, along with the current feed cursor captured in
// the same read transaction. When since cannot be resumed from the retained
// feed, reset is true and changes holds every current member.
func (s *Store) AnswerChanges(ctx context.Context, program, branch string, labels []string, since AnswerFeedCursor) (changes []AnswerChange, next AnswerFeedCursor, reset bool, err error) {
	labels = canonicalAnswerCorpusLabels(labels)
	if len(labels) > 0 && (program != "" || branch != "") {
		return nil, AnswerFeedCursor{}, false, errors.New("answer corpus labels cannot combine with program or branch")
	}
	snapshot, err := s.readAnswerFeed(ctx, func(tx *bolt.Tx, source queryMetadataSource) (answerFeedSnapshot, error) {
		return captureAnswerFeedSnapshot(ctx, tx, source, program, branch, labels, since)
	})
	if err != nil {
		return nil, AnswerFeedCursor{}, false, err
	}
	if len(snapshot.entries) == 0 {
		return nil, snapshot.next, snapshot.reset, nil
	}
	memberCount := 0
	for _, entry := range snapshot.entries {
		if entry.member {
			memberCount++
		}
	}
	var answers []model.Answer
	if memberCount > 0 {
		tips := make([]tipEntry, 0, memberCount)
		for _, entry := range snapshot.entries {
			if entry.member {
				tips = append(tips, tipEntry{ref: refs.For(model.KindAnswer, entry.id), tip: entry.tip})
			}
		}
		answers, err = foldAll(ctx, s, tips, fold.Answer)
		if err != nil {
			return nil, AnswerFeedCursor{}, false, err
		}
	}
	if err := s.CheckRecords(); err != nil {
		return nil, AnswerFeedCursor{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return nil, AnswerFeedCursor{}, false, err
	}
	changes = make([]AnswerChange, len(snapshot.entries))
	memberIndex := 0
	for i, entry := range snapshot.entries {
		if !entry.member {
			changes[i] = AnswerChange{ID: string(entry.id)}
			continue
		}
		answer := answers[memberIndex]
		memberIndex++
		text := render.AnswerMarkdown(answer.Title, answer.Body, answer.RetrievalText)
		if answer.ID != entry.id || answerCorpusDigest([]byte(text)) != entry.textDigest {
			return nil, AnswerFeedCursor{}, false, fmt.Errorf("answer feed canonical snapshot differs for %s", entry.id)
		}
		changes[i] = AnswerChange{
			ID:         string(entry.id),
			Member:     true,
			TextDigest: entry.textDigest,
			Title:      answer.Title,
			Body:       answer.Body,
			Text:       text,
		}
	}
	return changes, snapshot.next, snapshot.reset, nil
}

func (s *Store) readAnswerFeed(ctx context.Context, read func(*bolt.Tx, queryMetadataSource) (answerFeedSnapshot, error)) (answerFeedSnapshot, error) {
	source, err := queryMetadataIdentity(ctx, s, model.KindAnswer)
	if err != nil {
		return answerFeedSnapshot{}, err
	}
	for {
		var snapshot answerFeedSnapshot
		hit := false
		needSync := false
		needRebuild := false
		run := func(tx *bolt.Tx, writable bool) error {
			if queryMetadataBinding(tx, source.binding) != nil {
				if err := validateQueryMetadataBinding(tx, source); err != nil {
					return err
				}
			}
			state, err := source.answerSourceState(tx)
			if err != nil {
				return err
			}
			switch state {
			case answerSourceMissingBinding:
				needRebuild = true
				return nil
			case answerSourceStale:
				if !writable {
					needSync = true
					return nil
				}
				if err := source.synchronizeSource(ctx, tx); err != nil {
					return err
				}
			}
			if err := validateQueryMetadataBinding(tx, source); err != nil {
				return err
			}
			if bucket := queryMetadataBinding(tx, source.binding); bucket != nil {
				current, err := readQueryGeneration(queryGenerationBinding(tx, source.binding), queryCurrentRoot)
				if err != nil {
					return err
				}
				epoch, _, stamp, hasStamp := readAnswerFeedHeader(bucket)
				if epoch == "" || !hasStamp || stamp != current.Number {
					if !writable {
						needSync = true
						return nil
					}
					if err := appendAnswerFeed(bucket, nil, current.Number, current.Number); err != nil {
						return err
					}
				}
			}
			snapshot, err = read(tx, source)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			hit = true
			return nil
		}
		err = s.managedView(ctx, func(tx *bolt.Tx) error { return run(tx, false) })
		if err == nil && needRebuild {
			var rebuilt bool
			rebuilt, err = source.rebuildMissingBinding(ctx)
			if err == nil && rebuilt {
				continue
			}
		}
		if err == nil && needSync {
			err = s.withManagedExclusive(ctx, func(db *bolt.DB) error {
				return db.Update(func(tx *bolt.Tx) error { return run(tx, true) })
			})
			if err == nil && needRebuild {
				var rebuilt bool
				rebuilt, err = source.rebuildMissingBinding(ctx)
				if err == nil && rebuilt {
					continue
				}
			}
		}
		if err != nil {
			return answerFeedSnapshot{}, err
		}
		if !hit {
			return answerFeedSnapshot{}, errors.New("answer change feed metadata index is unavailable or inconsistent")
		}
		return snapshot, nil
	}
}

func captureAnswerFeedSnapshot(ctx context.Context, tx *bolt.Tx, source queryMetadataSource, program, branch string, labels []string, since AnswerFeedCursor) (answerFeedSnapshot, error) {
	bucket := queryMetadataBinding(tx, source.binding)
	if bucket == nil {
		return answerFeedSnapshot{reset: true}, nil
	}
	epoch, entries, stamp, hasStamp := readAnswerFeedHeader(bucket)
	current, err := readQueryGeneration(queryGenerationBinding(tx, source.binding), queryCurrentRoot)
	if err != nil {
		return answerFeedSnapshot{}, err
	}
	lastSeq, retained := feedCursorRetained(epoch, entries, since)
	var next AnswerFeedCursor
	if epoch != "" {
		next = AnswerFeedCursor{Epoch: epoch, Seq: lastSeq}
	}
	if hasStamp && stamp == current.Number && retained {
		if since.Seq == lastSeq {
			return answerFeedSnapshot{next: next}, nil
		}
		changed, err := readAnswerFeedSince(ctx, tx, source, bucket, entries, since.Seq, program, branch, labels)
		if err != nil {
			return answerFeedSnapshot{}, err
		}
		return answerFeedSnapshot{entries: changed, next: next}, nil
	}
	members, err := walkAnswerFeedMembers(ctx, tx, source, bucket, program, branch, labels)
	if err != nil {
		return answerFeedSnapshot{}, err
	}
	return answerFeedSnapshot{entries: members, next: next, reset: true}, nil
}

func readAnswerFeedHeader(bucket *bolt.Bucket) (epoch string, entries *bolt.Bucket, generation uint64, hasGeneration bool) {
	feed := bucket.Bucket(queryMetadataAnswerFeedBucket)
	if feed == nil {
		return "", nil, 0, false
	}
	rawEpoch := feed.Get(answerFeedEpochKey)
	if len(rawEpoch) == 0 || !bytes.Equal(feed.Get(answerFeedWriterKey), answerFeedWriterVersion) {
		return "", nil, 0, false
	}
	entries = feed.Bucket(answerFeedEntriesBucket)
	if entries == nil {
		return "", nil, 0, false
	}
	generation, hasGeneration = readAnswerFeedGeneration(feed)
	return string(rawEpoch), entries, generation, hasGeneration
}

func readAnswerFeedGeneration(feed *bolt.Bucket) (uint64, bool) {
	raw := feed.Get(answerFeedGenerationKey)
	if len(raw) != 8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(raw), true
}

func writeAnswerFeedGeneration(feed *bolt.Bucket, generation uint64) error {
	return feed.Put(answerFeedGenerationKey, binary.BigEndian.AppendUint64(nil, generation))
}

func feedCursorRetained(epoch string, entries *bolt.Bucket, since AnswerFeedCursor) (lastSeq uint64, retained bool) {
	if epoch == "" || entries == nil {
		return 0, false
	}
	lastSeq = entries.Sequence()
	if since.Epoch == "" || since.Epoch != epoch || since.Seq > lastSeq {
		return lastSeq, false
	}
	if lastSeq == 0 {
		return 0, true
	}
	firstKey, _ := entries.Cursor().First()
	if len(firstKey) != 8 {
		return lastSeq, false
	}
	firstSeq := binary.BigEndian.Uint64(firstKey)
	if since.Seq == 0 {
		return lastSeq, firstSeq == 1
	}
	return lastSeq, since.Seq >= firstSeq
}

func readAnswerFeedSince(ctx context.Context, tx *bolt.Tx, source queryMetadataSource, bucket, entries *bolt.Bucket, sinceSeq uint64, program, branch string, labels []string) ([]answerFeedEntry, error) {
	rows := bucket.Bucket(queryMetadataRowsBucket)
	var ids []model.EntityID
	seen := make(map[model.EntityID]struct{})
	cursor := entries.Cursor()
	start := binary.BigEndian.AppendUint64(nil, sinceSeq+1)
	for key, value := cursor.Seek(start); key != nil; key, value = cursor.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := model.EntityID(value)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]answerFeedEntry, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data := rows.Get([]byte(id))
		if data == nil {
			tip, err := queryMetadataRowTip(tx, source, id)
			if err != nil {
				return nil, err
			}
			if tip != "" {
				return nil, fmt.Errorf("query metadata missing for %s %s", source.kind, id)
			}
			out = append(out, answerFeedEntry{id: id})
			continue
		}
		var row answerFeedMetadataRow
		if err := json.Unmarshal(data, &row); err != nil {
			return nil, err
		}
		if row.ID != id {
			return nil, fmt.Errorf("query metadata identity differs from %s", id)
		}
		if err := validateAnswerFeedRow(tx, source, row); err != nil {
			return nil, err
		}
		if !answerFeedMatchesFilter(row, program, branch, labels) {
			out = append(out, answerFeedEntry{id: id})
			continue
		}
		if len(row.ID) != 40 || len(row.TextDigest) != 64 {
			return nil, fmt.Errorf("answer corpus metadata is incomplete for %s", row.ID)
		}
		out = append(out, answerFeedEntry{id: row.ID, member: true, tip: row.Tip, textDigest: row.TextDigest})
	}
	return out, nil
}

func walkAnswerFeedMembers(ctx context.Context, tx *bolt.Tx, source queryMetadataSource, bucket *bolt.Bucket, program, branch string, labels []string) ([]answerFeedEntry, error) {
	firstLabel := "scope:durable"
	if len(labels) > 0 {
		firstLabel = labels[0]
	}
	prefix := append(queryMetadataLabelPrefix(model.KindAnswer, firstLabel), 0)
	idOffset := len(prefix)
	rows := bucket.Bucket(queryMetadataRowsBucket)
	cursor := bucket.Bucket(queryMetadataLabelsBucket).Cursor()
	var members []answerFeedEntry
	for key, _ := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, _ = cursor.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := model.EntityID(key[idOffset:])
		data := rows.Get(key[idOffset:])
		if data == nil {
			return nil, fmt.Errorf("query posting has no metadata row: %s", id)
		}
		var row answerFeedMetadataRow
		if err := json.Unmarshal(data, &row); err != nil {
			return nil, err
		}
		if row.Kind != model.KindAnswer || !slices.Contains(row.Labels, firstLabel) {
			continue
		}
		if row.ID != id {
			return nil, fmt.Errorf("query metadata identity differs from %s", id)
		}
		if err := validateAnswerFeedRow(tx, source, row); err != nil {
			return nil, err
		}
		if !answerFeedMatchesFilter(row, program, branch, labels) {
			continue
		}
		if len(row.ID) != 40 || len(row.TextDigest) != 64 {
			return nil, fmt.Errorf("answer corpus metadata is incomplete for %s", row.ID)
		}
		members = append(members, answerFeedEntry{id: row.ID, member: true, tip: row.Tip, textDigest: row.TextDigest})
	}
	return members, nil
}

func validateAnswerFeedRow(tx *bolt.Tx, source queryMetadataSource, row answerFeedMetadataRow) error {
	tip, err := queryMetadataRowTip(tx, source, row.ID)
	if err != nil {
		return err
	}
	if row.Version != queryMetadataVersion(source.kind) || row.Binding != source.binding || row.Kind != source.kind || row.Tip == "" || tip != row.Tip {
		return fmt.Errorf("query metadata differs from captured %s %s", source.kind, row.ID)
	}
	return nil
}

func answerFeedMatchesFilter(row answerFeedMetadataRow, program, branch string, labels []string) bool {
	if row.Kind != model.KindAnswer || row.Deleted || len(row.SupersededBy) != 0 {
		return false
	}
	if len(labels) > 0 {
		for _, label := range labels {
			if !slices.Contains(row.Labels, label) {
				return false
			}
		}
		return true
	}
	if !slices.Contains(row.Labels, "scope:durable") {
		return false
	}
	return slices.Contains(row.Labels, "program:"+program) || (branch != "" && slices.Contains(row.Anchors, model.Anchor{Kind: model.AnchorBranch, Value: branch}))
}

func rotateAnswerFeed(feed *bolt.Bucket) (*bolt.Bucket, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	if feed.Bucket(answerFeedEntriesBucket) != nil {
		if err := feed.DeleteBucket(answerFeedEntriesBucket); err != nil {
			return nil, err
		}
	}
	if err := feed.Put(answerFeedEpochKey, []byte(hex.EncodeToString(raw[:]))); err != nil {
		return nil, err
	}
	if err := feed.Put(answerFeedWriterKey, answerFeedWriterVersion); err != nil {
		return nil, err
	}
	return feed.CreateBucket(answerFeedEntriesBucket)
}

func appendAnswerFeed(binding *bolt.Bucket, ids []model.EntityID, beforeGen, afterGen uint64) error {
	feed, err := binding.CreateBucketIfNotExists(queryMetadataAnswerFeedBucket)
	if err != nil {
		return err
	}
	entries := feed.Bucket(answerFeedEntriesBucket)
	stamp, hasStamp := readAnswerFeedGeneration(feed)
	if len(feed.Get(answerFeedEpochKey)) == 0 || !bytes.Equal(feed.Get(answerFeedWriterKey), answerFeedWriterVersion) || entries == nil || !hasStamp || stamp != beforeGen {
		entries, err = rotateAnswerFeed(feed)
		if err != nil {
			return err
		}
	}
	var lastSeq uint64
	for _, id := range ids {
		var err error
		lastSeq, err = entries.NextSequence()
		if err != nil {
			return err
		}
		if err := entries.Put(binary.BigEndian.AppendUint64(nil, lastSeq), []byte(id)); err != nil {
			return err
		}
	}
	if err := pruneAnswerFeed(entries, lastSeq); err != nil {
		return err
	}
	return writeAnswerFeedGeneration(feed, afterGen)
}

func pruneAnswerFeed(entries *bolt.Bucket, lastSeq uint64) error {
	if lastSeq <= answerFeedCap {
		return nil
	}
	floor := lastSeq - answerFeedCap
	cursor := entries.Cursor()
	for key, _ := cursor.First(); key != nil && binary.BigEndian.Uint64(key) <= floor; key, _ = cursor.First() {
		if err := cursor.Delete(); err != nil {
			return err
		}
	}
	return nil
}
