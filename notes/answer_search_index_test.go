package notes

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

func searchAnswersOracle(t *testing.T, c *Client, query string, f SearchFilter) []model.Answer {
	t.Helper()
	all, err := c.s.ListAnswers(t.Context(), false, false)
	if err != nil {
		t.Fatalf("ListAnswers: %v", err)
	}
	return rankDocuments(all, query, f, answerRanker)
}

func assertSearchAnswersMatchOracle(t *testing.T, c *Client, name, query string, f SearchFilter) []model.Answer {
	t.Helper()
	got, err := c.SearchAnswers(t.Context(), query, f)
	if err != nil {
		t.Fatalf("%s: SearchAnswers(%q, %+v): %v", name, query, f, err)
	}
	want := searchAnswersOracle(t, c, query, f)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: SearchAnswers(%q, %+v) mismatch:\n got (%d): %+v\nwant (%d): %+v", name, query, f, len(got), got, len(want), want)
	}
	return got
}

func readAnswerSearchIndexMeta(t *testing.T, indexPath string) (epoch string, generation uint64, rowCount int) {
	t.Helper()
	uri := url.URL{Scheme: "file", Path: indexPath}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatalf("open index %s: %v", indexPath, err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close index %s: %v", indexPath, err)
		}
	}()
	var genText string
	if err := db.QueryRowContext(t.Context(), `SELECT epoch, generation FROM meta WHERE singleton = 1`).Scan(&epoch, &genText); err != nil {
		t.Fatalf("read meta from %s: %v", indexPath, err)
	}
	generation, err = strconv.ParseUint(genText, 10, 64)
	if err != nil {
		t.Fatalf("parse generation %q: %v", genText, err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM answers`).Scan(&rowCount); err != nil {
		t.Fatalf("count answers in %s: %v", indexPath, err)
	}
	return epoch, generation, rowCount
}

func TestSearchAnswersIndexDifferential(t *testing.T) {
	c, _ := newWBClient(t)
	ctx := t.Context()
	indexPath := filepath.Join(c.s.RecordsCommonDir(), "cc-notes", "answer-search-v1.sqlite")

	emptyHits := assertSearchAnswersMatchOracle(t, c, "empty store", "redis", SearchFilter{Limit: -1})
	if len(emptyHits) != 0 {
		t.Fatalf("empty store hits = %d, want 0", len(emptyHits))
	}
	if _, err := os.Stat(indexPath); err != nil {
		t.Fatalf("expected index file at %s: %v", indexPath, err)
	}

	mustCreate := func(spec AnswerSpec) model.Answer {
		t.Helper()
		ans, _, err := c.CreateAnswer(ctx, spec)
		if err != nil {
			t.Fatalf("CreateAnswer(%q): %v", spec.Title, err)
		}
		return ans
	}

	cacheDurable := mustCreate(AnswerSpec{
		Title:         "Which Cache backend for session storage?",
		Body:          "Use ReDiS with go clients and io pooling",
		RetrievalText: "Hybrid dense sparse lookup fallback",
		Tags:          []string{"scope:durable", "header:cache"},
	})
	mustCreate(AnswerSpec{
		Title: "Does a spend-cap pause stop the run?",
		Body:  "Yes, pause the and for worker when spend cap hits",
		Tags:  []string{"scope:durable", "header:budget"},
	})
	mustCreate(AnswerSpec{
		Title: "Keep spend separate from cap",
		Body:  "Only split terms appear here, plus ab token",
		Tags:  []string{"scope:ephemeral"},
	})
	daemonAns := mustCreate(AnswerSpec{
		Title: "Which launchd service owns unichat?",
		Body:  `Allow com.yasyf.cc-unichat at /Users/yasyf/repos/claude/worktrees/cc-notes with "strict" NOT OR flag`,
		Tags:  []string{"scope:durable", "header:daemon"},
	})
	mustCreate(AnswerSpec{
		Title: "Separate com yasyf unichat words",
		Body:  "Mentioning com and yasyf and cc-unichat apart without the dotted label",
		Tags:  []string{"scope:durable"},
	})
	mustCreate(AnswerSpec{
		Title: "Multilingual Café and 日本語テスト note",
		Body:  "Contains 日本 two-char term, 雪 single-char term, ÉÉ accents, αβ Greek, and Москва",
		Tags:  []string{"scope:durable", "lang:intl"},
	})
	expiredAns := mustCreate(AnswerSpec{
		Title: "Expired policy on memcached",
		Body:  "Older memcached guidance still searchable until superseded",
		Tags:  []string{"scope:durable"},
	})
	if _, err := c.ExpireAnswer(ctx, expiredAns.ID, "outdated"); err != nil {
		t.Fatalf("ExpireAnswer: %v", err)
	}
	tombstonedAns := mustCreate(AnswerSpec{
		Title: "Deleted memcached policy",
		Body:  "Should never appear after tombstone: tombstone-only-sentinel",
		Tags:  []string{"scope:durable"},
	})
	if _, err := c.RemoveAnswer(ctx, tombstonedAns.ID); err != nil {
		t.Fatalf("RemoveAnswer: %v", err)
	}
	supersededOld := mustCreate(AnswerSpec{
		Title: "Old memcached policy",
		Body:  "Superseded content: superseded-only-sentinel",
		Tags:  []string{"scope:durable"},
	})
	supersededNew := mustCreate(AnswerSpec{
		Title: "Current memcached policy",
		Body:  "Replacement content for memcached",
		Tags:  []string{"scope:durable"},
	})
	if _, err := c.SupersedeAnswer(ctx, supersededOld.ID, supersededNew.ID); err != nil {
		t.Fatalf("SupersedeAnswer: %v", err)
	}
	editableAns := mustCreate(AnswerSpec{
		Title: "Editable answer before mutation",
		Body:  "Initial body carries before-edit-token",
		Tags:  []string{"scope:durable"},
	})
	removableAns := mustCreate(AnswerSpec{
		Title: "Removable answer before deletion",
		Body:  "Will be removed after index warms: remove-after-warm-token",
		Tags:  []string{"scope:durable"},
	})
	liveDeleteAns := mustCreate(AnswerSpec{
		Title: "Live answer pruned directly",
		Body:  "Will vanish directly from tips: vanish-from-tips-token",
		Tags:  []string{"scope:durable"},
	})

	cases := []struct {
		name  string
		query string
		f     SearchFilter
	}{
		{name: "no-hit", query: "zzznomatch999", f: SearchFilter{Limit: -1}},
		{name: "no-hit phrase", query: "zzznomatch999", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "stop words only", query: "the and for", f: SearchFilter{Limit: -1}},
		{name: "stop words phrase", query: "the and for", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "under 3 bytes single", query: "go", f: SearchFilter{Limit: -1}},
		{name: "under 3 bytes phrase", query: "io", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "under 3 bytes multi", query: "go ab", f: SearchFilter{Limit: -1}},
		{name: "multi-word", query: "spend cap pause", f: SearchFilter{Limit: -1}},
		{name: "multi-word limited", query: "spend cap pause", f: SearchFilter{Limit: 1}},
		{name: "mixed case", query: "ReDiS CaChE", f: SearchFilter{Limit: -1}},
		{name: "non-ascii 3+ chars", query: "日本語テスト", f: SearchFilter{Limit: -1}},
		{name: "non-ascii mixed case latin", query: "CAFÉ", f: SearchFilter{Limit: -1}},
		{name: "non-ascii mixed case cyrillic", query: "МОСКВА", f: SearchFilter{Limit: -1}},
		{name: "non-ascii 2 chars 6 bytes", query: "日本", f: SearchFilter{Limit: -1}},
		{name: "non-ascii 2 chars 4 bytes mixed", query: "éé", f: SearchFilter{Limit: -1}},
		{name: "non-ascii 1 char 3 bytes", query: "雪", f: SearchFilter{Limit: -1}},
		{name: "non-ascii 2 chars 4 bytes greek", query: "ΑΒ", f: SearchFilter{Limit: -1}},
		{name: "non-ascii short phrase", query: "日本", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "tag-only scope:durable", query: "scope:durable", f: SearchFilter{Limit: -1}},
		{name: "tag-only uppercase", query: "HEADER:CACHE", f: SearchFilter{Limit: -1}},
		{name: "label filter single", query: "redis", f: SearchFilter{Labels: []string{"scope:durable"}, Limit: -1}},
		{name: "label filter multi", query: "cache", f: SearchFilter{Labels: []string{"scope:durable", "header:cache"}, Limit: -1}},
		{name: "label filter mismatch", query: "redis", f: SearchFilter{Labels: []string{"scope:ephemeral"}, Limit: -1}},
		{name: "retrieval text hit", query: "hybrid dense", f: SearchFilter{Limit: -1}},
		{name: "tombstoned excluded", query: "tombstone-only-sentinel", f: SearchFilter{Limit: -1}},
		{name: "superseded excluded", query: "superseded-only-sentinel", f: SearchFilter{Limit: -1}},
		{name: "expired included", query: "memcached", f: SearchFilter{Limit: -1}},
		{name: "phrase dotted identifier", query: "com.yasyf.cc-unichat", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "non-phrase dotted identifier", query: "com.yasyf.cc-unichat", f: SearchFilter{Limit: -1}},
		{name: "phrase path", query: "/Users/yasyf/repos/claude/worktrees/cc-notes", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "phrase quotes and fts operators", query: `"strict" NOT OR`, f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "phrase spaced", query: "  Spend Cap  ", f: SearchFilter{Limit: -1, Phrase: true}},
		{name: "empty query", query: "", f: SearchFilter{Limit: -1}},
		{name: "whitespace query", query: "   ", f: SearchFilter{Limit: -1}},
		{name: "whitespace phrase", query: "   ", f: SearchFilter{Limit: -1, Phrase: true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertSearchAnswersMatchOracle(t, c, tc.name, tc.query, tc.f)
		})
	}

	if hits := assertSearchAnswersMatchOracle(t, c, "verify dotted hit", "com.yasyf.cc-unichat", SearchFilter{Limit: -1, Phrase: true}); len(hits) != 1 || hits[0].ID != daemonAns.ID {
		t.Fatalf("dotted phrase hits = %+v, want [%s]", hits, daemonAns.ID)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "verify cache label hit", "redis", SearchFilter{Labels: []string{"scope:durable", "header:cache"}, Limit: -1}); len(hits) != 1 || hits[0].ID != cacheDurable.ID {
		t.Fatalf("labeled redis hits = %+v, want [%s]", hits, cacheDurable.ID)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "verify short non-ascii hit", "日本", SearchFilter{Limit: -1}); len(hits) != 1 {
		t.Fatalf("non-ascii 2-char hits = %+v, want 1", hits)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "verify live delete target before delete", "vanish-from-tips-token", SearchFilter{Limit: -1}); len(hits) != 1 || hits[0].ID != liveDeleteAns.ID {
		t.Fatalf("live delete target hits = %+v, want [%s]", hits, liveDeleteAns.ID)
	}

	_, genBeforeEdit, rowsBeforeEdit := readAnswerSearchIndexMeta(t, indexPath)

	clearClientCache(t, c, "folds-v7")
	warmHits, err := c.SearchAnswers(ctx, "com.yasyf.cc-unichat", SearchFilter{Limit: -1, Phrase: true})
	if err != nil {
		t.Fatalf("warm SearchAnswers after clearing folds-v7: %v", err)
	}
	if len(warmHits) != 1 || warmHits[0].ID != daemonAns.ID {
		t.Fatalf("warm SearchAnswers = %+v, want [%s]", warmHits, daemonAns.ID)
	}
	if _, err := os.Stat(filepath.Join(c.s.RecordsCommonDir(), "cc-notes", "folds-v7")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("warm search touched folds-v7: stat err = %v, want not exist", err)
	}

	newBody := "Updated body carries after-edit-token"
	if _, err := c.EditAnswer(ctx, editableAns.ID, AnswerEdit{Body: &newBody}); err != nil {
		t.Fatalf("EditAnswer: %v", err)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "after edit old token", "before-edit-token", SearchFilter{Limit: -1}); len(hits) != 0 {
		t.Fatalf("old token after edit = %+v, want none", hits)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "after edit new token", "after-edit-token", SearchFilter{Limit: -1}); len(hits) != 1 || hits[0].ID != editableAns.ID {
		t.Fatalf("new token after edit = %+v, want [%s]", hits, editableAns.ID)
	}
	_, genAfterEdit, _ := readAnswerSearchIndexMeta(t, indexPath)
	if genAfterEdit <= genBeforeEdit {
		t.Fatalf("generation after edit = %d, want > %d", genAfterEdit, genBeforeEdit)
	}

	removed, err := c.RemoveAnswer(ctx, removableAns.ID)
	if err != nil {
		t.Fatalf("RemoveAnswer after warm: %v", err)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "after tombstone", "remove-after-warm-token", SearchFilter{Limit: -1}); len(hits) != 0 {
		t.Fatalf("tombstoned answer still matched: %+v", hits)
	}
	_, genAfterRemove, _ := readAnswerSearchIndexMeta(t, indexPath)
	if genAfterRemove <= genAfterEdit {
		t.Fatalf("generation after remove = %d, want > %d", genAfterRemove, genAfterEdit)
	}

	if err := c.s.PublishRef(ctx, refs.For(model.KindAnswer, removed.ID), "", removed.Head); err != nil {
		t.Fatalf("PublishRef delete tombstoned: %v", err)
	}
	if err := c.s.PublishRef(ctx, refs.For(model.KindAnswer, liveDeleteAns.ID), "", liveDeleteAns.Head); err != nil {
		t.Fatalf("PublishRef delete live: %v", err)
	}
	if hits := assertSearchAnswersMatchOracle(t, c, "after ref delete", "vanish-from-tips-token", SearchFilter{Limit: -1}); len(hits) != 0 {
		t.Fatalf("deleted live answer still matched: %+v", hits)
	}
	_, genAfterDelete, rowsAfterDelete := readAnswerSearchIndexMeta(t, indexPath)
	if genAfterDelete <= genAfterRemove {
		t.Fatalf("generation after ref delete = %d, want > %d", genAfterDelete, genAfterRemove)
	}
	if rowsAfterDelete != rowsBeforeEdit-2 {
		t.Fatalf("index rows after ref delete = %d, want %d", rowsAfterDelete, rowsBeforeEdit-2)
	}

	epochBeforeReindex, _, _ := readAnswerSearchIndexMeta(t, indexPath)
	if err := c.s.Reindex(ctx); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	assertSearchAnswersMatchOracle(t, c, "after reindex", "after-edit-token", SearchFilter{Limit: -1})
	epochAfterReindex, _, _ := readAnswerSearchIndexMeta(t, indexPath)
	if epochAfterReindex == epochBeforeReindex {
		t.Fatalf("epoch unchanged after reindex: %q", epochAfterReindex)
	}
}

func TestSearchAnswersIndexLongTerm(t *testing.T) {
	c, _ := newWBClient(t)
	ctx := t.Context()

	longQuery := strings.Repeat("a", 33000) + "end"
	longNearMiss := strings.Repeat("a", 33000) + "other"
	unicodeQuery := strings.Repeat("日", 40) + "本"
	unicodeNearMiss := strings.Repeat("日", 40) + "語"

	longHit, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "long hit", Body: longQuery})
	if err != nil {
		t.Fatalf("CreateAnswer(long hit): %v", err)
	}
	if _, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "long near miss", Body: longNearMiss}); err != nil {
		t.Fatalf("CreateAnswer(long near miss): %v", err)
	}
	unicodeHit, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "unicode hit", Body: unicodeQuery})
	if err != nil {
		t.Fatalf("CreateAnswer(unicode hit): %v", err)
	}
	if _, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "unicode near miss", Body: unicodeNearMiss}); err != nil {
		t.Fatalf("CreateAnswer(unicode near miss): %v", err)
	}

	if _, err := c.SearchAnswers(ctx, "aaa", SearchFilter{Limit: -1}); err != nil {
		t.Fatalf("warm SearchAnswers: %v", err)
	}

	cases := []struct {
		name   string
		query  string
		wantID model.EntityID
		phrase bool
	}{
		{name: "long word", query: longQuery, wantID: longHit.ID, phrase: false},
		{name: "long phrase", query: longQuery, wantID: longHit.ID, phrase: true},
		{name: "unicode word", query: unicodeQuery, wantID: unicodeHit.ID, phrase: false},
		{name: "unicode phrase", query: unicodeQuery, wantID: unicodeHit.ID, phrase: true},
	}

	deadline := 500 * time.Millisecond
	if raceEnabled {
		deadline *= 20
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := SearchFilter{Limit: -1, Phrase: tc.phrase}
			want := searchAnswersOracle(t, c, tc.query, f)
			if len(want) != 1 || want[0].ID != tc.wantID {
				t.Fatalf("oracle hits = %d, want [%s]", len(want), tc.wantID)
			}

			searchCtx, cancel := context.WithTimeout(t.Context(), deadline)
			defer cancel()
			got, err := c.SearchAnswers(searchCtx, tc.query, f)
			if err != nil {
				t.Fatalf("SearchAnswers(%s): %v", tc.name, err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("SearchAnswers(%s) mismatch: got %d hits, want %d hits", tc.name, len(got), len(want))
			}
		})
	}
}
