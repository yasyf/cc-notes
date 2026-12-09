package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yasyf/cc-notes/internal/fold"
	"github.com/yasyf/cc-notes/internal/render"
	"github.com/yasyf/cc-notes/model"
)

// renderNoteShow renders the lean show view: the fixed-order header block,
// then the body separated by a blank line. The header carries the verify
// metadata, the supersede edges in both directions, the computed drift
// verdict, and one attachment line per attachment (with a missing-locally
// marker when the content has not been synced). The deleted header appears
// only on a tombstoned note.
func renderNoteShow(n model.Note, drift string, supersedes []model.EntityID, atts []attachmentDTO) string {
	var b strings.Builder
	header(&b, "id", string(n.ID))
	header(&b, "title", n.Title)
	header(&b, "tags", csvOrDash(n.Tags))
	header(&b, "commits", csvOrDash(render.AnchorValues(n.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(n.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(n.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(n.Anchors, model.AnchorBranch)))
	header(&b, "author", string(n.Author))
	header(&b, "created", render.RFC3339(n.CreatedAt))
	header(&b, "updated", render.RFC3339(n.UpdatedAt))
	header(&b, "verified_at", orDash(render.OptTimeString(n.VerifiedAt)))
	header(&b, "verified_by", orDash(string(n.VerifiedBy)))
	header(&b, "superseded_by", csvOrDash(shortIDs(n.SupersededBy)))
	header(&b, "supersedes", csvOrDash(shortIDs(supersedes)))
	header(&b, "drift", orDash(drift))
	if n.StaleAt != 0 {
		header(&b, "stale_at", orDash(render.OptTimeString(n.StaleAt)))
		header(&b, "stale_by", string(n.StaleBy))
		header(&b, "stale_reason", n.StaleReason)
	}
	attachmentHeaders(&b, atts)
	if n.Deleted {
		header(&b, "deleted", "true")
	}
	if n.Body != "" {
		b.WriteByte('\n')
		b.WriteString(n.Body)
		b.WriteByte('\n')
	}
	return b.String()
}

func renderAnswerShow(a model.Answer, drift string, supersedes []model.EntityID, atts []attachmentDTO) string {
	var b strings.Builder
	header(&b, "id", string(a.ID))
	header(&b, "title", a.Title)
	header(&b, "tags", csvOrDash(a.Tags))
	header(&b, "commits", csvOrDash(render.AnchorValues(a.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(a.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(a.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(a.Anchors, model.AnchorBranch)))
	header(&b, "author", string(a.Author))
	header(&b, "created", render.RFC3339(a.CreatedAt))
	header(&b, "updated", render.RFC3339(a.UpdatedAt))
	header(&b, "verified_at", orDash(render.OptTimeString(a.VerifiedAt)))
	header(&b, "verified_by", orDash(string(a.VerifiedBy)))
	header(&b, "superseded_by", csvOrDash(shortIDs(a.SupersededBy)))
	header(&b, "supersedes", csvOrDash(shortIDs(supersedes)))
	header(&b, "drift", orDash(drift))
	if a.StaleAt != 0 {
		header(&b, "stale_at", orDash(render.OptTimeString(a.StaleAt)))
		header(&b, "stale_by", string(a.StaleBy))
		header(&b, "stale_reason", a.StaleReason)
	}
	attachmentHeaders(&b, atts)
	if a.Deleted {
		header(&b, "deleted", "true")
	}
	if a.Body != "" {
		b.WriteByte('\n')
		b.WriteString(a.Body)
		b.WriteByte('\n')
	}
	return b.String()
}

// attachmentHeaders writes one attachment header line per attachment:
// "<name> (<size> bytes, oid <oid7>)", with a missing-locally marker when the
// content is not in the local LFS store yet; a read downloads it.
func attachmentHeaders(b *strings.Builder, atts []attachmentDTO) {
	for _, a := range atts {
		header(b, "attachment", attachmentDisplay(a))
	}
}

func attachmentDisplay(a attachmentDTO) string {
	if !a.Present {
		return fmt.Sprintf("%s (%d bytes, oid %s, missing locally — a read downloads it)", a.Name, a.Size, a.OID[:7])
	}
	return fmt.Sprintf("%s (%d bytes, oid %s)", a.Name, a.Size, a.OID[:7])
}

// renderDocShow renders the lean show view of a doc: the fixed-order header
// block, with the free-text When trigger on a "when" line right after the
// title, then the body separated by a blank line. The header carries the
// verify metadata, the supersede edges in both directions, the computed
// drift verdict, and one attachment line per attachment. The deleted header
// appears only on a tombstoned doc.
func renderDocShow(d model.Doc, drift string, supersedes []model.EntityID, atts []attachmentDTO) string {
	var b strings.Builder
	header(&b, "id", string(d.ID))
	header(&b, "title", d.Title)
	header(&b, "when", orDash(d.When))
	header(&b, "tags", csvOrDash(d.Tags))
	header(&b, "commits", csvOrDash(render.AnchorValues(d.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(d.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(d.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(d.Anchors, model.AnchorBranch)))
	header(&b, "author", string(d.Author))
	header(&b, "created", render.RFC3339(d.CreatedAt))
	header(&b, "updated", render.RFC3339(d.UpdatedAt))
	header(&b, "verified_at", orDash(render.OptTimeString(d.VerifiedAt)))
	header(&b, "verified_by", orDash(string(d.VerifiedBy)))
	header(&b, "superseded_by", csvOrDash(shortIDs(d.SupersededBy)))
	header(&b, "supersedes", csvOrDash(shortIDs(supersedes)))
	header(&b, "drift", orDash(drift))
	if d.StaleAt != 0 {
		header(&b, "stale_at", orDash(render.OptTimeString(d.StaleAt)))
		header(&b, "stale_by", string(d.StaleBy))
		header(&b, "stale_reason", d.StaleReason)
	}
	attachmentHeaders(&b, atts)
	if d.Deleted {
		header(&b, "deleted", "true")
	}
	if d.Body != "" {
		b.WriteByte('\n')
		b.WriteString(d.Body)
		b.WriteByte('\n')
	}
	return b.String()
}

// renderLogShow renders the lean show view of a log: the fixed-order header
// block — dropping all verify/stale/supersede/drift, which a log never carries
// — with one attachment line per attachment, then each entry as a
// "-- <author> <RFC3339>" block (prefixed "<model> — " when the entry carries a
// model identity), the same block style task comments render in. The deleted
// header appears only on a tombstoned log.
func renderLogShow(l model.Log, atts []attachmentDTO) string {
	var b strings.Builder
	header(&b, "id", string(l.ID))
	header(&b, "title", l.Title)
	header(&b, "tags", csvOrDash(l.Tags))
	header(&b, "commits", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorBranch)))
	header(&b, "author", string(l.Author))
	header(&b, "created", render.RFC3339(l.CreatedAt))
	header(&b, "updated", render.RFC3339(l.UpdatedAt))
	attachmentHeaders(&b, atts)
	if l.Deleted {
		header(&b, "deleted", "true")
	}
	renderLogEntries(&b, l.Entries)
	return b.String()
}

func renderLogEntries(b *strings.Builder, entries []model.LogEntry) {
	for _, e := range entries {
		renderLogEntry(b, e)
	}
}

func renderLogEntry(b *strings.Builder, e model.LogEntry) {
	if e.Model != "" {
		fmt.Fprintf(b, "\n-- %s — %s %s\n%s\n", e.Model, e.Author, render.RFC3339(e.TS), e.Text)
	} else {
		fmt.Fprintf(b, "\n-- %s %s\n%s\n", e.Author, render.RFC3339(e.TS), e.Text)
	}
}

type investigationTimelineEvent struct {
	entry       model.LogEntry
	attachments []string
}

// investigationTimeline replays the ref's commits into ordered timeline events.
// Each AddAttachment contributes the name its own commit recorded — never a name
// resolved through the entity's final attachment map, which a later same-name
// replace would rewrite. Current size/oid details live only in the entity header.
func investigationTimeline(steps []fold.Step) []investigationTimelineEvent {
	var events []investigationTimelineEvent
	for i, step := range steps {
		entry := -1
		var unattached []string
		previousStatus := model.InvestigationOpen
		if i > 0 {
			previousStatus = steps[i-1].Snapshot.(model.Investigation).Status
		}
		for _, op := range step.Commit.Pack.Ops {
			switch o := op.(type) {
			case model.AppendEntry:
				events = append(events, investigationTimelineEvent{entry: model.LogEntry{
					Author: step.Commit.Author,
					TS:     step.Commit.AuthorTime,
					Text:   o.Text,
					Model:  o.Model,
				}})
				entry = len(events) - 1
			case model.AddAttachment:
				if entry >= 0 {
					events[entry].attachments = append(events[entry].attachments, o.Name)
				} else {
					unattached = append(unattached, o.Name)
				}
			case model.SetFindingStatus:
				text := fmt.Sprintf("finding %s → %s: %s", render.ShortWireID(o.ID), o.Status, o.Note)
				events = append(events, investigationTimelineEvent{entry: model.LogEntry{
					Author: step.Commit.Author,
					TS:     step.Commit.AuthorTime,
					Text:   text,
				}})
			case model.SetInvestigationStatus:
				events = append(events, investigationTimelineEvent{entry: model.LogEntry{
					Author: step.Commit.Author,
					TS:     step.Commit.AuthorTime,
					Text:   fmt.Sprintf("status: %s → %s", previousStatus, o.Status),
				}})
				previousStatus = o.Status
			}
		}
		if len(unattached) > 0 {
			events = append(events, investigationTimelineEvent{
				entry:       model.LogEntry{Author: step.Commit.Author, TS: step.Commit.AuthorTime, Text: "attachments"},
				attachments: unattached,
			})
		}
	}
	return events
}

func investigationResolution(inv model.Investigation, steps []fold.Step) string {
	if inv.Body != "" {
		return inv.Body
	}
	found := false
	resolution := ""
	for _, step := range steps {
		entry := ""
		for _, op := range step.Commit.Pack.Ops {
			switch o := op.(type) {
			case model.AppendEntry:
				entry = o.Text
			case model.SetInvestigationStatus:
				switch o.Status {
				case model.InvestigationConfirmed, model.InvestigationExonerated, model.InvestigationAbandoned:
					found = true
					resolution = entry
				}
			}
		}
	}
	if found {
		return resolution
	}
	if inv.ClosedAt != 0 && len(inv.Entries) > 0 {
		return inv.Entries[len(inv.Entries)-1].Text
	}
	return ""
}

// renderInvestigationShow renders the fixed investigation header, immutable
// premise, findings, chronological timeline, and verdict blocks.
func renderInvestigationShow(inv model.Investigation, atts []attachmentDTO, steps []fold.Step) string {
	var b strings.Builder
	resolution := investigationResolution(inv, steps)
	header(&b, "id", string(inv.ID))
	header(&b, "status", string(inv.Status))
	header(&b, "title", inv.Title)
	header(&b, "labels", csvOrDash(inv.Tags))
	header(&b, "commits", csvOrDash(render.AnchorValues(inv.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(inv.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(inv.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(inv.Anchors, model.AnchorBranch)))
	header(&b, "fix_commits", csvOrDash(shortSHAs(inv.FixCommits)))
	header(&b, "follow_ups", csvOrDash(shortIDs(inv.FollowUps)))
	header(&b, "author", string(inv.Author))
	header(&b, "created", render.RFC3339(inv.CreatedAt))
	header(&b, "updated", render.RFC3339(inv.UpdatedAt))
	header(&b, "closed", orDash(render.OptTimeString(inv.ClosedAt)))
	header(&b, "closed_by", orDash(string(inv.ClosedBy)))
	if inv.ClosedAt != 0 {
		header(&b, "resolution", orDash(sanitizeDisplay(resolution, false)))
	}
	attachmentHeaders(&b, atts)
	if inv.Deleted {
		header(&b, "deleted", "true")
	}

	b.WriteString("\npremise:\n")
	b.WriteString(inv.Premise)
	b.WriteByte('\n')
	b.WriteString("\nfindings:\n")
	for _, finding := range inv.Findings {
		fmt.Fprintf(&b, "  %s %s %s\n", render.ShortWireID(finding.ID), finding.Status, sanitizeDisplay(finding.Text, false))
		if finding.Note != "" {
			fmt.Fprintf(&b, "     why: %s\n", sanitizeDisplay(finding.Note, false))
		}
	}
	b.WriteString("\ntimeline:\n")
	for _, event := range investigationTimeline(steps) {
		renderLogEntry(&b, event.entry)
		for _, name := range event.attachments {
			fmt.Fprintf(&b, "  attachment: %s\n", name)
		}
	}
	b.WriteString("\nroot cause:\n")
	b.WriteString(orDash(inv.RootCause))
	b.WriteByte('\n')
	b.WriteString("\nresolution:\n")
	b.WriteString(orDash(resolution))
	b.WriteByte('\n')
	return b.String()
}

// renderTaskShow renders the lean show view: the fixed-order header block
// (entity references as short ids), the description separated by a blank
// line, then each comment as a "-- <author> <RFC3339>" block. Anchors carry an
// anchor_ prefix here alone, because a task already spends the bare commits and
// branch names on its linked-commit set and its branch attribute.
func renderTaskShow(t model.Task, blocks []model.EntityID) string {
	var b strings.Builder
	header(&b, "id", string(t.ID))
	header(&b, "branch", string(t.Branch))
	header(&b, "title", t.Title)
	header(&b, "type", string(t.Type))
	header(&b, "status", string(t.Status))
	header(&b, "priority", fmt.Sprintf("P%d", t.Priority))
	header(&b, "assignee", orDash(string(t.Assignee)))
	header(&b, "labels", csvOrDash(t.Labels))
	header(&b, "blocked_by", csvOrDash(shortIDs(t.BlockedBy)))
	header(&b, "blocks", csvOrDash(shortIDs(blocks)))
	header(&b, "parent", orDash(shortID(t.Parent)))
	header(&b, "created", render.RFC3339(t.CreatedAt))
	header(&b, "updated", render.RFC3339(t.UpdatedAt))
	header(&b, "started", orDash(render.OptTimeString(t.StartedAt)))
	header(&b, "closed", orDash(render.OptTimeString(t.ClosedAt)))
	header(&b, "commits", csvOrDash(shortSHAs(t.Commits)))
	header(&b, "anchor_commits", csvOrDash(render.AnchorValues(t.Anchors, model.AnchorCommit)))
	header(&b, "anchor_paths", csvOrDash(render.AnchorValues(t.Anchors, model.AnchorPath)))
	header(&b, "anchor_dirs", csvOrDash(render.AnchorValues(t.Anchors, model.AnchorDir)))
	header(&b, "anchor_branches", csvOrDash(render.AnchorValues(t.Anchors, model.AnchorBranch)))
	if t.Description != "" {
		b.WriteByte('\n')
		b.WriteString(t.Description)
		b.WriteByte('\n')
	}
	for _, c := range t.Comments {
		fmt.Fprintf(&b, "\n-- %s %s\n%s\n", c.Author, render.RFC3339(c.TS), c.Body)
	}
	return b.String()
}

// renderSprintShow renders the lean show view of a sprint: the fixed-order
// header block (project as a short id), the description separated by a blank
// line, each comment as a "-- <author> <RFC3339>" block, then a tasks header
// listing the short ids of the sprint's tasks.
func renderSprintShow(s model.Sprint, tasks []model.EntityID) string {
	var b strings.Builder
	header(&b, "id", string(s.ID))
	header(&b, "project", orDash(shortID(s.Project)))
	header(&b, "title", s.Title)
	header(&b, "status", string(s.Status))
	header(&b, "start_date", orDash(render.OptTimeString(s.StartDate)))
	header(&b, "end_date", orDash(render.OptTimeString(s.EndDate)))
	header(&b, "labels", csvOrDash(s.Labels))
	header(&b, "created", render.RFC3339(s.CreatedAt))
	header(&b, "updated", render.RFC3339(s.UpdatedAt))
	header(&b, "started", orDash(render.OptTimeString(s.StartedAt)))
	header(&b, "closed", orDash(render.OptTimeString(s.ClosedAt)))
	header(&b, "commits", csvOrDash(shortSHAs(s.Commits)))
	if s.Description != "" {
		b.WriteByte('\n')
		b.WriteString(s.Description)
		b.WriteByte('\n')
	}
	for _, c := range s.Comments {
		fmt.Fprintf(&b, "\n-- %s %s\n%s\n", c.Author, render.RFC3339(c.TS), c.Body)
	}
	header(&b, "tasks", csvOrDash(shortIDs(tasks)))
	return b.String()
}

// renderProjectShow renders the lean show view of a project: the fixed-order
// header block, the description separated by a blank line, each comment as a
// "-- <author> <RFC3339>" block, then sprints and tasks headers listing the
// short ids of the project's sprints and tasks.
func renderProjectShow(p model.Project, sprints, tasks []model.EntityID) string {
	var b strings.Builder
	header(&b, "id", string(p.ID))
	header(&b, "title", p.Title)
	header(&b, "status", string(p.Status))
	header(&b, "labels", csvOrDash(p.Labels))
	header(&b, "created", render.RFC3339(p.CreatedAt))
	header(&b, "updated", render.RFC3339(p.UpdatedAt))
	header(&b, "closed", orDash(render.OptTimeString(p.ClosedAt)))
	header(&b, "commits", csvOrDash(shortSHAs(p.Commits)))
	if p.Description != "" {
		b.WriteByte('\n')
		b.WriteString(p.Description)
		b.WriteByte('\n')
	}
	for _, c := range p.Comments {
		fmt.Fprintf(&b, "\n-- %s %s\n%s\n", c.Author, render.RFC3339(c.TS), c.Body)
	}
	header(&b, "sprints", csvOrDash(shortIDs(sprints)))
	header(&b, "tasks", csvOrDash(shortIDs(tasks)))
	return b.String()
}

// renderPlanShow renders the lean show view of a plan: the fixed-order header
// block ending in the short ids of the tasks implementing it, the recorded plan
// body separated by a blank line, the outcome block, then each comment as a
// "-- <author> <RFC3339>" block. A plan carries no witness and no verify
// lifecycle, so the header has no verified/stale/drift lines.
func renderPlanShow(p model.Plan, tasks []model.EntityID) string {
	var b strings.Builder
	header(&b, "id", string(p.ID))
	header(&b, "status", string(p.Status))
	header(&b, "title", p.Title)
	header(&b, "labels", csvOrDash(p.Labels))
	header(&b, "commits", csvOrDash(render.AnchorValues(p.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(p.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(p.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(p.Anchors, model.AnchorBranch)))
	header(&b, "superseded_by", csvOrDash(shortIDs(p.SupersededBy)))
	header(&b, "author", string(p.Author))
	header(&b, "created", render.RFC3339(p.CreatedAt))
	header(&b, "updated", render.RFC3339(p.UpdatedAt))
	header(&b, "started", orDash(render.OptTimeString(p.StartedAt)))
	header(&b, "closed", orDash(render.OptTimeString(p.ClosedAt)))
	header(&b, "closed_by", orDash(string(p.ClosedBy)))
	if p.Deleted {
		header(&b, "deleted", "true")
	}
	header(&b, "tasks", csvOrDash(shortIDs(tasks)))
	if p.Body != "" {
		b.WriteByte('\n')
		b.WriteString(p.Body)
		b.WriteByte('\n')
	}
	b.WriteString("\noutcome:\n")
	b.WriteString(orDash(p.Outcome))
	b.WriteByte('\n')
	for _, c := range p.Comments {
		fmt.Fprintf(&b, "\n-- %s %s\n%s\n", c.Author, render.RFC3339(c.TS), c.Body)
	}
	return b.String()
}

// runStepCounts tallies a run's results over the runbook's current steps: the
// number done-or-skipped (progress), the number skipped, and the number
// failed. Results for removed steps are excluded so the tallies never exceed
// the current step count.
func runStepCounts(rb model.Runbook, run model.RunbookRun) (progress, skipped, failed int) {
	byStep := make(map[string]model.RunbookStepResult, len(run.Results))
	for _, r := range run.Results {
		byStep[r.StepID] = r
	}
	for _, st := range rb.Steps {
		switch byStep[st.ID].Status {
		case model.StepDone:
			progress++
		case model.StepSkipped:
			progress++
			skipped++
		case model.StepFailed:
			failed++
		}
	}
	return progress, skipped, failed
}

// renderRunbookShow renders the lean show view of a runbook: the fixed-order
// header block, the description separated by a blank line, the numbered steps
// (each with an indented "$ command" line when set), then the runs newest
// first, capped at five with a "(+N older)" trailer.
func renderRunbookShow(rb model.Runbook) string {
	var b strings.Builder
	header(&b, "id", string(rb.ID))
	header(&b, "title", rb.Title)
	header(&b, "status", string(rb.Status))
	header(&b, "labels", csvOrDash(rb.Labels))
	header(&b, "commits", csvOrDash(render.AnchorValues(rb.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(rb.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(rb.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(rb.Anchors, model.AnchorBranch)))
	header(&b, "created", render.RFC3339(rb.CreatedAt))
	header(&b, "updated", render.RFC3339(rb.UpdatedAt))
	header(&b, "archived", orDash(render.OptTimeString(rb.ArchivedAt)))
	if rb.Description != "" {
		b.WriteByte('\n')
		b.WriteString(rb.Description)
		b.WriteByte('\n')
	}
	for _, c := range rb.Comments {
		fmt.Fprintf(&b, "\n-- %s %s\n%s\n", c.Author, render.RFC3339(c.TS), c.Body)
	}
	b.WriteString("\nsteps:\n")
	for i, st := range rb.Steps {
		fmt.Fprintf(&b, "  %d. [%s] %s\n", i+1, render.ShortWireID(st.ID), st.Text)
		if st.Command != "" {
			fmt.Fprintf(&b, "     $ %s\n", st.Command)
		}
	}
	b.WriteString("\nruns:\n")
	const runCap = 5
	runs := make([]model.RunbookRun, len(rb.Runs))
	for i, r := range rb.Runs {
		runs[len(rb.Runs)-1-i] = r
	}
	older := 0
	if len(runs) > runCap {
		older = len(runs) - runCap
		runs = runs[:runCap]
	}
	for _, r := range runs {
		fmt.Fprintln(&b, runbookRunSummaryLine(rb, r))
	}
	if older > 0 {
		fmt.Fprintf(&b, "  (+%d older — use run list)\n", older)
	}
	return b.String()
}

// runbookRunSummaryLine renders one run's summary line under the runs header of
// renderRunbookShow.
func runbookRunSummaryLine(rb model.Runbook, run model.RunbookRun) string {
	progress, skipped, failed := runStepCounts(rb, run)
	done := progress - skipped
	finished := "running"
	if run.FinishedAt != 0 {
		finished = render.RFC3339(run.FinishedAt)
	}
	return fmt.Sprintf("-- %s %s by %s %s → %s (%d done, %d skipped, %d failed / %d) task %s",
		render.ShortWireID(run.ID), run.Status, run.Runner, render.RFC3339(run.StartedAt), finished, done, skipped, failed, len(rb.Steps), orDash(shortID(run.Task)))
}

// renderRunShow renders one run: the fixed-order run header, then one line per
// current step in runbook order carrying the step's status ("pending" when no
// result) and, indented, the recorded note when set.
func renderRunShow(rb model.Runbook, run model.RunbookRun) string {
	var b strings.Builder
	header(&b, "run", run.ID)
	header(&b, "runbook", string(rb.ID))
	header(&b, "status", string(run.Status))
	header(&b, "runner", string(run.Runner))
	header(&b, "started", render.RFC3339(run.StartedAt))
	header(&b, "finished", orDash(render.OptTimeString(run.FinishedAt)))
	header(&b, "task", orDash(shortID(run.Task)))
	byStep := make(map[string]model.RunbookStepResult, len(run.Results))
	for _, r := range run.Results {
		byStep[r.StepID] = r
	}
	b.WriteString("\nsteps:\n")
	for _, st := range rb.Steps {
		status, note := runbookStepPending, ""
		if res, ok := byStep[st.ID]; ok {
			status = string(res.Status)
			note = res.Note
		}
		fmt.Fprintf(&b, "  %s %s %s\n", render.ShortWireID(st.ID), status, st.Text)
		if note != "" {
			fmt.Fprintf(&b, "     note: %s\n", note)
		}
	}
	return b.String()
}

func header(b *strings.Builder, key, value string) {
	b.WriteString(key)
	b.WriteString(": ")
	b.WriteString(value)
	b.WriteByte('\n')
}

func dateUTC(ts int64) string { return time.Unix(ts, 0).UTC().Format("2006-01-02") }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func csvOrDash(items []string) string {
	if len(items) == 0 {
		return "-"
	}
	return strings.Join(items, ",")
}

func shortID(id model.EntityID) string {
	if id == "" {
		return ""
	}
	return id.Short()
}

func shortIDs(ids []model.EntityID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.Short()
	}
	return out
}

func shortSHAs(shas []model.SHA) []string {
	out := make([]string, len(shas))
	for i, s := range shas {
		out[i] = string(s)[:7]
	}
	return out
}

// renderLedgerShow renders the lean show view of a ledger: the fixed-order
// header block, the description separated by a blank line, then the rows as a
// column-aligned table under the effective column order.
func renderLedgerShow(l model.Ledger) string {
	var b strings.Builder
	header(&b, "id", string(l.ID))
	header(&b, "title", l.Title)
	header(&b, "status", string(l.Status))
	header(&b, "rows", strconv.Itoa(len(l.Rows)))
	header(&b, "labels", csvOrDash(l.Labels))
	header(&b, "commits", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorCommit)))
	header(&b, "paths", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorPath)))
	header(&b, "dirs", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorDir)))
	header(&b, "branches", csvOrDash(render.AnchorValues(l.Anchors, model.AnchorBranch)))
	header(&b, "created", render.RFC3339(l.CreatedAt))
	header(&b, "updated", render.RFC3339(l.UpdatedAt))
	header(&b, "archived", orDash(render.OptTimeString(l.ArchivedAt)))
	if l.Description != "" {
		b.WriteByte('\n')
		b.WriteString(l.Description)
		b.WriteByte('\n')
	}
	for _, c := range l.Comments {
		fmt.Fprintf(&b, "\n-- %s %s\n%s\n", c.Author, render.RFC3339(c.TS), c.Body)
	}
	b.WriteString("\nrows:\n")
	b.WriteString(ledgerTable(l))
	return b.String()
}

// ledgerTable renders a ledger's rows as space-padded columns under a key
// header, each column as wide as its widest cell.
func ledgerTable(l model.Ledger) string {
	columns := model.LedgerColumns(l)
	grid := make([][]string, 0, 1+len(l.Rows))
	grid = append(grid, append([]string{"key"}, columns...))
	for _, row := range l.Rows {
		cells := make([]string, 0, 1+len(columns))
		cells = append(cells, row.Key)
		for _, c := range columns {
			cells = append(cells, orDash(row.Fields[c]))
		}
		grid = append(grid, cells)
	}
	widths := make([]int, len(grid[0]))
	for _, cells := range grid {
		for i, cell := range cells {
			widths[i] = max(widths[i], len([]rune(cell)))
		}
	}
	var b strings.Builder
	for _, cells := range grid {
		b.WriteString("  ")
		for i, cell := range cells {
			if i == len(cells)-1 {
				b.WriteString(cell)
				break
			}
			fmt.Fprintf(&b, "%-*s  ", widths[i], cell)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
