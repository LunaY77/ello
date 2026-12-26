package orchestrate_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestAutomationObservabilityDeliveryReasonsSummaryRedactionAndLastRunAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	tmpRoot := t.TempDir()
	projID, wtID, connID := seedProjectWorktreeConnector(t, db, tmpRoot)
	bot := seedBotAndSession(t, db, "obs-bot", "native", &projID, &wtID)

	// Build a 4100-rune CJK + emoji + embedded secret string to verify both
	// SecretRedactor scrubbing and strict UTF-8 rune-boundary truncation.
	secretToken := "sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	longSummary := "中文摘要🚀 " + secretToken + " " + strings.Repeat("汉", 4200)

	var (
		nextOutcome  ports.AutomationExecutionOutcome
		nextExecErr  error
		nextPrecheck automation.PrecheckResult
		delivStub    = &stubDelivery{res: ports.AutomationDeliveryResult{Delivered: true}}
		syncSpawner  = func(_ context.Context, fn func()) { fn() }
	)

	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationWorkspaceRoot(tmpRoot),
		automation.WithAutomationSpawner(syncSpawner),
		automation.WithAutomationPrecheck(stubPrecheckRunner{fn: func(_ context.Context, _, _ string, _ time.Duration) automation.PrecheckResult {
			return nextPrecheck
		}}),
		automation.WithAutomationExecutor(stubExecutor{fn: func(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
			return nextOutcome, nextExecErr
		}}),
		automation.WithAutomationDelivery(delivStub),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// 1. No connector target + non-empty summary -> delivery_status=skipped, delivery_reason=no_target,
	//    redacted 4000-rune output_summary, 200-rune output_preview, and last_run_at == ended_at.
	autoNoTarget, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:           "Local Observability Automation",
		BotID:          bot.BotID,
		TriggerKind:    automation.TriggerManual,
		Prompt:         "Summarize status",
		DeliveryPolicy: automation.DeliveryOnNonEmpty,
	})
	if err != nil {
		t.Fatalf("CreateAutomation no_target: %v", err)
	}
	nextOutcome = ports.AutomationExecutionOutcome{Status: "completed", Summary: longSummary, IsAlert: false}
	trig, err := eng.TriggerAutomation(ctx, autoNoTarget.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || trig.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation no_target: trig=%+v err=%v", trig, err)
	}

	runsPage, err := eng.ListAutomationRuns(ctx, autoNoTarget.ID, automation.ListAutomationRunsOptions{Limit: 10})
	if err != nil || len(runsPage.Items) != 1 {
		t.Fatalf("ListAutomationRuns: page=%+v err=%v", runsPage, err)
	}
	listItem := runsPage.Items[0]
	if listItem.DeliveryStatus == nil || *listItem.DeliveryStatus != automation.DeliveryStatusSkipped {
		t.Fatalf("expected delivery_status=skipped, got %+v", listItem.DeliveryStatus)
	}
	if listItem.DeliveryReason == nil || *listItem.DeliveryReason != automation.DeliveryReasonNoTarget {
		t.Fatalf("expected delivery_reason=no_target, got %+v", listItem.DeliveryReason)
	}
	if listItem.OutputSummary != nil {
		t.Fatalf("ListAutomationRuns should omit full output_summary, got len=%d", len(*listItem.OutputSummary))
	}
	if listItem.OutputPreview == nil || !utf8.ValidString(*listItem.OutputPreview) {
		t.Fatalf("expected valid UTF-8 output_preview, got %v", listItem.OutputPreview)
	}
	if gotRunes := utf8.RuneCountInString(*listItem.OutputPreview); gotRunes != automation.MaxAutomationOutputPreviewRunes {
		t.Fatalf("output_preview rune count = %d, want %d", gotRunes, automation.MaxAutomationOutputPreviewRunes)
	}
	if strings.Contains(*listItem.OutputPreview, secretToken) {
		t.Fatalf("secret leaked in output_preview: %q", *listItem.OutputPreview)
	}

	detail, err := eng.GetAutomationRun(ctx, autoNoTarget.ID, *trig.AutomationRunID)
	if err != nil {
		t.Fatalf("GetAutomationRun: %v", err)
	}
	if detail.OutputSummary == nil || !utf8.ValidString(*detail.OutputSummary) {
		t.Fatalf("expected valid UTF-8 output_summary in detail, got %v", detail.OutputSummary)
	}
	if gotRunes := utf8.RuneCountInString(*detail.OutputSummary); gotRunes != automation.MaxAutomationOutputSummaryRunes {
		t.Fatalf("output_summary rune count = %d, want %d", gotRunes, automation.MaxAutomationOutputSummaryRunes)
	}
	if strings.Contains(*detail.OutputSummary, secretToken) {
		t.Fatalf("secret leaked in output_summary")
	}
	if detail.EndedAt == nil || *detail.EndedAt == "" {
		t.Fatalf("expected non-empty ended_at on completed run")
	}
	reloadedAuto, err := eng.GetAutomation(ctx, autoNoTarget.ID)
	if err != nil {
		t.Fatalf("GetAutomation: %v", err)
	}
	if reloadedAuto.LastRunAt == nil || *reloadedAuto.LastRunAt != *detail.EndedAt {
		t.Fatalf("automations.last_run_at = %v, want exact match with ended_at %q", reloadedAuto.LastRunAt, *detail.EndedAt)
	}

	// Cross-automation run lookup and missing run lookup both return 404 RESOURCE_NOT_FOUND.
	autoOther, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:        "Other Automation",
		BotID:       bot.BotID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Other",
	})
	if err != nil {
		t.Fatalf("CreateAutomation other: %v", err)
	}
	if _, err := eng.GetAutomationRun(ctx, autoOther.ID, *trig.AutomationRunID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("cross-automation GetAutomationRun expected 404, got %v", err)
	}
	if _, err := eng.GetAutomationRun(ctx, autoNoTarget.ID, "arun_does_not_exist"); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("missing GetAutomationRun expected 404, got %v", err)
	}

	// 2. Cover remaining 6 delivery_reason branches + successful sent (delivery_reason == nil).
	peer := "peer_obs"
	cases := []struct {
		name           string
		policy         automation.DeliveryPolicy
		precheckCmd    *string
		precheckRes    automation.PrecheckResult
		outcome        ports.AutomationExecutionOutcome
		execErr        error
		delivRes       ports.AutomationDeliveryResult
		wantStatus     automation.DeliveryStatus
		wantReason     *automation.DeliveryReason
		wantLastStatus automation.LastStatus
	}{
		{
			name:           "policy_never",
			policy:         automation.DeliveryNever,
			outcome:        ports.AutomationExecutionOutcome{Status: "completed", Summary: "ok"},
			wantStatus:     automation.DeliveryStatusSkipped,
			wantReason:     reasonPtr(automation.DeliveryReasonPolicyNever),
			wantLastStatus: automation.LastCompleted,
		},
		{
			name:           "empty_output",
			policy:         automation.DeliveryOnNonEmpty,
			outcome:        ports.AutomationExecutionOutcome{Status: "completed", Summary: "   "},
			wantStatus:     automation.DeliveryStatusSkipped,
			wantReason:     reasonPtr(automation.DeliveryReasonEmptyOutput),
			wantLastStatus: automation.LastCompleted,
		},
		{
			name:           "not_alert",
			policy:         automation.DeliveryOnAlert,
			outcome:        ports.AutomationExecutionOutcome{Status: "completed", Summary: "all good", IsAlert: false},
			wantStatus:     automation.DeliveryStatusSkipped,
			wantReason:     reasonPtr(automation.DeliveryReasonNotAlert),
			wantLastStatus: automation.LastCompleted,
		},
		{
			name:           "precheck_skipped",
			policy:         automation.DeliveryAlways,
			precheckCmd:    strPtr("git status"),
			precheckRes:    automation.PrecheckResult{ExitCode: 1, Output: "clean", DurationMS: 3},
			wantStatus:     automation.DeliveryStatusSkipped,
			wantReason:     reasonPtr(automation.DeliveryReasonPrecheckSkipped),
			wantLastStatus: automation.LastSkippedPrecheck,
		},
		{
			name:           "run_failed",
			policy:         automation.DeliveryAlways,
			execErr:        errors.New("boom"),
			wantStatus:     automation.DeliveryStatusSkipped,
			wantReason:     reasonPtr(automation.DeliveryReasonRunFailed),
			wantLastStatus: automation.LastFailed,
		},
		{
			name:           "delivery_error",
			policy:         automation.DeliveryAlways,
			outcome:        ports.AutomationExecutionOutcome{Status: "completed", Summary: "deliver me"},
			delivRes:       ports.AutomationDeliveryResult{Delivered: false, ErrorMessage: strPtr("gateway timeout")},
			wantStatus:     automation.DeliveryStatusFailed,
			wantReason:     reasonPtr(automation.DeliveryReasonDeliveryError),
			wantLastStatus: automation.LastCompleted,
		},
		{
			name:           "sent_has_nil_reason",
			policy:         automation.DeliveryAlways,
			outcome:        ports.AutomationExecutionOutcome{Status: "completed", Summary: "sent ok"},
			delivRes:       ports.AutomationDeliveryResult{Delivered: true},
			wantStatus:     automation.DeliveryStatusSent,
			wantReason:     nil,
			wantLastStatus: automation.LastCompleted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nextPrecheck = tc.precheckRes
			nextOutcome = tc.outcome
			nextExecErr = tc.execErr
			delivStub.res = tc.delivRes

			autoView, cErr := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
				Name:              "Case " + tc.name,
				BotID:             bot.BotID,
				TriggerKind:       automation.TriggerManual,
				PrecheckCmd:       tc.precheckCmd,
				Prompt:            "Run check",
				DeliveryPolicy:    tc.policy,
				TargetConnectorID: &connID,
				TargetPeerID:      &peer,
			})
			if cErr != nil {
				t.Fatalf("CreateAutomation(%s): %v", tc.name, cErr)
			}
			tr, tErr := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
			if tErr != nil || tr.AutomationRunID == nil {
				t.Fatalf("TriggerAutomation(%s): tr=%+v err=%v", tc.name, tr, tErr)
			}
			runView, gErr := eng.GetAutomationRun(ctx, autoView.ID, *tr.AutomationRunID)
			if gErr != nil {
				t.Fatalf("GetAutomationRun(%s): %v", tc.name, gErr)
			}
			if runView.DeliveryStatus == nil || *runView.DeliveryStatus != tc.wantStatus {
				t.Fatalf("delivery_status = %v, want %q", runView.DeliveryStatus, tc.wantStatus)
			}
			if tc.wantReason == nil {
				if runView.DeliveryReason != nil {
					t.Fatalf("expected nil delivery_reason for sent delivery, got %q", *runView.DeliveryReason)
				}
			} else if runView.DeliveryReason == nil || *runView.DeliveryReason != *tc.wantReason {
				t.Fatalf("delivery_reason = %v, want %q", runView.DeliveryReason, *tc.wantReason)
			}
			gotAuto, wErr := eng.GetAutomation(ctx, autoView.ID)
			if wErr != nil {
				t.Fatalf("GetAutomation(%s): %v", tc.name, wErr)
			}
			if gotAuto.LastStatus != tc.wantLastStatus {
				t.Fatalf("last_status = %q, want %q", gotAuto.LastStatus, tc.wantLastStatus)
			}
			if gotAuto.LastRunAt == nil || runView.EndedAt == nil || *gotAuto.LastRunAt != *runView.EndedAt {
				t.Fatalf("last_run_at (%v) must match ended_at (%v)", gotAuto.LastRunAt, runView.EndedAt)
			}
		})
	}
}

func TestAutomationValidationEnumHintsHonestGuardrailAndConstraints(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	botAgy := seedBotAndSession(t, db, "agy-bot", "agy", nil, nil)
	botClaude := seedBotAndSession(t, db, "claude-api-bot", "claude", nil, nil)

	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationAuthResolver(stubAuthResolver{
			modes: map[string]ports.AuthMode{
				"claude": ports.AuthModeAPIKey,
				"codex":  ports.AuthModeEnterpriseADC,
				"agy":    ports.AuthModeSubscription,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// 1. 422 validation errors list all legal enum values.
	_, err = eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:        "Bad Trigger",
		BotID:       botAgy.BotID,
		TriggerKind: automation.TriggerKind("hourly"),
		Prompt:      "ping",
	})
	if !errors.Is(err, errno.WorkflowValidationError) || !strings.Contains(err.Error(), "cron|interval|event|manual") {
		t.Fatalf("expected trigger_kind enum hint, got %v", err)
	}

	_, err = eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:          "Bad Overlap",
		BotID:         botAgy.BotID,
		TriggerKind:   automation.TriggerManual,
		OverlapPolicy: automation.OverlapPolicy("burst"),
		Prompt:        "ping",
	})
	if !errors.Is(err, errno.WorkflowValidationError) || !strings.Contains(err.Error(), "skip|queue|parallel") {
		t.Fatalf("expected overlap_policy enum hint, got %v", err)
	}

	_, err = eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:           "Bad Delivery",
		BotID:          botAgy.BotID,
		TriggerKind:    automation.TriggerManual,
		DeliveryPolicy: automation.DeliveryPolicy("sometimes"),
		Prompt:         "ping",
	})
	if !errors.Is(err, errno.WorkflowValidationError) || !strings.Contains(err.Error(), "always|on_non_empty|on_alert|never") {
		t.Fatalf("expected delivery_policy enum hint, got %v", err)
	}

	// 2. Honest Ello guardrail wording on agy subscription (<900s cron and parallel overlap).
	_, err = eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:         "Fast AGY",
		BotID:        botAgy.BotID,
		TriggerKind:  automation.TriggerCron,
		ScheduleExpr: strPtr("*/5 * * * *"),
		Prompt:       "ping",
	})
	if !errors.Is(err, errno.WorkflowCLIComplianceViolation) {
		t.Fatalf("expected WorkflowCLIComplianceViolation, got %v", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "Personal-subscription CLI harness") {
		t.Fatalf("guardrail message must not blame upstream harness: %s", msg)
	}
	for _, want := range []string{"Ello automation safety guardrail", "900s (15m)", "native", "ello automation run <id>"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("guardrail message missing %q: %s", want, msg)
		}
	}

	// 3. Claude with verified api_key is allowed to run 5m interval + parallel overlap.
	if _, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:          "Fast Claude API Key",
		BotID:         botClaude.BotID,
		TriggerKind:   automation.TriggerInterval,
		ScheduleExpr:  strPtr("5m"),
		OverlapPolicy: automation.OverlapParallel,
		Prompt:        "ping",
	}); err != nil {
		t.Fatalf("expected claude api_key 5m parallel automation allowed, got %v", err)
	}

	// 4. GetAutomationConstraints reports real auth_mode and active guardrail state.
	allConstraints, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{})
	if err != nil {
		t.Fatalf("GetAutomationConstraints(all): %v", err)
	}
	if allConstraints.CLIMinCadenceSeconds != 900 || len(allConstraints.Harnesses) != 4 {
		t.Fatalf("unexpected all constraints: %+v", allConstraints)
	}
	byHarness := make(map[string]automation.HarnessConstraintView, 4)
	for _, h := range allConstraints.Harnesses {
		byHarness[h.HarnessID] = h
	}
	if byHarness["native"].AuthMode != "api_key" || byHarness["native"].SubscriptionGuardrailActive || byHarness["native"].MinIntervalSeconds != 1 {
		t.Fatalf("unexpected native constraint: %+v", byHarness["native"])
	}
	if byHarness["claude"].AuthMode != "api_key" || byHarness["claude"].SubscriptionGuardrailActive {
		t.Fatalf("unexpected claude api_key constraint: %+v", byHarness["claude"])
	}
	if byHarness["codex"].AuthMode != "enterprise_adc" || byHarness["codex"].SubscriptionGuardrailActive {
		t.Fatalf("unexpected codex enterprise_adc constraint: %+v", byHarness["codex"])
	}
	if byHarness["agy"].AuthMode != "personal_subscription" || !byHarness["agy"].SubscriptionGuardrailActive || byHarness["agy"].MinIntervalSeconds != 900 {
		t.Fatalf("unexpected agy subscription constraint: %+v", byHarness["agy"])
	}

	// Filter by bot_id, matching bot_id + harness_id, standalone harness_id, and conflicting pair.
	botConstraints, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{BotID: &botAgy.BotID})
	if err != nil {
		t.Fatalf("GetAutomationConstraints(bot_id): %v", err)
	}
	if botConstraints.ResolvedHarnessID == nil || *botConstraints.ResolvedHarnessID != "agy" || len(botConstraints.Harnesses) != 1 {
		t.Fatalf("unexpected bot-filtered constraints: %+v", botConstraints)
	}

	matchHarness := "agy"
	bothMatch, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{BotID: &botAgy.BotID, HarnessID: &matchHarness})
	if err != nil {
		t.Fatalf("GetAutomationConstraints(matching bot_id+harness_id): %v", err)
	}
	if bothMatch.ResolvedHarnessID == nil || *bothMatch.ResolvedHarnessID != "agy" || len(bothMatch.Harnesses) != 1 || bothMatch.Harnesses[0].HarnessID != "agy" {
		t.Fatalf("unexpected matching bot_id+harness_id constraints: %+v", bothMatch)
	}

	conflictHarness := "claude"
	if _, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{BotID: &botAgy.BotID, HarnessID: &conflictHarness}); !errors.Is(err, errno.WorkflowValidationError) {
		t.Fatalf("expected 422 conflict for mismatched bot_id + harness_id, got %v", err)
	}

	onlyClaude, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{HarnessID: &conflictHarness})
	if err != nil {
		t.Fatalf("GetAutomationConstraints(harness_id=claude): %v", err)
	}
	if onlyClaude.ResolvedHarnessID == nil || *onlyClaude.ResolvedHarnessID != "claude" || len(onlyClaude.Harnesses) != 1 || onlyClaude.Harnesses[0].HarnessID != "claude" {
		t.Fatalf("expected resolved_harness_id=claude matching harnesses list, got %+v", onlyClaude)
	}

	// Invalid harness_id -> 422, missing bot_id -> 404.
	badHarness := "unknown_engine"
	if _, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{HarnessID: &badHarness}); !errors.Is(err, errno.WorkflowValidationError) {
		t.Fatalf("expected 422 for invalid harness_id, got %v", err)
	}
	missingBot := "bot_missing_123"
	if _, err := eng.GetAutomationConstraints(ctx, automation.GetConstraintsOptions{BotID: &missingBot}); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected 404 for missing bot_id, got %v", err)
	}
}

func TestAutomationSummaryAndPreviewPreserveRedactedPlaceholderAcrossBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	bot := seedBotAndSession(t, db, "boundary-bot", "native", nil, nil)

	secret1 := "sk-ant-api03-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	secret2 := "sk-ant-api03-CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	// Place secret1 after a space so its "[REDACTED]" (10 runes) starts at rune
	// 196 and straddles the 200-rune output_preview boundary (196..206).
	// Place secret2 after a space so its "[REDACTED]" (10 runes) starts at rune
	// 3995 and straddles the 4000-rune output_summary boundary (3995..4005).
	prefix1 := strings.Repeat("a", 195) + " "
	middleLen := 3995 - (196 + len("[REDACTED]"))
	middle := " " + strings.Repeat("汉", middleLen-2) + " "
	summaryInput := prefix1 + secret1 + middle + secret2 + " TAIL_AFTER_4000"

	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }),
		automation.WithAutomationExecutor(stubExecutor{fn: func(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
			return ports.AutomationExecutionOutcome{Status: "completed", Summary: summaryInput}, nil
		}}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	autoView, err := eng.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:        "Redaction Boundary Automation",
		BotID:       bot.BotID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "check redaction boundaries",
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}
	trig, err := eng.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || trig.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation: trig=%+v err=%v", trig, err)
	}

	detail, err := eng.GetAutomationRun(ctx, autoView.ID, *trig.AutomationRunID)
	if err != nil {
		t.Fatalf("GetAutomationRun: %v", err)
	}
	if detail.OutputPreview == nil || detail.OutputSummary == nil {
		t.Fatalf("expected non-nil output_preview and output_summary, got %+v", detail)
	}
	// Preview must back up before rune 196 so "[REDACTED]" is never sliced into "[RED".
	if *detail.OutputPreview != prefix1 {
		t.Fatalf("output_preview sliced [REDACTED] or mismatched: len=%d tail=%q",
			utf8.RuneCountInString(*detail.OutputPreview), (*detail.OutputPreview)[max(0, len(*detail.OutputPreview)-16):])
	}
	// Summary must back up before rune 3995 so second "[REDACTED]" is never sliced into "[REDA",
	// while preserving the first intact "[REDACTED]" at rune 196.
	wantSummary := prefix1 + "[REDACTED]" + middle
	if *detail.OutputSummary != wantSummary {
		t.Fatalf("output_summary sliced [REDACTED] or mismatched: gotRunes=%d wantRunes=%d",
			utf8.RuneCountInString(*detail.OutputSummary), utf8.RuneCountInString(wantSummary))
	}
	if strings.Contains(*detail.OutputSummary, secret1) || strings.Contains(*detail.OutputSummary, secret2) {
		t.Fatal("raw secret leaked into output_summary")
	}
}

func reasonPtr(r automation.DeliveryReason) *automation.DeliveryReason {
	return &r
}
