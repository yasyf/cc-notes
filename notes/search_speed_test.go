package notes

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/model"
)

func TestSearchAllKindsIndexDifferentialAndWarmScale(t *testing.T) {
	c, _ := newWBClient(t)
	ctx := t.Context()
	searchableKinds := []model.Kind{
		model.KindNote, model.KindDoc, model.KindTask, model.KindLog,
		model.KindRunbook, model.KindInvestigation, model.KindPlan, model.KindAnswer,
	}
	assertParity := func(step, query string, f SearchFilter) []model.Snapshot {
		t.Helper()
		got, err := c.Search(ctx, query, f)
		if err != nil {
			t.Fatalf("%s: Search(%q): %v", step, query, err)
		}
		pinned, err := c.s.PinnedKinds(ctx, searchableKinds...)
		if err != nil {
			t.Fatalf("%s: PinnedKinds: %v", step, err)
		}
		want, err := FromStore(pinned).Search(ctx, query, f)
		if err != nil {
			t.Fatalf("%s: oracle Search(%q): %v", step, query, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: Search(%q) mismatch: got %d hits, want %d hits", step, query, len(got), len(want))
		}
		return got
	}

	note, _, err := c.CreateNote(ctx, NoteSpec{Title: "note title", Body: "body quasar-search-token", Tags: []string{"team:core"}})
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := c.CreateDoc(ctx, DocSpec{Title: "doc title", Body: "doc quasar-search-token", When: "when reading", Tags: []string{"team:core"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateTask(ctx, TaskSpec{Title: "task title", Description: "task quasar-search-token", Backlog: true, Labels: []string{"team:core"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateLog(ctx, LogSpec{Title: "log title", Entry: "log quasar-search-token", Tags: []string{"team:core"}}); err != nil {
		t.Fatal(err)
	}
	activeRB, _, err := c.CreateRunbook(ctx, RunbookSpec{Title: "active runbook", Description: "runbook desc", Steps: []string{"step quasar-search-token"}, Labels: []string{"team:core"}})
	if err != nil {
		t.Fatal(err)
	}
	archivedRB, _, err := c.CreateRunbook(ctx, RunbookSpec{Title: "archived runbook", Description: "archived quasar-search-token", Steps: []string{"step"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ArchiveRunbook(ctx, archivedRB.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateInvestigation(ctx, InvestigationSpec{Title: "inv title", Premise: "premise quasar-search-token", Tags: []string{"team:core"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreatePlan(ctx, PlanSpec{Title: "plan title", Body: "plan quasar-search-token", Status: model.PlanApproved, Labels: []string{"team:core"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "answer title", Body: "answer quasar-search-token", Tags: []string{"team:core"}}); err != nil {
		t.Fatal(err)
	}

	if hits := assertParity("all 8 kinds", "quasar-search-token", SearchFilter{Limit: -1}); len(hits) != 8 {
		t.Fatalf("all 8 kinds = %d hits, want 8", len(hits))
	}
	assertParity("phrase", "doc quasar-search-token", SearchFilter{Limit: -1, Phrase: true})
	assertParity("miss", "absent-quasar-token", SearchFilter{Limit: -1})
	assertParity("labeled", "quasar-search-token", SearchFilter{Labels: []string{"team:core"}, Limit: -1})

	for _, kind := range searchableKinds {
		path := filepath.Join(c.s.RecordsCommonDir(), "cc-notes", string(kind)+"-search-v1.sqlite")
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected index %s: %v", path, err)
		}
	}

	edited := "doc nebula-edited-token"
	if _, err := c.EditDoc(ctx, doc.ID, DocEdit{Body: &edited}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveNote(ctx, note.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ArchiveRunbook(ctx, activeRB.ID); err != nil {
		t.Fatal(err)
	}
	if hits := assertParity("after mutations", "quasar-search-token", SearchFilter{Limit: -1}); len(hits) != 5 {
		t.Fatalf("after mutations = %d hits, want 5", len(hits))
	}
	if hits := assertParity("edited doc", "nebula-edited-token", SearchFilter{Limit: -1}); len(hits) != 1 {
		t.Fatalf("edited doc = %d hits, want 1", len(hits))
	}

	docIndexPath := filepath.Join(c.s.RecordsCommonDir(), "cc-notes", "doc-search-v1.sqlite")
	epochBefore, _, _ := readAnswerSearchIndexMeta(t, docIndexPath)
	if err := c.s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	assertParity("after reindex", "nebula-edited-token", SearchFilter{Limit: -1})
	epochAfter, _, _ := readAnswerSearchIndexMeta(t, docIndexPath)
	if epochAfter == epochBefore {
		t.Fatalf("doc search index epoch unchanged after reindex: %q", epochAfter)
	}

	for _, count := range []int{1, 80} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			wc, dir := newWBClient(t)
			wctx := t.Context()
			statusCreate(t, wc, model.CreateDoc{Nonce: model.NewNonce(), Title: "target doc", Body: "beacon-warm-token"})
			statusCreate(t, wc, model.CreateNote{Nonce: model.NewNonce(), Title: "target note", Body: "beacon-warm-token"})
			unrelatedTips := make([]model.SHA, 0, count*4)
			for i := range count {
				unrelatedTips = append(unrelatedTips,
					statusCreate(t, wc, model.CreateDoc{Nonce: model.NewNonce(), Title: fmt.Sprintf("doc %d", i), Body: "unrelated"}).Meta().Head,
					statusCreate(t, wc, model.CreateNote{Nonce: model.NewNonce(), Title: fmt.Sprintf("note %d", i), Body: "unrelated"}).Meta().Head,
					statusCreate(t, wc, model.CreateTask{Nonce: model.NewNonce(), Title: fmt.Sprintf("task %d", i), Type: model.TypeTask}).Meta().Head,
					statusCreate(t, wc, model.CreateLog{Nonce: model.NewNonce(), Title: fmt.Sprintf("log %d", i)}).Meta().Head,
				)
			}
			if hits, err := wc.Search(wctx, "beacon-warm-token", SearchFilter{Limit: -1}); err != nil || len(hits) != 2 {
				t.Fatalf("warm Search = %d, %v", len(hits), err)
			}
			for _, tip := range unrelatedTips {
				removeStatusCommit(t, wc, tip)
			}
			clearClientCache(t, wc, "folds-v7")
			fresh, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fresh.Close() })
			if hits, err := fresh.Search(wctx, "beacon-warm-token", SearchFilter{Limit: -1}); err != nil || len(hits) != 2 {
				t.Fatalf("warm fresh Search hit = %d, %v", len(hits), err)
			}
			if hits, err := fresh.Search(wctx, "absent-warm-token", SearchFilter{Limit: -1}); err != nil || len(hits) != 0 {
				t.Fatalf("warm fresh Search miss = %d, %v", len(hits), err)
			}
			foldsDir := filepath.Join(fresh.s.RecordsCommonDir(), "cc-notes", "folds-v7")
			if _, err := os.Stat(foldsDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("warm Search folded snapshots into %s: err=%v", foldsDir, err)
			}
		})
	}
}

func TestTaskStatusSkipsDoneTaskBodiesScale(t *testing.T) {
	for _, count := range []int{1, 80} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			c, dir := newWBClient(t)
			ctx := t.Context()
			gittest.Git(t, dir, "commit", "--allow-empty", "-q", "-m", "root")
			statusCreate(t, c, model.CreateTask{Nonce: model.NewNonce(), Title: "open backlog", Type: model.TypeTask})
			doneTips := make([]model.SHA, 0, count)
			for i := range count {
				st := model.StatusDone
				if i%2 == 1 {
					st = model.StatusCancelled
				}
				snap := statusCreate(t, c,
					model.CreateTask{Nonce: model.NewNonce(), Title: fmt.Sprintf("closed %d", i), Type: model.TypeTask},
					model.SetStatus{Status: st},
				)
				doneTips = append(doneTips, snap.Meta().Head)
			}
			want, err := c.TaskStatus(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(want.Backlog) != 1 || !want.Backlog[0].Ready {
				t.Fatalf("unexpected backlog: %+v", want.Backlog)
			}
			for _, tip := range doneTips {
				removeStatusCommit(t, c, tip)
			}
			clearStatusFoldCache(t, c)
			fresh, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fresh.Close() })
			got, err := fresh.TaskStatus(ctx)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("TaskStatus with deleted done objects = %#v, %v; want %#v", got, err, want)
			}
			if _, err := fresh.s.ListTasks(ctx); err == nil {
				t.Fatal("deleted done tasks remained foldable")
			}
		})
	}
}

func TestRelevantColdSubprocessBudget(t *testing.T) {
	defer SetRelevantRacyWindow(0)()
	c, dir := newWBClient(t)
	ctx := t.Context()
	if err := os.MkdirAll(filepath.Join(dir, "svc"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "svc", "handler.go"), []byte("package svc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", "svc/handler.go")
	gittest.Git(t, dir, "commit", "-q", "-m", "root")
	root := gittest.Git(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "svc", "handler.go"), []byte("package svc\nconst v = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", "svc/handler.go")
	gittest.Git(t, dir, "commit", "-q", "-m", "second")
	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/main", root)
	gittest.Git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	if _, _, err := c.CreateNote(ctx, NoteSpec{
		Title: "handler note",
		Anchors: AnchorSpec{
			Paths:    []string{"svc/handler.go"},
			Commits:  []string{root},
			Branches: []string{"main"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		statusCreate(t, c, model.CreateNote{Nonce: model.NewNonce(), Title: fmt.Sprintf("unanchored %d", i)})
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := t.TempDir()
	logPath := filepath.Join(wrapper, "git.log")
	script := "#!/bin/sh\nprintf '%s\\037' \"$@\" >> \"$RELEVANT_BUDGET_LOG\"\nprintf '\\n' >> \"$RELEVANT_BUDGET_LOG\"\nexec \"$REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_GIT", realGit)
	t.Setenv("RELEVANT_BUDGET_LOG", logPath)
	t.Setenv("PATH", wrapper+string(os.PathListSeparator)+os.Getenv("PATH"))

	entries, err := c.Relevant(ctx, "svc/handler.go", RelevantFilter{})
	if err != nil {
		t.Fatalf("Relevant: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("Relevant returned %d entries, want 1", len(entries))
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var revList, symbolicRef, configCalls, configLocal, varCalls, varAuthor int
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		args := strings.Split(strings.TrimSuffix(line, "\x1f"), "\x1f")
		for len(args) >= 2 && args[0] == "-C" {
			args = args[2:]
		}
		if len(args) == 0 {
			continue
		}
		switch args[0] {
		case "rev-list":
			revList++
		case "symbolic-ref":
			symbolicRef++
		case "config":
			configCalls++
			if len(args) > 1 && args[1] == "--local" {
				configLocal++
			}
		case "var":
			varCalls++
			if len(args) > 1 && args[1] == "GIT_AUTHOR_IDENT" {
				varAuthor++
			}
		}
	}
	if revList != 0 || symbolicRef != 0 || configCalls > 1 || configLocal != 0 || varCalls > 1 || varAuthor != 0 {
		t.Fatalf("unexpected cold Relevant git subprocess counts: rev-list=%d symbolic-ref=%d config=%d config-local=%d var=%d var-author=%d\nlog:\n%s",
			revList, symbolicRef, configCalls, configLocal, varCalls, varAuthor, string(data))
	}
}
