package notes

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/render"
	"github.com/yasyf/cc-notes/model"
)

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func indexAnswerChanges(t *testing.T, changes []AnswerChange) map[string]AnswerChange {
	t.Helper()
	out := make(map[string]AnswerChange, len(changes))
	for _, change := range changes {
		if _, dup := out[change.ID]; dup {
			t.Fatalf("duplicate change for %s", change.ID)
		}
		out[change.ID] = change
	}
	return out
}

func assertMemberChange(t *testing.T, change AnswerChange, id model.EntityID, title, body, retrievalText string) {
	t.Helper()
	wantText := render.AnswerMarkdown(title, body, retrievalText)
	want := AnswerChange{
		ID:         string(id),
		Member:     true,
		TextDigest: sha256Hex(wantText),
		Title:      title,
		Body:       body,
		Text:       wantText,
	}
	if change != want {
		t.Fatalf("change = %+v\nwant   = %+v", change, want)
	}
}

func TestAnswerChangesEveryWritePath(t *testing.T) {
	c, dir := newWBClient(t)
	ctx := t.Context()
	filter := AnswerCorpusFilter{Labels: []string{"from:owner", "scope:durable"}}
	matchingTags := []string{"from:owner", "scope:durable"}

	untouched, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "untouched",
		Body:  "never edited",
		Tags:  matchingTags,
	})
	if err != nil {
		t.Fatal(err)
	}
	initial, cursor, reset, err := c.AnswerChanges(ctx, filter, AnswerFeedCursor{})
	if err != nil {
		t.Fatal(err)
	}
	if !reset || cursor.Epoch == "" || len(initial) != 1 {
		t.Fatalf("initial = reset:%t cursor:%+v changes:%+v", reset, cursor, initial)
	}
	assertMemberChange(t, initial[0], untouched.ID, "untouched", "never edited", "")

	added, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "added question",
		Body:  "added answer",
		Tags:  matchingTags,
	})
	if err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err := c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 {
		t.Fatalf("after add = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	assertMemberChange(t, changes[0], added.ID, "added question", "added answer", "")
	cursor = next

	newTitle := "edited question"
	newBody := "edited answer"
	retrieval := "edited question: edited answer"
	if _, err := c.EditAnswer(ctx, added.ID, AnswerEdit{
		Title:         &newTitle,
		Body:          &newBody,
		RetrievalText: &retrieval,
	}); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 {
		t.Fatalf("after edit = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	assertMemberChange(t, changes[0], added.ID, newTitle, newBody, retrieval)
	cursor = next

	if _, err := c.EditAnswer(ctx, added.ID, AnswerEdit{RemoveTags: []string{"from:owner"}}); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 || changes[0] != (AnswerChange{ID: string(added.ID)}) {
		t.Fatalf("after label remove = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	cursor = next

	if _, err := c.EditAnswer(ctx, added.ID, AnswerEdit{AddTags: []string{"from:owner"}}); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 {
		t.Fatalf("after label add = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	assertMemberChange(t, changes[0], added.ID, newTitle, newBody, retrieval)
	cursor = next

	replacement, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "replacement question",
		Body:  "replacement answer",
		Tags:  matchingTags,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SupersedeAnswer(ctx, added.ID, replacement.ID); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 2 {
		t.Fatalf("after supersede = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	byID := indexAnswerChanges(t, changes)
	if byID[string(added.ID)] != (AnswerChange{ID: string(added.ID)}) {
		t.Fatalf("superseded change = %+v; want non-member", byID[string(added.ID)])
	}
	assertMemberChange(t, byID[string(replacement.ID)], replacement.ID, "replacement question", "replacement answer", "")
	cursor = next

	if _, err := c.UnsupersedeAnswer(ctx, added.ID, replacement.ID); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 {
		t.Fatalf("after unsupersede = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	assertMemberChange(t, changes[0], added.ID, newTitle, newBody, retrieval)
	cursor = next

	if _, err := c.RemoveAnswer(ctx, replacement.ID); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 || changes[0] != (AnswerChange{ID: string(replacement.ID)}) {
		t.Fatalf("after rm = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	cursor = next

	bare := gittest.InitBare(t)
	peer, peerDir := newWBClient(t)
	gittest.Git(t, dir, "remote", "add", "origin", bare)
	gittest.Git(t, peerDir, "remote", "add", "origin", bare)

	imported, _, err := peer.CreateAnswer(ctx, AnswerSpec{
		Title: "remote question",
		Body:  "remote answer",
		Tags:  matchingTags,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Sync(ctx, SyncOptions{Remote: "origin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sync(ctx, SyncOptions{Remote: "origin"}); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 {
		t.Fatalf("after sync import = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	assertMemberChange(t, changes[0], imported.ID, "remote question", "remote answer", "")
	cursor = next

	updatedRemoteBody := "remote answer v2"
	if _, err := peer.EditAnswer(ctx, imported.ID, AnswerEdit{Body: &updatedRemoteBody}); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Sync(ctx, SyncOptions{Remote: "origin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sync(ctx, SyncOptions{Remote: "origin"}); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err = c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq <= cursor.Seq || len(changes) != 1 {
		t.Fatalf("after sync update = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	assertMemberChange(t, changes[0], imported.ID, "remote question", updatedRemoteBody, "")
}

func TestAnswerChangesReindexResetsWithFullMemberSet(t *testing.T) {
	c, _ := newWBClient(t)
	ctx := t.Context()
	filter := AnswerCorpusFilter{Labels: []string{"from:owner", "scope:durable"}}
	matchingTags := []string{"from:owner", "scope:durable"}

	liveA, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "live a", Body: "body a", Tags: matchingTags})
	if err != nil {
		t.Fatal(err)
	}
	liveB, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "live b", Body: "body b", Tags: matchingTags})
	if err != nil {
		t.Fatal(err)
	}
	superseded, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "old", Body: "old body", Tags: matchingTags})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SupersedeAnswer(ctx, superseded.ID, liveA.ID); err != nil {
		t.Fatal(err)
	}
	deleted, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "deleted", Body: "gone", Tags: matchingTags})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveAnswer(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "unlabelled", Body: "skip"}); err != nil {
		t.Fatal(err)
	}

	_, before, reset, err := c.AnswerChanges(ctx, filter, AnswerFeedCursor{})
	if err != nil || !reset || before.Epoch == "" {
		t.Fatalf("before reindex = reset:%t cursor:%+v err:%v", reset, before, err)
	}

	if err := c.s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}

	changes, after, reset, err := c.AnswerChanges(ctx, filter, before)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || after.Epoch == "" || after.Epoch == before.Epoch || len(changes) != 2 {
		t.Fatalf("after reindex = reset:%t before:%+v after:%+v changes:%+v", reset, before, after, changes)
	}
	byID := indexAnswerChanges(t, changes)
	assertMemberChange(t, byID[string(liveA.ID)], liveA.ID, "live a", "body a", "")
	assertMemberChange(t, byID[string(liveB.ID)], liveB.ID, "live b", "body b", "")

	caughtUp, same, reset, err := c.AnswerChanges(ctx, filter, after)
	if err != nil || reset || same != after || len(caughtUp) != 0 {
		t.Fatalf("post-reindex catch-up = reset:%t cursor:%+v changes:%+v err:%v", reset, same, caughtUp, err)
	}
}

func TestAnswerChangesMatchesOpenAnswerCorpusDigestsAndMembership(t *testing.T) {
	c, _ := newWBClient(t)
	ctx := t.Context()

	liveUnicode, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title:         "Spend cap 雪🙂?",
		Body:          "raise it by 2500\n",
		RetrievalText: "Spend cap: raise the cap by 2500.",
		Tags:          []string{"from:owner", "scope:durable", "program:test"},
		Anchors:       AnchorSpec{Branches: []string{"main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	liveEmptyBody, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "empty body",
		Body:  "",
		Tags:  []string{"from:owner", "scope:durable", "program:test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	branchOnly, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title:   "branch anchored",
		Body:    "only via branch",
		Tags:    []string{"scope:durable", "program:other"},
		Anchors: AnchorSpec{Branches: []string{"main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	expired, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "expired answer",
		Body:  "marked stale",
		Tags:  []string{"from:owner", "scope:durable", "program:test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExpireAnswer(ctx, expired.ID, "out of date"); err != nil {
		t.Fatal(err)
	}
	superseded, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "superseded answer",
		Body:  "replaced",
		Tags:  []string{"from:owner", "scope:durable", "program:test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SupersedeAnswer(ctx, superseded.ID, liveUnicode.ID); err != nil {
		t.Fatal(err)
	}
	deleted, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "deleted answer",
		Body:  "removed",
		Tags:  []string{"from:owner", "scope:durable", "program:test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveAnswer(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "unlabelled answer",
		Body:  "no tags at all",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateAnswer(ctx, AnswerSpec{
		Title: "owner only",
		Body:  "missing scope:durable",
		Tags:  []string{"from:owner", "program:test"},
	}); err != nil {
		t.Fatal(err)
	}

	assertMatchesCorpus := func(t *testing.T, f AnswerCorpusFilter, wantMemberIDs []model.EntityID) {
		t.Helper()
		f.CacheDir = t.TempDir()
		cut, err := c.OpenAnswerCorpus(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := cut.Close(); err != nil {
				t.Error(err)
			}
		}()

		changes, _, reset, err := c.AnswerChanges(ctx, f, AnswerFeedCursor{})
		if err != nil {
			t.Fatal(err)
		}
		if !reset {
			t.Fatal("zero cursor did not reset")
		}
		if len(changes) != len(cut.Records) || len(changes) != len(wantMemberIDs) {
			t.Fatalf("member counts: feed=%d corpus=%d want=%d", len(changes), len(cut.Records), len(wantMemberIDs))
		}
		byID := indexAnswerChanges(t, changes)
		gotIDs := make([]model.EntityID, 0, len(cut.Records))
		for _, rec := range cut.Records {
			gotIDs = append(gotIDs, rec.ID)
			change, ok := byID[string(rec.ID)]
			if !ok {
				t.Fatalf("corpus member %s missing from feed reset", rec.ID)
			}
			wantText, err := cut.Text(ctx, rec.ShortID)
			if err != nil {
				t.Fatal(err)
			}
			if !change.Member || change.TextDigest != rec.TextDigest || change.Text != wantText || sha256Hex(change.Text) != rec.TextDigest {
				t.Fatalf("member %s mismatch:\n feed  = %+v\n corpus = digest %s text %q", rec.ID, change, rec.TextDigest, wantText)
			}
		}
		wantSorted := slices.Clone(wantMemberIDs)
		slices.Sort(gotIDs)
		slices.Sort(wantSorted)
		if !slices.Equal(gotIDs, wantSorted) {
			t.Fatalf("members = %v; want %v", gotIDs, wantSorted)
		}
	}

	t.Run("labels", func(t *testing.T) {
		assertMatchesCorpus(t,
			AnswerCorpusFilter{Labels: []string{"from:owner", "scope:durable"}},
			[]model.EntityID{liveUnicode.ID, liveEmptyBody.ID, expired.ID},
		)
	})
	t.Run("program and branch", func(t *testing.T) {
		assertMatchesCorpus(t,
			AnswerCorpusFilter{Program: "test", Branch: "main"},
			[]model.EntityID{liveUnicode.ID, liveEmptyBody.ID, branchOnly.ID, expired.ID},
		)
	})
	t.Run("program only", func(t *testing.T) {
		assertMatchesCorpus(t,
			AnswerCorpusFilter{Program: "test"},
			[]model.EntityID{liveUnicode.ID, liveEmptyBody.ID, expired.ID},
		)
	})

	t.Run("incremental digest matches OpenAnswerCorpus", func(t *testing.T) {
		filter := AnswerCorpusFilter{Labels: []string{"from:owner", "scope:durable"}}
		_, cursor, _, err := c.AnswerChanges(ctx, filter, AnswerFeedCursor{})
		if err != nil {
			t.Fatal(err)
		}
		updatedBody := "updated body after cursor"
		updatedRT := "updated retrieval text"
		if _, err := c.EditAnswer(ctx, liveEmptyBody.ID, AnswerEdit{Body: &updatedBody, RetrievalText: &updatedRT}); err != nil {
			t.Fatal(err)
		}
		changes, _, reset, err := c.AnswerChanges(ctx, filter, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if reset || len(changes) != 1 || changes[0].ID != string(liveEmptyBody.ID) {
			t.Fatalf("incremental edit = reset:%t changes:%+v", reset, changes)
		}
		cut, err := c.OpenAnswerCorpus(ctx, AnswerCorpusFilter{Labels: filter.Labels, CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := cut.Close(); err != nil {
				t.Error(err)
			}
		}()
		var matched *AnswerCorpusRecord
		for i := range cut.Records {
			if cut.Records[i].ID == liveEmptyBody.ID {
				matched = &cut.Records[i]
				break
			}
		}
		if matched == nil {
			t.Fatalf("edited answer %s missing from OpenAnswerCorpus", liveEmptyBody.ID)
		}
		wantText, err := cut.Text(ctx, matched.ShortID)
		if err != nil {
			t.Fatal(err)
		}
		if changes[0].TextDigest != matched.TextDigest || changes[0].Text != wantText {
			t.Fatalf("incremental digest/text = %+v; corpus digest=%s text=%q", changes[0], matched.TextDigest, wantText)
		}
	})
}

func TestAnswerChangesManyWritesNeverReset(t *testing.T) {
	c, _ := newWBClient(t)
	ctx := t.Context()
	filter := AnswerCorpusFilter{Labels: []string{"from:owner", "scope:durable"}}
	tags := []string{"from:owner", "scope:durable"}

	seed, _, err := c.CreateAnswer(ctx, AnswerSpec{Title: "seed", Body: "body", Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	_, cursor, reset, err := c.AnswerChanges(ctx, filter, AnswerFeedCursor{})
	if err != nil || !reset || cursor.Epoch == "" {
		t.Fatalf("initial = reset:%t cursor:%+v err:%v", reset, cursor, err)
	}
	initialEpoch := cursor.Epoch

	ids := make([]model.EntityID, 0, 21)
	ids = append(ids, seed.ID)
	for i := range 20 {
		created, _, err := c.CreateAnswer(ctx, AnswerSpec{
			Title: fmt.Sprintf("q-%d", i),
			Body:  fmt.Sprintf("a-%d", i),
			Tags:  tags,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, created.ID)
		changes, next, gotReset, err := c.AnswerChanges(ctx, filter, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if gotReset || next.Epoch != initialEpoch || next.Seq <= cursor.Seq || len(changes) != 1 || changes[0].ID != string(created.ID) || !changes[0].Member {
			t.Fatalf("create %d = reset:%t next:%+v changes:%+v", i, gotReset, next, changes)
		}
		cursor = next
	}

	editedBody := "updated seed body"
	if _, err := c.EditAnswer(ctx, ids[0], AnswerEdit{Body: &editedBody}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveAnswer(ctx, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SupersedeAnswer(ctx, ids[2], ids[3]); err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{string(ids[0]), string(ids[1]), string(ids[2])}
	slices.Sort(wantIDs)
	changes, next, reset, err := c.AnswerChanges(ctx, filter, cursor)
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, len(changes))
	for i, change := range changes {
		gotIDs[i] = change.ID
	}
	if reset || next.Epoch != initialEpoch || next.Seq <= cursor.Seq || !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("multi-op delta = reset:%t next:%+v gotIDs:%v want:%v", reset, next, gotIDs, wantIDs)
	}
	byID := indexAnswerChanges(t, changes)
	assertMemberChange(t, byID[string(ids[0])], ids[0], "seed", editedBody, "")
	if byID[string(ids[1])] != (AnswerChange{ID: string(ids[1])}) {
		t.Fatalf("removed change = %+v; want non-member", byID[string(ids[1])])
	}
	if byID[string(ids[2])] != (AnswerChange{ID: string(ids[2])}) {
		t.Fatalf("superseded change = %+v; want non-member", byID[string(ids[2])])
	}

	empty, same, reset, err := c.AnswerChanges(ctx, filter, next)
	if err != nil || reset || same != next || len(empty) != 0 {
		t.Fatalf("caught up = reset:%t next:%+v changes:%+v err:%v", reset, same, empty, err)
	}
}
