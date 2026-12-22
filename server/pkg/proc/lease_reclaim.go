package proc

import (
	"context"
	"fmt"
	"slices"
	"time"
)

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
	rec.releasedAt = time.Now()
	jobs := extractStopJobsLocked([]*leaseRecord{rec})
	m.cleanupBindLocksLocked([]*leaseRecord{rec})
	m.pruneReleasedLocked(rec.releasedAt)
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
	now := time.Now()
	for _, rec := range m.leases {
		if rec.released || !pred(rec) {
			continue
		}
		rec.released = true
		rec.releasedAt = now
		targets = append(targets, rec)
		leaseIDs = append(leaseIDs, rec.leaseID)
	}
	jobs := extractStopJobsLocked(targets)
	m.cleanupBindLocksLocked(targets)
	m.pruneReleasedLocked(now)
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

// PruneReleased removes released lease records older than maxAge (or all
// released leases when maxAge <= 0) and returns the number of removed records.
func (m *LeaseManager) PruneReleased(maxAge time.Duration) int {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	removed := 0
	for id, rec := range m.leases {
		if !rec.released {
			continue
		}
		if maxAge <= 0 || now.Sub(rec.releasedAt) >= maxAge {
			delete(m.leases, id)
			removed++
		}
	}
	return removed
}

func (m *LeaseManager) pruneReleasedLocked(now time.Time) {
	retention := m.releasedRetention
	if retention <= 0 {
		retention = DefaultReleasedLeaseRetention
	}
	capLimit := m.maxRetained
	if capLimit <= 0 {
		capLimit = DefaultMaxRetainedReleasedLease
	}

	type releasedItem struct {
		id         string
		releasedAt time.Time
	}
	var retained []releasedItem
	for id, rec := range m.leases {
		if !rec.released {
			continue
		}
		if !rec.releasedAt.IsZero() && now.Sub(rec.releasedAt) >= retention {
			delete(m.leases, id)
			continue
		}
		retained = append(retained, releasedItem{id: id, releasedAt: rec.releasedAt})
	}
	for len(retained) > capLimit {
		oldestIdx := 0
		for i := 1; i < len(retained); i++ {
			if retained[i].releasedAt.Before(retained[oldestIdx].releasedAt) {
				oldestIdx = i
			}
		}
		delete(m.leases, retained[oldestIdx].id)
		retained = append(retained[:oldestIdx], retained[oldestIdx+1:]...)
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
