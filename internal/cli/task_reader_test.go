package cli_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/cli"
	"github.com/yasyf/cc-notes/internal/store"
)

// staleTaskJSON mirrors the task stale --json DTO: a task plus its idle seconds.
type staleTaskJSON struct {
	taskJSON
	IdleSeconds int64 `json:"idle_seconds"`
}

func TestTaskStaleThreshold(t *testing.T) {
	dir := initRepo(t)
	claimed := addTask(t, dir, "Claimed work")
	mustRun(t, dir, "task", "claim", claimed.ID)

	if out := mustRun(t, dir, "task", "stale", "--idle-after", "8760h"); out != "" {
		t.Fatalf("stale --idle-after 8760h = %q, want empty", out)
	}

	out := mustRun(t, dir, "task", "stale", "--idle-after", "0s")
	if !strings.Contains(out, claimed.ID[:7]) || !strings.Contains(out, "\tidle ") {
		t.Fatalf("stale --idle-after 0s = %q, want %s with an idle marker", out, claimed.ID[:7])
	}

	dtos := mustJSON[[]staleTaskJSON](t, mustRun(t, dir, "task", "stale", "--idle-after", "0s", "--json"))
	if len(dtos) != 1 || dtos[0].ID != claimed.ID {
		t.Fatalf("stale json = %+v, want only %s", dtos, claimed.ID)
	}
	if dtos[0].IdleSeconds < 0 {
		t.Fatalf("idle_seconds = %d, want >= 0", dtos[0].IdleSeconds)
	}
}

func TestTaskStaleOnlyInProgress(t *testing.T) {
	dir := initRepo(t)
	addTask(t, dir, "Open task")
	done := addTask(t, dir, "Done task")
	mustRun(t, dir, "task", "done", done.ID)
	cancelled := addTask(t, dir, "Cancelled task")
	mustRun(t, dir, "task", "cancel", cancelled.ID)
	inProgress := addTask(t, dir, "In progress task")
	mustRun(t, dir, "task", "claim", inProgress.ID)

	out := mustRun(t, dir, "task", "stale", "--idle-after", "0s")
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, inProgress.ID[:7]) {
		t.Fatalf("stale = %q, want only the in-progress task %s", out, inProgress.ID[:7])
	}
}

func TestTaskArchivedThreshold(t *testing.T) {
	dir := initRepo(t)
	done := addTask(t, dir, "Done task")
	mustRun(t, dir, "task", "done", done.ID)

	out := mustRun(t, dir, "task", "archived", "--closed-before", "0s")
	if !strings.Contains(out, done.ID[:7]) || strings.Count(out, "\n") != 1 {
		t.Fatalf("archived --closed-before 0s = %q, want %s", out, done.ID[:7])
	}

	if out := mustRun(t, dir, "task", "archived", "--closed-before", "8760h"); out != "" {
		t.Fatalf("archived --closed-before 8760h = %q, want empty", out)
	}

	out = mustRun(t, dir, "task", "archived", "--closed-before", "2099-01-01T00:00:00Z")
	if !strings.Contains(out, done.ID[:7]) {
		t.Fatalf("archived --closed-before absolute = %q, want %s", out, done.ID[:7])
	}
}

func TestTaskListExcludesArchived(t *testing.T) {
	dir := initRepo(t)
	addTask(t, dir, "Open task")
	done := addTask(t, dir, "Done task")
	mustRun(t, dir, "task", "done", done.ID)

	all := mustRun(t, dir, "task", "list", "--all")
	if !strings.Contains(all, done.ID[:7]) {
		t.Fatalf("list --all = %q, want fresh done task %s (not yet archived)", all, done.ID[:7])
	}
	withArchived := mustRun(t, dir, "task", "list", "--all", "--include-archived")
	if !strings.Contains(withArchived, done.ID[:7]) {
		t.Fatalf("list --all --include-archived = %q, want %s", withArchived, done.ID[:7])
	}
}

func TestTaskBacklog(t *testing.T) {
	dir := initRepo(t)
	back := addTask(t, dir, "Backlog item", "--backlog")
	addTask(t, dir, "Branch item")
	closed := addTask(t, dir, "Closed backlog", "--backlog")
	mustRun(t, dir, "task", "done", closed.ID)

	out := mustRun(t, dir, "task", "backlog")
	if !strings.Contains(out, back.ID[:7]) || strings.Count(out, "\n") != 1 {
		t.Fatalf("task backlog = %q, want only the open backlog task %s", out, back.ID[:7])
	}
	if equiv := mustRun(t, dir, "task", "list", "--backlog", "--status", "open"); equiv != out {
		t.Fatalf("task backlog = %q, want it to equal task list --backlog --status open = %q", out, equiv)
	}
}

type taskShowJSON struct {
	taskJSON
	Children []string `json:"children,omitempty"`
}

func TestTaskShowSingleAndMany(t *testing.T) {
	dir := initRepo(t)
	parent := addTask(t, dir, "Parent task", "--body", "parent body")
	child := addTask(t, dir, "Child task", "--backlog", "--parent", parent.ID, "--blocked-by", parent.ID)
	other := addTask(t, dir, "Other branch", "--branch", "feat")
	mustRun(t, dir, "task", "done", other.ID, "--no-commit")

	rawOne := mustRun(t, dir, "task", "show", parent.ID, "--json")
	if !strings.HasPrefix(rawOne, "{") {
		t.Fatalf("one-id json = %q, want JSON object", rawOne)
	}
	one := mustJSON[taskShowJSON](t, rawOne)
	if one.ID != parent.ID || one.Title != "Parent task" || one.Description != "parent body" {
		t.Fatalf("one-id show = %+v", one)
	}
	if !slices.Equal(one.Blocks, []string{child.ID}) || !slices.Equal(one.Children, []string{child.ID}) {
		t.Fatalf("one-id relations blocks=%v children=%v, want [%s]", one.Blocks, one.Children, child.ID)
	}

	textOne := mustRun(t, dir, "task", "show", parent.ID)
	if !strings.HasPrefix(textOne, "id: "+parent.ID+"\n") || !strings.Contains(textOne, "blocks: "+child.ID[:7]+"\n") {
		t.Fatalf("one-id text = %q", textOne)
	}

	rawMany := mustRun(t, dir, "task", "show", "--json", other.ID[:7], child.ID, parent.ID)
	if !strings.HasPrefix(rawMany, "[") {
		t.Fatalf("many-id json = %q, want JSON array", rawMany)
	}
	many := mustJSON[[]taskShowJSON](t, rawMany)
	if len(many) != 3 {
		t.Fatalf("many-id len = %d, want 3", len(many))
	}
	if many[0].ID != other.ID || many[0].Status != "done" || many[0].Branch != "feat" {
		t.Fatalf("many[0] = %+v, want done feat task %s", many[0], other.ID)
	}
	if many[1].ID != child.ID || many[1].Branch != "" || !slices.Equal(many[1].BlockedBy, []string{parent.ID}) {
		t.Fatalf("many[1] = %+v, want backlog child %s", many[1], child.ID)
	}
	if many[2].ID != parent.ID || many[2].Description != "parent body" || !slices.Equal(many[2].Blocks, []string{child.ID}) || !slices.Equal(many[2].Children, []string{child.ID}) {
		t.Fatalf("many[2] = %+v, want parent %s", many[2], parent.ID)
	}

	textMany := mustRun(t, dir, "task", "show", parent.ID, child.ID)
	if want := textOne + "\n" + mustRun(t, dir, "task", "show", child.ID); textMany != want {
		t.Fatalf("many-id text =\n%s\nwant:\n%s", textMany, want)
	}

	if _, _, err := runCLI(t, dir, "task", "show"); cli.ExitCode(err) != 2 {
		t.Fatalf("task show 0 args err = %v (exit %d), want exit 2", err, cli.ExitCode(err))
	}
	if stdout, _, err := runCLI(t, dir, "task", "show", parent.ID, "deadbeef"); !errors.Is(err, store.ErrNotFound) || cli.ExitCode(err) != 3 || stdout != "" {
		t.Fatalf("task show missing id stdout=%q err=%v (exit %d), want empty stdout and exit 3", stdout, err, cli.ExitCode(err))
	}
	var ambiguous *store.AmbiguousError
	if stdout, _, err := runCLI(t, dir, "task", "show", parent.ID, ""); !errors.As(err, &ambiguous) || cli.ExitCode(err) != 5 || stdout != "" {
		t.Fatalf("task show ambiguous id stdout=%q err=%v (exit %d), want empty stdout and exit 5", stdout, err, cli.ExitCode(err))
	}
}
