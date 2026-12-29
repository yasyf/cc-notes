package sync_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/store"
	ccsync "github.com/yasyf/cc-notes/internal/sync"
	"github.com/yasyf/cc-notes/internal/visibility"
	"github.com/yasyf/cc-notes/model"
)

func remoteHas(t *testing.T, bare, ref string) bool {
	t.Helper()
	return gittest.Git(t, bare, "for-each-ref", ref) != ""
}

func TestLocalEntitiesStayOffTheRemote(t *testing.T) {
	bare := gittest.InitBare(t)
	a := clone(t, bare, "Alice", "alice@example.com")
	gittest.Git(t, a.Git.Dir, "commit", "-q", "--allow-empty", "-m", "init")
	if _, err := ccsync.Install(t.Context(), a.Git, "origin"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	public := refs.For(model.KindNote, createNote(t, a, "public").ID)
	labelled := refs.For(model.KindNote, createNote(t, a, "brief").ID)
	appendOps(t, a, labelled, model.AddTag{Tag: "lane-brief"})
	task := refs.For(model.KindTask, createTask(t, a, "private task", "main").ID)
	appendOps(t, a, task, model.AddLabel{Label: store.LocalLabel})

	gittest.Git(t, a.Git.Dir, "push", "-q", "origin")
	if !remoteHas(t, bare, public) || remoteHas(t, bare, labelled) || remoteHas(t, bare, task) {
		t.Fatalf("plain push published a local entity or withheld the public one")
	}

	report := sync(t, a)
	if report.Withheld != 2 {
		t.Errorf("Withheld = %d, want 2", report.Withheld)
	}
	if remoteHas(t, bare, labelled) || remoteHas(t, bare, task) {
		t.Fatalf("sync published a local entity")
	}

	appendOps(t, a, labelled, model.AddTag{Tag: store.SyncedLabel})
	sync(t, a)
	if !remoteHas(t, bare, labelled) {
		t.Errorf("synced label did not publish %s", labelled)
	}
	if remoteHas(t, bare, task) {
		t.Errorf("sync published local task %s", task)
	}
}

func TestWithheldCountsLiveRefsInScope(t *testing.T) {
	bare := gittest.InitBare(t)
	a := clone(t, bare, "Alice", "alice@example.com")
	gittest.Git(t, a.Git.Dir, "commit", "-q", "--allow-empty", "-m", "init")
	if _, err := ccsync.Install(t.Context(), a.Git, "origin"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	appendOps(t, a, refs.For(model.KindNote, createNote(t, a, "brief").ID), model.AddTag{Tag: "lane-brief"})
	chosen := refs.For(model.KindNote, createNote(t, a, "chosen").ID)
	appendOps(t, a, chosen, model.AddTag{Tag: store.LocalLabel})
	gone := refs.For(model.KindNote, "0123456789012345678901234567890123456789")
	if err := a.Seclude(t.Context(), []string{gone}, nil); err != nil {
		t.Fatalf("Seclude: %v", err)
	}

	report := sync(t, a)
	if report.Withheld != 2 {
		t.Errorf("Withheld = %d, want the 2 live local refs, not the entry naming no ref", report.Withheld)
	}

	scoped, err := ccsync.Prefixed(t.Context(), a, "origin", false, chosen)
	if err != nil {
		t.Fatalf("Prefixed: %v", err)
	}
	if scoped.Withheld != 1 {
		t.Errorf("scoped sync withheld %d, want only its own ref", scoped.Withheld)
	}
}

func TestPublishedEntityRefusesLocalAttachment(t *testing.T) {
	bare := gittest.InitBare(t)
	a := clone(t, bare, "Alice", "alice@example.com")
	gittest.Git(t, a.Git.Dir, "commit", "-q", "--allow-empty", "-m", "init")
	if _, err := ccsync.Install(t.Context(), a.Git, "origin"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	ref := refs.For(model.KindNote, createNote(t, a, "published").ID)
	sync(t, a)
	raw := model.AddAttachment{Name: "run.log", OID: "e3b1c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", Size: 1}

	_, err := a.Append(t.Context(), ref, []model.Op{raw})
	if refusal := (*store.LocalAttachmentError)(nil); !errors.As(err, &refusal) {
		t.Fatalf("Append raw log to published note: err = %v, want LocalAttachmentError", err)
	}
	appendOps(t, a, ref, model.AddTag{Tag: store.SyncedLabel}, raw)
}

func TestPolicyReasons(t *testing.T) {
	policy := store.DefaultLocalPolicy
	cases := []struct {
		name string
		meta model.Meta
		want string
	}{
		{"plain", model.Meta{}, ""},
		{"local beats synced", model.Meta{Labels: []string{store.LocalLabel, store.SyncedLabel}}, "label local"},
		{"synced beats defaults", model.Meta{Labels: []string{store.SyncedLabel, "lane-brief"}}, ""},
		{"default label", model.Meta{Labels: []string{"raw-capture"}}, "label raw-capture"},
		{"raw glob", model.Meta{Attachments: []model.Attachment{{Name: "build.log", Size: 1}}}, "attachment build.log matches *.log"},
		{"too large", model.Meta{Attachments: []model.Attachment{{Name: "dump.bin", Size: 11 << 20}}}, "attachment dump.bin is 11534336 bytes, over 10485760"},
		{"small evidence", model.Meta{Attachments: []model.Attachment{{Name: "evidence.md", Size: 100}}}, ""},
	}
	for _, c := range cases {
		if got := policy.Reason(c.meta); got != c.want {
			t.Errorf("%s: Reason = %q, want %q", c.name, got, c.want)
		}
	}

	if store.NoticeableDefault(store.PublicRemoteReason("origin")) {
		t.Error("NoticeableDefault(PublicRemoteReason) = true, want false")
	}
	if !store.NoticeableDefault(store.UnknownRemoteReason("origin")) {
		t.Error("NoticeableDefault(UnknownRemoteReason) = false, want true")
	}
	if !store.NoticeableDefault("label lane-brief") {
		t.Error("NoticeableDefault(label lane-brief) = false, want true")
	}
}

func createAnswer(t *testing.T, s *store.Store, title, body string, tags ...string) model.Answer {
	t.Helper()
	snap, err := s.Create(t.Context(), []model.Op{model.CreateAnswer{Nonce: model.NewNonce(), Title: title, Body: body, Tags: tags}})
	if err != nil {
		t.Fatalf("create answer: %v", err)
	}
	return snap.(model.Answer)
}

func withFakeVisibilityAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_CONFIG_DIR", t.TempDir())
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prev := visibility.GitHubAPIBase
	visibility.GitHubAPIBase = srv.URL
	t.Cleanup(func() { visibility.GitHubAPIBase = prev })
}

func installSSHRedirect(t *testing.T, dir string, targets map[string]string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("#!/bin/sh\ncmd=\"\"\nfor arg in \"$@\"; do cmd=\"$arg\"; done\ncase \"$cmd\" in\n")
	for pattern, bare := range targets {
		fmt.Fprintf(&b, "  *%q*) target=%q ;;\n", pattern, bare)
	}
	b.WriteString("  *) echo \"unmapped ssh command: $cmd\" >&2; exit 1 ;;\nesac\ncase \"$cmd\" in\n")
	b.WriteString("  git-upload-pack*|*\"git upload-pack\"*) exec git upload-pack \"$target\" ;;\n")
	b.WriteString("  git-receive-pack*|*\"git receive-pack\"*) exec git receive-pack \"$target\" ;;\n")
	b.WriteString("  *) echo \"unexpected ssh command: $cmd\" >&2; exit 1 ;;\nesac\n")
	script := filepath.Join(t.TempDir(), "ssh-redirect.sh")
	if err := os.WriteFile(script, []byte(b.String()), 0o755); err != nil {
		t.Fatalf("write ssh redirect: %v", err)
	}
	gittest.Git(t, dir, "config", "core.sshCommand", "'"+script+"'")
}

func cloneWithSSHRemote(t *testing.T, bare, remoteURL string) *store.Store {
	t.Helper()
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	gittest.Git(t, dir, "remote", "add", "origin", remoteURL)
	gittest.Git(t, dir, "config", "user.name", "Alice")
	gittest.Git(t, dir, "config", "user.email", "alice@example.com")
	installSSHRedirect(t, dir, map[string]string{remotePath(remoteURL): bare})
	gittest.InitializeEmpty(t, dir)
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open(%s): %v", dir, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := ccsync.Install(t.Context(), s.RecordsGit, "origin"); err != nil {
		t.Fatalf("Install: %v", err)
	}
	return s
}

func remotePath(rawURL string) string {
	_, rest, _ := strings.Cut(rawURL, ":")
	return rest
}

func TestPublicRemoteKeepsAnswersLocal(t *testing.T) {
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/org/public-repo" {
			_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@github.com:org/public-repo.git")

	noteRef := refs.For(model.KindNote, createNote(t, s, "public note").ID)
	taskRef := refs.For(model.KindTask, createTask(t, s, "public task", "main").ID)
	answerRef := refs.For(model.KindAnswer, createAnswer(t, s, "Keep local?", "Yes").ID)
	optedInRef := refs.For(model.KindAnswer, createAnswer(t, s, "Share this?", "Yes", store.SyncedLabel).ID)

	gittest.Git(t, s.Git.Dir, "push", "-q", "origin")
	if !remoteHas(t, bare, noteRef) || !remoteHas(t, bare, taskRef) || !remoteHas(t, bare, optedInRef) {
		t.Fatalf("plain push missed note/task/synced answer")
	}
	if remoteHas(t, bare, answerRef) {
		t.Fatalf("plain push published answer %s to public remote", answerRef)
	}

	report := sync(t, s)
	if report.Withheld != 1 {
		t.Errorf("Withheld = %d, want 1", report.Withheld)
	}
	if remoteHas(t, bare, answerRef) {
		t.Fatalf("sync published answer %s to public remote", answerRef)
	}

	appendOps(t, s, answerRef, model.AddTag{Tag: store.SyncedLabel})
	report = sync(t, s)
	if report.Withheld != 0 || !remoteHas(t, bare, answerRef) {
		t.Fatalf("synced opt-in failed: report=%+v remoteHas=%v", report, remoteHas(t, bare, answerRef))
	}

	publishedTip := gittest.Git(t, bare, "rev-parse", answerRef)
	appendOps(t, s, answerRef, model.RemoveTag{Tag: store.SyncedLabel}, model.SetBody{Body: "Updated already-published"})
	report = sync(t, s)
	if report.Withheld != 1 || report.Pushed != 0 {
		t.Fatalf("already-published answer update: report=%+v, want Pushed=0 Withheld=1", report)
	}
	if got := gittest.Git(t, bare, "rev-parse", answerRef); got != publishedTip {
		t.Fatalf("sync pushed edit to already-published answer on public remote: remote=%s, want %s", got, publishedTip)
	}
	gittest.Git(t, s.Git.Dir, "push", "-q", "origin")
	if got := gittest.Git(t, bare, "rev-parse", answerRef); got != publishedTip {
		t.Fatalf("plain push pushed edit to already-published answer on public remote: remote=%s, want %s", got, publishedTip)
	}
}

func TestPrivateRemoteSyncsAnswers(t *testing.T) {
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/org/private-repo" {
			_, _ = w.Write([]byte(`{"private":true,"visibility":"private"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@github.com:org/private-repo.git")

	answerRef := refs.For(model.KindAnswer, createAnswer(t, s, "Private decision?", "Yes").ID)
	noteRef := refs.For(model.KindNote, createNote(t, s, "note").ID)

	report := sync(t, s)
	if report.Withheld != 0 || report.Pushed != 2 {
		t.Fatalf("private sync report = %+v, want Pushed=2 Withheld=0", report)
	}
	if !remoteHas(t, bare, answerRef) || !remoteHas(t, bare, noteRef) {
		t.Fatalf("private remote missing pushed refs: answer=%v note=%v", remoteHas(t, bare, answerRef), remoteHas(t, bare, noteRef))
	}
}

func TestUnknownVisibilityFailsClosedAndUnsecludesWhenPrivate(t *testing.T) {
	var confirmPrivate atomic.Bool
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/org/flaky-repo" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !confirmPrivate.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"private":true,"visibility":"private"}`))
	}))
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@github.com:org/flaky-repo.git")

	noteRef := refs.For(model.KindNote, createNote(t, s, "note").ID)
	answerRef := refs.For(model.KindAnswer, createAnswer(t, s, "Offline answer?", "Yes").ID)

	cachePath := filepath.Join(s.RecordsCommonDir(), visibility.CacheFile)
	if _, err := os.Stat(cachePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transient failure wrote cache file: stat=%v", err)
	}

	gittest.Git(t, s.Git.Dir, "push", "-q", "origin")
	if !remoteHas(t, bare, noteRef) || remoteHas(t, bare, answerRef) {
		t.Fatalf("plain push with unknown visibility: note=%v answer=%v, want true/false", remoteHas(t, bare, noteRef), remoteHas(t, bare, answerRef))
	}

	report := sync(t, s)
	if report.Withheld != 1 || remoteHas(t, bare, answerRef) {
		t.Fatalf("offline sync = %+v remoteHas=%v, want Withheld=1 remoteHas=false", report, remoteHas(t, bare, answerRef))
	}
	if _, err := os.Stat(cachePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("offline sync cached transient failure: stat=%v", err)
	}

	confirmPrivate.Store(true)
	report = sync(t, s)
	if report.Withheld != 0 || report.Pushed != 1 || !remoteHas(t, bare, answerRef) {
		t.Fatalf("recovered private sync = %+v remoteHas=%v, want Pushed=1 Withheld=0 remoteHas=true", report, remoteHas(t, bare, answerRef))
	}
	secluded, err := s.Secluded()
	if err != nil {
		t.Fatalf("Secluded: %v", err)
	}
	if secluded[answerRef] {
		t.Fatalf("answer %s remained secluded after remote confirmed private", answerRef)
	}
}

func TestNonGitHubRemoteFailsClosedForAnswers(t *testing.T) {
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@gitlab.com:org/repo.git")

	noteRef := refs.For(model.KindNote, createNote(t, s, "note").ID)
	answerRef := refs.For(model.KindAnswer, createAnswer(t, s, "GitLab answer?", "Stay local").ID)

	gittest.Git(t, s.Git.Dir, "push", "-q", "origin")
	if !remoteHas(t, bare, noteRef) || remoteHas(t, bare, answerRef) {
		t.Fatalf("plain push to non-GitHub remote: note=%v answer=%v, want true/false", remoteHas(t, bare, noteRef), remoteHas(t, bare, answerRef))
	}
	report := sync(t, s)
	if report.Withheld != 1 || remoteHas(t, bare, answerRef) {
		t.Fatalf("sync to non-GitHub remote: report=%+v remoteHas=%v, want Withheld=1 remoteHas=false", report, remoteHas(t, bare, answerRef))
	}
}

func TestDualRemotePushesPrivateWithholdsPublic(t *testing.T) {
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/priv":
			_, _ = w.Write([]byte(`{"private":true,"visibility":"private"}`))
		case "/repos/org/pub":
			_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	privBare := gittest.InitBare(t)
	pubBare := gittest.InitBare(t)
	dir := t.TempDir()
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	gittest.Git(t, dir, "remote", "add", "origin", "git@github.com:org/priv.git")
	gittest.Git(t, dir, "remote", "add", "mirror", "git@github.com:org/pub.git")
	gittest.Git(t, dir, "config", "user.name", "Alice")
	gittest.Git(t, dir, "config", "user.email", "alice@example.com")
	installSSHRedirect(t, dir, map[string]string{
		"org/priv.git": privBare,
		"org/pub.git":  pubBare,
	})
	gittest.InitializeEmpty(t, dir)
	gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	s, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := ccsync.Install(t.Context(), s.RecordsGit, "origin"); err != nil {
		t.Fatalf("Install origin: %v", err)
	}
	if _, err := ccsync.Install(t.Context(), s.RecordsGit, "mirror"); err != nil {
		t.Fatalf("Install mirror: %v", err)
	}

	answerRef := refs.For(model.KindAnswer, createAnswer(t, s, "Private only?", "Yes").ID)

	gittest.Git(t, dir, "push", "-q", "mirror")
	if remoteHas(t, pubBare, answerRef) {
		t.Fatalf("plain git push mirror published answer %s", answerRef)
	}

	privReport, err := ccsync.Sync(t.Context(), s, "origin", false)
	if err != nil {
		t.Fatalf("Sync origin: %v", err)
	}
	if privReport.Pushed != 1 || privReport.Withheld != 0 || !remoteHas(t, privBare, answerRef) {
		t.Fatalf("Sync origin = %+v remoteHas=%v, want Pushed=1 Withheld=0 remoteHas=true", privReport, remoteHas(t, privBare, answerRef))
	}

	pubReport, err := ccsync.Sync(t.Context(), s, "mirror", false)
	if err != nil {
		t.Fatalf("Sync mirror: %v", err)
	}
	if pubReport.Pushed != 0 || pubReport.Withheld != 1 || remoteHas(t, pubBare, answerRef) {
		t.Fatalf("Sync mirror = %+v remoteHas=%v, want Pushed=0 Withheld=1 remoteHas=false", pubReport, remoteHas(t, pubBare, answerRef))
	}
}

func TestVisibilityFlipPrivateToPublicWithholdsNewAnswers(t *testing.T) {
	var isPublic atomic.Bool
	var probes atomic.Int32
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/org/flip-pub" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		probes.Add(1)
		if isPublic.Load() {
			_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
			return
		}
		_, _ = w.Write([]byte(`{"private":true,"visibility":"private"}`))
	}))
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@github.com:org/flip-pub.git")

	firstRef := refs.For(model.KindAnswer, createAnswer(t, s, "While private?", "Yes").ID)
	report := sync(t, s)
	if report.Pushed != 1 || report.Withheld != 0 || !remoteHas(t, bare, firstRef) {
		t.Fatalf("initial private sync = %+v remoteHas=%v, want Pushed=1 Withheld=0 remoteHas=true", report, remoteHas(t, bare, firstRef))
	}
	firstTip := gittest.Git(t, bare, "rev-parse", firstRef)

	isPublic.Store(true)
	probesBeforeWrite := probes.Load()
	secondRef := refs.For(model.KindAnswer, createAnswer(t, s, "After public flip?", "No").ID)
	if got := probes.Load(); got != probesBeforeWrite {
		t.Fatalf("write path ignored cache: probes=%d, want %d", got, probesBeforeWrite)
	}

	report = sync(t, s)
	if got := probes.Load(); got != probesBeforeWrite+1 {
		t.Fatalf("sync did not refresh visibility: probes=%d, want %d", got, probesBeforeWrite+1)
	}
	if report.Pushed != 0 || report.Withheld != 1 || remoteHas(t, bare, secondRef) {
		t.Fatalf("sync after private->public flip = %+v remoteHas=%v, want Pushed=0 Withheld=1 remoteHas=false", report, remoteHas(t, bare, secondRef))
	}
	secluded, err := s.Secluded()
	if err != nil {
		t.Fatalf("Secluded: %v", err)
	}
	if !secluded[secondRef] {
		t.Fatalf("new answer %s not secluded after private->public sync", secondRef)
	}
	gittest.Git(t, s.Git.Dir, "push", "-q", "origin")
	if remoteHas(t, bare, secondRef) {
		t.Fatalf("plain push published %s after private->public sync", secondRef)
	}

	appendOps(t, s, firstRef, model.SetBody{Body: "Edit after public flip"})
	report = sync(t, s)
	if report.Pushed != 0 || report.Withheld != 2 {
		t.Fatalf("sync after editing published answer on flipped-public remote = %+v, want Pushed=0 Withheld=2", report)
	}
	if got := gittest.Git(t, bare, "rev-parse", firstRef); got != firstTip {
		t.Fatalf("edit to %s pushed after private->public flip: remote=%s, want %s", firstRef, got, firstTip)
	}
}

func TestVisibilityFlipPublicToPrivateReleasesAnswers(t *testing.T) {
	var isPrivate atomic.Bool
	var probes atomic.Int32
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/org/flip-priv" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		probes.Add(1)
		if isPrivate.Load() {
			_, _ = w.Write([]byte(`{"private":true,"visibility":"private"}`))
			return
		}
		_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
	}))
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@github.com:org/flip-priv.git")

	answerRef := refs.For(model.KindAnswer, createAnswer(t, s, "While public?", "Keep local").ID)
	report := sync(t, s)
	if report.Pushed != 0 || report.Withheld != 1 || remoteHas(t, bare, answerRef) {
		t.Fatalf("initial public sync = %+v remoteHas=%v, want Pushed=0 Withheld=1 remoteHas=false", report, remoteHas(t, bare, answerRef))
	}

	isPrivate.Store(true)
	probesBeforeSync := probes.Load()
	report = sync(t, s)
	if got := probes.Load(); got != probesBeforeSync+1 {
		t.Fatalf("sync did not refresh visibility: probes=%d, want %d", got, probesBeforeSync+1)
	}
	if report.Pushed != 1 || report.Withheld != 0 || !remoteHas(t, bare, answerRef) {
		t.Fatalf("sync after public->private flip = %+v remoteHas=%v, want Pushed=1 Withheld=0 remoteHas=true", report, remoteHas(t, bare, answerRef))
	}
	secluded, err := s.Secluded()
	if err != nil {
		t.Fatalf("Secluded: %v", err)
	}
	if secluded[answerRef] {
		t.Fatalf("answer %s stayed secluded after public->private sync", answerRef)
	}
}

func TestSyncSkipsSecludedCheckpoints(t *testing.T) {
	withFakeVisibilityAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/org/public-ckpt" {
			_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	bare := gittest.InitBare(t)
	s := cloneWithSSHRemote(t, bare, "git@github.com:org/public-ckpt.git")

	publicNote := createNote(t, s, "public note")
	publicRef := refs.For(model.KindNote, publicNote.ID)
	publicCkpt := refs.CheckpointOf(publicRef)
	gittest.Git(t, s.Git.Dir, "update-ref", publicCkpt, string(publicNote.Head))

	localNote := createNote(t, s, "local note")
	localNoteRef := refs.For(model.KindNote, localNote.ID)
	localNoteSnap := appendOps(t, s, localNoteRef, model.AddTag{Tag: store.LocalLabel})
	localNoteCkpt := refs.CheckpointOf(localNoteRef)
	gittest.Git(t, s.Git.Dir, "update-ref", localNoteCkpt, string(localNoteSnap.Meta().Head))

	localAnswer := createAnswer(t, s, "Public repo answer?", "Stay local")
	localAnswerRef := refs.For(model.KindAnswer, localAnswer.ID)
	localAnswerCkpt := refs.CheckpointOf(localAnswerRef)
	gittest.Git(t, s.Git.Dir, "update-ref", localAnswerCkpt, string(localAnswer.Head))

	report := sync(t, s)
	if report.Pushed != 1 || report.Withheld != 2 {
		t.Fatalf("sync report = %+v, want Pushed=1 Withheld=2", report)
	}
	if got := gittest.Git(t, bare, "rev-parse", publicCkpt); got != string(publicNote.Head) {
		t.Fatalf("remote %s = %s, want %s", publicCkpt, got, publicNote.Head)
	}
	if remoteHas(t, bare, localNoteCkpt) {
		t.Fatalf("sync pushed checkpoint %s for secluded note", localNoteCkpt)
	}
	if remoteHas(t, bare, localAnswerCkpt) {
		t.Fatalf("sync pushed checkpoint %s for secluded answer", localAnswerCkpt)
	}
}
