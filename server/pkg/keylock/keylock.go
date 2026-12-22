package keylock

import "sync"

type lockEntry struct {
	mu   sync.Mutex
	refs int
}

// Map provides reference-counted mutual exclusion keyed by K. Entries are
// created on demand and deleted automatically when the final holder or waiter
// calls the returned unlock function.
type Map[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*lockEntry
}

// New constructs an empty keyed mutex Map.
func New[K comparable]() *Map[K] {
	return &Map[K]{
		entries: make(map[K]*lockEntry),
	}
}

// Lock acquires exclusive ownership of key and returns an idempotent unlock
// function. Callers must always invoke unlock (typically via defer) so the
// reference count returns to zero and idle keys are reclaimed.
func (m *Map[K]) Lock(key K) func() {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = make(map[K]*lockEntry)
	}
	entry, ok := m.entries[key]
	if !ok {
		entry = &lockEntry{}
		m.entries[key] = entry
	}
	entry.refs++
	m.mu.Unlock()

	entry.mu.Lock()

	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()

			m.mu.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(m.entries, key)
			}
			m.mu.Unlock()
		})
	}
}

// WithLock runs fn while holding the exclusive lock for key.
func (m *Map[K]) WithLock(key K, fn func()) {
	unlock := m.Lock(key)
	defer unlock()
	fn()
}

// Len returns the number of keys currently held or waited on.
func (m *Map[K]) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}
