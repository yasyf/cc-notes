package toolserver_test

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/yasyf/cc-notes/internal/toolserver"
)

func TestRetainedPoolPinsOwnerAcrossEviction(t *testing.T) {
	repoA := initTestRepo(t, "Ada A", "ada@a.test")
	repoB := initTestRepo(t, "Ben B", "ben@b.test")

	pool := toolserver.NewRetainedPool(1)

	first, releaseFirst := pool.Get(t.Context(), repoA)
	if first == nil || releaseFirst == nil {
		t.Fatal("pool.Get(repoA) returned nil")
	}

	second, releaseSecond := pool.Get(t.Context(), repoB)
	if second == nil || releaseSecond == nil {
		t.Fatal("pool.Get(repoB) returned nil")
	}

	sA, err := first.Store(t.Context())
	if err != nil {
		t.Fatalf("first.Store() after eviction failed: %v", err)
	}
	if err := sA.Close(); err != nil {
		t.Fatalf("close borrowed repoA store: %v", err)
	}

	releaseFirst()
	releaseFirst()

	if _, err := first.Store(t.Context()); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("first.Store() after release = %v, want fs.ErrClosed", err)
	}

	pool.Close()

	sB, err := second.Store(t.Context())
	if err != nil {
		t.Fatalf("second.Store() while pinned across pool.Close() failed: %v", err)
	}
	if err := sB.Close(); err != nil {
		t.Fatalf("close borrowed repoB store: %v", err)
	}

	releaseSecond()
	if _, err := second.Store(t.Context()); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("second.Store() after release = %v, want fs.ErrClosed", err)
	}
}
