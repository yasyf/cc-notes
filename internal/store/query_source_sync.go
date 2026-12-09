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
	"github.com/yasyf/cc-notes/internal/sourceview"
	"github.com/yasyf/cc-notes/model"
)

type answerSourceState int

const (
	answerSourceSynced answerSourceState = iota
	answerSourceMissingBinding
	answerSourceStale
)

func querySourceKey(binding string) []byte {
	return []byte("query-source/" + binding)
}

func (q queryMetadataSource) answerSourceState(tx *bolt.Tx) (answerSourceState, error) {
	if q.kind != model.KindAnswer {
		return answerSourceSynced, nil
	}
	root, err := managedRoot(tx)
	if err != nil {
		return answerSourceSynced, err
	}
	token := model.SHA(root.Get(querySourceKey(q.binding)))
	if token == "" {
		prefix := []byte(refs.Root(model.KindAnswer))
		first, _ := root.Bucket([]byte("refs")).Cursor().Seek(prefix)
		if !bytes.HasPrefix(first, prefix) {
			return answerSourceSynced, nil
		}
		return answerSourceMissingBinding, nil
	}
	after, err := sourceRevision(tx, "")
	if err != nil {
		return answerSourceSynced, err
	}
	if token == after.Token {
		return answerSourceSynced, nil
	}
	return answerSourceStale, nil
}

func (q queryMetadataSource) rebuildMissingBinding(ctx context.Context) (rebuilt bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := q.store.CheckRecords(); err != nil {
		return false, err
	}
	rebuild, err := managed.TryLockRebuild(q.store.recordsCommonDir)
	if err != nil || rebuild == nil {
		return false, err
	}
	defer func() { err = errors.Join(err, rebuild.Close()) }()
	var missing bool
	if err := q.store.managedView(ctx, func(tx *bolt.Tx) error {
		state, err := q.answerSourceState(tx)
		if err != nil {
			return err
		}
		missing = state == answerSourceMissingBinding
		return nil
	}); err != nil {
		return false, err
	}
	if !missing {
		return true, nil
	}
	if err := q.store.rebuildAuthority(ctx, nil); err != nil {
		return false, err
	}
	return true, nil
}

func (q queryMetadataSource) synchronizeSource(ctx context.Context, tx *bolt.Tx) error {
	root, err := managedRoot(tx)
	if err != nil {
		return err
	}
	key := querySourceKey(q.binding)
	token := model.SHA(root.Get(key))
	after, err := sourceRevision(tx, "")
	if err != nil || token == "" || token == after.Token {
		return err
	}
	before, err := sourceRevision(tx, token)
	if err != nil {
		return err
	}
	batch := make(queryGenerationBatch)
	var updates []gitcmd.RefUpdate
	err = q.store.Repo.SourceObjects(ctx, func(scope *gitobj.SourceObjects) error {
		return sourcegraph.New(scope).Diff(before.EntityRoot, after.EntityRoot, func(change sourcegraph.Change) error {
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
			if !change.AfterExists {
				return batch.deleteMetadata(tx, q.binding, parsed.ID)
			}
			var entity sourceview.Entity
			if err := json.Unmarshal(change.After, &entity); err != nil {
				return err
			}
			if tips := queryMetadataKindTips(tx, q.binding, q.kind); tips != nil {
				if tip := tips.Get([]byte(parsed.ID)); len(tip) > 0 && model.SHA(tip[1:]) == entity.Tip {
					return nil
				}
			}
			updates = append(updates, gitcmd.RefUpdate{Ref: change.Key, New: entity.Tip})
			return nil
		})
	})
	if err != nil {
		return err
	}
	rows, err := q.store.managedRows(ctx, updates, nil, nil)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := batch.replaceMetadata(tx, row); err != nil {
			return err
		}
	}
	if err := batch.flush(ctx, tx); err != nil {
		return err
	}
	return root.Put(key, []byte(after.Token))
}
