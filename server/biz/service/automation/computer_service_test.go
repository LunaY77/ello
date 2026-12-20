package automation_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/automation/computer"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func newComputerTestSetup(t *testing.T, secrets map[string]string, bounds *computer.ScreenRegionBounds, maxOps int) (
	*computer.Service, *fakeHostDispatcher, *inbox.Service, *time.Time, string,
) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	ctx := context.Background()
	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })
	botID, _, _ := seedTestFixtures(t, dbPair)

	inboxSvc, err := inbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("new inbox service: %v", err)
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	dispatcher := newFakeHostDispatcher()
	var resolver ports.SecretResolver
	if secrets != nil {
		resolver = fakeSecretResolver{secrets: secrets}
	}

	svc := computer.NewComputerService(computer.ServiceConfig{
		ElloHome:       tmp,
		Dispatcher:     dispatcher,
		Permissions:    permission.NewEngine(nil, nil),
		Inbox:          inboxSvc,
		SecretResolver: resolver,
		Redactor:       eventbus.NewSecretRedactor(),
		ScreenBounds:   bounds,
		RateLimiter:    computer.NewComputerRateLimiter(maxOps, time.Minute, clock),
		LookupEnv:      func(string) (string, bool) { return "", false },
		Clock:          clock,
	})
	return svc, dispatcher, inboxSvc, &now, botID
}

func TestComputerUseMasterToggleAndOffline503(t *testing.T) {
	svc, dispatcher, _, _, botID := newComputerTestSetup(t, nil, nil, 10)
	ctx := context.Background()

	// Default off.
	st := svc.GetStatus(ctx, "")
	if st.Enabled || st.DesktopHostOnline || st.Available || st.ToggleSource != "default_off" {
		t.Fatalf("expected default-off offline status, got %+v", st)
	}
	appName := "Notes"
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
		Action: computer.ComputerActionClick,
		App:    &appName,
	}, computer.ExecutionContext{BotID: botID}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected 403 COMPUTER_USE_DISABLED when disabled, got %v", err)
	}

	// Enable master toggle.
	cfgState, err := svc.SetEnabled(true)
	if err != nil || !cfgState.Enabled {
		t.Fatalf("enable toggle: %+v err=%v", cfgState, err)
	}

	// Host with only webview_browser (no macos_computer_use) -> honest 503 DESKTOP_HOST_UNAVAILABLE.
	dispatcher.registerHost(t, "browser_only", []protocol.Capability{protocol.CapabilityWebviewBrowser}, "", "darwin")
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
		Action: computer.ComputerActionClick,
		App:    &appName,
	}, computer.ExecutionContext{
		BotID:                 botID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	}); !errors.Is(err, errno.DesktopHostUnavailable) {
		t.Fatalf("expected 503 DESKTOP_HOST_UNAVAILABLE, got %v", err)
	}
}

func TestComputerUseFourLayerGuardrails(t *testing.T) {
	const secretVal = "cua_secret_987654321"
	bounds := &computer.ScreenRegionBounds{MinX: 0, MinY: 0, MaxX: 1920, MaxY: 1080}
	svc, dispatcher, _, clockPtr, botID := newComputerTestSetup(t, map[string]string{"vault://mac/key": secretVal}, bounds, 3)
	ctx := context.Background()
	if _, err := svc.SetEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	dispatcher.registerHost(t, "mac_desktop", []protocol.Capability{protocol.CapabilityMacOSComputerUse}, "", "darwin")

	fullAccessCtx := computer.ExecutionContext{
		BotID:                 botID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
		CallerKey:             "caller_1",
	}

	// Layer 2a: L3 blocked apps/bundles rejected EVEN under full_access.
	for _, tc := range []struct {
		app, bundle string
	}{
		{"1Password", ""},
		{"钥匙串访问", ""},
		{"Keychain Access.app", ""},
		{"SomeApp", "com.bitwarden.desktop"},
		{"SomeApp", "com.apple.SecurityAgent"},
	} {
		a, b := tc.app, tc.bundle
		if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
			Action:   computer.ComputerActionClick,
			App:      &a,
			BundleID: &b,
		}, fullAccessCtx); !errors.Is(err, errno.HardBlockedL3) {
			t.Fatalf("expected HARD_BLOCKED_L3 for (%q, %q), got %v", tc.app, tc.bundle, err)
		}
	}

	// Layer 2b: Screen region bounds and dangerous hotkeys (case/order normalized).
	notes := "Notes"
	outX, outY := 2500.0, 500.0
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
		Action: computer.ComputerActionClick,
		App:    &notes,
		X:      &outX,
		Y:      &outY,
	}, fullAccessCtx); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected Forbidden for out-of-bounds coordinates, got %v", err)
	}

	badHotkeys := [][]string{
		{"Q", "CMD"},
		{"Command", "q"},
		{"⌘", "Q"},
		{"q", "Control", "LeftMeta"},
		{"F4", "Option"},
		{"ESC", "Shift", "Ctrl"},
		{"Win", "L"},
	}
	for _, combo := range badHotkeys {
		if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
			Action: computer.ComputerActionHotkey,
			App:    &notes,
			Keys:   combo,
		}, fullAccessCtx); !errors.Is(err, errno.HardBlockedL3) {
			t.Fatalf("expected HARD_BLOCKED_L3 for hotkey %v, got %v", combo, err)
		}
	}

	// Layer 3: Sensitive foreground operation triggers HITL computer_foreground Inbox card under accept_edits.
	fgRes, err := svc.ExecuteAction(ctx, computer.ActionRequest{
		Action:       computer.ComputerActionClick,
		App:          &notes,
		DeliveryMode: computer.DeliveryForeground,
	}, computer.ExecutionContext{
		BotID:                 botID,
		SessionPermissionMode: permission.ModeAcceptEdits,
		CallerKey:             "caller_fg",
	})
	if err != nil {
		t.Fatalf("foreground action error: %v", err)
	}
	if fgRes.OK || !fgRes.ApprovalRequired || fgRes.ApprovalInboxItemID == nil {
		t.Fatalf("expected HITL approval required for foreground action, got %+v", fgRes)
	}

	// Layer 3 Fail-Closed: nil PermissionEvaluator MUST refuse.
	failClosedSvc := computer.NewComputerService(computer.ServiceConfig{
		ElloHome:    t.TempDir(),
		Dispatcher:  dispatcher,
		Permissions: nil,
		LookupEnv:   func(string) (string, bool) { return "1", true },
	})
	fcRes, err := failClosedSvc.ExecuteAction(ctx, computer.ActionRequest{
		Action: computer.ComputerActionClick,
		App:    &notes,
	}, fullAccessCtx)
	if err != nil || fcRes.OK {
		t.Fatalf("expected fail-closed refusal with nil PermissionEvaluator, got res=%+v err=%v", fcRes, err)
	}

	// Layer 4: Secret redaction + honest 3-state verification + rate limit + audit log.
	dispatcher.callFunc = func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
		if method == "computer.action" {
			return json.RawMessage(`{"ok":true,"effect":"confirmed","route":"ax_direct","delivery_mode":"background","committed":"committed","observed_value":"` + secretVal + `","summary":"typed ` + secretVal + `"}`), nil
		}
		return json.RawMessage(`{"ok":true}`), nil
	}
	ref := "elem_1"
	okRes, err := svc.ExecuteAction(ctx, computer.ActionRequest{
		Action:    computer.ComputerActionSetValue,
		App:       &notes,
		Ref:       &ref,
		SecretRef: &ports.SecretRef{SecretRef: "vault://mac/key"},
	}, fullAccessCtx)
	if err != nil {
		t.Fatalf("set_value with secret_ref failed: %v", err)
	}
	if !okRes.OK || okRes.Verification.State != computer.VerificationVerified {
		t.Fatalf("expected verified result, got %+v", okRes)
	}
	resJSON, _ := json.Marshal(okRes)
	if strings.Contains(string(resJSON), secretVal) {
		t.Fatalf("secret leaked in ComputerActionResult: %s", string(resJSON))
	}
	auditJSON, _ := json.Marshal(svc.RecentAuditEntries())
	if strings.Contains(string(auditJSON), secretVal) {
		t.Fatalf("secret leaked in ComputerAuditLog: %s", string(auditJSON))
	}

	// Contradicted readback -> 409 VERIFICATION_FAILED.
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"effect":"confirmed","route":"ax_direct","observed_value":"wrong_value"}`), nil
	}
	wantVal := "expected_value"
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
		Action:        computer.ComputerActionSetValue,
		App:           &notes,
		Ref:           &ref,
		Value:         &wantVal,
		ExpectedValue: &wantVal,
	}, fullAccessCtx); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict VERIFICATION_FAILED on contradicted readback, got %v", err)
	}

	// Rate limit hit on 4th call within window, resets after advancing clock.
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"effect":"unverifiable","route":"synthetic_events"}`), nil
	}
	unvRes, err := svc.ExecuteAction(ctx, computer.ActionRequest{Action: computer.ComputerActionClick, App: &notes}, fullAccessCtx)
	if err != nil || unvRes.Verification.State != computer.VerificationUnverified {
		t.Fatalf("expected honest unverified outcome, got %+v err=%v", unvRes, err)
	}
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{Action: computer.ComputerActionClick, App: &notes}, fullAccessCtx); !errors.Is(err, errno.RateLimited) {
		t.Fatalf("expected 429 RATE_LIMITED on 4th call, got %v", err)
	}
	*clockPtr = clockPtr.Add(2 * time.Minute)
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{Action: computer.ComputerActionClick, App: &notes}, fullAccessCtx); err != nil {
		t.Fatalf("expected rate limit reset after window, got %v", err)
	}

	// ListApps strips L3 protected apps and security prompt windows.
	*clockPtr = clockPtr.Add(2 * time.Minute)
	dispatcher.callFunc = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
		switch method {
		case "computer.apps":
			return json.RawMessage(`{"ok":true,"apps":[{"name":"Notes","bundle_id":"com.apple.Notes","windows":[{"title":"Draft"},{"title":"Touch ID Authentication"}]},{"name":"1Password","bundle_id":"com.1password.1password"}]}`), nil
		case "computer.snapshot":
			return json.RawMessage(`{"ok":true,"app_name":"Notes","window_title":"Draft","tree_markdown":"password: •••••••••••• sk-ant-api03-secretvalue1234567890123456"}`), nil
		default:
			return json.RawMessage(`{"ok":true}`), nil
		}
	}
	appsRes, err := svc.ListApps(ctx, true, true, fullAccessCtx)
	if err != nil {
		t.Fatalf("ListApps: %v", err)
	}
	if len(appsRes.Apps) != 1 || appsRes.Apps[0].Name != "Notes" || len(appsRes.Apps[0].Windows) != 1 {
		t.Fatalf("expected 1Password and Touch ID window stripped, got %+v", appsRes.Apps)
	}

	// CaptureSnapshot redacts secrets + normalizes password masks, and blocks L3 window titles returned by driver.
	snapRes, err := svc.CaptureSnapshot(ctx, computer.SnapshotRequest{App: &notes}, fullAccessCtx)
	if err != nil || !snapRes.OK {
		t.Fatalf("CaptureSnapshot failed: %+v err=%v", snapRes, err)
	}
	if strings.Contains(snapRes.TreeMarkdown, "sk-ant-api03") || strings.Contains(snapRes.TreeMarkdown, "••••••••••••") || !strings.Contains(snapRes.TreeMarkdown, ports.FixedPasswordMask) {
		t.Fatalf("expected secret redacted and password masked in snapshot, got %q", snapRes.TreeMarkdown)
	}
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"app_name":"Notes","window_title":"Keychain Unlock","tree_markdown":"secret"}`), nil
	}
	if _, err := svc.CaptureSnapshot(ctx, computer.SnapshotRequest{App: &notes}, fullAccessCtx); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("expected HARD_BLOCKED_L3 on L3 window title snapshot, got %v", err)
	}
}

func TestComputerUseBlockedHotkeysTable(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	cases := []struct {
		name      string
		keys      []string
		key       *string
		modifiers []string
		platform  string
		wantBlock bool
	}{
		{"ctrl+alt+del string windows", []string{"ctrl+alt+del"}, nil, nil, "windows", true},
		{"DEL+Alt+CTRL reversed windows", []string{"DEL", "Alt", "CTRL"}, nil, nil, "windows", true},
		{"ctrl+alt+del unknown platform", []string{"ctrl+alt+del"}, nil, nil, "", true},
		{"Control+Option+Delete darwin", []string{"Control", "Option", "Delete"}, nil, nil, "darwin", true},
		{"Command+Space darwin", []string{"Command", "Space"}, nil, nil, "darwin", true},
		{"cmd+space unknown platform", []string{"cmd+space"}, nil, nil, "", true},
		{"SPACE+Meta reversed", []string{"SPACE", "Meta"}, nil, nil, "linux", true},
		{"symbol cmd + literal space", []string{"\u2318", " "}, nil, nil, "darwin", true},
		{"press key Space + Super modifier", nil, strPtr("Space"), []string{"Super"}, "", true},
		{"press key literal space + Command", nil, strPtr(" "), []string{"Command"}, "darwin", true},
		{"benign cmd+c", []string{"cmd", "c"}, nil, nil, "darwin", false},
		{"benign ctrl+v", []string{"ctrl", "v"}, nil, nil, "windows", false},
	}
	for _, tc := range cases {
		err := computer.AssertNotBlockedHotkey(tc.keys, tc.key, tc.modifiers, tc.platform)
		if tc.wantBlock && !errors.Is(err, errno.HardBlockedL3) {
			t.Errorf("%s: expected HARD_BLOCKED_L3, got %v", tc.name, err)
		}
		if !tc.wantBlock && err != nil {
			t.Errorf("%s: expected nil, got %v", tc.name, err)
		}
	}
}

func TestComputerFailClosedRPCAndToggleAndCrossPlatformL3(t *testing.T) {
	ctx := context.Background()
	svc, dispatcher, _, clockPtr, botID := newComputerTestSetup(t, nil, nil, 10)
	if _, err := svc.SetEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	dispatcher.registerHost(t, "mac_fc", []protocol.Capability{protocol.CapabilityMacOSComputerUse}, "", "darwin")
	fullCtx := computer.ExecutionContext{
		BotID:                 botID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
		CallerKey:             "caller_fc",
	}
	notes := "Notes"

	// 1. Malformed JSON from host RPC MUST fail closed on Status, Apps, Snapshot, Screenshot, Action.
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{truncated-json`), nil
	}
	status := svc.GetStatus(ctx, "")
	if status.Available || status.Error == nil {
		t.Fatalf("expected malformed computer.status to report Available=false with Error, got %+v", status)
	}
	if _, err := svc.ListApps(ctx, true, true, fullCtx); !errors.Is(err, errno.BrowserDriverError) {
		t.Fatalf("expected BrowserDriverError on malformed computer.apps, got %v", err)
	}
	if _, err := svc.CaptureSnapshot(ctx, computer.SnapshotRequest{App: &notes}, fullCtx); !errors.Is(err, errno.BrowserDriverError) {
		t.Fatalf("expected BrowserDriverError on malformed computer.snapshot, got %v", err)
	}
	if _, err := svc.CaptureScreenshot(ctx, computer.ScreenshotRequest{App: &notes}, fullCtx); !errors.Is(err, errno.BrowserDriverError) {
		t.Fatalf("expected BrowserDriverError on malformed computer.screenshot, got %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{Action: computer.ComputerActionClick, App: &notes}, fullCtx); !errors.Is(err, errno.BrowserDriverError) {
		t.Fatalf("expected BrowserDriverError on malformed computer.action, got %v", err)
	}

	// 2. Omitted "ok" boolean in valid JSON MUST fail closed (OK == false).
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"app_name":"Notes","window_title":"Draft","effect":"confirmed","route":"ax_direct"}`), nil
	}
	if apps, err := svc.ListApps(ctx, true, false, fullCtx); err != nil || apps.OK {
		t.Fatalf("expected ListApps OK=false when ok omitted, got %+v err=%v", apps, err)
	}
	if snap, err := svc.CaptureSnapshot(ctx, computer.SnapshotRequest{App: &notes}, fullCtx); err != nil || snap.OK {
		t.Fatalf("expected CaptureSnapshot OK=false when ok omitted, got %+v err=%v", snap, err)
	}
	if act, err := svc.ExecuteAction(ctx, computer.ActionRequest{Action: computer.ComputerActionClick, App: &notes}, fullCtx); err != nil || act.OK {
		t.Fatalf("expected ExecuteAction OK=false when ok omitted, got %+v err=%v", act, err)
	}

	// 3. CaptureScreenshot enforces post-response L3 window title block and succeeds on allowed window.
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"app_name":"Notes","window_title":"User Account Control","data_base64":"AAAA","frame_valid":true}`), nil
	}
	if _, err := svc.CaptureScreenshot(ctx, computer.ScreenshotRequest{App: &notes}, fullCtx); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("expected HARD_BLOCKED_L3 on Windows UAC screenshot title, got %v", err)
	}
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"app_name":"Notes","window_title":"Draft","mime_type":"image/png","data_base64":"iVBORw0=","frame_valid":true}`), nil
	}
	shot, err := svc.CaptureScreenshot(ctx, computer.ScreenshotRequest{App: &notes}, fullCtx)
	if err != nil || !shot.OK || !shot.FrameValid || shot.DataBase64 != "iVBORw0=" {
		t.Fatalf("unexpected valid CaptureScreenshot result: %+v err=%v", shot, err)
	}

	// 4. Cross-platform L3 blocklist covers Windows & Linux credential/security apps.
	for _, blockedApp := range []string{
		"Credential Manager",
		"Windows Security",
		"consent.exe",
		"User Account Control",
		"gnome-keyring",
		"seahorse",
		"kwalletmanager",
		"polkit-gnome-authentication-agent",
	} {
		if err := computer.AssertNotL3BlockedTarget(blockedApp, "", ""); !errors.Is(err, errno.HardBlockedL3) {
			t.Fatalf("expected HARD_BLOCKED_L3 for %q, got %v", blockedApp, err)
		}
	}

	// 5. ComputerToggleStore MUST fail closed on corrupted JSON and symlink without env fallback.
	corruptHome := t.TempDir()
	corruptCfg := filepath.Join(corruptHome, computer.ComputerUseConfigFilename)
	if err := os.WriteFile(corruptCfg, []byte(`{not-valid-json`), 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}
	envTrue := func(k string) (string, bool) {
		if k == computer.ComputerUseEnvVar {
			return "1", true
		}
		return "", false
	}
	corruptStore := computer.NewComputerToggleStore(corruptHome, envTrue, nil)
	if st := corruptStore.ReadState(); st.Enabled || st.Source != "config_error" {
		t.Fatalf("expected fail-closed config_error on corrupt JSON despite env=1, got %+v", st)
	}
	if runtime.GOOS != "windows" {
		symHome := t.TempDir()
		targetFile := filepath.Join(symHome, "real.json")
		if err := os.WriteFile(targetFile, []byte(`{"enabled":true}`), 0o600); err != nil {
			t.Fatalf("write targetFile: %v", err)
		}
		if err := os.Symlink(targetFile, filepath.Join(symHome, computer.ComputerUseConfigFilename)); err != nil {
			t.Fatalf("create symlink: %v", err)
		}
		symStore := computer.NewComputerToggleStore(symHome, envTrue, nil)
		if st := symStore.ReadState(); st.Enabled || st.Source != "config_error" {
			t.Fatalf("expected fail-closed config_error on symlink despite env=1, got %+v", st)
		}
	}

	// 6. ComputerRateLimiter (x/time/rate) evicts idle caller buckets after 2*window.
	lim := computer.NewComputerRateLimiter(2, time.Minute, func() time.Time { return *clockPtr })
	if err := lim.Allow("caller_a"); err != nil {
		t.Fatalf("allow caller_a: %v", err)
	}
	if err := lim.Allow("caller_b"); err != nil {
		t.Fatalf("allow caller_b: %v", err)
	}
	if lim.BucketCount() != 2 {
		t.Fatalf("expected 2 buckets, got %d", lim.BucketCount())
	}
	*clockPtr = clockPtr.Add(3 * time.Minute)
	if err := lim.Allow("caller_c"); err != nil {
		t.Fatalf("allow caller_c after idle window: %v", err)
	}
	if lim.BucketCount() != 1 {
		t.Fatalf("expected idle buckets evicted leaving 1 bucket, got %d", lim.BucketCount())
	}
}

func TestComputerExecuteActionPIDOnlyBlocksL3Response(t *testing.T) {
	ctx := context.Background()
	svc, dispatcher, _, _, botID := newComputerTestSetup(t, nil, nil, 10)
	if _, err := svc.SetEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	dispatcher.registerHost(t, "mac_pid_l3", []protocol.Capability{protocol.CapabilityMacOSComputerUse}, "", "darwin")
	fullCtx := computer.ExecutionContext{
		BotID:                 botID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
		CallerKey:             "caller_pid_l3",
	}
	pid := 4242

	for _, tc := range []struct {
		name string
		resp string
	}{
		{
			name: "PID-only resolves to 1Password app/bundle",
			resp: `{"ok":true,"app_name":"1Password","bundle_id":"com.1password.1password","effect":"confirmed","route":"ax_direct"}`,
		},
		{
			name: "PID-only resolves to Keychain process_name",
			resp: `{"ok":true,"app_name":"Helper","process_name":"Keychain Access","effect":"confirmed","route":"ax_direct"}`,
		},
		{
			name: "PID-only resolves to OS security prompt window_title",
			resp: `{"ok":true,"app_name":"Notes","window_title":"Touch ID Authentication","effect":"confirmed","route":"ax_direct"}`,
		},
	} {
		dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
			return json.RawMessage(tc.resp), nil
		}
		if _, err := svc.ExecuteAction(ctx, computer.ActionRequest{
			Action: computer.ComputerActionClick,
			PID:    &pid,
		}, fullCtx); !errors.Is(err, errno.HardBlockedL3) {
			t.Fatalf("%s: expected HARD_BLOCKED_L3, got %v", tc.name, err)
		}
	}
}

func TestComputerForegroundInlineWaiterApprovalDenyTimeoutAndSingleUseConsume(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })
	botID, sessionID, _ := seedTestFixtures(t, dbPair)

	inboxSvc, err := inbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("new inbox service: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()
	dispatcher := newFakeHostDispatcher()
	dispatcher.registerHost(t, "mac_waiter", []protocol.Capability{protocol.CapabilityMacOSComputerUse}, "", "darwin")
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"effect":"confirmed","route":"ax_direct","delivery_mode":"foreground","summary":"clicked"}`), nil
	}

	svc := computer.NewComputerService(computer.ServiceConfig{
		ElloHome:    tmp,
		Dispatcher:  dispatcher,
		Permissions: permission.NewEngine(nil, nil),
		Inbox:       inboxSvc,
		Waiters:     waiters,
		Redactor:    eventbus.NewSecretRedactor(),
		LookupEnv:   func(string) (string, bool) { return "1", true },
	})

	waitPending := func(exclude map[string]struct{}) inbox.ItemView {
		t.Helper()
		st := inbox.StatePending
		kd := inbox.KindComputerForeground
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			page, err := inboxSvc.ListItems(ctx, inbox.ListOptions{
				State:     &st,
				Kind:      &kd,
				SessionID: &sessionID,
				Limit:     50,
			})
			if err == nil {
				for _, it := range page.Items {
					if _, skip := exclude[it.ID]; !skip {
						return it
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for pending computer_foreground card")
		return inbox.ItemView{}
	}

	notes := "Notes"
	req := computer.ActionRequest{
		Action:       computer.ComputerActionClick,
		App:          &notes,
		DeliveryMode: computer.DeliveryForeground,
	}
	waitExec := computer.ExecutionContext{
		BotID:                 botID,
		SessionID:             &sessionID,
		SessionPermissionMode: permission.ModeAcceptEdits,
		CallerKey:             "caller_waiter",
		WaitForApproval:       true,
	}

	// 1. Inline approve wakes and executes in the same request.
	type compOutcome struct {
		res computer.ActionResult
		err error
	}
	ch1 := make(chan compOutcome, 1)
	go func() {
		res, e := svc.ExecuteAction(ctx, req, waitExec)
		ch1 <- compOutcome{res: res, err: e}
	}()
	card1 := waitPending(nil)
	res1, err := inboxSvc.Resolve(ctx, card1.ID, inbox.ResolveInput{
		Decision:            "allow",
		ExpectedArgsHash:    card1.ArgsHash,
		RequireHighRiskHash: true,
	})
	if err != nil {
		t.Fatalf("resolve card1 allow: %v", err)
	}
	if !waiters.Notify(card1.ID, res1) {
		t.Fatalf("expected waiter registered for %s", card1.ID)
	}
	out1 := <-ch1
	if out1.err != nil || !out1.res.OK || out1.res.ApprovalRequired {
		t.Fatalf("expected inline-approved computer action to succeed, got res=%+v err=%v", out1.res, out1.err)
	}

	// 2. Inline deny wakes with PERMISSION_DENIED (ApprovalRequired=false).
	ch2 := make(chan compOutcome, 1)
	go func() {
		res, e := svc.ExecuteAction(ctx, req, waitExec)
		ch2 <- compOutcome{res: res, err: e}
	}()
	card2 := waitPending(map[string]struct{}{card1.ID: {}})
	res2, err := inboxSvc.Resolve(ctx, card2.ID, inbox.ResolveInput{
		Decision:            "deny",
		ExpectedArgsHash:    card2.ArgsHash,
		RequireHighRiskHash: true,
	})
	if err != nil {
		t.Fatalf("resolve card2 deny: %v", err)
	}
	waiters.Notify(card2.ID, res2)
	out2 := <-ch2
	if out2.err != nil || out2.res.OK || out2.res.ApprovalRequired || out2.res.ErrorCode == nil || *out2.res.ErrorCode != "PERMISSION_DENIED" {
		t.Fatalf("expected PERMISSION_DENIED on human deny, got res=%+v err=%v", out2.res, out2.err)
	}

	// 3. Timeout -> pending dedup -> out-of-band approve -> single-use consume -> next call creates new card.
	timeoutExec := waitExec
	timeoutExec.ApprovalWaitTimeout = 40 * time.Millisecond
	tRes, err := svc.ExecuteAction(ctx, req, timeoutExec)
	if err != nil || tRes.OK || !tRes.ApprovalRequired || tRes.ApprovalInboxItemID == nil || tRes.ErrorCode == nil || *tRes.ErrorCode != "APPROVAL_REQUIRED" {
		t.Fatalf("expected APPROVAL_REQUIRED on timeout, got res=%+v err=%v", tRes, err)
	}
	pendingID := *tRes.ApprovalInboxItemID

	nonBlockExec := waitExec
	nonBlockExec.WaitForApproval = false
	dedupRes, err := svc.ExecuteAction(ctx, req, nonBlockExec)
	if err != nil || dedupRes.ApprovalInboxItemID == nil || *dedupRes.ApprovalInboxItemID != pendingID {
		t.Fatalf("expected pending dedup to reuse %s, got res=%+v err=%v", pendingID, dedupRes, err)
	}

	item, err := inboxSvc.GetItem(ctx, pendingID)
	if err != nil {
		t.Fatalf("get pending item: %v", err)
	}
	if _, err := inboxSvc.Resolve(ctx, pendingID, inbox.ResolveInput{
		Decision:            "allow",
		ExpectedArgsHash:    item.ArgsHash,
		RequireHighRiskHash: true,
	}); err != nil {
		t.Fatalf("resolve pending out-of-band: %v", err)
	}

	retryRes, err := svc.ExecuteAction(ctx, req, waitExec)
	if err != nil || !retryRes.OK {
		t.Fatalf("expected single-use consumption retry to succeed, got res=%+v err=%v", retryRes, err)
	}

	replayRes, err := svc.ExecuteAction(ctx, req, nonBlockExec)
	if err != nil || replayRes.OK || !replayRes.ApprovalRequired || replayRes.ApprovalInboxItemID == nil || *replayRes.ApprovalInboxItemID == pendingID {
		t.Fatalf("expected fresh card after single-use consumption, got res=%+v err=%v", replayRes, err)
	}
}
