package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/store"
	ccsync "github.com/yasyf/cc-notes/internal/sync"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

// defaultRemote is the remote every mutating command best-effort wires
// before writing.
const defaultRemote = "origin"

const repoEnv = "CCN_REPO"

func namedRepo(cmd *cobra.Command) (repo, source string, err error) {
	repo, err = cmd.Flags().GetString("repo")
	if err != nil {
		return "", "", err
	}
	if repo != "" {
		return repo, "--repo", nil
	}
	ctx := cmd.Context()
	if _, scoped := store.Workdir(ctx); scoped {
		val, _ := store.LookupCallEnv(ctx, repoEnv)
		return val, "$" + repoEnv, nil
	}
	val, _ := store.LookupEnv(ctx, repoEnv)
	return val, "$" + repoEnv, nil
}

func resolveWorkdirPath(ctx context.Context, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	if wd, ok := store.Workdir(ctx); ok {
		return filepath.Join(wd, path)
	}
	return path
}

func repoDir(cmd *cobra.Command) (string, error) {
	repo, source, err := namedRepo(cmd)
	if err != nil {
		return "", err
	}
	if repo != "" {
		repo = resolveWorkdirPath(cmd.Context(), repo)
		if !dirExists(repo) {
			return "", &UsageError{Err: fmt.Errorf("%s %s: not a directory", source, repo)}
		}
		return repo, nil
	}
	if dir, ok := store.Workdir(cmd.Context()); ok {
		return dir, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("working directory: %w", err)
	}
	return dir, nil
}

// openStore opens the store for the repository containing the working
// directory, or the one named by --repo or $CCN_REPO. While its managed
// authority is missing or rebuilding, reads answer from the records refs at
// once, and only what needs a missing authority waits for its import.
func openStore(cmd *cobra.Command) (*store.Store, error) {
	s, err := openRawStore(cmd)
	if err != nil {
		return nil, err
	}
	progress := cmd.ErrOrStderr()
	s.ReadWhileImporting(func(ctx context.Context) error { return ensureAuthority(ctx, s, progress) })
	return s, nil
}

func openRawStore(cmd *cobra.Command) (*store.Store, error) {
	s, retained, err := retainedStore(cmd)
	if err != nil {
		return nil, err
	}
	if !retained {
		dir, err := repoDir(cmd)
		if err != nil {
			return nil, err
		}
		s, err = store.OpenContext(cmd.Context(), dir)
		if err != nil {
			return nil, err
		}
	}
	if err := store.Own(cmd.Context(), s); err != nil {
		return nil, err
	}
	return s, nil
}

// openClient opens the notes.Client for the repository containing the working
// directory, or the one named by --repo or $CCN_REPO — the client-only opener for commands
// that need no *store.Store.
func openClient(cmd *cobra.Command) (*notes.Client, error) {
	s, err := openStore(cmd)
	if err != nil {
		return nil, err
	}
	return notes.FromStore(s), nil
}

// openStoreClient opens both the store — the surface the print/DTO layer and
// autoInstall still drive — and the notes.Client that owns the task domain
// logic, over the repository containing the working directory, or the one named
// by --repo or $CCN_REPO.
func openStoreClient(cmd *cobra.Command) (*store.Store, *notes.Client, error) {
	s, err := openStore(cmd)
	if err != nil {
		return nil, nil, err
	}
	return s, notes.FromStore(s), nil
}

func retainedStore(cmd *cobra.Command) (*store.Store, bool, error) {
	r, ok := store.RetainedFrom(cmd.Context())
	if !ok {
		return nil, false, nil
	}
	target, err := effectiveRetainedTarget(cmd)
	if err != nil {
		return nil, false, err
	}
	if target != "" && !sameDirPath(target, r.Dir()) {
		return nil, false, nil
	}
	s, err := r.Store(cmd.Context())
	return s, true, err
}

func effectiveRetainedTarget(cmd *cobra.Command) (string, error) {
	repo, _, err := namedRepo(cmd)
	if err != nil {
		return "", err
	}
	if repo != "" {
		return resolveWorkdirPath(cmd.Context(), repo), nil
	}
	if wd, ok := store.Workdir(cmd.Context()); ok {
		return wd, nil
	}
	return "", nil
}

func sameDirPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ia, errA := os.Stat(ca)
	ib, errB := os.Stat(cb)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// resolveBranch returns value verbatim when provided — the flag was explicitly
// passed, so a name git's check-ref-format refuses, empty included, is a
// UsageError before anything is written — otherwise the branch the working copy
// is on, resolved jj-colocation aware. A detached HEAD with no resolvable branch
// is an error telling the caller to pass the named flag (e.g. "branch" or "into").
func resolveBranch(ctx context.Context, s *store.Store, flag, value string, provided bool) (model.Branch, error) {
	if provided {
		if err := s.Git.CheckRefFormat(ctx, value); err != nil {
			return "", &UsageError{Err: err}
		}
		return model.Branch(value), nil
	}
	branch, err := s.Git.CurrentBranch(ctx)
	if errors.Is(err, gitcmd.ErrDetachedHead) {
		return "", fmt.Errorf("detached HEAD; pass --%s", flag)
	}
	return branch, err
}

// resolveBranchOrBacklog resolves the branch a command scopes to when it degrades
// gracefully instead of erroring on an unresolvable HEAD: a provided value — the
// flag was explicitly passed, empty included — is validated and returned;
// otherwise the current branch is resolved, and a detached HEAD with no
// resolvable branch reports backlog=true — the empty-branch view — rather than
// an error.
func resolveBranchOrBacklog(ctx context.Context, s *store.Store, value string, provided bool) (branch model.Branch, backlog bool, err error) {
	if provided {
		if err := s.Git.CheckRefFormat(ctx, value); err != nil {
			return "", false, &UsageError{Err: err}
		}
		return model.Branch(value), false, nil
	}
	branch, err = s.Git.CurrentBranch(ctx)
	if errors.Is(err, gitcmd.ErrDetachedHead) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	return branch, false, nil
}

// deriveRemote resolves the remote a best-effort sync or install targets when
// none is named: the sole cc-notes-wired remote when exactly one is wired, else
// the default remote. WiredRemotes failures propagate.
func deriveRemote(ctx context.Context, g gitcmd.Git) (string, error) {
	wired, err := store.WiredRemotes(ctx, g)
	if err != nil {
		return "", err
	}
	if len(wired) == 1 {
		return wired[0], nil
	}
	return defaultRemote, nil
}

func recordsConfig(s *store.Store) string {
	if _, bound := s.Binding(); !bound {
		return ".git/config"
	}
	return filepath.Join(s.RecordsCommonDir(), "config")
}

// autoInstall best-effort wires the derived remote's refspecs into the
// store's records repository before a write: a repository without the remote
// is left alone, any other failure is loud. Config lines it actually added are
// announced once on stderr — including the push.default override when the HEAD
// push refspec is new — so the silent first mutating command never changes git
// push behavior invisibly.
func autoInstall(ctx context.Context, cmd *cobra.Command, s *store.Store) error {
	remote, err := deriveRemote(ctx, s.RecordsGit)
	if err != nil {
		return err
	}
	report, err := installRecords(ctx, s, remote)
	switch {
	case errors.Is(err, ccsync.ErrRemoteNotFound):
		return nil
	case err != nil:
		return err
	case len(report.Added) == 0 && len(report.Removed) == 0 && len(report.IncludeRemoved) == 0:
		return nil
	}
	stderr := cmd.ErrOrStderr()
	if len(report.Added) > 0 {
		if _, err := fmt.Fprintf(stderr, "cc-notes: installed refspecs in %s for %q: %s\n",
			recordsConfig(s), remote, strings.Join(report.Added, "; ")); err != nil {
			return err
		}
	}
	if len(report.Removed) > 0 {
		if _, err := fmt.Fprintf(stderr, "cc-notes: removed pre-fix fetch refspecs a plain \"git fetch --prune\" would use to delete unsynced refs: %s\n",
			strings.Join(report.Removed, "; ")); err != nil {
			return err
		}
	}
	if len(report.IncludeRemoved) > 0 {
		if _, err := fmt.Fprintf(stderr, "cc-notes: removed negotiation includes that made partial-clone lazy fetches fail, now negotiationRestrict: %s\n",
			strings.Join(report.IncludeRemoved, "; ")); err != nil {
			return err
		}
	}
	if report.HeadPushAdded {
		if _, err := fmt.Fprintf(stderr, "cc-notes: note: \"git push\" now pushes the current branch to its same-named remote branch (remote.%s.push overrides push.default)\n",
			remote); err != nil {
			return err
		}
	}
	return nil
}

// installRecords installs remote's records refspecs through the store's
// records handle, then rechecks the binding, so config written into a
// context bound meanwhile fails naming that config.
func installRecords(ctx context.Context, s *store.Store, remote string) (ccsync.InstallReport, error) {
	report, err := ccsync.Install(ctx, s.RecordsGit, remote)
	if err != nil {
		return ccsync.InstallReport{}, err
	}
	if err := s.CheckRecords(); err != nil {
		return ccsync.InstallReport{}, fmt.Errorf("installed refspecs in %s: %w", recordsConfig(s), err)
	}
	return report, nil
}

// dirExists reports whether path is an existing directory.
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
