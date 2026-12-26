// Package proc implements cross-platform process-tree isolation using Windows
// Job Objects (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE), POSIX process groups, and
// reusable 4-level lease lifecycle primitives.
package proc

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

// Sentinel errors returned by process-tree guards and lease operations.
var (
	// ErrGuardClosed indicates that a TreeGuard handle has already been closed.
	ErrGuardClosed = errors.New("process tree guard is already closed")
	// ErrInvalidPID indicates a non-positive or protected host PID/PGID.
	ErrInvalidPID = errors.New("invalid or protected process identifier")
	// ErrProcessExited indicates that the target process (and its isolated
	// process group, if any) already exited before TreeGuard.Attach ran.
	ErrProcessExited = errors.New("process already exited")
	// ErrLeaseNotFound indicates that the requested lease ID does not exist.
	ErrLeaseNotFound = errors.New("lease not found")
	// ErrLeaseReleased indicates that the lease has already been released.
	ErrLeaseReleased = errors.New("lease is already released")
	// ErrLeaseScopeForbidden indicates cross-owner access to an existing lease.
	ErrLeaseScopeForbidden = errors.New("lease belongs to another owner scope")
	// ErrInvalidLeaseLevel indicates an unsupported 4-level lease tier.
	ErrInvalidLeaseLevel = errors.New("invalid lease level")
)

// StopSignal identifies which termination signal tier stopped a process tree.
type StopSignal string

// Supported termination signal tiers recorded in StopVerdict.
const (
	StopSignalNone StopSignal = "none"
	StopSignalTerm StopSignal = "SIGTERM"
	StopSignalKill StopSignal = "SIGKILL"
)

// TreeGuard owns an OS-level process-tree boundary (Windows Job Object or
// POSIX process group) so closing or terminating it reaps both direct children
// and any descendant grandchild processes without leaving orphans.
type TreeGuard interface {
	// ConfigureCmd prepares cmd before Start so it joins an isolated process
	// group on POSIX platforms.
	ConfigureCmd(cmd *exec.Cmd)
	// Attach binds a started process PID to the guard. Calling Attach
	// multiple times for the same PID is a safe no-op that never kills live
	// processes.
	Attach(pid int) error
	// AssignedPIDs returns a sorted snapshot of PIDs/PGIDs currently tracked
	// by this guard.
	AssignedPIDs() []int
	// IsOpen reports whether the underlying guard handle is still active.
	IsOpen() bool
	// Terminate performs staged shutdown on POSIX (SIGTERM -> grace -> SIGKILL)
	// and immediately hard-terminates the Job Object on Windows via
	// TerminateJobObject (0ms graceful window; grace only bounds the brief
	// post-kill exit poll up to 500ms). Releases OS handles idempotently
	// without holding caller write locks.
	Terminate(ctx context.Context, grace time.Duration) (StopSignal, error)
	// CloseWithoutKill releases the guard handle without terminating live
	// processes attached to it. On Windows it clears LimitFlags before
	// CloseHandle so duplicate Job Object cleanup never kills live processes.
	CloseWithoutKill() error
	// Close terminates every process inside the guard and releases OS handles.
	// Calling Close more than once is idempotent.
	Close() error
}
