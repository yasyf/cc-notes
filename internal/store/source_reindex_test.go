package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/homeguard"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/sourceindex"
	"github.com/yasyf/cc-notes/internal/sourceview"
	"github.com/yasyf/cc-notes/model"
)

func TestSourceReindexCrashHelper(t *testing.T) {
	dir := os.Getenv("CCN_SOURCE_REINDEX_CRASH_DIR")
	if dir == "" {
		t.Skip("reindex crash subprocess")
	}
	phase := os.Getenv("CCN_SOURCE_REINDEX_CRASH_PHASE")
	output := os.Getenv("CCN_SOURCE_REINDEX_CRASH_RESULT")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := managed.Path(s.recordsCommonDir)
	building := path + ".reindex-building"
	if phase == "before-ready" {
		if err := os.WriteFile(building, []byte("interrupted unprepared database"), 0o600); err != nil {
			t.Fatal(err)
		}
		homeguard.ChildExit(93)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(building, data, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(building, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	var previous, current sourceindex.Revision
	if err := db.View(func(tx *bolt.Tx) error {
		var err error
		previous, err = sourceRevision(tx, "")
		if err != nil {
			return err
		}
		current = previous
		current.Token = ""
		current.Predecessor = previous.Token
		current.Height++
		current.AncestorJumps, err = sourceJumps(tx, previous)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Repo.SourceObjects(t.Context(), func(objects *gitobj.SourceObjects) error {
		var err error
		current.Token, err = writeSourceRevision(objects, current)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	intent := managedIntent{Updates: []gitcmd.RefUpdate{{Ref: sourceindex.Ref, Old: previous.Token, New: current.Token}}, Before: []model.SHA{previous.Token}}
	intentData, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := applySource(tx, &sourcePublication{Revision: &current}); err != nil {
			return err
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		if err := root.Put(managedPendingKey, intentData); err != nil {
			return err
		}
		if err := root.Put(managedReindexIntent, intentData); err != nil {
			return err
		}
		return root.Put(managedReindexReady, []byte("1"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := syncManagedDirectory(building); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(building, path+".reindex"); err != nil {
		t.Fatal(err)
	}
	if err := syncManagedDirectory(path + ".reindex"); err != nil {
		t.Fatal(err)
	}
	result, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, result, 0o600); err != nil {
		t.Fatal(err)
	}
	if phase == "after-cas" || phase == "after-bolt" {
		lock, err := managed.Lock(t.Context(), s.recordsCommonDir, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordsGit.Holding(lock).UpdateRefs(t.Context(), intent.Updates); err != nil {
			t.Fatal(err)
		}
		if phase == "after-bolt" {
			staged, err := bolt.Open(path+".reindex", 0o600, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.recoverManaged(t.Context(), staged); err != nil {
				t.Fatal(err)
			}
			if err := staged.Close(); err != nil {
				t.Fatal(err)
			}
		}
	} else if phase != "after-ready" {
		t.Fatalf("unknown crash phase %s", phase)
	}
	homeguard.ChildExit(93)
}

func TestSourceReindexCrashBoundariesPreserveAuthority(t *testing.T) {
	for _, phase := range []string{"before-ready", "after-ready", "after-cas", "after-bolt"} {
		t.Run(phase, func(t *testing.T) {
			s := initStore(t)
			if err := s.Reindex(t.Context()); err != nil {
				t.Fatal(err)
			}
			before, err := s.SourceHead(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			output := t.TempDir() + "/result.json"
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSourceReindexCrashHelper$", "-test.count=1")
			child.Env = append(os.Environ(), "CCN_SOURCE_REINDEX_CRASH_DIR="+s.Git.Dir, "CCN_SOURCE_REINDEX_CRASH_PHASE="+phase, "CCN_SOURCE_REINDEX_CRASH_RESULT="+output)
			data, err := child.CombinedOutput()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != 93 {
				t.Fatalf("crash child=%v output=%s", err, data)
			}
			after, err := s.SourceHead(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if phase == "before-ready" {
				if after.Token != before.Token {
					t.Fatalf("unprepared crash advanced token=%s want %s", after.Token, before.Token)
				}
				if err := s.Reindex(t.Context()); err != nil {
					t.Fatalf("explicit retry after unprepared crash=%v", err)
				}
			} else {
				data, err := os.ReadFile(output)
				if err != nil {
					t.Fatal(err)
				}
				var expected sourceindex.Revision
				if err := json.Unmarshal(data, &expected); err != nil {
					t.Fatal(err)
				}
				if after.Token != expected.Token {
					t.Fatalf("recovered token=%s want %s", after.Token, expected.Token)
				}
				tip, err := s.Repo.Tip(t.Context(), sourceindex.Ref)
				if err != nil || tip != after.Token {
					t.Fatalf("recovered Git=%s err=%v authority=%s", tip, err, after.Token)
				}
			}
			for _, suffix := range []string{".reindex-building", ".reindex"} {
				if _, err := os.Stat(managed.Path(s.recordsCommonDir) + suffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("completed recovery retained %s: %v", suffix, err)
				}
			}
		})
	}
}

func TestSourceReindexNeverDiscardsAmbiguousPreparedResidue(t *testing.T) {
	s := initStore(t)
	if err := s.Reindex(t.Context()); err != nil {
		t.Fatal(err)
	}
	path := managed.Path(s.recordsCommonDir) + ".reindex"
	residue := []byte("ambiguous prepared import")
	if err := os.WriteFile(path, residue, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Reindex(t.Context()); err == nil {
		t.Fatal("ambiguous prepared import was overwritten")
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, residue) {
		t.Fatalf("prepared import residue=%q err=%v", data, err)
	}
}

func TestSourceReindexSharesPartialFoldWithManagedRows(t *testing.T) {
	s := initStore(t)
	signature := gitobj.Signature{Name: testName, Email: testEmail, When: time.Unix(1, 0).UTC()}
	root, err := s.Repo.WriteOpsCommit(t.Context(), nil, signature, "partial import root", model.Pack{Lamport: 1, Ops: []model.Op{model.CreateAnswer{Nonce: model.NewNonce(), Title: "partial import", Body: "known body"}}})
	if err != nil {
		t.Fatal(err)
	}
	tip, err := s.Repo.WriteOpsCommit(t.Context(), []model.SHA{root}, signature, "partial import tail", model.Pack{Lamport: 2, Ops: []model.Op{model.SetStatus{Status: model.StatusDone}}})
	if err != nil {
		t.Fatal(err)
	}
	ref := refs.For(model.KindAnswer, model.EntityID(root))
	if err := s.RecordsGit.UpdateRef(t.Context(), ref, tip, ""); err != nil {
		t.Fatal(err)
	}
	ctx, work := gitobj.WithReadWork(t.Context())
	if err := s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, decodes := work.Snapshot(); decodes > 2 {
		t.Fatalf("partial bootstrap decoded %d packs for one two-commit history", decodes)
	}
	snapshot, err := s.Load(t.Context(), ref)
	if err != nil || snapshot.Meta().SkippedOps != 1 || snapshot.EntityID() != model.EntityID(root) {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
}

func TestSourceFullIDsPreserveCollidingTaskFiles(t *testing.T) {
	s := initStore(t)
	fixtures := []struct {
		nonce string
		id    model.EntityID
	}{
		{"00000000000000000000000000000500", "356262a5603d18999df10cdc7ed796d60e005c1a"},
		{"00000000000000000000000000004aaf", "356262aeec36efa65789d2c180275ec604ea6af4"},
	}
	if fixtures[0].id.Short() != fixtures[1].id.Short() {
		t.Fatal("fixture must collide under seven-character filenames")
	}
	for _, fixture := range fixtures {
		tip, err := s.Repo.WriteOpsCommit(t.Context(), nil, gitobj.Signature{Name: "Fixture", Email: "fixture@example.com", When: time.Unix(1_700_000_000, 0).UTC()}, "full ID collision fixture", model.Pack{Lamport: 1, Ops: []model.Op{model.CreateTask{Nonce: fixture.nonce, Title: "full ID collision fixture", Type: model.TypeTask, Priority: 2}}})
		if err != nil || model.EntityID(tip) != fixture.id {
			t.Fatalf("collision fixture tip=%s err=%v want=%s", tip, err, fixture.id)
		}
		if err := s.RecordsGit.UpdateRef(t.Context(), refs.For(model.KindTask, fixture.id), tip, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Reindex(t.Context()); err != nil {
		t.Fatal(err)
	}
	head, err := s.SourceHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	objects, total, err := s.SourceObjectRange(t.Context(), head.Token, 0, 100)
	if err != nil || total != uint64(len(sourceview.BaseObjects())+2) || len(objects) != int(total) {
		t.Fatalf("collision page total=%d objects=%+v err=%v", total, objects, err)
	}
	for _, fixture := range fixtures {
		object, found, err := s.SourceObject(t.Context(), head.Token, "entity:task:"+string(fixture.id))
		if err != nil || !found || object.Name != string(fixture.id)+".json" {
			t.Fatalf("collision object=%+v found=%t err=%v", object, found, err)
		}
		ref := refs.For(model.KindTask, fixture.id)
		if _, err := s.Append(t.Context(), ref, []model.Op{model.SetTitle{Title: "changed"}}); err != nil {
			t.Fatal(err)
		}
	}
	head, err = s.SourceHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SourceObjectRange(t.Context(), head.Token, 0, 100); err != nil {
		t.Fatalf("managed collision publication: %v", err)
	}
}

func TestSourceRenderPolicyChangeRequiresExplicitReindex(t *testing.T) {
	s := initStore(t)
	created := create(t, s, noteOps("policy migration")).(model.Note)
	previous, err := s.SourceHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	old := previous
	old.Token = ""
	old.Predecessor = previous.Token
	old.Height++
	old.RenderPolicy = "cc-notes-sourceview-v1"
	if err := s.managedView(t.Context(), func(tx *bolt.Tx) error {
		var err error
		old.AncestorJumps, err = sourceJumps(tx, previous)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Repo.SourceObjects(t.Context(), func(objects *gitobj.SourceObjects) error {
		var err error
		old.Token, err = writeSourceRevision(objects, old)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.managedWrite(t.Context(), func(*bolt.DB) (*managedIntent, error) {
		return &managedIntent{Updates: []gitcmd.RefUpdate{{Ref: sourceindex.Ref, Old: previous.Token, New: old.Token}}, Source: &sourcePublication{Revision: &old}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SourceHead(t.Context()); !errors.Is(err, managed.ErrReindex) {
		t.Fatalf("old current policy error=%v, want explicit Reindex", err)
	}
	if _, _, err := s.SourceObjectRange(t.Context(), old.Token, 0, 1); !errors.Is(err, sourceindex.ErrProjectionUnavailable) {
		t.Fatalf("old namespace read error=%v", err)
	}
	if _, err := s.Append(t.Context(), refs.For(model.KindNote, created.ID), []model.Op{model.SetTitle{Title: "unpublished"}}); !errors.Is(err, managed.ErrReindex) {
		t.Fatalf("old policy append error=%v, want explicit Reindex", err)
	}
	if err := s.Reindex(t.Context()); err != nil {
		t.Fatal(err)
	}
	head, err := s.SourceHead(t.Context())
	if err != nil || head.RenderPolicy != sourceview.RenderPolicy || head.Token == old.Token || head.EntityGeneration != old.EntityGeneration {
		t.Fatalf("reindexed policy head=%+v err=%v", head, err)
	}
	object, found, err := s.SourceObject(t.Context(), head.Token, "entity:note:"+string(created.ID))
	if err != nil || !found || object.Name != string(created.ID)+"-policy-migration.md" {
		t.Fatalf("reindexed object=%+v found=%t err=%v", object, found, err)
	}
}

func TestWritersPublishWhileAReindexBuilds(t *testing.T) {
	s := initStore(t)
	note := create(t, s, noteOps("written before the rebuild"))
	ref := refs.For(model.KindNote, note.EntityID())
	rebuild, err := managed.LockRebuild(t.Context(), s.recordsCommonDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rebuild.Close() })
	snapshot, finished, err := s.snapshotReindex(t.Context())
	if err != nil || finished {
		t.Fatalf("snapshot=%t, %v", finished, err)
	}
	if err := s.buildReindex(t.Context(), snapshot, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv(managed.LockWaitEnv, "1ms")
	appended, err := s.Append(t.Context(), ref, []model.Op{model.SetBody{Body: "written during the rebuild"}})
	if err != nil {
		t.Fatalf("append during a rebuild: %v", err)
	}
	created := create(t, s, noteOps("created during the rebuild"))
	lock, err := managed.Lock(t.Context(), s.recordsCommonDir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.swapReindex(t.Context(), lock), lock.Close()); err != nil {
		t.Fatalf("swap: %v", err)
	}
	requireManagedProjection(t, s, ref, appended)
	requireManagedProjection(t, s, refs.For(model.KindNote, created.EntityID()), created)
	head, err := s.SourceHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if tip, err := s.Repo.Tip(t.Context(), sourceindex.Ref); err != nil || tip != head.Token {
		t.Fatalf("source ref=%s, %v; managed head=%s", tip, err, head.Token)
	}
	later, err := s.Append(t.Context(), ref, []model.Op{model.SetBody{Body: "written after the swap"}})
	if err != nil {
		t.Fatal(err)
	}
	requireManagedProjection(t, s, ref, later)
}

func TestReindexSwapFoldsWritersIntoAMintedBuild(t *testing.T) {
	s := initStore(t)
	extended := create(t, s, noteOps("extended outside managed publication"))
	extendedRef := refs.For(model.KindNote, extended.EntityID())
	raw, err := s.PrepareAppendAt(t.Context(), extendedRef, extended.Meta().Head, []model.Op{model.SetBody{Body: "raw extension"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordsGit.UpdateRefs(t.Context(), []gitcmd.RefUpdate{raw.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	durable := create(t, s, append(answerOps("settled before the rebuild"), model.AddTag{Tag: "scope:durable"}))
	snapshot, finished, err := s.snapshotReindex(t.Context())
	if err != nil || finished {
		t.Fatalf("snapshot=%t, %v", finished, err)
	}
	if err := s.buildReindex(t.Context(), snapshot, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv(managed.LockWaitEnv, "1ms")
	requireManagedAnswerLabel(t, s, "scope:durable", durable.EntityID())
	created := create(t, s, noteOps("created during the minted rebuild"))
	createdRef := refs.For(model.KindNote, created.EntityID())
	answered := create(t, s, append(answerOps("settled during the rebuild"), model.AddTag{Tag: "scope:durable"}))
	written, err := s.SourceHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lock, err := managed.Lock(t.Context(), s.recordsCommonDir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.swapReindex(t.Context(), lock), lock.Close()); err != nil {
		t.Fatalf("swap of a minted build writers overtook: %v", err)
	}
	if ready, err := s.reindexReady(); err != nil || ready {
		t.Fatalf("swapped build still staged=%t, %v", ready, err)
	}
	requireManagedProjection(t, s, extendedRef, raw.Snapshot)
	requireManagedProjection(t, s, createdRef, created)
	requireManagedAnswerLabel(t, s, "scope:durable", durable.EntityID(), answered.EntityID())
	head, err := s.SourceHead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if head.Predecessor != written.Token || head.Height != written.Height+1 || head.EntityGeneration <= written.EntityGeneration {
		t.Fatalf("swapped head=%+v; want the successor of the writers' head %+v", head, written)
	}
	if tip, err := s.Repo.Tip(t.Context(), sourceindex.Ref); err != nil || tip != head.Token {
		t.Fatalf("source ref=%s, %v; managed head=%s", tip, err, head.Token)
	}
	for _, projection := range []struct {
		name     string
		snapshot model.Snapshot
	}{{"extended", raw.Snapshot}, {"created", created}} {
		key := "entity:note:" + string(projection.snapshot.EntityID())
		object, found, err := s.SourceObject(t.Context(), head.Token, key)
		if err != nil || !found || object.EntityTip != projection.snapshot.Meta().Head {
			t.Fatalf("swapped %s projection %s tip=%s found=%t, %v; want tip=%s", projection.name, key, object.EntityTip, found, err, projection.snapshot.Meta().Head)
		}
	}
	later, err := s.Append(t.Context(), createdRef, []model.Op{model.SetBody{Body: "written after the swap"}})
	if err != nil {
		t.Fatal(err)
	}
	requireManagedProjection(t, s, createdRef, later)
}

func TestDeferredSourceProjectionBuildsOnFirstSourceUse(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	assertPlaceholder := func(stage string) model.SHA {
		t.Helper()
		tip, err := s.Repo.Tip(ctx, sourceindex.Ref)
		if err != nil {
			t.Fatalf("%s %s err=%v", stage, sourceindex.Ref, err)
		}
		if _, err := s.Repo.Tip(ctx, sourceindex.LiveRef); !errors.Is(err, gitobj.ErrRefNotFound) {
			t.Fatalf("%s %s err=%v; want ErrRefNotFound", stage, sourceindex.LiveRef, err)
		}
		rev, err := s.ResolveRevision(ctx, tip)
		if err != nil || rev.ProjectionAvailable || rev.EntityRoot != "" || rev.RetentionRoot != "" {
			t.Fatalf("%s placeholder revision = %+v err=%v", stage, rev, err)
		}
		return tip
	}

	note := create(t, s, noteOps("deferred note"))
	create(t, s, answerOps("deferred answer"))
	placeholder1 := assertPlaceholder("after Create")
	status, hit, err := s.StatusMetadata(ctx, model.KindAnswer)
	if err != nil || !hit || len(status.Records) != 1 {
		t.Fatalf("StatusMetadata after Create = %d hit=%t err=%v", len(status.Records), hit, err)
	}
	if err := os.Remove(managed.Path(s.recordsCommonDir)); err != nil {
		t.Fatal(err)
	}
	if err := s.Reindex(ctx); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if tip := assertPlaceholder("after Reindex"); tip != placeholder1 {
		t.Fatalf("Reindex replaced clean placeholder %s with %s", placeholder1, tip)
	}
	status, hit, err = s.StatusMetadata(ctx, model.KindAnswer)
	if err != nil || !hit || len(status.Records) != 1 {
		t.Fatalf("StatusMetadata after Reindex = %d hit=%t err=%v", len(status.Records), hit, err)
	}
	fetched, err := s.PrepareCreateExact(ctx, noteOps("fetched note"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PublishFetchedRefs(ctx, []gitcmd.RefUpdate{fetched.RefUpdate()}); err != nil {
		t.Fatalf("PublishFetchedRefs: %v", err)
	}
	if tip := assertPlaceholder("after PublishFetchedRefs"); tip != placeholder1 {
		t.Fatalf("PublishFetchedRefs moved placeholder %s to %s", placeholder1, tip)
	}
	head1, err := s.SourceHead(ctx)
	if err != nil || head1.Token == "" || !head1.ProjectionAvailable {
		t.Fatalf("first SourceHead = %+v err=%v", head1, err)
	}
	if tip, err := s.Repo.Tip(ctx, sourceindex.Ref); err != nil || tip != head1.Token {
		t.Fatalf("source ref = %s err=%v; want %s", tip, err, head1.Token)
	}
	if tip, err := s.Repo.Tip(ctx, sourceindex.LiveRef); err != nil || tip != head1.RetentionRoot {
		t.Fatalf("live ref = %s err=%v; want %s", tip, err, head1.RetentionRoot)
	}
	if _, found, err := s.SourceObject(ctx, head1.Token, "entity:note:"+string(fetched.Snapshot.EntityID())); err != nil || !found {
		t.Fatalf("SourceObject fetched found=%t err=%v", found, err)
	}
	later := create(t, s, noteOps("after materialization"))
	if tip, err := s.Repo.Tip(ctx, sourceindex.Ref); err != nil || tip != head1.Token {
		t.Fatalf("write eagerly moved source ref = %s err=%v; want %s", tip, err, head1.Token)
	}
	head2, err := s.SourceHead(ctx)
	if err != nil {
		t.Fatalf("second SourceHead: %v", err)
	}
	if head2.Predecessor != head1.Token || head2.Height != head1.Height+1 {
		t.Fatalf("second head = %+v; want successor of %+v", head2, head1)
	}
	if _, found, err := s.SourceObject(ctx, head2.Token, "entity:note:"+string(later.EntityID())); err != nil || !found {
		t.Fatalf("SourceObject later found=%t err=%v", found, err)
	}
	if _, found, err := s.SourceObject(ctx, head2.Token, "entity:note:"+string(note.EntityID())); err != nil || !found {
		t.Fatalf("SourceObject initial note found=%t err=%v", found, err)
	}
}

func TestDeferredSourceProjectionDeletesAfterMaterialization(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	softDeleted := create(t, s, noteOps("tombstone target"))
	hardDeleted := create(t, s, noteOps("hard delete target"))
	kept := create(t, s, noteOps("kept note"))

	head1, err := s.SourceHead(ctx)
	if err != nil {
		t.Fatalf("initial SourceHead: %v", err)
	}
	softKey := "entity:note:" + string(softDeleted.EntityID())
	hardKey := "entity:note:" + string(hardDeleted.EntityID())
	keptKey := "entity:note:" + string(kept.EntityID())
	for _, key := range []string{softKey, hardKey, keptKey} {
		if _, found, err := s.SourceObject(ctx, head1.Token, key); err != nil || !found {
			t.Fatalf("initial SourceObject %s found=%t err=%v", key, found, err)
		}
	}

	softRef := refs.For(model.KindNote, softDeleted.EntityID())
	if _, err := s.Append(ctx, softRef, []model.Op{model.DeleteNote{}}); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	hardRef := refs.For(model.KindNote, hardDeleted.EntityID())
	if err := s.PublishRefs(ctx, []gitcmd.RefUpdate{{Ref: hardRef, Old: hardDeleted.Meta().Head, New: ""}}); err != nil {
		t.Fatalf("hard delete: %v", err)
	}
	if tip, err := s.Repo.Tip(ctx, sourceindex.Ref); err != nil || tip != head1.Token {
		t.Fatalf("deletes eagerly moved source ref = %s err=%v; want %s", tip, err, head1.Token)
	}

	head2, err := s.SourceHead(ctx)
	if err != nil {
		t.Fatalf("post-delete SourceHead: %v", err)
	}
	if head2.Predecessor != head1.Token || head2.Height != head1.Height+1 {
		t.Fatalf("post-delete head = %+v; want successor of %+v", head2, head1)
	}
	if entity, found, err := s.SourceEntityAt(ctx, head2.Token, softRef); err != nil || !found || !entity.Deleted {
		t.Fatalf("soft-deleted SourceEntityAt = %+v found=%t err=%v", entity, found, err)
	}
	if _, found, err := s.SourceObject(ctx, head2.Token, softKey); err != nil || found {
		t.Fatalf("soft-deleted SourceObject found=%t err=%v; want false", found, err)
	}
	if _, found, err := s.SourceEntityAt(ctx, head2.Token, hardRef); err != nil || found {
		t.Fatalf("hard-deleted SourceEntityAt found=%t err=%v; want false", found, err)
	}
	if _, found, err := s.SourceObject(ctx, head2.Token, hardKey); err != nil || found {
		t.Fatalf("hard-deleted SourceObject found=%t err=%v; want false", found, err)
	}
	if _, found, err := s.SourceObject(ctx, head2.Token, keptKey); err != nil || !found {
		t.Fatalf("kept SourceObject found=%t err=%v; want true", found, err)
	}
}

func TestDeferredSourcePlaceholderPreservesEntityGenerationWhenUnchanged(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	created := create(t, s, noteOps("placeholder generation")).(model.Note)
	writeStalePolicy := func(previous sourceindex.Revision) sourceindex.Revision {
		t.Helper()
		old := previous
		old.Token = ""
		old.Predecessor = previous.Token
		old.Height++
		old.RenderPolicy = "cc-notes-sourceview-v1"
		if err := s.managedView(ctx, func(tx *bolt.Tx) error {
			var err error
			old.AncestorJumps, err = sourceJumps(tx, previous)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Repo.SourceObjects(ctx, func(objects *gitobj.SourceObjects) error {
			var err error
			old.Token, err = writeSourceRevision(objects, old)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.managedWrite(ctx, func(*bolt.DB) (*managedIntent, error) {
			return &managedIntent{Updates: []gitcmd.RefUpdate{{Ref: sourceindex.Ref, Old: previous.Token, New: old.Token}}, Source: &sourcePublication{Revision: &old}}, nil
		}); err != nil {
			t.Fatal(err)
		}
		return old
	}

	previous, err := s.SourceHead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	old := writeStalePolicy(previous)
	if err := s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	tip, err := s.Repo.Tip(ctx, sourceindex.Ref)
	if err != nil {
		t.Fatal(err)
	}
	placeholder, err := s.ResolveRevision(ctx, tip)
	if err != nil || placeholder.ProjectionAvailable || placeholder.EntityRoot != "" || placeholder.Predecessor != old.Token || placeholder.EntityGeneration != old.EntityGeneration {
		t.Fatalf("unchanged placeholder = %+v err=%v; want predecessor=%s generation=%d", placeholder, err, old.Token, old.EntityGeneration)
	}
	if err := s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	tipAgain, err := s.Repo.Tip(ctx, sourceindex.Ref)
	if err != nil || tipAgain != placeholder.Token {
		t.Fatalf("repeat reindex moved placeholder = %s err=%v; want %s", tipAgain, err, placeholder.Token)
	}
	head, err := s.SourceHead(ctx)
	if err != nil || !head.ProjectionAvailable || head.Predecessor != placeholder.Token || head.EntityGeneration != old.EntityGeneration {
		t.Fatalf("materialized unchanged head = %+v err=%v; want predecessor=%s generation=%d", head, err, placeholder.Token, old.EntityGeneration)
	}

	old2 := writeStalePolicy(head)
	if err := s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	tip2, err := s.Repo.Tip(ctx, sourceindex.Ref)
	if err != nil {
		t.Fatal(err)
	}
	placeholder2, err := s.ResolveRevision(ctx, tip2)
	if err != nil || placeholder2.ProjectionAvailable || placeholder2.EntityGeneration != old2.EntityGeneration {
		t.Fatalf("second unchanged placeholder = %+v err=%v; want generation=%d", placeholder2, err, old2.EntityGeneration)
	}
	ref := refs.For(model.KindNote, created.ID)
	appended, err := s.Append(ctx, ref, []model.Op{model.SetTitle{Title: "changed after placeholder"}})
	if err != nil {
		t.Fatal(err)
	}
	afterAppend, err := s.SourceHead(ctx)
	if err != nil || !afterAppend.ProjectionAvailable || afterAppend.Predecessor != placeholder2.Token || afterAppend.EntityGeneration != old2.EntityGeneration+1 {
		t.Fatalf("materialized changed head = %+v err=%v; want predecessor=%s generation=%d", afterAppend, err, placeholder2.Token, old2.EntityGeneration+1)
	}

	raw, err := s.PrepareAppendAt(ctx, ref, appended.Meta().Head, []model.Op{model.SetTitle{Title: "changed before reindex"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordsGit.UpdateRefs(ctx, []gitcmd.RefUpdate{raw.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	tip3, err := s.Repo.Tip(ctx, sourceindex.Ref)
	if err != nil {
		t.Fatal(err)
	}
	placeholder3, err := s.ResolveRevision(ctx, tip3)
	if err != nil || placeholder3.ProjectionAvailable || placeholder3.Predecessor != afterAppend.Token || placeholder3.EntityGeneration != afterAppend.EntityGeneration+1 {
		t.Fatalf("changed placeholder = %+v err=%v; want predecessor=%s generation=%d", placeholder3, err, afterAppend.Token, afterAppend.EntityGeneration+1)
	}
	afterExternal, err := s.SourceHead(ctx)
	if err != nil || !afterExternal.ProjectionAvailable || afterExternal.EntityGeneration != afterAppend.EntityGeneration+1 {
		t.Fatalf("materialized external head = %+v err=%v; want generation %d", afterExternal, err, afterAppend.EntityGeneration+1)
	}
}
