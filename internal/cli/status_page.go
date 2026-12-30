package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/render"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

const statusPageRowCap = 25

type uiPage struct {
	Title  string    `json:"title"`
	Glance uiGlance  `json:"glance"`
	Blocks []uiBlock `json:"blocks"`
}

type uiGlance struct {
	Tone   string `json:"tone"`
	Status string `json:"status"`
	Next   string `json:"next"`
}

type uiBlock struct {
	Kind    string   `json:"kind"`
	Title   string   `json:"title,omitempty"`
	Group   string   `json:"group,omitempty"`
	Tab     string   `json:"tab,omitempty"`
	Text    string   `json:"text,omitempty"`
	Tone    string   `json:"tone,omitempty"`
	State   string   `json:"state,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Rows    [][]any  `json:"rows,omitempty"`
}

type uiCell struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
}

func writeStatusPage(cmd *cobra.Command, pagePath, commonDir string, report notes.StatusReport, tasksOnly bool) error {
	page := buildStatusPage(report, tasksOnly)
	data, err := json.MarshalIndent(page, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if pagePath == "-" {
		_, err = cmd.OutOrStdout().Write(data)
		return err
	}
	if err := os.WriteFile(pagePath, data, 0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (%s)\npublish: cc-present show %s --session %s\n",
		pagePath, page.Glance.Status, pagePath, pageSessionName(commonDir, pagePath))
	return err
}

func buildStatusPage(report notes.StatusReport, tasksOnly bool) uiPage {
	var ready, blocked []model.Task
	for _, bt := range report.Backlog {
		if bt.Task.Status == model.StatusInProgress {
			continue
		}
		if bt.Ready {
			ready = append(ready, bt.Task)
		} else {
			blocked = append(blocked, bt.Task)
		}
	}
	inProgTotal, staleTasks, staleRuns := 0, 0, 0
	for _, grp := range report.InProgress {
		inProgTotal += len(grp.Tasks)
		for _, st := range grp.Tasks {
			if st.Stale {
				staleTasks++
			}
		}
	}
	for _, r := range report.Runs {
		if r.Stale {
			staleRuns++
		}
	}
	needsReview := report.Notes.NeedsReview + report.Docs.NeedsReview + report.Answers.NeedsReview

	parts := []string{fmt.Sprintf("%d in progress", inProgTotal), fmt.Sprintf("%d ready", len(ready)), fmt.Sprintf("%d blocked", len(blocked))}
	if staleTasks > 0 {
		parts = append(parts, fmt.Sprintf("%d stale", staleTasks))
	}
	if !tasksOnly && len(report.Runs) > 0 {
		parts = append(parts, fmt.Sprintf("%d runs", len(report.Runs)))
	}
	if !tasksOnly && needsReview > 0 {
		parts = append(parts, fmt.Sprintf("%d need review", needsReview))
	}

	tone := "good"
	switch {
	case staleTasks > 0 || report.SkippedOps > 0 || (!tasksOnly && (staleRuns > 0 || needsReview > 0 || report.Investigations.OpenFindings > 0)):
		tone = "warn"
	case inProgTotal > 0 || len(ready) > 0 || len(blocked) > 0 || len(report.YourBranch) > 0 || (!tasksOnly && len(report.Runs) > 0):
		tone = "info"
	}

	next := statusPageNext(report, ready, inProgTotal, staleTasks, len(blocked), needsReview, tasksOnly)
	var blocks []uiBlock
	if report.SkippedOps > 0 {
		blocks = append(blocks, uiBlock{Kind: "callout", Tone: "warn", Text: fmt.Sprintf("Skipped %d op(s) this cc-notes cannot fold; %s", report.SkippedOps, UpgradeRemedy)})
	}
	if inProgTotal > 0 {
		rows := make([][]any, 0, min(inProgTotal, statusPageRowCap))
		for _, grp := range report.InProgress {
			for _, st := range grp.Tasks {
				if len(rows) == statusPageRowCap {
					break
				}
				rows = append(rows, []any{st.Task.Title, pageLeaseCell(st.Stale), pageActorName(grp.Assignee), st.Task.ID.Short(), fmt.Sprintf("P%d", st.Task.Priority)})
			}
		}
		blocks = append(blocks, pageTable(fmt.Sprintf("In progress (%d)", inProgTotal), inProgTotal, []string{"Title", "Lease", "Assignee", "ID", "Priority"}, rows, false))
	}
	if len(report.YourBranch) > 0 {
		title := fmt.Sprintf("Your branch (%d)", len(report.YourBranch))
		if report.Branch != "" {
			title = fmt.Sprintf("Your branch: %s (%d)", report.Branch, len(report.YourBranch))
		}
		rows := make([][]any, 0, min(len(report.YourBranch), statusPageRowCap))
		for _, t := range report.YourBranch[:min(len(report.YourBranch), statusPageRowCap)] {
			rows = append(rows, []any{t.ID.Short(), string(t.Status), fmt.Sprintf("P%d", t.Priority), orDash(string(t.Assignee)), t.Title})
		}
		blocks = append(blocks, pageTable(title, len(report.YourBranch), []string{"ID", "Status", "Priority", "Assignee", "Title"}, rows, false))
	}
	tabbed := len(ready) > 0 && len(blocked) > 0
	if len(ready) > 0 {
		rows := make([][]any, 0, min(len(ready), statusPageRowCap))
		for _, t := range ready[:min(len(ready), statusPageRowCap)] {
			rows = append(rows, []any{t.ID.Short(), fmt.Sprintf("P%d", t.Priority), t.Title})
		}
		blocks = append(blocks, pageTable(fmt.Sprintf("Ready (%d)", len(ready)), len(ready), []string{"ID", "Priority", "Title"}, rows, tabbed))
	}
	if len(blocked) > 0 {
		rows := make([][]any, 0, min(len(blocked), statusPageRowCap))
		for _, t := range blocked[:min(len(blocked), statusPageRowCap)] {
			rows = append(rows, []any{t.Title, pageBlockerText(t), t.ID.Short(), fmt.Sprintf("P%d", t.Priority)})
		}
		blocks = append(blocks, pageTable(fmt.Sprintf("Blocked (%d)", len(blocked)), len(blocked), []string{"Title", "Blocked by", "ID", "Priority"}, rows, tabbed))
	}
	if !tasksOnly && len(report.Runs) > 0 {
		rows := make([][]any, 0, min(len(report.Runs), statusPageRowCap))
		for _, r := range report.Runs[:min(len(report.Runs), statusPageRowCap)] {
			rows = append(rows, []any{r.Runbook.Short(), render.ShortWireID(r.Run.ID), r.Title, string(r.Run.Runner), pageLeaseCell(r.Stale)})
		}
		blocks = append(blocks, pageTable(fmt.Sprintf("Runs in flight (%d)", len(report.Runs)), len(report.Runs), []string{"Runbook", "Run", "Title", "Runner", "Lease"}, rows, false))
	}
	if !tasksOnly {
		blocks = append(blocks, pageTable("Records", 0, []string{"Kind", "Total", "Attention"}, [][]any{
			{"Notes", strconv.Itoa(report.Notes.Total), pageAttentionCell(report.Notes.NeedsReview, "need review")},
			{"Docs", strconv.Itoa(report.Docs.Total), pageAttentionCell(report.Docs.NeedsReview, "need review")},
			{"Answers", strconv.Itoa(report.Answers.Total), pageAttentionCell(report.Answers.NeedsReview, "need review")},
			{"Logs", strconv.Itoa(report.Logs), "-"},
			{"Papercuts", strconv.Itoa(report.Papercuts), "-"},
			{"Investigations", fmt.Sprintf("%d open, %d awaiting", report.Investigations.Open, report.Investigations.AwaitingConfirm), pageAttentionCell(report.Investigations.OpenFindings, "open findings")},
			{"Plans", fmt.Sprintf("%d in flight", report.Plans), "-"},
		}, false))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, uiBlock{Kind: "status", State: "done", Text: "No open or in-progress tasks."})
	}
	return uiPage{
		Title:  fmt.Sprintf("Task board: %d in progress, %d ready, %d blocked", inProgTotal, len(ready), len(blocked)),
		Glance: uiGlance{Tone: tone, Status: strings.Join(parts, ", "), Next: next},
		Blocks: blocks,
	}
}

func statusPageNext(report notes.StatusReport, ready []model.Task, inProg, staleTasks, blocked, needsReview int, tasksOnly bool) string {
	switch {
	case report.SkippedOps > 0:
		return fmt.Sprintf("Upgrade cc-notes (%d skipped op(s))", report.SkippedOps)
	case staleTasks > 0:
		return fmt.Sprintf("%d stale lease(s) to check or steal", staleTasks)
	case len(ready) > 0:
		return fmt.Sprintf("Next ready: %s (%s)", ready[0].Title, ready[0].ID.Short())
	case inProg > 0:
		return fmt.Sprintf("%d task(s) in progress", inProg)
	case blocked > 0:
		return fmt.Sprintf("Unblock %d waiting task(s)", blocked)
	case !tasksOnly && needsReview > 0:
		return fmt.Sprintf("Review %d drifted record(s)", needsReview)
	default:
		return "No open work"
	}
}

func pageTable(title string, total int, cols []string, rows [][]any, tabbed bool) uiBlock {
	b := uiBlock{Kind: "table", Title: title, Columns: cols, Rows: rows}
	if total > statusPageRowCap {
		b.Text = fmt.Sprintf("Showing %d of %d", statusPageRowCap, total)
	}
	if tabbed {
		b.Group, b.Tab = "backlog", title
	}
	return b
}

func pageLeaseCell(stale bool) uiCell {
	if stale {
		return uiCell{Text: "STALE", Tone: "warn"}
	}
	return uiCell{Text: "fresh", Tone: "good"}
}

func pageAttentionCell(n int, label string) any {
	if n == 0 {
		return "0"
	}
	return uiCell{Text: fmt.Sprintf("%d %s", n, label), Tone: "warn"}
}

func pageBlockerText(t model.Task) string {
	if len(t.BlockedBy) > 0 {
		return strings.Join(shortIDs(t.BlockedBy), ", ")
	}
	if t.Assignee != "" {
		return "held by " + pageActorName(t.Assignee)
	}
	return "-"
}

func pageActorName(a model.Actor) string {
	s := string(a)
	if name, _, ok := strings.Cut(s, "<"); ok && strings.HasSuffix(s, ">") {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return s
}

func pageSessionName(commonDir, path string) string {
	repo := filepath.Base(strings.TrimSuffix(strings.TrimSuffix(commonDir, "/.git"), ".git")) + "-"
	base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".page.json"), ".json")
	s := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, repo+strings.TrimPrefix(base, repo))
	if s = strings.Trim(s, "-_"); s != "" {
		return s
	}
	return "task-board"
}
