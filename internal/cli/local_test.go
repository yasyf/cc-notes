package cli_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/visibility"
	"github.com/yasyf/cc-notes/model"
)

func keptLocalNotice(id string) string {
	return fmt.Sprintf("cc-notes: kept local by default: log %s, attachment trace.log matches *.log; no other clone can read it until you publish it with `ccn local unmark %s`\n", id[:7], id[:7])
}

// TestWriteAnnouncesDefaultLocal pins that a write a local default keeps on this
// clone says so once on stderr, while a plain, --sync, or --local write says
// nothing: only the default is a surprise to the writer.
func TestWriteAnnouncesDefaultLocal(t *testing.T) {
	dir := initRepo(t)
	seed, _ := writeAttachable(t, "seed.txt", []byte("seed"))
	mustRun(t, dir, "note", "add", "Seed", "--attach", seed)
	raw, _ := writeAttachable(t, "trace.log", []byte("raw capture"))
	plain, _ := writeAttachable(t, "excerpt.txt", []byte("excerpt"))

	for _, tc := range []struct {
		name   string
		args   []string
		notice bool
	}{
		{"default glob", []string{"--entry", "first", "--attach", raw}, true},
		{"plain attachment", []string{"--attach", plain}, false},
		{"synced", []string{"--attach", raw, "--sync"}, false},
		{"explicit local", []string{"--attach", raw, "--local"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, err := runCLI(t, dir, append([]string{"log", "add", tc.name, "--json"}, tc.args...)...)
			if err != nil {
				t.Fatalf("log add: %v (stderr %q)", err, stderr)
			}
			want := ""
			if tc.notice {
				want = keptLocalNotice(mustJSON[logJSON](t, stdout).ID)
			}
			if stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

// TestAppendAnnouncesDefaultLocal pins that an append whose attachment brings
// an unpublished entity under a local default announces it.
func TestAppendAnnouncesDefaultLocal(t *testing.T) {
	dir := initRepo(t)
	seed, _ := writeAttachable(t, "seed.txt", []byte("seed"))
	mustRun(t, dir, "note", "add", "Seed", "--attach", seed)
	added := mustJSON[logJSON](t, mustRun(t, dir, "log", "add", "Evidence", "--json"))
	raw, _ := writeAttachable(t, "trace.log", []byte("raw capture"))

	_, stderr, err := runCLI(t, dir, "log", "append", added.ID, "--attach", raw)
	if err != nil {
		t.Fatalf("log append: %v (stderr %q)", err, stderr)
	}
	if want := keptLocalNotice(added.ID); stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func withFakePublicAPI(t *testing.T) {
	t.Helper()
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_CONFIG_DIR", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
	}))
	t.Cleanup(srv.Close)
	prev := visibility.GitHubAPIBase
	visibility.GitHubAPIBase = srv.URL
	t.Cleanup(func() { visibility.GitHubAPIBase = prev })
}

func wireSSHRedirect(t *testing.T, dir, bare string) {
	t.Helper()
	script := filepath.Join(t.TempDir(), "ssh-redirect.sh")
	body := fmt.Sprintf("#!/bin/sh\ncmd=\"\"\nfor arg in \"$@\"; do cmd=\"$arg\"; done\ncase \"$cmd\" in\n  git-upload-pack*|*\"git upload-pack\"*) exec git upload-pack %q ;;\n  git-receive-pack*|*\"git receive-pack\"*) exec git receive-pack %q ;;\n  *) exit 1 ;;\nesac\n", bare, bare)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write ssh redirect: %v", err)
	}
	gittest.Git(t, dir, "config", "core.sshCommand", "'"+script+"'")
}

func TestPublicRemoteAnswerCLIContract(t *testing.T) {
	withFakePublicAPI(t)
	bare := gittest.InitBare(t)
	dir := initRepo(t)
	commitFile(t, dir, "seed.go", "package main\n")
	gittest.Git(t, dir, "remote", "add", "origin", "git@github.com:org/public-repo.git")
	wireSSHRedirect(t, dir, bare)
	mustRun(t, dir, "init", "--no-ci")

	ansOut, ansErr, err := runCLI(t, dir, "answer", "add", "Use Redis?", "--body", "Yes", "--json")
	if err != nil {
		t.Fatalf("answer add: %v (stderr %q)", err, ansErr)
	}
	if ansErr != "" {
		t.Fatalf("answer add stderr = %q, want empty (no kept-local notice)", ansErr)
	}
	ans := mustJSON[answerSummaryJSON](t, ansOut)
	note := mustJSON[noteJSON](t, mustRun(t, dir, "note", "add", "Public note", "--json"))
	brief := mustJSON[noteJSON](t, mustRun(t, dir, "note", "add", "Brief", "--label", "lane-brief", "--json"))

	type localRow struct {
		ID       string     `json:"id"`
		Kind     model.Kind `json:"kind"`
		Reason   string     `json:"reason"`
		Secluded bool       `json:"secluded"`
	}
	listed := mustJSON[[]localRow](t, mustRun(t, dir, "local", "list", "--json"))
	var sawAns, sawBrief bool
	for _, row := range listed {
		if row.ID == ans.ID {
			sawAns = true
			if row.Reason != "public remote origin" || !row.Secluded {
				t.Fatalf("local list answer row = %+v, want Reason=%q Secluded=true", row, "public remote origin")
			}
		}
		if row.ID == brief.ID {
			sawBrief = true
		}
	}
	if !sawAns || !sawBrief {
		t.Fatalf("local list = %+v, want both answer %s and brief %s", listed, ans.ID, brief.ID)
	}

	type syncOut struct {
		Pushed    int `json:"pushed"`
		Withheld  int `json:"withheld"`
		Defaulted []struct {
			Kind   model.Kind `json:"kind"`
			ID     string     `json:"id"`
			Reason string     `json:"reason"`
		} `json:"defaulted"`
	}
	rep := mustJSON[syncOut](t, mustRun(t, dir, "sync", "--json"))
	if rep.Withheld != 2 || rep.Pushed != 1 {
		t.Fatalf("sync report = %+v, want Pushed=1 Withheld=2", rep)
	}
	if len(rep.Defaulted) != 1 || rep.Defaulted[0].ID != brief.ID {
		t.Fatalf("sync defaulted = %+v, want only brief %s (answer omitted)", rep.Defaulted, brief.ID)
	}

	plainSync := mustRun(t, dir, "sync")
	if !strings.Contains(plainSync, "withheld (local): 2\n") {
		t.Fatalf("plain sync output missing withheld count:\n%s", plainSync)
	}
	if strings.Contains(plainSync, ans.ID[:7]) {
		t.Fatalf("plain sync printed per-answer default notice:\n%s", plainSync)
	}
	if !strings.Contains(plainSync, brief.ID[:7]) {
		t.Fatalf("plain sync omitted brief default notice:\n%s", plainSync)
	}

	ansRef := refs.For(model.KindAnswer, model.EntityID(ans.ID))
	noteRef := refs.For(model.KindNote, model.EntityID(note.ID))
	if gittest.Git(t, bare, "for-each-ref", ansRef) != "" {
		t.Fatalf("sync pushed answer %s to public remote", ansRef)
	}
	if gittest.Git(t, bare, "for-each-ref", noteRef) == "" {
		t.Fatalf("sync did not push note %s", noteRef)
	}

	gittest.Git(t, dir, "push", "-q", "origin")
	if gittest.Git(t, bare, "for-each-ref", ansRef) != "" {
		t.Fatalf("plain git push pushed answer %s to public remote", ansRef)
	}

	mustRun(t, dir, "local", "unmark", ans.ID)
	mustRun(t, dir, "sync")
	if gittest.Git(t, bare, "for-each-ref", ansRef) == "" {
		t.Fatalf("unmarked answer %s did not push on sync", ansRef)
	}
}

func TestInitReconcilesPreExistingAnswersOnPublicRemote(t *testing.T) {
	withFakePublicAPI(t)
	bare := gittest.InitBare(t)
	dir := initRepo(t)
	commitFile(t, dir, "seed.go", "package main\n")
	ans := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "Before init?", "--body", "Local", "--json"))

	gittest.Git(t, dir, "remote", "add", "origin", "git@github.com:org/public-repo.git")
	wireSSHRedirect(t, dir, bare)
	mustRun(t, dir, "init", "--no-ci")

	gittest.Git(t, dir, "push", "-q", "origin")
	ansRef := refs.For(model.KindAnswer, model.EntityID(ans.ID))
	if gittest.Git(t, bare, "for-each-ref", ansRef) != "" {
		t.Fatalf("plain git push after init published pre-existing answer %s to public remote", ansRef)
	}
}

func TestUnknownVisibilityAnswerCLIAnnouncesNotice(t *testing.T) {
	bare := gittest.InitBare(t)
	dir := initRepo(t)
	commitFile(t, dir, "seed.go", "package main\n")
	gittest.Git(t, dir, "remote", "add", "origin", "git@github-work:org/private-repo.git")
	wireSSHRedirect(t, dir, bare)
	mustRun(t, dir, "init", "--no-ci")

	ansOut, ansErr, err := runCLI(t, dir, "answer", "add", "Use Redis?", "--body", "Yes", "--json")
	if err != nil {
		t.Fatalf("answer add: %v (stderr %q)", err, ansErr)
	}
	ans := mustJSON[answerSummaryJSON](t, ansOut)
	wantStderr := fmt.Sprintf("cc-notes: kept local by default: answer %s, remote origin visibility unknown; no other clone can read it until you publish it with `ccn local unmark %s`\n", ans.ID[:7], ans.ID[:7])
	if ansErr != wantStderr {
		t.Fatalf("answer add stderr = %q, want %q", ansErr, wantStderr)
	}

	type syncOut struct {
		Pushed    int `json:"pushed"`
		Withheld  int `json:"withheld"`
		Defaulted []struct {
			Kind   model.Kind `json:"kind"`
			ID     string     `json:"id"`
			Reason string     `json:"reason"`
		} `json:"defaulted"`
	}
	rep := mustJSON[syncOut](t, mustRun(t, dir, "sync", "--json"))
	if rep.Withheld != 1 || rep.Pushed != 0 {
		t.Fatalf("sync report = %+v, want Pushed=0 Withheld=1", rep)
	}
	if len(rep.Defaulted) != 1 || rep.Defaulted[0].ID != ans.ID || rep.Defaulted[0].Kind != model.KindAnswer || rep.Defaulted[0].Reason != "remote origin visibility unknown" {
		t.Fatalf("sync defaulted = %+v, want answer %s with remote origin visibility unknown", rep.Defaulted, ans.ID)
	}

	plainSync := mustRun(t, dir, "sync")
	wantSyncLine := fmt.Sprintf("kept local by default: answer %s, remote origin visibility unknown; publish it with `ccn local unmark %s`\n", ans.ID[:7], ans.ID[:7])
	if !strings.Contains(plainSync, wantSyncLine) {
		t.Fatalf("plain sync output missing unknown-visibility notice %q:\n%s", wantSyncLine, plainSync)
	}
}
