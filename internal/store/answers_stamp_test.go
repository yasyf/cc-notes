package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

type stopBeforeStampTouch struct{}

func readRawAuthority(t *testing.T, s *Store) (owed bool, tips map[string]model.SHA) {
	t.Helper()
	db, err := s.openManaged(true)
	if err != nil {
		t.Fatal(err)
	}
	tips, owed, readErr := readAnswerState(db)
	if err := errors.Join(readErr, db.Close()); err != nil {
		t.Fatal(err)
	}
	return owed, tips
}

func stopAfterCommitBeforeTouch(t *testing.T, run func(context.Context)) {
	t.Helper()
	stopped := false
	ctx := context.WithValue(t.Context(), answersStampHookKey{}, func() {
		stopped = true
		panic(stopBeforeStampTouch{})
	})
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if _, ok := r.(stopBeforeStampTouch); !ok {
				panic(r)
			}
		}()
		run(ctx)
	}()
	if !stopped {
		t.Fatal("commit path did not reach answers stamp flush")
	}
}

func convertToLegacyAuthority(t *testing.T, s *Store) {
	t.Helper()
	legacy := managed.LegacyPath(s.recordsCommonDir)
	if err := os.Rename(managed.Path(s.recordsCommonDir), legacy); err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(legacy, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		graph, err := tx.CreateBucket([]byte(managed.LegacyQueryGenerations))
		if err != nil {
			return err
		}
		for _, name := range []string{"objects", "object-ids", managed.LegacyQueryObjectRefs} {
			if _, err := graph.CreateBucket([]byte(name)); err != nil {
				return err
			}
		}
		if err := tx.Bucket(queryGenerationsBucket).ForEach(func(atom, _ []byte) error {
			current, err := readQueryGeneration(tx.Bucket(queryGenerationsBucket).Bucket(atom), queryCurrentRoot)
			if err != nil {
				return err
			}
			binding, err := graph.CreateBucket(atom)
			if err != nil {
				return err
			}
			return binding.Put(queryCurrentRoot, fmt.Appendf(nil, `{"Root":"%040d","Rows":%d}`, 1, current.Rows))
		}); err != nil {
			return err
		}
		return tx.DeleteBucket(queryGenerationsBucket)
	})
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestAnswersStampStoreWritePaths(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	stamp := managed.AnswersStampPath(s.recordsCommonDir)

	stampMtime := func(step string) int64 {
		t.Helper()
		info, err := os.Stat(stamp)
		if err != nil {
			t.Fatalf("%s: stat(%s): %v", step, stamp, err)
		}
		return info.ModTime().UnixNano()
	}
	requireCleared := func(step string) {
		t.Helper()
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatalf("%s: answers-stamp-owed key still set", step)
		}
	}

	notePrepared, err := s.PrepareCreateExact(ctx, noteOps("fetched note"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordsGit.UpdateRefs(ctx, []gitcmd.RefUpdate{notePrepared.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportFetchedRef(ctx, notePrepared.Ref, notePrepared.New); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ImportFetchedRef of note created %s: %v", stamp, err)
	}
	requireCleared("after ImportFetchedRef of note")

	answerPrepared, err := s.PrepareCreateExact(ctx, answerOps("fetched answer"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordsGit.UpdateRefs(ctx, []gitcmd.RefUpdate{answerPrepared.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportFetchedRef(ctx, answerPrepared.Ref, answerPrepared.New); err != nil {
		t.Fatal(err)
	}
	prev := stampMtime("after ImportFetchedRef of answer")
	requireCleared("after ImportFetchedRef of answer")

	stale, err := s.PrepareAppendAt(ctx, answerPrepared.Ref, answerPrepared.New, []model.Op{model.SetBody{Body: "stale"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, answerPrepared.Ref, []model.Op{model.SetBody{Body: "winner"}}); err != nil {
		t.Fatal(err)
	}
	winnerMtime := stampMtime("after Append winner")
	if winnerMtime <= prev {
		t.Fatalf("Append winner stamp = %d, want > %d", winnerMtime, prev)
	}
	requireCleared("after Append winner")
	prev = winnerMtime
	if err := s.PublishRefs(ctx, []gitcmd.RefUpdate{stale.RefUpdate()}); !errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("stale CAS publish = %v, want ErrCASMismatch", err)
	}
	if got := stampMtime("after failed CAS publish"); got != prev {
		t.Fatalf("failed CAS publish moved stamp from %d to %d", prev, got)
	}
	requireCleared("after failed CAS publish")

	if _, err := s.CreateExact(ctx, noteOps("ordinary note")); err != nil {
		t.Fatal(err)
	}
	if got := stampMtime("after CreateExact note"); got != prev {
		t.Fatalf("note write moved stamp from %d to %d", prev, got)
	}
	requireCleared("after CreateExact note")

	fetchedNote, err := s.PrepareCreateExact(ctx, noteOps("published fetched note"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PublishFetchedRefs(ctx, []gitcmd.RefUpdate{fetchedNote.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	if got := stampMtime("after PublishFetchedRefs of note"); got != prev {
		t.Fatalf("PublishFetchedRefs of note moved stamp from %d to %d", prev, got)
	}
	requireCleared("after PublishFetchedRefs of note")

	fetchedAnswer, err := s.PrepareCreateExact(ctx, answerOps("published fetched answer"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PublishFetchedRefs(ctx, []gitcmd.RefUpdate{fetchedAnswer.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	got := stampMtime("after PublishFetchedRefs of answer")
	if got <= prev {
		t.Fatalf("PublishFetchedRefs of answer stamp = %d, want > %d", got, prev)
	}
	requireCleared("after PublishFetchedRefs of answer")
	prev = got

	sig, _, err := s.signature(ctx)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.Repo.WriteOpsCommit(ctx, []model.SHA{answerPrepared.New}, sig, "remote tag", model.Pack{Lamport: 2, Ops: []model.Op{model.AddTag{Tag: "remote"}}})
	if err != nil {
		t.Fatal(err)
	}
	ours, err := s.managedTip(ctx, answerPrepared.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Merge(ctx, answerPrepared.Ref, ours, theirs); err != nil {
		t.Fatal(err)
	}
	got = stampMtime("after Merge of answer")
	if got <= prev {
		t.Fatalf("Merge of answer stamp = %d, want > %d", got, prev)
	}
	requireCleared("after Merge of answer")
	prev = got

	if _, err := s.Compact(ctx, answerPrepared.Ref); err != nil {
		t.Fatal(err)
	}
	got = stampMtime("after Compact of answer")
	if got <= prev {
		t.Fatalf("Compact of answer stamp = %d, want > %d", got, prev)
	}
	requireCleared("after Compact of answer")
	prev = got

	tip, err := s.managedTip(ctx, answerPrepared.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PublishRef(ctx, answerPrepared.Ref, "", tip); err != nil {
		t.Fatal(err)
	}
	got = stampMtime("after delete PublishRef of answer")
	if got <= prev {
		t.Fatalf("delete PublishRef of answer stamp = %d, want > %d", got, prev)
	}
	requireCleared("after delete PublishRef of answer")
	prev = got

	if err := s.Reindex(ctx); err != nil {
		t.Fatalf("unchanged Reindex: %v", err)
	}
	if got := stampMtime("after unchanged Reindex"); got != prev {
		t.Fatalf("unchanged Reindex moved stamp from %d to %d", prev, got)
	}
	requireCleared("after unchanged Reindex")

	externalAnswer, err := s.PrepareCreateExact(ctx, answerOps("external answer"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordsGit.UpdateRefs(ctx, []gitcmd.RefUpdate{externalAnswer.RefUpdate()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reindex(ctx); err != nil {
		t.Fatalf("Reindex adopting external answer: %v", err)
	}
	if got := stampMtime("after Reindex adopting external answer"); got <= prev {
		t.Fatalf("Reindex adopting external answer stamp = %d, want > %d", got, prev)
	}
	requireCleared("after Reindex adopting external answer")
}

func TestAnswersStampOwedSurvivesKillBetweenCommitAndTouch(t *testing.T) {
	openers := []struct {
		name string
		open func(*testing.T, *Store)
	}{
		{
			name: "reader",
			open: func(t *testing.T, s *Store) {
				if _, err := s.ManagedTips(t.Context(), refs.Root(model.KindAnswer)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "exclusive",
			open: func(t *testing.T, s *Store) {
				if err := s.withManagedExclusive(t.Context(), func(*bolt.DB) error { return nil }); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "writer",
			open: func(t *testing.T, s *Store) {
				if _, err := s.CreateExact(t.Context(), noteOps("next writer note")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "reindex",
			open: func(t *testing.T, s *Store) {
				if err := s.Reindex(t.Context()); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, opener := range openers {
		t.Run("recoverManaged/"+opener.name, func(t *testing.T) {
			s := initStore(t)
			stamp := managed.AnswersStampPath(s.recordsCommonDir)

			var expectedRef string
			var expectedTip model.SHA
			stopAfterCommitBeforeTouch(t, func(ctx context.Context) {
				prepared, err := s.PrepareCreateExact(ctx, answerOps("killed after commit"))
				if err != nil {
					t.Fatal(err)
				}
				expectedRef = prepared.Ref
				expectedTip = prepared.New
				if err := s.PublishRefs(ctx, []gitcmd.RefUpdate{prepared.RefUpdate()}); err != nil {
					t.Fatal(err)
				}
			})

			if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stamp after stop before touch = %v, want os.ErrNotExist", err)
			}
			owed, tips := readRawAuthority(t, s)
			if !owed {
				t.Fatal("answers-stamp-owed key missing after stop before touch")
			}
			if tips[expectedRef] != expectedTip {
				t.Fatalf("committed tip[%s] = %s, want %s", expectedRef, tips[expectedRef], expectedTip)
			}

			opener.open(t, s)

			info, err := os.Stat(stamp)
			if err != nil {
				t.Fatalf("stamp missing after %s open: %v", opener.name, err)
			}
			if owed, _ := readRawAuthority(t, s); owed {
				t.Fatalf("answers-stamp-owed key still set after %s open", opener.name)
			}

			beforeNote := info.ModTime().UnixNano()
			if _, err := s.CreateExact(t.Context(), noteOps("note after clear")); err != nil {
				t.Fatal(err)
			}
			afterNote, err := os.Stat(stamp)
			if err != nil {
				t.Fatal(err)
			}
			if afterNote.ModTime().UnixNano() != beforeNote {
				t.Fatalf("note write after clear moved stamp from %d to %d", beforeNote, afterNote.ModTime().UnixNano())
			}
		})
	}

	t.Run("recoverManaged/advancesExistingStamp", func(t *testing.T) {
		s := initStore(t)
		stamp := managed.AnswersStampPath(s.recordsCommonDir)
		first := create(t, s, answerOps("initial answer"))
		firstRef := refs.For(model.KindAnswer, first.EntityID())
		beforeInfo, err := os.Stat(stamp)
		if err != nil {
			t.Fatal(err)
		}
		prev := beforeInfo.ModTime().UnixNano()

		stopAfterCommitBeforeTouch(t, func(ctx context.Context) {
			if _, err := s.Append(ctx, firstRef, []model.Op{model.SetBody{Body: "updated before kill"}}); err != nil {
				t.Fatal(err)
			}
		})

		midInfo, err := os.Stat(stamp)
		if err != nil {
			t.Fatal(err)
		}
		if midInfo.ModTime().UnixNano() != prev {
			t.Fatalf("stamp moved before touch from %d to %d", prev, midInfo.ModTime().UnixNano())
		}
		if owed, _ := readRawAuthority(t, s); !owed {
			t.Fatal("answers-stamp-owed key missing after stop before touch")
		}

		if _, err := s.ManagedTips(t.Context(), refs.Root(model.KindAnswer)); err != nil {
			t.Fatal(err)
		}
		afterInfo, err := os.Stat(stamp)
		if err != nil {
			t.Fatal(err)
		}
		if afterInfo.ModTime().UnixNano() <= prev {
			t.Fatalf("reader open stamp = %d, want > %d", afterInfo.ModTime().UnixNano(), prev)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("answers-stamp-owed key still set after reader open")
		}
	})

	t.Run("finishReindex", func(t *testing.T) {
		s := initStore(t)
		stamp := managed.AnswersStampPath(s.recordsCommonDir)
		external, err := s.PrepareCreateExact(t.Context(), answerOps("reindexed answer"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordsGit.UpdateRefs(t.Context(), []gitcmd.RefUpdate{external.RefUpdate()}); err != nil {
			t.Fatal(err)
		}

		stopAfterCommitBeforeTouch(t, func(ctx context.Context) {
			if err := s.Reindex(ctx); err != nil {
				t.Fatal(err)
			}
		})

		if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stamp after reindex stop = %v, want os.ErrNotExist", err)
		}
		if ready, err := s.reindexReady(); err != nil || ready {
			t.Fatalf("reindexReady after rename = %t, %v; want false, nil", ready, err)
		}
		owed, tips := readRawAuthority(t, s)
		if !owed {
			t.Fatal("answers-stamp-owed key missing after reindex stop")
		}
		if tips[external.Ref] != external.New {
			t.Fatalf("reindexed tip[%s] = %s, want %s", external.Ref, tips[external.Ref], external.New)
		}

		if _, err := s.ManagedTips(t.Context(), refs.Root(model.KindAnswer)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stamp); err != nil {
			t.Fatalf("stamp missing after reader open: %v", err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("answers-stamp-owed key still set after reader open")
		}
	})

	t.Run("adoptSourceHead", func(t *testing.T) {
		s := initStore(t)
		stamp := managed.AnswersStampPath(s.recordsCommonDir)
		create(t, s, noteOps("seed source head"))
		if _, err := s.SourceHead(t.Context()); err != nil {
			t.Fatal(err)
		}
		path := managed.Path(s.recordsCommonDir)
		behind, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		adopted := create(t, s, answerOps("adopted answer"))
		if _, err := s.SourceHead(t.Context()); err != nil {
			t.Fatal(err)
		}
		adoptedRef := refs.For(model.KindAnswer, adopted.EntityID())
		if err := os.WriteFile(path, behind, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(stamp); err != nil {
			t.Fatal(err)
		}

		stopAfterCommitBeforeTouch(t, func(ctx context.Context) {
			if _, err := s.CreateExact(ctx, noteOps("triggers adoption")); err != nil {
				t.Fatal(err)
			}
		})

		if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stamp after adoption stop = %v, want os.ErrNotExist", err)
		}
		owed, tips := readRawAuthority(t, s)
		if !owed {
			t.Fatal("answers-stamp-owed key missing after adoption stop")
		}
		if tips[adoptedRef] != adopted.Meta().Head {
			t.Fatalf("adopted tip[%s] = %s, want %s", adoptedRef, tips[adoptedRef], adopted.Meta().Head)
		}

		if _, err := s.ManagedTips(t.Context(), refs.Root(model.KindAnswer)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stamp); err != nil {
			t.Fatalf("stamp missing after reader open: %v", err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("answers-stamp-owed key still set after reader open")
		}
	})

	t.Run("adoptSourceHeadNoteOnly", func(t *testing.T) {
		s := initStore(t)
		stamp := managed.AnswersStampPath(s.recordsCommonDir)
		create(t, s, noteOps("seed source head"))
		if _, err := s.SourceHead(t.Context()); err != nil {
			t.Fatal(err)
		}
		path := managed.Path(s.recordsCommonDir)
		behind, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		create(t, s, noteOps("adopted note only"))
		if _, err := s.SourceHead(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, behind, 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := s.CreateExact(t.Context(), noteOps("triggers note adoption")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("note-only adoption created %s: %v", stamp, err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("note-only adoption set answers-stamp-owed key")
		}
	})

	t.Run("importLegacyAuthority", func(t *testing.T) {
		s := initStore(t)
		stamp := managed.AnswersStampPath(s.recordsCommonDir)
		answer := create(t, s, answerOps("legacy answer"))
		answerRef := refs.For(model.KindAnswer, answer.EntityID())
		if err := os.Remove(stamp); err != nil {
			t.Fatal(err)
		}
		convertToLegacyAuthority(t, s)

		stopAfterCommitBeforeTouch(t, func(ctx context.Context) {
			if err := s.ReindexIfMissing(ctx); err != nil {
				t.Fatal(err)
			}
		})

		if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stamp after legacy import stop = %v, want os.ErrNotExist", err)
		}
		owed, tips := readRawAuthority(t, s)
		if !owed {
			t.Fatal("answers-stamp-owed key missing after legacy import stop")
		}
		if tips[answerRef] != answer.Meta().Head {
			t.Fatalf("imported tip[%s] = %s, want %s", answerRef, tips[answerRef], answer.Meta().Head)
		}

		if _, err := s.ManagedTips(t.Context(), refs.Root(model.KindAnswer)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stamp); err != nil {
			t.Fatalf("stamp missing after reader open: %v", err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("answers-stamp-owed key still set after reader open")
		}
	})

	t.Run("importLegacyAuthorityWithoutAnswers", func(t *testing.T) {
		s := initStore(t)
		stamp := managed.AnswersStampPath(s.recordsCommonDir)
		create(t, s, noteOps("legacy note only"))
		convertToLegacyAuthority(t, s)

		if err := s.ReindexIfMissing(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("legacy import without answers created %s: %v", stamp, err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("legacy import without answers set answers-stamp-owed key")
		}
	})
}

func TestAnswersStampFailedTouchLeavesKeyForNextOpener(t *testing.T) {
	t.Run("answerWrite", func(t *testing.T) {
		s := initStore(t)
		ctx := t.Context()
		stamp := managed.AnswersStampPath(s.recordsCommonDir)

		brokenTarget := filepath.Join(t.TempDir(), "missing", "answers.stamp")
		if err := os.Symlink(brokenTarget, stamp); err != nil {
			t.Fatal(err)
		}

		answer, err := s.CreateExact(ctx, answerOps("committed despite touch failure"))
		if err != nil {
			t.Fatalf("answer write failed on touch error: %v", err)
		}
		answerRef := refs.For(model.KindAnswer, answer.EntityID())

		owed, tips := readRawAuthority(t, s)
		if !owed {
			t.Fatal("answers-stamp-owed key missing after failed touch")
		}
		if tips[answerRef] != answer.Meta().Head {
			t.Fatalf("committed tip[%s] = %s, want %s", answerRef, tips[answerRef], answer.Meta().Head)
		}

		readTips, err := s.ManagedTips(ctx, refs.Root(model.KindAnswer))
		if err != nil {
			t.Fatalf("reader failed while touch still fails: %v", err)
		}
		if readTips[answerRef] != answer.Meta().Head {
			t.Fatalf("reader tip[%s] = %s, want %s", answerRef, readTips[answerRef], answer.Meta().Head)
		}
		if owed, _ := readRawAuthority(t, s); !owed {
			t.Fatal("answers-stamp-owed key cleared despite failed touch")
		}

		if err := os.Remove(stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ManagedTips(ctx, refs.Root(model.KindAnswer)); err != nil {
			t.Fatalf("reader after fixing stamp: %v", err)
		}
		info, err := os.Stat(stamp)
		if err != nil {
			t.Fatalf("stamp missing after next opener succeeded: %v", err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("answers-stamp-owed key still set after next opener touched stamp")
		}

		prev := info.ModTime().UnixNano()
		if _, err := s.CreateExact(ctx, noteOps("note after recovery")); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(stamp)
		if err != nil {
			t.Fatal(err)
		}
		if after.ModTime().UnixNano() != prev {
			t.Fatalf("note write moved stamp from %d to %d", prev, after.ModTime().UnixNano())
		}
	})

	t.Run("finishReindex", func(t *testing.T) {
		s := initStore(t)
		ctx := t.Context()
		stamp := managed.AnswersStampPath(s.recordsCommonDir)

		external, err := s.PrepareCreateExact(ctx, answerOps("reindexed despite touch failure"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordsGit.UpdateRefs(ctx, []gitcmd.RefUpdate{external.RefUpdate()}); err != nil {
			t.Fatal(err)
		}
		brokenTarget := filepath.Join(t.TempDir(), "missing", "answers.stamp")
		if err := os.Symlink(brokenTarget, stamp); err != nil {
			t.Fatal(err)
		}

		if err := s.Reindex(ctx); err != nil {
			t.Fatalf("reindex failed on touch error: %v", err)
		}
		owed, tips := readRawAuthority(t, s)
		if !owed {
			t.Fatal("answers-stamp-owed key missing after reindex failed touch")
		}
		if tips[external.Ref] != external.New {
			t.Fatalf("reindexed tip[%s] = %s, want %s", external.Ref, tips[external.Ref], external.New)
		}

		if err := os.Remove(stamp); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ManagedTips(ctx, refs.Root(model.KindAnswer)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stamp); err != nil {
			t.Fatalf("stamp missing after next opener succeeded: %v", err)
		}
		if owed, _ := readRawAuthority(t, s); owed {
			t.Fatal("answers-stamp-owed key still set after next opener touched stamp")
		}
	})
}
