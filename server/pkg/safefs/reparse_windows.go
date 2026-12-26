//go:build windows

package safefs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const openReadNoBlockFlag = os.O_RDONLY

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
// FILE_SHARE_WRITE | FILE_SHARE_DELETE so concurrent atomic replacements via
// FileRenameInfoEx (FILE_RENAME_POSIX_SEMANTICS) unlink the previous entry
// without returning ERROR_ACCESS_DENIED while readers hold the file open.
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

// fileRenameInfoExLayout mirrors the fixed Win32 FILE_RENAME_INFO prefix used
// by SetFileInformationByHandle(FileRenameInfoEx) so unsafe.Offsetof computes
// exact native alignment across 64-bit and 32-bit Windows targets without
// hand-coded padding or unsafe pointer casts.
type fileRenameInfoExLayout struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// renameReplaceAtomic atomically replaces dst with src using Win32
// SetFileInformationByHandle(FileRenameInfoEx) with
// FILE_RENAME_REPLACE_IF_EXISTS | FILE_RENAME_POSIX_SEMANTICS on NTFS (Windows
// 10+ / Server 2019+). Unlike MoveFileExW, POSIX-semantics rename succeeds even
// while concurrent OpenReadShared readers hold active handles on dst. When the
// underlying filesystem does not support FileRenameInfoEx / POSIX semantics,
// it falls back cleanly to os.Rename.
func renameReplaceAtomic(src, dst string) error {
	err := renameFileInfoEx(src, dst)
	if err == nil {
		return nil
	}
	if isRenameInfoExUnsupportedError(err) {
		return os.Rename(src, dst)
	}
	return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
}

func renameFileInfoEx(src, dst string) error {
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}

	srcPtr, err := windows.UTF16PtrFromString(absSrc)
	if err != nil {
		return err
	}
	dstUTF16, err := windows.UTF16FromString(absDst)
	if err != nil {
		return err
	}
	const renameFlags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	buf, err := buildFileRenameInfoExBuffer(dstUTF16, renameFlags)
	if err != nil {
		return err
	}

	// Open src with FILE_FLAG_OPEN_REPARSE_POINT so symlinks/junctions are never
	// followed, and close the handle before returning so any fallback os.Rename
	// never contends with an open handle on src.
	h, err := windows.CreateFile(
		srcPtr,
		windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return err
	}
	setErr := windows.SetFileInformationByHandle(h, windows.FileRenameInfoEx, &buf[0], uint32(len(buf)))
	_ = windows.CloseHandle(h)
	return setErr
}

// maxWin32RenamePathBytes matches the Win32/NT UNICODE_STRING byte limit for
// extended paths (32,767 UTF-16 code units * 2 bytes).
const maxWin32RenamePathBytes = 65534

// buildFileRenameInfoExBuffer encodes a Win32 FILE_RENAME_INFO payload for
// FileRenameInfoEx using native struct field offsets. dstUTF16 must include a
// trailing NUL code unit (as returned by windows.UTF16FromString);
// FileNameLength is written in bytes excluding that NUL while the buffer keeps
// the trailing NUL to satisfy Win32 size validation.
func buildFileRenameInfoExBuffer(dstUTF16 []uint16, flags uint32) ([]byte, error) {
	if len(dstUTF16) <= 1 {
		return nil, fmt.Errorf("%w: destination path is empty", ErrUnsafePath)
	}
	nameBytesNoNul := (len(dstUTF16) - 1) * 2
	if nameBytesNoNul > maxWin32RenamePathBytes {
		return nil, fmt.Errorf("%w: destination path exceeds Win32 limit", ErrUnsafePath)
	}

	var layout fileRenameInfoExLayout
	flagsOff := int(unsafe.Offsetof(layout.Flags))
	lenOff := int(unsafe.Offsetof(layout.FileNameLength))
	nameOff := int(unsafe.Offsetof(layout.FileName))

	bufSize := nameOff + len(dstUTF16)*2
	if minSize := int(unsafe.Sizeof(layout)); bufSize < minSize {
		bufSize = minSize
	}
	buf := make([]byte, bufSize)
	binary.LittleEndian.PutUint32(buf[flagsOff:flagsOff+4], flags)
	// RootDirectory remains 0 because dstUTF16 carries an absolute Win32 path.
	binary.LittleEndian.PutUint32(buf[lenOff:lenOff+4], uint32(nameBytesNoNul))
	for i, u := range dstUTF16 {
		off := nameOff + i*2
		binary.LittleEndian.PutUint16(buf[off:off+2], u)
	}
	return buf, nil
}

// isRenameInfoExUnsupportedError reports whether err indicates the underlying
// filesystem or OS lacks FileRenameInfoEx / POSIX rename semantics and should
// fall back to os.Rename.
func isRenameInfoExUnsupportedError(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

// isTransientRenameError reports whether err is a transient Windows sharing or
// access-denied error that can happen briefly while another handle closes
// concurrently with atomic replacement.
func isTransientRenameError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
