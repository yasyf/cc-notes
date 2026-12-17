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
}

type RetainedPool struct {
	capacity int
	mu       sync.Mutex
	closed   bool
	order    *list.List
	byDir    map[string]*list.Element
}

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

func (p *RetainedPool) Get(ctx context.Context, dir string) *store.Retained {
	if dir == "" {
		return nil
	}
	clean := filepath.Clean(dir)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	if elem, ok := p.byDir[clean]; ok {
		p.order.MoveToFront(elem)
		r := elem.Value.(*poolEntry).retained
		p.mu.Unlock()
		return r
	}
	p.mu.Unlock()

	retained, err := store.Retain(ctx, clean)
	if err != nil {
		return nil
	}

	var evicted *store.Retained
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = retained.Close()
		return nil
	}
	if elem, ok := p.byDir[clean]; ok {
		p.order.MoveToFront(elem)
		existing := elem.Value.(*poolEntry).retained
		p.mu.Unlock()
		_ = retained.Close()
		return existing
	}
	elem := p.order.PushFront(&poolEntry{dir: clean, retained: retained})
	p.byDir[clean] = elem
	if p.order.Len() > p.capacity {
		back := p.order.Back()
		p.order.Remove(back)
		entry := back.Value.(*poolEntry)
		delete(p.byDir, entry.dir)
		evicted = entry.retained
	}
	p.mu.Unlock()

	if evicted != nil {
		_ = evicted.Close()
	}
	return retained
}

func (p *RetainedPool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	toClose := make([]*store.Retained, 0, p.order.Len())
	for elem := p.order.Front(); elem != nil; elem = elem.Next() {
		toClose = append(toClose, elem.Value.(*poolEntry).retained)
	}
	p.order.Init()
	clear(p.byDir)
	p.mu.Unlock()

	for _, r := range toClose {
		_ = r.Close()
	}
}
