package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type statusArgs struct {
	Tasks bool `json:"tasks,omitempty" jsonschema:"report only the task buckets (backlog, your branch, in-progress leases), skipping the record counts and their drift review"`
}

type relevantArgs struct {
	Path     string `json:"path" jsonschema:"repository path to weigh notes, docs, logs, runbooks, and investigations against"`
	Branch   string `json:"branch,omitempty" jsonschema:"branch to weigh against (default: current HEAD branch)"`
	Base     string `json:"base,omitempty" jsonschema:"merge-base reference for cross-author signals (default: remote default branch)"`
	Limit    *int   `json:"limit,omitempty" jsonschema:"maximum results (negative: unlimited; default 10)"`
	Attached bool   `json:"attached,omitempty" jsonschema:"keep only entities anchored to the path or a parent directory"`
	Worktree bool   `json:"worktree,omitempty" jsonschema:"drift-check path anchors against uncommitted working-tree edits"`
}

type searchArgs struct {
	Query  string   `json:"query" jsonschema:"search query (matches titles, labels, bodies, doc triggers, task descriptions, log entries, and runbook steps)"`
	Labels []string `json:"labels,omitempty" jsonschema:"require every label (ANDed; echoed as 'tags' in entity DTOs)"`
	Limit  *int     `json:"limit,omitempty" jsonschema:"maximum results (0 = all; default 20)"`
	Path   string   `json:"path,omitempty" jsonschema:"require path anchor"`
	Commit string   `json:"commit,omitempty" jsonschema:"require commit anchor"`
	Dir    string   `json:"dir,omitempty" jsonschema:"require directory anchor"`
	Branch string   `json:"branch,omitempty" jsonschema:"require branch anchor"`
}

func registerRepo(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "status", Description: "Orient on the backlog: tasks in flight, who holds what, and notes and docs needing attention. Tasks come back as summaries; show reads one back in full."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in statusArgs) (*mcp.CallToolResult, any, error) {
			return b.run(ctx, optBool([]string{"status", "--json"}, "--tasks", in.Tasks)...)
		})

	addTool(ts, &mcp.Tool{Name: "relevant", Description: "Surface the notes, docs, logs, runbooks, and investigations anchored to a repository path — run before editing unfamiliar code. Each hit is a summary under its kind key; show reads one back in full."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in relevantArgs) (*mcp.CallToolResult, any, error) {
			flags := []string{"--json"}
			flags = optStr(flags, "--branch", in.Branch)
			flags = optStr(flags, "--base", in.Base)
			flags = optInt(flags, "--limit", in.Limit)
			flags = optBool(flags, "--attached", in.Attached)
			flags = optBool(flags, "--worktree", in.Worktree)
			return b.run(ctx, argvFor([]string{"relevant"}, flags, in.Path)...)
		})

	addTool(ts, &mcp.Tool{Name: "search", Description: "Ranked search across every note, doc, log, runbook, and investigation. Each hit is a summary under its kind key; show reads one back in full."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in searchArgs) (*mcp.CallToolResult, any, error) {
			flags := []string{"--json"}
			flags = optRepeated(flags, "--label", in.Labels)
			flags = optInt(flags, "--limit", in.Limit)
			flags = optStr(flags, "--path", in.Path)
			flags = optStr(flags, "--commit", in.Commit)
			flags = optStr(flags, "--dir", in.Dir)
			flags = optStr(flags, "--branch", in.Branch)
			return b.run(ctx, argvFor([]string{"search"}, flags, in.Query)...)
		})

	idTool(ts, b, "show", "Show any note, doc, log, task, sprint, project, runbook, ledger, investigation, plan, or answer by id prefix.", "show")
}
