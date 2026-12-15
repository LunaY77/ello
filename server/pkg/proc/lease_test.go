package proc_test

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
)

type fakeTreeGuard struct {
	mu                sync.Mutex
	open              bool
	attached          []int
	terminated        atomic.Int32
	closedWithoutKill atomic.Int32
	onTerminate       func()
}

func newFakeTreeGuard() *fakeTreeGuard {
	return &fakeTreeGuard{open: true}
}

func (f *fakeTreeGuard) ConfigureCmd(_ *exec.Cmd) {}

func (f *fakeTreeGuard) Attach(pid int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open {
		return proc.ErrGuardClosed
	}
	f.attached = append(f.attached, pid)
	return nil
}

func (f *fakeTreeGuard) AssignedPIDs() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]int, len(f.attached))
	copy(out, f.attached)
	return out
}

func (f *fakeTreeGuard) IsOpen() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open
}

func (f *fakeTreeGuard) Terminate(_ context.Context, _ time.Duration) (proc.StopSignal, error) {
	f.mu.Lock()
	f.open = false
	cb := f.onTerminate
	f.mu.Unlock()
	f.terminated.Add(1)
	if cb != nil {
		cb()
	}
	return proc.StopSignalTerm, nil
}

func (f *fakeTreeGuard) CloseWithoutKill() error {
	f.mu.Lock()
	f.open = false
	f.mu.Unlock()
	f.closedWithoutKill.Add(1)
	return nil
}

func (f *fakeTreeGuard) Close() error {
	_, err := f.Terminate(context.Background(), 0)
	return err
}

// TestLeaseManagerFourLevelsAndTTL verifies all 4 lease levels (run, session,
// acceptance, manual), owner-scope isolation, and deterministic TTL expiration
// using Go 1.25 testing/synctest virtual time (zero real wall-clock sleep).
func TestLeaseManagerFourLevelsAndTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		mgr := proc.NewLeaseManager(
			proc.WithAcceptanceTTL(2*time.Hour),
			proc.WithTermGrace(time.Second),
		)

		runLease, err := mgr.CreateOrReuse(proc.LeaseSpec{
			LeaseID:    "lease-run",
			Level:      proc.LeaseLevelRun,
			OwnerScope: "bot-a:sess-1",
			SessionID:  "sess-1",
			RunID:      "run-1",
		})
		if err != nil {
			t.Fatalf("create run lease: %v", err)
		}
		sessLease, err := mgr.CreateOrReuse(proc.LeaseSpec{
			LeaseID:    "lease-sess",
			Level:      proc.LeaseLevelSession,
			OwnerScope: "bot-a:sess-1",
			SessionID:  "sess-1",
		})
		if err != nil {
			t.Fatalf("create session lease: %v", err)
		}
		accLease, err := mgr.CreateOrReuse(proc.LeaseSpec{
			LeaseID:    "lease-acc",
			Level:      proc.LeaseLevelAcceptance,
			OwnerScope: "bot-a:sess-1",
			SessionID:  "sess-1",
			ItemID:     "item-42",
		})
		if err != nil {
			t.Fatalf("create acceptance lease: %v", err)
		}
		manLease, err := mgr.CreateOrReuse(proc.LeaseSpec{
			LeaseID:    "lease-man",
			Level:      proc.LeaseLevelManual,
			OwnerScope: "bot-a:sess-1",
			SessionID:  "sess-1",
		})
		if err != nil {
			t.Fatalf("create manual lease: %v", err)
		}

		// Cross-owner reuse or reclaim must be rejected.
		if _, err := mgr.CreateOrReuse(proc.LeaseSpec{
			LeaseID:    runLease.LeaseID,
			Level:      proc.LeaseLevelRun,
			OwnerScope: "bot-b:sess-2",
		}); !errors.Is(err, proc.ErrLeaseScopeForbidden) {
			t.Fatalf("expected ErrLeaseScopeForbidden on cross-owner reuse, got %v", err)
		}
		if _, err := mgr.ReclaimLease(ctx, runLease.LeaseID, "bot-b:sess-2", "bad"); !errors.Is(err, proc.ErrLeaseScopeForbidden) {
			t.Fatalf("expected ErrLeaseScopeForbidden on cross-owner reclaim, got %v", err)
		}

		gRun, gSess, gAcc, gMan := newFakeTreeGuard(), newFakeTreeGuard(), newFakeTreeGuard(), newFakeTreeGuard()
		_, _ = mgr.AttachTerminal(runLease.LeaseID, proc.TerminalAttachment{TerminalID: "t-run", Ports: []int{3000}, Guard: gRun})
		_, _ = mgr.AttachTerminal(sessLease.LeaseID, proc.TerminalAttachment{TerminalID: "t-sess", Ports: []int{4000}, Guard: gSess})
		_, _ = mgr.AttachTerminal(accLease.LeaseID, proc.TerminalAttachment{TerminalID: "t-acc", Ports: []int{5000}, Guard: gAcc})
		_, _ = mgr.AttachTerminal(manLease.LeaseID, proc.TerminalAttachment{TerminalID: "t-man", Ports: []int{6000}, Guard: gMan})

		// 1. Run completion reclaims only run-level lease.
		rep := mgr.ReclaimForRun(ctx, "run-1")
		if rep.StoppedCount != 1 || gRun.terminated.Load() != 1 || gSess.terminated.Load() != 0 {
			t.Fatalf("unexpected run reclaim report: %+v", rep)
		}

		// 2. Virtual clock advances 90m -> touch extends acceptance TTL.
		time.Sleep(90 * time.Minute)
		if !mgr.Touch(accLease.LeaseID) {
			t.Fatal("expected Touch to succeed on active acceptance lease")
		}
		time.Sleep(90 * time.Minute)
		if rep := mgr.ReclaimExpiredAcceptance(ctx); rep.StoppedCount != 0 {
			t.Fatalf("acceptance lease expired too early after Touch: %+v", rep)
		}

		// 3. Another 31m -> total 121m since Touch -> acceptance lease expires.
		time.Sleep(31 * time.Minute)
		if rep := mgr.ReclaimExpiredAcceptance(ctx); rep.StoppedCount != 1 || gAcc.terminated.Load() != 1 {
			t.Fatalf("expected acceptance lease to expire after 2h idle, got %+v", rep)
		}

		// 4. Session close reclaims session lease, leaving manual lease untouched.
		if rep := mgr.ReclaimForSession(ctx, "sess-1", "session_archived"); rep.StoppedCount != 1 || gSess.terminated.Load() != 1 {
			t.Fatalf("expected session lease reclaimed, got %+v", rep)
		}
		if gMan.terminated.Load() != 0 {
			t.Fatal("manual lease must not be reclaimed by ReclaimForSession")
		}

		// 5. Server shutdown reclaims remaining manual lease.
		if rep := mgr.ReclaimAll(ctx, "server_shutdown"); rep.StoppedCount != 1 || gMan.terminated.Load() != 1 {
			t.Fatalf("expected manual lease reclaimed on ReclaimAll, got %+v", rep)
		}
	})
}

// TestLeaseManagerReclaimDoesNotHoldGlobalLock verifies that StopHook and
// TreeGuard.Terminate execute outside LeaseManager's global mutex so concurrent
// operations (List, Touch, AttachTerminal) never deadlock during teardown.
func TestLeaseManagerReclaimDoesNotHoldGlobalLock(t *testing.T) {
	ctx := context.Background()
	mgr := proc.NewLeaseManager()
	lease, err := mgr.CreateOrReuse(proc.LeaseSpec{
		LeaseID:    "lease-lockfree",
		Level:      proc.LeaseLevelRun,
		OwnerScope: "bot:s",
		RunID:      "r1",
	})
	if err != nil {
		t.Fatalf("CreateOrReuse: %v", err)
	}

	g := newFakeTreeGuard()
	listSucceededInsideHook := atomic.Bool{}
	g.onTerminate = func() {
		// Calling back into LeaseManager while Terminate is running would
		// deadlock immediately if m.mu were held during termination.
		_ = mgr.List("bot:s", true)
		listSucceededInsideHook.Store(true)
	}
	if _, err := mgr.AttachTerminal(lease.LeaseID, proc.TerminalAttachment{
		TerminalID: "term-1",
		Guard:      g,
	}); err != nil {
		t.Fatalf("AttachTerminal: %v", err)
	}

	rep := mgr.ReclaimForRun(ctx, "r1")
	if rep.StoppedCount != 1 || !listSucceededInsideHook.Load() {
		t.Fatalf("expected lock-free termination callback to complete, report=%+v", rep)
	}
}

// TestLeaseManagerSingleFlightAttachClosesSupersededGuardWithoutKill verifies
// that when a lease is reclaimed concurrently with AttachTerminal's out-of-lock
// guard creation, the orphaned guard is released via CloseWithoutKill.
func TestLeaseManagerSingleFlightAttachClosesSupersededGuardWithoutKill(t *testing.T) {
	ctx := context.Background()
	createdCh := make(chan *fakeTreeGuard, 1)
	proceedCh := make(chan struct{})

	mgr := proc.NewLeaseManager(proc.WithGuardFactory(func() (proc.TreeGuard, error) {
		g := newFakeTreeGuard()
		createdCh <- g
		<-proceedCh
		return g, nil
	}))

	lease, err := mgr.CreateOrReuse(proc.LeaseSpec{
		LeaseID:    "lease-race",
		Level:      proc.LeaseLevelSession,
		OwnerScope: "bot:s",
		SessionID:  "s",
	})
	if err != nil {
		t.Fatalf("CreateOrReuse: %v", err)
	}

	attachErrCh := make(chan error, 1)
	go func() {
		_, aErr := mgr.AttachTerminal(lease.LeaseID, proc.TerminalAttachment{
			TerminalID: "term-race",
			PID:        999999,
		})
		attachErrCh <- aErr
	}()

	created := <-createdCh
	// Reclaim the lease while AttachTerminal is mid-flight outside the lock.
	_, _ = mgr.ReclaimLease(ctx, lease.LeaseID, "bot:s", "race_reclaim")
	close(proceedCh)

	if err := <-attachErrCh; !errors.Is(err, proc.ErrLeaseReleased) {
		t.Fatalf("expected ErrLeaseReleased after concurrent reclaim, got %v", err)
	}
	if created.closedWithoutKill.Load() != 1 || created.terminated.Load() != 0 {
		t.Fatalf("expected superseded guard to call CloseWithoutKill once without terminating, got closeWithoutKill=%d terminated=%d",
			created.closedWithoutKill.Load(), created.terminated.Load())
	}
}

// TestLeaseManagerConcurrentAttachAndReclaimKillsLiveProcess verifies SEC-008:
// when ReclaimLease races with AttachTerminal's out-of-lock TreeGuard creation,
// stopTerminalJob falls back to PID/process-tree termination so the live child
// process never escapes as an orphan and CleanupReport records StoppedCount=1.
func TestLeaseManagerConcurrentAttachAndReclaimKillsLiveProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfgGuard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard for ConfigureCmd: %v", err)
	}
	cmd, waitDone := startSleepProcess(t, cfgGuard)
	_ = cfgGuard.CloseWithoutKill()
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		if proc.IsProcessAlive(pid) {
			_ = cmd.Process.Kill()
		}
		<-waitDone
	})

	inFactoryCh := make(chan struct{})
	releaseFactoryCh := make(chan struct{})
	mgr := proc.NewLeaseManager(
		proc.WithTermGrace(300*time.Millisecond),
		proc.WithGuardFactory(func() (proc.TreeGuard, error) {
			g, gErr := proc.NewTreeGuard()
			if gErr != nil {
				return nil, gErr
			}
			close(inFactoryCh)
			<-releaseFactoryCh
			return g, nil
		}),
	)

	lease, err := mgr.CreateOrReuse(proc.LeaseSpec{
		LeaseID:    "lease-race-live",
		Level:      proc.LeaseLevelSession,
		OwnerScope: "bot:s",
		SessionID:  "s",
	})
	if err != nil {
		t.Fatalf("CreateOrReuse: %v", err)
	}

	attachErrCh := make(chan error, 1)
	go func() {
		_, aErr := mgr.AttachTerminal(lease.LeaseID, proc.TerminalAttachment{
			TerminalID: "term-race-live",
			PID:        pid,
		})
		attachErrCh <- aErr
	}()

	<-inFactoryCh
	report, reclaimErr := mgr.ReclaimLease(ctx, lease.LeaseID, "bot:s", "race_reclaim_live")
	close(releaseFactoryCh)

	attachErr := <-attachErrCh
	if reclaimErr != nil {
		t.Fatalf("ReclaimLease unexpected error: %v", reclaimErr)
	}
	if attachErr == nil {
		t.Fatal("expected AttachTerminal to fail after concurrent reclaim")
	}
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("live process %d escaped concurrent reclaim", pid)
	}
	if proc.IsProcessAlive(pid) {
		t.Fatalf("live process %d still alive after concurrent reclaim", pid)
	}
	if report.StoppedCount != 1 || report.FailedCount != 0 {
		t.Fatalf("expected StoppedCount=1 FailedCount=0, got %+v", report)
	}
}

// TestLeaseManagerOverwriteExplicitGuardClosesOldWithoutKill verifies that
// replacing an explicit TreeGuard on the same terminalID releases the old
// guard via CloseWithoutKill (preventing Windows Job Object handle leaks)
// without killing the live process, and subsequent ReclaimLease closes the new guard.
func TestLeaseManagerOverwriteExplicitGuardClosesOldWithoutKill(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	g1, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard g1: %v", err)
	}
	g2, err := proc.NewTreeGuard()
	if err != nil {
		_ = g1.CloseWithoutKill()
		t.Fatalf("NewTreeGuard g2: %v", err)
	}

	cmd, waitDone := startSleepProcess(t, g1)
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = g1.CloseWithoutKill()
		_ = g2.CloseWithoutKill()
		if proc.IsProcessAlive(pid) {
			_ = cmd.Process.Kill()
		}
		<-waitDone
	})
	if err := g1.Attach(pid); err != nil {
		t.Fatalf("g1.Attach(%d): %v", pid, err)
	}
	if err := g2.Attach(pid); err != nil {
		t.Fatalf("g2.Attach(%d): %v", pid, err)
	}

	mgr := proc.NewLeaseManager(proc.WithTermGrace(300 * time.Millisecond))
	lease, err := mgr.CreateOrReuse(proc.LeaseSpec{
		LeaseID:    "lease-guard-overwrite",
		Level:      proc.LeaseLevelRun,
		OwnerScope: "bot:s",
		RunID:      "r-overwrite",
	})
	if err != nil {
		t.Fatalf("CreateOrReuse: %v", err)
	}

	if _, err := mgr.AttachTerminal(lease.LeaseID, proc.TerminalAttachment{
		TerminalID: "term-1",
		PID:        pid,
		Guard:      g1,
	}); err != nil {
		t.Fatalf("first AttachTerminal: %v", err)
	}
	if _, err := mgr.AttachTerminal(lease.LeaseID, proc.TerminalAttachment{
		TerminalID: "term-1",
		PID:        pid,
		Guard:      g2,
	}); err != nil {
		t.Fatalf("second AttachTerminal: %v", err)
	}

	// Old guard g1 must be closed without killing the live process; g2 remains open.
	if g1.IsOpen() {
		t.Fatal("expected replaced guard g1 to be closed via CloseWithoutKill (handle leak)")
	}
	if !g2.IsOpen() {
		t.Fatal("expected active guard g2 to remain open before reclaim")
	}
	if !proc.IsProcessAlive(pid) {
		t.Fatalf("live process %d was killed when replacing g1 with g2", pid)
	}

	report, err := mgr.ReclaimLease(ctx, lease.LeaseID, "bot:s", "overwrite_cleanup")
	if err != nil {
		t.Fatalf("ReclaimLease: %v", err)
	}
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("live process %d did not exit after ReclaimLease", pid)
	}
	if g2.IsOpen() {
		t.Fatal("expected active guard g2 to be closed after ReclaimLease")
	}
	if report.StoppedCount != 1 || report.FailedCount != 0 {
		t.Fatalf("expected StoppedCount=1 FailedCount=0, got %+v", report)
	}
}
