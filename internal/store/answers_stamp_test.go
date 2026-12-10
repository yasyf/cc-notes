package store

import (
	"errors"
	"os"
	"testing"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/model"
)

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
	prev = winnerMtime
	if err := s.PublishRefs(ctx, []gitcmd.RefUpdate{stale.RefUpdate()}); !errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("stale CAS publish = %v, want ErrCASMismatch", err)
	}
	if got := stampMtime("after failed CAS publish"); got != prev {
		t.Fatalf("failed CAS publish moved stamp from %d to %d", prev, got)
	}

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
	prev = got

	if err := s.Reindex(ctx); err != nil {
		t.Fatalf("unchanged Reindex: %v", err)
	}
	if got := stampMtime("after unchanged Reindex"); got != prev {
		t.Fatalf("unchanged Reindex moved stamp from %d to %d", prev, got)
	}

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
}
