package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type answerAddArgs struct {
	localityArgs
	Title         string   `json:"title" jsonschema:"the question the user answered, verbatim"`
	Body          string   `json:"body,omitempty" jsonschema:"the chosen answer on the first line, then optional 'Options: a | b' and 'Notes: ...' lines"`
	RetrievalText string   `json:"retrieval_text,omitempty" jsonschema:"typo-fixed restatement of the question and answer for matching"`
	Labels        []string `json:"labels,omitempty" jsonschema:"labels such as scope:durable and header:<chip> (echoed as 'tags' in the answer DTO)"`
	anchorSetArgs
	Attach []string `json:"attach,omitempty" jsonschema:"file paths to attach via git-lfs (uploaded on sync)"`
}

type answerEditArgs struct {
	noteEditArgs
	RetrievalText string `json:"retrieval_text,omitempty" jsonschema:"new typo-fixed restatement of the question and answer for matching"`
}

type answerSearchArgs struct {
	entitySearchArgs
	Phrase bool `json:"phrase,omitempty" jsonschema:"match query as a single literal substring"`
}

func registerAnswer(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "answer_add", Description: "Record a user's answer to a question: the question verbatim as title, the chosen answer in body, with the note freshness lifecycle. The ack is a summary carrying the answer body."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in answerAddArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--body", in.Body)
			if err != nil {
				return nil, nil, err
			}
			flags = optStr(flags, "--retrieval-text", in.RetrievalText)
			flags = optRepeated(flags, "--label", in.Labels)
			flags = anchorSetFlags(flags, in.anchorSetArgs)
			flags = optRepeated(flags, "--attach", in.Attach)
			flags = localityFlags(flags, in.localityArgs)
			return b.run(ctx, argvFor([]string{"answer", "add"}, flags, in.Title)...)
		})

	addTool(ts, &mcp.Tool{Name: "answer_edit", Description: "Edit an answer: question, answer body, retrieval text, labels, anchors, and attachments. The ack is a summary carrying the answer body."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in answerEditArgs) (*mcp.CallToolResult, any, error) {
			flags, err := noteDocEditFlags(in.noteEditArgs)
			if err != nil {
				return nil, nil, err
			}
			flags = optStr(flags, "--retrieval-text", in.RetrievalText)
			return b.run(ctx, argvFor([]string{"answer", "edit"}, flags, in.ID)...)
		})

	answerSummaries := "Returns summaries carrying each answer body; answer_show reads one back in full."
	registerNoteDocShared(ts, b, "answer", answerSummaries)

	addTool(ts, &mcp.Tool{Name: "answer_search", Description: "Ranked search across answer titles, labels, and bodies. " + answerSummaries},
		func(ctx context.Context, _ *mcp.CallToolRequest, in answerSearchArgs) (*mcp.CallToolResult, any, error) {
			flags := entitySearchFlags(in.entitySearchArgs)
			flags = optBool(flags, "--phrase", in.Phrase)
			return b.run(ctx, argvFor([]string{"answer", "search"}, flags, in.Query)...)
		})

	addTool(ts, &mcp.Tool{Name: "answer_match", Description: "Rank live, unexpired answers against a text with Okapi BM25 over question, labels, and body. Each hit is an answer summary with its score."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in answerMatchArgs) (*mcp.CallToolResult, any, error) {
			flags := optRepeated([]string{"--json"}, "--label", in.Labels)
			flags = optInt(flags, "--limit", in.Limit)
			return b.run(ctx, argvFor([]string{"answer", "match"}, flags, in.Text)...)
		})
}
