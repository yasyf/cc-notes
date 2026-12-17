package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yasyf/cc-notes/internal/store"
)

// ContentBlock is a transport-neutral content item returned by a tool call or progress update.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
}

// ToolError is a structured error returned when a tool invocation fails.
type ToolError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Hint      string         `json:"hint,omitempty"`
	Retryable *bool          `json:"retryable,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// Progress is an incremental status or output update emitted during a tool call.
type Progress struct {
	Message  string
	Progress *float64
	Total    *float64
	Content  []ContentBlock
	Details  any
}

// ProgressFunc receives incremental progress updates for an in-flight tool call.
type ProgressFunc func(Progress)

type progressKey struct{}

// WithProgress attaches fn to ctx so tool execution can stream progress updates.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, fn)
}

// ReportProgress sends p to the progress callback attached to ctx, if any.
func ReportProgress(ctx context.Context, p Progress) {
	if fn, ok := progressFrom(ctx); ok {
		fn(p)
	}
}

func progressFrom(ctx context.Context) (ProgressFunc, bool) {
	fn, ok := ctx.Value(progressKey{}).(ProgressFunc)
	return fn, ok && fn != nil
}

// ToolAnnotations describes behavioral hints for a tool in the catalog.
type ToolAnnotations struct {
	ReadOnly    bool `json:"read_only"`
	Destructive bool `json:"destructive"`
	Idempotent  bool `json:"idempotent"`
	OpenWorld   bool `json:"open_world"`
}

// CatalogTool describes a registered tool's schema, annotations, and execution mode.
type CatalogTool struct {
	Name          string
	Description   string
	InputSchema   *jsonschema.Schema
	Annotations   ToolAnnotations
	ExecutionMode string
}

// CallOutcome holds the transport-neutral result or structured error of a tool invocation.
type CallOutcome struct {
	Content           []ContentBlock
	StructuredContent any
	IsError           bool
	Error             *ToolError
}

type catalogEntry struct {
	tool   CatalogTool
	props  toolProps
	invoke func(ctx context.Context, strippedArgs json.RawMessage) (*mcp.CallToolResult, error)
}

// Catalog is the transport-neutral registry of cc-notes tools shared by MCP and toolserver.
type Catalog struct {
	entries      []catalogEntry
	byName       map[string]int
	instructions string
}

// NewCatalog builds a Catalog wired to the CLI bridge described by cfg.
func NewCatalog(cfg Config) *Catalog {
	b := &bridge{
		newRoot:     cfg.NewRoot,
		label:       cfg.Label,
		message:     cfg.Message,
		hint:        cfg.Hint,
		retained:    cfg.Store,
		retainedFor: cfg.RetainedFor,
	}
	c := &Catalog{
		byName:       map[string]int{},
		instructions: instructions,
	}
	ts := &toolset{catalog: c, props: map[string]toolProps{}}
	registerAll(ts, b)
	return c
}

func (c *Catalog) add(entry catalogEntry) {
	if idx, exists := c.byName[entry.tool.Name]; exists {
		c.entries[idx] = entry
		return
	}
	c.byName[entry.tool.Name] = len(c.entries)
	c.entries = append(c.entries, entry)
}

// Instructions returns the server-level tool usage instructions for clients.
func (c *Catalog) Instructions() string {
	return c.instructions
}

// Tools returns a snapshot of all registered tool descriptors in registration order.
func (c *Catalog) Tools() []CatalogTool {
	out := make([]CatalogTool, len(c.entries))
	for i, e := range c.entries {
		out[i] = e.tool
	}
	return out
}

// Has reports whether a tool with the given name is registered in the catalog.
func (c *Catalog) Has(name string) bool {
	_, ok := c.byName[name]
	return ok
}

// Call validates rawArgs and invokes the named tool, reporting whether the tool existed.
func (c *Catalog) Call(ctx context.Context, name string, rawArgs json.RawMessage) (*CallOutcome, bool) {
	idx, ok := c.byName[name]
	if !ok {
		return nil, false
	}
	entry := c.entries[idx]
	arguments := map[string]json.RawMessage{}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &arguments); err != nil {
			return invalidArgsOutcome(name + ": arguments must be a JSON object"), true
		}
		if arguments == nil {
			arguments = map[string]json.RawMessage{}
		}
	}
	accepted := make(map[string]bool, len(entry.props.accepted))
	for _, prop := range entry.props.accepted {
		accepted[prop] = true
	}
	rewriteAliases(arguments, accepted)
	var unknown []string
	for prop := range arguments {
		if !accepted[prop] {
			unknown = append(unknown, prop)
		}
	}
	var missing []string
	if len(unknown) == 0 {
		for _, prop := range entry.props.accepted {
			if _, sent := arguments[prop]; entry.props.required[prop] && !sent {
				missing = append(missing, prop)
			}
		}
	}
	if len(unknown) > 0 || len(missing) > 0 {
		sort.Strings(unknown)
		msg := argumentErrorMessage(name, entry.props, accepted, unknown, missing)
		return invalidArgsOutcome(msg), true
	}
	if rawRepo, exists := arguments[repoArg]; exists {
		var repo string
		if err := json.Unmarshal(rawRepo, &repo); err != nil {
			return invalidArgsOutcome(name + `: property "repo" must be a string`), true
		}
		delete(arguments, repoArg)
		if repo != "" {
			if !filepath.IsAbs(repo) {
				if wd, ok := store.Workdir(ctx); ok {
					repo = filepath.Join(wd, repo)
				}
			}
			ctx = context.WithValue(ctx, repoKey{}, repo)
		}
	}
	stripped, err := json.Marshal(arguments)
	if err != nil {
		return toolErrOutcome("invalid_arguments", err.Error(), "", nil), true
	}
	res, err := entry.invoke(ctx, stripped)
	if err != nil {
		return mapCallError(ctx, err), true
	}
	return mapCallResult(res), true
}

func invalidArgsOutcome(msg string) *CallOutcome {
	retryable := false
	return &CallOutcome{
		IsError: true,
		Content: []ContentBlock{{Type: "text", Text: msg}},
		Error: &ToolError{
			Code:      "invalid_arguments",
			Message:   msg,
			Retryable: &retryable,
		},
	}
}

func toolErrOutcome(code, message, hint string, retryable *bool) *CallOutcome {
	text := message
	if hint != "" {
		text += "\n" + hint
	}
	return &CallOutcome{
		IsError: true,
		Content: []ContentBlock{{Type: "text", Text: text}},
		Error: &ToolError{
			Code:      code,
			Message:   message,
			Hint:      hint,
			Retryable: retryable,
		},
	}
}

func mapCallError(ctx context.Context, err error) *CallOutcome {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		retryable := false
		msg := "tool call cancelled"
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			msg = cause.Error()
		}
		return toolErrOutcome("cancelled", msg, "", &retryable)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		retryable := true
		return toolErrOutcome("timeout", "tool call timed out", "", &retryable)
	}
	var runErr *toolRunError
	if errors.As(err, &runErr) {
		code := mapLabelToErrorCode(runErr.label)
		retryable := code == "conflict" || code == "timeout"
		return &CallOutcome{
			IsError: true,
			Content: []ContentBlock{{Type: "text", Text: runErr.Error()}},
			Error: &ToolError{
				Code:      code,
				Message:   runErr.message,
				Hint:      runErr.hint,
				Retryable: &retryable,
			},
		}
	}
	var unmarshalErr *argUnmarshalError
	if errors.As(err, &unmarshalErr) {
		return invalidArgsOutcome(unmarshalErr.Error())
	}
	retryable := false
	return toolErrOutcome("tool_error", err.Error(), "", &retryable)
}

func mapLabelToErrorCode(label string) string {
	switch label {
	case "usage":
		return "invalid_arguments"
	case "not-found":
		return "not_found"
	case "conflict", "ambiguous":
		return "conflict"
	default:
		return "tool_error"
	}
}

func mapCallResult(res *mcp.CallToolResult) *CallOutcome {
	blocks := make([]ContentBlock, 0, len(res.Content))
	for _, block := range res.Content {
		if tc, ok := block.(*mcp.TextContent); ok {
			blocks = append(blocks, ContentBlock{Type: "text", Text: tc.Text})
		}
	}
	if res.IsError {
		msg := "tool returned an error"
		if len(blocks) > 0 && blocks[0].Text != "" {
			msg = blocks[0].Text
		}
		retryable := false
		return &CallOutcome{
			IsError: true,
			Content: blocks,
			Error: &ToolError{
				Code:      "tool_error",
				Message:   msg,
				Retryable: &retryable,
			},
		}
	}
	var structured any
	if len(blocks) > 0 {
		trimmed := strings.TrimSpace(blocks[0].Text)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var parsed any
			if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
				structured = parsed
			}
		}
	}
	return &CallOutcome{
		IsError:           false,
		Content:           blocks,
		StructuredContent: structured,
	}
}

type argUnmarshalError struct {
	err error
}

func (e *argUnmarshalError) Error() string { return e.err.Error() }

func (e *argUnmarshalError) Unwrap() error { return e.err }

func annotationsFor(name string) (ToolAnnotations, string) {
	readOnly := isReadOnlyTool(name)
	ann := ToolAnnotations{
		ReadOnly:    readOnly,
		Destructive: isDestructiveTool(name),
		Idempotent:  readOnly || isIdempotentMutation(name),
		OpenWorld:   name == "sync" || name == "ledger_sync" || name == "task_validate",
	}
	mode := "sequential"
	if readOnly {
		mode = "parallel"
	}
	return ann, mode
}

func isReadOnlyTool(name string) bool {
	switch name {
	case "status", "relevant", "history", "search", "show", "blame",
		"attachment_path", "local_list", "papercut_list", "papercut_show":
		return true
	}
	for _, suffix := range []string{
		"_list", "_show", "_search", "_review", "_match",
		"_ready", "_stale", "_backlog", "_archived",
	} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func isDestructiveTool(name string) bool {
	for _, suffix := range []string{"_rm", "_abandon", "_cancel", "_expire", "_unlink", "_undep"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func isIdempotentMutation(name string) bool {
	switch name {
	case "attachment_get", "local_mark", "local_unmark", "reconcile", "sync", "ledger_sync":
		return true
	}
	for _, suffix := range []string{
		"_verify", "_activate", "_archive", "_approve", "_done", "_complete",
		"_reopen", "_met", "_failed", "_pending", "_clear", "_confirm",
		"_row_set", "_row_rm", "_link", "_dep",
	} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// Successor returns a probe that reports the installed binary path once arg0 resolves to a different file than self.
func Successor(self, arg0 string) (func() string, error) {
	return successor(self, arg0)
}
