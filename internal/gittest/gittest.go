// Package gittest provides the shared real-git fixtures cc-notes tests and
// benchmarks build on: an environment scrub, a git command runner, repo
// bootstrappers, and a shallow-clone graft. Importing it has no side effects;
// the home isolation a test binary reaching per-user state declares lives in
// internal/homeguard.
package gittest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/managed"
)

// ScrubEnv clears every git environment knob that could leak host state into
// a test, pins global/system config to /dev/null, and disables detached
// maintenance so no Git process outlives its test repository. t.Setenv with
// the original value registers the restore before os.Unsetenv removes the key.
func ScrubEnv(t testing.TB) {
	t.Helper()
	for _, key := range []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
		"GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE", "GIT_CEILING_DIRECTORIES",
		"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE",
		"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_COMMITTER_DATE",
		"GIT_EDITOR", "EMAIL", "GIT_ASKPASS", "SSH_ASKPASS", "CC_NOTES_ACTOR",
		"CC_NOTES_SESSION_ID", "GROK_SESSION_ID", "CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "PI_SESSION_ID",
		"CURSOR_AGENT_SOCKET", "CCN_REPO", "CC_NOTES_PROJECT_DIR",
		"CURSOR_PROJECT_DIR", "CLAUDE_PROJECT_DIR", "PI_PROJECT_DIR",
	} {
		if value, ok := os.LookupEnv(key); ok {
			t.Setenv(key, value)
			_ = os.Unsetenv(key)
		}
	}
	t.Setenv("CURSOR_AGENT_SOCKET", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "maintenance.auto")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
}

// Git runs a git command in dir and returns its trimmed combined output,
// failing the test on error.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	//nolint:gosec // G204: test helper shells out to git with fixed argv[0] and test-controlled args.
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Dirs returns the repository's per-worktree and shared git directories.
func Dirs(t testing.TB, dir string) (gitDir, commonDir string) {
	t.Helper()
	lines := strings.Split(Git(t, dir, "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir"), "\n")
	if len(lines) != 2 {
		t.Fatalf("rev-parse git dirs returned %d lines, want 2", len(lines))
	}
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
}

// InitializeEmpty installs managed state for a fixture known to contain no entity refs.
func InitializeEmpty(t testing.TB, dir string) {
	t.Helper()
	_, common := Dirs(t, dir)
	if err := managed.Initialize(context.Background(), common); err != nil {
		t.Fatal(err)
	}
}

// InitRepo scrubs the git environment and creates a repository on branch
// main with a local "Test User <test@example.com>" identity, returning its
// directory.
func InitRepo(t testing.TB) string {
	t.Helper()
	ScrubEnv(t)
	dir := t.TempDir()
	Git(t, dir, "init", "-q", "-b", "main")
	Git(t, dir, "config", "user.name", "Test User")
	Git(t, dir, "config", "user.email", "test@example.com")
	if err := managed.Initialize(context.Background(), filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Shallow grafts the repository at dir at boundary, writing that sha to the
// shared git directory's shallow file in the one-commit-per-line format git
// and go-git's ShallowStorage read. The objects behind boundary stay present,
// which is what a shallow clone that later fetched more history looks like and
// what discriminates a graft from a missing object.
func Shallow(t testing.TB, dir, boundary string) {
	t.Helper()
	_, commonDir := Dirs(t, dir)
	if err := os.WriteFile(filepath.Join(commonDir, "shallow"), []byte(boundary+"\n"), 0o600); err != nil {
		t.Fatalf("write shallow file: %v", err)
	}
}

// Unshallow removes the repository's graft, the way git fetch --unshallow
// leaves it: every object stays, and the shallow file is gone.
func Unshallow(t testing.TB, dir string) {
	t.Helper()
	_, commonDir := Dirs(t, dir)
	if err := os.Remove(filepath.Join(commonDir, "shallow")); err != nil {
		t.Fatalf("remove shallow file: %v", err)
	}
}

// ShallowClone clones source at depth over the file transport — the real
// shallow negotiation, never the local hardlink shortcut — into a fresh
// directory with the same local identity InitRepo sets, returning it.
func ShallowClone(t testing.TB, source string, depth int) string {
	t.Helper()
	dir := t.TempDir()
	Git(t, filepath.Dir(dir), "clone", "-q", "--no-local", "--depth="+strconv.Itoa(depth), "--single-branch", "file://"+source, dir)
	Git(t, dir, "config", "user.name", "Test User")
	Git(t, dir, "config", "user.email", "test@example.com")
	if err := managed.Initialize(context.Background(), filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// AddWorktree adds a linked worktree of repo on the new branch and returns its
// directory.
func AddWorktree(t testing.TB, repo, branch string) string {
	t.Helper()
	dir := t.TempDir()
	Git(t, repo, "worktree", "add", "-q", "-b", branch, dir)
	return dir
}

// InitBare scrubs the git environment and creates a bare repository,
// returning its directory.
func InitBare(t testing.TB) string {
	t.Helper()
	ScrubEnv(t)
	dir := t.TempDir()
	Git(t, dir, "init", "-q", "--bare")
	if err := managed.Initialize(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	return dir
}
