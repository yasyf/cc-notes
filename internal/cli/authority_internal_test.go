package cli

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/model"
)

func openColdAuthorityStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := gittest.InitRepo(t)
	s, err := store.OpenContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := os.Remove(managed.Path(s.RecordsCommonDir())); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if s.AuthorityExists() {
		t.Fatal("fresh repo already has managed authority")
	}
	logPath, err := s.AuthorityImportLog()
	if err != nil {
		t.Fatal(err)
	}
	return s, logPath
}

func TestEnsureAuthorityConcurrentCallersWaitAcrossImportLogAndRebuildLocks(t *testing.T) {
	s, logPath := openColdAuthorityStore(t)
	held, locked, err := tryLockImportLog(logPath)
	if err != nil || !locked {
		t.Fatalf("tryLockImportLog = (%v, %v, %v)", held, locked, err)
	}
	rebuild, err := managed.TryLockRebuild(s.RecordsCommonDir())
	if err != nil || rebuild == nil {
		_ = held.Close()
		t.Fatalf("TryLockRebuild = (%v, %v)", rebuild, err)
	}
	defer func() { _ = rebuild.Close() }()
	const wantLog = "importing records\n"
	if _, err := held.WriteString(wantLog); err != nil {
		t.Fatal(err)
	}
	if err := held.Sync(); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- ensureAuthority(t.Context(), s, io.Discard) }()
	}
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-results:
		t.Fatalf("waiter returned while import log lock was held: %v", err)
	default:
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	select {
	case err := <-results:
		t.Fatalf("waiter returned while rebuild lock remained held: %v", err)
	default:
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != wantLog {
		t.Fatalf("concurrent callers modified import log during rebuild: %q; want %q", data, wantLog)
	}
	if err := managed.Initialize(t.Context(), s.RecordsCommonDir()); err != nil {
		t.Fatal(err)
	}
	if err := rebuild.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("waiter after rebuild release: %v", err)
		}
	}
}

func TestEnsureAuthoritySpawnPathBuildsAuthority(t *testing.T) {
	dir := gittest.InitRepo(t)
	s, err := store.OpenContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{
		Nonce: model.NewNonce(),
		Title: "spawned import proof",
		Body:  "body",
	}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(managed.Path(s.RecordsCommonDir())); err != nil {
		t.Fatal(err)
	}
	if s.AuthorityExists() {
		t.Fatal("authority still exists after removal")
	}
	home := t.TempDir()
	type runResult struct {
		out string
		err error
	}
	results := make(chan runResult, 2)
	for i := range 2 {
		go func(idx int) {
			cmd := exec.CommandContext(t.Context(), TestBinary, "note", "add", "spawned write "+string(rune('A'+idx)), "--repo", dir)
			cmd.Env = append(os.Environ(), "CC_NOTES_HOME="+home)
			out, err := cmd.CombinedOutput()
			results <- runResult{out: string(out), err: err}
		}(i)
	}
	for range 2 {
		res := <-results
		if res.err != nil {
			t.Fatalf("concurrent cold note add failed: %v\n%s", res.err, res.out)
		}
	}
	if !s.AuthorityExists() {
		t.Fatal("authority was not created by spawned importer")
	}
	cmd := exec.CommandContext(t.Context(), TestBinary, "answer", "list", "--repo", dir)
	cmd.Env = append(os.Environ(), "CC_NOTES_HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "spawned import proof") {
		t.Fatalf("answer list after spawn = %v\n%s", err, out)
	}
}

func TestEnsureAuthorityConcurrentCallerUnblocksWhenAuthorityAppears(t *testing.T) {
	s, logPath := openColdAuthorityStore(t)
	held, locked, err := tryLockImportLog(logPath)
	if err != nil || !locked {
		t.Fatalf("tryLockImportLog = (%v, %v, %v)", held, locked, err)
	}
	const wantLog = "importing records\n"
	if _, err := held.WriteString(wantLog); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ensureAuthority(t.Context(), s, io.Discard) }()
	time.Sleep(80 * time.Millisecond)
	if err := managed.Initialize(t.Context(), s.RecordsCommonDir()); err != nil {
		t.Fatal(err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("ensureAuthority after authority appeared: %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != wantLog {
		t.Fatalf("import log = %q; want %q", data, wantLog)
	}
}

func TestEnsureAuthorityWaitsOnRebuildLockWithoutTruncatingLog(t *testing.T) {
	s, logPath := openColdAuthorityStore(t)
	const wantLog = "previous log line\n"
	if err := os.WriteFile(logPath, []byte(wantLog), 0o600); err != nil {
		t.Fatal(err)
	}
	rebuild, err := managed.TryLockRebuild(s.RecordsCommonDir())
	if err != nil || rebuild == nil {
		t.Fatalf("TryLockRebuild = (%v, %v)", rebuild, err)
	}
	t.Cleanup(func() { _ = rebuild.Close() })
	t.Setenv(managed.LockWaitEnv, "100ms")
	err = ensureAuthority(t.Context(), s, io.Discard)
	if !errors.Is(err, ErrAuthorityImporting) {
		t.Fatalf("ensureAuthority = %v; want ErrAuthorityImporting", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != wantLog {
		t.Fatalf("import log truncated while rebuild lock held: %q; want %q", data, wantLog)
	}
}

func TestWithoutEnvStripsOnlyTargetKey(t *testing.T) {
	got := withoutEnv([]string{"A=1", managed.LockWaitEnv + "=2s", managed.LockWaitEnv + "_EXTRA=3", "B=2"}, managed.LockWaitEnv)
	want := []string{"A=1", managed.LockWaitEnv + "_EXTRA=3", "B=2"}
	if !slices.Equal(got, want) {
		t.Fatalf("withoutEnv = %v; want %v", got, want)
	}
}
