package gitobj

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/model"
)

// ReadCommit decodes one immutable commit without walking its parents or
// invoking the missing-history backfill hook.
func (r *Repo) ReadCommit(ctx context.Context, tip model.SHA) (_ model.PackCommit, resultErr error) {
	if !plumbing.IsHash(string(tip)) {
		return model.PackCommit{}, fmt.Errorf("invalid tip sha %q", tip)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beginRead(ctx)
	defer r.endRead(&resultErr)
	if err := r.refreshGraft(); err != nil {
		return model.PackCommit{}, err
	}
	if err := ctx.Err(); err != nil {
		return model.PackCommit{}, err
	}
	commit, err := r.lookupCommit(plumbing.NewHash(string(tip)))
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("read commit %s: %w", tip, err)
	}
	return r.packCommit(commit)
}

// ReadChain walks every commit reachable from tip breadth-first, deduplicated,
// and decodes each one's ops.json into a model.PackCommit. A missing object
// is fetched through the BackfillWith hook and the walk retried once; one
// still missing fails with ErrIncompleteChain, and a commit with no ops.json
// with ErrCorruptCommit.
func (r *Repo) ReadChain(ctx context.Context, tip model.SHA) ([]model.PackCommit, error) {
	return r.readChainWithBackfill(ctx, tip, nil)
}

// ReadChainFromCommit reuses a decoded head from ReadCommit while walking its
// reachable history, with ReadChain's missing-history backfill behavior.
func (r *Repo) ReadChainFromCommit(ctx context.Context, head model.PackCommit) ([]model.PackCommit, error) {
	return r.readChainWithBackfill(ctx, head.SHA, &head)
}

func (r *Repo) readChainWithBackfill(ctx context.Context, tip model.SHA, head *model.PackCommit) ([]model.PackCommit, error) {
	chain, err := r.readChain(ctx, tip, head)
	if r.backfill == nil || !errors.Is(err, ErrIncompleteChain) {
		return chain, err
	}
	if backfillErr := r.backfill(ctx, tip); backfillErr != nil {
		return nil, fmt.Errorf("%w: backfill: %w", err, backfillErr)
	}
	return r.readChain(ctx, tip, head)
}

func (r *Repo) readChain(ctx context.Context, tip model.SHA, head *model.PackCommit) (_ []model.PackCommit, resultErr error) {
	if !plumbing.IsHash(string(tip)) {
		return nil, fmt.Errorf("invalid tip sha %q", tip)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beginRead(ctx)
	defer r.endRead(&resultErr)
	if err := r.refreshGraft(); err != nil {
		return nil, err
	}
	start := plumbing.NewHash(string(tip))
	queue := []plumbing.Hash{start}
	seen := map[plumbing.Hash]bool{start: true}
	chain := make([]model.PackCommit, 0, 1)
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hash := queue[0]
		queue = queue[1:]
		var pc model.PackCommit
		if head != nil && hash == start {
			pc = *head
		} else {
			commit, err := r.lookupCommit(hash)
			if errors.Is(err, plumbing.ErrObjectNotFound) {
				return nil, fmt.Errorf("%w: commit %s %s", ErrIncompleteChain, hash, r.missingSuffix())
			}
			if err != nil {
				return nil, fmt.Errorf("read commit %s: %w", hash, err)
			}
			pc, err = r.packCommit(commit)
			if err != nil {
				return nil, err
			}
		}
		chain = append(chain, pc)
		for _, sha := range pc.Parents {
			parent := plumbing.NewHash(string(sha))
			if !seen[parent] {
				seen[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	return chain, nil
}

// LinearHistory walks first parents back from head while every commit has at
// most one, and returns the commits it passed newest first, head included:
// down to the root, or to the first commit below head that stop reports,
// which it leaves out. It reads parents from the commit-graph where one holds
// them, so a long chain costs no object reads. linear is false when the walk
// meets a merge first, or in a shallow repository, whose grafts it does not
// follow.
func (r *Repo) LinearHistory(ctx context.Context, head model.SHA, stop func(model.SHA) bool) (_ []model.SHA, linear bool, resultErr error) {
	if !plumbing.IsHash(string(head)) {
		return nil, false, fmt.Errorf("invalid head sha %q", head)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beginRead(ctx)
	defer r.endRead(&resultErr)
	if err := r.refreshAncestry(); err != nil {
		return nil, false, err
	}
	if len(r.shallow) > 0 {
		return nil, false, nil
	}
	hash := plumbing.NewHash(string(head))
	var walked []model.SHA
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		sha := model.SHA(hash.String())
		if len(walked) > 0 && stop(sha) {
			return walked, true, nil
		}
		walked = append(walked, sha)
		parents, ok := r.graphParents(hash)
		if !ok {
			commit, err := r.lookupCommit(hash)
			if err != nil {
				return nil, false, fmt.Errorf("read commit %s: %w", sha, err)
			}
			parents = commit.ParentHashes
		}
		switch len(parents) {
		case 0:
			return walked, true, nil
		case 1:
			hash = parents[0]
		default:
			return nil, false, nil
		}
	}
}

// Tip resolves ref (symbolic refs included) to the commit it points at. It
// fails with ErrRefNotFound when the ref does not exist.
func (r *Repo) Tip(ctx context.Context, ref string) (model.SHA, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	resolved, err := storer.ResolveReference(referenceLookup{ReferenceStorer: r.storage, repo: r, ctx: ctx}, plumbing.ReferenceName(ref))
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "", fmt.Errorf("%w: %s", ErrRefNotFound, ref)
	}
	if err != nil {
		return "", fmt.Errorf("resolve ref %s: %w", ref, err)
	}
	return model.SHA(resolved.Hash().String()), nil
}

// ListSymbolic returns every symbolic ref whose full name starts with prefix,
// mapped to the name of the ref it points at.
func (r *Repo) ListSymbolic(ctx context.Context, prefix string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	targets, err := retryEmptyRef(ctx, func() (map[string]string, error) {
		out := make(map[string]string)
		if err := r.walkReferencePrefixes(ctx, []string{prefix}, refSink{symbolic: out}); err != nil {
			return nil, err
		}
		return out, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	return targets, nil
}

// ListPrefix returns every hash ref — loose and packed — whose full name
// starts with prefix, mapped to the commit it points at.
func (r *Repo) ListPrefix(ctx context.Context, prefix string) (map[string]model.SHA, error) {
	return r.ListPrefixes(ctx, prefix)
}

// ListPrefixes returns the hash refs under the selected literal prefixes from
// one packed-ref file and the corresponding loose namespaces. With no prefixes,
// it lists refs/; HEAD requires an explicit matching prefix.
func (r *Repo) ListPrefixes(ctx context.Context, prefixes ...string) (map[string]model.SHA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	tips, err := retryEmptyRef(ctx, func() (map[string]model.SHA, error) {
		out := make(map[string]model.SHA)
		if err := r.walkReferencePrefixes(ctx, prefixes, refSink{hashes: out}); err != nil {
			return nil, err
		}
		return out, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	recordRefListing(ctx, len(tips))
	return tips, nil
}

// ReadChains decodes every commit reachable from each tip using pipelined
// object reads, preserving ReadChain's breadth-first order, backfill, and
// error semantics.
func (r *Repo) ReadChains(ctx context.Context, tips []model.SHA) ([][]model.PackCommit, error) {
	if len(tips) == 0 {
		return nil, nil
	}
	for _, tip := range tips {
		if !plumbing.IsHash(string(tip)) {
			return nil, fmt.Errorf("invalid tip sha %q", tip)
		}
	}
	chains, incomplete, fallbackAll, err := r.readChainsLocked(ctx, tips)
	if err != nil {
		return nil, err
	}
	if fallbackAll {
		chains = make([][]model.PackCommit, len(tips))
		for i, tip := range tips {
			chain, err := r.ReadChain(ctx, tip)
			if err != nil {
				return nil, err
			}
			chains[i] = chain
		}
		return chains, nil
	}
	for _, idx := range incomplete {
		chain, err := r.ReadChain(ctx, tips[idx])
		if err != nil {
			return nil, err
		}
		chains[idx] = chain
	}
	return chains, nil
}

type parsedCommit struct {
	hash       plumbing.Hash
	tree       plumbing.Hash
	parents    []plumbing.Hash
	author     model.Actor
	authorTime int64
}

func (r *Repo) readChainsLocked(ctx context.Context, tips []model.SHA) (chains [][]model.PackCommit, incomplete []int, fallbackAll bool, resultErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beginRead(ctx)
	defer r.endRead(&resultErr)
	if err := r.refreshGraft(); err != nil {
		return nil, nil, false, err
	}
	if len(r.shallow) > 0 || r.storage.buffer != nil {
		return nil, nil, true, nil
	}
	if r.storage.scope.refresh {
		if err := r.storage.scope.closeBatches(); err != nil {
			return nil, nil, false, err
		}
		r.storage.scope.refresh = false
	}
	batch, err := r.storage.scope.batch(r.storage.backend)
	if err != nil {
		return nil, nil, false, err
	}
	tipHashes := make([]plumbing.Hash, len(tips))
	frontier := make([]plumbing.Hash, 0, len(tips))
	seenCommits := make(map[plumbing.Hash]bool, len(tips))
	for i, tip := range tips {
		h := plumbing.NewHash(string(tip))
		tipHashes[i] = h
		if !seenCommits[h] {
			seenCommits[h] = true
			frontier = append(frontier, h)
		}
	}
	commits := make(map[plumbing.Hash]parsedCommit, len(frontier))
	missingCommits := make(map[plumbing.Hash]bool)
	treeBlobs := make(map[plumbing.Hash]plumbing.Hash, len(frontier))
	missingTrees := make(map[plumbing.Hash]bool)
	corruptTrees := make(map[plumbing.Hash]bool)
	blobPacks := make(map[plumbing.Hash]model.Pack, len(frontier))
	blobErrs := make(map[plumbing.Hash]error)
	missingBlobs := make(map[plumbing.Hash]bool)
	for len(frontier) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, err
		}
		var nextFrontier []plumbing.Hash
		treeBatch := make([]plumbing.Hash, 0, len(frontier))
		treeQueued := make(map[plumbing.Hash]bool, len(frontier))
		err := batch.ReadBatch(frontier, func(i int, info gitcmd.ObjectInfo, data []byte, readErr error) error {
			h := frontier[i]
			if errors.Is(readErr, plumbing.ErrObjectNotFound) || (readErr == nil && info.Type != plumbing.CommitObject) {
				missingCommits[h] = true
				return nil
			}
			if readErr != nil {
				return fmt.Errorf("read commit %s: %w", h, readErr)
			}
			parsed, ok := parseRawCommit(h, data)
			if !ok {
				var decErr error
				parsed, decErr = decodeCommitFallback(h, data)
				if decErr != nil {
					return fmt.Errorf("read commit %s: %w", h, decErr)
				}
			}
			commits[h] = parsed
			if _, done := treeBlobs[parsed.tree]; !done && !missingTrees[parsed.tree] && !corruptTrees[parsed.tree] && !treeQueued[parsed.tree] {
				treeQueued[parsed.tree] = true
				treeBatch = append(treeBatch, parsed.tree)
			}
			for _, p := range parsed.parents {
				if !seenCommits[p] {
					seenCommits[p] = true
					nextFrontier = append(nextFrontier, p)
				}
			}
			return nil
		})
		if err != nil {
			return nil, nil, false, err
		}
		if len(treeBatch) > 0 {
			blobBatch := make([]plumbing.Hash, 0, len(treeBatch))
			blobQueued := make(map[plumbing.Hash]bool, len(treeBatch))
			err := batch.ReadBatch(treeBatch, func(i int, info gitcmd.ObjectInfo, data []byte, readErr error) error {
				th := treeBatch[i]
				if errors.Is(readErr, plumbing.ErrObjectNotFound) || (readErr == nil && info.Type != plumbing.TreeObject) {
					missingTrees[th] = true
					return nil
				}
				if readErr != nil {
					return readErr
				}
				bh, found, parseErr := findTreeEntry(data, opsFile)
				if parseErr != nil {
					return parseErr
				}
				if !found {
					corruptTrees[th] = true
					return nil
				}
				treeBlobs[th] = bh
				if _, done := blobPacks[bh]; !done && blobErrs[bh] == nil && !missingBlobs[bh] && !blobQueued[bh] {
					blobQueued[bh] = true
					blobBatch = append(blobBatch, bh)
				}
				return nil
			})
			if err != nil {
				return nil, nil, false, err
			}
			if len(blobBatch) > 0 {
				err := batch.ReadBatch(blobBatch, func(i int, info gitcmd.ObjectInfo, data []byte, readErr error) error {
					bh := blobBatch[i]
					if errors.Is(readErr, plumbing.ErrObjectNotFound) || (readErr == nil && info.Type != plumbing.BlobObject) {
						missingBlobs[bh] = true
						return nil
					}
					if readErr != nil {
						return readErr
					}
					pack, decErr := model.DecodePack(data)
					if decErr != nil {
						blobErrs[bh] = decErr
						return nil
					}
					blobPacks[bh] = pack
					return nil
				})
				if err != nil {
					return nil, nil, false, err
				}
			}
		}
		frontier = nextFrontier
	}
	chains = make([][]model.PackCommit, len(tips))
	for i, start := range tipHashes {
		queue := []plumbing.Hash{start}
		seen := map[plumbing.Hash]bool{start: true}
		chain := make([]model.PackCommit, 0, 1)
		needFallback := false
		for len(queue) > 0 {
			h := queue[0]
			queue = queue[1:]
			if missingCommits[h] {
				needFallback = true
				break
			}
			parsed := commits[h]
			if missingTrees[parsed.tree] {
				needFallback = true
				break
			}
			if corruptTrees[parsed.tree] {
				return nil, nil, false, fmt.Errorf("%w: commit %s has no %s", ErrCorruptCommit, h, opsFile)
			}
			bh := treeBlobs[parsed.tree]
			if missingBlobs[bh] {
				needFallback = true
				break
			}
			if decErr := blobErrs[bh]; decErr != nil {
				return nil, nil, false, fmt.Errorf("commit %s: %w", h, decErr)
			}
			recordPackDecode(ctx)
			var parents []model.SHA
			if len(parsed.parents) > 0 {
				parents = make([]model.SHA, len(parsed.parents))
				for j, p := range parsed.parents {
					parents[j] = model.SHA(p.String())
					if !seen[p] {
						seen[p] = true
						queue = append(queue, p)
					}
				}
			}
			chain = append(chain, model.PackCommit{
				SHA:        model.SHA(h.String()),
				Parents:    parents,
				Author:     parsed.author,
				AuthorTime: parsed.authorTime,
				Pack:       blobPacks[bh],
			})
		}
		if needFallback {
			incomplete = append(incomplete, i)
			continue
		}
		chains[i] = chain
	}
	return chains, incomplete, false, nil
}

func parseRawCommit(hash plumbing.Hash, data []byte) (parsedCommit, bool) {
	parsed := parsedCommit{hash: hash}
	hasTree := false
	hasAuthor := false
	rest := data
	for len(rest) > 0 {
		var line []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			line, rest = rest[:idx], rest[idx+1:]
		} else {
			line, rest = rest, nil
		}
		if len(line) == 0 {
			break
		}
		switch {
		case bytes.HasPrefix(line, []byte("tree ")):
			h, ok := parsePlumbingHash(line[5:])
			if !ok {
				return parsedCommit{}, false
			}
			parsed.tree = h
			hasTree = true
		case bytes.HasPrefix(line, []byte("parent ")):
			h, ok := parsePlumbingHash(line[7:])
			if !ok {
				return parsedCommit{}, false
			}
			parsed.parents = append(parsed.parents, h)
		case bytes.HasPrefix(line, []byte("author ")):
			actor, unix, ok := parseAuthorLine(line[7:])
			if !ok {
				return parsedCommit{}, false
			}
			parsed.author = actor
			parsed.authorTime = unix
			hasAuthor = true
		}
	}
	if !hasTree || !hasAuthor {
		return parsedCommit{}, false
	}
	return parsed, true
}

func parsePlumbingHash(b []byte) (plumbing.Hash, bool) {
	if len(b) != 40 {
		return plumbing.ZeroHash, false
	}
	var h plumbing.Hash
	if _, err := hex.Decode(h[:], b); err != nil {
		return plumbing.ZeroHash, false
	}
	return h, true
}

func parseAuthorLine(b []byte) (model.Actor, int64, bool) {
	lt := bytes.IndexByte(b, '<')
	gt := bytes.IndexByte(b, '>')
	if lt < 0 || gt <= lt+1 || bytes.IndexByte(b[lt+1:], '<') >= 0 || bytes.IndexByte(b[gt+1:], '>') >= 0 {
		return "", 0, false
	}
	when := bytes.TrimSpace(b[gt+1:])
	sp := bytes.IndexByte(when, ' ')
	if sp <= 0 {
		return "", 0, false
	}
	tz := when[sp+1:]
	if len(tz) != 5 || (tz[0] != '+' && tz[0] != '-') {
		return "", 0, false
	}
	for _, d := range tz[1:] {
		if d < '0' || d > '9' {
			return "", 0, false
		}
	}
	hours := (tz[1]-'0')*10 + (tz[2] - '0')
	mins := (tz[3]-'0')*10 + (tz[4] - '0')
	if hours > 23 || mins > 59 {
		return "", 0, false
	}
	unix, err := strconv.ParseInt(string(when[:sp]), 10, 64)
	if err != nil {
		return "", 0, false
	}
	name := bytes.TrimSpace(b[:lt])
	email := b[lt+1 : gt]
	if lt > 0 && b[lt-1] == ' ' && bytes.Equal(name, b[:lt-1]) {
		return model.Actor(b[:gt+1]), unix, true
	}
	return model.Actor(string(name) + " <" + string(email) + ">"), unix, true
}

func decodeCommitFallback(hash plumbing.Hash, data []byte) (parsedCommit, error) {
	mem := &plumbing.MemoryObject{}
	mem.SetType(plumbing.CommitObject)
	mem.SetSize(int64(len(data)))
	w, err := mem.Writer()
	if err != nil {
		return parsedCommit{}, err
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return parsedCommit{}, err
	}
	if err := w.Close(); err != nil {
		return parsedCommit{}, err
	}
	var c object.Commit
	if err := c.Decode(mem); err != nil {
		return parsedCommit{}, err
	}
	return parsedCommit{
		hash:       hash,
		tree:       c.TreeHash,
		parents:    c.ParentHashes,
		author:     model.Actor(fmt.Sprintf("%s <%s>", c.Author.Name, c.Author.Email)),
		authorTime: c.Author.When.Unix(),
	}, nil
}

func findTreeEntry(data []byte, target string) (plumbing.Hash, bool, error) {
	rest := data
	for len(rest) > 0 {
		sp := bytes.IndexByte(rest, ' ')
		if sp <= 0 {
			return plumbing.ZeroHash, false, errors.New("malformed git tree entry")
		}
		rest = rest[sp+1:]
		nul := bytes.IndexByte(rest, 0)
		if nul <= 0 || len(rest) < nul+1+20 {
			return plumbing.ZeroHash, false, errors.New("malformed git tree entry")
		}
		name := rest[:nul]
		var entryHash plumbing.Hash
		copy(entryHash[:], rest[nul+1:nul+1+20])
		rest = rest[nul+1+20:]
		if string(name) == target {
			return entryHash, true, nil
		}
	}
	return plumbing.ZeroHash, false, nil
}

func (r *Repo) lookupCommit(hash plumbing.Hash) (*object.Commit, error) {
	return retry(r, func() (*object.Commit, error) {
		return object.GetCommit(r.storage, hash)
	})
}

func (r *Repo) commit(sha model.SHA) (*object.Commit, error) {
	if !plumbing.IsHash(string(sha)) {
		return nil, fmt.Errorf("invalid sha %q", sha)
	}
	commit, err := r.lookupCommit(plumbing.NewHash(string(sha)))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrCommitNotFound, sha)
	}
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", sha, err)
	}
	return commit, nil
}

func (r *Repo) missingSuffix() string {
	if len(r.shallow) > 0 {
		return "missing (shallow clone)"
	}
	return "missing from object database"
}

func (r *Repo) packCommit(commit *object.Commit) (model.PackCommit, error) {
	tree, err := retry(r, commit.Tree)
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return model.PackCommit{}, fmt.Errorf("%w: tree of commit %s %s", ErrIncompleteChain, commit.Hash, r.missingSuffix())
	}
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("read tree of commit %s: %w", commit.Hash, err)
	}
	entry, err := tree.FindEntry(opsFile)
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("%w: commit %s has no %s", ErrCorruptCommit, commit.Hash, opsFile)
	}
	blob, err := retry(r, func() (*object.Blob, error) {
		return object.GetBlob(r.storage, entry.Hash)
	})
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return model.PackCommit{}, fmt.Errorf("%w: ops blob of commit %s %s", ErrIncompleteChain, commit.Hash, r.missingSuffix())
	}
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("read ops blob of commit %s: %w", commit.Hash, err)
	}
	reader, err := blob.Reader()
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("open ops blob of commit %s: %w", commit.Hash, err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close() // best-effort: data is fully read or err already reports the failure
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("read ops blob of commit %s: %w", commit.Hash, err)
	}
	recordPackDecode(r.storage.scope.ctx)
	pack, err := model.DecodePack(data)
	if err != nil {
		return model.PackCommit{}, fmt.Errorf("commit %s: %w", commit.Hash, err)
	}
	var parents []model.SHA
	for _, parent := range commit.ParentHashes {
		parents = append(parents, model.SHA(parent.String()))
	}
	return model.PackCommit{
		SHA:        model.SHA(commit.Hash.String()),
		Parents:    parents,
		Author:     model.Actor(fmt.Sprintf("%s <%s>", commit.Author.Name, commit.Author.Email)),
		AuthorTime: commit.Author.When.Unix(),
		Pack:       pack,
	}, nil
}
