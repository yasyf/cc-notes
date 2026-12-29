package visibility_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/visibility"
)

func initTestRepo(t *testing.T) (gitcmd.Git, string) {
	t.Helper()
	dir := gittest.InitRepo(t)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_CONFIG_DIR", t.TempDir())
	_, commonDir := gittest.Dirs(t, dir)
	return gitcmd.Git{Dir: dir}, commonDir
}

func withFakeAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prev := visibility.GitHubAPIBase
	visibility.GitHubAPIBase = srv.URL
	t.Cleanup(func() { visibility.GitHubAPIBase = prev })
}

func TestIsLocal(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", false},
		{"/var/folders/xx/bare", true},
		{"../origin.git", true},
		{"./repo", true},
		{"bare.git", true},
		{"/tmp/a:b/bare", true},
		{"./a:b/bare", true},
		{"file:///tmp/bare.git", true},
		{"FILE:///tmp/bare.git", true},
		{"C:/repos/bare", true},
		{"https://github.com/org/repo.git", false},
		{"http://github.com/org/repo.git", false},
		{"ssh://git@github.com/org/repo.git", false},
		{"git://github.com/org/repo.git", false},
		{"git@github.com:org/repo.git", false},
		{"github.com:org/repo.git", false},
		{"ext::sh -c foo", false},
	}
	for _, tc := range cases {
		if got := visibility.IsLocal(tc.raw); got != tc.want {
			t.Errorf("IsLocal(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestParseGitHub(t *testing.T) {
	cases := []struct {
		raw  string
		want visibility.Repo
		ok   bool
	}{
		{"https://github.com/Org/Repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"https://github.com/org/repo", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"https://github.com/org/repo/", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"https://github.com/org/repo.git/", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"https://user:pass@github.com/org/repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"http://GITHUB.COM/org/repo.GIT", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"git://github.com/org/repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"ssh://git@github.com/org/repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"ssh://git@github.com:22/org/repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"ssh://git@ssh.github.com:443/Org/Repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"git@github.com:Org/Repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"git@github.com:org/repo", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"github.com:org/repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"git@ssh.github.com:org/repo.git", visibility.Repo{Owner: "org", Name: "repo"}, true},
		{"https://github.com/org/my.git.repo", visibility.Repo{Owner: "org", Name: "my.git.repo"}, true},
		{"https://github.com/org/repo.with.dots.git", visibility.Repo{Owner: "org", Name: "repo.with.dots"}, true},
		{"https://gitlab.com/org/repo.git", visibility.Repo{}, false},
		{"git@gitlab.com:org/repo.git", visibility.Repo{}, false},
		{"https://github.com.evil.com/org/repo.git", visibility.Repo{}, false},
		{"https://github.com/org", visibility.Repo{}, false},
		{"https://github.com/org/repo/extra", visibility.Repo{}, false},
		{"https://github.com/org/.git", visibility.Repo{}, false},
		{"https://github.com/org/..", visibility.Repo{}, false},
		{"https://github.com/org/repo?ref=main", visibility.Repo{}, false},
		{"https://github.com/org/repo#top", visibility.Repo{}, false},
		{"file:///github.com/org/repo.git", visibility.Repo{}, false},
		{"/tmp/github.com/org/repo.git", visibility.Repo{}, false},
		{"ftp://github.com/org/repo.git", visibility.Repo{}, false},
	}
	for _, tc := range cases {
		got, ok := visibility.ParseGitHub(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseGitHub(%q) = (%+v, %v), want (%+v, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestProbeRemoteLocalSkipsNetwork(t *testing.T) {
	var hits atomic.Int32
	withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	for _, tc := range []struct {
		name string
		url  func(string) string
	}{
		{"path", func(bare string) string { return bare }},
		{"file url", func(bare string) string { return "file://" + bare }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, commonDir := initTestRepo(t)
			bare := gittest.InitBare(t)
			gittest.Git(t, g.Dir, "remote", "add", "origin", tc.url(bare))

			got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
			if err != nil {
				t.Fatalf("ProbeRemote: %v", err)
			}
			if got != visibility.Private {
				t.Fatalf("state = %v, want Private", got)
			}
			if hits.Load() != 0 {
				t.Fatalf("network hits = %d, want 0", hits.Load())
			}
			if _, err := os.Stat(filepath.Join(commonDir, visibility.CacheFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cache file stat = %v, want not exist", err)
			}
		})
	}
}

func TestProbeRemoteNonGitHubFailsClosed(t *testing.T) {
	var hits atomic.Int32
	withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	g, commonDir := initTestRepo(t)
	gittest.Git(t, g.Dir, "remote", "add", "origin", "https://gitlab.com/org/repo.git")

	got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
	if err != nil {
		t.Fatalf("ProbeRemote: %v", err)
	}
	if got != visibility.Unknown {
		t.Fatalf("state = %v, want Unknown", got)
	}
	if hits.Load() != 0 {
		t.Fatalf("network hits = %d, want 0", hits.Load())
	}
	if _, err := os.Stat(filepath.Join(commonDir, visibility.CacheFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache file stat = %v, want not exist", err)
	}
}

func TestProbeRemoteGitHubStatesAndCache(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   visibility.State
		cached bool
	}{
		{"public", http.StatusOK, `{"private":false,"visibility":"public"}`, visibility.Public, true},
		{"private", http.StatusOK, `{"private":true,"visibility":"private"}`, visibility.Private, true},
		{"internal", http.StatusOK, `{"private":true,"visibility":"internal"}`, visibility.Private, true},
		{"private bool only", http.StatusOK, `{"private":true}`, visibility.Private, true},
		{"public bool only", http.StatusOK, `{"private":false}`, visibility.Public, true},
		{"contradictory fails closed", http.StatusOK, `{"private":false,"visibility":"private"}`, visibility.Public, true},
		{"empty object", http.StatusOK, `{}`, visibility.Unknown, false},
		{"unknown visibility string", http.StatusOK, `{"visibility":"custom"}`, visibility.Unknown, false},
		{"malformed json", http.StatusOK, `{bad`, visibility.Unknown, false},
		{"not found", http.StatusNotFound, `{"message":"Not Found"}`, visibility.Unknown, false},
		{"unauthorized", http.StatusUnauthorized, `{"message":"Bad credentials"}`, visibility.Unknown, false},
		{"forbidden", http.StatusForbidden, `{"message":"rate limit"}`, visibility.Unknown, false},
		{"too many requests", http.StatusTooManyRequests, `{}`, visibility.Unknown, false},
		{"server error", http.StatusInternalServerError, `{}`, visibility.Unknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.URL.Path != "/repos/org/repo" {
					t.Errorf("request path = %q, want /repos/org/repo", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			g, commonDir := initTestRepo(t)
			t.Setenv("GH_TOKEN", "tok-test")
			gittest.Git(t, g.Dir, "remote", "add", "origin", "git@github.com:Org/Repo.git")

			first, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
			if err != nil {
				t.Fatalf("first ProbeRemote: %v", err)
			}
			if first != tc.want {
				t.Fatalf("first state = %v, want %v", first, tc.want)
			}
			second, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
			if err != nil {
				t.Fatalf("second ProbeRemote: %v", err)
			}
			if second != tc.want {
				t.Fatalf("second state = %v, want %v", second, tc.want)
			}
			wantHits := int32(2)
			if tc.cached {
				wantHits = 1
			}
			if hits.Load() != wantHits {
				t.Fatalf("API hits = %d, want %d", hits.Load(), wantHits)
			}
			_, statErr := os.Stat(filepath.Join(commonDir, visibility.CacheFile))
			if tc.cached && statErr != nil {
				t.Fatalf("expected cache file, stat err = %v", statErr)
			}
			if !tc.cached && !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("transient failure wrote cache file: stat err = %v", statErr)
			}
		})
	}
}

func TestProbeRemoteRecoveryAndRefresh(t *testing.T) {
	var hits atomic.Int32
	var mode atomic.Int32
	withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		switch mode.Load() {
		case 0:
			w.WriteHeader(http.StatusInternalServerError)
		case 1:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
		case 2:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"private":true,"visibility":"private"}`))
		}
	}))
	g, commonDir := initTestRepo(t)
	t.Setenv("GH_TOKEN", "tok-test")
	gittest.Git(t, g.Dir, "remote", "add", "origin", "https://github.com/org/repo.git")

	got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
	if err != nil || got != visibility.Unknown {
		t.Fatalf("offline probe = (%v, %v), want (Unknown, nil)", got, err)
	}

	mode.Store(1)
	got, err = visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
	if err != nil || got != visibility.Public {
		t.Fatalf("recovered public probe = (%v, %v), want (Public, nil)", got, err)
	}

	mode.Store(2)
	got, err = visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
	if err != nil || got != visibility.Public {
		t.Fatalf("cached probe = (%v, %v), want cached (Public, nil)", got, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits before refresh = %d, want 2", hits.Load())
	}

	got, err = visibility.ProbeRemote(t.Context(), g, commonDir, "origin", true)
	if err != nil || got != visibility.Private {
		t.Fatalf("refreshed probe = (%v, %v), want (Private, nil)", got, err)
	}
	got, err = visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
	if err != nil || got != visibility.Private {
		t.Fatalf("post-refresh cached probe = (%v, %v), want (Private, nil)", got, err)
	}
	if hits.Load() != 3 {
		t.Fatalf("hits after refresh = %d, want 3", hits.Load())
	}

	mode.Store(0)
	got, err = visibility.ProbeRemote(t.Context(), g, commonDir, "origin", true)
	if err != nil || got != visibility.Unknown {
		t.Fatalf("failed refresh probe = (%v, %v), want (Unknown, nil)", got, err)
	}
}

func TestProbeRemoteAuthSources(t *testing.T) {
	t.Run("GH_TOKEN wins over GITHUB_TOKEN", func(t *testing.T) {
		var gotAuth string
		withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"private":true}`))
		}))
		g, commonDir := initTestRepo(t)
		t.Setenv("GH_TOKEN", "from-gh-token")
		t.Setenv("GITHUB_TOKEN", "from-github-token")
		gittest.Git(t, g.Dir, "remote", "add", "origin", "https://github.com/org/repo.git")

		got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
		if err != nil || got != visibility.Private {
			t.Fatalf("ProbeRemote = (%v, %v), want (Private, nil)", got, err)
		}
		if gotAuth != "Bearer from-gh-token" {
			t.Fatalf("Authorization = %q, want Bearer from-gh-token", gotAuth)
		}
	})

	t.Run("GITHUB_TOKEN used when GH_TOKEN unset", func(t *testing.T) {
		var gotAuth string
		withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"private":true}`))
		}))
		g, commonDir := initTestRepo(t)
		t.Setenv("GITHUB_TOKEN", "from-github-token")
		gittest.Git(t, g.Dir, "remote", "add", "origin", "https://github.com/org/repo.git")

		got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
		if err != nil || got != visibility.Private {
			t.Fatalf("ProbeRemote = (%v, %v), want (Private, nil)", got, err)
		}
		if gotAuth != "Bearer from-github-token" {
			t.Fatalf("Authorization = %q, want Bearer from-github-token", gotAuth)
		}
	})

	t.Run("git credential helper used when env unset", func(t *testing.T) {
		var gotAuth string
		withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"private":true}`))
		}))
		g, commonDir := initTestRepo(t)
		gittest.Git(t, g.Dir, "config", "credential.helper", `!f() { if [ "$1" = get ]; then echo username=x-access-token; echo password=from-cred-helper; fi; }; f`)
		gittest.Git(t, g.Dir, "remote", "add", "origin", "git@github.com:org/repo.git")

		got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
		if err != nil || got != visibility.Private {
			t.Fatalf("ProbeRemote = (%v, %v), want (Private, nil)", got, err)
		}
		if gotAuth != "Bearer from-cred-helper" {
			t.Fatalf("Authorization = %q, want Bearer from-cred-helper", gotAuth)
		}
	})

	t.Run("gh cli used when env and git credential unset", func(t *testing.T) {
		var gotAuth string
		withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"private":true}`))
		}))
		g, commonDir := initTestRepo(t)
		binDir := t.TempDir()
		script := "#!/bin/sh\nif [ \"$1\" = auth ] && [ \"$2\" = token ] && [ \"$3\" = --hostname ] && [ \"$4\" = github.com ]; then echo from-gh-cli; exit 0; fi\nexit 1\n"
		if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(script), 0o755); err != nil {
			t.Fatalf("write fake gh: %v", err)
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		gittest.Git(t, g.Dir, "remote", "add", "origin", "git@github.com:org/repo.git")

		got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
		if err != nil || got != visibility.Private {
			t.Fatalf("ProbeRemote = (%v, %v), want (Private, nil)", got, err)
		}
		if gotAuth != "Bearer from-gh-cli" {
			t.Fatalf("Authorization = %q, want Bearer from-gh-cli", gotAuth)
		}
	})

	t.Run("unauthenticated public repo", func(t *testing.T) {
		var gotAuth string
		withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"private":false}`))
		}))
		g, commonDir := initTestRepo(t)
		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("write fake gh: %v", err)
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		gittest.Git(t, g.Dir, "remote", "add", "origin", "https://github.com/org/public-repo.git")

		got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
		if err != nil || got != visibility.Public {
			t.Fatalf("ProbeRemote = (%v, %v), want (Public, nil)", got, err)
		}
		if gotAuth != "" {
			t.Fatalf("Authorization = %q, want empty", gotAuth)
		}
	})
}

func TestProbeRemoteMultiplePushURLs(t *testing.T) {
	withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/pub":
			_, _ = w.Write([]byte(`{"private":false}`))
		case "/repos/org/priv-a", "/repos/org/priv-b":
			_, _ = w.Write([]byte(`{"private":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	bare := gittest.InitBare(t)
	cases := []struct {
		name string
		urls []string
		want visibility.State
	}{
		{"local and public", []string{bare, "git@github.com:org/pub.git"}, visibility.Public},
		{"private and non-github", []string{"git@github.com:org/priv-a.git", "https://gitlab.com/org/repo.git"}, visibility.Unknown},
		{"non-github and public", []string{"https://gitlab.com/org/repo.git", "git@github.com:org/pub.git"}, visibility.Public},
		{"two private", []string{"git@github.com:org/priv-a.git", "git@github.com:org/priv-b.git"}, visibility.Private},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, commonDir := initTestRepo(t)
			t.Setenv("GH_TOKEN", "tok-test")
			gittest.Git(t, g.Dir, "remote", "add", "origin", tc.urls[0])
			for _, u := range tc.urls[1:] {
				gittest.Git(t, g.Dir, "remote", "set-url", "--add", "--push", "origin", u)
			}
			got, err := visibility.ProbeRemote(t.Context(), g, commonDir, "origin", false)
			if err != nil || got != tc.want {
				t.Fatalf("ProbeRemote = (%v, %v), want (%v, nil)", got, err, tc.want)
			}
		})
	}
}

func TestProbeRemoteConcurrentCacheWrites(t *testing.T) {
	withFakeAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/pub":
			_, _ = w.Write([]byte(`{"private":false}`))
		case "/repos/org/priv":
			_, _ = w.Write([]byte(`{"private":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	g, commonDir := initTestRepo(t)
	t.Setenv("GH_TOKEN", "tok-test")
	gittest.Git(t, g.Dir, "remote", "add", "pub", "https://github.com/org/pub.git")
	gittest.Git(t, g.Dir, "remote", "add", "priv", "https://github.com/org/priv.git")

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tc := range []struct {
		remote string
		want   visibility.State
	}{
		{"pub", visibility.Public},
		{"priv", visibility.Private},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := visibility.ProbeRemote(t.Context(), g, commonDir, tc.remote, false)
			if err != nil {
				errs <- err
				return
			}
			if got != tc.want {
				errs <- errors.New(tc.remote + " got " + got.String() + ", want " + tc.want.String())
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(commonDir, visibility.CacheFile))
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	var cached map[string]string
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatalf("unmarshal cache: %v", err)
	}
	if cached["github.com/org/pub"] != "public" || cached["github.com/org/priv"] != "private" {
		t.Fatalf("cache = %v, want both pub and priv entries", cached)
	}
}

func TestProbeRemoteCanceledContext(t *testing.T) {
	g, commonDir := initTestRepo(t)
	gittest.Git(t, g.Dir, "remote", "add", "origin", "https://github.com/org/repo.git")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	got, err := visibility.ProbeRemote(ctx, g, commonDir, "origin", false)
	if !errors.Is(err, context.Canceled) || got != visibility.Unknown {
		t.Fatalf("canceled ProbeRemote = (%v, %v), want (Unknown, context.Canceled)", got, err)
	}
}
