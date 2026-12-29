package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/model"
)

func newQueryMetadataDB(t *testing.T) *bolt.DB {
	t.Helper()
	db, err := bolt.Open(filepath.Join(t.TempDir(), "query.db"), 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func labelMetadata(t *testing.T, db *bolt.DB, binding string, kind model.Kind, label string) []queryMetadata {
	t.Helper()
	var rows []queryMetadata
	if err := db.View(func(tx *bolt.Tx) error {
		return walkQueryMetadataLabel(tx, binding, kind, label, false, func(row queryMetadata) error {
			rows = append(rows, row)
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestQueryMetadataLabelReplaceDeleteAndRollback(t *testing.T) {
	db := newQueryMetadataDB(t)
	original := projectQueryMetadata("binding", "old-tip", model.Doc{ID: "doc", Tags: []string{"old", "shared"}, SkippedOps: 3})
	other := projectQueryMetadata("binding", "other-tip", model.Doc{ID: "other", Tags: []string{"shared"}})
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := replaceQueryMetadata(t.Context(), tx, original); err != nil {
			return err
		}
		return replaceQueryMetadata(t.Context(), tx, other)
	}); err != nil {
		t.Fatal(err)
	}
	replacement := projectQueryMetadata("binding", "new-tip", model.Doc{ID: "doc", Tags: []string{"new", "shared", "new"}})
	rollback := errors.New("rollback")
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := replaceQueryMetadata(t.Context(), tx, replacement); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback = %v", err)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "old"); !reflect.DeepEqual(got, []queryMetadata{original}) {
		t.Fatalf("rollback old rows = %#v", got)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "new"); len(got) != 0 {
		t.Fatalf("rollback left new postings: %#v", got)
	}
	if err := db.Update(func(tx *bolt.Tx) error { return replaceQueryMetadata(t.Context(), tx, replacement) }); err != nil {
		t.Fatal(err)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "old"); len(got) != 0 {
		t.Fatalf("replace retained old posting: %#v", got)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "new"); !reflect.DeepEqual(got, []queryMetadata{replacement}) {
		t.Fatalf("replacement rows = %#v", got)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "shared"); !reflect.DeepEqual(got, []queryMetadata{replacement, other}) {
		t.Fatalf("shared rows = %#v", got)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := deleteQueryMetadata(t.Context(), tx, "binding", "doc"); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("delete rollback = %v", err)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "new"); len(got) != 1 {
		t.Fatalf("delete rollback lost row: %#v", got)
	}
	if err := db.Update(func(tx *bolt.Tx) error { return deleteQueryMetadata(t.Context(), tx, "binding", "doc") }); err != nil {
		t.Fatal(err)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "new"); len(got) != 0 {
		t.Fatalf("delete retained posting: %#v", got)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "shared"); !reflect.DeepEqual(got, []queryMetadata{other}) {
		t.Fatalf("delete changed another row: %#v", got)
	}
	if err := db.View(func(tx *bolt.Tx) error {
		if got := readQueryMetadata(tx, "binding", "doc"); got != nil {
			t.Fatalf("deleted row remains: %s", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestQueryMetadataLabelBindingIsolationAndNUL(t *testing.T) {
	db := newQueryMetadataDB(t)
	bindings := []string{"", "a", "a\x00b", "a:b"}
	labels := []string{"", "a", "a\x00", "a\x00b", "a:b", "b"}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, binding := range bindings {
			for i, label := range labels {
				row := projectQueryMetadata(binding, model.SHA(fmt.Sprintf("tip-%d", i)), model.Note{ID: model.EntityID(fmt.Sprintf("id-%d", i)), Tags: []string{label}})
				if err := replaceQueryMetadata(t.Context(), tx, row); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, binding := range bindings {
		for i, label := range labels {
			got := labelMetadata(t, db, binding, model.KindNote, label)
			if len(got) != 1 || got[0].Binding != binding || got[0].ID != model.EntityID(fmt.Sprintf("id-%d", i)) || !slices.Equal(got[0].Labels, []string{label}) {
				t.Fatalf("binding %q label %q = %#v", binding, label, got)
			}
		}
	}
	if got := labelMetadata(t, db, "missing", model.KindNote, "a"); len(got) != 0 {
		t.Fatalf("unknown binding saw rows: %#v", got)
	}
	if err := db.Update(func(tx *bolt.Tx) error { return deleteQueryMetadata(t.Context(), tx, "a", "id-0") }); err != nil {
		t.Fatal(err)
	}
	if got := labelMetadata(t, db, "a\x00b", model.KindNote, ""); len(got) != 1 {
		t.Fatalf("deletion crossed binding: %#v", got)
	}
}

func TestQueryMetadataLabelOwnsRowsAcrossTransactions(t *testing.T) {
	db := newQueryMetadataDB(t)
	first := projectQueryMetadata("binding", "before", model.Answer{ID: "answer-a", Tags: []string{"label", "first"}, SkippedOps: 7})
	second := projectQueryMetadata("binding", "second", model.Answer{ID: "answer-b", Tags: []string{"label", "second"}})
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := replaceQueryMetadata(t.Context(), tx, first); err != nil {
			return err
		}
		return replaceQueryMetadata(t.Context(), tx, second)
	}); err != nil {
		t.Fatal(err)
	}
	var captured []queryMetadata
	if err := db.View(func(tx *bolt.Tx) error {
		point := readQueryMetadata(tx, "binding", first.ID)
		point[0] = '!'
		return walkQueryMetadataLabel(tx, "binding", model.KindAnswer, "label", false, func(row queryMetadata) error {
			captured = append(captured, row)
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(captured, []queryMetadata{first, second}) {
		t.Fatalf("captured rows = %#v, want %#v", captured, []queryMetadata{first, second})
	}
	captured[0].Labels[0] = "mutated"
	wantLabels := slices.Clone(first.Labels)
	wantLabels[0] = "mutated"
	if !reflect.DeepEqual(captured[1], second) {
		t.Fatalf("captured rows share slice storage: %#v", captured)
	}
	first.Tip = "after"
	if err := db.Update(func(tx *bolt.Tx) error { return replaceQueryMetadata(t.Context(), tx, first) }); err != nil {
		t.Fatal(err)
	}
	if captured[0].Tip != "before" || captured[0].SkippedOps != 7 || !slices.Equal(captured[0].Labels, wantLabels) {
		t.Fatalf("captured row changed after transaction: %#v", captured[0])
	}
	if got := labelMetadata(t, db, "binding", model.KindAnswer, "label"); !reflect.DeepEqual(got, []queryMetadata{first, second}) {
		t.Fatalf("captured row aliases stored metadata: %#v", got)
	}
}

func TestQueryMetadataLabelOnlyVisitsSelectedRows(t *testing.T) {
	for _, size := range []int{64, 640} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			db := newQueryMetadataDB(t)
			if err := db.Update(func(tx *bolt.Tx) error {
				for i := range size {
					label := "unrelated"
					if i < 2 {
						label = "selected"
					}
					row := projectQueryMetadata("binding", "tip", model.Doc{ID: model.EntityID(fmt.Sprintf("id-%04d", i)), Tags: []string{label}})
					if err := replaceQueryMetadata(t.Context(), tx, row); err != nil {
						return err
					}
					if i >= 2 {
						if err := queryMetadataBinding(tx, "binding").Bucket(queryMetadataRowsBucket).Put([]byte(row.ID), []byte("invalid unselected JSON")); err != nil {
							return err
						}
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			visits := 0
			if err := db.View(func(tx *bolt.Tx) error {
				return walkQueryMetadataLabel(tx, "binding", model.KindDoc, "selected", false, func(queryMetadata) error {
					visits++
					return nil
				})
			}); err != nil {
				t.Fatal(err)
			}
			if visits != 2 {
				t.Fatalf("size %d visited %d rows, want 2", size, visits)
			}
			if got := labelMetadata(t, db, "binding", model.KindDoc, "absent"); len(got) != 0 {
				t.Fatalf("absent label saw rows: %#v", got)
			}
		})
	}
}

func TestQueryMetadataLabelStopsAtVisitorError(t *testing.T) {
	db := newQueryMetadataDB(t)
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, id := range []model.EntityID{"a", "b"} {
			if err := replaceQueryMetadata(t.Context(), tx, projectQueryMetadata("binding", "tip", model.Doc{ID: id, Tags: []string{"label"}})); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	visits := 0
	err := db.View(func(tx *bolt.Tx) error {
		return walkQueryMetadataLabel(tx, "binding", model.KindDoc, "label", false, func(queryMetadata) error {
			visits++
			return stop
		})
	})
	if !errors.Is(err, stop) || visits != 1 {
		t.Fatalf("walk error=%v visits=%d", err, visits)
	}
}

func TestQueryMetadataReplacementPreservesUnchangedPostingPages(t *testing.T) {
	db := newQueryMetadataDB(t)
	var replacement queryMetadata
	if err := db.Update(func(tx *bolt.Tx) error {
		batch := make(queryGenerationBatch)
		for i := range 256 {
			row := projectQueryMetadata("binding", "before", model.Task{
				ID: model.EntityID(fmt.Sprintf("%040x", i)), Title: "stable title",
				Labels: []string{"stable"}, Parent: "parent", BlockedBy: []model.EntityID{"blocker"},
				Anchors: []model.Anchor{{Kind: "branch", Value: "main"}},
			})
			if i == 0 {
				replacement = row
			}
			if err := batch.replaceMetadata(tx, row); err != nil {
				return err
			}
		}
		return batch.flush(t.Context(), tx)
	}); err != nil {
		t.Fatal(err)
	}
	roots := func() map[string]uint64 {
		t.Helper()
		result := make(map[string]uint64)
		if err := db.View(func(tx *bolt.Tx) error {
			binding := queryMetadataBinding(tx, "binding")
			for _, name := range [][]byte{queryMetadataLabelsBucket, queryMetadataParentsBucket, queryMetadataBlockedByBucket, queryMetadataAnchorsBucket, queryMetadataDuplicatesBucket} {
				root := uint64(binding.Bucket(name).Root())
				if root == 0 {
					t.Fatalf("%s fixture needs non-inline pages", name)
				}
				result[string(name)] = root
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return result
	}
	versions := func() map[string]string {
		t.Helper()
		result := make(map[string]string)
		if err := db.View(func(tx *bolt.Tx) error {
			return queryGenerationBinding(tx, "binding").Bucket(queryVersionsBucket).ForEach(func(key, value []byte) error {
				result[string(key)] = string(value)
				return nil
			})
		}); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before, retained := roots(), versions()
	replacement.Tip = "after"
	if err := db.Update(func(tx *bolt.Tx) error { return replaceQueryMetadata(t.Context(), tx, replacement) }); err != nil {
		t.Fatal(err)
	}
	if after := roots(); !reflect.DeepEqual(after, before) {
		t.Fatalf("unchanged posting pages changed: before=%v after=%v", before, after)
	}
	var rewritten []string
	for key, value := range versions() {
		if retained[key] != value {
			rewritten = append(rewritten, key)
		}
	}
	if !slices.Equal(rewritten, []string{queryRowKey(replacement.ID)}) {
		t.Fatalf("retained versions rewrote %v; want only the changed row", rewritten)
	}
	rows := labelMetadata(t, db, "binding", model.KindTask, "stable")
	if len(rows) != 256 {
		t.Fatalf("indexed rows = %d; want 256", len(rows))
	}
	if !reflect.DeepEqual(rows[0], replacement) {
		t.Fatalf("updated indexed row = %#v; want %#v", rows[0], replacement)
	}
}

func TestQueryGenerationBatchWritesBucketsInKeyOrder(t *testing.T) {
	db := newQueryMetadataDB(t)
	batch := make(queryGenerationBatch)
	if err := db.Update(func(tx *bolt.Tx) error {
		for i := 63; i >= 0; i-- {
			id := model.EntityID(fmt.Sprintf("id-%03d", i))
			switch i % 3 {
			case 0:
				row := projectQueryMetadata("binding", "tip", model.Answer{
					ID:      id,
					Title:   fmt.Sprintf("answer %d alpha beta", i),
					Body:    fmt.Sprintf("body gamma %d", i),
					Tags:    []string{"zebra", "alpha"},
					Anchors: []model.Anchor{{Kind: "branch", Value: "main"}},
				})
				if err := batch.replaceMetadata(tx, row); err != nil {
					return err
				}
			case 1:
				row := projectQueryMetadata("binding", "tip", model.Task{
					ID:        id,
					Title:     fmt.Sprintf("task %d", i),
					Labels:    []string{"beta", "alpha"},
					Parent:    "parent-1",
					BlockedBy: []model.EntityID{"blocker-2", "blocker-1"},
				})
				if err := batch.replaceMetadata(tx, row); err != nil {
					return err
				}
			default:
				row := projectQueryMetadata("binding", "tip", model.Doc{
					ID:   id,
					Tags: []string{"doc-tag"},
				})
				if err := batch.replaceMetadata(tx, row); err != nil {
					return err
				}
			}
		}
		if err := batch.deleteMetadata(tx, "binding", "id-002"); err != nil {
			return err
		}
		mutations, tipBatches := batch["binding"].ordered()
		seenBuckets := make(map[string]bool)
		var prevBucket, prevKey string
		for i, mutation := range mutations {
			bucket, key, ok := strings.Cut(mutation.Key, "/")
			if !ok {
				t.Fatalf("mutation key missing bucket prefix: %q", mutation.Key)
			}
			if i > 0 && mutation.Key <= mutations[i-1].Key {
				t.Fatalf("mutations out of order at %d: %q <= %q", i, mutation.Key, mutations[i-1].Key)
			}
			if bucket != prevBucket {
				if seenBuckets[bucket] {
					t.Fatalf("bucket %q split across non-contiguous runs", bucket)
				}
				seenBuckets[bucket] = true
				prevBucket = bucket
				prevKey = key
				continue
			}
			if key <= prevKey {
				t.Fatalf("bucket %q keys out of order: %q <= %q", bucket, key, prevKey)
			}
			prevKey = key
		}
		for i, tb := range tipBatches {
			if i > 0 && tb.kind <= tipBatches[i-1].kind {
				t.Fatalf("tip batches out of order: %q <= %q", tb.kind, tipBatches[i-1].kind)
			}
			for j, change := range tb.changes {
				if j > 0 && change.id <= tb.changes[j-1].id {
					t.Fatalf("tip keys out of order for %s: %q <= %q", tb.kind, change.id, tb.changes[j-1].id)
				}
			}
		}
		return batch.flush(t.Context(), tx)
	}); err != nil {
		t.Fatal(err)
	}
	if got := labelMetadata(t, db, "binding", model.KindDoc, "doc-tag"); len(got) != 20 {
		t.Fatalf("doc-tag rows = %d; want 20", len(got))
	}
	if got := labelMetadata(t, db, "binding", model.KindAnswer, "alpha"); len(got) != 22 {
		t.Fatalf("answer alpha rows = %d; want 22", len(got))
	}
	if got := labelMetadata(t, db, "binding", model.KindTask, "beta"); len(got) != 21 {
		t.Fatalf("task beta rows = %d; want 21", len(got))
	}
	if err := db.View(func(tx *bolt.Tx) error {
		gen, err := readQueryGeneration(queryGenerationBinding(tx, "binding"), queryCurrentRoot)
		if err != nil {
			return err
		}
		if gen.Number != 1 || gen.Rows != 63 {
			t.Fatalf("generation = %+v; want {Number:1 Rows:63}", gen)
		}
		if readQueryMetadata(tx, "binding", "id-002") != nil {
			t.Fatal("deleted in-batch row survived flush")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
