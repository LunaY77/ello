//go:build !windows

package commands

// probeExecutableNotLocked is a no-op on Unix filesystems, which permit
// replacing an unlinked executable inode safely while processes hold the
// previous inode open.
func probeExecutableNotLocked(_ string) error {
	return nil
}
