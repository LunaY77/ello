package realtime

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/pkg/pty"
)

type synctestPTYSession struct {
	polls atomic.Int64
}

func (s *synctestPTYSession) ID() string                        { return "term_synctest" }
func (s *synctestPTYSession) WorktreeID() string                { return "wt_synctest" }
func (s *synctestPTYSession) Size() (int, int)                  { return 80, 24 }
func (s *synctestPTYSession) Status() string                    { return "running" }
func (s *synctestPTYSession) ExitCode() (int, bool)             { return 0, false }
func (s *synctestPTYSession) Write(p []byte) (int, error)       { return len(p), nil }
func (s *synctestPTYSession) Resize(_, _ int) error             { return nil }
func (s *synctestPTYSession) SendSignal(_ pty.SignalName) error { return nil }
func (s *synctestPTYSession) Subscribe() *pty.Subscription      { return nil }
func (s *synctestPTYSession) AttachClient() func()              { return nil }
func (s *synctestPTYSession) ForegroundProcessState(context.Context) (bool, string) {
	s.polls.Add(1)
	return false, ""
}

// TestPTYWSProcessPollBackoffAndActivityWakeupSynctest verifies the exact
// virtual-clock backoff progression (250ms grace -> 500ms -> 1s -> 2s -> 3s),
// immediate wakeup on PTY activity, and zero spin during high-throughput output.
func TestPTYWSProcessPollBackoffAndActivityWakeupSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gw := NewPTYWSGateway(PTYWSGatewayConfig{})
		if gw.processPollInterval != 250*time.Millisecond || gw.processPollMaxInterval != 3*time.Second {
			t.Fatalf("unexpected defaults: base=%v max=%v", gw.processPollInterval, gw.processPollMaxInterval)
		}

		pc := &ptyWSConn{activityCh: make(chan struct{}, 1)}
		sess := &synctestPTYSession{}
		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan struct{})
		go func() {
			defer close(done)
			gw.pumpProcessState(ctx, pc, sess, false, "")
		}()

		// Initial agile window: 250ms -> poll 1 (grace 1), +250ms -> poll 2 (grace 2),
		// +250ms -> poll 3 (triggers backoff to 500ms).
		for want := int64(1); want <= 3; want++ {
			time.Sleep(250 * time.Millisecond)
			synctest.Wait()
			if got := sess.polls.Load(); got != want {
				t.Fatalf("after %dms expected polls=%d, got %d", want*250, want, got)
			}
		}

		// Backed off to 500ms: must not fire at +250ms, must fire at +500ms.
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if got := sess.polls.Load(); got != 3 {
			t.Fatalf("expected no poll at 250ms into 500ms backoff, got %d", got)
		}
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if got := sess.polls.Load(); got != 4 {
			t.Fatalf("expected poll 4 after 500ms backoff, got %d", got)
		}

		// Smooth doubling: +1s -> poll 5, +2s -> poll 6, +3s (cap) -> poll 7, +3s -> poll 8.
		for _, step := range []struct {
			wait time.Duration
			want int64
		}{
			{1 * time.Second, 5},
			{2 * time.Second, 6},
			{3 * time.Second, 7},
			{3 * time.Second, 8},
		} {
			time.Sleep(step.wait - time.Millisecond)
			synctest.Wait()
			if got := sess.polls.Load(); got != step.want-1 {
				t.Fatalf("polled too early before %v: got %d, want %d", step.wait, got, step.want-1)
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if got := sess.polls.Load(); got != step.want {
				t.Fatalf("expected poll %d after %v, got %d", step.want, step.wait, got)
			}
		}

		// While sleeping inside the 3s idle window, activity wakes the poller and
		// restores the agile 250ms interval immediately.
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		pc.markActivity()
		synctest.Wait()
		if got := sess.polls.Load(); got != 8 {
			t.Fatalf("activity wakeup must schedule agile 250ms check without spin-polling, got %d", got)
		}
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if got := sess.polls.Load(); got != 9 {
			t.Fatalf("expected agile poll 9 at 250ms after activity wakeup, got %d", got)
		}

		// High-throughput burst in agile mode must produce exactly 1 poll per 250ms.
		for range 100 {
			pc.markActivity()
		}
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if got := sess.polls.Load(); got != 10 {
			t.Fatalf("high-throughput burst expected exactly 1 poll (total 10), got %d", got)
		}

		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("pumpProcessState did not exit after context cancellation")
		}
	})
}
