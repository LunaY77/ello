//go:build darwin

package watcher

// newPlatformBackend constructs the macOS file-watching backend.
// Build-tag extension point: currently backed by fsnotify (kqueue) with a clean
// swap-in seam for native FSEvents without changing callers or debounce logic.
func newPlatformBackend() (rawBackend, error) {
	return newFSNotifyBackend()
}
