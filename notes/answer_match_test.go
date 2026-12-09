package notes_test

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

func createAnswers(t *testing.T, c *notes.Client, specs ...notes.AnswerSpec) []model.Answer {
	t.Helper()
	made := make([]model.Answer, len(specs))
	for i, spec := range specs {
		answer, _, err := c.CreateAnswer(t.Context(), spec)
		if err != nil {
			t.Fatalf("CreateAnswer %q: %v", spec.Title, err)
		}
		made[i] = answer
	}
	return made
}

func TestMatchAnswersRareWordOutranksCommonWords(t *testing.T) {
	c, _ := newClient(t)
	specs := make([]notes.AnswerSpec, 0, 6)
	specs = append(specs,
		notes.AnswerSpec{Title: "Common match", Body: "deploy service cache", Tags: []string{"scope:durable"}},
		notes.AnswerSpec{Title: "Rare match", Body: "nebula edge note", Tags: []string{"scope:durable"}},
	)
	for i := range 4 {
		specs = append(specs, notes.AnswerSpec{
			Title: fmt.Sprintf("Filler %d", i),
			Body:  "deploy service check",
			Tags:  []string{"scope:durable"},
		})
	}
	createAnswers(t, c, specs...)

	got, err := c.MatchAnswers(t.Context(), "deploy service nebula", notes.SearchFilter{Labels: []string{"scope:durable"}, Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers: %v", err)
	}
	if len(got) < 2 {
		t.Fatalf("got %d matches, want at least 2", len(got))
	}
	if got[0].Answer.Title != "Rare match" {
		t.Fatalf("top match = %q (score %g), want %q", got[0].Answer.Title, got[0].Score, "Rare match")
	}
	if got[0].Score <= got[1].Score {
		t.Fatalf("rare score %g <= runner-up %g", got[0].Score, got[1].Score)
	}
}

func TestMatchAnswersShorterBodyOutranksLongerBody(t *testing.T) {
	c, _ := newClient(t)
	padding := strings.Repeat("filler ", 30)
	createAnswers(t, c,
		notes.AnswerSpec{Title: "Long", Body: padding + "backoff"},
		notes.AnswerSpec{Title: "Short", Body: "use backoff"},
		notes.AnswerSpec{Title: "Other", Body: "unrelated words"},
	)

	got, err := c.MatchAnswers(t.Context(), "backoff", notes.SearchFilter{Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d matches, want 2", len(got))
	}
	if got[0].Answer.Title != "Short" || got[1].Answer.Title != "Long" {
		t.Fatalf("order = [%s, %s], want [Short, Long]", got[0].Answer.Title, got[1].Answer.Title)
	}
	if got[0].Score <= got[1].Score {
		t.Fatalf("short score %g <= long score %g", got[0].Score, got[1].Score)
	}
}

func TestMatchAnswersMatchLabelCountsAsAnswerWords(t *testing.T) {
	c, _ := newClient(t)
	createAnswers(t, c,
		notes.AnswerSpec{Title: "Labeled", Body: "drop", Tags: []string{"match:proxy edge"}},
		notes.AnswerSpec{Title: "Plain", Body: "proxy edge drop"},
		notes.AnswerSpec{Title: "Unrelated", Body: "other words"},
	)

	got, err := c.MatchAnswers(t.Context(), "proxy edge", notes.SearchFilter{Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d matches, want 2", len(got))
	}
	if got[0].Answer.Title != "Plain" || got[1].Answer.Title != "Labeled" {
		t.Fatalf("order = [%s, %s], want [Plain, Labeled]", got[0].Answer.Title, got[1].Answer.Title)
	}
}

func TestMatchAnswersDeterministicOrder(t *testing.T) {
	c, _ := newClient(t)
	createAnswers(t, c,
		notes.AnswerSpec{Title: "Same one", Body: "shared signal token"},
		notes.AnswerSpec{Title: "Same two", Body: "shared signal token"},
		notes.AnswerSpec{Title: "Same six", Body: "shared signal token"},
		notes.AnswerSpec{Title: "Other", Body: "unrelated words"},
	)

	first, err := c.MatchAnswers(t.Context(), "shared signal", notes.SearchFilter{Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers: %v", err)
	}
	if len(first) != 3 {
		t.Fatalf("got %d matches, want 3", len(first))
	}
	for i := 1; i < len(first); i++ {
		prev, cur := first[i-1], first[i]
		if prev.Score != cur.Score {
			t.Fatalf("scores differ for identical answers: %g vs %g", prev.Score, cur.Score)
		}
		if prev.Answer.UpdatedAt < cur.Answer.UpdatedAt || (prev.Answer.UpdatedAt == cur.Answer.UpdatedAt && prev.Answer.ID >= cur.Answer.ID) {
			t.Fatalf("tie-break order broken at %d: %+v before %+v", i, prev.Answer, cur.Answer)
		}
	}
	for call := range 20 {
		got, err := c.MatchAnswers(t.Context(), "shared signal", notes.SearchFilter{Limit: 10})
		if err != nil {
			t.Fatalf("call %d: %v", call, err)
		}
		if len(got) != len(first) {
			t.Fatalf("call %d len = %d, want %d", call, len(got), len(first))
		}
		for i := range first {
			if got[i].Answer.ID != first[i].Answer.ID || got[i].Score != first[i].Score {
				t.Fatalf("call %d mismatch at %d: got %s (%g), want %s (%g)", call, i, got[i].Answer.ID, got[i].Score, first[i].Answer.ID, first[i].Score)
			}
		}
	}
}

func TestMatchAnswersExcludesZeroScoreAnswers(t *testing.T) {
	c, _ := newClient(t)
	createAnswers(t, c,
		notes.AnswerSpec{Title: "Zebra", Body: "stripes"},
		notes.AnswerSpec{Title: "Cache", Body: "redis"},
	)

	for _, text := range []string{"", "403 -->", "unmatched"} {
		got, err := c.MatchAnswers(t.Context(), text, notes.SearchFilter{Limit: 10})
		if err != nil {
			t.Fatalf("MatchAnswers(%q): %v", text, err)
		}
		if len(got) != 0 {
			t.Fatalf("MatchAnswers(%q) returned %d matches, want 0", text, len(got))
		}
	}
	got, err := c.MatchAnswers(t.Context(), "zebra", notes.SearchFilter{Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers: %v", err)
	}
	if len(got) != 1 || got[0].Answer.Title != "Zebra" || got[0].Score <= 0 {
		t.Fatalf("got %+v, want only Zebra with positive score", got)
	}
}

func TestMatchAnswersMatchesCCXBM25Scores(t *testing.T) {
	c, _ := newClient(t)
	createAnswers(t, c,
		notes.AnswerSpec{Title: "the quick", Body: "brown fox"},
		notes.AnswerSpec{Title: "quick fox", Body: "jumps"},
		notes.AnswerSpec{Title: "lazy dog", Body: "sleeps"},
	)

	for _, tc := range []struct {
		query  string
		scores map[string]float64
	}{
		{"quick", map[string]float64{"quick fox": 0.1968601644039154, "the quick": 0.17247839272022247}},
		{"quick fox", map[string]float64{"quick fox": 0.3937203288078308, "the quick": 0.34495678544044495}},
	} {
		got, err := c.MatchAnswers(t.Context(), tc.query, notes.SearchFilter{Limit: 10})
		if err != nil {
			t.Fatalf("MatchAnswers(%q): %v", tc.query, err)
		}
		if len(got) != 2 || got[0].Answer.Title != "quick fox" || got[1].Answer.Title != "the quick" {
			t.Fatalf("query %q: got %+v", tc.query, got)
		}
		for _, match := range got {
			want := tc.scores[match.Answer.Title]
			if math.Abs(match.Score-want) > 1e-6 {
				t.Errorf("query %q title %q: score = %.16f, want %.16f", tc.query, match.Answer.Title, match.Score, want)
			}
		}
	}
}

func TestMatchAnswersIdentifierSplittingAndLifecycleFilters(t *testing.T) {
	c, _ := newClient(t)
	made := createAnswers(t, c,
		notes.AnswerSpec{Title: "getHTTPResponse", Body: "cache_writes", Tags: []string{"scope:durable"}},
		notes.AnswerSpec{Title: "Expired", Body: "http cache", Tags: []string{"scope:durable"}},
		notes.AnswerSpec{Title: "Superseded", Body: "http cache", Tags: []string{"scope:durable"}},
		notes.AnswerSpec{Title: "Deleted", Body: "http cache", Tags: []string{"scope:durable"}},
		notes.AnswerSpec{Title: "Unlabeled", Body: "http cache"},
	)
	if _, err := c.ExpireAnswer(t.Context(), made[1].ID, "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SupersedeAnswer(t.Context(), made[2].ID, made[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveAnswer(t.Context(), made[3].ID); err != nil {
		t.Fatal(err)
	}

	got, err := c.MatchAnswers(t.Context(), "http cache", notes.SearchFilter{Labels: []string{"scope:durable"}, Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers: %v", err)
	}
	if len(got) != 1 || got[0].Answer.ID != made[0].ID {
		t.Fatalf("got %+v, want only %s", got, made[0].ID)
	}

	all, err := c.MatchAnswers(t.Context(), "http cache", notes.SearchFilter{Limit: 1})
	if err != nil {
		t.Fatalf("MatchAnswers with limit 1: %v", err)
	}
	if len(all) != 1 || !slices.Contains([]model.EntityID{made[0].ID, made[4].ID}, all[0].Answer.ID) {
		t.Fatalf("limit 1 got %+v", all)
	}
}

func TestMatchAnswersMatchesRetrievalTextOnMisspelledBody(t *testing.T) {
	c, _ := newClient(t)
	made := createAnswers(t, c,
		notes.AnswerSpec{Title: "Budget?", Body: "nonraise it by 2500", Tags: []string{"scope:durable"}},
		notes.AnswerSpec{Title: "Cache?", Body: "use redis", Tags: []string{"scope:durable"}},
	)
	before, err := c.MatchAnswers(t.Context(), "raise spend cap", notes.SearchFilter{Labels: []string{"scope:durable"}, Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers before: %v", err)
	}
	if len(before) != 0 {
		t.Fatalf("before = %+v, want 0 matches", before)
	}
	rt := "Spend cap: no, raise the spend cap by 2500."
	if _, err := c.EditAnswer(t.Context(), made[0].ID, notes.AnswerEdit{RetrievalText: &rt}); err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	after, err := c.MatchAnswers(t.Context(), "raise spend cap", notes.SearchFilter{Labels: []string{"scope:durable"}, Limit: 10})
	if err != nil {
		t.Fatalf("MatchAnswers after: %v", err)
	}
	if len(after) != 1 || after[0].Answer.ID != made[0].ID || after[0].Score <= 0 {
		t.Fatalf("after = %+v, want %s with positive score", after, made[0].ID)
	}
}
