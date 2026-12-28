package mcpserver_test

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFreeTextDashRejected(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	planID := ackID(t, call(t, cs, "plan_add", map[string]any{"title": "Deploy", "body": "steps"}))
	logID := ackID(t, call(t, cs, "log_add", map[string]any{"title": "Rollout"}))

	tests := []struct {
		name  string
		tool  string
		field string
		base  map[string]any
	}{
		{"note_add body", "note_add", "body", map[string]any{"title": "Fact"}},
		{"plan_comment body", "plan_comment", "body", map[string]any{"id": planID}},
		{"log_append text", "log_append", "text", map[string]any{"id": logID}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{tc.field: "-"}
			for k, v := range tc.base {
				args[k] = v
			}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: args})
			if err != nil {
				t.Fatalf("call %s: %v", tc.tool, err)
			}
			if !res.IsError {
				t.Fatalf("tool %s with %s=%q did not error: %s", tc.tool, tc.field, "-", toolText(res))
			}
			if got := toolText(res); !strings.Contains(got, `reserved for the CLI's stdin form`) {
				t.Fatalf("tool %s error = %q, want the stdin-form reservation message", tc.tool, got)
			}
		})
	}
}

func TestFreeTextNonDashPasses(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	for _, body := range []string{"plain", "a-b", "--x", " - "} {
		t.Run(body, func(t *testing.T) {
			ack := call(t, cs, "note_add", map[string]any{"title": "Fact", "body": body})
			added := show[noteOut](t, cs, "show", ackID(t, ack))
			if added.Body != body {
				t.Fatalf("note body = %q, want %q (value must pass through unchanged)", added.Body, body)
			}
		})
	}
}
