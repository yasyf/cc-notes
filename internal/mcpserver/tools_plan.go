package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type planAddArgs struct {
	localityArgs
	Title    string   `json:"title" jsonschema:"short handle for the plan"`
	Body     string   `json:"body,omitempty" jsonschema:"the plan text, verbatim — context, approach, pitfalls, verification (required unless body_file is given)"`
	BodyFile string   `json:"body_file,omitempty" jsonschema:"read the plan text from this file instead of body"`
	Approved bool     `json:"approved,omitempty" jsonschema:"record the plan already approved instead of draft"`
	Labels   []string `json:"labels,omitempty" jsonschema:"labels"`
	anchorSetArgs
}

func registerPlan(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "plan_add", Description: "Record an approved plan verbatim — context, approach, pitfalls, verification — as a durable record the next agent can execute. The ack is a summary; show reads the text and the tasks pointing at it back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in planAddArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--body", in.Body)
			if err != nil {
				return nil, nil, err
			}
			flags = optStr(flags, "--body-file", in.BodyFile)
			flags = optBool(flags, "--approved", in.Approved)
			flags = optRepeated(flags, "--label", in.Labels)
			flags = anchorSetFlags(flags, in.anchorSetArgs)
			flags = localityFlags(flags, in.localityArgs)
			return b.run(ctx, argvFor([]string{"plan", "add"}, flags, in.Title)...)
		})

	commentTool(ts, b, "plan")
}
