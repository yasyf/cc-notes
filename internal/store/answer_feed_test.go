package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/render"
	"github.com/yasyf/cc-notes/model"
)

func openAnswerMetadataDB(t *testing.T, s *Store, readOnly bool) (queryMetadataSource, *bolt.DB) {
	t.Helper()
	q, err := queryMetadataIdentity(t.Context(), s, model.KindAnswer)
	if err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(q.indexPath(), 0o600, &bolt.Options{ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	return q, db
}

func answerChangeIDs(changes []AnswerChange) []string {
	ids := make([]string, len(changes))
	for i, change := range changes {
		ids[i] = change.ID
	}
	return ids
}

func TestAnswerFeedLazyCreationMissingBucketAndMissingEpoch(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	a := corpusAnswer(t, s, "first", "body one", labels, nil)
	b := corpusAnswer(t, s, "second", "body two", labels, nil)
	corpusAnswer(t, s, "other", "body three", []string{"scope:durable", "program:other"}, nil)

	q, db := openAnswerMetadataDB(t, s, true)
	var initialEpoch string
	var writer []byte
	var entrySeq uint64
	if err := db.View(func(tx *bolt.Tx) error {
		bucket := queryMetadataBinding(tx, q.binding)
		feed := bucket.Bucket(queryMetadataAnswerFeedBucket)
		if feed == nil {
			t.Fatal("answer-feed bucket missing after answer writes")
		}
		initialEpoch = string(feed.Get(answerFeedEpochKey))
		writer = bytes.Clone(feed.Get(answerFeedWriterKey))
		entries := feed.Bucket(answerFeedEntriesBucket)
		if entries == nil {
			t.Fatal("answer-feed entries bucket missing")
		}
		entrySeq = entries.Sequence()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if len(initialEpoch) != 32 || !bytes.Equal(writer, answerFeedWriterVersion) || entrySeq != 3 {
		t.Fatalf("feed header = epoch %q writer %q seq %d; want 32-hex, %q, 3", initialEpoch, writer, entrySeq, answerFeedWriterVersion)
	}

	changes, cursor, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{string(a.ID), string(b.ID)}
	slices.Sort(wantIDs)
	if !reset || cursor.Epoch != initialEpoch || cursor.Seq != 3 || !slices.Equal(answerChangeIDs(changes), wantIDs) {
		t.Fatalf("initial reset = reset:%t cursor:%+v changes:%+v", reset, cursor, changes)
	}

	_, db = openAnswerMetadataDB(t, s, false)
	if err := db.Update(func(tx *bolt.Tx) error {
		return queryMetadataBinding(tx, q.binding).DeleteBucket(queryMetadataAnswerFeedBucket)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_, txBefore := queryIndexGeneration(t, q)
	changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || next != (AnswerFeedCursor{}) || !slices.Equal(answerChangeIDs(changes), wantIDs) {
		t.Fatalf("missing feed bucket = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	for _, change := range changes {
		if !change.Member || change.Text == "" || change.TextDigest != answerCorpusDigest([]byte(change.Text)) {
			t.Fatalf("unexpected reset member = %+v", change)
		}
	}
	if _, txAfter := queryIndexGeneration(t, q); txAfter != txBefore {
		t.Fatalf("missing feed bucket read wrote bbolt: tx %d -> %d", txBefore, txAfter)
	}
	_, db = openAnswerMetadataDB(t, s, true)
	if err := db.View(func(tx *bolt.Tx) error {
		if queryMetadataBinding(tx, q.binding).Bucket(queryMetadataAnswerFeedBucket) != nil {
			t.Fatal("missing feed bucket was created during read")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*bolt.Bucket) error
	}{
		{
			name: "missing epoch",
			mutate: func(feed *bolt.Bucket) error {
				if err := feed.Delete(answerFeedEpochKey); err != nil {
					return err
				}
				return feed.Put(answerFeedWriterKey, answerFeedWriterVersion)
			},
		},
		{
			name: "stale writer marker",
			mutate: func(feed *bolt.Bucket) error {
				if err := feed.Put(answerFeedEpochKey, []byte(initialEpoch)); err != nil {
					return err
				}
				return feed.Put(answerFeedWriterKey, []byte("11.0"))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, db := openAnswerMetadataDB(t, s, false)
			if err := db.Update(func(tx *bolt.Tx) error {
				feed, err := queryMetadataBinding(tx, q.binding).CreateBucketIfNotExists(queryMetadataAnswerFeedBucket)
				if err != nil {
					return err
				}
				if _, err := feed.CreateBucketIfNotExists(answerFeedEntriesBucket); err != nil {
					return err
				}
				return tc.mutate(feed)
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			_, before := queryIndexGeneration(t, q)
			got, gotNext, gotReset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
			if err != nil {
				t.Fatal(err)
			}
			if !gotReset || gotNext != (AnswerFeedCursor{}) || !slices.Equal(answerChangeIDs(got), wantIDs) {
				t.Fatalf("%s = reset:%t next:%+v changes:%+v", tc.name, gotReset, gotNext, got)
			}
			if _, after := queryIndexGeneration(t, q); after != before {
				t.Fatalf("%s read wrote bbolt: tx %d -> %d", tc.name, before, after)
			}
		})
	}

	c := corpusAnswer(t, s, "third", "body three", labels, nil)
	wantAll := append(slices.Clone(wantIDs), string(c.ID))
	slices.Sort(wantAll)
	changes, reopened, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || reopened.Epoch == "" || reopened.Epoch == initialEpoch || reopened.Seq != 1 || !slices.Equal(answerChangeIDs(changes), wantAll) {
		t.Fatalf("after lazy recreate = reset:%t cursor:%+v changes:%+v", reset, reopened, changes)
	}
}

func TestAnswerFeedNormalReadDoesNotWriteBbolt(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	corpusAnswer(t, s, "first", "one", labels, nil)

	_, cursor, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil || !reset || cursor.Epoch == "" {
		t.Fatalf("initial cursor = %+v reset:%t err:%v", cursor, reset, err)
	}

	second := corpusAnswer(t, s, "second", "two", labels, nil)
	q, err := queryMetadataIdentity(ctx, s, model.KindAnswer)
	if err != nil {
		t.Fatal(err)
	}
	genBefore, txBefore := queryIndexGeneration(t, q)

	changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq != cursor.Seq+1 || len(changes) != 1 || changes[0].ID != string(second.ID) || !changes[0].Member {
		t.Fatalf("incremental read = reset:%t next:%+v changes:%+v", reset, next, changes)
	}

	empty, same, reset, err := s.AnswerChanges(ctx, "", "", labels, next)
	if err != nil {
		t.Fatal(err)
	}
	if reset || same != next || len(empty) != 0 {
		t.Fatalf("caught-up read = reset:%t next:%+v changes:%+v", reset, same, empty)
	}

	genAfter, txAfter := queryIndexGeneration(t, q)
	if genAfter != genBefore || txAfter != txBefore {
		t.Fatalf("normal AnswerChanges wrote bbolt: gen %s->%s tx %d->%d", genBefore, genAfter, txBefore, txAfter)
	}
}

func TestAnswerFeedDirectRefDeleteAndDeduplication(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	a := corpusAnswer(t, s, "alpha", "body a", labels, nil)
	b := corpusAnswer(t, s, "beta", "body b", labels, nil)

	_, cursor, _, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil {
		t.Fatal(err)
	}

	appendOps(t, s, answerRef(a.ID), model.SetTitle{Title: "alpha v2"})
	appendOps(t, s, answerRef(a.ID), model.SetBody{Body: "body a v2"})
	appendOps(t, s, answerRef(a.ID), model.AddTag{Tag: "extra"})
	if err := s.PublishRef(ctx, answerRef(b.ID), "", b.Head); err != nil {
		t.Fatal(err)
	}

	changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != cursor.Epoch || next.Seq != cursor.Seq+4 || len(changes) != 2 {
		t.Fatalf("deduplicated delta = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	byID := make(map[string]AnswerChange, len(changes))
	for _, change := range changes {
		byID[change.ID] = change
	}
	wantText := render.AnswerMarkdown("alpha v2", "body a v2", "")
	wantA := AnswerChange{
		ID:         string(a.ID),
		Member:     true,
		TextDigest: answerCorpusDigest([]byte(wantText)),
		Title:      "alpha v2",
		Body:       "body a v2",
		Text:       wantText,
	}
	if got := byID[string(a.ID)]; got != wantA {
		t.Fatalf("change[a] = %+v; want %+v", got, wantA)
	}
	wantB := AnswerChange{ID: string(b.ID)}
	if got := byID[string(b.ID)]; got != wantB {
		t.Fatalf("change[b] = %+v; want %+v", got, wantB)
	}

	if err := s.PublishRef(ctx, answerRef(b.ID), b.Head, ""); err != nil {
		t.Fatal(err)
	}
	restored, next2, reset, err := s.AnswerChanges(ctx, "", "", labels, next)
	if err != nil {
		t.Fatal(err)
	}
	wantBText := render.AnswerMarkdown("beta", "body b", "")
	if reset || next2.Seq != next.Seq+1 || len(restored) != 1 || restored[0] != (AnswerChange{
		ID:         string(b.ID),
		Member:     true,
		TextDigest: answerCorpusDigest([]byte(wantBText)),
		Title:      "beta",
		Body:       "body b",
		Text:       wantBText,
	}) {
		t.Fatalf("restored ref delta = reset:%t next:%+v changes:%+v", reset, next2, restored)
	}
}

func TestAnswerFeedStaleBindingCatchUpViaSynchronizeSource(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	corpusAnswer(t, s, "before", "one", labels, nil)

	q, db := openAnswerMetadataDB(t, s, true)
	var beforeToken []byte
	if err := db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		beforeToken = bytes.Clone(root.Get(sourceHeadKey))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_, cursor, _, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil {
		t.Fatal(err)
	}
	caught := corpusAnswer(t, s, "caught up", "synced via source", labels, nil)

	_, db = openAnswerMetadataDB(t, s, false)
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := deleteQueryMetadata(ctx, tx, q.binding, caught.ID); err != nil {
			return err
		}
		feed := queryMetadataBinding(tx, q.binding).Bucket(queryMetadataAnswerFeedBucket)
		entries := feed.Bucket(answerFeedEntriesBucket)
		c := entries.Cursor()
		start := binary.BigEndian.AppendUint64(nil, cursor.Seq+1)
		for key, _ := c.Seek(start); key != nil; key, _ = c.Seek(start) {
			if err := c.Delete(); err != nil {
				return err
			}
		}
		if err := entries.SetSequence(cursor.Seq); err != nil {
			return err
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		return root.Put(querySourceKey(q.binding), beforeToken)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	wantText := render.AnswerMarkdown("caught up", "synced via source", "")
	if reset || next.Epoch != cursor.Epoch || next.Seq != cursor.Seq+1 || len(changes) != 1 || changes[0] != (AnswerChange{
		ID:         string(caught.ID),
		Member:     true,
		TextDigest: answerCorpusDigest([]byte(wantText)),
		Title:      "caught up",
		Body:       "synced via source",
		Text:       wantText,
	}) {
		t.Fatalf("stale catch-up = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
}

func TestAnswerFeedPruningAtDefaultCapAndEndToEnd(t *testing.T) {
	t.Run("default cap", func(t *testing.T) {
		db := newQueryMetadataDB(t)
		if err := db.Update(func(tx *bolt.Tx) error {
			binding, err := ensureQueryMetadataBinding(tx, "binding")
			if err != nil {
				return err
			}
			for i := range 10005 {
				if err := appendAnswerFeed(binding, model.EntityID(fmt.Sprintf("%040d", i))); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.View(func(tx *bolt.Tx) error {
			epoch, entries := readAnswerFeedHeader(queryMetadataBinding(tx, "binding"))
			if epoch == "" || entries == nil {
				t.Fatalf("header = epoch %q entries %v", epoch, entries)
			}
			c := entries.Cursor()
			firstKey, _ := c.First()
			lastKey, _ := c.Last()
			count := 0
			for key, _ := c.First(); key != nil; key, _ = c.Next() {
				count++
			}
			if count != 10000 || binary.BigEndian.Uint64(firstKey) != 6 || binary.BigEndian.Uint64(lastKey) != 10005 || entries.Sequence() != 10005 {
				t.Fatalf("pruned range = count:%d first:%d last:%d seq:%d", count, binary.BigEndian.Uint64(firstKey), binary.BigEndian.Uint64(lastKey), entries.Sequence())
			}
			for _, tc := range []struct {
				seq  uint64
				want bool
			}{
				{seq: 0, want: false},
				{seq: 5, want: false},
				{seq: 6, want: true},
				{seq: 10005, want: true},
				{seq: 10006, want: false},
			} {
				lastSeq, retained := feedCursorRetained(epoch, entries, AnswerFeedCursor{Epoch: epoch, Seq: tc.seq})
				if lastSeq != 10005 || retained != tc.want {
					t.Fatalf("feedCursorRetained(%d) = %d, %t; want 10005, %t", tc.seq, lastSeq, retained, tc.want)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("end to end", func(t *testing.T) {
		origCap := answerFeedCap
		answerFeedCap = 3
		t.Cleanup(func() { answerFeedCap = origCap })

		s := initStore(t)
		ctx := t.Context()
		labels := []string{"scope:durable", "program:test"}
		a1 := corpusAnswer(t, s, "a1", "one", labels, nil)
		_, c1, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
		if err != nil || !reset || c1.Seq != 1 {
			t.Fatalf("c1 = %+v reset:%t err:%v", c1, reset, err)
		}

		a2 := corpusAnswer(t, s, "a2", "two", labels, nil)
		got2, c2, reset, err := s.AnswerChanges(ctx, "", "", labels, c1)
		if err != nil || reset || c2.Seq != 2 || !slices.Equal(answerChangeIDs(got2), []string{string(a2.ID)}) {
			t.Fatalf("c2 = %+v reset:%t changes:%+v err:%v", c2, reset, got2, err)
		}

		a3 := corpusAnswer(t, s, "a3", "three", labels, nil)
		a4 := corpusAnswer(t, s, "a4", "four", labels, nil)
		a5 := corpusAnswer(t, s, "a5", "five", labels, nil)

		wantAll := []string{string(a1.ID), string(a2.ID), string(a3.ID), string(a4.ID), string(a5.ID)}
		slices.Sort(wantAll)
		for _, pruned := range []AnswerFeedCursor{c1, c2} {
			got, next, gotReset, err := s.AnswerChanges(ctx, "", "", labels, pruned)
			if err != nil {
				t.Fatal(err)
			}
			if !gotReset || next.Epoch != c1.Epoch || next.Seq != 5 || !slices.Equal(answerChangeIDs(got), wantAll) {
				t.Fatalf("pruned cursor %+v = reset:%t next:%+v changes:%+v", pruned, gotReset, next, got)
			}
		}

		wantDelta := []string{string(a4.ID), string(a5.ID)}
		slices.Sort(wantDelta)
		got, next, gotReset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{Epoch: c1.Epoch, Seq: 3})
		if err != nil {
			t.Fatal(err)
		}
		if gotReset || next.Epoch != c1.Epoch || next.Seq != 5 || !slices.Equal(answerChangeIDs(got), wantDelta) {
			t.Fatalf("retained boundary cursor = reset:%t next:%+v changes:%+v", gotReset, next, got)
		}
	})
}

func TestAnswerFeedReindexResetsWithNewEpoch(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	a1 := corpusAnswer(t, s, "one", "body one", labels, nil)
	a2 := corpusAnswer(t, s, "two", "body two", labels, nil)
	corpusAnswer(t, s, "other", "body three", []string{"scope:durable", "program:other"}, nil)

	_, before, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil || !reset || before.Epoch == "" {
		t.Fatalf("before reindex = %+v reset:%t err:%v", before, reset, err)
	}

	if err := s.Reindex(ctx); err != nil {
		t.Fatal(err)
	}

	wantIDs := []string{string(a1.ID), string(a2.ID)}
	slices.Sort(wantIDs)
	changes, after, reset, err := s.AnswerChanges(ctx, "", "", labels, before)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || after.Epoch == "" || after.Epoch == before.Epoch || !slices.Equal(answerChangeIDs(changes), wantIDs) {
		t.Fatalf("after reindex = reset:%t before:%+v after:%+v changes:%+v", reset, before, after, changes)
	}

	empty, same, reset, err := s.AnswerChanges(ctx, "", "", labels, after)
	if err != nil || reset || same != after || len(empty) != 0 {
		t.Fatalf("caught up after reindex = reset:%t same:%+v changes:%+v err:%v", reset, same, empty, err)
	}
}

func TestAnswerFeedValidationEmptyStoreAndCancellation(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()

	changes, next, reset, err := s.AnswerChanges(ctx, "", "", []string{"scope:durable"}, AnswerFeedCursor{})
	if err != nil || !reset || next != (AnswerFeedCursor{}) || len(changes) != 0 {
		t.Fatalf("empty store = reset:%t next:%+v changes:%+v err:%v", reset, next, changes, err)
	}

	if _, _, _, err := s.AnswerChanges(ctx, "test", "", []string{"from:owner"}, AnswerFeedCursor{}); err == nil {
		t.Fatal("expected error when combining labels and program")
	}
	if _, _, _, err := s.AnswerChanges(ctx, "", "main", []string{"from:owner"}, AnswerFeedCursor{}); err == nil {
		t.Fatal("expected error when combining labels and branch")
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, _, err := s.AnswerChanges(canceled, "test", "main", nil, AnswerFeedCursor{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context err = %v; want context.Canceled", err)
	}
}
