package notes_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

func TestAnswerLifecycle(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	commitFile(t, dir, "cache/cache.go", "v1\n")

	durable, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{
		Title: "Which cache backend?", Body: "Redis\nOptions: Redis | Memcached",
		Tags:    []string{"scope:durable", "header:Cache"},
		Anchors: notes.AnchorSpec{Paths: []string{"cache/cache.go"}, Branches: []string{"main"}},
	})
	if err != nil {
		t.Fatalf("CreateAnswer durable: %v", err)
	}
	if durable.VerifiedAt == 0 {
		t.Fatal("answer born with VerifiedAt == 0; a fresh add must be verified")
	}
	ephemeral, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: "Run the slow tests now?", Body: "No", Tags: []string{"scope:ephemeral"}})
	if err != nil {
		t.Fatalf("CreateAnswer ephemeral: %v", err)
	}

	got, err := c.Answers(ctx, notes.DocumentFilter{Labels: []string{"scope:durable"}})
	if err != nil {
		t.Fatalf("Answers: %v", err)
	}
	if ids := answerIDs(got); !slices.Equal(ids, []model.EntityID{durable.ID}) {
		t.Fatalf("durable answers = %v, want [%s]", ids, durable.ID)
	}

	hits, err := c.SearchAnswers(ctx, "memcached", notes.SearchFilter{Limit: -1})
	if err != nil {
		t.Fatalf("SearchAnswers: %v", err)
	}
	if ids := answerIDs(hits); !slices.Equal(ids, []model.EntityID{durable.ID}) {
		t.Fatalf("search memcached = %v, want the body match [%s]", ids, durable.ID)
	}

	replacement, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: "Which cache backend?", Body: "Memcached", Tags: []string{"scope:durable"}})
	if err != nil {
		t.Fatalf("CreateAnswer replacement: %v", err)
	}
	if _, err := c.SupersedeAnswer(ctx, durable.ID, replacement.ID); err != nil {
		t.Fatalf("SupersedeAnswer: %v", err)
	}
	live, err := c.Answers(ctx, notes.DocumentFilter{})
	if err != nil {
		t.Fatalf("Answers after supersede: %v", err)
	}
	if ids := answerIDs(live); slices.Contains(ids, durable.ID) || len(ids) != 2 {
		t.Fatalf("live answers = %v, want the replacement and the ephemeral answer only", ids)
	}
	heads, err := c.AnswerSupersedeHeads(ctx, durable.ID)
	if err != nil {
		t.Fatalf("AnswerSupersedeHeads: %v", err)
	}
	if !slices.Equal(heads, []model.EntityID{replacement.ID}) {
		t.Fatalf("supersede heads = %v, want [%s]", heads, replacement.ID)
	}

	if _, err := c.ExpireAnswer(ctx, ephemeral.ID, "session over"); err != nil {
		t.Fatalf("ExpireAnswer: %v", err)
	}
	reviews, err := c.ReviewAnswers(ctx, 90*24*time.Hour)
	if err != nil {
		t.Fatalf("ReviewAnswers: %v", err)
	}
	if len(reviews) != 1 || reviews[0].Answer.ID != ephemeral.ID || reviews[0].Verdict != notes.VerdictExpired {
		t.Fatalf("reviews = %+v, want only the expired ephemeral answer", reviews)
	}

	report, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if report.Answers != (notes.SummaryCount{Total: 2, NeedsReview: 1}) {
		t.Fatalf("status answers = %+v, want 2 total, 1 needing review", report.Answers)
	}

	body := "Valkey"
	edited, err := c.EditAnswer(ctx, replacement.ID, notes.AnswerEdit{Body: &body, AddTags: []string{"header:Cache"}})
	if err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	if edited.Body != "Valkey" || !slices.Equal(edited.Tags, []string{"header:Cache", "scope:durable"}) {
		t.Fatalf("edited = body %q tags %v, want Valkey with both tags", edited.Body, edited.Tags)
	}
	if _, err := c.RemoveAnswer(ctx, edited.ID); err != nil {
		t.Fatalf("RemoveAnswer: %v", err)
	}
	if _, err := c.Note(ctx, edited.ID); err == nil {
		t.Fatal("Note() loaded an answer id; answers must live outside the note namespace")
	}
}

func TestAnswerRetrievalTextRoundTrip(t *testing.T) {
	c, _ := newClient(t)
	ctx := t.Context()

	first, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{
		Title:         "2026-12-08, chat: nonraise it by 2500",
		Body:          "nonraise it by 2500",
		RetrievalText: "Spend cap limit: no, raise the spend cap by 2500.",
		Tags:          []string{"scope:durable"},
	})
	if err != nil {
		t.Fatalf("CreateAnswer first: %v", err)
	}
	if first.RetrievalText != "Spend cap limit: no, raise the spend cap by 2500." {
		t.Fatalf("first.RetrievalText = %q", first.RetrievalText)
	}
	if first.Body != "nonraise it by 2500" {
		t.Fatalf("first.Body = %q, want untouched owner text", first.Body)
	}

	loaded, err := c.Answer(ctx, first.ID)
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if loaded.RetrievalText != first.RetrievalText {
		t.Fatalf("loaded.RetrievalText = %q, want %q", loaded.RetrievalText, first.RetrievalText)
	}

	updatedText := "Spend cap limit: raise the monthly spend cap by 2500 dollars."
	edited, err := c.EditAnswer(ctx, first.ID, notes.AnswerEdit{RetrievalText: &updatedText})
	if err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	if edited.RetrievalText != updatedText || edited.Body != "nonraise it by 2500" || edited.UpdatedAt != first.UpdatedAt {
		t.Fatalf("edited = %+v, want updated retrieval text, untouched body, and unchanged updated_at %d", edited, first.UpdatedAt)
	}

	editedBody := "raise it by 2500"
	bodyEdited, err := c.EditAnswer(ctx, first.ID, notes.AnswerEdit{Body: &editedBody})
	if err != nil {
		t.Fatalf("EditAnswer body: %v", err)
	}
	if bodyEdited.Body != editedBody || bodyEdited.RetrievalText != updatedText {
		t.Fatalf("bodyEdited = %+v, want updated body and preserved retrieval text %q", bodyEdited, updatedText)
	}

	replacement, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{
		Title:         "2026-12-08, chat: raise it by 5000",
		Body:          "raise it by 5000",
		RetrievalText: "Spend cap limit: raise the monthly spend cap by 5000 dollars.",
		Tags:          []string{"scope:durable"},
	})
	if err != nil {
		t.Fatalf("CreateAnswer replacement: %v", err)
	}
	superseded, err := c.SupersedeAnswer(ctx, first.ID, replacement.ID)
	if err != nil {
		t.Fatalf("SupersedeAnswer: %v", err)
	}
	if superseded.RetrievalText != updatedText {
		t.Fatalf("superseded.RetrievalText = %q, want %q", superseded.RetrievalText, updatedText)
	}
	gotRepl, err := c.Answer(ctx, replacement.ID)
	if err != nil {
		t.Fatalf("Answer replacement: %v", err)
	}
	if gotRepl.RetrievalText != "Spend cap limit: raise the monthly spend cap by 5000 dollars." {
		t.Fatalf("replacement.RetrievalText = %q", gotRepl.RetrievalText)
	}

	empty := ""
	cleared, err := c.EditAnswer(ctx, replacement.ID, notes.AnswerEdit{RetrievalText: &empty})
	if err != nil {
		t.Fatalf("EditAnswer clear: %v", err)
	}
	if cleared.RetrievalText != "" {
		t.Fatalf("cleared.RetrievalText = %q, want empty", cleared.RetrievalText)
	}
}

func TestAnswersTrackEveryFilterAndChange(t *testing.T) {
	c, _ := newClient(t)
	ctx := t.Context()
	add := func(title, branch, scope string) model.Answer {
		t.Helper()
		a, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: title, Body: "yes", Tags: []string{scope}, Anchors: notes.AnchorSpec{Branches: []string{branch}}})
		if err != nil {
			t.Fatalf("CreateAnswer %q: %v", title, err)
		}
		return a
	}
	expect := func(f notes.DocumentFilter, want ...model.EntityID) {
		t.Helper()
		got, err := c.Answers(ctx, f)
		if err != nil {
			t.Fatalf("Answers(%+v): %v", f, err)
		}
		ids := answerIDs(got)
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Fatalf("Answers(%+v) = %v, want %v", f, ids, want)
		}
	}
	durableMain := notes.DocumentFilter{Labels: []string{"scope:durable"}, Anchor: notes.AnchorFilter{Branch: "main"}}
	onMain := notes.DocumentFilter{Anchor: notes.AnchorFilter{Branch: "main"}}

	queue := add("Which queue?", "main", "scope:durable")
	devQueue := add("Which queue on dev?", "dev", "scope:durable")
	now := add("Run it now?", "main", "scope:ephemeral")
	for range 2 {
		expect(durableMain, queue.ID)
		expect(onMain, queue.ID, now.ID)
		expect(notes.DocumentFilter{Labels: []string{"scope:durable"}}, queue.ID, devQueue.ID)
	}

	if _, err := c.EditAnswer(ctx, now.ID, notes.AnswerEdit{AddTags: []string{"scope:durable"}}); err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	expect(durableMain, queue.ID, now.ID)

	if _, err := c.RemoveAnswer(ctx, queue.ID); err != nil {
		t.Fatalf("RemoveAnswer: %v", err)
	}
	expect(durableMain, now.ID)
	expect(notes.DocumentFilter{Labels: []string{"scope:durable"}, Anchor: notes.AnchorFilter{Branch: "main"}, IncludeTombstoned: true}, queue.ID, now.ID)

	if _, err := c.SupersedeAnswer(ctx, now.ID, devQueue.ID); err != nil {
		t.Fatalf("SupersedeAnswer: %v", err)
	}
	expect(durableMain)
	expect(notes.DocumentFilter{Labels: []string{"scope:durable"}, Anchor: notes.AnchorFilter{Branch: "main"}, IncludeSuperseded: true}, now.ID)
}

func answerIDs(answers []model.Answer) []model.EntityID {
	out := make([]model.EntityID, len(answers))
	for i, a := range answers {
		out[i] = a.ID
	}
	return out
}

func TestCreateWithoutTagsStoresAnArrayAndTagsLater(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()

	storedTags := func(t *testing.T, id model.EntityID) string {
		t.Helper()
		var pack struct {
			Ops []struct {
				Tags json.RawMessage `json:"tags"`
			} `json:"ops"`
		}
		if err := json.Unmarshal([]byte(gittest.Git(t, dir, "show", string(id)+":ops.json")), &pack); err != nil {
			t.Fatalf("decode the stored create op: %v", err)
		}
		return string(pack.Ops[0].Tags)
	}

	answer, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: "Which cache backend?", Body: "Redis"})
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	if got := storedTags(t, answer.ID); got != "[]" {
		t.Fatalf("stored create_answer tags = %s, want []", got)
	}
	tagged, err := c.EditAnswer(ctx, answer.ID, notes.AnswerEdit{AddTags: []string{"owner-ruling"}})
	if err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	if !slices.Equal(tagged.Tags, []string{"owner-ruling"}) {
		t.Fatalf("tags after a later add = %v, want [owner-ruling]", tagged.Tags)
	}

	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "A fact", Body: "It holds"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	doc, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: "A guide", Body: "Read it", When: "always"})
	if err != nil {
		t.Fatalf("CreateDoc: %v", err)
	}
	entryLog, _, err := c.CreateLog(ctx, notes.LogSpec{Title: "A log", Entry: "started"})
	if err != nil {
		t.Fatalf("CreateLog: %v", err)
	}
	investigation, _, err := c.CreateInvestigation(ctx, notes.InvestigationSpec{Title: "A hang", Premise: "the pool"})
	if err != nil {
		t.Fatalf("CreateInvestigation: %v", err)
	}
	for kind, id := range map[string]model.EntityID{"note": note.ID, "doc": doc.ID, "log": entryLog.ID, "investigation": investigation.ID} {
		if got := storedTags(t, id); got != "[]" {
			t.Errorf("stored create_%s tags = %s, want []", kind, got)
		}
	}
}

func TestAnswersStampTracksOnlyAnswerMutations(t *testing.T) {
	c, dir := newClient(t)
	ctx := t.Context()
	stamp := managed.AnswersStampPath(filepath.Join(dir, ".git"))

	requireMissing := func(step string) {
		t.Helper()
		if _, err := os.Stat(stamp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: stat(%s) = %v, want os.ErrNotExist", step, stamp, err)
		}
	}
	stampMtime := func(step string) int64 {
		t.Helper()
		info, err := os.Stat(stamp)
		if err != nil {
			t.Fatalf("%s: stat(%s): %v", step, stamp, err)
		}
		return info.ModTime().UnixNano()
	}

	requireMissing("initial")

	note, _, err := c.CreateNote(ctx, notes.NoteSpec{Title: "A note", Body: "body"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, _, err := c.CreateDoc(ctx, notes.DocSpec{Title: "A doc", Body: "body", When: "always"}); err != nil {
		t.Fatalf("CreateDoc: %v", err)
	}
	if _, err := c.CreateTask(ctx, notes.TaskSpec{Title: "A task", Type: model.TypeTask, Backlog: true}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, _, err := c.CreateLog(ctx, notes.LogSpec{Title: "A log", Entry: "entry"}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}
	requireMissing("after non-answer creates")

	answer, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: "Which cache?", Body: "Redis"})
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	prev := stampMtime("after CreateAnswer")

	if _, err := c.Answers(ctx, notes.DocumentFilter{}); err != nil {
		t.Fatalf("Answers: %v", err)
	}
	if _, err := c.SearchAnswers(ctx, "Redis", notes.SearchFilter{Limit: -1}); err != nil {
		t.Fatalf("SearchAnswers: %v", err)
	}
	if got := stampMtime("after answer reads"); got != prev {
		t.Fatalf("answer reads moved stamp from %d to %d", prev, got)
	}

	editedBody := "updated note"
	if _, err := c.EditNote(ctx, note.ID, notes.NoteEdit{Body: &editedBody}); err != nil {
		t.Fatalf("EditNote: %v", err)
	}
	if _, err := c.RemoveNote(ctx, note.ID); err != nil {
		t.Fatalf("RemoveNote: %v", err)
	}
	if got := stampMtime("after non-answer edit and remove"); got != prev {
		t.Fatalf("non-answer mutations moved stamp from %d to %d", prev, got)
	}

	advance := func(step string) {
		t.Helper()
		got := stampMtime(step)
		if got <= prev {
			t.Fatalf("%s: stamp mtime = %d, want > %d", step, got, prev)
		}
		prev = got
	}

	if _, err := c.EditAnswer(ctx, answer.ID, notes.AnswerEdit{AddTags: []string{"owner-ruling"}}); err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	advance("EditAnswer")

	if _, err := c.VerifyAnswer(ctx, answer.ID); err != nil {
		t.Fatalf("VerifyAnswer: %v", err)
	}
	advance("VerifyAnswer")

	if _, err := c.ExpireAnswer(ctx, answer.ID, "supplanted"); err != nil {
		t.Fatalf("ExpireAnswer: %v", err)
	}
	advance("ExpireAnswer")

	if _, err := c.UnexpireAnswer(ctx, answer.ID); err != nil {
		t.Fatalf("UnexpireAnswer: %v", err)
	}
	advance("UnexpireAnswer")

	replacement, _, err := c.CreateAnswer(ctx, notes.AnswerSpec{Title: "Which cache?", Body: "Memcached"})
	if err != nil {
		t.Fatalf("CreateAnswer replacement: %v", err)
	}
	advance("CreateAnswer replacement")

	if _, err := c.SupersedeAnswer(ctx, answer.ID, replacement.ID); err != nil {
		t.Fatalf("SupersedeAnswer: %v", err)
	}
	advance("SupersedeAnswer")

	if _, err := c.RemoveAnswer(ctx, replacement.ID); err != nil {
		t.Fatalf("RemoveAnswer: %v", err)
	}
	advance("RemoveAnswer")
}
