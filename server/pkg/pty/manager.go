package pty

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Default manager quotas and stream buffering settings.
const (
	DefaultMaxPerWorktree      = 16
	DefaultMaxTotalTerminals   = 64
	DefaultSubscriberQueueSize = 256
	DefaultExitedRetention     = 5 * time.Minute
	DefaultMaxRetainedExited   = 64
	defaultReadChunkBytes      = 8192
	exitOutputDrainWindow      = 100 * time.Millisecond
)

// ManagerConfig controls quotas, exited-session retention, and buffering for a PTY Manager.
type ManagerConfig struct {
	MaxPerWorktree      int
	MaxTotal            int
	RingBufferBytes     int
	SubscriberQueueSize int
	ExitedRetention     time.Duration
	MaxRetainedExited   int
}

// CreateRequest describes a managed PTY session to spawn.
type CreateRequest struct {
	ID         string
	WorktreeID string
	Cols       int
	Rows       int
	Dir        string
	Env        []string
	Command    string
	Args       []string
}

// StreamEvent represents either a chunk of PTY output or process exit.
type StreamEvent struct {
	Output   []byte
	Exited   bool
	ExitCode int
}

// Subscription delivers replay scrollback plus live non-blocking StreamEvents.
type Subscription struct {
	Replay []byte
	Events <-chan StreamEvent
	Cancel func()
}

// ManagedSession wraps a Session with a 128KB UTF-8-aligned ByteRingBuffer,
// non-blocking subscriber fan-out, and cross-platform exit supervision (closing
// Windows ConPTY handles once the child exits so the reader goroutine never
// blocks forever on a closed process).
type ManagedSession struct {
	ID         string
	WorktreeID string
	Session    *Session

	ring   *ByteRingBuffer
	subCap int

	subMu    sync.Mutex
	nextID   uint64
	subs     map[uint64]chan StreamEvent
	readDone chan struct{}
	doneCh   chan struct{}
	exited   bool
	exitedAt time.Time
	code     int
}

func newManagedSession(id, worktreeID string, sess *Session, ringBytes, subCap int) *ManagedSession {
	ms := &ManagedSession{
		ID:         id,
		WorktreeID: worktreeID,
		Session:    sess,
		ring:       NewByteRingBuffer(ringBytes),
		subCap:     subCap,
		subs:       make(map[uint64]chan StreamEvent),
		readDone:   make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
	go ms.readLoop()
	go ms.superviseLoop()
	return ms
}

func (m *ManagedSession) readLoop() {
	defer close(m.readDone)
	buf := make([]byte, defaultReadChunkBytes)
	for {
		n, err := m.Session.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			m.ring.Append(chunk)
			m.broadcast(StreamEvent{Output: chunk})
		}
		if err != nil {
			return
		}
	}
}

func (m *ManagedSession) superviseLoop() {
	defer close(m.doneCh)
	_ = m.Session.Wait()
	code, _ := m.Session.ExitCode()

	// Allow trailing bytes buffered inside ConPTY/POSIX pipes to drain, then
	// close the PTY + process-tree guard so Windows ConPTY readers unblock
	// deterministically and any detached grandchildren are reaped.
	timer := time.NewTimer(exitOutputDrainWindow)
	select {
	case <-m.readDone:
		timer.Stop()
	case <-timer.C:
		_ = m.Session.Close()
		<-m.readDone
	}
	_ = m.Session.Close()
	m.markExited(code)
}

func (m *ManagedSession) markExited(code int) {
	m.subMu.Lock()
	m.exited = true
	m.exitedAt = time.Now()
	m.code = code
	targets := make([]chan StreamEvent, 0, len(m.subs))
	for _, ch := range m.subs {
		targets = append(targets, ch)
	}
	clear(m.subs)
	m.subMu.Unlock()

	ev := StreamEvent{Exited: true, ExitCode: code}
	for _, ch := range targets {
		sendDropOldest(ch, ev)
		close(ch)
	}
}

// ExitedState reports whether the session has exited and when exit was observed.
func (m *ManagedSession) ExitedState() (bool, time.Time) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	return m.exited, m.exitedAt
}

func (m *ManagedSession) broadcast(ev StreamEvent) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	for _, ch := range m.subs {
		sendDropOldest(ch, ev)
	}
}

func sendDropOldest(ch chan StreamEvent, ev StreamEvent) {
	select {
	case ch <- ev:
		return
	default:
	}
	// Evict one oldest frame so high-throughput PTY output never stalls.
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- ev:
	default:
	}
}

// Subscribe atomically snapshots the UTF-8-aligned ring buffer and registers a
// live subscriber channel. Canceling a subscription never closes the PTY.
func (m *ManagedSession) Subscribe() *Subscription {
	m.subMu.Lock()
	defer m.subMu.Unlock()

	replay := m.ring.Snapshot(true)
	if m.exited {
		ch := make(chan StreamEvent, 1)
		ch <- StreamEvent{Exited: true, ExitCode: m.code}
		close(ch)
		return &Subscription{
			Replay: replay,
			Events: ch,
			Cancel: func() {},
		}
	}

	m.nextID++
	id := m.nextID
	ch := make(chan StreamEvent, m.subCap)
	m.subs[id] = ch
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			m.subMu.Lock()
			if c, ok := m.subs[id]; ok {
				delete(m.subs, id)
				close(c)
			}
			m.subMu.Unlock()
		})
	}
	return &Subscription{
		Replay: replay,
		Events: ch,
		Cancel: cancel,
	}
}

// RingBuffer exposes the session's bounded scrollback buffer.
func (m *ManagedSession) RingBuffer() *ByteRingBuffer {
	return m.ring
}

// Done returns a channel that closes once the PTY output pump and exit
// supervision have completely finished.
func (m *ManagedSession) Done() <-chan struct{} {
	return m.doneCh
}

// Close terminates the underlying PTY session and waits for its supervisor and
// reader goroutines to exit cleanly.
func (m *ManagedSession) Close() error {
	err := m.Session.Close()
	<-m.doneCh
	return err
}

// Manager coordinates multiple ManagedSessions with per-worktree and global
// quotas and lock-free teardown.
type Manager struct {
	mu       sync.Mutex
	cfg      ManagerConfig
	sessions map[string]*ManagedSession
	seq      atomic.Uint64
}

// NewManager creates a Manager configured with cfg (applying safe defaults).
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.MaxPerWorktree <= 0 {
		cfg.MaxPerWorktree = DefaultMaxPerWorktree
	}
	if cfg.MaxTotal <= 0 {
		cfg.MaxTotal = DefaultMaxTotalTerminals
	}
	if cfg.RingBufferBytes <= 0 {
		cfg.RingBufferBytes = DefaultRingBufferBytes
	}
	if cfg.SubscriberQueueSize <= 0 {
		cfg.SubscriberQueueSize = DefaultSubscriberQueueSize
	}
	if cfg.ExitedRetention <= 0 {
		cfg.ExitedRetention = DefaultExitedRetention
	}
	if cfg.MaxRetainedExited <= 0 {
		cfg.MaxRetainedExited = DefaultMaxRetainedExited
	}
	return &Manager{
		cfg:      cfg,
		sessions: make(map[string]*ManagedSession),
	}
}

// Create spawns and registers a new ManagedSession after pruning expired
// exited sessions and checking quotas.
func (m *Manager) Create(_ context.Context, req CreateRequest) (*ManagedSession, error) {
	m.mu.Lock()
	m.pruneExitedLocked(time.Now())
	if err := m.checkQuotaLocked(req.WorktreeID); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	id := req.ID
	if id == "" {
		id = fmt.Sprintf("term_%d", m.seq.Add(1))
	}
	if _, exists := m.sessions[id]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("pty session %q already exists", id)
	}
	m.mu.Unlock()

	sess, err := StartWithOptions(StartOptions{
		Cols:    req.Cols,
		Rows:    req.Rows,
		Dir:     req.Dir,
		Env:     req.Env,
		Command: req.Command,
		Args:    req.Args,
	})
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.pruneExitedLocked(time.Now())
	if err := m.checkQuotaLocked(req.WorktreeID); err != nil {
		m.mu.Unlock()
		_ = sess.Close()
		_ = sess.Wait()
		return nil, err
	}
	if _, exists := m.sessions[id]; exists {
		m.mu.Unlock()
		_ = sess.Close()
		_ = sess.Wait()
		return nil, fmt.Errorf("pty session %q already exists", id)
	}
	ms := newManagedSession(id, req.WorktreeID, sess, m.cfg.RingBufferBytes, m.cfg.SubscriberQueueSize)
	m.sessions[id] = ms
	m.mu.Unlock()
	return ms, nil
}

func (m *Manager) checkQuotaLocked(worktreeID string) error {
	if len(m.sessions) >= m.cfg.MaxTotal {
		return fmt.Errorf("%w: total=%d", ErrSessionLimitReached, m.cfg.MaxTotal)
	}
	if worktreeID == "" {
		return nil
	}
	wtCount := 0
	for _, s := range m.sessions {
		if s.WorktreeID == worktreeID {
			wtCount++
		}
	}
	if wtCount >= m.cfg.MaxPerWorktree {
		return fmt.Errorf("%w: worktree %q count=%d", ErrSessionLimitReached, worktreeID, m.cfg.MaxPerWorktree)
	}
	return nil
}

// PruneExited removes exited sessions older than maxAge (or all exited
// sessions when maxAge <= 0) and returns the number of removed entries.
func (m *Manager) PruneExited(maxAge time.Duration) int {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	removed := 0
	for id, ms := range m.sessions {
		exited, exitedAt := ms.ExitedState()
		if !exited {
			continue
		}
		if maxAge <= 0 || now.Sub(exitedAt) >= maxAge {
			delete(m.sessions, id)
			removed++
		}
	}
	return removed
}

func (m *Manager) pruneExitedLocked(now time.Time) {
	type exitedItem struct {
		id       string
		exitedAt time.Time
	}
	var retained []exitedItem
	for id, ms := range m.sessions {
		exited, exitedAt := ms.ExitedState()
		if !exited {
			continue
		}
		if now.Sub(exitedAt) >= m.cfg.ExitedRetention {
			delete(m.sessions, id)
			continue
		}
		retained = append(retained, exitedItem{id: id, exitedAt: exitedAt})
	}
	for len(retained) > m.cfg.MaxRetainedExited {
		oldestIdx := 0
		for i := 1; i < len(retained); i++ {
			if retained[i].exitedAt.Before(retained[oldestIdx].exitedAt) {
				oldestIdx = i
			}
		}
		delete(m.sessions, retained[oldestIdx].id)
		retained = append(retained[:oldestIdx], retained[oldestIdx+1:]...)
	}
}

// Get retrieves a registered ManagedSession by ID.
func (m *Manager) Get(id string) (*ManagedSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrSessionNotFound, id)
	}
	return ms, nil
}

// List returns registered sessions sorted by ID, optionally filtered by worktreeID.
func (m *Manager) List(worktreeID string) []*ManagedSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*ManagedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		if worktreeID != "" && ms.WorktreeID != worktreeID {
			continue
		}
		out = append(out, ms)
	}
	slices.SortFunc(out, func(a, b *ManagedSession) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}

// Delete removes session id from the manager and closes it outside the lock.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	ms, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrSessionNotFound, id)
	}
	delete(m.sessions, id)
	m.mu.Unlock()
	return ms.Close()
}

// CloseAll detaches and terminates every managed session without holding m.mu.
func (m *Manager) CloseAll() error {
	m.mu.Lock()
	targets := make([]*ManagedSession, 0, len(m.sessions))
	for id, ms := range m.sessions {
		delete(m.sessions, id)
		targets = append(targets, ms)
	}
	m.mu.Unlock()

	var firstErr error
	for _, ms := range targets {
		if err := ms.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
