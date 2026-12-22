//go:build windows

package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const winStillActiveExitCode uint32 = 259

type winJobGuard struct {
	mu       sync.Mutex
	job      windows.Handle
	attached map[int]struct{}
	closed   bool
}

// NewTreeGuard creates a Windows Job Object configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so closing the guard terminates the
// entire process tree atomically.
func NewTreeGuard() (TreeGuard, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create windows job object: %w", err)
	}
	if err := setJobLimitFlags(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("configure kill-on-job-close: %w", err)
	}
	return &winJobGuard{
		job:      job,
		attached: make(map[int]struct{}, 4),
	}, nil
}

func setJobLimitFlags(job windows.Handle, flags uint32) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = flags
	size := uint32(unsafe.Sizeof(info))
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		size,
	)
	return err
}

// ConfigureCmd is a no-op on Windows because Job assignment happens via Attach
// after the process handle is created.
func (g *winJobGuard) ConfigureCmd(_ *exec.Cmd) {}

// Attach binds pid to the Windows Job Object. Re-attaching the same PID is
// idempotent and never terminates the live process. Host own PID is refused.
func (g *winJobGuard) Attach(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("%w: pid %d", ErrInvalidPID, pid)
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed || g.job == 0 {
		return ErrGuardClosed
	}
	if _, exists := g.attached[pid]; exists {
		return nil
	}

	hProc, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(pid),
	)
	if err != nil {
		if !IsProcessAlive(pid) {
			return fmt.Errorf("%w: open process %d: %w", ErrProcessExited, pid, err)
		}
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() {
		_ = windows.CloseHandle(hProc)
	}()

	if err := windows.AssignProcessToJobObject(g.job, hProc); err != nil {
		if !IsProcessAlive(pid) {
			return fmt.Errorf("%w: assign process %d to job object: %w", ErrProcessExited, pid, err)
		}
		return fmt.Errorf("assign process %d to job object: %w", pid, err)
	}
	g.attached[pid] = struct{}{}
	return nil
}

// AssignedPIDs returns a sorted snapshot of PIDs assigned to this Job Object.
func (g *winJobGuard) AssignedPIDs() []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]int, 0, len(g.attached))
	for pid := range g.attached {
		out = append(out, pid)
	}
	slices.Sort(out)
	return out
}

// IsOpen reports whether the Windows Job Object handle is still open.
func (g *winJobGuard) IsOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.closed && g.job != 0
}

// CloseWithoutKill clears JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE (LimitFlags = 0)
// before closing the Job Object handle so releasing a duplicate or superseded
// guard never terminates live processes attached to it.
func (g *winJobGuard) CloseWithoutKill() error {
	handle, _ := g.takeHandleLocked()
	if handle == 0 {
		return nil
	}
	clearErr := setJobLimitFlags(handle, 0)
	closeErr := windows.CloseHandle(handle)
	if clearErr != nil {
		return fmt.Errorf("clear job limit flags before close: %w", clearErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close windows job object without kill: %w", closeErr)
	}
	return nil
}

// Terminate atomically terminates every process inside the Windows Job Object
// and closes the handle, then waits briefly for tracked PIDs to drain.
func (g *winJobGuard) Terminate(ctx context.Context, grace time.Duration) (StopSignal, error) {
	handle, pids := g.takeHandleLocked()
	if handle == 0 {
		return StopSignalNone, nil
	}

	hadLive := anyProcessAlive(pids)
	termErr := windows.TerminateJobObject(handle, 1)
	closeErr := windows.CloseHandle(handle)

	if hadLive {
		waitLimit := min(grace, 500*time.Millisecond)
		if waitLimit <= 0 {
			waitLimit = 250 * time.Millisecond
		}
		waitPIDsExit(ctx, pids, waitLimit)
	}

	sig := StopSignalNone
	if hadLive {
		sig = StopSignalKill
	}
	if termErr != nil && hadLive {
		return sig, fmt.Errorf("terminate windows job object: %w", termErr)
	}
	if closeErr != nil {
		return sig, fmt.Errorf("close windows job object: %w", closeErr)
	}
	return sig, nil
}

// Close closes the underlying Job Object handle, causing Windows to terminate
// every attached process and all descendant grandchildren.
func (g *winJobGuard) Close() error {
	handle, _ := g.takeHandleLocked()
	if handle == 0 {
		return nil
	}
	_ = windows.TerminateJobObject(handle, 1)
	if err := windows.CloseHandle(handle); err != nil {
		return fmt.Errorf("close windows job object: %w", err)
	}
	return nil
}

func (g *winJobGuard) takeHandleLocked() (windows.Handle, []int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, nil
	}
	g.closed = true
	handle := g.job
	g.job = 0
	pids := make([]int, 0, len(g.attached))
	for pid := range g.attached {
		pids = append(pids, pid)
	}
	return handle, pids
}

func anyProcessAlive(pids []int) bool {
	for _, pid := range pids {
		if IsProcessAlive(pid) {
			return true
		}
	}
	return false
}

func waitPIDsExit(ctx context.Context, pids []int, waitLimit time.Duration) {
	if !anyProcessAlive(pids) {
		return
	}
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-ticker.C:
			if !anyProcessAlive(pids) {
				return
			}
		}
	}
}

// IsProcessAlive reports whether pid currently refers to a running Windows process.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() {
		_ = windows.CloseHandle(h)
	}()
	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	return exitCode == winStillActiveExitCode
}

// terminatePIDFallback terminates a live Windows process (preferring a
// temporary nested Job Object so any descendant grandchildren are reaped
// atomically, with direct Win32 TerminateProcess fallback) when a lease is
// reclaimed before a terminal's TreeGuard has been committed.
func terminatePIDFallback(ctx context.Context, pid int, grace time.Duration) (StopSignal, error) {
	if pid <= 1 || pid == os.Getpid() {
		return StopSignalNone, fmt.Errorf("%w: pid %d", ErrInvalidPID, pid)
	}
	if !IsProcessAlive(pid) {
		return StopSignalNone, nil
	}

	if jobGuard, err := NewTreeGuard(); err == nil {
		if aErr := jobGuard.Attach(pid); aErr == nil {
			sig, tErr := jobGuard.Terminate(ctx, grace)
			if !IsProcessAlive(pid) {
				return sig, tErr
			}
		} else {
			_ = jobGuard.CloseWithoutKill()
		}
	}

	hProc, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		if !IsProcessAlive(pid) {
			return StopSignalNone, nil
		}
		return StopSignalNone, fmt.Errorf("open process %d for fallback terminate: %w", pid, err)
	}
	termErr := windows.TerminateProcess(hProc, 1)
	_ = windows.CloseHandle(hProc)

	waitLimit := min(grace, 500*time.Millisecond)
	if waitLimit <= 0 {
		waitLimit = 250 * time.Millisecond
	}
	waitPIDsExit(ctx, []int{pid}, waitLimit)

	if termErr != nil && IsProcessAlive(pid) {
		return StopSignalKill, fmt.Errorf("terminate process %d: %w", pid, termErr)
	}
	return StopSignalKill, nil
}
