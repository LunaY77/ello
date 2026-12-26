package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type recordingInboxStore struct {
	mu           sync.Mutex
	calls        []botinbox.CreateItemInput
	failOnceCode error
	failedOnce   bool
}

func (r *recordingInboxStore) CreateItem(_ context.Context, in botinbox.CreateItemInput) (*botinbox.ItemView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, in)
	if r.failOnceCode != nil && !r.failedOnce {
		r.failedOnce = true
		return nil, r.failOnceCode
	}
	return &botinbox.ItemView{
		ID:      "inb_recorded_1",
		Kind:    in.Kind,
		Payload: in.Payload,
		State:   botinbox.StatePending,
	}, nil
}

func (r *recordingInboxStore) GetItem(_ context.Context, _ string) (*botinbox.ItemView, error) {
	return nil, errno.NotFound
}

func (r *recordingInboxStore) ListItems(_ context.Context, _ botinbox.ListOptions) (*botinbox.Page, error) {
	return &botinbox.Page{Items: []botinbox.ItemView{}}, nil
}

func (r *recordingInboxStore) Resolve(_ context.Context, _ string, _ botinbox.ResolveInput) (*botinbox.ResolutionResult, error) {
	return &botinbox.ResolutionResult{}, nil
}

func (r *recordingInboxStore) recordedPayloads() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]map[string]any, 0, len(r.calls))
	for _, c := range r.calls {
		var m map[string]any
		_ = json.Unmarshal(c.Payload, &m)
		out = append(out, m)
	}
	return out
}

func TestScreenshotBase64NeverTriggersHandoffAndShortWordBoundaries(t *testing.T) {
	det := NewHandoffDetector()

	// 1. Screenshot output containing base64 tokens (+cvv+, /cvc/, /3ds/, +otp+, +2fa+, checkout)
	//    MUST never trigger handoff detection.
	poisonB64 := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUg+cvv+/cvc//3ds/+otp+2fa+credit+card+checkout=="
	if hit := det.Detect(HandoffDetectInput{
		Action:     ActionScreenshot,
		URL:        "http://127.0.0.1:5173/canvas-noise",
		Title:      "Random Noise Canvas",
		OutputText: poisonB64,
		BotID:      "bot_1",
		BotName:    "AlphaBot",
	}); hit != nil {
		t.Fatalf("ActionScreenshot base64 falsely triggered handoff: %+v", hit)
	}

	// 2. Non-screenshot actions containing an embedded data:image/png;base64,... URI
	//    must strip the base64 payload before applying regex rules.
	if hit := det.Detect(HandoffDetectInput{
		Action:       ActionEval,
		URL:          "http://127.0.0.1:5173/preview",
		OutputText:   "rendered image: " + poisonB64,
		SnapshotText: "img src=" + poisonB64,
	}); hit != nil {
		t.Fatalf("embedded base64 data URI falsely triggered handoff: %+v", hit)
	}

	// 3. Isolated short-word occurrences without payment/auth context must NOT false-positive.
	benignTexts := []string{
		"graph metric +cvv+ rendered cleanly",
		"endpoint /api/cvc/v2 responded 200",
		"dataset column otp_score=0.92",
		"feature flag 2fa_rollout_pct=10",
		"commit hash abcdef3ds123",
	}
	for _, txt := range benignTexts {
		if hit := det.Detect(HandoffDetectInput{
			Action:       ActionSnapshot,
			URL:          "http://127.0.0.1:3000/dashboard",
			Title:        "Analytics Dashboard",
			OutputText:   txt,
			SnapshotText: txt,
		}); hit != nil {
			t.Fatalf("benign text %q falsely triggered handoff: %+v", txt, hit)
		}
	}

	// 4. Genuine payment and 2FA/OTP form contexts MUST trigger with full attribution & Chinese label.
	payHit := det.Detect(HandoffDetectInput{
		Action:       ActionClick,
		Selector:     "#pay-now",
		URL:          "https://shop.example.com/checkout",
		Title:        "Order Checkout",
		SnapshotText: "Enter your card CVV security code to complete payment",
		BotID:        "bot_pay",
		BotName:      "PayBot",
	})
	if payHit == nil || payHit.Category != HandoffPaymentCheckout {
		t.Fatalf("expected HandoffPaymentCheckout, got %+v", payHit)
	}
	if payHit.ReasonLabel != "命中支付确认规则" ||
		payHit.TriggerAction != string(ActionClick) ||
		payHit.TriggerSelector != "#pay-now" ||
		payHit.InitiatedByBotID != "bot_pay" ||
		payHit.InitiatedByBotName != "PayBot" ||
		payHit.Domain != "shop.example.com" ||
		payHit.MatchedRule == "" {
		t.Fatalf("incomplete payment handoff attribution: %+v", payHit)
	}

	otpHit := det.Detect(HandoffDetectInput{
		Action:       ActionFill,
		Selector:     "#otp-input",
		URL:          "https://auth.example.com/verify",
		SnapshotText: "Enter your 2FA verification code",
		BotID:        "bot_auth",
		BotName:      "AuthBot",
	})
	if otpHit == nil || otpHit.Category != HandoffTwoFactorOTP {
		t.Fatalf("expected HandoffTwoFactorOTP, got %+v", otpHit)
	}
	if otpHit.ReasonLabel != "需登录或双重认证" || otpHit.Domain != "auth.example.com" {
		t.Fatalf("unexpected 2FA handoff attribution: %+v", otpHit)
	}
}

func setupTestBrowserService(
	t *testing.T,
	runner CommandRunner,
	inboxStore ports.InboxStore,
) (*Service, string, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "browser-355.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriterDB.Create(&model.Bot{
		ID:               "bot_355",
		Name:             "@AlphaBot",
		NameKey:          "alphabot",
		DefaultHarnessID: "native",
		Enabled:          1,
		Revision:         1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID:          "sess_355",
		SessionKind: "home",
		BotID:       "bot_355",
		HarnessID:   "native",
		Title:       "Browser 355 Test",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	redactor := eventbus.NewSecretRedactor()
	driver := NewHeadlessDriver("agent-browser", runner, redactor)
	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	pool := NewHeadlessBrowserPool(elloHome, driver, HeadlessBrowserPoolConfig{}, nil)
	svc, err := NewBrowserService(ServiceConfig{
		DB:           db,
		Driver:       driver,
		HeadlessPool: pool,
		Inbox:        inboxStore,
		Redactor:     redactor,
	})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}

	prof, err := svc.CreateProfile(ctx, CreateProfileInput{
		Name:      "TestProfile",
		ScopeKind: ProfileScopeGlobal,
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	tab, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: prof.ID,
		URL:       "https://shop.example.com/cart",
		Title:     "Cart",
		OpenedBy:  "bot:bot_355",
		SessionID: ports.NonEmptyStrPtr("sess_355"),
	})
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	return svc, prof.ID, tab.BrowserTabID
}

type stubDriverRunner struct {
	fn func(ctx context.Context, argv []string, stdinData []byte, timeout time.Duration) (SubprocessResult, error)
}

func (s *stubDriverRunner) Run(ctx context.Context, argv []string, stdinData []byte, timeout time.Duration) (SubprocessResult, error) {
	return s.fn(ctx, argv, stdinData, timeout)
}

func (s *stubDriverRunner) Close(_ context.Context) error { return nil }

func TestBrowserServiceHandoffAttributionInboxPayloadAndResume409(t *testing.T) {
	ctx := context.Background()
	var mode string
	runner := &stubDriverRunner{
		fn: func(_ context.Context, _ []string, _ []byte, _ time.Duration) (SubprocessResult, error) {
			switch mode {
			case "screenshot_poison":
				rawPNG := append([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}, []byte("noise")...)
				dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(rawPNG) + "+cvv+/cvc//3ds/+otp+2fa"
				payload, _ := json.Marshal(map[string]any{
					"ok":     true,
					"url":    "https://shop.example.com/cart",
					"title":  "Cart",
					"output": dataURI,
				})
				return SubprocessResult{ExitCode: 0, Stdout: string(payload)}, nil
			case "payment_click":
				payload, _ := json.Marshal(map[string]any{
					"ok":            true,
					"url":           "https://shop.example.com/checkout",
					"title":         "Checkout Payment",
					"output":        "Proceed to payment checkout",
					"snapshot_text": "Enter credit card number and card CVV security code to place order",
					"changed_urls":  []string{"https://shop.example.com/checkout"},
				})
				return SubprocessResult{ExitCode: 0, Stdout: string(payload)}, nil
			default:
				return SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"url":"https://shop.example.com/cart","title":"Cart"}`}, nil
			}
		},
	}

	inbox := &recordingInboxStore{}
	svc, _, tabID := setupTestBrowserService(t, runner, inbox)

	execCtx := ExecutionContext{
		Actor:                 "bot:bot_355",
		BotID:                 "bot_355",
		SessionID:             ports.NonEmptyStrPtr("sess_355"),
		SessionPermissionMode: permission.ModeFullAccess,
		BotPermissionMode:     permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	}

	// 1. Screenshot with base64 poison tokens produces zero handoff and zero inbox cards.
	mode = "screenshot_poison"
	shotRes, err := svc.ExecuteAction(ctx, tabID, ActionRequest{
		Action: ActionScreenshot,
	}, execCtx)
	if err != nil || !shotRes.OK {
		t.Fatalf("screenshot action failed: (%+v, %v)", shotRes, err)
	}
	if shotRes.Effects.HandoffDetected != nil {
		t.Fatalf("screenshot falsely detected handoff: %+v", shotRes.Effects.HandoffDetected)
	}
	if len(inbox.recordedPayloads()) != 0 {
		t.Fatalf("expected 0 inbox items after screenshot, got %d", len(inbox.recordedPayloads()))
	}

	// 2. ResumeHandoff when no handoff is active returns 409 common.conflict
	//    and MUST NOT increment control_epoch.
	if _, err := svc.ResumeHandoff(ctx, tabID, "completed", nil, nil, "api", nil); !errors.Is(err, ErrNoActiveHandoff) {
		t.Fatalf("expected ErrNoActiveHandoff (409), got %v", err)
	}
	tabBefore, err := svc.GetTab(ctx, tabID)
	if err != nil {
		t.Fatalf("GetTab: %v", err)
	}
	if tabBefore.ControlEpoch != 0 || tabBefore.HandoffActive {
		t.Fatalf("control_epoch must stay 0 after rejected resume, got epoch=%d active=%v", tabBefore.ControlEpoch, tabBefore.HandoffActive)
	}

	// 3. Genuine payment click triggers handoff with full 12-field inbox payload and attribution.
	mode = "payment_click"
	payRes, err := svc.ExecuteAction(ctx, tabID, ActionRequest{
		Action:   ActionClick,
		Selector: ports.NonEmptyStrPtr("#checkout-btn"),
	}, execCtx)
	if err != nil || !payRes.PausedForHandoff {
		t.Fatalf("payment click expected PausedForHandoff=true, got (%+v, %v)", payRes, err)
	}
	det := payRes.Effects.HandoffDetected
	if det == nil || det.Category != HandoffPaymentCheckout {
		t.Fatalf("expected HandoffPaymentCheckout detection, got %+v", det)
	}
	if det.ReasonLabel != "命中支付确认规则" ||
		det.TriggerAction != "click" ||
		det.TriggerSelector != "#checkout-btn" ||
		det.InitiatedByBotID != "bot_355" ||
		det.InitiatedByBotName != "AlphaBot" ||
		det.Domain != "shop.example.com" ||
		det.MatchedRule == "" {
		t.Fatalf("incomplete HandoffDetection attribution: %+v", det)
	}
	payloads := inbox.recordedPayloads()
	if len(payloads) != 1 {
		t.Fatalf("expected 1 browser_handoff inbox payload, got %d", len(payloads))
	}
	p := payloads[0]
	for _, requiredKey := range []string{
		"browser_tab_id", "origin", "reason", "instruction",
		"category", "reason_label", "trigger_action", "trigger_selector",
		"matched_rule", "initiated_by_bot_id", "initiated_by_bot_name", "domain",
	} {
		val, exists := p[requiredKey]
		if !exists || val == "" || val == nil {
			t.Fatalf("browser_handoff inbox payload missing %q: %+v", requiredKey, p)
		}
	}
	if p["initiated_by_bot_name"] != "AlphaBot" || p["domain"] != "shop.example.com" || p["trigger_selector"] != "#checkout-btn" {
		t.Fatalf("unexpected inbox attribution values: %+v", p)
	}

	// 4. Subsequent action while handoff active returns ErrHandoffActive and preserves tab attribution.
	tabActive, err := svc.GetTab(ctx, tabID)
	if err != nil || !tabActive.HandoffActive || tabActive.HandoffDetection == nil || tabActive.HandoffDetection.InitiatedByBotName != "AlphaBot" {
		t.Fatalf("active handoff tab missing attribution: %+v (err=%v)", tabActive, err)
	}
	blockedRes, blockedErr := svc.ExecuteAction(ctx, tabID, ActionRequest{
		Action:   ActionClick,
		Selector: ports.NonEmptyStrPtr("#next"),
	}, execCtx)
	if blockedErr != nil || blockedRes.OK || blockedRes.ErrorCode == nil || *blockedRes.ErrorCode != "BROWSER_HANDOFF_ACTIVE" {
		t.Fatalf("expected BROWSER_HANDOFF_ACTIVE block, got res=%+v err=%v", blockedRes, blockedErr)
	}
	if blockedRes.Effects.HandoffDetected == nil || blockedRes.Effects.HandoffDetected.InitiatedByBotName != "AlphaBot" {
		t.Fatalf("blocked result missing HandoffDetected attribution: %+v", blockedRes)
	}

	// 5. ResumeHandoff succeeds once (control_epoch increments), and a duplicate resume returns 409 without incrementing.
	resumed, err := svc.ResumeHandoff(ctx, tabID, "completed", nil, nil, "api", nil)
	if err != nil || resumed.Tab.HandoffActive || resumed.Tab.ControlEpoch != 2 {
		t.Fatalf("ResumeHandoff failed: (%+v, %v)", resumed, err)
	}
	if _, err := svc.ResumeHandoff(ctx, tabID, "completed", nil, nil, "api", nil); !errors.Is(err, ErrNoActiveHandoff) {
		t.Fatalf("duplicate ResumeHandoff expected ErrNoActiveHandoff, got %v", err)
	}
	tabAfter, _ := svc.GetTab(ctx, tabID)
	if tabAfter.ControlEpoch != 2 {
		t.Fatalf("control_epoch mutated after rejected duplicate resume: got %d, want 2", tabAfter.ControlEpoch)
	}

	// 6. Payload fallback: when inbox creation rejects the full 12-field payload
	//    with common.validation_error, browser retries once with the minimal
	//    4-field base payload and succeeds.
	fallbackInbox := &recordingInboxStore{failOnceCode: errno.ValidationError}
	svcFallback, _, fallbackTabID := setupTestBrowserService(t, runner, fallbackInbox)
	mode = "payment_click"
	if _, err := svcFallback.ExecuteAction(ctx, fallbackTabID, ActionRequest{
		Action:   ActionClick,
		Selector: ports.NonEmptyStrPtr("#pay"),
	}, execCtx); err != nil {
		t.Fatalf("minimal payload fallback action failed: %v", err)
	}
	fallbackPayloads := fallbackInbox.recordedPayloads()
	if len(fallbackPayloads) != 2 {
		t.Fatalf("expected 2 CreateItem attempts (12-field then 4-field fallback), got %d", len(fallbackPayloads))
	}
	if _, hasCat := fallbackPayloads[0]["category"]; !hasCat {
		t.Fatalf("first attempt must include full 12-field attribution: %+v", fallbackPayloads[0])
	}
	if len(fallbackPayloads[1]) != 4 {
		t.Fatalf("fallback attempt must submit 4 minimal base fields, got %+v", fallbackPayloads[1])
	}
}

func TestBrowserDriverEvalExceptionConsoleErrorsDownloadsAndURLNonPollution(t *testing.T) {
	ctx := context.Background()
	var mode string
	runner := &stubDriverRunner{
		fn: func(_ context.Context, _ []string, _ []byte, _ time.Duration) (SubprocessResult, error) {
			switch mode {
			case "eval_error":
				payload, _ := json.Marshal(map[string]any{
					"ok":             false,
					"error_code":     "EVAL_ERROR",
					"error_message":  "eval exception",
					"url":            "https://shop.example.com/cart",
					"title":          "Cart",
					"console_errors": []string{"console.error: failed to load widget"},
					"page_errors":    []string{"Uncaught ReferenceError: missingSymbol is not defined"},
					"exception_details": map[string]any{
						"text": "Uncaught",
						"exception": map[string]any{
							"description": "ReferenceError: missingSymbol is not defined\n    at eval:1:1",
						},
					},
				})
				return SubprocessResult{ExitCode: 0, Stdout: string(payload)}, nil
			case "download_goto":
				payload, _ := json.Marshal(map[string]any{
					"ok":    true,
					"url":   "https://shop.example.com/files/report.csv",
					"title": "Cart",
					"downloads": []map[string]any{{
						"filename":   "report.csv",
						"url":        "https://shop.example.com/files/report.csv",
						"mime_type":  "text/csv",
						"size_bytes": 2048,
					}},
				})
				return SubprocessResult{ExitCode: 0, Stdout: string(payload)}, nil
			case "aborted_goto":
				payload, _ := json.Marshal(map[string]any{
					"ok":            false,
					"error_code":    "NAVIGATION_ABORTED",
					"error_message": "net::ERR_ABORTED",
					"url":           "https://shop.example.com/broken-download.zip",
				})
				return SubprocessResult{ExitCode: 0, Stdout: string(payload)}, nil
			default:
				return SubprocessResult{ExitCode: 0, Stdout: `{"ok":true}`}, nil
			}
		},
	}

	svc, _, tabID := setupTestBrowserService(t, runner, &recordingInboxStore{})
	execCtx := ExecutionContext{
		Actor:                 "bot:bot_355",
		BotID:                 "bot_355",
		SessionID:             ports.NonEmptyStrPtr("sess_355"),
		SessionPermissionMode: permission.ModeFullAccess,
		BotPermissionMode:     permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	}

	// 1. eval exception extracts real JS Error.message + collects console_errors & page_errors.
	mode = "eval_error"
	evalRes, err := svc.ExecuteAction(ctx, tabID, ActionRequest{
		Action: ActionEval,
		Value:  ports.NonEmptyStrPtr("missingSymbol()"),
	}, execCtx)
	if err != nil {
		t.Fatalf("ExecuteAction(eval_error) returned unexpected service error: %v", err)
	}
	if evalRes.OK {
		t.Fatalf("expected evalRes.OK=false, got %+v", evalRes)
	}
	if evalRes.ErrorMessage == nil || !strings.Contains(*evalRes.ErrorMessage, "ReferenceError: missingSymbol is not defined") {
		t.Fatalf("expected real JS exception message instead of generic 'eval exception', got %v", evalRes.ErrorMessage)
	}
	if len(evalRes.Effects.ConsoleErrors) != 2 {
		t.Fatalf("expected both console.error and pageerror in effects.console_errors, got %+v", evalRes.Effects.ConsoleErrors)
	}

	// 2. goto converting into a download populates effects.downloads with initiated_by_bot_name
	//    AND must NOT pollute tab.url with the download URL.
	mode = "download_goto"
	dlRes, err := svc.ExecuteAction(ctx, tabID, ActionRequest{
		Action: ActionGoto,
		URL:    ports.NonEmptyStrPtr("https://shop.example.com/files/report.csv"),
	}, execCtx)
	if err != nil || !dlRes.OK {
		t.Fatalf("ExecuteAction(download_goto) failed: (%+v, %v)", dlRes, err)
	}
	if len(dlRes.Effects.Downloads) != 1 {
		t.Fatalf("expected 1 structured download effect, got %+v", dlRes.Effects.Downloads)
	}
	dl := dlRes.Effects.Downloads[0]
	if dl.Filename != "report.csv" ||
		dl.URL != "https://shop.example.com/files/report.csv" ||
		dl.MimeType != "text/csv" ||
		dl.SizeBytes != 2048 ||
		dl.InitiatedByBotID != "bot_355" ||
		dl.InitiatedByBotName != "AlphaBot" {
		t.Fatalf("incomplete download attribution: %+v", dl)
	}
	tabAfterDL, err := svc.GetTab(ctx, tabID)
	if err != nil {
		t.Fatalf("GetTab after download: %v", err)
	}
	if tabAfterDL.URL != "https://shop.example.com/cart" {
		t.Fatalf("download navigation polluted tab.url: got %q, want original cart URL", tabAfterDL.URL)
	}

	// 3. Aborted goto must ALSO leave tab.url untouched.
	mode = "aborted_goto"
	abortRes, err := svc.ExecuteAction(ctx, tabID, ActionRequest{
		Action: ActionGoto,
		URL:    ports.NonEmptyStrPtr("https://shop.example.com/broken-download.zip"),
	}, execCtx)
	if err != nil || abortRes.OK {
		t.Fatalf("expected aborted goto ok=false, got (%+v, %v)", abortRes, err)
	}
	tabAfterAbort, _ := svc.GetTab(ctx, tabID)
	if tabAfterAbort.URL != "https://shop.example.com/cart" {
		t.Fatalf("aborted navigation polluted tab.url: got %q, want original cart URL", tabAfterAbort.URL)
	}
}
