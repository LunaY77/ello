// Package ctxutil provides context lifecycle helpers for bounded resource
// teardown that must outlive an already-cancelled inbound request context while
// preserving request-scoped values such as OpenTelemetry spans and structured
// logger fields.
package ctxutil

import (
	"context"
	"time"
)

// DefaultCleanupTimeout is the fallback deadline applied by CleanupContext when
// a non-positive timeout duration is supplied.
const DefaultCleanupTimeout = 5 * time.Second

// CleanupContext derives a bounded context detached from parent's cancellation
// chain via context.WithoutCancel (falling back to context.Background when
// parent is nil) so teardown operations retain trace and logger context values
// without aborting immediately when the caller's request context is cancelled.
// When timeout <= 0, DefaultCleanupTimeout (5s) is enforced.
func CleanupContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = DefaultCleanupTimeout
	}
	base := context.Background()
	if parent != nil {
		base = context.WithoutCancel(parent)
	}
	return context.WithTimeout(base, timeout)
}
