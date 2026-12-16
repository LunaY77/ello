package watcher

import "github.com/fsnotify/fsnotify"

// rawBackend abstracts the OS file-system notification engine so platform
// implementations (fsnotify on Linux/Windows, FSEvents hook on macOS) and
// deterministic synctest unit tests can share the same debounce and security
// filtering pipeline.
type rawBackend interface {
	add(path string) error
	remove(path string) error
	events() <-chan fsnotify.Event
	errors() <-chan error
	close() error
}

type fsnotifyBackend struct {
	w *fsnotify.Watcher
}

func newFSNotifyBackend() (rawBackend, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &fsnotifyBackend{w: w}, nil
}

func (b *fsnotifyBackend) add(path string) error         { return b.w.Add(path) }
func (b *fsnotifyBackend) remove(path string) error      { return b.w.Remove(path) }
func (b *fsnotifyBackend) events() <-chan fsnotify.Event { return b.w.Events }
func (b *fsnotifyBackend) errors() <-chan error          { return b.w.Errors }
func (b *fsnotifyBackend) close() error                  { return b.w.Close() }
