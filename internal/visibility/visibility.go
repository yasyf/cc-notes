// Package visibility determines whether a git remote pushes to a public or
// private repository and caches confirmed answers under the records common
// git directory.
package visibility

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yasyf/cc-notes/internal/gitcmd"
)

// CacheFile is the visibility cache path relative to a records common git
// directory.
const CacheFile = "cc-notes/remote-visibility.json"

const (
	probeTimeout = 10 * time.Second
	credTimeout  = 3 * time.Second
	lockTimeout  = 30 * time.Second
	lockPoll     = 25 * time.Millisecond
	maxBodyBytes = 1 << 20
)

// GitHubAPIBase is the GitHub REST API origin queried for repository
// visibility.
var GitHubAPIBase = "https://api.github.com"

var probeHTTP = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("visibility redirect to %s: refusing cross-origin redirect", req.URL)
		}
		return nil
	},
}

// State is a remote repository's resolved visibility.
type State int

const (
	// Unknown reports that visibility could not be confirmed; callers fail
	// closed.
	Unknown State = iota
	// Public reports a confirmed public remote repository.
	Public
	// Private reports a confirmed non-public (private, internal, or local)
	// remote repository.
	Private
)

// String returns the canonical lowercase name of s.
func (s State) String() string {
	switch s {
	case Public:
		return "public"
	case Private:
		return "private"
	default:
		return "unknown"
	}
}

// Repo identifies one GitHub repository by its canonical lowercased owner and
// name.
type Repo struct {
	Owner string
	Name  string
}

// Key returns the cache key for r.
func (r Repo) Key() string {
	return "github.com/" + r.Owner + "/" + r.Name
}

// IsLocal reports whether rawURL addresses a local filesystem path or file://
// URL rather than a network host.
func IsLocal(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(rawURL), "file://") {
		return true
	}
	colon := strings.IndexByte(rawURL, ':')
	if colon < 0 {
		return true
	}
	if slash := strings.IndexByte(rawURL, '/'); slash >= 0 && slash < colon {
		return true
	}
	return colon == 1 && len(rawURL) >= 3 && isASCIIAlpha(rawURL[0]) && (rawURL[2] == '/' || rawURL[2] == '\\')
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// ParseGitHub extracts the canonical GitHub repository from rawURL when it
// targets github.com or ssh.github.com.
func ParseGitHub(rawURL string) (Repo, bool) {
	if IsLocal(rawURL) {
		return Repo{}, false
	}
	var host, repoPath string
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(rawURL)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			return Repo{}, false
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh", "git":
		default:
			return Repo{}, false
		}
		host = strings.ToLower(u.Hostname())
		repoPath = u.Path
	} else {
		hostPart, rest, ok := strings.Cut(rawURL, ":")
		if !ok {
			return Repo{}, false
		}
		if _, after, hasAt := strings.Cut(hostPart, "@"); hasAt {
			hostPart = after
		}
		host = strings.ToLower(hostPart)
		repoPath = rest
	}
	if host != "github.com" && host != "ssh.github.com" {
		return Repo{}, false
	}
	repoPath = strings.Trim(repoPath, "/")
	owner, name, ok := strings.Cut(repoPath, "/")
	if !ok || strings.Contains(name, "/") {
		return Repo{}, false
	}
	if strings.HasSuffix(strings.ToLower(name), ".git") {
		name = name[:len(name)-4]
	}
	if !validSegment(owner) || !validSegment(name) {
		return Repo{}, false
	}
	return Repo{Owner: strings.ToLower(owner), Name: strings.ToLower(name)}, true
}

func validSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n?#\\")
}

// ProbeRemote resolves remote's push visibility from its push URLs, using the
// on-disk cache under commonDir unless refresh is true. Confirmed public and
// private results are cached; transient failures return Unknown without writing
// to the cache.
func ProbeRemote(ctx context.Context, g gitcmd.Git, commonDir, remote string, refresh bool) (State, error) {
	if err := ctx.Err(); err != nil {
		return Unknown, err
	}
	urls, err := g.RemotePushURLs(ctx, remote)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Unknown, ctxErr
		}
		return Unknown, nil
	}
	if len(urls) == 0 {
		return Unknown, nil
	}
	var cache map[string]State
	cacheLoaded := false
	sawUnknown := false
	for _, rawURL := range urls {
		if IsLocal(rawURL) {
			continue
		}
		repo, ok := ParseGitHub(rawURL)
		if !ok {
			sawUnknown = true
			continue
		}
		state := Unknown
		if !refresh {
			if !cacheLoaded {
				cache, err = readCache(commonDir)
				if err != nil {
					return Unknown, err
				}
				cacheLoaded = true
			}
			state = cache[repo.Key()]
		}
		if state == Unknown {
			state, err = probeGitHub(ctx, g, repo)
			if err != nil {
				return Unknown, err
			}
			if state != Unknown {
				if err := writeCache(ctx, commonDir, repo.Key(), state); err != nil {
					return Unknown, err
				}
				if cache != nil {
					cache[repo.Key()] = state
				}
			}
		}
		switch state {
		case Public:
			return Public, nil
		case Unknown:
			sawUnknown = true
		}
	}
	if sawUnknown {
		return Unknown, nil
	}
	return Private, nil
}

type githubRepoResponse struct {
	Private    *bool  `json:"private"`
	Visibility string `json:"visibility"`
}

func probeGitHub(ctx context.Context, g gitcmd.Git, repo Repo) (State, error) {
	token := githubToken(ctx, g, repo)
	if err := ctx.Err(); err != nil {
		return Unknown, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	endpoint := strings.TrimSuffix(GitHubAPIBase, "/") + "/repos/" + url.PathEscape(repo.Owner) + "/" + url.PathEscape(repo.Name)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Unknown, nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "cc-notes")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := probeHTTP.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Unknown, ctxErr
		}
		return Unknown, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Unknown, nil
	}
	var payload githubRepoResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&payload); err != nil {
		return Unknown, nil
	}
	return classifyResponse(payload), nil
}

func classifyResponse(payload githubRepoResponse) State {
	if payload.Visibility != "" {
		switch strings.ToLower(payload.Visibility) {
		case "public":
			return Public
		case "private", "internal":
			if payload.Private != nil && !*payload.Private {
				return Public
			}
			return Private
		default:
			return Unknown
		}
	}
	if payload.Private == nil {
		return Unknown
	}
	if *payload.Private {
		return Private
	}
	return Public
}

func githubToken(ctx context.Context, g gitcmd.Git, repo Repo) string {
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if tok := strings.TrimSpace(os.Getenv(key)); tok != "" {
			return tok
		}
	}
	if ctx.Err() != nil {
		return ""
	}
	credCtx, cancel := context.WithTimeout(ctx, credTimeout)
	defer cancel()
	if cred, err := g.CredentialFill(credCtx, "https://github.com/"+repo.Owner+"/"+repo.Name+".git"); err == nil {
		if tok := strings.TrimSpace(cred.Password); tok != "" {
			return tok
		}
	}
	if ctx.Err() != nil {
		return ""
	}
	ghCtx, ghCancel := context.WithTimeout(ctx, credTimeout)
	defer ghCancel()
	cmd := exec.CommandContext(ghCtx, "gh", "auth", "token", "--hostname", "github.com")
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	if out, err := cmd.Output(); err == nil {
		if tok := strings.TrimSpace(string(out)); tok != "" {
			return tok
		}
	}
	return ""
}

func readCache(commonDir string) (map[string]State, error) {
	raw, err := readRawCache(commonDir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]State, len(raw))
	for k, v := range raw {
		switch v {
		case "public":
			out[k] = Public
		case "private":
			out[k] = Private
		}
	}
	return out, nil
}

func readRawCache(commonDir string) (map[string]string, error) {
	//nolint:gosec // G304: CacheFile is this repository's own visibility cache under its git common directory.
	data, err := os.ReadFile(filepath.Join(commonDir, CacheFile))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", CacheFile, err)
	}
	var raw map[string]string
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", CacheFile, err)
	}
	if raw == nil {
		return map[string]string{}, nil
	}
	return raw, nil
}

func writeCache(ctx context.Context, commonDir, key string, state State) (err error) {
	dir := filepath.Join(commonDir, filepath.Dir(CacheFile))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	//nolint:gosec // G304: lock is this repository's own visibility cache lock under its git common directory.
	lock, err := os.OpenFile(filepath.Join(commonDir, CacheFile+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("write %s: %w", CacheFile, closeErr)
		}
	}()
	if err := waitLock(ctx, lock); err != nil {
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	raw, err := readRawCache(commonDir)
	if err != nil {
		return err
	}
	raw[key] = state.String()
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, "remote-visibility-*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	if err := os.Rename(tmpName, filepath.Join(commonDir, CacheFile)); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write %s: %w", CacheFile, err)
	}
	return nil
}

func waitLock(ctx context.Context, lock *os.File) error {
	deadline := time.NewTimer(lockTimeout)
	defer deadline.Stop()
	poll := time.NewTicker(lockPoll)
	defer poll.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
		case err == nil:
			return nil
		case !errors.Is(err, syscall.EWOULDBLOCK):
			return err
		}
		select {
		case <-ctx.Done():
		case <-deadline.C:
			return fmt.Errorf("lock %s held for %s", lock.Name(), lockTimeout)
		case <-poll.C:
		}
	}
}
