//go:build windows

package commands

import (
	"fmt"
	"syscall"
)

// probeExecutableNotLocked attempts an exclusive read/write open on an existing
// Windows executable so `ello upgrade --all` detects a running `ello-server.exe`
// before rotating it into an orphan `.old` file via NTFS rename.
func probeExecutableNotLocked(targetPath string) error {
	ptr, err := syscall.UTF16PtrFromString(targetPath)
	if err != nil {
		return fmt.Errorf("encode target path %q: %w", targetPath, err)
	}
	handle, err := syscall.CreateFile(
		ptr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0, // shareMode=0: require exclusive access to detect active mapped image
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return fmt.Errorf("executable %q is currently locked by another process: %w", targetPath, err)
	}
	_ = syscall.CloseHandle(handle)
	return nil
}
