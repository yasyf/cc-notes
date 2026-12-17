package toolserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/cli"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/mcpserver"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/internal/toolserver"
)

type testClient struct {
	t      *testing.T
	conn   net.Conn
	reader *bufio.Reader
	mu     sync.Mutex
}

func dialTestClient(t *testing.T, sock string) *testClient {
	t.Helper()
	conn, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", sock, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &testClient{
		t:      t,
		conn:   conn,
		reader: bufio.NewReaderSize(conn, 256*1024),
	}
}

func (c *testClient) send(msg any) {
	c.t.Helper()
	data, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatalf("marshal: %v", err)
	}
	c.sendRaw(string(data) + "\n")
}

func (c *testClient) sendRaw(raw string) {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := io.WriteString(c.conn, raw); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *testClient) recvRaw() []byte {
	c.t.Helper()
	if err := c.conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		c.t.Fatalf("deadline: %v", err)
	}
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("read frame: %v", err)
	}
	return line[:len(line)-1]
}

func (c *testClient) recvMap() map[string]any {
	c.t.Helper()
	raw := c.recvRaw()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		c.t.Fatalf("unmarshal %q: %v", raw, err)
	}
	return m
}

func startTestServer(t *testing.T, cfg mcpserver.Config, maxFrame int) (*toolserver.Server, string) {
	t.Helper()
	if cfg.NewRoot == nil {
		cfg.NewRoot = cli.NewRootCmd
	}
	if cfg.Label == nil {
		cfg.Label = cli.Label
	}
	if cfg.Message == nil {
		cfg.Message = cli.Message
	}
	if cfg.Hint == nil {
		cfg.Hint = cli.Hint
	}
	if cfg.Version == "" {
		cfg.Version = "0.0.0-test"
	}
	pool := toolserver.NewRetainedPool(8)
	t.Cleanup(pool.Close)
	cfg.RetainedFor = pool.Get

	cat := mcpserver.NewCatalog(cfg)
	srv := toolserver.New(toolserver.Options{
		Name:    "cc-notes",
		Version: cfg.Version,
		Namespace: toolserver.ToolNamespace{
			Name:        "cc-notes",
			Aliases:     []string{"cc_notes", "ccn"},
			Description: "Git-native notes and tasks per repository.",
		},
		DefaultExposure: "deferred",
		Catalog:         cat,
		MaxFrameBytes:   maxFrame,
	})

	sockDir := shortTempDir(t)
	ln, err := toolserver.Listen(toolserver.ListenOptions{
		Name:       "cc-notes",
		Version:    cfg.Version,
		SocketPath: filepath.Join(sockDir, "cc-notes.sock"),
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve exit: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("server did not shut down in time")
		}
	})
	return srv, ln.SocketPath
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ccn-ts-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func initTestRepo(t *testing.T, name, email string) string {
	t.Helper()
	dir := gittest.InitRepo(t)
	gittest.Git(t, dir, "config", "user.name", name)
	gittest.Git(t, dir, "config", "user.email", email)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o600); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	gittest.Git(t, dir, "add", "README.md")
	gittest.Git(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func TestHelloHealthAndDirectList(t *testing.T) {
	_, sock := startTestServer(t, mcpserver.Config{}, 0)

	c := dialTestClient(t, sock)
	c.send(map[string]any{
		"v": 1, "type": "hello", "id": "h-1",
		"min_v": 1, "max_v": 2,
		"client":       map[string]any{"name": "pi-cc", "version": "0.1.0", "harness": "pi", "session_id": "sess-1", "pid": os.Getpid()},
		"capabilities": []string{"streaming", "cancel"},
	})
	hello := c.recvMap()
	if hello["type"] != "hello.ok" || hello["id"] != "h-1" || hello["selected_v"] != float64(1) {
		t.Fatalf("unexpected hello.ok: %#v", hello)
	}
	serverObj := hello["server"].(map[string]any)
	if serverObj["name"] != "cc-notes" || serverObj["role"] != "tool_daemon" || serverObj["instructions"] == "" {
		t.Fatalf("unexpected server object: %#v", serverObj)
	}

	c.send(map[string]any{"v": 1, "type": "health.ping", "id": "p-1"})
	ping := c.recvMap()
	if ping["type"] != "health.ok" || ping["id"] != "p-1" || ping["ok"] != true {
		t.Fatalf("unexpected health.ok: %#v", ping)
	}

	c2 := dialTestClient(t, sock)
	c2.send(map[string]any{"v": 1, "type": "tools.list", "id": "tl-direct"})
	listResp := c2.recvMap()
	if listResp["type"] != "tools.list.ok" || listResp["id"] != "tl-direct" {
		t.Fatalf("direct tools.list without hello failed: %#v", listResp)
	}

	c3 := dialTestClient(t, sock)
	c3.send(map[string]any{
		"v": 2, "type": "hello", "id": "h-bad",
		"min_v": 2, "max_v": 3,
		"client": map[string]any{"name": "future", "version": "2.0.0", "pid": os.Getpid()},
	})
	errResp := c3.recvMap()
	if errResp["type"] != "error" || errResp["code"] != "unsupported_version" || errResp["id"] != "h-bad" {
		t.Fatalf("expected unsupported_version error: %#v", errResp)
	}
	if err := c3.conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := c3.reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected server to close connection after unsupported_version, got err=%v", err)
	}
}

func TestToolsListMatchesMCPCatalog(t *testing.T) {
	_, sock := startTestServer(t, mcpserver.Config{}, 0)

	c := dialTestClient(t, sock)
	c.send(map[string]any{"v": 1, "type": "tools.list", "id": "tl-1"})
	raw := c.recvRaw()

	var resp toolserver.ToolsListOK
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal tools.list.ok: %v", err)
	}
	if resp.Namespace.Name != "cc-notes" || len(resp.Namespace.Aliases) == 0 || resp.Namespace.Description == "" || resp.Namespace.Instructions == "" {
		t.Fatalf("incomplete namespace: %+v", resp.Namespace)
	}

	mcpSrv := mcpserver.New(mcpserver.Config{
		Version: "test",
		NewRoot: cli.NewRootCmd,
		Label:   cli.Label,
		Message: cli.Message,
		Hint:    cli.Hint,
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := mcpSrv.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatalf("mcp server connect: %v", err)
	}
	defer func() { _ = ss.Close() }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("mcp client connect: %v", err)
	}
	defer func() { _ = cs.Close() }()
	mcpTools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("mcp list tools: %v", err)
	}

	if len(resp.Tools) != len(mcpTools.Tools) {
		t.Fatalf("tool count mismatch: toolserver=%d mcp=%d", len(resp.Tools), len(mcpTools.Tools))
	}

	byName := make(map[string]toolserver.ToolDescriptor, len(resp.Tools))
	for _, td := range resp.Tools {
		byName[td.Name] = td
		schemaBytes, err := json.Marshal(td.InputSchema)
		if err != nil {
			t.Fatalf("marshal schema %s: %v", td.Name, err)
		}
		if !strings.Contains(string(schemaBytes), `"additionalProperties":false`) {
			t.Errorf("tool %s schema is not closed: %s", td.Name, schemaBytes)
		}
		if td.Exposure != "deferred" {
			t.Errorf("tool %s exposure = %q, want deferred", td.Name, td.Exposure)
		}
		if td.Annotations == nil {
			t.Errorf("tool %s missing annotations", td.Name)
		}
	}
	for _, mt := range mcpTools.Tools {
		if _, ok := byName[mt.Name]; !ok {
			t.Errorf("mcp tool %q missing from toolserver tools.list", mt.Name)
		}
	}
	if !byName["status"].Annotations.ReadOnly || byName["status"].ExecutionMode != "parallel" {
		t.Errorf("status annotations/mode wrong: %+v", byName["status"])
	}
	if byName["note_add"].Annotations.ReadOnly || byName["note_add"].ExecutionMode != "sequential" {
		t.Errorf("note_add annotations/mode wrong: %+v", byName["note_add"])
	}
	if !byName["note_rm"].Annotations.Destructive {
		t.Errorf("note_rm should be destructive: %+v", byName["note_rm"])
	}
}

func TestConcurrentMultiRepoToolsCall(t *testing.T) {
	repoA := initTestRepo(t, "Ada A", "ada@a.test")
	repoB := initTestRepo(t, "Ben B", "ben@b.test")
	gittest.Git(t, repoB, "checkout", "-q", "-b", "feature-b")

	_, sock := startTestServer(t, mcpserver.Config{}, 0)
	c := dialTestClient(t, sock)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "call-a",
		"name":      "note_add",
		"arguments": map[string]any{"title": "Note in A", "body": "Only in repo A"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "sess-alpha",
			"cwd":        repoA,
			"env":        map[string]string{"CC_NOTES_ACTOR": "Override A <override@a.test>"},
		},
	})
	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "call-b",
		"name":      "note_add",
		"arguments": map[string]any{"title": "Note in B", "body": "Only in repo B"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "sess-beta",
			"cwd":        repoB,
		},
	})

	results := map[string]map[string]any{}
	for len(results) < 2 {
		msg := c.recvMap()
		if msg["type"] == "tools.progress" {
			continue
		}
		if msg["type"] != "tools.result" {
			t.Fatalf("unexpected frame: %#v", msg)
		}
		results[msg["id"].(string)] = msg
	}

	for id, res := range results {
		if res["is_error"] != false {
			t.Fatalf("%s failed: %#v", id, res)
		}
		if _, hasErr := res["error"]; hasErr {
			t.Fatalf("%s succeeded but included error field: %#v", id, res)
		}
		if _, hasStructured := res["structured_content"]; !hasStructured {
			t.Fatalf("%s missing structured_content: %#v", id, res)
		}
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "show-a",
		"name":      "note_list",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-alpha", "cwd": repoA},
	})
	listA := c.recvMap()
	itemsA := listA["structured_content"].([]any)
	if len(itemsA) != 1 {
		t.Fatalf("repoA note_list len=%d, want 1: %#v", len(itemsA), listA)
	}
	noteA := itemsA[0].(map[string]any)
	if noteA["title"] != "Note in A" || noteA["author"] != "Override A <override@a.test>" {
		t.Fatalf("repoA note mismatch: %#v", noteA)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "cross-b",
		"name":      "status",
		"arguments": map[string]any{"repo": repoB},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-alpha", "cwd": repoA},
	})
	statusB := c.recvMap()
	sb := statusB["structured_content"].(map[string]any)
	if sb["branch"] != "feature-b" {
		t.Fatalf("cross-repo status branch = %v, want feature-b", sb["branch"])
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "task-create",
		"name":      "task_add",
		"arguments": map[string]any{"title": "Daemon cwd check", "no_validation_criteria": true},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-alpha", "cwd": repoA},
	})
	taskRes := c.recvMap()
	taskID := taskRes["structured_content"].(map[string]any)["id"].(string)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "task-close",
		"name":      "task_done",
		"arguments": map[string]any{"id": taskID},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-alpha", "cwd": repoA},
	})
	doneRes := c.recvMap()
	if doneRes["is_error"] != false {
		t.Fatalf("task_done failed: %#v", doneRes)
	}
	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "task-show",
		"name":      "task_show",
		"arguments": map[string]any{"id": taskID},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-alpha", "cwd": repoA},
	})
	showRes := c.recvMap()
	taskDoc := showRes["structured_content"].(map[string]any)
	commits, _ := taskDoc["commits"].([]any)
	headSHA := strings.TrimSpace(gittest.Git(t, repoA, "rev-parse", "HEAD"))
	if len(commits) != 1 || commits[0] != headSHA {
		t.Fatalf("expected task_done in context.cwd to link HEAD commit %s, got commits=%#v task=%#v", headSHA, commits, taskDoc)
	}
}

func TestDidYouMeanAndTypedErrors(t *testing.T) {
	repo := initTestRepo(t, "Ada", "ada@example.test")
	_, sock := startTestServer(t, mcpserver.Config{}, 0)
	c := dialTestClient(t, sock)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "alias-ok",
		"name":      "note_add",
		"arguments": map[string]any{"title": "Alias test", "description": "rewritten to body"},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": repo},
	})
	aliasRes := c.recvMap()
	if aliasRes["is_error"] != false {
		t.Fatalf("alias rewrite failed: %#v", aliasRes)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "bad-prop",
		"name":      "note_add",
		"arguments": map[string]any{"title": "Bad", "complaint": "wrong key"},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": repo},
	})
	badProp := c.recvMap()
	if badProp["is_error"] != true {
		t.Fatalf("expected error: %#v", badProp)
	}
	errObj := badProp["error"].(map[string]any)
	if errObj["code"] != "invalid_arguments" || !strings.Contains(errObj["message"].(string), `did you mean "body"`) {
		t.Fatalf("unexpected invalid_arguments error: %#v", errObj)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "missing-id",
		"name":      "show",
		"arguments": map[string]any{"id": "deadbeef1234"},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": repo},
	})
	notFound := c.recvMap()
	if notFound["is_error"] != true || notFound["error"].(map[string]any)["code"] != "not_found" {
		t.Fatalf("expected not_found: %#v", notFound)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "no-such-tool",
		"name":      "does_not_exist",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": repo},
	})
	unknownTool := c.recvMap()
	if unknownTool["type"] != "error" || unknownTool["code"] != "unknown_tool" || unknownTool["id"] != "no-such-tool" {
		t.Fatalf("expected protocol unknown_tool error: %#v", unknownTool)
	}
}

func TestStreamingProgressAndSuppression(t *testing.T) {
	newRoot := func() *cobra.Command {
		root := cli.NewRootCmd()
		for _, sub := range root.Commands() {
			if sub.Name() == "status" {
				sub.RunE = func(cmd *cobra.Command, _ []string) error {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "step one")
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "step two")
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), `{"ok":true}`)
					return nil
				}
			}
		}
		return root
	}
	_, sock := startTestServer(t, mcpserver.Config{NewRoot: newRoot}, 0)
	c := dialTestClient(t, sock)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "prog-1",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir(), "stream_progress": true},
	})
	var progressMsgs []string
	var seqs []int
	for {
		msg := c.recvMap()
		if msg["type"] == "tools.progress" {
			seqs = append(seqs, int(msg["seq"].(float64)))
			progressMsgs = append(progressMsgs, msg["message"].(string))
			continue
		}
		if msg["type"] != "tools.result" || msg["id"] != "prog-1" || msg["is_error"] != false {
			t.Fatalf("unexpected terminal frame: %#v", msg)
		}
		break
	}
	if len(progressMsgs) != 2 || progressMsgs[0] != "step one" || progressMsgs[1] != "step two" || seqs[0] != 1 || seqs[1] != 2 {
		t.Fatalf("unexpected progress stream: msgs=%v seqs=%v", progressMsgs, seqs)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "prog-off",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir(), "stream_progress": false},
	})
	msg := c.recvMap()
	if msg["type"] != "tools.result" || msg["id"] != "prog-off" {
		t.Fatalf("expected immediate tools.result without progress, got %#v", msg)
	}
}

func TestCancelDisconnectAndDeadline(t *testing.T) {
	started := make(chan struct{}, 2)
	canceled := make(chan struct{}, 2)
	newRoot := func() *cobra.Command {
		root := cli.NewRootCmd()
		for _, sub := range root.Commands() {
			if sub.Name() == "status" {
				sub.RunE = func(cmd *cobra.Command, _ []string) error {
					started <- struct{}{}
					<-cmd.Context().Done()
					canceled <- struct{}{}
					return cmd.Context().Err()
				}
			}
		}
		return root
	}
	_, sock := startTestServer(t, mcpserver.Config{NewRoot: newRoot}, 0)
	c := dialTestClient(t, sock)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "slow-1",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir()},
	})
	<-started
	c.send(map[string]any{"v": 1, "type": "tools.cancel", "target_id": "slow-1", "reason": "user_abort"})
	res := c.recvMap()
	if res["type"] != "tools.result" || res["id"] != "slow-1" || res["is_error"] != true {
		t.Fatalf("expected cancelled result: %#v", res)
	}
	errObj := res["error"].(map[string]any)
	if errObj["code"] != "cancelled" || !strings.Contains(errObj["message"].(string), "user_abort") {
		t.Fatalf("unexpected cancel error: %#v", errObj)
	}
	<-canceled

	c.send(map[string]any{"v": 1, "type": "tools.cancel", "target_id": "unknown-id"})
	c.send(map[string]any{"v": 1, "type": "health.ping", "id": "after-unknown-cancel"})
	ping := c.recvMap()
	if ping["type"] != "health.ok" || ping["id"] != "after-unknown-cancel" {
		t.Fatalf("unknown cancel should be silently ignored, got %#v", ping)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "expired-1",
		"name":      "status",
		"arguments": map[string]any{},
		"context": map[string]any{
			"harness":          "pi",
			"session_id":       "s1",
			"cwd":              t.TempDir(),
			"deadline_unix_ms": time.Now().Add(-time.Second).UnixMilli(),
		},
	})
	timeoutRes := c.recvMap()
	if timeoutRes["type"] != "tools.result" || timeoutRes["is_error"] != true || timeoutRes["error"].(map[string]any)["code"] != "timeout" {
		t.Fatalf("expected timeout result: %#v", timeoutRes)
	}

	cDrop := dialTestClient(t, sock)
	cDrop.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "drop-1",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s2", "cwd": t.TempDir()},
	})
	<-started
	_ = cDrop.conn.Close()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("closing connection did not cancel in-flight call")
	}
}

func TestToolsChangedBroadcast(t *testing.T) {
	srv, sock := startTestServer(t, mcpserver.Config{}, 0)
	c1 := dialTestClient(t, sock)
	c2 := dialTestClient(t, sock)

	c1.send(map[string]any{"v": 1, "type": "health.ping", "id": "1"})
	c2.send(map[string]any{"v": 1, "type": "health.ping", "id": "2"})
	_ = c1.recvMap()
	_ = c2.recvMap()

	srv.NotifyToolsChanged("catalog_updated")

	n1 := c1.recvMap()
	n2 := c2.recvMap()
	for i, n := range []map[string]any{n1, n2} {
		if n["v"] != float64(1) || n["type"] != "tools.changed" || n["reason"] != "catalog_updated" {
			t.Fatalf("client %d unexpected tools.changed: %#v", i, n)
		}
		if _, hasID := n["id"]; hasID {
			t.Fatalf("tools.changed must not have id: %#v", n)
		}
	}
}

func TestFramingCRLFUnicodeAndLimits(t *testing.T) {
	repo := initTestRepo(t, "Ada", "ada@example.test")
	_, sock := startTestServer(t, mcpserver.Config{}, 4096)
	c := dialTestClient(t, sock)

	c.sendRaw("\n  \n")
	c.sendRaw("{\"v\":1,\"type\":\"health.ping\",\"id\":\"crlf\"}\r\n")
	if got := c.recvMap(); got["type"] != "health.ok" || got["id"] != "crlf" {
		t.Fatalf("CRLF ping failed: %#v", got)
	}

	c.sendRaw("{\"v\":1,\"type\":\"tools.call\",\"id\":\"u2028\",\"name\":\"note_add\",\"arguments\":{\"title\":\"Line\u2028Sep\",\"body\":\"Para\u2029Sep\"},\"context\":{\"harness\":\"pi\",\"session_id\":\"s1\",\"cwd\":\"" + repo + "\"}}\n")
	gotU := c.recvMap()
	if gotU["type"] != "tools.result" || gotU["is_error"] != false {
		t.Fatalf("U+2028/U+2029 split frame unexpectedly: %#v", gotU)
	}

	c.sendRaw("{not valid json\n")
	if bad := c.recvMap(); bad["type"] != "error" || bad["code"] != "invalid_json" {
		t.Fatalf("expected invalid_json: %#v", bad)
	}

	c.sendRaw(fmt.Sprintf("{\"v\":1,\"type\":\"tools.call\",\"id\":\"big\",\"name\":\"note_add\",\"arguments\":{\"title\":\"x\",\"body\":\"%s\"},\"context\":{\"harness\":\"pi\",\"session_id\":\"s1\",\"cwd\":\"%s\"}}\n", strings.Repeat("a", 5000), repo))
	tooBig := c.recvMap()
	if tooBig["type"] != "error" || tooBig["code"] != "frame_too_large" {
		t.Fatalf("expected frame_too_large: %#v", tooBig)
	}
}

func TestListenPermissionsStaleRecoveryAndPointer(t *testing.T) {
	shortDir := shortTempDir(t)
	ln, err := toolserver.Listen(toolserver.ListenOptions{
		Name:     "cc-notes",
		Version:  "1.2.3",
		ToolsDir: shortDir,
	})
	if err != nil {
		t.Fatalf("listen direct: %v", err)
	}
	dirInfo, err := os.Stat(shortDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("tools dir mode = %o, want 0700 (err=%v)", dirInfo.Mode().Perm(), err)
	}
	sockInfo, err := os.Stat(ln.SocketPath)
	if err != nil || sockInfo.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %o, want 0600 (err=%v)", sockInfo.Mode().Perm(), err)
	}

	if _, err := toolserver.Listen(toolserver.ListenOptions{
		Name:     "cc-notes",
		Version:  "1.2.3",
		ToolsDir: shortDir,
	}); err == nil {
		t.Fatal("expected second Listen on active socket to fail")
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := os.Lstat(ln.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket to be removed on Close, got err=%v", err)
	}

	staleLn, err := net.Listen("unix", filepath.Join(shortDir, "cc-notes.sock"))
	if err != nil {
		t.Fatalf("create stale: %v", err)
	}
	staleUnix := staleLn.(*net.UnixListener)
	staleUnix.SetUnlinkOnClose(false)
	_ = staleUnix.Close()

	recovered, err := toolserver.Listen(toolserver.ListenOptions{
		Name:     "cc-notes",
		Version:  "1.2.3",
		ToolsDir: shortDir,
	})
	if err != nil {
		t.Fatalf("listen did not recover stale socket: %v", err)
	}
	_ = recovered.Close()

	deepDir := filepath.Join(t.TempDir(), strings.Repeat("deep-segment-", 8), "tools")
	ptrLn, err := toolserver.Listen(toolserver.ListenOptions{
		Name:     "cc-notes",
		Version:  "1.2.3",
		ToolsDir: deepDir,
	})
	if err != nil {
		t.Fatalf("listen long toolsDir with pointer: %v", err)
	}
	defer func() { _ = ptrLn.Close() }()
	if len(ptrLn.SocketPath) > toolserver.MaxSunPathBytes {
		t.Fatalf("socket path exceeds 103 bytes: %d", len(ptrLn.SocketPath))
	}
	if ptrLn.PointerPath != filepath.Join(deepDir, "cc-notes.json") {
		t.Fatalf("unexpected pointer path: %q", ptrLn.PointerPath)
	}
	rawPtr, err := os.ReadFile(ptrLn.PointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	var ptr toolserver.PointerFile
	if err := json.Unmarshal(rawPtr, &ptr); err != nil {
		t.Fatalf("unmarshal pointer: %v", err)
	}
	if ptr.V != 1 || ptr.Name != "cc-notes" || ptr.Socket != ptrLn.SocketPath || ptr.PID != os.Getpid() || ptr.Version != "1.2.3" {
		t.Fatalf("unexpected pointer: %+v", ptr)
	}
}

func TestCallEnvCCNRepoOverridesCWDAndRetainedPool(t *testing.T) {
	repoA := initTestRepo(t, "Ada A", "ada@a.test")
	repoB := initTestRepo(t, "Ben B", "ben@b.test")
	t.Setenv("CCN_REPO", repoA)

	_, sock := startTestServer(t, mcpserver.Config{}, 0)
	c := dialTestClient(t, sock)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "ccn-repo-abs",
		"name":      "note_add",
		"arguments": map[string]any{"title": "Abs CCN_REPO note", "body": "should land in B"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "sess-1",
			"cwd":        repoA,
			"env":        map[string]string{"CCN_REPO": repoB},
		},
	})
	if res := c.recvMap(); res["is_error"] != false {
		t.Fatalf("note_add with abs CCN_REPO failed: %#v", res)
	}

	relB, err := filepath.Rel(repoA, repoB)
	if err != nil {
		t.Fatalf("rel path: %v", err)
	}
	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "ccn-repo-rel",
		"name":      "note_add",
		"arguments": map[string]any{"title": "Rel CCN_REPO note", "body": "also in B"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "sess-1",
			"cwd":        repoA,
			"env":        map[string]string{"CCN_REPO": relB},
		},
	})
	if res := c.recvMap(); res["is_error"] != false {
		t.Fatalf("note_add with rel CCN_REPO failed: %#v", res)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "cwd-ignores-daemon-ccn-repo",
		"name":      "note_add",
		"arguments": map[string]any{"title": "CWD B note", "body": "daemon CCN_REPO must not hijack"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "sess-1",
			"cwd":        repoB,
		},
	})
	if res := c.recvMap(); res["is_error"] != false {
		t.Fatalf("note_add with cwd=B failed: %#v", res)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "list-a",
		"name":      "note_list",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-1", "cwd": repoA},
	})
	listA := c.recvMap()
	if itemsA := listA["structured_content"].([]any); len(itemsA) != 0 {
		t.Fatalf("repoA note_list = %#v, want 0 items", itemsA)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "list-b",
		"name":      "note_list",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-1", "cwd": repoB},
	})
	listB := c.recvMap()
	if itemsB := listB["structured_content"].([]any); len(itemsB) != 3 {
		t.Fatalf("repoB note_list len = %d (%#v), want 3", len(itemsB), itemsB)
	}

	retainedA, err := store.Retain(t.Context(), repoA)
	if err != nil {
		t.Fatalf("retain repoA: %v", err)
	}
	defer func() { _ = retainedA.Close() }()

	cat := mcpserver.NewCatalog(mcpserver.Config{
		Version: "0.0.0-test",
		NewRoot: cli.NewRootCmd,
		Label:   cli.Label,
		Message: cli.Message,
		Hint:    cli.Hint,
		Store:   retainedA,
	})
	ctx := store.WithWorkdir(t.Context(), repoA)
	ctx = store.WithCallEnv(ctx, map[string]string{"CCN_REPO": repoB})
	outcome, found := cat.Call(ctx, "note_add", []byte(`{"title":"Fixed retained bypass","body":"must land in B"}`))
	if !found || outcome.IsError {
		t.Fatalf("catalog call with fixed retainedA + CCN_REPO=B failed: found=%v outcome=%+v", found, outcome)
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "list-a-after",
		"name":      "note_list",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-1", "cwd": repoA},
	})
	if itemsA := c.recvMap()["structured_content"].([]any); len(itemsA) != 0 {
		t.Fatalf("repoA note_list after fixed retained call = %#v, want 0", itemsA)
	}
	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "list-b-after",
		"name":      "note_list",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "sess-1", "cwd": repoB},
	})
	if itemsB := c.recvMap()["structured_content"].([]any); len(itemsB) != 4 {
		t.Fatalf("repoB note_list after fixed retained call len = %d, want 4", len(itemsB))
	}
}

func TestSessionPrecedenceOverDaemonEnv(t *testing.T) {
	repo := initTestRepo(t, "Ada", "ada@example.test")
	t.Setenv("CC_NOTES_SESSION_ID", "daemon-sess")

	_, sock := startTestServer(t, mcpserver.Config{}, 0)
	c := dialTestClient(t, sock)

	historySession := func(noteID string) string {
		t.Helper()
		c.send(map[string]any{
			"v": 1, "type": "tools.call", "id": "hist-" + noteID,
			"name":      "history",
			"arguments": map[string]any{"id": noteID},
			"context":   map[string]any{"harness": "pi", "session_id": "reader-sess", "cwd": repo},
		})
		res := c.recvMap()
		if res["is_error"] != false {
			t.Fatalf("history %s failed: %#v", noteID, res)
		}
		entries := res["structured_content"].([]any)
		if len(entries) == 0 {
			t.Fatalf("history %s empty", noteID)
		}
		sess, _ := entries[0].(map[string]any)["session"].(string)
		return sess
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "sess-from-context",
		"name":      "note_add",
		"arguments": map[string]any{"title": "From context.session_id", "body": "body"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "call-sess",
			"cwd":        repo,
		},
	})
	res1 := c.recvMap()
	if res1["is_error"] != false {
		t.Fatalf("note_add failed: %#v", res1)
	}
	id1 := res1["structured_content"].(map[string]any)["id"].(string)
	if got := historySession(id1); got != "call-sess" {
		t.Fatalf("note session = %q, want %q", got, "call-sess")
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "sess-from-call-env",
		"name":      "note_add",
		"arguments": map[string]any{"title": "From context.env", "body": "body"},
		"context": map[string]any{
			"harness":    "pi",
			"session_id": "call-sess",
			"cwd":        repo,
			"env":        map[string]string{"CC_NOTES_SESSION_ID": "env-sess"},
		},
	})
	res2 := c.recvMap()
	if res2["is_error"] != false {
		t.Fatalf("note_add with call env failed: %#v", res2)
	}
	id2 := res2["structured_content"].(map[string]any)["id"].(string)
	if got := historySession(id2); got != "env-sess" {
		t.Fatalf("note session with call env = %q, want %q", got, "env-sess")
	}
}

func TestDefaultTimeoutAppliedWhenDeadlineOmittedOrZero(t *testing.T) {
	if toolserver.DefaultTimeoutMS != 120_000 {
		t.Fatalf("DefaultTimeoutMS = %d, want 120000", toolserver.DefaultTimeoutMS)
	}

	_, defaultSock := startTestServer(t, mcpserver.Config{}, 0)
	dc := dialTestClient(t, defaultSock)
	dc.send(map[string]any{
		"v": 1, "type": "hello", "id": "h-timeout",
		"min_v": 1, "max_v": 1,
		"client": map[string]any{"name": "test", "version": "1", "pid": os.Getpid()},
	})
	hello := dc.recvMap()
	limits := hello["limits"].(map[string]any)
	if limits["default_timeout_ms"] != float64(120_000) {
		t.Fatalf("hello.ok default_timeout_ms = %v, want 120000", limits["default_timeout_ms"])
	}

	newRoot := func() *cobra.Command {
		root := cli.NewRootCmd()
		for _, sub := range root.Commands() {
			if sub.Name() == "status" {
				sub.RunE = func(cmd *cobra.Command, _ []string) error {
					<-cmd.Context().Done()
					return cmd.Context().Err()
				}
			}
		}
		return root
	}
	cat := mcpserver.NewCatalog(mcpserver.Config{
		Version: "0.0.0-test",
		NewRoot: newRoot,
		Label:   cli.Label,
		Message: cli.Message,
		Hint:    cli.Hint,
	})
	srv := toolserver.New(toolserver.Options{
		Name:             "cc-notes",
		Version:          "0.0.0-test",
		Catalog:          cat,
		DefaultTimeoutMS: 120,
	})
	sockDir := shortTempDir(t)
	ln, err := toolserver.Listen(toolserver.ListenOptions{
		Name:       "cc-notes",
		Version:    "0.0.0-test",
		SocketPath: filepath.Join(sockDir, "cc-notes.sock"),
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		if err := <-done; err != nil {
			t.Errorf("serve exit: %v", err)
		}
	})

	c := dialTestClient(t, ln.SocketPath)
	for _, tc := range []struct {
		id      string
		context map[string]any
	}{
		{
			id:      "omitted-deadline",
			context: map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir()},
		},
		{
			id:      "zero-deadline",
			context: map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir(), "deadline_unix_ms": 0},
		},
	} {
		c.send(map[string]any{
			"v": 1, "type": "tools.call", "id": tc.id,
			"name":      "status",
			"arguments": map[string]any{},
			"context":   tc.context,
		})
		res := c.recvMap()
		if res["type"] != "tools.result" || res["id"] != tc.id || res["is_error"] != true {
			t.Fatalf("%s: expected timeout tools.result, got %#v", tc.id, res)
		}
		errObj := res["error"].(map[string]any)
		if errObj["code"] != "timeout" || errObj["retryable"] != true {
			t.Fatalf("%s: expected retryable timeout error, got %#v", tc.id, errObj)
		}
	}

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "neg-deadline",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir(), "deadline_unix_ms": -5},
	})
	negRes := c.recvMap()
	if negRes["type"] != "error" || negRes["code"] != "invalid_request" {
		t.Fatalf("negative deadline response = %#v, want invalid_request", negRes)
	}
}

func TestCancelMidHandlerOverridesSuccessResult(t *testing.T) {
	started := make(chan struct{}, 1)
	newRoot := func() *cobra.Command {
		root := cli.NewRootCmd()
		for _, sub := range root.Commands() {
			if sub.Name() == "status" {
				sub.RunE = func(cmd *cobra.Command, _ []string) error {
					started <- struct{}{}
					<-cmd.Context().Done()
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), `{"ok":true}`)
					return nil
				}
			}
		}
		return root
	}
	_, sock := startTestServer(t, mcpserver.Config{NewRoot: newRoot}, 0)
	c := dialTestClient(t, sock)

	c.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "cancel-swallow",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir()},
	})
	<-started
	c.send(map[string]any{"v": 1, "type": "tools.cancel", "target_id": "cancel-swallow", "reason": "mid_handler_abort"})
	res := c.recvMap()
	if res["type"] != "tools.result" || res["id"] != "cancel-swallow" || res["is_error"] != true {
		t.Fatalf("expected is_error:true after cancel, got %#v", res)
	}
	errObj := res["error"].(map[string]any)
	if errObj["code"] != "cancelled" || !strings.Contains(errObj["message"].(string), "mid_handler_abort") {
		t.Fatalf("unexpected cancel error: %#v", errObj)
	}
}

type stallWriteConn struct {
	net.Conn
	mu       sync.Mutex
	armed    bool
	deadline time.Time
	closed   chan struct{}
	once     sync.Once
}

func newStallWriteConn(c net.Conn) *stallWriteConn {
	return &stallWriteConn{Conn: c, closed: make(chan struct{})}
}

func (c *stallWriteConn) arm() {
	c.mu.Lock()
	c.armed = true
	c.mu.Unlock()
}

func (c *stallWriteConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *stallWriteConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	armed := c.armed
	deadline := c.deadline
	c.mu.Unlock()
	if !armed {
		return c.Conn.Write(p)
	}
	if deadline.IsZero() {
		<-c.closed
		return 0, net.ErrClosed
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	case <-timer.C:
		return 0, os.ErrDeadlineExceeded
	}
}

func (c *stallWriteConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

type interceptFirstListener struct {
	net.Listener
	mu    sync.Mutex
	first chan *stallWriteConn
}

func (l *interceptFirstListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	ch := l.first
	l.first = nil
	l.mu.Unlock()
	if ch != nil {
		wrapped := newStallWriteConn(conn)
		ch <- wrapped
		return wrapped, nil
	}
	return conn, nil
}

func TestStalledPeerWriteDeadlineClosesStalledAndUnblocksHealthy(t *testing.T) {
	cat := mcpserver.NewCatalog(mcpserver.Config{
		Version: "0.0.0-test",
		NewRoot: cli.NewRootCmd,
		Label:   cli.Label,
		Message: cli.Message,
		Hint:    cli.Hint,
	})
	srv := toolserver.New(toolserver.Options{
		Name:         "cc-notes",
		Version:      "0.0.0-test",
		Catalog:      cat,
		WriteTimeout: 150 * time.Millisecond,
	})
	sockDir := shortTempDir(t)
	baseLn, err := toolserver.Listen(toolserver.ListenOptions{
		Name:       "cc-notes",
		Version:    "0.0.0-test",
		SocketPath: filepath.Join(sockDir, "cc-notes.sock"),
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	firstConnCh := make(chan *stallWriteConn, 1)
	ln := &interceptFirstListener{Listener: baseLn, first: firstConnCh}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		_ = baseLn.Close()
		if err := <-done; err != nil {
			t.Errorf("serve exit: %v", err)
		}
	})

	stalledClient := dialTestClient(t, baseLn.SocketPath)
	stalledServerConn := <-firstConnCh
	stalledClient.send(map[string]any{"v": 1, "type": "health.ping", "id": "p-stall"})
	_ = stalledClient.recvMap()

	healthyClient := dialTestClient(t, baseLn.SocketPath)
	healthyClient.send(map[string]any{"v": 1, "type": "health.ping", "id": "p-ok"})
	_ = healthyClient.recvMap()

	stalledServerConn.arm()

	broadcastDone := make(chan struct{})
	go func() {
		srv.NotifyToolsChanged("reload")
		close(broadcastDone)
	}()

	got := healthyClient.recvMap()
	if got["type"] != "tools.changed" || got["reason"] != "reload" {
		t.Fatalf("healthy peer got %#v, want tools.changed", got)
	}

	select {
	case <-broadcastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("NotifyToolsChanged wedged on stalled peer")
	}

	select {
	case <-stalledServerConn.closed:
	case <-time.After(time.Second):
		t.Fatal("stalled peer connection was not closed after write deadline")
	}

	healthyClient.send(map[string]any{"v": 1, "type": "health.ping", "id": "p-after"})
	if after := healthyClient.recvMap(); after["type"] != "health.ok" || after["id"] != "p-after" {
		t.Fatalf("healthy peer after broadcast got %#v", after)
	}
}

func TestListenRefusesNonSocketAndOnlyUnlinksStaleSocket(t *testing.T) {
	dir := shortTempDir(t)

	regPath := filepath.Join(dir, "regular.sock")
	if err := os.WriteFile(regPath, []byte("do-not-delete"), 0o600); err != nil {
		t.Fatalf("write regular file: %v", err)
	}
	if _, err := toolserver.Listen(toolserver.ListenOptions{SocketPath: regPath}); err == nil {
		t.Fatal("Listen succeeded on a regular file, want error")
	}
	content, err := os.ReadFile(regPath)
	if err != nil || string(content) != "do-not-delete" {
		t.Fatalf("regular file was modified or removed: content=%q err=%v", content, err)
	}

	targetPath := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(targetPath, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	linkPath := filepath.Join(dir, "link.sock")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := toolserver.Listen(toolserver.ListenOptions{SocketPath: linkPath}); err == nil {
		t.Fatal("Listen succeeded on a symlink, want error")
	}
	if info, err := os.Lstat(linkPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was removed or altered: info=%v err=%v", info, err)
	}

	dirPath := filepath.Join(dir, "subdir.sock")
	if err := os.Mkdir(dirPath, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := toolserver.Listen(toolserver.ListenOptions{SocketPath: dirPath}); err == nil {
		t.Fatal("Listen succeeded on a directory, want error")
	}
	if info, err := os.Lstat(dirPath); err != nil || !info.IsDir() {
		t.Fatalf("directory was removed: info=%v err=%v", info, err)
	}

	stalePath := filepath.Join(dir, "stale.sock")
	staleLn, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatalf("create stale socket: %v", err)
	}
	staleUnix := staleLn.(*net.UnixListener)
	staleUnix.SetUnlinkOnClose(false)
	_ = staleUnix.Close()

	if os.Geteuid() != 0 {
		noPermPath := filepath.Join(dir, "noperm.sock")
		noPermLn, err := net.Listen("unix", noPermPath)
		if err != nil {
			t.Fatalf("create noperm socket: %v", err)
		}
		noPermUnix := noPermLn.(*net.UnixListener)
		noPermUnix.SetUnlinkOnClose(false)
		_ = noPermUnix.Close()
		if err := os.Chmod(noPermPath, 0o000); err != nil {
			t.Fatalf("chmod noperm: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(noPermPath, 0o600) })
		if _, err := toolserver.Listen(toolserver.ListenOptions{SocketPath: noPermPath}); err == nil {
			t.Fatal("Listen succeeded on EACCES socket, want error")
		}
		if _, err := os.Lstat(noPermPath); err != nil {
			t.Fatalf("EACCES socket was unlinked: %v", err)
		}
	}

	recovered, err := toolserver.Listen(toolserver.ListenOptions{SocketPath: stalePath})
	if err != nil {
		t.Fatalf("Listen did not recover confirmed stale socket: %v", err)
	}
	_ = recovered.Close()
}

func TestUpgradeDrainsInFlightRejectsNewCallsAndExits(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var upgraded atomic.Bool

	newRoot := func() *cobra.Command {
		root := cli.NewRootCmd()
		for _, sub := range root.Commands() {
			if sub.Name() == "status" {
				sub.RunE = func(cmd *cobra.Command, _ []string) error {
					started <- struct{}{}
					<-release
					_, _ = fmt.Fprintln(cmd.OutOrStdout(), `{"ok":true}`)
					return nil
				}
			}
		}
		return root
	}
	successor := func() string {
		if upgraded.Load() {
			return "/upgraded/cc-notes"
		}
		return ""
	}
	cat := mcpserver.NewCatalog(mcpserver.Config{
		Version:   "0.0.0-test",
		NewRoot:   newRoot,
		Label:     cli.Label,
		Message:   cli.Message,
		Hint:      cli.Hint,
		Successor: successor,
	})
	srv := toolserver.New(toolserver.Options{
		Name:                 "cc-notes",
		Version:              "0.0.0-test",
		Catalog:              cat,
		Successor:            successor,
		UpgradeCheckInterval: 20 * time.Millisecond,
	})
	sockDir := shortTempDir(t)
	ln, err := toolserver.Listen(toolserver.ListenOptions{
		Name:       "cc-notes",
		Version:    "0.0.0-test",
		SocketPath: filepath.Join(sockDir, "cc-notes.sock"),
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
	})

	busyClient := dialTestClient(t, ln.SocketPath)
	busyClient.send(map[string]any{"v": 1, "type": "health.ping", "id": "p-busy"})
	_ = busyClient.recvMap()

	idleClient := dialTestClient(t, ln.SocketPath)
	idleClient.send(map[string]any{"v": 1, "type": "health.ping", "id": "p-idle"})
	_ = idleClient.recvMap()

	busyClient.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "inflight-1",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir()},
	})
	<-started

	upgraded.Store(true)

	if err := idleClient.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := idleClient.reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected idle peer to receive EOF on upgrade drain, got %v", err)
	}

	if conn, err := net.DialTimeout("unix", ln.SocketPath, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("expected listener to stop accepting new connections during upgrade drain")
	}

	busyClient.send(map[string]any{
		"v": 1, "type": "tools.call", "id": "rejected-call",
		"name":      "status",
		"arguments": map[string]any{},
		"context":   map[string]any{"harness": "pi", "session_id": "s1", "cwd": t.TempDir()},
	})
	rejCall := busyClient.recvMap()
	if rejCall["type"] != "error" || rejCall["id"] != "rejected-call" || rejCall["code"] != "session_closing" || rejCall["retryable"] != true {
		t.Fatalf("rejected call frame = %#v, want retryable session_closing", rejCall)
	}

	busyClient.send(map[string]any{"v": 1, "type": "tools.list", "id": "rejected-list"})
	rejList := busyClient.recvMap()
	if rejList["type"] != "error" || rejList["id"] != "rejected-list" || rejList["code"] != "session_closing" || rejList["retryable"] != true {
		t.Fatalf("rejected list frame = %#v, want retryable session_closing", rejList)
	}

	select {
	case err := <-serveDone:
		t.Fatalf("Serve exited before in-flight call drained: %v", err)
	default:
	}

	close(release)

	res := busyClient.recvMap()
	if res["type"] != "tools.result" || res["id"] != "inflight-1" || res["is_error"] != false {
		t.Fatalf("in-flight result = %#v, want success tools.result", res)
	}

	if err := busyClient.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := busyClient.reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected busy peer to receive EOF after in-flight call drained, got %v", err)
	}

	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve returned error after drain: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after draining in-flight calls")
	}
}
