package watcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

type fakeBackend struct {
	mu       sync.Mutex
	watched  []string
	eventsCh chan fsnotify.Event
	errsCh   chan error
	closed   bool
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		eventsCh: make(chan fsnotify.Event, 64),
		errsCh:   make(chan error, 8),
	}
}

func (f *fakeBackend) add(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watched = append(f.watched, path)
	return nil
}

func (f *fakeBackend) remove(_ string) error         { return nil }
func (f *fakeBackend) events() <-chan fsnotify.Event { return f.eventsCh }
func (f *fakeBackend) errors() <-chan error          { return f.errsCh }
func (f *fakeBackend) WatchedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.watched))
	copy(out, f.watched)
	return out
}

func (f *fakeBackend) close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.eventsCh)
		close(f.errsCh)
	}
	return nil
}

// TestFSWatcherDebounceAndFilteringSynctest uses Go 1.25 testing/synctest to
// deterministically verify debouncing, noise directory filtering, unsafe path
// rejection, batch overflow, git-dirty tracking, and zero goroutine leaks with
// zero real wall-clock sleep.
func TestFSWatcherDebounceAndFilteringSynctest(t *testing.T) {
	root, err := ValidateRootPath(t.TempDir())
	if err != nil {
		t.Fatalf("ValidateRootPath: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		fb := newFakeBackend()
		w := New(Config{
			Debounce:         250 * time.Millisecond,
			MaxDebounce:      1 * time.Second,
			MaxPathsPerBatch: 2,
			TrackGitDirty:    true,
			backendFactory: func() (rawBackend, error) {
				return fb, nil
			},
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		batches, err := w.WatchBatches(ctx, root)
		if err != nil {
			t.Fatalf("WatchBatches: %v", err)
		}

		// Inject noisy, malicious, and valid events inside the same debounce window.
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "node_modules", "pkg", "index.js"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "__pycache__", "mod.pyc"), Op: fsnotify.Create}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, ".venv", "lib", "a.py"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "dist", "bundle.js"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "target", "debug", "app"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, ".git", "objects", "aa", "bb"), Op: fsnotify.Create}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, ".git", "HEAD"), Op: fsnotify.Write}
		// Malicious paths must be dropped silently.
		fb.eventsCh <- fsnotify.Event{Name: `\\?\C:\Windows\System32\drivers\etc\hosts`, Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: `\\.\pipe\evil`, Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "secret.txt:hidden"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "CON.txt"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "key.pem."), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "..", "outside.txt"), Op: fsnotify.Write}
		// Rapid coalesced mutations + 3rd distinct path to trigger overflow (max=2).
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "a.go"), Op: fsnotify.Create}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "a.go"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "b.go"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "c.go"), Op: fsnotify.Create}

		synctest.Wait()
		select {
		case unexpected := <-batches:
			t.Fatalf("batch flushed before debounce window elapsed: %+v", unexpected)
		default:
		}

		// Advance virtual clock past debounce window.
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()

		batch := <-batches
		if !batch.GitDirty {
			t.Fatal("expected batch.GitDirty == true")
		}
		if !batch.Overflow || batch.TotalCount != 3 || len(batch.Events) != 2 {
			t.Fatalf("expected overflow=true total=3 events=2, got overflow=%v total=%d events=%+v",
				batch.Overflow, batch.TotalCount, batch.Events)
		}
		if batch.Events[0].Path != "a.go" || batch.Events[0].Op != OpWrite || batch.Events[1].Path != "b.go" {
			t.Fatalf("unexpected coalesced events: %+v", batch.Events)
		}

		// Close must cleanly terminate all goroutines and close output channel.
		if err := w.Close(); err != nil {
			t.Fatalf("w.Close: %v", err)
		}
		if _, ok := <-batches; ok {
			t.Fatal("expected batches channel to be closed after w.Close")
		}
	})
}

// TestFSWatcherDoesNotFollowJunctionOrSymlinkEscape verifies that NTFS
// Directory Junctions (Windows) and directory symlinks (POSIX) pointing outside
// the workspace root are never watched and never emit events.
func TestFSWatcherDoesNotFollowJunctionOrSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// Create a normal subdirectory, an ignored noise dir, and a junction/symlink escaping root.
	normalDir := filepath.Join(root, "src")
	noiseDir := filepath.Join(root, "node_modules")
	escapeLink := filepath.Join(root, "escape_link")
	if err := os.MkdirAll(normalDir, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.MkdirAll(noiseDir, 0o755); err != nil {
		t.Fatalf("mkdir node_modules: %v", err)
	}
	createDirLinkForTest(t, escapeLink, outside)

	// Also create a real file inside outside (accessible via escape_link) and an
	// intra-root junction/symlink to verify event-level ancestor checks block
	// both existing and deleted/non-existent children without fail-open.
	outsideFile := filepath.Join(outside, "exists.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	innerLink := filepath.Join(root, "inner_link")
	createDirLinkForTest(t, innerLink, normalDir)
	innerTargetFile := filepath.Join(normalDir, "ok.go")
	if err := os.WriteFile(innerTargetFile, []byte("package src\n"), 0o600); err != nil {
		t.Fatalf("write inner target file: %v", err)
	}

	rootReal, err := ValidateRootPath(root)
	if err != nil {
		t.Fatalf("ValidateRootPath: %v", err)
	}
	blockedEventPaths := []string{
		filepath.Join(rootReal, "escape_link"),
		filepath.Join(rootReal, "escape_link", "exists.txt"),
		filepath.Join(rootReal, "escape_link", "deleted.txt"),
		filepath.Join(rootReal, "escape_link", "deep", "deleted.txt"),
		filepath.Join(rootReal, "inner_link", "ok.go"),
		filepath.Join(rootReal, "inner_link", "deleted.go"),
	}
	for _, probe := range blockedEventPaths {
		if rel, ok := normalizeEventRelPath(rootReal, probe); ok {
			t.Fatalf("normalizeEventRelPath(%q, %q) = (%q, true), want blocked", rootReal, probe, rel)
		}
	}
	if rel, ok := normalizeEventRelPath(rootReal, filepath.Join(rootReal, "src", "ok.go")); !ok || rel != "src/ok.go" {
		t.Fatalf("normalizeEventRelPath for normal file = (%q, %v), want (\"src/ok.go\", true)", rel, ok)
	}
	if rel, ok := normalizeEventRelPath(rootReal, filepath.Join(rootReal, "src", "deleted.go")); !ok || rel != "src/deleted.go" {
		t.Fatalf("normalizeEventRelPath for deleted normal file = (%q, %v), want (\"src/deleted.go\", true)", rel, ok)
	}

	isLink, err := safefs.IsSymlinkOrReparsePoint(escapeLink)
	if err != nil || !isLink {
		t.Fatalf("isSymlinkOrReparsePoint(%q) = (%v, %v), want (true, nil)", escapeLink, isLink, err)
	}

	fb := newFakeBackend()
	w := New(Config{
		Debounce: 20 * time.Millisecond,
		backendFactory: func() (rawBackend, error) {
			return fb, nil
		},
	})
	defer func() {
		_ = w.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := w.WatchBatches(ctx, root); err != nil {
		t.Fatalf("WatchBatches: %v", err)
	}

	watched := fb.WatchedPaths()
	for _, p := range watched {
		clean := filepath.Clean(p)
		if clean == filepath.Clean(escapeLink) || clean == filepath.Clean(outside) {
			t.Fatalf("watcher followed symlink/junction outside root: watched=%v", watched)
		}
		if clean == filepath.Clean(noiseDir) {
			t.Fatalf("watcher registered ignored noise directory: watched=%v", watched)
		}
	}
}

// TestValidateRootPathRejectsUnsafePaths verifies negative security probes on
// Watch root validation (extended prefixes, ADS, drive-relative, NUL bytes).
func TestValidateRootPathRejectsUnsafePaths(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"nul byte", "C:\\tmp\x00evil"},
		{"extended win prefix", `\\?\C:\Windows`},
		{"device win prefix", `\\.\PhysicalDrive0`},
		{"ntfs ads", `C:\tmp\dir:stream`},
		{"drive relative", `C:relative`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateRootPath(tc.raw); !errors.Is(err, ErrInvalidWatchPath) {
				t.Fatalf("ValidateRootPath(%q) error = %v, want ErrInvalidWatchPath", tc.raw, err)
			}
		})
	}
}

// TestFSWatcherRealOSWatch verifies real fsnotify end-to-end event delivery
// and clean shutdown on the host OS.
func TestFSWatcherRealOSWatch(t *testing.T) {
	root := t.TempDir()
	w := New(Config{
		Debounce: 40 * time.Millisecond,
	})
	defer func() {
		_ = w.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, err := w.Watch(ctx, root)
	if err != nil {
		t.Fatalf("w.Watch: %v", err)
	}

	target := filepath.Join(root, "hello.txt")
	if err := os.WriteFile(target, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("events channel closed unexpectedly")
		}
		if ev.Path != "hello.txt" {
			t.Fatalf("got event path %q, want %q", ev.Path, "hello.txt")
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for real fsnotify event")
	}
}

// TestFSWatcherWatchCloseUnblocksSlowConsumer verifies that calling Close on
// FSWatcher.Watch with a full output buffer (BufferSize=1) and a stopped
// consumer returns immediately without deadlocking or leaking goroutines.
func TestFSWatcherWatchCloseUnblocksSlowConsumer(t *testing.T) {
	root, err := ValidateRootPath(t.TempDir())
	if err != nil {
		t.Fatalf("ValidateRootPath: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		fb := newFakeBackend()
		w := New(Config{
			Debounce:   20 * time.Millisecond,
			BufferSize: 1,
			backendFactory: func() (rawBackend, error) {
				return fb, nil
			},
		})

		// Deliberately pass an uncanceled background context to Watch.
		events, err := w.Watch(context.Background(), root)
		if err != nil {
			t.Fatalf("w.Watch: %v", err)
		}

		// Emit 3 distinct events without reading from events (fills BufferSize=1
		// and blocks the Watch forwarder on the 2nd event).
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "f1.go"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "f2.go"), Op: fsnotify.Write}
		fb.eventsCh <- fsnotify.Event{Name: filepath.Join(root, "f3.go"), Op: fsnotify.Write}

		time.Sleep(25 * time.Millisecond)
		synctest.Wait()

		// Close must cancel internal watchCtx and return immediately without
		// deadlocking (synctest panics if any goroutine blocks or leaks).
		if err := w.Close(); err != nil {
			t.Fatalf("w.Close: %v", err)
		}

		// Drain buffered event and confirm events channel closes cleanly.
		for range events {
		}
	})
}

func TestFSWatcherBackendErrorMarksOverflowAndUnregistersCancel(t *testing.T) {
	root, err := ValidateRootPath(t.TempDir())
	if err != nil {
		t.Fatalf("ValidateRootPath: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		fb := newFakeBackend()
		w := New(Config{
			Debounce: 20 * time.Millisecond,
			backendFactory: func() (rawBackend, error) {
				return fb, nil
			},
		})
		defer func() { _ = w.Close() }()

		ctx, cancel := context.WithCancel(context.Background())
		batches, err := w.WatchBatches(ctx, root)
		if err != nil {
			t.Fatalf("WatchBatches: %v", err)
		}

		wantErr := errors.New("watch queue overflow ENOSPC")
		fb.errsCh <- wantErr

		time.Sleep(25 * time.Millisecond)
		synctest.Wait()

		batch := <-batches
		if !batch.Overflow || !errors.Is(batch.Error, wantErr) {
			t.Fatalf("expected Overflow=true and backend error, got %+v", batch)
		}

		// Canceling watch context must clean up w.cancels without calling Close.
		cancel()
		for range batches {
		}
		synctest.Wait()
		w.mu.Lock()
		remaining := len(w.cancels)
		w.mu.Unlock()
		if remaining != 0 {
			t.Fatalf("expected 0 retained cancel entries after watch exit, got %d", remaining)
		}
	})
}
