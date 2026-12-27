package ctxutil_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/pkg/ctxutil"
)

type ctxTraceKey struct{}

func TestCleanupContext_PreCancelledParentPreservesValuesAndExpiresOnTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.WithValue(context.Background(), ctxTraceKey{}, "trace-span-42"))
		cancelParent()
		if !errors.Is(parent.Err(), context.Canceled) {
			t.Fatalf("expected parent to be pre-cancelled, got %v", parent.Err())
		}

		cleanCtx, cancelClean := ctxutil.CleanupContext(parent, 200*time.Millisecond)
		defer cancelClean()

		if err := cleanCtx.Err(); err != nil {
			t.Fatalf("CleanupContext.Err() = %v immediately after pre-cancelled parent, want nil", err)
		}
		if got, _ := cleanCtx.Value(ctxTraceKey{}).(string); got != "trace-span-42" {
			t.Fatalf("CleanupContext.Value() = %q, want %q", got, "trace-span-42")
		}

		time.Sleep(200 * time.Millisecond)
		synctest.Wait()

		if !errors.Is(cleanCtx.Err(), context.DeadlineExceeded) {
			t.Fatalf("CleanupContext.Err() after timeout = %v, want context.DeadlineExceeded", cleanCtx.Err())
		}
	})
}

func TestCleanupContext_ParentCancelledLaterDoesNotCancelCleanup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.WithValue(context.Background(), ctxTraceKey{}, "req-99"))
		cleanCtx, cancelClean := ctxutil.CleanupContext(parent, time.Second)
		defer cancelClean()

		cancelParent()
		if err := cleanCtx.Err(); err != nil {
			t.Fatalf("CleanupContext cancelled when parent cancelled: %v", err)
		}
		if got, _ := cleanCtx.Value(ctxTraceKey{}).(string); got != "req-99" {
			t.Fatalf("CleanupContext.Value() = %q, want %q", got, "req-99")
		}

		cancelClean()
		if !errors.Is(cleanCtx.Err(), context.Canceled) {
			t.Fatalf("CleanupContext.Err() after explicit cancel = %v, want context.Canceled", cleanCtx.Err())
		}
	})
}

func TestCleanupContext_NilParentAndDefaultTimeoutFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		timeout time.Duration
	}{
		{name: "zero_timeout", timeout: 0},
		{name: "negative_timeout", timeout: -3 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				//nolint:staticcheck // SA1012: intentionally verifying nil parent fallback defense.
				cleanCtx, cancel := ctxutil.CleanupContext(nil, tc.timeout)
				defer cancel()

				if err := cleanCtx.Err(); err != nil {
					t.Fatalf("CleanupContext(nil, %v).Err() = %v, want nil", tc.timeout, err)
				}
				deadline, ok := cleanCtx.Deadline()
				if !ok {
					t.Fatal("expected CleanupContext to carry a finite deadline")
				}
				if got := deadline.Sub(start); got != ctxutil.DefaultCleanupTimeout {
					t.Fatalf("default deadline delta = %s, want %s", got, ctxutil.DefaultCleanupTimeout)
				}

				time.Sleep(ctxutil.DefaultCleanupTimeout)
				synctest.Wait()

				if !errors.Is(cleanCtx.Err(), context.DeadlineExceeded) {
					t.Fatalf("CleanupContext(nil, %v) after 5s = %v, want DeadlineExceeded", tc.timeout, cleanCtx.Err())
				}
			})
		})
	}
}
