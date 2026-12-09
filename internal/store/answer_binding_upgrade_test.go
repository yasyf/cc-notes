package store

import (
	"fmt"
	"reflect"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/answermatch"
	"github.com/yasyf/cc-notes/model"
)

func TestAnswerReadsBuildAMissingBindingAfterAVersionBump(t *testing.T) {
	s := initStore(t)
	for i := range 3 {
		if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
			Nonce: model.NewNonce(), Title: fmt.Sprintf("restart the daemon %d", i), Body: "yes, restart it",
			Tags: []string{"scope:durable"},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	asked := answermatch.Tokenize("restart the daemon")
	want, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked)
	if err != nil {
		t.Fatal(err)
	}
	q, err := queryMetadataIdentity(t.Context(), s, model.KindAnswer)
	if err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(q.indexPath(), 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		atom := queryMetadataAtom(q.binding)
		if err := tx.Bucket(queryMetadataRootBucket).DeleteBucket(atom); err != nil {
			return err
		}
		if generations := tx.Bucket(queryGenerationsBucket); generations.Bucket(atom) != nil {
			if err := generations.DeleteBucket(atom); err != nil {
				return err
			}
		}
		root, err := managedRoot(tx)
		if err != nil {
			return err
		}
		return root.Delete(querySourceKey(q.binding))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := s.IndexedAnswerMatches(t.Context(), []string{"scope:durable"}, asked)
	if err != nil {
		t.Fatalf("answer match after a version bump: %v", err)
	}
	if len(got.Answers) != 3 || !reflect.DeepEqual(got, want) {
		t.Fatalf("rebuilt corpus differs:\n got %+v\nwant %+v", got, want)
	}
	if _, _, err := s.StatusMetadata(t.Context(), model.KindAnswer); err != nil {
		t.Fatalf("status after a version bump: %v", err)
	}
}
