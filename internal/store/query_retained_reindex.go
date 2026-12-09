package store

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/model"
)

// preservedQueryGeneration numbers an active generation a reindex carries over:
// it precedes the first generation the reindex builds, so its versions die there.
const preservedQueryGeneration = 0

type currentQueryBinding struct {
	kind    model.Kind
	binding string
}

func (s *Store) currentQueryBindings() map[string]currentQueryBinding {
	kinds := model.Kinds()
	bindings := make(map[string]currentQueryBinding, len(kinds))
	for _, kind := range kinds {
		binding := s.queryMetadataBindingName(kind)
		bindings[string(queryMetadataAtom(binding))] = currentQueryBinding{kind: kind, binding: binding}
	}
	return bindings
}

func queryBindingAtHead(tx *bolt.Tx, kind model.Kind, binding string, head model.SHA) bool {
	if kind != model.KindAnswer {
		return true
	}
	root, err := managedRoot(tx)
	if err != nil {
		return false
	}
	return model.SHA(root.Get(querySourceKey(binding))) == head
}

func (s *Store) readSettledActiveGenerations() (head model.SHA, settled map[string]uint64) {
	db, err := s.openManaged(true)
	if err != nil {
		return "", nil
	}
	defer func() { _ = db.Close() }()
	currentBindings := s.currentQueryBindings()
	_ = db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil || root.Get(managedPendingKey) != nil {
			return nil
		}
		head = model.SHA(root.Get(sourceHeadKey))
		if head == "" {
			return nil
		}
		generations := tx.Bucket(queryGenerationsBucket)
		if generations == nil {
			return nil
		}
		for atom, info := range currentBindings {
			if !queryBindingAtHead(tx, info.kind, info.binding, head) {
				continue
			}
			binding := generations.Bucket([]byte(atom))
			if binding == nil || binding.Get(queryActiveRoot) == nil || binding.Get(queryCurrentRoot) == nil {
				continue
			}
			active, err := readQueryGeneration(binding, queryActiveRoot)
			if err != nil {
				continue
			}
			current, err := readQueryGeneration(binding, queryCurrentRoot)
			if err != nil || active != current {
				continue
			}
			if settled == nil {
				settled = make(map[string]uint64)
			}
			settled[atom] = active.Number
		}
		return nil
	})
	return head, settled
}

func (s *Store) preserveActiveQueryGenerations(ctx context.Context, destination *bolt.Tx, settled map[string]uint64, sameBase bool) (err error) {
	db, err := s.openManaged(true)
	if errors.Is(err, managed.ErrReindex) {
		return nil
	} else if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	currentBindings := s.currentQueryBindings()
	destRoot, err := managedRoot(destination)
	if err != nil {
		return err
	}
	destHead := model.SHA(destRoot.Get(sourceHeadKey))
	return db.View(func(source *bolt.Tx) error {
		old := source.Bucket(queryGenerationsBucket)
		if old == nil {
			return nil
		}
		oldRoot, err := managedRoot(source)
		if err != nil {
			return err
		}
		oldHead := model.SHA(oldRoot.Get(sourceHeadKey))
		oldClean := oldRoot.Get(managedPendingKey) == nil
		next := destination.Bucket(queryGenerationsBucket)
		return old.ForEach(func(key, _ []byte) error {
			info, ok := currentBindings[string(key)]
			if !ok {
				return nil
			}
			binding := old.Bucket(key)
			if binding.Get(queryActiveRoot) == nil {
				return nil
			}
			active, err := readQueryGeneration(binding, queryActiveRoot)
			if err != nil {
				return err
			}
			if sameBase && settled != nil {
				if gen, ok := settled[string(key)]; ok && active.Number == gen {
					return nil
				}
			}
			if sameBase && oldClean && oldHead != "" && oldHead == destHead && binding.Get(queryCurrentRoot) != nil && queryBindingAtHead(source, info.kind, info.binding, oldHead) {
				current, err := readQueryGeneration(binding, queryCurrentRoot)
				if err != nil {
					return err
				}
				if active == current {
					if target := next.Bucket(key); target != nil && target.Get(queryCurrentRoot) != nil {
						if err := target.Put(queryActiveRoot, bytes.Clone(target.Get(queryCurrentRoot))); err != nil {
							return err
						}
						targetCurrent, err := readQueryGeneration(target, queryCurrentRoot)
						if err != nil {
							return err
						}
						return pruneQueryVersions(ctx, target.Bucket(queryVersionsBucket), target.Bucket(queryDeathsBucket), targetCurrent.Number)
					}
				}
			}
			target, err := next.CreateBucketIfNotExists(bytes.Clone(key))
			if err != nil {
				return err
			}
			versions, err := target.CreateBucketIfNotExists(queryVersionsBucket)
			if err != nil {
				return err
			}
			deaths, err := target.CreateBucketIfNotExists(queryDeathsBucket)
			if err != nil {
				return err
			}
			retained := &retainedQuery{versions: binding.Bucket(queryVersionsBucket), generation: active}
			writes, _ := ctx.Value(managedRowWriteWorkKey{}).(*atomic.Int64)
			if err := retained.each(func(key, value []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if writes != nil {
					writes.Add(1)
				}
				return preserveQueryVersion(versions, deaths, key, value)
			}); err != nil {
				return err
			}
			if target.Get(queryCurrentRoot) == nil {
				if err := putQueryGeneration(target, queryCurrentRoot, queryGeneration{Number: preservedQueryGeneration + 1}); err != nil {
					return err
				}
			}
			return putQueryGeneration(target, queryActiveRoot, queryGeneration{Number: preservedQueryGeneration, Rows: active.Rows})
		})
	})
}

func preserveQueryVersion(versions, deaths *bolt.Bucket, key, value []byte) error {
	list, err := decodeQueryVersions(versions.Get(key))
	if err != nil {
		return err
	}
	list = append([]queryVersion{{born: preservedQueryGeneration, died: preservedQueryGeneration + 1, value: value}}, list...)
	if err := deaths.Put(queryDeathKey(preservedQueryGeneration+1, key), nil); err != nil {
		return err
	}
	return versions.Put(bytes.Clone(key), encodeQueryVersions(list))
}
