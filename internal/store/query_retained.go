package store

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/sourcegraph"
	"github.com/yasyf/cc-notes/model"
)

var (
	queryGenerationsBucket = []byte(managed.QueryGenerations)
	queryVersionsBucket    = []byte("versions")
	queryDeathsBucket      = []byte("deaths")
	queryCurrentRoot       = []byte("current")
	queryActiveRoot        = []byte("active")
)

type queryGeneration struct {
	Number uint64
	Rows   uint64
}

type retainedQuery struct {
	versions   *bolt.Bucket
	generation queryGeneration
}

func queryGenerationBinding(tx *bolt.Tx, binding string) *bolt.Bucket {
	root := tx.Bucket(queryGenerationsBucket)
	if root == nil {
		return nil
	}
	return root.Bucket(queryMetadataAtom(binding))
}

func readQueryGeneration(bucket *bolt.Bucket, key []byte) (queryGeneration, error) {
	var generation queryGeneration
	if bucket == nil {
		return generation, managed.ErrReindex
	}
	data := bucket.Get(key)
	if data == nil {
		return generation, nil
	}
	return generation, json.Unmarshal(data, &generation)
}

func queryRowKey(id model.EntityID) string     { return "rows/" + string(id) }
func queryPostingKey(index, key []byte) string { return string(index) + "/" + string(key) }
func queryRowPostings(row queryMetadata) []sourcegraph.Mutation {
	entries := make([]sourcegraph.Mutation, 0, 2+len(row.AnswerTerms)+len(row.Labels)+len(row.Anchors)+len(row.SupersededBy)+len(row.BlockedBy)+len(row.RunTasks))
	if row.Kind == model.KindAnswer {
		data, err := json.Marshal(answerMatchRow(row))
		if err != nil {
			panic(err)
		}
		entries = append(entries, sourcegraph.Mutation{Key: queryPostingKey(queryMetadataAnswerRankingBucket, []byte(row.ID)), Value: data})
	}
	add := func(index, prefix []byte) {
		entries = append(entries, sourcegraph.Mutation{Key: queryPostingKey(index, queryMetadataPostingKey(prefix, row)), Value: []byte(row.ID)})
	}
	for term, count := range row.AnswerTerms {
		key := queryPostingKey(queryMetadataAnswerTermsBucket, queryMetadataPostingKey(queryMetadataLabelPrefix(row.Kind, term), row))
		entries = append(entries, sourcegraph.Mutation{Key: key, Value: encodeAnswerTermPosting(row.ID, count)})
	}
	for _, label := range row.Labels {
		add(queryMetadataLabelsBucket, queryMetadataLabelPrefix(row.Kind, label))
	}
	for _, anchor := range row.Anchors {
		add(queryMetadataAnchorsBucket, queryMetadataAnchorPrefix(row.Kind, anchor))
	}
	for _, target := range row.SupersededBy {
		add(queryMetadataSupersedersBucket, queryMetadataSupersedersPrefix(row.Kind, target))
	}
	if row.Kind == model.KindTask {
		for _, target := range row.BlockedBy {
			add(queryMetadataBlockedByBucket, queryMetadataSupersedersPrefix(row.Kind, target))
		}
		add(queryMetadataParentsBucket, queryMetadataSupersedersPrefix(row.Kind, row.Parent))
	}
	for _, target := range row.RunTasks {
		add(queryMetadataRunTasksBucket, queryMetadataSupersedersPrefix(row.Kind, target))
	}
	add(queryMetadataDuplicatesBucket, queryMetadataLabelPrefix(row.Kind, row.DuplicateContent))
	return entries
}

func queryPostingChanges(previous, next []sourcegraph.Mutation) []sourcegraph.Mutation {
	before := make(map[string]sourcegraph.Mutation, len(previous))
	after := make(map[string]sourcegraph.Mutation, len(next))
	for _, entry := range previous {
		before[entry.Key] = entry
	}
	for _, entry := range next {
		after[entry.Key] = entry
	}
	var changes []sourcegraph.Mutation
	for key := range before {
		if _, found := after[key]; !found {
			changes = append(changes, sourcegraph.Mutation{Key: key, Delete: true})
		}
	}
	for key, entry := range after {
		if previous, found := before[key]; !found || !bytes.Equal(previous.Value, entry.Value) {
			changes = append(changes, entry)
		}
	}
	slices.SortFunc(changes, func(a, b sourcegraph.Mutation) int { return cmp.Compare(a.Key, b.Key) })
	return changes
}

type queryMetadataTipChange struct {
	delete bool
	value  []byte
}

type queryMetadataTipMutation struct {
	id     model.EntityID
	delete bool
	value  []byte
}

type queryMetadataKindTipBatch struct {
	kind    model.Kind
	changes []queryMetadataTipMutation
}

type queryBatchRow struct {
	row     *queryMetadata
	existed bool
}

type queryGenerationDelta struct {
	mutations  map[string]sourcegraph.Mutation
	tips       map[model.Kind]map[model.EntityID]queryMetadataTipChange
	rows       map[model.EntityID]queryBatchRow
	added      uint64
	removed    uint64
	answerFeed []model.EntityID
}

type queryGenerationBatch map[string]*queryGenerationDelta

func (b queryGenerationBatch) delta(binding string) *queryGenerationDelta {
	delta := b[binding]
	if delta == nil {
		delta = &queryGenerationDelta{
			mutations: make(map[string]sourcegraph.Mutation),
			tips:      make(map[model.Kind]map[model.EntityID]queryMetadataTipChange),
			rows:      make(map[model.EntityID]queryBatchRow),
		}
		b[binding] = delta
	}
	return delta
}

func (d *queryGenerationDelta) recordTip(kind model.Kind, id model.EntityID, change queryMetadataTipChange) {
	byKind := d.tips[kind]
	if byKind == nil {
		byKind = make(map[model.EntityID]queryMetadataTipChange)
		d.tips[kind] = byKind
	}
	byKind[id] = change
}

func (d *queryGenerationDelta) dropTip(kind model.Kind, id model.EntityID) {
	byKind := d.tips[kind]
	delete(byKind, id)
	if len(byKind) == 0 {
		delete(d.tips, kind)
	}
}

func (d *queryGenerationDelta) ordered() ([]sourcegraph.Mutation, []queryMetadataKindTipBatch) {
	mutations := slices.Collect(maps.Values(d.mutations))
	slices.SortFunc(mutations, func(a, b sourcegraph.Mutation) int { return cmp.Compare(a.Key, b.Key) })
	tipBatches := make([]queryMetadataKindTipBatch, 0, len(d.tips))
	for _, kind := range slices.Sorted(maps.Keys(d.tips)) {
		byID := d.tips[kind]
		changes := make([]queryMetadataTipMutation, 0, len(byID))
		for _, id := range slices.Sorted(maps.Keys(byID)) {
			change := byID[id]
			changes = append(changes, queryMetadataTipMutation{id: id, delete: change.delete, value: change.value})
		}
		tipBatches = append(tipBatches, queryMetadataKindTipBatch{kind: kind, changes: changes})
	}
	return mutations, tipBatches
}

func (b queryGenerationBatch) replaceRow(binding string, prev *queryMetadata, existed bool, row queryMetadata, data []byte) {
	delta := b.delta(binding)
	copied := row
	delta.rows[row.ID] = queryBatchRow{row: &copied, existed: existed}
	delta.mutations[queryRowKey(row.ID)] = sourcegraph.Mutation{Key: queryRowKey(row.ID), Value: data}
	after := queryRowPostings(row)
	if prev == nil {
		delta.added++
		for _, entry := range after {
			delta.mutations[entry.Key] = entry
		}
	} else {
		for _, entry := range queryPostingChanges(queryRowPostings(*prev), after) {
			if entry.Delete && !existed {
				delete(delta.mutations, entry.Key)
			} else {
				delta.mutations[entry.Key] = entry
			}
		}
		if prev.Kind != row.Kind {
			if existed {
				delta.recordTip(prev.Kind, prev.ID, queryMetadataTipChange{delete: true})
			} else {
				delta.dropTip(prev.Kind, prev.ID)
			}
		}
	}
	delta.recordTip(row.Kind, row.ID, queryMetadataTipChange{value: encodeQueryMetadataTip(row)})
	if row.Kind == model.KindAnswer || (prev != nil && prev.Kind == model.KindAnswer) {
		delta.answerFeed = append(delta.answerFeed, row.ID)
	}
}

func (b queryGenerationBatch) deleteRow(binding string, prev *queryMetadata, existed bool, id model.EntityID) {
	delta := b.delta(binding)
	delta.rows[id] = queryBatchRow{existed: existed}
	if !existed {
		delta.added--
		delete(delta.mutations, queryRowKey(id))
		for _, entry := range queryRowPostings(*prev) {
			delete(delta.mutations, entry.Key)
		}
		delta.dropTip(prev.Kind, id)
		return
	}
	delta.removed++
	delta.mutations[queryRowKey(id)] = sourcegraph.Mutation{Key: queryRowKey(id), Delete: true}
	for _, entry := range queryRowPostings(*prev) {
		delta.mutations[entry.Key] = sourcegraph.Mutation{Key: entry.Key, Delete: true}
	}
	delta.recordTip(prev.Kind, id, queryMetadataTipChange{delete: true})
	if prev.Kind == model.KindAnswer {
		delta.answerFeed = append(delta.answerFeed, id)
	}
}

func (b queryGenerationBatch) flush(ctx context.Context, tx *bolt.Tx) error {
	if len(b) == 0 {
		return ctx.Err()
	}
	root, err := tx.CreateBucketIfNotExists(queryGenerationsBucket)
	if err != nil {
		return err
	}
	for _, binding := range slices.Sorted(maps.Keys(b)) {
		delta := b[binding]
		metaBinding, err := ensureQueryMetadataBinding(tx, binding)
		if err != nil {
			return err
		}
		mutations, tipBatches := delta.ordered()
		delta.mutations, delta.rows, delta.tips = nil, nil, nil
		if err := applySortedQueryMetadata(ctx, metaBinding, mutations, tipBatches); err != nil {
			return err
		}
		bucket, err := root.CreateBucketIfNotExists(queryMetadataAtom(binding))
		if err != nil {
			return err
		}
		var before queryGeneration
		if len(delta.answerFeed) > 0 {
			before, err = readQueryGeneration(bucket, queryCurrentRoot)
			if err != nil {
				return err
			}
		}
		if err := advanceSortedQueryGeneration(ctx, bucket, mutations, delta.added, delta.removed); err != nil {
			return err
		}
		delete(b, binding)
		if len(delta.answerFeed) == 0 {
			continue
		}
		after, err := readQueryGeneration(bucket, queryCurrentRoot)
		if err != nil {
			return err
		}
		if after.Number == before.Number {
			continue
		}
		if err := writeAnswerFeed(metaBinding, delta.answerFeed, before.Number, after.Number); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (q queryMetadataSource) retainedAt(ctx context.Context, tx *bolt.Tx, generation queryGeneration) (queryMetadataSource, bool, error) {
	q.retained = &retainedQuery{versions: queryGenerationBinding(tx, q.binding).Bucket(queryVersionsBucket), generation: generation}
	if uint64(len(q.tips)) != generation.Rows {
		return q, false, nil
	}
	for id, tip := range q.tips {
		if err := ctx.Err(); err != nil {
			return q, false, err
		}
		key := queryRowKey(id)
		if q.kind == model.KindAnswer {
			key = queryPostingKey(queryMetadataAnswerRankingBucket, []byte(id))
		}
		data, err := q.retained.get(key)
		if err != nil {
			return q, false, err
		}
		if data == nil {
			return q, false, nil
		}
		var row struct {
			Tip        model.SHA
			SkippedOps int `json:"skipped_ops"`
		}
		if err := json.Unmarshal(data, &row); err != nil {
			return q, false, err
		}
		if row.Tip != tip || row.SkippedOps != 0 {
			return q, false, nil
		}
	}
	return q, true, ctx.Err()
}

func (q queryMetadataSource) row(tx *bolt.Tx, id model.EntityID) ([]byte, error) {
	if q.retained == nil {
		return readQueryMetadata(tx, q.binding, id), nil
	}
	return q.retained.get(queryRowKey(id))
}

func (q queryMetadataSource) walk(tx *bolt.Tx, index, prefix []byte, includeDeleted bool, matches func(queryMetadata) bool, visit func(queryMetadata) error) error {
	if q.retained == nil {
		return walkQueryMetadataPostings(tx, q.binding, index, prefix, includeDeleted, matches, visit)
	}
	if !includeDeleted {
		prefix = append(bytes.Clone(prefix), 0)
	}
	return q.retained.prefix(queryPostingKey(index, prefix), func(id []byte) error {
		data, err := q.row(tx, model.EntityID(id))
		if err != nil {
			return err
		}
		var row queryMetadata
		if err := json.Unmarshal(data, &row); err != nil {
			return err
		}
		if !matches(row) {
			return nil
		}
		return visit(row)
	})
}

func readIndexedQuery[T any](ctx context.Context, q queryMetadataSource, read func(*bolt.Tx, queryMetadataSource) (T, error)) (value T, hit bool, err error) {
	for {
		activate := false
		needRebuild := false
		run := func(tx *bolt.Tx, writable bool) error {
			if queryMetadataBinding(tx, q.binding) != nil {
				if err := validateQueryMetadataBinding(tx, q); err != nil {
					return err
				}
			}
			state, err := q.answerSourceState(tx)
			if err != nil {
				return err
			}
			switch state {
			case answerSourceMissingBinding:
				if !q.skipSourceSync {
					needRebuild = true
				}
				return nil
			case answerSourceStale:
				if q.skipSourceSync {
					return nil
				}
				if !writable {
					activate = true
					return nil
				}
				if err := q.synchronizeSource(ctx, tx); err != nil {
					return err
				}
			}
			if err := validateQueryMetadataBinding(tx, q); err != nil {
				return err
			}
			bucket := queryGenerationBinding(tx, q.binding)
			if bucket == nil {
				if queryMetadataBinding(tx, q.binding) != nil {
					return managed.ErrReindex
				}
				if q.pinned && len(q.tips) != 0 {
					return nil
				}
				var readErr error
				value, readErr = read(tx, q)
				hit = readErr == nil
				return readErr
			}
			current, err := readQueryGeneration(bucket, queryCurrentRoot)
			if err != nil {
				return err
			}
			active, err := readQueryGeneration(bucket, queryActiveRoot)
			if err != nil {
				return err
			}
			selected := q
			if q.pinned {
				captured := active
				if bucket.Get(queryActiveRoot) == nil {
					captured = current
				}
				var matches bool
				selected, matches, err = q.retainedAt(ctx, tx, captured)
				if err == nil && !matches && captured != current {
					selected, matches, err = q.retainedAt(ctx, tx, current)
				}
				if err != nil || !matches {
					return err
				}
			}
			advance := (!q.pinned && active != current) || bucket.Get(queryActiveRoot) == nil
			if advance && !writable {
				activate = true
				return nil
			}
			value, err = read(tx, selected)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if advance {
				if err := bucket.Put(queryActiveRoot, bucket.Get(queryCurrentRoot)); err != nil {
					return err
				}
			}
			hit = true
			return nil
		}
		err = q.store.managedView(ctx, func(tx *bolt.Tx) error { return run(tx, false) })
		if err == nil && needRebuild {
			var rebuilt bool
			rebuilt, err = q.rebuildMissingBinding(ctx)
			if err == nil && rebuilt {
				continue
			}
		}
		if err == nil && activate {
			err = q.store.withManagedExclusive(ctx, func(db *bolt.DB) error {
				return db.Update(func(tx *bolt.Tx) error { return run(tx, true) })
			})
			if err == nil && needRebuild {
				var rebuilt bool
				rebuilt, err = q.rebuildMissingBinding(ctx)
				if err == nil && rebuilt {
					continue
				}
			}
		}
		if err != nil {
			var empty T
			return empty, false, err
		}
		return value, hit, nil
	}
}

func (s *Store) validateManagedQueryGenerations(tx *bolt.Tx, updates []gitcmd.RefUpdate) error {
	seen := make(map[model.Kind]bool)
	for _, update := range updates {
		parsed, err := refs.Parse(update.Ref)
		if errors.Is(err, refs.ErrNotCCNotes) {
			continue
		}
		if err != nil {
			return err
		}
		if seen[parsed.Kind] {
			continue
		}
		seen[parsed.Kind] = true
		binding := s.queryMetadataBindingName(parsed.Kind)
		if queryMetadataBinding(tx, binding) == nil {
			continue
		}
		generationBucket := queryGenerationBinding(tx, binding)
		if generationBucket == nil || generationBucket.Get(queryCurrentRoot) == nil {
			return managed.ErrReindex
		}
		generation, err := readQueryGeneration(generationBucket, queryCurrentRoot)
		if err != nil {
			return err
		}
		tips := queryMetadataKindTips(tx, binding, parsed.Kind)
		var count uint64
		if tips != nil {
			count = tips.Sequence()
		}
		if generation.Rows != count {
			return managed.ErrReindex
		}
	}
	return nil
}
