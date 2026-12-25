//go:build windows

package safefs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// IsSymlinkOrReparsePoint inspects path via Windows GetFileAttributes
// (FILE_ATTRIBUTE_REPARSE_POINT) first and os.Lstat second without following
// links so NTFS Directory Junctions—including dangling junctions—are detected.
func IsSymlinkOrReparsePoint(path string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, attrErr := windows.GetFileAttributes(ptr)
	if attrErr == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return true, nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	if attrErr != nil {
		return false, attrErr
	}
	return false, nil
}

// IsFileInfoSymlinkOrReparse checks both fi.Mode() and Win32
// FILE_ATTRIBUTE_REPARSE_POINT so NTFS Directory Junctions cannot bypass
// symlink-only checks.
func IsFileInfoSymlinkOrReparse(path string, fi os.FileInfo) (bool, error) {
	if fi == nil {
		return IsSymlinkOrReparsePoint(path)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	if sys, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && sys != nil {
		if sys.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return true, nil
		}
		return false, nil
	}
	return IsSymlinkOrReparsePoint(path)
}

// ResolveReparseTarget opens path following Windows reparse points (including
// NTFS Directory Junctions / mount points that filepath.EvalSymlinks may leave
// unexpanded) and returns the canonical real target path via GetFinalPathNameByHandle.
func ResolveReparseTarget(path string) (string, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	h, err := windows.CreateFile(
		ptr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", false
	}
	defer func() { _ = windows.CloseHandle(h) }()

	const fileNameNormalized uint32 = 0 // Win32 FILE_NAME_NORMALIZED | VOLUME_NAME_DOS
	buf := make([]uint16, windows.MAX_PATH+128)
	for {
		n, gErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
		if gErr != nil {
			return "", false
		}
		if int(n) < len(buf) {
			resolved := windows.UTF16ToString(buf[:n])
			return filepath.Clean(StripExtendedPrefix(resolved)), true
		}
		buf = make([]uint16, int(n)+1)
	}
}

// RestrictSecretFilePermissions applies a protected DACL granting full access
// exclusively to the current Windows user SID. Every Win32 API failure returns
// an explicit error (fail-closed, never silently ignored).
func RestrictSecretFilePermissions(path string) error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("open process token for ACL restriction on %s: %w", path, err)
	}
	defer func() {
		_ = token.Close()
	}()

	user, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("query token user SID for ACL restriction on %s: %w", path, err)
	}
	if user == nil || user.User.Sid == nil {
		return fmt.Errorf("current Windows process token user SID is nil for %s", path)
	}
	sddl := fmt.Sprintf("D:P(A;;FA;;;%s)", user.User.Sid.String())
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse owner-only SDDL for %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL from security descriptor for %s: %w", path, err)
	}
	if dacl == nil {
		return fmt.Errorf("extracted owner-only DACL is nil for %s", path)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return fmt.Errorf("apply protected owner-only DACL to %s: %w", path, err)
	}
	return nil
}

// TightenExistingSecretPermissions reapplies the protected owner-only DACL on Windows.
func TightenExistingSecretPermissions(path string, _ os.FileInfo) error {
	return RestrictSecretFilePermissions(path)
}

// OpenReadShared opens path for reading with FILE_SHARE_READ |
// FILE_SHARE_WRITE | FILE_SHARE_DELETE so concurrent atomic replacements
// (MoveFileExW / os.Rename) succeed without returning ERROR_ACCESS_DENIED
// while readers hold the file open.
func OpenReadShared(path string) (*os.File, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// isTransientRenameError reports whether err is a transient Windows sharing or
// access-denied error that can happen briefly while another handle closes
// concurrently with MoveFileExW.
func isTransientRenameError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
