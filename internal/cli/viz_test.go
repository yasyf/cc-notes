package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/cli"
	"github.com/yasyf/cc-notes/internal/viz"
)

func TestVizBadFlag(t *testing.T) {
	dir := initRepo(t)
	_, _, err := runCLI(t, dir, "viz", "--nope")
	if err == nil {
		t.Fatal("viz --nope returned nil, want a usage error")
	}
	if got := cli.ExitCode(err); got != 2 {
		t.Fatalf("exit code = %d, want 2 (usage)", got)
	}
}

// TestVizServesAndShutsDown drives the command through the root with a
// cancellable context: it prints the loopback URL alone on stdout, then exits 0
// when the context is cancelled (the SIGINT path).
func TestVizServesAndShutsDown(t *testing.T) {
	dir := initRepo(t)
	t.Chdir(dir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := cli.NewRootCmd()
	pr, pw := io.Pipe()
	var stderr bytes.Buffer
	root.SetOut(pw)
	root.SetErr(&stderr)
	root.SetArgs([]string{"viz", "--no-open", "--port", "0"})

	done := make(chan error, 1)
	go func() {
		err := root.ExecuteContext(ctx)
		_ = pw.Close()
		done <- err
	}()

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("read url line: %v (stderr %q)", err, stderr.String())
	}
	url := strings.TrimSpace(line)
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("stdout url = %q, want http://127.0.0.1:<port>", url)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("viz returned %v, want nil on context cancel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("viz did not shut down within 5s of context cancel")
	}
}

// TestVizPortInUse proves a bind failure is a plain error (exit 1), not a hang:
// the command fails before it starts serving.
func TestVizPortInUse(t *testing.T) {
	dir := initRepo(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port

	_, stderr, err := runCLI(t, dir, "viz", "--no-open", "--port", strconv.Itoa(port))
	if err == nil {
		t.Fatalf("viz on occupied port %d returned nil, want error (stderr %q)", port, stderr)
	}
	if got := cli.ExitCode(err); got != 1 {
		t.Fatalf("exit code = %d, want 1 (error)", got)
	}
}

func TestVizSnapshotJSON(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "internal/auth/login.go", "package auth\n")

	var sprint struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, dir, "sprint", "add", "Sprint 1", "--json")), &sprint); err != nil {
		t.Fatalf("parse sprint: %v", err)
	}
	var t1, t2 struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, dir, "task", "add", "Blocker task", "--sprint", sprint.ID, "--json")), &t1); err != nil {
		t.Fatalf("parse task 1: %v", err)
	}
	if err := json.Unmarshal([]byte(mustRun(t, dir, "task", "add", "Blocked task", "--sprint", sprint.ID, "--blocked-by", t1.ID, "--json")), &t2); err != nil {
		t.Fatalf("parse task 2: %v", err)
	}
	mustRun(t, dir, "note", "add", "Auth invariant", "--body", "always verify", "--path", "internal/auth/login.go", "--dir", "internal/auth")

	out := mustRun(t, dir, "viz", "snapshot", "--json")
	var snap viz.Snapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatalf("parse viz snapshot json: %v\n%s", err, out)
	}
	if snap.Repo.Root == "" || snap.Repo.Trunk == "" {
		t.Fatalf("snapshot repo header incomplete: %+v", snap.Repo)
	}
	if len(snap.Lanes) == 0 {
		t.Fatalf("snapshot lanes empty: %+v", snap)
	}
	if len(snap.DAG.Nodes) != 3 {
		t.Fatalf("dag nodes = %d, want 3 (1 sprint + 2 tasks): %+v", len(snap.DAG.Nodes), snap.DAG.Nodes)
	}
	var sawBlocks, sawSprint bool
	for _, edge := range snap.DAG.Edges {
		if edge.Kind == "blocks" && string(edge.From) == t1.ID && string(edge.To) == t2.ID {
			sawBlocks = true
		}
		if edge.Kind == "sprint" && string(edge.From) == sprint.ID && string(edge.To) == t1.ID {
			sawSprint = true
		}
	}
	if !sawBlocks || !sawSprint {
		t.Fatalf("missing expected DAG edges (sawBlocks=%v sawSprint=%v): %+v", sawBlocks, sawSprint, snap.DAG.Edges)
	}
	if len(snap.Anchors) != 1 || len(snap.Anchors[0].Paths) != 1 || snap.Anchors[0].Paths[0] != "internal/auth/login.go" || len(snap.Anchors[0].Dirs) != 1 || snap.Anchors[0].Dirs[0] != "internal/auth" {
		t.Fatalf("unexpected anchors: %+v", snap.Anchors)
	}
}

func TestVizSnapshotBadFlags(t *testing.T) {
	dir := initRepo(t)
	for _, args := range [][]string{
		{"viz", "snapshot", "--since", "-1"},
		{"viz", "snapshot", "--max-lanes", "-1"},
	} {
		_, _, err := runCLI(t, dir, args...)
		if cli.ExitCode(err) != 2 {
			t.Fatalf("%v err = %v (exit %d), want UsageError exit 2", args, err, cli.ExitCode(err))
		}
	}
}
