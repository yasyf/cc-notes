package gitcmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/model"
)

func initRepoNoIdentity(t *testing.T) gitcmd.Git {
	t.Helper()
	gittest.ScrubEnv(t)
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	return gitcmd.Git{Dir: dir}
}

func initRepo(t *testing.T) gitcmd.Git {
	t.Helper()
	return gitcmd.Git{Dir: gittest.InitRepo(t)}
}

func commitEmpty(t *testing.T, g gitcmd.Git, msg string) model.SHA {
	t.Helper()
	gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", msg)
	return model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
}

func resolve(t *testing.T, dir, ref string) model.SHA {
	t.Helper()
	return model.SHA(gittest.Git(t, dir, "rev-parse", "--verify", ref))
}

func TestUpdateRefCreateAndCAS(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	c1 := commitEmpty(t, g, "c1")
	c2 := commitEmpty(t, g, "c2")
	ref := "refs/cc-notes/notes/" + string(c1)

	if err := g.UpdateRef(ctx, ref, c1, ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := resolve(t, g.Dir, ref); got != c1 {
		t.Fatalf("after create: ref at %s, want %s", got, c1)
	}

	if err := g.UpdateRef(ctx, ref, c2, ""); !errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("create when exists: got %v, want ErrCASMismatch", err)
	}
	if got := resolve(t, g.Dir, ref); got != c1 {
		t.Fatalf("failed create moved ref to %s, want %s", got, c1)
	}

	if err := g.UpdateRef(ctx, ref, c2, c1); err != nil {
		t.Fatalf("cas update: %v", err)
	}
	if got := resolve(t, g.Dir, ref); got != c2 {
		t.Fatalf("after cas update: ref at %s, want %s", got, c2)
	}

	if err := g.UpdateRef(ctx, ref, c1, c1); !errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("stale old: got %v, want ErrCASMismatch", err)
	}
	if got := resolve(t, g.Dir, ref); got != c2 {
		t.Fatalf("failed cas moved ref to %s, want %s", got, c2)
	}

	missing := "refs/cc-notes/notes/" + string(c2)
	if err := g.UpdateRef(ctx, missing, c2, c1); !errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("expected-old on missing ref: got %v, want ErrCASMismatch", err)
	}
}

func TestUpdateRefsAtomicCAS(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	base := commitEmpty(t, g, "base")
	next := commitEmpty(t, g, "next")
	other := commitEmpty(t, g, "other")
	left := "refs/cc-notes/notes/" + string(base)
	right := "refs/cc-notes/tasks/" + string(base)
	if err := g.UpdateRefs(ctx, []gitcmd.RefUpdate{
		{Ref: left, New: base},
		{Ref: right, New: base},
	}); err != nil {
		t.Fatalf("create transaction: %v", err)
	}
	if err := g.UpdateRefs(ctx, []gitcmd.RefUpdate{
		{Ref: left, New: next, Old: base},
		{Ref: right, New: other, Old: next},
	}); !errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("stale transaction = %v, want ErrCASMismatch", err)
	}
	if got := resolve(t, g.Dir, left); got != base {
		t.Fatalf("failed transaction moved left to %s, want %s", got, base)
	}
	if got := resolve(t, g.Dir, right); got != base {
		t.Fatalf("failed transaction moved right to %s, want %s", got, base)
	}
	if err := g.UpdateRefs(ctx, []gitcmd.RefUpdate{
		{Ref: left, New: next, Old: base},
		{Ref: right, New: other, Old: base},
	}); err != nil {
		t.Fatalf("update transaction: %v", err)
	}
	if got := resolve(t, g.Dir, left); got != next {
		t.Fatalf("left = %s, want %s", got, next)
	}
	if got := resolve(t, g.Dir, right); got != other {
		t.Fatalf("right = %s, want %s", got, other)
	}
}

func TestUpdateRefsRejectsInvalidTransaction(t *testing.T) {
	g := initRepo(t)
	sha := commitEmpty(t, g, "commit")
	for _, tc := range []struct {
		name    string
		updates []gitcmd.RefUpdate
	}{
		{name: "empty", updates: nil},
		{name: "empty ref", updates: []gitcmd.RefUpdate{{New: sha}}},
		{name: "empty new", updates: []gitcmd.RefUpdate{{Ref: "refs/x"}}},
		{name: "duplicate", updates: []gitcmd.RefUpdate{{Ref: "refs/x", New: sha}, {Ref: "refs/x", New: sha}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := g.UpdateRefs(t.Context(), tc.updates); err == nil {
				t.Fatal("UpdateRefs = nil, want error")
			}
		})
	}
}

func TestUpdateRefBranchPaths(t *testing.T) {
	for _, tc := range []struct {
		name   string
		branch string
	}{
		{name: "slashed branch", branch: "feature/sub/x"},
		{name: "exotic but valid branch", branch: "feat{x}/y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := initRepo(t)
			ctx := t.Context()
			c1 := commitEmpty(t, g, "c1")
			ref := "refs/cc-notes/tasks/" + tc.branch + "/" + string(c1)
			if err := g.UpdateRef(ctx, ref, c1, ""); err != nil {
				t.Fatalf("create %q: %v", ref, err)
			}
			if got := resolve(t, g.Dir, ref); got != c1 {
				t.Fatalf("ref %q at %s, want %s", ref, got, c1)
			}
		})
	}
}

func TestUpdateRefEmptyNew(t *testing.T) {
	g := initRepo(t)
	err := g.UpdateRef(t.Context(), "refs/cc-notes/x", "", "")
	if err == nil || errors.Is(err, gitcmd.ErrCASMismatch) {
		t.Fatalf("empty new: got %v, want plain error", err)
	}
}

func TestCheckRefFormat(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	for _, branch := range []string{"main", "feature/sub/x", "feat{x}/y", "v1.0.0"} {
		if err := g.CheckRefFormat(ctx, branch); err != nil {
			t.Errorf("CheckRefFormat(%q) = %v, want nil", branch, err)
		}
	}
	// "@" is absent: check-ref-format --branch reads it as the HEAD
	// shorthand and accepts it; the model's refNameValid still rejects it.
	for _, branch := range []string{"../evil", "feat ure", ".hidden", "a//b", "feature/", "x.lock", "a..b", "ref~1", "HEAD^"} {
		if err := g.CheckRefFormat(ctx, branch); err == nil {
			t.Errorf("CheckRefFormat(%q) = nil, want error", branch)
		}
	}
}

func TestUpdateRefConcurrentRace(t *testing.T) {
	g := initRepo(t)
	gittest.Git(t, g.Dir, "config", "core.filesRefLockTimeout", "3000")
	ctx := t.Context()
	base := commitEmpty(t, g, "base")
	ref := "refs/cc-notes/notes/" + string(base)
	if err := g.UpdateRef(ctx, ref, base, ""); err != nil {
		t.Fatalf("create: %v", err)
	}

	const n = 8
	shas := make([]model.SHA, n)
	for i := range n {
		shas[i] = commitEmpty(t, g, "contender")
	}

	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = g.UpdateRef(ctx, ref, shas[i], base)
		}()
	}
	wg.Wait()

	var winner model.SHA
	winners := 0
	for i, err := range errs {
		switch {
		case err == nil:
			winners++
			winner = shas[i]
		case !errors.Is(err, gitcmd.ErrCASMismatch):
			t.Fatalf("goroutine %d: got %v, want nil or ErrCASMismatch", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("got %d winners, want exactly 1 (errs: %v)", winners, errs)
	}
	if got := resolve(t, g.Dir, ref); got != winner {
		t.Fatalf("ref at %s, want winner %s", got, winner)
	}
}

func fsmonitoredCheckout(t *testing.T) (source, checkout gitcmd.Git, marker string) {
	t.Helper()
	bare := gittest.InitBare(t)
	source = initRepo(t)
	gittest.Git(t, source.Dir, "remote", "add", "origin", bare)
	tip := commitEmpty(t, source, "metadata without gitlinks")
	ref := "refs/cc-notes/notes/" + string(tip)
	if err := source.UpdateRef(t.Context(), ref, tip, ""); err != nil {
		t.Fatalf("create note ref: %v", err)
	}
	if err := source.Push(t.Context(), "origin", ref+":"+ref); err != nil {
		t.Fatalf("push note ref: %v", err)
	}

	checkout = initRepo(t)
	gittest.Git(t, checkout.Dir, "remote", "add", "origin", bare)
	if err := os.WriteFile(filepath.Join(checkout.Dir, "tracked"), []byte("checkout data\n"), 0o600); err != nil {
		t.Fatalf("write tracked file: %v", err)
	}
	gittest.Git(t, checkout.Dir, "add", "tracked")
	gittest.Git(t, checkout.Dir, "commit", "-q", "-m", "checkout index")
	hooks := t.TempDir()
	marker = filepath.Join(hooks, "queried")
	hook := filepath.Join(hooks, "fsmonitor")
	script := fmt.Sprintf("#!/bin/sh\n: > '%s'\nprintf 'token\\000'\n", marker)
	if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
		t.Fatalf("write fsmonitor hook: %v", err)
	}
	gittest.Git(t, checkout.Dir, "config", "core.fsmonitor", hook)
	gittest.Git(t, checkout.Dir, "config", "core.fsmonitorHookVersion", "2")
	gittest.Git(t, checkout.Dir, "status", "--porcelain")
	if err := os.Remove(marker); err != nil {
		t.Fatalf("index-reading setup did not invoke fsmonitor: %v", err)
	}
	gittest.Git(t, checkout.Dir, "fetch", "--refmap=", "origin", ref+":refs/cc-notes-sync/control/notes/"+string(tip))
	if err := os.Remove(marker); err != nil {
		t.Fatalf("native fetch control did not invoke fsmonitor: %v", err)
	}
	return source, checkout, marker
}

func pushFreshNote(t *testing.T, source, checkout gitcmd.Git) (fresh model.SHA, ref string) {
	t.Helper()
	fresh = commitEmpty(t, source, "fresh metadata without gitlinks")
	ref = "refs/cc-notes/notes/" + string(fresh)
	if err := source.UpdateRef(t.Context(), ref, fresh, ""); err != nil {
		t.Fatalf("create fresh note ref: %v", err)
	}
	if err := source.Push(t.Context(), "origin", ref+":"+ref); err != nil {
		t.Fatalf("push fresh note ref: %v", err)
	}
	if _, err := checkout.CommitSHA(t.Context(), string(fresh)); !errors.Is(err, gitcmd.ErrRevNotFound) {
		t.Fatalf("fresh metadata before fetch: %v, want ErrRevNotFound", err)
	}
	return fresh, ref
}

func readIndex(t *testing.T, g gitcmd.Git) []byte {
	t.Helper()
	gitDir, _ := gittest.Dirs(t, g.Dir)
	index, err := os.ReadFile(filepath.Join(gitDir, "index"))
	if err != nil {
		t.Fatalf("read checkout index: %v", err)
	}
	return index
}

func assertFsmonitorAndIndexUntouched(t *testing.T, checkout gitcmd.Git, marker string, before []byte) {
	t.Helper()
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fsmonitor marker after notes fetch: %v, want absent", err)
	}
	if !bytes.Equal(before, readIndex(t, checkout)) {
		t.Fatal("notes fetch changed the checkout index")
	}
}

func TestFetchNotesSkipsCheckoutIndexAndFsmonitor(t *testing.T) {
	source, checkout, marker := fsmonitoredCheckout(t)
	fresh, ref := pushFreshNote(t, source, checkout)
	before := readIndex(t, checkout)

	tracking := "refs/cc-notes-sync/origin/notes/" + string(fresh)
	if err := checkout.Fetch(t.Context(), "origin", ref+":"+tracking); err != nil {
		t.Fatalf("fetch note metadata: %v", err)
	}

	if got := resolve(t, checkout.Dir, tracking); got != fresh {
		t.Fatalf("tracking ref = %s, want %s", got, fresh)
	}
	if got := gittest.Git(t, checkout.Dir, "cat-file", "-t", string(fresh)); got != "commit" {
		t.Fatalf("fetched note object type = %q, want commit", got)
	}
	assertFsmonitorAndIndexUntouched(t, checkout, marker, before)
}

func TestFetchObjectsSkipsCheckoutIndexAndFsmonitor(t *testing.T) {
	source, checkout, marker := fsmonitoredCheckout(t)
	fresh, _ := pushFreshNote(t, source, checkout)
	before := readIndex(t, checkout)

	if err := checkout.FetchObjects(t.Context(), "origin", []model.SHA{fresh}); err != nil {
		t.Fatalf("fetch note objects: %v", err)
	}

	if got := gittest.Git(t, checkout.Dir, "cat-file", "-t", string(fresh)); got != "commit" {
		t.Fatalf("hydrated note object type = %q, want commit", got)
	}
	assertFsmonitorAndIndexUntouched(t, checkout, marker, before)
}

func TestFetchObjectsHydratesBlobReachableFromKnownCommit(t *testing.T) {
	source := initRepo(t)
	const contents = "promised note operations\n"
	if err := os.WriteFile(filepath.Join(source.Dir, "ops.json"), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, source.Dir, "add", "ops.json")
	gittest.Git(t, source.Dir, "commit", "-q", "-m", "note operations")
	gittest.Git(t, source.Dir, "config", "uploadpack.allowFilter", "true")
	blob := resolve(t, source.Dir, "HEAD:ops.json")

	for _, backend := range []bool{false, true} {
		t.Run(fmt.Sprintf("backend=%t", backend), func(t *testing.T) {
			thin := t.TempDir()
			gittest.Git(t, filepath.Dir(thin), "clone", "-q", "--no-checkout", "--filter=blob:none", "file://"+source.Dir, thin)
			if objectPresent(t, thin, blob) {
				t.Fatal("partial clone already contains the promised blob")
			}
			before := gittest.Git(t, thin, "for-each-ref", "--format=%(refname) %(objectname)")
			g := gitcmd.Git{Dir: thin}
			if backend {
				g = gitcmd.Backend(filepath.Join(thin, ".git"), thin)
			}

			if err := g.FetchObjects(t.Context(), "origin", []model.SHA{blob}); err != nil {
				t.Fatalf("fetch promised blob: %v", err)
			}
			if !objectPresent(t, thin, blob) {
				t.Fatal("fetch succeeded without hydrating the promised blob")
			}
			if got := gittest.Git(t, thin, "cat-file", "blob", string(blob)); got != strings.TrimSpace(contents) {
				t.Fatalf("hydrated content = %q, want %q", got, strings.TrimSpace(contents))
			}
			if after := gittest.Git(t, thin, "for-each-ref", "--format=%(refname) %(objectname)"); after != before {
				t.Fatalf("object fetch changed refs: before %q, after %q", before, after)
			}
		})
	}
}

func TestFetchPushRoundTrip(t *testing.T) {
	bare := gittest.InitBare(t)
	a := initRepo(t)
	gittest.Git(t, a.Dir, "remote", "add", "origin", bare)
	ctx := t.Context()
	c1 := commitEmpty(t, a, "c1")
	ref := "refs/cc-notes/notes/" + string(c1)
	if err := a.UpdateRef(ctx, ref, c1, ""); err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := a.Push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("push: %v", err)
	}
	if got := resolve(t, bare, ref); got != c1 {
		t.Fatalf("remote ref at %s, want %s", got, c1)
	}

	b := gitcmd.Git{Dir: t.TempDir()}
	gittest.Git(t, b.Dir, "init", "-q", "-b", "main")
	gittest.Git(t, b.Dir, "remote", "add", "origin", bare)
	gittest.Git(t, b.Dir, "config", "user.name", "Other User")
	gittest.Git(t, b.Dir, "config", "user.email", "other@example.com")
	if err := b.Fetch(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got := resolve(t, b.Dir, ref); got != c1 {
		t.Fatalf("fetched ref at %s, want %s", got, c1)
	}

	divergent := commitEmpty(t, b, "divergent")
	if err := b.UpdateRef(ctx, ref, divergent, c1); err != nil {
		t.Fatalf("diverge local ref: %v", err)
	}
	if err := b.Push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); !errors.Is(err, gitcmd.ErrNonFastForward) {
		t.Fatalf("diverged push: got %v, want ErrNonFastForward", err)
	}
	if got := resolve(t, bare, ref); got != c1 {
		t.Fatalf("rejected push moved remote ref to %s, want %s", got, c1)
	}
}

func leaseFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "lease")
	if err != nil {
		t.Fatalf("create lease: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

type writerPair struct {
	name         string
	unheld, held func() error
}

func heldWriterPairs(t *testing.T) []writerPair {
	t.Helper()
	g := initRepo(t)
	held := g.Holding(leaseFile(t))
	ctx := t.Context()
	missing := filepath.Join(t.TempDir(), "missing.git")
	ref := "refs/cc-notes/notes/0123"
	return []writerPair{
		{
			"delete remote ref",
			func() error { return g.DeleteRemoteRef(ctx, missing, ref) },
			func() error { return held.DeleteRemoteRef(ctx, missing, ref) },
		},
		{
			"push",
			func() error { return g.Push(ctx, missing, "refs/cc-notes/*:refs/cc-notes/*") },
			func() error { return held.Push(ctx, missing, "refs/cc-notes/*:refs/cc-notes/*") },
		},
		{
			"fetch",
			func() error { return g.FetchTracked(ctx, missing, nil, "refs/cc-notes/*:refs/cc-notes-sync/origin/*") },
			func() error {
				return held.FetchTracked(ctx, missing, nil, "refs/cc-notes/*:refs/cc-notes-sync/origin/*")
			},
		},
	}
}

func assertHeldFailsAsUnheld(t *testing.T, pairs []writerPair, want string) {
	t.Helper()
	for _, pair := range pairs {
		t.Run(pair.name, func(t *testing.T) {
			unheld := pair.unheld()
			if unheld == nil || !strings.Contains(unheld.Error(), want) {
				t.Fatalf("unheld %s = %v, want an error containing %q", pair.name, unheld, want)
			}
			if got := pair.held(); got == nil || got.Error() != unheld.Error() {
				t.Fatalf("held %s = %v, want the unheld error %q", pair.name, got, unheld)
			}
		})
	}
}

func TestHeldWritersFailExactlyAsUnheld(t *testing.T) {
	assertHeldFailsAsUnheld(t, heldWriterPairs(t), "does not appear to be a git repository")
}

func stubGit(t *testing.T, script string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git): %v", err)
	}
	dir := t.TempDir()
	stub := fmt.Sprintf("#!/bin/sh\n%s\nexec %q \"$@\"\n", script, realGit)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(stub), 0o755); err != nil {
		t.Fatalf("write git stub: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestHeldWritersDieByGitsSignalExactlyAsUnheld(t *testing.T) {
	tests := []struct {
		signal, want string
	}{
		{"TERM", "signal: terminated"},
		{"KILL", "signal: killed"},
	}
	for _, tt := range tests {
		t.Run(tt.signal, func(t *testing.T) {
			pairs := heldWriterPairs(t)
			stubGit(t, `case " $* " in *" push "*|*" fetch "*) kill -`+tt.signal+` $$ ;; esac`)

			assertHeldFailsAsUnheld(t, pairs, tt.want)
		})
	}
}

const signalReportEnv = "CC_NOTES_TEST_SIGNAL_REPORT"

func TestReportIgnoredSignals(t *testing.T) {
	report := os.Getenv(signalReportEnv)
	if report == "" {
		t.Skip("runs only as the git stub's report of the signals it inherited as ignored")
	}
	line := fmt.Sprintf("SIGHUP=%t SIGINT=%t\n", signal.Ignored(syscall.SIGHUP), signal.Ignored(syscall.SIGINT))
	f, err := os.OpenFile(report, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open signal report: %v", err)
	}
	if _, err := f.WriteString(line); err != nil {
		t.Fatalf("write signal report: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close signal report: %v", err)
	}
}

func TestAPushPastItsDeadlineKillsEveryProcessItsGitStarted(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held=%t", held), func(t *testing.T) {
			g := initRepo(t)
			pidFile := filepath.Join(t.TempDir(), "child.pid")
			stubGit(t, fmt.Sprintf("sleep 300 >/dev/null 2>&1 &\necho $! >%q\nwait", pidFile))
			push := g.Push
			if held {
				push = g.Holding(leaseFile(t)).Push
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

			if err := push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); err == nil {
				t.Fatal("push past its deadline returned nil, want an error")
			}
			raw, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatalf("read the stub's child pid: %v", err)
			}
			child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatalf("parse the stub's child pid %q: %v", raw, err)
			}
			for deadline := time.Now().Add(10 * time.Second); processRuns(t, child); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(child, syscall.SIGKILL)
					t.Fatalf("child %d of the git killed at its deadline still runs, want it killed with git", child)
				}
			}
		})
	}
}

func processRuns(t *testing.T, pid int) bool {
	t.Helper()
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	state := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && state == "" {
		return false
	}
	if err != nil {
		t.Fatalf("ps -p %d: %v", pid, err)
	}
	return !strings.HasPrefix(state, "Z")
}

func TestHeldPushInheritsTheCallersIgnoredSignals(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	tests := []struct {
		name      string
		ignoreHUP bool
	}{
		{"SIGHUP at default", false},
		{"SIGHUP ignored", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := initRepo(t)
			held := g.Holding(leaseFile(t))
			missing := filepath.Join(t.TempDir(), "missing.git")
			report := filepath.Join(t.TempDir(), "signals")
			stubGit(t, fmt.Sprintf("%s=%q %q -test.run='^TestReportIgnoredSignals$' >/dev/null 2>&1", signalReportEnv, report, self))
			if tt.ignoreHUP {
				signal.Ignore(syscall.SIGHUP)
				t.Cleanup(func() { signal.Reset(syscall.SIGHUP) })
			}
			if signal.Ignored(syscall.SIGHUP) != tt.ignoreHUP {
				t.Fatalf("this test process has SIGHUP ignored = %t, want %t before either push", !tt.ignoreHUP, tt.ignoreHUP)
			}

			_ = g.Push(t.Context(), missing, "refs/cc-notes/*:refs/cc-notes/*")
			_ = held.Push(t.Context(), missing, "refs/cc-notes/*:refs/cc-notes/*")

			raw, err := os.ReadFile(report)
			if err != nil {
				t.Fatalf("read signal report: %v", err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			want := fmt.Sprintf("SIGHUP=%t SIGINT=%t", tt.ignoreHUP, signal.Ignored(syscall.SIGINT))
			if len(lines) != 2 || lines[0] != want || lines[1] != want {
				t.Fatalf("ignored signals seen by unheld then held git = %q, want both %q", lines, want)
			}
		})
	}
}

func TestHeldFetchAndRejectedPushRoundTrip(t *testing.T) {
	bare := gittest.InitBare(t)
	a := initRepo(t)
	gittest.Git(t, a.Dir, "remote", "add", "origin", bare)
	ctx := t.Context()
	c1 := commitEmpty(t, a, "c1")
	ref := "refs/cc-notes/notes/" + string(c1)
	if err := a.UpdateRef(ctx, ref, c1, ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := a.Holding(leaseFile(t)).Push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("held push: %v", err)
	}

	b := gitcmd.Git{Dir: t.TempDir()}
	gittest.Git(t, b.Dir, "init", "-q", "-b", "main")
	gittest.Git(t, b.Dir, "remote", "add", "origin", bare)
	gittest.Git(t, b.Dir, "config", "user.name", "Other User")
	gittest.Git(t, b.Dir, "config", "user.email", "other@example.com")
	held := b.Holding(leaseFile(t))
	if err := held.FetchTracked(ctx, "origin", nil, "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("held fetch: %v", err)
	}
	if got := resolve(t, b.Dir, ref); got != c1 {
		t.Fatalf("held fetch put ref at %s, want %s", got, c1)
	}

	divergent := commitEmpty(t, b, "divergent")
	if err := b.UpdateRef(ctx, ref, divergent, c1); err != nil {
		t.Fatalf("diverge local ref: %v", err)
	}
	if err := held.Push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); !errors.Is(err, gitcmd.ErrNonFastForward) {
		t.Fatalf("held diverged push: got %v, want ErrNonFastForward", err)
	}
	if got := resolve(t, bare, ref); got != c1 {
		t.Fatalf("rejected held push moved remote ref to %s, want %s", got, c1)
	}
}

func TestPushSkipsPrePushHook(t *testing.T) {
	bare := gittest.InitBare(t)
	a := initRepo(t)
	gittest.Git(t, a.Dir, "remote", "add", "origin", bare)
	hooks := t.TempDir()
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write hook: %v", err)
	}
	gittest.Git(t, a.Dir, "config", "core.hooksPath", hooks)
	ctx := t.Context()
	c1 := commitEmpty(t, a, "c1")
	ref := "refs/cc-notes/notes/" + string(c1)
	if err := a.UpdateRef(ctx, ref, c1, ""); err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := a.Push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("push: %v", err)
	}
	if got := resolve(t, bare, ref); got != c1 {
		t.Fatalf("remote ref at %s, want %s", got, c1)
	}
}

func TestPushUpdatesFromAPartialCloneNeverFetchesTaggedHistory(t *testing.T) {
	bare := gittest.InitBare(t)
	gittest.Git(t, bare, "config", "uploadpack.allowFilter", "true")
	gittest.Git(t, bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	seed := initRepo(t)
	const tags = 8
	for i := range tags {
		commitEmpty(t, seed, fmt.Sprintf("release %d", i))
		gittest.Git(t, seed.Dir, "tag", fmt.Sprintf("release-%d", i))
	}
	gittest.Git(t, seed.Dir, "push", "-q", bare, "main", "--tags")

	thin := gitcmd.Git{Dir: t.TempDir()}
	gittest.Git(t, filepath.Dir(thin.Dir), "clone", "-q", "--filter=blob:none", "file://"+bare, thin.Dir)
	gittest.Git(t, thin.Dir, "config", "user.name", "Test User")
	gittest.Git(t, thin.Dir, "config", "user.email", "test@example.com")
	record := model.SHA(gittest.Git(t, thin.Dir, "commit-tree", "-m", "cc-notes: note create", "origin/main^{tree}"))
	ref := "refs/cc-notes/notes/" + string(record)
	trace := filepath.Join(t.TempDir(), "trace2.json")
	t.Setenv("GIT_TRACE2_EVENT", trace)

	if err := thin.PushUpdates(t.Context(), "origin", []gitcmd.RefUpdate{{Ref: ref, New: record}}); err != nil {
		t.Fatalf("push from the partial clone: %v", err)
	}
	if got := resolve(t, bare, ref); got != record {
		t.Fatalf("remote ref at %s, want %s", got, record)
	}
	if fetches := promisorFetches(t, trace); fetches != 0 {
		t.Fatalf("push lazily fetched tagged history from the promisor remote %d times for %d tags, want none", fetches, tags)
	}
}

func promisorFetches(t *testing.T, path string) int {
	t.Helper()
	trace, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read trace2 events: %v", err)
	}
	fetches := 0
	for line := range strings.Lines(string(trace)) {
		var event struct{ Event, Category, Key string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode trace2 event %q: %v", line, err)
		}
		if event.Event == "data" && event.Category == "promisor" && event.Key == "fetch_count" {
			fetches++
		}
	}
	return fetches
}

func TestConfig(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	got, err := g.ConfigGetAll(ctx, "ccnotes.missing")
	if err != nil {
		t.Fatalf("get-all missing: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("get-all missing: got %q, want empty", got)
	}

	if err := g.ConfigAdd(ctx, "ccnotes.fetch", "one"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := g.ConfigAdd(ctx, "ccnotes.fetch", "two"); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, err = g.ConfigGetAll(ctx, "ccnotes.fetch")
	if err != nil {
		t.Fatalf("get-all: %v", err)
	}
	if want := []string{"one", "two"}; !slices.Equal(got, want) {
		t.Fatalf("get-all: got %q, want %q", got, want)
	}

	if err := g.ConfigSet(ctx, "ccnotes.single", "a"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := g.ConfigSet(ctx, "ccnotes.single", "b"); err != nil {
		t.Fatalf("set again: %v", err)
	}
	got, err = g.ConfigGetAll(ctx, "ccnotes.single")
	if err != nil {
		t.Fatalf("get-all single: %v", err)
	}
	if want := []string{"b"}; !slices.Equal(got, want) {
		t.Fatalf("get-all single: got %q, want %q", got, want)
	}

	if err := g.ConfigAdd(ctx, "ccnotes.newline", "a\nb"); err != nil {
		t.Fatalf("add newline value: %v", err)
	}
	got, err = g.ConfigGetAll(ctx, "ccnotes.newline")
	if err != nil {
		t.Fatalf("get-all newline: %v", err)
	}
	if want := []string{"a\nb"}; !slices.Equal(got, want) {
		t.Fatalf("get-all newline: got %q, want %q", got, want)
	}
}

func TestConfigUnsetValue(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	for _, v := range []string{"keep", "drop", "keep"} {
		if err := g.ConfigAdd(ctx, "ccnotes.fetch", v); err != nil {
			t.Fatalf("add %q: %v", v, err)
		}
	}
	// Unsetting a present value drops every matching line and leaves the rest.
	if err := g.ConfigUnsetValue(ctx, "ccnotes.fetch", "drop"); err != nil {
		t.Fatalf("unset present value: %v", err)
	}
	got, err := g.ConfigGetAll(ctx, "ccnotes.fetch")
	if err != nil {
		t.Fatalf("get-all after unset: %v", err)
	}
	if want := []string{"keep", "keep"}; !slices.Equal(got, want) {
		t.Fatalf("after unset: got %q, want %q", got, want)
	}
	// Unsetting an absent value wraps ErrConfigNoMatch and touches nothing, so a
	// caller racing a concurrent unset can treat it as already done.
	if err := g.ConfigUnsetValue(ctx, "ccnotes.fetch", "drop"); !errors.Is(err, gitcmd.ErrConfigNoMatch) {
		t.Fatalf("unset absent value: got %v, want ErrConfigNoMatch", err)
	}
	got, err = g.ConfigGetAll(ctx, "ccnotes.fetch")
	if err != nil {
		t.Fatalf("get-all after no-match unset: %v", err)
	}
	if want := []string{"keep", "keep"}; !slices.Equal(got, want) {
		t.Fatalf("after no-match unset: got %q, want %q (unchanged)", got, want)
	}
}

func TestConfigGet(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	got, err := g.ConfigGet(ctx, "ccnotes.missing")
	if err != nil {
		t.Fatalf("get missing: %v", err)
	}
	if got != "" {
		t.Fatalf("get missing: got %q, want empty", got)
	}

	gittest.Git(t, g.Dir, "config", "ccnotes.single", "local-value")
	got, err = g.ConfigGet(ctx, "ccnotes.single")
	if err != nil {
		t.Fatalf("get local: %v", err)
	}
	if got != "local-value" {
		t.Fatalf("get local: got %q, want local-value", got)
	}

	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[lfs]\n\turl = https://global.example/lfs\n[ccnotes]\n\tsingle = global-value\n"), 0o600); err != nil {
		t.Fatalf("write global config: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)

	got, err = g.ConfigGet(ctx, "lfs.url")
	if err != nil {
		t.Fatalf("get global-only: %v", err)
	}
	if got != "https://global.example/lfs" {
		t.Fatalf("full-scope get missed global value: got %q", got)
	}

	got, err = g.ConfigGet(ctx, "ccnotes.single")
	if err != nil {
		t.Fatalf("get layered: %v", err)
	}
	if got != "local-value" {
		t.Fatalf("local must win over global: got %q", got)
	}

	locals, err := g.ConfigGetAll(ctx, "lfs.url")
	if err != nil {
		t.Fatalf("get-all local scope: %v", err)
	}
	if len(locals) != 0 {
		t.Fatalf("ConfigGetAll is local-scope, must not see global: got %q", locals)
	}
}

// TestConfigGetRegexp pins the full-scope enumeration the LFS extraheader path
// depends on: no match is empty, a multi-valued key yields one pair per value,
// keys are returned verbatim in config order, and non-matching keys are absent.
func TestConfigGetRegexp(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	const pattern = `^http\.(.+\.)?extraheader$`

	got, err := g.ConfigGetRegexp(ctx, pattern)
	if err != nil {
		t.Fatalf("get-regexp on empty: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("get-regexp on empty = %v, want none", got)
	}

	gittest.Git(t, g.Dir, "config", "--add", "http.extraheader", "AUTHORIZATION: basic UNSCOPED")
	gittest.Git(t, g.Dir, "config", "--add", "http.https://example.com/.extraheader", "AUTHORIZATION: basic ONE")
	gittest.Git(t, g.Dir, "config", "--add", "http.https://example.com/.extraheader", "AUTHORIZATION: basic TWO")
	gittest.Git(t, g.Dir, "config", "cc.other", "not an extraheader")

	got, err = g.ConfigGetRegexp(ctx, pattern)
	if err != nil {
		t.Fatalf("get-regexp: %v", err)
	}
	want := [][2]string{
		{"http.extraheader", "AUTHORIZATION: basic UNSCOPED"},
		{"http.https://example.com/.extraheader", "AUTHORIZATION: basic ONE"},
		{"http.https://example.com/.extraheader", "AUTHORIZATION: basic TWO"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("get-regexp =\n %v\nwant\n %v", got, want)
	}
}

// TestConfigURLMatch pins the urlmatch oracle the LFS extraheader path uses to
// decide which scoped entries apply: a host pattern matches any deeper URL, a
// path pattern matches only under it, a different host does not match, and the
// unscoped key matches every URL.
func TestConfigURLMatch(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	cases := []struct {
		name string
		key  string
		url  string
		want bool
	}{
		{name: "host matches deeper url", key: "http.https://example.com/.extraheader", url: "https://example.com/foo/lfs", want: true},
		{name: "host does not match other host", key: "http.https://example.com/.extraheader", url: "https://other.example/lfs", want: false},
		{name: "path matches under it", key: "http.https://example.com/team.extraheader", url: "https://example.com/team/repo", want: true},
		{name: "path does not match sibling", key: "http.https://example.com/team.extraheader", url: "https://example.com/other", want: false},
		{name: "unscoped matches any url", key: "http.extraheader", url: "https://anything.test/lfs", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := g.ConfigURLMatch(ctx, "http.extraheader", tc.key, tc.url)
			if err != nil {
				t.Fatalf("ConfigURLMatch(%s, %s): %v", tc.key, tc.url, err)
			}
			if got != tc.want {
				t.Fatalf("ConfigURLMatch(%s, %s) = %v, want %v", tc.key, tc.url, got, tc.want)
			}
		})
	}
}

func TestRemoteURL(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	if _, err := g.RemoteURL(ctx, "origin"); err == nil {
		t.Fatal("missing remote: want error")
	}

	gittest.Git(t, g.Dir, "remote", "add", "origin", "https://git-server.com/foo/bar.git")
	got, err := g.RemoteURL(ctx, "origin")
	if err != nil {
		t.Fatalf("remote url: %v", err)
	}
	if got != "https://git-server.com/foo/bar.git" {
		t.Fatalf("remote url: got %q, want https://git-server.com/foo/bar.git", got)
	}

	gittest.Git(t, g.Dir, "config", "url.https://mirror.example/.insteadOf", "https://git-server.com/")
	got, err = g.RemoteURL(ctx, "origin")
	if err != nil {
		t.Fatalf("remote url with insteadOf: %v", err)
	}
	if got != "https://mirror.example/foo/bar.git" {
		t.Fatalf("insteadOf not applied: got %q, want https://mirror.example/foo/bar.git", got)
	}
}

func TestHeadBranch(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	got, err := g.HeadBranch(ctx)
	if err != nil {
		t.Fatalf("unborn: %v", err)
	}
	if got != "main" {
		t.Fatalf("unborn: got %q, want main", got)
	}

	gittest.Git(t, g.Dir, "checkout", "-q", "-b", "feature/x")
	got, err = g.HeadBranch(ctx)
	if err != nil {
		t.Fatalf("feature branch: %v", err)
	}
	if got != "feature/x" {
		t.Fatalf("feature branch: got %q, want feature/x", got)
	}

	commitEmpty(t, g, "c1")
	gittest.Git(t, g.Dir, "checkout", "-q", "--detach")
	if _, err = g.HeadBranch(ctx); !errors.Is(err, gitcmd.ErrDetachedHead) {
		t.Fatalf("detached: got %v, want ErrDetachedHead", err)
	}
}

func TestHeadBranchTagCollision(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	commitEmpty(t, g, "c1")
	gittest.Git(t, g.Dir, "checkout", "-q", "-b", "feat")
	gittest.Git(t, g.Dir, "tag", "feat")

	got, err := g.HeadBranch(ctx)
	if err != nil {
		t.Fatalf("HeadBranch: %v", err)
	}
	if got != "feat" {
		t.Fatalf("HeadBranch = %q, want feat (never heads/feat)", got)
	}
}

func TestAuthorIdent(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	name, email, err := g.AuthorIdent(ctx)
	if err != nil {
		t.Fatalf("local identity: %v", err)
	}
	if name != "Test User" || email != "test@example.com" {
		t.Fatalf("local identity: got %q <%s>, want Test User <test@example.com>", name, email)
	}

	t.Setenv("GIT_AUTHOR_NAME", "Env Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "env@example.com")
	name, email, err = g.AuthorIdent(ctx)
	if err != nil {
		t.Fatalf("env identity: %v", err)
	}
	if name != "Env Author" || email != "env@example.com" {
		t.Fatalf("env identity: got %q <%s>, want Env Author <env@example.com>", name, email)
	}
}

func TestAuthorIdentMissing(t *testing.T) {
	g := initRepoNoIdentity(t)
	gittest.Git(t, g.Dir, "config", "user.useConfigOnly", "true")
	_, _, err := g.AuthorIdent(t.Context())
	if err == nil {
		t.Fatal("missing identity: want error")
	}
	if msg := err.Error(); !strings.Contains(msg, "user.name") || !strings.Contains(msg, "user.email") {
		t.Fatalf("missing identity: error %q lacks user.name/user.email hint", msg)
	}
}

func TestCommitSHA(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	full := commitEmpty(t, g, "c1")

	got, err := g.CommitSHA(ctx, "HEAD")
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	if got != full {
		t.Fatalf("HEAD: got %q, want %q", got, full)
	}

	short := string(full)[:8]
	got, err = g.CommitSHA(ctx, short)
	if err != nil {
		t.Fatalf("short %s: %v", short, err)
	}
	if got != full {
		t.Fatalf("short %s: got %q, want full %q", short, got, full)
	}

	if _, err := g.CommitSHA(ctx, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"); !errors.Is(err, gitcmd.ErrRevNotFound) {
		t.Fatalf("unknown rev: got %v, want ErrRevNotFound", err)
	}
}

func TestResolveCommit(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	full := commitEmpty(t, g, "c1")

	for _, tc := range []struct {
		name string
		rev  string
		want model.SHA
	}{
		{"full hash returns unchanged", string(full), full},
		{"short prefix expands to full", string(full)[:8], full},
		// A full-length hash is trusted verbatim, never verified — the read-path
		// semantics that keep write paths on CommitSHA.
		{"absent full hash trusted verbatim", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := g.ResolveCommit(ctx, tc.rev)
			if err != nil {
				t.Fatalf("ResolveCommit(%q): %v", tc.rev, err)
			}
			if got != tc.want {
				t.Fatalf("ResolveCommit(%q) = %q, want %q", tc.rev, got, tc.want)
			}
		})
	}

	if _, err := g.ResolveCommit(ctx, "21aab439"); !errors.Is(err, gitcmd.ErrRevNotFound) {
		t.Fatalf("garbage prefix: got %v, want ErrRevNotFound", err)
	}
}

func TestTaskTrailers(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	none := commitEmpty(t, g, "no trailer")
	got, err := g.TaskTrailers(ctx, string(none))
	if err != nil {
		t.Fatalf("none: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("none: got %q, want empty", got)
	}

	gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", "one\n\ncc-task: d82c087")
	single := model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
	got, err = g.TaskTrailers(ctx, string(single))
	if err != nil {
		t.Fatalf("single: %v", err)
	}
	if want := []string{"d82c087"}; !slices.Equal(got, want) {
		t.Fatalf("single: got %q, want %q", got, want)
	}

	gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", "two\n\ncc-task: aaa1111\ncc-task: bbb2222")
	multi := model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
	got, err = g.TaskTrailers(ctx, string(multi))
	if err != nil {
		t.Fatalf("multi: %v", err)
	}
	if want := []string{"aaa1111", "bbb2222"}; !slices.Equal(got, want) {
		t.Fatalf("multi: got %q, want %q", got, want)
	}
}

func TestTaskTrailersAt(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	// The unrequested ancestor carries a trailer, so a walking read would leak
	// it: the map is exactly the requested commits or the no-walk read regressed.
	gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", "ancestor\n\ncc-task: ccc3333")
	none := commitEmpty(t, g, "no trailer")
	gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", "one\n\ncc-task: d82c087")
	single := model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
	gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", "two\n\ncc-task: aaa1111\ncc-task: bbb2222")
	multi := model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))

	got, err := g.TaskTrailersAt(ctx, []model.SHA{none, single, multi})
	if err != nil {
		t.Fatalf("TaskTrailersAt: %v", err)
	}
	want := map[model.SHA][]string{single: {"d82c087"}, multi: {"aaa1111", "bbb2222"}}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("got %v, want %v", got, want)
	}

	if _, err := g.TaskTrailersAt(ctx, []model.SHA{"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"}); err == nil {
		t.Fatal("absent sha: want error")
	}
}

func TestTaskTrailersRange(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:00")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:00")

	commit := func(subject string, tasks ...string) model.SHA {
		t.Helper()
		msg := subject
		if len(tasks) > 0 {
			lines := make([]string, len(tasks))
			for i, task := range tasks {
				lines[i] = "cc-task: " + task
			}
			msg += "\n\n" + strings.Join(lines, "\n")
		}
		gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", msg)
		return model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
	}

	c0 := commit("base no trailer")
	c1 := commit("one", "aaa1111")
	commit("no trailer commit")
	c3 := commit("two", "bbb2222", "ccc3333")
	c4 := commit("spaces", "task with spaces")

	for _, tc := range []struct {
		name       string
		base, head model.SHA
		want       map[model.SHA][]string
	}{
		{
			name: "full range omits no-trailer and base commits",
			base: c0, head: c4,
			want: map[model.SHA][]string{
				c1: {"aaa1111"},
				c3: {"bbb2222", "ccc3333"},
				c4: {"task with spaces"},
			},
		},
		{
			name: "base commit excluded even when it carries a trailer",
			base: c1, head: c4,
			want: map[model.SHA][]string{
				c3: {"bbb2222", "ccc3333"},
				c4: {"task with spaces"},
			},
		},
		{
			name: "empty range yields empty map",
			base: c4, head: c4,
			want: map[model.SHA][]string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := g.TaskTrailersRange(ctx, string(tc.base), string(tc.head))
			if err != nil {
				t.Fatalf("TaskTrailersRange: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("TaskTrailersRange = %v, want %v", got, tc.want)
			}
			for sha, wantValues := range tc.want {
				if !slices.Equal(got[sha], wantValues) {
					t.Fatalf("TaskTrailersRange[%s] = %v, want %v", sha, got[sha], wantValues)
				}
			}
		})
	}

	for _, bad := range []string{
		"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
		"no-such-ref",
	} {
		if _, err := g.TaskTrailersRange(ctx, bad, string(c4)); !errors.Is(err, gitcmd.ErrRevNotFound) {
			t.Fatalf("nonexistent base rev %q: got %v, want ErrRevNotFound", bad, err)
		}
	}
}

func TestTaskTrailersFirstParent(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:00")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:00")

	commit := func(subject string, tasks ...string) model.SHA {
		t.Helper()
		msg := subject
		if len(tasks) > 0 {
			lines := make([]string, len(tasks))
			for i, task := range tasks {
				lines[i] = "cc-task: " + task
			}
			msg += "\n\n" + strings.Join(lines, "\n")
		}
		gittest.Git(t, g.Dir, "commit", "-q", "--allow-empty", "-m", msg)
		return model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
	}

	c0 := commit("base no trailer")
	gittest.Git(t, g.Dir, "checkout", "-q", "-b", "side")
	side := commit("side work", "sidetask")
	gittest.Git(t, g.Dir, "checkout", "-q", "main")
	gittest.Git(t, g.Dir, "merge", "--no-ff", "-m", "merge side", "side")
	mergeSHA := model.SHA(gittest.Git(t, g.Dir, "rev-parse", "HEAD"))
	direct := commit("direct trunk", "directtask")

	for _, tc := range []struct {
		name       string
		base, head model.SHA
		want       map[model.SHA][]string
	}{
		{
			name: "first-parent excludes merged side branch, keeps direct trunk commit",
			base: c0, head: direct,
			want: map[model.SHA][]string{direct: {"directtask"}},
		},
		{
			name: "merge commit alone carries no trailer and the side branch is excluded",
			base: c0, head: mergeSHA,
			want: map[model.SHA][]string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := g.TaskTrailersFirstParent(ctx, string(tc.base), string(tc.head))
			if err != nil {
				t.Fatalf("TaskTrailersFirstParent: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("TaskTrailersFirstParent = %v, want %v", got, tc.want)
			}
			for sha, wantValues := range tc.want {
				if !slices.Equal(got[sha], wantValues) {
					t.Fatalf("TaskTrailersFirstParent[%s] = %v, want %v", sha, got[sha], wantValues)
				}
			}
			if _, ok := got[side]; ok {
				t.Fatalf("TaskTrailersFirstParent included side-branch commit %s: %v", side, got[side])
			}
		})
	}

	// Contrast: the full range surfaces the side-branch trailer the first-parent
	// walk drops, proving the exclusion is the only difference between the two.
	full, err := g.TaskTrailersRange(ctx, string(c0), string(direct))
	if err != nil {
		t.Fatalf("TaskTrailersRange: %v", err)
	}
	if want := []string{"sidetask"}; !slices.Equal(full[side], want) {
		t.Fatalf("TaskTrailersRange[side] = %v, want %v (full range must include the merged side branch)", full[side], want)
	}

	if _, err := g.TaskTrailersFirstParent(ctx, "no-such-ref", string(direct)); !errors.Is(err, gitcmd.ErrRevNotFound) {
		t.Fatalf("nonexistent base rev: got %v, want ErrRevNotFound", err)
	}
}

func TestRemotes(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	got, err := g.Remotes(ctx)
	if err != nil {
		t.Fatalf("no remotes: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("no remotes: got %q, want empty", got)
	}

	gittest.Git(t, g.Dir, "remote", "add", "origin", t.TempDir())
	gittest.Git(t, g.Dir, "remote", "add", "upstream", t.TempDir())
	got, err = g.Remotes(ctx)
	if err != nil {
		t.Fatalf("remotes: %v", err)
	}
	slices.Sort(got)
	if want := []string{"origin", "upstream"}; !slices.Equal(got, want) {
		t.Fatalf("remotes: got %q, want %q", got, want)
	}
}

func TestRemotePushURLs(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	if _, err := g.RemotePushURLs(ctx, "origin"); err == nil {
		t.Fatal("missing remote: err = nil, want error")
	}

	gittest.Git(t, g.Dir, "remote", "add", "origin", "https://github.com/org/fetch.git")
	got, err := g.RemotePushURLs(ctx, "origin")
	if err != nil {
		t.Fatalf("fetch fallback: %v", err)
	}
	if want := []string{"https://github.com/org/fetch.git"}; !slices.Equal(got, want) {
		t.Fatalf("fetch fallback = %q, want %q", got, want)
	}

	gittest.Git(t, g.Dir, "config", "url.git@github.com:.pushInsteadOf", "https://github.com/")
	got, err = g.RemotePushURLs(ctx, "origin")
	if err != nil {
		t.Fatalf("pushInsteadOf: %v", err)
	}
	if want := []string{"git@github.com:org/fetch.git"}; !slices.Equal(got, want) {
		t.Fatalf("pushInsteadOf = %q, want %q", got, want)
	}

	gittest.Git(t, g.Dir, "remote", "set-url", "--push", "origin", "git@github.com:org/push-a.git")
	gittest.Git(t, g.Dir, "remote", "set-url", "--add", "--push", "origin", "git@github.com:org/push-b.git")
	got, err = g.RemotePushURLs(ctx, "origin")
	if err != nil {
		t.Fatalf("multiple pushurls: %v", err)
	}
	if want := []string{"git@github.com:org/push-a.git", "git@github.com:org/push-b.git"}; !slices.Equal(got, want) {
		t.Fatalf("multiple pushurls = %q, want %q", got, want)
	}
}

func TestCommonDir(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	commitEmpty(t, g, "c1")

	root, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}
	want := filepath.Join(root, ".git")

	got, err := g.CommonDir(ctx)
	if err != nil {
		t.Fatalf("common dir: %v", err)
	}
	if gotEval, err := filepath.EvalSymlinks(got); err == nil {
		got = gotEval
	}
	if got != want {
		t.Fatalf("common dir: got %q, want %q", got, want)
	}

	linked := t.TempDir()
	gittest.Git(t, g.Dir, "worktree", "add", "-q", linked)
	gotLinked, err := (gitcmd.Git{Dir: linked}).CommonDir(ctx)
	if err != nil {
		t.Fatalf("common dir from linked worktree: %v", err)
	}
	if gotEval, err := filepath.EvalSymlinks(gotLinked); err == nil {
		gotLinked = gotEval
	}
	if gotLinked != want {
		t.Fatalf("linked worktree common dir: got %q, want %q", gotLinked, want)
	}
}

func TestDirs(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	commitEmpty(t, g, "c1")
	normalize := func(path string) string {
		t.Helper()
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatalf("eval symlinks %s: %v", path, err)
		}
		return resolved
	}
	wantCommon := filepath.Join(normalize(g.Dir), ".git")

	gitDir, commonDir, _, err := g.Dirs(ctx)
	if err != nil {
		t.Fatalf("dirs: %v", err)
	}
	gitDir, commonDir = normalize(gitDir), normalize(commonDir)
	if gitDir != wantCommon || commonDir != wantCommon {
		t.Fatalf("main dirs = %q, %q; want %q, %q", gitDir, commonDir, wantCommon, wantCommon)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	relative, err := filepath.Rel(cwd, g.Dir)
	if err != nil {
		t.Fatalf("relative repo path: %v", err)
	}
	relativeGitDir, relativeCommonDir, _, err := (gitcmd.Git{Dir: relative}).Dirs(ctx)
	if err != nil {
		t.Fatalf("relative repo dirs: %v", err)
	}
	if !filepath.IsAbs(relativeGitDir) || !filepath.IsAbs(relativeCommonDir) {
		t.Fatalf("relative repo dirs = %q, %q; want absolute paths", relativeGitDir, relativeCommonDir)
	}
	if normalize(relativeGitDir) != wantCommon || normalize(relativeCommonDir) != wantCommon {
		t.Fatalf("relative repo dirs = %q, %q; want %q, %q", relativeGitDir, relativeCommonDir, wantCommon, wantCommon)
	}

	linked := t.TempDir()
	gittest.Git(t, g.Dir, "worktree", "add", "-q", linked)
	linkedGitDir, linkedCommonDir, _, err := (gitcmd.Git{Dir: linked}).Dirs(ctx)
	if err != nil {
		t.Fatalf("linked worktree dirs: %v", err)
	}
	linkedGitDir, linkedCommonDir = normalize(linkedGitDir), normalize(linkedCommonDir)
	worktreesDir := filepath.Join(wantCommon, "worktrees") + string(filepath.Separator)
	if !strings.HasPrefix(linkedGitDir, worktreesDir) || linkedCommonDir != wantCommon {
		t.Fatalf("linked dirs = %q, %q; want git dir under %q and common dir %q", linkedGitDir, linkedCommonDir, worktreesDir, wantCommon)
	}

	sub := filepath.Join(g.Dir, "nested", "dir")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	subGitDir, subCommonDir, _, err := (gitcmd.Git{Dir: sub}).Dirs(ctx)
	if err != nil {
		t.Fatalf("subdirectory dirs: %v", err)
	}
	subGitDir, subCommonDir = normalize(subGitDir), normalize(subCommonDir)
	if subGitDir != wantCommon || subCommonDir != wantCommon {
		t.Fatalf("subdirectory dirs = %q, %q; want %q, %q", subGitDir, subCommonDir, wantCommon, wantCommon)
	}
}

func TestRoot(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	want, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}

	got, err := g.Root(ctx)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	if got != want {
		t.Fatalf("root: got %q, want %q", got, want)
	}

	sub := filepath.Join(g.Dir, "nested", "dir")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	got, err = gitcmd.Git{Dir: sub}.Root(ctx)
	if err != nil {
		t.Fatalf("root from subdir: %v", err)
	}
	if got != want {
		t.Fatalf("root from subdir: got %q, want %q", got, want)
	}

	if _, err := (gitcmd.Git{Dir: t.TempDir()}).Root(ctx); err == nil {
		t.Fatal("root outside a repo: want error")
	}

	spaced := filepath.Join(t.TempDir(), "repo ")
	gittest.Git(t, filepath.Dir(spaced), "init", "-q", spaced)
	wantSpaced, err := filepath.EvalSymlinks(spaced)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}
	if got, err := (gitcmd.Git{Dir: spaced}).Root(ctx); err != nil || got != wantSpaced {
		t.Fatalf("root with a trailing space: got %q, %v; want %q", got, err, wantSpaced)
	}
}

func TestMergeBase(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	base := commitEmpty(t, g, "base")
	gittest.Git(t, g.Dir, "checkout", "-q", "-b", "feature")
	commitEmpty(t, g, "feature tip")
	feature := resolve(t, g.Dir, "HEAD")
	gittest.Git(t, g.Dir, "checkout", "-q", "main")
	commitEmpty(t, g, "main tip")
	main := resolve(t, g.Dir, "HEAD")

	got, err := g.MergeBase(ctx, string(main), string(feature))
	if err != nil {
		t.Fatalf("MergeBase across fork: %v", err)
	}
	if got != base {
		t.Fatalf("MergeBase = %q, want fork point %q", got, base)
	}

	gittest.Git(t, g.Dir, "checkout", "-q", "--orphan", "unrelated")
	orphan := commitEmpty(t, g, "orphan root")
	if _, err := g.MergeBase(ctx, string(main), string(orphan)); !errors.Is(err, gitcmd.ErrRevNotFound) {
		t.Fatalf("MergeBase on unrelated histories = %v, want ErrRevNotFound", err)
	}
}

func TestDefaultBranch(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()
	commitEmpty(t, g, "c1")

	if _, err := g.DefaultBranch(ctx); !errors.Is(err, gitcmd.ErrNoDefaultBranch) {
		t.Fatalf("unset origin/HEAD = %v, want ErrNoDefaultBranch", err)
	}

	gittest.Git(t, g.Dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	got, err := g.DefaultBranch(ctx)
	if err != nil {
		t.Fatalf("set origin/HEAD: %v", err)
	}
	if got != "main" {
		t.Fatalf("DefaultBranch = %q, want main", got)
	}
}

func TestRevRangeFileAuthors(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	commitFile := func(name, email, path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(g.Dir, path), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		gittest.Git(t, g.Dir, "add", path)
		gittest.Git(t, g.Dir,
			"-c", "user.name="+name, "-c", "user.email="+email,
			"commit", "-q", "-m", "edit "+path)
	}

	commitFile("Base", "base@x.com", "shared.txt", "a\n")
	base := resolve(t, g.Dir, "HEAD")

	// An empty range yields an empty, non-nil map.
	empty, err := g.RevRangeFileAuthors(ctx, string(base), string(base))
	if err != nil {
		t.Fatalf("empty range: %v", err)
	}
	if empty == nil {
		t.Fatal("empty range: got nil map, want empty non-nil")
	}
	if len(empty) != 0 {
		t.Fatalf("empty range: got %v, want empty", empty)
	}

	// A merge-only-or-empty commit contributes no paths.
	gittest.Git(t, g.Dir,
		"-c", "user.name=Alice", "-c", "user.email=alice@x.com",
		"commit", "-q", "--allow-empty", "-m", "empty by alice")
	commitFile("Alice", "alice@x.com", "shared.txt", "a\nb\n") // alice touches shared + onlysecond
	commitFile("Alice", "alice@x.com", "onlysecond.txt", "x\n")
	commitFile("Bob", "bob@x.com", "shared.txt", "a\nb\nc\n") // bob touches shared + onlyfirst
	commitFile("Bob", "bob@x.com", "onlyfirst.txt", "y\n")
	head := resolve(t, g.Dir, "HEAD")

	got, err := g.RevRangeFileAuthors(ctx, string(base), string(head))
	if err != nil {
		t.Fatalf("RevRangeFileAuthors: %v", err)
	}
	want := map[string][]string{
		"shared.txt":     {"alice@x.com", "bob@x.com"},
		"onlyfirst.txt":  {"bob@x.com"},
		"onlysecond.txt": {"alice@x.com"},
	}
	if len(got) != len(want) {
		t.Fatalf("RevRangeFileAuthors: got %v, want %v", got, want)
	}
	for path, wantEmails := range want {
		if !slices.Equal(got[path], wantEmails) {
			t.Fatalf("RevRangeFileAuthors[%q] = %v, want %v", path, got[path], wantEmails)
		}
	}
}

func TestWorktreeBlobOID(t *testing.T) {
	g := initRepo(t)
	ctx := t.Context()

	path := "dir/file.txt"
	if err := os.MkdirAll(filepath.Join(g.Dir, "dir"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(g.Dir, path), []byte("first\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	oid, err := g.WorktreeBlobOID(ctx, path)
	if err != nil {
		t.Fatalf("WorktreeBlobOID: %v", err)
	}
	if want := gittest.Git(t, g.Dir, "hash-object", "--", path); oid != want {
		t.Fatalf("WorktreeBlobOID = %q, want %q", oid, want)
	}

	if err := os.WriteFile(filepath.Join(g.Dir, path), []byte("second\n"), 0o600); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	edited, err := g.WorktreeBlobOID(ctx, path)
	if err != nil {
		t.Fatalf("WorktreeBlobOID after edit: %v", err)
	}
	if edited == oid {
		t.Fatalf("WorktreeBlobOID after edit = %q, want a different oid than %q", edited, oid)
	}

	if _, err := g.WorktreeBlobOID(ctx, "missing.txt"); !errors.Is(err, model.ErrPathNotFound) {
		t.Fatalf("WorktreeBlobOID on absent path = %v, want ErrPathNotFound", err)
	}
}

func TestAHeldFetchReplacesTheStoreAKilledFetchLeftAndLeavesNone(t *testing.T) {
	bare := gittest.InitBare(t)
	a := initRepo(t)
	gittest.Git(t, a.Dir, "remote", "add", "origin", bare)
	ctx := t.Context()
	c1 := commitEmpty(t, a, "c1")
	ref := "refs/cc-notes/notes/" + string(c1)
	if err := a.UpdateRef(ctx, ref, c1, ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := a.Holding(leaseFile(t)).Push(ctx, "origin", "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("held push: %v", err)
	}
	b := gitcmd.Git{Dir: t.TempDir()}
	gittest.Git(t, b.Dir, "init", "-q", "-b", "main")
	gittest.Git(t, b.Dir, "remote", "add", "origin", bare)
	lease := leaseFile(t)
	killed := lease.Name() + ".fetch"
	if err := os.MkdirAll(filepath.Join(killed, "objects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(killed, "objects", "pack.tmp"), make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := b.Holding(lease).FetchTracked(ctx, "origin", nil, "refs/cc-notes/*:refs/cc-notes/*"); err != nil {
		t.Fatalf("held fetch over a killed fetch's store: %v", err)
	}

	if got := resolve(t, b.Dir, ref); got != c1 {
		t.Fatalf("held fetch put ref at %s, want %s", got, c1)
	}
	if _, err := os.Stat(killed); !os.IsNotExist(err) {
		t.Fatalf("store %s after the fetch: %v, want it gone", killed, err)
	}
}
