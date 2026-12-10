package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type docAddArgs struct {
	localityArgs
	noteAddArgs
	When string `json:"when,omitempty" jsonschema:"free-text read-this-when trigger"`
}

type docEditArgs struct {
	noteEditArgs
	Append string `json:"append,omitempty" jsonschema:"paragraph added to the end of the body as it stands when the edit lands; excludes body"`
	When   string `json:"when,omitempty" jsonschema:"new read-this-when trigger"`
}

func registerDoc(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "doc_add", Description: "Record living guidance as a doc: the FULL markdown in body, a free-text when-trigger, and the note freshness lifecycle. The ack is a summary; doc_show reads the body back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in docAddArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--body", in.Body)
			if err != nil {
				return nil, nil, err
			}
			flags = optStr(flags, "--when", in.When)
			flags = optRepeated(flags, "--label", in.Labels)
			flags = anchorSetFlags(flags, in.anchorSetArgs)
			flags = optRepeated(flags, "--attach", in.Attach)
			flags = localityFlags(flags, in.localityArgs)
			return b.run(ctx, argvFor([]string{"doc", "add"}, flags, in.Title)...)
		})

	addTool(ts, &mcp.Tool{Name: "doc_edit", Description: "Edit a doc: title, body or an appended paragraph, when-trigger, labels, anchors, and attachments. The ack is a summary; doc_show reads the body back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in docEditArgs) (*mcp.CallToolResult, any, error) {
			flags, err := noteDocEditFlags(in.noteEditArgs)
			if err != nil {
				return nil, nil, err
			}
			if flags, err = freeTextFlag(flags, "--append", in.Append); err != nil {
				return nil, nil, err
			}
			flags = optStr(flags, "--when", in.When)
			return b.run(ctx, argvFor([]string{"doc", "edit"}, flags, in.ID)...)
		})

	docSummaries := "Returns summaries without the body; doc_show reads one back in full."
	registerNoteDocShared(ts, b, "doc", docSummaries)
	registerEntitySearch(ts, b, "doc", docSummaries)
}
