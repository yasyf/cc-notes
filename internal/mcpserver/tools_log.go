package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type logAddArgs struct {
	localityArgs
	Title  string   `json:"title" jsonschema:"short handle for the log"`
	Text   string   `json:"text,omitempty" jsonschema:"optional first entry text"`
	Labels []string `json:"labels,omitempty" jsonschema:"labels (echoed as 'tags' in the log DTO)"`
	anchorSetArgs
	Attach []string `json:"attach,omitempty" jsonschema:"file paths to attach via git-lfs"`
}

type logAppendArgs struct {
	ID      string   `json:"id" jsonschema:"log id prefix"`
	Text    string   `json:"text,omitempty" jsonschema:"entry text (required unless attach is given)"`
	Attach  []string `json:"attach,omitempty" jsonschema:"file paths to attach via git-lfs"`
	Replace bool     `json:"replace,omitempty" jsonschema:"allow attach to overwrite a live attachment with the same name"`
}

func registerLog(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "log_add", Description: "Create an append-only log (incident timeline, rollout log, debugging record). The ack is a summary carrying the entry tally; show reads the entries back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in logAddArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--entry", in.Text)
			if err != nil {
				return nil, nil, err
			}
			flags = optRepeated(flags, "--label", in.Labels)
			flags = anchorSetFlags(flags, in.anchorSetArgs)
			flags = optRepeated(flags, "--attach", in.Attach)
			flags = localityFlags(flags, in.localityArgs)
			return b.run(ctx, argvFor([]string{"log", "add"}, flags, in.Title)...)
		})

	addTool(ts, &mcp.Tool{Name: "log_append", Description: "Append one entry to a log, and/or attach files. Entries are append-only. The ack is a summary carrying the entry tally; show reads the entries back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in logAppendArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--entry", in.Text)
			if err != nil {
				return nil, nil, err
			}
			flags = optRepeated(flags, "--attach", in.Attach)
			flags = optBool(flags, "--replace", in.Replace)
			return b.run(ctx, argvFor([]string{"log", "append"}, flags, in.ID)...)
		})
}
