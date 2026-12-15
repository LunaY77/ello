//go:build windows

package proc

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	size := uint32(unsafe.Sizeof(info))
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		size,
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("configure kill-on-job-close: %w", err)
	}
	return &winJobGuard{
		job:      job,
		attached: make(map[int]struct{}, 4),
	}, nil
}

// ConfigureCmd is a no-op on Windows because Job assignment happens via Attach
// after the process handle is created.
func (g *winJobGuard) ConfigureCmd(_ *exec.Cmd) {}

// Attach binds pid to the Windows Job Object. Re-attaching the same PID is
// idempotent and never terminates the live process.
func (g *winJobGuard) Attach(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid pid %d", pid)
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed || g.job == 0 {
		return errors.New("job guard is already closed")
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
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() {
		_ = windows.CloseHandle(hProc)
	}()

	if err := windows.AssignProcessToJobObject(g.job, hProc); err != nil {
		return fmt.Errorf("assign process %d to job object: %w", pid, err)
	}
	g.attached[pid] = struct{}{}
	return nil
}

// Close closes the underlying Job Object handle, causing Windows to terminate
// every attached process and all descendant grandchildren.
func (g *winJobGuard) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	handle := g.job
	g.job = 0
	g.mu.Unlock()

	if handle == 0 {
		return nil
	}
	if err := windows.CloseHandle(handle); err != nil {
		return fmt.Errorf("close windows job object: %w", err)
	}
	return nil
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
	const stillActive = 259
	return exitCode == stillActive
}
