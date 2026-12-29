package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/store"
)

func TestDeriveRemote(t *testing.T) {
	track := func(name string) string { return "+refs/cc-notes/*:refs/cc-notes-sync/" + name + "/*" }
	for _, tc := range []struct {
		name string
		wire [][2]string
		want string
	}{
		{"zero wired falls back to origin", [][2]string{{"origin", "+refs/heads/*:refs/remotes/origin/*"}}, "origin"},
		{"sole non-origin wins", [][2]string{{"upstream", track("upstream")}}, "upstream"},
		{"two wired fall back to origin", [][2]string{{"origin", track("origin")}, {"upstream", track("upstream")}}, "origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gittest.InitRepo(t)
			for _, w := range tc.wire {
				gittest.Git(t, dir, "config", "--add", "remote."+w[0]+".fetch", w[1])
			}
			got, err := deriveRemote(t.Context(), gitcmd.Git{Dir: dir})
			if err != nil {
				t.Fatalf("deriveRemote: %v", err)
			}
			if got != tc.want {
				t.Fatalf("deriveRemote() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOpenRawStoreRetainedRepoFlag(t *testing.T) {
	served := gittest.InitRepo(t)
	other := gittest.InitRepo(t)
	gittest.Git(t, served, "commit", "-q", "--allow-empty", "-m", "seed")
	gittest.Git(t, other, "commit", "-q", "--allow-empty", "-m", "seed")
	t.Chdir(served)

	link := filepath.Join(t.TempDir(), "served-link")
	if err := os.Symlink(served, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	r, err := store.Retain(t.Context(), served)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	baseline, err := r.Store(t.Context())
	if err != nil {
		t.Fatalf("baseline Store: %v", err)
	}
	t.Cleanup(func() { _ = baseline.Close() })

	newCmd := func(t *testing.T, repo string) *cobra.Command {
		t.Helper()
		ctx, scope := store.WithScope(store.WithRetained(t.Context(), r))
		t.Cleanup(func() { _ = scope.Close() })
		cmd := &cobra.Command{Use: "test"}
		cmd.Flags().String("repo", "", "")
		if repo != "" {
			if err := cmd.Flags().Set("repo", repo); err != nil {
				t.Fatalf("set --repo: %v", err)
			}
		}
		cmd.SetContext(ctx)
		return cmd
	}

	for _, tc := range []struct {
		name         string
		repo         string
		wantRetained bool
		wantDir      string
	}{
		{"empty repo reuses retained", "", true, served},
		{"exact served dir reuses retained", served, true, served},
		{"unclean served dir reuses retained", served + string(filepath.Separator) + ".", true, served},
		{"relative served dir reuses retained", ".", true, served},
		{"symlink to served dir reuses retained", link, true, served},
		{"different repo opens its own", other, false, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := openRawStore(newCmd(t, tc.repo))
			if err != nil {
				t.Fatalf("openRawStore: %v", err)
			}
			if got := s.Repo == baseline.Repo; got != tc.wantRetained {
				t.Fatalf("reused retained store = %t, want %t", got, tc.wantRetained)
			}
			gotInfo, err := os.Stat(s.GitDir())
			if err != nil {
				t.Fatalf("stat got git dir: %v", err)
			}
			wantGitDir, _ := gittest.Dirs(t, tc.wantDir)
			wantInfo, err := os.Stat(wantGitDir)
			if err != nil {
				t.Fatalf("stat want git dir: %v", err)
			}
			if !os.SameFile(gotInfo, wantInfo) {
				t.Fatalf("opened git dir %s, want %s", s.GitDir(), wantGitDir)
			}
		})
	}

	t.Run("nonexistent repo fails with usage error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		_, err := openRawStore(newCmd(t, missing))
		var usage *UsageError
		if !errors.As(err, &usage) {
			t.Fatalf("openRawStore(%q) err = %v, want *UsageError", missing, err)
		}
	})
}
