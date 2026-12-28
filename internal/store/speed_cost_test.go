package store

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

func TestIndexedAnchoredAnswersIntersectionAndLimitScale(t *testing.T) {
	for _, count := range []int{1, 100} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s := initStore(t)
			targetBranch := model.Anchor{Kind: model.AnchorBranch, Value: "feat/x"}
			otherBranch := model.Anchor{Kind: model.AnchorBranch, Value: "feat/other"}
			target := create(t, s, []model.Op{model.CreateAnswer{
				Nonce:   model.NewNonce(),
				Title:   "target answer",
				Body:    "selected body",
				Tags:    []string{"scope:durable"},
				Anchors: []model.Anchor{targetBranch},
			}}).EntityID()
			unrelated := make([]model.EntityID, 0, count)
			for i := range count {
				id := create(t, s, []model.Op{model.CreateAnswer{
					Nonce:   model.NewNonce(),
					Title:   fmt.Sprintf("unrelated %d", i),
					Body:    "other body",
					Tags:    []string{"scope:durable"},
					Anchors: []model.Anchor{otherBranch},
				}}).EntityID()
				unrelated = append(unrelated, id)
			}
			if _, hit, err := s.IndexedAnchoredAnswers(t.Context(), []string{"scope:durable"}, []model.Anchor{targetBranch}, ListOpts{Limit: 1}); err != nil || !hit {
				t.Fatalf("warm = %v %v", hit, err)
			}
			q, err := captureQueryMetadata(t.Context(), s, model.KindAnswer)
			if err != nil {
				t.Fatal(err)
			}
			db, err := bolt.Open(q.indexPath(), 0o600, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Update(func(tx *bolt.Tx) error {
				binding := queryMetadataBinding(tx, q.binding)
				rows := binding.Bucket(queryMetadataRowsBucket)
				ranking := binding.Bucket(queryMetadataAnswerRankingBucket)
				for _, id := range unrelated {
					if err := rows.Put([]byte(id), []byte("not JSON")); err != nil {
						return err
					}
					if err := ranking.Put([]byte(id), []byte("not JSON")); err != nil {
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
			for _, id := range unrelated {
				tip := q.tips[id]
				if err := os.Remove(filepath.Join(s.recordsCommonDir, "objects", string(tip)[:2], string(tip)[2:])); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(s.cache.dir); err != nil {
				t.Fatal(err)
			}
			fresh, err := Open(s.Git.Dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fresh.Close() })
			_, before := queryIndexGeneration(t, q)
			ctx := &queryWorkContext{Context: t.Context()}
			got, hit, err := fresh.IndexedAnchoredAnswers(ctx, []string{"scope:durable"}, []model.Anchor{targetBranch}, ListOpts{Limit: 1})
			if err != nil || !hit || len(got) != 1 || got[0].ID != target {
				t.Fatalf("intersected query = %v %v %v", got, hit, err)
			}
			if checks := ctx.checks.Load(); checks > 40 {
				t.Fatalf("intersected query performed %d checkpoints over %d unrelated answers", checks, count)
			}
			if _, after := queryIndexGeneration(t, q); before != after {
				t.Fatalf("warm query wrote transaction %d after %d", after, before)
			}
		})
	}
}

func TestIndexedAnswersLimitPushdownFoldsOnlyTopK(t *testing.T) {
	for _, count := range []int{1, 60} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s := initStore(t)
			for i := range count + 2 {
				create(t, s, []model.Op{model.CreateAnswer{
					Nonce: model.NewNonce(),
					Title: fmt.Sprintf("answer %d", i),
					Body:  "body",
					Tags:  []string{"scope:durable"},
				}})
			}
			all, hit, err := s.IndexedAnswers(t.Context(), []string{"scope:durable"}, ListOpts{})
			if err != nil || !hit || len(all) != count+2 {
				t.Fatalf("warm all = %d %v %v", len(all), hit, err)
			}
			slices.SortFunc(all, func(a, b model.Answer) int {
				if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
					return c
				}
				return cmp.Compare(a.ID, b.ID)
			})
			wantTop := []model.EntityID{all[0].ID, all[1].ID}
			for _, older := range all[2:] {
				tip := older.Head
				if err := os.Remove(filepath.Join(s.recordsCommonDir, "objects", string(tip)[:2], string(tip)[2:])); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(s.cache.dir); err != nil {
				t.Fatal(err)
			}
			fresh, err := Open(s.Git.Dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fresh.Close() })
			for _, labels := range [][]string{{"scope:durable"}, nil} {
				got, hit, err := fresh.IndexedAnchoredAnswers(t.Context(), labels, nil, ListOpts{Limit: 2})
				if err != nil || !hit || len(got) != 2 {
					t.Fatalf("limit pushdown labels=%v: got %d %v %v", labels, len(got), hit, err)
				}
				slices.SortFunc(got, func(a, b model.Answer) int {
					if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
						return c
					}
					return cmp.Compare(a.ID, b.ID)
				})
				gotIDs := []model.EntityID{got[0].ID, got[1].ID}
				if !slices.Equal(gotIDs, wantTop) {
					t.Fatalf("limit pushdown labels=%v: got %v, want %v", labels, gotIDs, wantTop)
				}
			}
			if _, err := fresh.ListAnswers(t.Context(), false, false); err == nil {
				t.Fatal("deleted non-top-K answers remained foldable")
			}
		})
	}
}

func TestAnchoredStatusMetadataSkipsUnanchoredScale(t *testing.T) {
	for _, count := range []int{1, 100} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s := initStore(t)
			anchored := create(t, s, []model.Op{model.CreateNote{
				Nonce:   model.NewNonce(),
				Title:   "anchored note",
				Anchors: []model.Anchor{{Kind: model.AnchorPath, Value: "svc/a.go"}},
			}}).EntityID()
			unanchoredNotes := make([]model.EntityID, 0, count)
			unanchoredAnswers := make([]model.EntityID, 0, count)
			for i := range count {
				unanchoredNotes = append(unanchoredNotes, create(t, s, noteOps(fmt.Sprintf("note %d", i))).EntityID())
				unanchoredAnswers = append(unanchoredAnswers, create(t, s, answerOps(fmt.Sprintf("answer %d", i))).EntityID())
			}
			if _, hit, err := s.StatusMetadata(t.Context(), model.KindNote, model.KindAnswer); err != nil || !hit {
				t.Fatalf("warm status metadata = %v %v", hit, err)
			}
			qNote, err := captureQueryMetadata(t.Context(), s, model.KindNote)
			if err != nil {
				t.Fatal(err)
			}
			qAns, err := captureQueryMetadata(t.Context(), s, model.KindAnswer)
			if err != nil {
				t.Fatal(err)
			}
			db, err := bolt.Open(qNote.indexPath(), 0o600, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Update(func(tx *bolt.Tx) error {
				noteRows := queryMetadataBinding(tx, qNote.binding).Bucket(queryMetadataRowsBucket)
				for _, id := range unanchoredNotes {
					if err := noteRows.Put([]byte(id), []byte("not JSON")); err != nil {
						return err
					}
				}
				ansRows := queryMetadataBinding(tx, qAns.binding).Bucket(queryMetadataRowsBucket)
				for _, id := range unanchoredAnswers {
					if err := ansRows.Put([]byte(id), []byte("not JSON")); err != nil {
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
			expectedTips := make(map[string]model.SHA, len(qNote.tips)+len(qAns.tips))
			for id, tip := range qNote.tips {
				expectedTips[refs.For(model.KindNote, id)] = tip
			}
			for id, tip := range qAns.tips {
				expectedTips[refs.For(model.KindAnswer, id)] = tip
			}
			fresh, err := Open(s.Git.Dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fresh.Close() })
			view, hit, err := fresh.AnchoredStatusMetadata(t.Context(), expectedTips, model.KindNote, model.KindAnswer)
			if err != nil || !hit || len(view.Records) != 1 || view.Records[0].ID != anchored {
				t.Fatalf("anchored status metadata = %v %v %v", view.Records, hit, err)
			}
			expectedTips[refs.For(model.KindNote, anchored)] = "0000000000000000000000000000000000000000"
			if _, hit, err := fresh.AnchoredStatusMetadata(t.Context(), expectedTips, model.KindNote, model.KindAnswer); err != nil || hit {
				t.Fatalf("mismatched tips = hit %v, err %v; want false, nil", hit, err)
			}
			if _, _, err := fresh.StatusMetadata(t.Context(), model.KindNote, model.KindAnswer); err == nil {
				t.Fatal("full status metadata did not read corrupted unanchored rows")
			}
		})
	}
}
