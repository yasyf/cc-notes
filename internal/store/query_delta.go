package store

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/model"
)

type queryMetadataTip struct {
	ID  model.EntityID
	Tip model.SHA
}

type queryMetadataDiff struct {
	Changed []queryMetadataTip
	Removed []model.EntityID
}

func encodeQueryMetadataTip(row queryMetadata) []byte {
	partial := byte(0)
	if row.SkippedOps > 0 {
		partial = 1
	}
	value := make([]byte, 1+len(row.Tip))
	value[0] = partial
	copy(value[1:], row.Tip)
	return value
}

func applyQueryMetadataTipBatch(binding *bolt.Bucket, batch queryMetadataKindTipBatch) error {
	hasPut := slices.ContainsFunc(batch.changes, func(change queryMetadataTipMutation) bool { return !change.delete })
	var kind *bolt.Bucket
	if hasPut {
		tips, err := binding.CreateBucketIfNotExists(queryMetadataTipsBucket)
		if err != nil {
			return err
		}
		kind, err = tips.CreateBucketIfNotExists(queryMetadataAtom(string(batch.kind)))
		if err != nil {
			return err
		}
	} else {
		tips := binding.Bucket(queryMetadataTipsBucket)
		if tips != nil {
			kind = tips.Bucket(queryMetadataAtom(string(batch.kind)))
		}
		if kind == nil {
			return fmt.Errorf("missing metadata tip summaries for %s", batch.kind)
		}
	}
	count := kind.Sequence()
	initial := count
	for _, change := range batch.changes {
		key := []byte(change.id)
		if change.delete {
			if kind.Get(key) == nil {
				continue
			}
			if count == 0 {
				return fmt.Errorf("metadata tip count underflow for %s", batch.kind)
			}
			if err := kind.Delete(key); err != nil {
				return err
			}
			count--
			continue
		}
		present := kind.Get(key) != nil
		if present && count == 0 {
			return fmt.Errorf("zero metadata tip count for existing %s", batch.kind)
		}
		if !present && count == math.MaxUint64 {
			return fmt.Errorf("metadata tip count overflow for %s", batch.kind)
		}
		if err := kind.Put(key, change.value); err != nil {
			return err
		}
		if !present {
			count++
		}
	}
	if count != initial {
		return kind.SetSequence(count)
	}
	return nil
}

func putQueryMetadataTip(binding *bolt.Bucket, row queryMetadata) error {
	return applyQueryMetadataTipBatch(binding, queryMetadataKindTipBatch{
		kind:    row.Kind,
		changes: []queryMetadataTipMutation{{id: row.ID, value: encodeQueryMetadataTip(row)}},
	})
}

func deleteQueryMetadataTip(binding *bolt.Bucket, row queryMetadata) error {
	return applyQueryMetadataTipBatch(binding, queryMetadataKindTipBatch{
		kind:    row.Kind,
		changes: []queryMetadataTipMutation{{id: row.ID, delete: true}},
	})
}

func queryMetadataKindTips(tx *bolt.Tx, binding string, kind model.Kind) *bolt.Bucket {
	bucket := queryMetadataBinding(tx, binding)
	if bucket == nil {
		return nil
	}
	tips := bucket.Bucket(queryMetadataTipsBucket)
	if tips == nil {
		return nil
	}
	return tips.Bucket(queryMetadataAtom(string(kind)))
}

func diffQueryMetadata(ctx context.Context, tx *bolt.Tx, binding string, kind model.Kind, captured map[model.EntityID]model.SHA) (queryMetadataDiff, error) {
	var diff queryMetadataDiff
	if err := ctx.Err(); err != nil {
		return diff, err
	}
	tips := queryMetadataKindTips(tx, binding, kind)
	var count, present uint64
	if tips != nil {
		count = tips.Sequence()
	}
	for id, tip := range captured {
		if err := ctx.Err(); err != nil {
			return queryMetadataDiff{}, err
		}
		var previous []byte
		if tips != nil {
			previous = tips.Get([]byte(id))
		}
		changed := previous == nil
		if previous != nil {
			present++
			if len(previous) == 0 {
				return queryMetadataDiff{}, fmt.Errorf("empty metadata tip summary")
			}
			if previous[0] > 1 {
				return queryMetadataDiff{}, fmt.Errorf("invalid metadata partial marker: %d", previous[0])
			}
			changed = model.SHA(previous[1:]) != tip || previous[0] != 0
		}
		if changed {
			diff.Changed = append(diff.Changed, queryMetadataTip{ID: id, Tip: tip})
		}
	}
	if present > count {
		return queryMetadataDiff{}, fmt.Errorf("metadata tip count %d below %d captured members", count, present)
	}
	if present < count {
		cursor := tips.Cursor()
		var scanned uint64
		for id, _ := cursor.First(); id != nil; id, _ = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return queryMetadataDiff{}, err
			}
			scanned++
			if _, ok := captured[model.EntityID(id)]; !ok {
				diff.Removed = append(diff.Removed, model.EntityID(id))
			}
		}
		if scanned != count {
			return queryMetadataDiff{}, fmt.Errorf("metadata tip count %d differs from %d stored members", count, scanned)
		}
	}
	slices.SortFunc(diff.Changed, func(a, b queryMetadataTip) int { return cmp.Compare(a.ID, b.ID) })
	slices.Sort(diff.Removed)
	return diff, nil
}

func applyQueryMetadataDelta(ctx context.Context, tx *bolt.Tx, binding string, kind model.Kind, captured map[model.EntityID]model.SHA, fold func(context.Context, model.EntityID, model.SHA) (queryMetadata, error)) error {
	diff, err := diffQueryMetadata(ctx, tx, binding, kind, captured)
	if err != nil {
		return err
	}
	batch := make(queryGenerationBatch)
	for _, change := range diff.Changed {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := fold(ctx, change.ID, change.Tip)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if row.Version != queryMetadataVersion(kind) || row.Binding != binding || row.Kind != kind || row.ID != change.ID || row.Tip != change.Tip {
			return fmt.Errorf("folded metadata identity differs from captured %s %s %s", binding, kind, change.ID)
		}
		if err := batch.replaceMetadata(tx, row); err != nil {
			return err
		}
	}
	for _, id := range diff.Removed {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := batch.deleteMetadata(tx, binding, id); err != nil {
			return err
		}
	}
	return batch.flush(ctx, tx)
}
