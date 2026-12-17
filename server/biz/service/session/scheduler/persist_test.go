package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// TestRecordRunPIDStopsImmediatelyOnContextCancel verifies that cancelling ctx
// while waiting between PID persistence retries exits recordRunPID immediately
// without issuing a second write attempt.
func TestRecordRunPIDStopsImmediatelyOnContextCancel(t *testing.T) {
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("cancel_during_retry_backoff_skips_second_attempt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sched := &RunScheduler{logger: discardLogger}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var attempts atomic.Int32
			done := make(chan struct{})
			go func() {
				defer close(done)
				sched.recordRunPIDWith(ctx, "run_pid_cancel_1", 4242, func(context.Context) error {
					attempts.Add(1)
					return errors.New("transient sqlite busy")
				})
			}()

			// Wait until attempt 1 has failed and recordRunPIDWith is blocked in the
			// 10ms retry backoff select.
			synctest.Wait()
			if got := attempts.Load(); got != 1 {
				t.Fatalf("expected 1 attempt before cancel, got %d", got)
			}

			cancel()
			synctest.Wait()

			select {
			case <-done:
			default:
				t.Fatal("expected recordRunPIDWith to return immediately after context cancellation")
			}
			if got := attempts.Load(); got != 1 {
				t.Fatalf("expected no retry after context cancellation (1 attempt), got %d", got)
			}
		})
	})

	t.Run("precancelled_context_skips_all_attempts", func(t *testing.T) {
		sched := &RunScheduler{logger: discardLogger}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var attempts atomic.Int32
		sched.recordRunPIDWith(ctx, "run_pid_precancel", 4242, func(context.Context) error {
			attempts.Add(1)
			return nil
		})
		if got := attempts.Load(); got != 0 {
			t.Fatalf("expected 0 attempts for already-cancelled context, got %d", got)
		}
	})
}
