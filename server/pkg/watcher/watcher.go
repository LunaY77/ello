// Package watcher defines the platform-neutral workspace file-system watcher
// interface and implements a debounced, sandbox-enforced recursive directory
// watcher over fsnotify (with build-tag platform extension points).
package watcher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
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

// Default debouncing and batching parameters aligned with legacy FsWatcher.
const (
	DefaultDebounce         = 250 * time.Millisecond
	DefaultMaxDebounce      = 2 * time.Second
	DefaultMaxPathsPerBatch = 64
	DefaultBufferSize       = 128
)

// DefaultIgnoreDirs lists noisy directories skipped during recursive watching
// and event filtering (aligned with legacy watcher_models.py).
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
// window along with overflow and git-dirty indicators.
type Batch struct {
	Root       string
	Events     []Event
	Overflow   bool
	TotalCount int
	GitDirty   bool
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
	cancels []context.CancelFunc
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
	w.cancels = append(w.cancels, cancel)
	w.wg.Add(1 + extraWG)
	w.mu.Unlock()

	out := make(chan Batch, w.cfg.BufferSize)
	go w.runLoop(watchCtx, cancel, rootReal, backend, out)
	return out, watchCtx, nil
}

// Close cancels all active watch loops and blocks until every internal
// goroutine has exited (zero goroutine leaks). Calling Close is idempotent.
func (w *FSWatcher) Close() error {
	w.mu.Lock()
	w.closed = true
	cancels := w.cancels
	w.cancels = nil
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
		isLink, lErr := isSymlinkOrReparsePoint(childPath)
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

type pendingState struct {
	events        map[string]Op
	overflowCount int
	overflow      bool
	gitDirty      bool
	firstAt       time.Time
}

func newPendingState() *pendingState {
	return &pendingState{
		events: make(map[string]Op),
	}
}

func (p *pendingState) hasPending() bool {
	return len(p.events) > 0 || p.gitDirty
}

func (p *pendingState) record(relSlash string, op Op, maxPaths int) {
	if p.firstAt.IsZero() {
		p.firstAt = time.Now()
	}
	if isGitInternalPath(relSlash) {
		p.gitDirty = true
		return
	}
	p.gitDirty = true
	if _, exists := p.events[relSlash]; exists || len(p.events) < maxPaths {
		p.events[relSlash] = op
		return
	}
	p.overflow = true
	p.overflowCount++
}

func (p *pendingState) drain(root string) Batch {
	events := make([]Event, 0, len(p.events))
	for path, op := range p.events {
		events = append(events, Event{Path: path, Op: op})
	}
	slices.SortFunc(events, func(a, b Event) int {
		if a.Path < b.Path {
			return -1
		}
		if a.Path > b.Path {
			return 1
		}
		return 0
	})
	batch := Batch{
		Root:       root,
		Events:     events,
		Overflow:   p.overflow,
		TotalCount: len(events) + p.overflowCount,
		GitDirty:   p.gitDirty,
	}
	clear(p.events)
	p.overflowCount = 0
	p.overflow = false
	p.gitDirty = false
	p.firstAt = time.Time{}
	return batch
}

type debounceTimer struct {
	timer *time.Timer
	ch    <-chan time.Time
}

func (d *debounceTimer) stop() {
	if d.timer == nil {
		return
	}
	if !d.timer.Stop() {
		select {
		case <-d.timer.C:
		default:
		}
	}
	d.ch = nil
}

func (d *debounceTimer) schedule(debounce, maxDebounce time.Duration, firstAt time.Time) {
	wait := debounce
	if !firstAt.IsZero() {
		if remaining := maxDebounce - time.Since(firstAt); remaining <= 0 {
			wait = 0
		} else if remaining < wait {
			wait = remaining
		}
	}
	if d.timer == nil {
		d.timer = time.NewTimer(wait)
	} else {
		d.stop()
		d.timer.Reset(wait)
	}
	d.ch = d.timer.C
}

func (w *FSWatcher) runLoop(
	ctx context.Context,
	cancel context.CancelFunc,
	rootReal string,
	backend rawBackend,
	out chan<- Batch,
) {
	defer w.wg.Done()
	defer cancel()
	defer close(out)
	defer func() {
		_ = backend.close()
	}()

	state := newPendingState()
	var dt debounceTimer
	defer dt.stop()

	for {
		select {
		case <-ctx.Done():
			return
		case rawEv, ok := <-backend.events():
			if !ok {
				return
			}
			if w.handleRawEvent(backend, rootReal, rawEv, state) {
				dt.schedule(w.cfg.Debounce, w.cfg.MaxDebounce, state.firstAt)
			}
		case _, ok := <-backend.errors():
			if !ok {
				return
			}
		case <-dt.ch:
			dt.ch = nil
			if !w.emitBatch(ctx, rootReal, state, out) {
				return
			}
		}
	}
}

func (w *FSWatcher) emitBatch(ctx context.Context, rootReal string, state *pendingState, out chan<- Batch) bool {
	if !state.hasPending() {
		return true
	}
	batch := state.drain(rootReal)
	select {
	case out <- batch:
		return true
	case <-ctx.Done():
		return false
	}
}

func (w *FSWatcher) handleRawEvent(
	backend rawBackend,
	rootReal string,
	rawEv fsnotify.Event,
	state *pendingState,
) bool {
	op, ok := translateOp(rawEv.Op)
	if !ok {
		return false
	}
	relSlash, valid := normalizeEventRelPath(rootReal, rawEv.Name)
	if !valid || w.isIgnoredPath(relSlash) {
		return false
	}
	if op == OpCreate {
		w.maybeWatchNewDir(backend, rootReal, filepath.Join(rootReal, filepath.FromSlash(relSlash)))
	}
	state.record(relSlash, op, w.cfg.MaxPathsPerBatch)
	return true
}

func (w *FSWatcher) maybeWatchNewDir(backend rawBackend, rootReal, candidate string) {
	isLink, err := isSymlinkOrReparsePoint(candidate)
	if err != nil || isLink {
		return
	}
	fi, err := os.Stat(candidate)
	if err != nil || !fi.IsDir() {
		return
	}
	_ = w.registerTree(backend, rootReal, candidate)
}

func translateOp(op fsnotify.Op) (Op, bool) {
	switch {
	case op.Has(fsnotify.Create):
		return OpCreate, true
	case op.Has(fsnotify.Remove):
		return OpRemove, true
	case op.Has(fsnotify.Rename):
		return OpRename, true
	case op.Has(fsnotify.Write):
		return OpWrite, true
	default:
		return 0, false
	}
}
