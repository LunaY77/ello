package automation

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubPrecheckRunner struct {
	res PrecheckResult
}

func (s stubPrecheckRunner) Run(_ context.Context, _, _ string, _ time.Duration) PrecheckResult {
	return s.res
}

type countingExecPort struct {
	calls   atomic.Int32
	summary string
	status  string
}

func (c *countingExecPort) Execute(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
	c.calls.Add(1)
	status := c.status
	if status == "" {
		status = "completed"
	}
	return ports.AutomationExecutionOutcome{
		Status:  status,
		Summary: c.summary,
	}, nil
}

type stubAuthResolver struct {
	modes map[string]ports.AuthMode
}

func (s stubAuthResolver) ResolveAuthMode(_ context.Context, harnessID string) (ports.AuthMode, error) {
	if m, ok := s.modes[strings.ToLower(strings.TrimSpace(harnessID))]; ok {
		return m, nil
	}
	return ports.AuthModeUnknown, nil
}

func TestPrecheckEmptyStdoutZeroTokenSkipAndOptOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "precheck-bot", NameKey: "precheck-bot",
		DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	execPort := &countingExecPort{summary: "\u200b\u200c\ufeff实际执行摘要\u200b完成"}
	eng, err := NewAutomationEngine(
		db,
		WithAutomationWorkspaceRoot(t.TempDir()),
		WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }),
		WithAutomationPrecheck(stubPrecheckRunner{res: PrecheckResult{ExitCode: 0, Stdout: "  \n\t ", Output: "  \n\t "}}),
		WithAutomationExecutor(execPort),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	precheckCmd := "git status --porcelain"
	// 1. Default skip_on_empty_stdout=true skips in <50ms with zero executor calls.
	autoDefault, err := eng.CreateAutomation(ctx, CreateAutomationInput{
		Name:        "Clean Repo Check",
		BotID:       botID,
		TriggerKind: TriggerManual,
		PrecheckCmd: &precheckCmd,
		Prompt:      "Report dirty files",
	})
	if err != nil {
		t.Fatalf("CreateAutomation default: %v", err)
	}
	if !autoDefault.SkipOnEmptyStdout {
		t.Fatalf("expected default skip_on_empty_stdout=true")
	}

	start := time.Now()
	trig, err := eng.TriggerAutomation(ctx, autoDefault.ID, TriggerAutomationInput{Source: ports.AutomationSourceManual})
	elapsed := time.Since(start)
	if err != nil || trig.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation default: %+v err=%v", trig, err)
	}
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("expected empty-stdout precheck skip <50ms, took %s", elapsed)
	}
	if execPort.calls.Load() != 0 {
		t.Fatalf("expected 0 LLM executor calls on empty stdout skip, got %d", execPort.calls.Load())
	}
	runView, err := eng.GetAutomationRun(ctx, autoDefault.ID, *trig.AutomationRunID)
	if err != nil {
		t.Fatalf("GetAutomationRun: %v", err)
	}
	if runView.Status != RunSkippedPrecheck || runView.DeliveryReason == nil || *runView.DeliveryReason != DeliveryReasonPrecheckSkipped {
		t.Fatalf("expected skipped_precheck/precheck_skipped, got status=%q reason=%v", runView.Status, runView.DeliveryReason)
	}

	// 2. Explicit skip_on_empty_stdout=false executes on exit 0 even when stdout is empty,
	//    and output_summary strips leading/embedded \u200b invisible format runes.
	skipFalse := false
	autoOptOut, err := eng.CreateAutomation(ctx, CreateAutomationInput{
		Name:              "ExitCode Only Check",
		BotID:             botID,
		TriggerKind:       TriggerManual,
		PrecheckCmd:       &precheckCmd,
		SkipOnEmptyStdout: &skipFalse,
		Prompt:            "Run anyway",
	})
	if err != nil {
		t.Fatalf("CreateAutomation opt-out: %v", err)
	}
	if autoOptOut.SkipOnEmptyStdout {
		t.Fatalf("expected skip_on_empty_stdout=false")
	}
	trig2, err := eng.TriggerAutomation(ctx, autoOptOut.ID, TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || trig2.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation opt-out: %+v err=%v", trig2, err)
	}
	if execPort.calls.Load() != 1 {
		t.Fatalf("expected 1 executor call when skip_on_empty_stdout=false, got %d", execPort.calls.Load())
	}
	runView2, err := eng.GetAutomationRun(ctx, autoOptOut.ID, *trig2.AutomationRunID)
	if err != nil {
		t.Fatalf("GetAutomationRun opt-out: %v", err)
	}
	if runView2.OutputSummary == nil || *runView2.OutputSummary != "实际执行摘要完成" {
		t.Fatalf("expected stripped summary %q, got %v", "实际执行摘要完成", runView2.OutputSummary)
	}
}

func TestAutomationConstraintsTopLevelProjectionAnd422Hint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	claudeBot := constants.MustNewPrefixedID(constants.PrefixBot)
	agyBot := constants.MustNewPrefixedID(constants.PrefixBot)
	for _, b := range []*model.Bot{
		{ID: claudeBot, Name: "claude-api-bot", NameKey: "claude-api-bot", DefaultHarnessID: "claude", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: agyBot, Name: "agy-sub-bot", NameKey: "agy-sub-bot", DefaultHarnessID: "agy", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(b); err != nil {
			t.Fatalf("seed bot %s: %v", b.Name, err)
		}
	}

	eng, err := NewAutomationEngine(
		db,
		WithAutomationAuthResolver(stubAuthResolver{
			modes: map[string]ports.AuthMode{
				"claude": ports.AuthModeAPIKey,
				"agy":    ports.AuthModeSubscription,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// 1. Claude (api_key): top-level cadence must align with harnesses[0] (1s, parallel allowed).
	claudeC, err := eng.GetAutomationConstraints(ctx, GetConstraintsOptions{BotID: &claudeBot})
	if err != nil {
		t.Fatalf("GetAutomationConstraints claude: %v", err)
	}
	if claudeC.CLIMinCadenceSeconds != 1 || claudeC.MinIntervalSeconds == nil || *claudeC.MinIntervalSeconds != 1 {
		t.Fatalf("claude top-level cadence mismatch: cli_min=%d min_interval=%v", claudeC.CLIMinCadenceSeconds, claudeC.MinIntervalSeconds)
	}
	if claudeC.ConcurrencyPolicy == nil || *claudeC.ConcurrencyPolicy != "skip|queue|parallel" {
		t.Fatalf("claude concurrency_policy = %v, want skip|queue|parallel", claudeC.ConcurrencyPolicy)
	}

	// 2. AGY (personal_subscription): top-level cadence must align with harnesses[0] (900s, parallel forbidden).
	agyC, err := eng.GetAutomationConstraints(ctx, GetConstraintsOptions{BotID: &agyBot})
	if err != nil {
		t.Fatalf("GetAutomationConstraints agy: %v", err)
	}
	if agyC.CLIMinCadenceSeconds != 900 || agyC.MinIntervalSeconds == nil || *agyC.MinIntervalSeconds != 900 {
		t.Fatalf("agy top-level cadence mismatch: cli_min=%d min_interval=%v", agyC.CLIMinCadenceSeconds, agyC.MinIntervalSeconds)
	}
	for _, pol := range agyC.AllowedOverlapPolicies {
		if pol == string(OverlapParallel) {
			t.Fatalf("agy subscription must NOT expose parallel in top-level allowed_overlap_policies: %+v", agyC.AllowedOverlapPolicies)
		}
	}
	if agyC.ConcurrencyPolicy == nil || *agyC.ConcurrencyPolicy != "skip|queue" {
		t.Fatalf("agy concurrency_policy = %v, want skip|queue", agyC.ConcurrencyPolicy)
	}

	// 3. 422 validation error promotes details.usage_hint to top-level RFC 9457 hint.
	sched60 := "60s"
	_, err = eng.CreateAutomation(ctx, CreateAutomationInput{
		Name:          "Illegal Parallel AGY",
		BotID:         agyBot,
		TriggerKind:   TriggerInterval,
		ScheduleExpr:  &sched60,
		OverlapPolicy: OverlapParallel,
		Prompt:        "test",
	})
	if err == nil {
		t.Fatalf("expected 422 error for agy parallel/60s")
	}
	appErr, ok := errno.AsError(err)
	if !ok {
		t.Fatalf("expected *errno.Error, got %T", err)
	}
	pd := appErr.ToProblemDetail("/v1/automations", "req_test", "")
	if pd.Hint == "" {
		t.Fatalf("expected top-level RFC 9457 hint populated on 422 automation validation error: %+v", pd)
	}

	// 4. Chinese failure titles helper check.
	if got := formatAutomationFailTitle("每日巡检"); got != "自动化执行异常：每日巡检" {
		t.Fatalf("formatAutomationFailTitle = %q", got)
	}
	if got := formatOnceWaitFailTitle("等待 CI"); got != "等待任务执行异常：等待 CI" {
		t.Fatalf("formatOnceWaitFailTitle = %q", got)
	}
}
