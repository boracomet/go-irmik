package cache

import (
	"container/list"
	"context"
	"sync"
)

// DefaultMaxEntries caps the built-in memory and disk stores when no limit is
// configured. ISR keys include the query string, so without a cap a client
// could grow the cache without bound by varying it.
const DefaultMaxEntries = 10000

type memoryItem struct {
	key   string
	entry Entry
}

// memoryStore is an LRU-bounded in-process Store.
type memoryStore struct {
	mu    sync.Mutex
	max   int
	ll    *list.List // front = most recently used
	items map[string]*list.Element
}

// NewMemory returns an in-process Store holding at most DefaultMaxEntries.
func NewMemory() Store {
	return NewMemoryWithLimit(DefaultMaxEntries)
}

// NewMemoryWithLimit returns an in-process Store holding at most maxEntries.
// When full, expired entries are dropped first, then the least recently used.
// maxEntries <= 0 means DefaultMaxEntries.
func NewMemoryWithLimit(maxEntries int) Store {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	return &memoryStore{max: maxEntries, ll: list.New(), items: make(map[string]*list.Element)}
}

func (s *memoryStore) Get(_ context.Context, key string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.items[key]
	if !ok {
		return Entry{}, ErrMiss
	}
	it := el.Value.(*memoryItem)
	if it.entry.Expired() {
		s.removeLocked(el)
		return Entry{}, ErrMiss
	}
	s.ll.MoveToFront(el)
	return it.entry, nil
}

func (s *memoryStore) Set(_ context.Context, key string, entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[key]; ok {
		el.Value.(*memoryItem).entry = entry
		s.ll.MoveToFront(el)
		return nil
	}
	if s.ll.Len() >= s.max {
		s.evictLocked()
	}
	s.items[key] = s.ll.PushFront(&memoryItem{key: key, entry: entry})
	return nil
}

// evictLocked makes room for one entry: it drops every expired entry, and if
// none was expired, the least recently used one.
func (s *memoryStore) evictLocked() {
	for el := s.ll.Back(); el != nil; {
		prev := el.Prev()
		if el.Value.(*memoryItem).entry.Expired() {
			s.removeLocked(el)
		}
		el = prev
	}
	for s.ll.Len() >= s.max {
		s.removeLocked(s.ll.Back())
	}
}

func (s *memoryStore) removeLocked(el *list.Element) {
	s.ll.Remove(el)
	delete(s.items, el.Value.(*memoryItem).key)
}

func (s *memoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[key]; ok {
		s.removeLocked(el)
	}
	return nil
}

func (s *memoryStore) Clear(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ll.Init()
	s.items = make(map[string]*list.Element)
	return nil
}

func (s *memoryStore) Close() error { return nil }
