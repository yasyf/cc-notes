package sync_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/refs"
	ccsync "github.com/yasyf/cc-notes/internal/sync"
	"github.com/yasyf/cc-notes/model"
)

func TestSyncWhileAnotherHoldsTheTurnNamesTheHolderAndPushesNothing(t *testing.T) {
	bare := gittest.InitBare(t)
	a := clone(t, bare, "Alice", "alice@example.com")
	note := refs.For(model.KindNote, createNote(t, a, "queued behind a running sync").ID)
	turn, holder, err := a.TakeSyncTurn("origin")
	if err != nil || turn == nil || holder != "" {
		t.Fatalf("TakeSyncTurn(origin) = %v, %q, %v, want the free turn", turn, holder, err)
	}

	report, err := ccsync.Sync(t.Context(), a, "origin", false)
	if err != nil {
		t.Fatalf("Sync while the turn is held: %v", err)
	}
	if want := fmt.Sprintf("by pid %d ", os.Getpid()); report.Rounds != 0 || report.Pushed != 0 || !strings.HasPrefix(report.QueuedBehind, want) {
		t.Fatalf("Sync while the turn is held = %+v, want no rounds and QueuedBehind starting %q", report, want)
	}
	if _, ok := ccRefs(t, bare)[note]; ok {
		t.Fatalf("remote holds %s although the queued sync ran nothing", note)
	}

	if err := turn.Close(); err != nil {
		t.Fatal(err)
	}
	if got := sync(t, a); got.Pushed != 1 || got.QueuedBehind != "" {
		t.Fatalf("Sync once the turn is free = %+v, want the note pushed", got)
	}
}

func TestSyncPushesNewRefsInTheirOwnBatchAndYieldsToAWantedSync(t *testing.T) {
	ccsync.SetPushRefBatch(t, 2)
	bare := gittest.InitBare(t)
	a := clone(t, bare, "Alice", "alice@example.com")
	backlog := make([]string, 2)
	for i := range backlog {
		backlog[i] = refs.For(model.KindNote, createNote(t, a, fmt.Sprintf("backlog %d", i)).ID)
	}
	sync(t, a)
	for _, ref := range backlog {
		appendOps(t, a, ref, model.SetBody{Body: "edited after publishing"})
	}
	fresh := refs.For(model.KindTask, createTask(t, a, "written after the backlog, named after every note", "main").ID)

	hooks, log := t.TempDir(), filepath.Join(t.TempDir(), "pushes")
	hook := fmt.Sprintf(`#!/bin/sh
first=1
[ -e %[1]q ] && first=
{ cat; echo --; } >> %[1]q
if [ -n "$first" ]; then
  for lock in %[2]q/sync-*.lock; do : > "${lock%%.lock}.wanted"; done
fi
`, log, filepath.Join(a.RecordsCommonDir(), "cc-notes"))
	//nolint:gosec // G306: a git pre-receive hook must be executable (0o755) to run.
	if err := os.WriteFile(filepath.Join(hooks, "pre-receive"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, bare, "config", "core.hooksPath", hooks)

	report := sync(t, a)
	if report.Pushed != len(backlog)+1 || report.Rounds != 2 {
		t.Fatalf("Sync of %d edits and one new ref = %+v, want every ref pushed over two runs", len(backlog), report)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	pushes := strings.Split(strings.TrimSuffix(string(data), "--\n"), "--\n")
	if len(pushes) != 2 {
		t.Fatalf("remote saw %d pushes, want the new ref and then the edits after the yield", len(pushes))
	}
	if first := strings.Split(strings.TrimSpace(pushes[0]), "\n"); len(first) != 1 || !strings.Contains(pushes[0], " "+fresh+"\n") {
		t.Fatalf("first push carried %q, want only the new ref %s", first, fresh)
	}
	if second := strings.Split(strings.TrimSpace(pushes[1]), "\n"); len(second) != len(backlog) {
		t.Fatalf("second push carried %d refs, want the %d edits the yield left", len(second), len(backlog))
	}
}
