package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/sourcegraph"
	"github.com/yasyf/cc-notes/internal/sourceindex"
	"github.com/yasyf/cc-notes/internal/sourceview"
	"github.com/yasyf/cc-notes/model"
)

type sourceSyncHookKey struct{}

type sourceSyncHooks struct {
	afterFold  func()
	beforeSwap func()
	afterSwap  func()
}

type sourceSyncSnapshot struct {
	token        model.SHA
	before       sourceindex.Revision
	after        sourceindex.Revision
	existingTips map[model.EntityID]model.SHA
}

type sourceSyncBuild struct {
	deletes []model.EntityID
	rows    []queryMetadata
}

func querySourceKey(binding string) []byte {
	return []byte("query-source/" + binding)
}

func (q queryMetadataSource) sourceSynchronized(tx *bolt.Tx) (bool, error) {
	if q.kind != model.KindAnswer {
		return true, nil
	}
	root, err := managedRoot(tx)
	if err != nil {
		return false, err
	}
	token := model.SHA(root.Get(querySourceKey(q.binding)))
	if token == "" {
		prefix := []byte(refs.Root(model.KindAnswer))
		first, _ := root.Bucket([]byte("refs")).Cursor().Seek(prefix)
		if !bytes.HasPrefix(first, prefix) {
			return true, nil
		}
	}
	after, err := sourceRevision(tx, "")
	if err != nil {
		return false, err
	}
	return token == after.Token, nil
}

func (q queryMetadataSource) syncSource(ctx context.Context) (err error) {
	if q.kind != model.KindAnswer {
		return nil
	}
	rebuild, err := managed.WaitRebuild(ctx, q.store.recordsCommonDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rebuild.Close()) }()
	snapshot, needed, err := q.snapshotSourceSync(ctx)
	if err != nil || !needed {
		return err
	}
	built, err := q.buildSourceSync(ctx, snapshot)
	if err != nil {
		return err
	}
	return q.swapSourceSync(ctx, snapshot, built)
}

func (q queryMetadataSource) snapshotSourceSync(ctx context.Context) (sourceSyncSnapshot, bool, error) {
	var snapshot sourceSyncSnapshot
	needed := false
	err := q.store.managedView(ctx, func(tx *bolt.Tx) error {
		if queryMetadataBinding(tx, q.binding) != nil {
			if err := validateQueryMetadataBinding(tx, q); err != nil {
				return err
			}
		}
		synchronized, err := q.sourceSynchronized(tx)
		if err != nil || synchronized {
			return err
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		snapshot.token = model.SHA(root.Get(querySourceKey(q.binding)))
		if snapshot.token != "" {
			snapshot.before, err = sourceRevision(tx, snapshot.token)
			if err != nil {
				return err
			}
		}
		snapshot.after, err = sourceRevision(tx, "")
		if err != nil {
			return err
		}
		if tips := queryMetadataKindTips(tx, q.binding, q.kind); tips != nil {
			snapshot.existingTips = make(map[model.EntityID]model.SHA)
			cursor := tips.Cursor()
			for k, v := cursor.First(); k != nil; k, v = cursor.Next() {
				if err := ctx.Err(); err != nil {
					return err
				}
				if len(v) > 0 {
					snapshot.existingTips[model.EntityID(k)] = model.SHA(v[1:])
				}
			}
		}
		needed = true
		return nil
	})
	return snapshot, needed, err
}

func (q queryMetadataSource) buildSourceSync(ctx context.Context, snapshot sourceSyncSnapshot) (sourceSyncBuild, error) {
	deletes, updates, _, err := q.diffSourceEntities(ctx, snapshot.before.EntityRoot, snapshot.after.EntityRoot, func(id model.EntityID, tip model.SHA) bool {
		return snapshot.existingTips[id] == tip
	})
	if err != nil {
		return sourceSyncBuild{}, err
	}
	publications := newFoldPublicationBatch(ctx, q.store.cache)
	defer publications.discard()
	rows, err := q.store.managedRows(ctx, updates, nil, publications)
	if err != nil {
		return sourceSyncBuild{}, err
	}
	publications.flush()
	if hooks, ok := ctx.Value(sourceSyncHookKey{}).(*sourceSyncHooks); ok && hooks.afterFold != nil {
		hooks.afterFold()
	}
	return sourceSyncBuild{deletes: deletes, rows: rows}, nil
}

func (q queryMetadataSource) swapSourceSync(ctx context.Context, snapshot sourceSyncSnapshot, built sourceSyncBuild) error {
	return q.store.withManagedExclusive(ctx, func(db *bolt.DB) error {
		if hooks, ok := ctx.Value(sourceSyncHookKey{}).(*sourceSyncHooks); ok && hooks.beforeSwap != nil {
			hooks.beforeSwap()
		}
		defer func() {
			if hooks, ok := ctx.Value(sourceSyncHookKey{}).(*sourceSyncHooks); ok && hooks.afterSwap != nil {
				hooks.afterSwap()
			}
		}()
		var (
			needed       bool
			useBuilt     bool
			currentRev   sourceindex.Revision
			deltaDeletes []model.EntityID
			deltaUpdates []gitcmd.RefUpdate
			deltaIDs     map[model.EntityID]bool
		)
		if err := db.View(func(tx *bolt.Tx) error {
			if queryMetadataBinding(tx, q.binding) != nil {
				if err := validateQueryMetadataBinding(tx, q); err != nil {
					return err
				}
			}
			synchronized, err := q.sourceSynchronized(tx)
			if err != nil || synchronized {
				return err
			}
			root, err := managedRoot(tx)
			if err != nil {
				return err
			}
			currentToken := model.SHA(root.Get(querySourceKey(q.binding)))
			currentRev, err = sourceRevision(tx, "")
			if err != nil {
				return err
			}
			var diffBefore model.SHA
			if currentToken == snapshot.token {
				useBuilt = true
				diffBefore = snapshot.after.EntityRoot
			} else if currentToken != "" {
				rev, err := sourceRevision(tx, currentToken)
				if err != nil {
					return err
				}
				diffBefore = rev.EntityRoot
			}
			needed = true
			deltaDeletes, deltaUpdates, deltaIDs, err = q.diffSourceEntities(ctx, diffBefore, currentRev.EntityRoot, func(id model.EntityID, tip model.SHA) bool {
				return queryMetadataHasTip(tx, q.binding, q.kind, id, tip)
			})
			return err
		}); err != nil || !needed {
			return err
		}
		var deltaRows []queryMetadata
		if len(deltaUpdates) > 0 {
			publications := newFoldPublicationBatch(ctx, q.store.cache)
			defer publications.discard()
			var err error
			deltaRows, err = q.store.managedRows(ctx, deltaUpdates, nil, publications)
			if err != nil {
				return err
			}
			publications.flush()
		}
		return db.Update(func(tx *bolt.Tx) error {
			batch := make(queryGenerationBatch)
			if useBuilt {
				for _, id := range built.deletes {
					if deltaIDs[id] {
						continue
					}
					if queryMetadataHasRow(tx, q.binding, id) {
						if err := batch.deleteMetadata(tx, q.binding, id); err != nil {
							return err
						}
					}
				}
				for _, row := range built.rows {
					if deltaIDs[row.ID] || queryMetadataHasTip(tx, q.binding, q.kind, row.ID, row.Tip) {
						continue
					}
					if err := batch.replaceMetadata(tx, row); err != nil {
						return err
					}
				}
			}
			for _, id := range deltaDeletes {
				if queryMetadataHasRow(tx, q.binding, id) {
					if err := batch.deleteMetadata(tx, q.binding, id); err != nil {
						return err
					}
				}
			}
			for _, row := range deltaRows {
				if err := batch.replaceMetadata(tx, row); err != nil {
					return err
				}
			}
			if err := batch.flush(ctx, tx); err != nil {
				return err
			}
			root, err := managedRoot(tx)
			if err != nil {
				return err
			}
			if err := root.Put(querySourceKey(q.binding), []byte(currentRev.Token)); err != nil {
				return err
			}
			if bucket := queryGenerationBinding(tx, q.binding); bucket != nil && bucket.Get(queryActiveRoot) == nil && bucket.Get(queryCurrentRoot) != nil {
				return bucket.Put(queryActiveRoot, bytes.Clone(bucket.Get(queryCurrentRoot)))
			}
			return nil
		})
	})
}

func (q queryMetadataSource) diffSourceEntities(ctx context.Context, beforeRoot, afterRoot model.SHA, hasTip func(model.EntityID, model.SHA) bool) (deletes []model.EntityID, updates []gitcmd.RefUpdate, changed map[model.EntityID]bool, err error) {
	if beforeRoot == afterRoot {
		return nil, nil, nil, nil
	}
	changed = make(map[model.EntityID]bool)
	err = q.store.Repo.SourceObjects(ctx, func(scope *gitobj.SourceObjects) error {
		index := sourcegraph.New(scope)
		if beforeRoot == "" {
			return index.Prefix(afterRoot, refs.Root(q.kind), func(entry sourcegraph.Entry) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				parsed, err := refs.Parse(entry.Key)
				if err != nil {
					return err
				}
				if parsed.Kind != q.kind {
					return nil
				}
				changed[parsed.ID] = true
				var entity sourceview.Entity
				if err := json.Unmarshal(entry.Value, &entity); err != nil {
					return err
				}
				if hasTip(parsed.ID, entity.Tip) {
					return nil
				}
				updates = append(updates, gitcmd.RefUpdate{Ref: entry.Key, New: entity.Tip})
				return nil
			})
		}
		return index.Diff(beforeRoot, afterRoot, func(change sourcegraph.Change) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			parsed, err := refs.Parse(change.Key)
			if err != nil {
				return err
			}
			if parsed.Kind != q.kind {
				return nil
			}
			changed[parsed.ID] = true
			if !change.AfterExists {
				deletes = append(deletes, parsed.ID)
				return nil
			}
			var entity sourceview.Entity
			if err := json.Unmarshal(change.After, &entity); err != nil {
				return err
			}
			if hasTip(parsed.ID, entity.Tip) {
				return nil
			}
			updates = append(updates, gitcmd.RefUpdate{Ref: change.Key, New: entity.Tip})
			return nil
		})
	})
	return deletes, updates, changed, err
}

func queryMetadataHasTip(tx *bolt.Tx, binding string, kind model.Kind, id model.EntityID, expected model.SHA) bool {
	tips := queryMetadataKindTips(tx, binding, kind)
	if tips == nil {
		return false
	}
	tip := tips.Get([]byte(id))
	return len(tip) > 0 && model.SHA(tip[1:]) == expected
}

func queryMetadataHasRow(tx *bolt.Tx, binding string, id model.EntityID) bool {
	bucket := queryMetadataBinding(tx, binding)
	if bucket == nil {
		return false
	}
	rows := bucket.Bucket(queryMetadataRowsBucket)
	return rows != nil && rows.Get([]byte(id)) != nil
}
