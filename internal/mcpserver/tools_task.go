package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type taskAddArgs struct {
	localityArgs
	Title                string   `json:"title" jsonschema:"short handle for the task"`
	Body                 string   `json:"body,omitempty" jsonschema:"task body (markdown; echoed as 'description' in the task DTO)"`
	Type                 string   `json:"type,omitempty" jsonschema:"task type: task|bug|epic|question (default task)"`
	Priority             *int     `json:"priority,omitempty" jsonschema:"priority 0-3, 0 most urgent (default 2)"`
	Labels               []string `json:"labels,omitempty" jsonschema:"labels"`
	Criteria             []string `json:"criteria,omitempty" jsonschema:"acceptance criterion text"`
	NoValidationCriteria bool     `json:"no_validation_criteria,omitempty" jsonschema:"create with no acceptance criteria (the default when criteria is empty)"`
	Parent               string   `json:"parent,omitempty" jsonschema:"parent task id prefix"`
	Sprint               string   `json:"sprint,omitempty" jsonschema:"sprint id prefix"`
	Project              string   `json:"project,omitempty" jsonschema:"project id prefix"`
	Plan                 string   `json:"plan,omitempty" jsonschema:"plan id prefix this task executes"`
	BlockedBy            []string `json:"blocked_by,omitempty" jsonschema:"blocker task id prefixes (resolved globally)"`
	Branch               string   `json:"branch,omitempty" jsonschema:"task branch (default: current branch)"`
	Backlog              bool     `json:"backlog,omitempty" jsonschema:"create on the shared backlog (no branch)"`
	anchorSetBranchlessArgs
}

func registerTask(ts *toolset, b *bridge) {
	addTool(ts, &mcp.Tool{Name: "task_add", Description: "Create a task (durable, cross-agent). Acceptance criteria are optional; a task given none is created without any and the ack carries criteria_omitted. The ack is a summary; show reads the body and criteria back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in taskAddArgs) (*mcp.CallToolResult, any, error) {
			flags, err := freeTextFlag([]string{"--json"}, "--body", in.Body)
			if err != nil {
				return nil, nil, err
			}
			flags = optStr(flags, "--type", in.Type)
			flags = optInt(flags, "--priority", in.Priority)
			flags = optRepeated(flags, "--label", in.Labels)
			flags = optRepeated(flags, "--criterion", in.Criteria)
			flags = optBool(flags, "--no-validation-criteria", in.NoValidationCriteria)
			flags = optStr(flags, "--parent", in.Parent)
			flags = optStr(flags, "--sprint", in.Sprint)
			flags = optStr(flags, "--project", in.Project)
			flags = optStr(flags, "--plan", in.Plan)
			flags = optRepeated(flags, "--blocked-by", in.BlockedBy)
			flags = optStr(flags, "--branch", in.Branch)
			flags = optBool(flags, "--backlog", in.Backlog)
			flags = anchorSetBranchlessFlags(flags, in.anchorSetBranchlessArgs)
			flags = localityFlags(flags, in.localityArgs)
			return b.run(ctx, argvFor([]string{"task", "add"}, flags, in.Title)...)
		})
}
