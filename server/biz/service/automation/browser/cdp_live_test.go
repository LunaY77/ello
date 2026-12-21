//go:build live_l1

package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// TestRealChromeHeadlessPoolEvictionAlertDialogAndURLBlock exercises the real
// local headless Chromium binary (under -tags=live_l1) to verify:
//  1. MaxProfiles=1 eviction terminates the evicted profile's Chrome process
//     tree immediately with zero residual PIDs.
//  2. Disallowed URL schemes (chrome://version) fail closed at the driver layer.
//  3. Clicking an alert() trigger short-circuits with effects.dialogs,
//     action=dialog dismiss immediately unblocks the page, and subsequent eval
//     succeeds cleanly.
func TestRealChromeHeadlessPoolEvictionAlertDialogAndURLBlock(t *testing.T) {
	if _, ok := findHeadlessChromeBinary(); !ok {
		t.Skip("no local Chromium/Chrome binary installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>Real Dialog Page</title></head><body>
<button id="alert-btn" onclick="alert('hi-alert-real')">Trigger Alert</button>
</body></html>`)
	}))
	defer pageSrv.Close()

	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	driver := NewHeadlessDriver("", nil, eventbus.NewSecretRedactor())
	driver.binary = filepath.Join(tmp, "missing-agent-browser")
	pool := NewHeadlessBrowserPool(elloHome, driver, HeadlessBrowserPoolConfig{
		MaxProfiles: 1,
		IdleTTL:     5 * time.Minute,
	}, nil)
	defer func() { _ = pool.Close(ctx) }()

	// 1. Run prof_evict_a and record its real Chrome OS PID.
	outA, err := pool.ExecuteAction(ctx, "prof_evict_a", ActionRequest{
		Action: ActionEval,
		Value:  ports.NonEmptyStrPtr("1+1"),
	}, "", false)
	if err != nil || !outA.OK || outA.Output != "2" {
		t.Fatalf("prof_evict_a eval failed: out=%+v err=%v", outA, err)
	}
	dirA, err := pool.ProfileDirFor("prof_evict_a")
	if err != nil {
		t.Fatalf("ProfileDirFor(prof_evict_a): %v", err)
	}
	driver.cdp.mu.Lock()
	sessA := driver.cdp.sessions[filepath.Clean(dirA)]
	driver.cdp.mu.Unlock()
	if sessA == nil || sessA.cmd == nil || sessA.cmd.Process == nil {
		t.Fatal("expected live Chromium process for prof_evict_a")
	}
	pidA := sessA.cmd.Process.Pid

	// 2. Run prof_evict_b under MaxProfiles=1: prof_evict_a MUST be evicted and its Chrome PID MUST exit immediately.
	outB, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action: ActionEval,
		Value:  ports.NonEmptyStrPtr("2+2"),
	}, "", false)
	if err != nil || !outB.OK || outB.Output != "4" {
		t.Fatalf("prof_evict_b eval failed: out=%+v err=%v", outB, err)
	}
	if proc.IsProcessAlive(pidA) {
		t.Fatalf("evicted prof_evict_a Chrome pid=%d leaked after MaxProfiles=1 eviction", pidA)
	}
	dirB, err := pool.ProfileDirFor("prof_evict_b")
	if err != nil {
		t.Fatalf("ProfileDirFor(prof_evict_b): %v", err)
	}
	driver.cdp.mu.Lock()
	sessB := driver.cdp.sessions[filepath.Clean(dirB)]
	sessionCount := len(driver.cdp.sessions)
	driver.cdp.mu.Unlock()
	if sessionCount != 1 || sessB == nil || sessB.cmd == nil || sessB.cmd.Process == nil {
		t.Fatalf("expected exactly 1 live session (prof_evict_b), got count=%d", sessionCount)
	}
	pidB := sessB.cmd.Process.Pid

	// 3. Direct driver/pool URL scheme bypass defense: chrome://version MUST be blocked.
	if _, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action: ActionGoto,
		URL:    ports.NonEmptyStrPtr("chrome://version"),
	}, "", false); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError blocking chrome://version on native CDP, got %v", err)
	}

	// 4. Real alert() click -> dialog dismiss -> eval 1+1 (zero deadlock).
	if gotoOut, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action: ActionGoto,
		URL:    ports.NonEmptyStrPtr(pageSrv.URL),
	}, "", false); err != nil || !gotoOut.OK {
		t.Fatalf("goto pageSrv failed: out=%+v err=%v", gotoOut, err)
	}
	alertOut, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action:    ActionClick,
		Selector:  ports.NonEmptyStrPtr("#alert-btn"),
		TimeoutMS: 3000,
	}, "", false)
	if err != nil || !alertOut.OK || len(alertOut.Dialogs) == 0 || !strings.Contains(alertOut.Dialogs[0], "hi-alert-real") {
		t.Fatalf("real Chrome alert() click failed or missed dialog: out=%+v err=%v", alertOut, err)
	}
	dismissOut, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action:    ActionDialog,
		Value:     ports.NonEmptyStrPtr("dismiss"),
		TimeoutMS: 3000,
	}, "", false)
	if err != nil || !dismissOut.OK {
		t.Fatalf("real Chrome action=dialog dismiss failed: out=%+v err=%v", dismissOut, err)
	}
	postEval, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action:    ActionEval,
		Value:     ports.NonEmptyStrPtr("1+1"),
		TimeoutMS: 3000,
	}, "", false)
	if err != nil || !postEval.OK || postEval.Output != "2" {
		t.Fatalf("real Chrome post-dialog eval failed: out=%+v err=%v", postEval, err)
	}

	// 5. pool.Close terminates prof_evict_b cleanly with zero orphan PIDs.
	if err := pool.Close(ctx); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if proc.IsProcessAlive(pidB) {
		t.Fatalf("prof_evict_b Chrome pid=%d still alive after pool.Close", pidB)
	}
}

// TestRealChromeOpenURLDirectScreenshotAndSnapshot verifies that opening a tab
// with a non-blank initial URL and immediately executing screenshot/snapshot
// without a prior goto navigates the headless CDP session to tab.URL, produces
// a real non-blank rendered canvas PNG, preserves tab.URL/title, and navigates
// cleanly when a second tab opens a different URL on the same profile.
func TestRealChromeOpenURLDirectScreenshotAndSnapshot(t *testing.T) {
	if _, ok := findHeadlessChromeBinary(); !ok {
		t.Skip("no local Chromium/Chrome binary installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/second" {
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Second Tab Ready</title></head><body><button id="sec-btn">Second Ready Button</button></body></html>`)
			return
		}
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>Canvas Safe Initial</title><style>html,body{margin:0;background:#d32f2f;}</style></head><body>
<canvas id="c" width="320" height="200" style="display:block;width:320px;height:200px;"></canvas>
<button id="canvas-action">Canvas Initial Action</button>
<script>
const ctx = document.getElementById('c').getContext('2d');
ctx.fillStyle = '#d32f2f';
ctx.fillRect(0, 0, 320, 200);
ctx.fillStyle = '#2e7d32';
ctx.fillRect(40, 40, 240, 120);
</script>
</body></html>`)
	}))
	defer pageSrv.Close()

	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	driver := NewHeadlessDriver("", nil, eventbus.NewSecretRedactor())
	driver.binary = filepath.Join(tmp, "missing-agent-browser")
	pool := NewHeadlessBrowserPool(elloHome, driver, HeadlessBrowserPoolConfig{
		MaxProfiles: 2,
		IdleTTL:     5 * time.Minute,
	}, nil)
	defer func() { _ = pool.Close(ctx) }()

	svc, err := NewBrowserService(ServiceConfig{
		DB:           dbPair,
		Driver:       driver,
		HeadlessPool: pool,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := svc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	canvasURL := pageSrv.URL + "/canvas-safe.html"
	tab1, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		URL:       canvasURL,
		OpenedBy:  "user",
	})
	if err != nil {
		t.Fatalf("CreateTab(canvas): %v", err)
	}

	// Directly take a screenshot WITHOUT calling goto first.
	shotRes, err := svc.ExecuteAction(ctx, tab1.BrowserTabID, ActionRequest{
		Action: ActionScreenshot,
	}, ExecutionContext{})
	if err != nil || !shotRes.OK {
		t.Fatalf("direct screenshot after open --url failed: res=%+v err=%v", shotRes, err)
	}
	if shotRes.Effects.URL != canvasURL || shotRes.Effects.Title != "Canvas Safe Initial" {
		t.Fatalf("expected loaded canvas URL/title, got url=%q title=%q", shotRes.Effects.URL, shotRes.Effects.Title)
	}
	const pngPrefix = "data:image/png;base64,"
	if !strings.HasPrefix(shotRes.Output, pngPrefix) {
		t.Fatalf("expected PNG data URI output, got prefix %q", shotRes.Output[:min(40, len(shotRes.Output))])
	}
	pngBytes, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(shotRes.Output, pngPrefix))
	if err != nil {
		t.Fatalf("decode screenshot base64: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode screenshot PNG: %v", err)
	}
	// Verify painted green canvas interior pixel (not black/white about:blank).
	r, g, b, _ := img.At(120, 100).RGBA()
	if g>>8 <= 90 || r>>8 >= 90 || b>>8 >= 90 {
		t.Fatalf("expected painted green canvas interior pixel at (120,100), got rgb=(%d,%d,%d) — likely stayed on about:blank", r>>8, g>>8, b>>8)
	}

	// Directly verify snapshot & persisted tab metadata still show canvasURL (never about:blank).
	snapRes, err := svc.ExecuteAction(ctx, tab1.BrowserTabID, ActionRequest{
		Action: ActionSnapshot,
	}, ExecutionContext{})
	if err != nil || !snapRes.OK || !strings.Contains(snapRes.Output, "Canvas Initial Action") {
		t.Fatalf("snapshot after open --url failed or missed content: res=%+v err=%v", snapRes, err)
	}
	refreshedTab1, err := svc.GetTab(ctx, tab1.BrowserTabID)
	if err != nil || refreshedTab1.URL != canvasURL || refreshedTab1.Title != "Canvas Safe Initial" {
		t.Fatalf("tab metadata regressed after screenshot/snapshot: tab=%+v err=%v", refreshedTab1, err)
	}

	// Open a second tab on the same profile with /second and snapshot directly without goto.
	secondURL := pageSrv.URL + "/second"
	tab2, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		URL:       secondURL,
		OpenedBy:  "user",
	})
	if err != nil {
		t.Fatalf("CreateTab(second): %v", err)
	}
	snap2, err := svc.CaptureSnapshot(ctx, tab2.BrowserTabID, false, true, true, nil, ExecutionContext{})
	if err != nil || snap2.URL != secondURL || !strings.Contains(snap2.Snapshot, "Second Ready Button") {
		t.Fatalf("second tab direct snapshot failed to navigate: snap=%+v err=%v", snap2, err)
	}

	// Verify exact Chrome PID cleanup on pool.Close.
	dirDefault, err := pool.ProfileDirFor(DefaultProfileID)
	if err != nil {
		t.Fatalf("ProfileDirFor: %v", err)
	}
	driver.cdp.mu.Lock()
	sess := driver.cdp.sessions[filepath.Clean(dirDefault)]
	driver.cdp.mu.Unlock()
	if sess == nil || sess.cmd == nil || sess.cmd.Process == nil {
		t.Fatal("expected live Chromium session for default profile")
	}
	chromePID := sess.cmd.Process.Pid
	if err := pool.Close(ctx); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if proc.IsProcessAlive(chromePID) {
		t.Fatalf("Chromium pid=%d leaked after pool.Close", chromePID)
	}
}
