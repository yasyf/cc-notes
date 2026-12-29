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

func openAnswerMetadataDB(ctx context.Context, t *testing.T, s *Store, readOnly bool) (queryMetadataSource, *bolt.DB) {
	t.Helper()
	q, err := queryMetadataIdentity(ctx, s, model.KindAnswer)
	if err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(q.indexPath(), 0o600, &bolt.Options{ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	return q, db
}

func writeAsOldBinary(t *testing.T, fn func()) {
	t.Helper()
	orig := writeAnswerFeed
	writeAnswerFeed = func(*bolt.Bucket, []model.EntityID, uint64, uint64) error { return nil }
	defer func() { writeAnswerFeed = orig }()
	fn()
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

	q, db := openAnswerMetadataDB(ctx, t, s, true)
	var initialEpoch string
	var writer []byte
	var entrySeq uint64
	var stamp uint64
	var hasStamp bool
	if err := db.View(func(tx *bolt.Tx) error {
		bucket := queryMetadataBinding(tx, q.binding)
		feed := bucket.Bucket(queryMetadataAnswerFeedBucket)
		if feed == nil {
			t.Fatal("answer-feed bucket missing after answer writes")
		}
		initialEpoch = string(feed.Get(answerFeedEpochKey))
		writer = bytes.Clone(feed.Get(answerFeedWriterKey))
		stamp, hasStamp = readAnswerFeedGeneration(feed)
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
	if len(initialEpoch) != 32 || !bytes.Equal(writer, answerFeedWriterVersion) || entrySeq != 3 || !hasStamp || stamp != 3 {
		t.Fatalf("feed header = epoch %q writer %q seq %d stamp %d (%t); want 32-hex, %q, 3, 3 (true)", initialEpoch, writer, entrySeq, stamp, hasStamp, answerFeedWriterVersion)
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

	_, db = openAnswerMetadataDB(ctx, t, s, false)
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
	if !reset || next.Epoch == "" || next.Epoch == initialEpoch || next.Seq != 0 || !slices.Equal(answerChangeIDs(changes), wantIDs) {
		t.Fatalf("missing feed bucket = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	for _, change := range changes {
		if !change.Member || change.Text == "" || change.TextDigest != answerCorpusDigest([]byte(change.Text)) {
			t.Fatalf("unexpected reset member = %+v", change)
		}
	}
	if _, txAfter := queryIndexGeneration(t, q); txAfter != txBefore+1 {
		t.Fatalf("missing feed bucket bootstrap writes = %d; want 1 (tx %d -> %d)", txAfter-txBefore, txBefore, txAfter)
	}
	_, db = openAnswerMetadataDB(ctx, t, s, true)
	if err := db.View(func(tx *bolt.Tx) error {
		if queryMetadataBinding(tx, q.binding).Bucket(queryMetadataAnswerFeedBucket) == nil {
			t.Fatal("missing feed bucket was not initialized")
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
			subCtx := t.Context()
			_, db := openAnswerMetadataDB(subCtx, t, s, false)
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
			got, gotNext, gotReset, err := s.AnswerChanges(subCtx, "", "", labels, cursor)
			if err != nil {
				t.Fatal(err)
			}
			if !gotReset || gotNext.Epoch == "" || gotNext.Epoch == initialEpoch || gotNext.Seq != 0 || !slices.Equal(answerChangeIDs(got), wantIDs) {
				t.Fatalf("%s = reset:%t next:%+v changes:%+v", tc.name, gotReset, gotNext, got)
			}
			if _, after := queryIndexGeneration(t, q); after != before+1 {
				t.Fatalf("%s bootstrap writes = %d; want 1 (tx %d -> %d)", tc.name, after-before, before, after)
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

func TestAnswerFeedReimportOfCurrentTipAppendsNothing(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	a := corpusAnswer(t, s, "alpha", "body a", labels, nil)
	_, cursor, _, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ImportFetchedRef(ctx, answerRef(a.ID), a.Head); err != nil {
		t.Fatal(err)
	}
	changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next != cursor || len(changes) != 0 {
		t.Fatalf("re-import of the current tip = reset:%t next:%+v changes:%+v; want nothing past %+v", reset, next, changes, cursor)
	}
}

func TestAnswerFeedStaleBindingCatchUpViaSynchronizeSource(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	corpusAnswer(t, s, "before", "one", labels, nil)
	if _, err := s.SourceHead(ctx); err != nil {
		t.Fatal(err)
	}

	q, db := openAnswerMetadataDB(ctx, t, s, true)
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
	if _, err := s.SourceHead(ctx); err != nil {
		t.Fatal(err)
	}

	_, db = openAnswerMetadataDB(ctx, t, s, false)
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
				if err := appendAnswerFeed(binding, []model.EntityID{model.EntityID(fmt.Sprintf("%040d", i))}, uint64(i), uint64(i+1)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.View(func(tx *bolt.Tx) error {
			epoch, entries, gen, hasGen := readAnswerFeedHeader(queryMetadataBinding(tx, "binding"))
			if epoch == "" || entries == nil || !hasGen || gen != 10005 {
				t.Fatalf("header = epoch %q entries %v gen %d (%t)", epoch, entries, gen, hasGen)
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

func TestAnswerFeedOldWriterGapAndEpochRotation(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	a := corpusAnswer(t, s, "first", "body one", labels, nil)
	b := corpusAnswer(t, s, "second", "body two", labels, nil)

	_, preGap, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil || !reset || preGap.Epoch == "" || preGap.Seq != 2 {
		t.Fatalf("initial = cursor:%+v reset:%t err:%v", preGap, reset, err)
	}

	var oldWritten model.Answer
	writeAsOldBinary(t, func() {
		oldWritten = corpusAnswer(t, s, "old writer", "bypassed feed", labels, nil)
	})

	q, db := openAnswerMetadataDB(ctx, t, s, true)
	var liveGen, stamp uint64
	var hasStamp bool
	var sourceHead, querySource []byte
	if err := db.View(func(tx *bolt.Tx) error {
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		sourceHead = bytes.Clone(root.Get(sourceHeadKey))
		querySource = bytes.Clone(root.Get(querySourceKey(q.binding)))
		gen, err := readQueryGeneration(queryGenerationBinding(tx, q.binding), queryCurrentRoot)
		if err != nil {
			return err
		}
		liveGen = gen.Number
		_, _, stamp, hasStamp = readAnswerFeedHeader(queryMetadataBinding(tx, q.binding))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sourceHead, querySource) || liveGen != 3 || !hasStamp || stamp != 2 {
		t.Fatalf("post-old-write state = synced:%t liveGen:%d stamp:%d (%t); want true, 3, 2 (true)", bytes.Equal(sourceHead, querySource), liveGen, stamp, hasStamp)
	}

	wantWithOld := []string{string(a.ID), string(b.ID), string(oldWritten.ID)}
	slices.Sort(wantWithOld)
	_, txBefore := queryIndexGeneration(t, q)
	changes, gapCursor, reset, err := s.AnswerChanges(ctx, "", "", labels, preGap)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || gapCursor.Epoch == "" || gapCursor.Epoch == preGap.Epoch || gapCursor.Seq != 0 || !slices.Equal(answerChangeIDs(changes), wantWithOld) {
		t.Fatalf("after old write = reset:%t cursor:%+v changes:%+v", reset, gapCursor, changes)
	}
	wantOldText := render.AnswerMarkdown("old writer", "bypassed feed", "")
	foundOld := false
	for _, change := range changes {
		if change.ID == string(oldWritten.ID) {
			foundOld = true
			wantChange := AnswerChange{
				ID:         string(oldWritten.ID),
				Member:     true,
				TextDigest: answerCorpusDigest([]byte(wantOldText)),
				Title:      "old writer",
				Body:       "bypassed feed",
				Text:       wantOldText,
			}
			if change != wantChange {
				t.Fatalf("old writer change = %+v; want %+v", change, wantChange)
			}
		}
	}
	if !foundOld {
		t.Fatalf("old writer answer %s missing from reset changes", oldWritten.ID)
	}
	_, repairedTx := queryIndexGeneration(t, q)
	if repairedTx != txBefore+1 {
		t.Fatalf("gap read bootstrap writes = %d; want 1 (tx %d -> %d)", repairedTx-txBefore, txBefore, repairedTx)
	}

	again, againCursor, againReset, err := s.AnswerChanges(ctx, "", "", labels, gapCursor)
	if err != nil {
		t.Fatal(err)
	}
	if againReset || againCursor != gapCursor || len(again) != 0 {
		t.Fatalf("repeat gap read = reset:%t cursor:%+v changes:%+v", againReset, againCursor, again)
	}
	if _, txAfter := queryIndexGeneration(t, q); txAfter != repairedTx {
		t.Fatalf("repeat gap read wrote bbolt: tx %d -> %d", repairedTx, txAfter)
	}

	fresh := corpusAnswer(t, s, "after gap", "feed-aware write", labels, nil)

	_, db = openAnswerMetadataDB(ctx, t, s, true)
	var rotatedEpoch string
	var rotatedSeq uint64
	if err := db.View(func(tx *bolt.Tx) error {
		gen, err := readQueryGeneration(queryGenerationBinding(tx, q.binding), queryCurrentRoot)
		if err != nil {
			return err
		}
		liveGen = gen.Number
		var entries *bolt.Bucket
		rotatedEpoch, entries, stamp, hasStamp = readAnswerFeedHeader(queryMetadataBinding(tx, q.binding))
		if entries != nil {
			rotatedSeq = entries.Sequence()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if rotatedEpoch == "" || rotatedEpoch == preGap.Epoch || rotatedSeq != 1 || !hasStamp || stamp != liveGen || liveGen != 4 {
		t.Fatalf("rotated feed = epoch:%q (old %q) seq:%d stamp:%d (%t) liveGen:%d", rotatedEpoch, preGap.Epoch, rotatedSeq, stamp, hasStamp, liveGen)
	}

	wantAll := []string{string(a.ID), string(b.ID), string(oldWritten.ID), string(fresh.ID)}
	slices.Sort(wantAll)
	changes, postGap, reset, err := s.AnswerChanges(ctx, "", "", labels, preGap)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || postGap.Epoch != rotatedEpoch || postGap.Seq != 1 || !slices.Equal(answerChangeIDs(changes), wantAll) {
		t.Fatalf("pre-gap cursor after rotation = reset:%t cursor:%+v changes:%+v", reset, postGap, changes)
	}

	empty, same, reset, err := s.AnswerChanges(ctx, "", "", labels, postGap)
	if err != nil || reset || same != postGap || len(empty) != 0 {
		t.Fatalf("caught up after rotation = reset:%t cursor:%+v changes:%+v err:%v", reset, same, empty, err)
	}

	writeAsOldBinary(t, func() {
		if err := s.PublishRef(ctx, answerRef(b.ID), "", b.Head); err != nil {
			t.Fatal(err)
		}
	})
	wantAfterDelete := []string{string(a.ID), string(oldWritten.ID), string(fresh.ID)}
	slices.Sort(wantAfterDelete)
	changes, afterDelCursor, reset, err := s.AnswerChanges(ctx, "", "", labels, postGap)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || afterDelCursor.Epoch == "" || afterDelCursor.Epoch == postGap.Epoch || afterDelCursor.Seq != 0 || !slices.Equal(answerChangeIDs(changes), wantAfterDelete) {
		t.Fatalf("after old delete = reset:%t cursor:%+v changes:%+v", reset, afterDelCursor, changes)
	}

	appendOps(t, s, answerRef(a.ID), model.SetBody{Body: "body one v2"})
	changes, postDelCursor, reset, err := s.AnswerChanges(ctx, "", "", labels, postGap)
	if err != nil {
		t.Fatal(err)
	}
	if !reset || postDelCursor.Epoch == "" || postDelCursor.Epoch == postGap.Epoch || postDelCursor.Seq != 1 || !slices.Equal(answerChangeIDs(changes), wantAfterDelete) {
		t.Fatalf("after feed-aware edit post-old-delete = reset:%t cursor:%+v changes:%+v", reset, postDelCursor, changes)
	}
}

func TestAnswerFeedMissingStampAndNeverFeedAwareStore(t *testing.T) {
	labels := []string{"scope:durable", "program:test"}

	t.Run("missing stamp on existing feed", func(t *testing.T) {
		s := initStore(t)
		ctx := t.Context()
		a := corpusAnswer(t, s, "first", "one", labels, nil)
		b := corpusAnswer(t, s, "second", "two", labels, nil)

		_, cursor, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
		if err != nil || !reset || cursor.Epoch == "" || cursor.Seq != 2 {
			t.Fatalf("initial = cursor:%+v reset:%t err:%v", cursor, reset, err)
		}

		q, db := openAnswerMetadataDB(ctx, t, s, false)
		if err := db.Update(func(tx *bolt.Tx) error {
			return queryMetadataBinding(tx, q.binding).Bucket(queryMetadataAnswerFeedBucket).Delete(answerFeedGenerationKey)
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		wantIDs := []string{string(a.ID), string(b.ID)}
		slices.Sort(wantIDs)
		_, txBefore := queryIndexGeneration(t, q)
		changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if !reset || next.Epoch == "" || next.Epoch == cursor.Epoch || next.Seq != 0 || !slices.Equal(answerChangeIDs(changes), wantIDs) {
			t.Fatalf("missing stamp = reset:%t next:%+v changes:%+v", reset, next, changes)
		}
		_, repairedTx := queryIndexGeneration(t, q)
		if repairedTx != txBefore+1 {
			t.Fatalf("missing stamp bootstrap writes = %d; want 1 (tx %d -> %d)", repairedTx-txBefore, txBefore, repairedTx)
		}

		again, againNext, againReset, err := s.AnswerChanges(ctx, "", "", labels, next)
		if err != nil || againReset || againNext != next || len(again) != 0 {
			t.Fatalf("repeat missing stamp = reset:%t next:%+v changes:%+v err:%v", againReset, againNext, again, err)
		}
		if _, txAfter := queryIndexGeneration(t, q); txAfter != repairedTx {
			t.Fatalf("repeat missing stamp wrote bbolt: tx %d -> %d", repairedTx, txAfter)
		}

		c := corpusAnswer(t, s, "third", "three", labels, nil)
		wantAll := append(slices.Clone(wantIDs), string(c.ID))
		slices.Sort(wantAll)
		changes, rotated, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if !reset || rotated.Epoch == "" || rotated.Epoch == cursor.Epoch || rotated.Seq != 1 || !slices.Equal(answerChangeIDs(changes), wantAll) {
			t.Fatalf("after write on missing stamp = reset:%t cursor:%+v changes:%+v", reset, rotated, changes)
		}
		empty, same, reset, err := s.AnswerChanges(ctx, "", "", labels, rotated)
		if err != nil || reset || same != rotated || len(empty) != 0 {
			t.Fatalf("caught up after missing stamp rotation = reset:%t cursor:%+v changes:%+v err:%v", reset, same, empty, err)
		}
	})

	t.Run("store with only old writes", func(t *testing.T) {
		s := initStore(t)
		ctx := t.Context()
		var old1, old2 model.Answer
		writeAsOldBinary(t, func() {
			old1 = corpusAnswer(t, s, "old one", "body one", labels, nil)
			old2 = corpusAnswer(t, s, "old two", "body two", labels, nil)
		})

		q, err := queryMetadataIdentity(ctx, s, model.KindAnswer)
		if err != nil {
			t.Fatal(err)
		}
		wantOld := []string{string(old1.ID), string(old2.ID)}
		slices.Sort(wantOld)

		_, txBefore := queryIndexGeneration(t, q)
		changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
		if err != nil {
			t.Fatal(err)
		}
		if !reset || next.Epoch == "" || next.Seq != 0 || !slices.Equal(answerChangeIDs(changes), wantOld) {
			t.Fatalf("only old writes = reset:%t next:%+v changes:%+v", reset, next, changes)
		}
		_, bootTx := queryIndexGeneration(t, q)
		if bootTx != txBefore+1 {
			t.Fatalf("only old writes bootstrap writes = %d; want 1 (tx %d -> %d)", bootTx-txBefore, txBefore, bootTx)
		}

		empty, same, reset, err := s.AnswerChanges(ctx, "", "", labels, next)
		if err != nil || reset || same != next || len(empty) != 0 {
			t.Fatalf("caught up after bootstrap = reset:%t next:%+v changes:%+v err:%v", reset, same, empty, err)
		}
		if _, txAfter := queryIndexGeneration(t, q); txAfter != bootTx {
			t.Fatalf("caught-up read after bootstrap wrote bbolt: tx %d -> %d", bootTx, txAfter)
		}

		fresh := corpusAnswer(t, s, "first feed-aware", "body three", labels, nil)
		changes, cursor, reset, err := s.AnswerChanges(ctx, "", "", labels, next)
		if err != nil {
			t.Fatal(err)
		}
		if reset || cursor.Epoch != next.Epoch || cursor.Seq != 1 || !slices.Equal(answerChangeIDs(changes), []string{string(fresh.ID)}) {
			t.Fatalf("after first feed-aware write = reset:%t cursor:%+v changes:%+v", reset, cursor, changes)
		}
		empty, same, reset, err = s.AnswerChanges(ctx, "", "", labels, cursor)
		if err != nil || reset || same != cursor || len(empty) != 0 {
			t.Fatalf("caught up after first feed-aware write = reset:%t cursor:%+v changes:%+v err:%v", reset, same, empty, err)
		}
	})
}

func TestAnswerFeedBootstrapCursorResumes(t *testing.T) {
	for _, count := range []int{1, 33} {
		t.Run(fmt.Sprintf("answers=%d", count), func(t *testing.T) {
			s := initStore(t)
			ctx := t.Context()
			labels := []string{"scope:durable", "program:test"}
			answers := make([]model.Answer, 0, count)
			want := make([]string, 0, count)
			writeAsOldBinary(t, func() {
				for i := range count {
					a := corpusAnswer(t, s, fmt.Sprintf("old-%d", i), "body", labels, nil)
					answers = append(answers, a)
					want = append(want, string(a.ID))
				}
			})
			slices.Sort(want)

			q, err := queryMetadataIdentity(ctx, s, model.KindAnswer)
			if err != nil {
				t.Fatal(err)
			}
			_, txBefore := queryIndexGeneration(t, q)
			changes, cursor, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
			if err != nil || !reset || cursor.Epoch == "" || cursor.Seq != 0 || !slices.Equal(answerChangeIDs(changes), want) {
				t.Fatalf("bootstrap = reset:%t cursor:%+v changes:%+v err:%v", reset, cursor, changes, err)
			}
			if _, txAfter := queryIndexGeneration(t, q); txAfter != txBefore+1 {
				t.Fatalf("bootstrap writes = %d; want 1 (tx %d -> %d)", txAfter-txBefore, txBefore, txAfter)
			}

			var savedRow []byte
			_, db := openAnswerMetadataDB(ctx, t, s, false)
			if err := db.Update(func(tx *bolt.Tx) error {
				rows := queryMetadataBinding(tx, q.binding).Bucket(queryMetadataRowsBucket)
				savedRow = bytes.Clone(rows.Get([]byte(answers[0].ID)))
				if savedRow == nil {
					return fmt.Errorf("missing row for %s", answers[0].ID)
				}
				return rows.Put([]byte(answers[0].ID), []byte("{corrupt"))
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			_, before := queryIndexGeneration(t, q)
			for range 2 {
				empty, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
				if err != nil || reset || next != cursor || len(empty) != 0 {
					t.Fatalf("resume = reset:%t next:%+v changes:%+v err:%v", reset, next, empty, err)
				}
			}
			if _, after := queryIndexGeneration(t, q); after != before {
				t.Fatalf("resumed reads wrote bbolt: tx %d -> %d", before, after)
			}

			_, db = openAnswerMetadataDB(ctx, t, s, false)
			if err := db.Update(func(tx *bolt.Tx) error {
				return queryMetadataBinding(tx, q.binding).Bucket(queryMetadataRowsBucket).Put([]byte(answers[0].ID), savedRow)
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			edited := answers[0]
			appendOps(t, s, answerRef(edited.ID), model.SetBody{Body: "edited body"})
			delta, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
			if err != nil {
				t.Fatal(err)
			}
			wantText := render.AnswerMarkdown("old-0", "edited body", "")
			wantChange := AnswerChange{
				ID:         string(edited.ID),
				Member:     true,
				TextDigest: answerCorpusDigest([]byte(wantText)),
				Title:      "old-0",
				Body:       "edited body",
				Text:       wantText,
			}
			if reset || next.Epoch != cursor.Epoch || next.Seq != 1 || len(delta) != 1 || delta[0] != wantChange {
				t.Fatalf("edit after bootstrap = reset:%t next:%+v changes:%+v; want %+v", reset, next, delta, wantChange)
			}
		})
	}
}

func TestAnswerFeedManyWritesNeverResetAndCaughtUpReadsZeroRows(t *testing.T) {
	s := initStore(t)
	ctx := t.Context()
	labels := []string{"scope:durable", "program:test"}
	seed := corpusAnswer(t, s, "seed", "initial", labels, nil)

	_, cursor, reset, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{})
	if err != nil || !reset || cursor.Epoch == "" {
		t.Fatalf("initial = cursor:%+v reset:%t err:%v", cursor, reset, err)
	}
	initialEpoch := cursor.Epoch

	created := make([]model.Answer, 0, 21)
	created = append(created, seed)
	for i := range 20 {
		ans := corpusAnswer(t, s, fmt.Sprintf("item-%d", i), fmt.Sprintf("body-%d", i), labels, nil)
		created = append(created, ans)
		changes, next, gotReset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if gotReset || next.Epoch != initialEpoch || next.Seq != cursor.Seq+1 || !slices.Equal(answerChangeIDs(changes), []string{string(ans.ID)}) {
			t.Fatalf("write %d = reset:%t next:%+v changes:%+v", i, gotReset, next, changes)
		}
		cursor = next
	}

	appendOps(t, s, answerRef(created[0].ID), model.SetBody{Body: "seed v2"})
	appendOps(t, s, answerRef(created[1].ID), model.SetTitle{Title: "item-0 v2"})
	if err := s.PublishRef(ctx, answerRef(created[2].ID), "", created[2].Head); err != nil {
		t.Fatal(err)
	}
	wantBatch := []string{string(created[0].ID), string(created[1].ID), string(created[2].ID)}
	slices.Sort(wantBatch)
	changes, next, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if reset || next.Epoch != initialEpoch || next.Seq != cursor.Seq+3 || !slices.Equal(answerChangeIDs(changes), wantBatch) {
		t.Fatalf("batch delta = reset:%t next:%+v changes:%+v", reset, next, changes)
	}
	cursor = next

	q, db := openAnswerMetadataDB(ctx, t, s, false)
	if err := db.Update(func(tx *bolt.Tx) error {
		rows := queryMetadataBinding(tx, q.binding).Bucket(queryMetadataRowsBucket)
		var keys [][]byte
		if err := rows.ForEach(func(k, _ []byte) error {
			keys = append(keys, bytes.Clone(k))
			return nil
		}); err != nil {
			return err
		}
		for _, k := range keys {
			if err := rows.Put(k, []byte("{corrupt")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	genBefore, txBefore := queryIndexGeneration(t, q)
	empty, same, reset, err := s.AnswerChanges(ctx, "", "", labels, cursor)
	if err != nil {
		t.Fatalf("caught-up read unexpectedly read rows: %v", err)
	}
	if reset || same != cursor || len(empty) != 0 {
		t.Fatalf("caught-up read = reset:%t next:%+v changes:%+v", reset, same, empty)
	}
	genAfter, txAfter := queryIndexGeneration(t, q)
	if genAfter != genBefore || txAfter != txBefore {
		t.Fatalf("caught-up read wrote bbolt: gen %s->%s tx %d->%d", genBefore, genAfter, txBefore, txAfter)
	}

	if _, _, _, err := s.AnswerChanges(ctx, "", "", labels, AnswerFeedCursor{}); err == nil {
		t.Fatal("reset read on corrupted rows unexpectedly succeeded")
	}
}
