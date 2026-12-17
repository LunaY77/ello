//go:build live_l1 && windows

package live_test

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// terminateProcess stops a live binary process by its exact process handle on
// Windows, where POSIX SIGTERM does not exist for console-detached children.
func terminateProcess(p *os.Process) error {
	if p == nil {
		return nil
	}
	err := p.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

// isProcessAlive reports whether pid is still active via OpenProcess and
// GetExitCodeProcess without spawning external tools.
func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}
