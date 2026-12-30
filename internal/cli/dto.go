package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/yasyf/cc-notes/internal/render"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

// runbookStepPending is the display status of a run step with no recorded
// result: pending is absence, not a StepResultStatus value.
const runbookStepPending = "pending"

// anchorDTO is one note anchor with its content witness rendered as the git
// object id at verify time, omitted when the anchor carries no witness.
type anchorDTO struct {
	Kind    string  `json:"kind"`
	Value   string  `json:"value"`
	Witness *string `json:"witness,omitempty"`
}

// attachmentDTO is one attachment reference with its content's local
// presence: false means the bytes are not in this repository's LFS store yet
// and download on the next read.
type attachmentDTO struct {
	Name    string `json:"name"`
	OID     string `json:"oid"`
	Size    int64  `json:"size,omitempty"`
	Present bool   `json:"present"`
}

type noteTailDTO struct {
	Tags           []string        `json:"tags,omitempty"`
	Anchors        []anchorDTO     `json:"anchors,omitempty"`
	Author         string          `json:"author,omitempty"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
	VerifiedAt     *string         `json:"verified_at,omitempty"`
	VerifiedBy     *string         `json:"verified_by,omitempty"`
	VerifiedCommit *string         `json:"verified_commit,omitempty"`
	SupersededBy   []string        `json:"superseded_by,omitempty"`
	Supersedes     []string        `json:"supersedes,omitempty"`
	LiveHead       []string        `json:"live_head,omitempty"`
	Drift          *string         `json:"drift,omitempty"`
	Deleted        bool            `json:"deleted,omitempty"`
	StaleAt        *string         `json:"stale_at,omitempty"`
	StaleBy        *string         `json:"stale_by,omitempty"`
	StaleReason    *string         `json:"stale_reason,omitempty"`
	Attachments    []attachmentDTO `json:"attachments,omitempty"`
}

type noteDTO struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	noteTailDTO
}

type noteSummaryDTO struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Tags           []string `json:"tags,omitempty"`
	Author         string   `json:"author,omitempty"`
	UpdatedAt      string   `json:"updated_at"`
	VerifiedCommit string   `json:"verified_commit,omitempty"`
	Drift          string   `json:"drift,omitempty"`
	StaleReason    string   `json:"stale_reason,omitempty"`
}

type docDTO struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	When  string `json:"when,omitempty"`
	noteTailDTO
}

type docSummaryDTO struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	When           string   `json:"when,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Author         string   `json:"author,omitempty"`
	UpdatedAt      string   `json:"updated_at"`
	VerifiedCommit string   `json:"verified_commit,omitempty"`
	Drift          string   `json:"drift,omitempty"`
	StaleReason    string   `json:"stale_reason,omitempty"`
}

type answerDTO struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Body          string `json:"body,omitempty"`
	RetrievalText string `json:"retrieval_text,omitempty"`
	noteTailDTO
}

// answerSummaryDTO is one answer in a listing or write acknowledgement: the
// noteSummaryDTO shape plus the answer body, the supersede edge, and the expiry
// stamp, because a reader renders the question and its answer together straight
// from a listing and must skip one flagged out-of-date.
type answerSummaryDTO struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Body           string   `json:"body,omitempty"`
	RetrievalText  string   `json:"retrieval_text,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Author         string   `json:"author,omitempty"`
	UpdatedAt      string   `json:"updated_at"`
	VerifiedCommit string   `json:"verified_commit,omitempty"`
	SupersededBy   []string `json:"superseded_by,omitempty"`
	Drift          string   `json:"drift,omitempty"`
	StaleAt        string   `json:"stale_at,omitempty"`
	StaleReason    string   `json:"stale_reason,omitempty"`
}

// logEntryDTO is one append-only log entry with its timestamp rendered RFC3339
// UTC and the optional model identity (omitted when unset).
type logEntryDTO struct {
	Author string  `json:"author,omitempty"`
	TS     string  `json:"ts"`
	Text   string  `json:"text"`
	Model  *string `json:"model,omitempty"`
}

// logDTO fixes the JSON field order and formats for log output: full hex id,
// RFC3339 UTC timestamps, sorted set slices, and the ordered append-only
// entries. A log carries no freshness lifecycle, so there is no
// witness/verify/stale/superseded/drift.
type logDTO struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Entries     []logEntryDTO   `json:"entries,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Anchors     []anchorDTO     `json:"anchors,omitempty"`
	Author      string          `json:"author,omitempty"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
	Deleted     bool            `json:"deleted,omitempty"`
	Attachments []attachmentDTO `json:"attachments,omitempty"`
}

// logSummaryDTO is one log in a listing or write acknowledgement: the identity
// and the entry tally, without the entries themselves.
type logSummaryDTO struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Tags       []string `json:"tags,omitempty"`
	Author     string   `json:"author,omitempty"`
	UpdatedAt  string   `json:"updated_at"`
	EntryCount int      `json:"entry_count,omitempty"`
}

// findingDTO is one investigation finding with its structural disposition and
// the evidence supporting the latest disposition.
type findingDTO struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

// investigationDTO fixes the JSON field order and formats for investigation
// output, including the immutable premise, structural lifecycle, ordered
// findings and timeline entries, verdict fields, and outbound evidence links.
type investigationDTO struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Premise      string          `json:"premise,omitempty"`
	Body         string          `json:"body,omitempty"`
	Status       string          `json:"status"`
	RootCause    string          `json:"root_cause,omitempty"`
	Findings     []findingDTO    `json:"findings,omitempty"`
	Entries      []logEntryDTO   `json:"entries,omitempty"`
	FollowUps    []string        `json:"follow_ups,omitempty"`
	FixCommits   []string        `json:"fix_commits,omitempty"`
	Commits      []string        `json:"commits,omitempty"`
	Labels       []string        `json:"labels,omitempty"`
	Anchors      []anchorDTO     `json:"anchors,omitempty"`
	SupersededBy []string        `json:"superseded_by,omitempty"`
	Author       string          `json:"author,omitempty"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	ClosedAt     *string         `json:"closed_at,omitempty"`
	ClosedBy     *string         `json:"closed_by,omitempty"`
	Deleted      bool            `json:"deleted,omitempty"`
	Attachments  []attachmentDTO `json:"attachments,omitempty"`
}

// investigationSummaryDTO is one investigation in a listing or write
// acknowledgement: the identity, the lifecycle status, and the finding and
// timeline tallies, without the premise, findings, or entries. The finding
// tally splits: finding_count is every finding, open_finding_count only those
// neither confirmed nor cleared — the suspects still live.
type investigationSummaryDTO struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Status           string `json:"status"`
	UpdatedAt        string `json:"updated_at"`
	FindingCount     int    `json:"finding_count,omitempty"`
	OpenFindingCount int    `json:"open_finding_count,omitempty"`
	EntryCount       int    `json:"entry_count,omitempty"`
}

// commentDTO is one task comment with its timestamp rendered RFC3339 UTC.
type commentDTO struct {
	Author string `json:"author,omitempty"`
	TS     string `json:"ts"`
	Body   string `json:"body"`
}

// leaseDTO is the task lease: the current holder (the assignee, omitted when
// unassigned) and the heartbeat timestamp (the AuthorTime of the assignee's
// latest op as RFC3339 UTC, omitted before any claim).
type leaseDTO struct {
	Holder    *string `json:"holder,omitempty"`
	Heartbeat *string `json:"heartbeat,omitempty"`
}

// taskDTO fixes the JSON field order and formats for task output: full hex
// ids, RFC3339 UTC timestamps, sorted set slices, the derived blocks and
// children reverse indexes, the anchors locating the work, the commits that
// implement the task, the runbook runs citing it, and the lease (omitted while
// unheld). A task carries no per-anchor witness, so every anchor omits it.
type taskDTO struct {
	ID           string         `json:"id"`
	Branch       string         `json:"branch,omitempty"`
	Title        string         `json:"title"`
	Description  string         `json:"description,omitempty"`
	Type         string         `json:"type,omitempty"`
	Status       string         `json:"status"`
	Priority     int            `json:"priority"`
	Assignee     *string        `json:"assignee,omitempty"`
	Labels       []string       `json:"labels,omitempty"`
	Anchors      []anchorDTO    `json:"anchors,omitempty"`
	BlockedBy    []string       `json:"blocked_by,omitempty"`
	Blocks       []string       `json:"blocks,omitempty"`
	Parent       *string        `json:"parent,omitempty"`
	Children     []string       `json:"children,omitempty"`
	Comments     []commentDTO   `json:"comments,omitempty"`
	Commits      []string       `json:"commits,omitempty"`
	Runs         []taskRunDTO   `json:"runs,omitempty"`
	Lease        *leaseDTO      `json:"lease,omitempty"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
	StartedAt    *string        `json:"started_at,omitempty"`
	ClosedAt     *string        `json:"closed_at,omitempty"`
	Sprint       *string        `json:"sprint,omitempty"`
	Project      *string        `json:"project,omitempty"`
	Plan         *string        `json:"plan,omitempty"`
	Criteria     []criterionDTO `json:"criteria,omitempty"`
	ClosedForced bool           `json:"closed_forced,omitempty"`
}

type entitySummaryDTO struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at"`
}

type (
	sprintSummaryDTO  = entitySummaryDTO
	projectSummaryDTO = entitySummaryDTO
	planSummaryDTO    = entitySummaryDTO
)

type taskRunDTO struct {
	Runbook    string  `json:"runbook"`
	Run        string  `json:"run"`
	Status     string  `json:"status"`
	StartedAt  string  `json:"started_at"`
	FinishedAt *string `json:"finished_at,omitempty"`
}

type taskSummaryDTO struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Type          string   `json:"type,omitempty"`
	Status        string   `json:"status"`
	Priority      int      `json:"priority,omitempty"`
	Assignee      string   `json:"assignee,omitempty"`
	Branch        string   `json:"branch,omitempty"`
	BlockedBy     []string `json:"blocked_by,omitempty"`
	Blocks        []string `json:"blocks,omitempty"`
	Parent        string   `json:"parent,omitempty"`
	Sprint        string   `json:"sprint,omitempty"`
	Project       string   `json:"project,omitempty"`
	Plan          string   `json:"plan,omitempty"`
	CriteriaMet   int      `json:"criteria_met,omitempty"`
	CriteriaTotal int      `json:"criteria_total,omitempty"`
	UpdatedAt     string   `json:"updated_at"`
}

type criterionDTO struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Script string `json:"script,omitempty"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

type criterionSummaryDTO struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Status    string `json:"status"`
	Note      string `json:"note,omitempty"`
	HasScript bool   `json:"has_script,omitempty"`
}

type sprintDTO struct {
	ID          string       `json:"id"`
	Project     *string      `json:"project,omitempty"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Status      string       `json:"status"`
	StartDate   *string      `json:"start_date,omitempty"`
	EndDate     *string      `json:"end_date,omitempty"`
	Labels      []string     `json:"labels,omitempty"`
	Commits     []string     `json:"commits,omitempty"`
	Comments    []commentDTO `json:"comments,omitempty"`
	Author      string       `json:"author,omitempty"`
	CreatedAt   string       `json:"created_at"`
	UpdatedAt   string       `json:"updated_at"`
	StartedAt   *string      `json:"started_at,omitempty"`
	ClosedAt    *string      `json:"closed_at,omitempty"`
	Tasks       []string     `json:"tasks,omitempty"`
}

type projectDTO struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Status      string       `json:"status"`
	Labels      []string     `json:"labels,omitempty"`
	Commits     []string     `json:"commits,omitempty"`
	Comments    []commentDTO `json:"comments,omitempty"`
	Author      string       `json:"author,omitempty"`
	CreatedAt   string       `json:"created_at"`
	UpdatedAt   string       `json:"updated_at"`
	ClosedAt    *string      `json:"closed_at,omitempty"`
	Sprints     []string     `json:"sprints,omitempty"`
	Tasks       []string     `json:"tasks,omitempty"`
}

type runbookStepDTO struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Command  string `json:"command,omitempty"`
	Position string `json:"position"`
}

type runbookRunStepDTO struct {
	Step    string `json:"step"`
	Command string `json:"command,omitempty"`
	Status  string `json:"status"`
	Note    string `json:"note,omitempty"`
}

type runbookRunDTO struct {
	ID         string              `json:"id"`
	Task       *string             `json:"task,omitempty"`
	Runner     string              `json:"runner,omitempty"`
	Status     string              `json:"status"`
	StartedAt  string              `json:"started_at"`
	FinishedAt *string             `json:"finished_at,omitempty"`
	Steps      []runbookRunStepDTO `json:"steps,omitempty"`
}

type runbookRunSummaryDTO struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Runner     string `json:"runner,omitempty"`
	StartedAt  string `json:"started_at"`
	StepsDone  int    `json:"steps_done,omitempty"`
	StepsTotal int    `json:"steps_total,omitempty"`
}

type runbookDTO struct {
	ID          string           `json:"id"`
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	Status      string           `json:"status"`
	Steps       []runbookStepDTO `json:"steps,omitempty"`
	Runs        []runbookRunDTO  `json:"runs,omitempty"`
	Labels      []string         `json:"labels,omitempty"`
	Anchors     []anchorDTO      `json:"anchors,omitempty"`
	Comments    []commentDTO     `json:"comments,omitempty"`
	Author      string           `json:"author,omitempty"`
	CreatedAt   string           `json:"created_at"`
	UpdatedAt   string           `json:"updated_at"`
	ArchivedAt  *string          `json:"archived_at,omitempty"`
	Deleted     bool             `json:"deleted,omitempty"`
}

type runbookSummaryDTO struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at"`
	StepCount int    `json:"step_count,omitempty"`
	RunCount  int    `json:"run_count,omitempty"`
}

type planDTO struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Body         string       `json:"body,omitempty"`
	Status       string       `json:"status"`
	Outcome      string       `json:"outcome,omitempty"`
	Labels       []string     `json:"labels,omitempty"`
	Anchors      []anchorDTO  `json:"anchors,omitempty"`
	SupersededBy []string     `json:"superseded_by,omitempty"`
	Tasks        []string     `json:"tasks,omitempty"`
	Comments     []commentDTO `json:"comments,omitempty"`
	Author       string       `json:"author,omitempty"`
	CreatedAt    string       `json:"created_at"`
	UpdatedAt    string       `json:"updated_at"`
	StartedAt    *string      `json:"started_at,omitempty"`
	ClosedAt     *string      `json:"closed_at,omitempty"`
	ClosedBy     *string      `json:"closed_by,omitempty"`
	Deleted      bool         `json:"deleted,omitempty"`
}

func noteFromDoc(d model.Doc) model.Note {
	return model.Note{
		ID: d.ID, Title: d.Title, Body: d.Body, Tags: d.Tags, Anchors: d.Anchors,
		Author: d.Author, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, Deleted: d.Deleted,
		VerifiedAt: d.VerifiedAt, VerifiedBy: d.VerifiedBy, VerifiedCommit: d.VerifiedCommit,
		Witness: d.Witness, SupersededBy: d.SupersededBy, StaleAt: d.StaleAt,
		StaleBy: d.StaleBy, StaleReason: d.StaleReason, Head: d.Head, Attachments: d.Attachments,
	}
}

func noteFromAnswer(a model.Answer) model.Note {
	return model.Note{
		ID: a.ID, Title: a.Title, Body: a.Body, Tags: a.Tags, Anchors: a.Anchors,
		Author: a.Author, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Deleted: a.Deleted,
		VerifiedAt: a.VerifiedAt, VerifiedBy: a.VerifiedBy, VerifiedCommit: a.VerifiedCommit,
		Witness: a.Witness, SupersededBy: a.SupersededBy, StaleAt: a.StaleAt,
		StaleBy: a.StaleBy, StaleReason: a.StaleReason, Head: a.Head, Attachments: a.Attachments,
	}
}

func newNoteTailDTO(n model.Note, drift string, supersedes, liveHead []model.EntityID, atts []attachmentDTO) noteTailDTO {
	return noteTailDTO{
		Tags:           n.Tags,
		Anchors:        anchorDTOs(n.Anchors, n.Witness),
		Author:         string(n.Author),
		CreatedAt:      render.RFC3339(n.CreatedAt),
		UpdatedAt:      render.RFC3339(n.UpdatedAt),
		VerifiedAt:     render.OptTime(n.VerifiedAt),
		VerifiedBy:     render.OptString(string(n.VerifiedBy)),
		VerifiedCommit: render.OptString(string(n.VerifiedCommit)),
		SupersededBy:   render.IDStrings(n.SupersededBy),
		Supersedes:     render.IDStrings(supersedes),
		LiveHead:       render.IDStrings(liveHead),
		Drift:          render.OptString(drift),
		Deleted:        n.Deleted,
		StaleAt:        render.OptTime(n.StaleAt),
		StaleBy:        render.OptString(string(n.StaleBy)),
		StaleReason:    render.OptString(n.StaleReason),
		Attachments:    atts,
	}
}

func newNoteDTO(n model.Note, drift string, supersedes, liveHead []model.EntityID, atts []attachmentDTO) noteDTO {
	return noteDTO{ID: string(n.ID), Title: n.Title, Body: n.Body, noteTailDTO: newNoteTailDTO(n, drift, supersedes, liveHead, atts)}
}

func newNoteSummaryDTO(n model.Note, drift string) noteSummaryDTO {
	return noteSummaryDTO{
		ID:             string(n.ID),
		Title:          n.Title,
		Tags:           n.Tags,
		Author:         string(n.Author),
		UpdatedAt:      render.RFC3339(n.UpdatedAt),
		VerifiedCommit: string(n.VerifiedCommit),
		Drift:          drift,
		StaleReason:    n.StaleReason,
	}
}

func newDocDTO(d model.Doc, drift string, supersedes, liveHead []model.EntityID, atts []attachmentDTO) docDTO {
	return docDTO{ID: string(d.ID), Title: d.Title, Body: d.Body, When: d.When, noteTailDTO: newNoteTailDTO(noteFromDoc(d), drift, supersedes, liveHead, atts)}
}

func anchorDTOs(anchors []model.Anchor, witness []model.AnchorWitness) []anchorDTO {
	byAnchor := witnessIndex(witness)
	out := make([]anchorDTO, 0, len(anchors))
	for _, a := range anchors {
		var oid *string
		if w, ok := byAnchor[a]; ok {
			s := string(w.OID)
			oid = &s
		}
		out = append(out, anchorDTO{Kind: string(a.Kind), Value: a.Value, Witness: oid})
	}
	return out
}

func newDocSummaryDTO(d model.Doc, drift string) docSummaryDTO {
	return docSummaryDTO{
		ID:             string(d.ID),
		Title:          d.Title,
		When:           d.When,
		Tags:           d.Tags,
		Author:         string(d.Author),
		UpdatedAt:      render.RFC3339(d.UpdatedAt),
		VerifiedCommit: string(d.VerifiedCommit),
		Drift:          drift,
		StaleReason:    d.StaleReason,
	}
}

func newAnswerDTO(a model.Answer, drift string, supersedes, liveHead []model.EntityID, atts []attachmentDTO) answerDTO {
	return answerDTO{ID: string(a.ID), Title: a.Title, Body: a.Body, RetrievalText: a.RetrievalText, noteTailDTO: newNoteTailDTO(noteFromAnswer(a), drift, supersedes, liveHead, atts)}
}

type answerMatchDTO struct {
	answerSummaryDTO
	Score float64 `json:"score"`
}

// newAnswerSummaryDTO renders an answer snapshot and its drift verdict into the
// listing projection, keeping the body a reader pairs with the question.
func newAnswerSummaryDTO(a model.Answer, drift string) answerSummaryDTO {
	return answerSummaryDTO{
		ID:             string(a.ID),
		Title:          a.Title,
		Body:           a.Body,
		RetrievalText:  a.RetrievalText,
		Tags:           a.Tags,
		Author:         string(a.Author),
		UpdatedAt:      render.RFC3339(a.UpdatedAt),
		VerifiedCommit: string(a.VerifiedCommit),
		SupersededBy:   render.IDStrings(a.SupersededBy),
		Drift:          drift,
		StaleAt:        render.OptTimeString(a.StaleAt),
		StaleReason:    a.StaleReason,
	}
}

func newLogDTO(l model.Log, atts []attachmentDTO) logDTO {
	return logDTO{
		ID:          string(l.ID),
		Title:       l.Title,
		Entries:     logEntryDTOs(l.Entries),
		Tags:        l.Tags,
		Anchors:     anchorDTOs(l.Anchors, nil),
		Author:      string(l.Author),
		CreatedAt:   render.RFC3339(l.CreatedAt),
		UpdatedAt:   render.RFC3339(l.UpdatedAt),
		Deleted:     l.Deleted,
		Attachments: atts,
	}
}

// newLogSummaryDTO renders a log snapshot into the listing projection, trading
// the entries for their count.
func newLogSummaryDTO(l model.Log) logSummaryDTO {
	return logSummaryDTO{
		ID:         string(l.ID),
		Title:      l.Title,
		Tags:       l.Tags,
		Author:     string(l.Author),
		UpdatedAt:  render.RFC3339(l.UpdatedAt),
		EntryCount: len(l.Entries),
	}
}

// logEntryDTOs renders a folded entry slice into its DTO form with RFC3339 UTC
// timestamps, empty when there are no entries.
func logEntryDTOs(entries []model.LogEntry) []logEntryDTO {
	out := make([]logEntryDTO, 0, len(entries))
	for _, e := range entries {
		out = append(out, logEntryDTO{Author: string(e.Author), TS: render.RFC3339(e.TS), Text: e.Text, Model: render.OptString(e.Model)})
	}
	return out
}

// findingDTOs renders findings into their DTO form, empty when there are none.
func findingDTOs(findings []model.Finding) []findingDTO {
	out := make([]findingDTO, 0, len(findings))
	for _, finding := range findings {
		out = append(out, findingDTO{ID: finding.ID, Text: finding.Text, Status: string(finding.Status), Note: finding.Note})
	}
	return out
}

func newInvestigationDTO(inv model.Investigation, atts []attachmentDTO) investigationDTO {
	return investigationDTO{
		ID:           string(inv.ID),
		Title:        inv.Title,
		Premise:      inv.Premise,
		Body:         inv.Body,
		Status:       string(inv.Status),
		RootCause:    inv.RootCause,
		Findings:     findingDTOs(inv.Findings),
		Entries:      logEntryDTOs(inv.Entries),
		FollowUps:    render.IDStrings(inv.FollowUps),
		FixCommits:   render.SHAStrings(inv.FixCommits),
		Commits:      render.SHAStrings(inv.Commits),
		Labels:       inv.Tags,
		Anchors:      anchorDTOs(inv.Anchors, nil),
		SupersededBy: render.IDStrings(inv.SupersededBy),
		Author:       string(inv.Author),
		CreatedAt:    render.RFC3339(inv.CreatedAt),
		UpdatedAt:    render.RFC3339(inv.UpdatedAt),
		ClosedAt:     render.OptTime(inv.ClosedAt),
		ClosedBy:     render.OptString(string(inv.ClosedBy)),
		Deleted:      inv.Deleted,
		Attachments:  atts,
	}
}

// newInvestigationSummaryDTO renders an investigation snapshot into the
// listing projection, trading the findings and entries for their counts.
func newInvestigationSummaryDTO(inv model.Investigation) investigationSummaryDTO {
	return investigationSummaryDTO{
		ID:               string(inv.ID),
		Title:            inv.Title,
		Status:           string(inv.Status),
		UpdatedAt:        render.RFC3339(inv.UpdatedAt),
		FindingCount:     len(inv.Findings),
		OpenFindingCount: openFindings(inv.Findings),
		EntryCount:       len(inv.Entries),
	}
}

// openFindings counts the findings still neither confirmed nor cleared.
func openFindings(findings []model.Finding) int {
	open := 0
	for _, f := range findings {
		if f.Status == model.FindingOpen {
			open++
		}
	}
	return open
}

// newTaskDTO renders a task snapshot into its DTO. blocks, children, and runs
// are the reverse indexes the caller resolved: the tasks this one blocks, the
// subtasks parented to it, and the runbook runs citing it.
func newTaskDTO(t model.Task, blocks, children []model.EntityID, runs []notes.TaskRun) taskDTO {
	return taskDTO{
		ID:           string(t.ID),
		Branch:       string(t.Branch),
		Title:        t.Title,
		Description:  t.Description,
		Type:         string(t.Type),
		Status:       string(t.Status),
		Priority:     int(t.Priority),
		Assignee:     render.OptString(string(t.Assignee)),
		Labels:       t.Labels,
		Anchors:      anchorDTOs(t.Anchors, nil),
		BlockedBy:    render.IDStrings(t.BlockedBy),
		Blocks:       render.IDStrings(blocks),
		Parent:       render.OptString(string(t.Parent)),
		Children:     render.IDStrings(children),
		Comments:     commentDTOs(t.Comments),
		Commits:      render.SHAStrings(t.Commits),
		Runs:         taskRunDTOs(runs),
		Lease:        newLeaseDTO(t),
		CreatedAt:    render.RFC3339(t.CreatedAt),
		UpdatedAt:    render.RFC3339(t.UpdatedAt),
		StartedAt:    render.OptTime(t.StartedAt),
		ClosedAt:     render.OptTime(t.ClosedAt),
		Sprint:       render.OptString(string(t.Sprint)),
		Project:      render.OptString(string(t.Project)),
		Plan:         render.OptString(string(t.Plan)),
		Criteria:     criterionDTOs(t.Criteria),
		ClosedForced: closedForced(t),
	}
}

// taskRunDTOs renders the runbook runs citing a task, empty when there are
// none.
func taskRunDTOs(runs []notes.TaskRun) []taskRunDTO {
	out := make([]taskRunDTO, 0, len(runs))
	for _, r := range runs {
		out = append(out, taskRunDTO{
			Runbook:    string(r.Runbook),
			Run:        r.Run.ID,
			Status:     string(r.Run.Status),
			StartedAt:  render.RFC3339(r.Run.StartedAt),
			FinishedAt: render.OptTime(r.Run.FinishedAt),
		})
	}
	return out
}

// newTaskSummaryDTO renders a task snapshot and the ids of the tasks it blocks
// into the listing projection: the triage, claim, and planning fields plus the
// criteria tally, without the description, comments, or criteria themselves.
func newTaskSummaryDTO(t model.Task, blocks []model.EntityID) taskSummaryDTO {
	met, total := criteriaCounts(t.Criteria)
	return taskSummaryDTO{
		ID:            string(t.ID),
		Title:         t.Title,
		Type:          string(t.Type),
		Status:        string(t.Status),
		Priority:      int(t.Priority),
		Assignee:      string(t.Assignee),
		Branch:        string(t.Branch),
		BlockedBy:     render.IDStrings(t.BlockedBy),
		Blocks:        render.IDStrings(blocks),
		Parent:        string(t.Parent),
		Sprint:        string(t.Sprint),
		Project:       string(t.Project),
		Plan:          string(t.Plan),
		CriteriaMet:   met,
		CriteriaTotal: total,
		UpdatedAt:     render.RFC3339(t.UpdatedAt),
	}
}

// criteriaCounts tallies a task's met criteria against its total.
func criteriaCounts(criteria []model.Criterion) (met, total int) {
	for _, c := range criteria {
		if c.Status == model.CriterionMet {
			met++
		}
	}
	return met, len(criteria)
}

// newLeaseDTO renders a task's lease, nil when the task was never claimed.
func newLeaseDTO(t model.Task) *leaseDTO {
	holder := render.OptString(string(t.Assignee))
	heartbeat := render.OptTime(t.HeartbeatAt)
	if holder == nil && heartbeat == nil {
		return nil
	}
	return &leaseDTO{Holder: holder, Heartbeat: heartbeat}
}

// criterionDTOs renders a task's criteria as DTOs, empty when there are none.
func criterionDTOs(criteria []model.Criterion) []criterionDTO {
	out := make([]criterionDTO, 0, len(criteria))
	for _, c := range criteria {
		out = append(out, criterionDTO{ID: c.ID, Text: c.Text, Script: c.Script, Status: string(c.Status), Note: c.Note})
	}
	return out
}

// criterionSummaryDTOs renders a task's criteria as summaries, empty when
// there are none.
func criterionSummaryDTOs(criteria []model.Criterion) []criterionSummaryDTO {
	out := make([]criterionSummaryDTO, 0, len(criteria))
	for _, c := range criteria {
		out = append(out, criterionSummaryDTO{ID: c.ID, Text: c.Text, Status: string(c.Status), Note: c.Note, HasScript: c.Script != ""})
	}
	return out
}

// closedForced reports whether a done task was closed with at least one
// criterion still unmet — the force-close escape hatch leaves a visible mark.
func closedForced(t model.Task) bool {
	if t.Status != model.StatusDone {
		return false
	}
	for _, c := range t.Criteria {
		if c.Status != model.CriterionMet {
			return true
		}
	}
	return false
}

// commentDTOs renders a folded comment slice into its DTO form with RFC3339 UTC
// timestamps, empty when there are no comments.
func commentDTOs(comments []model.Comment) []commentDTO {
	out := make([]commentDTO, 0, len(comments))
	for _, c := range comments {
		out = append(out, commentDTO{Author: string(c.Author), TS: render.RFC3339(c.TS), Body: c.Body})
	}
	return out
}

// newSprintDTO renders a sprint snapshot plus its reverse-index task ids into
// its DTO.
func newSprintDTO(s model.Sprint, tasks []model.EntityID) sprintDTO {
	return sprintDTO{
		ID:          string(s.ID),
		Project:     render.OptString(string(s.Project)),
		Title:       s.Title,
		Description: s.Description,
		Status:      string(s.Status),
		StartDate:   render.OptTime(s.StartDate),
		EndDate:     render.OptTime(s.EndDate),
		Labels:      s.Labels,
		Commits:     render.SHAStrings(s.Commits),
		Comments:    commentDTOs(s.Comments),
		Author:      string(s.Author),
		CreatedAt:   render.RFC3339(s.CreatedAt),
		UpdatedAt:   render.RFC3339(s.UpdatedAt),
		StartedAt:   render.OptTime(s.StartedAt),
		ClosedAt:    render.OptTime(s.ClosedAt),
		Tasks:       render.IDStrings(tasks),
	}
}

// newSprintSummaryDTO renders a sprint snapshot into the listing projection.
func newSprintSummaryDTO(s model.Sprint) sprintSummaryDTO {
	return sprintSummaryDTO{
		ID:        string(s.ID),
		Title:     s.Title,
		Status:    string(s.Status),
		UpdatedAt: render.RFC3339(s.UpdatedAt),
	}
}

// newProjectDTO renders a project snapshot plus its reverse-index sprint and
// task ids into its DTO.
func newProjectDTO(p model.Project, sprints, tasks []model.EntityID) projectDTO {
	return projectDTO{
		ID:          string(p.ID),
		Title:       p.Title,
		Description: p.Description,
		Status:      string(p.Status),
		Labels:      p.Labels,
		Commits:     render.SHAStrings(p.Commits),
		Comments:    commentDTOs(p.Comments),
		Author:      string(p.Author),
		CreatedAt:   render.RFC3339(p.CreatedAt),
		UpdatedAt:   render.RFC3339(p.UpdatedAt),
		ClosedAt:    render.OptTime(p.ClosedAt),
		Sprints:     render.IDStrings(sprints),
		Tasks:       render.IDStrings(tasks),
	}
}

// newProjectSummaryDTO renders a project snapshot into the listing projection.
func newProjectSummaryDTO(p model.Project) projectSummaryDTO {
	return projectSummaryDTO{
		ID:        string(p.ID),
		Title:     p.Title,
		Status:    string(p.Status),
		UpdatedAt: render.RFC3339(p.UpdatedAt),
	}
}

// runbookStepDTOs renders a folded step slice into its DTO form, empty when
// the runbook has no steps.
func runbookStepDTOs(steps []model.RunbookStep) []runbookStepDTO {
	out := make([]runbookStepDTO, 0, len(steps))
	for _, st := range steps {
		out = append(out, runbookStepDTO{ID: st.ID, Text: st.Text, Command: st.Command, Position: st.Position})
	}
	return out
}

// newRunbookRunDTO renders one run into its DTO, projecting the run's recorded
// results onto the runbook's current steps in order: a step with no result is
// "pending". Results for removed steps are historical and not shown.
func newRunbookRunDTO(rb model.Runbook, run model.RunbookRun) runbookRunDTO {
	byStep := make(map[string]model.RunbookStepResult, len(run.Results))
	for _, r := range run.Results {
		byStep[r.StepID] = r
	}
	steps := make([]runbookRunStepDTO, 0, len(rb.Steps))
	for _, st := range rb.Steps {
		entry := runbookRunStepDTO{Step: st.ID, Command: st.Command, Status: runbookStepPending}
		if res, ok := byStep[st.ID]; ok {
			entry.Status = string(res.Status)
			entry.Note = res.Note
		}
		steps = append(steps, entry)
	}
	return runbookRunDTO{
		ID:         run.ID,
		Task:       render.OptString(string(run.Task)),
		Runner:     string(run.Runner),
		Status:     string(run.Status),
		StartedAt:  render.RFC3339(run.StartedAt),
		FinishedAt: render.OptTime(run.FinishedAt),
		Steps:      steps,
	}
}

// newRunbookRunSummaryDTO renders one run into the listing projection, trading
// the per-step entries for the done-over-total tally.
func newRunbookRunSummaryDTO(rb model.Runbook, run model.RunbookRun) runbookRunSummaryDTO {
	done, _, _ := runStepCounts(rb, run)
	return runbookRunSummaryDTO{
		ID:         run.ID,
		Status:     string(run.Status),
		Runner:     string(run.Runner),
		StartedAt:  render.RFC3339(run.StartedAt),
		StepsDone:  done,
		StepsTotal: len(rb.Steps),
	}
}

// newRunbookDTO renders a runbook snapshot into its DTO. Like a log, a runbook
// anchor carries no witness, so every anchor's witness is omitted.
func newRunbookDTO(rb model.Runbook) runbookDTO {
	runs := make([]runbookRunDTO, 0, len(rb.Runs))
	for _, r := range rb.Runs {
		runs = append(runs, newRunbookRunDTO(rb, r))
	}
	return runbookDTO{
		ID:          string(rb.ID),
		Title:       rb.Title,
		Description: rb.Description,
		Status:      string(rb.Status),
		Steps:       runbookStepDTOs(rb.Steps),
		Runs:        runs,
		Labels:      rb.Labels,
		Anchors:     anchorDTOs(rb.Anchors, nil),
		Comments:    commentDTOs(rb.Comments),
		Author:      string(rb.Author),
		CreatedAt:   render.RFC3339(rb.CreatedAt),
		UpdatedAt:   render.RFC3339(rb.UpdatedAt),
		ArchivedAt:  render.OptTime(rb.ArchivedAt),
		Deleted:     rb.Deleted,
	}
}

// newRunbookSummaryDTO renders a runbook snapshot into the listing projection,
// trading the steps and runs for their counts.
func newRunbookSummaryDTO(rb model.Runbook) runbookSummaryDTO {
	return runbookSummaryDTO{
		ID:        string(rb.ID),
		Title:     rb.Title,
		Status:    string(rb.Status),
		UpdatedAt: render.RFC3339(rb.UpdatedAt),
		StepCount: len(rb.Steps),
		RunCount:  len(rb.Runs),
	}
}

func newPlanDTO(p model.Plan, tasks []model.EntityID) planDTO {
	return planDTO{
		ID:           string(p.ID),
		Title:        p.Title,
		Body:         p.Body,
		Status:       string(p.Status),
		Outcome:      p.Outcome,
		Labels:       p.Labels,
		Anchors:      anchorDTOs(p.Anchors, nil),
		SupersededBy: render.IDStrings(p.SupersededBy),
		Tasks:        render.IDStrings(tasks),
		Comments:     commentDTOs(p.Comments),
		Author:       string(p.Author),
		CreatedAt:    render.RFC3339(p.CreatedAt),
		UpdatedAt:    render.RFC3339(p.UpdatedAt),
		StartedAt:    render.OptTime(p.StartedAt),
		ClosedAt:     render.OptTime(p.ClosedAt),
		ClosedBy:     render.OptString(string(p.ClosedBy)),
		Deleted:      p.Deleted,
	}
}

// newPlanSummaryDTO renders a plan snapshot into the listing projection.
func newPlanSummaryDTO(p model.Plan) planSummaryDTO {
	return planSummaryDTO{
		ID:        string(p.ID),
		Title:     p.Title,
		Status:    string(p.Status),
		UpdatedAt: render.RFC3339(p.UpdatedAt),
	}
}

// tailWithCount returns the last n items of items and the number elided.
func tailWithCount[T any](items []T, n int) ([]T, int) {
	if len(items) <= n {
		return items, 0
	}
	return items[len(items)-n:], len(items) - n
}

// printJSON writes v as one compact JSON document with a trailing newline.
func printJSON(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

// ledgerRowDTO fixes the JSON field order for one ledger row: the key, the
// field map, the fractional position, and the RFC3339 UTC stamp and actor of
// the row's most recent write.
type ledgerRowDTO struct {
	Key       string            `json:"key"`
	Fields    map[string]string `json:"fields"`
	Position  string            `json:"position"`
	UpdatedAt string            `json:"updated_at"`
	UpdatedBy string            `json:"updated_by,omitempty"`
}

// ledgerDTO fixes the JSON field order and formats for ledger output: full hex
// ids, RFC3339 UTC timestamps, the effective column order, and every row in
// folded order. A ledger anchor carries no witness, so every anchor omits it.
type ledgerDTO struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Status      string         `json:"status"`
	Columns     []string       `json:"columns"`
	Rows        []ledgerRowDTO `json:"rows"`
	Labels      []string       `json:"labels,omitempty"`
	Anchors     []anchorDTO    `json:"anchors,omitempty"`
	Comments    []commentDTO   `json:"comments,omitempty"`
	Author      string         `json:"author,omitempty"`
	CreatedAt   string         `json:"created_at"`
	UpdatedAt   string         `json:"updated_at"`
	ArchivedAt  *string        `json:"archived_at,omitempty"`
	Deleted     bool           `json:"deleted,omitempty"`
}

// ledgerSummaryDTO is one ledger in a listing or write acknowledgement: the
// identity, the lifecycle status, and the row tally, without the rows.
type ledgerSummaryDTO struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at"`
	RowCount  int    `json:"row_count,omitempty"`
}

// ledgerSyncDTO acknowledges one sync pass: the ledger summary plus what the
// pass changed, so a caller sees whether a refresh moved anything without
// diffing the rows itself.
type ledgerSyncDTO struct {
	ledgerSummaryDTO
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Removed int `json:"removed"`
}

// ledgerAckDTO is a ledger summary carrying a write acknowledgement.
type ledgerAckDTO struct {
	ledgerSummaryDTO
	writeAck
}

// ledgerRowDTOs renders a folded row slice into its DTO form.
func ledgerRowDTOs(rows []model.LedgerRow) []ledgerRowDTO {
	out := make([]ledgerRowDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, ledgerRowDTO{
			Key:       row.Key,
			Fields:    row.Fields,
			Position:  row.Position,
			UpdatedAt: render.RFC3339(row.UpdatedAt),
			UpdatedBy: string(row.UpdatedBy),
		})
	}
	return out
}

func newLedgerDTO(l model.Ledger) ledgerDTO {
	return ledgerDTO{
		ID:          string(l.ID),
		Title:       l.Title,
		Description: l.Description,
		Status:      string(l.Status),
		Columns:     model.LedgerColumns(l),
		Rows:        ledgerRowDTOs(l.Rows),
		Labels:      l.Labels,
		Anchors:     anchorDTOs(l.Anchors, nil),
		Comments:    commentDTOs(l.Comments),
		Author:      string(l.Author),
		CreatedAt:   render.RFC3339(l.CreatedAt),
		UpdatedAt:   render.RFC3339(l.UpdatedAt),
		ArchivedAt:  render.OptTime(l.ArchivedAt),
		Deleted:     l.Deleted,
	}
}

// newLedgerSummaryDTO renders a ledger snapshot into the listing projection,
// trading the rows for their count.
func newLedgerSummaryDTO(l model.Ledger) ledgerSummaryDTO {
	return ledgerSummaryDTO{
		ID:        string(l.ID),
		Title:     l.Title,
		Status:    string(l.Status),
		UpdatedAt: render.RFC3339(l.UpdatedAt),
		RowCount:  len(l.Rows),
	}
}

// newLedgerSyncDTO renders one sync pass's acknowledgement.
func newLedgerSyncDTO(l model.Ledger, r notes.SyncResult) ledgerSyncDTO {
	return ledgerSyncDTO{
		ledgerSummaryDTO: newLedgerSummaryDTO(l),
		Added:            r.Added,
		Updated:          r.Updated,
		Removed:          r.Removed,
	}
}
