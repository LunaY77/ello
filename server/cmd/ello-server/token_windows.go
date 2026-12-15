//go:build windows

package main

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func assertNotTokenReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("api.token path must not be a symlink: %s", path)
	}
	if sys, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && sys != nil {
		if sys.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("api.token path must not be a reparse point or NTFS junction: %s", path)
		}
	}
	return nil
}

func assertSafeTokenRegularFile(path string, fi os.FileInfo) error {
	if err := assertNotTokenReparseOrSymlink(path, fi); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("api.token path is not a regular file: %s", path)
	}
	return nil
}

func restrictOpenTokenFile(_ *os.File) error {
	return nil
}

// restrictTokenFilePermissions applies a Windows protected DACL granting full
// access exclusively to the current process owner SID (D:P(A;;FA;;;<SID>)),
// blocking inherited access by other local accounts.
func restrictTokenFilePermissions(path string) error {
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

func tightenExistingTokenFilePermissions(path string, _ *os.File, _ os.FileInfo) error {
	return restrictTokenFilePermissions(path)
}
