package store

import (
	"bytes"
	"cmp"
	"context"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/fold"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

// IndexedAnswers reads only answer bodies matching every supplied label. At
// least one label is required; a derived-cache miss leaves listing to the caller.
func (s *Store) IndexedAnswers(ctx context.Context, labels []string, opts ListOpts) ([]model.Answer, bool, error) {
	return indexedFilteredList(ctx, s, model.KindAnswer, labels, nil, opts, fold.Answer)
}

// IndexedAnchoredAnswers reads answer bodies matching every supplied label and anchor.
func (s *Store) IndexedAnchoredAnswers(
	ctx context.Context, labels []string, anchors []model.Anchor, opts ListOpts,
) ([]model.Answer, bool, error) {
	return indexedFilteredList(ctx, s, model.KindAnswer, labels, anchors, opts, fold.Answer)
}

// IndexedDocs reads only doc bodies matching every supplied label. At least
// one label is required; a derived-cache miss leaves listing to the caller.
func (s *Store) IndexedDocs(ctx context.Context, labels []string, opts ListOpts) ([]model.Doc, bool, error) {
	return indexedFilteredList(ctx, s, model.KindDoc, labels, nil, opts, fold.Doc)
}

// IndexedAnchoredDocs reads doc bodies matching every supplied anchor and label.
func (s *Store) IndexedAnchoredDocs(ctx context.Context, labels []string, anchors []model.Anchor, opts ListOpts) ([]model.Doc, bool, error) {
	return indexedFilteredList(ctx, s, model.KindDoc, labels, anchors, opts, fold.Doc)
}

// IndexedAnchoredNotes reads note bodies matching every supplied label and anchor.
func (s *Store) IndexedAnchoredNotes(
	ctx context.Context, labels []string, anchors []model.Anchor, opts ListOpts,
) ([]model.Note, bool, error) {
	return indexedFilteredList(ctx, s, model.KindNote, labels, anchors, opts, fold.Note)
}

// IndexedTasks reads only task bodies matching every supplied label. At least
// one label is required; a derived-cache miss leaves listing to the caller.
func (s *Store) IndexedTasks(ctx context.Context, labels []string) ([]model.Task, bool, error) {
	return indexedFilteredList(ctx, s, model.KindTask, labels, nil, ListOpts{}, fold.Task)
}

// IndexedLogs reads only log bodies matching every supplied label. At least
// one label is required; a derived-cache miss leaves listing to the caller.
func (s *Store) IndexedLogs(ctx context.Context, labels []string, includeDeleted bool) ([]model.Log, bool, error) {
	return indexedFilteredList(ctx, s, model.KindLog, labels, nil, ListOpts{IncludeDeleted: includeDeleted}, fold.Log)
}

// IndexedInvestigations reads only live investigation bodies matching every
// supplied label. At least one label is required; a derived-cache miss leaves
// listing to the caller.
func (s *Store) IndexedInvestigations(ctx context.Context, labels []string) ([]model.Investigation, bool, error) {
	return indexedFilteredList(ctx, s, model.KindInvestigation, labels, nil, ListOpts{}, fold.Investigation)
}

// IndexedLedgers reads only live ledger bodies matching every supplied label.
// At least one label is required; a derived-cache miss leaves listing to the caller.
func (s *Store) IndexedLedgers(ctx context.Context, labels []string) ([]model.Ledger, bool, error) {
	return indexedFilteredList(ctx, s, model.KindLedger, labels, nil, ListOpts{}, fold.Ledger)
}

type queryPostingSpec struct {
	index, prefix []byte
}

type rankedTip struct {
	id        model.EntityID
	tip       model.SHA
	updatedAt int64
}

func postingSeekPrefix(prefix []byte, includeDeleted bool) []byte {
	if includeDeleted {
		return prefix
	}
	return append(bytes.Clone(prefix), 0)
}

func indexedFilteredList[T model.Snapshot](ctx context.Context, s *Store, kind model.Kind, labels []string, anchors []model.Anchor, opts ListOpts, foldFn func([]model.PackCommit) (T, error)) (values []T, hit bool, err error) {
	defer func() {
		if finalErr := s.CheckRecords(); finalErr != nil {
			values, hit, err = nil, false, finalErr
		}
		if finalErr := ctx.Err(); finalErr != nil {
			values, hit, err = nil, false, finalErr
		}
	}()
	var uniqLabels []string
	var uniqAnchors []model.Anchor
	specs := make([]queryPostingSpec, 0, len(labels)+len(anchors))
	for _, label := range labels {
		if !slices.Contains(uniqLabels, label) {
			uniqLabels = append(uniqLabels, label)
			prefix := queryMetadataLabelPrefix(kind, label)
			specs = append(specs, queryPostingSpec{queryMetadataLabelsBucket, prefix})
		}
	}
	for _, anchor := range anchors {
		if !slices.Contains(uniqAnchors, anchor) {
			uniqAnchors = append(uniqAnchors, anchor)
			prefix := queryMetadataAnchorPrefix(kind, anchor)
			specs = append(specs, queryPostingSpec{queryMetadataAnchorsBucket, prefix})
		}
	}
	useAnswerMatch := kind == model.KindAnswer && len(uniqAnchors) == 0
	rowBucket := queryMetadataRowsBucket
	if useAnswerMatch {
		rowBucket = queryMetadataAnswerRankingBucket
	}
	query := func(tx *bolt.Tx, source queryMetadataSource) ([]tipEntry, error) {
		var ranked []rankedTip
		visitRow := func(data []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var item rankedTip
			var rowLabels []string
			var rowAnchors []model.Anchor
			var deleted, superseded bool
			if useAnswerMatch {
				row, err := decodeAnswerMatchRow(tx, source, data)
				if err != nil {
					return err
				}
				item = rankedTip{row.ID, row.Tip, row.UpdatedAt}
				rowLabels, deleted, superseded = row.Labels, row.Deleted, row.Superseded
			} else {
				row, err := decodeStatusMetadata(tx, source, data)
				if err != nil {
					return err
				}
				item = rankedTip{row.ID, row.Tip, row.UpdatedAt}
				rowLabels, rowAnchors = row.Labels, row.Anchors
				deleted, superseded = row.Deleted, len(row.SupersededBy) > 0
			}
			if (deleted && !opts.IncludeDeleted) ||
				(superseded && !opts.IncludeSuperseded) ||
				!containsAll(rowLabels, uniqLabels) ||
				!containsAll(rowAnchors, uniqAnchors) {
				return nil
			}
			ranked = append(ranked, item)
			return nil
		}
		var err error
		switch {
		case len(specs) == 0:
			err = source.matchValues(tx, rowBucket, nil, visitRow)
		case len(specs) == 1 || source.retained != nil:
			seek := postingSeekPrefix(specs[0].prefix, opts.IncludeDeleted)
			err = source.matchValues(tx, specs[0].index, seek, func(id []byte) error {
				data, err := source.rowBytes(tx, rowBucket, model.EntityID(id))
				if err != nil {
					return err
				}
				return visitRow(data)
			})
		default:
			if binding := queryMetadataBinding(tx, source.binding); binding != nil {
				err = walkIntersectingPostings(
					ctx, binding, binding.Bucket(rowBucket),
					specs, opts.IncludeDeleted, visitRow,
				)
			}
		}
		if err != nil {
			return nil, err
		}
		if opts.Limit > 0 && len(ranked) > opts.Limit {
			slices.SortFunc(ranked, func(a, b rankedTip) int {
				return cmp.Or(cmp.Compare(b.updatedAt, a.updatedAt), cmp.Compare(a.id, b.id))
			})
			ranked = ranked[:opts.Limit]
		}
		entries := make([]tipEntry, len(ranked))
		for i, item := range ranked {
			entries[i] = tipEntry{ref: refs.For(kind, item.id), tip: item.tip}
		}
		return entries, nil
	}
	entries, hit, err := indexedMetadataQuery(ctx, s, kind, query)
	if err != nil || !hit {
		return nil, false, err
	}
	values, err = foldAll(ctx, s, entries, foldFn)
	return values, err == nil, err
}

func containsAll[T comparable](have, want []T) bool {
	for _, item := range want {
		if !slices.Contains(have, item) {
			return false
		}
	}
	return true
}

func walkIntersectingPostings(
	ctx context.Context, binding, dataBucket *bolt.Bucket,
	specs []queryPostingSpec, includeDeleted bool, visit func([]byte) error,
) error {
	type state struct {
		bucket *bolt.Bucket
		cursor *bolt.Cursor
		seek   []byte
	}
	st := make([]state, len(specs))
	for i, spec := range specs {
		b, seek := binding.Bucket(spec.index), postingSeekPrefix(spec.prefix, includeDeleted)
		c := b.Cursor()
		if k, _ := c.Seek(seek); !bytes.HasPrefix(k, seek) {
			return nil
		}
		st[i] = state{bucket: b, cursor: c, seek: seek}
	}
	winner := -1
	for winner < 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		for i := range st {
			if k, _ := st[i].cursor.Next(); !bytes.HasPrefix(k, st[i].seek) {
				winner = i
				break
			}
		}
	}
	w := st[winner]
	idOff := len(specs[winner].prefix) + 1
	probe := make([]byte, 0, idOff+40)
outer:
	for k, _ := w.cursor.Seek(w.seek); bytes.HasPrefix(k, w.seek); k, _ = w.cursor.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		deleted, id := k[idOff-1], k[idOff:]
		for i, spec := range specs {
			if i == winner {
				continue
			}
			probe = append(append(append(probe[:0], spec.prefix...), deleted), id...)
			if st[i].bucket.Get(probe) == nil {
				continue outer
			}
		}
		if err := visit(dataBucket.Get(id)); err != nil {
			return err
		}
	}
	return nil
}
