package harness

import (
	"context"
	"sync"
	"time"
)

const (
	defaultACPPoolIdleTimeout = 10 * time.Minute
	defaultACPPoolMaxClients  = 4
)

// ACPPoolKey uniquely identifies an `agy --acp` process isolation bucket.
// When SingleRun is true (e.g. per-run unique ELLO_RUN_TOKEN / ELLO_RUN_ID env),
// Release closes and removes the entry immediately instead of leaving an
// unreusable idle subprocess in the pool until idle timeout or LRU eviction.
type ACPPoolKey struct {
	Binary        string
	BinaryMtimeNS int64
	EnvHash       string
	HomeDir       string
	LoginRevision int64
	SingleRun     bool
}

// ACPPoolStats summarizes live pool health and eviction counters.
type ACPPoolStats struct {
	ActiveClients int
	LoginRevision int64
	Evictions     int
	IdleEvictions int
}

// ACPClientDialer constructs a fresh AgyACPClient for a pool key (injectable in tests).
type ACPClientDialer func(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*AgyACPClient, error)

type acpPoolEntry struct {
	key       ACPPoolKey
	client    *AgyACPClient
	inFlight  int
	lastUsed  time.Time
	idleTimer *time.Timer
}

// AgyACPPool manages reusable `agy --acp` subprocesses keyed by binary/env/login
// revision, performing health eviction and virtual-clock-friendly idle expiry.
type AgyACPPool struct {
	idleTimeout time.Duration
	maxClients  int
	clock       func() time.Time
	dial        ACPClientDialer

	mu            sync.Mutex
	entries       map[ACPPoolKey]*acpPoolEntry
	loginRevision int64
	evictions     int
	idleEvictions int
	closed        bool
}

// ACPPoolOptions configures AgyACPPool.
type ACPPoolOptions struct {
	IdleTimeout time.Duration
	MaxClients  int
	Clock       func() time.Time
	Dial        ACPClientDialer
}

// NewAgyACPPool creates a new AgyACPPool.
func NewAgyACPPool(opts ACPPoolOptions) *AgyACPPool {
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = defaultACPPoolIdleTimeout
	}
	maxC := opts.MaxClients
	if maxC <= 0 {
		maxC = defaultACPPoolMaxClients
	}
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	return &AgyACPPool{
		idleTimeout: idle,
		maxClients:  maxC,
		clock:       clk,
		dial:        opts.Dial,
		entries:     make(map[ACPPoolKey]*acpPoolEntry),
	}
}

// LoginRevision returns the current monotonic login revision counter.
func (p *AgyACPPool) LoginRevision() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loginRevision
}

// Acquire returns a healthy pooled AgyACPClient for key, spawning one via Dial
// if absent or unhealthy, and increments its in-flight lease count.
func (p *AgyACPPool) Acquire(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*AgyACPClient, error) {
	var staleClient *AgyACPClient

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	key.LoginRevision = p.loginRevision
	if entry, ok := p.entries[key]; ok {
		if entry.client.IsHealthy() {
			if entry.idleTimer != nil {
				entry.idleTimer.Stop()
				entry.idleTimer = nil
			}
			entry.inFlight++
			entry.lastUsed = p.clock()
			c := entry.client
			p.mu.Unlock()
			return c, nil
		}
		staleClient = p.removeEntryLocked(key)
		p.evictions++
	}
	p.mu.Unlock()

	if staleClient != nil {
		_ = staleClient.Close()
	}

	client, err := p.dial(ctx, key, cwd, env)
	if err != nil {
		return nil, err
	}

	var evicted *AgyACPClient
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		return nil, context.Canceled
	}
	if key.LoginRevision != p.loginRevision {
		// Auth changed while dialing; hand back the client unpooled or close if needed.
		p.mu.Unlock()
		return client, nil
	}
	if existing, ok := p.entries[key]; ok && existing.client.IsHealthy() {
		if existing.idleTimer != nil {
			existing.idleTimer.Stop()
			existing.idleTimer = nil
		}
		existing.inFlight++
		existing.lastUsed = p.clock()
		c := existing.client
		p.mu.Unlock()
		_ = client.Close()
		return c, nil
	}
	if len(p.entries) >= p.maxClients {
		evicted = p.evictOldestIdleLocked()
	}
	p.entries[key] = &acpPoolEntry{
		key:      key,
		client:   client,
		inFlight: 1,
		lastUsed: p.clock(),
	}
	p.mu.Unlock()

	if evicted != nil {
		_ = evicted.Close()
	}
	return client, nil
}

// Release decrements the lease count for client and arms the idle expiry timer
// when no runs remain in flight (or immediately evicts if unhealthy).
func (p *AgyACPPool) Release(key ACPPoolKey, client *AgyACPClient) {
	var toClose *AgyACPClient

	p.mu.Lock()
	entry, ok := p.entries[key]
	if !ok || entry.client != client {
		p.mu.Unlock()
		if client != nil && (!client.IsHealthy() || key.SingleRun) {
			_ = client.Close()
		}
		return
	}
	if entry.inFlight > 0 {
		entry.inFlight--
	}
	entry.lastUsed = p.clock()
	if !entry.client.IsHealthy() || (key.SingleRun && entry.inFlight == 0) {
		toClose = p.removeEntryLocked(key)
		p.evictions++
	} else if entry.inFlight == 0 && !p.closed {
		p.armIdleTimerLocked(entry)
	}
	p.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
}

// EvictAll closes every pooled ACP process; when bumpLoginRevision is true
// (e.g. after a fresh Google OAuth sign-in) the pool login revision increments.
func (p *AgyACPPool) EvictAll(bumpLoginRevision bool) {
	p.mu.Lock()
	if bumpLoginRevision {
		p.loginRevision++
	}
	clients := make([]*AgyACPClient, 0, len(p.entries))
	for k, e := range p.entries {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		clients = append(clients, e.client)
		delete(p.entries, k)
		p.evictions++
	}
	p.mu.Unlock()

	for _, c := range clients {
		_ = c.Close()
	}
}

// Stats returns a point-in-time snapshot of pool activity and eviction counts.
func (p *AgyACPPool) Stats() ACPPoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ACPPoolStats{
		ActiveClients: len(p.entries),
		LoginRevision: p.loginRevision,
		Evictions:     p.evictions,
		IdleEvictions: p.idleEvictions,
	}
}

// Close shuts down the pool and terminates all pooled ACP child processes.
func (p *AgyACPPool) Close() error {
	p.mu.Lock()
	p.closed = true
	clients := make([]*AgyACPClient, 0, len(p.entries))
	for k, e := range p.entries {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		clients = append(clients, e.client)
		delete(p.entries, k)
	}
	p.mu.Unlock()

	for _, c := range clients {
		_ = c.Close()
	}
	return nil
}

func (p *AgyACPPool) armIdleTimerLocked(entry *acpPoolEntry) {
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
	}
	key := entry.key
	target := entry.client
	entry.idleTimer = time.AfterFunc(p.idleTimeout, func() {
		p.onIdleTimeout(key, target)
	})
}

func (p *AgyACPPool) onIdleTimeout(key ACPPoolKey, target *AgyACPClient) {
	var toClose *AgyACPClient
	p.mu.Lock()
	entry, ok := p.entries[key]
	if ok && entry.client == target && entry.inFlight == 0 {
		toClose = p.removeEntryLocked(key)
		p.evictions++
		p.idleEvictions++
	}
	p.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
}

func (p *AgyACPPool) removeEntryLocked(key ACPPoolKey) *AgyACPClient {
	entry, ok := p.entries[key]
	if !ok {
		return nil
	}
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
	delete(p.entries, key)
	return entry.client
}

func (p *AgyACPPool) evictOldestIdleLocked() *AgyACPClient {
	var oldestKey ACPPoolKey
	var oldest *acpPoolEntry
	for k, e := range p.entries {
		if e.inFlight > 0 {
			continue
		}
		if oldest == nil || e.lastUsed.Before(oldest.lastUsed) {
			oldest = e
			oldestKey = k
		}
	}
	if oldest == nil {
		return nil
	}
	p.evictions++
	return p.removeEntryLocked(oldestKey)
}
