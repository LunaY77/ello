package scheduler

import (
	"context"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

const maxTrackedStaggerLaunchEntries = 64

// Default concurrency quota and anti-ban stagger values.
const (
	DefaultMaxGlobalRuns        = 6
	DefaultMaxRunsPerBot        = 3
	DefaultMaxBackgroundRuns    = 2
	DefaultExternalHarnessLimit = 2
	DefaultLaunchStagger        = 300 * time.Millisecond
)

// ConcurrencyPolicy configures multi-dimensional run quotas and external CLI
// launch staggering.
type ConcurrencyPolicy struct {
	MaxGlobalRuns               int
	MaxRunsPerBot               int
	MaxBackgroundRuns           int
	PerHarnessLimits            map[sse.HarnessID]int
	DefaultExternalHarnessLimit int
	LaunchStagger               time.Duration
	StaggeredHarnesses          map[sse.HarnessID]struct{}
}

// DefaultConcurrencyPolicy returns the production quota and anti-ban policy.
func DefaultConcurrencyPolicy() ConcurrencyPolicy {
	return ConcurrencyPolicy{
		MaxGlobalRuns:     DefaultMaxGlobalRuns,
		MaxRunsPerBot:     DefaultMaxRunsPerBot,
		MaxBackgroundRuns: DefaultMaxBackgroundRuns,
		PerHarnessLimits: map[sse.HarnessID]int{
			sse.HarnessAgy:    2,
			sse.HarnessClaude: 2,
			sse.HarnessCodex:  3,
			sse.HarnessNative: 8,
		},
		DefaultExternalHarnessLimit: DefaultExternalHarnessLimit,
		LaunchStagger:               DefaultLaunchStagger,
		StaggeredHarnesses: map[sse.HarnessID]struct{}{
			sse.HarnessAgy:    {},
			sse.HarnessClaude: {},
			sse.HarnessCodex:  {},
		},
	}
}

// LimitForHarness returns the maximum concurrent run limit for harnessID.
func (p ConcurrencyPolicy) LimitForHarness(harnessID sse.HarnessID) int {
	if limit, ok := p.PerHarnessLimits[harnessID]; ok && limit >= 1 {
		return limit
	}
	if p.DefaultExternalHarnessLimit >= 1 {
		return p.DefaultExternalHarnessLimit
	}
	return DefaultExternalHarnessLimit
}

// RequiresStagger reports whether harnessID must enforce launch staggering.
func (p ConcurrencyPolicy) RequiresStagger(harnessID sse.HarnessID) bool {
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
	HarnessID    sse.HarnessID
	IsBackground bool
}

// ConcurrencySnapshot reports point-in-time slot utilization across all axes.
type ConcurrencySnapshot struct {
	ActiveGlobal     int
	ActiveBackground int
	ActiveByBot      map[string]int
	ActiveByHarness  map[sse.HarnessID]int
	WaitingCount     int
}

type waitTicket struct {
	priority     int64
	seq          uint64
	botID        string
	harnessID    sse.HarnessID
	isBackground bool
	notify       chan struct{}
}

// ConcurrencyGate atomically arbitrates Global, Bot, Background, and
// Per-Harness concurrency quotas with priority fairness and launch staggering.
//
// Accounting invariant: active non-empty RunID permits are tracked in
// heldPermits under mu so Release is strictly idempotent per RunID. A run whose
// slot was proactively released while waiting (and later cancelled before
// reacquiring) can never double-decrement counters owned by other active runs.
//
// Staggering invariant: staggerLocks uses reference-counted pkg/keylock.Map so
// per-harness mutual exclusion is never broken by map eviction and idle harness
// keys are automatically reclaimed.
type ConcurrencyGate struct {
	policy ConcurrencyPolicy
	clock  func() time.Time

	mu               sync.Mutex
	activeGlobal     int
	activeBackground int
	activeByBot      map[string]int
	activeByHarness  map[sse.HarnessID]int
	heldPermits      map[string]SlotPermit
	waiters          []*waitTicket
	nextSeq          uint64

	staggerLocks keylock.Map[sse.HarnessID]
	staggerMu    sync.Mutex
	lastLaunchAt map[sse.HarnessID]time.Time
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
		activeByHarness: make(map[sse.HarnessID]int),
		heldPermits:     make(map[string]SlotPermit),
		lastLaunchAt:    make(map[sse.HarnessID]time.Time),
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
	byHarness := make(map[sse.HarnessID]int, len(g.activeByHarness))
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
	harnessID sse.HarnessID,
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
			permit := SlotPermit{
				RunID:        runID,
				BotID:        botID,
				HarnessID:    harnessID,
				IsBackground: isBackground,
			}
			g.allocateLocked(botID, harnessID, isBackground)
			if runID != "" {
				g.heldPermits[runID] = permit
			}
			g.removeWaiterLocked(ticket)
			g.notifyWaitersLocked()
			g.mu.Unlock()
			return permit, nil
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
// For non-empty RunID permits, Release is strictly idempotent: if the RunID is
// not currently held (e.g., already released while waiting and never
// reacquired), Release returns without mutating any active counters.
func (g *ConcurrencyGate) Release(permit SlotPermit) {
	g.mu.Lock()
	defer g.mu.Unlock()

	effective := permit
	if permit.RunID != "" {
		held, ok := g.heldPermits[permit.RunID]
		if !ok {
			return
		}
		delete(g.heldPermits, permit.RunID)
		effective = held
	}

	if g.activeGlobal > 0 {
		g.activeGlobal--
	}
	if effective.IsBackground && g.activeBackground > 0 {
		g.activeBackground--
	}
	if next := g.activeByBot[effective.BotID] - 1; next <= 0 {
		delete(g.activeByBot, effective.BotID)
	} else {
		g.activeByBot[effective.BotID] = next
	}
	if next := g.activeByHarness[effective.HarnessID] - 1; next <= 0 {
		delete(g.activeByHarness, effective.HarnessID)
	} else {
		g.activeByHarness[effective.HarnessID] = next
	}
	g.notifyWaitersLocked()
}

// ApplyLaunchStagger enforces serialized per-harness launch staggering and
// returns the actual duration waited.
func (g *ConcurrencyGate) ApplyLaunchStagger(ctx context.Context, harnessID sse.HarnessID) (time.Duration, error) {
	if !g.policy.RequiresStagger(harnessID) {
		return 0, nil
	}
	unlock := g.staggerLocks.Lock(harnessID)
	defer unlock()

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
	if _, exists := g.lastLaunchAt[harnessID]; !exists && len(g.lastLaunchAt) >= maxTrackedStaggerLaunchEntries {
		var oldestKey sse.HarnessID
		var oldestTime time.Time
		first := true
		for k, ts := range g.lastLaunchAt {
			if first || ts.Before(oldestTime) {
				oldestKey = k
				oldestTime = ts
				first = false
			}
		}
		if !first {
			delete(g.lastLaunchAt, oldestKey)
		}
	}
	g.lastLaunchAt[harnessID] = g.clock()
	g.staggerMu.Unlock()
	return waited, nil
}

func (g *ConcurrencyGate) hasCapacityLocked(botID string, harnessID sse.HarnessID, isBackground bool) bool {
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

func (g *ConcurrencyGate) allocateLocked(botID string, harnessID sse.HarnessID, isBackground bool) {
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
