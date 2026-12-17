// Package watcher defines the platform-neutral workspace file-system watcher
// interface and implements a debounced, sandbox-enforced recursive directory
// watcher over fsnotify (with build-tag platform extension points).
package watcher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Op describes the kind of file-system mutation observed.
type Op uint8

// Supported file-system mutation operations.
const (
	OpCreate Op = iota + 1
	OpWrite
	OpRemove
	OpRename
)

// Default filesystem watcher debouncing and batching parameters.
const (
	DefaultDebounce         = 250 * time.Millisecond
	DefaultMaxDebounce      = 2 * time.Second
	DefaultMaxPathsPerBatch = 64
	DefaultBufferSize       = 128
)

// DefaultIgnoreDirs lists noisy directories skipped during recursive watching
// and event filtering.
var DefaultIgnoreDirs = []string{
	".git",
	"node_modules",
	".venv",
	"venv",
	"dist",
	"build",
	"__pycache__",
	".mypy_cache",
	".pytest_cache",
	".ruff_cache",
	"target",
	".next",
	".turbo",
}

// DefaultIgnoreGitSubpaths lists high-churn internal .git subpaths ignored even
// when TrackGitDirty is enabled.
var DefaultIgnoreGitSubpaths = []string{
	".git/objects",
	".git/logs",
	".git/hooks",
	".git/info",
	".git/packed-refs",
	".git/rr-cache",
}

// Event represents a single normalized file-system change inside a workspace.
type Event struct {
	Path string
	Op   Op
}

// Batch aggregates debounced file-system mutations emitted during one debounce
// window along with overflow, backend error, and git-dirty indicators.
type Batch struct {
	Root       string
	Events     []Event
	Overflow   bool
	TotalCount int
	GitDirty   bool
	Error      error
}

// Watcher streams normalized file-system events for a rooted workspace.
type Watcher interface {
	Watch(ctx context.Context, root string) (<-chan Event, error)
	Close() error
}

// Config configures an FSWatcher instance. Zero values receive safe defaults.
type Config struct {
	Debounce          time.Duration
	MaxDebounce       time.Duration
	MaxPathsPerBatch  int
	BufferSize        int
	IgnoreDirs        []string
	IgnoreGitSubpaths []string
	// TrackGitDirty allows .git metadata changes outside IgnoreGitSubpaths to
	// set Batch.GitDirty without emitting .git paths in Batch.Events.
	TrackGitDirty bool

	// backendFactory allows deterministic unit tests (including testing/synctest)
	// to inject a virtual rawBackend without touching real OS watchers.
	backendFactory func() (rawBackend, error)
}

// FSWatcher implements Watcher with recursive directory registration, NTFS
// Junction / symlink boundary enforcement, noise filtering, debouncing, and
// deterministic goroutine teardown.
type FSWatcher struct {
	cfg            Config
	ignoreDirs     map[string]struct{}
	ignoreGitPaths []string

	mu      sync.Mutex
	closed  bool
	nextID  uint64
	cancels map[uint64]context.CancelFunc
	wg      sync.WaitGroup
}

// New constructs an FSWatcher with the provided Config.
func New(cfg Config) *FSWatcher {
	if cfg.Debounce <= 0 {
		cfg.Debounce = DefaultDebounce
	}
	if cfg.MaxDebounce <= 0 {
		cfg.MaxDebounce = DefaultMaxDebounce
	}
	if cfg.MaxDebounce < cfg.Debounce {
		cfg.MaxDebounce = cfg.Debounce
	}
	if cfg.MaxPathsPerBatch <= 0 {
		cfg.MaxPathsPerBatch = DefaultMaxPathsPerBatch
	}
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = DefaultBufferSize
	}

	ignoreList := cfg.IgnoreDirs
	if ignoreList == nil {
		ignoreList = DefaultIgnoreDirs
	}
	ignoreSet := make(map[string]struct{}, len(ignoreList))
	for _, name := range ignoreList {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			ignoreSet[trimmed] = struct{}{}
		}
	}
	if cfg.TrackGitDirty {
		delete(ignoreSet, ".git")
	}

	gitSubpaths := cfg.IgnoreGitSubpaths
	if gitSubpaths == nil {
		gitSubpaths = DefaultIgnoreGitSubpaths
	}
	cleanGit := make([]string, 0, len(gitSubpaths))
	for _, p := range gitSubpaths {
		if trimmed := strings.Trim(strings.TrimSpace(filepath.ToSlash(p)), "/"); trimmed != "" {
			cleanGit = append(cleanGit, trimmed)
		}
	}

	return &FSWatcher{
		cfg:            cfg,
		ignoreDirs:     ignoreSet,
		ignoreGitPaths: cleanGit,
		cancels:        make(map[uint64]context.CancelFunc),
	}
}

// Watch starts watching root recursively and streams normalized, debounced
// workspace Events until ctx is canceled or Close is called.
func (w *FSWatcher) Watch(ctx context.Context, root string) (<-chan Event, error) {
	batches, watchCtx, err := w.startWatch(ctx, root, 1)
	if err != nil {
		return nil, err
	}
	out := make(chan Event, w.cfg.BufferSize)
	go func() {
		defer w.wg.Done()
		defer close(out)
		for {
			select {
			case <-watchCtx.Done():
				return
			case batch, ok := <-batches:
				if !ok {
					return
				}
				for _, ev := range batch.Events {
					select {
					case out <- ev:
					case <-watchCtx.Done():
						return
					}
				}
			}
		}
	}()
	return out, nil
}

// WatchBatches starts watching root recursively and emits debounced Batch
// snapshots until ctx is canceled or Close is called.
func (w *FSWatcher) WatchBatches(ctx context.Context, root string) (<-chan Batch, error) {
	batches, _, err := w.startWatch(ctx, root, 0)
	return batches, err
}

func (w *FSWatcher) startWatch(ctx context.Context, root string, extraWG int) (<-chan Batch, context.Context, error) {
	rootReal, err := ValidateRootPath(root)
	if err != nil {
		return nil, nil, err
	}

	backend, err := w.openBackend()
	if err != nil {
		return nil, nil, fmt.Errorf("create watcher backend: %w", err)
	}
	if err := w.registerTree(backend, rootReal, rootReal); err != nil {
		_ = backend.close()
		return nil, nil, err
	}

	watchCtx, cancel := context.WithCancel(ctx)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		cancel()
		_ = backend.close()
		return nil, nil, ErrWatcherClosed
	}
	w.nextID++
	watchID := w.nextID
	w.cancels[watchID] = cancel
	w.wg.Add(1 + extraWG)
	w.mu.Unlock()

	out := make(chan Batch, w.cfg.BufferSize)
	go w.runLoop(watchCtx, watchID, cancel, rootReal, backend, out)
	return out, watchCtx, nil
}

func (w *FSWatcher) unregisterWatch(watchID uint64) {
	w.mu.Lock()
	delete(w.cancels, watchID)
	w.mu.Unlock()
}

// Close cancels all active watch loops and blocks until every internal
// goroutine has exited (zero goroutine leaks). Calling Close is idempotent.
func (w *FSWatcher) Close() error {
	w.mu.Lock()
	w.closed = true
	cancels := make([]context.CancelFunc, 0, len(w.cancels))
	for _, cancel := range w.cancels {
		cancels = append(cancels, cancel)
	}
	clear(w.cancels)
	w.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	w.wg.Wait()
	return nil
}

func (w *FSWatcher) openBackend() (rawBackend, error) {
	if w.cfg.backendFactory != nil {
		return w.cfg.backendFactory()
	}
	return newPlatformBackend()
}

// registerTree adds dir and non-ignored, non-reparse subdirectories to backend
// without ever following symlinks or NTFS Directory Junctions.
func (w *FSWatcher) registerTree(backend rawBackend, rootReal, dir string) error {
	if err := backend.add(dir); err != nil {
		return fmt.Errorf("watch directory %q: %w", dir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		childPath := filepath.Join(dir, entry.Name())
		// Check reparse/symlink FIRST via os.Lstat + Windows attributes before
		// inspecting IsDir(), because NTFS junctions report IsDir() == true.
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(childPath)
		if lErr != nil || isLink {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		relSlash, ok := normalizeEventRelPath(rootReal, childPath)
		if !ok || w.isIgnoredPath(relSlash) {
			continue
		}
		if err := w.registerTree(backend, rootReal, childPath); err != nil {
			// Skip transient or disappearing directories without aborting root watch.
			continue
		}
	}
	return nil
}

func (w *FSWatcher) isIgnoredPath(relSlash string) bool {
	for _, part := range strings.Split(relSlash, "/") {
		if _, ignored := w.ignoreDirs[part]; ignored {
			return true
		}
	}
	for _, prefix := range w.ignoreGitPaths {
		if relSlash == prefix || strings.HasPrefix(relSlash, prefix+"/") {
			return true
		}
	}
	return false
}

func isGitInternalPath(relSlash string) bool {
	return relSlash == ".git" || strings.HasPrefix(relSlash, ".git/")
}
