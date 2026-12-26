package automation

import (
	"context"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Start launches the gopool-managed background Cron and OnceWait scheduler loop.
// Calling Start on an already-started engine is an idempotent no-op.
func (e *Engine) Start(ctx context.Context) error {
	if e.IsDraining() {
		return errno.ServiceUnavailable
	}
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return nil
	}
	e.started = true
	e.stopped.Store(false)
	e.stopCh = make(chan struct{})
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.schedCancel = cancel
	e.schedWG.Add(1)
	e.mu.Unlock()

	e.spawn(loopCtx, func() {
		defer e.schedWG.Done()
		e.schedulerLoop(loopCtx)
	})
	return nil
}

// Close gracefully stops the background scheduler and waits for all in-flight
// automation run and once_wait wake goroutines to finish, ensuring zero
// goroutine leaks or post-close database writes.
func (e *Engine) Close() {
	e.mu.Lock()
	e.stopped.Store(true)
	wasStarted := e.started
	e.started = false
	schedCancel := e.schedCancel
	e.schedCancel = nil
	stopCh := e.stopCh
	e.mu.Unlock()

	if wasStarted {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
	e.wakeScheduler()
	if schedCancel != nil {
		schedCancel()
	}
	e.schedWG.Wait()

	e.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(e.runCancels))
	for k, fn := range e.runCancels {
		cancels = append(cancels, fn)
		delete(e.runCancels, k)
	}
	e.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	e.wg.Wait()
}

// WaitIdle blocks until all currently spawned automation runs finish or ctx ends.
func (e *Engine) WaitIdle(ctx context.Context) error {
	done := make(chan struct{})
	e.spawn(ctx, func() {
		e.wg.Wait()
		close(done)
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) schedulerLoop(ctx context.Context) {
	for !e.IsDraining() {
		if _, err := e.TickDue(ctx); err != nil {
			e.logger.Warn("automation: background TickDue failed", "err", err)
		}
		waitDur := e.computeNextSleepDuration(ctx)
		timer := time.NewTimer(waitDur)
		select {
		case <-e.stopCh:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-e.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (e *Engine) computeNextSleepDuration(ctx context.Context) time.Duration {
	now := e.db.Now()
	best := e.pollInterval

	rows, err := e.db.ReaderQuery.Automation.WithContext(ctx).
		Select(e.db.ReaderQuery.Automation.NextFireAt, e.db.ReaderQuery.Automation.DeadlineAt, e.db.ReaderQuery.Automation.Once).
		Where(e.db.ReaderQuery.Automation.Enabled.Eq(1)).
		Find()
	if err == nil {
		for _, r := range rows {
			if r.NextFireAt != nil {
				if t, pErr := dal.ParseISO(*r.NextFireAt); pErr == nil {
					best = minPositiveDuration(best, t.Sub(now))
				}
			}
			if r.Once != 0 && r.DeadlineAt != nil {
				if t, pErr := dal.ParseISO(*r.DeadlineAt); pErr == nil {
					best = minPositiveDuration(best, t.Sub(now))
				}
			}
		}
	}
	if dl, ok, err := e.onceWaits.EarliestDeadline(ctx); err == nil && ok {
		best = minPositiveDuration(best, dl.Sub(now))
	}
	if sw := e.getEventWaitSweeper(); sw != nil {
		if dl, ok, err := sw.EarliestDeadline(ctx); err == nil && ok {
			best = minPositiveDuration(best, dl.Sub(now))
		}
	}
	return best
}

func minPositiveDuration(cur, candidate time.Duration) time.Duration {
	if candidate <= 0 {
		return 10 * time.Millisecond
	}
	if candidate < cur {
		return candidate
	}
	return cur
}

func (e *Engine) wakeScheduler() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

// registerAsyncRun serializes wg.Add(1) with Close()'s stopped transition under
// e.mu so no async automation or once_wait wake goroutine can be spawned after
// Close() starts waiting on e.wg.
func (e *Engine) registerAsyncRun(parentCtx context.Context) (context.Context, func(), bool) {
	e.mu.Lock()
	if e.IsDraining() {
		e.mu.Unlock()
		return nil, nil, false
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(parentCtx))
	e.nextCancel++
	id := e.nextCancel
	e.runCancels[id] = cancel
	e.wg.Add(1)
	e.mu.Unlock()
	cleanup := func() {
		cancel()
		e.mu.Lock()
		delete(e.runCancels, id)
		e.mu.Unlock()
		e.wg.Done()
	}
	return runCtx, cleanup, true
}

func (e *Engine) spawnRun(ctx context.Context, trig queuedAutomationTrigger) {
	runCtx, cleanup, ok := e.registerAsyncRun(ctx)
	if !ok {
		e.releaseActiveSlot(trig.automationID, trig.automationRunID)
		return
	}
	e.spawn(runCtx, func() {
		defer cleanup()
		defer e.releaseAndDrainQueue(runCtx, trig.automationID, trig.automationRunID)
		e.executeRun(runCtx, trig)
	})
}

func (e *Engine) releaseActiveSlot(automationID, runID string) {
	e.mu.Lock()
	if set, ok := e.activeRuns[automationID]; ok {
		delete(set, runID)
		if len(set) == 0 {
			delete(e.activeRuns, automationID)
		}
	}
	e.mu.Unlock()
}

func (e *Engine) releaseAndDrainQueue(ctx context.Context, automationID, runID string) {
	e.mu.Lock()
	if set, ok := e.activeRuns[automationID]; ok {
		delete(set, runID)
		if len(set) == 0 {
			delete(e.activeRuns, automationID)
		}
	}
	if e.IsDraining() {
		e.mu.Unlock()
		return
	}
	queue := e.queuedRuns[automationID]
	if len(queue) > 0 && len(e.activeRuns[automationID]) == 0 {
		next := queue[0]
		if len(queue) == 1 {
			delete(e.queuedRuns, automationID)
		} else {
			e.queuedRuns[automationID] = queue[1:]
		}
		e.activeRuns[automationID] = map[string]struct{}{next.automationRunID: {}}
		e.mu.Unlock()
		e.spawnRun(ctx, next)
		return
	}
	e.mu.Unlock()
}
