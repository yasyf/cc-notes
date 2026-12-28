package mcpserver_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func acceptedProps(t *testing.T, name string, schema any) []string {
	t.Helper()
	data, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("tool %q: marshal input schema: %v", name, err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("tool %q: parse input schema: %v", name, err)
	}
	props := make([]string, 0, len(doc.Properties))
	for p := range doc.Properties {
		props = append(props, p)
	}
	return props
}

func TestMCPUnknownKeyNamesAccepted(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) == 0 {
		t.Fatal("no tools registered")
	}

	const bogus = "bogus_key_zzz"
	for _, tool := range res.Tools {
		out, callErr := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name, Arguments: map[string]any{bogus: "x"}})
		if callErr != nil {
			t.Errorf("tool %q: protocol error calling with a bogus key: %v", tool.Name, callErr)
			continue
		}
		if !out.IsError {
			t.Errorf("tool %q: bogus key did not produce an error result: %s", tool.Name, toolText(out))
			continue
		}
		text := toolText(out)
		if !strings.Contains(text, bogus) {
			t.Errorf("tool %q: error text does not name the unknown key %q: %s", tool.Name, bogus, text)
		}
		for _, prop := range acceptedProps(t, tool.Name, tool.InputSchema) {
			if !strings.Contains(text, prop) {
				t.Errorf("tool %q: error text omits accepted property %q: %s", tool.Name, prop, text)
			}
		}
	}
}

func TestMCPWrongKeyHints(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	tests := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{
			name: "plan_comment comment->body",
			tool: "plan_comment",
			args: map[string]any{"id": "abc", "comment": "hi"},
			want: `plan_comment: unknown property "comment" (did you mean "body"?); accepted: id*, body*, repo (* = required)`,
		},
		{
			name: "papercut complaint->body",
			tool: "papercut",
			args: map[string]any{"complaint": "the tool dead-ended"},
			want: `papercut: unknown property "complaint" (did you mean "body"?); accepted: body*, model, repo (* = required)`,
		},
		{
			name: "papercut title->body",
			tool: "papercut",
			args: map[string]any{"title": "dead end", "body": "the tool dead-ended"},
			want: `papercut: unknown property "title" (did you mean "body"?); accepted: body*, model, repo (* = required)`,
		},
		{
			name: "plan_comment task->id",
			tool: "plan_comment",
			args: map[string]any{"task": "abc", "body": "hi"},
			want: `plan_comment: unknown property "task" (did you mean "id"?); accepted: id*, body*, repo (* = required)`,
		},
		{
			name: "log_append log_id->id",
			tool: "log_append",
			args: map[string]any{"log_id": "abc", "text": "entry"},
			want: `log_append: unknown property "log_id" (did you mean "id"?); accepted: id*, attach, replace, repo, text (* = required)`,
		},
		{
			name: "note_add tags->labels",
			tool: "note_add",
			args: map[string]any{"title": "Fact", "tags": []string{"a"}},
			want: `note_add: unknown property "tags" (did you mean "labels"?); accepted: title*, attach, body, branches, commits, dirs, labels, local, paths, repo, sync (* = required)`,
		},
		{
			name: "note_add text->body when body taken",
			tool: "note_add",
			args: map[string]any{"title": "Fact", "body": "a", "text": "b"},
			want: `note_add: unknown property "text" (did you mean "body"?); accepted: title*, attach, body, branches, commits, dirs, labels, local, paths, repo, sync (* = required)`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatalf("call %s: %v", tc.tool, err)
			}
			if !out.IsError {
				t.Fatalf("tool %s did not return an error result: %s", tc.tool, toolText(out))
			}
			if got := toolText(out); got != tc.want {
				t.Fatalf("error text =\n  %q\nwant\n  %q", got, tc.want)
			}
		})
	}
}

func TestInputSchemasClosed(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) == 0 {
		t.Fatal("no tools registered")
	}
	for _, tool := range res.Tools {
		data, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Errorf("tool %q: marshal input schema: %v", tool.Name, err)
			continue
		}
		if !strings.Contains(string(data), `"additionalProperties":false`) {
			t.Errorf("tool %q: input schema is not closed (no additionalProperties:false): %s", tool.Name, data)
		}
	}
}

func TestMCPMissingRequiredNamed(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	tests := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{
			name: "plan_comment without body",
			tool: "plan_comment",
			args: map[string]any{"id": "abc"},
			want: `plan_comment: missing required property "body"; accepted: id*, body*, repo (* = required)`,
		},
		{
			name: "plan_comment with no arguments",
			tool: "plan_comment",
			args: map[string]any{},
			want: `plan_comment: missing required property "id"; missing required property "body"; accepted: id*, body*, repo (* = required)`,
		},
		{
			name: "ledger_row_set without fields",
			tool: "ledger_row_set",
			args: map[string]any{"id": "abc", "key": "k1"},
			want: `ledger_row_set: missing required property "fields"; accepted: id*, key*, fields*, replace, repo (* = required)`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatalf("call %s: %v", tc.tool, err)
			}
			if !out.IsError {
				t.Fatalf("tool %s did not return an error result: %s", tc.tool, toolText(out))
			}
			if got := toolText(out); got != tc.want {
				t.Fatalf("error text =\n  %q\nwant\n  %q", got, tc.want)
			}
		})
	}
}

func TestMCPDescriptionAliasesBody(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	type described struct {
		Description string `json:"description"`
	}

	noteID := ackID(t, call(t, cs, "note_add", map[string]any{"title": "Deploy", "description": "ship it"}))
	if got := show[noteOut](t, cs, "show", noteID).Body; got != "ship it" {
		t.Fatalf("note body = %q, want %q", got, "ship it")
	}

	taskID := ackID(t, call(t, cs, "task_add", map[string]any{
		"title":                  "Wire the layer",
		"description":            "through the middleware",
		"no_validation_criteria": true,
	}))
	if got := show[described](t, cs, "show", taskID).Description; got != "through the middleware" {
		t.Fatalf("task description = %q, want %q", got, "through the middleware")
	}
}

func TestMCPDescriptionAliasRejected(t *testing.T) {
	initRepo(t)
	cs := connect(t)

	tests := []struct {
		name string
		tool string
		args map[string]any
	}{
		{
			name: "body and description",
			tool: "note_add",
			args: map[string]any{"title": "Deploy", "body": "ship it", "description": "ship it too"},
		},
		{
			name: "tool without body",
			tool: "show",
			args: map[string]any{"id": "abc", "description": "mine"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatalf("call %s: %v", tc.tool, err)
			}
			if !out.IsError {
				t.Fatalf("tool %s accepted description: %s", tc.tool, toolText(out))
			}
			if text := toolText(out); !strings.Contains(text, `unknown property "description"`) {
				t.Fatalf("error text does not name description: %s", text)
			}
		})
	}
}

func TestMCPContentAliases(t *testing.T) {
	for _, field := range []string{"body", "description", "entry", "text"} {
		t.Run(field, func(t *testing.T) {
			initRepo(t)
			cs := connect(t)
			const content = "first line\nsecond line — verbatim"
			noteID := ackID(t, call(t, cs, "note_add", map[string]any{"title": "Note", field: content}))
			if got := show[noteOut](t, cs, "show", noteID).Body; got != content {
				t.Fatalf("note body = %q, want %q", got, content)
			}

			logID := ackID(t, call(t, cs, "log_add", map[string]any{"title": "Log", field: content}))
			call(t, cs, "log_append", map[string]any{"id": logID, field: content})
			logged := show[logOut](t, cs, "show", logID)
			if len(logged.Entries) != 2 || logged.Entries[0].Text != content || logged.Entries[1].Text != content {
				t.Fatalf("log entries = %+v, want two entries containing %q", logged.Entries, content)
			}
		})
	}
}

func TestMCPContentAliasCollisions(t *testing.T) {
	initRepo(t)
	cs := connect(t)
	logID := ackID(t, call(t, cs, "log_add", map[string]any{"title": "Unchanged log"}))
	fields := []string{"body", "description", "entry", "text"}
	for i, first := range fields {
		for _, second := range fields[i+1:] {
			t.Run(first+" and "+second, func(t *testing.T) {
				out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
					Name: "log_append", Arguments: map[string]any{"id": logID, first: "one", second: "two"},
				})
				if err != nil {
					t.Fatal(err)
				}
				if !out.IsError || !strings.Contains(toolText(out), "unknown property") {
					t.Fatalf("conflicting fields were not rejected: %s", toolText(out))
				}
			})
		}
	}
	if got := show[logOut](t, cs, "show", logID); len(got.Entries) != 0 {
		t.Fatalf("rejected calls wrote entries: %+v", got.Entries)
	}
}
