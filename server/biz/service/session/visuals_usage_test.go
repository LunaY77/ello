package session_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// minimalValidPNG is a 1x1 transparent PNG with valid magic bytes.
var minimalValidPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
	0x42, 0x60, 0x82,
}

func TestVisualsHTMLAndImageSecurityDefenses(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	visSvc := visuals.NewVisualScratchService(fx.tmpDir)
	scratchDir, err := visSvc.ScratchDirFor(sess.ID)
	if err != nil {
		t.Fatalf("ScratchDirFor: %v", err)
	}
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("MkdirAll scratch: %v", err)
	}

	imgPath := filepath.Join(scratchDir, "chart.png")
	if err := os.WriteFile(imgPath, minimalValidPNG, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	htmlContent := `<html><body><h1>Report</h1><img src="chart.png" /></body></html>`
	if err := os.WriteFile(filepath.Join(scratchDir, "report.html"), []byte(htmlContent), 0o644); err != nil {
		t.Fatalf("write html: %v", err)
	}
	// Oversized HTML (>512 KiB) must be rejected.
	if err := os.WriteFile(filepath.Join(scratchDir, "huge.html"), bytes.Repeat([]byte("a"), visuals.VisualMaxHTMLBytes+10), 0o644); err != nil {
		t.Fatalf("write huge html: %v", err)
	}
	// Fake PNG (wrong magic bytes) must be rejected.
	if err := os.WriteFile(filepath.Join(scratchDir, "fake.png"), []byte("not-a-real-png-header"), 0o644); err != nil {
		t.Fatalf("write fake png: %v", err)
	}

	// Valid HTML read with inlined image data URI & SHA-256 revision.
	vis, err := fx.svc.GetSessionVisual(ctx, sess.ID, "report.html")
	if err != nil {
		t.Fatalf("GetSessionVisual: %v", err)
	}
	if vis.Filename != "report.html" || vis.Revision == "" || !strings.Contains(vis.HTML, "data:image/png;base64,") {
		t.Fatalf("unexpected visual response: filename=%s rev=%s html=%s", vis.Filename, vis.Revision, vis.HTML)
	}
	if _, err := fx.svc.GetSessionVisual(ctx, sess.ID, "huge.html"); !errors.Is(err, errno.VisualPayloadTooLarge) {
		t.Fatalf("expected VisualPayloadTooLarge for >512KiB HTML, got %v", err)
	}

	// Reject dangerous filenames (traversal, ADS, trailing dot/space, Windows reserved names).
	badFilenames := []string{
		"../secret.html",
		"report.html::$DATA",
		"report.html.",
		"report.html ",
		"CON.html",
		"NUL.html",
		"AUX.html",
		"sub/report.html",
		`\\?\C:\report.html`,
	}
	for _, name := range badFilenames {
		if _, err := fx.svc.GetSessionVisual(ctx, sess.ID, name); err == nil {
			t.Fatalf("expected rejection for dangerous filename %q", name)
		}
	}

	// Valid image read.
	imgRes, err := fx.svc.GetSessionVisualImage(ctx, sess.ID, "chart.png")
	if err != nil {
		t.Fatalf("GetSessionVisualImage: %v", err)
	}
	if imgRes.MediaType != "image/png" || !bytes.Equal(imgRes.Content, minimalValidPNG) {
		t.Fatalf("unexpected image result: mime=%s len=%d", imgRes.MediaType, len(imgRes.Content))
	}

	// Wrong magic bytes -> VisualUnsupportedMedia.
	if _, err := fx.svc.GetSessionVisualImage(ctx, sess.ID, "fake.png"); !errors.Is(err, errno.VisualUnsupportedMedia) {
		t.Fatalf("expected VisualUnsupportedMedia for fake.png, got %v", err)
	}

	// Reject extended prefixes (including mixed slashes & NT \??\), UNC paths,
	// drive-relative, root-relative, ADS, reserved names (with space before dot), outside paths.
	badImagePaths := []string{
		`\\?\C:\Windows\System32\drivers\etc\hosts`,
		`\\.\PhysicalDrive0`,
		`\\./PhysicalDrive0`,
		`\\?/C:/Windows/win.ini`,
		`\??\C:\Windows\win.ini`,
		`\\evil-host\share\chart.png`,
		`//evil-host/share/chart.png`,
		`C:relative.png`,
		`/root-relative.png`,
		`chart.png::$DATA`,
		`chart.png:stream`,
		`chart.png.`,
		`CON.png`,
		`CON .txt`,
		`CON .png`,
		`NUL   .png`,
		`AUX .jpg`,
		`../../outside.png`,
		`file:///etc/passwd`,
	}
	for _, p := range badImagePaths {
		_, err := fx.svc.GetSessionVisualImage(ctx, sess.ID, p)
		if !errors.Is(err, errno.WorkbenchPathForbidden) {
			t.Fatalf("expected 403 WORKBENCH_PATH_FORBIDDEN for dangerous image path %q, got %v", p, err)
		}
	}
}

func TestUsageAggregationAndQuotaLimits(t *testing.T) {
	ctx := context.Background()
	resetAt := "2026-12-16T00:00:00Z"
	quotaFn := func() *session.QuotaSnapshotForUsage {
		return &session.QuotaSnapshotForUsage{
			Buckets: []session.QuotaLimitBucket{
				{ID: "gemini-pro", Group: "agy", Label: "Gemini 3 Pro", UsedPercent: 25, ResetsAt: &resetAt},
			},
		}
	}
	fx := newTestFixture(t, nil, quotaFn)

	sessA, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	sessB, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botB, HarnessID: harnessPtr(sse.HarnessCodex),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}

	now := time.Now().UTC()
	day0 := dal.FormatISO(now)
	day1 := dal.FormatISO(now.AddDate(0, 0, -1))
	u1, _ := json.Marshal(map[string]any{"input_tokens": 1000, "output_tokens": 500, "cache_read_tokens": 200, "cache_write_tokens": 100})
	u2, _ := json.Marshal(map[string]any{"input_tokens": 2000, "output_tokens": 800})
	u1Str, u2Str := string(u1), string(u2)
	cost1, save1 := 0.05, 0.01
	cost2 := 0.03

	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, r := range []*model.Run{
			{
				ID: "run_u1", SessionID: sessA.ID, BotID: fx.botA,
				HarnessID: string(sse.HarnessClaude), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &u1Str, CostUSDEst: cost1, CacheSavingsUSDEst: save1,
				StartedAt: &day0, EndedAt: &day0, CreatedAt: day0,
			},
			{
				ID: "run_u2", SessionID: sessB.ID, BotID: fx.botB,
				HarnessID: string(sse.HarnessCodex), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &u2Str, CostUSDEst: cost2,
				StartedAt: &day1, EndedAt: &day1, CreatedAt: day1,
			},
		} {
			if err := tx.Run.WithContext(ctx).Create(r); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed usage runs: %v", err)
	}

	// GET /v1/usage across 7d window.
	report, err := fx.svc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d})
	if err != nil {
		t.Fatalf("GetUsage: %v", err)
	}
	if report.RunCount != 2 || report.TotalTokens != 4600 {
		t.Fatalf("unexpected usage summary: run_count=%d total_tokens=%d", report.RunCount, report.TotalTokens)
	}
	if len(report.ByBot) != 2 || len(report.ByHarness) != 2 {
		t.Fatalf("expected 2 bots and 2 harnesses, got bots=%d harnesses=%d", len(report.ByBot), len(report.ByHarness))
	}
	if len(report.HeatmapDays) != 44*7 {
		t.Fatalf("expected 308 heatmap days (44x7), got %d", len(report.HeatmapDays))
	}
	if report.ActiveDays < 2 || report.CurrentStreak < 2 {
		t.Fatalf("expected active_days>=2 and current_streak>=2, got active=%d streak=%d", report.ActiveDays, report.CurrentStreak)
	}
	foundAgyBucket := false
	for _, lim := range report.Limits {
		if lim.ID == "agy:gemini-pro" && lim.UsedPercent == 25 {
			foundAgyBucket = true
		}
	}
	if !foundAgyBucket {
		t.Fatalf("expected AGY quota bucket in limits, got %+v", report.Limits)
	}
}

func TestUsageReportOverflowSaturationAndNullFallback(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sessNull, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Usage Null Fallback",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sessNull: %v", err)
	}
	sessHuge, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botB, HarnessID: harnessPtr(sse.HarnessCodex), Title: "Usage Huge Int",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sessHuge: %v", err)
	}
	sessExp, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botB, HarnessID: harnessPtr(sse.HarnessAgy), Title: "Usage 1e20",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sessExp: %v", err)
	}

	nowISO := dal.FormatISO(time.Now().UTC())
	uNull := `{"input_tokens":null,"prompt_tokens":120,"output_tokens":null,"completion_tokens":45,"cache_read_tokens":-5,"cache_write_tokens":10}`
	uHuge := `{"input_tokens":9223372036854775808,"output_tokens":0}`
	uExp := `{"input_tokens":0,"output_tokens":1e20}`

	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, r := range []*model.Run{
			{
				ID: "run_u_null", SessionID: sessNull.ID, BotID: fx.botA,
				HarnessID: string(sse.HarnessClaude), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uNull, StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
			{
				ID: "run_u_huge", SessionID: sessHuge.ID, BotID: fx.botB,
				HarnessID: string(sse.HarnessCodex), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uHuge, StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
			{
				ID: "run_u_exp", SessionID: sessExp.ID, BotID: fx.botB,
				HarnessID: string(sse.HarnessAgy), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uExp, StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
		} {
			if err := tx.Run.WithContext(ctx).Create(r); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed edge usage runs: %v", err)
	}

	// 1. JSON null input_tokens/output_tokens fall back to prompt_tokens/completion_tokens, negative clamps to 0.
	repNull, err := fx.svc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d, BotID: fx.botA})
	if err != nil {
		t.Fatalf("GetUsage null fallback: %v", err)
	}
	if repNull.InputTokens != 120 || repNull.OutputTokens != 45 || repNull.CacheReadTokens != 0 || repNull.CacheWriteTokens != 10 || repNull.TotalTokens != 175 {
		t.Fatalf("unexpected null-fallback usage report: %+v", repNull)
	}

	// 2. 9223372036854775808 saturates to math.MaxInt64 (never negative).
	repHuge, err := fx.svc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d, Harness: sse.HarnessCodex})
	if err != nil {
		t.Fatalf("GetUsage huge int: %v", err)
	}
	if repHuge.InputTokens != math.MaxInt64 || repHuge.TotalTokens != math.MaxInt64 {
		t.Fatalf("expected 9223372036854775808 saturated to MaxInt64, got input=%d total=%d", repHuge.InputTokens, repHuge.TotalTokens)
	}

	// 3. 1e20 saturates to math.MaxInt64 (never negative).
	repExp, err := fx.svc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d, Harness: sse.HarnessAgy})
	if err != nil {
		t.Fatalf("GetUsage 1e20: %v", err)
	}
	if repExp.OutputTokens != math.MaxInt64 || repExp.TotalTokens != math.MaxInt64 {
		t.Fatalf("expected 1e20 saturated to MaxInt64, got output=%d total=%d", repExp.OutputTokens, repExp.TotalTokens)
	}
}

func TestBuildCLIResumeCommandCrossPlatform(t *testing.T) {
	safeID := "sess_123"
	gotSafe := session.BuildCLIResumeCommandForOS("darwin", string(sse.HarnessClaude), &safeID, false)
	if gotSafe == nil || *gotSafe != "claude --resume=sess_123" {
		t.Fatalf("unexpected safe POSIX resume command: %v", gotSafe)
	}
	gotSafeWin := session.BuildCLIResumeCommandForOS("windows", string(sse.HarnessClaude), &safeID, false)
	if gotSafeWin == nil || *gotSafeWin != "claude --resume=sess_123" {
		t.Fatalf("unexpected safe Windows resume command: %v", gotSafeWin)
	}
	spacedID := "sess 123"
	gotPOSIX := session.BuildCLIResumeCommandForOS("darwin", string(sse.HarnessClaude), &spacedID, false)
	if gotPOSIX == nil || *gotPOSIX != "claude --resume='sess 123'" {
		t.Fatalf("unexpected quoted POSIX resume command: %v", gotPOSIX)
	}
	gotWinCodex := session.BuildCLIResumeCommandForOS("windows", string(sse.HarnessCodex), &spacedID, false)
	if gotWinCodex == nil || *gotWinCodex != `codex resume -- "sess 123"` {
		t.Fatalf("unexpected Windows Codex resume command: %v", gotWinCodex)
	}
	gotWinClaude := session.BuildCLIResumeCommandForOS("windows", string(sse.HarnessClaude), &spacedID, false)
	if gotWinClaude == nil || *gotWinClaude != `claude --resume="sess 123"` {
		t.Fatalf("unexpected Windows Claude resume command: %v", gotWinClaude)
	}
	gotNative := session.BuildCLIResumeCommandForOS("windows", string(sse.HarnessNative), &safeID, false)
	if gotNative != nil {
		t.Fatalf("expected nil for native harness, got %v", *gotNative)
	}
	gotStale := session.BuildCLIResumeCommandForOS("darwin", string(sse.HarnessClaude), &safeID, true)
	if gotStale != nil {
		t.Fatalf("expected nil for stale harness ref, got %v", *gotStale)
	}

	// Windows MUST fail closed (return nil) for any harness_ref containing shell
	// metacharacters, trailing/embedded backslashes, tabs, or control bytes.
	dangerousWindowsRefs := []struct {
		name string
		ref  string
	}{
		{name: "double_quote_cmd_chain", ref: `sess" && calc.exe`},
		{name: "percent_env_expansion", ref: `sess%USERPROFILE%`},
		{name: "trailing_backslash", ref: `sess\`},
		{name: "embedded_backslash", ref: `dir\sess`},
		{name: "powershell_subexpr", ref: `sess$(calc)`},
		{name: "powershell_backtick", ref: "sess`calc"},
		{name: "ampersand", ref: `sess&calc`},
		{name: "pipe", ref: `sess|calc`},
		{name: "semicolon", ref: `sess;calc`},
		{name: "redirect_in", ref: `sess<in`},
		{name: "redirect_out", ref: `sess>out`},
		{name: "caret_escape", ref: `sess^calc`},
		{name: "delayed_expansion_bang", ref: `sess!PATH!`},
		{name: "open_paren", ref: `sess(1)`},
		{name: "close_paren", ref: `sess)1`},
		{name: "tab_char", ref: "sess\t123"},
		{name: "control_char", ref: "sess\x07bell"},
	}
	for _, tc := range dangerousWindowsRefs {
		t.Run("windows_reject_"+tc.name, func(t *testing.T) {
			ref := tc.ref
			for _, h := range []sse.HarnessID{sse.HarnessClaude, sse.HarnessCodex, sse.HarnessAgy} {
				if got := session.BuildCLIResumeCommandForOS("windows", string(h), &ref, false); got != nil {
					t.Fatalf("expected nil for Windows harness %s ref %q, got %q", h, ref, *got)
				}
			}
		})
	}
}

func TestVisualsHTMLTokenizerEdgeCases(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	visSvc := visuals.NewVisualScratchService(fx.tmpDir)
	scratchDir, err := visSvc.ScratchDirFor(sess.ID)
	if err != nil {
		t.Fatalf("ScratchDirFor: %v", err)
	}
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "a.png"), minimalValidPNG, 0o644); err != nil {
		t.Fatalf("write a.png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "b.png"), minimalValidPNG, 0o644); err != nil {
		t.Fatalf("write b.png: %v", err)
	}
	// Multi-line tag, unquoted src, single-quoted src, and remote URL (must not be hydrated).
	htmlDoc := "<html><body>" +
		"<img\n  alt=\"one\"\n  src='a.png' />" +
		"<img src=b.png>" +
		`<img src="https://example.com/remote.png">` +
		"</body></html>"
	if err := os.WriteFile(filepath.Join(scratchDir, "multi.html"), []byte(htmlDoc), 0o644); err != nil {
		t.Fatalf("write multi.html: %v", err)
	}

	resp, err := fx.svc.GetSessionVisual(ctx, sess.ID, "multi.html")
	if err != nil {
		t.Fatalf("GetSessionVisual multi.html: %v", err)
	}
	if !resp.HasLocalImages {
		t.Fatalf("expected HasLocalImages=true")
	}
	if len(resp.LocalImages) != 2 || !strings.HasPrefix(resp.LocalImages["a.png"], "data:image/png;base64,") || !strings.HasPrefix(resp.LocalImages["b.png"], "data:image/png;base64,") {
		t.Fatalf("expected both a.png and b.png hydrated in LocalImages, got %+v", resp.LocalImages)
	}
	if _, hasRemote := resp.LocalImages["https://example.com/remote.png"]; hasRemote {
		t.Fatalf("expected remote URL not hydrated in LocalImages")
	}
}

func TestUsageReportByModelAggregation(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	overrideModel := "claude-sonnet-4-6"
	sessOverride, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:         fx.botA,
		HarnessID:     harnessPtr(sse.HarnessClaude),
		ModelOverride: &overrideModel,
		Title:         "Model Override Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession override: %v", err)
	}
	sessExplicit, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botB,
		HarnessID: harnessPtr(sse.HarnessNative),
		Title:     "Explicit Model Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession explicit: %v", err)
	}

	nowISO := dal.FormatISO(time.Now().UTC())
	// 1. Explicit model field in usage_json (2 runs aggregated into one bucket).
	uKimi1 := `{"model":"kimi-code-cn/k3.1-pro","input_tokens":1000,"output_tokens":400,"cache_read_tokens":300,"cache_write_tokens":50}`
	uKimi2 := `{"model_id":"kimi-code-cn/k3.1-pro","input_tokens":500,"output_tokens":200,"cached_tokens":100}`
	// 2. Missing model in usage_json falls back to session.model_override ("claude-sonnet-4-6").
	uClaude := `{"input_tokens":800,"output_tokens":300,"cache_read_tokens":400,"cache_write_tokens":100}`
	// 3. Missing model in usage_json and session falls back to bot.default_model ("gpt-5.4").
	uFallback := `{"input_tokens":100,"output_tokens":50}`

	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, r := range []*model.Run{
			{
				ID: "run_bm_1", SessionID: sessExplicit.ID, BotID: fx.botB,
				HarnessID: string(sse.HarnessNative), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uKimi1, CostUSDEst: 0.04, CacheSavingsUSDEst: 0.005,
				StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
			{
				ID: "run_bm_2", SessionID: sessExplicit.ID, BotID: fx.botB,
				HarnessID: string(sse.HarnessNative), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uKimi2, CostUSDEst: 0.02, CacheSavingsUSDEst: 0.002,
				StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
			{
				ID: "run_bm_3", SessionID: sessOverride.ID, BotID: fx.botA,
				HarnessID: string(sse.HarnessClaude), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uClaude, CostUSDEst: 0.12, CacheSavingsUSDEst: 0.015,
				StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
			{
				ID: "run_bm_4", SessionID: sessExplicit.ID, BotID: fx.botB,
				HarnessID: string(sse.HarnessCodex), Status: string(scheduler.RunStatusCompleted),
				TriggerKind: "user", Priority: scheduler.PriorityInteractive,
				UsageJSON: &uFallback, CostUSDEst: 0.01,
				StartedAt: &nowISO, EndedAt: &nowISO, CreatedAt: nowISO,
			},
		} {
			if err := tx.Run.WithContext(ctx).Create(r); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed by_model runs: %v", err)
	}

	report, err := fx.svc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d})
	if err != nil {
		t.Fatalf("GetUsage: %v", err)
	}
	if len(report.ByModel) != 3 {
		t.Fatalf("expected 3 by_model buckets, got %d: %+v", len(report.ByModel), report.ByModel)
	}
	// Sorted descending by CostUSDEst: claude-sonnet-4-6 (0.12) > kimi-code-cn/k3.1-pro (0.06) > default (0.01).
	if report.ByModel[0].Model != "claude-sonnet-4-6" || report.ByModel[0].Harness != sse.HarnessClaude ||
		report.ByModel[0].RunCount != 1 || report.ByModel[0].InputTokens != 800 || report.ByModel[0].OutputTokens != 300 ||
		report.ByModel[0].CachedTokens != 500 || report.ByModel[0].CostUSDEst != 0.12 {
		t.Fatalf("unexpected top by_model bucket: %+v", report.ByModel[0])
	}
	if report.ByModel[1].Model != "kimi-code-cn/k3.1-pro" || report.ByModel[1].Harness != sse.HarnessNative ||
		report.ByModel[1].RunCount != 2 || report.ByModel[1].InputTokens != 1500 || report.ByModel[1].OutputTokens != 600 ||
		report.ByModel[1].CachedTokens != 450 || report.ByModel[1].CacheReadTokens != 400 ||
		report.ByModel[1].CacheWriteTokens != 50 || report.ByModel[1].CostUSDEst != 0.06 {
		t.Fatalf("unexpected second by_model bucket: %+v", report.ByModel[1])
	}
	if report.ByModel[2].Model != "gpt-5.4" || report.ByModel[2].Harness != sse.HarnessCodex ||
		report.ByModel[2].RunCount != 1 || report.ByModel[2].CostUSDEst != 0.01 {
		t.Fatalf("unexpected third by_model bucket: %+v", report.ByModel[2])
	}

	// Harness filter must scope by_model to that harness only.
	filtered, err := fx.svc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d, Harness: sse.HarnessNative})
	if err != nil {
		t.Fatalf("GetUsage filtered: %v", err)
	}
	if len(filtered.ByModel) != 1 || filtered.ByModel[0].Model != "kimi-code-cn/k3.1-pro" {
		t.Fatalf("expected 1 filtered by_model bucket, got %+v", filtered.ByModel)
	}
}
