//go:build !darwin

package watcher

// newPlatformBackend constructs the default OS file-watching backend for
// Windows (ReadDirectoryChangesW via fsnotify) and Linux (inotify via fsnotify).
func newPlatformBackend() (rawBackend, error) {
	return newFSNotifyBackend()
}
