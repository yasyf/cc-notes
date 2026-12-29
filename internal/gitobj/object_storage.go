package gitobj

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/objfile"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/filesystem/dotgit"
	gitsync "github.com/go-git/go-git/v5/utils/sync"

	"github.com/yasyf/cc-notes/internal/gitcmd"
)

type objectStorage struct {
	*filesystem.Storage
	dir     *dotgit.DotGit
	root    string
	backend gitcmd.Git
	objects cache.Object
	scope   *objectReadScope
	buffer  *objectBuffer
	managed managedPacks
	// held names the keep files of packs a writer has yet to publish refs to.
	held []string
}

func (s *objectStorage) Reindex() { s.scope.refresh = true }

// SetEncodedObject replaces go-git's loose write, which writes through a shared
// temp directory and checks for the object only afterwards. Inside a source
// scope it buffers instead, since one publication writes about ninety objects.
func (s *objectStorage) SetEncodedObject(o plumbing.EncodedObject) (plumbing.Hash, error) {
	if o.Type() == plumbing.OFSDeltaObject || o.Type() == plumbing.REFDeltaObject {
		return plumbing.ZeroHash, plumbing.ErrInvalidType
	}
	if s.buffer != nil {
		return s.bufferObject(o)
	}
	return s.writeLoose(o)
}

func (s *objectStorage) writeLoose(o plumbing.EncodedObject) (plumbing.Hash, error) {
	hash := o.Hash()
	name := hash.String()
	dir := filepath.Join(s.root, "objects", name[:2])
	path := filepath.Join(dir, name[2:])
	if _, err := os.Lstat(path); err == nil {
		return hash, nil
	}
	tmp, err := os.CreateTemp(dir, "tmp_obj_")
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o777); err != nil { //nolint:gosec // G301: git creates object fan-out directories under the process umask.
			return plumbing.ZeroHash, err
		}
		tmp, err = os.CreateTemp(dir, "tmp_obj_")
	}
	if err != nil {
		return plumbing.ZeroHash, err
	}
	err = writeLooseObject(tmp, o)
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return plumbing.ZeroHash, errors.Join(err, os.Remove(tmp.Name()))
	}
	return hash, nil
}

func writeLooseObject(tmp *os.File, o plumbing.EncodedObject) (resultErr error) {
	defer func() { resultErr = errors.Join(resultErr, tmp.Close()) }()
	reader, err := o.Reader()
	if err != nil {
		return err
	}
	writer := objfile.NewWriter(tmp)
	if err := writer.WriteHeader(o.Type(), o.Size()); err != nil {
		return errors.Join(err, reader.Close(), writer.Close())
	}
	buf := gitsync.GetByteSlice()
	defer gitsync.PutByteSlice(buf)
	_, copyErr := io.CopyBuffer(writer, reader, *buf)
	return errors.Join(copyErr, reader.Close(), writer.Close())
}

func (s *objectStorage) EncodedObject(typ plumbing.ObjectType, hash plumbing.Hash) (plumbing.EncodedObject, error) {
	if err := s.scope.ctx.Err(); err != nil {
		return nil, err
	}
	obj, err := s.bufferedObject(hash)
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		obj, err = s.managedObject(hash)
	}
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		obj, err = s.looseObject(hash)
	}
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		obj, err = s.packedObject(hash)
	}
	if contextErr := s.scope.ctx.Err(); contextErr != nil {
		return nil, contextErr
	}
	if err != nil {
		return nil, err
	}
	if typ != plumbing.AnyObject && obj.Type() != typ {
		return nil, plumbing.ErrObjectNotFound
	}
	return obj, nil
}

func (s *objectStorage) bufferedObject(hash plumbing.Hash) (plumbing.EncodedObject, error) {
	if s.buffer != nil {
		if value, found := s.buffer.objects[hash]; found {
			return value, nil
		}
	}
	return nil, plumbing.ErrObjectNotFound
}

func (s *objectStorage) looseObject(hash plumbing.Hash) (obj plumbing.EncodedObject, resultErr error) {
	file, err := s.dir.Object(hash)
	if errors.Is(err, os.ErrNotExist) {
		return nil, plumbing.ErrObjectNotFound
	}
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if cached, ok := s.objects.Get(hash); ok {
		return cached, nil
	}
	reader, err := objfile.NewReader(contextFile{File: file, ctx: s.scope.ctx})
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, reader.Close()) }()
	typ, size, err := reader.Header()
	if err != nil {
		return nil, err
	}
	memory := &plumbing.MemoryObject{}
	memory.SetType(typ)
	memory.SetSize(size)
	writer, err := memory.Writer()
	if err != nil {
		return nil, err
	}
	buf := gitsync.GetByteSlice()
	defer gitsync.PutByteSlice(buf)
	_, copyErr := io.CopyBuffer(writer, reader, *buf)
	if err := errors.Join(copyErr, writer.Close()); err != nil {
		return nil, err
	}
	s.objects.Put(memory)
	return memory, nil
}

func (s *objectStorage) looseObjectType(hash plumbing.Hash) (kind plumbing.ObjectType, resultErr error) {
	file, err := s.dir.Object(hash)
	if errors.Is(err, os.ErrNotExist) {
		return plumbing.InvalidObject, plumbing.ErrObjectNotFound
	}
	if err != nil {
		return plumbing.InvalidObject, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	reader, err := objfile.NewReader(contextFile{File: file, ctx: s.scope.ctx})
	if err != nil {
		return plumbing.InvalidObject, err
	}
	defer func() { resultErr = errors.Join(resultErr, reader.Close()) }()
	kind, _, err = reader.Header()
	return kind, err
}

func (s *objectStorage) packedObject(hash plumbing.Hash) (plumbing.EncodedObject, error) {
	if s.scope.refresh {
		if err := s.scope.closeBatches(); err != nil {
			return nil, err
		}
		s.scope.refresh = false
	}
	batch, err := s.scope.batch(s.scope.ctx, s.backend)
	if err != nil {
		return nil, err
	}
	info, err := batch.Info(hash)
	if err != nil {
		return nil, err
	}
	if cached, ok := s.objects.Get(hash); ok && cached.Type() == info.Type && cached.Size() == info.Size {
		return cached, nil
	}
	if info.Size > 1<<16 {
		return &nativeObject{info: info, scope: s.scope, backend: s.backend}, nil
	}
	reader, err := batch.Contents(info)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	memory := &plumbing.MemoryObject{}
	memory.SetType(info.Type)
	memory.SetSize(info.Size)
	writer, err := memory.Writer()
	if err != nil {
		return nil, err
	}
	buf := gitsync.GetByteSlice()
	defer gitsync.PutByteSlice(buf)
	_, readErr := io.CopyBuffer(writer, reader, *buf)
	if err := errors.Join(readErr, writer.Close()); err != nil {
		return nil, err
	}
	s.objects.Put(memory)
	return memory, nil
}

type nativeObject struct {
	info    gitcmd.ObjectInfo
	scope   *objectReadScope
	backend gitcmd.Git
}

func (o *nativeObject) Hash() plumbing.Hash         { return o.info.Hash }
func (o *nativeObject) Type() plumbing.ObjectType   { return o.info.Type }
func (o *nativeObject) Size() int64                 { return o.info.Size }
func (o *nativeObject) SetType(plumbing.ObjectType) {}
func (o *nativeObject) SetSize(int64)               {}
func (o *nativeObject) Writer() (io.WriteCloser, error) {
	return nil, errors.New("native object is read-only")
}

func (o *nativeObject) Reader() (io.ReadCloser, error) {
	batch, err := o.scope.batch(o.scope.ctx, o.backend)
	if err != nil {
		return nil, err
	}
	return batch.Contents(o.info)
}

func (r *Repo) beginRead(ctx context.Context) {
	r.storage.scope = &objectReadScope{ctx: ctx, pool: readersFrom(ctx).pool(r)}
}

func (r *Repo) endRead(resultErr *error) {
	*resultErr = errors.Join(*resultErr, r.storage.scope.release())
	r.storage.scope.closed = true
	r.storage.scope = nil
}
