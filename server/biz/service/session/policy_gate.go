package session

import (
	"context"
	"sync"
	"time"
)

// Default concurrency quota and anti-ban stagger values aligned with policy.py.
const (
	DefaultMaxGlobalRuns            = 6
	DefaultMaxRunsPerBot            = 3
	DefaultMaxBackgroundRuns        = 2
	DefaultExternalHarnessLimit     = 2
	DefaultLaunchStagger            = 300 * time.Millisecond
	maxTrackedStaggerHarnessEntries = 64
)

// ConcurrencyPolicy configures multi-dimensional run quotas and external CLI
// launch staggering.
type ConcurrencyPolicy struct {
	MaxGlobalRuns               int
	MaxRunsPerBot               int
	MaxBackgroundRuns           int
	PerHarnessLimits            map[HarnessID]int
	DefaultExternalHarnessLimit int
	LaunchStagger               time.Duration
	StaggeredHarnesses          map[HarnessID]struct{}
}

// DefaultConcurrencyPolicy returns the production quota and anti-ban policy.
func DefaultConcurrencyPolicy() ConcurrencyPolicy {
	return ConcurrencyPolicy{
		MaxGlobalRuns:     DefaultMaxGlobalRuns,
		MaxRunsPerBot:     DefaultMaxRunsPerBot,
		MaxBackgroundRuns: DefaultMaxBackgroundRuns,
		PerHarnessLimits: map[HarnessID]int{
			HarnessAgy:    2,
			HarnessClaude: 2,
			HarnessCodex:  3,
			HarnessNative: 8,
		},
		DefaultExternalHarnessLimit: DefaultExternalHarnessLimit,
		LaunchStagger:               DefaultLaunchStagger,
		StaggeredHarnesses: map[HarnessID]struct{}{
			HarnessAgy:    {},
			HarnessClaude: {},
			HarnessCodex:  {},
		},
	}
}

// LimitForHarness returns the maximum concurrent run limit for harnessID.
func (p ConcurrencyPolicy) LimitForHarness(harnessID HarnessID) int {
	if limit, ok := p.PerHarnessLimits[harnessID]; ok && limit >= 1 {
		return limit
	}
	if p.DefaultExternalHarnessLimit >= 1 {
		return p.DefaultExternalHarnessLimit
	}
	return DefaultExternalHarnessLimit
}

// RequiresStagger reports whether harnessID must enforce launch staggering.
func (p ConcurrencyPolicy) RequiresStagger(harnessID HarnessID) bool {
	if p.LaunchStagger <= 0 {
		return false
	}
	_, ok := p.StaggeredHarnesses[harnessID]
	return ok
}

// SlotPermit represents an active multi-dimensional quota reservation.
type SlotPermit struct {
	RunID        string
	BotID        string
	HarnessID    HarnessID
	IsBackground bool
}

// ConcurrencySnapshot reports point-in-time slot utilization across all axes.
type ConcurrencySnapshot struct {
	ActiveGlobal     int
	ActiveBackground int
	ActiveByBot      map[string]int
	ActiveByHarness  map[HarnessID]int
	WaitingCount     int
}

type waitTicket struct {
	priority     int64
	seq          uint64
	botID        string
	harnessID    HarnessID
	isBackground bool
	notify       chan struct{}
}

// ConcurrencyGate atomically arbitrates Global, Bot, Background, and
// Per-Harness concurrency quotas with priority fairness and launch staggering.
type ConcurrencyGate struct {
	policy ConcurrencyPolicy
	clock  func() time.Time

	mu               sync.Mutex
	activeGlobal     int
	activeBackground int
	activeByBot      map[string]int
	activeByHarness  map[HarnessID]int
	waiters          []*waitTicket
	nextSeq          uint64

	staggerMu    sync.Mutex
	staggerLocks map[HarnessID]*sync.Mutex
	lastLaunchAt map[HarnessID]time.Time
}

// NewConcurrencyGate constructs a ConcurrencyGate with optional policy and clock.
func NewConcurrencyGate(policy *ConcurrencyPolicy, clock func() time.Time) *ConcurrencyGate {
	eff := DefaultConcurrencyPolicy()
	if policy != nil {
		eff = normalizePolicy(*policy)
	}
	if clock == nil {
		clock = time.Now
	}
	return &ConcurrencyGate{
		policy:          eff,
		clock:           clock,
		activeByBot:     make(map[string]int),
		activeByHarness: make(map[HarnessID]int),
		staggerLocks:    make(map[HarnessID]*sync.Mutex),
		lastLaunchAt:    make(map[HarnessID]time.Time),
	}
}

func normalizePolicy(p ConcurrencyPolicy) ConcurrencyPolicy {
	def := DefaultConcurrencyPolicy()
	if p.MaxGlobalRuns < 1 {
		p.MaxGlobalRuns = def.MaxGlobalRuns
	}
	if p.MaxRunsPerBot < 1 {
		p.MaxRunsPerBot = def.MaxRunsPerBot
	}
	if p.MaxBackgroundRuns < 1 {
		p.MaxBackgroundRuns = def.MaxBackgroundRuns
	}
	if p.DefaultExternalHarnessLimit < 1 {
		p.DefaultExternalHarnessLimit = def.DefaultExternalHarnessLimit
	}
	if p.PerHarnessLimits == nil {
		p.PerHarnessLimits = def.PerHarnessLimits
	}
	if p.StaggeredHarnesses == nil {
		p.StaggeredHarnesses = def.StaggeredHarnesses
	}
	return p
}

// Policy returns the active ConcurrencyPolicy.
func (g *ConcurrencyGate) Policy() ConcurrencyPolicy {
	return g.policy
}

// Snapshot returns a defensive point-in-time snapshot of slot usage.
func (g *ConcurrencyGate) Snapshot() ConcurrencySnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	byBot := make(map[string]int, len(g.activeByBot))
	for k, v := range g.activeByBot {
		byBot[k] = v
	}
	byHarness := make(map[HarnessID]int, len(g.activeByHarness))
	for k, v := range g.activeByHarness {
		byHarness[k] = v
	}
	return ConcurrencySnapshot{
		ActiveGlobal:     g.activeGlobal,
		ActiveBackground: g.activeBackground,
		ActiveByBot:      byBot,
		ActiveByHarness:  byHarness,
		WaitingCount:     len(g.waiters),
	}
}

// Acquire atomically claims all concurrency dimensions for a run, respecting
// priority fairness and context cancellation.
func (g *ConcurrencyGate) Acquire(
	ctx context.Context,
	runID, botID string,
	harnessID HarnessID,
	priority int64,
	isBackground bool,
) (SlotPermit, error) {
	if err := ctx.Err(); err != nil {
		return SlotPermit{}, err
	}
	g.mu.Lock()
	g.nextSeq++
	ticket := &waitTicket{
		priority:     priority,
		seq:          g.nextSeq,
		botID:        botID,
		harnessID:    harnessID,
		isBackground: isBackground,
		notify:       make(chan struct{}, 1),
	}
	g.waiters = append(g.waiters, ticket)

	for {
		if g.hasCapacityLocked(botID, harnessID, isBackground) && !g.higherPriorityEligibleAheadLocked(ticket) {
			g.allocateLocked(botID, harnessID, isBackground)
			g.removeWaiterLocked(ticket)
			g.notifyWaitersLocked()
			g.mu.Unlock()
			return SlotPermit{
				RunID:        runID,
				BotID:        botID,
				HarnessID:    harnessID,
				IsBackground: isBackground,
			}, nil
		}
		g.mu.Unlock()

		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.removeWaiterLocked(ticket)
			g.notifyWaitersLocked()
			g.mu.Unlock()
			return SlotPermit{}, ctx.Err()
		case <-ticket.notify:
			g.mu.Lock()
		}
	}
}

// Release returns a previously acquired SlotPermit and wakes waiting runs.
func (g *ConcurrencyGate) Release(permit SlotPermit) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.activeGlobal > 0 {
		g.activeGlobal--
	}
	if permit.IsBackground && g.activeBackground > 0 {
		g.activeBackground--
	}
	if next := g.activeByBot[permit.BotID] - 1; next <= 0 {
		delete(g.activeByBot, permit.BotID)
	} else {
		g.activeByBot[permit.BotID] = next
	}
	if next := g.activeByHarness[permit.HarnessID] - 1; next <= 0 {
		delete(g.activeByHarness, permit.HarnessID)
	} else {
		g.activeByHarness[permit.HarnessID] = next
	}
	g.notifyWaitersLocked()
}

// ApplyLaunchStagger enforces serialized per-harness launch staggering and
// returns the actual duration waited.
func (g *ConcurrencyGate) ApplyLaunchStagger(ctx context.Context, harnessID HarnessID) (time.Duration, error) {
	if !g.policy.RequiresStagger(harnessID) {
		return 0, nil
	}
	lock := g.getStaggerLock(harnessID)
	lock.Lock()
	defer lock.Unlock()

	now := g.clock()
	g.staggerMu.Lock()
	last, hasLast := g.lastLaunchAt[harnessID]
	g.staggerMu.Unlock()

	var waited time.Duration
	if hasLast {
		remaining := g.policy.LaunchStagger - now.Sub(last)
		if remaining > 0 {
			timer := time.NewTimer(remaining)
			select {
			case <-ctx.Done():
				timer.Stop()
				return 0, ctx.Err()
			case <-timer.C:
				waited = remaining
			}
		}
	}

	g.staggerMu.Lock()
	g.lastLaunchAt[harnessID] = g.clock()
	g.staggerMu.Unlock()
	return waited, nil
}

func (g *ConcurrencyGate) getStaggerLock(harnessID HarnessID) *sync.Mutex {
	g.staggerMu.Lock()
	defer g.staggerMu.Unlock()
	if lock, ok := g.staggerLocks[harnessID]; ok {
		return lock
	}
	if len(g.staggerLocks) >= maxTrackedStaggerHarnessEntries {
		for k := range g.staggerLocks {
			delete(g.staggerLocks, k)
			delete(g.lastLaunchAt, k)
			break
		}
	}
	lock := &sync.Mutex{}
	g.staggerLocks[harnessID] = lock
	return lock
}

func (g *ConcurrencyGate) hasCapacityLocked(botID string, harnessID HarnessID, isBackground bool) bool {
	if g.activeGlobal >= g.policy.MaxGlobalRuns {
		return false
	}
	if isBackground && g.activeBackground >= g.policy.MaxBackgroundRuns {
		return false
	}
	if g.activeByBot[botID] >= g.policy.MaxRunsPerBot {
		return false
	}
	return g.activeByHarness[harnessID] < g.policy.LimitForHarness(harnessID)
}

func (g *ConcurrencyGate) higherPriorityEligibleAheadLocked(ticket *waitTicket) bool {
	for _, other := range g.waiters {
		if other == ticket {
			continue
		}
		isHigher := other.priority > ticket.priority || (other.priority == ticket.priority && other.seq < ticket.seq)
		if isHigher && g.hasCapacityLocked(other.botID, other.harnessID, other.isBackground) {
			return true
		}
	}
	return false
}

func (g *ConcurrencyGate) allocateLocked(botID string, harnessID HarnessID, isBackground bool) {
	g.activeGlobal++
	if isBackground {
		g.activeBackground++
	}
	g.activeByBot[botID]++
	g.activeByHarness[harnessID]++
}

func (g *ConcurrencyGate) removeWaiterLocked(target *waitTicket) {
	for i, w := range g.waiters {
		if w == target {
			g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
			return
		}
	}
}

func (g *ConcurrencyGate) notifyWaitersLocked() {
	for _, w := range g.waiters {
		select {
		case w.notify <- struct{}{}:
		default:
		}
	}
}
