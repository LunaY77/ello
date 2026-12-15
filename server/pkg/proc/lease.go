package proc

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// LeaseLevel classifies the 4-tier lifecycle policy for managed process leases.
type LeaseLevel string

// Supported 4-tier lease levels aligned with legacy WorkbenchLeaseManager.
const (
	// LeaseLevelRun reclaims processes immediately when an agent run finishes.
	LeaseLevelRun LeaseLevel = "run"
	// LeaseLevelSession reclaims processes when the session is archived or closed.
	LeaseLevelSession LeaseLevel = "session"
	// LeaseLevelAcceptance binds processes to an acceptance item or idle TTL.
	LeaseLevelAcceptance LeaseLevel = "acceptance"
	// LeaseLevelManual retains processes until explicit cleanup or server shutdown.
	LeaseLevelManual LeaseLevel = "manual"
)

// Default timing parameters for 4-level lease lifecycle management.
const (
	DefaultAcceptanceTTL = 2 * time.Hour
	DefaultTermGrace     = 3 * time.Second
)

// Valid reports whether l is one of the four supported lease tiers.
func (l LeaseLevel) Valid() bool {
	switch l {
	case LeaseLevelRun, LeaseLevelSession, LeaseLevelAcceptance, LeaseLevelManual:
		return true
	default:
		return false
	}
}

// LeaseSpec describes parameters for creating or reusing a managed lease.
type LeaseSpec struct {
	LeaseID    string
	Level      LeaseLevel
	OwnerScope string
	SessionID  string
	RunID      string
	ItemID     string
	TTL        time.Duration
}

// TerminalAttachment describes a process/terminal resource attached to a lease.
type TerminalAttachment struct {
	TerminalID string
	Name       string
	PID        int
	Ports      []int
	Guard      TreeGuard
	// StopHook is an optional lock-free callback executed after Guard
	// termination (for example, removing a PTY session from a manager).
	StopHook func(ctx context.Context) error
}

// StopVerdict records the verified outcome of stopping one leased process tree.
type StopVerdict struct {
	TerminalID    string
	Name          string
	PID           int
	Stopped       bool
	SignalUsed    StopSignal
	ReleasedPorts []int
	Err           error
}

// CleanupReport aggregates verdicts across a single lease reclamation pass.
type CleanupReport struct {
	LeaseIDs      []string
	Reason        string
	StoppedCount  int
	FailedCount   int
	ReleasedPorts []int
	Verdicts      []StopVerdict
}

// LeaseSnapshot is an immutable point-in-time view of a managed lease.
type LeaseSnapshot struct {
	LeaseID     string
	Level       LeaseLevel
	OwnerScope  string
	SessionID   string
	RunID       string
	ItemID      string
	TerminalIDs []string
	TTL         time.Duration
	CreatedAt   time.Time
	LastActive  time.Time
	Released    bool
}

// LeaseManagerOption configures optional LeaseManager behaviors.
type LeaseManagerOption func(*LeaseManager)

// WithAcceptanceTTL overrides the default idle TTL applied to acceptance leases.
func WithAcceptanceTTL(ttl time.Duration) LeaseManagerOption {
	return func(m *LeaseManager) {
		if ttl > 0 {
			m.acceptanceTTL = ttl
		}
	}
}

// WithTermGrace overrides the graceful SIGTERM window before SIGKILL escalation.
func WithTermGrace(grace time.Duration) LeaseManagerOption {
	return func(m *LeaseManager) {
		if grace >= 0 {
			m.termGrace = grace
		}
	}
}

// WithGuardFactory overrides how AttachTerminal constructs a TreeGuard when
// the caller does not supply one.
func WithGuardFactory(fn func() (TreeGuard, error)) LeaseManagerOption {
	return func(m *LeaseManager) {
		if fn != nil {
			m.guardFactory = fn
		}
	}
}

type trackedTerminal struct {
	terminalID string
	name       string
	pid        int
	ports      map[int]struct{}
	guard      TreeGuard
	stopHook   func(ctx context.Context) error
}

type leaseRecord struct {
	leaseID    string
	level      LeaseLevel
	ownerScope string
	sessionID  string
	runID      string
	itemID     string
	terminals  map[string]*trackedTerminal
	createdAt  time.Time
	lastActive time.Time
	ttl        time.Duration
	released   bool
}

type bindKey struct {
	leaseID    string
	terminalID string
}

// LeaseManager tracks 4-level process leases with single-flight per-terminal
// TreeGuard attachment and lock-free reclamation. Global locks are never held
// while terminating process trees or running stop hooks.
type LeaseManager struct {
	mu            sync.Mutex
	leases        map[string]*leaseRecord
	bindLocks     map[bindKey]*sync.Mutex
	acceptanceTTL time.Duration
	termGrace     time.Duration
	guardFactory  func() (TreeGuard, error)
	nextSeq       atomic.Uint64
}

// NewLeaseManager constructs a 4-level LeaseManager ready for concurrent use.
func NewLeaseManager(opts ...LeaseManagerOption) *LeaseManager {
	m := &LeaseManager{
		leases:        make(map[string]*leaseRecord),
		bindLocks:     make(map[bindKey]*sync.Mutex),
		acceptanceTTL: DefaultAcceptanceTTL,
		termGrace:     DefaultTermGrace,
		guardFactory:  NewTreeGuard,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// CreateOrReuse creates a new lease or reuses an active lease matching
// spec.LeaseID within the same OwnerScope.
func (m *LeaseManager) CreateOrReuse(spec LeaseSpec) (LeaseSnapshot, error) {
	if !spec.Level.Valid() {
		return LeaseSnapshot{}, fmt.Errorf("%w: %q", ErrInvalidLeaseLevel, spec.Level)
	}
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	if spec.LeaseID != "" {
		if existing, ok := m.leases[spec.LeaseID]; ok && !existing.released {
			if existing.ownerScope != spec.OwnerScope {
				return LeaseSnapshot{}, fmt.Errorf("%w: lease %q", ErrLeaseScopeForbidden, spec.LeaseID)
			}
			existing.lastActive = now
			return snapshotLeaseLocked(existing), nil
		}
	}

	leaseID := spec.LeaseID
	if leaseID == "" {
		leaseID = fmt.Sprintf("lease_%d", m.nextSeq.Add(1))
	}
	ttl := spec.TTL
	if ttl <= 0 && spec.Level == LeaseLevelAcceptance {
		ttl = m.acceptanceTTL
	}

	rec := &leaseRecord{
		leaseID:    leaseID,
		level:      spec.Level,
		ownerScope: spec.OwnerScope,
		sessionID:  spec.SessionID,
		runID:      spec.RunID,
		itemID:     spec.ItemID,
		terminals:  make(map[string]*trackedTerminal),
		createdAt:  now,
		lastActive: now,
		ttl:        ttl,
	}
	m.leases[leaseID] = rec
	return snapshotLeaseLocked(rec), nil
}

// Touch refreshes the idle TTL timestamp of an active lease.
func (m *LeaseManager) Touch(leaseID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.leases[leaseID]
	if !ok || rec.released {
		return false
	}
	rec.lastActive = time.Now()
	return true
}

// AttachTerminal registers a terminal/PID under leaseID and binds its TreeGuard
// using a per-(leaseID, terminalID) single-flight lock outside the global mutex.
// If a concurrent race or release supersedes a newly created TreeGuard, the
// redundant guard is released via CloseWithoutKill so live processes are never
// killed accidentally.
func (m *LeaseManager) AttachTerminal(leaseID string, att TerminalAttachment) (LeaseSnapshot, error) {
	if att.TerminalID == "" {
		return LeaseSnapshot{}, fmt.Errorf("terminal_id must not be empty")
	}
	key := bindKey{leaseID: leaseID, terminalID: att.TerminalID}

	m.mu.Lock()
	rec, err := m.activeLeaseLocked(leaseID)
	if err != nil {
		m.mu.Unlock()
		return LeaseSnapshot{}, err
	}
	upsertTerminalLocked(rec, att, time.Now())
	bindMu := m.bindLockLocked(key)
	m.mu.Unlock()

	bindMu.Lock()
	defer bindMu.Unlock()

	existingGuard, err := m.readTerminalGuard(leaseID, att.TerminalID)
	if err != nil {
		return LeaseSnapshot{}, err
	}

	candidate, createdNew, err := m.ensureBoundGuard(existingGuard, att)
	if err != nil {
		return LeaseSnapshot{}, err
	}

	m.mu.Lock()
	snap, toClose, err := m.commitGuardLocked(leaseID, att.TerminalID, existingGuard, candidate, createdNew)
	m.mu.Unlock()
	if toClose != nil {
		_ = toClose.CloseWithoutKill()
	}
	return snap, err
}

func (m *LeaseManager) readTerminalGuard(leaseID, terminalID string) (TreeGuard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, err := m.activeLeaseLocked(leaseID)
	if err != nil {
		return nil, err
	}
	if tr, ok := rec.terminals[terminalID]; ok {
		return tr.guard, nil
	}
	return nil, nil
}

func (m *LeaseManager) ensureBoundGuard(existing TreeGuard, att TerminalAttachment) (TreeGuard, bool, error) {
	if att.Guard != nil {
		return att.Guard, false, nil
	}
	if existing != nil && existing.IsOpen() {
		if att.PID > 0 {
			if err := existing.Attach(att.PID); err != nil {
				return nil, false, err
			}
		}
		return existing, false, nil
	}
	if att.PID <= 0 {
		return nil, false, nil
	}
	fresh, err := m.guardFactory()
	if err != nil {
		return nil, false, err
	}
	if err := fresh.Attach(att.PID); err != nil {
		_ = fresh.CloseWithoutKill()
		return nil, false, err
	}
	return fresh, true, nil
}

func (m *LeaseManager) commitGuardLocked(
	leaseID, terminalID string,
	existing, candidate TreeGuard,
	createdNew bool,
) (LeaseSnapshot, TreeGuard, error) {
	rec, err := m.activeLeaseLocked(leaseID)
	if err != nil {
		var toClose TreeGuard
		if createdNew && candidate != nil {
			toClose = candidate
		}
		delete(m.bindLocks, bindKey{leaseID: leaseID, terminalID: terminalID})
		return LeaseSnapshot{}, toClose, err
	}
	tr, ok := rec.terminals[terminalID]
	if !ok {
		var toClose TreeGuard
		if createdNew && candidate != nil {
			toClose = candidate
		}
		return snapshotLeaseLocked(rec), toClose, nil
	}
	var toClose TreeGuard
	if tr.guard == nil || tr.guard == existing {
		if tr.guard != nil && tr.guard != candidate {
			// Release the replaced guard outside m.mu without killing live
			// processes so Windows Job Object handles never leak.
			toClose = tr.guard
		}
		tr.guard = candidate
	} else if createdNew && candidate != nil && candidate != tr.guard {
		toClose = candidate
	}
	rec.lastActive = time.Now()
	return snapshotLeaseLocked(rec), toClose, nil
}

// List returns immutable snapshots of leases, optionally filtering by ownerScope
// and whether released leases are included.
func (m *LeaseManager) List(ownerScope string, includeReleased bool) []LeaseSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LeaseSnapshot, 0, len(m.leases))
	for _, rec := range m.leases {
		if !includeReleased && rec.released {
			continue
		}
		if ownerScope != "" && rec.ownerScope != ownerScope {
			continue
		}
		out = append(out, snapshotLeaseLocked(rec))
	}
	return out
}

// ReclaimLease reclaims one lease by ID after verifying optional ownerScope.
func (m *LeaseManager) ReclaimLease(ctx context.Context, leaseID, ownerScope, reason string) (CleanupReport, error) {
	m.mu.Lock()
	rec, ok := m.leases[leaseID]
	if !ok {
		m.mu.Unlock()
		return CleanupReport{}, fmt.Errorf("%w: %q", ErrLeaseNotFound, leaseID)
	}
	if ownerScope != "" && rec.ownerScope != ownerScope {
		m.mu.Unlock()
		return CleanupReport{}, fmt.Errorf("%w: lease %q", ErrLeaseScopeForbidden, leaseID)
	}
	if rec.released {
		m.mu.Unlock()
		return CleanupReport{LeaseIDs: []string{leaseID}, Reason: reason}, nil
	}
	rec.released = true
	jobs := extractStopJobsLocked([]*leaseRecord{rec})
	m.cleanupBindLocksLocked([]*leaseRecord{rec})
	m.mu.Unlock()

	return m.reclaimJobs(ctx, []string{rec.leaseID}, jobs, reason), nil
}

// ReclaimForRun reclaims all active "run"-level leases matching runID.
func (m *LeaseManager) ReclaimForRun(ctx context.Context, runID string) CleanupReport {
	return m.reclaimMatching(ctx, "run_completed", func(r *leaseRecord) bool {
		return r.level == LeaseLevelRun && r.runID == runID
	})
}

// ReclaimForSession reclaims all non-manual leases matching sessionID.
func (m *LeaseManager) ReclaimForSession(ctx context.Context, sessionID, reason string) CleanupReport {
	if reason == "" {
		reason = "session_closed"
	}
	return m.reclaimMatching(ctx, reason, func(r *leaseRecord) bool {
		return r.sessionID == sessionID && r.level != LeaseLevelManual
	})
}

// ReclaimForItem reclaims all active "acceptance"-level leases bound to itemID.
func (m *LeaseManager) ReclaimForItem(ctx context.Context, itemID, reason string) CleanupReport {
	if reason == "" {
		reason = "item_closed"
	}
	return m.reclaimMatching(ctx, reason, func(r *leaseRecord) bool {
		return r.level == LeaseLevelAcceptance && r.itemID == itemID
	})
}

// ReclaimExpiredAcceptance reclaims acceptance leases whose idle duration has
// reached or exceeded their TTL.
func (m *LeaseManager) ReclaimExpiredAcceptance(ctx context.Context) CleanupReport {
	now := time.Now()
	return m.reclaimMatching(ctx, "acceptance_ttl_expired", func(r *leaseRecord) bool {
		return r.level == LeaseLevelAcceptance && r.ttl > 0 && now.Sub(r.lastActive) >= r.ttl
	})
}

// ReclaimAllOwned reclaims all active leases belonging to ownerScope.
func (m *LeaseManager) ReclaimAllOwned(ctx context.Context, ownerScope, reason string) CleanupReport {
	if reason == "" {
		reason = "explicit_cleanup_all"
	}
	return m.reclaimMatching(ctx, reason, func(r *leaseRecord) bool {
		return r.ownerScope == ownerScope
	})
}

// ReclaimAll reclaims every unreleased lease (used during graceful shutdown).
func (m *LeaseManager) ReclaimAll(ctx context.Context, reason string) CleanupReport {
	if reason == "" {
		reason = "server_shutdown"
	}
	return m.reclaimMatching(ctx, reason, func(*leaseRecord) bool { return true })
}

func (m *LeaseManager) reclaimMatching(
	ctx context.Context,
	reason string,
	pred func(*leaseRecord) bool,
) CleanupReport {
	m.mu.Lock()
	targets := make([]*leaseRecord, 0, 4)
	leaseIDs := make([]string, 0, 4)
	for _, rec := range m.leases {
		if rec.released || !pred(rec) {
			continue
		}
		rec.released = true
		targets = append(targets, rec)
		leaseIDs = append(leaseIDs, rec.leaseID)
	}
	jobs := extractStopJobsLocked(targets)
	m.cleanupBindLocksLocked(targets)
	m.mu.Unlock()

	if len(targets) == 0 {
		return CleanupReport{Reason: reason}
	}
	return m.reclaimJobs(ctx, leaseIDs, jobs, reason)
}

type terminalStopJob struct {
	terminalID string
	name       string
	pid        int
	ports      []int
	guard      TreeGuard
	stopHook   func(ctx context.Context) error
}

func extractStopJobsLocked(records []*leaseRecord) []terminalStopJob {
	jobs := make([]terminalStopJob, 0, len(records))
	for _, rec := range records {
		for _, tr := range rec.terminals {
			jobs = append(jobs, terminalStopJob{
				terminalID: tr.terminalID,
				name:       tr.name,
				pid:        tr.pid,
				ports:      sortedPorts(tr.ports),
				guard:      tr.guard,
				stopHook:   tr.stopHook,
			})
			tr.guard = nil
		}
	}
	return jobs
}

func (m *LeaseManager) reclaimJobs(ctx context.Context, leaseIDs []string, jobs []terminalStopJob, reason string) CleanupReport {
	report := CleanupReport{
		LeaseIDs: leaseIDs,
		Reason:   reason,
	}
	portSet := make(map[int]struct{})

	for _, job := range jobs {
		verdict := m.stopTerminalJob(ctx, job)
		report.Verdicts = append(report.Verdicts, verdict)
		if verdict.Stopped {
			report.StoppedCount++
			for _, p := range verdict.ReleasedPorts {
				portSet[p] = struct{}{}
			}
		} else {
			report.FailedCount++
		}
	}
	report.ReleasedPorts = sortedPorts(portSet)
	return report
}

func (m *LeaseManager) stopTerminalJob(ctx context.Context, job terminalStopJob) StopVerdict {
	sigUsed := StopSignalNone
	var err error
	if job.guard != nil {
		sigUsed, err = job.guard.Terminate(ctx, m.termGrace)
	}
	// If the lease was reclaimed while AttachTerminal was still constructing
	// its TreeGuard (job.guard == nil) — or if the PID somehow survived guard
	// termination — fall back to OS-level PID/process-tree termination so no
	// live orphan process can escape reclamation.
	if job.pid > 0 && (job.guard == nil || IsProcessAlive(job.pid)) {
		fbSig, fbErr := terminatePIDFallback(ctx, job.pid, m.termGrace)
		if sigUsed == StopSignalNone && fbSig != StopSignalNone {
			sigUsed = fbSig
		}
		if fbErr != nil && err == nil {
			err = fbErr
		}
	}
	if job.stopHook != nil {
		if hookErr := job.stopHook(ctx); hookErr != nil && err == nil {
			err = hookErr
		}
	}

	alive := job.pid > 0 && IsProcessAlive(job.pid)
	stopped := !alive && err == nil
	releasedPorts := job.ports
	if !stopped {
		releasedPorts = nil
	}
	return StopVerdict{
		TerminalID:    job.terminalID,
		Name:          job.name,
		PID:           job.pid,
		Stopped:       stopped,
		SignalUsed:    sigUsed,
		ReleasedPorts: releasedPorts,
		Err:           err,
	}
}

func (m *LeaseManager) activeLeaseLocked(leaseID string) (*leaseRecord, error) {
	rec, ok := m.leases[leaseID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrLeaseNotFound, leaseID)
	}
	if rec.released {
		return nil, fmt.Errorf("%w: %q", ErrLeaseReleased, leaseID)
	}
	return rec, nil
}

func (m *LeaseManager) bindLockLocked(key bindKey) *sync.Mutex {
	mu, ok := m.bindLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		m.bindLocks[key] = mu
	}
	return mu
}

func (m *LeaseManager) cleanupBindLocksLocked(records []*leaseRecord) {
	if len(records) == 0 {
		return
	}
	released := make(map[string]struct{}, len(records))
	for _, rec := range records {
		released[rec.leaseID] = struct{}{}
	}
	for k := range m.bindLocks {
		if _, ok := released[k.leaseID]; ok {
			delete(m.bindLocks, k)
		}
	}
}

func upsertTerminalLocked(rec *leaseRecord, att TerminalAttachment, now time.Time) {
	pid := att.PID
	if pid <= 0 && att.Guard != nil {
		if pids := att.Guard.AssignedPIDs(); len(pids) > 0 {
			pid = pids[0]
		}
	}
	tr, ok := rec.terminals[att.TerminalID]
	if !ok {
		name := att.Name
		if name == "" {
			name = att.TerminalID
		}
		tr = &trackedTerminal{
			terminalID: att.TerminalID,
			name:       name,
			pid:        pid,
			ports:      make(map[int]struct{}, len(att.Ports)),
			stopHook:   att.StopHook,
		}
		rec.terminals[att.TerminalID] = tr
	} else {
		if pid > 0 {
			tr.pid = pid
		}
		if att.Name != "" {
			tr.name = att.Name
		}
		if att.StopHook != nil {
			tr.stopHook = att.StopHook
		}
	}
	for _, p := range att.Ports {
		if p > 0 {
			tr.ports[p] = struct{}{}
		}
	}
	rec.lastActive = now
}

func snapshotLeaseLocked(rec *leaseRecord) LeaseSnapshot {
	ids := make([]string, 0, len(rec.terminals))
	for id := range rec.terminals {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return LeaseSnapshot{
		LeaseID:     rec.leaseID,
		Level:       rec.level,
		OwnerScope:  rec.ownerScope,
		SessionID:   rec.sessionID,
		RunID:       rec.runID,
		ItemID:      rec.itemID,
		TerminalIDs: ids,
		TTL:         rec.ttl,
		CreatedAt:   rec.createdAt,
		LastActive:  rec.lastActive,
		Released:    rec.released,
	}
}

func sortedPorts(portSet map[int]struct{}) []int {
	if len(portSet) == 0 {
		return nil
	}
	out := make([]int, 0, len(portSet))
	for p := range portSet {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
