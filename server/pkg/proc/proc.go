// Package proc implements cross-platform process-tree isolation using Windows
// Job Objects (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE) and POSIX process groups.
package proc

import "os/exec"

// TreeGuard owns an OS-level process-tree boundary (Windows Job Object or
// POSIX process group) so closing it terminates both direct children and any
// descendant grandchild processes without leaving orphans.
type TreeGuard interface {
	// ConfigureCmd prepares cmd before Start so it joins an isolated process
	// group on POSIX platforms.
	ConfigureCmd(cmd *exec.Cmd)
	// Attach binds a started process PID to the guard. Calling Attach
	// multiple times for the same PID is a safe no-op that never kills live
	// processes.
	Attach(pid int) error
	// Close terminates every process inside the guard and releases OS handles.
	// Calling Close more than once is idempotent.
	Close() error
}
