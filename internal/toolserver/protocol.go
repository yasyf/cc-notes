package toolserver

import (
	"encoding/json"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/yasyf/cc-notes/internal/mcpserver"
)

const (
	// DefaultTimeoutMS is the default per-call execution timeout in milliseconds.
	DefaultTimeoutMS = 120_000
	// MaxSunPathBytes is the maximum Unix domain socket path length portable across Darwin and Linux.
	MaxSunPathBytes = 103

	protocolVersion           = 1
	defaultMaxFrameBytes      = 32 << 20
	defaultControlFrameBytes  = 64 << 10
	defaultProgressFrameBytes = 1 << 20
)

type envelope struct {
	V    *int   `json:"v"`
	Type string `json:"type"`
	ID   string `json:"id"`
}

type helloClient struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Harness   string `json:"harness,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	PID       int    `json:"pid"`
}

type helloRequest struct {
	V            int         `json:"v"`
	Type         string      `json:"type"`
	ID           string      `json:"id"`
	MinV         int         `json:"min_v"`
	MaxV         int         `json:"max_v"`
	Client       helloClient `json:"client"`
	Capabilities []string    `json:"capabilities,omitempty"`
}

type helloServer struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	PID          int    `json:"pid"`
	Role         string `json:"role"`
	Instructions string `json:"instructions,omitempty"`
}

type helloLimits struct {
	MaxFrameBytes    int `json:"max_frame_bytes,omitempty"`
	DefaultTimeoutMS int `json:"default_timeout_ms,omitempty"`
}

type helloOK struct {
	V            int          `json:"v"`
	Type         string       `json:"type"`
	ID           string       `json:"id"`
	SelectedV    int          `json:"selected_v"`
	Server       helloServer  `json:"server"`
	Capabilities []string     `json:"capabilities,omitempty"`
	Limits       *helloLimits `json:"limits,omitempty"`
}

type healthPing struct {
	V    int    `json:"v"`
	Type string `json:"type"`
	ID   string `json:"id"`
}

type healthOK struct {
	V        int    `json:"v"`
	Type     string `json:"type"`
	ID       string `json:"id"`
	OK       bool   `json:"ok"`
	PID      int    `json:"pid"`
	UptimeMS int64  `json:"uptime_ms"`
}

type toolsListRequest struct {
	V         int    `json:"v"`
	Type      string `json:"type"`
	ID        string `json:"id"`
	CWD       string `json:"cwd,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// ToolNamespace describes the tool server's namespace metadata advertised in tools.list.ok.
type ToolNamespace struct {
	Name         string   `json:"name"`
	Aliases      []string `json:"aliases,omitempty"`
	Description  string   `json:"description,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
}

// ToolDescriptor describes one tool's schema, annotations, and exposure metadata in tools.list.ok.
type ToolDescriptor struct {
	Name             string                     `json:"name"`
	Label            string                     `json:"label,omitempty"`
	Description      string                     `json:"description"`
	InputSchema      *jsonschema.Schema         `json:"input_schema"`
	OutputSchema     *jsonschema.Schema         `json:"output_schema,omitempty"`
	Annotations      *mcpserver.ToolAnnotations `json:"annotations,omitempty"`
	Exposure         string                     `json:"exposure,omitempty"`
	DefaultActive    *bool                      `json:"default_active,omitempty"`
	ExecutionMode    string                     `json:"execution_mode,omitempty"`
	PromptSnippet    string                     `json:"prompt_snippet,omitempty"`
	PromptGuidelines []string                   `json:"prompt_guidelines,omitempty"`
	Meta             map[string]any             `json:"meta,omitempty"`
}

// ToolsListOK is the wire response payload for a tools.list request.
type ToolsListOK struct {
	V         int              `json:"v"`
	Type      string           `json:"type"`
	ID        string           `json:"id"`
	Namespace ToolNamespace    `json:"namespace"`
	Tools     []ToolDescriptor `json:"tools"`
}

type toolCallContext struct {
	Harness        string            `json:"harness"`
	SessionID      string            `json:"session_id"`
	CWD            string            `json:"cwd"`
	ToolCallID     string            `json:"tool_call_id,omitempty"`
	ClientPID      int               `json:"client_pid,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	DeadlineUnixMS int64             `json:"deadline_unix_ms,omitempty"`
	StreamProgress *bool             `json:"stream_progress,omitempty"`
}

type toolsCallRequest struct {
	V         int             `json:"v"`
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Context   toolCallContext `json:"context"`
}

type toolsProgress struct {
	V        int                      `json:"v"`
	Type     string                   `json:"type"`
	ID       string                   `json:"id"`
	Seq      int                      `json:"seq"`
	Message  string                   `json:"message,omitempty"`
	Progress *float64                 `json:"progress,omitempty"`
	Total    *float64                 `json:"total,omitempty"`
	Content  []mcpserver.ContentBlock `json:"content,omitempty"`
	Details  any                      `json:"details,omitempty"`
}

type toolsResult struct {
	V                 int                      `json:"v"`
	Type              string                   `json:"type"`
	ID                string                   `json:"id"`
	IsError           bool                     `json:"is_error"`
	Content           []mcpserver.ContentBlock `json:"content"`
	StructuredContent any                      `json:"structured_content,omitempty"`
	Details           any                      `json:"details,omitempty"`
	Error             *mcpserver.ToolError     `json:"error,omitempty"`
	Terminate         bool                     `json:"terminate,omitempty"`
	ElapsedMS         float64                  `json:"elapsed_ms"`
}

type toolsCancel struct {
	V        int    `json:"v"`
	Type     string `json:"type"`
	TargetID string `json:"target_id"`
	Reason   string `json:"reason,omitempty"`
}

type toolsChanged struct {
	V      int    `json:"v"`
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

type protocolError struct {
	V         int            `json:"v"`
	Type      string         `json:"type"`
	ID        string         `json:"id,omitempty"`
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable *bool          `json:"retryable,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// PointerFile is the JSON discovery file written when a socket path must be shortened to fit sun_path.
type PointerFile struct {
	V       int    `json:"v"`
	Name    string `json:"name"`
	Socket  string `json:"socket"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

func isValidHarness(h string) bool {
	switch h {
	case "pi", "claude-code", "cursor-ide", "cursor-cloud", "cursor-cli", "codex":
		return true
	default:
		return false
	}
}
