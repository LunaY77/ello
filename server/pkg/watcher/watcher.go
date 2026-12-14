// Package watcher defines the platform-neutral workspace file-system watcher
// interface implemented per OS (FSEvents on macOS, ReadDirectoryChangesW on
// Windows, fsnotify on Linux) in Wave M1-A.
package watcher

import "context"

// Op describes the kind of file-system mutation observed.
type Op uint8

// Supported file-system mutation operations.
const (
	OpCreate Op = iota + 1
	OpWrite
	OpRemove
	OpRename
)

// Event represents a single normalized file-system change inside a workspace.
type Event struct {
	Path string
	Op   Op
}

// Watcher streams normalized file-system events for a rooted workspace.
type Watcher interface {
	Watch(ctx context.Context, root string) (<-chan Event, error)
	Close() error
}
