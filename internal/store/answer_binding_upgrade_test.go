package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/answermatch"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

func dropAnswerBinding(t *testing.T, s *Store) queryMetadataSource {
	t.Helper()
	q, err := queryMetadataIdentity(t.Context(), s, model.KindAnswer)
	if err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(q.indexPath(), 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		atom := queryMetadataAtom(q.binding)
		if root := tx.Bucket(queryMetadataRootBucket); root != nil && root.Bucket(atom) != nil {
			if err := root.DeleteBucket(atom); err != nil {
				return err
			}
		}
		if generations := tx.Bucket(queryGenerationsBucket); generations != nil && generations.Bucket(atom) != nil {
			if err := generations.DeleteBucket(atom); err != nil {
				return err
			}
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		return root.Delete(querySourceKey(q.binding))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestAnswerReadsBuildAMissingBindingAfterAVersionBump(t *testing.T) {
	s := initStore(t)
	for i := range 3 {
		if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
			Nonce: model.NewNonce(), Title: fmt.Sprintf("restart the daemon %d", i), Body: "yes, restart it",
			Tags: []string{"scope:durable"},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	asked := answermatch.Tokenize("restart the daemon")
	want, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked)
	if err != nil {
		t.Fatal(err)
	}
	dropAnswerBinding(t, s)

	got, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked)
	if err != nil {
		t.Fatalf("answer match after a version bump: %v", err)
	}
	if len(got.Answers) != 3 || !reflect.DeepEqual(got, want) {
		t.Fatalf("rebuilt corpus differs:\n got %+v\nwant %+v", got, want)
	}
	if _, _, err := s.StatusMetadata(t.Context(), model.KindAnswer); err != nil {
		t.Fatalf("status after a version bump: %v", err)
	}
}

func TestAnswerBindingBuildUnlocksDuringFoldAndIncludesConcurrentWrites(t *testing.T) {
	s := initStore(t)
	note, err := s.Create(t.Context(), noteOps("existing note"))
	if err != nil {
		t.Fatal(err)
	}
	var firstAnswer model.Snapshot
	for i := range 3 {
		created, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
			Nonce: model.NewNonce(), Title: fmt.Sprintf("restart the daemon %d", i), Body: "yes, restart it",
			Tags: []string{"scope:durable"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstAnswer = created
		}
	}
	dropAnswerBinding(t, s)

	var totalFolds atomic.Int64
	var foldsBeforeSwap atomic.Int64
	var foldsAtSwapStart atomic.Int64
	var foldsAtSwapEnd atomic.Int64
	var lockFreeDuringFold atomic.Bool
	var lockHeldDuringSwap atomic.Bool
	folding := make(chan struct{})
	resume := make(chan struct{})

	hooks := &sourceSyncHooks{
		afterFold: func() {
			if lock, err := managed.TryLock(s.recordsCommonDir, true); err == nil && lock != nil {
				lockFreeDuringFold.Store(true)
				_ = lock.Close()
			}
			foldsBeforeSwap.Store(totalFolds.Load())
			close(folding)
			<-resume
		},
		beforeSwap: func() {
			if lock, err := managed.TryLock(s.recordsCommonDir, true); err == nil && lock == nil {
				lockHeldDuringSwap.Store(true)
			} else if lock != nil {
				_ = lock.Close()
			}
			foldsAtSwapStart.Store(totalFolds.Load())
		},
		afterSwap: func() {
			foldsAtSwapEnd.Store(totalFolds.Load())
		},
	}

	buildCtx := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &totalFolds)
	buildCtx = context.WithValue(buildCtx, sourceSyncHookKey{}, hooks)
	asked := answermatch.Tokenize("restart the daemon")

	type matchResult struct {
		corpus AnswerMatchCorpus
		err    error
	}
	done := make(chan matchResult, 1)
	go func() {
		corpus, err := s.IndexedAnswerMatches(buildCtx, []string{"scope:durable"}, asked)
		done <- matchResult{corpus: corpus, err: err}
	}()

	<-folding
	if !lockFreeDuringFold.Load() {
		close(resume)
		t.Fatal("exclusive authority lock was held while folding answer rows")
	}

	notes, hit, err := s.StatusMetadata(t.Context(), model.KindNote)
	if err != nil || !hit || len(notes.Records) != 1 {
		close(resume)
		t.Fatalf("concurrent note StatusMetadata during build = %d, %t, %v; want 1, true, nil", len(notes.Records), hit, err)
	}
	if _, err := s.Load(t.Context(), refs.For(model.KindNote, note.EntityID())); err != nil {
		close(resume)
		t.Fatalf("concurrent note Load during build: %v", err)
	}
	added, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
		Nonce: model.NewNonce(), Title: "restart the daemon concurrent", Body: "added while building",
		Tags: []string{"scope:durable"},
	}})
	if err != nil {
		close(resume)
		t.Fatalf("concurrent answer add during build: %v", err)
	}
	if _, err := s.Append(t.Context(), refs.For(model.KindAnswer, firstAnswer.EntityID()), []model.Op{
		model.SetBody{Body: "edited while building"},
	}); err != nil {
		close(resume)
		t.Fatalf("concurrent answer edit during build: %v", err)
	}
	if _, err := s.Create(t.Context(), noteOps("note added while building")); err != nil {
		close(resume)
		t.Fatalf("concurrent note add during build: %v", err)
	}

	t.Setenv(managed.LockWaitEnv, "100ms")
	if _, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked); !errors.Is(err, managed.ErrBusy) {
		t.Setenv(managed.LockWaitEnv, "")
		close(resume)
		t.Fatalf("answer reader behind active build with short wait = %v; want ErrBusy", err)
	}
	t.Setenv(managed.LockWaitEnv, "")

	close(resume)
	result := <-done
	if result.err != nil {
		t.Fatalf("builder IndexedAnswerMatches: %v", result.err)
	}
	if !lockHeldDuringSwap.Load() {
		t.Fatal("exclusive authority lock was not held during swap")
	}
	if foldsBeforeSwap.Load() != 3 || foldsAtSwapStart.Load() != 3 || foldsAtSwapEnd.Load() != 3 {
		t.Fatalf("fold counts beforeSwap=%d swapStart=%d swapEnd=%d; want 3, 3, 3", foldsBeforeSwap.Load(), foldsAtSwapStart.Load(), foldsAtSwapEnd.Load())
	}
	if len(result.corpus.Answers) != 4 {
		t.Fatalf("built binding has %d answers; want 4", len(result.corpus.Answers))
	}
	foundAdded := false
	for _, a := range result.corpus.Answers {
		if a.ID == added.EntityID() {
			foundAdded = true
			break
		}
	}
	if !foundAdded {
		t.Fatalf("built binding missing concurrently added answer %s: %+v", added.EntityID(), result.corpus.Answers)
	}

	concurrentMatch, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, answermatch.Tokenize("concurrent"))
	if err != nil {
		t.Fatal(err)
	}
	assertSingleTermMatch(t, concurrentMatch, "concurrent", added.EntityID())
	editedMatch, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, answermatch.Tokenize("edited"))
	if err != nil {
		t.Fatal(err)
	}
	assertSingleTermMatch(t, editedMatch, "edited", firstAnswer.EntityID())
	if _, err := s.Append(t.Context(), refs.For(model.KindAnswer, added.EntityID()), []model.Op{
		model.SetBody{Body: "followup after build"},
	}); err != nil {
		t.Fatalf("append after binding build: %v", err)
	}
}

func TestAnswerBindingBuildRunsOnceAndSecondSwapIsNoOp(t *testing.T) {
	s := initStore(t)
	for i := range 3 {
		if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
			Nonce: model.NewNonce(), Title: fmt.Sprintf("restart the daemon %d", i), Body: "yes, restart it",
			Tags: []string{"scope:durable"},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	q := dropAnswerBinding(t, s)

	var loads1 atomic.Int64
	var loads2 atomic.Int64
	folding := make(chan struct{})
	resume := make(chan struct{})

	ctx1 := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &loads1)
	ctx1 = context.WithValue(ctx1, sourceSyncHookKey{}, &sourceSyncHooks{
		afterFold: func() {
			close(folding)
			<-resume
		},
	})
	ctx2 := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &loads2)
	asked := answermatch.Tokenize("restart the daemon")

	type matchResult struct {
		corpus AnswerMatchCorpus
		err    error
	}
	done1 := make(chan matchResult, 1)
	done2 := make(chan matchResult, 1)
	go func() {
		corpus, err := s.IndexedAnswerMatches(ctx1, []string{"scope:durable"}, asked)
		done1 <- matchResult{corpus: corpus, err: err}
	}()
	<-folding
	go func() {
		corpus, err := s.IndexedAnswerMatches(ctx2, []string{"scope:durable"}, asked)
		done2 <- matchResult{corpus: corpus, err: err}
	}()
	select {
	case res := <-done2:
		close(resume)
		t.Fatalf("second answer reader returned before build finished: %+v, %v", res.corpus, res.err)
	case <-time.After(100 * time.Millisecond):
	}
	close(resume)
	res1 := <-done1
	res2 := <-done2
	if res1.err != nil || res2.err != nil {
		t.Fatalf("concurrent readers failed: first=%v second=%v", res1.err, res2.err)
	}
	if len(res1.corpus.Answers) != 3 || len(res2.corpus.Answers) != 3 {
		t.Fatalf("concurrent readers returned %d and %d answers; want 3, 3", len(res1.corpus.Answers), len(res2.corpus.Answers))
	}
	if loads1.Load() != 3 || loads2.Load() != 0 {
		t.Fatalf("fold counts first=%d second=%d; want 3, 0", loads1.Load(), loads2.Load())
	}

	dropAnswerBinding(t, s)
	snap1, needed1, err := q.snapshotSourceSync(t.Context())
	if err != nil || !needed1 {
		t.Fatalf("snapshot1 = %t, %v; want true, nil", needed1, err)
	}
	built1, err := q.buildSourceSync(t.Context(), snap1)
	if err != nil {
		t.Fatal(err)
	}
	snap2, needed2, err := q.snapshotSourceSync(t.Context())
	if err != nil || !needed2 {
		t.Fatalf("snapshot2 = %t, %v; want true, nil", needed2, err)
	}
	built2, err := q.buildSourceSync(t.Context(), snap2)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.swapSourceSync(t.Context(), snap1, built1); err != nil {
		t.Fatal(err)
	}
	seq1, txID1 := queryIndexGeneration(t, q)
	var secondSwapLoads atomic.Int64
	secondSwapCtx := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &secondSwapLoads)
	if err := q.swapSourceSync(secondSwapCtx, snap2, built2); err != nil {
		t.Fatal(err)
	}
	seq2, txID2 := queryIndexGeneration(t, q)
	if seq2 != seq1 || txID2 != txID1 || secondSwapLoads.Load() != 0 {
		t.Fatalf("second swap was not a no-op: seq %s->%s txID %d->%d loads=%d", seq1, seq2, txID1, txID2, secondSwapLoads.Load())
	}
}

func TestAnswerBindingSwapFoldsOnlyDeltaUnderExclusiveLock(t *testing.T) {
	s := initStore(t)
	for i := range 3 {
		if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
			Nonce: model.NewNonce(), Title: fmt.Sprintf("restart the daemon %d", i), Body: "yes, restart it",
			Tags: []string{"scope:durable"},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	q := dropAnswerBinding(t, s)

	var buildLoads atomic.Int64
	buildCtx := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &buildLoads)
	snap, needed, err := q.snapshotSourceSync(buildCtx)
	if err != nil || !needed {
		t.Fatalf("snapshot = %t, %v; want true, nil", needed, err)
	}
	built, err := q.buildSourceSync(buildCtx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if buildLoads.Load() != 3 {
		t.Fatalf("unlocked build folded %d answers; want 3", buildLoads.Load())
	}

	added, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
		Nonce: model.NewNonce(), Title: "restart the daemon delta", Body: "changed after snapshot",
		Tags: []string{"scope:durable"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dropAnswerBinding(t, s)

	var swapLoads atomic.Int64
	var lockHeld atomic.Bool
	swapCtx := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &swapLoads)
	swapCtx = context.WithValue(swapCtx, sourceSyncHookKey{}, &sourceSyncHooks{
		beforeSwap: func() {
			if lock, err := managed.TryLock(s.recordsCommonDir, true); err == nil && lock == nil {
				lockHeld.Store(true)
			} else if lock != nil {
				_ = lock.Close()
			}
		},
	})
	if err := q.swapSourceSync(swapCtx, snap, built); err != nil {
		t.Fatal(err)
	}
	if !lockHeld.Load() {
		t.Fatal("exclusive authority lock was not held during swap")
	}
	if swapLoads.Load() != 1 {
		t.Fatalf("swap folded %d answers under exclusive lock; want 1", swapLoads.Load())
	}

	got, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, answermatch.Tokenize("restart the daemon"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Answers) != 4 {
		t.Fatalf("built corpus has %d answers; want 4", len(got.Answers))
	}
	deltaMatch, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, answermatch.Tokenize("delta"))
	if err != nil {
		t.Fatal(err)
	}
	assertSingleTermMatch(t, deltaMatch, "delta", added.EntityID())
}

func assertSingleTermMatch(t *testing.T, corpus AnswerMatchCorpus, term string, want model.EntityID) {
	t.Helper()
	postings := corpus.Postings[term]
	if len(postings) != 1 || corpus.Answers[postings[0].Row].ID != want {
		t.Fatalf("postings[%q] = %+v (answers=%+v); want %s", term, postings, corpus.Answers, want)
	}
}
