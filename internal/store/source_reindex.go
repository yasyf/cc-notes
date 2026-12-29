package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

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

var (
	managedReindexReady   = []byte("replace-ready")
	managedReindexIntent  = []byte("replace-intent")
	managedReindexBase    = []byte("replace-base")
	managedReindexSettled = []byte("replace-settled")
)

type rebuildHookKey struct{}

type rebuildHooks struct {
	onRebuild  func()
	afterBuild func()
	beforeSwap func()
	afterSwap  func()
}

type reindexSnapshot struct {
	entities         map[string]model.SHA
	source           map[string]model.SHA
	authoritySeq     uint64
	hasAuthority     bool
	matchesAuthority bool
	settledActive    map[string]uint64
}

type reindexBase struct {
	SourceHead       model.SHA `json:"source_head,omitempty"`
	AuthoritySeq     uint64    `json:"authority_seq,omitempty"`
	HasAuthority     bool      `json:"has_authority,omitempty"`
	MatchesAuthority bool      `json:"matches_authority,omitempty"`
}

// Reindex explicitly imports current entities and known historical source receipts.
func (s *Store) Reindex(ctx context.Context) error { return s.ReindexWithSourcePolicy(ctx, nil) }

// ReindexWithSourcePolicy authenticates legacy Applied projection bytes before publication.
func (s *Store) ReindexWithSourcePolicy(ctx context.Context, policy sourceindex.ImportPolicy) (err error) {
	if err := s.CheckRecords(); err != nil {
		return err
	}
	rebuild, err := managed.LockRebuild(ctx, s.recordsCommonDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rebuild.Close()) }()
	return s.rebuildAuthority(ctx, policy)
}

// AuthorityExists reports whether this store's managed authority is present.
func (s *Store) AuthorityExists() bool { return managed.Exists(s.recordsCommonDir) }

// AuthorityImportLog names the file a background import writes its output to.
func (s *Store) AuthorityImportLog() (string, error) {
	path := managed.Path(s.recordsCommonDir) + ".import.log"
	return path, os.MkdirAll(filepath.Dir(path), 0o750)
}

// ReindexIfMissing imports current entities when no authority exists, copying
// the previous format's authority when one is present, first waiting out any
// rebuild already running, so it returns only once the authority exists or the
// import failed.
func (s *Store) ReindexIfMissing(ctx context.Context) (err error) {
	if err := s.CheckRecords(); err != nil {
		return err
	}
	rebuild, err := managed.AwaitRebuild(ctx, s.recordsCommonDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rebuild.Close()) }()
	if s.AuthorityExists() {
		return nil
	}
	if _, err := os.Stat(managed.LegacyPath(s.recordsCommonDir)); err == nil {
		return s.importLegacyAuthority(ctx)
	}
	return s.rebuildAuthority(ctx, nil)
}

func (s *Store) rebuildAuthority(ctx context.Context, policy sourceindex.ImportPolicy) (err error) {
	hooks, _ := ctx.Value(rebuildHookKey{}).(*rebuildHooks)
	if hooks != nil && hooks.onRebuild != nil {
		hooks.onRebuild()
	}
	snapshot, finished, err := s.snapshotReindex(ctx)
	if err != nil || finished {
		return err
	}
	if err := s.buildReindex(ctx, snapshot, policy); err != nil {
		return err
	}
	if hooks != nil && hooks.afterBuild != nil {
		hooks.afterBuild()
	}
	lock, err := managed.Lock(ctx, s.recordsCommonDir, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if hooks != nil && hooks.beforeSwap != nil {
		hooks.beforeSwap()
	}
	defer func() {
		if hooks != nil && hooks.afterSwap != nil {
			hooks.afterSwap()
		}
	}()
	return s.swapReindex(ctx, lock)
}

func (s *Store) snapshotReindex(ctx context.Context) (snapshot reindexSnapshot, finished bool, err error) {
	lock, err := managed.Lock(ctx, s.recordsCommonDir, true)
	if err != nil {
		return snapshot, false, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if ready, err := s.reindexReady(); err != nil {
		return snapshot, false, err
	} else if ready {
		return snapshot, true, s.finishReindex(ctx, lock)
	}
	snapshot, err = s.readReindexSnapshot(ctx)
	if err != nil {
		return snapshot, false, err
	}
	snapshot.authoritySeq, snapshot.hasAuthority, snapshot.matchesAuthority, snapshot.settledActive, err = s.prepareReindexLiveState(snapshot.entities)
	if err != nil {
		return snapshot, false, err
	}
	return snapshot, false, nil
}

func (s *Store) readReindexSnapshot(ctx context.Context) (reindexSnapshot, error) {
	entities, err := s.Repo.ListPrefix(ctx, refs.Namespace)
	if err != nil {
		return reindexSnapshot{}, err
	}
	source := make(map[string]model.SHA)
	for _, prefix := range []string{sourceindex.OperationPrefix, sourceindex.OperationPinPrefix} {
		listed, err := s.Repo.ListPrefix(ctx, prefix)
		if err != nil {
			return reindexSnapshot{}, err
		}
		maps.Copy(source, listed)
	}
	for _, ref := range []string{sourceindex.Ref, sourceindex.CatalogRef, sourceindex.LiveRef, sourceindex.LegacyRef} {
		tip, err := s.sourceRefTip(ctx, ref)
		if err != nil {
			return reindexSnapshot{}, err
		}
		if tip != "" {
			source[ref] = tip
		}
	}
	return reindexSnapshot{entities: entities, source: source}, nil
}

func (s *Store) swapReindex(ctx context.Context, lock *os.File) error {
	building := s.reindexBuildingPath()
	staging := managed.Path(s.recordsCommonDir) + ".reindex"
	if err := os.Rename(building, staging); err != nil {
		return err
	}
	if err := syncManagedDirectory(staging); err != nil {
		return err
	}
	return s.finishReindex(ctx, lock)
}

func (s *Store) buildReindex(ctx context.Context, snapshot reindexSnapshot, policy sourceindex.ImportPolicy) (err error) {
	tips := snapshot.entities
	updates := make([]gitcmd.RefUpdate, 0, len(tips))
	for ref, tip := range tips {
		updates = append(updates, gitcmd.RefUpdate{Ref: ref, New: tip})
	}
	slices.SortFunc(updates, func(a, b gitcmd.RefUpdate) int { return bytes.Compare([]byte(a.Ref), []byte(b.Ref)) })
	publications := newFoldPublicationBatch(ctx, s.cache)
	defer publications.discard()
	imported, err := s.importSourceMetadata(ctx, publications, snapshot)
	if err != nil {
		return err
	}
	building := s.reindexBuildingPath()
	if err := os.Remove(building); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := bolt.Open(building, 0o600, &bolt.Options{PageSize: managed.PageSize, NoSync: true})
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, db.Close())
		}
	}()
	if err := db.Update(func(tx *bolt.Tx) error {
		root, err := tx.CreateBucket([]byte(managed.Format))
		if err != nil {
			return err
		}
		if _, err := root.CreateBucket([]byte("refs")); err != nil {
			return err
		}
		if _, err := tx.CreateBucket([]byte(managed.QueryGenerations)); err != nil {
			return err
		}
		return applySource(tx, &sourcePublication{})
	}); err != nil {
		return err
	}
	if err := s.normalizeSourceImport(ctx, db, imported, policy); err != nil {
		return err
	}
	current := imported.revisions[imported.head]
	oldHead := snapshot.source[sourceindex.Ref]
	keepHead := false
	reusePlaceholder := false
	same := false
	if current.Token != "" {
		if !imported.legacy[current.Token] && !current.ProjectionAvailable && current.EntityRoot == "" && current.RetentionRoot == "" && oldHead == current.Token && imported.live == "" {
			reusePlaceholder = true
		} else if current.ProjectionAvailable || imported.legacy[current.Token] || current.EntityRoot != "" {
			same, err = sourceImportsSame(ctx, s, current, tips)
			if err != nil {
				return err
			}
			keepHead = same && !imported.legacy[current.Token] && current.ProjectionAvailable && current.RenderPolicy == sourceview.RenderPolicy
		}
	}
	if !keepHead && !reusePlaceholder {
		var jumps []model.SHA
		if current.Token != "" {
			if err := db.View(func(tx *bolt.Tx) error {
				var err error
				jumps, err = sourceJumps(tx, current)
				return err
			}); err != nil {
				return err
			}
		}
		current, err = s.writeDeferredSourceRevision(ctx, current, jumps, current.Token != "" && !same, false)
		if err != nil {
			return err
		}
	}
	rows := make([]queryMetadata, 0, len(updates))
	missing := make([]gitcmd.RefUpdate, 0, len(updates))
	for _, update := range updates {
		if row, found := imported.rows[update.Ref]; found {
			rows = append(rows, row)
		} else {
			missing = append(missing, update)
		}
	}
	publications.flush()
	loadedRows, err := s.managedRows(ctx, missing, nil, publications)
	if err != nil {
		return err
	}
	rows = append(rows, loadedRows...)
	publications.flush()
	sourceUpdates := slices.Clone(imported.proofUpdates)
	if len(imported.revisions) > 0 {
		catalog, err := s.writeSourceCatalog(ctx, imported)
		if err != nil {
			return err
		}
		if imported.catalog != catalog {
			sourceUpdates = append(sourceUpdates, gitcmd.RefUpdate{Ref: sourceindex.CatalogRef, Old: imported.catalog, New: catalog})
		}
	}
	base, err := json.Marshal(reindexBase{
		SourceHead:       oldHead,
		AuthoritySeq:     snapshot.authoritySeq,
		HasAuthority:     snapshot.hasAuthority,
		MatchesAuthority: snapshot.matchesAuthority,
	})
	if err != nil {
		return err
	}
	if oldHead != current.Token {
		sourceUpdates = append(sourceUpdates, gitcmd.RefUpdate{Ref: sourceindex.Ref, Old: oldHead, New: current.Token})
	}
	if imported.live != current.RetentionRoot {
		sourceUpdates = append(sourceUpdates, gitcmd.RefUpdate{Ref: sourceindex.LiveRef, Old: imported.live, New: current.RetentionRoot})
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := s.applyManaged(ctx, tx, managedIntent{Updates: updates, Rows: rows, Source: &sourcePublication{Revision: &current}}); err != nil {
			return err
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		if err := root.Put(querySourceKey(s.queryMetadataBindingName(model.KindAnswer)), []byte(current.Token)); err != nil {
			return err
		}
		if err := root.Put(managedReindexBase, base); err != nil {
			return err
		}
		if snapshot.hasAuthority && snapshot.matchesAuthority && len(snapshot.settledActive) > 0 {
			generations := tx.Bucket(queryGenerationsBucket)
			applied := make(map[string]uint64, len(snapshot.settledActive))
			for atom, gen := range snapshot.settledActive {
				target := generations.Bucket([]byte(atom))
				if target == nil || target.Get(queryCurrentRoot) == nil {
					continue
				}
				if err := target.Put(queryActiveRoot, bytes.Clone(target.Get(queryCurrentRoot))); err != nil {
					return err
				}
				applied[atom] = gen
			}
			if len(applied) > 0 {
				settledData, err := json.Marshal(applied)
				if err != nil {
					return err
				}
				if err := root.Put(managedReindexSettled, settledData); err != nil {
					return err
				}
			}
		}
		if len(sourceUpdates) > 0 {
			before := make([]model.SHA, len(sourceUpdates))
			for i, update := range sourceUpdates {
				before[i] = update.Old
			}
			data, err := json.Marshal(managedIntent{Updates: sourceUpdates, Before: before})
			if err != nil {
				return err
			}
			if err := root.Put(managedPendingKey, data); err != nil {
				return err
			}
			if err := root.Put(managedReindexIntent, data); err != nil {
				return err
			}
		}
		return root.Put(managedReindexReady, []byte("1"))
	}); err != nil {
		return err
	}
	if err := db.Sync(); err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	closed = true
	return syncManagedDirectory(building)
}

func (s *Store) reindexBuildingPath() string {
	return managed.Path(s.recordsCommonDir) + ".reindex-building"
}

func (s *Store) sourceRefTip(ctx context.Context, ref string) (model.SHA, error) {
	tip, err := s.Repo.Tip(ctx, ref)
	if errors.Is(err, gitobj.ErrRefNotFound) {
		return "", nil
	}
	return tip, err
}

func (s *Store) reindexReady() (ready bool, err error) {
	path := managed.Path(s.recordsCommonDir) + ".reindex"
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true})
	if err != nil {
		return false, err
	}
	err = db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(managed.Format))
		if root != nil {
			ready = bytes.Equal(root.Get(managedReindexReady), []byte("1"))
		}
		return nil
	})
	err = errors.Join(err, db.Close())
	if err != nil {
		return false, fmt.Errorf("prepared source import %s: %w", path, errors.Join(managed.ErrReindex, err))
	}
	if !ready {
		return false, fmt.Errorf("prepared source import has no durable ready marker: %s: %w", path, managed.ErrReindex)
	}
	return true, nil
}

func (s *Store) finishReindex(ctx context.Context, lock *os.File) (err error) {
	var published bool
	var publishedUpdates []gitcmd.RefUpdate
	defer func() {
		if published && err != nil {
			err = publicationFailure(publishedUpdates, err)
		}
	}()
	defer func() { err = errors.Join(err, s.Repo.ReleaseHeldPacks()) }()

	path := managed.Path(s.recordsCommonDir)
	staging := path + ".reindex"
	db, err := bolt.Open(staging, 0o600, nil)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, db.Close())
		}
	}()
	if err := s.catchUpReindex(ctx, db); err != nil {
		return err
	}
	var intent managedIntent
	if err := db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		if !bytes.Equal(root.Get(managedReindexReady), []byte("1")) {
			return managed.ErrReindex
		}
		data := root.Get(managedReindexIntent)
		if data == nil {
			return nil
		}
		return json.Unmarshal(data, &intent)
	}); err != nil {
		return err
	}
	if len(intent.Updates) > 0 {
		if len(intent.Before) != len(intent.Updates) {
			return managed.ErrReindex
		}
		unchanged, applied := true, true
		for i, update := range intent.Updates {
			tip, err := s.sourceRefTip(ctx, update.Ref)
			if err != nil {
				return err
			}
			unchanged = unchanged && tip == intent.Before[i]
			applied = applied && tip == update.New
		}
		if !applied && !unchanged {
			return fmt.Errorf("staged source import refs differ: %w", managed.ErrReindex)
		}
		published = applied
		publishedUpdates = intent.Updates
		if unchanged && !applied {
			if err := s.CheckRecords(); err != nil {
				return err
			}
			if err := s.RecordsGit.Holding(lock).UpdateRefs(ctx, intent.Updates); err != nil {
				return err
			}
			published = true
		}
		if _, err := s.recoverPending(context.WithoutCancel(ctx), db); err != nil {
			return err
		}
	}
	if err := s.CheckRecords(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	newAnswers, stagingOwed, err := readAnswerState(db)
	if err != nil {
		return err
	}
	oldAnswers, oldOwed, knownOld, err := existingAnswerState(path)
	if err != nil {
		return err
	}
	needStamp := !knownOld || oldOwed || stagingOwed || !maps.Equal(oldAnswers, newAnswers)
	if needStamp && !stagingOwed {
		if err := db.Update(func(tx *bolt.Tx) error {
			root, err := managedRoot(tx)
			if err != nil {
				return err
			}
			return root.Put(managedAnswersStampOwedKey, []byte("1"))
		}); err != nil {
			return err
		}
	}
	if err := db.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(staging, path); err != nil {
		return err
	}
	if err := syncManagedDirectory(path); err != nil {
		return err
	}
	if needStamp {
		return s.flushAnswersStampAtPath(context.WithoutCancel(ctx))
	}
	return nil
}

func readAnswerState(db *bolt.DB) (map[string]model.SHA, bool, error) {
	tips := make(map[string]model.SHA)
	var owed bool
	err := db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		owed = root.Get(managedAnswersStampOwedKey) != nil
		cursor := root.Bucket([]byte("refs")).Cursor()
		prefix := []byte(refs.Root(model.KindAnswer))
		for key, value := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, value = cursor.Next() {
			tips[string(key)] = model.SHA(value)
		}
		return nil
	})
	return tips, owed, err
}

func existingAnswerState(path string) (map[string]model.SHA, bool, bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]model.SHA{}, false, true, nil
		}
		return nil, false, false, err
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true})
	if err != nil {
		return nil, false, false, nil
	}
	tips, owed, readErr := readAnswerState(db)
	closeErr := db.Close()
	if readErr != nil || closeErr != nil {
		return nil, false, false, nil
	}
	return tips, owed, true, nil
}

func (s *Store) readReindexLiveDelta(db *bolt.DB, base reindexBase) (updates []gitcmd.RefUpdate, oldHead model.SHA, sameCurrent bool, err error) {
	if !base.HasAuthority {
		return nil, "", false, nil
	}
	liveDB, err := s.openManaged(true)
	if errors.Is(err, managed.ErrReindex) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	defer func() { err = errors.Join(err, liveDB.Close()) }()
	var deltaRefs map[string]model.SHA
	if err := liveDB.View(func(tx *bolt.Tx) error {
		oldRoot, err := managedRoot(tx)
		if err != nil {
			return err
		}
		if oldRoot.Get(managedPendingKey) != nil {
			return nil
		}
		oldHead = model.SHA(oldRoot.Get(sourceHeadKey))
		if oldRoot.Sequence() == base.AuthoritySeq {
			sameCurrent = true
			return nil
		}
		delta := oldRoot.Bucket(managedRebuildDeltaBucket)
		if delta == nil {
			return nil
		}
		liveRefs := oldRoot.Bucket([]byte("refs"))
		deltaRefs = make(map[string]model.SHA)
		if err := delta.ForEach(func(k, _ []byte) error {
			deltaRefs[string(k)] = model.SHA(liveRefs.Get(k))
			return nil
		}); err != nil {
			return err
		}
		sameCurrent = true
		return nil
	}); err != nil {
		return nil, "", false, err
	}
	if len(deltaRefs) == 0 {
		return nil, oldHead, sameCurrent, nil
	}
	updates = make([]gitcmd.RefUpdate, 0, len(deltaRefs))
	if err := db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		destRefs := root.Bucket([]byte("refs"))
		for ref, tip := range deltaRefs {
			destTip := model.SHA(destRefs.Get([]byte(ref)))
			if destTip != tip {
				updates = append(updates, gitcmd.RefUpdate{Ref: ref, Old: destTip, New: tip})
			}
		}
		return nil
	}); err != nil {
		return nil, "", false, err
	}
	return updates, oldHead, sameCurrent, nil
}

func (s *Store) catchUpReindex(ctx context.Context, db *bolt.DB) error {
	head, err := s.sourceRefTip(ctx, sourceindex.Ref)
	if err != nil {
		return err
	}
	var base reindexBase
	var baseRev sourceindex.Revision
	var intent managedIntent
	var settled map[string]uint64
	staged := false
	if err := db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		data := root.Get(managedReindexBase)
		if staged = data != nil; !staged {
			return nil
		}
		if err := json.Unmarshal(data, &base); err != nil {
			return errors.Join(managed.ErrReindex, err)
		}
		if data := root.Get(managedReindexSettled); data != nil {
			if err := json.Unmarshal(data, &settled); err != nil {
				return errors.Join(managed.ErrReindex, err)
			}
		}
		if data := root.Get(managedReindexIntent); data != nil {
			if err := json.Unmarshal(data, &intent); err != nil {
				return err
			}
		}
		if head != base.SourceHead && base.SourceHead != "" {
			baseRev, err = sourceRevisionRaw(tx, base.SourceHead)
			return err
		}
		return nil
	}); err != nil || !staged {
		return err
	}
	deltaUpdates, oldHead, sameCurrent, err := s.readReindexLiveDelta(db, base)
	if err != nil {
		return err
	}
	var chain []sourceindex.Revision
	var operations map[string]sourceindex.Operation
	if head != base.SourceHead {
		var foreign []gitcmd.RefUpdate
		if err := s.Repo.SourceObjects(ctx, func(objects *gitobj.SourceObjects) error {
			var err error
			chain, err = walkSourceRevisionChain(objects, head, baseRev)
			if err != nil {
				return err
			}
			if oldHead == head {
				return nil
			}
			sameCurrent = false
			return sourcegraph.New(objects).Diff(baseRev.EntityRoot, chain[0].EntityRoot, func(change sourcegraph.Change) error {
				var before, after sourceview.Entity
				if change.BeforeExists {
					if err := json.Unmarshal(change.Before, &before); err != nil {
						return err
					}
				}
				if change.AfterExists {
					if err := json.Unmarshal(change.After, &after); err != nil {
						return err
					}
				}
				if before.Tip == after.Tip {
					return nil
				}
				foreign = append(foreign, gitcmd.RefUpdate{Ref: change.Key, Old: before.Tip, New: after.Tip})
				return nil
			})
		}); err != nil {
			return err
		}
		if len(foreign) > 0 {
			seen := make(map[string]struct{}, len(deltaUpdates))
			for _, u := range deltaUpdates {
				seen[u.Ref] = struct{}{}
			}
			var destTips map[string]model.SHA
			if base.SourceHead == "" {
				destTips = make(map[string]model.SHA, len(foreign))
				if err := db.View(func(tx *bolt.Tx) error {
					root, err := managedRoot(tx)
					if err != nil {
						return err
					}
					destRefs := root.Bucket([]byte("refs"))
					for _, u := range foreign {
						destTips[u.Ref] = model.SHA(destRefs.Get([]byte(u.Ref)))
					}
					return nil
				}); err != nil {
					return err
				}
			}
			for _, u := range foreign {
				if _, exists := seen[u.Ref]; exists {
					continue
				}
				if base.SourceHead == "" {
					destTip := destTips[u.Ref]
					if destTip == u.New {
						continue
					}
					if destTip != "" {
						gitTip, err := s.sourceRefTip(ctx, u.Ref)
						if err != nil {
							return err
						}
						if gitTip != u.New {
							continue
						}
					}
				}
				deltaUpdates = append(deltaUpdates, u)
			}
		}
		if operations, err = s.adoptedSourceOperations(ctx, db); err != nil {
			return err
		}
		var kept managedIntent
		for i, update := range intent.Updates {
			if update.Ref != sourceindex.Ref && update.Ref != sourceindex.LiveRef {
				kept.Updates = append(kept.Updates, update)
				kept.Before = append(kept.Before, intent.Before[i])
			}
		}
		intent = kept
	}
	var deltaRows []queryMetadata
	if len(deltaUpdates) > 0 {
		if deltaRows, err = s.managedRows(ctx, deltaUpdates, nil, nil); err != nil {
			return err
		}
	}
	needRebuild := false
	if len(chain) > 0 {
		merged := make(map[string]model.SHA)
		if err := db.View(func(tx *bolt.Tx) error {
			root, err := managedRoot(tx)
			if err != nil {
				return err
			}
			return root.Bucket([]byte("refs")).ForEach(func(k, v []byte) error {
				merged[string(k)] = model.SHA(v)
				return nil
			})
		}); err != nil {
			return err
		}
		for _, u := range deltaUpdates {
			if u.New == "" {
				delete(merged, u.Ref)
			} else {
				merged[u.Ref] = u.New
			}
		}
		same, err := sourceImportsSame(ctx, s, chain[0], merged)
		if err != nil {
			return err
		}
		needRebuild = !same || !chain[0].ProjectionAvailable || chain[0].RenderPolicy != sourceview.RenderPolicy
	}
	return db.Update(func(tx *bolt.Tx) error {
		if len(deltaUpdates) > 0 || len(chain) > 0 {
			if err := s.validateManagedQueryGenerations(tx, deltaUpdates); err != nil {
				return err
			}
			var sourcePub *sourcePublication
			if len(chain) > 0 {
				sourcePub = &sourcePublication{Revision: &chain[0], Revisions: chain[1:]}
			}
			if err := s.applyManaged(ctx, tx, managedIntent{Updates: deltaUpdates, Rows: deltaRows, Source: sourcePub}); err != nil {
				return err
			}
			root, err := managedRoot(tx)
			if err != nil {
				return err
			}
			if needRebuild {
				if err := root.Put(sourceRebuildKey, []byte("1")); err != nil {
					return err
				}
			}
			for id, operation := range operations {
				data, err := json.Marshal(operation)
				if err != nil {
					return err
				}
				if err := root.Bucket(sourceOperationsBucket).Put([]byte(id), data); err != nil {
					return err
				}
			}
		}
		if err := s.preserveActiveQueryGenerations(ctx, tx, settled, base.MatchesAuthority, sameCurrent); err != nil {
			return err
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		if err := errors.Join(root.Delete(managedReindexBase), root.Delete(managedReindexSettled)); err != nil || head == base.SourceHead {
			return err
		}
		if len(intent.Updates) == 0 {
			return errors.Join(root.Delete(managedPendingKey), root.Delete(managedReindexIntent))
		}
		data, err := json.Marshal(intent)
		if err != nil {
			return err
		}
		return errors.Join(root.Put(managedPendingKey, data), root.Put(managedReindexIntent, data))
	})
}

func syncManagedDirectory(path string) error {
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
