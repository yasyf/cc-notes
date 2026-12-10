package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/ccnhome"
	"github.com/yasyf/cc-notes/internal/cli"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/store"
	ccsync "github.com/yasyf/cc-notes/internal/sync"
	"github.com/yasyf/cc-notes/internal/version"
	"github.com/yasyf/cc-notes/plugin"
)

type syncJSON struct {
	Created       int `json:"created"`
	FastForwarded int `json:"fast_forwarded"`
	Merged        int `json:"merged"`
	Pushed        int `json:"pushed"`
	Uploaded      int `json:"uploaded"`
	Rounds        int `json:"rounds"`
}

// initRepoWithRemote wires a bare remote named origin into a fresh repo.
func initRepoWithRemote(t *testing.T) (dir, bare string) {
	t.Helper()
	dir = initRepo(t)
	bare = t.TempDir()
	gittest.Git(t, bare, "init", "-q", "--bare")
	gittest.Git(t, dir, "remote", "add", "origin", bare)
	return dir, bare
}

// TestWiredWriteReadsLocalConfigOnce pins auto-install's cost on a write to an
// already wired repository: one local config listing decides every refspec
// line, with no per-key reads and no remote listing.
func TestWiredWriteReadsLocalConfigOnce(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	mustRun(t, dir, "note", "add", "First")
	trace := traceGit(t)
	var lists, perKey, remotes []string
	for _, call := range trace.of(t, dir, "note", "add", "Second") {
		switch {
		case strings.Contains(call, "\x1fconfig\x1f--list\x1f"):
			lists = append(lists, call)
		case strings.Contains(call, "\x1f--get-all\x1f"):
			perKey = append(perKey, call)
		case strings.HasSuffix(call, "\x1fremote\x1f"):
			remotes = append(remotes, call)
		}
	}
	if len(lists) != 1 || len(perKey) != 0 || len(remotes) != 0 {
		t.Fatalf("wired write ran %d local config listings, %d per-key reads %q, %d remote listings, want 1, 0, 0", len(lists), len(perKey), perKey, len(remotes))
	}
}

func TestNoteAddAnchorsAPushedCommitThisCloneNeverFetched(t *testing.T) {
	dir, bare := initRepoWithRemote(t)
	commitFile(t, dir, "seed.go", "package main")
	gittest.Git(t, dir, "push", "-q", "origin", "HEAD:main")
	other := t.TempDir()
	gittest.Git(t, other, "clone", "-q", bare, ".")
	gittest.Git(t, other, "config", "user.name", "Other")
	gittest.Git(t, other, "config", "user.email", "other@example.com")
	head := commitFile(t, other, "pr.go", "package pr")
	gittest.Git(t, other, "push", "-q", "origin", "HEAD:refs/heads/pr")
	added := showJSON[noteJSON](t, dir, mustRun(t, dir, "note", "add", "PR head", "--commit", head, "--json"))
	if len(added.Anchors) != 1 || added.Anchors[0].Kind != "commit" || added.Anchors[0].Value != head {
		t.Fatalf("anchors = %+v, want the one commit %s", added.Anchors, head)
	}
	gittest.Git(t, dir, "cat-file", "-e", head+"^{commit}")
	_, _, err := runCLI(t, dir, "note", "add", "Gone", "--commit", strings.Repeat("e", 40))
	if cli.ExitCode(err) != 3 {
		t.Fatalf("note add with a commit origin lacks = %v (exit %d), want not-found exit 3", err, cli.ExitCode(err))
	}
}

func TestInitInstallsRefspecs(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	out := mustRun(t, dir, "init")
	if want := "initialized: refs/cc-notes/* refspecs installed for origin\n"; out != want {
		t.Fatalf("init output = %q, want %q", out, want)
	}
	fetch := gittest.Git(t, dir, "config", "--get-all", "remote.origin.fetch")
	if !strings.Contains(fetch, "+refs/cc-notes/*:refs/cc-notes-sync/origin/*") {
		t.Fatalf("fetch refspecs = %q, want cc-notes tracking refspec", fetch)
	}
}

// TestInitWritesNoStateOutsideTheTestRoot pins the isolation every in-process
// `init` now depends on: registration writes per-user state, so a helper that
// redirected HOME alone would leave a real entry in whatever CC_NOTES_HOME the
// developer's environment names, pointing at a repository t.TempDir deletes.
func TestInitWritesNoStateOutsideTheTestRoot(t *testing.T) {
	ambient := t.TempDir()
	t.Setenv(ccnhome.Env, ambient)
	dir, _ := initRepoWithRemote(t)
	mustRun(t, dir, "init")

	if entries, err := os.ReadDir(ambient); err != nil || len(entries) != 0 {
		t.Fatalf("ambient state root holds %v (err %v), want it untouched", entries, err)
	}
}

// TestInitRegistersRepositoryForResolution pins the registration the daemon's
// cwd resolver reads: nothing else writes ~/.cc-notes/repos/<key>/repo.json for
// a repository that never runs `kg build`, and a working directory the registry
// does not carry resolves to no repository at all.
func TestInitRegistersRepositoryForResolution(t *testing.T) {
	t.Setenv(ccnhome.Env, t.TempDir())
	dir, _ := initRepoWithRemote(t)
	mustRun(t, dir, "init")

	_, commonDir := gittest.Dirs(t, dir)
	repo, err := ccnhome.ForRepo(commonDir)
	if err != nil {
		t.Fatalf("ForRepo: %v", err)
	}
	info, err := repo.ReadInfo()
	if err != nil {
		t.Fatalf("ReadInfo: %v", err)
	}
	wantCommon, err := filepath.EvalSymlinks(commonDir)
	if err != nil {
		t.Fatal(err)
	}
	if info.CommonDir != wantCommon {
		t.Errorf("CommonDir = %q, want %q", info.CommonDir, wantCommon)
	}
	wantWorktree, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{wantWorktree}; !slices.Equal(info.Worktrees, want) {
		t.Errorf("Worktrees = %v, want %v", info.Worktrees, want)
	}
}

// TestSelfInitOnFirstWriteNoRemote proves a fresh `git init` repo needs no
// `cc-notes init` before its first write: `note add` and `task add` each create
// their refs/cc-notes/* ref directly. initRepo never runs `cc-notes init`, so a
// passing assertion documents that self-init on first mutation already works.
func TestSelfInitOnFirstWriteNoRemote(t *testing.T) {
	dir := initRepo(t)
	if refs := gittest.Git(t, dir, "for-each-ref", "refs/cc-notes/"); refs != "" {
		t.Fatalf("fresh repo already has cc-notes refs %q; want none before any write", refs)
	}

	note := showJSON[noteJSON](t, dir, mustRun(t, dir, "note", "add", "First", "--json"))
	noteRef := "refs/cc-notes/notes/" + note.ID
	if got := gittest.Git(t, dir, "rev-parse", "--verify", noteRef); got == "" {
		t.Fatalf("note add did not create %s", noteRef)
	}

	task := addTask(t, dir, "Ship it")
	taskRef := "refs/cc-notes/tasks/" + task.ID
	if got := gittest.Git(t, dir, "rev-parse", "--verify", taskRef); got == "" {
		t.Fatalf("task add did not create %s", taskRef)
	}
}

// TestSelfInitWiresRefspecsOnFirstWrite proves the first mutating command in a
// repo that has a remote but was never `cc-notes init`-ed installs the
// refs/cc-notes/* refspecs itself via autoInstall — fetch and push both — so the
// note it just created can sync. No `cc-notes init` runs first.
func TestSelfInitWiresRefspecsOnFirstWrite(t *testing.T) {
	dir, bare := initRepoWithRemote(t)
	if fetch := gittest.Git(t, dir, "config", "--get-all", "remote.origin.fetch"); strings.Contains(fetch, "refs/cc-notes/*") {
		t.Fatalf("fresh repo already has cc-notes fetch refspec %q; want none before any write", fetch)
	}

	mustRun(t, dir, "note", "add", "First")

	fetch := gittest.Git(t, dir, "config", "--get-all", "remote.origin.fetch")
	if !strings.Contains(fetch, "+refs/cc-notes/*:refs/cc-notes-sync/origin/*") {
		t.Fatalf("first write did not auto-install the fetch refspec: %q", fetch)
	}
	push := gittest.Git(t, dir, "config", "--get-all", "remote.origin.push")
	if !strings.Contains(push, "refs/cc-notes/*:refs/cc-notes/*") {
		t.Fatalf("first write did not auto-install the push refspec: %q", push)
	}

	mustRun(t, dir, "sync")
	if remote := gittest.Git(t, bare, "for-each-ref", "refs/cc-notes/"); !strings.Contains(remote, "refs/cc-notes/notes/") {
		t.Fatalf("synced remote refs = %q, want the note ref pushed without a prior `cc-notes init`", remote)
	}
}

func TestInitNoRemote(t *testing.T) {
	dir := initRepo(t)
	_, _, err := runCLI(t, dir, "init")
	if !errors.Is(err, ccsync.ErrRemoteNotFound) || cli.ExitCode(err) != 1 {
		t.Fatalf("init err = %v (exit %d), want ErrRemoteNotFound exit 1", err, cli.ExitCode(err))
	}
}

func TestInitHookInstallsPostMerge(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	out := mustRun(t, dir, "init", "--hook")
	physicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(physicalDir, ".git", "hooks", "post-merge")
	if !strings.Contains(out, "installed: post-merge hook at "+hook) {
		t.Fatalf("init --hook output = %q, want a post-merge install line for %q", out, hook)
	}
	info, err := os.Stat(hook)
	if err != nil {
		t.Fatalf("stat post-merge hook: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("post-merge hook mode = %v, want executable", info.Mode().Perm())
	}
	//nolint:gosec // G304: reads the post-merge hook path under the test's own temp repo.
	body, err := os.ReadFile(hook)
	if err != nil {
		t.Fatalf("read post-merge hook: %v", err)
	}
	if want := "#!/bin/sh\nexec cc-notes reconcile\n"; string(body) != want {
		t.Fatalf("post-merge hook body = %q, want %q", body, want)
	}

	_, _, err = runCLI(t, dir, "init", "--hook")
	if cli.ExitCode(err) != 2 {
		t.Fatalf("init --hook over existing hook err = %v (exit %d), want UsageError exit 2", err, cli.ExitCode(err))
	}
	//nolint:gosec // G304: reads the post-merge hook path under the test's own temp repo.
	if again, _ := os.ReadFile(hook); string(again) != string(body) {
		t.Fatalf("refused install still clobbered hook: %q", again)
	}
}

func TestInitCIInstallsWorkflow(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	out := mustRun(t, dir, "init", "--ci")
	workflow := filepath.Join(dir, ".github", "workflows", "cc-notes.yml")
	suffix := filepath.Join(".github", "workflows", "cc-notes.yml")
	if !strings.Contains(out, "wrote ") || !strings.Contains(out, suffix) {
		t.Fatalf("init --ci output = %q, want a wrote line for %q", out, suffix)
	}
	//nolint:gosec // G304: reads the installed workflow path under the test's own temp repo.
	got, err := os.ReadFile(workflow)
	if err != nil {
		t.Fatalf("read installed workflow: %v", err)
	}
	want, err := plugin.Files.ReadFile("workflows/cc-notes.yml")
	if err != nil {
		t.Fatalf("read embedded workflow: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("installed workflow does not match embedded source")
	}
}

func TestInitWithoutCIWritesNoWorkflow(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	mustRun(t, dir, "init")
	if _, err := os.Stat(filepath.Join(dir, ".github")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plain init touched .github (stat err = %v); --ci must be opt-in", err)
	}
}

func TestSyncLeanAndJSON(t *testing.T) {
	dir, bare := initRepoWithRemote(t)
	mustRun(t, dir, "note", "add", "Synced")
	push := gittest.Git(t, dir, "config", "--get-all", "remote.origin.push")
	if !strings.Contains(push, "refs/cc-notes/*:refs/cc-notes/*") {
		t.Fatalf("mutation did not auto-install push refspec: %q", push)
	}
	out := mustRun(t, dir, "sync")
	if want := "pushed: 1\nrounds: 1\n"; out != want {
		t.Fatalf("sync output = %q, want %q", out, want)
	}
	if refs := gittest.Git(t, bare, "for-each-ref", "refs/cc-notes/"); strings.Count(refs, "\n")+1 != 1 {
		t.Fatalf("remote refs = %q, want exactly one", refs)
	}
	report := mustJSON[syncJSON](t, mustRun(t, dir, "sync", "--json"))
	if (report != syncJSON{Rounds: 1}) {
		t.Fatalf("quiescent sync --json = %+v, want only rounds: 1", report)
	}
	if out := mustRun(t, dir, "sync"); out != "rounds: 1\n" {
		t.Fatalf("quiescent sync = %q, want rounds only", out)
	}
}

func TestSyncWhileAnotherHoldsTheTurnSaysItQueued(t *testing.T) {
	dir, bare := initRepoWithRemote(t)
	mustRun(t, dir, "note", "add", "Queued")
	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	turn, _, err := s.TakeSyncTurn("origin")
	if err != nil || turn == nil {
		t.Fatalf("TakeSyncTurn(origin) = %v, %v, want the free turn", turn, err)
	}
	t.Cleanup(func() { _ = turn.Close() })

	out := mustRun(t, dir, "sync")
	if want := "queued: another sync of origin is running, held by pid "; !strings.HasPrefix(out, want) || strings.Contains(out, "rounds: ") {
		t.Fatalf("sync while the turn is held = %q, want a line starting %q and no rounds", out, want)
	}
	report := mustJSON[struct {
		Rounds int `json:"rounds"`
		Queued []struct {
			Remote string `json:"remote"`
			Holder string `json:"holder"`
		} `json:"queued"`
	}](t, mustRun(t, dir, "sync", "--json"))
	if report.Rounds != 0 || len(report.Queued) != 1 || report.Queued[0].Remote != "origin" || !strings.HasPrefix(report.Queued[0].Holder, "by pid ") {
		t.Fatalf("sync --json while the turn is held = %+v, want origin queued behind a pid", report)
	}
	if refs := gittest.Git(t, bare, "for-each-ref", "refs/cc-notes/"); refs != "" {
		t.Fatalf("remote refs = %q, want none while queued", refs)
	}
}

// TestSyncCmdDerivesWiredRemote proves `cc-notes sync` with no --remote targets
// the sole cc-notes-wired remote (here a non-origin "upstream") rather than the
// hard-coded origin: reverting the wired-remote fan-out in newSyncCmd makes this
// fail, since origin is never configured.
func TestSyncCmdDerivesWiredRemote(t *testing.T) {
	dir := initRepo(t)
	bare := t.TempDir()
	gittest.Git(t, bare, "init", "-q", "--bare")
	gittest.Git(t, dir, "remote", "add", "upstream", bare)
	gittest.Git(t, dir, "config", "--add", "remote.upstream.fetch", "+refs/cc-notes/*:refs/cc-notes-sync/upstream/*")

	mustRun(t, dir, "note", "add", "Derived")
	mustRun(t, dir, "sync")

	if refs := gittest.Git(t, bare, "for-each-ref", "refs/cc-notes/"); !strings.Contains(refs, "refs/cc-notes/notes/") {
		t.Fatalf("sync did not push to the sole wired remote upstream: %q", refs)
	}
}

// TestSyncCmdExplicitRemoteWins proves an explicit --remote overrides derivation:
// upstream is the sole cc-notes-wired remote, but `sync --remote origin` pushes
// to origin and never to the derived upstream.
func TestSyncCmdExplicitRemoteWins(t *testing.T) {
	dir := initRepo(t)
	upstreamBare := t.TempDir()
	gittest.Git(t, upstreamBare, "init", "-q", "--bare")
	originBare := t.TempDir()
	gittest.Git(t, originBare, "init", "-q", "--bare")
	gittest.Git(t, dir, "remote", "add", "upstream", upstreamBare)
	gittest.Git(t, dir, "remote", "add", "origin", originBare)
	gittest.Git(t, dir, "config", "--add", "remote.upstream.fetch", "+refs/cc-notes/*:refs/cc-notes-sync/upstream/*")

	mustRun(t, dir, "note", "add", "Explicit")
	mustRun(t, dir, "sync", "--remote", "origin")

	if refs := gittest.Git(t, originBare, "for-each-ref", "refs/cc-notes/"); !strings.Contains(refs, "refs/cc-notes/notes/") {
		t.Fatalf("explicit --remote origin did not push to origin: %q", refs)
	}
	if refs := gittest.Git(t, upstreamBare, "for-each-ref", "refs/cc-notes/"); strings.Contains(refs, "refs/cc-notes/notes/") {
		t.Fatalf("explicit --remote origin leaked to the derived upstream remote: %q", refs)
	}
}

// TestSyncCmdBareFansToAllWiredRemotes proves `cc-notes sync` with no --remote
// pushes to EVERY cc-notes-wired remote, not just one: a repo wired to two
// non-origin remotes gets its note ref pushed to both bares. This is the fix for
// a multi-wired repo where the old single-derive fell back to the nonexistent
// origin and synced to nothing.
func TestSyncCmdBareFansToAllWiredRemotes(t *testing.T) {
	dir := initRepo(t)
	upBare := t.TempDir()
	gittest.Git(t, upBare, "init", "-q", "--bare")
	downBare := t.TempDir()
	gittest.Git(t, downBare, "init", "-q", "--bare")
	gittest.Git(t, dir, "remote", "add", "up", upBare)
	gittest.Git(t, dir, "remote", "add", "down", downBare)
	gittest.Git(t, dir, "config", "--add", "remote.up.fetch", "+refs/cc-notes/*:refs/cc-notes-sync/up/*")
	gittest.Git(t, dir, "config", "--add", "remote.down.fetch", "+refs/cc-notes/*:refs/cc-notes-sync/down/*")

	mustRun(t, dir, "note", "add", "FanOut")
	mustRun(t, dir, "sync")

	for _, bare := range []struct {
		name string
		dir  string
	}{{"up", upBare}, {"down", downBare}} {
		if refs := gittest.Git(t, bare.dir, "for-each-ref", "refs/cc-notes/"); !strings.Contains(refs, "refs/cc-notes/notes/") {
			t.Fatalf("bare sync did not push to wired remote %s: %q", bare.name, refs)
		}
	}
}

func TestTaskEditBranch(t *testing.T) {
	dir := initRepo(t)
	task := addTask(t, dir, "Ship it")

	out := mustRun(t, dir, "task", "edit", task.ID, "--branch", "release/1.0")
	if want := task.ID[:7] + "\topen\tP2\t-\tShip it\n"; out != want {
		t.Fatalf("edit --branch output = %q, want the moved lean line %q", out, want)
	}
	if out := mustRun(t, dir, "task", "list", "--branch", "release/1.0"); !strings.HasPrefix(out, task.ID[:7]+"\t") {
		t.Fatalf("destination list = %q, want %s", out, task.ID[:7])
	}
	if out := mustRun(t, dir, "task", "list"); strings.Contains(out, task.ID[:7]) {
		t.Fatalf("source list = %q, want %s gone", out, task.ID[:7])
	}
	shown := mustJSON[[]taskJSON](t, mustRun(t, dir, "task", "list", "--branch", "release/1.0", "--json"))
	if len(shown) != 1 || shown[0].Branch != "release/1.0" {
		t.Fatalf("moved branch = %q, want release/1.0", shown[0].Branch)
	}

	if out := mustRun(t, dir, "task", "edit", task.ID, "--backlog"); !strings.HasPrefix(out, task.ID[:7]+"\t") {
		t.Fatalf("edit --backlog output = %q, want the moved lean line", out)
	}
	if shown := mustJSON[[]taskJSON](t, mustRun(t, dir, "task", "list", "--backlog", "--json")); len(shown) != 1 || shown[0].Branch != "" {
		t.Fatalf("backlog list = %+v, want the single backlog task", shown)
	}

	if _, _, err := runCLI(t, dir, "task", "edit", task.ID, "--branch", "x", "--backlog"); cli.ExitCode(err) != 2 {
		t.Fatalf("edit --branch --backlog err = %v, want exit 2 (mutually exclusive)", err)
	}
	// Explicit empty --branch still conflicts with --backlog: cobra keys off
	// Changed("branch"), not branch != "".
	if _, _, err := runCLI(t, dir, "task", "edit", task.ID, "--branch", "", "--backlog"); err == nil || cli.ExitCode(err) != 2 || !strings.Contains(err.Error(), "none of the others can be") {
		t.Fatalf(`edit --branch "" --backlog err = %v, want exit 2 flag-group error`, err)
	}
	if _, _, err := runCLI(t, dir, "task", "edit", "feedfacefeedface", "--branch", "release/2.0"); !errors.Is(err, store.ErrNotFound) || cli.ExitCode(err) != 3 {
		t.Fatalf("edit unknown id err = %v (exit %d), want not-found exit 3", err, cli.ExitCode(err))
	}
}

// TestTaskMoveRemoved keeps one negative for the deleted verb: "task move" exits
// 2 with a hint pointing at the replacement "task edit --branch".
func TestTaskMoveRemoved(t *testing.T) {
	dir := initRepo(t)
	task := addTask(t, dir, "Ship it")

	_, _, err := runCLI(t, dir, "task", "move", task.ID)
	if cli.ExitCode(err) != 2 {
		t.Fatalf("task move err = %v, want exit 2 (removed verb)", err)
	}
	if !strings.Contains(err.Error(), "task edit --branch") {
		t.Fatalf("task move error = %q, want the 'task edit --branch' hint", err.Error())
	}
}

func TestVersionCommand(t *testing.T) {
	dir := initRepo(t)
	want := version.String() + "\n"
	if out := mustRun(t, dir, "version"); out != want {
		t.Fatalf("version = %q, want %q", out, want)
	}
	if out := mustRun(t, dir, "--version"); out != want {
		t.Fatalf("--version = %q, want %q", out, want)
	}
}

func TestInitInstallsCIWhenGithubExists(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o750); err != nil {
		t.Fatalf("mkdir .github: %v", err)
	}
	mustRun(t, dir, "init")
	if _, err := os.Stat(filepath.Join(dir, ".github", "workflows", "cc-notes.yml")); err != nil {
		t.Fatalf("init did not install the reconcile workflow with .github present: %v", err)
	}
}

func TestInitNoCISuppressesWorkflow(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o750); err != nil {
		t.Fatalf("mkdir .github: %v", err)
	}
	mustRun(t, dir, "init", "--no-ci")
	if _, err := os.Stat(filepath.Join(dir, ".github", "workflows", "cc-notes.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("init --no-ci installed the workflow anyway (stat err = %v)", err)
	}
}

func TestInitCIAndNoCIConflict(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	_, _, err := runCLI(t, dir, "init", "--ci", "--no-ci")
	if cli.ExitCode(err) != 2 {
		t.Fatalf("init --ci --no-ci err = %v (exit %d), want a UsageError exit 2", err, cli.ExitCode(err))
	}
}

func TestInitRegistersPluginWhenClaudeExists(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o750); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}
	stubUvx(t)
	out := mustRun(t, dir, "init")
	assertCCNotesRegistered(t, filepath.Join(dir, ".claude", "settings.json"))
	if !strings.Contains(out, "registered: cc-notes plugin in .claude/settings.json") {
		t.Fatalf("init output %q missing the registration line", out)
	}
}

func TestInitSkipsClaudeWiringWithoutClaude(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	out := mustRun(t, dir, "init")
	if _, err := os.Stat(filepath.Join(dir, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("init created .claude without one present (stat err = %v); it must never scaffold .claude", err)
	}
	if strings.Contains(out, "registered:") {
		t.Fatalf("init registered the plugin without a .claude/ directory: %q", out)
	}
}

// TestInitCompletesLocalWiringWhenTheStateRootIsUnusable pins the ordering that
// keeps a per-user write from costing the caller the local-only steps: recording
// the registry writes outside the repository, so an unwritable ~/.cc-notes must
// still leave the refspecs installed and the plugin registered. Registration ran
// ahead of both before, so an unusable root aborted init with the refspecs
// already written and nothing reported.
func TestInitCompletesLocalWiringWhenTheStateRootIsUnusable(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o750); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}
	stubUvx(t)

	// After the fixture: initRepo points CC_NOTES_HOME at a usable temp root, so
	// pointing it at a path under a regular file has to come last to survive.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv(ccnhome.Env, filepath.Join(blocker, "state"))

	out, _, err := runCLI(t, dir, "init")
	if err == nil {
		t.Fatal("init succeeded with an unusable state root; the test no longer exercises the failure")
	}
	if !strings.Contains(out, "initialized: refs/cc-notes/* refspecs installed for origin") {
		t.Errorf("init output %q lost the refspec line", out)
	}
	fetch := gittest.Git(t, dir, "config", "--get-all", "remote.origin.fetch")
	if !strings.Contains(fetch, "+refs/cc-notes/*:refs/cc-notes-sync/origin/*") {
		t.Errorf("fetch refspecs = %q, want the cc-notes tracking refspec", fetch)
	}
	assertCCNotesRegistered(t, filepath.Join(dir, ".claude", "settings.json"))
}

// stubUvx puts a no-op uvx on PATH so init's `capt-hook pack add` step runs
// without the real uvx subprocess or network.
func stubUvx(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	//nolint:gosec // G306: uvx stub must be executable (0o755) for the test's PATH lookup to run it.
	if err := os.WriteFile(filepath.Join(binDir, "uvx"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write uvx stub: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// assertCCNotesRegistered checks that settings.json at path enables the cc-notes
// plugin and registers its marketplace.
func assertCCNotesRegistered(t *testing.T, path string) {
	t.Helper()
	//nolint:gosec // G304: reads a settings.json path under the test's own temp repo.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	ep, _ := m["enabledPlugins"].(map[string]any)
	if ep["cc-notes@cc-notes"] != true {
		t.Fatalf("enabledPlugins missing cc-notes@cc-notes: %v", m["enabledPlugins"])
	}
	mk, _ := m["extraKnownMarketplaces"].(map[string]any)
	cc, _ := mk["cc-notes"].(map[string]any)
	src, _ := cc["source"].(map[string]any)
	if src["source"] != "github" || src["repo"] != "yasyf/cc-notes" {
		t.Fatalf("extraKnownMarketplaces[cc-notes] = %v, want source github yasyf/cc-notes", mk["cc-notes"])
	}
	if cc["autoUpdate"] != true {
		t.Fatalf("extraKnownMarketplaces[cc-notes] autoUpdate = %v, want true", cc)
	}
}

func TestInitRegistersCursorWhenCursorExists(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	if err := os.MkdirAll(filepath.Join(dir, ".cursor"), 0o750); err != nil {
		t.Fatalf("mkdir .cursor: %v", err)
	}
	out := mustRun(t, dir, "init")
	assertCursorMCPRegistered(t, filepath.Join(dir, ".cursor", "mcp.json"))
	if !strings.Contains(out, "registered: cc-notes MCP server in .cursor/mcp.json") {
		t.Fatalf("init output %q missing Cursor registration line", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("init created .claude in a Cursor-only repo (stat err = %v)", err)
	}
}

func TestInitHarnessCursorExplicit(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	out := mustRun(t, dir, "init", "--harness", "cursor")
	assertCursorMCPRegistered(t, filepath.Join(dir, ".cursor", "mcp.json"))
	if !strings.Contains(out, "registered: cc-notes MCP server in .cursor/mcp.json") {
		t.Fatalf("init output %q missing Cursor registration line", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("init --harness cursor created .claude (stat err = %v)", err)
	}
}

func TestInitHarnessBoth(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	stubUvx(t)
	out := mustRun(t, dir, "init", "--harness", "both")
	assertCCNotesRegistered(t, filepath.Join(dir, ".claude", "settings.json"))
	assertCursorMCPRegistered(t, filepath.Join(dir, ".cursor", "mcp.json"))
	if !strings.Contains(out, "registered: cc-notes plugin in .claude/settings.json") || !strings.Contains(out, "registered: cc-notes MCP server in .cursor/mcp.json") {
		t.Fatalf("init --harness both output = %q, want both registration lines", out)
	}
}

func TestInitHarnessInvalid(t *testing.T) {
	dir, _ := initRepoWithRemote(t)
	_, _, err := runCLI(t, dir, "init", "--harness", "invalid")
	if cli.ExitCode(err) != 2 {
		t.Fatalf("init --harness invalid err = %v (exit %d), want UsageError exit 2", err, cli.ExitCode(err))
	}
}

func assertCursorMCPRegistered(t *testing.T, path string) {
	t.Helper()
	//nolint:gosec // G304: reads a .cursor/mcp.json path under the test's own temp repo.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	servers, _ := m["mcpServers"].(map[string]any)
	cc, _ := servers["cc-notes"].(map[string]any)
	if cc["command"] != "cc-notes" {
		t.Fatalf("mcpServers[cc-notes].command = %v, want cc-notes", cc["command"])
	}
	args, _ := cc["args"].([]any)
	wantArgs := []string{"mcp", "--dir", "${workspaceFolder}"}
	if len(args) != len(wantArgs) {
		t.Fatalf("mcpServers[cc-notes].args = %v, want %v", args, wantArgs)
	}
	for i, want := range wantArgs {
		if args[i] != want {
			t.Fatalf("mcpServers[cc-notes].args[%d] = %v, want %q", i, args[i], want)
		}
	}
}
