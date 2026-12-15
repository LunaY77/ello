//go:build windows

package auth

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func assertNotReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("secret identity path must not be a symlink: %s", path)
	}
	if sys, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && sys != nil {
		if sys.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("secret identity path must not be a reparse point or NTFS junction: %s", path)
		}
	}
	return nil
}

func assertSafeRegularFile(path string, fi os.FileInfo) error {
	if err := assertNotReparseOrSymlink(path, fi); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("secret identity path is not a regular file: %s", path)
	}
	return nil
}

func restrictSecretFilePermissions(path string) error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return nil
	}
	defer func() {
		_ = token.Close()
	}()

	user, err := token.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return nil
	}
	sddl := fmt.Sprintf("D:P(A;;FA;;;%s)", user.User.Sid.String())
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return nil
	}
	_ = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
	return nil
}

func tightenExistingFilePermissions(path string, _ os.FileInfo) error {
	return restrictSecretFilePermissions(path)
}
