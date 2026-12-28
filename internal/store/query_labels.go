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

// IndexedAnchoredAnswers reads answer bodies matching every supplied label and
// anchor, optionally capped by opts.Limit before folding.
func (s *Store) IndexedAnchoredAnswers(ctx context.Context, labels []string, anchors []model.Anchor, opts ListOpts) ([]model.Answer, bool, error) {
	return indexedFilteredList(ctx, s, model.KindAnswer, labels, anchors, opts, fold.Answer)
}

// IndexedDocs reads only doc bodies matching every supplied label. At least
// one label is required; a derived-cache miss leaves listing to the caller.
func (s *Store) IndexedDocs(ctx context.Context, labels []string, opts ListOpts) ([]model.Doc, bool, error) {
	return indexedFilteredList(ctx, s, model.KindDoc, labels, nil, opts, fold.Doc)
}

// IndexedAnchoredDocs reads doc bodies matching every supplied anchor and label.
// A derived-cache miss leaves listing to the caller.
func (s *Store) IndexedAnchoredDocs(ctx context.Context, labels []string, anchors []model.Anchor, opts ListOpts) ([]model.Doc, bool, error) {
	return indexedFilteredList(ctx, s, model.KindDoc, labels, anchors, opts, fold.Doc)
}

// IndexedAnchoredNotes reads note bodies matching every supplied label and
// anchor, optionally capped by opts.Limit before folding.
func (s *Store) IndexedAnchoredNotes(ctx context.Context, labels []string, anchors []model.Anchor, opts ListOpts) ([]model.Note, bool, error) {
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

func uniqueSlice[T comparable](in []T) []T {
	out := make([]T, 0, len(in))
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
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
	uniqLabels, uniqAnchors := uniqueSlice(labels), uniqueSlice(anchors)
	specs := make([]queryPostingSpec, 0, len(uniqLabels)+len(uniqAnchors))
	for _, label := range uniqLabels {
		specs = append(specs, queryPostingSpec{queryMetadataLabelsBucket, queryMetadataLabelPrefix(kind, label)})
	}
	for _, anchor := range uniqAnchors {
		specs = append(specs, queryPostingSpec{queryMetadataAnchorsBucket, queryMetadataAnchorPrefix(kind, anchor)})
	}
	useAnswerMatch := kind == model.KindAnswer && len(uniqAnchors) == 0
	rowBucket := queryMetadataRowsBucket
	if useAnswerMatch {
		rowBucket = queryMetadataAnswerRankingBucket
	}
	entries, hit, err := indexedMetadataQuery(ctx, s, kind, func(tx *bolt.Tx, source queryMetadataSource) ([]tipEntry, error) {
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
				item, rowLabels, deleted, superseded = rankedTip{row.ID, row.Tip, row.UpdatedAt}, row.Labels, row.Deleted, row.Superseded
			} else {
				row, err := decodeStatusMetadata(tx, source, data)
				if err != nil {
					return err
				}
				item, rowLabels, rowAnchors, deleted, superseded = rankedTip{row.ID, row.Tip, row.UpdatedAt}, row.Labels, row.Anchors, row.Deleted, len(row.SupersededBy) > 0
			}
			if (deleted && !opts.IncludeDeleted) || (superseded && !opts.IncludeSuperseded) {
				return nil
			}
			for _, label := range uniqLabels {
				if !slices.Contains(rowLabels, label) {
					return nil
				}
			}
			for _, anchor := range uniqAnchors {
				if !slices.Contains(rowAnchors, anchor) {
					return nil
				}
			}
			ranked = append(ranked, item)
			return nil
		}
		var err error
		switch {
		case len(specs) == 0:
			err = source.matchValues(tx, rowBucket, nil, visitRow)
		case len(specs) == 1 || source.retained != nil:
			err = source.matchValues(tx, specs[0].index, postingSeekPrefix(specs[0].prefix, opts.IncludeDeleted), func(id []byte) error {
				data, err := source.rowBytes(tx, rowBucket, model.EntityID(id))
				if err != nil {
					return err
				}
				return visitRow(data)
			})
		default:
			if binding := queryMetadataBinding(tx, source.binding); binding != nil {
				err = walkIntersectingPostings(ctx, binding, binding.Bucket(rowBucket), specs, opts.IncludeDeleted, visitRow)
			}
		}
		if err != nil {
			return nil, err
		}
		if opts.Limit > 0 && len(ranked) > opts.Limit {
			slices.SortFunc(ranked, func(a, b rankedTip) int {
				if c := cmp.Compare(b.updatedAt, a.updatedAt); c != 0 {
					return c
				}
				return cmp.Compare(a.id, b.id)
			})
			ranked = ranked[:opts.Limit]
		}
		entries := make([]tipEntry, len(ranked))
		for i, item := range ranked {
			entries[i] = tipEntry{ref: refs.For(kind, item.id), tip: item.tip}
		}
		return entries, nil
	})
	if err != nil || !hit {
		return nil, false, err
	}
	values, err = foldAll(ctx, s, entries, foldFn)
	return values, err == nil, err
}

func walkIntersectingPostings(ctx context.Context, binding, dataBucket *bolt.Bucket, specs []queryPostingSpec, includeDeleted bool, visit func([]byte) error) error {
	type state struct {
		bucket     *bolt.Bucket
		cursor     *bolt.Cursor
		seek, cur  []byte
		keys       [][]byte
	}
	st := make([]state, len(specs))
	for i, spec := range specs {
		b, seek := binding.Bucket(spec.index), postingSeekPrefix(spec.prefix, includeDeleted)
		c := b.Cursor()
		k, _ := c.Seek(seek)
		if k == nil || !bytes.HasPrefix(k, seek) {
			return nil
		}
		st[i] = state{bucket: b, cursor: c, seek: seek, cur: k}
	}
	winner := -1
	for winner < 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		for i := range st {
			st[i].keys = append(st[i].keys, st[i].cur)
			if st[i].cur, _ = st[i].cursor.Next(); st[i].cur == nil || !bytes.HasPrefix(st[i].cur, st[i].seek) {
				winner = i
				break
			}
		}
	}
	idOffset := len(specs[winner].prefix) + 1
	probe := make([]byte, 0, idOffset+40)
outer:
	for _, key := range st[winner].keys {
		deleted, id := key[idOffset-1], key[idOffset:]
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
