package keylock_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LunaY77/ello/server/pkg/keylock"
)

func TestMapMutualExclusionAndZeroLeak(t *testing.T) {
	t.Parallel()
	locks := keylock.New[string]()

	var activeA atomic.Int32
	var overlap atomic.Bool
	var wg sync.WaitGroup

	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				unlock := locks.Lock("alpha")
				if activeA.Add(1) > 1 {
					overlap.Store(true)
				}
				activeA.Add(-1)
				unlock()
				// Verify unlock is idempotent.
				unlock()
			}
		}()
	}

	// Distinct keys must not deadlock or serialize each other.
	enteredB := make(chan struct{})
	releaseB := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		locks.WithLock("beta", func() {
			close(enteredB)
			<-releaseB
		})
	}()
	<-enteredB
	locks.WithLock("gamma", func() {})
	close(releaseB)

	wg.Wait()

	if overlap.Load() {
		t.Fatal("detected concurrent overlap on same key")
	}
	if got := locks.Len(); got != 0 {
		t.Fatalf("expected 0 retained entries after unlock, got %d", got)
	}
}
