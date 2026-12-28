package kg

import (
	"context"
	"maps"
	"slices"

	"github.com/yasyf/cc-notes/internal/gitcmd"
)

const (
	// cochangeMinRevisions is the smallest revision count a path needs before
	// its coupling is measured: one shared commit between two paths each seen
	// once is a coincidence.
	cochangeMinRevisions = 2
	// cochangeMinWeight is the smallest coupling worth an edge.
	cochangeMinWeight = 0.2
	// cochangeCommitPaths caps how many scanned paths one commit may couple. A
	// commit that swept most of the graph's paths — a rename, a formatting
	// pass — couples none of them.
	cochangeCommitPaths = 32
	// cochangeWindow caps the commits the scan reads, newest first. --numstat
	// diffs every commit it reports, which is the build's dominant cost
	// (2.0 s of 2.5 s over ~100 matching commits in a large repository), and
	// coupling from far enough back is stale anyway.
	cochangeWindow = 1000
)

// pathHistory is one path's history volume: the commits that touched it, and
// the lines it gained and lost across them.
type pathHistory struct {
	revisions []int
	churn     int64
}

// cochangeLog reads the revision and churn history of paths in one git
// invocation scoped to exactly those paths. Scoping matters: an unscoped
// --numstat over a large repository diffs every file of every commit.
func cochangeLog(ctx context.Context, g gitcmd.Git, paths []string) (map[string]pathHistory, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	commits, err := g.NumstatLog(ctx, gitcmd.NumstatScope{Limit: cochangeWindow, Paths: paths})
	if err != nil {
		return nil, err
	}
	return foldCochange(commits, paths), nil
}

// foldCochange indexes each commit by its position in the scan and accumulates
// the requested paths' revisions and churn. Git reports a commit's whole
// numstat even under a pathspec, so paths outside the request are dropped.
func foldCochange(commits []gitcmd.CommitChurn, paths []string) map[string]pathHistory {
	wanted := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		wanted[p] = struct{}{}
	}
	history := make(map[string]pathHistory, len(paths))
	for revision, commit := range commits {
		for _, f := range commit.Files {
			if _, want := wanted[f.Path]; !want {
				continue
			}
			h := history[f.Path]
			if len(h.revisions) == 0 || h.revisions[len(h.revisions)-1] != revision {
				h.revisions = append(h.revisions, revision)
			}
			h.churn += int64(f.Added + f.Deleted)
			history[f.Path] = h
		}
	}
	return history
}

// addCochange couples every pair of path nodes that keep changing in the same
// commit and stamps each path node with its own revision count and churn.
//
// The coupling is advisory. A source file and its test always co-change, so
// the signal carries a structural false-positive rate: it may adjust a rank,
// never assert that two paths are related.
func (b *builder) addCochange(ctx context.Context, g gitcmd.Git) error {
	history, err := cochangeLog(ctx, g, b.pathValues())
	if err != nil {
		return err
	}
	b.applyCochange(history)
	return nil
}

// applyCochange stamps the scanned history onto the path nodes and emits the
// coupling edges it implies.
func (b *builder) applyCochange(history map[string]pathHistory) {
	for path, h := range history {
		node := b.nodes[PathNode(path)]
		node.Revisions, node.Churn = len(h.revisions), h.churn
		b.nodes[node.ID] = node
	}
	for pair, shared := range couplings(history) {
		a, z := history[pair[0]], history[pair[1]]
		if len(a.revisions) < cochangeMinRevisions || len(z.revisions) < cochangeMinRevisions {
			continue
		}
		weight := float64(shared) / float64(len(a.revisions)+len(z.revisions)-shared)
		if weight < cochangeMinWeight {
			continue
		}
		b.addEdge(Edge{
			From: PathNode(pair[0]), To: PathNode(pair[1]), Kind: EdgeCochange,
			Weight: weight, Derived: true, Advisory: true,
		})
	}
}

// couplings counts the revisions each pair of paths shares, keyed by the pair
// in sorted order.
func couplings(history map[string]pathHistory) map[[2]string]int {
	touched := map[int][]string{}
	for _, path := range slices.Sorted(maps.Keys(history)) {
		for _, revision := range history[path].revisions {
			touched[revision] = append(touched[revision], path)
		}
	}
	shared := map[[2]string]int{}
	for _, paths := range touched {
		if len(paths) < 2 || len(paths) > cochangeCommitPaths {
			continue
		}
		for i, a := range paths {
			for _, z := range paths[i+1:] {
				shared[[2]string{a, z}]++
			}
		}
	}
	return shared
}

// pathValues lists the repository paths the graph already holds a node for,
// sorted. They bound the scan: cc-notes couples the code its entities anchor,
// not the whole repository.
func (b *builder) pathValues() []string {
	var paths []string
	for _, n := range b.nodes {
		if n.Kind == NodePath {
			paths = append(paths, n.Value)
		}
	}
	slices.Sort(paths)
	return paths
}
