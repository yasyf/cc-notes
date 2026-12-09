package fold_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/yasyf/cc-notes/internal/fold"
	"github.com/yasyf/cc-notes/model"
)

func TestFoldNote(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateNote{
			Nonce:   "n",
			Title:   "T",
			Body:    "B",
			Tags:    []string{"beta", "alpha"},
			Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2,
			model.SetTitle{Title: "T2"},
			model.AddTag{Tag: "gamma"},
			model.RemoveTag{Tag: "alpha"},
			model.AddAnchor{Anchor: model.Anchor{Kind: model.AnchorCommit, Value: "deadbeef"}},
		),
		mk("ccc", []string{"bbb"}, "carol", 300, 3,
			model.SetBody{Body: "B2"},
			model.RemoveAnchor{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "x.go"}},
		),
	}
	want := model.Note{
		ID:           "aaa",
		Title:        "T2",
		Body:         "B2",
		Tags:         []string{"beta", "gamma"},
		Anchors:      []model.Anchor{{Kind: model.AnchorCommit, Value: "deadbeef"}},
		Author:       "alice",
		CreatedAt:    100,
		UpdatedAt:    300,
		SupersededBy: []model.EntityID{},
		Head:         "ccc",
	}
	got, err := fold.Note(chain)
	if err != nil {
		t.Fatalf("Note() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Note() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	dispatched, ok := snap.(model.Note)
	if !ok {
		t.Fatalf("Fold() = %T, want model.Note", snap)
	}
	if !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %+v, want %+v", dispatched, want)
	}
	if snap.EntityID() != "aaa" {
		t.Fatalf("EntityID() = %q, want %q", snap.EntityID(), "aaa")
	}
}

func TestFoldDoc(t *testing.T) {
	witness := []model.AnchorWitness{
		{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "auth.go"}, OID: "0011"},
	}
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateDoc{
			Nonce:   "n",
			Title:   "T",
			Body:    "B",
			When:    "before touching auth",
			Tags:    []string{"beta", "alpha"},
			Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2,
			model.SetTitle{Title: "T2"},
			model.SetWhen{When: "before touching the auth flow"},
			model.AddTag{Tag: "gamma"},
			model.RemoveTag{Tag: "alpha"},
			model.AddAnchor{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "auth.go"}},
			model.RemoveAnchor{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "x.go"}},
		),
		mk("ccc", []string{"bbb"}, "carol", 300, 3,
			model.SetBody{Body: "B2"},
			model.VerifyNote{Witness: witness, VerifiedCommit: "headsha"},
		),
	}
	want := model.Doc{
		ID:             "aaa",
		Title:          "T2",
		Body:           "B2",
		When:           "before touching the auth flow",
		Tags:           []string{"beta", "gamma"},
		Anchors:        []model.Anchor{{Kind: model.AnchorPath, Value: "auth.go"}},
		Author:         "alice",
		CreatedAt:      100,
		UpdatedAt:      300,
		VerifiedAt:     300,
		VerifiedBy:     "carol",
		VerifiedCommit: "headsha",
		Witness:        witness,
		SupersededBy:   []model.EntityID{},
		Head:           "ccc",
	}
	got, err := fold.Doc(chain)
	if err != nil {
		t.Fatalf("Doc() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Doc() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	dispatched, ok := snap.(model.Doc)
	if !ok {
		t.Fatalf("Fold() = %T, want model.Doc", snap)
	}
	if !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %+v, want %+v", dispatched, want)
	}
	if snap.EntityID() != "aaa" {
		t.Fatalf("EntityID() = %q, want %q", snap.EntityID(), "aaa")
	}
}

func TestFoldAnswerReadsStoredNullTagsAsEmpty(t *testing.T) {
	pack, err := model.DecodePack([]byte(`{"v":1,"lamport":1,"ops":[{"kind":"create_answer","nonce":"n","title":"Q","body":"A","tags":null,"anchors":[]}]}`))
	if err != nil {
		t.Fatalf("DecodePack: %v", err)
	}
	created := mk("aaa", nil, "alice", 100, 1, pack.Ops...)
	untagged, err := fold.Answer([]model.PackCommit{created})
	if err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	if untagged.Tags == nil || len(untagged.Tags) != 0 {
		t.Fatalf("Tags = %#v, want an empty array", untagged.Tags)
	}
	tagged, err := fold.Answer([]model.PackCommit{created, mk("bbb", []string{"aaa"}, "alice", 200, 2, model.AddTag{Tag: "owner-ruling"})})
	if err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	if !slices.Equal(tagged.Tags, []string{"owner-ruling"}) {
		t.Fatalf("Tags = %v, want [owner-ruling]", tagged.Tags)
	}
}

func TestFoldAnswer(t *testing.T) {
	witness := []model.AnchorWitness{
		{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "cache.go"}, OID: "0011"},
	}
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateAnswer{
			Nonce:         "n",
			Title:         "Which cache backend?",
			Body:          "Redis",
			RetrievalText: "Cache backend choice: Redis.",
			Tags:          []string{"scope:ephemeral", "header:Cache"},
			Anchors:       []model.Anchor{{Kind: model.AnchorBranch, Value: "main"}},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2,
			model.SetBody{Body: "Memcached", RetrievalText: new("Cache backend choice: Memcached.")},
			model.AddTag{Tag: "scope:durable"},
			model.RemoveTag{Tag: "scope:ephemeral"},
			model.AddAnchor{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "cache.go"}},
			model.AddSupersededBy{ID: "ddd"},
		),
		mk("ccc", []string{"bbb"}, "carol", 300, 3,
			model.MarkStale{Reason: "outdated"},
			model.VerifyNote{Witness: witness, VerifiedCommit: "headsha"},
		),
	}
	want := model.Answer{
		ID:             "aaa",
		Title:          "Which cache backend?",
		Body:           "Memcached",
		RetrievalText:  "Cache backend choice: Memcached.",
		Tags:           []string{"header:Cache", "scope:durable"},
		Anchors:        []model.Anchor{{Kind: model.AnchorBranch, Value: "main"}, {Kind: model.AnchorPath, Value: "cache.go"}},
		Author:         "alice",
		CreatedAt:      100,
		UpdatedAt:      300,
		VerifiedAt:     300,
		VerifiedBy:     "carol",
		VerifiedCommit: "headsha",
		Witness:        witness,
		SupersededBy:   []model.EntityID{"ddd"},
		Head:           "ccc",
	}
	got, err := fold.Answer(chain)
	if err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Answer() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	if dispatched, ok := snap.(model.Answer); !ok || !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %#v, want %+v", snap, want)
	}
	if _, err := fold.Note(chain); !errors.Is(err, fold.ErrKindMismatch) {
		t.Fatalf("Note() over an answer chain error = %v, want ErrKindMismatch", err)
	}
}

func TestFoldAnswerRetrievalTextLWW(t *testing.T) {
	cases := []struct {
		name         string
		bText, cText string
		bTime, cTime int64
		want         string
	}{
		{name: "later set wins", bText: "from-b", cText: "from-c", bTime: 200, cTime: 250, want: "from-c"},
		{name: "earlier set loses", bText: "from-b", cText: "from-c", bTime: 250, cTime: 200, want: "from-b"},
		{name: "later clear wins", bText: "from-b", cText: "", bTime: 200, cTime: 250, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateAnswer{Nonce: "n", Body: "orig-body", RetrievalText: "orig"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, model.SetBody{Body: "orig-body", KeepBody: true, RetrievalText: new(tc.bText)}),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, model.SetBody{Body: "orig-body", KeepBody: true, RetrievalText: new(tc.cText)}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Answer(input)
				if err != nil {
					t.Fatalf("permutation %d: Answer() error = %v", i, err)
				}
				if got.RetrievalText != tc.want {
					t.Fatalf("permutation %d: RetrievalText = %q, want %q", i, got.RetrievalText, tc.want)
				}
				if got.Body != "orig-body" {
					t.Fatalf("permutation %d: Body = %q, want orig-body", i, got.Body)
				}
				if got.UpdatedAt != 100 {
					t.Fatalf("permutation %d: UpdatedAt = %d, want 100", i, got.UpdatedAt)
				}
			}
		})
	}
}

func TestFoldAnswerRetrievalTextDoesNotMoveUpdatedAt(t *testing.T) {
	base := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateAnswer{
			Nonce: "n",
			Title: "Spend cap?",
			Body:  "nonraise it by 2500",
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.SetBody{
			Body:          "nonraise it by 2500",
			KeepBody:      true,
			RetrievalText: new("Spend cap: no, raise the spend cap by 2500."),
		}),
	}
	got, err := fold.Answer(base)
	if err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	if got.UpdatedAt != 100 {
		t.Fatalf("UpdatedAt = %d, want 100", got.UpdatedAt)
	}
	if got.Title != "Spend cap?" || got.Body != "nonraise it by 2500" || got.RetrievalText != "Spend cap: no, raise the spend cap by 2500." {
		t.Fatalf("folded answer = %+v", got)
	}

	edited := append(slices.Clone(base), mk("ccc", []string{"bbb"}, "carol", 300, 3, model.SetBody{Body: "raise by 2500"}))
	afterBodyEdit, err := fold.Answer(edited)
	if err != nil {
		t.Fatalf("Answer() after body edit error = %v", err)
	}
	if afterBodyEdit.UpdatedAt != 300 {
		t.Fatalf("UpdatedAt after body edit = %d, want 300", afterBodyEdit.UpdatedAt)
	}
	if afterBodyEdit.Body != "raise by 2500" || afterBodyEdit.RetrievalText != "Spend cap: no, raise the spend cap by 2500." {
		t.Fatalf("after body edit = %+v", afterBodyEdit)
	}

	rebackfilled := append(slices.Clone(edited), mk("ddd", []string{"ccc"}, "dave", 400, 4, model.SetBody{
		Body:          "raise by 2500",
		KeepBody:      true,
		RetrievalText: new("Spend cap: raise the spend cap by 2500."),
	}))
	afterRebackfill, err := fold.Answer(rebackfilled)
	if err != nil {
		t.Fatalf("Answer() after second retrieval-text write error = %v", err)
	}
	if afterRebackfill.UpdatedAt != 300 {
		t.Fatalf("UpdatedAt after second retrieval-text write = %d, want 300", afterRebackfill.UpdatedAt)
	}

	withTag := append(slices.Clone(base), mk("eee", []string{"bbb"}, "erin", 500, 3,
		model.SetBody{Body: "nonraise it by 2500", KeepBody: true, RetrievalText: new("Spend cap: raise by 2500.")},
		model.AddTag{Tag: "scope:durable"},
	))
	afterTag, err := fold.Answer(withTag)
	if err != nil {
		t.Fatalf("Answer() with retrieval text + tag error = %v", err)
	}
	if afterTag.UpdatedAt != 500 {
		t.Fatalf("UpdatedAt with retrieval text + tag = %d, want 500", afterTag.UpdatedAt)
	}

	noteChain := []model.PackCommit{
		mk("n0", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "T", Body: "B"}),
		mk("n1", []string{"n0"}, "bob", 200, 2, model.SetBody{Body: "B", KeepBody: true, RetrievalText: new("rt")}),
	}
	if _, err := fold.Strict(noteChain); !errors.Is(err, fold.ErrKindMismatch) {
		t.Fatalf("Strict() on note with retrieval-text SetBody error = %v, want ErrKindMismatch", err)
	}
	if note, err := fold.Note(noteChain); err != nil || note.SkippedOps != 1 || note.Body != "B" {
		t.Fatalf("Note() on note with retrieval-text SetBody = %+v, %v; want SkippedOps=1 Body=B", note, err)
	}
}

func TestFoldDocWhenLWW(t *testing.T) {
	cases := []struct {
		name         string
		bWhen, cWhen string
		bTime, cTime int64
		want         string
	}{
		{name: "later set wins", bWhen: "from-b", cWhen: "from-c", bTime: 200, cTime: 250, want: "from-c"},
		{name: "earlier set loses", bWhen: "from-b", cWhen: "from-c", bTime: 250, cTime: 200, want: "from-b"},
		{name: "later clear wins", bWhen: "from-b", cWhen: "", bTime: 200, cTime: 250, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateDoc{Nonce: "n", When: "orig"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, model.SetWhen{When: tc.bWhen}),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, model.SetWhen{When: tc.cWhen}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Doc(input)
				if err != nil {
					t.Fatalf("permutation %d: Doc() error = %v", i, err)
				}
				if got.When != tc.want {
					t.Fatalf("permutation %d: When = %q, want %q", i, got.When, tc.want)
				}
			}
		})
	}
}

func TestFoldLog(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateLog{
			Nonce:   "n",
			Title:   "Auth rollout",
			Tags:    []string{"beta", "alpha"},
			Anchors: []model.Anchor{{Kind: model.AnchorDir, Value: "internal/auth"}},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2,
			model.AppendEntry{Text: "flipped to 5%"},
			model.AddTag{Tag: "gamma"},
			model.RemoveTag{Tag: "alpha"},
			model.AddAnchor{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "auth.go"}},
		),
		mk("ccc", []string{"bbb"}, "carol", 300, 3,
			model.SetTitle{Title: "Auth rollout (prod)"},
			model.AppendEntry{Text: "flipped to 50%"},
		),
	}
	want := model.Log{
		ID:    "aaa",
		Title: "Auth rollout (prod)",
		Entries: []model.LogEntry{
			{Author: "bob", TS: 200, Text: "flipped to 5%"},
			{Author: "carol", TS: 300, Text: "flipped to 50%"},
		},
		Tags:      []string{"beta", "gamma"},
		Anchors:   []model.Anchor{{Kind: model.AnchorDir, Value: "internal/auth"}, {Kind: model.AnchorPath, Value: "auth.go"}},
		Author:    "alice",
		CreatedAt: 100,
		UpdatedAt: 300,
		Head:      "ccc",
	}
	got, err := fold.Log(chain)
	if err != nil {
		t.Fatalf("Log() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Log() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	dispatched, ok := snap.(model.Log)
	if !ok {
		t.Fatalf("Fold() = %T, want model.Log", snap)
	}
	if !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %+v, want %+v", dispatched, want)
	}
	if snap.EntityID() != "aaa" {
		t.Fatalf("EntityID() = %q, want %q", snap.EntityID(), "aaa")
	}
}

// TestFoldLogEntryModel confirms AppendEntry.Model threads into the folded
// LogEntry.Model, and a model-less AppendEntry yields an empty Model.
func TestFoldLogEntryModel(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateLog{Nonce: "n", Title: "papercuts", Tags: []string{"papercut"}}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.AppendEntry{Text: "rg globbed wrong", Model: "claude-opus-4-8"}),
		mk("ccc", []string{"bbb"}, "carol", 300, 3, model.AppendEntry{Text: "broken link", Model: "claude-fable-5"}),
		mk("ddd", []string{"ccc"}, "dave", 400, 4, model.AppendEntry{Text: "no model here"}),
	}
	want := []model.LogEntry{
		{Author: "bob", TS: 200, Text: "rg globbed wrong", Model: "claude-opus-4-8"},
		{Author: "carol", TS: 300, Text: "broken link", Model: "claude-fable-5"},
		{Author: "dave", TS: 400, Text: "no model here"},
	}
	got, err := fold.Log(chain)
	if err != nil {
		t.Fatalf("Log() error = %v", err)
	}
	if !reflect.DeepEqual(got.Entries, want) {
		t.Fatalf("Entries = %+v, want %+v", got.Entries, want)
	}
}

// TestFoldLogEmptyEntries confirms a log with no AppendEntry folds to a non-nil
// empty entry slice, never nil.
func TestFoldLogEmptyEntries(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateLog{Nonce: "n", Title: "T"}),
	}
	got, err := fold.Log(chain)
	if err != nil {
		t.Fatalf("Log() error = %v", err)
	}
	if got.Entries == nil {
		t.Fatalf("Entries = nil, want non-nil empty slice")
	}
	if len(got.Entries) != 0 {
		t.Fatalf("Entries = %+v, want empty", got.Entries)
	}
}

// TestFoldLogConvergence is the cross-branch merge convergence trap: two
// branches each append an entry to the same log, then a union merge joins them.
// Both replicas must fold to the identical entry slice in deterministic
// linearization order (lamport → author-time → sha), with no reconcile.
func TestFoldLogConvergence(t *testing.T) {
	c0 := mk("c0", nil, "root", 100, 1, model.CreateLog{Nonce: "n", Title: "Incident", Tags: []string{"base"}})
	c1 := mk("c1", []string{"c0"}, "root", 150, 2, model.AppendEntry{Text: "paged on-call"})
	// Two concurrent branches, each appending one entry at the same lamport.
	a1 := mk("a1", []string{"c1"}, "alice", 200, 3, model.AppendEntry{Text: "from-alice"})
	b1 := mk("b1", []string{"c1"}, "bob", 210, 3, model.AppendEntry{Text: "from-bob"})
	merge := mk("mmm", []string{"a1", "b1"}, "alice", 300, 4)
	combined := []model.PackCommit{c0, c1, a1, b1, merge}

	// a1 and b1 share a lamport; b1 has the later author-time, so a1 sorts first.
	want := []model.LogEntry{
		{Author: "root", TS: 150, Text: "paged on-call"},
		{Author: "alice", TS: 200, Text: "from-alice"},
		{Author: "bob", TS: 210, Text: "from-bob"},
	}
	for i, input := range permutations(combined) {
		got, err := fold.Log(input)
		if err != nil {
			t.Fatalf("permutation %d: Log() error = %v", i, err)
		}
		if !reflect.DeepEqual(got.Entries, want) {
			t.Fatalf("permutation %d: Entries = %+v, want %+v", i, got.Entries, want)
		}
	}
}

func TestFoldTaskLifecycle(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{
			Nonce:       "n",
			Title:       "Fix flaky sync",
			Description: "round-trip flakes",
			Type:        model.TypeBug,
			Priority:    1,
			Branch:      "main",
			Labels:      []string{"ci"},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
		mk("ccc", []string{"bbb"}, "bob", 300, 3,
			model.AddComment{Body: "on it"},
			model.AddLabel{Label: "sync"},
			model.AddDep{ID: "feedface"},
		),
		mk("ddd", []string{"ccc"}, "bob", 400, 4, model.SetStatus{Status: model.StatusDone}),
	}
	want := model.Task{
		ID:               "aaa",
		Branch:           "main",
		Title:            "Fix flaky sync",
		Description:      "round-trip flakes",
		Type:             model.TypeBug,
		Status:           model.StatusDone,
		Priority:         1,
		Assignee:         "bob",
		HeartbeatAt:      400,
		HeartbeatLamport: 4,
		Labels:           []string{"ci", "sync"},
		BlockedBy:        []model.EntityID{"feedface"},
		Comments:         []model.Comment{{Author: "bob", TS: 300, Body: "on it"}},
		CreatedAt:        100,
		UpdatedAt:        400,
		StartedAt:        200,
		ClosedAt:         400,
		Commits:          []model.SHA{},
		Criteria:         []model.Criterion{},
		Head:             "ddd",
	}
	got, err := fold.Task(chain)
	if err != nil {
		t.Fatalf("Task() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Task() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	dispatched, ok := snap.(model.Task)
	if !ok {
		t.Fatalf("Fold() = %T, want model.Task", snap)
	}
	if !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %+v, want %+v", dispatched, want)
	}
	if snap.EntityID() != "aaa" {
		t.Fatalf("EntityID() = %q, want %q", snap.EntityID(), "aaa")
	}
}

func TestFoldDeterminismDiamond(t *testing.T) {
	diamond := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "orig"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.SetTitle{Title: "from-b"}),
		mk("ccc", []string{"aaa"}, "carol", 200, 2, model.SetTitle{Title: "from-c"}),
		mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
	}
	want := model.Note{
		ID:           "aaa",
		Title:        "from-c",
		Tags:         []string{},
		Anchors:      []model.Anchor{},
		Author:       "alice",
		CreatedAt:    100,
		UpdatedAt:    200,
		SupersededBy: []model.EntityID{},
		Head:         "ddd",
	}
	for i, input := range permutations(diamond) {
		got, err := fold.Note(input)
		if err != nil {
			t.Fatalf("permutation %d: Note() error = %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("permutation %d: Note() = %+v, want %+v", i, got, want)
		}
	}
}

func TestFoldLWWTiebreaks(t *testing.T) {
	cases := []struct {
		name               string
		bLamport, cLamport uint64
		bTime, cTime       int64
		want               string
	}{
		{name: "higher lamport wins", bLamport: 3, bTime: 150, cLamport: 2, cTime: 250, want: "from-b"},
		{name: "later author time wins on lamport tie", bLamport: 2, bTime: 150, cLamport: 2, cTime: 250, want: "from-c"},
		{name: "higher sha wins on full tie", bLamport: 2, bTime: 200, cLamport: 2, cTime: 200, want: "from-c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "orig"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, tc.bLamport, model.SetTitle{Title: "from-b"}),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, tc.cLamport, model.SetTitle{Title: "from-c"}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 400, 4),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Note(input)
				if err != nil {
					t.Fatalf("permutation %d: Note() error = %v", i, err)
				}
				if got.Title != tc.want {
					t.Fatalf("permutation %d: Title = %q, want %q", i, got.Title, tc.want)
				}
			}
		})
	}
}

func TestFoldConcurrentClaim(t *testing.T) {
	cases := []struct {
		name         string
		bTime, cTime int64
		want         model.Actor
		wantStarted  int64
	}{
		{name: "sha tiebreak picks b", bTime: 200, cTime: 200, want: "agent-b", wantStarted: 200},
		{name: "earlier time picks c", bTime: 200, cTime: 150, want: "agent-c", wantStarted: 150},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "race", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "agent-b", tc.bTime, 2, model.Claim{Assignee: "agent-b"}),
				mk("ccc", []string{"aaa"}, "agent-c", tc.cTime, 2, model.Claim{Assignee: "agent-c"}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Task(input)
				if err != nil {
					t.Fatalf("permutation %d: Task() error = %v", i, err)
				}
				if got.Assignee != tc.want {
					t.Fatalf("permutation %d: Assignee = %q, want %q", i, got.Assignee, tc.want)
				}
				if got.Status != model.StatusInProgress {
					t.Fatalf("permutation %d: Status = %q, want %q", i, got.Status, model.StatusInProgress)
				}
				if got.StartedAt != tc.wantStarted {
					t.Fatalf("permutation %d: StartedAt = %d, want %d", i, got.StartedAt, tc.wantStarted)
				}
			}
		})
	}
}

// taskChain builds a linear task chain: a create at t=100, then one commit
// per op at t=200+100*i with lamport i+2.
func taskChain(ops ...model.Op) []model.PackCommit {
	chain := make([]model.PackCommit, 0, 1+len(ops))
	chain = append(chain, mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}))
	for i, op := range ops {
		sha := fmt.Sprintf("c%02d", i)
		chain = append(chain, mk(sha, []string{string(chain[len(chain)-1].SHA)}, "actor", 200+100*int64(i), uint64(i)+2, op))
	}
	return chain
}

// sprintChain builds a linear sprint chain in the shape of taskChain.
func sprintChain(ops ...model.Op) []model.PackCommit {
	chain := make([]model.PackCommit, 0, 1+len(ops))
	chain = append(chain, mk("aaa", nil, "alice", 100, 1, model.CreateSprint{Nonce: "n", Title: "s"}))
	for i, op := range ops {
		sha := fmt.Sprintf("c%02d", i)
		chain = append(chain, mk(sha, []string{string(chain[len(chain)-1].SHA)}, "actor", 200+100*int64(i), uint64(i)+2, op))
	}
	return chain
}

// projectChain builds a linear project chain in the shape of taskChain.
func projectChain(ops ...model.Op) []model.PackCommit {
	chain := make([]model.PackCommit, 0, 1+len(ops))
	chain = append(chain, mk("aaa", nil, "alice", 100, 1, model.CreateProject{Nonce: "n", Title: "p"}))
	for i, op := range ops {
		sha := fmt.Sprintf("c%02d", i)
		chain = append(chain, mk(sha, []string{string(chain[len(chain)-1].SHA)}, "actor", 200+100*int64(i), uint64(i)+2, op))
	}
	return chain
}

func TestFoldClaimConditions(t *testing.T) {
	cases := []struct {
		name         string
		ops          []model.Op
		wantAssignee model.Actor
		wantStatus   model.Status
		wantStarted  int64
		wantClosed   int64
	}{
		{
			name:         "claims open unassigned",
			ops:          []model.Op{model.Claim{Assignee: "bob"}},
			wantAssignee: "bob",
			wantStatus:   model.StatusInProgress,
			wantStarted:  200,
		},
		{
			name:         "noop when already assigned",
			ops:          []model.Op{model.SetAssignee{Assignee: "alice"}, model.Claim{Assignee: "bob"}},
			wantAssignee: "alice",
			wantStatus:   model.StatusOpen,
		},
		{
			name:        "noop when in progress",
			ops:         []model.Op{model.SetStatus{Status: model.StatusInProgress}, model.Claim{Assignee: "bob"}},
			wantStatus:  model.StatusInProgress,
			wantStarted: 200,
		},
		{
			name:       "noop when done",
			ops:        []model.Op{model.SetStatus{Status: model.StatusDone}, model.Claim{Assignee: "bob"}},
			wantStatus: model.StatusDone,
			wantClosed: 200,
		},
		{
			name: "reapplies after reopen and unassign",
			ops: []model.Op{
				model.Claim{Assignee: "alice"},
				model.SetStatus{Status: model.StatusOpen},
				model.SetAssignee{Assignee: ""},
				model.Claim{Assignee: "bob"},
			},
			wantAssignee: "bob",
			wantStatus:   model.StatusInProgress,
			wantStarted:  500,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Task(taskChain(tc.ops...))
			if err != nil {
				t.Fatalf("Task() error = %v", err)
			}
			if got.Assignee != tc.wantAssignee {
				t.Fatalf("Assignee = %q, want %q", got.Assignee, tc.wantAssignee)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.StartedAt != tc.wantStarted {
				t.Fatalf("StartedAt = %d, want %d", got.StartedAt, tc.wantStarted)
			}
			if got.ClosedAt != tc.wantClosed {
				t.Fatalf("ClosedAt = %d, want %d", got.ClosedAt, tc.wantClosed)
			}
		})
	}
}

func TestFoldStatusTimestamps(t *testing.T) {
	chain := taskChain(
		model.SetStatus{Status: model.StatusDone},       // t=200
		model.SetStatus{Status: model.StatusOpen},       // t=300
		model.SetStatus{Status: model.StatusInProgress}, // t=400
		model.SetStatus{Status: model.StatusDone},       // t=500
		model.SetStatus{Status: model.StatusInProgress}, // t=600
	)
	cases := []struct {
		name        string
		prefix      int
		wantStatus  model.Status
		wantStarted int64
		wantClosed  int64
	}{
		{name: "done sets closed", prefix: 2, wantStatus: model.StatusDone, wantClosed: 200},
		{name: "reopen clears closed", prefix: 3, wantStatus: model.StatusOpen},
		{name: "in progress sets started", prefix: 4, wantStatus: model.StatusInProgress, wantStarted: 400},
		{name: "done keeps started", prefix: 5, wantStatus: model.StatusDone, wantStarted: 400, wantClosed: 500},
		{name: "re-entering in progress resets started", prefix: 6, wantStatus: model.StatusInProgress, wantStarted: 600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Task(chain[:tc.prefix])
			if err != nil {
				t.Fatalf("Task() error = %v", err)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.StartedAt != tc.wantStarted {
				t.Fatalf("StartedAt = %d, want %d", got.StartedAt, tc.wantStarted)
			}
			if got.ClosedAt != tc.wantClosed {
				t.Fatalf("ClosedAt = %d, want %d", got.ClosedAt, tc.wantClosed)
			}
		})
	}
}

func TestFoldTagInterleavings(t *testing.T) {
	cases := []struct {
		name         string
		bTime, cTime int64
		bOp, cOp     model.Op
		want         []string
	}{
		{
			name:  "add after remove keeps tag",
			bTime: 200, cTime: 250,
			bOp: model.RemoveTag{Tag: "x"}, cOp: model.AddTag{Tag: "x"},
			want: []string{"x"},
		},
		{
			name:  "remove after add drops tag",
			bTime: 250, cTime: 200,
			bOp: model.RemoveTag{Tag: "x"}, cOp: model.AddTag{Tag: "x"},
			want: []string{},
		},
		{
			name:  "concurrent adds dedupe",
			bTime: 200, cTime: 250,
			bOp: model.AddTag{Tag: "y"}, cOp: model.AddTag{Tag: "y"},
			want: []string{"x", "y"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Tags: []string{"x"}}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, tc.bOp),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, tc.cOp),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Note(input)
				if err != nil {
					t.Fatalf("permutation %d: Note() error = %v", i, err)
				}
				if !reflect.DeepEqual(got.Tags, tc.want) {
					t.Fatalf("permutation %d: Tags = %v, want %v", i, got.Tags, tc.want)
				}
			}
		})
	}
}

func TestFoldDepInterleavings(t *testing.T) {
	cases := []struct {
		name         string
		bTime, cTime int64
		want         []model.EntityID
	}{
		{name: "add after remove keeps dep", bTime: 200, cTime: 250, want: []model.EntityID{"dep1"}},
		{name: "remove after add drops dep", bTime: 250, cTime: 200, want: []model.EntityID{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, model.RemoveDep{ID: "dep1"}),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, model.AddDep{ID: "dep1"}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Task(input)
				if err != nil {
					t.Fatalf("permutation %d: Task() error = %v", i, err)
				}
				if !reflect.DeepEqual(got.BlockedBy, tc.want) {
					t.Fatalf("permutation %d: BlockedBy = %v, want %v", i, got.BlockedBy, tc.want)
				}
			}
		})
	}
}

func TestFoldSetBranchLWW(t *testing.T) {
	cases := []struct {
		name       string
		bBranch    model.Branch
		cBranch    model.Branch
		bTime      int64
		cTime      int64
		wantBranch model.Branch
	}{
		{name: "later set wins", bBranch: "feat", cBranch: "hotfix", bTime: 200, cTime: 250, wantBranch: "hotfix"},
		{name: "earlier set loses", bBranch: "hotfix", cBranch: "feat", bTime: 250, cTime: 200, wantBranch: "hotfix"},
		{name: "later set to backlog wins", bBranch: "feat", cBranch: "", bTime: 200, cTime: 250, wantBranch: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, model.SetBranch{Branch: tc.bBranch}),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, model.SetBranch{Branch: tc.cBranch}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Task(input)
				if err != nil {
					t.Fatalf("permutation %d: Task() error = %v", i, err)
				}
				if got.Branch != tc.wantBranch {
					t.Fatalf("permutation %d: Branch = %q, want %q", i, got.Branch, tc.wantBranch)
				}
			}
		})
	}
}

func TestFoldTombstoneMonotone(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "t"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.DeleteNote{}),
		mk("ccc", []string{"aaa"}, "carol", 250, 2, model.SetTitle{Title: "still updates"}),
		mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
		mk("eee", []string{"ddd"}, "erin", 400, 4, model.AddTag{Tag: "z"}),
	}
	for i, input := range permutations(chain) {
		got, err := fold.Note(input)
		if err != nil {
			t.Fatalf("permutation %d: Note() error = %v", i, err)
		}
		if !got.Deleted {
			t.Fatalf("permutation %d: Deleted = false, want true", i)
		}
		if got.Title != "still updates" {
			t.Fatalf("permutation %d: Title = %q, want %q", i, got.Title, "still updates")
		}
		if !reflect.DeepEqual(got.Tags, []string{"z"}) {
			t.Fatalf("permutation %d: Tags = %v, want [z]", i, got.Tags)
		}
	}
}

func TestFoldMultiMergeDeterminism(t *testing.T) {
	dag := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.SetTitle{Title: "from-b"}),
		mk("ccc", []string{"aaa"}, "carol", 200, 2, model.AddLabel{Label: "c"}),
		mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
		mk("eee", []string{"ddd"}, "eve", 400, 4, model.Claim{Assignee: "eve"}),
		mk("fff", []string{"ddd"}, "frank", 350, 4, model.AddComment{Body: "hi"}),
		mk("ggg", []string{"eee", "fff"}, "gail", 500, 5),
		mk("hhh", []string{"ggg"}, "hank", 600, 6, model.SetStatus{Status: model.StatusDone}),
	}
	want := model.Task{
		ID:               "aaa",
		Branch:           "main",
		Title:            "from-b",
		Type:             model.TypeTask,
		Status:           model.StatusDone,
		Assignee:         "eve",
		HeartbeatAt:      400,
		HeartbeatLamport: 4,
		Labels:           []string{"c"},
		BlockedBy:        []model.EntityID{},
		Comments:         []model.Comment{{Author: "frank", TS: 350, Body: "hi"}},
		CreatedAt:        100,
		UpdatedAt:        600,
		StartedAt:        400,
		ClosedAt:         600,
		Commits:          []model.SHA{},
		Criteria:         []model.Criterion{},
		Head:             "hhh",
	}
	for i, input := range shuffles(dag, 50) {
		got, err := fold.Task(input)
		if err != nil {
			t.Fatalf("shuffle %d: Task() error = %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffle %d: Task() = %+v, want %+v", i, got, want)
		}
	}
}

func TestFoldCreateInLaterCommit(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateNote{Nonce: "n", Title: "late"}),
	}
	got, err := fold.Note(chain)
	if err != nil {
		t.Fatalf("Note() error = %v", err)
	}
	want := model.Note{
		ID:           "aaa",
		Title:        "late",
		Tags:         []string{},
		Anchors:      []model.Anchor{},
		Author:       "bob",
		CreatedAt:    100,
		UpdatedAt:    200,
		SupersededBy: []model.EntityID{},
		Head:         "bbb",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Note() = %+v, want %+v", got, want)
	}
}

func TestFoldNoteVerify(t *testing.T) {
	witness := []model.AnchorWitness{
		{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "x.go"}, OID: "0011"},
	}
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateNote{
			Nonce:   "n",
			Title:   "T",
			Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.VerifyNote{
			Witness:        witness,
			VerifiedCommit: "headsha",
		}),
	}
	want := model.Note{
		ID:             "aaa",
		Title:          "T",
		Tags:           []string{},
		Anchors:        []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}},
		Author:         "alice",
		CreatedAt:      100,
		UpdatedAt:      200,
		VerifiedAt:     200,
		VerifiedBy:     "bob",
		VerifiedCommit: "headsha",
		Witness:        witness,
		SupersededBy:   []model.EntityID{},
		Head:           "bbb",
	}
	got, err := fold.Note(chain)
	if err != nil {
		t.Fatalf("Note() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Note() = %+v, want %+v", got, want)
	}
	// The verify is a second commit: the root sha (== EntityID) is untouched.
	if got.ID != "aaa" {
		t.Fatalf("EntityID = %q, want %q (verify must not change the root)", got.ID, "aaa")
	}
}

func TestFoldNoteStale(t *testing.T) {
	cases := []struct {
		name            string
		ops             []model.PackCommit
		wantStaleAt     int64
		wantStaleBy     model.Actor
		wantStaleReason string
		wantVerifiedAt  int64
		wantVerifiedBy  model.Actor
	}{
		{
			name: "mark_stale flags the note from the commit",
			ops: []model.PackCommit{
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.MarkStale{Reason: "x"}),
			},
			wantStaleAt:     200,
			wantStaleBy:     "bob",
			wantStaleReason: "x",
		},
		{
			name: "clear_stale resets the flag",
			ops: []model.PackCommit{
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.MarkStale{Reason: "x"}),
				mk("ccc", []string{"bbb"}, "carol", 300, 3, model.ClearStale{}),
			},
		},
		{
			name: "verify_note clears stale and sets verified",
			ops: []model.PackCommit{
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.MarkStale{Reason: "x"}),
				mk("ccc", []string{"bbb"}, "carol", 300, 3, model.VerifyNote{VerifiedCommit: "headsha"}),
			},
			wantVerifiedAt: 300,
			wantVerifiedBy: "carol",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := append([]model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "T"}),
			}, tc.ops...)
			got, err := fold.Note(chain)
			if err != nil {
				t.Fatalf("Note() error = %v", err)
			}
			if got.StaleAt != tc.wantStaleAt {
				t.Fatalf("StaleAt = %d, want %d", got.StaleAt, tc.wantStaleAt)
			}
			if got.StaleBy != tc.wantStaleBy {
				t.Fatalf("StaleBy = %q, want %q", got.StaleBy, tc.wantStaleBy)
			}
			if got.StaleReason != tc.wantStaleReason {
				t.Fatalf("StaleReason = %q, want %q", got.StaleReason, tc.wantStaleReason)
			}
			if got.VerifiedAt != tc.wantVerifiedAt {
				t.Fatalf("VerifiedAt = %d, want %d", got.VerifiedAt, tc.wantVerifiedAt)
			}
			if got.VerifiedBy != tc.wantVerifiedBy {
				t.Fatalf("VerifiedBy = %q, want %q", got.VerifiedBy, tc.wantVerifiedBy)
			}
		})
	}
}

func TestFoldStaleAfterVerifyLWW(t *testing.T) {
	diamond := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "t"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.VerifyNote{VerifiedCommit: "b-head"}),
		mk("ccc", []string{"bbb"}, "carol", 300, 3, model.MarkStale{Reason: "drifted"}),
	}
	for i, input := range permutations(diamond) {
		got, err := fold.Note(input)
		if err != nil {
			t.Fatalf("permutation %d: Note() error = %v", i, err)
		}
		if got.StaleAt != 300 {
			t.Fatalf("permutation %d: StaleAt = %d, want %d", i, got.StaleAt, 300)
		}
		if got.StaleBy != "carol" {
			t.Fatalf("permutation %d: StaleBy = %q, want %q", i, got.StaleBy, "carol")
		}
		if got.StaleReason != "drifted" {
			t.Fatalf("permutation %d: StaleReason = %q, want %q", i, got.StaleReason, "drifted")
		}
		if got.VerifiedAt != 200 {
			t.Fatalf("permutation %d: VerifiedAt = %d, want %d", i, got.VerifiedAt, 200)
		}
	}
}

func TestFoldVerifyLWW(t *testing.T) {
	bWitness := []model.AnchorWitness{{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "x.go"}, OID: "bbbb"}}
	cWitness := []model.AnchorWitness{{Anchor: model.Anchor{Kind: model.AnchorPath, Value: "x.go"}, OID: "cccc"}}
	cases := []struct {
		name           string
		bTime, cTime   int64
		wantOID        model.SHA
		wantCommit     model.SHA
		wantVerifiedAt int64
		wantBy         model.Actor
	}{
		{name: "later verify wins", bTime: 200, cTime: 250, wantOID: "cccc", wantCommit: "c-head", wantVerifiedAt: 250, wantBy: "carol"},
		{name: "earlier verify loses", bTime: 250, cTime: 200, wantOID: "bbbb", wantCommit: "b-head", wantVerifiedAt: 250, wantBy: "bob"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "t", Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "x.go"}}}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, model.VerifyNote{Witness: bWitness, VerifiedCommit: "b-head"}),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, model.VerifyNote{Witness: cWitness, VerifiedCommit: "c-head"}),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Note(input)
				if err != nil {
					t.Fatalf("permutation %d: Note() error = %v", i, err)
				}
				if len(got.Witness) != 1 || got.Witness[0].OID != tc.wantOID {
					t.Fatalf("permutation %d: Witness = %+v, want OID %q", i, got.Witness, tc.wantOID)
				}
				if got.VerifiedCommit != tc.wantCommit {
					t.Fatalf("permutation %d: VerifiedCommit = %q, want %q", i, got.VerifiedCommit, tc.wantCommit)
				}
				if got.VerifiedAt != tc.wantVerifiedAt {
					t.Fatalf("permutation %d: VerifiedAt = %d, want %d", i, got.VerifiedAt, tc.wantVerifiedAt)
				}
				if got.VerifiedBy != tc.wantBy {
					t.Fatalf("permutation %d: VerifiedBy = %q, want %q", i, got.VerifiedBy, tc.wantBy)
				}
			}
		})
	}
}

func TestFoldSupersededConverges(t *testing.T) {
	cases := []struct {
		name         string
		bTime, cTime int64
		bOp, cOp     model.Op
		want         []model.EntityID
	}{
		{
			name:  "add after remove keeps edge",
			bTime: 200, cTime: 250,
			bOp: model.RemoveSupersededBy{ID: "newid"}, cOp: model.AddSupersededBy{ID: "newid"},
			want: []model.EntityID{"newid"},
		},
		{
			name:  "remove after add drops edge",
			bTime: 250, cTime: 200,
			bOp: model.RemoveSupersededBy{ID: "newid"}, cOp: model.AddSupersededBy{ID: "newid"},
			want: []model.EntityID{},
		},
		{
			name:  "concurrent adds dedupe and sort",
			bTime: 200, cTime: 250,
			bOp: model.AddSupersededBy{ID: "zzz"}, cOp: model.AddSupersededBy{ID: "aaa2"},
			want: []model.EntityID{"aaa2", "zzz"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n", Title: "t"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, tc.bOp),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, tc.cOp),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Note(input)
				if err != nil {
					t.Fatalf("permutation %d: Note() error = %v", i, err)
				}
				if !reflect.DeepEqual(got.SupersededBy, tc.want) {
					t.Fatalf("permutation %d: SupersededBy = %v, want %v", i, got.SupersededBy, tc.want)
				}
			}
		})
	}
}

func TestFoldErrors(t *testing.T) {
	noteRoot := mk("aaa", nil, "alice", 100, 1, model.CreateNote{Nonce: "n"})
	docRoot := mk("aaa", nil, "alice", 100, 1, model.CreateDoc{Nonce: "n"})
	logRoot := mk("aaa", nil, "alice", 100, 1, model.CreateLog{Nonce: "n"})
	taskRoot := mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Type: model.TypeTask, Branch: "main"})
	sprintRoot := mk("aaa", nil, "alice", 100, 1, model.CreateSprint{Nonce: "n"})
	projectRoot := mk("aaa", nil, "alice", 100, 1, model.CreateProject{Nonce: "n"})
	runbookRoot := mk("aaa", nil, "alice", 100, 1, model.CreateRunbook{Nonce: "n"})
	cases := []struct {
		name    string
		commits []model.PackCommit
		via     func([]model.PackCommit) error
		want    error
	}{
		{
			name:    "first op not a create",
			commits: []model.PackCommit{mk("aaa", nil, "alice", 100, 1, model.SetTitle{Title: "t"})},
			via:     foldErr,
			want:    fold.ErrNoCreate,
		},
		{
			name:    "no ops at all",
			commits: []model.PackCommit{mk("aaa", nil, "alice", 100, 1)},
			via:     foldErr,
			want:    fold.ErrNoCreate,
		},
		{
			name:    "first op not a create via Note",
			commits: []model.PackCommit{mk("aaa", nil, "alice", 100, 1, model.AddTag{Tag: "x"})},
			via:     noteErr,
			want:    fold.ErrNoCreate,
		},
		{
			name: "second create_note",
			commits: []model.PackCommit{
				noteRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateNote{Nonce: "m"}),
			},
			via:  noteErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "create_task after create_note",
			commits: []model.PackCommit{
				noteRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateTask{Nonce: "m", Type: model.TypeTask, Branch: "main"}),
			},
			via:  noteErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name:    "task chain folded as note",
			commits: []model.PackCommit{taskRoot},
			via:     noteErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "note chain folded as task",
			commits: []model.PackCommit{noteRoot},
			via:     taskErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "doc chain folded as note",
			commits: []model.PackCommit{docRoot},
			via:     noteErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "note chain folded as doc",
			commits: []model.PackCommit{noteRoot},
			via:     docErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name: "second create_doc",
			commits: []model.PackCommit{
				docRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateDoc{Nonce: "m"}),
			},
			via:  docErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "create_doc after create_note",
			commits: []model.PackCommit{
				noteRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateDoc{Nonce: "m"}),
			},
			via:  noteErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name:    "append_entry before create",
			commits: []model.PackCommit{mk("aaa", nil, "alice", 100, 1, model.AppendEntry{Text: "orphan"})},
			via:     logErr,
			want:    fold.ErrNoCreate,
		},
		{
			name:    "log chain folded as doc",
			commits: []model.PackCommit{logRoot},
			via:     docErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "doc chain folded as log",
			commits: []model.PackCommit{docRoot},
			via:     logErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "task chain folded as log",
			commits: []model.PackCommit{taskRoot},
			via:     logErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name: "create_log after create_doc",
			commits: []model.PackCommit{
				docRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateLog{Nonce: "m"}),
			},
			via:  docErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "second create_log",
			commits: []model.PackCommit{
				logRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateLog{Nonce: "m"}),
			},
			via:  logErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name:    "task chain folded as sprint",
			commits: []model.PackCommit{taskRoot},
			via:     sprintErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "note chain folded as sprint",
			commits: []model.PackCommit{noteRoot},
			via:     sprintErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "sprint chain folded as project",
			commits: []model.PackCommit{sprintRoot},
			via:     projectErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name: "second create_sprint",
			commits: []model.PackCommit{
				sprintRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateSprint{Nonce: "m"}),
			},
			via:  sprintErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "second create_project",
			commits: []model.PackCommit{
				projectRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateProject{Nonce: "m"}),
			},
			via:  projectErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name:    "runbook chain folded as note",
			commits: []model.PackCommit{runbookRoot},
			via:     noteErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "runbook chain folded as doc",
			commits: []model.PackCommit{runbookRoot},
			via:     docErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "runbook chain folded as log",
			commits: []model.PackCommit{runbookRoot},
			via:     logErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "runbook chain folded as task",
			commits: []model.PackCommit{runbookRoot},
			via:     taskErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "runbook chain folded as sprint",
			commits: []model.PackCommit{runbookRoot},
			via:     sprintErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "runbook chain folded as project",
			commits: []model.PackCommit{runbookRoot},
			via:     projectErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "note chain folded as runbook",
			commits: []model.PackCommit{noteRoot},
			via:     runbookErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name:    "task chain folded as runbook",
			commits: []model.PackCommit{taskRoot},
			via:     runbookErr,
			want:    fold.ErrKindMismatch,
		},
		{
			name: "create_runbook after create_task",
			commits: []model.PackCommit{
				taskRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateRunbook{Nonce: "m"}),
			},
			via:  taskErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "create_runbook after create_sprint",
			commits: []model.PackCommit{
				sprintRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateRunbook{Nonce: "m"}),
			},
			via:  sprintErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "second create_runbook",
			commits: []model.PackCommit{
				runbookRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateRunbook{Nonce: "m"}),
			},
			via:  runbookErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "create_task after create_runbook",
			commits: []model.PackCommit{
				runbookRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.CreateTask{Nonce: "m", Type: model.TypeTask, Branch: "main"}),
			},
			via:  runbookErr,
			want: fold.ErrDuplicateCreate,
		},
		{
			name: "linearize error propagates through Fold",
			commits: []model.PackCommit{
				noteRoot,
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.SetTitle{Title: "b"}),
				mk("ccc", []string{"aaa"}, "carol", 300, 2, model.SetTitle{Title: "c"}),
			},
			via:  foldErr,
			want: fold.ErrMultipleHeads,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.via(tc.commits); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestFoldHeartbeat(t *testing.T) {
	cases := []struct {
		name         string
		chain        []model.PackCommit
		wantAt       int64
		wantLamport  model.Lamport
		wantAssignee model.Actor
	}{
		{
			name: "claim stamps heartbeat from claim commit",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
			},
			wantAt: 200, wantLamport: 2, wantAssignee: "bob",
		},
		{
			name: "renew by assignee advances heartbeat",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
				mk("ccc", []string{"bbb"}, "bob", 300, 3, model.Renew{}),
			},
			wantAt: 300, wantLamport: 3, wantAssignee: "bob",
		},
		{
			name: "renew by non-assignee does not refresh",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
				mk("ccc", []string{"bbb"}, "carol", 300, 3, model.Renew{}),
			},
			wantAt: 200, wantLamport: 2, wantAssignee: "bob",
		},
		{
			name: "assignee comment refreshes heartbeat",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
				mk("ccc", []string{"bbb"}, "bob", 300, 3, model.AddComment{Body: "wip"}),
			},
			wantAt: 300, wantLamport: 3, wantAssignee: "bob",
		},
		{
			name: "non-assignee edit does not refresh",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
				mk("ccc", []string{"bbb"}, "carol", 300, 3, model.SetTitle{Title: "renamed"}),
			},
			wantAt: 200, wantLamport: 2, wantAssignee: "bob",
		},
		{
			name: "empty commit by assignee does not refresh",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
				mk("ccc", []string{"bbb"}, "bob", 300, 3),
			},
			wantAt: 200, wantLamport: 2, wantAssignee: "bob",
		},
		{
			name: "no heartbeat before any claim",
			chain: []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", 200, 2, model.SetTitle{Title: "x"}),
			},
			wantAt: 0, wantLamport: 0, wantAssignee: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Task(tc.chain)
			if err != nil {
				t.Fatalf("Task() error = %v", err)
			}
			if got.HeartbeatAt != tc.wantAt {
				t.Fatalf("HeartbeatAt = %d, want %d", got.HeartbeatAt, tc.wantAt)
			}
			if got.HeartbeatLamport != tc.wantLamport {
				t.Fatalf("HeartbeatLamport = %d, want %d", got.HeartbeatLamport, tc.wantLamport)
			}
			if got.Assignee != tc.wantAssignee {
				t.Fatalf("Assignee = %q, want %q", got.Assignee, tc.wantAssignee)
			}
		})
	}
}

func TestFoldReclaim(t *testing.T) {
	base := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
	}
	cases := []struct {
		name         string
		tail         model.PackCommit
		wantAssignee model.Actor
		wantStatus   model.Status
		wantAt       int64
		wantLamport  model.Lamport
	}{
		{
			name:         "applies for matching holder at or below after_lamport",
			tail:         mk("ccc", []string{"bbb"}, "carol", 300, 3, model.Reclaim{Assignee: "carol", From: "bob", AfterLamport: 2}),
			wantAssignee: "carol", wantStatus: model.StatusInProgress, wantAt: 300, wantLamport: 3,
		},
		{
			name:         "noop on from mismatch",
			tail:         mk("ccc", []string{"bbb"}, "carol", 300, 3, model.Reclaim{Assignee: "carol", From: "dave", AfterLamport: 2}),
			wantAssignee: "bob", wantStatus: model.StatusInProgress, wantAt: 200, wantLamport: 2,
		},
		{
			name:         "noop when heartbeat advanced past after_lamport",
			tail:         mk("ccc", []string{"bbb"}, "carol", 300, 3, model.Reclaim{Assignee: "carol", From: "bob", AfterLamport: 1}),
			wantAssignee: "bob", wantStatus: model.StatusInProgress, wantAt: 200, wantLamport: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Task(append(slices.Clone(base), tc.tail))
			if err != nil {
				t.Fatalf("Task() error = %v", err)
			}
			if got.Assignee != tc.wantAssignee {
				t.Fatalf("Assignee = %q, want %q", got.Assignee, tc.wantAssignee)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.HeartbeatAt != tc.wantAt {
				t.Fatalf("HeartbeatAt = %d, want %d", got.HeartbeatAt, tc.wantAt)
			}
			if got.HeartbeatLamport != tc.wantLamport {
				t.Fatalf("HeartbeatLamport = %d, want %d", got.HeartbeatLamport, tc.wantLamport)
			}
			// Reclaim never resets the original claim's StartedAt.
			if got.StartedAt != 200 {
				t.Fatalf("StartedAt = %d, want 200 (reclaim must not reset)", got.StartedAt)
			}
		})
	}
}

func TestFoldReclaimConvergence(t *testing.T) {
	// Holder renewed past the reclaim's observation: the renew linearizes before
	// the reclaim, so the reclaim is a no-op on every replica and bob keeps it.
	renewedPast := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
		mk("ccc", []string{"bbb"}, "bob", 300, 3, model.Renew{}),
		mk("ddd", []string{"bbb"}, "carol", 300, 3, model.Reclaim{Assignee: "carol", From: "bob", AfterLamport: 2}),
		mk("eee", []string{"ccc", "ddd"}, "dave", 400, 4),
	}
	for i, input := range permutations(renewedPast) {
		got, err := fold.Task(input)
		if err != nil {
			t.Fatalf("renewedPast permutation %d: error = %v", i, err)
		}
		if got.Assignee != "bob" {
			t.Fatalf("renewedPast permutation %d: Assignee = %q, want bob (holder renewed past)", i, got.Assignee)
		}
	}

	// Stale holder: reclaim observed the live heartbeat lamport, so it steals on
	// every replica.
	stolen := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
		mk("ccc", []string{"bbb"}, "carol", 300, 3, model.Reclaim{Assignee: "carol", From: "bob", AfterLamport: 2}),
	}
	for i, input := range permutations(stolen) {
		got, err := fold.Task(input)
		if err != nil {
			t.Fatalf("stolen permutation %d: error = %v", i, err)
		}
		if got.Assignee != "carol" || got.Status != model.StatusInProgress {
			t.Fatalf("stolen permutation %d: Assignee=%q Status=%q, want carol/in_progress", i, got.Assignee, got.Status)
		}
		if got.StartedAt != 200 {
			t.Fatalf("stolen permutation %d: StartedAt = %d, want 200", i, got.StartedAt)
		}
	}

	// Two concurrent stealers: first in linearization order wins (ccc < ddd on
	// the sha tiebreak), the second sees a From mismatch — deterministic across
	// every permutation.
	twoStealers := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
		mk("ccc", []string{"bbb"}, "carol", 300, 3, model.Reclaim{Assignee: "carol", From: "bob", AfterLamport: 2}),
		mk("ddd", []string{"bbb"}, "dave", 300, 3, model.Reclaim{Assignee: "dave", From: "bob", AfterLamport: 2}),
		mk("eee", []string{"ccc", "ddd"}, "erin", 400, 4),
	}
	for i, input := range permutations(twoStealers) {
		got, err := fold.Task(input)
		if err != nil {
			t.Fatalf("twoStealers permutation %d: error = %v", i, err)
		}
		if got.Assignee != "carol" {
			t.Fatalf("twoStealers permutation %d: Assignee = %q, want carol (first-wins)", i, got.Assignee)
		}
	}
}

func TestFoldReclaimClearsClosedAt(t *testing.T) {
	// create → bob claims → bob marks done (stamps ClosedAt) → carol reclaims.
	// The reclaim re-opens the task to in_progress, which must clear the close
	// stamp while leaving the original claim's StartedAt intact. bob's heartbeat
	// lamport rides up to 3 on the done commit, so after_lamport=3 makes the
	// reclaim fire.
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Title: "t", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.Claim{Assignee: "bob"}),
		mk("ccc", []string{"bbb"}, "bob", 300, 3, model.SetStatus{Status: model.StatusDone}),
		mk("ddd", []string{"ccc"}, "carol", 400, 4, model.Reclaim{Assignee: "carol", From: "bob", AfterLamport: 3}),
	}
	got, err := fold.Task(chain)
	if err != nil {
		t.Fatalf("Task() error = %v", err)
	}
	if got.Status != model.StatusInProgress {
		t.Fatalf("Status = %q, want %q", got.Status, model.StatusInProgress)
	}
	if got.Assignee != "carol" {
		t.Fatalf("Assignee = %q, want carol", got.Assignee)
	}
	if got.ClosedAt != 0 {
		t.Fatalf("ClosedAt = %d, want 0 (reclaim re-opens and clears the close stamp)", got.ClosedAt)
	}
	if got.StartedAt != 200 {
		t.Fatalf("StartedAt = %d, want 200 (reclaim must not reset the original claim's start)", got.StartedAt)
	}
}

func TestFoldCommitLinkInterleavings(t *testing.T) {
	cases := []struct {
		name         string
		bTime, cTime int64
		bOp, cOp     model.Op
		want         []model.SHA
	}{
		{
			name:  "link after unlink keeps commit",
			bTime: 200, cTime: 250,
			bOp: model.UnlinkCommit{SHA: "sha1"}, cOp: model.LinkCommit{SHA: "sha1"},
			want: []model.SHA{"sha1"},
		},
		{
			name:  "unlink after link drops commit",
			bTime: 250, cTime: 200,
			bOp: model.UnlinkCommit{SHA: "sha1"}, cOp: model.LinkCommit{SHA: "sha1"},
			want: []model.SHA{},
		},
		{
			name:  "concurrent links dedupe and sort",
			bTime: 200, cTime: 250,
			bOp: model.LinkCommit{SHA: "zzz"}, cOp: model.LinkCommit{SHA: "aaa2"},
			want: []model.SHA{"aaa2", "zzz"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, tc.bOp),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, tc.cOp),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Task(input)
				if err != nil {
					t.Fatalf("permutation %d: Task() error = %v", i, err)
				}
				if !reflect.DeepEqual(got.Commits, tc.want) {
					t.Fatalf("permutation %d: Commits = %v, want %v", i, got.Commits, tc.want)
				}
			}
		})
	}
}

func TestFoldSprintLifecycle(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateSprint{
			Nonce:       "n",
			Title:       "Sprint 1",
			Description: "first sprint",
			Project:     "proj0",
			Labels:      []string{"q3"},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2,
			model.SetTitle{Title: "Sprint One"},
			model.SetDescription{Description: "the first sprint"},
			model.AddLabel{Label: "planning"},
		),
		mk("ccc", []string{"bbb"}, "bob", 300, 3,
			model.SetProject{Project: "proj1"},
			model.SetStartDate{Date: 1000},
			model.SetEndDate{Date: 2000},
		),
		mk("ddd", []string{"ccc"}, "carol", 400, 4,
			model.SetSprintStatus{Status: model.SprintActive},
			model.LinkCommit{SHA: "sha1"},
			model.AddComment{Body: "kickoff"},
		),
		mk("eee", []string{"ddd"}, "dave", 500, 5,
			model.AddLabel{Label: "alpha"},
			model.RemoveLabel{Label: "q3"},
			model.UnlinkCommit{SHA: "sha1"},
			model.LinkCommit{SHA: "sha2"},
			model.AddComment{Body: "midpoint"},
		),
	}
	want := model.Sprint{
		ID:          "aaa",
		Project:     "proj1",
		Title:       "Sprint One",
		Description: "the first sprint",
		Status:      model.SprintActive,
		StartDate:   1000,
		EndDate:     2000,
		Labels:      []string{"alpha", "planning"},
		Commits:     []model.SHA{"sha2"},
		Comments: []model.Comment{
			{Author: "carol", TS: 400, Body: "kickoff"},
			{Author: "dave", TS: 500, Body: "midpoint"},
		},
		Author:    "alice",
		CreatedAt: 100,
		UpdatedAt: 500,
		StartedAt: 400,
		Head:      "eee",
	}
	got, err := fold.Sprint(chain)
	if err != nil {
		t.Fatalf("Sprint() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Sprint() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	dispatched, ok := snap.(model.Sprint)
	if !ok {
		t.Fatalf("Fold() = %T, want model.Sprint", snap)
	}
	if !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %+v, want %+v", dispatched, want)
	}
	if snap.EntityID() != "aaa" {
		t.Fatalf("EntityID() = %q, want %q", snap.EntityID(), "aaa")
	}
}

func TestFoldSprintStatusTimestamps(t *testing.T) {
	chain := sprintChain(
		model.SetSprintStatus{Status: model.SprintActive},    // t=200
		model.SetSprintStatus{Status: model.SprintCompleted}, // t=300
		model.SetSprintStatus{Status: model.SprintActive},    // t=400
		model.SetSprintStatus{Status: model.SprintCancelled}, // t=500
	)
	cases := []struct {
		name        string
		prefix      int
		wantStatus  model.SprintStatus
		wantStarted int64
		wantClosed  int64
	}{
		{name: "active stamps started", prefix: 2, wantStatus: model.SprintActive, wantStarted: 200},
		{name: "completed stamps closed", prefix: 3, wantStatus: model.SprintCompleted, wantStarted: 200, wantClosed: 300},
		{name: "reactivate resets started and clears closed", prefix: 4, wantStatus: model.SprintActive, wantStarted: 400},
		{name: "cancelled stamps closed keeps started", prefix: 5, wantStatus: model.SprintCancelled, wantStarted: 400, wantClosed: 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Sprint(chain[:tc.prefix])
			if err != nil {
				t.Fatalf("Sprint() error = %v", err)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.StartedAt != tc.wantStarted {
				t.Fatalf("StartedAt = %d, want %d", got.StartedAt, tc.wantStarted)
			}
			if got.ClosedAt != tc.wantClosed {
				t.Fatalf("ClosedAt = %d, want %d", got.ClosedAt, tc.wantClosed)
			}
		})
	}
}

func TestFoldSprintDates(t *testing.T) {
	chain := sprintChain(
		model.SetStartDate{Date: 1000}, // t=200
		model.SetEndDate{Date: 2000},   // t=300
		model.SetStartDate{Date: 0},    // t=400 clears start
		model.SetEndDate{Date: 0},      // t=500 clears end
	)
	cases := []struct {
		name          string
		prefix        int
		wantStartDate int64
		wantEndDate   int64
	}{
		{name: "start set", prefix: 2, wantStartDate: 1000},
		{name: "end set", prefix: 3, wantStartDate: 1000, wantEndDate: 2000},
		{name: "start cleared", prefix: 4, wantStartDate: 0, wantEndDate: 2000},
		{name: "end cleared", prefix: 5, wantStartDate: 0, wantEndDate: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Sprint(chain[:tc.prefix])
			if err != nil {
				t.Fatalf("Sprint() error = %v", err)
			}
			if got.StartDate != tc.wantStartDate {
				t.Fatalf("StartDate = %d, want %d", got.StartDate, tc.wantStartDate)
			}
			if got.EndDate != tc.wantEndDate {
				t.Fatalf("EndDate = %d, want %d", got.EndDate, tc.wantEndDate)
			}
		})
	}
}

func TestFoldProjectLifecycle(t *testing.T) {
	chain := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateProject{
			Nonce:       "n",
			Title:       "Proj",
			Description: "the project",
			Labels:      []string{"core"},
		}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2,
			model.SetTitle{Title: "Project X"},
			model.SetDescription{Description: "project x"},
			model.AddLabel{Label: "active-work"},
			model.AddComment{Body: "started"},
		),
		mk("ccc", []string{"bbb"}, "carol", 300, 3,
			model.SetProjectStatus{Status: model.ProjectCompleted},
			model.RemoveLabel{Label: "core"},
			model.LinkCommit{SHA: "c1"},
			model.AddComment{Body: "shipped"},
		),
	}
	want := model.Project{
		ID:          "aaa",
		Title:       "Project X",
		Description: "project x",
		Status:      model.ProjectCompleted,
		Labels:      []string{"active-work"},
		Commits:     []model.SHA{"c1"},
		Comments: []model.Comment{
			{Author: "bob", TS: 200, Body: "started"},
			{Author: "carol", TS: 300, Body: "shipped"},
		},
		Author:    "alice",
		CreatedAt: 100,
		UpdatedAt: 300,
		ClosedAt:  300,
		Head:      "ccc",
	}
	got, err := fold.Project(chain)
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Project() = %+v, want %+v", got, want)
	}
	snap, err := fold.Fold(chain)
	if err != nil {
		t.Fatalf("Fold() error = %v", err)
	}
	dispatched, ok := snap.(model.Project)
	if !ok {
		t.Fatalf("Fold() = %T, want model.Project", snap)
	}
	if !reflect.DeepEqual(dispatched, want) {
		t.Fatalf("Fold() = %+v, want %+v", dispatched, want)
	}
	if snap.EntityID() != "aaa" {
		t.Fatalf("EntityID() = %q, want %q", snap.EntityID(), "aaa")
	}
}

func TestFoldProjectStatusTimestamps(t *testing.T) {
	chain := projectChain(
		model.SetProjectStatus{Status: model.ProjectCompleted}, // t=200
		model.SetProjectStatus{Status: model.ProjectActive},    // t=300
		model.SetProjectStatus{Status: model.ProjectArchived},  // t=400
		model.SetProjectStatus{Status: model.ProjectCancelled}, // t=500
	)
	cases := []struct {
		name       string
		prefix     int
		wantStatus model.ProjectStatus
		wantClosed int64
	}{
		{name: "completed stamps closed", prefix: 2, wantStatus: model.ProjectCompleted, wantClosed: 200},
		{name: "reactivate clears closed", prefix: 3, wantStatus: model.ProjectActive},
		{name: "archived stamps closed", prefix: 4, wantStatus: model.ProjectArchived, wantClosed: 400},
		{name: "cancelled stamps closed", prefix: 5, wantStatus: model.ProjectCancelled, wantClosed: 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Project(chain[:tc.prefix])
			if err != nil {
				t.Fatalf("Project() error = %v", err)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.ClosedAt != tc.wantClosed {
				t.Fatalf("ClosedAt = %d, want %d", got.ClosedAt, tc.wantClosed)
			}
		})
	}
}

func TestFoldTaskCriteria(t *testing.T) {
	cases := []struct {
		name string
		ops  []model.Op
		want []model.Criterion
	}{
		{
			name: "insertion order preserved",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one"},
				model.AddCriterion{ID: "c2", Text: "two"},
				model.AddCriterion{ID: "c3", Text: "three"},
			},
			want: []model.Criterion{
				{ID: "c1", Text: "one", Status: model.CriterionPending},
				{ID: "c2", Text: "two", Status: model.CriterionPending},
				{ID: "c3", Text: "three", Status: model.CriterionPending},
			},
		},
		{
			name: "duplicate add id is a no-op",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one", Script: "keep"},
				model.AddCriterion{ID: "c1", Text: "shadow", Script: "drop"},
			},
			want: []model.Criterion{
				{ID: "c1", Text: "one", Script: "keep", Status: model.CriterionPending},
			},
		},
		{
			name: "set text status script by id",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one", Script: "old"},
				model.SetCriterionText{ID: "c1", Text: "uno"},
				model.SetCriterionStatus{ID: "c1", Status: model.CriterionMet},
				model.SetCriterionScript{ID: "c1", Script: "new"},
			},
			want: []model.Criterion{
				{ID: "c1", Text: "uno", Script: "new", Status: model.CriterionMet},
			},
		},
		{
			name: "remove middle preserves order",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one"},
				model.AddCriterion{ID: "c2", Text: "two"},
				model.AddCriterion{ID: "c3", Text: "three"},
				model.RemoveCriterion{ID: "c2"},
			},
			want: []model.Criterion{
				{ID: "c1", Text: "one", Status: model.CriterionPending},
				{ID: "c3", Text: "three", Status: model.CriterionPending},
			},
		},
		{
			name: "set on absent id is a no-op",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one"},
				model.SetCriterionText{ID: "ghost", Text: "x"},
				model.SetCriterionStatus{ID: "ghost", Status: model.CriterionFailed},
				model.SetCriterionScript{ID: "ghost", Script: "x"},
			},
			want: []model.Criterion{
				{ID: "c1", Text: "one", Status: model.CriterionPending},
			},
		},
		{
			name: "remove on absent id is a no-op",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one"},
				model.RemoveCriterion{ID: "ghost"},
			},
			want: []model.Criterion{
				{ID: "c1", Text: "one", Status: model.CriterionPending},
			},
		},
		{
			name: "re-add after remove appends at end",
			ops: []model.Op{
				model.AddCriterion{ID: "c1", Text: "one"},
				model.AddCriterion{ID: "c2", Text: "two"},
				model.RemoveCriterion{ID: "c1"},
				model.AddCriterion{ID: "c1", Text: "again"},
			},
			want: []model.Criterion{
				{ID: "c2", Text: "two", Status: model.CriterionPending},
				{ID: "c1", Text: "again", Status: model.CriterionPending},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fold.Task(taskChain(tc.ops...))
			if err != nil {
				t.Fatalf("Task() error = %v", err)
			}
			if !reflect.DeepEqual(got.Criteria, tc.want) {
				t.Fatalf("Criteria = %+v, want %+v", got.Criteria, tc.want)
			}
		})
	}
}

func TestFoldTaskCriteriaEmpty(t *testing.T) {
	got, err := fold.Task(taskChain())
	if err != nil {
		t.Fatalf("Task() error = %v", err)
	}
	if got.Criteria == nil {
		t.Fatalf("Criteria = nil, want non-nil empty slice")
	}
	if len(got.Criteria) != 0 {
		t.Fatalf("Criteria = %+v, want empty", got.Criteria)
	}
}

func TestFoldTaskCriteriaConcurrent(t *testing.T) {
	// Two concurrent AddCriterion: bbb and ccc share lamport and time, so the
	// sha tiebreak (bbb < ccc) fixes the append order on every replica.
	diamond := []model.PackCommit{
		mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Type: model.TypeTask, Branch: "main"}),
		mk("bbb", []string{"aaa"}, "bob", 200, 2, model.AddCriterion{ID: "cb", Text: "from-b"}),
		mk("ccc", []string{"aaa"}, "carol", 200, 2, model.AddCriterion{ID: "cc", Text: "from-c"}),
		mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
	}
	want := []model.Criterion{
		{ID: "cb", Text: "from-b", Status: model.CriterionPending},
		{ID: "cc", Text: "from-c", Status: model.CriterionPending},
	}
	for i, input := range permutations(diamond) {
		got, err := fold.Task(input)
		if err != nil {
			t.Fatalf("permutation %d: Task() error = %v", i, err)
		}
		if !reflect.DeepEqual(got.Criteria, want) {
			t.Fatalf("permutation %d: Criteria = %+v, want %+v", i, got.Criteria, want)
		}
	}
}

func TestFoldTaskMembershipLWW(t *testing.T) {
	cases := []struct {
		name         string
		bOp, cOp     model.Op
		bTime, cTime int64
		wantSprint   model.EntityID
		wantProject  model.EntityID
	}{
		{
			name: "later sprint set wins",
			bOp:  model.SetSprint{Sprint: "spr-b"}, cOp: model.SetSprint{Sprint: "spr-c"},
			bTime: 200, cTime: 250, wantSprint: "spr-c",
		},
		{
			name: "earlier sprint set loses",
			bOp:  model.SetSprint{Sprint: "spr-b"}, cOp: model.SetSprint{Sprint: "spr-c"},
			bTime: 250, cTime: 200, wantSprint: "spr-b",
		},
		{
			name: "later sprint clear wins",
			bOp:  model.SetSprint{Sprint: "spr-b"}, cOp: model.SetSprint{Sprint: ""},
			bTime: 200, cTime: 250, wantSprint: "",
		},
		{
			name: "later project set wins",
			bOp:  model.SetProject{Project: "prj-b"}, cOp: model.SetProject{Project: "prj-c"},
			bTime: 200, cTime: 250, wantProject: "prj-c",
		},
		{
			name: "earlier project set loses",
			bOp:  model.SetProject{Project: "prj-b"}, cOp: model.SetProject{Project: "prj-c"},
			bTime: 250, cTime: 200, wantProject: "prj-b",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diamond := []model.PackCommit{
				mk("aaa", nil, "alice", 100, 1, model.CreateTask{Nonce: "n", Type: model.TypeTask, Branch: "main"}),
				mk("bbb", []string{"aaa"}, "bob", tc.bTime, 2, tc.bOp),
				mk("ccc", []string{"aaa"}, "carol", tc.cTime, 2, tc.cOp),
				mk("ddd", []string{"bbb", "ccc"}, "dave", 300, 3),
			}
			for i, input := range permutations(diamond) {
				got, err := fold.Task(input)
				if err != nil {
					t.Fatalf("permutation %d: Task() error = %v", i, err)
				}
				if got.Sprint != tc.wantSprint {
					t.Fatalf("permutation %d: Sprint = %q, want %q", i, got.Sprint, tc.wantSprint)
				}
				if got.Project != tc.wantProject {
					t.Fatalf("permutation %d: Project = %q, want %q", i, got.Project, tc.wantProject)
				}
			}
		})
	}
}

func foldErr(commits []model.PackCommit) error {
	_, err := fold.Fold(commits)
	return err
}

func noteErr(commits []model.PackCommit) error {
	_, err := fold.Note(commits)
	return err
}

func docErr(commits []model.PackCommit) error {
	_, err := fold.Doc(commits)
	return err
}

func logErr(commits []model.PackCommit) error {
	_, err := fold.Log(commits)
	return err
}

func taskErr(commits []model.PackCommit) error {
	_, err := fold.Task(commits)
	return err
}

func sprintErr(commits []model.PackCommit) error {
	_, err := fold.Sprint(commits)
	return err
}

func projectErr(commits []model.PackCommit) error {
	_, err := fold.Project(commits)
	return err
}

func runbookErr(commits []model.PackCommit) error {
	_, err := fold.Runbook(commits)
	return err
}
