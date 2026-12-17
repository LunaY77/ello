package watcher

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

type pendingState struct {
	events        map[string]Op
	overflowCount int
	overflow      bool
	gitDirty      bool
	lastErr       error
	firstAt       time.Time
}

func newPendingState() *pendingState {
	return &pendingState{
		events: make(map[string]Op),
	}
}

func (p *pendingState) hasPending() bool {
	return len(p.events) > 0 || p.gitDirty || p.overflow || p.lastErr != nil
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

func (p *pendingState) recordBackendError(err error) {
	if err == nil {
		return
	}
	if p.firstAt.IsZero() {
		p.firstAt = time.Now()
	}
	p.overflow = true
	p.overflowCount++
	p.lastErr = err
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
		Error:      p.lastErr,
	}
	clear(p.events)
	p.overflowCount = 0
	p.overflow = false
	p.gitDirty = false
	p.lastErr = nil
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
	watchID uint64,
	cancel context.CancelFunc,
	rootReal string,
	backend rawBackend,
	out chan<- Batch,
) {
	defer w.wg.Done()
	defer w.unregisterWatch(watchID)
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
		case watchErr, ok := <-backend.errors():
			if !ok {
				return
			}
			if watchErr != nil {
				slog.Warn("filesystem watcher backend error; marking batch overflow for resync",
					"root", rootReal,
					"error", watchErr,
				)
				state.recordBackendError(watchErr)
				dt.schedule(w.cfg.Debounce, w.cfg.MaxDebounce, state.firstAt)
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
	isLink, err := safefs.IsSymlinkOrReparsePoint(candidate)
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
