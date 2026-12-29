// Package sync replicates the refs/cc-notes/ namespace between
// repositories. Install wires a remote's refspecs so plain git fetch and
// push carry entity refs alongside branches; Sync is the explicit engine:
// fetch into a per-remote tracking namespace, converge every ref by create,
// fast-forward, or union merge, then push — looping on contention, never
// forcing. Refs are never deleted: deletions do not propagate through
// refspecs, so a deleted ref would resurrect on the next fetch.
//
// Attachment content rides along over the LFS batch API: every referenced,
// locally-present object uploads before the ref push (a failure blocks the
// push — a remote ref never references content the server lacks). Sync never
// downloads content; a read fetches the object it needs. Sync is the only
// path holding the upload invariant: plain git push publishes entity refs
// through the installed refspec without uploading content.
package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/lfs"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/model"
)

const (
	// namespace holds the canonical entity refs; syncNamespace shadows it
	// per remote, outside refs/cc-notes/ so the wildcard push refspec never
	// republishes tracking state.
	namespace     = "refs/cc-notes/"
	syncNamespace = "refs/cc-notes-sync/"
	// Namespace is the prefix a whole-namespace Prefixed converges.
	Namespace = namespace
	// maxRounds bounds the fetch-reconcile-push loop against a remote that
	// keeps moving under us.
	maxRounds = 5
	// maxRefAttempts bounds per-ref compare-and-swap retries against
	// concurrent local writers.
	maxRefAttempts = 16
	// refConcurrency bounds the per-ref fan-out of reconcile.
	refConcurrency  = 8
	createBatch     = 4096
	smallFetchLimit = 64
	// contendedBackoffBase scales the jitter before a round that follows a
	// push another writer beat.
	contendedBackoffBase = 250 * time.Millisecond
	pushArgBudget        = 256 << 10
	// checkpointPushBatch bounds the checkpoints one leased push carries, each
	// a lease and a refspec of about 300 bytes, inside pushArgBudget.
	checkpointPushBatch = 512
)

// pushRefBatch bounds the refs one push carries. A host advertising many refs
// spends a fixed few seconds per push and a fraction of a second per ref it
// updates, so a bounded batch lands in about a minute.
var pushRefBatch = 256

var (
	// ErrSyncContended reports a Sync that exhausted its rounds, or a ref
	// that never settled under concurrent writers.
	ErrSyncContended = errors.New("sync contended")
	// ErrRemoteNotFound reports a remote name with no configuration.
	ErrRemoteNotFound = errors.New("remote not configured")
	// ErrRefsRejected reports a Sync whose remote refused some refs; every
	// other ref still pushed.
	ErrRefsRejected = errors.New("refs rejected")
	// ErrObjectsUnavailable reports a Sync that deferred refs whose objects
	// the remote did not send; every other ref still converged and pushed.
	ErrObjectsUnavailable = errors.New("objects unavailable")
)

// Report tallies one Sync run.
type Report struct {
	// Created counts local refs created from remote-only refs.
	Created int
	// FastForwarded counts local refs fast-forwarded to a remote tip.
	FastForwarded int
	// Merged counts union merge commits written for diverged tips.
	Merged int
	// Pushed counts the refs that differed from the remote view when the
	// final push succeeded: the refs that push created or updated.
	Pushed int
	// Reconciled counts the refs handed to ensure across every round: the
	// scope the sync actually folded. An unchanged remote reconciles nothing.
	Reconciled int
	// Rounds counts fetch-reconcile-push rounds run; 1 is a clean pass.
	Rounds int
	// Uploaded counts attachment objects uploaded to the remote LFS
	// endpoint before the ref push.
	Uploaded int
	// Withheld counts the refs in this run's scope that exist on this clone and
	// that the final round kept off the remote.
	Withheld int
	// Held counts the local refs the final round left unpushed because an
	// attachment they reference failed to upload; every other ref pushed.
	Held int
	// Deferred counts the remote refs the final round left unfolded and
	// unpushed because the remote did not send objects their chains lack.
	Deferred int
	// QueuedBehind names the process holding this sync's turn when the run
	// found another sync of the same remote and prefix running and left the
	// work to it, which syncs again before it exits. A run that took the turn
	// leaves it empty.
	QueuedBehind string
}

// outcome reports what one advance attempt did to a ref.
type outcome int

const (
	refKept outcome = iota
	refCreated
	refFastForwarded
	refMerged
)

// engine carries one Sync run's handles and counters; the atomic counters
// absorb the reconcile fan-out, while the LFS state and transfer tallies are
// touched only by the single-goroutine transfer phases.
type engine struct {
	store  *store.Store
	remote string
	full   bool
	prefix string

	// authority serializes the reconcile workers' authority reads and writes,
	// so a worker waits on a sibling for as long as it takes instead of failing
	// with managed.ErrBusy behind its own process.
	authority stdsync.Mutex

	created       atomic.Int64
	fastForwarded atomic.Int64
	merged        atomic.Int64
	reconciled    atomic.Int64

	// endpoint is the remote's LFS endpoint, discovered once per run on the
	// first transfer; endpointSet distinguishes it from the zero value.
	endpoint    lfs.Endpoint
	endpointSet bool
	// clients holds one lazily-built client per LFS operation.
	clients  map[string]*lfs.Client
	uploaded int
	withheld int
	// blocked holds the refs referencing an attachment the current round
	// failed to upload, uploadErr that failure, and held how many pending
	// refs the round's push left out for it.
	blocked   map[string]bool
	uploadErr error
	held      int
	// deferred maps each ref the current round could not hydrate to the
	// fetch failure that left it out.
	deferred map[string]error
	// rejected maps each ref the current round's push left out because the
	// remote refused it alone to that refusal.
	rejected map[string]error
	// outgoing maps each ref the current round's push carries to its local tip
	// and the tip the remote last showed.
	outgoing map[string]gitcmd.RefUpdate
	// wanted reports whether another sync of this turn's key was requested
	// since the turn began, so the push yields after its current batch.
	wanted  func() (bool, error)
	checker *store.LocalChecker
}

// Sync converges the local refs/cc-notes/ namespace with remote and pushes
// the result. Each round captures the tracking view before and after the
// fetch and reconciles only the refs the remote moved — plus any with no
// local copy — folding through the store's cache; create, fast-forward, or
// union merge, never a clobber. A non-fast-forward push means the remote
// moved mid-round: the next round merges the new tips. full forces a
// whole-namespace reconcile each round, the escape hatch when the scoped
// scan is suspect, and re-asks the LFS server about every attachment the
// upload log already confirms. Exhausting maxRounds fails wrapping
// ErrSyncContended; an unconfigured remote fails wrapping ErrRemoteNotFound.
//
// Referenced, locally-present attachment objects upload each round before
// the push; a failed upload holds back only the refs referencing the failed
// objects, every other ref pushes, and the run then fails naming each held
// reference.
//
// A remote ref whose chain needs objects the remote will not send stays
// unfolded and unpushed for the round while every other ref converges; the
// run then fails wrapping ErrObjectsUnavailable, naming each deferred ref,
// and the next sync retries it.
func Sync(ctx context.Context, s *store.Store, remote string, full bool) (Report, error) {
	return Prefixed(ctx, s, remote, full, namespace)
}

// Prefixed is Sync over only the refs whose names start with prefix, such
// as one ledger's ref: it lists, fetches, folds, pushes, and moves the
// attachments of those refs alone, so converging one entity never waits on
// the whole namespace. A prefix outside refs/cc-notes/ is an error. One
// process at a time syncs a prefix: a call while another runs returns at once
// with the holder in QueuedBehind, and the running one syncs again before it
// returns, stopping its push after the batch in flight so the next run plans
// afresh.
func Prefixed(ctx context.Context, s *store.Store, remote string, full bool, prefix string) (Report, error) {
	if !strings.HasPrefix(prefix, namespace) {
		return Report{}, fmt.Errorf("sync %s: prefix %q is outside %s", remote, prefix, namespace)
	}
	if err := s.CheckRecords(); err != nil {
		return Report{}, fmt.Errorf("sync %s: %w", remote, err)
	}
	if err := ensureRemote(ctx, s.RecordsGit, remote); err != nil {
		return Report{}, fmt.Errorf("sync %s: %w", remote, err)
	}
	turn, holder, err := s.TakeSyncTurn(trackingLockKey(remote, prefix))
	if err != nil {
		return Report{}, fmt.Errorf("sync %s: %w", remote, err)
	}
	if turn == nil {
		return Report{QueuedBehind: holder}, nil
	}
	var total Report
	for turn != nil {
		report, err := converge(ctx, s, remote, full, prefix, turn.Wanted)
		total = total.plus(report)
		if err != nil {
			return total, errors.Join(err, turn.Close())
		}
		if turn, err = turn.Next(); err != nil {
			return total, fmt.Errorf("sync %s: %w", remote, err)
		}
	}
	return total, nil
}

func (r Report) plus(o Report) Report {
	return Report{
		Created:       r.Created + o.Created,
		FastForwarded: r.FastForwarded + o.FastForwarded,
		Merged:        r.Merged + o.Merged,
		Pushed:        r.Pushed + o.Pushed,
		Reconciled:    r.Reconciled + o.Reconciled,
		Rounds:        r.Rounds + o.Rounds,
		Uploaded:      r.Uploaded + o.Uploaded,
		Withheld:      o.Withheld,
		Held:          o.Held,
		Deferred:      o.Deferred,
	}
}

func converge(ctx context.Context, s *store.Store, remote string, full bool, prefix string, wanted func() (bool, error)) (Report, error) {
	checker, err := s.NewLocalChecker(ctx, true)
	if err != nil {
		return Report{}, fmt.Errorf("sync %s: %w", remote, err)
	}
	e := &engine{store: s, remote: remote, full: full, prefix: prefix, wanted: wanted, checker: checker}
	trackingPrefix := syncNamespace + remote + "/"
	trackingScope := trackingPrefix + strings.TrimPrefix(prefix, namespace)
	fetchSpec := "+" + prefix + "*:" + trackingScope + "*"
	for round := 1; round <= maxRounds; round++ {
		refreshed, err := refreshTracking(ctx, s, remote, prefix, trackingPrefix, trackingScope, fetchSpec)
		switch {
		case errors.Is(err, gitcmd.ErrCASMismatch):
			continue
		case err != nil:
			return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
		}
		before, after := refreshed.before, refreshed.after
		scope := after
		var localRaw map[string]model.SHA
		if !full {
			scope, localRaw, err = e.changed(ctx, before, after)
			if err != nil {
				return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
			}
		}
		if err := e.hydrate(ctx, scope); err != nil {
			return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
		}
		if err := e.reconcile(ctx, scope, localRaw); err != nil {
			return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
		}
		var reusableLocal map[string]model.SHA
		if len(scope) == 0 && localRaw != nil {
			reusableLocal = localRaw
		}
		pending, secluded, err := e.pending(ctx, after, reusableLocal)
		if err != nil {
			return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
		}
		if err := e.uploadAttachments(ctx, secluded); err != nil {
			return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
		}
		unblocked := slices.DeleteFunc(slices.Clone(pending), func(ref string) bool { return e.blocked[ref] })
		e.held = len(pending) - len(unblocked)
		pending = unblocked
		switch pushed, err := e.push(ctx, pending); {
		case err == nil:
			var reusableCheckpoints map[string]model.SHA
			if len(scope) == 0 && !refreshed.fetched && pushed == 0 && e.withheld == 0 {
				reusableCheckpoints = refreshed.localCheckpoints
			}
			if err := e.pushCheckpoints(ctx, refreshed.checkpoints, reusableCheckpoints, secluded); err != nil {
				return e.report(round, pushed), fmt.Errorf("sync %s: %w", remote, err)
			}
			return e.finish(round, pushed)
		case errors.Is(err, gitcmd.ErrNonFastForward):
			if err := contendedBackoff(ctx, round); err != nil {
				return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
			}
		default:
			return e.report(round, 0), fmt.Errorf("sync %s: %w", remote, err)
		}
	}
	return e.report(maxRounds, 0), fmt.Errorf("sync %s: %w: %d rounds exhausted", remote, ErrSyncContended, maxRounds)
}

// finish returns the run's final report once the push loop has converged. A
// held upload, a refused ref, or a deferred ref is the run's error while the
// report still carries the pushes that landed: refs published, the rest named,
// exit non-zero.
func (e *engine) finish(round, pushed int) (Report, error) {
	var errs []error
	if e.uploadErr != nil {
		errs = append(errs, fmt.Errorf("held %d refs to the next sync: %w", e.held, e.uploadErr))
	}
	if len(e.rejected) > 0 {
		causes := make([]error, 0, len(e.rejected))
		for _, ref := range slices.Sorted(maps.Keys(e.rejected)) {
			causes = append(causes, fmt.Errorf("%s: %w", ref, e.rejected[ref]))
		}
		errs = append(errs, fmt.Errorf("%w: the remote refused %d refs: %w", ErrRefsRejected, len(e.rejected), errors.Join(causes...)))
	}
	if len(e.deferred) > 0 {
		causes := make([]error, 0, len(e.deferred))
		for _, ref := range slices.Sorted(maps.Keys(e.deferred)) {
			causes = append(causes, fmt.Errorf("%s: %w", ref, e.deferred[ref]))
		}
		errs = append(errs, fmt.Errorf("%w: deferred %d refs to the next sync: %w", ErrObjectsUnavailable, len(e.deferred), errors.Join(causes...)))
	}
	if len(errs) > 0 {
		return e.report(round, pushed), fmt.Errorf("sync %s: %w", e.remote, errors.Join(errs...))
	}
	return e.report(round, pushed), nil
}

func (e *engine) report(rounds, pushed int) Report {
	return Report{
		Created:       int(e.created.Load()),
		FastForwarded: int(e.fastForwarded.Load()),
		Merged:        int(e.merged.Load()),
		Pushed:        pushed,
		Reconciled:    int(e.reconciled.Load()),
		Rounds:        rounds,
		Uploaded:      e.uploaded,
		Withheld:      e.withheld,
		Held:          e.held,
		Deferred:      len(e.deferred),
	}
}

type trackingRefresh struct {
	before           map[string]model.SHA
	after            map[string]model.SHA
	checkpoints      map[string]model.SHA
	localCheckpoints map[string]model.SHA
	fetched          bool
}

func refreshTracking(ctx context.Context, s *store.Store, remote, prefix, trackingPrefix, trackingScope, fetchSpec string) (_ trackingRefresh, err error) {
	defer Phase(ctx, "fetching "+prefix+" from "+remote)()
	checkpointScope := refs.CheckpointOf(prefix)
	listed, err := s.RecordsGit.LsRemote(ctx, remote, prefix, checkpointScope)
	if err != nil {
		return trackingRefresh{}, err
	}
	checkpoints := make(map[string]model.SHA)
	for ref, tip := range listed {
		if strings.HasPrefix(ref, refs.CheckpointNamespace) {
			checkpoints[ref] = tip
			delete(listed, ref)
		}
	}
	lock, err := s.TrackingLock(ctx, trackingLockKey(remote, prefix))
	if err != nil {
		return trackingRefresh{}, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	checkpointTracking := refs.CheckpointTracking(remote, checkpointScope)
	if err := s.CheckRecords(); err != nil {
		return trackingRefresh{}, err
	}
	allLocal, err := s.Repo.ListPrefixes(ctx, trackingScope, checkpointScope, checkpointTracking)
	if err != nil {
		return trackingRefresh{}, err
	}
	if err := s.CheckRecords(); err != nil {
		return trackingRefresh{}, err
	}
	tracking := make(map[string]model.SHA)
	localCheckpoints := make(map[string]model.SHA)
	localCheckpointTracking := make(map[string]model.SHA)
	for ref, tip := range allLocal {
		switch {
		case strings.HasPrefix(ref, trackingScope):
			tracking[ref] = tip
		case strings.HasPrefix(ref, checkpointScope):
			localCheckpoints[ref] = tip
		case strings.HasPrefix(ref, checkpointTracking):
			localCheckpointTracking[ref] = tip
		}
	}
	before, err := parseTrackingMap(tracking)
	if err != nil {
		return trackingRefresh{}, err
	}
	fetchedCheckpoints := make(map[string]string)
	for ref, tip := range checkpoints {
		if localCheckpoints[ref] != tip {
			fetchedCheckpoints[ref] = refs.CheckpointTracking(remote, ref)
		}
	}
	var changed []string
	matched := 0
	for ref, tip := range listed {
		got, ok := tracking[trackingPrefix+strings.TrimPrefix(ref, namespace)]
		if ok {
			matched++
		}
		if !ok || got != tip {
			changed = append(changed, ref)
		}
	}
	baseAfter := before
	if matched < len(tracking) {
		var deletes []gitcmd.RefUpdate
		for tref, tip := range tracking {
			canonical := namespace + strings.TrimPrefix(tref, trackingPrefix)
			if _, ok := listed[canonical]; !ok {
				deletes = append(deletes, gitcmd.RefUpdate{Ref: tref, Old: tip})
			}
		}
		if len(deletes) > 0 {
			if err := s.RecordsGit.Holding(lock).UpdateRefs(ctx, deletes); err != nil {
				return trackingRefresh{}, err
			}
			baseAfter = maps.Clone(before)
			for _, d := range deletes {
				delete(tracking, d.Ref)
				delete(baseAfter, namespace+strings.TrimPrefix(d.Ref, trackingPrefix))
			}
		}
	}
	smallFetch := len(changed) > 0 && len(changed) <= smallFetchLimit
	fullEntityFetch := len(changed) > smallFetchLimit
	var specs []string
	var fetchTracked map[string]model.SHA
	switch {
	case smallFetch:
		slices.Sort(changed)
		specs = make([]string, 0, len(changed)+1)
		fetchTracked = make(map[string]model.SHA, len(changed)+len(localCheckpointTracking))
		for _, ref := range changed {
			tref := trackingPrefix + strings.TrimPrefix(ref, namespace)
			specs = append(specs, "+"+ref+":"+tref)
			if old, ok := tracking[tref]; ok {
				fetchTracked[tref] = old
			}
		}
	case fullEntityFetch:
		specs = append(specs, fetchSpec)
		fetchTracked = tracking
	}
	if len(fetchedCheckpoints) > 0 {
		specs = append(specs, "+"+checkpointScope+"*:"+checkpointTracking+"*")
		if fetchTracked == nil {
			fetchTracked = localCheckpointTracking
		} else {
			for ref, tip := range localCheckpointTracking {
				fetchTracked[ref] = tip
			}
		}
	}
	if len(specs) == 0 {
		return trackingRefresh{
			before:           before,
			after:            baseAfter,
			checkpoints:      checkpoints,
			localCheckpoints: localCheckpoints,
		}, nil
	}
	if err := s.RecordsGit.Holding(lock).FetchTracked(ctx, remote, fetchTracked, specs...); err != nil {
		if smallFetch && errors.Is(err, gitcmd.ErrRemoteRefNotFound) {
			return trackingRefresh{}, fmt.Errorf("%w: %w", gitcmd.ErrCASMismatch, err)
		}
		return trackingRefresh{}, err
	}
	if err := s.AdoptCheckpoints(ctx, fetchedCheckpoints); err != nil {
		return trackingRefresh{}, err
	}
	var after map[string]model.SHA
	switch {
	case fullEntityFetch:
		after, err = trackingView(ctx, s, trackingScope)
		if err != nil {
			return trackingRefresh{}, err
		}
	case smallFetch:
		after = maps.Clone(baseAfter)
		for _, ref := range changed {
			if _, err := refs.Parse(ref); err != nil {
				return trackingRefresh{}, fmt.Errorf("remote ref: %w", err)
			}
			tref := trackingPrefix + strings.TrimPrefix(ref, namespace)
			tip, err := s.Repo.Tip(ctx, tref)
			if errors.Is(err, gitobj.ErrRefNotFound) {
				delete(after, ref)
				continue
			}
			if err != nil {
				return trackingRefresh{}, err
			}
			after[ref] = tip
		}
		if err := s.CheckRecords(); err != nil {
			return trackingRefresh{}, err
		}
	default:
		after = baseAfter
	}
	return trackingRefresh{
		before:           before,
		after:            after,
		checkpoints:      checkpoints,
		localCheckpoints: localCheckpoints,
		fetched:          true,
	}, nil
}

func (e *engine) pushCheckpoints(ctx context.Context, listed, local map[string]model.SHA, secluded map[string]bool) error {
	if local == nil {
		var err error
		local, err = e.store.Repo.ListPrefix(ctx, refs.CheckpointOf(e.prefix))
		if err != nil {
			return err
		}
	}
	var updates []gitcmd.RefUpdate
	for _, ref := range slices.Sorted(maps.Keys(local)) {
		if secluded[namespace+strings.TrimPrefix(ref, refs.CheckpointNamespace)] {
			continue
		}
		if local[ref] != listed[ref] {
			updates = append(updates, gitcmd.RefUpdate{Ref: ref, New: local[ref], Old: listed[ref]})
		}
	}
	if len(updates) == 0 {
		return nil
	}
	defer Phase(ctx, fmt.Sprintf("pushing %d checkpoints", len(updates)))()
	for batch := range slices.Chunk(updates, checkpointPushBatch) {
		if err := e.store.RecordsGit.PushLeased(ctx, e.remote, batch); err != nil {
			return err
		}
	}
	return nil
}

func trackingLockKey(remote, prefix string) string {
	if prefix == namespace {
		return remote
	}
	return remote + " " + prefix
}

func recordRefs(ctx context.Context, s *store.Store, prefix string) (map[string]model.SHA, error) {
	if err := s.CheckRecords(); err != nil {
		return nil, err
	}
	tips, err := s.Repo.ListPrefix(ctx, prefix)
	if err != nil {
		return nil, err
	}
	if err := s.CheckRecords(); err != nil {
		return nil, err
	}
	return tips, nil
}

func parseTrackingMap(tracking map[string]model.SHA) (map[string]model.SHA, error) {
	view := make(map[string]model.SHA, len(tracking))
	for name, tip := range tracking {
		_, canonical, err := refs.ParseTracking(name)
		if err != nil {
			return nil, err
		}
		if _, err := refs.Parse(canonical); err != nil {
			return nil, fmt.Errorf("remote ref: %w", err)
		}
		view[canonical] = tip
	}
	return view, nil
}

func trackingView(ctx context.Context, s *store.Store, trackingPrefix string) (map[string]model.SHA, error) {
	tracking, err := recordRefs(ctx, s, trackingPrefix)
	if err != nil {
		return nil, err
	}
	return parseTrackingMap(tracking)
}

func (e *engine) hydrate(ctx context.Context, scope map[string]model.SHA) error {
	e.deferred = make(map[string]error)
	if len(scope) == 0 {
		return nil
	}
	defer Phase(ctx, "fetching the objects the remote's refs need")()
	return e.hydrateRefs(ctx, scope, slices.Sorted(maps.Keys(scope)))
}

func (e *engine) hydrateRefs(ctx context.Context, scope map[string]model.SHA, names []string) error {
	tips := make([]model.SHA, len(names))
	for i, ref := range names {
		tips[i] = scope[ref]
	}
	git := e.store.RecordsGit
	missing, err := git.MissingObjects(ctx, tips)
	if err != nil || len(missing) == 0 {
		return err
	}
	err = git.FetchObjects(ctx, e.remote, missing)
	switch {
	case err == nil:
		return nil
	case len(names) == 1:
		e.deferred[names[0]] = err
		return nil
	}
	half := len(names) / 2
	if err := e.hydrateRefs(ctx, scope, names[:half]); err != nil {
		return err
	}
	return e.hydrateRefs(ctx, scope, names[half:])
}

func (e *engine) reconcile(ctx context.Context, scope, local map[string]model.SHA) error {
	if len(scope) == 0 {
		return nil
	}
	defer Phase(ctx, fmt.Sprintf("folding %d refs", len(scope)))()
	if local == nil {
		var err error
		local, err = e.store.Repo.ListPrefix(ctx, e.prefix)
		if err != nil {
			return err
		}
	}
	var ordered, absent []string
	for _, ref := range slices.Sorted(maps.Keys(scope)) {
		if _, deferred := e.deferred[ref]; deferred {
			continue
		}
		e.reconciled.Add(1)
		if _, found := local[ref]; found {
			ordered = append(ordered, ref)
		} else {
			absent = append(absent, ref)
		}
	}
	var failed []error
	if len(absent) > 0 {
		left, err := e.create(ctx, scope, absent)
		ordered = append(ordered, left...)
		failed = append(failed, err)
	}
	errs := make([]error, len(ordered))
	var g errgroup.Group
	g.SetLimit(refConcurrency)
	for i, ref := range ordered {
		g.Go(func() error {
			if err := e.ensure(ctx, ref, scope[ref]); err != nil {
				errs[i] = fmt.Errorf("reconcile %s: %w", ref, err)
			}
			return errs[i]
		})
	}
	if err := g.Wait(); err != nil {
		failed = append(failed, errs...)
	}
	return errors.Join(failed...)
}

func (e *engine) create(ctx context.Context, scope map[string]model.SHA, names []string) ([]string, error) {
	var left []string
	var errs []error
	for start := 0; start < len(names); start += createBatch {
		if err := ctx.Err(); err != nil {
			return left, errors.Join(append(errs, err)...)
		}
		end := min(start+createBatch, len(names))
		batchLeft, err := e.createBatch(ctx, scope, names[start:end])
		left = append(left, batchLeft...)
		if err != nil {
			if errors.Is(err, store.ErrBindingChanged) {
				for _, ref := range names[start:] {
					errs = append(errs, fmt.Errorf("reconcile %s: %w", ref, err))
				}
				return left, errors.Join(errs...)
			}
			return left, errors.Join(append(errs, err)...)
		}
	}
	return left, errors.Join(errs...)
}

func (e *engine) createBatch(ctx context.Context, scope map[string]model.SHA, names []string) ([]string, error) {
	var left []string
	remaining := names
	for len(remaining) > 0 {
		if err := ctx.Err(); err != nil {
			return left, err
		}
		if len(remaining) == 1 {
			return append(left, remaining...), nil
		}
		updates := make([]gitcmd.RefUpdate, len(remaining))
		for i, ref := range remaining {
			updates[i] = gitcmd.RefUpdate{Ref: ref, New: scope[ref]}
		}
		e.authority.Lock()
		err := e.store.PublishFetchedRefs(ctx, updates)
		e.authority.Unlock()
		if err == nil || store.Published(err) {
			e.created.Add(int64(len(remaining)))
			return left, err
		}
		var foldErr *store.RefFoldError
		if errors.As(err, &foldErr) {
			if idx := slices.Index(remaining, foldErr.Ref); idx >= 0 {
				left = append(left, foldErr.Ref)
				remaining = slices.Delete(slices.Clone(remaining), idx, idx+1)
				continue
			}
		}
		if errors.Is(err, gitcmd.ErrCASMismatch) {
			half := len(remaining) / 2
			low, lowErr := e.createBatch(ctx, scope, remaining[:half])
			high, highErr := e.createBatch(ctx, scope, remaining[half:])
			return append(append(left, low...), high...), errors.Join(lowErr, highErr)
		}
		return left, err
	}
	return left, nil
}

func (e *engine) changed(ctx context.Context, before, after map[string]model.SHA) (map[string]model.SHA, map[string]model.SHA, error) {
	local, err := e.store.ManagedTips(ctx, e.prefix)
	if err != nil {
		return nil, nil, err
	}
	raw, err := recordRefs(ctx, e.store, e.prefix)
	if err != nil {
		return nil, nil, err
	}
	scope := make(map[string]model.SHA, len(after))
	for ref, tip := range after {
		if before[ref] != tip || raw[ref] != local[ref] {
			scope[ref] = tip
			continue
		}
		localTip, ok := local[ref]
		if !ok {
			scope[ref] = tip
			continue
		}
		if localTip == tip {
			continue
		}
		contains, err := e.store.Repo.IsAncestor(ctx, tip, localTip)
		if err != nil {
			return nil, nil, err
		}
		if !contains {
			scope[ref] = tip
		}
	}
	return scope, raw, nil
}

func (e *engine) pending(ctx context.Context, remoteView, local map[string]model.SHA) ([]string, map[string]bool, error) {
	if local == nil {
		var err error
		local, err = recordRefs(ctx, e.store, e.prefix)
		if err != nil {
			return nil, nil, err
		}
	}
	secluded, err := e.store.Secluded()
	if err != nil {
		return nil, nil, err
	}
	answerRoot := refs.Root(model.KindAnswer)
	effective := maps.Clone(secluded)
	var add, release, pending []string
	e.outgoing = make(map[string]gitcmd.RefUpdate)
	for ref, tip := range local {
		if secluded[ref] && !strings.HasPrefix(ref, answerRoot) {
			continue
		}
		if remoteView[ref] == tip && !secluded[ref] {
			continue
		}
		if _, deferred := e.deferred[ref]; deferred {
			continue
		}
		snap, err := e.store.Load(ctx, ref)
		if err != nil {
			return nil, nil, err
		}
		meta := snap.Meta()
		_, publishedHere := remoteView[ref]
		targetReason, err := e.checker.RemoteReason(ctx, meta, e.remote, publishedHere)
		if err != nil {
			return nil, nil, err
		}
		publishedAny := publishedHere
		if !publishedAny && store.Defaulted(e.checker.Policy().Reason(meta)) {
			publishedAny, err = e.store.Published(ctx, ref)
			if err != nil {
				return nil, nil, err
			}
		}
		repoReason, err := e.checker.RepoReason(ctx, meta, publishedAny)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case repoReason != "" && !secluded[ref]:
			add = append(add, ref)
			secluded[ref] = true
		case repoReason == "" && secluded[ref]:
			release = append(release, ref)
			delete(secluded, ref)
		}
		if targetReason != "" {
			effective[ref] = true
			continue
		}
		delete(effective, ref)
		if remoteView[ref] == tip {
			continue
		}
		pending = append(pending, ref)
		e.outgoing[ref] = gitcmd.RefUpdate{Ref: ref, New: tip, Old: remoteView[ref]}
	}
	if len(add) > 0 || len(release) > 0 {
		if err := e.store.Seclude(ctx, add, release); err != nil {
			return nil, nil, err
		}
	}
	e.withheld = 0
	for ref := range local {
		if effective[ref] {
			e.withheld++
		}
	}
	slices.SortFunc(pending, func(a, b string) int {
		if created := e.outgoing[a].Old == ""; created != (e.outgoing[b].Old == "") {
			if created {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return pending, effective, nil
}

// contendedBackoff waits a jittered span that doubles per round before the
// round after a push another writer beat, so writers racing on one ref, such
// as a shared ledger, spread out instead of colliding again.
func contendedBackoff(ctx context.Context, round int) error {
	//nolint:gosec // G404: retry jitter is timing, not security.
	wait := time.Duration(rand.Int64N(int64(contendedBackoffBase << round)))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// push pushes pending in batches and returns how many refs landed. Once a
// batch lands while another sync of this turn is wanted, it stops: the turn's
// next run plans afresh, new refs first, and pushes the rest.
func (e *engine) push(ctx context.Context, pending []string) (pushed int, err error) {
	defer Phase(ctx, fmt.Sprintf("pushing %d refs", len(pending)))()
	e.rejected = make(map[string]error)
	if len(pending) == 0 {
		return 0, nil
	}
	lock, err := e.store.TrackingLock(ctx, trackingLockKey(e.remote, e.prefix))
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	git := e.store.RecordsGit.Holding(lock)
	split := slices.IndexFunc(pending, func(ref string) bool { return e.outgoing[ref].Old != "" })
	if split < 0 {
		split = len(pending)
	}
	for _, batch := range slices.Concat(pushBatches(pending[:split]), pushBatches(pending[split:])) {
		if pushed > 0 {
			wanted, err := e.wanted()
			if err != nil {
				return pushed - len(e.rejected), err
			}
			if wanted {
				break
			}
		}
		if err := e.pushRefs(ctx, git, batch); err != nil {
			return pushed - len(e.rejected), err
		}
		pushed += len(batch)
	}
	return pushed - len(e.rejected), nil
}

func (e *engine) pushRefs(ctx context.Context, git gitcmd.Held, refs []string) error {
	updates := make([]gitcmd.RefUpdate, len(refs))
	for i, ref := range refs {
		updates[i] = e.outgoing[ref]
	}
	err := git.PushUpdates(ctx, e.remote, updates)
	switch {
	case !errors.Is(err, gitcmd.ErrRemoteRejected):
		return err
	case len(refs) == 1:
		e.rejected[refs[0]] = err
		return nil
	}
	half := len(refs) / 2
	if err := e.pushRefs(ctx, git, refs[:half]); err != nil {
		return err
	}
	return e.pushRefs(ctx, git, refs[half:])
}

func pushBatches(pending []string) [][]string {
	var batches [][]string
	start, size := 0, 0
	for i, ref := range pending {
		if i > start && (size+len(ref) > pushArgBudget || i-start == pushRefBatch) {
			batches = append(batches, pending[start:i])
			start, size = i, 0
		}
		size += len(ref)
	}
	if start < len(pending) {
		batches = append(batches, pending[start:])
	}
	return batches
}

// ensure folds tip into ref and tallies what it took.
func (e *engine) ensure(ctx context.Context, ref string, tip model.SHA) error {
	result, err := ensureContains(ctx, e.store, &e.authority, ref, tip)
	if err != nil {
		return err
	}
	switch result {
	case refCreated:
		e.created.Add(1)
	case refFastForwarded:
		e.fastForwarded.Add(1)
	case refMerged:
		e.merged.Add(1)
	case refKept:
	}
	return nil
}

// ensureContains retries advance under compare-and-swap contention, with
// jittered backoff between attempts, until ref's chain contains tip, failing
// with ErrSyncContended when the ref never settles.
func ensureContains(ctx context.Context, s *store.Store, authority *stdsync.Mutex, ref string, tip model.SHA) (outcome, error) {
	var lastErr error
	for attempt := range maxRefAttempts {
		if attempt > 0 {
			if err := store.Backoff(ctx, attempt); err != nil {
				return refKept, err
			}
		}
		result, err := advance(ctx, s, authority, ref, tip)
		switch {
		case err == nil:
			return result, nil
		case errors.Is(err, gitcmd.ErrCASMismatch):
			lastErr = err
		default:
			return refKept, err
		}
	}
	return refKept, fmt.Errorf("%w: %s never settled: %w", ErrSyncContended, ref, lastErr)
}

// advance makes one attempt at folding tip into ref: it creates a missing
// ref at tip, keeps a ref already containing tip, fast-forwards a ref tip
// descends from, and union-merges a diverged ref, holding authority across
// every authority read and write. A concurrent writer surfaces as
// gitcmd.ErrCASMismatch for the caller to retry.
func advance(ctx context.Context, s *store.Store, authority *stdsync.Mutex, ref string, tip model.SHA) (outcome, error) {
	current, err := s.Repo.Tip(ctx, ref)
	if errors.Is(err, gitobj.ErrRefNotFound) {
		authority.Lock()
		defer authority.Unlock()
		if err := s.PublishFetchedRefs(ctx, []gitcmd.RefUpdate{{Ref: ref, New: tip}}); err != nil {
			return refKept, err
		}
		return refCreated, nil
	}
	if err != nil {
		return refKept, err
	}
	if current == tip {
		authority.Lock()
		defer authority.Unlock()
		managedTips, err := s.ManagedTips(ctx, ref)
		if err != nil {
			return refKept, err
		}
		if managedTips[ref] == tip {
			return refKept, nil
		}
		return refKept, s.ImportFetchedRef(ctx, ref, tip)
	}
	contains, err := s.Repo.IsAncestor(ctx, tip, current)
	if err != nil {
		return refKept, err
	}
	if contains {
		return refKept, nil
	}
	behind, err := s.Repo.IsAncestor(ctx, current, tip)
	if err != nil {
		return refKept, err
	}
	authority.Lock()
	defer authority.Unlock()
	if behind {
		if err := s.PublishFetchedRefs(ctx, []gitcmd.RefUpdate{{Ref: ref, New: tip, Old: current}}); err != nil {
			return refKept, err
		}
		return refFastForwarded, nil
	}
	if _, err := s.Merge(ctx, ref, current, tip); err != nil {
		return refKept, err
	}
	return refMerged, nil
}

func ensureRemote(ctx context.Context, g gitcmd.Git, remote string) error {
	remotes, err := g.Remotes(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(remotes, remote) {
		return fmt.Errorf("%w: %q", ErrRemoteNotFound, remote)
	}
	return nil
}
