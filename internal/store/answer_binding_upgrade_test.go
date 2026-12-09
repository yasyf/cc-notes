package store

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/answermatch"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

func dropAnswerBinding(t *testing.T, s *Store, keepLegacyActive bool) queryMetadataSource {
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
		if generations := tx.Bucket(queryGenerationsBucket); generations != nil && generations.Bucket(atom) != nil {
			if keepLegacyActive {
				if err := copyBoltBucket(generations, generations.Bucket(atom), queryMetadataAtom("legacy-v10-answer-binding")); err != nil {
					return err
				}
			}
			if err := generations.DeleteBucket(atom); err != nil {
				return err
			}
		}
		if root := tx.Bucket(queryMetadataRootBucket); root != nil && root.Bucket(atom) != nil {
			if err := root.DeleteBucket(atom); err != nil {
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

func copyBoltBucket(parent, src *bolt.Bucket, name []byte) error {
	dst, err := parent.CreateBucketIfNotExists(name)
	if err != nil {
		return err
	}
	return src.ForEach(func(k, v []byte) error {
		if sub := src.Bucket(k); sub != nil {
			return copyBoltBucket(dst, sub, bytes.Clone(k))
		}
		return dst.Put(bytes.Clone(k), bytes.Clone(v))
	})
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
	dropAnswerBinding(t, s, true)

	got, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked)
	if err != nil {
		t.Fatalf("answer match after a version bump: %v", err)
	}
	if len(got.Answers) != 3 || !reflect.DeepEqual(got, want) {
		t.Fatalf("rebuilt corpus differs:\n got %+v\nwant %+v", got, want)
	}
	status, hit, err := s.StatusMetadata(t.Context(), model.KindAnswer)
	if err != nil || !hit || len(status.Records) != 3 {
		t.Fatalf("status after a version bump = %d, %t, %v; want 3, true, nil", len(status.Records), hit, err)
	}
}

func TestAnswerBindingRebuildUnlocksDuringBuildAndIncludesConcurrentWrites(t *testing.T) {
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
	asked := answermatch.Tokenize("restart the daemon")
	if _, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := s.StatusMetadata(t.Context(), model.KindNote); err != nil || !hit {
		t.Fatalf("initial note status = %t, %v", hit, err)
	}
	dropAnswerBinding(t, s, true)

	var rebuilds atomic.Int64
	var lockFreeDuringBuild atomic.Bool
	var lockHeldDuringSwap atomic.Bool
	built := make(chan struct{})
	resume := make(chan struct{})

	buildCtx := context.WithValue(t.Context(), rebuildHookKey{}, &rebuildHooks{
		onRebuild: func() { rebuilds.Add(1) },
		afterBuild: func() {
			if lock, err := managed.TryLock(s.recordsCommonDir, true); err == nil && lock != nil {
				lockFreeDuringBuild.Store(true)
				_ = lock.Close()
			}
			close(built)
			<-resume
		},
		beforeSwap: func() {
			if lock, err := managed.TryLock(s.recordsCommonDir, true); err == nil && lock == nil {
				lockHeldDuringSwap.Store(true)
			} else if lock != nil {
				_ = lock.Close()
			}
		},
	})

	type matchResult struct {
		corpus AnswerMatchCorpus
		err    error
	}
	done := make(chan matchResult, 1)
	go func() {
		corpus, err := s.IndexedAnswerMatches(buildCtx, []string{"scope:durable"}, asked)
		done <- matchResult{corpus: corpus, err: err}
	}()

	<-built
	if !lockFreeDuringBuild.Load() {
		close(resume)
		t.Fatal("exclusive authority lock was held while building reindex")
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
	var concurrentRebuilds atomic.Int64
	concurrentCtx := context.WithValue(t.Context(), rebuildHookKey{}, &rebuildHooks{
		onRebuild: func() { concurrentRebuilds.Add(1) },
	})
	fallback, err := s.IndexedAnswerMatches(concurrentCtx, []string{"scope:durable"}, answermatch.Tokenize("concurrent"))
	if err != nil {
		t.Setenv(managed.LockWaitEnv, "")
		close(resume)
		t.Fatalf("concurrent answer match during rebuild failed: %v", err)
	}
	if len(fallback.Answers) != 4 {
		t.Setenv(managed.LockWaitEnv, "")
		close(resume)
		t.Fatalf("concurrent answer match fallback returned %d answers; want 4", len(fallback.Answers))
	}
	assertSingleTermMatch(t, fallback, "concurrent", added.EntityID())
	statusDuring, statusHit, err := s.StatusMetadata(concurrentCtx, model.KindAnswer)
	if err != nil || statusHit || statusDuring.Captured == nil {
		t.Setenv(managed.LockWaitEnv, "")
		close(resume)
		t.Fatalf("concurrent answer StatusMetadata during rebuild = hit=%t captured=%v err=%v; want false, non-nil, nil", statusHit, statusDuring.Captured != nil, err)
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
	if rebuilds.Load() != 1 || concurrentRebuilds.Load() != 0 {
		t.Fatalf("rebuild counts builder=%d concurrent=%d; want 1, 0", rebuilds.Load(), concurrentRebuilds.Load())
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

	var postLoads atomic.Int64
	postCtx := context.WithValue(t.Context(), answerCorpusMetadataWorkKey{}, &postLoads)
	concurrentMatch, err := s.IndexedAnswerMatches(postCtx, []string{"scope:durable"}, answermatch.Tokenize("concurrent"))
	if err != nil {
		t.Fatal(err)
	}
	assertSingleTermMatch(t, concurrentMatch, "concurrent", added.EntityID())
	editedMatch, err := s.IndexedAnswerMatches(postCtx, []string{"scope:durable"}, answermatch.Tokenize("edited"))
	if err != nil {
		t.Fatal(err)
	}
	assertSingleTermMatch(t, editedMatch, "edited", firstAnswer.EntityID())
	if postLoads.Load() != 0 {
		t.Fatalf("indexed reads after rebuild folded %d rows; want 0", postLoads.Load())
	}
	if _, err := s.Append(t.Context(), refs.For(model.KindAnswer, added.EntityID()), []model.Op{
		model.SetBody{Body: "followup after build"},
	}); err != nil {
		t.Fatalf("append after binding build: %v", err)
	}
}

func TestAnswerBindingRebuildRacingBuildersBuildOnce(t *testing.T) {
	s := initStore(t)
	for i := range 3 {
		if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
			Nonce: model.NewNonce(), Title: fmt.Sprintf("restart the daemon %d", i), Body: "yes, restart it",
			Tags: []string{"scope:durable"},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	q := dropAnswerBinding(t, s, false)

	var rebuilds1 atomic.Int64
	var rebuilds2 atomic.Int64
	built := make(chan struct{})
	resume := make(chan struct{})

	ctx1 := context.WithValue(t.Context(), rebuildHookKey{}, &rebuildHooks{
		onRebuild: func() { rebuilds1.Add(1) },
		afterBuild: func() {
			close(built)
			<-resume
		},
	})
	ctx2 := context.WithValue(t.Context(), rebuildHookKey{}, &rebuildHooks{
		onRebuild: func() { rebuilds2.Add(1) },
	})
	asked := answermatch.Tokenize("restart the daemon")

	type matchResult struct {
		corpus AnswerMatchCorpus
		err    error
	}
	done1 := make(chan matchResult, 1)
	go func() {
		corpus, err := s.IndexedAnswerMatches(ctx1, []string{"scope:durable"}, asked)
		done1 <- matchResult{corpus: corpus, err: err}
	}()

	<-built
	res2, err := s.IndexedAnswerMatches(ctx2, []string{"scope:durable"}, asked)
	if err != nil {
		close(resume)
		t.Fatalf("racing answer reader during rebuild failed: %v", err)
	}
	if len(res2.Answers) != 3 {
		close(resume)
		t.Fatalf("racing answer reader returned %d answers; want 3", len(res2.Answers))
	}
	if rebuilds2.Load() != 0 {
		close(resume)
		t.Fatalf("racing answer reader started %d rebuilds while first held rebuild lock; want 0", rebuilds2.Load())
	}

	close(resume)
	res1 := <-done1
	if res1.err != nil {
		t.Fatalf("first builder failed: %v", res1.err)
	}
	if len(res1.corpus.Answers) != 3 || rebuilds1.Load() != 1 {
		t.Fatalf("first builder answers=%d rebuilds=%d; want 3, 1", len(res1.corpus.Answers), rebuilds1.Load())
	}

	rebuilt, err := q.rebuildMissingBinding(ctx2)
	if err != nil || !rebuilt || rebuilds2.Load() != 0 {
		t.Fatalf("second rebuildMissingBinding after first finished = rebuilt=%t rebuilds=%d err=%v; want true, 0, nil", rebuilt, rebuilds2.Load(), err)
	}
}

func TestAnswerBindingSwapRowWritesConstantAtOneAndHundred(t *testing.T) {
	measure := func(t *testing.T, n int, concurrentWrite bool) (buildWrites, swapWrites int64) {
		t.Helper()
		s := initStore(t)
		if _, err := s.Create(t.Context(), noteOps("existing note")); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
				Nonce: model.NewNonce(), Title: fmt.Sprintf("restart daemon question %d", i), Body: fmt.Sprintf("answer body %d", i),
				Tags: []string{"scope:durable"},
			}}); err != nil {
				t.Fatal(err)
			}
		}
		asked := answermatch.Tokenize("restart daemon")
		if _, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked); err != nil {
			t.Fatal(err)
		}
		if _, hit, err := s.StatusMetadata(t.Context(), model.KindNote); err != nil || !hit {
			t.Fatalf("initial note status = %t, %v", hit, err)
		}
		dropAnswerBinding(t, s, true)

		var writes atomic.Int64
		var writesAtSwapStart atomic.Int64
		var writesAtSwapEnd atomic.Int64
		ctx := context.WithValue(t.Context(), managedRowWriteWorkKey{}, &writes)
		ctx = context.WithValue(ctx, rebuildHookKey{}, &rebuildHooks{
			afterBuild: func() {
				if !concurrentWrite {
					return
				}
				if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
					Nonce: model.NewNonce(), Title: "restart daemon concurrent delta", Body: "added during build",
					Tags: []string{"scope:durable"},
				}}); err != nil {
					t.Errorf("concurrent write during build: %v", err)
				}
			},
			beforeSwap: func() { writesAtSwapStart.Store(writes.Load()) },
			afterSwap:  func() { writesAtSwapEnd.Store(writes.Load()) },
		})

		got, err := s.IndexedAnswerMatches(ctx, []string{"scope:durable"}, asked)
		if err != nil {
			t.Fatal(err)
		}
		wantAnswers := n
		if concurrentWrite {
			wantAnswers++
		}
		if len(got.Answers) != wantAnswers {
			t.Fatalf("N=%d concurrent=%t: got %d answers; want %d", n, concurrentWrite, len(got.Answers), wantAnswers)
		}
		buildWrites = writesAtSwapStart.Load()
		swapWrites = writesAtSwapEnd.Load() - buildWrites
		return buildWrites, swapWrites
	}

	t.Run("no concurrent writes", func(t *testing.T) {
		build1, swap1 := measure(t, 1, false)
		build100, swap100 := measure(t, 100, false)
		if build100-build1 < 99 {
			t.Fatalf("unlocked build writes did not grow with corpus: N=1 wrote %d, N=100 wrote %d", build1, build100)
		}
		if swap1 != 0 || swap100 != 0 || swap1 != swap100 {
			t.Fatalf("exclusive-lock swap writes grew or were non-zero: N=1 wrote %d, N=100 wrote %d; want 0, 0", swap1, swap100)
		}
	})

	t.Run("one concurrent write", func(t *testing.T) {
		build1, swap1 := measure(t, 1, true)
		build100, swap100 := measure(t, 100, true)
		if build100-build1 < 99 {
			t.Fatalf("unlocked build writes did not grow with corpus: N=1 wrote %d, N=100 wrote %d", build1, build100)
		}
		if swap1 != 1 || swap100 != 1 || swap1 != swap100 {
			t.Fatalf("exclusive-lock swap writes must match delta only: N=1 wrote %d, N=100 wrote %d; want 1, 1", swap1, swap100)
		}
	})
}

func assertSingleTermMatch(t *testing.T, corpus AnswerMatchCorpus, term string, want model.EntityID) {
	t.Helper()
	postings := corpus.Postings[term]
	if len(postings) != 1 || corpus.Answers[postings[0].Row].ID != want {
		t.Fatalf("postings[%q] = %+v (answers=%+v); want %s", term, postings, corpus.Answers, want)
	}
}
