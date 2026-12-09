package notes_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

// commitFile writes path with content in dir and commits it, returning the new
// HEAD sha.
func commitFile(t *testing.T, dir, path, content string) model.SHA {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "commit "+path)
	return model.SHA(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

func TestCreateNoteBornVerified(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	head := commitFile(t, dir, "a.go", "v1\n")

	note, reused, err := c.CreateNote(ctx, notes.NoteSpec{Title: "born", Body: "b", Anchors: notes.AnchorSpec{Paths: []string{"a.go"}}})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if reused {
		t.Fatal("first CreateNote reported reused")
	}
	if note.VerifiedAt == 0 {
		t.Fatal("note born with VerifiedAt == 0; a fresh add must be verified")
	}
	if note.VerifiedCommit != head {
		t.Errorf("VerifiedCommit = %q, want %q", note.VerifiedCommit, head)
	}
	if len(note.Witness) != 1 || note.Witness[0].Anchor.Value != "a.go" {
		t.Fatalf("witness = %+v, want one witness on a.go", note.Witness)
	}
	verdict, err := c.NoteVerdict(ctx, note, 90*24*time.Hour, false)
	if err != nil {
		t.Fatalf("NoteVerdict: %v", err)
	}
	if verdict != "" {
		t.Errorf("fresh born-verified note verdict = %q, want empty", verdict)
	}
}

func TestCreateNoteReVerifyOnDedupe(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")

	first, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "dup", Body: "b", Anchors: notes.AnchorSpec{Paths: []string{"a.go"}}})
	if err != nil {
		t.Fatalf("first CreateNote: %v", err)
	}
	head2 := commitFile(t, dir, "a.go", "v2\n")

	again, reused, err := c.CreateNote(ctx, notes.NoteSpec{Title: "dup", Body: "b", Anchors: notes.AnchorSpec{Paths: []string{"a.go"}}})
	if err != nil {
		t.Fatalf("second CreateNote: %v", err)
	}
	if !reused || again.ID != first.ID {
		t.Fatalf("second CreateNote = reused %v id %s, want reused onto %s", reused, again.ID, first.ID)
	}
	// The dedupe survivor is re-verified against the new HEAD, refreshing its
	// witness and verified_commit rather than keeping first's stale witness.
	if again.VerifiedCommit != head2 {
		t.Errorf("re-verified VerifiedCommit = %q, want %q", again.VerifiedCommit, head2)
	}
	blob := model.SHA(gittest.Git(t, dir, "rev-parse", "HEAD:a.go"))
	if len(again.Witness) != 1 || again.Witness[0].OID != blob {
		t.Fatalf("re-verified witness = %+v, want oid %s", again.Witness, blob)
	}
}

func TestEditNoteMaskAndEmpty(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "old", Body: "b", Tags: []string{"keep", "drop"}})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}

	if _, err := c.EditNote(ctx, note.ID, notes.NoteEdit{}); !errors.Is(err, notes.ErrEmptyEdit) {
		t.Fatalf("empty edit = %v, want ErrEmptyEdit", err)
	}

	title, body := "new", "nb"
	edited, err := c.EditNote(ctx, note.ID, notes.NoteEdit{
		Title:      &title,
		Body:       &body,
		AddTags:    []string{"added"},
		RemoveTags: []string{"drop"},
		AddAnchors: notes.AnchorSpec{Paths: []string{"a.go"}},
	})
	if err != nil {
		t.Fatalf("EditNote: %v", err)
	}
	if edited.Title != "new" || edited.Body != "nb" {
		t.Errorf("edited title/body = %q/%q, want new/nb", edited.Title, edited.Body)
	}
	if !hasTag(edited.Tags, "keep") || !hasTag(edited.Tags, "added") || hasTag(edited.Tags, "drop") {
		t.Errorf("tags = %v, want keep+added, no drop", edited.Tags)
	}
	if !hasAnchorValue(edited.Anchors, model.AnchorPath, "a.go") {
		t.Errorf("anchors = %+v, want a.go path anchor", edited.Anchors)
	}
}

func TestEditNoteRemoveAnchorsVerbatim(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	head := commitFile(t, dir, "a.go", "v1\n")
	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "anchored", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	// AddAnchors resolves the revision to a full sha before storing.
	withCommit, err := c.EditNote(ctx, note.ID, notes.NoteEdit{AddAnchors: notes.AnchorSpec{Commits: []string{"HEAD"}}})
	if err != nil {
		t.Fatalf("EditNote add commit anchor: %v", err)
	}
	if !hasAnchorValue(withCommit.Anchors, model.AnchorCommit, string(head)) {
		t.Fatalf("anchors = %+v, want resolved commit %s", withCommit.Anchors, head)
	}

	// RemoveAnchors is matched verbatim: "HEAD" does not match the stored full
	// sha, so the anchor survives.
	kept, err := c.EditNote(ctx, note.ID, notes.NoteEdit{RemoveAnchors: notes.AnchorSpec{Commits: []string{"HEAD"}}})
	if err != nil {
		t.Fatalf("EditNote verbatim remove: %v", err)
	}
	if !hasAnchorValue(kept.Anchors, model.AnchorCommit, string(head)) {
		t.Fatal("verbatim RemoveAnchors resolved \"HEAD\" and removed the full-sha anchor")
	}

	// Removing the full sha verbatim drops it.
	dropped, err := c.EditNote(ctx, note.ID, notes.NoteEdit{RemoveAnchors: notes.AnchorSpec{Commits: []string{string(head)}}})
	if err != nil {
		t.Fatalf("EditNote remove full sha: %v", err)
	}
	if hasAnchorValue(dropped.Anchors, model.AnchorCommit, string(head)) {
		t.Errorf("anchors = %+v, want the commit anchor removed", dropped.Anchors)
	}
}

func TestNoteVerdictDriftAndWorktree(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "drift", Body: "b", Anchors: notes.AnchorSpec{Paths: []string{"a.go"}}})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	big := 90 * 24 * time.Hour

	// A commit that moves HEAD's blob off the witness drifts the note.
	commitFile(t, dir, "a.go", "v2\n")
	v, err := c.NoteVerdict(ctx, note, big, false)
	if err != nil {
		t.Fatalf("NoteVerdict committed drift: %v", err)
	}
	if v != notes.VerdictDrifted {
		t.Errorf("verdict = %q, want DRIFTED after the anchored file changed", v)
	}

	// Re-verify against the new HEAD, then dirty the worktree only.
	reverified, err := c.VerifyNote(ctx, note.ID)
	if err != nil {
		t.Fatalf("VerifyNote: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("v3-uncommitted\n"), 0o600); err != nil {
		t.Fatalf("dirty worktree: %v", err)
	}
	committed, err := c.NoteVerdict(ctx, reverified, big, false)
	if err != nil {
		t.Fatalf("NoteVerdict worktree=false: %v", err)
	}
	if committed != "" {
		t.Errorf("verdict (committed view) = %q, want fresh; the edit is uncommitted", committed)
	}
	work, err := c.NoteVerdict(ctx, reverified, big, true)
	if err != nil {
		t.Fatalf("NoteVerdict worktree=true: %v", err)
	}
	if work != notes.VerdictDrifted {
		t.Errorf("verdict (worktree view) = %q, want DRIFTED against the dirty file", work)
	}
}

func TestReviewNotesVerdicts(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")

	stale, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "stale-note", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote stale: %v", err)
	}
	expired, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "expired-note", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote expired: %v", err)
	}
	if _, err := c.ExpireNote(ctx, expired.ID, "outdated"); err != nil {
		t.Fatalf("ExpireNote: %v", err)
	}

	// A negative threshold forces every verified note past staleness.
	got, err := c.ReviewNotes(ctx, -time.Hour)
	if err != nil {
		t.Fatalf("ReviewNotes: %v", err)
	}
	verdicts := reviewVerdicts(got)
	if verdicts[expired.ID] != notes.VerdictExpired {
		t.Errorf("expired note verdict = %q, want EXPIRED", verdicts[expired.ID])
	}
	if verdicts[stale.ID] != notes.VerdictStale {
		t.Errorf("stale note verdict = %q, want STALE", verdicts[stale.ID])
	}
}

func TestReviewNotesDangling(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	old, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "old", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote old: %v", err)
	}
	repl, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "replacement", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote repl: %v", err)
	}
	if _, err := c.SupersedeNote(ctx, old.ID, repl.ID); err != nil {
		t.Fatalf("SupersedeNote: %v", err)
	}
	// A live supersede target is not dangling.
	for _, r := range mustReview(t, c) {
		if r.Note.ID == old.ID {
			t.Fatalf("superseded note flagged with a live target: %q", r.Verdict)
		}
	}
	// Tombstoning the target dangles the edge.
	if _, err := c.RemoveNote(ctx, repl.ID); err != nil {
		t.Fatalf("RemoveNote: %v", err)
	}
	if reviewVerdicts(mustReview(t, c))[old.ID] != notes.VerdictDangling {
		t.Errorf("verdict = %q, want DANGLING after the target was tombstoned", reviewVerdicts(mustReview(t, c))[old.ID])
	}
}

func TestSupersedeValidatesTarget(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	old, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "old", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := c.SupersedeNote(ctx, old.ID, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"); err == nil {
		t.Fatal("SupersedeNote onto a nonexistent target succeeded, want an error")
	}
	reloaded, err := c.Note(ctx, old.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.SupersededBy) != 0 {
		t.Errorf("SupersededBy = %v after a failed supersede, want none (no mutation)", reloaded.SupersededBy)
	}
}

func TestSupersedeRejectsSelf(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "note", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	doc, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: "doc", Body: "b", When: "w"})
	if err != nil {
		t.Fatalf("CreateDoc: %v", err)
	}
	answer, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: "question?", Body: "yes"})
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	plan, _, err := c.CreatePlan(ctx, notes.PlanSpec{Title: "plan", Body: "## Context\n\nx\n"})
	if err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	inv, _, err := c.CreateInvestigation(ctx, notes.InvestigationSpec{Title: "inv", Premise: "p"})
	if err != nil {
		t.Fatalf("CreateInvestigation: %v", err)
	}
	for name, supersede := range map[string]func() error{
		"note": func() error {
			_, err := c.SupersedeNote(ctx, note.ID, note.ID)
			return err
		},
		"doc": func() error {
			_, err := c.SupersedeDoc(ctx, doc.ID, doc.ID)
			return err
		},
		"answer": func() error {
			_, err := c.SupersedeAnswer(ctx, answer.ID, answer.ID)
			return err
		},
		"plan": func() error {
			_, err := c.SupersedePlan(ctx, plan.ID, plan.ID)
			return err
		},
		"investigation": func() error {
			_, err := c.SupersedeInvestigation(ctx, inv.ID, inv.ID)
			return err
		},
	} {
		if err := supersede(); !errors.Is(err, notes.ErrSelfSupersede) {
			t.Errorf("%s supersede by itself err = %v, want ErrSelfSupersede", name, err)
		}
	}
	reloaded, err := c.Answer(ctx, answer.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.SupersededBy) != 0 {
		t.Errorf("SupersededBy = %v after a rejected self-supersede, want none", reloaded.SupersededBy)
	}
}

func TestSearchAndFilterNotes(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	titleHit, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "widget design", Body: "x", Tags: []string{"design"}})
	if err != nil {
		t.Fatalf("CreateNote titleHit: %v", err)
	}
	bodyHit, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "unrelated", Body: "the widget broke"})
	if err != nil {
		t.Fatalf("CreateNote bodyHit: %v", err)
	}
	if _, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "nothing here", Body: "nope"}); err != nil {
		t.Fatalf("CreateNote miss: %v", err)
	}

	ranked, err := c.SearchNotes(ctx, "widget", notes.SearchFilter{Limit: 20})
	if err != nil {
		t.Fatalf("SearchNotes: %v", err)
	}
	if len(ranked) != 2 || ranked[0].ID != titleHit.ID || ranked[1].ID != bodyHit.ID {
		t.Fatalf("ranked = %v, want title-tier before body-tier", noteIDs(ranked))
	}

	labelled, err := c.SearchNotes(ctx, "widget", notes.SearchFilter{Labels: []string{"design"}, Limit: 20})
	if err != nil {
		t.Fatalf("SearchNotes labelled: %v", err)
	}
	if len(labelled) != 1 || labelled[0].ID != titleHit.ID {
		t.Fatalf("labelled search = %v, want only the design note", noteIDs(labelled))
	}

	byTag, err := c.Notes(ctx, notes.DocumentFilter{Labels: []string{"design"}})
	if err != nil {
		t.Fatalf("Notes filter: %v", err)
	}
	if len(byTag) != 1 || byTag[0].ID != titleHit.ID {
		t.Fatalf("Notes label filter = %v, want only the design note", noteIDs(byTag))
	}
}

func TestExpireNoteRoundTrip(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "a.go", "v1\n")
	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "e", Body: "b"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	expired, err := c.ExpireNote(ctx, note.ID, "outdated")
	if err != nil {
		t.Fatalf("ExpireNote: %v", err)
	}
	if expired.StaleAt == 0 || expired.StaleReason != "outdated" {
		t.Errorf("expired = StaleAt %d reason %q, want set", expired.StaleAt, expired.StaleReason)
	}
	cleared, err := c.UnexpireNote(ctx, note.ID)
	if err != nil {
		t.Fatalf("UnexpireNote: %v", err)
	}
	if cleared.StaleAt != 0 {
		t.Errorf("StaleAt = %d after unexpire, want 0", cleared.StaleAt)
	}
}

func mustReview(t *testing.T, c *notes.Client) []notes.NoteReview {
	t.Helper()
	got, err := c.ReviewNotes(t.Context(), 90*24*time.Hour)
	if err != nil {
		t.Fatalf("ReviewNotes: %v", err)
	}
	return got
}

func reviewVerdicts(rs []notes.NoteReview) map[model.EntityID]notes.Verdict {
	m := make(map[model.EntityID]notes.Verdict, len(rs))
	for _, r := range rs {
		m[r.Note.ID] = r.Verdict
	}
	return m
}

func noteIDs(ns []model.Note) []model.EntityID {
	out := make([]model.EntityID, len(ns))
	for i, n := range ns {
		out[i] = n.ID
	}
	return out
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func hasAnchorValue(anchors []model.Anchor, kind model.AnchorKind, value string) bool {
	for _, a := range anchors {
		if a.Kind == kind && a.Value == value {
			return true
		}
	}
	return false
}

// TestNoteSupersedeHeads walks one fixture graph holding every chain shape the
// supersede edge can take: a slice-valued edge means branches can diverge and
// reconverge, and nothing forbids a cycle or a tombstoned target.
func TestNoteSupersedeHeads(t *testing.T) {
	c, _ := newClient(t)
	ctx := t.Context()
	mk := func(title string) model.EntityID {
		t.Helper()
		n, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: title, Body: "b"})
		if err != nil {
			t.Fatalf("CreateNote(%q): %v", title, err)
		}
		return n.ID
	}
	link := func(id, by model.EntityID) {
		t.Helper()
		if _, err := c.SupersedeNote(ctx, id, by); err != nil {
			t.Fatalf("SupersedeNote(%s, %s): %v", id, by, err)
		}
	}

	l1, l2, l3 := mk("l1"), mk("l2"), mk("l3")
	v1, v2a, v2b, v3 := mk("v1"), mk("v2a"), mk("v2b"), mk("v3")
	d1, d2, d3 := mk("d1"), mk("d2"), mk("d3")
	y1, y2 := mk("y1"), mk("y2")
	g1, g2 := mk("g1"), mk("g2")
	live := mk("live")

	link(l1, l2)
	link(l2, l3)
	link(v1, v2a)
	link(v1, v2b)
	link(v2a, v3)
	link(v2b, v3)
	link(d1, d2)
	link(d1, d3)
	link(y1, y2)
	link(y2, y1)
	link(g1, g2)
	if _, err := c.RemoveNote(ctx, g2); err != nil {
		t.Fatalf("RemoveNote(%s): %v", g2, err)
	}

	diverged := []model.EntityID{d2, d3}
	slices.Sort(diverged)
	for _, tc := range []struct {
		name string
		from model.EntityID
		want []model.EntityID
	}{
		{"linear chain resolves to the tail", l1, []model.EntityID{l3}},
		{"mid-chain resolves to the same tail", l2, []model.EntityID{l3}},
		{"converging branches yield one head", v1, []model.EntityID{v3}},
		{"diverging branches yield both heads", d1, diverged},
		{"two-note cycle terminates headless", y1, nil},
		{"tombstoned target dangles headless", g1, nil},
		{"unsuperseded note has no head", live, nil},
		{"unknown id has no head", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.NoteSupersedeHeads(ctx, tc.from)
			if err != nil {
				t.Fatalf("NoteSupersedeHeads: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("NoteSupersedeHeads(%s) = %v, want %v", tc.from, got, tc.want)
			}
		})
	}
}

// TestDocSupersedeHeads pins the doc lane onto the same resolver: the chain is
// only walkable because the listing includes superseded docs.
func TestDocSupersedeHeads(t *testing.T) {
	c, _ := newClient(t)
	ctx := t.Context()
	mk := func(title string) model.EntityID {
		t.Helper()
		d, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: title, Body: "b", When: "always"})
		if err != nil {
			t.Fatalf("CreateDoc(%q): %v", title, err)
		}
		return d.ID
	}
	link := func(id, by model.EntityID) {
		t.Helper()
		if _, err := c.SupersedeDoc(ctx, id, by); err != nil {
			t.Fatalf("SupersedeDoc(%s, %s): %v", id, by, err)
		}
	}

	l1, l2, l3 := mk("l1"), mk("l2"), mk("l3")
	y1, y2 := mk("y1"), mk("y2")
	link(l1, l2)
	link(l2, l3)
	link(y1, y2)
	link(y2, y1)

	for _, tc := range []struct {
		name string
		from model.EntityID
		want []model.EntityID
	}{
		{"linear chain resolves to the tail", l1, []model.EntityID{l3}},
		{"two-doc cycle terminates headless", y1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.DocSupersedeHeads(ctx, tc.from)
			if err != nil {
				t.Fatalf("DocSupersedeHeads: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("DocSupersedeHeads(%s) = %v, want %v", tc.from, got, tc.want)
			}
		})
	}
}

func TestDocSupersessionMatchesIndividualRelationships(t *testing.T) {
	c, _ := newClient(t)
	ctx := t.Context()
	mk := func(title string) model.EntityID {
		t.Helper()
		doc, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: title, Body: "body", When: "always"})
		if err != nil {
			t.Fatalf("CreateDoc(%q): %v", title, err)
		}
		return doc.ID
	}
	a, b, d, e, cycle, gone := mk("a"), mk("b"), mk("d"), mk("e"), mk("cycle"), mk("gone")
	for _, edge := range [][2]model.EntityID{{a, b}, {a, d}, {b, e}, {d, e}, {gone, e}} {
		if _, err := c.SupersedeDoc(ctx, edge[0], edge[1]); err != nil {
			t.Fatalf("SupersedeDoc(%s, %s): %v", edge[0], edge[1], err)
		}
	}
	if _, err := c.SupersedeDoc(ctx, e, cycle); err != nil {
		t.Fatalf("SupersedeDoc tail: %v", err)
	}
	if _, err := c.SupersedeDoc(ctx, cycle, e); err != nil {
		t.Fatalf("SupersedeDoc cycle: %v", err)
	}
	if _, err := c.RemoveDoc(ctx, gone); err != nil {
		t.Fatalf("RemoveDoc: %v", err)
	}
	for _, id := range []model.EntityID{a, b, d, e, cycle, gone, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"} {
		incoming, err := c.DocSuperseders(ctx, id)
		if err != nil {
			t.Fatalf("DocSuperseders(%s): %v", id, err)
		}
		heads, err := c.DocSupersedeHeads(ctx, id)
		if err != nil {
			t.Fatalf("DocSupersedeHeads(%s): %v", id, err)
		}
		gotIncoming, gotHeads, err := c.DocSupersession(ctx, id)
		if err != nil || !slices.Equal(gotIncoming, incoming) || !slices.Equal(gotHeads, heads) || (gotIncoming == nil) != (incoming == nil) || (gotHeads == nil) != (heads == nil) {
			t.Fatalf("DocSupersession(%s) = %v, %v, %v; want %v, %v", id, gotIncoming, gotHeads, err, incoming, heads)
		}
	}
}

// TestSearchDocsMatchesWhenTrigger pins the When trigger as searchable body
// text: the field a reader selects a doc on was invisible to search, so a query
// naming the moment ("resuming the auth cutover") found nothing.
func TestSearchDocsMatchesWhenTrigger(t *testing.T) {
	c, _ := newClient(t)
	ctx := t.Context()

	byWhen, _, err := c.CreateDoc(ctx, notes.DocSpec{
		Title: "Token refresh loop",
		Body:  "how the gateway verifies",
		When:  "resuming the auth cutover",
	})
	if err != nil {
		t.Fatalf("CreateDoc byWhen: %v", err)
	}
	if _, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: "Unrelated", Body: "nope", When: "never"}); err != nil {
		t.Fatalf("CreateDoc miss: %v", err)
	}

	got, err := c.SearchDocs(ctx, "auth cutover", notes.SearchFilter{Limit: -1})
	if err != nil {
		t.Fatalf("SearchDocs: %v", err)
	}
	if len(got) != 1 || got[0].ID != byWhen.ID {
		t.Fatalf("SearchDocs(auth cutover) = %v, want just %s", docIDs(got), byWhen.ID)
	}
}

// docIDs projects a doc slice onto its ids.
func docIDs(ds []model.Doc) []model.EntityID {
	ids := make([]model.EntityID, len(ds))
	for i, d := range ds {
		ids[i] = d.ID
	}
	return ids
}

// TestVerdictPrecedenceAgainstUnbornHead pins the verdicts that never reach a
// drift check, for notes and docs alike, in a repository whose HEAD is unborn:
// EXPIRED outranks everything, a never-verified entity is UNVERIFIED, and a
// verified one is fresh or STALE by its age alone.
func TestVerdictPrecedenceAgainstUnbornHead(t *testing.T) {
	c, _ := newClient(t)
	now := time.Now()
	cases := []struct {
		name       string
		verifiedAt time.Time
		staleAt    time.Time
		want       notes.Verdict
	}{
		{name: "out-of-date flag is EXPIRED", verifiedAt: now, staleAt: now, want: notes.VerdictExpired},
		{name: "never verified is UNVERIFIED", want: notes.VerdictUnverified},
		{name: "verified within threshold is fresh", verifiedAt: now.Add(-time.Minute), want: ""},
		{name: "verified past threshold is STALE", verifiedAt: now.Add(-2 * time.Hour), want: notes.VerdictStale},
	}
	unix := func(at time.Time) int64 {
		if at.IsZero() {
			return 0
		}
		return at.Unix()
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			note := model.Note{VerifiedAt: unix(tc.verifiedAt), StaleAt: unix(tc.staleAt)}
			got, err := c.NoteVerdict(t.Context(), note, time.Hour, false)
			if err != nil {
				t.Fatalf("NoteVerdict: %v", err)
			}
			if got != tc.want {
				t.Errorf("NoteVerdict = %q, want %q", got, tc.want)
			}
			got, err = c.DocVerdict(t.Context(), model.Doc{VerifiedAt: note.VerifiedAt, StaleAt: note.StaleAt}, time.Hour, false)
			if err != nil {
				t.Fatalf("DocVerdict: %v", err)
			}
			if got != tc.want {
				t.Errorf("DocVerdict = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestVerdictDirAnchorDrift witnesses a directory anchor as its tree oid on a
// note and a doc, then changes a file under it and finally deletes it: the
// unchanged subtree is fresh, and either change drifts both.
func TestVerdictDirAnchorDrift(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "internal/auth/login.go", "v1\n")
	onDir := notes.AnchorSpec{Dirs: []string{"internal/auth"}}
	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "dir note", Body: "b", Anchors: onDir})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	doc, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: "dir doc", Body: "b", Anchors: onDir})
	if err != nil {
		t.Fatalf("CreateDoc: %v", err)
	}
	tree := model.SHA(gittest.Git(t, dir, "rev-parse", "HEAD:internal/auth"))
	for _, w := range [][]model.AnchorWitness{note.Witness, doc.Witness} {
		if len(w) != 1 || w[0].Anchor.Kind != model.AnchorDir || w[0].OID != tree {
			t.Fatalf("witness = %+v, want one dir witness at tree %s", w, tree)
		}
	}

	steps := []struct {
		name   string
		change func()
		want   notes.Verdict
	}{
		{name: "unchanged subtree", change: func() {}, want: ""},
		{name: "a file under the directory changed", change: func() { commitFile(t, dir, "internal/auth/login.go", "v2\n") }, want: notes.VerdictDrifted},
		{name: "the directory deleted", change: func() {
			gittest.Git(t, dir, "rm", "-q", "-r", "internal/auth")
			gittest.Git(t, dir, "commit", "-q", "-m", "remove internal/auth")
		}, want: notes.VerdictDrifted},
	}
	for _, step := range steps {
		step.change()
		noteVerdict, err := c.NoteVerdict(ctx, note, time.Hour, false)
		if err != nil {
			t.Fatalf("%s: NoteVerdict: %v", step.name, err)
		}
		docVerdict, err := c.DocVerdict(ctx, doc, time.Hour, false)
		if err != nil {
			t.Fatalf("%s: DocVerdict: %v", step.name, err)
		}
		if noteVerdict != step.want || docVerdict != step.want {
			t.Errorf("%s: note %q, doc %q; want %q", step.name, noteVerdict, docVerdict, step.want)
		}
	}
}
