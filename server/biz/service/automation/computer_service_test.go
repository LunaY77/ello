package automation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func newComputerTestSetup(t *testing.T, secrets map[string]string, bounds *ScreenRegionBounds, maxOps int) (
	*ComputerService, *fakeHostDispatcher, *bot.InboxService, *time.Time, string,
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

	inboxSvc, err := bot.NewInboxService(dbPair, nil)
	if err != nil {
		t.Fatalf("new inbox service: %v", err)
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	dispatcher := newFakeHostDispatcher()
	var resolver SecretResolver
	if secrets != nil {
		resolver = fakeSecretResolver{secrets: secrets}
	}

	svc := NewComputerService(ComputerServiceConfig{
		ElloHome:       tmp,
		Dispatcher:     dispatcher,
		Permissions:    permission.NewEngine(nil, nil),
		Inbox:          inboxSvc,
		SecretResolver: resolver,
		Redactor:       eventbus.NewSecretRedactor(),
		ScreenBounds:   bounds,
		RateLimiter:    NewComputerRateLimiter(maxOps, time.Minute, clock),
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
	if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{
		Action: ComputerActionClick,
		App:    &appName,
	}, ComputerExecutionContext{BotID: botID}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected 403 COMPUTER_USE_DISABLED when disabled, got %v", err)
	}

	// Enable master toggle.
	cfgState, err := svc.SetEnabled(true)
	if err != nil || !cfgState.Enabled {
		t.Fatalf("enable toggle: %+v err=%v", cfgState, err)
	}

	// Host with only webview_browser (no macos_computer_use) -> honest 503 DESKTOP_HOST_UNAVAILABLE.
	dispatcher.registerHost(t, "browser_only", []hostbridge.Capability{hostbridge.CapabilityWebviewBrowser}, "", "darwin")
	if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{
		Action: ComputerActionClick,
		App:    &appName,
	}, ComputerExecutionContext{
		BotID:                 botID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	}); !errors.Is(err, errno.DesktopHostUnavailable) {
		t.Fatalf("expected 503 DESKTOP_HOST_UNAVAILABLE, got %v", err)
	}
}

func TestComputerUseFourLayerGuardrails(t *testing.T) {
	const secretVal = "cua_secret_987654321"
	bounds := &ScreenRegionBounds{MinX: 0, MinY: 0, MaxX: 1920, MaxY: 1080}
	svc, dispatcher, _, clockPtr, botID := newComputerTestSetup(t, map[string]string{"vault://mac/key": secretVal}, bounds, 3)
	ctx := context.Background()
	if _, err := svc.SetEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	dispatcher.registerHost(t, "mac_desktop", []hostbridge.Capability{hostbridge.CapabilityMacOSComputerUse}, "", "darwin")

	fullAccessCtx := ComputerExecutionContext{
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
		if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{
			Action:   ComputerActionClick,
			App:      &a,
			BundleID: &b,
		}, fullAccessCtx); !errors.Is(err, errno.HardBlockedL3) {
			t.Fatalf("expected HARD_BLOCKED_L3 for (%q, %q), got %v", tc.app, tc.bundle, err)
		}
	}

	// Layer 2b: Screen region bounds and dangerous hotkeys (case/order normalized).
	notes := "Notes"
	outX, outY := 2500.0, 500.0
	if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{
		Action: ComputerActionClick,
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
		if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{
			Action: ComputerActionHotkey,
			App:    &notes,
			Keys:   combo,
		}, fullAccessCtx); !errors.Is(err, errno.HardBlockedL3) {
			t.Fatalf("expected HARD_BLOCKED_L3 for hotkey %v, got %v", combo, err)
		}
	}

	// Layer 3: Sensitive foreground operation triggers HITL computer_foreground Inbox card under accept_edits.
	fgRes, err := svc.ExecuteAction(ctx, ComputerActionRequest{
		Action:       ComputerActionClick,
		App:          &notes,
		DeliveryMode: DeliveryForeground,
	}, ComputerExecutionContext{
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
	failClosedSvc := NewComputerService(ComputerServiceConfig{
		ElloHome:    t.TempDir(),
		Dispatcher:  dispatcher,
		Permissions: nil,
		LookupEnv:   func(string) (string, bool) { return "1", true },
	})
	fcRes, err := failClosedSvc.ExecuteAction(ctx, ComputerActionRequest{
		Action: ComputerActionClick,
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
	okRes, err := svc.ExecuteAction(ctx, ComputerActionRequest{
		Action:    ComputerActionSetValue,
		App:       &notes,
		Ref:       &ref,
		SecretRef: &SecretRef{SecretRef: "vault://mac/key"},
	}, fullAccessCtx)
	if err != nil {
		t.Fatalf("set_value with secret_ref failed: %v", err)
	}
	if !okRes.OK || okRes.Verification.State != VerificationVerified {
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
	if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{
		Action:        ComputerActionSetValue,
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
	unvRes, err := svc.ExecuteAction(ctx, ComputerActionRequest{Action: ComputerActionClick, App: &notes}, fullAccessCtx)
	if err != nil || unvRes.Verification.State != VerificationUnverified {
		t.Fatalf("expected honest unverified outcome, got %+v err=%v", unvRes, err)
	}
	if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{Action: ComputerActionClick, App: &notes}, fullAccessCtx); !errors.Is(err, errno.RateLimited) {
		t.Fatalf("expected 429 RATE_LIMITED on 4th call, got %v", err)
	}
	*clockPtr = clockPtr.Add(2 * time.Minute)
	if _, err := svc.ExecuteAction(ctx, ComputerActionRequest{Action: ComputerActionClick, App: &notes}, fullAccessCtx); err != nil {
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
	snapRes, err := svc.CaptureSnapshot(ctx, ComputerSnapshotRequest{App: &notes}, fullAccessCtx)
	if err != nil || !snapRes.OK {
		t.Fatalf("CaptureSnapshot failed: %+v err=%v", snapRes, err)
	}
	if strings.Contains(snapRes.TreeMarkdown, "sk-ant-api03") || strings.Contains(snapRes.TreeMarkdown, "••••••••••••") || !strings.Contains(snapRes.TreeMarkdown, FixedPasswordMask) {
		t.Fatalf("expected secret redacted and password masked in snapshot, got %q", snapRes.TreeMarkdown)
	}
	dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true,"app_name":"Notes","window_title":"Keychain Unlock","tree_markdown":"secret"}`), nil
	}
	if _, err := svc.CaptureSnapshot(ctx, ComputerSnapshotRequest{App: &notes}, fullAccessCtx); !errors.Is(err, errno.HardBlockedL3) {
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
		err := AssertNotBlockedHotkey(tc.keys, tc.key, tc.modifiers, tc.platform)
		if tc.wantBlock && !errors.Is(err, errno.HardBlockedL3) {
			t.Errorf("%s: expected HARD_BLOCKED_L3, got %v", tc.name, err)
		}
		if !tc.wantBlock && err != nil {
			t.Errorf("%s: expected nil, got %v", tc.name, err)
		}
	}
}
