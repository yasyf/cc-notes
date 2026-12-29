package store

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/visibility"
	"github.com/yasyf/cc-notes/model"
)

const (
	// LocalLabel keeps an entity on this clone: sync never pushes it, and the
	// negative push refspec cc-notes maintains keeps a plain git push from
	// publishing it either.
	LocalLabel = "local"
	// SyncedLabel publishes an entity a default would otherwise keep local.
	// LocalLabel wins when both are present.
	SyncedLabel = "synced"
	// LocalPushInclude is the config file, relative to the records common git
	// directory, recording every local entity ref as cc-notes.secluded and as
	// a negative push refspec for every remote wired with refs.PushRefspec.
	// The records config includes it, so a plain git push honors it; cc-notes
	// rewrites it whole, never through git config.
	LocalPushInclude = "cc-notes/local-push.config"
)

// LocalPolicy decides which entities stay on this clone. An entity is local
// when it carries LocalLabel, or when it does not carry SyncedLabel and it
// carries one of Labels, an attachment larger than MaxBytes or whose name
// matches one of Globs, or is an answer under a non-empty AnswerReason.
type LocalPolicy struct {
	Labels       []string
	MaxBytes     int64
	Globs        []string
	AnswerReason string
}

// DefaultLocalPolicy keeps lane briefs, raw captures, and bulky or raw-log
// attachments off the remote until an entity opts in with SyncedLabel.
// cc-notes.localLabel, cc-notes.localAttachBytes, and cc-notes.localAttachGlob
// in git config replace the matching field.
var DefaultLocalPolicy = LocalPolicy{
	Labels:   []string{LocalLabel, "lane-brief", "raw-capture"},
	MaxBytes: 10 << 20,
	Globs:    []string{"*.log", "*.out", "*.jsonl"},
}

// Reason returns why meta's entity stays local, or "" when it syncs.
func (p LocalPolicy) Reason(meta model.Meta) string {
	if slices.Contains(meta.Labels, LocalLabel) {
		return "label " + LocalLabel
	}
	if slices.Contains(meta.Labels, SyncedLabel) {
		return ""
	}
	for _, label := range p.Labels {
		if slices.Contains(meta.Labels, label) {
			return "label " + label
		}
	}
	for _, att := range meta.Attachments {
		if reason := p.attachmentReason(att); reason != "" {
			return reason
		}
	}
	if meta.Kind == model.KindAnswer && p.AnswerReason != "" {
		return p.AnswerReason
	}
	return ""
}

func (p LocalPolicy) attachmentReason(att model.Attachment) string {
	if p.MaxBytes > 0 && att.Size > p.MaxBytes {
		return fmt.Sprintf("attachment %s is %d bytes, over %d", att.Name, att.Size, p.MaxBytes)
	}
	for _, glob := range p.Globs {
		if ok, _ := path.Match(glob, att.Name); ok {
			return fmt.Sprintf("attachment %s matches %s", att.Name, glob)
		}
	}
	return ""
}

// LocalAttachmentError refuses attaching a file a local default covers to an
// entity a remote already has: the default cannot withhold a published entity,
// so the file would publish with it.
type LocalAttachmentError struct {
	ID     model.EntityID
	Reason string
}

func (e *LocalAttachmentError) Error() string {
	return fmt.Sprintf("%s is published and %s, which keeps a file local: attach it to a local entity (add one with --local), "+
		"keep this one local with `ccn local mark %s`, or publish the file with it by labelling %s %s", e.ID, e.Reason, e.ID, e.ID, SyncedLabel)
}

// LocalPolicy reads the policy from the records config once per Store, falling
// back to DefaultLocalPolicy field by field.
func (s *Store) LocalPolicy(ctx context.Context) (LocalPolicy, error) {
	s.policy.once.Do(func() {
		s.policy.value, s.policy.err = readLocalPolicy(ctx, s)
	})
	return s.policy.value, s.policy.err
}

func readLocalPolicy(ctx context.Context, s *Store) (LocalPolicy, error) {
	pairs, err := s.RecordsGit.ConfigGetRegexp(ctx, `^cc-notes\.local`)
	if err != nil {
		return LocalPolicy{}, fmt.Errorf("local policy: %w", err)
	}
	policy := DefaultLocalPolicy
	var labels, globs []string
	for _, pair := range pairs {
		switch strings.ToLower(pair[0]) {
		case "cc-notes.locallabel":
			labels = append(labels, pair[1])
		case "cc-notes.localattachglob":
			globs = append(globs, pair[1])
		case "cc-notes.localattachbytes":
			n, err := strconv.ParseInt(pair[1], 10, 64)
			if err != nil {
				return LocalPolicy{}, fmt.Errorf("local policy: cc-notes.localAttachBytes %q: %w", pair[1], err)
			}
			policy.MaxBytes = n
		}
	}
	if labels != nil {
		policy.Labels = append([]string{LocalLabel}, labels...)
	}
	if globs != nil {
		policy.Globs = globs
	}
	return policy, nil
}

// LocalChecker evaluates the local policy for one operation, lazily probing
// push-remote visibility only when an answer needs it.
type LocalChecker struct {
	s             *Store
	policy        LocalPolicy
	refresh       bool
	remotesLoaded bool
	remotes       []string
	remoteReasons map[string]string
}

// NewLocalChecker returns a LocalChecker for s. When refresh is true, GitHub
// visibility probes bypass the on-disk cache.
func (s *Store) NewLocalChecker(ctx context.Context, refresh bool) (*LocalChecker, error) {
	policy, err := s.LocalPolicy(ctx)
	if err != nil {
		return nil, err
	}
	return &LocalChecker{s: s, policy: policy, refresh: refresh, remoteReasons: map[string]string{}}, nil
}

// RepoReason returns why meta's entity stays local under s's configured push
// remotes, or "" when it syncs. When publishedOn is non-nil, remotes that
// already track the entity are skipped for the remote-visibility answer rule.
func (c *LocalChecker) RepoReason(ctx context.Context, meta model.Meta, publishedOn func(remote string) (bool, error)) (string, error) {
	if reason := c.policy.Reason(meta); reason != "" || meta.Kind != model.KindAnswer || slices.Contains(meta.Labels, SyncedLabel) {
		return reason, nil
	}
	if !c.remotesLoaded {
		remotes, err := c.s.answerRemotes(ctx)
		if err != nil {
			return "", err
		}
		c.remotes, c.remotesLoaded = remotes, true
	}
	var unknown string
	for _, remote := range c.remotes {
		reason, err := c.probeRemote(ctx, remote)
		if err != nil {
			return "", err
		}
		if reason == "" {
			continue
		}
		if publishedOn != nil {
			published, err := publishedOn(remote)
			if err != nil {
				return "", err
			}
			if published {
				continue
			}
		}
		if strings.HasPrefix(reason, "public remote ") {
			return reason, nil
		}
		if unknown == "" {
			unknown = reason
		}
	}
	return unknown, nil
}

// RemoteReason returns why meta's entity stays local when syncing with remote,
// or "" when it syncs.
func (c *LocalChecker) RemoteReason(ctx context.Context, meta model.Meta, remote string) (string, error) {
	if reason := c.policy.Reason(meta); reason != "" || meta.Kind != model.KindAnswer || slices.Contains(meta.Labels, SyncedLabel) {
		return reason, nil
	}
	return c.probeRemote(ctx, remote)
}

func (c *LocalChecker) probeRemote(ctx context.Context, remote string) (string, error) {
	if reason, ok := c.remoteReasons[remote]; ok {
		return reason, nil
	}
	state, err := visibility.ProbeRemote(ctx, c.s.RecordsGit, c.s.recordsCommonDir, remote, c.refresh)
	if err != nil {
		return "", err
	}
	var reason string
	switch state {
	case visibility.Public:
		reason = PublicRemoteReason(remote)
	case visibility.Unknown:
		reason = UnknownRemoteReason(remote)
	}
	c.remoteReasons[remote] = reason
	return reason, nil
}

func (s *Store) answerRemotes(ctx context.Context) ([]string, error) {
	wired, err := WiredRemotes(ctx, s.RecordsGit)
	if err != nil {
		return nil, err
	}
	pushed, err := s.wiredRemotes(ctx)
	if err != nil {
		return nil, err
	}
	remotes := wired
	for _, r := range pushed {
		if !slices.Contains(remotes, r) {
			remotes = append(remotes, r)
		}
	}
	if len(remotes) > 0 {
		return remotes, nil
	}
	pairs, err := s.RecordsGit.ConfigGetRegexp(ctx, `^remote\.origin\.(url|pushurl)$`)
	if err != nil {
		return nil, err
	}
	if len(pairs) > 0 {
		return []string{defaultRemote}, nil
	}
	return nil, nil
}

// LocalReason folds ref and returns why it stays local, or "" when it syncs.
func (s *Store) LocalReason(ctx context.Context, ref string) (string, error) {
	snap, err := s.Load(ctx, ref)
	if err != nil {
		return "", err
	}
	checker, err := s.NewLocalChecker(ctx, false)
	if err != nil {
		return "", err
	}
	return checker.RepoReason(ctx, snap.Meta(), nil)
}

// Secluded returns the refs the local push include currently excludes.
func (s *Store) Secluded() (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(s.recordsCommonDir, LocalPushInclude))
	if os.IsNotExist(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", LocalPushInclude, err)
	}
	out := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		if value, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "secluded = "); ok {
			out[value] = true
		}
	}
	return out, nil
}

// Seclude adds refs to and removes release from the local push include,
// rewriting it whole under an exclusive lock, and makes sure the records
// config includes it.
func (s *Store) Seclude(ctx context.Context, add, release []string) (err error) {
	dir := filepath.Join(s.recordsCommonDir, filepath.Dir(LocalPushInclude))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(s.recordsCommonDir, LocalPushInclude+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("seclude: %w", closeErr)
		}
	}()
	if err := waitLock(ctx, lock); err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	current, err := s.Secluded()
	if err != nil {
		return err
	}
	for _, ref := range add {
		current[ref] = true
	}
	for _, ref := range release {
		delete(current, ref)
	}
	remotes, err := s.wiredRemotes(ctx)
	if err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	if err := writeLocalPush(filepath.Join(s.recordsCommonDir, LocalPushInclude), remotes, current); err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	return s.ensureLocalInclude(ctx)
}

// wiredRemotes lists the remotes whose push config carries refs.PushRefspec.
func (s *Store) wiredRemotes(ctx context.Context) ([]string, error) {
	pairs, err := s.RecordsGit.ConfigGetRegexp(ctx, `^remote\..*\.push$`)
	if err != nil {
		return nil, err
	}
	var remotes []string
	for _, pair := range pairs {
		if pair[1] != refs.PushRefspec {
			continue
		}
		remote := strings.TrimSuffix(strings.TrimPrefix(pair[0], "remote."), ".push")
		if !slices.Contains(remotes, remote) {
			remotes = append(remotes, remote)
		}
	}
	slices.Sort(remotes)
	return remotes, nil
}

// IsLocalPushConfig reports whether data is exactly what writeLocalPush writes:
// only the canonical section, secluded and negative push lines, with values git
// can't read as anything else.
func IsLocalPushConfig(data []byte) bool {
	for line := range bytes.Lines(data) {
		line = bytes.TrimSuffix(line, []byte("\n"))
		value, ok := localPushLineValue(line)
		if !ok || bytes.ContainsAny(value, " \t\r\\\"#;[]") {
			return false
		}
	}
	return true
}

func localPushLineValue(line []byte) ([]byte, bool) {
	if bytes.Equal(line, []byte("[cc-notes]")) {
		return nil, true
	}
	if name, ok := bytes.CutPrefix(line, []byte(`[remote "`)); ok {
		return bytes.CutSuffix(name, []byte(`"]`))
	}
	if value, ok := bytes.CutPrefix(line, []byte("\tsecluded = ")); ok {
		return value, true
	}
	return bytes.CutPrefix(line, []byte("\tpush = ^"))
}

func writeLocalPush(file string, remotes []string, secluded map[string]bool) error {
	ordered := make([]string, 0, len(secluded))
	for ref := range secluded {
		ordered = append(ordered, ref)
	}
	slices.Sort(ordered)
	var b strings.Builder
	b.WriteString("[cc-notes]\n")
	for _, ref := range ordered {
		fmt.Fprintf(&b, "\tsecluded = %s\n", ref)
	}
	for _, remote := range remotes {
		fmt.Fprintf(&b, "[remote %q]\n", remote)
		for _, ref := range ordered {
			fmt.Fprintf(&b, "\tpush = ^%s\n", ref)
		}
	}
	staged := file + ".tmp"
	if err := os.WriteFile(staged, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(staged, file)
}

func (s *Store) ensureLocalInclude(ctx context.Context) error {
	includes, err := s.RecordsGit.ConfigGetAll(ctx, "include.path")
	if err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	if slices.Contains(includes, LocalPushInclude) {
		return nil
	}
	if err := s.RecordsGit.ConfigAdd(ctx, "include.path", LocalPushInclude); err != nil {
		return fmt.Errorf("seclude: %w", err)
	}
	return nil
}

// PublicRemoteReason formats the local reason for an answer on a public remote.
func PublicRemoteReason(remote string) string {
	return "public remote " + remote
}

// UnknownRemoteReason formats the local reason for an answer on a remote whose
// visibility could not be confirmed.
func UnknownRemoteReason(remote string) string {
	return "remote " + remote + " visibility unknown"
}

// RemoteAnswerName extracts the remote name from a remote-visibility answer
// reason.
func RemoteAnswerName(reason string) (string, bool) {
	if remote, ok := strings.CutPrefix(reason, "public remote "); ok && remote != "" {
		return remote, true
	}
	if rest, ok := strings.CutPrefix(reason, "remote "); ok {
		if remote, ok := strings.CutSuffix(rest, " visibility unknown"); ok && remote != "" {
			return remote, true
		}
	}
	return "", false
}

// Defaulted reports whether reason comes from a default rather than the
// explicit LocalLabel. A default never withholds an entity a remote already
// has: withholding it would freeze the remote copy at a stale tip.
func Defaulted(reason string) bool {
	return reason != "" && reason != "label "+LocalLabel
}

// NoticeableDefault reports whether reason is a local default worth announcing
// to the writer on write and sync.
func NoticeableDefault(reason string) bool {
	_, remoteAnswer := RemoteAnswerName(reason)
	return Defaulted(reason) && !remoteAnswer
}

// Published reports whether any remote's tracking namespace holds ref.
func (s *Store) Published(ctx context.Context, ref string) (bool, error) {
	parsed, err := refs.Parse(ref)
	if err != nil {
		return false, err
	}
	tracked, err := s.RecordsGit.Refs(ctx, "refs/cc-notes-sync/*/"+strings.TrimPrefix(refs.For(parsed.Kind, parsed.ID), refs.Namespace))
	if err != nil {
		return false, err
	}
	return len(tracked) > 0, nil
}

// PublishedOn reports whether remote's tracking namespace holds ref.
func (s *Store) PublishedOn(ctx context.Context, ref, remote string) (bool, error) {
	tracking, err := refs.Tracking(remote, ref)
	if err != nil {
		return false, err
	}
	_, err = s.Repo.Tip(ctx, tracking)
	if errors.Is(err, gitobj.ErrRefNotFound) {
		return false, nil
	}
	return err == nil, err
}

// ReconcileSeclusion refreshes the local push include for the currently wired
// remotes and secludes any unpublished answers kept local by them.
func (s *Store) ReconcileSeclusion(ctx context.Context) error {
	secluded, err := s.Secluded()
	if err != nil {
		return err
	}
	tips, err := s.Repo.ListPrefix(ctx, refs.Root(model.KindAnswer))
	if err != nil {
		return err
	}
	var add []string
	if len(tips) > 0 {
		checker, err := s.NewLocalChecker(ctx, false)
		if err != nil {
			return err
		}
		for ref := range tips {
			if secluded[ref] {
				continue
			}
			snap, err := s.Load(ctx, ref)
			if err != nil {
				return err
			}
			reason, err := checker.RepoReason(ctx, snap.Meta(), func(remote string) (bool, error) {
				return s.PublishedOn(ctx, ref, remote)
			})
			if err != nil {
				return err
			}
			if reason == "" {
				continue
			}
			if _, remoteAnswer := RemoteAnswerName(reason); !remoteAnswer && Defaulted(reason) {
				published, err := s.Published(ctx, ref)
				if err != nil {
					return err
				}
				if published {
					continue
				}
			}
			add = append(add, ref)
		}
	}
	if len(add) == 0 && len(secluded) == 0 {
		return nil
	}
	return s.Seclude(ctx, add, nil)
}

type keptLocalKey struct{}

type keptLocalNotices struct {
	w    io.Writer
	sent map[string]bool
}

// WithKeptLocalNotices makes every write under ctx that a local default keeps
// on this clone write one line to w, once per entity, naming the entity, the
// default, and the command that publishes it, since no other clone can read
// the entity until then.
func WithKeptLocalNotices(ctx context.Context, w io.Writer) context.Context {
	return context.WithValue(ctx, keptLocalKey{}, &keptLocalNotices{w: w, sent: map[string]bool{}})
}

func announceKeptLocal(ctx context.Context, notice string) {
	n, ok := ctx.Value(keptLocalKey{}).(*keptLocalNotices)
	if !ok || notice == "" || n.sent[notice] {
		return
	}
	n.sent[notice] = true
	_, _ = io.WriteString(n.w, notice)
}

// track keeps ref's entry in the local push include in step with snap after a
// write, so a plain git push between writes never publishes a local entity.
// It refuses the write when a default would keep one of the added attachments
// local but ref is already published.
func (s *Store) track(ctx context.Context, ref string, snap model.Snapshot, added []model.Attachment) (notice string, err error) {
	checker, err := s.NewLocalChecker(ctx, false)
	if err != nil {
		return "", err
	}
	reason, err := checker.RepoReason(ctx, snap.Meta(), func(remote string) (bool, error) {
		return s.PublishedOn(ctx, ref, remote)
	})
	if err != nil {
		return "", err
	}
	if Defaulted(reason) {
		if _, remoteAnswer := RemoteAnswerName(reason); !remoteAnswer {
			published, err := s.Published(ctx, ref)
			if err != nil {
				return "", err
			}
			if published {
				if err := checker.policy.refuse(ref, added); err != nil {
					return "", err
				}
				reason = ""
			}
		}
		if NoticeableDefault(reason) {
			parsed, err := refs.Parse(ref)
			if err != nil {
				return "", err
			}
			id := parsed.ID.Short()
			notice = fmt.Sprintf("cc-notes: kept local by default: %s %s, %s; no other clone can read it until you publish it with `ccn local unmark %s`\n", parsed.Kind, id, reason, id)
		}
	}
	local := reason != ""
	secluded, err := s.Secluded()
	if err != nil {
		return "", err
	}
	switch {
	case local && !secluded[ref]:
		return notice, s.Seclude(ctx, []string{ref}, nil)
	case !local && secluded[ref]:
		return notice, s.Seclude(ctx, nil, []string{ref})
	}
	return notice, nil
}

func (p LocalPolicy) refuse(ref string, added []model.Attachment) error {
	for _, att := range added {
		if reason := p.attachmentReason(att); reason != "" {
			parsed, err := refs.Parse(ref)
			if err != nil {
				return err
			}
			return &LocalAttachmentError{ID: parsed.ID, Reason: reason}
		}
	}
	return nil
}
