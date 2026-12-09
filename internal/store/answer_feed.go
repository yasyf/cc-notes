package store

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/model"
)

var (
	answerFeedEpochKey      = []byte("epoch")
	answerFeedWriterKey     = []byte("writer")
	answerFeedEntriesBucket = []byte("entries")
	answerFeedWriterVersion = []byte("11.1")
	answerFeedCap           = uint64(10000)
)

func ensureAnswerFeedBucket(binding *bolt.Bucket) (*bolt.Bucket, error) {
	feed, err := binding.CreateBucketIfNotExists(queryMetadataAnswerFeedBucket)
	if err != nil {
		return nil, err
	}
	if len(feed.Get(answerFeedEpochKey)) == 0 {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		if err := feed.Put(answerFeedEpochKey, []byte(hex.EncodeToString(raw[:]))); err != nil {
			return nil, err
		}
	}
	if !bytes.Equal(feed.Get(answerFeedWriterKey), answerFeedWriterVersion) {
		if err := feed.Put(answerFeedWriterKey, answerFeedWriterVersion); err != nil {
			return nil, err
		}
	}
	return feed.CreateBucketIfNotExists(answerFeedEntriesBucket)
}

func appendAnswerFeed(binding *bolt.Bucket, id model.EntityID) error {
	entries, err := ensureAnswerFeedBucket(binding)
	if err != nil {
		return err
	}
	seq, err := entries.NextSequence()
	if err != nil {
		return err
	}
	if err := entries.Put(binary.BigEndian.AppendUint64(nil, seq), []byte(id)); err != nil {
		return err
	}
	return pruneAnswerFeed(entries, seq)
}

func pruneAnswerFeed(entries *bolt.Bucket, lastSeq uint64) error {
	if lastSeq <= answerFeedCap {
		return nil
	}
	floor := lastSeq - answerFeedCap
	cursor := entries.Cursor()
	for key, _ := cursor.First(); key != nil && binary.BigEndian.Uint64(key) <= floor; key, _ = cursor.First() {
		if err := cursor.Delete(); err != nil {
			return err
		}
	}
	return nil
}
