package gitobj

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
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage/filesystem/dotgit"
	"golang.org/x/sync/errgroup"

	"github.com/yasyf/cc-notes/model"
)

const (
	refReadBuffer    = 512
	packedScanBuffer = 64 << 10
	looseRefWorkers  = 8
	looseRefChunk    = 64
)

type referenceLookup struct {
	storer.ReferenceStorer
	repo *Repo
	ctx  context.Context
}

func (l referenceLookup) Reference(name plumbing.ReferenceName) (*plumbing.Reference, error) {
	return l.repo.reference(l.ctx, name)
}

type packedReferences struct {
	reader io.ReaderAt
	size   int64
	start  int64
	sorted bool
}

type packedReference struct {
	name       string
	hash       plumbing.Hash
	start, end int64
}

// ReferenceGeneration identifies metadata changed by atomic updates in a flat
// ref namespace. It does not detect in-place loose-ref rewrites.
type ReferenceGeneration struct {
	packed    referenceStamp
	loose     referenceStamp
	directory string
}

type referenceStamp struct {
	device, inode             uint64
	ctime, mtime              int64
	size                      int64
	writeCounter              uint32
	nativeKnown, nativeStable bool
}

// Key encodes the generation for a persisted derived index.
func (g ReferenceGeneration) Key() string {
	return fmt.Sprintf("refs-v2 %q %d:%d:%d:%d:%d:%t:%d %d:%d:%d:%d:%d:%t:%d", g.directory,
		g.packed.device, g.packed.inode, g.packed.ctime, g.packed.mtime, g.packed.size, g.packed.nativeKnown, g.packed.writeCounter,
		g.loose.device, g.loose.inode, g.loose.ctime, g.loose.mtime, g.loose.size, g.loose.nativeKnown, g.loose.writeCounter)
}

// SettledAt reports whether a stable native counter or the filesystem write
// window qualifies the generation.
// taken is sampled before RefGeneration reads its metadata.
func (g ReferenceGeneration) SettledAt(taken time.Time) bool {
	return g.packed.settledAt(taken) && g.loose.settledAt(taken)
}

func (s referenceStamp) settledAt(taken time.Time) bool {
	if s.nativeKnown {
		return s.nativeStable
	}
	return taken.Sub(time.Unix(0, max(s.ctime, s.mtime))) >= packsRacyWindow
}

// RefGeneration detects atomic ref updates without enumerating the namespace.
func (r *Repo) RefGeneration(ctx context.Context, prefix string) (ReferenceGeneration, error) {
	if err := ctx.Err(); err != nil {
		return ReferenceGeneration{}, err
	}
	if !strings.HasPrefix(prefix, "refs/") || !strings.HasSuffix(prefix, "/") {
		return ReferenceGeneration{}, fmt.Errorf("reference generation requires a ref directory: %q", prefix)
	}
	if err := plumbing.ReferenceName(strings.TrimSuffix(prefix, "/")).Validate(); err != nil {
		return ReferenceGeneration{}, err
	}
	packed, err := r.referenceStamp("packed-refs")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ReferenceGeneration{}, err
	}
	dir := strings.TrimSuffix(prefix, "/")
	for {
		loose, err := r.referenceStamp(dir)
		if err == nil {
			return ReferenceGeneration{packed: packed, loose: loose, directory: dir}, nil
		}
		if !errors.Is(err, os.ErrNotExist) || dir == "." {
			return ReferenceGeneration{}, err
		}
		dir = path.Dir(dir)
	}
}

func (r *Repo) referenceStamp(name string) (referenceStamp, error) {
	before, beforeSupported, err := r.referenceCounter(name)
	if err != nil {
		return referenceStamp{}, err
	}
	info, err := r.fs.Stat(name)
	if err != nil {
		return referenceStamp{}, err
	}
	after, afterSupported, err := r.referenceCounter(name)
	if err != nil {
		return referenceStamp{}, err
	}
	device, inode := FileID(info)
	ctime, _ := StatIdentity(info)
	return referenceStamp{device: device, inode: inode, ctime: ctime, mtime: info.ModTime().UnixNano(), size: info.Size(), writeCounter: after, nativeKnown: beforeSupported || afterSupported, nativeStable: beforeSupported && afterSupported && before == after}, nil
}

func (r *Repo) referenceCounter(name string) (uint32, bool, error) {
	switch name {
	case ".", "refs/bisect", "refs/rewritten", "refs/worktree":
		return 0, false, nil
	}
	return nativeReferenceCounter(filepath.Join(r.refDirectory, name))
}

func openPackedReferences(reader io.ReaderAt, size int64) (*packedReferences, error) {
	p := &packedReferences{reader: &packedRefReadWindow{reader: reader}, size: size}
	for p.start < p.size {
		line, end, err := p.line(p.start)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(line, "#") {
			break
		}
		if strings.HasPrefix(line, "# pack-refs with:") {
			for _, flag := range strings.Fields(line) {
				p.sorted = p.sorted || flag == "sorted"
			}
		}
		p.start = end
	}
	return p, nil
}

func (p *packedReferences) lineReader(start int64) *bufio.Reader {
	return bufio.NewReaderSize(io.NewSectionReader(p.reader, start, p.size-start), refReadBuffer)
}

func (p *packedReferences) line(start int64) (string, int64, error) {
	return readPackedReferenceLine(p.lineReader(start), start)
}

func readPackedReferenceLine(reader *bufio.Reader, start int64) (string, int64, error) {
	line, err := reader.ReadString('\n')
	if errors.Is(err, io.EOF) && len(line) > 0 {
		err = nil
	}
	return strings.TrimSuffix(line, "\n"), start + int64(len(line)), err
}

func (p *packedReferences) entry(start int64) (packedReference, error) {
	return p.readEntry(p.lineReader(start), start)
}

func (p *packedReferences) readEntry(reader *bufio.Reader, start int64) (packedReference, error) {
	line, end, err := readPackedReferenceLine(reader, start)
	if err != nil {
		return packedReference{}, err
	}
	entry, err := parsePackedReference(line)
	if err != nil {
		return packedReference{}, err
	}
	entry.start, entry.end = start, end
	if end < p.size {
		line, end, err = readPackedReferenceLine(reader, end)
		if err != nil {
			return packedReference{}, err
		}
		if strings.HasPrefix(line, "^") {
			entry.end = end
		}
	}
	return entry, nil
}

func parsePackedReference(line string) (packedReference, error) {
	hash, name, ok := strings.Cut(line, " ")
	if !ok || !plumbing.IsHash(hash) || !strings.HasPrefix(name, "refs/") {
		return packedReference{}, fmt.Errorf("invalid packed ref %q", line)
	}
	return packedReference{name: name, hash: plumbing.NewHash(hash)}, nil
}

func (p *packedReferences) scan(ctx context.Context, start int64, visit func(packedReference) bool) error {
	reader := bufio.NewReader(io.NewSectionReader(p.reader, start, p.size-start))
	previousRef := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if strings.HasPrefix(line, "^") {
			if !previousRef {
				return fmt.Errorf("peeled packed ref without a preceding reference")
			}
			previousRef = false
		} else if len(line) > 0 {
			entry, parseErr := parsePackedReference(strings.TrimSuffix(line, "\n"))
			if parseErr != nil {
				return parseErr
			}
			if !visit(entry) {
				return nil
			}
			previousRef = true
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

func (p *packedReferences) lineStart(at int64) (int64, error) {
	var data [refReadBuffer]byte
	for at > p.start {
		start := max(p.start, at-int64(len(data)))
		n, err := p.reader.ReadAt(data[:at-start], start)
		if err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(data[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		at = start
	}
	return p.start, nil
}

func (p *packedReferences) entryAt(at int64) (packedReference, error) {
	start, err := p.lineStart(at)
	if err != nil {
		return packedReference{}, err
	}
	reader := p.lineReader(start)
	first, err := reader.Peek(1)
	if err != nil {
		return packedReference{}, err
	}
	if first[0] == '^' {
		start, err = p.lineStart(start - 1)
		if err != nil {
			return packedReference{}, err
		}
		return p.entry(start)
	}
	return p.readEntry(reader, start)
}

func (p *packedReferences) lowerBound(ctx context.Context, name string) (int64, error) {
	low, high := p.start, p.size
	for low < high {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		middle := low + (high-low)/2
		pageMiddle := middle - middle%packedRefPageSize + packedRefPageSize/2
		if pageMiddle >= low && pageMiddle < high {
			middle = pageMiddle
		}
		entry, err := p.entryAt(middle)
		if err != nil {
			return 0, err
		}
		if entry.name < name {
			low = entry.end
		} else {
			high = entry.start
		}
	}
	return low, nil
}

func (p *packedReferences) prefix(ctx context.Context, prefix string) (map[string]*plumbing.Reference, error) {
	out := make(map[string]*plumbing.Reference)
	start := p.start
	if p.sorted {
		var err error
		start, err = p.lowerBound(ctx, prefix)
		if err != nil {
			return nil, err
		}
	}
	err := p.scan(ctx, start, func(entry packedReference) bool {
		if !strings.HasPrefix(entry.name, prefix) {
			return !p.sorted
		}
		out[entry.name] = plumbing.NewHashReference(plumbing.ReferenceName(entry.name), entry.hash)
		return true
	})
	return out, err
}

func (p *packedReferences) find(ctx context.Context, name string) (*plumbing.Reference, error) {
	if !p.sorted {
		var found *plumbing.Reference
		err := p.scan(ctx, p.start, func(entry packedReference) bool {
			if entry.name != name {
				return true
			}
			found = plumbing.NewHashReference(plumbing.ReferenceName(name), entry.hash)
			return false
		})
		if err != nil {
			return nil, err
		}
		if found == nil {
			return nil, plumbing.ErrReferenceNotFound
		}
		return found, nil
	}
	start, err := p.lowerBound(ctx, name)
	if err != nil {
		return nil, err
	}
	if start == p.size {
		return nil, plumbing.ErrReferenceNotFound
	}
	entry, err := p.entry(start)
	if err != nil {
		return nil, err
	}
	if entry.name != name {
		return nil, plumbing.ErrReferenceNotFound
	}
	return plumbing.NewHashReference(plumbing.ReferenceName(name), entry.hash), nil
}

func (r *Repo) reference(ctx context.Context, name plumbing.ReferenceName) (*plumbing.Reference, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := name.Validate(); err != nil {
		return nil, plumbing.ErrReferenceNotFound
	}
	f, err := r.fs.Open(string(name))
	if err == nil {
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, dotgit.ErrEmptyRefFile
		}
		return plumbing.NewReferenceFromStrings(string(name), strings.TrimSpace(string(data))), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	p, file, err := r.openPackedRefs()
	if errors.Is(err, os.ErrNotExist) {
		return nil, plumbing.ErrReferenceNotFound
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return p.find(ctx, string(name))
}

func (r *Repo) openPackedRefs() (*packedReferences, io.Closer, error) {
	f, err := r.fs.Open("packed-refs")
	if err != nil {
		return nil, nil, err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	p, err := openPackedReferences(f, size)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return p, f, nil
}

func (r *Repo) referencePrefix(ctx context.Context, prefix string) (map[string]*plumbing.Reference, error) {
	return r.referencePrefixes(ctx, []string{prefix})
}

func (r *Repo) referencePrefixes(ctx context.Context, prefixes []string) (map[string]*plumbing.Reference, error) {
	prefixes = slices.Sorted(slices.Values(prefixes))
	if len(prefixes) == 0 {
		prefixes = []string{"refs/"}
	}
	selected := prefixes[:0]
	for _, prefix := range prefixes {
		if len(selected) == 0 || !strings.HasPrefix(prefix, selected[len(selected)-1]) {
			selected = append(selected, prefix)
		}
	}
	packed, file, err := r.openPackedRefs()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}
	out := make(map[string]*plumbing.Reference)
	if packed != nil && !packed.sorted {
		if err := packed.scan(ctx, packed.start, func(entry packedReference) bool {
			for _, prefix := range selected {
				if strings.HasPrefix(entry.name, prefix) {
					out[entry.name] = plumbing.NewHashReference(plumbing.ReferenceName(entry.name), entry.hash)
					break
				}
			}
			return true
		}); err != nil {
			return nil, err
		}
	}
	for _, prefix := range selected {
		if packed != nil && packed.sorted {
			refs, err := packed.prefix(ctx, prefix)
			if err != nil {
				return nil, err
			}
			for name, ref := range refs {
				out[name] = ref
			}
		}
		if err := r.loosePrefix(ctx, prefix, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *Repo) loosePrefix(ctx context.Context, prefix string, out map[string]*plumbing.Reference) error {
	if strings.HasPrefix("HEAD", prefix) {
		head, err := r.reference(ctx, plumbing.HEAD)
		if err != nil && !errors.Is(err, plumbing.ErrReferenceNotFound) {
			return err
		}
		if head != nil {
			out["HEAD"] = head
		}
	}
	if prefix != "" && !strings.HasPrefix(prefix, "refs/") && !strings.HasPrefix("refs/", prefix) {
		return nil
	}
	dir := path.Dir(prefix)
	if strings.HasSuffix(prefix, "/") {
		dir = strings.TrimSuffix(prefix, "/")
	}
	if dir == "." || !strings.HasPrefix(dir, "refs") {
		dir = "refs"
	}
	var walk func(string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := r.fs.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := path.Join(dir, entry.Name())
			if !strings.HasPrefix(name, prefix) && !strings.HasPrefix(prefix, name+"/") {
				continue
			}
			if entry.IsDir() {
				if err := walk(name); err != nil {
					return err
				}
				continue
			}
			ref, err := r.reference(ctx, plumbing.ReferenceName(name))
			if errors.Is(err, plumbing.ErrReferenceNotFound) {
				delete(out, name)
				continue
			}
			if err != nil {
				return err
			}
			out[name] = ref
		}
		return nil
	}
	if err := walk(dir); err != nil {
		return err
	}
	return nil
}

func (r *Repo) hashReferencePrefixes(ctx context.Context, prefixes []string) (map[string]model.SHA, error) {
	sorted := slices.Sorted(slices.Values(prefixes))
	if len(sorted) == 0 {
		sorted = []string{"refs/"}
	}
	selected := sorted[:0]
	for _, prefix := range sorted {
		if len(selected) == 0 || !strings.HasPrefix(prefix, selected[len(selected)-1]) {
			selected = append(selected, prefix)
		}
	}
	packed, file, err := r.openPackedRefs()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if file != nil {
		defer func() { _ = file.Close() }()
	}
	out := make(map[string]model.SHA)
	if packed != nil && !packed.sorted {
		if err := packed.scanHashes(ctx, packed.start, func(name []byte, sha model.SHA) bool {
			for _, prefix := range selected {
				if hasBytesPrefix(name, prefix) {
					out[string(name)] = sha
					break
				}
			}
			return true
		}); err != nil {
			return nil, err
		}
	}
	for _, prefix := range selected {
		if packed != nil && packed.sorted {
			start, err := packed.lowerBound(ctx, prefix)
			if err != nil {
				return nil, err
			}
			if err := packed.scanHashes(ctx, start, func(name []byte, sha model.SHA) bool {
				if !hasBytesPrefix(name, prefix) {
					return false
				}
				out[string(name)] = sha
				return true
			}); err != nil {
				return nil, err
			}
		}
		if err := r.looseHashPrefix(ctx, prefix, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (p *packedReferences) scanHashes(ctx context.Context, start int64, visit func([]byte, model.SHA) bool) error {
	reader := bufio.NewReaderSize(io.NewSectionReader(p.reader, start, p.size-start), packedScanBuffer)
	var scratch []byte
	previousRef := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, eof, err := readPackedLine(reader, &scratch)
		if err != nil {
			return err
		}
		if len(line) > 0 && line[0] == '^' {
			if !previousRef {
				return fmt.Errorf("peeled packed ref without a preceding reference")
			}
			previousRef = false
		} else if len(line) > 0 {
			name, sha, parseErr := parsePackedHashLine(line)
			if parseErr != nil {
				return parseErr
			}
			if !visit(name, sha) {
				return nil
			}
			previousRef = true
		}
		if eof {
			return nil
		}
	}
}

func readPackedLine(reader *bufio.Reader, scratch *[]byte) ([]byte, bool, error) {
	line, err := reader.ReadSlice('\n')
	if err == nil {
		return line, false, nil
	}
	if errors.Is(err, io.EOF) {
		return line, true, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return nil, false, err
	}
	buf := append((*scratch)[:0], line...)
	for {
		chunk, chunkErr := reader.ReadSlice('\n')
		buf = append(buf, chunk...)
		if chunkErr == nil {
			*scratch = buf
			return buf, false, nil
		}
		if errors.Is(chunkErr, io.EOF) {
			*scratch = buf
			return buf, true, nil
		}
		if !errors.Is(chunkErr, bufio.ErrBufferFull) {
			*scratch = buf
			return nil, false, chunkErr
		}
	}
}

func parsePackedHashLine(line []byte) ([]byte, model.SHA, error) {
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	if len(line) < 46 || line[40] != ' ' || !hasBytesPrefix(line[41:], "refs/") {
		return nil, "", fmt.Errorf("invalid packed ref %q", string(line))
	}
	sha, ok := parseHashBytes(line[:40])
	if !ok {
		return nil, "", fmt.Errorf("invalid packed ref %q", string(line))
	}
	return line[41:], sha, nil
}

func parseHashBytes(raw []byte) (model.SHA, bool) {
	if len(raw) != 40 {
		return "", false
	}
	upper := false
	for _, b := range raw {
		switch {
		case b >= '0' && b <= '9', b >= 'a' && b <= 'f':
		case b >= 'A' && b <= 'F':
			upper = true
		default:
			return "", false
		}
	}
	if !upper {
		return model.SHA(raw), true
	}
	var lower [40]byte
	for i, b := range raw {
		if b >= 'A' && b <= 'F' {
			b += 'a' - 'A'
		}
		lower[i] = b
	}
	return model.SHA(lower[:]), true
}

func hasBytesPrefix(b []byte, prefix string) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := range len(prefix) {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

func commonRefDir(dir string) bool {
	if !strings.HasPrefix(dir, "refs/") {
		return false
	}
	for _, local := range []string{"refs/bisect", "refs/rewritten", "refs/worktree"} {
		if dir == local || strings.HasPrefix(dir, local+"/") {
			return false
		}
	}
	return true
}

type looseRefFile struct {
	name     string
	fullPath string
	regular  bool
}

type looseRefResult struct {
	sha      model.SHA
	present  bool
	fallback bool
	err      error
}

func readLooseHashRef(item looseRefFile) looseRefResult {
	if !item.regular {
		return looseRefResult{fallback: true}
	}
	if err := plumbing.ReferenceName(item.name).Validate(); err != nil {
		return looseRefResult{}
	}
	f, err := os.OpenFile(item.fullPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: loose reference path validated inside this git directory.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EISDIR) {
			return looseRefResult{fallback: true}
		}
		return looseRefResult{err: err}
	}
	var buf [128]byte
	n, readErr := f.Read(buf[:])
	closeErr := f.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		if errors.Is(readErr, syscall.EISDIR) {
			return looseRefResult{fallback: true}
		}
		return looseRefResult{err: readErr}
	}
	if closeErr != nil {
		return looseRefResult{err: closeErr}
	}
	if n == 0 {
		return looseRefResult{err: dotgit.ErrEmptyRefFile}
	}
	if n == len(buf) {
		return looseRefResult{fallback: true}
	}
	trimmed := bytes.TrimSpace(buf[:n])
	if sha, ok := parseHashBytes(trimmed); ok {
		return looseRefResult{sha: sha, present: true}
	}
	if bytes.HasPrefix(trimmed, []byte("ref: ")) {
		return looseRefResult{}
	}
	return looseRefResult{fallback: true}
}

func (r *Repo) looseHashPrefix(ctx context.Context, prefix string, out map[string]model.SHA) error {
	if strings.HasPrefix("HEAD", prefix) {
		head, err := r.reference(ctx, plumbing.HEAD)
		if err != nil && !errors.Is(err, plumbing.ErrReferenceNotFound) {
			return err
		}
		if head != nil && head.Type() == plumbing.HashReference {
			out["HEAD"] = model.SHA(head.Hash().String())
		}
	}
	if prefix != "" && !strings.HasPrefix(prefix, "refs/") && !strings.HasPrefix("refs/", prefix) {
		return nil
	}
	dir := path.Dir(prefix)
	if strings.HasSuffix(prefix, "/") {
		dir = strings.TrimSuffix(prefix, "/")
	}
	if dir == "." || !strings.HasPrefix(dir, "refs") {
		dir = "refs"
	}
	var files []looseRefFile
	var walk func(string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if commonRefDir(dir) {
			if _, err := r.fs.Stat(dir); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			dirPath := filepath.Join(r.refDirectory, dir)
			entries, err := os.ReadDir(dirPath)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			for _, entry := range entries {
				entryName := entry.Name()
				if strings.HasSuffix(entryName, ".lock") {
					continue
				}
				name := path.Join(dir, entryName)
				if !strings.HasPrefix(name, prefix) && !strings.HasPrefix(prefix, name+"/") {
					continue
				}
				typ := entry.Type()
				if typ.IsDir() {
					if err := walk(name); err != nil {
						return err
					}
					continue
				}
				if typ&os.ModeSymlink != 0 || typ == os.ModeIrregular {
					info, statErr := r.fs.Stat(name)
					if errors.Is(statErr, os.ErrNotExist) {
						continue
					}
					if statErr != nil {
						return statErr
					}
					if info.IsDir() {
						if err := walk(name); err != nil {
							return err
						}
						continue
					}
					files = append(files, looseRefFile{name: name, fullPath: filepath.Join(dirPath, entryName)})
					continue
				}
				files = append(files, looseRefFile{name: name, fullPath: filepath.Join(dirPath, entryName), regular: typ.IsRegular()})
			}
			return nil
		}
		entries, err := r.fs.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := path.Join(dir, entry.Name())
			if !strings.HasPrefix(name, prefix) && !strings.HasPrefix(prefix, name+"/") {
				continue
			}
			if entry.IsDir() {
				if err := walk(name); err != nil {
					return err
				}
				continue
			}
			files = append(files, looseRefFile{name: name})
		}
		return nil
	}
	if err := walk(dir); err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	results := make([]looseRefResult, len(files))
	if len(files) < looseRefChunk {
		for i, item := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			results[i] = readLooseHashRef(item)
		}
	} else {
		var next atomic.Int64
		workers := min(looseRefWorkers, (len(files)+looseRefChunk-1)/looseRefChunk)
		g, gctx := errgroup.WithContext(ctx)
		for range workers {
			g.Go(func() error {
				for {
					if err := gctx.Err(); err != nil {
						return err
					}
					start := int(next.Add(looseRefChunk) - looseRefChunk)
					if start >= len(files) {
						return nil
					}
					end := min(start+looseRefChunk, len(files))
					for i := start; i < end; i++ {
						results[i] = readLooseHashRef(files[i])
					}
				}
			})
		}
		if err := g.Wait(); err != nil {
			return err
		}
	}
	for i, item := range files {
		res := results[i]
		if res.err != nil {
			return res.err
		}
		if res.fallback {
			ref, err := r.reference(ctx, plumbing.ReferenceName(item.name))
			if errors.Is(err, plumbing.ErrReferenceNotFound) {
				delete(out, item.name)
				continue
			}
			if err != nil {
				return err
			}
			if ref.Type() == plumbing.HashReference {
				out[item.name] = model.SHA(ref.Hash().String())
			} else {
				delete(out, item.name)
			}
			continue
		}
		if res.present {
			out[item.name] = res.sha
		} else {
			delete(out, item.name)
		}
	}
	return nil
}
