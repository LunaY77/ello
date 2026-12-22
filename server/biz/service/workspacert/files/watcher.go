package files

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/watcher"
)

const (
	defaultMaxWatchedTargets = 64
	defaultMaxWatchCallbacks = 128
)

// FsPathChange represents a normalized relative file-system change.
type FsPathChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// FsChangeBatch aggregates debounced workspace file-system changes.
type FsChangeBatch struct {
	WatchKey   string         `json:"watch_key"`
	WorktreeID string         `json:"worktree_id,omitempty"`
	ProjectID  string         `json:"project_id,omitempty"`
	RootPath   string         `json:"root_path"`
	Changes    []FsPathChange `json:"changes"`
	Overflow   bool           `json:"overflow"`
	TotalCount int            `json:"total_count"`
	GitDirty   bool           `json:"git_dirty"`
}

// FsChangeCallback handles debounced workspace change batches for hot-reload hooks.
type FsChangeCallback func(batch FsChangeBatch)

type fsChangedEventPayload struct {
	WorktreeID string         `json:"worktree_id"`
	Paths      []string       `json:"paths"`
	Changes    []FsPathChange `json:"changes"`
	Overflow   bool           `json:"overflow"`
	TotalCount int            `json:"total_count"`
}

type gitStatusDirtyEventPayload struct {
	WorktreeID string   `json:"worktree_id"`
	Paths      []string `json:"paths"`
	Overflow   bool     `json:"overflow"`
}

// WatcherBridgeConfig configures the ref-counted FSWatcher -> GlobalEventBus bridge.
type WatcherBridgeConfig struct {
	GlobalBus         GlobalEventPublisher
	WatcherConfig     watcher.Config
	MaxWatchedTargets int
	MaxCallbacks      int
}

type watchedTargetEntry struct {
	watchKey         string
	rootReal         string
	worktreeID       string
	projectID        string
	emitGlobalEvents bool
	refCount         int
	cancel           context.CancelFunc
	done             chan struct{}
}

type watchCallbackReg struct {
	id        string
	watchKey  string
	pathGlobs []string
	callback  FsChangeCallback
}

// WatcherBridge wraps server/pkg/watcher.FSWatcher with per-worktree reference
// counting, debounced Global SSE broadcasting (entity=fs and entity=git), and
// doublestar-powered hot-reload callbacks.
type WatcherBridge struct {
	bus        GlobalEventPublisher
	fsWatcher  *watcher.FSWatcher
	maxTargets int
	maxCBs     int
	cbSeq      atomic.Uint64

	mu        sync.Mutex
	entries   map[string]*watchedTargetEntry
	callbacks map[string]watchCallbackReg
	closed    bool
	wg        sync.WaitGroup
}

// NewWatcherBridge creates a WatcherBridge with TrackGitDirty enabled by default.
func NewWatcherBridge(cfg WatcherBridgeConfig) *WatcherBridge {
	wcfg := cfg.WatcherConfig
	wcfg.TrackGitDirty = true
	maxTargets := cfg.MaxWatchedTargets
	if maxTargets <= 0 {
		maxTargets = defaultMaxWatchedTargets
	}
	maxCBs := cfg.MaxCallbacks
	if maxCBs <= 0 {
		maxCBs = defaultMaxWatchCallbacks
	}
	return &WatcherBridge{
		bus:        cfg.GlobalBus,
		fsWatcher:  watcher.New(wcfg),
		maxTargets: maxTargets,
		maxCBs:     maxCBs,
		entries:    make(map[string]*watchedTargetEntry),
		callbacks:  make(map[string]watchCallbackReg),
	}
}

// RefCount returns the current reference count for watchKey.
func (b *WatcherBridge) RefCount(watchKey string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e, ok := b.entries[watchKey]; ok {
		return e.refCount
	}
	return 0
}

// ActiveKeys returns a sorted snapshot of all actively watched keys.
func (b *WatcherBridge) ActiveKeys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	keys := make([]string, 0, len(b.entries))
	for k := range b.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// RegisterCallback attaches a hot-reload callback filtered by optional watchKey
// and doublestar path glob patterns (supporting `**`), returning its registration ID.
func (b *WatcherBridge) RegisterCallback(cb FsChangeCallback, watchKey string, pathGlobs []string) (string, error) {
	if cb == nil {
		return "", errno.InvalidParameter.WithMessage("callback must not be nil.")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", errno.ServiceUnavailable.WithMessage("WatcherBridge is closed.")
	}
	if len(b.callbacks) >= b.maxCBs {
		return "", errno.RateLimited.WithMessage("WatcherBridge callback limit reached.")
	}
	id := fmt.Sprintf("fscb_%d", b.cbSeq.Add(1))
	b.callbacks[id] = watchCallbackReg{
		id:        id,
		watchKey:  watchKey,
		pathGlobs: append([]string(nil), pathGlobs...),
		callback:  cb,
	}
	return id, nil
}

// UnregisterCallback removes a previously registered callback by ID.
func (b *WatcherBridge) UnregisterCallback(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.callbacks[id]; !ok {
		return false
	}
	delete(b.callbacks, id)
	return true
}

// WatchWorktree increments the refcount for worktreeID, starting recursive
// debounced watching on 0->1 and bridging fs/git events to GlobalEventBus.
func (b *WatcherBridge) WatchWorktree(ctx context.Context, worktreeID, rootPath, projectID string) (int, error) {
	return b.WatchPath(ctx, worktreeID, rootPath, worktreeID, projectID, true)
}

// UnwatchWorktree decrements the refcount for worktreeID, stopping when 0.
func (b *WatcherBridge) UnwatchWorktree(worktreeID string) int {
	return b.UnwatchPath(worktreeID)
}

// WatchPath increments the refcount for watchKey and starts watching rootPath on 0->1.
func (b *WatcherBridge) WatchPath(
	ctx context.Context,
	watchKey, rootPath, worktreeID, projectID string,
	emitGlobalEvents bool,
) (int, error) {
	if strings.TrimSpace(watchKey) == "" {
		return 0, errno.InvalidParameter.WithMessage("watch_key must not be empty.")
	}
	rootReal, err := ResolveRootReal(rootPath)
	if err != nil {
		return 0, err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, errno.ServiceUnavailable.WithMessage("WatcherBridge is closed.")
	}
	if existing, ok := b.entries[watchKey]; ok {
		if existing.rootReal != rootReal {
			b.mu.Unlock()
			return 0, errno.Conflict.WithMessage(
				fmt.Sprintf("watch_key %q is already bound to another directory.", watchKey),
			)
		}
		existing.refCount++
		rc := existing.refCount
		b.mu.Unlock()
		return rc, nil
	}
	if len(b.entries) >= b.maxTargets {
		b.mu.Unlock()
		return 0, errno.RateLimited.WithMessage("WatcherBridge active target limit reached.")
	}

	watchCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	batches, wErr := b.fsWatcher.WatchBatches(watchCtx, rootReal)
	if wErr != nil {
		cancel()
		b.mu.Unlock()
		if errors.Is(wErr, watcher.ErrWatcherClosed) {
			return 0, errno.ServiceUnavailable.WithMessage("WatcherBridge is closed.")
		}
		return 0, fmt.Errorf("start fs watch %q: %w", watchKey, wErr)
	}

	entry := &watchedTargetEntry{
		watchKey:         watchKey,
		rootReal:         rootReal,
		worktreeID:       worktreeID,
		projectID:        projectID,
		emitGlobalEvents: emitGlobalEvents,
		refCount:         1,
		cancel:           cancel,
		done:             make(chan struct{}),
	}
	b.entries[watchKey] = entry
	b.wg.Add(1)
	b.mu.Unlock()

	gopool.CtxGo(watchCtx, func() {
		defer b.wg.Done()
		defer close(entry.done)
		b.pumpWatchBatches(watchCtx, entry, batches)
	})
	return 1, nil
}

// UnwatchPath decrements watchKey's reference count and deterministically stops
// its watch loop once the count reaches zero.
func (b *WatcherBridge) UnwatchPath(watchKey string) int {
	b.mu.Lock()
	entry, ok := b.entries[watchKey]
	if !ok {
		b.mu.Unlock()
		return 0
	}
	entry.refCount--
	if entry.refCount > 0 {
		rc := entry.refCount
		b.mu.Unlock()
		return rc
	}
	delete(b.entries, watchKey)
	b.mu.Unlock()

	entry.cancel()
	<-entry.done
	return 0
}

// HandleBatch processes a debounced watcher.Batch through the Global SSE
// emission and hot-reload callback pipeline.
func (b *WatcherBridge) HandleBatch(watchKey, worktreeID, projectID string, emitGlobal bool, raw watcher.Batch) {
	changes := make([]FsPathChange, 0, len(raw.Events))
	for _, ev := range raw.Events {
		changes = append(changes, FsPathChange{
			Path: ev.Path,
			Kind: watcherOpToKind(ev.Op),
		})
	}
	batch := FsChangeBatch{
		WatchKey:   watchKey,
		WorktreeID: worktreeID,
		ProjectID:  projectID,
		RootPath:   raw.Root,
		Changes:    changes,
		Overflow:   raw.Overflow,
		TotalCount: raw.TotalCount,
		GitDirty:   raw.GitDirty,
	}
	if emitGlobal && worktreeID != "" {
		b.publishBatchToBus(batch)
	}
	b.invokeCallbacks(batch)
}

func (b *WatcherBridge) pumpWatchBatches(ctx context.Context, entry *watchedTargetEntry, batches <-chan watcher.Batch) {
	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-batches:
			if !ok {
				return
			}
			b.HandleBatch(entry.watchKey, entry.worktreeID, entry.projectID, entry.emitGlobalEvents, raw)
		}
	}
}

func (b *WatcherBridge) publishBatchToBus(batch FsChangeBatch) {
	if b.bus == nil {
		return
	}
	scope := map[string]string{"worktree_id": batch.WorktreeID}
	if batch.ProjectID != "" {
		scope["project_id"] = batch.ProjectID
	}
	paths := make([]string, 0, len(batch.Changes))
	for _, ch := range batch.Changes {
		paths = append(paths, ch.Path)
	}
	if len(batch.Changes) > 0 {
		b.bus.PublishNamed(
			"fs.changed",
			"fs",
			batch.WorktreeID,
			"updated",
			nil,
			fsChangedEventPayload{
				WorktreeID: batch.WorktreeID,
				Paths:      paths,
				Changes:    batch.Changes,
				Overflow:   batch.Overflow,
				TotalCount: batch.TotalCount,
			},
			scope,
			0,
		)
	}
	if batch.GitDirty {
		b.bus.PublishNamed(
			"git.status_dirty",
			"git",
			batch.WorktreeID,
			"updated",
			nil,
			gitStatusDirtyEventPayload{
				WorktreeID: batch.WorktreeID,
				Paths:      paths,
				Overflow:   batch.Overflow,
			},
			scope,
			0,
		)
	}
}

func (b *WatcherBridge) invokeCallbacks(batch FsChangeBatch) {
	b.mu.Lock()
	regs := make([]watchCallbackReg, 0, len(b.callbacks))
	for _, reg := range b.callbacks {
		regs = append(regs, reg)
	}
	b.mu.Unlock()

	for _, reg := range regs {
		if reg.watchKey != "" && reg.watchKey != batch.WatchKey {
			continue
		}
		target := batch
		if len(reg.pathGlobs) > 0 {
			matched := make([]FsPathChange, 0, len(batch.Changes))
			for _, ch := range batch.Changes {
				if matchAnyGlob(ch.Path, reg.pathGlobs) {
					matched = append(matched, ch)
				}
			}
			if len(matched) == 0 {
				continue
			}
			target.Changes = matched
			target.TotalCount = len(matched)
			target.Overflow = false
		}
		reg.callback(target)
	}
}

// Close idempotently stops every active watch loop and waits for all goroutines
// to exit cleanly.
func (b *WatcherBridge) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	entries := make([]*watchedTargetEntry, 0, len(b.entries))
	for _, e := range b.entries {
		entries = append(entries, e)
	}
	clear(b.entries)
	clear(b.callbacks)
	b.mu.Unlock()

	for _, e := range entries {
		e.cancel()
	}
	err := b.fsWatcher.Close()
	b.wg.Wait()
	return err
}

func watcherOpToKind(op watcher.Op) string {
	switch op {
	case watcher.OpCreate:
		return "added"
	case watcher.OpRemove:
		return "deleted"
	default:
		return "modified"
	}
}

func matchAnyGlob(relPath string, globs []string) bool {
	norm := strings.ReplaceAll(relPath, `\`, "/")
	base := path.Base(norm)
	for _, g := range globs {
		pat := strings.ReplaceAll(g, `\`, "/")
		if ok, err := doublestar.Match(pat, norm); err == nil && ok {
			return true
		}
		if !strings.ContainsRune(pat, '/') {
			if ok, err := doublestar.Match(pat, base); err == nil && ok {
				return true
			}
		}
	}
	return false
}
