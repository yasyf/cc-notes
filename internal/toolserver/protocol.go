package toolserver

import (
	"encoding/json"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/yasyf/cc-notes/internal/mcpserver"
)

const (
	ProtocolVersion           = 1
	DefaultMaxFrameBytes      = 32 << 20
	DefaultControlFrameBytes  = 64 << 10
	DefaultProgressFrameBytes = 1 << 20
	DefaultTimeoutMS          = 120_000
	MaxSunPathBytes           = 103
)

type envelope struct {
	V    *int   `json:"v"`
	Type string `json:"type"`
	ID   string `json:"id"`
}

type HelloClient struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Harness   string `json:"harness,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	PID       int    `json:"pid"`
}

type HelloRequest struct {
	V            int         `json:"v"`
	Type         string      `json:"type"`
	ID           string      `json:"id"`
	MinV         int         `json:"min_v"`
	MaxV         int         `json:"max_v"`
	Client       HelloClient `json:"client"`
	Capabilities []string    `json:"capabilities,omitempty"`
}

type HelloServer struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	PID          int    `json:"pid"`
	Role         string `json:"role"`
	Instructions string `json:"instructions,omitempty"`
}

type HelloLimits struct {
	MaxFrameBytes    int `json:"max_frame_bytes,omitempty"`
	DefaultTimeoutMS int `json:"default_timeout_ms,omitempty"`
}

type HelloOK struct {
	V            int          `json:"v"`
	Type         string       `json:"type"`
	ID           string       `json:"id"`
	SelectedV    int          `json:"selected_v"`
	Server       HelloServer  `json:"server"`
	Capabilities []string     `json:"capabilities,omitempty"`
	Limits       *HelloLimits `json:"limits,omitempty"`
}

type HealthPing struct {
	V    int    `json:"v"`
	Type string `json:"type"`
	ID   string `json:"id"`
}

type HealthOK struct {
	V        int    `json:"v"`
	Type     string `json:"type"`
	ID       string `json:"id"`
	OK       bool   `json:"ok"`
	PID      int    `json:"pid"`
	UptimeMS int64  `json:"uptime_ms"`
}

type ToolsListRequest struct {
	V         int    `json:"v"`
	Type      string `json:"type"`
	ID        string `json:"id"`
	CWD       string `json:"cwd,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

type ToolNamespace struct {
	Name         string   `json:"name"`
	Aliases      []string `json:"aliases,omitempty"`
	Description  string   `json:"description,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
}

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

type ToolsListOK struct {
	V         int              `json:"v"`
	Type      string           `json:"type"`
	ID        string           `json:"id"`
	Namespace ToolNamespace    `json:"namespace"`
	Tools     []ToolDescriptor `json:"tools"`
}

type ToolCallContext struct {
	Harness        string            `json:"harness"`
	SessionID      string            `json:"session_id"`
	CWD            string            `json:"cwd"`
	ToolCallID     string            `json:"tool_call_id,omitempty"`
	ClientPID      int               `json:"client_pid,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	DeadlineUnixMS int64             `json:"deadline_unix_ms,omitempty"`
	StreamProgress *bool             `json:"stream_progress,omitempty"`
}

type ToolsCallRequest struct {
	V         int             `json:"v"`
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Context   ToolCallContext `json:"context"`
}

type ToolsProgress struct {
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

type ToolsResult struct {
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

type ToolsCancel struct {
	V        int    `json:"v"`
	Type     string `json:"type"`
	TargetID string `json:"target_id"`
	Reason   string `json:"reason,omitempty"`
}

type ToolsChanged struct {
	V      int    `json:"v"`
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

type ProtocolError struct {
	V         int            `json:"v"`
	Type      string         `json:"type"`
	ID        string         `json:"id,omitempty"`
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable *bool          `json:"retryable,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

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
