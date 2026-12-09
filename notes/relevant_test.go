package notes_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

// relevantMe matches the identity gittest.InitRepo configures, so AuthorIdent
// resolves it as the local author; relevantOther is a teammate.
const (
	relevantMe    = "test@example.com"
	relevantOther = "other@example.com"
)

// commitFileAs writes path with content in dir, commits it authored by email,
// and returns the resulting HEAD sha. commitFile (document_test.go) covers the
// local-identity case; this helper forces a teammate author for cross-author
// scoring.
func commitFileAs(t *testing.T, dir, email, relpath, content string) model.SHA {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(relpath))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", relpath, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", relpath, err)
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "-c", "user.name=Other", "-c", "user.email="+email, "commit", "-q", "-m", "commit "+relpath)
	return model.SHA(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

// mustRelevant runs Relevant, failing on error.
func mustRelevant(t *testing.T, c *notes.Client, dir, target string, filter notes.RelevantFilter) []notes.RelevantEntry {
	t.Helper()
	scored, err := c.Relevant(t.Context(), target, filter)
	if err != nil {
		t.Fatalf("Relevant(%q): %v", target, err)
	}
	_ = dir
	return scored
}

// entryID returns a scored entry's entity id, regardless of kind.
func entryID(e notes.RelevantEntry) model.EntityID {
	switch e.Kind {
	case model.KindDoc:
		return e.Doc.ID
	case model.KindLog:
		return e.Log.ID
	case model.KindRunbook:
		return e.Runbook.ID
	case model.KindInvestigation:
		return e.Investigation.ID
	case model.KindPlan:
		return e.Plan.ID
	case model.KindAnswer:
		return e.Answer.ID
	default:
		return e.Note.ID
	}
}

// entryUpdatedAt returns a scored entry's last-update time, regardless of kind.
func entryUpdatedAt(e notes.RelevantEntry) int64 {
	switch e.Kind {
	case model.KindDoc:
		return e.Doc.UpdatedAt
	case model.KindLog:
		return e.Log.UpdatedAt
	case model.KindRunbook:
		return e.Runbook.UpdatedAt
	case model.KindInvestigation:
		return e.Investigation.UpdatedAt
	case model.KindPlan:
		return e.Plan.UpdatedAt
	case model.KindAnswer:
		return e.Answer.UpdatedAt
	default:
		return e.Note.UpdatedAt
	}
}

// scoredIDs returns the ordered entity ids of a scored slice.
func scoredIDs(scored []notes.RelevantEntry) []model.EntityID {
	out := make([]model.EntityID, len(scored))
	for i, e := range scored {
		out[i] = entryID(e)
	}
	return out
}

// findEntry returns the scored entry for id, failing if absent.
func findEntry(t *testing.T, scored []notes.RelevantEntry, id model.EntityID) notes.RelevantEntry {
	t.Helper()
	for _, e := range scored {
		if entryID(e) == id {
			return e
		}
	}
	t.Fatalf("entity %s not in results %v", id, scoredIDs(scored))
	return notes.RelevantEntry{}
}

// makeNote creates a note with the given anchors, returning its folded id.
func makeNote(t *testing.T, c *notes.Client, title string, anchors notes.AnchorSpec) model.EntityID {
	t.Helper()
	n, _, err := c.CreateNote(t.Context(), notes.NoteSpec{Title: title, Anchors: anchors})
	if err != nil {
		t.Fatalf("CreateNote %q: %v", title, err)
	}
	return n.ID
}

func TestRelevantScoringAndReasons(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "internal/auth/login.go", "v1\n")

	pathNote := makeNote(t, c, "exact path", notes.AnchorSpec{Paths: []string{"internal/auth/login.go"}})
	dirNote := makeNote(t, c, "dir", notes.AnchorSpec{Dirs: []string{"internal/auth"}})
	sibNote := makeNote(t, c, "sibling", notes.AnchorSpec{Paths: []string{"internal/auth/logout.go"}})
	branchNote := makeNote(t, c, "branch only", notes.AnchorSpec{Branches: []string{"main"}})

	scored := mustRelevant(t, c, dir, "internal/auth/login.go", notes.RelevantFilter{})

	wantIDs := []model.EntityID{pathNote, dirNote, branchNote, sibNote}
	if got := scoredIDs(scored); !slices.Equal(got, wantIDs) {
		t.Fatalf("order = %v, want %v", got, wantIDs)
	}

	cases := []struct {
		name   string
		id     model.EntityID
		score  int
		reason string
	}{
		{"path", pathNote, 100, "path"},
		{"dir", dirNote, 60, "dir"},
		{"branch", branchNote, 40, "branch"},
		{"sibling", sibNote, 15, "sibling"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := findEntry(t, scored, tc.id)
			if e.Score != tc.score {
				t.Errorf("score = %d, want %d", e.Score, tc.score)
			}
			if !slices.Equal(e.Reasons, []string{tc.reason}) {
				t.Errorf("reasons = %v, want [%s]", e.Reasons, tc.reason)
			}
		})
	}
}

func TestRelevantDirDeepestNoStacking(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "internal/auth/oauth/token.go", "v1\n")

	// A dir anchor two levels up still matches a nested path.
	ancestor := makeNote(t, c, "ancestor dir", notes.AnchorSpec{Dirs: []string{"internal"}})
	// Overlapping dir anchors do not stack: the deepest wins, scored once.
	stacked := makeNote(t, c, "stacked dirs", notes.AnchorSpec{Dirs: []string{"internal", "internal/auth"}})

	scored := mustRelevant(t, c, dir, "internal/auth/oauth/token.go", notes.RelevantFilter{})
	for _, id := range []model.EntityID{ancestor, stacked} {
		e := findEntry(t, scored, id)
		if e.Score != 60 || !slices.Equal(e.Reasons, []string{"dir"}) {
			t.Errorf("%s = score %d reasons %v, want 60 [dir]", id, e.Score, e.Reasons)
		}
	}
}

func TestRelevantSiblingScopedToDirectory(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "pkg/a.go", "v1\n")

	sib := makeNote(t, c, "sibling note", notes.AnchorSpec{Paths: []string{"pkg/b.go"}})
	unrelated := makeNote(t, c, "unrelated", notes.AnchorSpec{Paths: []string{"other/c.go"}})

	scored := mustRelevant(t, c, dir, "pkg/a.go", notes.RelevantFilter{})
	e := findEntry(t, scored, sib)
	if e.Score != 15 || !slices.Equal(e.Reasons, []string{"sibling"}) {
		t.Fatalf("sibling = score %d reasons %v, want 15 [sibling]", e.Score, e.Reasons)
	}
	if slices.Contains(scoredIDs(scored), unrelated) {
		t.Fatalf("unrelated note surfaced: %v", scoredIDs(scored))
	}
}

func TestRelevantMergedCommitAndBranch(t *testing.T) {
	c, dir := newClient(t)
	first := commitFile(t, dir, "core/x.go", "v1\n")

	// A feature branch whose tip later merges into main.
	gittest.Git(t, dir, "branch", "feature")
	gittest.Git(t, dir, "checkout", "-q", "feature")
	commitFile(t, dir, "core/y.go", "v1\n")
	gittest.Git(t, dir, "checkout", "-q", "main")
	gittest.Git(t, dir, "merge", "-q", "--no-ff", "-m", "merge feature", "feature")

	mergedCommit := makeNote(t, c, "merged commit", notes.AnchorSpec{Commits: []string{string(first)}})
	mergedBranch := makeNote(t, c, "merged branch", notes.AnchorSpec{Branches: []string{"feature"}})

	scored := mustRelevant(t, c, dir, "unrelated/path.go", notes.RelevantFilter{})
	mc := findEntry(t, scored, mergedCommit)
	if mc.Score != 25 || !slices.Equal(mc.Reasons, []string{"merged-commit"}) {
		t.Fatalf("merged commit = score %d reasons %v, want 25 [merged-commit]", mc.Score, mc.Reasons)
	}
	mb := findEntry(t, scored, mergedBranch)
	if mb.Score != 20 || !slices.Equal(mb.Reasons, []string{"merged-branch"}) {
		t.Fatalf("merged branch = score %d reasons %v, want 20 [merged-branch]", mb.Score, mb.Reasons)
	}
}

func TestRelevantCrossAuthorBoost(t *testing.T) {
	c, dir := newClient(t)
	// Base commit on main; HEAD diverges with a teammate-authored file and a
	// self-authored file, both siblings of the target.
	commitFile(t, dir, "base.go", "v1\n")
	gittest.Git(t, dir, "branch", "feat-base") // mark the merge-base ref
	commitFileAs(t, dir, relevantOther, "pkg/teammate.go", "theirs\n")
	commitFile(t, dir, "pkg/mine.go", "mine\n")

	otherSib := makeNote(t, c, "sibling on teammate file", notes.AnchorSpec{Paths: []string{"pkg/teammate.go"}})
	selfSib := makeNote(t, c, "sibling on self file", notes.AnchorSpec{Paths: []string{"pkg/mine.go"}})

	scored := mustRelevant(t, c, dir, "pkg/target.go", notes.RelevantFilter{Base: "feat-base"})
	other := findEntry(t, scored, otherSib)
	if other.Score != 15+30 {
		t.Fatalf("teammate sibling score = %d, want %d", other.Score, 15+30)
	}
	if !slices.Equal(other.Reasons, []string{"sibling", "cross-author"}) {
		t.Fatalf("teammate sibling reasons = %v, want [sibling cross-author]", other.Reasons)
	}
	self := findEntry(t, scored, selfSib)
	if self.Score != 15 || !slices.Equal(self.Reasons, []string{"sibling"}) {
		t.Fatalf("self sibling = score %d reasons %v, want 15 [sibling] (no cross-author boost)", self.Score, self.Reasons)
	}
	if entryID(scored[0]) != otherSib {
		t.Fatalf("teammate-file sibling should outrank self-file sibling, order = %v", scoredIDs(scored))
	}
}

func TestRelevantCrossAuthorNeverMatchesAlone(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "base.go", "v1\n")
	gittest.Git(t, dir, "branch", "feat-base")
	commitFileAs(t, dir, relevantOther, "far/teammate.go", "theirs\n")

	// A note anchored only to the teammate file, far from the target, has no
	// path/dir/sibling match — cross-author cannot surface it alone.
	makeNote(t, c, "far teammate note", notes.AnchorSpec{Paths: []string{"far/teammate.go"}})

	scored := mustRelevant(t, c, dir, "pkg/target.go", notes.RelevantFilter{Base: "feat-base"})
	if len(scored) != 0 {
		t.Fatalf("cross-author surfaced a note alone: %v", scoredIDs(scored))
	}
}

func TestRelevantBaseIsTheRemoteDefaultBranch(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "base.go", "v1\n")
	gittest.Git(t, dir, "branch", "-m", "dev")

	_, err := c.Relevant(t.Context(), "pkg/target.go", notes.RelevantFilter{})
	if !errors.Is(err, gitcmd.ErrRevNotFound) || !strings.Contains(err.Error(), "git remote set-head origin --auto") {
		t.Fatalf("Relevant with no origin/HEAD and no main: err = %v, want ErrRevNotFound naming git remote set-head", err)
	}

	gittest.Git(t, dir, "update-ref", "refs/remotes/origin/dev", "HEAD")
	gittest.Git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/dev")
	mustRelevant(t, c, dir, "pkg/target.go", notes.RelevantFilter{})
}

func TestRelevantAttachedDropsLooseSignals(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "internal/auth/login.go", "v1\n")

	pathNote := makeNote(t, c, "exact path", notes.AnchorSpec{Paths: []string{"internal/auth/login.go"}})
	dirNote := makeNote(t, c, "dir", notes.AnchorSpec{Dirs: []string{"internal/auth"}})
	makeNote(t, c, "sibling", notes.AnchorSpec{Paths: []string{"internal/auth/logout.go"}})
	makeNote(t, c, "branch only", notes.AnchorSpec{Branches: []string{"main"}})
	makeNote(t, c, "merged commit only", notes.AnchorSpec{Commits: []string{"HEAD"}})

	scored := mustRelevant(t, c, dir, "internal/auth/login.go", notes.RelevantFilter{Attached: true})
	if got := scoredIDs(scored); !slices.Equal(got, []model.EntityID{pathNote, dirNote}) {
		t.Fatalf("--attached ids = %v, want [%s %s]", got, pathNote, dirNote)
	}
}

func TestRelevantVerdictFoldsIn(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "svc/handler.go", "v1\n")

	noteID := makeNote(t, c, "path note", notes.AnchorSpec{Paths: []string{"svc/handler.go"}})
	logSnap, _, err := c.CreateLog(t.Context(), notes.LogSpec{Title: "path log", Entry: "e", Anchors: notes.AnchorSpec{Paths: []string{"svc/handler.go"}}})
	if err != nil {
		t.Fatalf("CreateLog: %v", err)
	}

	// Dirty the working tree without committing: the committed blob is unchanged.
	if err := os.WriteFile(filepath.Join(dir, "svc", "handler.go"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatalf("write dirty: %v", err)
	}

	plain := mustRelevant(t, c, dir, "svc/handler.go", notes.RelevantFilter{})
	if v := findEntry(t, plain, noteID).Verdict; v != "" {
		t.Fatalf("plain note verdict = %q, want fresh (committed blob unchanged)", v)
	}
	if v := findEntry(t, plain, logSnap.ID).Verdict; v != "" {
		t.Fatalf("log verdict = %q, want empty; a log never drifts", v)
	}

	wt := mustRelevant(t, c, dir, "svc/handler.go", notes.RelevantFilter{Worktree: true})
	if v := findEntry(t, wt, noteID).Verdict; v != notes.VerdictDrifted {
		t.Fatalf("worktree note verdict = %q, want %q", v, notes.VerdictDrifted)
	}
	if v := findEntry(t, wt, logSnap.ID).Verdict; v != "" {
		t.Fatalf("worktree log verdict = %q, want empty; a log never drifts", v)
	}
}

func TestRelevantSortTotalOrder(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "x/a.go", "v1\n")

	// Three entries tie at scorePath (two notes + a doc), forcing the UpdatedAt
	// then id tiebreaks; the dir and branch notes descend below them.
	makeNote(t, c, "path one", notes.AnchorSpec{Paths: []string{"x/a.go"}})
	makeNote(t, c, "path two", notes.AnchorSpec{Paths: []string{"x/a.go"}})
	if _, _, err := c.CreateDoc(t.Context(), notes.DocSpec{Title: "path doc", When: "editing x", Anchors: notes.AnchorSpec{Paths: []string{"x/a.go"}}}); err != nil {
		t.Fatalf("CreateDoc: %v", err)
	}
	makeNote(t, c, "dir note", notes.AnchorSpec{Dirs: []string{"x"}})
	makeNote(t, c, "branch note", notes.AnchorSpec{Branches: []string{"main"}})

	scored := mustRelevant(t, c, dir, "x/a.go", notes.RelevantFilter{})
	if len(scored) != 5 {
		t.Fatalf("results = %d, want 5: %v", len(scored), scoredIDs(scored))
	}
	for i := 0; i+1 < len(scored); i++ {
		a, b := scored[i], scored[i+1]
		if a.Score != b.Score {
			if a.Score < b.Score {
				t.Fatalf("score order violated at %d: %d before %d", i, a.Score, b.Score)
			}
			continue
		}
		if ua, ub := entryUpdatedAt(a), entryUpdatedAt(b); ua != ub {
			if ua < ub {
				t.Fatalf("updatedAt order violated at %d: %d before %d (equal score)", i, ua, ub)
			}
			continue
		}
		if entryID(a) >= entryID(b) {
			t.Fatalf("id order violated at %d: %s before %s (equal score+updatedAt)", i, entryID(a), entryID(b))
		}
	}
}

func TestRelevantSurfacesAnswersWithVerdict(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "cache/cache.go", "v1\n")

	answer, _, err := c.CreateAnswer(t.Context(), notes.AnswerSpec{
		Title: "Which cache backend?", Body: "Redis", Tags: []string{"scope:durable"},
		Anchors: notes.AnchorSpec{Paths: []string{"cache/cache.go"}},
	})
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}

	fresh := findEntry(t, mustRelevant(t, c, dir, "cache/cache.go", notes.RelevantFilter{}), answer.ID)
	if fresh.Kind != model.KindAnswer || fresh.Answer.Body != "Redis" || fresh.Verdict != "" {
		t.Fatalf("fresh entry = kind %q body %q verdict %q, want answer/Redis/fresh", fresh.Kind, fresh.Answer.Body, fresh.Verdict)
	}
	if !slices.Equal(fresh.Reasons, []string{"path"}) {
		t.Fatalf("reasons = %v, want [path]", fresh.Reasons)
	}

	commitFile(t, dir, "cache/cache.go", "v2\n")
	drifted := findEntry(t, mustRelevant(t, c, dir, "cache/cache.go", notes.RelevantFilter{}), answer.ID)
	if drifted.Verdict != notes.VerdictDrifted {
		t.Fatalf("drifted answer verdict = %q, want %q", drifted.Verdict, notes.VerdictDrifted)
	}
}

func TestRelevantSurfacesRunbooks(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "scripts/deploy.sh", "#!/bin/sh\n")

	rb, _, err := c.CreateRunbook(t.Context(), notes.RunbookSpec{
		Title:   "Deploy",
		Anchors: notes.AnchorSpec{Paths: []string{"scripts/deploy.sh"}},
	})
	if err != nil {
		t.Fatalf("CreateRunbook: %v", err)
	}
	archived, _, err := c.CreateRunbook(t.Context(), notes.RunbookSpec{
		Title:   "Old deploy",
		Anchors: notes.AnchorSpec{Paths: []string{"scripts/deploy.sh"}},
	})
	if err != nil {
		t.Fatalf("CreateRunbook archived: %v", err)
	}
	if _, err := c.ArchiveRunbook(t.Context(), archived.ID); err != nil {
		t.Fatalf("ArchiveRunbook: %v", err)
	}

	scored := mustRelevant(t, c, dir, "scripts/deploy.sh", notes.RelevantFilter{})
	if got, want := scoredIDs(scored), []model.EntityID{rb.ID}; !slices.Equal(got, want) {
		t.Fatalf("scored = %v, want %v (archived runbook excluded)", got, want)
	}
	e := scored[0]
	if e.Kind != model.KindRunbook || e.Runbook.Title != "Deploy" {
		t.Fatalf("entry = kind %q title %q, want runbook/Deploy", e.Kind, e.Runbook.Title)
	}
	if e.Score != 100 || !slices.Equal(e.Reasons, []string{"path"}) {
		t.Errorf("score/reasons = %d/%v, want 100/[path]", e.Score, e.Reasons)
	}
	if e.Verdict != "" {
		t.Errorf("runbook verdict = %q, want empty (no freshness lifecycle)", e.Verdict)
	}
}

func TestRelevantSurfacesInvestigations(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "internal/pool/pool.go", "package pool\n")

	// A non-terminal investigation anchored to the path being edited: the
	// highest-value surfacing, so it earns the open-status boost above a plain
	// path match.
	openInv, _, err := c.CreateInvestigation(ctx, notes.InvestigationSpec{
		Title:   "active deadlock",
		Premise: "pool rewrite",
		Anchors: notes.AnchorSpec{Paths: []string{"internal/pool/pool.go"}},
	})
	if err != nil {
		t.Fatalf("CreateInvestigation open: %v", err)
	}
	// A terminal investigation anchored to the same path still surfaces, but with
	// no boost.
	closedInv, _, err := c.CreateInvestigation(ctx, notes.InvestigationSpec{
		Title:   "old deadlock",
		Premise: "a different premise",
		Anchors: notes.AnchorSpec{Paths: []string{"internal/pool/pool.go"}},
	})
	if err != nil {
		t.Fatalf("CreateInvestigation closed: %v", err)
	}
	if _, err := c.Exonerate(ctx, closedInv.ID, "false alarm", false); err != nil {
		t.Fatalf("Exonerate: %v", err)
	}

	scored := mustRelevant(t, c, dir, "internal/pool/pool.go", notes.RelevantFilter{})

	open := findEntry(t, scored, openInv.ID)
	if open.Kind != model.KindInvestigation || open.Investigation.Title != "active deadlock" {
		t.Fatalf("open entry = kind %q title %q", open.Kind, open.Investigation.Title)
	}
	if open.Score != scorePathTest+scoreOpenBoostTest {
		t.Errorf("open investigation score = %d, want %d (path + open boost)", open.Score, scorePathTest+scoreOpenBoostTest)
	}
	if !slices.Contains(open.Reasons, "investigation-open") || !slices.Contains(open.Reasons, "path") {
		t.Errorf("open investigation reasons = %v, want investigation-open and path", open.Reasons)
	}
	if open.Reasons[0] != "investigation-open" {
		t.Errorf("reasons[0] = %q, want investigation-open first", open.Reasons[0])
	}
	if open.Verdict != "" {
		t.Errorf("investigation verdict = %q, want empty (never drifts)", open.Verdict)
	}

	closed := findEntry(t, scored, closedInv.ID)
	if closed.Score != scorePathTest {
		t.Errorf("terminal investigation score = %d, want %d (path only, no boost)", closed.Score, scorePathTest)
	}
	if slices.Contains(closed.Reasons, "investigation-open") {
		t.Errorf("terminal investigation reasons = %v, want no open boost", closed.Reasons)
	}
	// The active investigation, boosted, outranks the terminal one.
	if entryID(scored[0]) != openInv.ID {
		t.Errorf("top result = %s, want the active investigation %s", entryID(scored[0]), openInv.ID)
	}
}

func TestRelevantSurfacesPlans(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "internal/fold/fold.go", "package fold\n")

	// The plan being executed against the file under edit: the highest-value
	// surfacing, so it earns the executing boost above a plain path match.
	executing, _, err := c.CreatePlan(ctx, notes.PlanSpec{
		Title:   "fold rewrite",
		Body:    "## Context\n\nthe fold is slow\n",
		Status:  model.PlanApproved,
		Anchors: notes.AnchorSpec{Paths: []string{"internal/fold/fold.go"}},
	})
	if err != nil {
		t.Fatalf("CreatePlan executing: %v", err)
	}
	if _, err := c.StartPlan(ctx, executing.ID); err != nil {
		t.Fatalf("StartPlan: %v", err)
	}
	// A draft against the same path still surfaces, with no boost.
	draft, _, err := c.CreatePlan(ctx, notes.PlanSpec{
		Title:   "fold rewrite, take two",
		Body:    "## Context\n\na different approach\n",
		Anchors: notes.AnchorSpec{Paths: []string{"internal/fold/fold.go"}},
	})
	if err != nil {
		t.Fatalf("CreatePlan draft: %v", err)
	}

	scored := mustRelevant(t, c, dir, "internal/fold/fold.go", notes.RelevantFilter{})

	got := findEntry(t, scored, executing.ID)
	if got.Kind != model.KindPlan || got.Plan.Title != "fold rewrite" {
		t.Fatalf("executing entry = kind %q title %q, want plan/fold rewrite", got.Kind, got.Plan.Title)
	}
	if got.Score != scorePathTest+scoreOpenBoostTest {
		t.Errorf("executing plan score = %d, want %d (path + executing boost)", got.Score, scorePathTest+scoreOpenBoostTest)
	}
	if !slices.Equal(got.Reasons, []string{"plan-executing", "path"}) {
		t.Errorf("executing plan reasons = %v, want [plan-executing path]", got.Reasons)
	}
	// The trap: entryVerdict's note fallback would render a plan UNVERIFIED
	// forever, because a plan holds no VerifiedAt.
	if got.Verdict != "" {
		t.Errorf("plan verdict = %q, want empty (no freshness lifecycle)", got.Verdict)
	}

	drafted := findEntry(t, scored, draft.ID)
	if drafted.Score != scorePathTest {
		t.Errorf("draft plan score = %d, want %d (path only, no boost)", drafted.Score, scorePathTest)
	}
	if slices.Contains(drafted.Reasons, "plan-executing") {
		t.Errorf("draft plan reasons = %v, want no executing boost", drafted.Reasons)
	}
	if entryID(scored[0]) != executing.ID {
		t.Errorf("top result = %s, want the executing plan %s", entryID(scored[0]), executing.ID)
	}
}

// Score weights mirrored from relevant.go for the surfacing assertions.
const (
	scorePathTest      = 100
	scoreOpenBoostTest = 50
)

func TestRelevantAbsolutePathMatchesRelative(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "internal/auth/login.go", "v1\n")
	makeNote(t, c, "exact path", notes.AnchorSpec{Paths: []string{"internal/auth/login.go"}})
	makeNote(t, c, "dir", notes.AnchorSpec{Dirs: []string{"internal/auth"}})
	makeNote(t, c, "sibling", notes.AnchorSpec{Paths: []string{"internal/auth/logout.go"}})
	makeNote(t, c, "branch only", notes.AnchorSpec{Branches: []string{"main"}})

	link := filepath.Join(t.TempDir(), "linked-worktree")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	want := mustRelevant(t, c, dir, "internal/auth/login.go", notes.RelevantFilter{})
	for _, target := range []string{
		filepath.Join(dir, "internal/auth/login.go"),
		filepath.Join(link, "internal/auth/login.go"),
	} {
		got := mustRelevant(t, c, dir, target, notes.RelevantFilter{})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("relevant(%s) = %v, want the relative answer %v", target, scoredIDs(got), scoredIDs(want))
		}
	}

	outside := mustRelevant(t, c, dir, filepath.Join(t.TempDir(), "internal/auth/login.go"), notes.RelevantFilter{Attached: true})
	if len(outside) != 0 {
		t.Fatalf("a path outside the worktree matched anchors: %v", scoredIDs(outside))
	}
}

func TestRelevantCrossAuthorMatchesUnicodePathsUnderAnyQuotePath(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "base.go", "v1\n")
	gittest.Git(t, dir, "branch", "feat-base")
	commitFileAs(t, dir, relevantOther, "pkg/café.go", "theirs\n")
	id := makeNote(t, c, "café", notes.AnchorSpec{Paths: []string{"pkg/café.go"}})

	for _, quote := range []string{"true", "false"} {
		gittest.Git(t, dir, "config", "core.quotePath", quote)
		e := findEntry(t, mustRelevant(t, c, dir, "pkg/café.go", notes.RelevantFilter{Base: "feat-base"}), id)
		if !slices.Contains(e.Reasons, "cross-author") {
			t.Errorf("core.quotePath=%s: reasons = %v, want cross-author for a teammate-touched unicode path", quote, e.Reasons)
		}
	}
}

func TestRelevantFromAProjectSubdirectory(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "api/entry.go", "v1\n")
	id := makeNote(t, c, "entry", notes.AnchorSpec{Paths: []string{"api/entry.go"}})
	sub, err := notes.Open(filepath.Join(dir, "api"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })

	e := findEntry(t, mustRelevant(t, sub, dir, filepath.Join(dir, "api", "entry.go"), notes.RelevantFilter{}), id)
	if !slices.Contains(e.Reasons, "path") {
		t.Fatalf("reasons = %v, want path: the target is relative to the git root, not the working directory", e.Reasons)
	}
	e = findEntry(t, mustRelevant(t, sub, dir, filepath.Join(dir, "api", "entry.go"), notes.RelevantFilter{Attached: true, Worktree: true}), id)
	if e.Verdict != "" {
		t.Fatalf("verdict = %q, want fresh: the worktree drift check reads the anchor from the git root", e.Verdict)
	}
}

func TestRelevantCanonicalizesCaseOnACaseInsensitiveFilesystem(t *testing.T) {
	c, dir := newClient(t)
	commitFile(t, dir, "Pkg/Target.go", "v1\n")
	id := makeNote(t, c, "target", notes.AnchorSpec{Paths: []string{"Pkg/Target.go"}})
	folded := strings.ToLower(filepath.Join(dir, "Pkg", "Target.go"))
	if _, err := os.Stat(folded); err != nil {
		t.Skip("case-sensitive filesystem")
	}
	e := findEntry(t, mustRelevant(t, c, dir, folded, notes.RelevantFilter{}), id)
	if !slices.Contains(e.Reasons, "path") {
		t.Fatalf("relevant(%s) reasons = %v, want path under the entries' own casing", folded, e.Reasons)
	}
}

func TestRelevantKeepsADanglingSymlinksOwnPath(t *testing.T) {
	c, dir := newClient(t)
	if err := os.Symlink("missing.go", filepath.Join(dir, "broken.go")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, dir, "add", "broken.go")
	gittest.Git(t, dir, "commit", "-q", "-m", "a dangling link")
	id := makeNote(t, c, "broken link", notes.AnchorSpec{Paths: []string{"broken.go"}})
	e := findEntry(t, mustRelevant(t, c, dir, filepath.Join(dir, "broken.go"), notes.RelevantFilter{}), id)
	if !slices.Contains(e.Reasons, "path") {
		t.Fatalf("reasons = %v, want path: a symlink's own tracked path, never its target's", e.Reasons)
	}
}

func unverifiedRelevant(t *testing.T, dir string, create model.CreateOp, appended ...model.Op) model.EntityID {
	t.Helper()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	snapshot, err := s.Create(t.Context(), []model.Op{create})
	if err != nil {
		t.Fatalf("create %s: %v", create.CreateKind(), err)
	}
	if len(appended) > 0 {
		if _, err := s.Append(t.Context(), refs.For(create.CreateKind(), snapshot.EntityID()), appended); err != nil {
			t.Fatalf("append %s: %v", create.CreateKind(), err)
		}
	}
	return snapshot.EntityID()
}

func TestRelevantDetachedHead(t *testing.T) {
	c, dir := newClient(t)
	commitFileAs(t, dir, relevantMe, "x.go", "v1\n")
	commitFileAs(t, dir, relevantMe, "y.go", "v2\n")
	gittest.Git(t, dir, "checkout", "-q", "--detach", "HEAD")

	pathNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "path", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}}})
	branchNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "branch only", Anchors: []model.Anchor{{Kind: model.AnchorBranch, Value: "main"}}})

	scored, err := c.Relevant(t.Context(), "x.go", notes.RelevantFilter{})
	if err != nil {
		t.Fatalf("detached HEAD must not error: %v", err)
	}
	wantIDs := []model.EntityID{pathNote, branchNote}
	if !slices.Equal(scoredIDs(scored), wantIDs) {
		t.Fatalf("detached HEAD ids = %v, want %v", scoredIDs(scored), wantIDs)
	}
	pm := findEntry(t, scored, pathNote)
	if pm.Score != 100 || len(pm.Reasons) != 1 || pm.Reasons[0] != "path" {
		t.Fatalf("detached path note = score %d reasons %v, want 100 [path]", pm.Score, pm.Reasons)
	}
	bm := findEntry(t, scored, branchNote)
	if bm.Score != 40 || len(bm.Reasons) != 1 || bm.Reasons[0] != "branch" {
		t.Fatalf("detached branch note = score %d reasons %v, want 40 [branch] (main resolves on a detached-at-tip HEAD)", bm.Score, bm.Reasons)
	}
}

func TestRelevantAmbiguousHead(t *testing.T) {
	c, dir := newClient(t)
	gittest.Git(t, dir, "checkout", "-q", "-b", "wip")
	commitFileAs(t, dir, relevantMe, "x.go", "v1\n")
	gittest.Git(t, dir, "checkout", "-q", "--detach", "HEAD")
	commitFileAs(t, dir, relevantMe, "y.go", "v2\n")

	pathNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "path", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}}})
	branchNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "branch only", Anchors: []model.Anchor{{Kind: model.AnchorBranch, Value: "wip"}}})

	scored, err := c.Relevant(t.Context(), "x.go", notes.RelevantFilter{Base: "wip"})
	if err != nil {
		t.Fatalf("ambiguous HEAD must not error: %v", err)
	}
	wantIDs := []model.EntityID{pathNote, branchNote}
	if !slices.Equal(scoredIDs(scored), wantIDs) {
		t.Fatalf("ambiguous HEAD ids = %v, want %v", scoredIDs(scored), wantIDs)
	}
	pm := findEntry(t, scored, pathNote)
	if pm.Score != 100 || len(pm.Reasons) != 1 || pm.Reasons[0] != "path" {
		t.Fatalf("ambiguous path note = score %d reasons %v, want 100 [path]", pm.Score, pm.Reasons)
	}
	bm := findEntry(t, scored, branchNote)
	if bm.Score != 20 || len(bm.Reasons) != 1 || bm.Reasons[0] != "merged-branch" {
		t.Fatalf("ambiguous branch note = score %d reasons %v, want 20 [merged-branch] (no plain branch on an unresolvable HEAD)", bm.Score, bm.Reasons)
	}
}

func TestRelevantUnbornHead(t *testing.T) {
	c, dir := newClient(t)
	pathNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "path", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}}})
	branchNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "branch", Anchors: []model.Anchor{{Kind: model.AnchorBranch, Value: "main"}}})

	scored, err := c.Relevant(t.Context(), "x.go", notes.RelevantFilter{})
	if err != nil {
		t.Fatalf("unborn HEAD must not error: %v", err)
	}
	wantIDs := []model.EntityID{pathNote, branchNote}
	if !slices.Equal(scoredIDs(scored), wantIDs) {
		t.Fatalf("unborn HEAD ids = %v, want %v", scoredIDs(scored), wantIDs)
	}
	pm := findEntry(t, scored, pathNote)
	if pm.Score != 100 || len(pm.Reasons) != 1 || pm.Reasons[0] != "path" {
		t.Fatalf("unborn path note = score %d reasons %v, want 100 [path]", pm.Score, pm.Reasons)
	}
	bm := findEntry(t, scored, branchNote)
	if bm.Score != 40 || len(bm.Reasons) != 1 || bm.Reasons[0] != "branch" {
		t.Fatalf("unborn branch note = score %d reasons %v, want 40 [branch]", bm.Score, bm.Reasons)
	}
}

func TestRelevantMergedBranchRefDeleted(t *testing.T) {
	c, dir := newClient(t)
	commitFileAs(t, dir, relevantMe, "core/x.go", "v1\n")
	gittest.Git(t, dir, "branch", "feature")
	gittest.Git(t, dir, "checkout", "-q", "feature")
	commitFileAs(t, dir, relevantMe, "core/y.go", "v1\n")
	gittest.Git(t, dir, "checkout", "-q", "main")
	gittest.Git(t, dir, "merge", "-q", "--no-ff", "-m", "merge", "feature")
	gittest.Git(t, dir, "branch", "-D", "feature")

	unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "merged branch gone", Anchors: []model.Anchor{{Kind: model.AnchorBranch, Value: "feature"}}})
	scored, err := c.Relevant(t.Context(), "unrelated.go", notes.RelevantFilter{})
	if err != nil {
		t.Fatalf("deleted branch ref must skip, not error: %v", err)
	}
	if len(scored) != 0 {
		t.Fatalf("deleted branch ref surfaced %v, want none", scoredIDs(scored))
	}
}

func TestRelevantCrossAuthorExcludesSharedPath(t *testing.T) {
	c, dir := newClient(t)
	commitFileAs(t, dir, relevantMe, "base.go", "v1\n")
	gittest.Git(t, dir, "branch", "feat-base")
	commitFileAs(t, dir, relevantOther, "pkg/shared.go", "theirs\n")
	commitFileAs(t, dir, relevantMe, "pkg/shared.go", "mine too\n")

	sharedSib := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "shared sibling", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "pkg/shared.go"}}})
	scored, err := c.Relevant(t.Context(), "pkg/target.go", notes.RelevantFilter{Base: "feat-base"})
	if err != nil {
		t.Fatalf("Relevant: %v", err)
	}
	m := findEntry(t, scored, sharedSib)
	if m.Score != 15 {
		t.Fatalf("shared-path sibling score = %d, want 15 (no cross-author boost)", m.Score)
	}
	if len(m.Reasons) != 1 || m.Reasons[0] != "sibling" {
		t.Fatalf("shared-path sibling reasons = %v, want [sibling]", m.Reasons)
	}
}

func TestRelevantRanksDocs(t *testing.T) {
	c, dir := newClient(t)
	commitFileAs(t, dir, relevantMe, "internal/auth/login.go", "v1\n")

	pathNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "exact path", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "internal/auth/login.go"}}})
	dirDoc := unverifiedRelevant(t, dir, model.CreateDoc{Nonce: model.NewNonce(), Title: "auth handoff", When: "resuming the auth cutover", Anchors: []model.Anchor{{Kind: model.AnchorDir, Value: "internal/auth"}}})

	scored := mustRelevant(t, c, dir, "internal/auth/login.go", notes.RelevantFilter{})
	wantIDs := []model.EntityID{pathNote, dirDoc}
	if !slices.Equal(scoredIDs(scored), wantIDs) {
		t.Fatalf("ranked ids = %v, want %v (path note outranks dir doc)", scoredIDs(scored), wantIDs)
	}

	note := findEntry(t, scored, pathNote)
	if note.Kind != model.KindNote {
		t.Fatalf("note entry kind = %q, want %q", note.Kind, model.KindNote)
	}

	doc := findEntry(t, scored, dirDoc)
	if doc.Kind != model.KindDoc {
		t.Fatalf("doc entry kind = %q, want %q", doc.Kind, model.KindDoc)
	}
	if doc.Doc.When != "resuming the auth cutover" {
		t.Fatalf("doc when = %q, want the verbatim trigger", doc.Doc.When)
	}
	if doc.Score != 60 || len(doc.Reasons) != 1 || doc.Reasons[0] != "dir" {
		t.Fatalf("doc = score %d reasons %v, want 60 [dir]", doc.Score, doc.Reasons)
	}
}

func TestRelevantRanksLogs(t *testing.T) {
	c, dir := newClient(t)
	commitFileAs(t, dir, relevantMe, "internal/auth/login.go", "v1\n")

	pathNote := unverifiedRelevant(t, dir, model.CreateNote{Nonce: model.NewNonce(), Title: "exact path", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "internal/auth/login.go"}}})
	dirDoc := unverifiedRelevant(t, dir, model.CreateDoc{Nonce: model.NewNonce(), Title: "auth handoff", When: "resuming the auth cutover", Anchors: []model.Anchor{{Kind: model.AnchorDir, Value: "internal/auth"}}})
	dirLog := unverifiedRelevant(t, dir, model.CreateLog{Nonce: model.NewNonce(), Title: "auth rollout", Anchors: []model.Anchor{{Kind: model.AnchorDir, Value: "internal/auth"}}}, model.AppendEntry{Text: "flipped to 5%"})

	scored, err := c.Relevant(t.Context(), "internal/auth/login.go", notes.RelevantFilter{})
	if err != nil {
		t.Fatalf("Relevant: %v", err)
	}

	if got := scoredIDs(scored); len(got) != 3 || got[0] != pathNote {
		t.Fatalf("ranked ids = %v, want path note first then doc+log", got)
	}

	log := findEntry(t, scored, dirLog)
	if log.Kind != model.KindLog {
		t.Fatalf("log entry kind = %q, want %q", log.Kind, model.KindLog)
	}
	if log.Score != 60 || len(log.Reasons) != 1 || log.Reasons[0] != "dir" {
		t.Fatalf("log = score %d reasons %v, want 60 [dir]", log.Score, log.Reasons)
	}
	if v := findEntry(t, scored, dirLog).Verdict; v != "" {
		t.Fatalf("log verdict = %q, want empty (logs never drift)", v)
	}
	if v := findEntry(t, scored, dirDoc).Verdict; v != notes.VerdictUnverified {
		t.Fatalf("doc verdict = %q, want %q", v, notes.VerdictUnverified)
	}
}
