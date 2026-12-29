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

func queryBindingAtHead(tx *bolt.Tx, kind model.Kind, binding string, token []byte) bool {
	if kind != model.KindAnswer {
		return true
	}
	root, err := managedRoot(tx)
	if err != nil {
		return false
	}
	return bytes.Equal(root.Get(querySourceKey(binding)), token)
}

func (s *Store) prepareReindexLiveState(entities map[string]model.SHA) (seq uint64, hasAuthority, matchesAuthority bool, settled map[string]uint64, err error) {
	db, err := s.openManaged(false)
	if errors.Is(err, managed.ErrReindex) {
		return 0, false, false, nil, nil
	}
	if err != nil {
		return 0, false, false, nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	currentBindings := s.currentQueryBindings()
	err = db.Update(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if errors.Is(err, managed.ErrReindex) {
			return nil
		}
		if err != nil {
			return err
		}
		if root.Get(managedPendingKey) != nil {
			return nil
		}
		hasAuthority = true
		seq = root.Sequence()
		matches := true
		count := 0
		if err := root.Bucket([]byte("refs")).ForEach(func(k, v []byte) error {
			count++
			if tip, ok := entities[string(k)]; !ok || string(tip) != string(v) {
				matches = false
			}
			return nil
		}); err != nil {
			return err
		}
		matchesAuthority = matches && count == len(entities)
		if matchesAuthority {
			token := root.Get(sourceHeadKey)
			if generations := tx.Bucket(queryGenerationsBucket); generations != nil {
				for atom, info := range currentBindings {
					if !queryBindingAtHead(tx, info.kind, info.binding, token) {
						continue
					}
					binding := generations.Bucket([]byte(atom))
					if binding == nil || binding.Get(queryActiveRoot) == nil || binding.Get(queryCurrentRoot) == nil {
						continue
					}
					active, err := readQueryGeneration(binding, queryActiveRoot)
					if err != nil {
						return err
					}
					current, err := readQueryGeneration(binding, queryCurrentRoot)
					if err != nil {
						return err
					}
					if active != current {
						continue
					}
					if settled == nil {
						settled = make(map[string]uint64)
					}
					settled[atom] = active.Number
				}
			}
		}
		if root.Bucket(managedRebuildDeltaBucket) != nil {
			if err := root.DeleteBucket(managedRebuildDeltaBucket); err != nil {
				return err
			}
		}
		_, err = root.CreateBucket(managedRebuildDeltaBucket)
		return err
	})
	return seq, hasAuthority, matchesAuthority, settled, err
}

func (s *Store) preserveActiveQueryGenerations(ctx context.Context, destination *bolt.Tx, settled map[string]uint64, sameBase, sameCurrent bool) (err error) {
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
		oldToken := oldRoot.Get(sourceHeadKey)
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
			if sameBase && sameCurrent && oldClean && oldHead == destHead && binding.Get(queryCurrentRoot) != nil && queryBindingAtHead(source, info.kind, info.binding, oldToken) {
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
