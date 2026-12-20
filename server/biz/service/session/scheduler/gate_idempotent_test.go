package scheduler

import (
	"context"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

// TestConcurrencyGateReleaseIdempotentByRunID verifies that releasing the same
// non-empty RunID permit twice (such as when a waiting run releases its slot
// early and is then cancelled before reacquiring) never corrupts counters owned
// by other active runs, while empty-RunID permits preserve stateless release.
func TestConcurrencyGateReleaseIdempotentByRunID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	gate := NewConcurrencyGate(&ConcurrencyPolicy{
		MaxGlobalRuns:     2,
		MaxRunsPerBot:     2,
		MaxBackgroundRuns: 1,
		PerHarnessLimits:  map[sse.HarnessID]int{sse.HarnessNative: 2},
	}, nil)

	permitA, err := gate.Acquire(ctx, "run_a", "bot_a", sse.HarnessNative, PriorityInteractive, false)
	if err != nil {
		t.Fatalf("Acquire run_a: %v", err)
	}
	permitB, err := gate.Acquire(ctx, "run_b", "bot_b", sse.HarnessNative, PriorityInteractive, false)
	if err != nil {
		t.Fatalf("Acquire run_b: %v", err)
	}

	// Simulate run_a proactively releasing its slot while waiting_for_user.
	gate.Release(permitA)
	snap := gate.Snapshot()
	if snap.ActiveGlobal != 1 || snap.ActiveByBot["bot_b"] != 1 || snap.ActiveByHarness[sse.HarnessNative] != 1 {
		t.Fatalf("after first release of run_a, snapshot = %+v, want ActiveGlobal=1 bot_b=1 native=1", snap)
	}

	// Simulate executeRun defer releasing permitA a second time after cancellation while run_b is still active.
	gate.Release(permitA)
	snap = gate.Snapshot()
	if snap.ActiveGlobal != 1 || snap.ActiveByBot["bot_b"] != 1 || snap.ActiveByHarness[sse.HarnessNative] != 1 {
		t.Fatalf("double Release(run_a) corrupted run_b counters: %+v, want ActiveGlobal=1 bot_b=1 native=1", snap)
	}

	// Reacquiring run_a and releasing once must cleanly restore ActiveGlobal=1 (still holding run_b).
	reacqA, err := gate.Acquire(ctx, "run_a", "bot_a", sse.HarnessNative, PriorityInteractive, false)
	if err != nil {
		t.Fatalf("re-Acquire run_a: %v", err)
	}
	if snap := gate.Snapshot(); snap.ActiveGlobal != 2 || snap.ActiveByHarness[sse.HarnessNative] != 2 {
		t.Fatalf("after re-Acquire run_a, snapshot = %+v, want ActiveGlobal=2 native=2", snap)
	}
	gate.Release(reacqA)
	gate.Release(permitB)
	if snap := gate.Snapshot(); snap.ActiveGlobal != 0 || len(snap.ActiveByBot) != 0 || len(snap.ActiveByHarness) != 0 {
		t.Fatalf("after releasing both permits, snapshot = %+v, want all zero", snap)
	}

	// Empty RunID remains backwards-compatible stateless release.
	anon, err := gate.Acquire(ctx, "", "bot_anon", sse.HarnessNative, PriorityBackground, true)
	if err != nil {
		t.Fatalf("Acquire empty RunID: %v", err)
	}
	if snap := gate.Snapshot(); snap.ActiveGlobal != 1 || snap.ActiveBackground != 1 {
		t.Fatalf("after anon Acquire, snapshot = %+v, want ActiveGlobal=1 ActiveBackground=1", snap)
	}
	gate.Release(anon)
	if snap := gate.Snapshot(); snap.ActiveGlobal != 0 || snap.ActiveBackground != 0 {
		t.Fatalf("after anon Release, snapshot = %+v, want all zero", snap)
	}
}
