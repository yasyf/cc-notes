// Package gitcmd execs the system git binary for the operations that need
// it: ref writes under real ref locks with reflog coverage (update-ref
// --stdin), prefix-scoped ref enumeration, fetch and push with the user's
// credential and SSH handling, config, identity, and the credential store
// (fill/approve/reject) for the LFS client. It also owns native object streams;
// object writes and decoding belong to internal/gitobj. Output parsing sticks to
// plumbing commands, with one exception: `git remote`, whose name-per-line
// listing and get-url output have no plumbing equivalent and have been stable
// since their introduction.
package gitcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/yasyf/cc-notes/internal/gitguard"
	"github.com/yasyf/cc-notes/model"
)

var (
	// ErrCASMismatch reports a ref compare-and-swap failure: the ref moved
	// under us, or already exists on create.
	ErrCASMismatch = errors.New("ref compare-and-swap mismatch")
	// ErrNonFastForward reports a fetch or push update rejected because it
	// does not fast-forward.
	ErrNonFastForward = errors.New("non-fast-forward")
	// ErrRemoteRejected reports a push the remote refused for a reason other
	// than a non-fast-forward, such as a failed server-side ref update.
	ErrRemoteRejected = errors.New("remote rejected")
	// ErrRemoteRefNotFound reports a fetch of a named ref the remote no longer
	// advertises.
	ErrRemoteRefNotFound = errors.New("remote ref not found")
	// ErrDetachedHead reports that HEAD is not a symbolic ref.
	ErrDetachedHead = errors.New("detached HEAD")
	// ErrRevNotFound reports a rev that names no commit.
	ErrRevNotFound = errors.New("rev not found")
	// ErrNoDefaultBranch reports that origin/HEAD is unset, so the remote
	// default branch cannot be resolved.
	ErrNoDefaultBranch = errors.New("no default branch")
	// ErrConfigNoMatch reports a config --unset-all whose fixed value matched
	// no line: the value was already absent.
	ErrConfigNoMatch = errors.New("config value not found")
)

// casPatterns match git's ref-transaction failures across the files and
// reftable backends: "is at <x> but expected <y>" (stale old), "reference
// already exists" (create on existing), "unable to resolve reference"
// (expected old, ref missing) — all prefixed "cannot lock ref".
var casPatterns = []string{"cannot lock ref", "is at", "but expected", "reference already exists"}

// nonFFPatterns match rejected ref updates in fetch and push output:
// " ! [rejected] ... (non-fast-forward)" and the "(fetch first)" variant
// when the remote tip is unknown locally.
var nonFFPatterns = []string{"non-fast-forward", "fetch first", "[rejected]"}

// remoteMovedPatterns add the remote's own "[remote rejected] (cannot lock ref:
// is at <x> but expected <y>)": another push moved the ref after the remote
// advertised it, a non-fast-forward the remote caught late.
var remoteMovedPatterns = append(slices.Clone(nonFFPatterns), "but expected")

var remoteRefNotFoundPatterns = []string{"couldn't find remote ref"}

// Git runs the system git binary against one repository. A checkout handle
// (the zero value plus Dir) runs with -C Dir under the inherited environment,
// so git discovers the repository from any path inside it or its worktree. A
// Backend handle names a git directory outright and never discovers one; it
// runs from workDir.
type Git struct {
	Dir      string
	workDir  string
	backend  bool
	held     *os.File
	scratch  string
	refStore string
}

// Held runs the git commands that write a remote's tracking refs, none of
// which reads input, each under a guardian process holding a lease file. The
// guardian keeps the lease until its git exits, even past the caller, and git
// and every process git starts never receive the lease fd.
type Held struct{ git Git }

// Holding returns g's tracking-ref writers leasing f: a lock on f stays held
// until each command's git exits, even if this process dies first.
func (g Git) Holding(f *os.File) Held {
	g.held = f
	return Held{git: g}
}

// UpdateRefs retains the authority lease until the exact ref transaction exits.
func (h Held) UpdateRefs(ctx context.Context, updates []RefUpdate) error {
	return h.git.UpdateRefs(ctx, updates)
}

// FetchTracked is Git.FetchTracked holding the lease.
func (h Held) FetchTracked(ctx context.Context, remote string, tracked map[string]model.SHA, refspecs ...string) error {
	return h.git.FetchTracked(ctx, remote, tracked, refspecs...)
}

// Push is Git.Push holding the lease.
func (h Held) Push(ctx context.Context, remote string, refspecs ...string) error {
	return h.git.Push(ctx, remote, refspecs...)
}

// PushUpdates is Git.PushUpdates holding the lease.
func (h Held) PushUpdates(ctx context.Context, remote string, updates []RefUpdate) error {
	return h.git.PushUpdates(ctx, remote, updates)
}

// DeleteRemoteRef is Git.DeleteRemoteRef holding the lease.
func (h Held) DeleteRemoteRef(ctx context.Context, remote, ref string) error {
	return h.git.DeleteRemoteRef(ctx, remote, ref)
}

// Backend returns a handle on the absolute common directory dir, pinned as
// --git-dir so no discovery or inherited routing variable can redirect it,
// that runs every command from workDir: the repository's main working tree
// root, or dir itself for a bare repository, so cwd-relative transport paths
// such as a relative remote URL resolve exactly as for git run inside it.
func Backend(dir, workDir string) Git { return Git{Dir: dir, workDir: workDir, backend: true} }

// Discover resolves the repository containing dir, any path inside it or its
// worktree, with inherited repository routing dropped, so dir alone selects
// it: the scrubbed form of Git.Dirs for a path not yet known to be a git
// directory. The records handle on its result is Backend(commonDir, workDir).
func Discover(ctx context.Context, dir string) (gitDir, commonDir string, bare bool, err error) {
	return Git{Dir: dir}.dirs(ctx, scrubRouting(os.Environ()))
}

// argv prefixes args with the repository selection: -C Dir for a checkout
// handle, -C workDir plus --git-dir=Dir for a backend handle.
func (g Git) argv(args ...string) []string {
	if g.backend {
		return append([]string{"-C", g.workDir, "--git-dir=" + g.Dir}, args...)
	}
	return append([]string{"-C", g.Dir}, args...)
}

// routingEnv names every environment variable that reroutes git away from the
// repository -C selects. It is an exact-name deny-list: GIT_CONFIG_* injection,
// credential, SSH, TLS, identity, and trace variables all pass through.
var routingEnv = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_COMMON_DIR",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_INDEX_FILE",
	"GIT_SHALLOW_FILE",
	"GIT_GRAFT_FILE",
	"GIT_REPLACE_REF_BASE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_NAMESPACE",
	"GIT_CEILING_DIRECTORIES",
	"GIT_DISCOVERY_ACROSS_FILESYSTEM",
	"GIT_QUARANTINE_PATH",
	"GIT_REFERENCE_BACKEND",
	"GIT_CONFIG",
	"GIT_PREFIX",
	"GIT_IMPLICIT_WORK_TREE",
}

// noLazyFetchEnv keeps git from fetching a missing object from a promisor
// remote: a partial clone answers "missing" instead of dialing out.
const noLazyFetchEnv = "GIT_NO_LAZY_FETCH=1"

// transferEnv bounds a fetch or push: git never blocks on a terminal prompt
// (a credential helper may still answer), and an HTTP transfer that moves
// under one byte a second for five minutes aborts instead of holding its
// caller, and the tracking lock its waiters queue behind, indefinitely.
var transferEnv = []string{"GIT_TERMINAL_PROMPT=0", "GIT_HTTP_LOW_SPEED_LIMIT=1", "GIT_HTTP_LOW_SPEED_TIME=300"}

// transferLimit bounds a fetch or push that stalls with no transfer under
// way, such as send-pack and its remote helper each waiting on the other's
// pipe, which the low-speed limit never sees.
const transferLimit = 15 * time.Minute

func routesRepository(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	return slices.Contains(routingEnv, name)
}

// environ returns the environment one command runs under: env as given for a
// checkout handle (nil inherits the process environment), the inherited or
// given environment minus routingEnv for a backend handle, then the routing to
// the scratch object store PushUpdates sets, which never lazily fetches, and
// the scratch ref store FetchTracked sets.
func (g Git) environ(env []string) []string {
	if g.backend {
		if env == nil {
			env = os.Environ()
		}
		env = scrubRouting(env)
	}
	var routes []string
	if g.scratch != "" {
		routes = append(routes, "GIT_OBJECT_DIRECTORY="+filepath.Join(g.scratch, "objects"), "GIT_SHALLOW_FILE="+filepath.Join(g.scratch, "shallow"), noLazyFetchEnv)
	}
	if g.refStore != "" {
		routes = append(routes, "GIT_REFERENCE_BACKEND="+g.refStore)
	}
	if len(routes) == 0 {
		return env
	}
	if env == nil {
		env = os.Environ()
	}
	return append(slices.Clone(env), routes...)
}

func scrubRouting(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), routesRepository)
}

// commandError carries the trimmed stderr of a failed git invocation for
// sentinel classification.
type commandError struct {
	args   []string
	stderr string
	err    error
}

func (e *commandError) Error() string {
	stderr := strings.Join(slices.DeleteFunc(strings.Split(e.stderr, "\n"), dependabotBanner.MatchString), "; ")
	if stderr == "" {
		return RedactURLs(fmt.Sprintf("git %s: %v", strings.Join(e.args, " "), e.err))
	}
	return RedactURLs(fmt.Sprintf("git %s: %v: %s", strings.Join(e.args, " "), e.err, stderr))
}

// dependabotBanner matches each line of the vulnerability notice GitHub prints
// on every push to a repository with open alerts, which buries the line naming
// what the remote refused.
var dependabotBanner = regexp.MustCompile(`^remote:\s*(GitHub found \d+ vulnerabilit.*|https://\S+/security/dependabot\s*)?$`)

func (e *commandError) Unwrap() error { return e.err }

type signalError syscall.Signal

func (e signalError) Error() string { return "signal: " + syscall.Signal(e).String() }

func (e *commandError) exitCode() int {
	var exit *exec.ExitError
	if errors.As(e.err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func (g Git) run(ctx context.Context, stdin string, args ...string) (string, error) {
	return g.runEnv(ctx, nil, stdin, args...)
}

// probe runs a commit-existence, commit-resolution, or ancestry query that
// must answer from the local object database alone.
func (g Git) probe(ctx context.Context, stdin string, args ...string) (string, error) {
	return g.runEnv(ctx, append(os.Environ(), noLazyFetchEnv), stdin, args...)
}

// transfer runs a command that talks to a remote, under transferEnv and
// transferLimit.
func (g Git) transfer(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, transferLimit)
	defer cancel()
	return g.runEnv(ctx, append(os.Environ(), transferEnv...), stdin, args...)
}

func (g Git) runEnv(ctx context.Context, env []string, stdin string, args ...string) (string, error) {
	if g.held != nil {
		return g.runHeld(ctx, env, stdin, args...)
	}
	//nolint:gosec // G204: git is a fixed argv[0]; args are internal git subcommands, not user-shell input, in this CLI's own repo.
	cmd := exec.CommandContext(ctx, "git", g.argv(args...)...)
	cmd.Cancel = func() error { return gitguard.KillTree(cmd.Process) }
	cmd.Env = g.environ(env)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), &commandError{args: args, stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return stdout.String(), nil
}

func (g Git) runHeld(ctx context.Context, env []string, stdin string, args ...string) (string, error) {
	captures := make([]*os.File, 0, 3)
	defer func() {
		for _, f := range captures {
			_ = f.Close()
		}
	}()
	for range 3 {
		f, err := unlinkedTemp()
		if err != nil {
			return "", err
		}
		captures = append(captures, f)
	}
	stdoutFile, stderrFile, statusFile := captures[0], captures[1], captures[2]
	cmd, err := gitguard.Command(ctx, g.held, stdoutFile, stderrFile, statusFile, g.environ(env), g.argv(args...))
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	var guard bytes.Buffer
	cmd.Stdout, cmd.Stderr = &guard, &guard
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	runErr := cmd.Run()
	if cmd.ProcessState == nil {
		return "", &commandError{args: args, err: runErr}
	}
	stdout, err := readCapture(stdoutFile)
	if err != nil {
		return "", err
	}
	stderr, err := readCapture(stderrFile)
	if err != nil {
		return stdout, err
	}
	report, err := readCapture(statusFile)
	if err != nil {
		return stdout, err
	}
	if guard.Len() > 0 || report == "" {
		return stdout, fmt.Errorf("git %s: guardian: %w: %s", strings.Join(args, " "), runErr, strings.TrimSpace(guard.String()))
	}
	var gitErr error
	kind, value, _ := strings.Cut(report, " ")
	code, convErr := strconv.Atoi(value)
	switch {
	case convErr != nil:
		return stdout, fmt.Errorf("git %s: guardian status %q: %w", strings.Join(args, " "), report, convErr)
	case kind == "signal":
		gitErr = signalError(code)
	case kind == "exit":
		gitErr = runErr
	default:
		return stdout, fmt.Errorf("git %s: guardian status %q", strings.Join(args, " "), report)
	}
	if gitErr != nil {
		return stdout, &commandError{args: args, stderr: strings.TrimSpace(stderr), err: gitErr}
	}
	return stdout, nil
}

func unlinkedTemp() (*os.File, error) {
	f, err := os.CreateTemp("", "cc-notes-git-*")
	if err != nil {
		return nil, fmt.Errorf("git output file: %w", err)
	}
	if err := os.Remove(f.Name()); err != nil {
		return nil, errors.Join(fmt.Errorf("git output file: %w", err), f.Close())
	}
	return f, nil
}

func readCapture(f *os.File) (string, error) {
	out, err := io.ReadAll(io.NewSectionReader(f, 0, math.MaxInt64))
	if err != nil {
		return "", fmt.Errorf("read git output: %w", err)
	}
	return string(out), nil
}

// classify wraps err with sentinel when the failed invocation's stderr
// contains any of the patterns; otherwise it returns err unchanged.
func classify(err, sentinel error, patterns []string) error {
	var cmdErr *commandError
	if !errors.As(err, &cmdErr) {
		return err
	}
	for _, p := range patterns {
		if strings.Contains(cmdErr.stderr, p) {
			return fmt.Errorf("%w: %w", sentinel, err)
		}
	}
	return err
}

func isZero(sha model.SHA) bool {
	for _, c := range sha {
		if c != '0' {
			return false
		}
	}
	return true
}

// RefUpdate is one exact ref compare-and-swap in an UpdateRefs transaction.
type RefUpdate struct {
	Ref string
	New model.SHA
	Old model.SHA
}

// UpdateRefs atomically applies every exact ref compare-and-swap. An empty New
// deletes the exact nonempty Old. An empty or all-zero Old requires a created
// ref not to exist. No ref moves when validation, locking, or comparison fails.
func (g Git) UpdateRefs(ctx context.Context, updates []RefUpdate) error {
	if len(updates) == 0 {
		return errors.New("update refs: no updates")
	}
	seen := make(map[string]struct{}, len(updates))
	var directive strings.Builder
	directive.WriteString("start\x00")
	for _, update := range updates {
		switch {
		case update.Ref == "":
			return errors.New("update refs: empty ref")
		case update.New == "" && isZero(update.Old):
			return fmt.Errorf("delete ref %s: exact old sha is required", update.Ref)
		}
		if _, duplicate := seen[update.Ref]; duplicate {
			return fmt.Errorf("update refs: duplicate ref %s", update.Ref)
		}
		seen[update.Ref] = struct{}{}
		if update.New == "" {
			fmt.Fprintf(&directive, "delete %s\x00%s\x00", update.Ref, update.Old)
			continue
		}
		old := update.Old
		if isZero(old) {
			old = model.SHA(strings.Repeat("0", len(update.New)))
		}
		fmt.Fprintf(&directive, "update %s\x00%s\x00%s\x00", update.Ref, update.New, old)
	}
	directive.WriteString("prepare\x00commit\x00")
	_, err := g.run(ctx, directive.String(), "update-ref", "--stdin", "-z")
	if err = classify(err, ErrCASMismatch, casPatterns); err != nil {
		return fmt.Errorf("update refs: %w", err)
	}
	return nil
}

// UpdateRef atomically points ref at new under a real ref lock, succeeding
// only if the ref currently equals old. An empty or all-zero old means the
// ref must not exist yet (create); the zero id's length is derived from
// newRef. The unverified update form is never emitted. A CAS failure wraps
// ErrCASMismatch.
func (g Git) UpdateRef(ctx context.Context, ref string, newRef, old model.SHA) error {
	return g.UpdateRefs(ctx, []RefUpdate{{Ref: ref, New: newRef, Old: old}})
}

// DeleteRef atomically deletes ref locally under a real ref lock, succeeding
// only if the ref currently equals old; an empty old deletes unconditionally.
// This is the only ref delete in the system — physical prune calls it, outside
// the sync path. A CAS failure wraps ErrCASMismatch.
func (g Git) DeleteRef(ctx context.Context, ref string, old model.SHA) error {
	directive := fmt.Sprintf("delete %s\x00%s\x00", ref, old)
	_, err := g.run(ctx, directive, "update-ref", "--stdin", "-z")
	if err = classify(err, ErrCASMismatch, casPatterns); err != nil {
		return fmt.Errorf("delete ref %s: %w", ref, err)
	}
	return nil
}

// DeleteRemoteRef deletes ref on remote via `git push <remote> --delete <ref>`.
// It is best-effort and non-convergent: a stale clone that still holds the ref
// re-advertises it on its next push, so a delete never converges the way sync's
// union merge does — which is why physical prune calls it deliberately and
// outside the sync path. A rejected delete wraps ErrNonFastForward via the
// shared push classification; the caller continues past per-ref failures.
func (g Git) DeleteRemoteRef(ctx context.Context, remote, ref string) error {
	_, err := g.transfer(ctx, "", "push", "--quiet", remote, "--delete", ref)
	if err = classify(err, ErrNonFastForward, nonFFPatterns); err != nil {
		return fmt.Errorf("delete remote ref %s on %s: %w", ref, remote, err)
	}
	return nil
}

// WorktreeBlobOID returns the git blob object id that hashing the on-disk
// working-tree file at path would yield (git hash-object), for checking drift
// against uncommitted edits. A missing or unreadable file wraps
// model.ErrPathNotFound. The committed counterpart is a pure object database
// read and belongs to gitobj.Repo.PathOID.
func (g Git) WorktreeBlobOID(ctx context.Context, path string) (string, error) {
	out, err := g.run(ctx, "", "hash-object", "--", path)
	if err = classify(err, model.ErrPathNotFound, []string{"could not open"}); err != nil {
		return "", fmt.Errorf("worktree blob oid %s: %w", path, err)
	}
	return strings.TrimSpace(out), nil
}

// ResolveRevs resolves every revision expression to the full sha of the object
// it names in one git cat-file invocation, keyed by the expression. An
// expression naming no object, or an ambiguous one, maps to the empty sha. An
// object a partial clone never fetched is missing: the probe never fetches.
func (g Git) ResolveRevs(ctx context.Context, revs []string) (map[string]model.SHA, error) {
	out, err := g.probe(ctx, strings.Join(revs, "\n")+"\n", "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return nil, fmt.Errorf("resolve revs: %w", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(revs) {
		return nil, fmt.Errorf("resolve revs: %d answers for %d revisions", len(lines), len(revs))
	}
	resolved := make(map[string]model.SHA, len(revs))
	for i, rev := range revs {
		if strings.ContainsRune(lines[i], ' ') {
			resolved[rev] = ""
			continue
		}
		resolved[rev] = model.SHA(lines[i])
	}
	return resolved, nil
}

// CheckAttr reports attr for each path as git check-attr resolves it:
// "unspecified", "unset", "set", or the attribute's value.
func (g Git) CheckAttr(ctx context.Context, attr string, paths []string) (map[string]string, error) {
	out, err := g.run(ctx, "", append([]string{"check-attr", attr, "-z", "--"}, paths...)...)
	if err != nil {
		return nil, fmt.Errorf("check attr %s: %w", attr, err)
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields) != 3*len(paths) {
		return nil, fmt.Errorf("check attr %s: malformed output %q", attr, out)
	}
	values := make(map[string]string, len(paths))
	for i := 0; i < len(fields); i += 3 {
		values[fields[i]] = fields[i+2]
	}
	return values, nil
}

// CommitSHA resolves rev to the full hex sha of the commit it names, for
// blame. A rev that names no commit, or one a partial clone never fetched,
// wraps ErrRevNotFound: the probe never fetches.
func (g Git) CommitSHA(ctx context.Context, rev string) (model.SHA, error) {
	out, err := g.probe(ctx, "", "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		var cmdErr *commandError
		if errors.As(err, &cmdErr) && cmdErr.exitCode() == 1 {
			// --quiet exits 1 with empty stdout when the rev names no commit.
			return "", fmt.Errorf("commit sha %s: %w", rev, ErrRevNotFound)
		}
		return "", fmt.Errorf("commit sha %s: %w", rev, err)
	}
	return model.SHA(strings.TrimSpace(out)), nil
}

// ResolveCommit canonicalizes a revision or abbreviated sha to a full commit
// sha. A value already in full-hash form returns unchanged with no subprocess
// (and so is trusted, not verified to exist — a read-path resolver only);
// anything else is expanded via CommitSHA, wrapping ErrRevNotFound when it names
// no commit.
func (g Git) ResolveCommit(ctx context.Context, rev string) (model.SHA, error) {
	if plumbing.IsHash(rev) {
		return model.SHA(rev), nil
	}
	return g.CommitSHA(ctx, rev)
}

// MergeBase returns the best common ancestor of a and b (git merge-base) as a
// full hex sha. When the two revs share no common ancestor — git exits 1 with
// empty stdout — it wraps ErrRevNotFound. The walk never fetches missing
// history from a promisor remote.
func (g Git) MergeBase(ctx context.Context, a, b string) (model.SHA, error) {
	out, err := g.probe(ctx, "", "merge-base", a, b)
	if err != nil {
		var cmdErr *commandError
		if errors.As(err, &cmdErr) && cmdErr.exitCode() == 1 && strings.TrimSpace(out) == "" {
			return "", fmt.Errorf("merge base %s %s: %w", a, b, ErrRevNotFound)
		}
		return "", fmt.Errorf("merge base %s %s: %w", a, b, err)
	}
	return model.SHA(strings.TrimSpace(out)), nil
}

// RevRangeFileAuthors maps each file path touched in the commit range
// base..head to the distinct author emails who touched it, sorted for
// determinism. Merges and renames are excluded so paths and authorship stay
// unambiguous. An empty range returns an empty, non-nil map.
//
// The single `git log` invocation emits one record per commit, each beginning
// with a NUL byte followed by the author email on the same line; the blank
// line after the format separates that header from the commit's --name-only
// file list. Splitting on the NUL record separator and reading the first line
// of each record as the email and the remaining non-empty lines as paths
// avoids the brittle interleaving of -z with --name-only.
func (g Git) RevRangeFileAuthors(ctx context.Context, base, head string) (map[string][]string, error) {
	out, err := g.run(ctx, "", "log", "-z", base+".."+head, "--no-merges", "--no-renames", "--name-only", "--pretty=format:%x01%ae")
	if err != nil {
		return nil, fmt.Errorf("rev range file authors %s..%s: %w", base, head, err)
	}
	sets := make(map[string]map[string]struct{})
	for _, record := range strings.Split(out, "\x01") {
		email, names, _ := strings.Cut(record, "\n")
		if email == "" {
			continue
		}
		for _, path := range strings.Split(names, "\x00") {
			if path == "" {
				continue
			}
			if sets[path] == nil {
				sets[path] = make(map[string]struct{})
			}
			sets[path][email] = struct{}{}
		}
	}
	authors := make(map[string][]string, len(sets))
	for path, set := range sets {
		emails := make([]string, 0, len(set))
		for email := range set {
			emails = append(emails, email)
		}
		slices.Sort(emails)
		authors[path] = emails
	}
	return authors, nil
}

// TaskTrailers returns the values of every cc-task: trailer on the commit at
// rev, in order, for blame. A commit with no such trailer returns an empty
// slice.
func (g Git) TaskTrailers(ctx context.Context, rev string) ([]string, error) {
	return g.trailers(ctx, rev, "cc-task", "task")
}

// InvestigationTrailers returns the values of every cc-investigation: trailer on
// the commit at rev, in order, for investigation blame. A commit with no such
// trailer returns an empty slice.
func (g Git) InvestigationTrailers(ctx context.Context, rev string) ([]string, error) {
	return g.trailers(ctx, rev, "cc-investigation", "investigation")
}

// trailers returns the values of every trailer with the given key on the commit
// at rev, in order; label names the trailer in the error message.
func (g Git) trailers(ctx context.Context, rev, key, label string) ([]string, error) {
	out, err := g.run(ctx, "", "show", "-s", "--format=%(trailers:key="+key+",valueonly)", rev)
	if err != nil {
		return nil, fmt.Errorf("%s trailers %s: %w", label, rev, err)
	}
	var values []string
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			values = append(values, line)
		}
	}
	return values, nil
}

// TaskTrailersRange maps each commit in base..head to the values of its
// cc-task: trailers, using one git log invocation; commits without trailers
// are omitted. A rev that names no commit wraps ErrRevNotFound.
func (g Git) TaskTrailersRange(ctx context.Context, base, head string) (map[model.SHA][]string, error) {
	out, err := g.run(ctx, "", "log", base+".."+head, "--format=%x00%H%n%(trailers:key=cc-task,valueonly)")
	if err = classify(err, ErrRevNotFound, []string{"unknown revision", "Invalid revision range"}); err != nil {
		return nil, fmt.Errorf("task trailers range %s..%s: %w", base, head, err)
	}
	return parseTaskTrailerLog(out), nil
}

// TaskTrailersFirstParent is TaskTrailersRange restricted to the first-parent
// line of base..head, so trailers on commits pulled in through a merge's second
// parent — a merged side branch — are excluded and only the trunk's own commits
// contribute. A rev that names no commit wraps ErrRevNotFound.
func (g Git) TaskTrailersFirstParent(ctx context.Context, base, head string) (map[model.SHA][]string, error) {
	out, err := g.run(ctx, "", "log", "--first-parent", base+".."+head, "--format=%x00%H%n%(trailers:key=cc-task,valueonly)")
	if err = classify(err, ErrRevNotFound, []string{"unknown revision", "Invalid revision range"}); err != nil {
		return nil, fmt.Errorf("task trailers first-parent %s..%s: %w", base, head, err)
	}
	return parseTaskTrailerLog(out), nil
}

// TaskTrailersAt maps each given commit to the values of its cc-task: trailers
// without walking history, in one git log --no-walk invocation; commits without
// trailers are omitted.
func (g Git) TaskTrailersAt(ctx context.Context, shas []model.SHA) (map[model.SHA][]string, error) {
	lines := make([]string, len(shas))
	for i, sha := range shas {
		lines[i] = string(sha)
	}
	out, err := g.run(ctx, strings.Join(lines, "\n"), "log", "--stdin", "--no-walk=unsorted", "--format=%x00%H%n%(trailers:key=cc-task,valueonly)")
	if err != nil {
		return nil, fmt.Errorf("task trailers at %d commits: %w", len(shas), err)
	}
	return parseTaskTrailerLog(out), nil
}

// parseTaskTrailerLog decodes the git log output shared by TaskTrailersRange,
// TaskTrailersFirstParent, and TaskTrailersAt, all formatted
// %x00%H%n%(trailers:key=cc-task,valueonly).
// Each record begins with a NUL byte, then the commit hash, then a newline, then
// that commit's cc-task: trailer values one per line. Splitting on the NUL record
// separator and reading the first line of each record as the hash and the
// remaining non-empty lines as trailer values preserves per-commit trailer
// order; commits without trailers are omitted.
func parseTaskTrailerLog(out string) map[model.SHA][]string {
	trailers := make(map[model.SHA][]string)
	for _, record := range strings.Split(out, "\x00") {
		lines := strings.Split(record, "\n")
		if len(lines) == 0 || lines[0] == "" {
			continue
		}
		var values []string
		for _, value := range lines[1:] {
			if value != "" {
				values = append(values, value)
			}
		}
		if len(values) > 0 {
			trailers[model.SHA(lines[0])] = values
		}
	}
	return trailers
}

// CheckRefFormat validates branch as a branch name via
// `git check-ref-format --branch`, surfacing git's own message on failure.
func (g Git) CheckRefFormat(ctx context.Context, branch string) error {
	if _, err := g.run(ctx, "", "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("invalid branch %q: %w", branch, err)
	}
	return nil
}

// Fetch downloads cc-notes metadata refs from remote using exactly the given
// refspecs, with the user's credential and SSH configuration. Submodule
// recursion and tag following are off because the metadata records contain no
// gitlinks and no tags.
// --refmap= keeps git from also mapping the fetched refs through the
// configured remote.<r>.fetch refspecs: that opportunistic update would
// force-clobber a diverged local entity ref in a repo wired by Install before
// sync could union-merge it. A rejected update — a non-forced refspec that
// does not fast-forward — wraps ErrNonFastForward; a local ref another writer
// moved or locked meanwhile wraps ErrCASMismatch.
func (g Git) Fetch(ctx context.Context, remote string, refspecs ...string) error {
	_, err := g.transfer(ctx, "", append([]string{"fetch", "--no-tags", "--recurse-submodules=no", "--no-auto-maintenance", "--refmap=", remote}, refspecs...)...)
	if err = classify(err, ErrNonFastForward, nonFFPatterns); err != nil && !errors.Is(err, ErrNonFastForward) {
		err = classify(err, ErrCASMismatch, casPatterns)
	}
	if err != nil && !errors.Is(err, ErrNonFastForward) && !errors.Is(err, ErrCASMismatch) {
		err = classify(err, ErrRemoteRefNotFound, remoteRefNotFoundPatterns)
	}
	if err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	return nil
}

// FetchTracked is Fetch of refspecs with git reading and writing refs in a
// scratch store holding only tracked, so its negotiation and connectivity check
// walk those refs, not every ref the repository holds. Each change the fetch
// made there then lands as one UpdateRefs compare-and-swap on its tracked tip.
// Git before 2.54 ignores the store and writes the repository's refs itself.
// A held fetch keeps the store beside its lease file and replaces the one a
// killed fetch under the same lease left there.
func (g Git) FetchTracked(ctx context.Context, remote string, tracked map[string]model.SHA, refspecs ...string) (err error) {
	dir, err := g.fetchStore()
	if err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if len(tracked) == 0 {
		return g.fetchTrackedEmpty(ctx, dir, remote, refspecs...)
	}
	var packed strings.Builder
	for _, ref := range slices.Sorted(maps.Keys(tracked)) {
		fmt.Fprintf(&packed, "%s %s\n", tracked[ref], ref)
	}
	if err := os.WriteFile(filepath.Join(dir, "packed-refs"), []byte(packed.String()), 0o600); err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	scoped := g
	scoped.refStore = "files://" + dir
	if err := scoped.Fetch(ctx, remote, refspecs...); err != nil {
		return err
	}
	fetched, err := storedRefs(dir)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	var updates []RefUpdate
	for ref, tip := range fetched {
		if tracked[ref] != tip {
			updates = append(updates, RefUpdate{Ref: ref, New: tip, Old: tracked[ref]})
		}
	}
	for ref, tip := range tracked {
		if _, kept := fetched[ref]; !kept {
			updates = append(updates, RefUpdate{Ref: ref, Old: tip})
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return g.UpdateRefs(ctx, updates)
}

func (g Git) fetchTrackedEmpty(ctx context.Context, dir, remote string, refspecs ...string) error {
	tablesPath := filepath.Join(dir, "reftable", "tables.list")
	if err := os.MkdirAll(filepath.Dir(tablesPath), 0o700); err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	if err := os.WriteFile(tablesPath, nil, 0o600); err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	scoped := g
	scoped.refStore = "reftable://" + dir
	if err := scoped.Fetch(ctx, remote, refspecs...); err != nil {
		return err
	}
	tables, err := os.ReadFile(tablesPath) //nolint:gosec // G304: tablesPath is a fixed child of this fetch's scratch directory.
	if err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	if len(bytes.TrimSpace(tables)) == 0 {
		return nil
	}
	out, err := scoped.probe(ctx, "", "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return fmt.Errorf("fetch %s: %w", remote, err)
	}
	lines := nonEmptyLines(out)
	if len(lines) == 0 {
		return nil
	}
	updates := make([]RefUpdate, 0, len(lines))
	for _, line := range lines {
		tip, ref, ok := strings.Cut(line, " ")
		if !ok {
			return fmt.Errorf("fetch %s: malformed ref %q", remote, line)
		}
		updates = append(updates, RefUpdate{Ref: ref, New: model.SHA(tip)})
	}
	return g.UpdateRefs(ctx, updates)
}

func (g Git) fetchStore() (string, error) {
	if g.held == nil {
		return os.MkdirTemp("", "cc-notes-fetch-")
	}
	dir := g.held.Name() + ".fetch"
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	return dir, os.Mkdir(dir, 0o700)
}

func storedRefs(dir string) (map[string]model.SHA, error) {
	store := os.DirFS(dir)
	packed, err := fs.ReadFile(store, "packed-refs")
	if err != nil {
		return nil, err
	}
	stored := make(map[string]model.SHA)
	for line := range strings.Lines(string(packed)) {
		if tip, ref, ok := strings.Cut(strings.TrimSpace(line), " "); ok && !strings.HasPrefix(tip, "#") {
			stored[ref] = model.SHA(tip)
		}
	}
	err = fs.WalkDir(store, "refs", func(ref string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		tip, err := fs.ReadFile(store, ref)
		stored[ref] = model.SHA(strings.TrimSpace(string(tip)))
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return stored, nil
	}
	return stored, err
}

// LsRemote maps every ref remote advertises under any of prefixes to its tip,
// in one read of the advertisement over the remote's transport, writing
// nothing locally.
func (g Git) LsRemote(ctx context.Context, remote string, prefixes ...string) (map[string]model.SHA, error) {
	args := make([]string, 0, 3+len(prefixes))
	args = append(args, "ls-remote", "--refs", remote)
	for _, prefix := range prefixes {
		args = append(args, prefix+"*")
	}
	out, err := g.transfer(ctx, "", args...)
	if err != nil {
		return nil, fmt.Errorf("ls-remote %s: %w", remote, err)
	}
	listed := make(map[string]model.SHA)
	for _, line := range nonEmptyLines(out) {
		tip, ref, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, fmt.Errorf("ls-remote %s: malformed line %q", remote, line)
		}
		if slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(ref, prefix) }) {
			listed[ref] = model.SHA(tip)
		}
	}
	return listed, nil
}

// PushLeased pushes each update's local ref to the same name on remote, forced
// but only while the remote ref still holds the update's Old, empty meaning
// absent. A remote ref another push moved first stays as that push left it.
func (g Git) PushLeased(ctx context.Context, remote string, updates []RefUpdate) error {
	args := make([]string, 0, 5+2*len(updates))
	args = append(args, "push", "--quiet", "--no-verify", "--porcelain", remote)
	for _, u := range updates {
		args = append(args, "--force-with-lease="+u.Ref+":"+string(u.Old))
	}
	for _, u := range updates {
		args = append(args, u.Ref+":"+u.Ref)
	}
	out, err := g.transfer(ctx, "", args...)
	if err == nil {
		return nil
	}
	stale := false
	for _, line := range nonEmptyLines(out) {
		fields := strings.Split(line, "\t")
		if len(fields) < 3 || fields[0] != "!" {
			continue
		}
		if !strings.Contains(fields[2], "stale info") {
			return fmt.Errorf("push %s: %w", remote, err)
		}
		stale = true
	}
	if !stale {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	return nil
}

// MissingObjects lists the objects reachable from tips that the object
// database lacks, without fetching any from a promisor remote.
func (g Git) MissingObjects(ctx context.Context, tips []model.SHA) ([]model.SHA, error) {
	if len(tips) == 0 {
		return nil, nil
	}
	out, err := g.probe(ctx, joinSHAs(tips), "rev-list", "--objects", "--no-object-names", "--missing=print", "--stdin")
	if err != nil {
		return nil, fmt.Errorf("list missing objects: %w", err)
	}
	var missing []model.SHA
	for line := range strings.Lines(out) {
		if oid, ok := strings.CutPrefix(strings.TrimSpace(line), "?"); ok {
			missing = append(missing, model.SHA(oid))
		}
	}
	return missing, nil
}

// FetchObjects downloads the named objects from remote, past any partial
// clone filter, reading the ids from stdin. Like Fetch, it skips submodule
// recursion: the records it hydrates contain no gitlinks.
func (g Git) FetchObjects(ctx context.Context, remote string, oids []model.SHA) error {
	if _, err := g.transfer(ctx, joinSHAs(oids), "-c", "fetch.negotiationAlgorithm=noop", "fetch", "--recurse-submodules=no", "--refmap=", "--no-write-fetch-head", "--stdin", remote); err != nil {
		return fmt.Errorf("fetch %d objects from %s: %w", len(oids), remote, err)
	}
	return nil
}

func joinSHAs(shas []model.SHA) string {
	var b strings.Builder
	for _, sha := range shas {
		b.WriteString(string(sha))
		b.WriteByte('\n')
	}
	return b.String()
}

// Push uploads to remote using the given refspecs, never forced and without
// the pre-push hook: Sync has already uploaded attachment content itself, and
// a repo hook such as git-lfs's rescans every pushed ref. It pushes quietly
// because git's status table abbreviates the object id of every ref the remote
// advertises, ten seconds of CPU against a remote with 100k refs; git still
// prints the table when an update fails, which the classification reads. A
// rejected update, or one the remote refused because the ref moved under it,
// wraps ErrNonFastForward; any other refusal by the remote wraps
// ErrRemoteRejected.
func (g Git) Push(ctx context.Context, remote string, refspecs ...string) error {
	_, err := g.transfer(ctx, "", append([]string{"push", "--quiet", "--no-verify", remote}, refspecs...)...)
	if err = classify(err, ErrNonFastForward, remoteMovedPatterns); err != nil && !errors.Is(err, ErrNonFastForward) {
		err = classify(err, ErrRemoteRejected, []string{"[remote rejected]"})
	}
	if err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	return nil
}

// PushUpdates is Push of each New to its Ref with git reading objects from a
// scratch store holding only New's history down to Old, the tip remote last
// showed (empty if absent), each Old a shallow boundary. A shallow clone's push
// otherwise parses the commit of every advertised ref it holds.
//
// The push never lazily fetches: pack-objects peels every local tag, and in a
// partial clone each tagged commit the scratch store lacks would download its
// whole history from the promisor remote, one tag after another.
func (g Git) PushUpdates(ctx context.Context, remote string, updates []RefUpdate) (err error) {
	_, common, _, err := g.Dirs(ctx)
	if err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	dir, err := os.MkdirTemp(common, "cc-notes-push-")
	if err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	objects, shallow := filepath.Join(dir, "objects"), filepath.Join(dir, "shallow")
	if err := os.MkdirAll(filepath.Join(objects, "pack"), 0o750); err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	var tips, olds strings.Builder
	args := []string{"push", "--quiet", "--no-verify", remote}
	for _, u := range updates {
		fmt.Fprintf(&tips, "%s\n", u.New)
		args = append(args, string(u.New)+":"+u.Ref)
		if u.Old != "" {
			fmt.Fprintf(&tips, "%s\n", u.Old)
			fmt.Fprintf(&olds, "%s\n", u.Old)
		}
	}
	if err := os.WriteFile(shallow, []byte(olds.String()), 0o600); err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	if _, err := g.run(ctx, tips.String(), "--shallow-file", shallow, "pack-objects", "--revs", "--quiet", filepath.Join(objects, "pack", "pack")); err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	scoped := g
	scoped.scratch = dir
	_, err = scoped.transfer(ctx, "", args...)
	if err = classify(err, ErrNonFastForward, remoteMovedPatterns); err != nil && !errors.Is(err, ErrNonFastForward) {
		err = classify(err, ErrRemoteRejected, []string{"[remote rejected]"})
	}
	if err != nil {
		return fmt.Errorf("push %s: %w", remote, err)
	}
	return nil
}

// ConfigGet returns the value of key from the full config scope — system,
// global, local, worktree, later scopes winning — or the empty string when
// the key is unset everywhere.
func (g Git) ConfigGet(ctx context.Context, key string) (string, error) {
	out, err := g.run(ctx, "", "config", "--get", "-z", key)
	var cmdErr *commandError
	if errors.As(err, &cmdErr) && cmdErr.exitCode() == 1 && cmdErr.stderr == "" {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("config get %s: %w", key, err)
	}
	return strings.TrimSuffix(out, "\x00"), nil
}

// ConfigGetRegexp returns every config entry whose key matches pattern
// (git config --get-regexp) from the full config scope, as key/value pairs in
// config order, or nil when nothing matches. A multi-valued key yields one
// pair per value.
func (g Git) ConfigGetRegexp(ctx context.Context, pattern string) ([][2]string, error) {
	if g.memoizes(ctx) {
		return g.memoizedConfigRegexp(ctx, pattern)
	}
	out, err := g.run(ctx, "", "config", "-z", "--get-regexp", pattern)
	var cmdErr *commandError
	if errors.As(err, &cmdErr) && cmdErr.exitCode() == 1 && cmdErr.stderr == "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config get-regexp %s: %w", pattern, err)
	}
	if out == "" {
		return nil, nil
	}
	var pairs [][2]string
	for _, entry := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		pairs = append(pairs, [2]string{key, value})
	}
	return pairs, nil
}

// ConfigURLMatch reports whether the single urlmatch entry keyed by key — a
// name.<url>.subkey pattern for the two-part name (e.g. name http.extraheader,
// key http.<url>.extraheader) — matches url. It uses git's own urlmatch as the
// oracle over a throwaway single-entry config file rather than reimplementing
// git's URL matching; the entry's value never affects the match, so a
// placeholder is written.
func (g Git) ConfigURLMatch(ctx context.Context, name, key, url string) (bool, error) {
	f, err := os.CreateTemp("", "cc-notes-urlmatch-*")
	if err != nil {
		return false, fmt.Errorf("config urlmatch: %w", err)
	}
	path := f.Name()
	_ = f.Close()
	defer func() { _ = os.Remove(path) }()
	if _, err := g.run(ctx, "", "config", "--file", path, key, "1"); err != nil {
		return false, fmt.Errorf("config urlmatch write %s: %w", key, err)
	}
	_, err = g.run(ctx, "", "config", "--file", path, "-z", "--get-urlmatch", name, url)
	var cmdErr *commandError
	if errors.As(err, &cmdErr) && cmdErr.exitCode() == 1 && cmdErr.stderr == "" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("config urlmatch %s %s: %w", name, url, err)
	}
	return true, nil
}

// ConfigEntry is one effective configuration entry with the origin git read
// it from, as `git config --show-origin` spells it ("file:<path>",
// "command line:"). HasValue is false for a bare "[section] key" line.
type ConfigEntry struct {
	Origin   string
	Key      string
	Value    string
	HasValue bool
}

// ConfigOrigins lists the effective configuration of every scope, includes
// resolved, with the origin of each entry, in read order. A GIT_CONFIG
// override is dropped from the environment so the listing covers the chain
// every other git command reads rather than the one file `git config` would
// be pointed at.
func (g Git) ConfigOrigins(ctx context.Context) ([]ConfigEntry, error) {
	out, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--list", "--show-origin", "--includes", "-z")
	if err != nil {
		return nil, fmt.Errorf("config origins: %w", err)
	}
	tokens := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if out == "" {
		return nil, nil
	}
	if len(tokens)%2 != 0 {
		return nil, fmt.Errorf("config origins: malformed output %q", out)
	}
	entries := make([]ConfigEntry, 0, len(tokens)/2)
	for i := 0; i < len(tokens); i += 2 {
		key, value, hasValue := strings.Cut(tokens[i+1], "\n")
		entries = append(entries, ConfigEntry{Origin: tokens[i], Key: key, Value: value, HasValue: hasValue})
	}
	return entries, nil
}

func envWithoutGitConfig() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_CONFIG=") })
}

// ConfigFileSet sets key to value in exactly the config file at path — no
// scope resolution, no includes — via git config --file.
func (g Git) ConfigFileSet(ctx context.Context, path, key, value string) error {
	defer forgetConfig(ctx)
	if _, err := g.run(ctx, "", "config", "--file", path, key, value); err != nil {
		return fmt.Errorf("config set %s in %s: %w", key, path, err)
	}
	return nil
}

// ConfigGetAll returns every value of key in the repository-local config,
// in order, or an empty slice when the key is unset.
func (g Git) ConfigGetAll(ctx context.Context, key string) ([]string, error) {
	if g.memoizes(ctx) {
		first, last := strings.IndexByte(key, '.'), strings.LastIndexByte(key, '.')
		if first <= 0 || last == len(key)-1 {
			return nil, fmt.Errorf("config get-all %s: invalid key", key)
		}
		key = strings.ToLower(key[:first]) + key[first:last+1] + strings.ToLower(key[last+1:])
		pairs, err := g.memoizedConfigLocal(ctx)
		if err != nil {
			return nil, err
		}
		var values []string
		for _, pair := range pairs {
			if pair[0] == key {
				values = append(values, pair[1])
			}
		}
		return values, nil
	}
	out, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--local", "--get-all", "-z", key)
	var cmdErr *commandError
	if errors.As(err, &cmdErr) && cmdErr.exitCode() == 1 && cmdErr.stderr == "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config get-all %s: %w", key, err)
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

// ConfigLocal lists every entry of the repository-local config in file
// order, as key/value pairs keyed the way git config --list spells them:
// section and variable names lowercased, subsection names verbatim. A
// multi-valued key yields one pair per value, and a bare "[section] key" line
// an empty value. It is the single-read form of ConfigGetAll over every key.
func (g Git) ConfigLocal(ctx context.Context) ([][2]string, error) {
	if g.memoizes(ctx) {
		return g.memoizedConfigLocal(ctx)
	}
	out, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--local", "--list", "-z")
	if err != nil {
		return nil, fmt.Errorf("config list --local: %w", err)
	}
	if out == "" {
		return nil, nil
	}
	var pairs [][2]string
	for _, entry := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		pairs = append(pairs, [2]string{key, value})
	}
	return pairs, nil
}

// ConfigAdd appends value as a new line for key in the repository-local
// config, keeping any existing values.
func (g Git) ConfigAdd(ctx context.Context, key, value string) error {
	defer forgetConfig(ctx)
	if _, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--local", "--add", key, value); err != nil {
		return fmt.Errorf("config add %s: %w", key, err)
	}
	return nil
}

// ConfigSet sets key to value in the repository-local config, replacing a
// single existing value. Setting a multi-valued key fails.
func (g Git) ConfigSet(ctx context.Context, key, value string) error {
	defer forgetConfig(ctx)
	if _, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--local", key, value); err != nil {
		return fmt.Errorf("config set %s: %w", key, err)
	}
	return nil
}

// ConfigReplaceValue replaces every repository-local line of key equal to
// oldValue with a single line set to newValue, leaving other values of key in
// place. oldValue is matched literally (--fixed-value), so refspec
// metacharacters are not interpreted as a regexp.
func (g Git) ConfigReplaceValue(ctx context.Context, key, oldValue, newValue string) error {
	defer forgetConfig(ctx)
	if _, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--local", "--replace-all", "--fixed-value", key, newValue, oldValue); err != nil {
		return fmt.Errorf("config replace %s value %q: %w", key, oldValue, err)
	}
	return nil
}

// ConfigUnsetValue removes every repository-local line of key equal to value,
// matched literally (--fixed-value), leaving other values of key in place. When
// no line matches — the value was already unset — it wraps ErrConfigNoMatch, so
// a caller racing a concurrent unset can treat it as already done.
func (g Git) ConfigUnsetValue(ctx context.Context, key, value string) error {
	defer forgetConfig(ctx)
	_, err := g.runEnv(ctx, envWithoutGitConfig(), "", "config", "--local", "--unset-all", "--fixed-value", key, value)
	var cmdErr *commandError
	if errors.As(err, &cmdErr) && cmdErr.exitCode() == 5 {
		return fmt.Errorf("config unset %s value %q: %w", key, value, ErrConfigNoMatch)
	}
	if err != nil {
		return fmt.Errorf("config unset %s value %q: %w", key, value, err)
	}
	return nil
}

// HeadBranch returns the branch HEAD points at, including an unborn branch
// in a freshly initialized repository. A detached HEAD wraps
// ErrDetachedHead.
func (g Git) HeadBranch(ctx context.Context) (model.Branch, error) {
	if branch, ok := g.memoizedHead(ctx); ok {
		return branch, nil
	}
	out, err := g.run(ctx, "", "symbolic-ref", "HEAD")
	var cmdErr *commandError
	if errors.As(err, &cmdErr) && strings.Contains(cmdErr.stderr, "not a symbolic ref") {
		return "", fmt.Errorf("head branch: %w", ErrDetachedHead)
	}
	if err != nil {
		return "", fmt.Errorf("head branch: %w", err)
	}
	return model.Branch(strings.TrimPrefix(strings.TrimSpace(out), "refs/heads/")), nil
}

// DefaultBranch returns the remote default branch — the branch origin/HEAD
// points at — with the leading "origin/" stripped, e.g. "main". It assumes the
// remote is named origin. When origin/HEAD is unset (git exits non-zero) it
// wraps ErrNoDefaultBranch so the caller can fall back.
func (g Git) DefaultBranch(ctx context.Context) (model.Branch, error) {
	out, err := g.run(ctx, "", "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		var cmdErr *commandError
		if errors.As(err, &cmdErr) {
			return "", fmt.Errorf("default branch: %w", ErrNoDefaultBranch)
		}
		return "", fmt.Errorf("default branch: %w", err)
	}
	return model.Branch(strings.TrimPrefix(strings.TrimSpace(out), "origin/")), nil
}

// AuthorIdent returns the author name and email git would use for a new
// commit, honoring GIT_AUTHOR_* overrides, by parsing
// `git var GIT_AUTHOR_IDENT`. A missing identity surfaces git's own error
// plus a hint to set user.name and user.email.
func (g Git) AuthorIdent(ctx context.Context) (name, email string, err error) {
	if g.memoizes(ctx) {
		if name, email, ok, err := g.memoizedAuthorIdent(ctx); ok || err != nil {
			return name, email, err
		}
	}
	out, err := g.run(ctx, "", "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return "", "", fmt.Errorf("author identity (set user.name and user.email via git config): %w", err)
	}
	ident := strings.TrimSpace(out)
	i := strings.LastIndexByte(ident, '<')
	j := strings.LastIndexByte(ident, '>')
	if i < 0 || j < i {
		return "", "", fmt.Errorf("author identity: malformed ident %q", ident)
	}
	return strings.TrimSpace(ident[:i]), ident[i+1 : j], nil
}

// Remotes returns the names of the configured remotes.
func (g Git) Remotes(ctx context.Context) ([]string, error) {
	out, err := g.run(ctx, "", "remote")
	if err != nil {
		return nil, fmt.Errorf("list remotes: %w", err)
	}
	if out = strings.TrimSpace(out); out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

// RemoteURL returns remote's fetch URL (git remote get-url), with any
// url.<base>.insteadOf rewrites applied — the URL git itself would dial.
func (g Git) RemoteURL(ctx context.Context, remote string) (string, error) {
	out, err := g.run(ctx, "", "remote", "get-url", remote)
	if err != nil {
		return "", fmt.Errorf("remote url %s: %w", remote, err)
	}
	return strings.TrimSpace(out), nil
}

// RemotePushURLs returns remote's push URLs (git remote get-url --push --all),
// with any url.<base>.pushInsteadOf and url.<base>.insteadOf rewrites applied.
func (g Git) RemotePushURLs(ctx context.Context, remote string) ([]string, error) {
	out, err := g.run(ctx, "", "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		return nil, fmt.Errorf("remote push urls %s: %w", remote, err)
	}
	return nonEmptyLines(out), nil
}

// VarList returns `git var -l`: git's logical variables (the author and
// committer identities, the resolved config and attribute file locations)
// followed by the effective configuration from every scope, includes resolved.
func (g Git) VarList(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "", "var", "-l")
	if err != nil {
		return "", fmt.Errorf("git var: %w", err)
	}
	return out, nil
}

// Root returns the absolute path of the worktree root.
func (g Git) Root(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("worktree root: %w", err)
	}
	return strings.TrimSuffix(out, "\n"), nil
}

// CommonDir returns the physical shared git directory, the main repository's
// .git, as git prints it with --path-format=absolute (git 2.31+).
func (g Git) CommonDir(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("common dir: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// Dirs returns the physical per-worktree and shared git directories and
// whether the repository is bare, from one --path-format=absolute rev-parse.
func (g Git) Dirs(ctx context.Context) (gitDir, commonDir string, bare bool, err error) {
	memo := memoOf(ctx)
	if memo == nil {
		return g.dirs(ctx, nil)
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	repo := g.repo(memo)
	if !repo.located {
		if repo.gitDir, repo.commonDir, repo.bare, err = g.dirs(ctx, nil); err != nil {
			return "", "", false, err
		}
		repo.located = true
	}
	return repo.gitDir, repo.commonDir, repo.bare, nil
}

func (g Git) dirs(ctx context.Context, env []string) (gitDir, commonDir string, bare bool, err error) {
	out, err := g.runEnv(ctx, env, "", "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir", "--is-bare-repository")
	if err != nil {
		return "", "", false, fmt.Errorf("git dirs: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		return "", "", false, fmt.Errorf("git dirs: unexpected rev-parse output %q", out)
	}
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), strings.TrimSpace(lines[2]) == "true", nil
}

// HooksDir returns the absolute path of the repository's hooks directory,
// honoring a configured core.hooksPath, as git itself resolves it.
func (g Git) HooksDir(ctx context.Context) (string, error) {
	out, err := g.run(ctx, "", "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err != nil {
		return "", fmt.Errorf("hooks dir: %w", err)
	}
	return strings.TrimSpace(out), nil
}
