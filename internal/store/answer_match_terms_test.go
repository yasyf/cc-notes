package store

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/model"
)

func TestAnswerMatchTermsProjection(t *testing.T) {
	tags := []string{"Orion", "match:hidden phrase", "owner:masked"}
	row := projectQueryMetadata("binding", "tip", model.Answer{
		ID: "answer", Title: "Nebula alerts", Body: "Quasar nebula quasar", Tags: tags,
	})
	wantTerms := map[string]int{
		"nebula": 2,
		"alerts": 1,
		"orion":  1,
		"match":  1,
		"hidden": 1,
		"phrase": 1,
		"owner":  1,
		"masked": 1,
		"quasar": 2,
	}
	if row.AnswerTokenCount != 11 {
		t.Fatalf("token count = %d, want 11", row.AnswerTokenCount)
	}
	if !reflect.DeepEqual(row.AnswerTerms, wantTerms) {
		t.Fatalf("terms = %v, want %v", row.AnswerTerms, wantTerms)
	}
	if !slices.Equal(tags, []string{"Orion", "match:hidden phrase", "owner:masked"}) {
		t.Fatalf("projection changed labels: %v", tags)
	}
}

func TestAnswerMatchTermsReplaceDeleteAndRollback(t *testing.T) {
	db := newQueryMetadataDB(t)
	original := projectQueryMetadata("binding", "old-tip", model.Answer{ID: "answer", Title: "Nebula", Body: "Quasar"})
	other := projectQueryMetadata("binding", "other-tip", model.Answer{ID: "other", Title: "Nebula", Body: "Quasar quasar"})
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := replaceQueryMetadata(t.Context(), tx, original); err != nil {
			return err
		}
		return replaceQueryMetadata(t.Context(), tx, other)
	}); err != nil {
		t.Fatal(err)
	}
	counts := func(term string) map[model.EntityID]int {
		t.Helper()
		found := make(map[model.EntityID]int)
		if err := db.View(func(tx *bolt.Tx) error {
			prefix := append(queryMetadataLabelPrefix(model.KindAnswer, term), 0)
			cursor := queryMetadataBinding(tx, "binding").Bucket(queryMetadataAnswerTermsBucket).Cursor()
			for key, value := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, value = cursor.Next() {
				id, count, err := decodeAnswerTermPosting(value)
				if err != nil {
					return err
				}
				found[model.EntityID(id)] = count
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return found
	}
	check := func(term string, want map[model.EntityID]int) {
		t.Helper()
		if got := counts(term); !reflect.DeepEqual(got, want) {
			t.Fatalf("term %q: got %v want %v", term, got, want)
		}
	}
	check("nebula", map[model.EntityID]int{"answer": 1, "other": 1})
	check("quasar", map[model.EntityID]int{"answer": 1, "other": 2})
	replacement := projectQueryMetadata("binding", "new-tip", model.Answer{ID: "answer", Title: "Pulsar pulsar", Body: "Quasar quasar quasar"})
	rollback := errors.New("rollback")
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := replaceQueryMetadata(t.Context(), tx, replacement); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("replace rollback = %v", err)
	}
	check("nebula", map[model.EntityID]int{"answer": 1, "other": 1})
	check("pulsar", map[model.EntityID]int{})
	check("quasar", map[model.EntityID]int{"answer": 1, "other": 2})
	if err := db.Update(func(tx *bolt.Tx) error { return replaceQueryMetadata(t.Context(), tx, replacement) }); err != nil {
		t.Fatal(err)
	}
	check("nebula", map[model.EntityID]int{"other": 1})
	check("pulsar", map[model.EntityID]int{"answer": 2})
	check("quasar", map[model.EntityID]int{"answer": 3, "other": 2})
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := deleteQueryMetadata(t.Context(), tx, "binding", "answer"); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("delete rollback = %v", err)
	}
	check("pulsar", map[model.EntityID]int{"answer": 2})
	check("quasar", map[model.EntityID]int{"answer": 3, "other": 2})
	if err := db.Update(func(tx *bolt.Tx) error { return deleteQueryMetadata(t.Context(), tx, "binding", "answer") }); err != nil {
		t.Fatal(err)
	}
	check("pulsar", map[model.EntityID]int{})
	check("nebula", map[model.EntityID]int{"other": 1})
	check("quasar", map[model.EntityID]int{"other": 2})
}
