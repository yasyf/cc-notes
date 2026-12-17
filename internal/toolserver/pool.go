package toolserver

import (
	"container/list"
	"context"
	"path/filepath"
	"sync"

	"github.com/yasyf/cc-notes/internal/store"
)

const defaultPoolCapacity = 32

type poolEntry struct {
	dir      string
	retained *store.Retained
	refs     int
	evicted  bool
}

// RetainedPool caches retained repository store owners in an LRU pool pinned for active calls.
type RetainedPool struct {
	capacity int
	mu       sync.Mutex
	closed   bool
	order    *list.List
	byDir    map[string]*list.Element
}

// NewRetainedPool returns a RetainedPool with the given capacity, defaulting to 32 when non-positive.
func NewRetainedPool(capacity int) *RetainedPool {
	if capacity <= 0 {
		capacity = defaultPoolCapacity
	}
	return &RetainedPool{
		capacity: capacity,
		order:    list.New(),
		byDir:    map[string]*list.Element{},
	}
}

// Get returns a retained store owner for dir and a release callback that unpins it when the call finishes.
func (p *RetainedPool) Get(ctx context.Context, dir string) (*store.Retained, func()) {
	if dir == "" {
		return nil, nil
	}
	clean := filepath.Clean(dir)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil
	}
	if elem, ok := p.byDir[clean]; ok {
		p.order.MoveToFront(elem)
		entry := elem.Value.(*poolEntry)
		entry.refs++
		p.mu.Unlock()
		return entry.retained, p.releaser(entry)
	}
	p.mu.Unlock()

	retained, err := store.Retain(ctx, clean)
	if err != nil {
		return nil, nil
	}

	var evicted *store.Retained
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = retained.Close()
		return nil, nil
	}
	if elem, ok := p.byDir[clean]; ok {
		p.order.MoveToFront(elem)
		entry := elem.Value.(*poolEntry)
		entry.refs++
		p.mu.Unlock()
		_ = retained.Close()
		return entry.retained, p.releaser(entry)
	}
	entry := &poolEntry{dir: clean, retained: retained, refs: 1}
	elem := p.order.PushFront(entry)
	p.byDir[clean] = elem
	if p.order.Len() > p.capacity {
		victim := p.evictionCandidate()
		p.order.Remove(victim)
		ve := victim.Value.(*poolEntry)
		delete(p.byDir, ve.dir)
		ve.evicted = true
		if ve.refs == 0 {
			evicted = ve.retained
		}
	}
	p.mu.Unlock()

	if evicted != nil {
		_ = evicted.Close()
	}
	return retained, p.releaser(entry)
}

func (p *RetainedPool) evictionCandidate() *list.Element {
	for elem := p.order.Back(); elem != nil; elem = elem.Prev() {
		if elem.Value.(*poolEntry).refs == 0 {
			return elem
		}
	}
	return p.order.Back()
}

func (p *RetainedPool) releaser(entry *poolEntry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			var closeTarget *store.Retained
			p.mu.Lock()
			entry.refs--
			if entry.evicted && entry.refs == 0 {
				closeTarget = entry.retained
			}
			p.mu.Unlock()
			if closeTarget != nil {
				_ = closeTarget.Close()
			}
		})
	}
}

// Close closes the pool and releases all unpinned retained store owners.
func (p *RetainedPool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	toClose := make([]*store.Retained, 0, p.order.Len())
	for elem := p.order.Front(); elem != nil; elem = elem.Next() {
		entry := elem.Value.(*poolEntry)
		entry.evicted = true
		if entry.refs == 0 {
			toClose = append(toClose, entry.retained)
		}
	}
	p.order.Init()
	clear(p.byDir)
	p.mu.Unlock()

	for _, r := range toClose {
		_ = r.Close()
	}
}
