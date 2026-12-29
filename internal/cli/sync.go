package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/ccnhome"
	"github.com/yasyf/cc-notes/internal/gitcmd"
	ccsync "github.com/yasyf/cc-notes/internal/sync"
	"github.com/yasyf/cc-notes/internal/version"
	"github.com/yasyf/cc-notes/model"
	"github.com/yasyf/cc-notes/notes"
)

// postMergeHook is the body cc-notes init --hook writes to the repository's
// post-merge hook: reconcile the merged branch's open tasks into the current
// branch after every git merge that updates the worktree.
const postMergeHook = "#!/bin/sh\nexec cc-notes reconcile\n"

func newInitCmd() *cobra.Command {
	var remote string
	var hook bool
	var ci bool
	var noCI bool
	var harness string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up cc-notes in this repository",
		Long: "Set up cc-notes in this repository. Installs the refs/cc-notes/* fetch and\n" +
			"push refspecs, then does everything the repo is ready for. On macOS, run\n" +
			"`cc-notes service install` first; init provisions through that already-installed\n" +
			"service but never installs or upgrades it.\n\n" +
			"  - With --harness=auto (the default), wires Claude Code when .claude/ exists\n" +
			"    (.claude/settings.json + `capt-hook pack add`) and Cursor when .cursor/\n" +
			"    exists (.cursor/mcp.json). Pass --harness claude, cursor, or both to\n" +
			"    wire a harness explicitly without requiring its directory first.\n" +
			"  - When a .github/ directory exists, installs a GitHub Actions workflow that\n" +
			"    reconciles merged tasks onto the default branch on every push. Pass\n" +
			"    --no-ci to skip it, or --ci to force it without a .github/ directory.\n" +
			"--hook also installs a git post-merge hook that runs `cc-notes reconcile`\n" +
			"after every merge. The hook is git-only: it does NOT fire under jj, a\n" +
			"rebase, or a server-side squash merge. Treat it as a git-only convenience —\n" +
			"prefer the CI workflow.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if ci && noCI {
				return &UsageError{Err: errors.New("--ci and --no-ci are mutually exclusive")}
			}
			switch harness {
			case "auto", "claude", "cursor", "both":
			default:
				return &UsageError{Err: fmt.Errorf("invalid --harness %q: want auto, claude, cursor, or both", harness)}
			}
			s, err := openRawStore(cmd)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if err := s.Reindex(ctx); err != nil {
				return err
			}
			if _, err := installRecords(ctx, s, remote, true); err != nil {
				return err
			}
			root, err := s.Git.Root(ctx)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintf(out, "initialized: refs/cc-notes/* refspecs installed for %s\n", remote); err != nil {
				return err
			}
			wireClaude := harness == "claude" || harness == "both" || (harness == "auto" && dirExists(filepath.Join(root, ".claude")))
			wireCursor := harness == "cursor" || harness == "both" || (harness == "auto" && dirExists(filepath.Join(root, ".cursor")))
			if wireClaude {
				if err := registerPlugin(repoSettingsPath(root)); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(out, "registered: cc-notes plugin in .claude/settings.json"); err != nil {
					return err
				}
			}
			if wireCursor {
				if err := registerCursorPlugin(repoCursorMCPPath(root)); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(out, "registered: cc-notes MCP server in .cursor/mcp.json"); err != nil {
					return err
				}
			}
			if ci || (!noCI && dirExists(filepath.Join(root, ".github"))) {
				if err := installWorkflows(cmd, filepath.Join(root, ".github", "workflows")); err != nil {
					return err
				}
			}
			if hook {
				path, err := installPostMergeHook(cmd, s.Git)
				if err != nil {
					return err
				}
				if _, err := fmt.Fprintf(out, "installed: post-merge hook at %s\n", path); err != nil {
					return err
				}
			}
			// Recording the per-user registry writes outside the repository, so it
			// runs with the other out-of-repo step rather than ahead of the
			// local-only ones: an unwritable ~/.cc-notes must not cost the caller
			// the refspecs, plugin registration, CI workflow, or post-merge hook.
			if _, err := ccnhome.RecordWorktree(s.CommonDir(), root); err != nil {
				return err
			}
			if err := provisionRepository(ctx, root); err != nil {
				return err
			}
			// The capt-hook calls shell out to uvx over the network, so they run
			// last: a failure here never blocks the local-only refspecs, plugin
			// registration, CI workflow, or post-merge hook above.
			// `skills install` enables captain-hook@captain-hook (the dispatcher);
			// `pack add` registers the cc-notes pack it dispatches — without the
			// former the pack is installed but dormant. Each step is independently
			// best-effort, so one uvx failure never suppresses the other.
			if wireClaude {
				if err := enableCaptHook(cmd, root); err != nil {
					return err
				}
			}
			return nil
		},
	}
	flags := cmd.Flags()
	bindRemote(flags, &remote, defaultRemote, "wire")
	flags.StringVar(&harness, "harness", "auto", "agent harness to wire: auto, claude, cursor, or both")
	flags.BoolVar(&ci, "ci", false, "force-install the reconcile GitHub Actions workflow even without a .github/ directory")
	flags.BoolVar(&noCI, "no-ci", false, "skip the reconcile GitHub Actions workflow even when a .github/ directory exists")
	flags.BoolVar(&hook, "hook", false, "also install a git post-merge hook running `cc-notes reconcile` (git-only; skipped by jj/rebase/server-side squash)")
	return cmd
}

// installPostMergeHook writes an executable post-merge hook invoking
// cc-notes reconcile and returns its path. An existing post-merge hook is a
// UsageError rather than a clobber.
func installPostMergeHook(cmd *cobra.Command, g gitcmd.Git) (string, error) {
	dir, err := g.HooksDir(cmd.Context())
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "post-merge")
	if _, err := os.Stat(path); err == nil {
		return "", &UsageError{Err: fmt.Errorf("post-merge hook already exists at %s", path)}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat post-merge hook: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create hooks dir: %w", err)
	}
	//nolint:gosec // G306: a git post-merge hook must be executable (0o755) to run.
	if err := os.WriteFile(path, []byte(postMergeHook), 0o755); err != nil {
		return "", fmt.Errorf("write post-merge hook: %w", err)
	}
	return path, nil
}

func newSyncCmd() *cobra.Command {
	var remote string
	var jsonOut bool
	var full bool
	var prefix string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Converge refs/cc-notes/* with a remote and push",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, err := openClient(cmd)
			if err != nil {
				return err
			}
			report, syncErr := c.Sync(ccsync.WithSlowPhases(ctx, cmd.ErrOrStderr()), notes.SyncOptions{Remote: remote, Full: full, Prefix: prefix})
			// A failed sync can still have done real work — e.g. a held
			// upload after every other ref pushed — so the report prints
			// before the error propagates to a non-zero exit. A run that
			// never completed a round has nothing to report.
			if syncErr != nil && report.Rounds == 0 {
				return syncErr
			}
			out := cmd.OutOrStdout()
			if jsonOut {
				if perr := printJSON(out, syncDTO{
					Created:       report.Created,
					FastForwarded: report.FastForwarded,
					Merged:        report.Merged,
					Pushed:        report.Pushed,
					Uploaded:      report.Uploaded,
					Withheld:      report.Withheld,
					Defaulted:     defaultedDTOs(report.Defaulted),
					Held:          report.Held,
					Deferred:      report.Deferred,
					Restored:      report.Restored,
					Rounds:        report.Rounds,
					Queued:        queuedDTOs(report.Queued),
				}); perr != nil {
					return perr
				}
				return syncErr
			}
			for _, line := range []struct {
				verb  string
				count int
			}{
				{"restored (deleted or rewound outside cc-notes)", report.Restored},
				{"created", report.Created},
				{"fast-forwarded", report.FastForwarded},
				{"merged", report.Merged},
				{"pushed", report.Pushed},
				{"uploaded", report.Uploaded},
				{"withheld (local)", report.Withheld},
				{"held (attachment upload failed)", report.Held},
				{"deferred (objects unavailable)", report.Deferred},
			} {
				if line.count == 0 {
					continue
				}
				if _, perr := fmt.Fprintf(out, "%s: %d\n", line.verb, line.count); perr != nil {
					return perr
				}
			}
			for _, one := range report.Defaulted {
				if _, perr := fmt.Fprintf(out, "kept local by default: %s %s, %s; publish it with `ccn local unmark %s`\n", one.Kind, shortID(one.ID), one.Reason, shortID(one.ID)); perr != nil {
					return perr
				}
			}
			for _, queued := range report.Queued {
				if _, perr := fmt.Fprintf(out, "queued: another sync of %s is running, held %s; it syncs again for this run before it exits\n", queued.Remote, queued.Holder); perr != nil {
					return perr
				}
			}
			if report.Rounds == 0 {
				return syncErr
			}
			if _, perr := fmt.Fprintf(out, "rounds: %d\n", report.Rounds); perr != nil {
				return perr
			}
			return syncErr
		},
	}
	flags := cmd.Flags()
	bindRemote(flags, &remote, "", "sync with")
	bindJSON(flags, &jsonOut)
	flags.BoolVar(&full, "full", false, "force a whole-namespace reconcile scan")
	flags.StringVar(&prefix, "prefix", "", "converge only the refs under this refs/cc-notes/ prefix, such as one ledger's ref")
	return cmd
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the cc-notes version",
		Args:  exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), version.String())
			return err
		},
	}
}

// syncDTO fixes the JSON field order for a sync report.
type syncDTO struct {
	Created       int            `json:"created"`
	FastForwarded int            `json:"fast_forwarded"`
	Merged        int            `json:"merged"`
	Pushed        int            `json:"pushed"`
	Uploaded      int            `json:"uploaded"`
	Withheld      int            `json:"withheld"`
	Defaulted     []defaultedDTO `json:"defaulted,omitempty"`
	Held          int            `json:"held"`
	Deferred      int            `json:"deferred"`
	Restored      int            `json:"restored"`
	Rounds        int            `json:"rounds"`
	Queued        []queuedDTO    `json:"queued,omitempty"`
}

type queuedDTO struct {
	Remote string `json:"remote"`
	Holder string `json:"holder"`
}

func queuedDTOs(queued []notes.QueuedSync) []queuedDTO {
	dtos := make([]queuedDTO, len(queued))
	for i, q := range queued {
		dtos[i] = queuedDTO{Remote: q.Remote, Holder: q.Holder}
	}
	return dtos
}

type defaultedDTO struct {
	Kind   model.Kind `json:"kind"`
	ID     string     `json:"id"`
	Reason string     `json:"reason"`
}

func defaultedDTOs(entities []notes.WithheldEntity) []defaultedDTO {
	dtos := make([]defaultedDTO, len(entities))
	for i, e := range entities {
		dtos[i] = defaultedDTO{Kind: e.Kind, ID: string(e.ID), Reason: e.Reason}
	}
	return dtos
}
