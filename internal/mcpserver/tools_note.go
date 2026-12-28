package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noteAddArgs struct {
	localityArgs
	Title  string   `json:"title" jsonschema:"short handle for the note"`
	Body   string   `json:"body,omitempty" jsonschema:"note body (markdown)"`
	Labels []string `json:"labels,omitempty" jsonschema:"labels (echoed as 'tags' in the note DTO)"`
	anchorSetArgs
	Attach []string `json:"attach,omitempty" jsonschema:"file paths to attach via git-lfs (uploaded on sync)"`
}

func registerNote(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "note_add", Description: "Record a durable fact or decision as a note (git-synced, optionally anchored to commits/paths/dirs/branches). The ack is a summary; show reads the body back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in noteAddArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--body", in.Body)
			if err != nil {
				return nil, nil, err
			}
			flags = optRepeated(flags, "--label", in.Labels)
			flags = anchorSetFlags(flags, in.anchorSetArgs)
			flags = optRepeated(flags, "--attach", in.Attach)
			flags = localityFlags(flags, in.localityArgs)
			return b.run(ctx, argvFor([]string{"note", "add"}, flags, in.Title)...)
		})
}

type entityIDArgs struct {
	ID string `json:"id" jsonschema:"entity id prefix"`
}

type commentArgs struct {
	ID   string `json:"id" jsonschema:"entity id prefix"`
	Body string `json:"body" jsonschema:"comment text"`
}

type entityListArgs struct {
	Labels            []string `json:"labels,omitempty" jsonschema:"require every label (ANDed; echoed as 'tags' in the DTO)"`
	Path              string   `json:"path,omitempty" jsonschema:"require path anchor"`
	Commit            string   `json:"commit,omitempty" jsonschema:"require commit anchor"`
	Dir               string   `json:"dir,omitempty" jsonschema:"require directory anchor"`
	Branch            string   `json:"branch,omitempty" jsonschema:"require branch anchor"`
	Limit             *int     `json:"limit,omitempty" jsonschema:"keep the N most recently updated (0 = all)"`
	All               bool     `json:"all,omitempty" jsonschema:"include tombstoned entities"`
	IncludeSuperseded bool     `json:"include_superseded,omitempty" jsonschema:"include superseded entities"`
	Full              bool     `json:"full,omitempty" jsonschema:"emit each stored record (body, timestamps, superseded_by) instead of its summary"`
}

type entitySearchArgs struct {
	Query  string   `json:"query" jsonschema:"search query (matches title, labels, body)"`
	Labels []string `json:"labels,omitempty" jsonschema:"require every label (ANDed; echoed as 'tags' in the DTO)"`
	Limit  *int     `json:"limit,omitempty" jsonschema:"maximum results (0 = all; default 20)"`
	Author string   `json:"author,omitempty" jsonschema:"require author"`
	Path   string   `json:"path,omitempty" jsonschema:"require path anchor"`
	Dir    string   `json:"dir,omitempty" jsonschema:"require directory anchor"`
	Branch string   `json:"branch,omitempty" jsonschema:"require branch anchor"`
	Commit string   `json:"commit,omitempty" jsonschema:"require commit anchor"`
}

func entitySearchFlags(in entitySearchArgs) []string {
	flags := []string{"--json"}
	flags = optRepeated(flags, "--label", in.Labels)
	flags = optInt(flags, "--limit", in.Limit)
	flags = optStr(flags, "--author", in.Author)
	flags = optStr(flags, "--path", in.Path)
	flags = optStr(flags, "--dir", in.Dir)
	flags = optStr(flags, "--branch", in.Branch)
	return optStr(flags, "--commit", in.Commit)
}
