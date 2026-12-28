package mcpserver

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ledgerRowSetArgs struct {
	ID      string            `json:"id" jsonschema:"ledger id prefix"`
	Key     string            `json:"key" jsonschema:"row key"`
	Fields  map[string]string `json:"fields" jsonschema:"field name to value"`
	Replace bool              `json:"replace,omitempty" jsonschema:"drop the fields this call omits instead of leaving them standing"`
}

type ledgerRowListArgs struct {
	ID    string            `json:"id" jsonschema:"ledger id prefix"`
	Where map[string]string `json:"where,omitempty" jsonschema:"keep only rows whose fields hold every pair"`
}

func registerLedger(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "ledger_show", Description: "Show one ledger with its rows, narrowed to the rows whose fields hold every where pair."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ledgerRowListArgs) (*mcp.CallToolResult, any, error) {
			flags := append([]string{"--json"}, fieldFlags("--where", in.Where)...)
			return b.run(ctx, argvFor([]string{"ledger", "show"}, flags, in.ID)...)
		})

	addTool(ts, &mcp.Tool{Name: "ledger_row_set", Description: "Write fields into one row, inserting it when the ledger has none. Fields this call does not name keep their value unless replace is set."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ledgerRowSetArgs) (*mcp.CallToolResult, any, error) {
			flags := []string{"--json", "--key", in.Key}
			flags = append(flags, fieldFlags("--field", in.Fields)...)
			flags = optBool(flags, "--replace", in.Replace)
			return b.run(ctx, argvFor([]string{"ledger", "row", "set"}, flags, in.ID)...)
		})

	addTool(ts, &mcp.Tool{Name: "ledger_row_list", Description: "List a ledger's rows, narrowed to the rows whose fields hold every where pair."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ledgerRowListArgs) (*mcp.CallToolResult, any, error) {
			flags := append([]string{"--json"}, fieldFlags("--where", in.Where)...)
			return b.run(ctx, argvFor([]string{"ledger", "row", "list"}, flags, in.ID)...)
		})
}

func fieldFlags(flag string, fields map[string]string) []string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	slices.Sort(names)
	argv := make([]string, 0, 2*len(names))
	for _, name := range names {
		argv = append(argv, flag, name+"="+fields[name])
	}
	return argv
}
