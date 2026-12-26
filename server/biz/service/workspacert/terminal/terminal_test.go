//go:build !windows

package terminal

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCredentialFilterUsesEnvguard(t *testing.T) {
	cf := NewCredentialFilter(CredentialFilterConfig{})
	base := []string{
		"PATH=/usr/bin",
		"OPENAI_API_KEY=sk-openai",
		"ANTHROPIC_API_KEY=sk-ant",
		"GEMINI_API_KEY=gem-key",
		"GITHUB_TOKEN=ghp_1234",
		"GH_TOKEN=gho_5678",
		"AWS_SECRET_ACCESS_KEY=aws-secret",
		"CUSTOM_ENCRYPT_KEY=enc-key",
		"SAFE_APP_ENV=development",
	}
	out := cf.SanitizeEnv(base, nil, "/tmp", "xterm-256color")
	joined := "\n" + strings.Join(out, "\n") + "\n"
	for _, blocked := range []string{
		"OPENAI_API_KEY=",
		"ANTHROPIC_API_KEY=",
		"GEMINI_API_KEY=",
		"GITHUB_TOKEN=",
		"GH_TOKEN=",
		"AWS_SECRET_ACCESS_KEY=",
		"CUSTOM_ENCRYPT_KEY=",
	} {
		if strings.Contains(joined, "\n"+blocked) {
			t.Fatalf("CredentialFilter leaked %q", blocked)
		}
	}
	if !strings.Contains(joined, "\nSAFE_APP_ENV=development\n") {
		t.Fatal("CredentialFilter unexpectedly stripped SAFE_APP_ENV")
	}
}

func TestParseUnixPSOutputSpacesAndBackgroundExclusion(t *testing.T) {
	// Shell PID 100 (pgid=100, tpgid=100) spawns a background job (pid=200,
	// pgid=200, tpgid=100) whose path contains spaces on macOS.
	bgOnly := strings.Join([]string{
		"100   1 100 100 /bin/zsh -l",
		"200 100 200 100 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome --headless",
	}, "\n")
	entries := parseUnixPSOutput(bgOnly)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(entries), entries)
	}
	if entries[1].name != "Google" || !strings.Contains(entries[1].cmdline, "Google Chrome --headless") {
		t.Fatalf("unexpected space-path parsing: %+v", entries[1])
	}
	metaBG := buildUnixProcessMetadata(100, entries)
	if metaBG.ActiveProcessCount != 1 {
		t.Fatalf("ActiveProcessCount = %d, want 1", metaBG.ActiveProcessCount)
	}
	if metaBG.HasActiveForegroundProcess {
		t.Fatalf("background job (pgid=200 != tpgid=100) must NOT report HasActiveForegroundProcess=true: %+v", metaBG)
	}

	// Now add an actual foreground child (pid=300, pgid=300, tpgid=300).
	withFG := bgOnly + "\n300 100 300 300 /usr/local/bin/go test ./..."
	metaFG := buildUnixProcessMetadata(100, parseUnixPSOutput(withFG))
	if !metaFG.HasActiveForegroundProcess || metaFG.ForegroundProcess == nil {
		t.Fatalf("expected active foreground process, got %+v", metaFG)
	}
	if metaFG.ForegroundProcess.PID != 300 || metaFG.ForegroundProcess.Name != "go" {
		t.Fatalf("unexpected foreground process: %+v", metaFG.ForegroundProcess)
	}
	if metaFG.ActiveProcessCount != 2 {
		t.Fatalf("ActiveProcessCount = %d, want 2", metaFG.ActiveProcessCount)
	}
}

func TestUnixProcSnapshotCacheSingleflightTTLandCancellation(t *testing.T) {
	t.Parallel()

	var (
		clockMu sync.Mutex
		now     = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	readNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	var (
		fetchCalls atomic.Int64
		stateMu    sync.Mutex
		nextResult []unixProcEntry
		nextErr    error
		startedCh  chan struct{}
		releaseCh  chan struct{}
	)

	cache := newUnixProcSnapshotCache(250*time.Millisecond, readNow, func(ctx context.Context) ([]unixProcEntry, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fetchCalls.Add(1)
		stateMu.Lock()
		sCh := startedCh
		rCh := releaseCh
		stateMu.Unlock()
		if sCh != nil {
			select {
			case sCh <- struct{}{}:
			default:
			}
		}
		if rCh != nil {
			<-rCh
		}
		stateMu.Lock()
		res := nextResult
		err := nextErr
		stateMu.Unlock()
		return res, err
	})

	// 1. 16 concurrent callers coalesce into a single in-flight fetch.
	started1 := make(chan struct{}, 1)
	release1 := make(chan struct{})
	stateMu.Lock()
	startedCh = started1
	releaseCh = release1
	nextResult = []unixProcEntry{
		{pid: 100, ppid: 1, pgid: 100, tpgid: 100, name: "zsh", cmdline: "/bin/zsh"},
		{pid: 200, ppid: 100, pgid: 200, tpgid: 200, name: "go", cmdline: "go test ./..."},
	}
	stateMu.Unlock()

	const workers = 16
	results := make([][]unixProcEntry, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			results[idx] = cache.get(context.Background())
		}(i)
	}
	<-started1
	close(release1)
	wg.Wait()

	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced fetch for %d concurrent callers, got %d", workers, got)
	}
	for i, res := range results {
		if len(res) != 2 || res[1].pid != 200 {
			t.Fatalf("worker %d got unexpected snapshot: %+v", i, res)
		}
	}

	// 2. Subsequent calls within the 250ms TTL hit cache with 0 extra fetches.
	advance(249 * time.Millisecond)
	for range 10 {
		res := cache.get(context.Background())
		if len(res) != 2 || res[1].name != "go" {
			t.Fatalf("expected cached snapshot within TTL, got %+v", res)
		}
	}
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("expected 0 extra fetches within TTL, got %d", got)
	}

	// 3. Advancing past TTL triggers one fresh fetch.
	advance(1 * time.Millisecond)
	stateMu.Lock()
	startedCh = nil
	releaseCh = nil
	nextResult = []unixProcEntry{
		{pid: 100, ppid: 1, pgid: 100, tpgid: 100, name: "zsh", cmdline: "/bin/zsh"},
	}
	stateMu.Unlock()

	refreshed := cache.get(context.Background())
	if got := fetchCalls.Load(); got != 2 {
		t.Fatalf("expected fetch count=2 after TTL expiry, got %d", got)
	}
	if len(refreshed) != 1 || refreshed[0].pid != 100 {
		t.Fatalf("unexpected refreshed snapshot: %+v", refreshed)
	}

	// 4. Cancelling one caller unblocks it immediately without aborting the shared fetch for siblings.
	advance(300 * time.Millisecond)
	started2 := make(chan struct{}, 1)
	release2 := make(chan struct{})
	stateMu.Lock()
	startedCh = started2
	releaseCh = release2
	nextResult = []unixProcEntry{
		{pid: 500, ppid: 1, pgid: 500, tpgid: 500, name: "node", cmdline: "node server.js"},
	}
	stateMu.Unlock()

	ctxA, cancelA := context.WithCancel(context.Background())
	resACh := make(chan []unixProcEntry, 1)
	resBCh := make(chan []unixProcEntry, 1)
	go func() { resACh <- cache.get(ctxA) }()
	<-started2
	go func() { resBCh <- cache.get(context.Background()) }()

	cancelA()
	if resA := <-resACh; resA != nil {
		t.Fatalf("cancelled caller expected nil result, got %+v", resA)
	}
	close(release2)
	resB := <-resBCh
	if len(resB) != 1 || resB[0].pid != 500 {
		t.Fatalf("sibling caller must still receive shared snapshot after caller A cancelled, got %+v", resB)
	}
	if got := fetchCalls.Load(); got != 3 {
		t.Fatalf("expected fetch count=3, got %d", got)
	}

	// 5. Transient fetch errors are never cached; the next call retries immediately.
	advance(300 * time.Millisecond)
	stateMu.Lock()
	startedCh = nil
	releaseCh = nil
	nextResult = nil
	nextErr = errors.New("transient ps failure")
	stateMu.Unlock()

	if res := cache.get(context.Background()); res != nil {
		t.Fatalf("expected nil on fetch error, got %+v", res)
	}
	stateMu.Lock()
	nextErr = nil
	nextResult = []unixProcEntry{{pid: 777, ppid: 1, pgid: 777, tpgid: 777, name: "sh", cmdline: "/bin/sh"}}
	stateMu.Unlock()

	recovered := cache.get(context.Background())
	if len(recovered) != 1 || recovered[0].pid != 777 {
		t.Fatalf("expected immediate retry recovery after error, got %+v", recovered)
	}
	if got := fetchCalls.Load(); got != 5 {
		t.Fatalf("expected fetch count=5 after error + retry, got %d", got)
	}
}
