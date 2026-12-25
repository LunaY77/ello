package safefs

import (
	"errors"
	"testing"
	"time"
)

func TestRetryAtomicRenameBackoffAndShortCircuit(t *testing.T) {
	t.Parallel()

	transientErr := errors.New("transient sharing violation")
	permanentErr := errors.New("permanent permission failure")
	isTransient := func(err error) bool { return errors.Is(err, transientErr) }

	t.Run("succeeds_after_transient_failures", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		var sleeps []time.Duration
		err := retryAtomicRename(
			"src",
			"dst",
			func(_, _ string) error {
				attempts++
				if attempts < 4 {
					return transientErr
				}
				return nil
			},
			isTransient,
			func(d time.Duration) { sleeps = append(sleeps, d) },
		)
		if err != nil {
			t.Fatalf("retryAtomicRename unexpected error: %v", err)
		}
		if attempts != 4 {
			t.Fatalf("attempts = %d, want 4", attempts)
		}
		wantSleeps := []time.Duration{5 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond}
		if len(sleeps) != len(wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
		}
		for i, want := range wantSleeps {
			if sleeps[i] != want {
				t.Fatalf("sleeps[%d] = %v, want %v", i, sleeps[i], want)
			}
		}
	})

	t.Run("stops_immediately_on_non_transient_error", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		sleepCount := 0
		err := retryAtomicRename(
			"src",
			"dst",
			func(_, _ string) error {
				attempts++
				return permanentErr
			},
			isTransient,
			func(time.Duration) { sleepCount++ },
		)
		if !errors.Is(err, permanentErr) {
			t.Fatalf("err = %v, want permanentErr", err)
		}
		if attempts != 1 || sleepCount != 0 {
			t.Fatalf("attempts=%d sleepCount=%d, want 1 and 0", attempts, sleepCount)
		}
	})

	t.Run("returns_last_error_when_exhausted", func(t *testing.T) {
		t.Parallel()
		attempts := 0
		var sleeps []time.Duration
		err := retryAtomicRename(
			"src",
			"dst",
			func(_, _ string) error {
				attempts++
				return transientErr
			},
			isTransient,
			func(d time.Duration) { sleeps = append(sleeps, d) },
		)
		if !errors.Is(err, transientErr) {
			t.Fatalf("err = %v, want transientErr", err)
		}
		if attempts != atomicRenameMaxAttempts || len(sleeps) != atomicRenameMaxAttempts-1 {
			t.Fatalf("attempts=%d sleeps=%d, want %d and %d", attempts, len(sleeps), atomicRenameMaxAttempts, atomicRenameMaxAttempts-1)
		}
		if sleeps[len(sleeps)-1] != atomicRenameMaxDelay {
			t.Fatalf("max capped delay = %v, want %v", sleeps[len(sleeps)-1], atomicRenameMaxDelay)
		}
	})
}
