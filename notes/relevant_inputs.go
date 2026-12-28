package notes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/internal/version"
	"github.com/yasyf/cc-notes/model"
)

var relevantRacyWindow = 2 * time.Second

const (
	relevantSymrefDepth = 5
	relevantLinkHops    = 40
	relevantMissing     = "missing"
	replaceRefRoot      = "refs/replace/"
)

var (
	relevantEnvKeys     = []string{"HOME", "XDG_CONFIG_HOME", "EMAIL", noteStaleAfterEnv}
	relevantRoutingEnv  = []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_INDEX_FILE", "GIT_NAMESPACE", "GIT_ATTR_SOURCE", "GIT_CONFIG"}
	relevantRelativeEnv = []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_ATTR_GLOBAL", "GIT_ATTR_SYSTEM", "XDG_CONFIG_HOME", "HOME"}
)

type commitResolver = func(context.Context, string) (model.SHA, error)

type relevantDeps struct {
	Branches []string `json:"branches,omitempty"`
	Commits  []string `json:"commits,omitempty"`
	Config   []string `json:"config,omitempty"`
}

type gitCwd struct {
	done bool
	ok   bool
	dir  string
}

type relevantInputs struct {
	client    *Client
	path      string
	filter    RelevantFilter
	variant   string
	gitDir    string
	commonDir string
	callCwd   string
	start     time.Time
	cwd       gitCwd

	stamps     []fileStamp
	guards     []fileStamp
	watched    map[string]fileStamp
	guarded    map[string]fileStamp
	roots      []os.FileInfo
	depSeen    map[string]int
	lines      []string
	revalidate bool
	untrusted  bool
	noCache    bool
	gitHistory bool

	exe        string
	git        string
	env        string
	symrefs    map[string]string
	head       model.SHA
	branch     model.Branch
	me         string
	baseRef    model.Branch
	baseTarget string
	inBase     bool
	mergeBase  model.SHA
	base       model.SHA
	staleAfter time.Duration
	vars       map[string]string
	config     []gitcmd.ConfigEntry
	tips       map[string]model.SHA
	deps       relevantDeps
	headDeps   []fileStamp
	configSum  string
	fixed      []string
	values     map[string]model.SHA
}

func (c *Client) relevantInputs(ctx context.Context, p string, filter RelevantFilter, variant string, deps relevantDeps) (*relevantInputs, error) {
	if err := c.s.CheckRecords(); err != nil {
		return nil, err
	}
	c.s.EnsureCaches()
	callCwd, _ := store.Workdir(ctx)
	in := &relevantInputs{
		client:    c,
		path:      p,
		filter:    filter,
		variant:   variant,
		gitDir:    c.s.GitDir(),
		commonDir: c.s.CommonDir(),
		callCwd:   callCwd,
		start:     time.Now(),
		watched:   make(map[string]fileStamp),
		guarded:   make(map[string]fileStamp),
		depSeen:   make(map[string]int),
		symrefs:   make(map[string]string),
		vars:      make(map[string]string),
		tips:      make(map[string]model.SHA),
		deps:      relevantDeps{Config: deps.Config},
		values:    make(map[string]model.SHA),
		noCache:   relevantRouted(),
	}
	in.gitHistory = in.noCache
	in.findRoots()
	in.watchRecords()
	if err := in.watchExecutables(); err != nil {
		return nil, err
	}
	in.env = relevantEnv()
	in.record("env %s", in.env)
	if err := in.watchHead(ctx); err != nil {
		return nil, err
	}
	if err := in.watchConfig(ctx); err != nil {
		return nil, err
	}
	if err := in.watchHistory(); err != nil {
		return nil, err
	}
	if err := in.watchBranch(ctx); err != nil {
		return nil, err
	}
	if err := in.watchBase(ctx); err != nil {
		return nil, err
	}
	if err := in.watchEntities(ctx); err != nil {
		return nil, err
	}
	if err := in.setDeps(ctx, deps.Branches, deps.Commits); err != nil {
		return nil, err
	}
	in.base = in.values[string(in.baseRef)+"^{commit}"]
	in.record("base %s %s", in.baseRef, in.base)
	return in, nil
}

func (in *relevantInputs) record(format string, args ...any) {
	in.lines = append(in.lines, fmt.Sprintf(format, args...))
}

func (in *relevantInputs) watch(path string) fileStamp {
	return in.keep(stampOf(path))
}

func (in *relevantInputs) watchLink(path string) fileStamp {
	return in.keep(lstampOf(path))
}

func (in *relevantInputs) keep(s fileStamp) fileStamp {
	if prior, ok := in.watched[s.Path]; ok {
		return prior
	}
	in.watched[s.Path] = s
	in.stamps = append(in.stamps, s)
	in.resolve(s)
	return s
}

func (in *relevantInputs) resolveFiles(paths []string) []fileStamp {
	stamps := stampsOf(paths)
	for _, s := range stamps {
		in.resolve(s)
	}
	return stamps
}

func (in *relevantInputs) resolve(s fileStamp) (string, bool) {
	// Walked as the kernel opens it: ".." after a symlink climbs out of its
	// target. The stamp, not the walk, decides the guard: a file that
	// appeared since the stamp can vanish again before close.
	path := s.Path
	if !filepath.IsAbs(path) {
		cwd := in.callCwd
		if cwd == "" {
			var err error
			cwd, err = os.Getwd()
			if err != nil {
				in.revalidate = true
				return "", false
			}
		}
		path = joinPath(cwd, path)
	}
	root, rest := splitAbs(path)
	cur := root
	seen := make(map[string]fileStamp)
	inside := make(map[string]bool)
	linked, hops := 0, 0
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		fromLink := linked > 0
		if fromLink {
			linked--
		}
		switch name {
		case "", ".":
			continue
		case "..":
			if cur != root {
				cur = parentPath(cur)
			}
			continue
		}
		next := joinPath(cur, name)
		info, err := os.Lstat(next)
		if err != nil {
			if fromLink || slices.Contains(rest, "..") {
				in.revalidate = true
			} else {
				in.guard(cur, seen[cur])
			}
			if !s.Missing {
				in.untrusted = true
			}
			return "", false
		}
		if info.Mode()&os.ModeSymlink == 0 || (len(rest) == 0 && s.Link) {
			inside[next] = inside[cur] || in.isRoot(info)
			cur = next
			seen[cur] = stampFrom(cur, info, nil, false)
			if info.IsDir() && inside[cur] {
				in.guard(cur, seen[cur])
			}
			continue
		}
		in.guard(cur, seen[cur])
		hops++
		if hops > relevantLinkHops {
			in.revalidate = true
			return "", false
		}
		target, err := os.Readlink(next)
		if err != nil {
			in.untrusted = true
			return "", false
		}
		var hop []string
		if filepath.IsAbs(target) {
			root, hop = splitAbs(target)
			cur = root
		} else {
			hop = strings.Split(target, string(filepath.Separator))
		}
		rest = append(hop, rest...)
		linked += len(hop)
	}
	if s.Missing {
		parent := parentPath(cur)
		in.guard(parent, seen[parent])
		in.untrusted = true
	}
	return cur, true
}

func (in *relevantInputs) findRoots() {
	for _, dir := range []string{in.commonDir, in.gitDir, in.client.s.RecordsCommonDir()} {
		resolved, ok := in.resolve(fileStamp{Path: dir})
		if !ok {
			continue
		}
		if info, err := os.Stat(resolved); err == nil && !in.isRoot(info) {
			in.roots = append(in.roots, info)
		}
	}
}

func (in *relevantInputs) isRoot(info os.FileInfo) bool {
	return slices.ContainsFunc(in.roots, func(root os.FileInfo) bool { return os.SameFile(root, info) })
}

func within(dir, root string) (bool, error) {
	target, err := os.Stat(root)
	if err != nil {
		return false, err
	}
	for {
		info, err := os.Stat(dir)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, target) {
			return true, nil
		}
		up := parentPath(dir)
		if up == dir {
			return false, nil
		}
		dir = up
	}
}

func relevantRouted() bool {
	for _, name := range relevantRoutingEnv {
		if _, ok := os.LookupEnv(name); ok {
			return true
		}
	}
	for _, name := range relevantRelativeEnv {
		if value, ok := os.LookupEnv(name); ok && !filepath.IsAbs(value) {
			return true
		}
	}
	return false
}

func splitAbs(path string) (root string, rest []string) {
	root = filepath.VolumeName(path) + string(filepath.Separator)
	return root, strings.Split(path[len(root):], string(filepath.Separator))
}

func joinPath(dir, name string) string {
	if strings.HasSuffix(dir, string(filepath.Separator)) {
		return dir + name
	}
	return dir + string(filepath.Separator) + name
}

func parentPath(path string) string {
	i := strings.LastIndexByte(path, filepath.Separator)
	if i <= 0 {
		return path[:i+1]
	}
	return path[:i]
}

func (in *relevantInputs) guard(dir string, seen fileStamp) {
	g, ok := in.guarded[dir]
	if !ok {
		g = stampOf(dir)
		in.guarded[dir] = g
		in.guards = append(in.guards, g)
	}
	if g.Missing || (seen.Path != "" && g != seen) {
		in.untrusted = true
	}
}

func nearestExisting(dir string) string {
	for {
		if _, err := os.Lstat(dir); err == nil {
			return dir
		}
		up := parentPath(dir)
		if up == dir {
			return dir
		}
		dir = up
	}
}

func (in *relevantInputs) gitCwd(ctx context.Context) (string, bool) {
	if !in.cwd.done {
		in.cwd.done = true
		in.cwd.dir, in.cwd.ok = in.locateGitCwd(ctx)
	}
	return in.cwd.dir, in.cwd.ok
}

func (in *relevantInputs) locateGitCwd(ctx context.Context) (string, bool) {
	// git -C Dir ends setup in the physical worktree root when Dir sits at or
	// below it and in Dir otherwise; every other setup chdir is undone.
	dir, ok := in.resolve(fileStamp{Path: in.client.s.Git.Dir})
	if !ok {
		return "", false
	}
	if in.client.s.Bare() {
		return dir, true
	}
	root, err := in.client.s.Root(ctx)
	if err != nil {
		return "", false
	}
	below, err := within(dir, root)
	if err != nil {
		return "", false
	}
	if below {
		return root, true
	}
	return dir, true
}

func (in *relevantInputs) gitPath(ctx context.Context, path string) (string, bool) {
	if filepath.IsAbs(path) {
		return path, true
	}
	cwd, ok := in.gitCwd(ctx)
	if !ok {
		return "", false
	}
	return joinPath(cwd, path), true
}

func (in *relevantInputs) watchBytes(label, path string) fileStamp {
	s := in.watch(path)
	if s.Missing {
		in.record("%s %s %s", label, path, relevantMissing)
		return s
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: a git-directory file this repository's git configuration names.
	if err != nil {
		in.untrusted = true
		return s
	}
	in.record("%s %s %q", label, path, data)
	return s
}

func (in *relevantInputs) watchRecords() {
	b, bound := in.client.s.Binding()
	if !bound {
		return
	}
	in.record("storage %s", b)
	// The identity stamp carries the validated binding, not a fresh stat: a
	// backend replaced mid-capture fails close() instead of being persisted.
	in.keep(fileStamp{Path: b.CommonDir, Ident: true, Inode: b.Inode, Mode: os.ModeDir})
}

func (in *relevantInputs) watchExecutables() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	exeStamp := in.watch(exe)
	revision := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				revision = setting.Value
			}
		}
	}
	in.record("exe %s %s %s %d %d %d %d", exe, version.Version, revision, exeStamp.Size, exeStamp.ModTime, exeStamp.Ctime, exeStamp.Inode)
	git, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("locate git: %w", err)
	}
	gitStamp := in.watch(git)
	in.record("git %s %d %d %d %d", git, gitStamp.Size, gitStamp.ModTime, gitStamp.Ctime, gitStamp.Inode)
	in.exe, in.git = exe, git
	return nil
}

func relevantEnv() string {
	env := os.Environ()
	slices.Sort(env)
	var digest strings.Builder
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") || slices.Contains(relevantEnvKeys, name) {
			digest.WriteString(kv)
			digest.WriteByte('\n')
		}
	}
	sum := sha256.Sum256([]byte(digest.String()))
	return hex.EncodeToString(sum[:])
}

func (in *relevantInputs) watchHead(ctx context.Context) error {
	in.watchRef("HEAD", 0)
	head, err := in.client.head(ctx)
	if err != nil {
		return err
	}
	in.head = head
	in.record("head %s", head)
	return nil
}

func (in *relevantInputs) watchRef(name string, depth int) {
	in.watch(joinPath(in.commonDir, "packed-refs"))
	file, ok := in.refFile(name)
	if !ok {
		in.revalidate = true
		return
	}
	s := in.watchLink(file)
	if s.Missing {
		return
	}
	target, ok := in.symref(file, s.Mode)
	if !ok {
		return
	}
	in.symrefs[name] = target
	in.record("symref %s %s", name, target)
	if in.followSymref(depth) {
		in.watchRef(target, depth+1)
	}
}

func (in *relevantInputs) followSymref(depth int) bool {
	if depth < relevantSymrefDepth {
		return true
	}
	in.revalidate = true
	return false
}

func (in *relevantInputs) symref(file string, mode os.FileMode) (string, bool) {
	if mode&os.ModeSymlink != 0 {
		return in.linkSymref(file)
	}
	data, err := os.ReadFile(file) //nolint:gosec // G304: a ref file inside this repository's git directories.
	if err != nil {
		in.untrusted = true
		return "", false
	}
	return symrefTarget(data)
}

func (in *relevantInputs) linkSymref(file string) (string, bool) {
	target, err := os.Readlink(file)
	if err != nil {
		in.untrusted = true
		return "", false
	}
	// git's files backend treats a link naming a ref under refs/ as a symref
	// and reads any other link through the filesystem, a path no stamp covers.
	if !strings.HasPrefix(target, "refs/") || plumbing.ReferenceName(target).Validate() != nil {
		in.revalidate = true
		return "", false
	}
	return target, true
}

func symrefTarget(data []byte) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref:")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

func (in *relevantInputs) refFile(name string) (string, bool) {
	switch {
	case name == "HEAD" || rootPseudoref(name):
		return joinPath(in.gitDir, name), true
	case strings.HasPrefix(name, "refs/bisect/"), strings.HasPrefix(name, "refs/worktree/"), strings.HasPrefix(name, "refs/rewritten/"):
		return joinPath(in.gitDir, filepath.FromSlash(name)), true
	case strings.HasPrefix(name, "main-worktree/"):
		return joinPath(in.commonDir, filepath.FromSlash(strings.TrimPrefix(name, "main-worktree/"))), true
	case strings.HasPrefix(name, "worktrees/"), strings.HasPrefix(name, "refs/"):
		return joinPath(in.commonDir, filepath.FromSlash(name)), true
	}
	return "", false
}

func rootPseudoref(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for _, r := range name {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func (in *relevantInputs) watchDirs(dir string) {
	s := in.watch(dir)
	if s.Missing || !s.Mode.IsDir() {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		in.untrusted = true
		return
	}
	for _, e := range entries {
		path := joinPath(dir, e.Name())
		switch {
		case e.IsDir():
			in.watchDirs(path)
			continue
		case strings.HasSuffix(e.Name(), ".lock"):
			continue
		}
		if target, ok := in.symref(path, e.Type()); ok {
			in.watchDep(target, 1)
		}
	}
}

func cleanRevName(rev string) bool {
	for i := 0; i < len(rev); i++ {
		if rev[i] < 0x20 || rev[i] == 0x7f {
			return false
		}
	}
	return rev != ""
}

func (in *relevantInputs) watchDep(name string, depth int) {
	if !cleanRevName(name) {
		return
	}
	if name == in.baseTarget && !in.inBase {
		if file, ok := in.refFile(name); ok {
			in.headDeps = append(in.headDeps, lstampOf(file))
		}
	}
	if seen, ok := in.depSeen[name]; ok && seen <= depth {
		return
	}
	in.depSeen[name] = depth
	switch {
	case name == "HEAD":
		in.watchRef(name, depth)
		return
	case rootPseudoref(name):
		// An anchored root ref is one leaf stamp; one reached as a symref
		// target would add a leaf per alias, and the git dir itself is too
		// noisy to stamp as a directory.
		if depth > 0 {
			in.revalidate = true
			return
		}
		in.watchRef(name, depth)
		return
	}
	file, ok := in.refFile(name)
	if !ok {
		in.revalidate = true
		return
	}
	if (strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/remotes/")) && name != in.baseTarget {
		in.headDeps = append(in.headDeps, lstampOf(file))
	}
	in.watch(nearestExisting(parentPath(file)))
	in.watch(joinPath(in.commonDir, "packed-refs"))
	info, err := os.Lstat(file)
	if err != nil || info.IsDir() {
		return
	}
	if target, ok := in.symref(file, info.Mode()); ok && in.followSymref(depth) {
		in.watchDep(target, depth+1)
	}
}

func (in *relevantInputs) watchRev(rev string) {
	switch {
	case plumbing.IsHash(rev), !cleanRevName(rev):
		return
	case strings.HasPrefix(rev, "main-worktree/"), strings.HasPrefix(rev, "worktrees/"):
		in.watchRef(rev, 0)
		return
	case strings.ContainsAny(rev, "~^:@{} \t") || strings.Contains(rev, ".."), hexAbbreviation(rev):
		in.revalidate = true
		return
	}
	for _, candidate := range dwimCandidates(rev) {
		in.watchDep(candidate, 0)
	}
}

func hexAbbreviation(rev string) bool {
	if len(rev) < 4 || len(rev) >= 40 {
		return false
	}
	for _, r := range rev {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

func dwimCandidates(name string) []string {
	if strings.HasPrefix(name, "refs/") {
		return []string{name}
	}
	var candidates []string
	if rootPseudoref(name) {
		candidates = append(candidates, name)
	}
	return append(candidates, "refs/"+name, "refs/tags/"+name, "refs/heads/"+name, "refs/remotes/"+name, "refs/remotes/"+name+"/HEAD")
}

func (in *relevantInputs) prestampConfig() map[string]fileStamp {
	paths := []string{joinPath(in.commonDir, "config"), joinPath(in.gitDir, "config.worktree")}
	if sys := os.Getenv("GIT_CONFIG_SYSTEM"); sys != "" {
		paths = append(paths, sys)
	} else {
		paths = append(paths, "/etc/gitconfig", filepath.Join(filepath.Dir(filepath.Dir(in.git)), "etc", "gitconfig"))
		if resolved, err := filepath.EvalSymlinks(in.git); err == nil {
			paths = append(paths, filepath.Join(filepath.Dir(filepath.Dir(resolved)), "etc", "gitconfig"))
		}
	}
	if global := os.Getenv("GIT_CONFIG_GLOBAL"); global != "" {
		paths = append(paths, global)
	} else {
		if home := os.Getenv("HOME"); home != "" {
			paths = append(paths, joinPath(home, ".gitconfig"), joinPath(home, ".config/git/config"))
		}
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			paths = append(paths, joinPath(xdg, "git/config"))
		}
	}
	pre := make(map[string]fileStamp, len(paths))
	for _, p := range paths {
		if _, seen := pre[p]; !seen {
			pre[p] = stampOf(p)
		}
	}
	return pre
}

func (in *relevantInputs) watchConfig(ctx context.Context) error {
	git := in.client.s.Git
	var pre map[string]fileStamp
	if len(in.deps.Config) == 0 {
		pre = in.prestampConfig()
	} else {
		for _, file := range in.deps.Config {
			in.watch(file)
		}
	}
	var (
		entries []gitcmd.ConfigEntry
		varList string
		files   []string
		origins map[string]bool
		err     error
	)
	for range 2 {
		in.configSum = configSumWithoutBranches(joinPath(in.commonDir, "config"))
		if entries, err = git.ConfigOrigins(ctx); err != nil {
			return err
		}
		if varList, err = git.VarList(ctx); err != nil {
			return err
		}
		if files, origins, err = in.configFiles(ctx, entries, varList); err != nil {
			return err
		}
		if pre == nil {
			break
		}
		if !slices.ContainsFunc(files, func(f string) bool { _, ok := pre[f]; return !ok }) {
			for _, file := range files {
				in.keep(pre[file])
			}
			break
		}
		for _, file := range files {
			in.watch(file)
		}
		pre = nil
	}
	in.config = entries
	for _, e := range entries {
		if !strings.HasPrefix(e.Key, "branch.") {
			in.record("config %s %s %q %t", e.Origin, e.Key, e.Value, e.HasValue)
		}
	}
	vars, dump := splitVarList(varList)
	for _, line := range vars {
		name, value, _ := strings.Cut(line, "=")
		if name == "GIT_AUTHOR_IDENT" || name == "GIT_COMMITTER_IDENT" {
			value = value[:strings.LastIndexByte(value, '>')+1]
		}
		in.record("var %s=%q", name, value)
		if _, seen := in.vars[name]; !seen {
			in.vars[name] = value
		}
	}
	in.auditConfig(entries, files, origins, dump)
	in.deps.Config = slices.Sorted(maps.Keys(in.configStamped()))
	if ident := in.vars["GIT_AUTHOR_IDENT"]; strings.HasSuffix(ident, ">") {
		if i := strings.LastIndexByte(ident, '<'); i >= 0 {
			in.me = ident[i+1 : len(ident)-1]
		}
	}
	if in.me == "" {
		if _, in.me, err = git.AuthorIdent(ctx); err != nil {
			return err
		}
	}
	in.record("me %s", in.me)
	if !in.explicitEmail() {
		in.revalidate = true
	}
	in.staleAfter = defaultNoteStaleAfter
	if _, ok := os.LookupEnv(noteStaleAfterEnv); ok || in.configured(strings.ToLower(noteStaleAfterConfig)) {
		if in.staleAfter, err = in.client.NoteStaleAfter(ctx); err != nil {
			return err
		}
	}
	in.record("stale %s", in.staleAfter)
	return nil
}

func configSumWithoutBranches(path string) string {
	data, err := os.ReadFile(path) //nolint:gosec // G304: this repository's own git config.
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(gitobj.WithoutBranchSections(data))
	return hex.EncodeToString(sum[:])
}

func (in *relevantInputs) configStamped() map[string]bool {
	stamped := make(map[string]bool)
	for _, file := range in.deps.Config {
		stamped[file] = true
	}
	return stamped
}

func (in *relevantInputs) configFiles(ctx context.Context, entries []gitcmd.ConfigEntry, varList string) (files []string, origins map[string]bool, err error) {
	origins = make(map[string]bool)
	add := func(path string) {
		if !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	add(joinPath(in.commonDir, "config"))
	vars, _ := splitVarList(varList)
	for _, line := range vars {
		if name, value, _ := strings.Cut(line, "="); name == "GIT_CONFIG_SYSTEM" || name == "GIT_CONFIG_GLOBAL" {
			add(value)
		}
	}
	home := os.Getenv("HOME")
	worktreeConfig := false
	for _, e := range entries {
		if e.Key == "extensions.worktreeconfig" {
			worktreeConfig = configTrue(e)
		}
		origin, fromFile := strings.CutPrefix(e.Origin, "file:")
		if fromFile {
			if origin, fromFile = in.gitPath(ctx, origin); !fromFile {
				in.revalidate = true
			} else {
				origins[origin] = true
				add(origin)
			}
		}
		if !includeKey(e.Key) {
			continue
		}
		dir := ""
		if fromFile {
			dir = parentPath(origin)
		}
		if target, ok := in.includeTarget(e.Value, dir, home); ok {
			add(target)
		}
	}
	if worktreeConfig {
		add(joinPath(in.gitDir, "config.worktree"))
	}
	return files, origins, nil
}

func configTrue(e gitcmd.ConfigEntry) bool {
	if !e.HasValue {
		return true
	}
	switch strings.ToLower(e.Value) {
	case "true", "yes", "on":
		return true
	case "false", "no", "off", "":
		return false
	}
	n, err := strconv.ParseInt(e.Value, 10, 64)
	return err == nil && n != 0
}

func includeKey(key string) bool {
	return key == "include.path" || (strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path"))
}

func (in *relevantInputs) includeTarget(value, dir, home string) (string, bool) {
	switch {
	case strings.HasPrefix(value, "~/"):
		return joinPath(home, value[2:]), true
	case strings.HasPrefix(value, "~"), strings.HasPrefix(value, "%(prefix)"):
		in.revalidate = true
		return "", false
	case filepath.IsAbs(value):
		return value, true
	case dir == "":
		in.revalidate = true
		return "", false
	}
	return joinPath(dir, value), true
}

func (in *relevantInputs) auditConfig(entries []gitcmd.ConfigEntry, files []string, origins map[string]bool, dump string) {
	for _, file := range files {
		s, stamped := in.watched[file]
		if !stamped {
			in.untrusted = true
			s = in.watch(file)
		}
		if origins[file] && s.Missing {
			in.untrusted = true
		}
		in.deps.Config = append(in.deps.Config, file)
	}
	if dump != configText(entries) {
		in.untrusted = true
	}
}

func configText(entries []gitcmd.ConfigEntry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.Key)
		if e.HasValue {
			b.WriteByte('=')
			b.WriteString(e.Value)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func splitVarList(varList string) (vars []string, dump string) {
	lines := strings.Split(strings.TrimSuffix(varList, "\n"), "\n")
	first := len(lines)
	for i, line := range lines {
		if strings.HasPrefix(line, "GIT_COMMITTER_IDENT=") {
			first = i
			break
		}
	}
	if first > 0 {
		dump = strings.Join(lines[:first], "\n") + "\n"
	}
	for _, line := range lines[first:] {
		if varLine(line) || len(vars) == 0 {
			vars = append(vars, line)
			continue
		}
		vars[len(vars)-1] += "\n" + line
	}
	return vars, dump
}

func varLine(line string) bool {
	name, _, ok := strings.Cut(line, "=")
	if !ok || !strings.HasPrefix(name, "GIT_") {
		return false
	}
	for _, r := range name {
		if (r < 'A' || r > 'Z') && r != '_' {
			return false
		}
	}
	return true
}

func (in *relevantInputs) explicitEmail() bool {
	if os.Getenv("GIT_AUTHOR_EMAIL") != "" || os.Getenv("EMAIL") != "" {
		return true
	}
	return in.configured("user.email") || in.configured("author.email")
}

func (in *relevantInputs) configured(key string) bool {
	return slices.ContainsFunc(in.config, func(e gitcmd.ConfigEntry) bool { return e.Key == key })
}

func (in *relevantInputs) watchHistory() error {
	in.watch(joinPath(in.commonDir, "shallow"))
	grafted, err := in.client.s.ContextRepo.RefreshShallow()
	if err != nil {
		return err
	}
	for _, sha := range grafted {
		in.record("shallow %s", sha)
	}
	if !in.watchBytes("grafts", joinPath(joinPath(in.commonDir, "info"), "grafts")).Missing {
		in.gitHistory = true
	}
	in.watchDirs(joinPath(in.commonDir, filepath.FromSlash(strings.TrimSuffix(replaceRefRoot, "/"))))
	return nil
}

func (in *relevantInputs) detached() bool {
	return in.filter.Branch == "" && in.symrefs["HEAD"] == ""
}

func (in *relevantInputs) watchBranch(ctx context.Context) error {
	if in.detached() {
		in.watchDirs(joinPath(in.commonDir, filepath.FromSlash("refs/heads")))
		in.watchRef("refs/remotes/origin/HEAD", 0)
	}
	branch := model.Branch(in.filter.Branch)
	if branch == "" && !in.noCache {
		if target := in.symrefs["HEAD"]; target != "" && in.symrefs[target] == "" {
			if short, ok := strings.CutPrefix(target, "refs/heads/"); ok && short != "" && short != ".invalid" {
				branch = model.Branch(short)
			}
		}
	}
	if branch == "" {
		b, err := in.client.s.Git.CurrentBranch(ctx)
		if err != nil && !errors.Is(err, ErrDetachedHead) {
			return err
		}
		branch = b
	}
	in.branch = branch
	in.record("branch %s", branch)
	return nil
}

func (in *relevantInputs) watchBase(ctx context.Context) error {
	in.inBase = true
	defer func() { in.inBase = false }()
	baseRef := model.Branch(in.filter.Base)
	if baseRef == "" {
		in.watchRef("refs/remotes/origin/HEAD", 0)
		in.baseTarget = in.symrefs["refs/remotes/origin/HEAD"]
		if short, ok := strings.CutPrefix(in.baseTarget, "refs/remotes/"); ok {
			unambiguous := !in.noCache && in.symrefs[in.baseTarget] == ""
			for _, candidate := range []string{"refs/" + short, "refs/tags/" + short, "refs/heads/" + short} {
				in.watchDep(candidate, 0)
				in.fixed = append(in.fixed, candidate)
				if unambiguous {
					if _, err := in.client.s.ContextRepo.Tip(ctx, candidate); !errors.Is(err, gitobj.ErrRefNotFound) {
						unambiguous = false
					} else if f, ok := in.refFile(candidate); ok {
						if _, err := os.Lstat(f); err == nil {
							unambiguous = false
						}
					}
				}
			}
			if name, ok := strings.CutPrefix(short, "origin/"); unambiguous && ok && name != "" && !strings.HasPrefix(name, "/") {
				baseRef = model.Branch(name)
			}
		}
	}
	if baseRef == "" {
		b, err := in.client.s.Git.DefaultBranch(ctx)
		if errors.Is(err, gitcmd.ErrNoDefaultBranch) {
			b = "main"
		} else if err != nil {
			return err
		}
		baseRef = b
	}
	in.baseRef = baseRef
	in.watchRev(string(baseRef))
	in.fixed = append(in.fixed, string(baseRef)+"^{commit}")
	return nil
}

func (in *relevantInputs) watchEntities(ctx context.Context) error {
	recordsCommonDir := in.client.s.RecordsCommonDir()
	in.watch(joinPath(recordsCommonDir, "packed-refs"))
	for _, root := range relevantRefRoots {
		in.watch(joinPath(recordsCommonDir, filepath.FromSlash(strings.TrimSuffix(root, "/"))))
	}
	records, replace, err := in.refEntries(ctx)
	if err != nil {
		return err
	}
	for _, e := range records {
		if e.Symref != "" {
			in.record("tip sym %s %s %s", e.Ref, e.Tip, e.Symref)
			continue
		}
		in.record("tip hash %s %s", e.Ref, e.Tip)
		for _, root := range relevantRefRoots {
			if refs.DirectChild(root, e.Ref) {
				in.tips[e.Ref] = e.Tip
				break
			}
		}
	}
	if len(replace) > 0 {
		in.gitHistory = true
	}
	for _, e := range replace {
		if e.Symref != "" {
			in.record("replace sym %s %s %s", e.Ref, e.Tip, e.Symref)
			continue
		}
		in.record("replace hash %s %s", e.Ref, e.Tip)
	}
	return nil
}

func (in *relevantInputs) refEntries(ctx context.Context) (records, replace []gitcmd.RefEntry, err error) {
	s := in.client.s
	if _, bound := s.Binding(); bound {
		if records, err = s.RecordsGit.RefEntries(ctx, relevantRefRoots...); err != nil {
			return nil, nil, err
		}
		if replace, err = s.Git.RefEntries(ctx, replaceRefRoot); err != nil {
			return nil, nil, err
		}
		return records, replace, nil
	}
	entries, err := s.Git.RefEntries(ctx, append(slices.Clone(relevantRefRoots), replaceRefRoot)...)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Ref, replaceRefRoot) {
			replace = append(replace, e)
			continue
		}
		records = append(records, e)
	}
	return records, replace, nil
}

func (in *relevantInputs) setDeps(ctx context.Context, branches, commits []string) error {
	in.deps.Branches = slices.Compact(slices.Sorted(slices.Values(branches)))
	in.deps.Commits = slices.Compact(slices.Sorted(slices.Values(commits)))
	for _, ref := range in.deps.Branches {
		in.watchDep(ref, 0)
	}
	for _, rev := range in.deps.Commits {
		in.watchRev(rev)
	}
	var pending []string
	for _, expr := range in.depExprs() {
		if _, ok := in.values[expr]; ok {
			continue
		}
		if !cleanRevName(expr) {
			in.values[expr] = ""
			continue
		}
		pending = append(pending, expr)
	}
	if len(pending) == 0 {
		return nil
	}
	resolved, err := in.client.s.Git.ResolveRevs(ctx, pending)
	if err != nil {
		return err
	}
	maps.Copy(in.values, resolved)
	return nil
}

func (in *relevantInputs) depExprs() []string {
	exprs := slices.Clone(in.fixed)
	for _, ref := range in.deps.Branches {
		exprs = append(exprs, ref+"^{commit}")
	}
	for _, rev := range in.deps.Commits {
		exprs = append(exprs, rev+"^{commit}")
	}
	slices.Sort(exprs)
	return slices.Compact(exprs)
}

func (in *relevantInputs) resolveCommit(_ context.Context, rev string) (model.SHA, error) {
	if plumbing.IsHash(rev) {
		return model.SHA(rev), nil
	}
	sha, ok := in.values[rev+"^{commit}"]
	if !ok {
		return "", fmt.Errorf("resolve %s: revision was not captured", rev)
	}
	if sha == "" {
		return "", fmt.Errorf("resolve %s: %w", rev, gitcmd.ErrRevNotFound)
	}
	return sha, nil
}

func (in *relevantInputs) auditWorktree(ctx context.Context, anchors []string) error {
	if in.configured("attr.tree") {
		in.noCache = true
		return nil
	}
	if len(anchors) == 0 {
		return nil
	}
	drivers, err := in.client.s.Git.CheckAttr(ctx, "filter", anchors)
	if err != nil {
		return err
	}
	for _, driver := range drivers {
		if in.configured("filter."+driver+".clean") || in.configured("filter."+driver+".process") {
			in.noCache = true
		}
	}
	return nil
}

func (in *relevantInputs) key() string {
	var digest strings.Builder
	digest.WriteString(in.client.relevantName(in.path, in.filter, in.variant, in.exe))
	for _, line := range in.lines {
		digest.WriteByte('\n')
		digest.WriteString(line)
	}
	for _, expr := range in.depExprs() {
		value := string(in.values[expr])
		if value == "" {
			value = relevantMissing
		}
		digest.WriteString("\ndep " + expr + " " + value)
	}
	sum := sha256.Sum256([]byte(digest.String()))
	return hex.EncodeToString(sum[:])
}

func (in *relevantInputs) close() bool {
	for _, s := range in.stamps {
		if restamp(s) != s {
			return false
		}
	}
	for _, g := range in.guards {
		if restamp(g) != g {
			return false
		}
	}
	return true
}

// racy reports whether a stamp could hide a write in the same clock tick. A guard
// counts only on a filesystem with whole-second times: elsewhere close sees any
// change to it across the build, and a busy repository's .git moves constantly.
func (in *relevantInputs) racy() bool {
	racyAt := func(s fileStamp) bool { return s.racy(in.start) }
	racyGuard := func(s fileStamp) bool { return s.coarse() && s.racy(in.start) }
	return in.untrusted || slices.ContainsFunc(in.stamps, racyAt) || slices.ContainsFunc(in.guards, racyGuard)
}

// racyRefs reports whether every racy fingerprint is a relevance kind's ref
// directory or the branch directory, which restampUnscoredWrites reads afresh
// rather than trusts.
func (in *relevantInputs) racyRefs() bool {
	dirs := in.client.entityRootDirs()
	racyElsewhere := func(s fileStamp) bool {
		_, dir := dirs[s.Path]
		return s.racy(in.start) && !dir && !in.client.branchDir(s) && s.Path != joinPath(in.commonDir, "config") && s.Path != in.client.localPushFile() && s.Path != in.baseFile()
	}
	racyGuard := func(s fileStamp) bool { return s.coarse() && racyElsewhere(s) }
	return !in.untrusted && !slices.ContainsFunc(in.stamps, racyElsewhere) && !slices.ContainsFunc(in.guards, racyGuard)
}

func (in *relevantInputs) baseFile() string {
	if in.baseTarget == "" {
		return ""
	}
	file, _ := in.refFile(in.baseTarget)
	return file
}

func (in *relevantInputs) fill(e *relevantCacheEntry) {
	e.Built = in.start.UnixNano()
	e.Env = in.env
	e.Exe = in.exe
	e.Git = in.git
	e.Racy = in.racy()
	e.RacyRefs = in.racyRefs()
	e.Revalidate = in.revalidate
	e.Stamps = in.stamps
	e.Deps = in.deps
	e.HeadDeps = in.headDeps
	e.AnyHead = in.detached()
	e.ConfigSum = in.configSum
	e.LocalPushOnly = localPushOnly(in.client.localPushFile())
	e.BaseFile = in.baseFile()
	e.BaseRef = string(in.baseRef)
	e.Head = in.head
}
