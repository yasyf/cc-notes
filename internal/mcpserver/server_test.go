package mcpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yasyf/cc-notes/internal/cli"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/mcpserver"
	"github.com/yasyf/cc-notes/internal/store"
)

func initRepo(t *testing.T) string {
	t.Helper()
	dir := gittest.InitRepo(t)
	t.Setenv("HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	gittest.Git(t, dir, "add", "seed.txt")
	gittest.Git(t, dir, "commit", "-q", "-m", "seed")
	t.Setenv("CC_NOTES_ACTOR", "Agent A <a@example.com>")
	t.Chdir(dir)
	return dir
}

func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	return connectWith(t, mcpserver.Config{Version: "test", NewRoot: cli.NewRootCmd, Label: cli.Label, Message: cli.Message, Hint: cli.Hint})
}

func connectWith(t *testing.T, cfg mcpserver.Config) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	srv := mcpserver.New(cfg)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func toolText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func primaryText(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	tc, _ := res.Content[0].(*mcp.TextContent)
	if tc == nil {
		return ""
	}
	return tc.Text
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("tool %s returned an error result: %s", name, toolText(res))
	}
	return primaryText(res)
}

func decode[T any](t *testing.T, raw string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}
	return v
}

func ackID(t *testing.T, raw string) string {
	t.Helper()
	return decode[struct {
		ID string `json:"id"`
	}](t, raw).ID
}

func show[T any](t *testing.T, cs *mcp.ClientSession, tool, id string) T {
	t.Helper()
	return decode[T](t, call(t, cs, tool, map[string]any{"id": id}))
}

type noteOut struct {
	ID         string  `json:"id"`
	Body       string  `json:"body"`
	VerifiedAt *string `json:"verified_at"`
	VerifiedBy *string `json:"verified_by"`
}

type noteSummaryOut struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Drift      string  `json:"drift"`
	Body       string  `json:"body"`
	VerifiedAt *string `json:"verified_at"`
	VerifiedBy *string `json:"verified_by"`
}

type logOut struct {
	ID      string `json:"id"`
	Entries []struct {
		Text string `json:"text"`
	} `json:"entries"`
}

type taskOut struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Assignee string `json:"assignee"`
}

type answerSummaryOut struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Body         string   `json:"body"`
	Tags         []string `json:"tags"`
	SupersededBy []string `json:"superseded_by"`
}

func TestAnswerLifecycle(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	first := decode[answerSummaryOut](t, call(t, cs, "answer_add", map[string]any{
		"title":          "Which cache backend?",
		"body":           "Redis",
		"retrieval_text": "Cache backend choice: use Redis.",
		"labels":         []string{"scope:durable", "header:Cache"},
	}))
	if first.Body != "Redis" || first.Title != "Which cache backend?" {
		t.Fatalf("answer_add ack = %+v, want the question and its answer", first)
	}
	type answerFullOut struct {
		ID            string `json:"id"`
		Body          string `json:"body"`
		RetrievalText string `json:"retrieval_text"`
	}
	shownFirst := decode[answerFullOut](t, call(t, cs, "answer_show", map[string]any{"id": first.ID}))
	if shownFirst.RetrievalText != "Cache backend choice: use Redis." || shownFirst.Body != "Redis" {
		t.Fatalf("answer_show after add = %+v", shownFirst)
	}
	decode[answerSummaryOut](t, call(t, cs, "answer_add", map[string]any{
		"title":  "Which queue backend?",
		"body":   "NATS",
		"labels": []string{"scope:durable"},
	}))

	listed := decode[[]answerSummaryOut](t, call(t, cs, "answer_list", map[string]any{"labels": []string{"scope:durable"}, "limit": 1}))
	if len(listed) != 1 || listed[0].Body == "" {
		t.Fatalf("answer_list limit 1 = %+v, want one row carrying its body", listed)
	}
}

func TestAnswerSearchPhrase(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	phraseHit := decode[answerSummaryOut](t, call(t, cs, "answer_add", map[string]any{
		"title": "Restart policy",
		"body":  "restart the service for the and check",
	}))
	decode[answerSummaryOut](t, call(t, cs, "answer_add", map[string]any{
		"title": "Other policy",
		"body":  "the service check and restart",
	}))

	got := decode[[]answerSummaryOut](t, call(t, cs, "answer_search", map[string]any{
		"query":  "  the and check  ",
		"phrase": true,
	}))
	if len(got) != 1 || got[0].ID != phraseHit.ID {
		t.Fatalf("answer_search phrase = %+v, want [%s]", got, phraseHit.ID)
	}
}

func TestNoteAddShow(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	ack := decode[noteSummaryOut](t, call(t, cs, "note_add", map[string]any{"title": "Fact", "body": "v1"}))
	if ack.Title != "Fact" {
		t.Fatalf("ack = %+v, want the title", ack)
	}
	if ack.Body != "" || ack.VerifiedAt != nil || ack.VerifiedBy != nil {
		t.Fatalf("note_add ack = %+v, want a summary with no body and no verification stamps", ack)
	}

	added := show[noteOut](t, cs, "show", ack.ID)
	if added.Body != "v1" {
		t.Fatalf("show body = %q, want v1", added.Body)
	}
	if added.VerifiedBy == nil || *added.VerifiedBy != "Agent A <a@example.com>" {
		t.Fatalf("note not born-verified: %+v", added)
	}
}

func TestTaskAddShow(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	added := decode[taskOut](t, call(t, cs, "task_add", map[string]any{
		"title": "Wire the layer",
	}))
	if added.Status != "open" || added.Assignee != "" {
		t.Fatalf("added = %+v, want open and unassigned", added)
	}

	withCrit := decode[taskOut](t, call(t, cs, "task_add", map[string]any{
		"title":    "Has criteria",
		"criteria": []string{"compiles clean"},
	}))
	if withCrit.Status != "open" {
		t.Fatalf("with-criteria add = %+v, want open", withCrit)
	}
	shown := show[struct {
		Criteria []struct {
			Text   string `json:"text"`
			Status string `json:"status"`
		} `json:"criteria"`
	}](t, cs, "show", withCrit.ID)
	if len(shown.Criteria) != 1 || shown.Criteria[0].Text != "compiles clean" || shown.Criteria[0].Status != "pending" {
		t.Fatalf("task criteria = %+v, want one pending criterion", shown.Criteria)
	}
}

type planOut struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Status   string   `json:"status"`
	Tasks    []string `json:"tasks"`
	Comments []struct {
		Body string `json:"body"`
	} `json:"comments"`
}

type planSummaryOut struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Body    string   `json:"body"`
	Outcome string   `json:"outcome"`
	Tasks   []string `json:"tasks"`
}

func TestPlanAddCommentShow(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	const body = "## Context\nthe fold drops plans\n\n## Approach\n1. add the kind"
	addAck := decode[planSummaryOut](t, call(t, cs, "plan_add", map[string]any{
		"title":    "Add the plan kind",
		"body":     body,
		"approved": true,
		"paths":    []string{"internal/fold"},
	}))
	if addAck.Status != "approved" {
		t.Fatalf("add ack = %+v, want approved", addAck)
	}
	if addAck.Body != "" || addAck.Tasks != nil {
		t.Fatalf("plan_add ack = %+v, want a summary with no body and no task roll-up", addAck)
	}

	id := addAck.ID
	recorded := show[planOut](t, cs, "show", id)
	if recorded.Body != body {
		t.Fatalf("recorded body = %q, want the plan verbatim", recorded.Body)
	}

	taskID := ackID(t, call(t, cs, "task_add", map[string]any{
		"title":                  "Fold the plan kind",
		"no_validation_criteria": true,
		"plan":                   id,
	}))
	if rolled := show[planOut](t, cs, "show", id); len(rolled.Tasks) != 1 || rolled.Tasks[0] != taskID {
		t.Fatalf("plan tasks = %v, want the inverted pointer to %s", rolled.Tasks, taskID)
	}

	call(t, cs, "plan_comment", map[string]any{"id": id, "body": "revision round two"})
	commented := show[planOut](t, cs, "show", id)
	if len(commented.Comments) != 1 || commented.Comments[0].Body != "revision round two" {
		t.Fatalf("comments = %+v, want the appended comment", commented.Comments)
	}
}

func TestErrorMappingCarriesLabel(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "show", Arguments: map[string]any{"id": "deadbeef"}})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.IsError {
		t.Fatalf("bogus show did not return an error result: %s", toolText(res))
	}
	if got := toolText(res); !strings.Contains(got, "not-found") {
		t.Fatalf("error text = %q, want it to carry the not-found label", got)
	}
}

func TestListToolsInventory(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	got := make([]string, len(res.Tools))
	for i, tool := range res.Tools {
		got[i] = tool.Name
	}
	slices.Sort(got)

	want := []string{
		"answer_add",
		"answer_list",
		"answer_search",
		"answer_show",
		"ledger_row_list",
		"ledger_row_set",
		"ledger_show",
		"log_add",
		"log_append",
		"note_add",
		"papercut",
		"plan_add",
		"plan_comment",
		"relevant",
		"search",
		"show",
		"status",
		"task_add",
	}
	if !slices.Equal(got, want) {
		t.Errorf("registered tools = %v (%d), want %v (%d)", got, len(got), want, len(want))
	}

	const maxToolListBytes = 19_000
	wire, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal tools/list: %v", err)
	}
	if len(wire) > maxToolListBytes {
		t.Errorf("tools/list payload = %d bytes, want <= %d", len(wire), maxToolListBytes)
	}

	const maxInstructionsBytes = 600
	instr := cs.InitializeResult().Instructions
	if len(instr) > maxInstructionsBytes || !strings.Contains(instr, "ccn --help") || !strings.Contains(instr, "using-cc-notes") {
		t.Errorf("server instructions = %d bytes, want <= %d containing ccn --help and using-cc-notes: %q", len(instr), maxInstructionsBytes, instr)
	}
}

func TestMarkerLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := mcpserver.WriteMarker(dir); err != nil {
		t.Fatalf("WriteMarker: %v", err)
	}
	self := filepath.Join(dir, fmt.Sprintf("%d.json", os.Getpid()))
	if _, err := os.Stat(self); err != nil {
		t.Fatalf("own marker missing after WriteMarker: %v", err)
	}

	deadPID := reapedPID(t)
	dead := filepath.Join(dir, fmt.Sprintf("%d.json", deadPID))
	data, _ := json.Marshal(mcpserver.Marker{PID: deadPID, StartedAt: 1})
	if err := os.WriteFile(dead, data, 0o600); err != nil {
		t.Fatalf("write dead marker: %v", err)
	}
	if err := mcpserver.WriteMarker(dir); err != nil {
		t.Fatalf("WriteMarker (sweep): %v", err)
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("dead-pid marker %d survived the sweep", deadPID)
	}
	if _, err := os.Stat(self); err != nil {
		t.Fatalf("own marker swept in error: %v", err)
	}

	mcpserver.RemoveMarker(dir)
	if _, err := os.Stat(self); !os.IsNotExist(err) {
		t.Fatalf("own marker not removed by RemoveMarker")
	}
}

func TestServeSignalStopExitsClean(t *testing.T) {
	dir := initRepo(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = orig
		_ = w.Close()
		_ = r.Close()
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- mcpserver.Serve(ctx, dir, mcpserver.Config{Version: "test", NewRoot: cli.NewRootCmd, Label: cli.Label, Message: cli.Message, Hint: cli.Hint})
	}()

	marker := filepath.Join(dir, ".git", "cc-notes", "mcp", fmt.Sprintf("%d.json", os.Getpid()))
	waitFor(t, "liveness marker", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve after cancel = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after context cancel")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker still present after shutdown: %v", err)
	}
}

func TestServeOutsideRepository(t *testing.T) {
	repo := initRepo(t)
	outside := t.TempDir()
	t.Chdir(outside)
	t.Setenv("CCN_REPO", outside)
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	origIn, origOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdinR, stdoutW
	t.Cleanup(func() {
		os.Stdin, os.Stdout = origIn, origOut
		for _, f := range []*os.File{stdinR, stdinW, stdoutR, stdoutW} {
			_ = f.Close()
		}
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- mcpserver.Serve(ctx, outside, mcpserver.Config{Version: "test", NewRoot: cli.NewRootCmd, Label: cli.Label, Message: cli.Message, Hint: cli.Hint})
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.IOTransport{Reader: stdoutR, Writer: stdinW}, nil)
	if err != nil {
		t.Fatalf("connect to a server started outside a repository: %v", err)
	}

	call(t, cs, "note_add", map[string]any{"repo": repo, "title": "named", "body": "named"})
	status := decode[struct {
		Notes struct {
			Total int `json:"total"`
		} `json:"notes"`
	}](t, call(t, cs, "status", map[string]any{"repo": repo}))
	if status.Notes.Total != 1 {
		t.Fatalf("status with repo %s counts %d notes, want the 1 note_add wrote there", repo, status.Notes.Total)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "status", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("status with no repo: %v", err)
	}
	if !res.IsError || !strings.Contains(toolText(res), "not a git repository") {
		t.Fatalf("status with no repo = %q (error %v), want the repository open error", toolText(res), res.IsError)
	}

	_ = cs.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after context cancel")
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func reapedPID(t *testing.T) int {
	t.Helper()
	//nolint:gosec // G204: fixed argv, a test helper to obtain a reaped (dead) pid.
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start throwaway process: %v", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Wait()
	return pid
}

func TestRetainedStoreServesToolCalls(t *testing.T) {
	dir := initRepo(t)
	retained, err := store.Retain(t.Context(), dir)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	t.Cleanup(func() { _ = retained.Close() })
	cs := connectWith(t, mcpserver.Config{Version: "test", NewRoot: cli.NewRootCmd, Label: cli.Label, Message: cli.Message, Hint: cli.Hint, Store: retained})
	type statusOut struct {
		Branch string `json:"branch"`
		Notes  struct {
			Total int `json:"total"`
		} `json:"notes"`
	}
	for _, step := range []struct {
		name   string
		move   func()
		branch string
		notes  int
	}{
		{"first write", func() {}, "main", 1},
		{"after a checkout", func() { gittest.Git(t, dir, "checkout", "-q", "-b", "feature") }, "feature", 2},
		{"after a commit", func() { gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "next") }, "feature", 3},
	} {
		step.move()
		call(t, cs, "note_add", map[string]any{"title": step.name, "body": step.name})
		got := decode[statusOut](t, call(t, cs, "status", map[string]any{}))
		if got.Branch != step.branch || got.Notes.Total != step.notes {
			t.Fatalf("%s: status = %+v, want branch %q with %d notes", step.name, got, step.branch, step.notes)
		}
	}
}

func TestRetainedStoreReusesServedRepoAndOpensOtherRepo(t *testing.T) {
	other := gittest.InitRepo(t)
	gittest.Git(t, other, "commit", "-q", "--allow-empty", "-m", "seed")
	dir := initRepo(t)
	link := filepath.Join(t.TempDir(), "served-link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	retained, err := store.Retain(t.Context(), dir)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	t.Cleanup(func() { _ = retained.Close() })
	cs := connectWith(t, mcpserver.Config{Version: "test", NewRoot: cli.NewRootCmd, Label: cli.Label, Message: cli.Message, Hint: cli.Hint, Store: retained})
	type statusOut struct {
		Notes struct {
			Total int `json:"total"`
		} `json:"notes"`
	}

	call(t, cs, "note_add", map[string]any{"repo": dir, "title": "served", "body": "served"})
	call(t, cs, "note_add", map[string]any{"repo": other, "title": "other-1", "body": "other-1"})
	call(t, cs, "note_add", map[string]any{"repo": other, "title": "other-2", "body": "other-2"})

	if got := decode[statusOut](t, call(t, cs, "status", map[string]any{"repo": dir})).Notes.Total; got != 1 {
		t.Fatalf("served status notes = %d, want 1", got)
	}
	if got := decode[statusOut](t, call(t, cs, "status", map[string]any{"repo": link})).Notes.Total; got != 1 {
		t.Fatalf("symlinked served status notes = %d, want 1", got)
	}
	if got := decode[statusOut](t, call(t, cs, "status", map[string]any{"repo": other})).Notes.Total; got != 2 {
		t.Fatalf("other status notes = %d, want 2", got)
	}

	if err := retained.Close(); err != nil {
		t.Fatalf("Close retained: %v", err)
	}
	for _, tc := range []struct {
		name string
		repo string
	}{
		{"served dir", dir},
		{"symlink to served dir", link},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "status", Arguments: map[string]any{"repo": tc.repo}})
		if err != nil {
			t.Fatalf("%s status call: %v", tc.name, err)
		}
		if !res.IsError || !strings.Contains(toolText(res), fs.ErrClosed.Error()) {
			t.Fatalf("%s after closing retained = %q (error %v), want %q", tc.name, toolText(res), res.IsError, fs.ErrClosed.Error())
		}
	}
	if got := decode[statusOut](t, call(t, cs, "status", map[string]any{"repo": other})).Notes.Total; got != 2 {
		t.Fatalf("other status after closing retained = %d, want 2", got)
	}
}
