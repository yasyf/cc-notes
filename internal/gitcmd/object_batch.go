package gitcmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // G505: git object content verification uses SHA-1.
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/go-git/go-git/v5/plumbing"
)

// ObjectInfo identifies one untransformed object in the selected repository.
type ObjectInfo struct {
	Hash plumbing.Hash
	Type plumbing.ObjectType
	Size int64
}

// ObjectBatch owns a local Git object reader and its streaming protocol.
type ObjectBatch struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	ctx       context.Context
	cancel    context.CancelFunc
	call      context.Context
	input     io.WriteCloser
	output    *bufio.Reader
	stderr    *os.File
	body      *objectBody
	streaming bool
	closed    bool
	released  bool
	done      chan struct{}
	waitErr   error
}

// ObjectBatch opens a local-only reader under the backend's repository authority.
func (g Git) ObjectBatch(ctx context.Context) (*ObjectBatch, error) {
	ctx, cancel := context.WithCancel(ctx)
	batch := &ObjectBatch{ctx: ctx, cancel: cancel, call: ctx, done: make(chan struct{})}
	args := append([]string{"--no-replace-objects", "--no-optional-locks", "--no-lazy-fetch"}, g.argv("cat-file", "--batch-command", "--buffer")...)
	//nolint:gosec // G204: git and cat-file mode are fixed; repository paths use the selected backend argv.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = g.environ(append(os.Environ(), noLazyFetchEnv))
	stderr, err := unlinkedTemp()
	if err != nil {
		cancel()
		return nil, err
	}
	batch.stderr = stderr
	cmd.Stderr = stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, errors.Join(err, stderr.Close())
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, errors.Join(err, input.Close(), stderr.Close())
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, errors.Join(err, input.Close(), output.Close(), stderr.Close())
	}
	batch.cmd, batch.input, batch.output = cmd, input, bufio.NewReaderSize(output, 256<<10)
	go func() {
		batch.waitErr = cmd.Wait()
		close(batch.done)
	}()
	return batch, nil
}

// Bind scopes later requests, and the streams they open, to ctx: once ctx
// ends the child is reaped and those reads fail with its error. The returned
// unbind detaches ctx and reports whether it did so before ctx's reaping
// started; only then may the idle reader serve another operation.
func (b *ObjectBatch) Bind(ctx context.Context) (unbind func() bool) {
	b.mu.Lock()
	b.call = ctx
	b.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { _ = b.abort() })
	return func() bool {
		stopped := stop()
		b.mu.Lock()
		b.call = b.ctx
		b.mu.Unlock()
		return stopped
	}
}

func (b *ObjectBatch) callContext() context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.call
}

// Idle reports whether this live reader can accept another object request.
func (b *ObjectBatch) Idle() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.closed && !b.released && b.body == nil && !b.streaming
}

func (b *ObjectBatch) request(command string, hash plumbing.Hash) (_ ObjectInfo, resultErr error) {
	ctx := b.callContext()
	defer func() {
		if resultErr != nil && !errors.Is(resultErr, plumbing.ErrObjectNotFound) {
			resultErr = errors.Join(resultErr, ctx.Err(), b.abort())
		}
	}()
	if !b.Idle() {
		return ObjectInfo{}, errors.New("object batch is not idle")
	}
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	if _, err := io.WriteString(b.input, command+" "+hash.String()+"\nflush\n"); err != nil {
		return ObjectInfo{}, err
	}
	return b.readHeader(hash)
}

func (b *ObjectBatch) readHeader(target plumbing.Hash) (ObjectInfo, error) {
	line, err := b.output.ReadSlice('\n')
	if err != nil {
		return ObjectInfo{}, err
	}
	var hexHash [40]byte
	hex.Encode(hexHash[:], target[:])
	line = bytes.TrimRight(line, "\r\n")
	if len(line) == 48 && bytes.Equal(line[:40], hexHash[:]) && bytes.Equal(line[40:], []byte(" missing")) {
		diagnostic, err := b.diagnostic()
		if err != nil {
			return ObjectInfo{}, err
		}
		if diagnostic != "" {
			return ObjectInfo{}, errors.New(diagnostic)
		}
		return ObjectInfo{}, plumbing.ErrObjectNotFound
	}
	if len(line) < 42 || !bytes.Equal(line[:40], hexHash[:]) || line[40] != ' ' {
		return ObjectInfo{}, errors.New("invalid git object header")
	}
	rest := line[41:]
	sp := bytes.IndexByte(rest, ' ')
	if sp <= 0 || sp == len(rest)-1 || bytes.IndexByte(rest[sp+1:], ' ') >= 0 {
		return ObjectInfo{}, errors.New("invalid git object header")
	}
	typ, ok := parseObjectTypeBytes(rest[:sp])
	if !ok {
		return ObjectInfo{}, errors.New("invalid git object type")
	}
	size, err := strconv.ParseInt(string(rest[sp+1:]), 10, 64)
	if err != nil || size < 0 {
		return ObjectInfo{}, errors.New("invalid git object size")
	}
	return ObjectInfo{Hash: target, Type: typ, Size: size}, nil
}

func parseObjectTypeBytes(b []byte) (plumbing.ObjectType, bool) {
	switch string(b) {
	case "commit":
		return plumbing.CommitObject, true
	case "tree":
		return plumbing.TreeObject, true
	case "blob":
		return plumbing.BlobObject, true
	case "tag":
		return plumbing.TagObject, true
	default:
		return plumbing.InvalidObject, false
	}
}

func objectTypeName(typ plumbing.ObjectType) string {
	switch typ {
	case plumbing.CommitObject:
		return "commit"
	case plumbing.TreeObject:
		return "tree"
	case plumbing.BlobObject:
		return "blob"
	case plumbing.TagObject:
		return "tag"
	default:
		return ""
	}
}

func verifyObjectHash(h hash.Hash, typ plumbing.ObjectType, size int64, data []byte, expected plumbing.Hash) bool {
	h.Reset()
	var header [32]byte
	buf := append(header[:0], objectTypeName(typ)...)
	buf = append(buf, ' ')
	buf = strconv.AppendInt(buf, size, 10)
	buf = append(buf, 0)
	_, _ = h.Write(buf)
	_, _ = h.Write(data)
	var sum [sha1.Size]byte
	h.Sum(sum[:0])
	return plumbing.Hash(sum) == expected
}

// ReadBatch pipelines contents requests for hashes and invokes visit for each
// response in order; data is reused across calls to visit.
func (b *ObjectBatch) ReadBatch(ctx context.Context, hashes []plumbing.Hash, visit func(index int, info ObjectInfo, data []byte, err error) error) (resultErr error) {
	if len(hashes) == 0 {
		return nil
	}
	b.mu.Lock()
	if b.closed || b.released || b.body != nil || b.streaming {
		b.mu.Unlock()
		return errors.New("object batch is not idle")
	}
	if err := ctx.Err(); err != nil {
		b.mu.Unlock()
		return err
	}
	b.streaming = true
	b.mu.Unlock()
	var writeErr error
	writeDone := make(chan struct{})
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, ctx.Err(), b.abort())
			<-writeDone
			b.mu.Lock()
			b.streaming = false
			b.mu.Unlock()
			return
		}
		<-writeDone
		if writeErr != nil {
			resultErr = errors.Join(writeErr, ctx.Err(), b.abort())
			b.mu.Lock()
			b.streaming = false
			b.mu.Unlock()
			return
		}
		b.mu.Lock()
		b.streaming = false
		released := b.released
		b.mu.Unlock()
		if released {
			resultErr = b.Close()
		}
	}()
	go func() {
		defer close(writeDone)
		writer := bufio.NewWriterSize(b.input, 64<<10)
		var line [50]byte
		copy(line[:9], "contents ")
		line[49] = '\n'
		for _, h := range hashes {
			hex.Encode(line[9:49], h[:])
			if _, writeErr = writer.Write(line[:]); writeErr != nil {
				return
			}
		}
		if _, writeErr = writer.WriteString("flush\n"); writeErr != nil {
			return
		}
		writeErr = writer.Flush()
	}()
	hasher := sha1.New() //nolint:gosec // G401: git object content verification uses SHA-1.
	var dataBuf []byte
	for i, h := range hashes {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := b.readHeader(h)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			if visitErr := visit(i, ObjectInfo{Hash: h}, nil, plumbing.ErrObjectNotFound); visitErr != nil {
				return visitErr
			}
			continue
		}
		if err != nil {
			return err
		}
		if int64(cap(dataBuf)) < info.Size {
			dataBuf = make([]byte, info.Size)
		} else {
			dataBuf = dataBuf[:info.Size]
		}
		if _, err := io.ReadFull(b.output, dataBuf); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return err
		}
		end, err := b.output.ReadByte()
		if err != nil {
			return err
		}
		if end != '\n' {
			return errors.New("invalid git object terminator")
		}
		if !verifyObjectHash(hasher, info.Type, info.Size, dataBuf, h) {
			return errors.New("git object content hash mismatch")
		}
		if visitErr := visit(i, info, dataBuf, nil); visitErr != nil {
			return visitErr
		}
	}
	return nil
}

// Info reads an object's identity and size without loading its body.
func (b *ObjectBatch) Info(hash plumbing.Hash) (ObjectInfo, error) {
	return b.request("info", hash)
}

// Contents streams exactly the object described by info.
func (b *ObjectBatch) Contents(info ObjectInfo) (io.ReadCloser, error) {
	actual, err := b.request("contents", info.Hash)
	if err != nil {
		return nil, err
	}
	if actual != info {
		return nil, errors.Join(errors.New("git object identity changed"), b.abort())
	}
	body := &objectBody{batch: b, ctx: b.callContext(), remaining: info.Size, expected: info.Hash, hasher: plumbing.NewHasher(info.Type, info.Size)}
	b.mu.Lock()
	b.body = body
	b.mu.Unlock()
	return body, nil
}

// Release closes an idle child or transfers its ownership to the active stream.
func (b *ObjectBatch) Release() error {
	b.mu.Lock()
	if b.closed || b.released {
		b.mu.Unlock()
		return nil
	}
	b.released = true
	active := b.body != nil || b.streaming
	b.mu.Unlock()
	if active {
		return nil
	}
	return b.Close()
}

// Close releases and reaps this reader's child process.
func (b *ObjectBatch) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	if b.body != nil || b.streaming {
		return b.abortLocked()
	}
	b.closed = true
	defer b.cancel()
	closeErr := b.closeInput()
	<-b.done
	waitErr := b.waitErr
	diagnostic, diagnosticErr := b.diagnostic()
	closeErr = errors.Join(closeErr, diagnosticErr, b.stderr.Close())
	if waitErr != nil {
		return errors.Join(closeErr, b.ctx.Err(), fmt.Errorf("git cat-file: %w: %s", waitErr, diagnostic))
	}
	if diagnostic != "" {
		return errors.Join(closeErr, errors.New(diagnostic))
	}
	return closeErr
}

func (b *ObjectBatch) abort() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.abortLocked()
}

func (b *ObjectBatch) abortLocked() error {
	if b.closed {
		return nil
	}
	b.closed = true
	b.cancel()
	closeErr := b.closeInput()
	<-b.done
	return errors.Join(closeErr, b.stderr.Close())
}

func (b *ObjectBatch) closeInput() error {
	err := b.input.Close()
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

func (b *ObjectBatch) diagnostic() (string, error) {
	var data [65536]byte
	n, err := b.stderr.ReadAt(data[:], 0)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return strings.TrimSpace(string(data[:n])), err
}

type objectBody struct {
	batch     *ObjectBatch
	ctx       context.Context
	remaining int64
	expected  plumbing.Hash
	hasher    plumbing.Hasher
	closed    bool
}

func (r *objectBody) Read(data []byte) (int, error) {
	r.batch.mu.Lock()
	closed := r.batch.closed
	r.batch.mu.Unlock()
	if r.closed || closed {
		return 0, os.ErrClosed
	}
	if len(data) == 0 {
		return 0, nil
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.remaining == 0 {
		return 0, r.finish()
	}
	if int64(len(data)) > r.remaining {
		data = data[:r.remaining]
	}
	n, err := r.batch.output.Read(data)
	r.remaining -= int64(n)
	_, _ = r.hasher.Write(data[:n])
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return n, errors.Join(err, r.ctx.Err())
}

func (r *objectBody) finish() error {
	end, err := r.batch.output.ReadByte()
	if err != nil {
		return errors.Join(err, r.ctx.Err(), r.batch.abort())
	}
	if end != '\n' {
		return errors.Join(errors.New("invalid git object terminator"), r.batch.abort())
	}
	if r.hasher.Sum() != r.expected {
		return errors.Join(errors.New("git object content hash mismatch"), r.batch.abort())
	}
	r.batch.mu.Lock()
	r.batch.body = nil
	released := r.batch.released
	r.batch.mu.Unlock()
	r.closed = true
	if released {
		if err := r.batch.Close(); err != nil {
			return err
		}
	}
	return io.EOF
}

func (r *objectBody) Close() error {
	if r.closed {
		return nil
	}
	r.batch.mu.Lock()
	closed := r.batch.closed
	r.batch.mu.Unlock()
	if closed {
		r.closed = true
		return nil
	}
	if r.remaining == 0 {
		err := r.finish()
		if !errors.Is(err, io.EOF) {
			return errors.Join(err, r.batch.abort())
		}
		return nil
	}
	r.closed = true
	return r.batch.abort()
}
