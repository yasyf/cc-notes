package gitobj_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/model"
)

func TestReadChainsMatchesReadChain(t *testing.T) {
	dir := initRepo(t)
	repo := open(t, dir)
	sig := gitobj.Signature{Name: testName, Email: testEmail, When: t0}
	write := func(parents []model.SHA, lamport model.Lamport, op model.Op) model.SHA {
		t.Helper()
		sha, err := repo.WriteOpsCommit(t.Context(), parents, sig, "batch chain", model.Pack{Lamport: lamport, Ops: []model.Op{op}})
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}
	rootA := write(nil, 1, model.CreateNote{Nonce: model.NewNonce(), Title: "a"})
	leftA := write([]model.SHA{rootA}, 2, model.AddTag{Tag: "left"})
	rightA := write([]model.SHA{rootA}, 2, model.AddTag{Tag: "right"})
	mergeA := write([]model.SHA{leftA, rightA}, 3, model.SetTitle{Title: "merge"})
	rootB := write(nil, 1, model.CreateNote{Nonce: model.NewNonce(), Title: "b"})
	childB := write([]model.SHA{rootB}, 2, model.SetBody{Body: "body"})
	gittest.Git(t, dir, "update-ref", "refs/cc-notes/notes/a", string(mergeA))
	gittest.Git(t, dir, "update-ref", "refs/cc-notes/notes/b", string(childB))
	gittest.Git(t, dir, "repack", "-adq")

	tips := []model.SHA{mergeA, childB, leftA, mergeA}
	ctx, readers := gitobj.WithReaders(t.Context())
	defer func() {
		if err := readers.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	workCtx, work := gitobj.WithReadWork(ctx)
	got, err := repo.ReadChains(workCtx, tips)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(tips) {
		t.Fatalf("len(chains) = %d, want %d", len(got), len(tips))
	}
	for i, tip := range tips {
		want, err := repo.ReadChain(ctx, tip)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got[i], want) {
			t.Fatalf("tip %d (%s): got %#v, want %#v", i, tip, got[i], want)
		}
	}
	if _, _, decodes := work.Snapshot(); decodes != 12 {
		t.Fatalf("pack decodes = %d, want 12", decodes)
	}
}

func TestReadChainsMissingObjectBackfillAndCorrupt(t *testing.T) {
	dir := initRepo(t)
	_, common := gittest.Dirs(t, dir)
	repo := open(t, dir)
	sig := gitobj.Signature{Name: testName, Email: testEmail, When: t0}
	root, err := repo.WriteOpsCommit(t.Context(), nil, sig, "root", createPack)
	if err != nil {
		t.Fatal(err)
	}
	child, err := repo.WriteOpsCommit(t.Context(), []model.SHA{root}, sig, "child", retitlePack)
	if err != nil {
		t.Fatal(err)
	}
	healthy, err := repo.WriteOpsCommit(t.Context(), nil, sig, "healthy", createPack)
	if err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.Join(common, "objects", string(root)[:2], string(root)[2:])
	rootBytes, err := os.ReadFile(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rootPath); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.ReadChains(t.Context(), []model.SHA{healthy, child}); !errors.Is(err, gitobj.ErrIncompleteChain) {
		t.Fatalf("missing parent without backfill = %v, want ErrIncompleteChain", err)
	}

	calls := 0
	repo.BackfillWith(func(_ context.Context, tip model.SHA) error {
		calls++
		if tip != child {
			t.Fatalf("backfill tip = %s, want %s", tip, child)
		}
		return os.WriteFile(rootPath, rootBytes, 0o600)
	})
	chains, err := repo.ReadChains(t.Context(), []model.SHA{healthy, child})
	if err != nil {
		t.Fatalf("ReadChains with backfill: %v", err)
	}
	if calls != 1 || len(chains) != 2 || len(chains[0]) != 1 || len(chains[1]) != 2 || chains[1][1].SHA != root {
		t.Fatalf("restored chains = %#v, calls=%d", chains, calls)
	}

	gittest.Git(t, dir, "commit", "--allow-empty", "-qm", "empty")
	corrupt := model.SHA(gittest.Git(t, dir, "rev-parse", "HEAD"))
	if _, err := repo.ReadChains(t.Context(), []model.SHA{healthy, corrupt}); !errors.Is(err, gitobj.ErrCorruptCommit) {
		t.Fatalf("corrupt commit = %v, want ErrCorruptCommit", err)
	}
}

func TestListPrefixesManyLooseRefs(t *testing.T) {
	dir := initRepo(t)
	gittest.Git(t, dir, "commit", "--allow-empty", "-qm", "first")
	first := gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.Git(t, dir, "commit", "--allow-empty", "-qm", "second")
	second := gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.Git(t, dir, "update-ref", "refs/cc-notes/notes/packed-keep", first)
	gittest.Git(t, dir, "update-ref", "refs/cc-notes/notes/packed-override", first)
	gittest.Git(t, dir, "update-ref", "refs/cc-notes/notes/packed-shadowed", first)
	gittest.Git(t, dir, "pack-refs", "--all", "--prune")

	_, common := gittest.Dirs(t, dir)
	notesDir := filepath.Join(common, "refs", "cc-notes", "notes")
	if err := os.MkdirAll(notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := map[string]model.SHA{
		"refs/cc-notes/notes/packed-keep":     model.SHA(first),
		"refs/cc-notes/notes/packed-override": model.SHA(second),
	}
	if err := os.WriteFile(filepath.Join(notesDir, "packed-override"), []byte(second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "packed-shadowed"), []byte("ref: refs/cc-notes/notes/packed-keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "ignored.lock"), []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		name := fmt.Sprintf("loose-%03d", i)
		if err := os.WriteFile(filepath.Join(notesDir, name), []byte(second+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		want["refs/cc-notes/notes/"+name] = model.SHA(second)
	}
	repo := open(t, dir)
	t.Setenv("PATH", t.TempDir())
	got, err := repo.ListPrefix(t.Context(), "refs/cc-notes/notes/")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListPrefix returned %d refs, want %d", len(got), len(want))
	}
}
