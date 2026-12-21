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
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/permission"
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

	// Directly take a screenshot WITHOUT calling goto first (authenticated host control).
	shotRes, err := svc.ExecuteAction(ctx, tab1.BrowserTabID, ActionRequest{
		Action: ActionScreenshot,
	}, ExecutionContext{HostControl: true})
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
	}, ExecutionContext{HostControl: true})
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
	snap2, err := svc.CaptureSnapshot(ctx, tab2.BrowserTabID, false, true, true, nil, ExecutionContext{HostControl: true})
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

// TestRealChromeOpenURLInitialNavEnforcesBrowserGotoPolicy verifies against a
// real headless Chromium binary that automatic initial navigation on
// screenshot/snapshot/batch cannot bypass DenyTools["browser_goto"], ModeAsk,
// or ModeSmartAuto external-origin L2 approval (keeping target server hits=0),
// while ModeSmartAuto loopback URLs continue to render with 0 approval cards.
func TestRealChromeOpenURLInitialNavEnforcesBrowserGotoPolicy(t *testing.T) {
	if _, ok := findHeadlessChromeBinary(); !ok {
		t.Skip("no local Chromium/Chrome binary installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	var secretHits atomic.Int32
	var localHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/secret" {
			secretHits.Add(1)
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Blocked Secret Page</title></head><body><h1>SECRET_REACHED</h1></body></html>`)
			return
		}
		localHits.Add(1)
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>SmartAuto Local Canvas</title><style>html,body{margin:0;background:#1565c0;}</style></head><body>
<canvas id="c" width="240" height="160" style="display:block;width:240px;height:160px;"></canvas>
<button id="ok-btn">Local SmartAuto Ready</button>
<script>
const ctx = document.getElementById('c').getContext('2d');
ctx.fillStyle = '#2e7d32';
ctx.fillRect(0, 0, 240, 160);
</script>
</body></html>`)
	}))
	defer targetSrv.Close()

	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	now := dbPair.NowISO()
	botID, sessionID := "bot_real_cdp_policy", "sess_real_cdp_policy"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "cdp-policy-bot", NameKey: "cdp-policy-bot", Role: "worker",
			ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessionID, SessionKind: "home", BotID: botID, HarnessID: "native",
			Title: "cdp-policy-sess", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	inboxSvc, err := inbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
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
		Permissions:  permission.NewEngine(nil, nil),
		Inbox:        inboxSvc,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := svc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	secretURL := targetSrv.URL + "/secret"
	denyCtx := ExecutionContext{
		BotID:                 botID,
		SessionID:             &sessionID,
		SessionPermissionMode: permission.ModeAsk,
		PermissionPolicy: permission.Policy{
			DenyTools: map[string]struct{}{"browser_goto": {}},
		},
		Actor: "bot:" + botID,
	}

	// 1. CheckOpenURLPolicy blocks open --url immediately when browser_goto is denied.
	if err := svc.CheckOpenURLPolicy(ctx, secretURL, denyCtx); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("CheckOpenURLPolicy with DenyTools[browser_goto] expected Forbidden, got %v", err)
	}

	// 2. Even on an already-created tab, screenshot / snapshot / batch cannot bypass DenyTools["browser_goto"].
	secretTab, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		SessionID: &sessionID,
		URL:       secretURL,
		OpenedBy:  "bot:" + botID,
	})
	if err != nil {
		t.Fatalf("CreateTab(secret): %v", err)
	}

	shotDeny, err := svc.ExecuteAction(ctx, secretTab.BrowserTabID, ActionRequest{Action: ActionScreenshot}, denyCtx)
	if err != nil || shotDeny.OK || shotDeny.ErrorCode == nil || *shotDeny.ErrorCode != "PERMISSION_DENIED" {
		t.Fatalf("screenshot under DenyTools[browser_goto] expected PERMISSION_DENIED, got res=%+v err=%v", shotDeny, err)
	}
	if _, err := svc.CaptureSnapshot(ctx, secretTab.BrowserTabID, false, true, true, nil, denyCtx); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("CaptureSnapshot under DenyTools[browser_goto] expected Forbidden, got %v", err)
	}
	batchDeny, err := svc.ExecuteBatch(ctx, secretTab.BrowserTabID, BatchRequest{
		Steps: []ActionRequest{{Action: ActionSnapshot}},
	}, denyCtx)
	if err != nil || batchDeny.OK || batchDeny.ErrorCode == nil || *batchDeny.ErrorCode != "PERMISSION_DENIED" {
		t.Fatalf("ExecuteBatch under DenyTools[browser_goto] expected PERMISSION_DENIED, got res=%+v err=%v", batchDeny, err)
	}
	if hits := secretHits.Load(); hits != 0 {
		t.Fatalf("secret endpoint must receive 0 hits under DenyTools[browser_goto], got %d", hits)
	}

	// 3. Under ModeSmartAuto, external URLs require L2 approval before initial CDP navigation.
	extTab, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		SessionID: &sessionID,
		URL:       "https://example.com/blocked-external-init",
		OpenedBy:  "bot:" + botID,
	})
	if err != nil {
		t.Fatalf("CreateTab(ext): %v", err)
	}
	smartAutoCtx := ExecutionContext{
		BotID:                 botID,
		SessionID:             &sessionID,
		SessionPermissionMode: permission.ModeSmartAuto,
		Actor:                 "bot:" + botID,
	}
	extRes, err := svc.ExecuteAction(ctx, extTab.BrowserTabID, ActionRequest{Action: ActionScreenshot}, smartAutoCtx)
	if err != nil || extRes.OK || !extRes.ApprovalRequired || extRes.ApprovalInboxItemID == nil || *extRes.ApprovalInboxItemID == "" {
		t.Fatalf("external open+screenshot under smart_auto expected APPROVAL_REQUIRED with inbox card, got res=%+v err=%v", extRes, err)
	}

	// 4. Under ModeSmartAuto, loopback URLs remain 0-card allowed and render real Chrome pixels.
	localTab, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		SessionID: &sessionID,
		URL:       targetSrv.URL + "/local-smart",
		OpenedBy:  "bot:" + botID,
	})
	if err != nil {
		t.Fatalf("CreateTab(local): %v", err)
	}
	beforePage, err := inboxSvc.ListItems(ctx, inbox.ListOptions{Limit: 20})
	if err != nil {
		t.Fatalf("ListItems before local smart_auto: %v", err)
	}
	localShot, err := svc.ExecuteAction(ctx, localTab.BrowserTabID, ActionRequest{Action: ActionScreenshot}, smartAutoCtx)
	if err != nil || !localShot.OK || localShot.Effects.Title != "SmartAuto Local Canvas" {
		t.Fatalf("loopback open+screenshot under smart_auto failed: res=%+v err=%v", localShot, err)
	}
	if localHits.Load() == 0 {
		t.Fatalf("expected loopback endpoint to be loaded by real Chrome")
	}
	afterPage, err := inboxSvc.ListItems(ctx, inbox.ListOptions{Limit: 20})
	if err != nil {
		t.Fatalf("ListItems after local smart_auto: %v", err)
	}
	if len(afterPage.Items) != len(beforePage.Items) {
		t.Fatalf("loopback smart_auto must not create extra approval cards: before=%d after=%d", len(beforePage.Items), len(afterPage.Items))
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
		t.Fatal("expected live Chromium session after loopback smart_auto screenshot")
	}
	chromePID := sess.cmd.Process.Pid
	if err := pool.Close(ctx); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if proc.IsProcessAlive(chromePID) {
		t.Fatalf("Chromium pid=%d leaked after pool.Close", chromePID)
	}
}
