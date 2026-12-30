package mcpserver_test

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/yasyf/cc-notes/internal/cli"
	"github.com/yasyf/cc-notes/internal/mcpserver"
)

var excludedFlags = map[string]bool{
	"json":        true,
	"page":        true,
	"checkout":    true,
	"apply":       true,
	"abort":       true,
	"body-file":   true,
	"append-file": true,
	"entry-file":  true,
	"text-file":   true,
	"session":     true,
}

var positionalAliasFlags = map[string]bool{
	"add --title":   true,
	"open --title":  true,
	"append --body": true,
}

type coverageRecorder struct {
	mu       sync.Mutex
	tool     string
	commands map[string]bool
	flags    map[string]map[string]bool
	byTool   map[string]map[string]bool
}

func newCoverageRecorder() *coverageRecorder {
	return &coverageRecorder{commands: map[string]bool{}, flags: map[string]map[string]bool{}, byTool: map[string]map[string]bool{}}
}

func (r *coverageRecorder) setTool(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tool = name
}

func (r *coverageRecorder) record(cmd *cobra.Command) {
	r.mu.Lock()
	defer r.mu.Unlock()
	path := cmd.CommandPath()
	r.commands[path] = true
	reached := r.byTool[r.tool]
	if reached == nil {
		reached = map[string]bool{}
		r.byTool[r.tool] = reached
	}
	reached[path] = true
	seen := r.flags[path]
	if seen == nil {
		seen = map[string]bool{}
		r.flags[path] = seen
	}
	cmd.Flags().Visit(func(f *pflag.Flag) { seen[f.Name] = true })
}

func (r *coverageRecorder) snapshot() (map[string]bool, map[string]map[string]bool, map[string]map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cmds := make(map[string]bool, len(r.commands))
	for k := range r.commands {
		cmds[k] = true
	}
	return cmds, copyNested(r.flags), copyNested(r.byTool)
}

func copyNested(m map[string]map[string]bool) map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(m))
	for k, v := range m {
		inner := make(map[string]bool, len(v))
		for f := range v {
			inner[f] = true
		}
		out[k] = inner
	}
	return out
}

func recordingRoot(rec *coverageRecorder) func() *cobra.Command {
	return func() *cobra.Command {
		root := cli.NewRootCmd()
		var stub func(*cobra.Command)
		stub = func(c *cobra.Command) {
			c.RunE = func(cmd *cobra.Command, _ []string) error {
				rec.record(cmd)
				return nil
			}
			c.Run = nil
			c.PreRunE = nil
			c.PreRun = nil
			c.PersistentPreRunE = nil
			c.PersistentPreRun = nil
			for _, child := range c.Commands() {
				stub(child)
			}
		}
		stub(root)
		return root
	}
}

func connectRecording(t *testing.T, rec *coverageRecorder) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	srv := mcpserver.New(mcpserver.Config{Version: "test", NewRoot: recordingRoot(rec), Label: cli.Label, Message: cli.Message, Hint: cli.Hint})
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

func requiredProps(t *testing.T, name string, schema any) []string {
	t.Helper()
	data, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("tool %q: marshal input schema: %v", name, err)
	}
	var doc struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("tool %q: parse input schema: %v", name, err)
	}
	return doc.Required
}

func driveTool(t *testing.T, cs *mcp.ClientSession, rec *coverageRecorder, name string, schema any) {
	t.Helper()
	rec.setTool(name)
	full := synthesizeArgs(t, name, schema)
	for k, v := range full {
		if _, ok := v.(string); ok {
			full[k] = "1h"
		}
	}
	base := map[string]any{}
	for _, p := range requiredProps(t, name, schema) {
		base[p] = full[p]
	}
	for prop, val := range full {
		if _, req := base[prop]; req {
			continue
		}
		args := map[string]any{prop: val}
		for k, v := range base {
			args[k] = v
		}
		_, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	}
	_, _ = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: full})
}

func TestCobraReachableFromMCP(t *testing.T) {
	initRepo(t)
	rec := newCoverageRecorder()
	cs := connectRecording(t, rec)

	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) == 0 {
		t.Fatal("no tools registered")
	}
	for _, tool := range res.Tools {
		driveTool(t, cs, rec, tool.Name, tool.InputSchema)
	}

	coveredCmds, coveredFlags, toolPaths := rec.snapshot()

	var missFlags []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if !c.HasSubCommands() {
			checkLeafFlags(c, coveredCmds, coveredFlags, &missFlags)
		}
		for _, child := range c.Commands() {
			walk(child)
		}
	}
	walk(cli.NewRootCmd())

	var toolsNoLeaf []string
	for _, tool := range res.Tools {
		if !reachedNonRoot(toolPaths[tool.Name]) {
			toolsNoLeaf = append(toolsNoLeaf, tool.Name)
		}
	}

	sort.Strings(missFlags)
	sort.Strings(toolsNoLeaf)
	if len(missFlags) == 0 && len(toolsNoLeaf) == 0 {
		return
	}
	if len(toolsNoLeaf) > 0 {
		t.Errorf("%d MCP tool(s) reached no non-root command path:\n  %s",
			len(toolsNoLeaf), strings.Join(toolsNoLeaf, "\n  "))
	}
	if len(missFlags) > 0 {
		t.Errorf("MCP tools do not reach %d flag(s) on exposed commands:\n  %s",
			len(missFlags), strings.Join(missFlags, "\n  "))
	}
}

func reachedNonRoot(paths map[string]bool) bool {
	for path := range paths {
		if len(strings.Fields(path)) >= 2 {
			return true
		}
	}
	return false
}

func checkLeafFlags(c *cobra.Command, coveredCmds map[string]bool, coveredFlags map[string]map[string]bool, missFlags *[]string) {
	path := c.CommandPath()
	if len(strings.Fields(path)) < 2 || !coveredCmds[path] {
		return
	}
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if excludedFlags[f.Name] || positionalAliasFlags[c.Name()+" --"+f.Name] {
			return
		}
		if !coveredFlags[path][f.Name] {
			*missFlags = append(*missFlags, path+" --"+f.Name)
		}
	})
}
