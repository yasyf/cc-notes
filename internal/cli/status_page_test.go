package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

func assertValidPageSchema(t *testing.T, raw []byte) uiPage {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("page JSON invalid: %v\n%s", err, raw)
	}
	for k := range doc {
		if k != "title" && k != "summary" && k != "glance" && k != "blocks" {
			t.Errorf("unexpected top-level field %q", k)
		}
	}
	var page uiPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("unmarshal uiPage: %v", err)
	}
	if page.Title == "" {
		t.Error("title must be non-empty")
	}
	validTones := map[string]bool{"plain": true, "info": true, "good": true, "warn": true, "bad": true}
	if !validTones[page.Glance.Tone] || page.Glance.Status == "" || page.Glance.Next == "" {
		t.Errorf("invalid glance: %+v", page.Glance)
	}
	if len(page.Blocks) == 0 {
		t.Fatalf("blocks must have minItems >= 1")
	}
	rawBlocks := doc["blocks"].([]any)
	for i, b := range page.Blocks {
		m := rawBlocks[i].(map[string]any)
		switch b.Kind {
		case "table":
			if len(b.Columns) == 0 || len(b.Rows) == 0 {
				t.Errorf("blocks[%d] table must have non-empty columns and rows", i)
			}
			if _, ok := m["tone"]; ok {
				t.Errorf("blocks[%d] table must not carry tone", i)
			}
			if _, ok := m["state"]; ok {
				t.Errorf("blocks[%d] table must not carry state", i)
			}
			for r, row := range b.Rows {
				if len(row) != len(b.Columns) {
					t.Errorf("blocks[%d].rows[%d] has %d cells, want %d", i, r, len(row), len(b.Columns))
				}
			}
		case "callout":
			if b.Text == "" || (b.Tone != "" && !validTones[b.Tone]) {
				t.Errorf("blocks[%d] invalid callout: %+v", i, b)
			}
		case "status":
			if b.State == "" || b.Text == "" {
				t.Errorf("blocks[%d] invalid status: %+v", i, b)
			}
		default:
			t.Errorf("blocks[%d] unexpected kind %q", i, b.Kind)
		}
	}
	return page
}

func makeTask(i int, title string) model.Task {
	return model.Task{
		ID:       model.EntityID(fmt.Sprintf("%040x", i+1)),
		Title:    title,
		Status:   model.StatusOpen,
		Priority: model.Priority(i % 4),
	}
}

func TestBuildStatusPageCapsTablesAt25WithTotals(t *testing.T) {
	backlog := make([]notes.StatusBacklogTask, 0, 58)
	for i := range 30 {
		backlog = append(backlog, notes.StatusBacklogTask{Task: makeTask(i, fmt.Sprintf("ready-%d", i)), Ready: true})
	}
	for i := range 28 {
		bt := makeTask(100+i, fmt.Sprintf("blocked-%d", i))
		bt.BlockedBy = []model.EntityID{model.EntityID(fmt.Sprintf("%040x", i+1))}
		backlog = append(backlog, notes.StatusBacklogTask{Task: bt, Ready: false})
	}
	inProg := make([]notes.StatusTask, 0, 27)
	for i := range 27 {
		task := makeTask(200+i, fmt.Sprintf("wip-%d", i))
		task.Status = model.StatusInProgress
		inProg = append(inProg, notes.StatusTask{Task: task, Stale: i == 0})
	}
	branchTasks := make([]model.Task, 0, 26)
	for i := range 26 {
		branchTasks = append(branchTasks, makeTask(300+i, fmt.Sprintf("branch-%d", i)))
	}
	runs := make([]notes.StatusRun, 0, 29)
	for i := range 29 {
		runs = append(runs, notes.StatusRun{
			Runbook: model.EntityID(fmt.Sprintf("%040x", 400+i)),
			Title:   fmt.Sprintf("runbook-%d", i),
			Run:     model.RunbookRun{ID: fmt.Sprintf("run%04d", i), Runner: "alice"},
		})
	}
	report := notes.StatusReport{
		Branch:     "feature/board",
		Backlog:    backlog,
		YourBranch: branchTasks,
		InProgress: []notes.StatusAssignee{{Assignee: "alice", Tasks: inProg}},
		Runs:       runs,
	}

	raw, err := json.Marshal(buildStatusPage(report, false))
	if err != nil {
		t.Fatal(err)
	}
	page := assertValidPageSchema(t, raw)

	wantTotals := map[string]int{
		"In progress (27)":                27,
		"Your branch: feature/board (26)": 26,
		"Ready (30)":                      30,
		"Blocked (28)":                    28,
		"Runs in flight (29)":             29,
	}
	seen := map[string]bool{}
	for _, b := range page.Blocks {
		total, ok := wantTotals[b.Title]
		if !ok {
			continue
		}
		seen[b.Title] = true
		if len(b.Rows) != statusPageRowCap {
			t.Errorf("%s has %d rows, want cap %d", b.Title, len(b.Rows), statusPageRowCap)
		}
		wantNote := fmt.Sprintf("Showing %d of %d", statusPageRowCap, total)
		if b.Text != wantNote {
			t.Errorf("%s text = %q, want %q", b.Title, b.Text, wantNote)
		}
		if strings.HasPrefix(b.Title, "Ready") || strings.HasPrefix(b.Title, "Blocked") {
			if b.Group != "backlog" || b.Tab != b.Title {
				t.Errorf("%s group/tab = %q/%q, want backlog/%q", b.Title, b.Group, b.Tab, b.Title)
			}
		}
	}
	if len(seen) != len(wantTotals) {
		t.Fatalf("saw capped tables %v, want %v", seen, wantTotals)
	}
	if page.Glance.Tone != "warn" || !strings.Contains(page.Glance.Next, "1 stale lease") {
		t.Errorf("glance = %+v, want warn tone and stale-lease next", page.Glance)
	}
}

func TestBuildStatusPageDecisions(t *testing.T) {
	t.Run("empty board emits records table and good tone", func(t *testing.T) {
		raw, err := json.Marshal(buildStatusPage(notes.StatusReport{}, false))
		if err != nil {
			t.Fatal(err)
		}
		page := assertValidPageSchema(t, raw)
		if page.Glance.Tone != "good" || page.Glance.Next != "No open work" {
			t.Errorf("glance = %+v, want good / No open work", page.Glance)
		}
		if len(page.Blocks) != 1 || page.Blocks[0].Title != "Records" {
			t.Errorf("blocks = %+v, want sole Records table", page.Blocks)
		}
	})

	t.Run("empty board with --tasks falls back to status block", func(t *testing.T) {
		raw, err := json.Marshal(buildStatusPage(notes.StatusReport{}, true))
		if err != nil {
			t.Fatal(err)
		}
		page := assertValidPageSchema(t, raw)
		if len(page.Blocks) != 1 || page.Blocks[0].Kind != "status" {
			t.Errorf("blocks = %+v, want sole status block", page.Blocks)
		}
	})

	t.Run("only ready backlog omits tab group and cap note", func(t *testing.T) {
		report := notes.StatusReport{
			Backlog: []notes.StatusBacklogTask{{Task: makeTask(0, "solo task"), Ready: true}},
		}
		raw, err := json.Marshal(buildStatusPage(report, true))
		if err != nil {
			t.Fatal(err)
		}
		page := assertValidPageSchema(t, raw)
		if len(page.Blocks) != 1 {
			t.Fatalf("len(blocks) = %d, want 1", len(page.Blocks))
		}
		b := page.Blocks[0]
		if b.Group != "" || b.Tab != "" || b.Text != "" {
			t.Errorf("sole ready block has group=%q tab=%q text=%q, want all empty", b.Group, b.Tab, b.Text)
		}
		if page.Glance.Tone != "info" || !strings.Contains(page.Glance.Next, "solo task") {
			t.Errorf("glance = %+v, want info tone naming solo task", page.Glance)
		}
	})

	t.Run("skipped ops preempts next and adds warning callout", func(t *testing.T) {
		report := notes.StatusReport{
			Backlog:    []notes.StatusBacklogTask{{Task: makeTask(0, "ready task"), Ready: true}},
			SkippedOps: 2,
		}
		raw, err := json.Marshal(buildStatusPage(report, true))
		if err != nil {
			t.Fatal(err)
		}
		page := assertValidPageSchema(t, raw)
		if page.Glance.Tone != "warn" || !strings.Contains(page.Glance.Next, "2 skipped op") {
			t.Errorf("glance = %+v, want warn tone and upgrade next", page.Glance)
		}
		if page.Blocks[0].Kind != "callout" || page.Blocks[0].Tone != "warn" {
			t.Errorf("first block = %+v, want warn callout", page.Blocks[0])
		}
	})

	t.Run("held unblocked backlog task explains assignee hold", func(t *testing.T) {
		held := makeTask(0, "held task")
		held.Assignee = "Bob <bob@example.com>"
		report := notes.StatusReport{
			Backlog: []notes.StatusBacklogTask{{Task: held, Ready: false}},
		}
		page := buildStatusPage(report, true)
		if !slices.Equal(page.Blocks[0].Columns, []string{"Title", "Blocked by", "ID", "Priority"}) {
			t.Errorf("blocked columns = %v", page.Blocks[0].Columns)
		}
		if got := page.Blocks[0].Rows[0][1]; got != "held by Bob" {
			t.Errorf("blocked_by cell = %v, want held by Bob", got)
		}
	})

	t.Run("in-progress backlog tasks stay out of blocked and strip assignee email", func(t *testing.T) {
		wip := makeTask(0, "active task")
		wip.Status = model.StatusInProgress
		wip.Assignee = "Alice Worker <alice@example.com>"
		blocked := makeTask(1, "waiting task")
		blocked.BlockedBy = []model.EntityID{wip.ID}
		report := notes.StatusReport{
			Backlog: []notes.StatusBacklogTask{
				{Task: wip, Ready: false},
				{Task: blocked, Ready: false},
			},
			InProgress: []notes.StatusAssignee{{
				Assignee: wip.Assignee,
				Tasks:    []notes.StatusTask{{Task: wip, Stale: true}},
			}},
		}
		page := buildStatusPage(report, true)
		if page.Title != "Task board: 1 in progress, 0 ready, 1 blocked" {
			t.Errorf("title = %q, want 1 in progress, 0 ready, 1 blocked", page.Title)
		}
		if !slices.Equal(page.Blocks[0].Columns, []string{"Title", "Lease", "Assignee", "ID", "Priority"}) {
			t.Errorf("in-progress columns = %v", page.Blocks[0].Columns)
		}
		if got := page.Blocks[0].Rows[0][2]; got != "Alice Worker" {
			t.Errorf("assignee cell = %v, want Alice Worker", got)
		}
		if len(page.Blocks[1].Rows) != 1 || page.Blocks[1].Rows[0][0] != "waiting task" {
			t.Errorf("blocked rows = %+v, want only waiting task", page.Blocks[1].Rows)
		}
	})

	t.Run("branch tasks and runs lead with title and strip actor email", func(t *testing.T) {
		bt := makeTask(0, "branch work")
		bt.Assignee = "Alice Worker <alice@example.com>"
		report := notes.StatusReport{
			Branch:     "feat/x",
			YourBranch: []model.Task{bt},
			Runs: []notes.StatusRun{{
				Runbook: model.EntityID(fmt.Sprintf("%040x", 9)),
				Title:   "nightly check",
				Run:     model.RunbookRun{ID: "run0001", Runner: "CI Bot <ci@example.com>"},
			}},
		}
		page := buildStatusPage(report, false)
		if !slices.Equal(page.Blocks[0].Columns, []string{"Title", "Status", "Assignee", "ID", "Priority"}) || page.Blocks[0].Rows[0][0] != "branch work" || page.Blocks[0].Rows[0][2] != "Alice Worker" {
			t.Errorf("your-branch block = %+v", page.Blocks[0])
		}
		if !slices.Equal(page.Blocks[1].Columns, []string{"Title", "Lease", "Runner", "Runbook", "Run"}) || page.Blocks[1].Rows[0][0] != "nightly check" || page.Blocks[1].Rows[0][2] != "CI Bot" {
			t.Errorf("runs block = %+v", page.Blocks[1])
		}
	})
}

func TestStatusPageCLIWriteRefreshAndFailures(t *testing.T) {
	dir := gittest.InitRepo(t)
	session := "--session " + filepath.Base(dir) + "-tasks-board\n"
	run := func(args ...string) (string, string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--repo", dir}, args...))
		err := cmd.Execute()
		return out.String(), errBuf.String(), err
	}

	// Failure mode: --page and --json are mutually exclusive (exit 2).
	if _, _, err := run("status", "--json", "--page", filepath.Join(t.TempDir(), "x.page.json")); ExitCode(err) != 2 {
		t.Fatalf("status --json --page: exit = %d (%v), want 2", ExitCode(err), err)
	}
	// Failure mode: blank --page path rejected as usage (exit 2).
	if _, _, err := run("status", "--page", "   "); ExitCode(err) != 2 {
		t.Fatalf("status --page blank: exit = %d (%v), want 2", ExitCode(err), err)
	}
	// Failure mode: missing parent directory fails cleanly.
	if _, _, err := run("status", "--page", filepath.Join(t.TempDir(), "no-such-dir", "board.page.json")); err == nil {
		t.Fatal("status --page in missing dir: got nil error, want error")
	}

	// Seed two backlog tasks (one blocking the other) and write to a file.
	out1, _, err := run("task", "add", "First task", "--backlog", "--json")
	if err != nil {
		t.Fatalf("task add 1: %v", err)
	}
	var t1 struct{ ID string }
	if err := json.Unmarshal([]byte(out1), &t1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("task", "add", "Blocked task", "--backlog", "--blocked-by", t1.ID); err != nil {
		t.Fatalf("task add 2: %v", err)
	}

	pageFile := filepath.Join(t.TempDir(), "tasks-board.page.json")
	stdout, _, err := run("status", "--page", pageFile)
	if err != nil {
		t.Fatalf("status --page: %v", err)
	}
	if !strings.Contains(stdout, "wrote "+pageFile) || !strings.Contains(stdout, "cc-present show "+pageFile+" "+session) {
		t.Fatalf("stdout = %q, want wrote + publish hint with fixed session name", stdout)
	}
	if strings.Contains(stdout, `"blocks"`) {
		t.Fatalf("stdout dumped raw page JSON instead of compact summary: %q", stdout)
	}
	raw, err := os.ReadFile(pageFile)
	if err != nil {
		t.Fatal(err)
	}
	page := assertValidPageSchema(t, raw)
	if page.Title != "Task board: 0 in progress, 1 ready, 1 blocked" {
		t.Errorf("title = %q", page.Title)
	}

	// Refresh after starting the first task: same file, updated counts, same session hint.
	if _, _, err := run("task", "start", t1.ID); err != nil {
		t.Fatalf("task start: %v", err)
	}
	stdout2, _, err := run("status", "--page", pageFile)
	if err != nil {
		t.Fatalf("status --page refresh: %v", err)
	}
	if !strings.Contains(stdout2, session) {
		t.Fatalf("refresh stdout = %q, want same %q", stdout2, session)
	}
	raw2, err := os.ReadFile(pageFile)
	if err != nil {
		t.Fatal(err)
	}
	page2 := assertValidPageSchema(t, raw2)
	if page2.Title != "Task board: 1 in progress, 0 ready, 1 blocked" {
		t.Errorf("refreshed title = %q", page2.Title)
	}

	// --page - streams raw JSON to stdout without a publish hint.
	dashOut, _, err := run("status", "--page", "-")
	if err != nil {
		t.Fatalf("status --page -: %v", err)
	}
	pageDash := assertValidPageSchema(t, []byte(dashOut))
	if pageDash.Title != page2.Title {
		t.Errorf("dash title = %q, want %q", pageDash.Title, page2.Title)
	}
}

func TestPageSessionNameSeparatesRepos(t *testing.T) {
	for _, tc := range []struct{ commonDir, path, want string }{
		{"/src/api/.git", "/tmp/board.page.json", "api-board"},
		{"/src/web/.git", "/tmp/board.page.json", "web-board"},
		{"/src/api/.git", "api-board.page.json", "api-board"},
		{"/src/api.git", "board.json", "api-board"},
		{"/src/app/.git/modules/lib", "board.page.json", "lib-board"},
		{"/src/site.js/.git", "my board.page.json", "site-js-my-board"},
		{"/src/api/.git", ".page.json", "api"},
	} {
		if got := pageSessionName(tc.commonDir, tc.path); got != tc.want {
			t.Errorf("pageSessionName(%q, %q) = %q, want %q", tc.commonDir, tc.path, got, tc.want)
		}
	}
}
