// Package model defines the cc-notes vocabulary: identifiers, enums, the
// operation union, the pack wire codec, and folded entity snapshots. It
// depends only on the standard library; every other internal package builds
// on it.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// ErrPathNotFound reports a path with no content to read: absent at the
// requested revision, absent from the working tree, or a name git would never
// store. Anchor readers treat it as drift.
var ErrPathNotFound = errors.New("path not found")

// SHA is the full hex object id of a git commit.
type SHA string

// EntityID identifies one note or task: the full hex oid of the root commit
// of its chain. It never changes across merges or branch reassignments.
type EntityID string

// Short returns the 7-character display prefix of the id.
func (id EntityID) Short() string { return string(id)[:7] }

// Branch names a git branch: the part after refs/heads/.
type Branch string

func (b Branch) validate() error {
	if !refNameValid(string(b)) {
		return fmt.Errorf("%w: branch %q", ErrInvalidValue, b)
	}
	return nil
}

// refNameValid reports whether name passes git's check-ref-format rules for
// a branch name: non-empty components, no component starting with '.' or
// ending in '.lock', no '..', no ASCII control characters, space, or any of
// ~^:?*[\, no trailing '.', no '@{', and not the single character '@'.
func refNameValid(name string) bool {
	if name == "" || name == "@" || strings.HasSuffix(name, ".") {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.ContainsAny(name, " ~^:?*[\\\x7f") {
		return false
	}
	for i := range len(name) {
		if name[i] < 0x20 {
			return false
		}
	}
	for component := range strings.SplitSeq(name, "/") {
		if component == "" || strings.HasPrefix(component, ".") || strings.HasSuffix(component, ".lock") {
			return false
		}
	}
	return true
}

// Actor identifies the author of an operation, taken from the git identity.
type Actor string

// Lamport is a per-entity logical clock: tip+1 on append, max(parents)+1 on
// merge.
type Lamport uint64

// Status is the lifecycle state of a task.
type Status string

// Task lifecycle states.
const (
	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	StatusDone       Status = "done"
	StatusCancelled  Status = "cancelled"
)

func (s Status) validate() error {
	switch s {
	case StatusOpen, StatusInProgress, StatusDone, StatusCancelled:
		return nil
	}
	return fmt.Errorf("%w: status %q", ErrInvalidValue, s)
}

// SprintStatus is the lifecycle state of a sprint.
type SprintStatus string

// Sprint lifecycle states.
const (
	SprintPlanned   SprintStatus = "planned"
	SprintActive    SprintStatus = "active"
	SprintCompleted SprintStatus = "completed"
	SprintCancelled SprintStatus = "cancelled"
)

func (s SprintStatus) validate() error {
	switch s {
	case SprintPlanned, SprintActive, SprintCompleted, SprintCancelled:
		return nil
	}
	return fmt.Errorf("%w: sprint status %q", ErrInvalidValue, s)
}

// ProjectStatus is the lifecycle state of a project.
type ProjectStatus string

// Project lifecycle states.
const (
	ProjectActive    ProjectStatus = "active"
	ProjectCompleted ProjectStatus = "completed"
	ProjectArchived  ProjectStatus = "archived"
	ProjectCancelled ProjectStatus = "cancelled"
)

func (s ProjectStatus) validate() error {
	switch s {
	case ProjectActive, ProjectCompleted, ProjectArchived, ProjectCancelled:
		return nil
	}
	return fmt.Errorf("%w: project status %q", ErrInvalidValue, s)
}

// RunbookStatus is the lifecycle state of a runbook.
type RunbookStatus string

// Runbook lifecycle states.
const (
	RunbookActive   RunbookStatus = "active"
	RunbookArchived RunbookStatus = "archived"
)

func (s RunbookStatus) validate() error {
	switch s {
	case RunbookActive, RunbookArchived:
		return nil
	}
	return fmt.Errorf("%w: runbook status %q", ErrInvalidValue, s)
}

// LedgerStatus is the lifecycle state of a ledger.
type LedgerStatus string

// Ledger lifecycle states.
const (
	LedgerActive   LedgerStatus = "active"
	LedgerArchived LedgerStatus = "archived"
)

func (s LedgerStatus) validate() error {
	switch s {
	case LedgerActive, LedgerArchived:
		return nil
	}
	return fmt.Errorf("%w: ledger status %q", ErrInvalidValue, s)
}

// RunStatus is the lifecycle state of one tracked runbook run. A run is running
// from StartRun until a FinishRun records one of the three terminal states.
type RunStatus string

// Run lifecycle states.
const (
	RunRunning   RunStatus = "running"
	RunSucceeded RunStatus = "succeeded"
	RunFailed    RunStatus = "failed"
	RunAbandoned RunStatus = "abandoned"
)

func (s RunStatus) validate() error {
	switch s {
	case RunRunning, RunSucceeded, RunFailed, RunAbandoned:
		return nil
	}
	return fmt.Errorf("%w: run status %q", ErrInvalidValue, s)
}

// StepResultStatus is the recorded outcome of one step within a run. A step
// with no recorded result is pending — pending is absence, not a value.
type StepResultStatus string

// Step result outcomes.
const (
	StepDone    StepResultStatus = "done"
	StepFailed  StepResultStatus = "failed"
	StepSkipped StepResultStatus = "skipped"
)

func (s StepResultStatus) validate() error {
	switch s {
	case StepDone, StepFailed, StepSkipped:
		return nil
	}
	return fmt.Errorf("%w: step result status %q", ErrInvalidValue, s)
}

// CriterionStatus is the validation state of a task acceptance criterion.
type CriterionStatus string

// Criterion validation states.
const (
	CriterionPending CriterionStatus = "pending"
	CriterionMet     CriterionStatus = "met"
	CriterionFailed  CriterionStatus = "failed"
)

func (s CriterionStatus) validate() error {
	switch s {
	case CriterionPending, CriterionMet, CriterionFailed:
		return nil
	}
	return fmt.Errorf("%w: criterion status %q", ErrInvalidValue, s)
}

// InvestigationStatus is the lifecycle state of an investigation. open,
// root_caused, and fixed are non-terminal; confirmed (verified fix), exonerated
// (premise falsified), and abandoned (walked away, no verdict) are terminal and
// stamp ClosedAt/ClosedBy from the carrying commit at fold time.
type InvestigationStatus string

// Investigation lifecycle states.
const (
	InvestigationOpen       InvestigationStatus = "open"
	InvestigationRootCaused InvestigationStatus = "root_caused"
	InvestigationFixed      InvestigationStatus = "fixed"
	InvestigationConfirmed  InvestigationStatus = "confirmed"
	InvestigationExonerated InvestigationStatus = "exonerated"
	InvestigationAbandoned  InvestigationStatus = "abandoned"
)

func (s InvestigationStatus) validate() error {
	switch s {
	case InvestigationOpen, InvestigationRootCaused, InvestigationFixed,
		InvestigationConfirmed, InvestigationExonerated, InvestigationAbandoned:
		return nil
	}
	return fmt.Errorf("%w: investigation status %q", ErrInvalidValue, s)
}

// PlanStatus is the lifecycle state of a plan. draft, approved, and executing
// are non-terminal; done and abandoned are terminal and stamp ClosedAt/ClosedBy
// from the carrying commit at fold time. A terminal plan reopens by moving back
// to executing.
type PlanStatus string

// Plan lifecycle states.
const (
	PlanDraft     PlanStatus = "draft"
	PlanApproved  PlanStatus = "approved"
	PlanExecuting PlanStatus = "executing"
	PlanDone      PlanStatus = "done"
	PlanAbandoned PlanStatus = "abandoned"
)

func (s PlanStatus) validate() error {
	switch s {
	case PlanDraft, PlanApproved, PlanExecuting, PlanDone, PlanAbandoned:
		return nil
	}
	return fmt.Errorf("%w: plan status %q", ErrInvalidValue, s)
}

// FindingStatus is the disposition of one investigation finding.
type FindingStatus string

// Finding dispositions.
const (
	FindingOpen      FindingStatus = "open"
	FindingConfirmed FindingStatus = "confirmed"
	FindingCleared   FindingStatus = "cleared"
)

func (s FindingStatus) validate() error {
	switch s {
	case FindingOpen, FindingConfirmed, FindingCleared:
		return nil
	}
	return fmt.Errorf("%w: finding status %q", ErrInvalidValue, s)
}

// TaskType categorizes a task.
type TaskType string

// Task categories.
const (
	TypeTask     TaskType = "task"
	TypeBug      TaskType = "bug"
	TypeEpic     TaskType = "epic"
	TypeQuestion TaskType = "question"
)

func (t TaskType) validate() error {
	switch t {
	case TypeTask, TypeBug, TypeEpic, TypeQuestion:
		return nil
	}
	return fmt.Errorf("%w: task type %q", ErrInvalidValue, t)
}

// Priority ranks a task from 0 (P0, most urgent) through 3.
type Priority int

const maxPriority = 3

func (p Priority) validate() error {
	if p < 0 || p > maxPriority {
		return fmt.Errorf("%w: priority %d", ErrInvalidValue, p)
	}
	return nil
}

// AnchorKind discriminates what an Anchor points at.
type AnchorKind string

// Anchor kinds.
const (
	AnchorCommit AnchorKind = "commit"
	AnchorPath   AnchorKind = "path"
	AnchorBranch AnchorKind = "branch"
	AnchorDir    AnchorKind = "dir"
)

func (k AnchorKind) validate() error {
	switch k {
	case AnchorCommit, AnchorPath, AnchorBranch, AnchorDir:
		return nil
	}
	return fmt.Errorf("%w: anchor kind %q", ErrInvalidValue, k)
}

// Anchor pins a note to a location in the repository: a commit, a file path,
// a directory, or a branch.
type Anchor struct {
	Kind  AnchorKind `json:"kind"`
	Value string     `json:"value"`
}

// AnchorWitness records the git oid of an anchor's content at verify time, so
// the reader can detect drift without storing the verdict.
type AnchorWitness struct {
	Anchor Anchor `json:"anchor"`
	OID    SHA    `json:"oid"`
}

// Comment is one append-only comment on a task. TS is unix seconds.
type Comment struct {
	Author Actor  `json:"author"`
	TS     int64  `json:"ts"`
	Body   string `json:"body"`
}

// LogEntry is one append-only entry in a log: a timestamped, authored fact that
// never moves or changes once written. Author and TS come from the carrying
// commit's identity; TS is unix seconds.
type LogEntry struct {
	Author Actor  `json:"author"`
	TS     int64  `json:"ts"`
	Text   string `json:"text"`
	Model  string `json:"model,omitempty"`
}

// Criterion is one structured acceptance criterion on a task. ID is a nonce
// stable within the task; Script is an optional check command ("" means none);
// Status is the latest validation verdict.
//
// Note is the free-form evidence recorded with the latest verdict; it marshals
// omitempty so note-less criteria keep their pre-note snapshot bytes.
type Criterion struct {
	ID     string          `json:"id"`
	Text   string          `json:"text"`
	Script string          `json:"script"`
	Status CriterionStatus `json:"status"`
	Note   string          `json:"note,omitempty"`
}

// Finding is one suspect hypothesis or review finding under test within an
// investigation. ID is a nonce stable within the investigation (criterion
// pattern); Status is the latest disposition.
//
// Note is the evidence cite recorded with the latest disposition; it marshals
// omitempty so note-less findings keep their pre-note snapshot bytes.
type Finding struct {
	ID     string        `json:"id"`
	Text   string        `json:"text"`
	Status FindingStatus `json:"status"`
	Note   string        `json:"note,omitempty"`
}

// maxAttachmentNameBytes bounds an attachment name to a single filesystem
// name component.
const maxAttachmentNameBytes = 255

// attachmentOIDRE matches a git-lfs object id: the sha256 of the content,
// 64 lower-hex characters.
var attachmentOIDRE = regexp.MustCompile(`\A[0-9a-f]{64}\z`)

// ValidAttachmentOID reports whether oid is a well-formed git-lfs object id:
// the sha256 of the content, 64 lower-hex characters.
func ValidAttachmentOID(oid string) bool {
	return attachmentOIDRE.MatchString(oid)
}

// Attachment is one named large-content reference on a note, doc, or log.
// Name is the file name, unique per entity (attachments resolve LWW by Name
// at fold time); OID is the git-lfs object id (sha256 of the content, 64
// lower hex); Size is the content length in bytes, always positive — git-lfs
// never stores the empty object. The bytes themselves live in the local LFS
// object store and move over the LFS batch API at sync time, never in the
// entity chain.
type Attachment struct {
	Name string `json:"name"`
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}

func (a Attachment) validate() error {
	if err := validateAttachmentName(a.Name); err != nil {
		return err
	}
	if !attachmentOIDRE.MatchString(a.OID) {
		return fmt.Errorf("%w: attachment oid %q", ErrInvalidValue, a.OID)
	}
	if a.Size <= 0 {
		return fmt.Errorf("%w: attachment size %d", ErrInvalidValue, a.Size)
	}
	return nil
}

// validateAttachmentName enforces that name is one safe filesystem component:
// non-empty, at most 255 bytes, not "." or "..", and free of '/' and control
// characters.
func validateAttachmentName(name string) error {
	if name == "" || name == "." || name == ".." || len(name) > maxAttachmentNameBytes {
		return fmt.Errorf("%w: attachment name %q", ErrInvalidValue, name)
	}
	for i := range len(name) {
		if name[i] < 0x20 || name[i] == 0x7f || name[i] == '/' {
			return fmt.Errorf("%w: attachment name %q", ErrInvalidValue, name)
		}
	}
	return nil
}

// Note is the folded snapshot of a note entity. Timestamps are unix seconds;
// rendering to RFC3339 happens at output time. Tags is sorted; Head is the
// chain tip the snapshot was folded from.
//
// VerifiedAt, VerifiedBy, VerifiedCommit, and Witness record the latest
// verify_note: when and by whom the note was last reconfirmed true, the HEAD
// commit it was checked against, and the per-anchor content witness. A
// never-verified note has VerifiedAt==0. Witness comes back ordered to match
// the anchors it was computed over (not re-sorted); SupersededBy comes back as
// a sorted slice of the notes that replace this one. A note with any
// SupersededBy edge is a soft tombstone. Drift and staleness verdicts are not
// stored — the reader computes them from Witness and VerifiedAt at query time.
//
// StaleAt, StaleBy, and StaleReason record an explicit agent-asserted
// out-of-date flag (who and when from the commit, with an optional reason);
// StaleAt==0 means not flagged, and both clear_stale and verify_note clear it.
//
// Attachments is the folded attachment set, LWW by Name, sorted by Name, and
// nil when empty — the field marshals omitempty so attachment-less snapshots
// keep their pre-attachment bytes.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Note struct {
	ID             EntityID        `json:"id"`
	Title          string          `json:"title"`
	Body           string          `json:"body"`
	Tags           []string        `json:"tags"`
	Anchors        []Anchor        `json:"anchors"`
	Author         Actor           `json:"author"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	Deleted        bool            `json:"deleted"`
	VerifiedAt     int64           `json:"verified_at"`
	VerifiedBy     Actor           `json:"verified_by"`
	VerifiedCommit SHA             `json:"verified_commit"`
	Witness        []AnchorWitness `json:"witness"`
	SupersededBy   []EntityID      `json:"superseded_by"`
	StaleAt        int64           `json:"stale_at"`
	StaleBy        Actor           `json:"stale_by"`
	StaleReason    string          `json:"stale_reason"`
	Head           SHA             `json:"head"`
	Attachments    []Attachment    `json:"attachments,omitempty"`
	SkippedOps     int             `json:"-"`
}

// Doc is the folded snapshot of a doc entity: a long-form markdown document
// written for future agents. It carries the full Note freshness lifecycle
// (verify/witness/expire/supersede) plus a free-text When trigger surfaced
// verbatim by relevance. Timestamps are unix seconds; rendering to RFC3339
// happens at output time. Tags is sorted; Head is the chain tip the snapshot
// was folded from.
//
// When is the free-text "read this when…" trigger, an LWW scalar surfaced
// verbatim by relevance ranking.
//
// VerifiedAt, VerifiedBy, VerifiedCommit, and Witness record the latest
// verify: when and by whom the doc was last reconfirmed true, the HEAD commit
// it was checked against, and the per-anchor content witness. A never-verified
// doc has VerifiedAt==0. Witness comes back ordered to match the anchors it was
// computed over (not re-sorted); SupersededBy comes back as a sorted slice of
// the docs that replace this one. A doc with any SupersededBy edge is a soft
// tombstone. Drift and staleness verdicts are not stored — the reader computes
// them from Witness and VerifiedAt at query time.
//
// StaleAt, StaleBy, and StaleReason record an explicit agent-asserted
// out-of-date flag (who and when from the commit, with an optional reason);
// StaleAt==0 means not flagged, and both clear_stale and verify_note clear it.
//
// Attachments is the folded attachment set, LWW by Name, sorted by Name, and
// nil when empty — the field marshals omitempty so attachment-less snapshots
// keep their pre-attachment bytes.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Doc struct {
	ID             EntityID        `json:"id"`
	Title          string          `json:"title"`
	Body           string          `json:"body"`
	When           string          `json:"when"`
	Tags           []string        `json:"tags"`
	Anchors        []Anchor        `json:"anchors"`
	Author         Actor           `json:"author"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	Deleted        bool            `json:"deleted"`
	VerifiedAt     int64           `json:"verified_at"`
	VerifiedBy     Actor           `json:"verified_by"`
	VerifiedCommit SHA             `json:"verified_commit"`
	Witness        []AnchorWitness `json:"witness"`
	SupersededBy   []EntityID      `json:"superseded_by"`
	StaleAt        int64           `json:"stale_at"`
	StaleBy        Actor           `json:"stale_by"`
	StaleReason    string          `json:"stale_reason"`
	Head           SHA             `json:"head"`
	Attachments    []Attachment    `json:"attachments,omitempty"`
	SkippedOps     int             `json:"-"`
}

// Answer is the folded snapshot of an answer entity: a user's answer to a
// question an agent asked, recorded so later sessions reuse the decision
// instead of asking again. Title is the question verbatim; Body is the chosen
// answer, optionally followed by the offered options and the user's notes. It
// carries the full Note freshness lifecycle (verify/witness/expire/supersede).
// Timestamps are unix seconds; rendering to RFC3339 happens at output time.
// Tags is sorted; Head is the chain tip the snapshot was folded from.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Answer struct {
	ID             EntityID        `json:"id"`
	Title          string          `json:"title"`
	Body           string          `json:"body"`
	RetrievalText  string          `json:"retrieval_text,omitempty"`
	Tags           []string        `json:"tags"`
	Anchors        []Anchor        `json:"anchors"`
	Author         Actor           `json:"author"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	Deleted        bool            `json:"deleted"`
	VerifiedAt     int64           `json:"verified_at"`
	VerifiedBy     Actor           `json:"verified_by"`
	VerifiedCommit SHA             `json:"verified_commit"`
	Witness        []AnchorWitness `json:"witness"`
	SupersededBy   []EntityID      `json:"superseded_by"`
	StaleAt        int64           `json:"stale_at"`
	StaleBy        Actor           `json:"stale_by"`
	StaleReason    string          `json:"stale_reason"`
	Head           SHA             `json:"head"`
	Attachments    []Attachment    `json:"attachments,omitempty"`
	SkippedOps     int             `json:"-"`
}

// Log is the folded snapshot of a log entity: an append-only journal — an
// incident timeline, a rollout log, a debugging-session record — written for
// future agents. Each entry, once written, never moves or changes; the only
// mutation is to append. Like a Doc it carries Tags and Anchors and is surfaced
// by relevance, but it inherits none of the freshness lifecycle (no
// verify/witness/expire/supersede). Timestamps are unix seconds; rendering to
// RFC3339 happens at output time. Tags is sorted; Head is the chain tip the
// snapshot was folded from.
//
// Entries is the ordered list of log entries in linearization order
// (lamport → author-time → sha), the same order Task comments fold in. The
// fold is pure concatenation, so cross-branch sync converges with no reconcile.
//
// Attachments is the folded attachment set, LWW by Name, sorted by Name, and
// nil when empty — the field marshals omitempty so attachment-less snapshots
// keep their pre-attachment bytes.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Log struct {
	ID          EntityID     `json:"id"`
	Title       string       `json:"title"`
	Entries     []LogEntry   `json:"entries"`
	Tags        []string     `json:"tags"`
	Anchors     []Anchor     `json:"anchors"`
	Author      Actor        `json:"author"`
	CreatedAt   int64        `json:"created_at"`
	UpdatedAt   int64        `json:"updated_at"`
	Deleted     bool         `json:"deleted"`
	Head        SHA          `json:"head"`
	Attachments []Attachment `json:"attachments,omitempty"`
	SkippedOps  int          `json:"-"`
}

// Task is the folded snapshot of a task entity. Timestamps are unix seconds;
// zero means unset for StartedAt and ClosedAt, and an empty Parent or
// Assignee means none. Labels, BlockedBy, and Commits are sorted; Head is the
// chain tip the snapshot was folded from.
//
// HeartbeatAt and HeartbeatLamport are the lease heartbeat: the AuthorTime and
// lamport of the assignee's latest op (any edit, comment, claim, or renew the
// assignee authored). Both are zero before any claim. Commits is the sorted set
// of commit shas that implement the task (the task->commit direction).
//
// Anchors is the folded anchor set, sorted by (kind, value) and nil when
// empty — the field marshals omitempty so anchor-less snapshots keep their
// pre-anchor bytes. A commit anchor is the where-this-work-lives edge and is
// distinct from Commits, the what-this-work-produced set that LinkCommit
// writes; a branch anchor is likewise distinct from the LWW Branch attribute.
//
// Plan is the upward membership pointer to the plan this task implements, the
// only stored direction of that edge — a plan's task roll-up is the reader's
// inversion of it. It marshals omitempty so plan-less snapshots keep their
// pre-plan bytes.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Task struct {
	ID               EntityID    `json:"id"`
	Branch           Branch      `json:"branch"`
	Title            string      `json:"title"`
	Description      string      `json:"description"`
	Type             TaskType    `json:"type"`
	Status           Status      `json:"status"`
	Priority         Priority    `json:"priority"`
	Assignee         Actor       `json:"assignee"`
	HeartbeatAt      int64       `json:"heartbeat_at"`
	HeartbeatLamport Lamport     `json:"heartbeat_lamport"`
	Labels           []string    `json:"labels"`
	BlockedBy        []EntityID  `json:"blocked_by"`
	Parent           EntityID    `json:"parent"`
	Comments         []Comment   `json:"comments"`
	CreatedAt        int64       `json:"created_at"`
	UpdatedAt        int64       `json:"updated_at"`
	StartedAt        int64       `json:"started_at"`
	ClosedAt         int64       `json:"closed_at"`
	Commits          []SHA       `json:"commits"`
	Head             SHA         `json:"head"`
	Sprint           EntityID    `json:"sprint"`         // LWW membership, empty means none
	Project          EntityID    `json:"project"`        // LWW membership, empty means none (independent of Sprint)
	Plan             EntityID    `json:"plan,omitempty"` // LWW membership, empty means none (independent of Sprint and Project)
	Criteria         []Criterion `json:"criteria"`       // append-ordered by creation (linearization order)
	Deleted          bool        `json:"deleted,omitempty"`
	Anchors          []Anchor    `json:"anchors,omitempty"`
	SkippedOps       int         `json:"-"`
}

// Sprint is the folded snapshot of a sprint entity: a time-boxed grouping of
// tasks, optionally within a project. Timestamps are unix seconds; zero means
// unset for StartDate, EndDate, StartedAt, and ClosedAt, and an empty Project
// means none. StartDate and EndDate are user-set LWW scalars, distinct from the
// CreatedAt and ClosedAt lifecycle stamps. Labels, Commits, and Comments are
// folded collections; Head is the chain tip the snapshot was folded from.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Sprint struct {
	ID          EntityID     `json:"id"`
	Project     EntityID     `json:"project"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Status      SprintStatus `json:"status"`
	StartDate   int64        `json:"start_date"`
	EndDate     int64        `json:"end_date"`
	Labels      []string     `json:"labels"`
	Commits     []SHA        `json:"commits"`
	Comments    []Comment    `json:"comments"`
	Author      Actor        `json:"author"`
	CreatedAt   int64        `json:"created_at"`
	UpdatedAt   int64        `json:"updated_at"`
	StartedAt   int64        `json:"started_at"`
	ClosedAt    int64        `json:"closed_at"`
	Head        SHA          `json:"head"`
	Deleted     bool         `json:"deleted,omitempty"`
	SkippedOps  int          `json:"-"`
}

// Project is the folded snapshot of a project entity: a long-lived grouping of
// sprints and tasks. Timestamps are unix seconds; zero means unset for ClosedAt.
// Projects carry no start or end dates and no StartedAt — only the CreatedAt and
// ClosedAt lifecycle stamps. Labels, Commits, and Comments are folded
// collections; Head is the chain tip the snapshot was folded from.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Project struct {
	ID          EntityID      `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Status      ProjectStatus `json:"status"`
	Labels      []string      `json:"labels"`
	Commits     []SHA         `json:"commits"`
	Comments    []Comment     `json:"comments"`
	Author      Actor         `json:"author"`
	CreatedAt   int64         `json:"created_at"`
	UpdatedAt   int64         `json:"updated_at"`
	ClosedAt    int64         `json:"closed_at"`
	Head        SHA           `json:"head"`
	Deleted     bool          `json:"deleted,omitempty"`
	SkippedOps  int           `json:"-"`
}

// RunbookStep is one ordered instruction in a runbook: free text plus an
// optional shell command. Position is a fractional-index string (see
// PositionBetween); steps sort by (Position, ID).
type RunbookStep struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Command  string `json:"command"`
	Position string `json:"position"`
}

// RunbookStepResult is the recorded outcome of one step within a run, stamped
// with the recording commit's author and time. Results are keyed by StepID
// within their run: re-recording a step overwrites its result.
type RunbookStepResult struct {
	StepID string           `json:"step_id"`
	Status StepResultStatus `json:"status"`
	Note   string           `json:"note"`
	Actor  Actor            `json:"actor"`
	TS     int64            `json:"ts"`
}

// RunbookRun is one tracked execution of a runbook, embedded in the runbook's
// own chain. Task is an optional loose citation of the task this run served — a
// plain EntityID with no fold coupling. Runner and StartedAt come from the
// StartRun commit; results reference steps by id and survive step removal as
// historical record.
type RunbookRun struct {
	ID         string              `json:"id"`
	Task       EntityID            `json:"task"`
	Status     RunStatus           `json:"status"`
	Runner     Actor               `json:"runner"`
	StartedAt  int64               `json:"started_at"`
	FinishedAt int64               `json:"finished_at"`
	Results    []RunbookStepResult `json:"results"`
}

// Runbook is the folded state of a runbook chain: an ordered procedure of steps
// plus the append-only record of its runs. Timestamps are unix seconds; zero
// means unset for ArchivedAt. Labels are a folded collection; Head is the chain
// tip the snapshot was folded from.
//
// Anchors is the folded anchor set, sorted by (kind, value) and nil when
// empty — the field marshals omitempty so anchor-less snapshots keep their
// pre-anchor bytes. Deleted is the tombstone flag and marshals omitempty for
// the same reason: an undeleted snapshot keeps its pre-tombstone bytes.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Runbook struct {
	ID          EntityID      `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Status      RunbookStatus `json:"status"`
	Steps       []RunbookStep `json:"steps"`
	Runs        []RunbookRun  `json:"runs"`
	Labels      []string      `json:"labels"`
	Comments    []Comment     `json:"comments"`
	Author      Actor         `json:"author"`
	CreatedAt   int64         `json:"created_at"`
	UpdatedAt   int64         `json:"updated_at"`
	ArchivedAt  int64         `json:"archived_at"`
	Head        SHA           `json:"head"`
	Anchors     []Anchor      `json:"anchors,omitempty"`
	Deleted     bool          `json:"deleted,omitempty"`
	SkippedOps  int           `json:"-"`
}

// LedgerRow is one record of a ledger, keyed by Key. Fields resolves
// field-by-field last-write-wins, so replicas that set different fields of one
// row converge on the union. Position is a fractional index (see
// PositionBetween); rows sort by (Position, Key). UpdatedAt and UpdatedBy come
// from the commit carrying the row's most recent write.
type LedgerRow struct {
	Key       string            `json:"key"`
	Fields    map[string]string `json:"fields"`
	Position  string            `json:"position"`
	UpdatedAt int64             `json:"updated_at"`
	UpdatedBy Actor             `json:"updated_by"`
}

// Ledger is the folded state of a ledger chain: a keyed row set an agent
// refreshes in place from an external system, one row per tracked unit.
// Columns is the advisory display order of row field names — a row may carry a
// field no column names, and the reverse.
//
// Anchors, Deleted, and SkippedOps behave as they do on Runbook.
type Ledger struct {
	ID          EntityID     `json:"id"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Status      LedgerStatus `json:"status"`
	Columns     []string     `json:"columns"`
	Rows        []LedgerRow  `json:"rows"`
	Labels      []string     `json:"labels"`
	Comments    []Comment    `json:"comments"`
	Author      Actor        `json:"author"`
	CreatedAt   int64        `json:"created_at"`
	UpdatedAt   int64        `json:"updated_at"`
	ArchivedAt  int64        `json:"archived_at"`
	Head        SHA          `json:"head"`
	Anchors     []Anchor     `json:"anchors,omitempty"`
	Deleted     bool         `json:"deleted,omitempty"`
	SkippedOps  int          `json:"-"`
}

// Investigation is the folded snapshot of an investigation entity: a durable
// record that opens on a suspicion, accumulates an append-only evidence
// timeline, and closes with a verdict. Timestamps are unix seconds; zero means
// unset for ClosedAt. Head is the chain tip the snapshot was folded from.
//
// Premise is the immutable suspicion, symptom, or question the record opened
// on: it is set only by CreateInvestigation and has no Set op, so the original
// suspicion can never be destroyed. Title stays LWW and free to evolve into a
// resolution headline; Body is the LWW resolution summary; RootCause is LWW
// prose, empty until root-caused.
//
// Findings is append-ordered by creation (linearization order), criterion-style.
// Entries is the append-only timeline in linearization order, reusing LogEntry
// and AppendEntry verbatim. FollowUps, FixCommits, Commits, Tags, Anchors, and
// SupersededBy are folded sets sorted deterministically. ClosedAt and ClosedBy
// are fold-stamped from the commit carrying the terminal SetInvestigationStatus
// and zeroed when the status leaves terminal.
//
// Attachments is the folded attachment set, LWW by Name, sorted by Name, and
// nil when empty — the field marshals omitempty so attachment-less snapshots
// keep their pre-attachment bytes.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Investigation struct {
	ID           EntityID            `json:"id"`
	Title        string              `json:"title"`
	Premise      string              `json:"premise"`
	Body         string              `json:"body"`
	Status       InvestigationStatus `json:"status"`
	RootCause    string              `json:"root_cause"`
	Findings     []Finding           `json:"findings"`
	Entries      []LogEntry          `json:"entries"`
	FollowUps    []EntityID          `json:"follow_ups"`
	FixCommits   []SHA               `json:"fix_commits"`
	Commits      []SHA               `json:"commits"`
	Tags         []string            `json:"tags"`
	Anchors      []Anchor            `json:"anchors"`
	SupersededBy []EntityID          `json:"superseded_by"`
	Author       Actor               `json:"author"`
	CreatedAt    int64               `json:"created_at"`
	UpdatedAt    int64               `json:"updated_at"`
	ClosedAt     int64               `json:"closed_at"`
	ClosedBy     Actor               `json:"closed_by"`
	Deleted      bool                `json:"deleted"`
	Head         SHA                 `json:"head"`
	Attachments  []Attachment        `json:"attachments,omitempty"`
	SkippedOps   int                 `json:"-"`
}

// Plan is the folded snapshot of a plan entity: the durable record of an
// approved plan — its context, approach, pitfalls, and verification — carried
// verbatim in Body. Timestamps are unix seconds; zero means unset for StartedAt
// and ClosedAt. Head is the chain tip the snapshot was folded from.
//
// Body is an LWW markdown scalar, so a revision overwrites the recorded text and
// the previous draft survives only in history. Status runs draft -> approved ->
// executing -> done | abandoned, with a reopen from either terminal state back
// to executing; StartedAt stamps each entry into executing, and ClosedAt and
// ClosedBy are fold-stamped from the commit carrying a terminal SetPlanStatus
// and zeroed when the status leaves terminal. Outcome is LWW prose recording
// what executing the plan actually produced.
//
// Anchors is the folded anchor set, sorted by (kind, value). A plan carries no
// witness and no verify lifecycle — it is work-shaped rather than fact-shaped,
// and goes out of date through its status machine, the same reason a task
// anchor has no witness. SupersededBy is the sorted set of plans that replace
// this one: supersession is an edge, not a sixth status.
//
// The tasks a plan covers are not stored here. Membership is the upward LWW
// Task.Plan pointer, which the reader inverts.
//
// SkippedOps is the reader-local count of ops this binary's folder does not
// apply to this kind; it never marshals (see Meta.SkippedOps).
type Plan struct {
	ID           EntityID   `json:"id"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	Status       PlanStatus `json:"status"`
	Outcome      string     `json:"outcome"`
	Labels       []string   `json:"labels"`
	Comments     []Comment  `json:"comments"`
	Anchors      []Anchor   `json:"anchors"`
	SupersededBy []EntityID `json:"superseded_by"`
	Author       Actor      `json:"author"`
	CreatedAt    int64      `json:"created_at"`
	UpdatedAt    int64      `json:"updated_at"`
	StartedAt    int64      `json:"started_at"`
	ClosedAt     int64      `json:"closed_at"`
	ClosedBy     Actor      `json:"closed_by"`
	Head         SHA        `json:"head"`
	Deleted      bool       `json:"deleted"`
	SkippedOps   int        `json:"-"`
}

// NewNonce returns 16 crypto/rand bytes hex-encoded (32 characters). Create
// ops embed a nonce so otherwise-identical creates hash to distinct entity
// ids.
func NewNonce() string {
	b := make([]byte, 16)
	rand.Read(b) // never fails: crypto/rand.Read panics internally instead of returning an error
	return hex.EncodeToString(b)
}

// LedgerColumns is a ledger's effective column order: its declared Columns when
// it names any, else the sorted union of the field names its rows carry.
func LedgerColumns(l Ledger) []string {
	if len(l.Columns) > 0 {
		return l.Columns
	}
	names := map[string]bool{}
	for _, row := range l.Rows {
		for name := range row.Fields {
			names[name] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}
