package orchestrate_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestWorkflowObservabilityDeliveryReasonsSummaryRedactionAndLastRunAt(t *testing.T) {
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
		nextOutcome  ports.WorkflowExecutionOutcome
		nextExecErr  error
		nextPrecheck workflow.PrecheckResult
		delivStub    = &stubDelivery{res: ports.WorkflowDeliveryResult{Delivered: true}}
		syncSpawner  = func(_ context.Context, fn func()) { fn() }
	)

	eng, err := workflow.NewWorkflowEngine(
		db,
		workflow.WithWorkflowWorkspaceRoot(tmpRoot),
		workflow.WithWorkflowSpawner(syncSpawner),
		workflow.WithWorkflowPrecheck(stubPrecheckRunner{fn: func(_ context.Context, _, _ string, _ time.Duration) workflow.PrecheckResult {
			return nextPrecheck
		}}),
		workflow.WithWorkflowExecutor(stubExecutor{fn: func(_ context.Context, _ ports.WorkflowExecutionRequest) (ports.WorkflowExecutionOutcome, error) {
			return nextOutcome, nextExecErr
		}}),
		workflow.WithWorkflowDelivery(delivStub),
	)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()

	// 1. No connector target + non-empty summary -> delivery_status=skipped, delivery_reason=no_target,
	//    redacted 4000-rune output_summary, 200-rune output_preview, and last_run_at == ended_at.
	wfNoTarget, err := eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:           "Local Observability WF",
		BotID:          bot.BotID,
		TriggerKind:    workflow.WorkflowTriggerManual,
		Prompt:         "Summarize status",
		DeliveryPolicy: workflow.WorkflowDeliveryOnNonEmpty,
	})
	if err != nil {
		t.Fatalf("CreateWorkflow no_target: %v", err)
	}
	nextOutcome = ports.WorkflowExecutionOutcome{Status: "completed", Summary: longSummary, IsAlert: false}
	trig, err := eng.TriggerWorkflow(ctx, wfNoTarget.ID, workflow.TriggerWorkflowInput{Source: ports.WorkflowSourceManual})
	if err != nil || trig.WorkflowRunID == nil {
		t.Fatalf("TriggerWorkflow no_target: trig=%+v err=%v", trig, err)
	}

	runsPage, err := eng.ListWorkflowRuns(ctx, wfNoTarget.ID, workflow.ListWorkflowRunsOptions{Limit: 10})
	if err != nil || len(runsPage.Items) != 1 {
		t.Fatalf("ListWorkflowRuns: page=%+v err=%v", runsPage, err)
	}
	listItem := runsPage.Items[0]
	if listItem.DeliveryStatus == nil || *listItem.DeliveryStatus != workflow.WorkflowDeliveryStatusSkipped {
		t.Fatalf("expected delivery_status=skipped, got %+v", listItem.DeliveryStatus)
	}
	if listItem.DeliveryReason == nil || *listItem.DeliveryReason != workflow.DeliveryReasonNoTarget {
		t.Fatalf("expected delivery_reason=no_target, got %+v", listItem.DeliveryReason)
	}
	if listItem.OutputSummary != nil {
		t.Fatalf("ListWorkflowRuns should omit full output_summary, got len=%d", len(*listItem.OutputSummary))
	}
	if listItem.OutputPreview == nil || !utf8.ValidString(*listItem.OutputPreview) {
		t.Fatalf("expected valid UTF-8 output_preview, got %v", listItem.OutputPreview)
	}
	if gotRunes := utf8.RuneCountInString(*listItem.OutputPreview); gotRunes != workflow.MaxWorkflowOutputPreviewRunes {
		t.Fatalf("output_preview rune count = %d, want %d", gotRunes, workflow.MaxWorkflowOutputPreviewRunes)
	}
	if strings.Contains(*listItem.OutputPreview, secretToken) {
		t.Fatalf("secret leaked in output_preview: %q", *listItem.OutputPreview)
	}

	detail, err := eng.GetWorkflowRun(ctx, wfNoTarget.ID, *trig.WorkflowRunID)
	if err != nil {
		t.Fatalf("GetWorkflowRun: %v", err)
	}
	if detail.OutputSummary == nil || !utf8.ValidString(*detail.OutputSummary) {
		t.Fatalf("expected valid UTF-8 output_summary in detail, got %v", detail.OutputSummary)
	}
	if gotRunes := utf8.RuneCountInString(*detail.OutputSummary); gotRunes != workflow.MaxWorkflowOutputSummaryRunes {
		t.Fatalf("output_summary rune count = %d, want %d", gotRunes, workflow.MaxWorkflowOutputSummaryRunes)
	}
	if strings.Contains(*detail.OutputSummary, secretToken) {
		t.Fatalf("secret leaked in output_summary")
	}
	if detail.EndedAt == nil || *detail.EndedAt == "" {
		t.Fatalf("expected non-empty ended_at on completed run")
	}
	reloadedWF, err := eng.GetWorkflow(ctx, wfNoTarget.ID)
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}
	if reloadedWF.LastRunAt == nil || *reloadedWF.LastRunAt != *detail.EndedAt {
		t.Fatalf("workflows.last_run_at = %v, want exact match with ended_at %q", reloadedWF.LastRunAt, *detail.EndedAt)
	}

	// Cross-workflow run lookup and missing run lookup both return 404 RESOURCE_NOT_FOUND.
	wfOther, err := eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:        "Other WF",
		BotID:       bot.BotID,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Other",
	})
	if err != nil {
		t.Fatalf("CreateWorkflow other: %v", err)
	}
	if _, err := eng.GetWorkflowRun(ctx, wfOther.ID, *trig.WorkflowRunID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("cross-workflow GetWorkflowRun expected 404, got %v", err)
	}
	if _, err := eng.GetWorkflowRun(ctx, wfNoTarget.ID, "wfr_does_not_exist"); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("missing GetWorkflowRun expected 404, got %v", err)
	}

	// 2. Cover remaining 6 delivery_reason branches + successful sent (delivery_reason == nil).
	peer := "peer_obs"
	cases := []struct {
		name           string
		policy         workflow.DeliveryPolicy
		precheckCmd    *string
		precheckRes    workflow.PrecheckResult
		outcome        ports.WorkflowExecutionOutcome
		execErr        error
		delivRes       ports.WorkflowDeliveryResult
		wantStatus     workflow.DeliveryStatus
		wantReason     *workflow.DeliveryReason
		wantLastStatus workflow.LastStatus
	}{
		{
			name:           "policy_never",
			policy:         workflow.WorkflowDeliveryNever,
			outcome:        ports.WorkflowExecutionOutcome{Status: "completed", Summary: "ok"},
			wantStatus:     workflow.WorkflowDeliveryStatusSkipped,
			wantReason:     reasonPtr(workflow.DeliveryReasonPolicyNever),
			wantLastStatus: workflow.WorkflowLastCompleted,
		},
		{
			name:           "empty_output",
			policy:         workflow.WorkflowDeliveryOnNonEmpty,
			outcome:        ports.WorkflowExecutionOutcome{Status: "completed", Summary: "   "},
			wantStatus:     workflow.WorkflowDeliveryStatusSkipped,
			wantReason:     reasonPtr(workflow.DeliveryReasonEmptyOutput),
			wantLastStatus: workflow.WorkflowLastCompleted,
		},
		{
			name:           "not_alert",
			policy:         workflow.WorkflowDeliveryOnAlert,
			outcome:        ports.WorkflowExecutionOutcome{Status: "completed", Summary: "all good", IsAlert: false},
			wantStatus:     workflow.WorkflowDeliveryStatusSkipped,
			wantReason:     reasonPtr(workflow.DeliveryReasonNotAlert),
			wantLastStatus: workflow.WorkflowLastCompleted,
		},
		{
			name:           "precheck_skipped",
			policy:         workflow.WorkflowDeliveryAlways,
			precheckCmd:    strPtr("git status"),
			precheckRes:    workflow.PrecheckResult{ExitCode: 1, Output: "clean", DurationMS: 3},
			wantStatus:     workflow.WorkflowDeliveryStatusSkipped,
			wantReason:     reasonPtr(workflow.DeliveryReasonPrecheckSkipped),
			wantLastStatus: workflow.WorkflowLastSkippedPrecheck,
		},
		{
			name:           "run_failed",
			policy:         workflow.WorkflowDeliveryAlways,
			execErr:        errors.New("boom"),
			wantStatus:     workflow.WorkflowDeliveryStatusSkipped,
			wantReason:     reasonPtr(workflow.DeliveryReasonRunFailed),
			wantLastStatus: workflow.WorkflowLastFailed,
		},
		{
			name:           "delivery_error",
			policy:         workflow.WorkflowDeliveryAlways,
			outcome:        ports.WorkflowExecutionOutcome{Status: "completed", Summary: "deliver me"},
			delivRes:       ports.WorkflowDeliveryResult{Delivered: false, ErrorMessage: strPtr("gateway timeout")},
			wantStatus:     workflow.WorkflowDeliveryStatusFailed,
			wantReason:     reasonPtr(workflow.DeliveryReasonDeliveryError),
			wantLastStatus: workflow.WorkflowLastCompleted,
		},
		{
			name:           "sent_has_nil_reason",
			policy:         workflow.WorkflowDeliveryAlways,
			outcome:        ports.WorkflowExecutionOutcome{Status: "completed", Summary: "sent ok"},
			delivRes:       ports.WorkflowDeliveryResult{Delivered: true},
			wantStatus:     workflow.WorkflowDeliveryStatusSent,
			wantReason:     nil,
			wantLastStatus: workflow.WorkflowLastCompleted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nextPrecheck = tc.precheckRes
			nextOutcome = tc.outcome
			nextExecErr = tc.execErr
			delivStub.res = tc.delivRes

			wf, cErr := eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
				Name:              "Case " + tc.name,
				BotID:             bot.BotID,
				TriggerKind:       workflow.WorkflowTriggerManual,
				PrecheckCmd:       tc.precheckCmd,
				Prompt:            "Run check",
				DeliveryPolicy:    tc.policy,
				TargetConnectorID: &connID,
				TargetPeerID:      &peer,
			})
			if cErr != nil {
				t.Fatalf("CreateWorkflow(%s): %v", tc.name, cErr)
			}
			tr, tErr := eng.TriggerWorkflow(ctx, wf.ID, workflow.TriggerWorkflowInput{Source: ports.WorkflowSourceManual})
			if tErr != nil || tr.WorkflowRunID == nil {
				t.Fatalf("TriggerWorkflow(%s): tr=%+v err=%v", tc.name, tr, tErr)
			}
			runView, gErr := eng.GetWorkflowRun(ctx, wf.ID, *tr.WorkflowRunID)
			if gErr != nil {
				t.Fatalf("GetWorkflowRun(%s): %v", tc.name, gErr)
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
			wfView, wErr := eng.GetWorkflow(ctx, wf.ID)
			if wErr != nil {
				t.Fatalf("GetWorkflow(%s): %v", tc.name, wErr)
			}
			if wfView.LastStatus != tc.wantLastStatus {
				t.Fatalf("last_status = %q, want %q", wfView.LastStatus, tc.wantLastStatus)
			}
			if wfView.LastRunAt == nil || runView.EndedAt == nil || *wfView.LastRunAt != *runView.EndedAt {
				t.Fatalf("last_run_at (%v) must match ended_at (%v)", wfView.LastRunAt, runView.EndedAt)
			}
		})
	}
}

func TestWorkflowValidationEnumHintsHonestGuardrailAndConstraints(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	botAgy := seedBotAndSession(t, db, "agy-bot", "agy", nil, nil)
	botClaude := seedBotAndSession(t, db, "claude-api-bot", "claude", nil, nil)

	eng, err := workflow.NewWorkflowEngine(
		db,
		workflow.WithWorkflowAuthResolver(stubAuthResolver{
			modes: map[string]ports.AuthMode{
				"claude": ports.AuthModeAPIKey,
				"codex":  ports.AuthModeEnterpriseADC,
				"agy":    ports.AuthModeSubscription,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()

	// 1. 422 validation errors list all legal enum values.
	_, err = eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:        "Bad Trigger",
		BotID:       botAgy.BotID,
		TriggerKind: workflow.TriggerKind("hourly"),
		Prompt:      "ping",
	})
	if !errors.Is(err, errno.WorkflowValidationError) || !strings.Contains(err.Error(), "cron|interval|event|manual") {
		t.Fatalf("expected trigger_kind enum hint, got %v", err)
	}

	_, err = eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:          "Bad Overlap",
		BotID:         botAgy.BotID,
		TriggerKind:   workflow.WorkflowTriggerManual,
		OverlapPolicy: workflow.OverlapPolicy("burst"),
		Prompt:        "ping",
	})
	if !errors.Is(err, errno.WorkflowValidationError) || !strings.Contains(err.Error(), "skip|queue|parallel") {
		t.Fatalf("expected overlap_policy enum hint, got %v", err)
	}

	_, err = eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:           "Bad Delivery",
		BotID:          botAgy.BotID,
		TriggerKind:    workflow.WorkflowTriggerManual,
		DeliveryPolicy: workflow.DeliveryPolicy("sometimes"),
		Prompt:         "ping",
	})
	if !errors.Is(err, errno.WorkflowValidationError) || !strings.Contains(err.Error(), "always|on_non_empty|on_alert|never") {
		t.Fatalf("expected delivery_policy enum hint, got %v", err)
	}

	// 2. Honest Ello guardrail wording on agy subscription (<900s cron and parallel overlap).
	_, err = eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:         "Fast AGY",
		BotID:        botAgy.BotID,
		TriggerKind:  workflow.WorkflowTriggerCron,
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
	for _, want := range []string{"Ello workflow safety guardrail", "900s (15m)", "native", "ello workflow run <id>"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("guardrail message missing %q: %s", want, msg)
		}
	}

	// 3. Claude with verified api_key is allowed to run 5m interval + parallel overlap.
	if _, err := eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:          "Fast Claude API Key",
		BotID:         botClaude.BotID,
		TriggerKind:   workflow.WorkflowTriggerInterval,
		ScheduleExpr:  strPtr("5m"),
		OverlapPolicy: workflow.WorkflowOverlapParallel,
		Prompt:        "ping",
	}); err != nil {
		t.Fatalf("expected claude api_key 5m parallel workflow allowed, got %v", err)
	}

	// 4. GetWorkflowConstraints reports real auth_mode and active guardrail state.
	allConstraints, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{})
	if err != nil {
		t.Fatalf("GetWorkflowConstraints(all): %v", err)
	}
	if allConstraints.CLIMinCadenceSeconds != 900 || len(allConstraints.Harnesses) != 4 {
		t.Fatalf("unexpected all constraints: %+v", allConstraints)
	}
	byHarness := make(map[string]workflow.HarnessConstraintView, 4)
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
	botConstraints, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{BotID: &botAgy.BotID})
	if err != nil {
		t.Fatalf("GetWorkflowConstraints(bot_id): %v", err)
	}
	if botConstraints.ResolvedHarnessID == nil || *botConstraints.ResolvedHarnessID != "agy" || len(botConstraints.Harnesses) != 1 {
		t.Fatalf("unexpected bot-filtered constraints: %+v", botConstraints)
	}

	matchHarness := "agy"
	bothMatch, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{BotID: &botAgy.BotID, HarnessID: &matchHarness})
	if err != nil {
		t.Fatalf("GetWorkflowConstraints(matching bot_id+harness_id): %v", err)
	}
	if bothMatch.ResolvedHarnessID == nil || *bothMatch.ResolvedHarnessID != "agy" || len(bothMatch.Harnesses) != 1 || bothMatch.Harnesses[0].HarnessID != "agy" {
		t.Fatalf("unexpected matching bot_id+harness_id constraints: %+v", bothMatch)
	}

	conflictHarness := "claude"
	if _, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{BotID: &botAgy.BotID, HarnessID: &conflictHarness}); !errors.Is(err, errno.WorkflowValidationError) {
		t.Fatalf("expected 422 conflict for mismatched bot_id + harness_id, got %v", err)
	}

	onlyClaude, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{HarnessID: &conflictHarness})
	if err != nil {
		t.Fatalf("GetWorkflowConstraints(harness_id=claude): %v", err)
	}
	if onlyClaude.ResolvedHarnessID == nil || *onlyClaude.ResolvedHarnessID != "claude" || len(onlyClaude.Harnesses) != 1 || onlyClaude.Harnesses[0].HarnessID != "claude" {
		t.Fatalf("expected resolved_harness_id=claude matching harnesses list, got %+v", onlyClaude)
	}

	// Invalid harness_id -> 422, missing bot_id -> 404.
	badHarness := "unknown_engine"
	if _, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{HarnessID: &badHarness}); !errors.Is(err, errno.WorkflowValidationError) {
		t.Fatalf("expected 422 for invalid harness_id, got %v", err)
	}
	missingBot := "bot_missing_123"
	if _, err := eng.GetWorkflowConstraints(ctx, workflow.GetConstraintsOptions{BotID: &missingBot}); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected 404 for missing bot_id, got %v", err)
	}
}

func TestWorkflowSummaryAndPreviewPreserveRedactedPlaceholderAcrossBoundaries(t *testing.T) {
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

	eng, err := workflow.NewWorkflowEngine(
		db,
		workflow.WithWorkflowSpawner(func(_ context.Context, fn func()) { fn() }),
		workflow.WithWorkflowExecutor(stubExecutor{fn: func(_ context.Context, _ ports.WorkflowExecutionRequest) (ports.WorkflowExecutionOutcome, error) {
			return ports.WorkflowExecutionOutcome{Status: "completed", Summary: summaryInput}, nil
		}}),
	)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()

	wf, err := eng.CreateWorkflow(ctx, workflow.CreateWorkflowInput{
		Name:        "Redaction Boundary WF",
		BotID:       bot.BotID,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "check redaction boundaries",
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	trig, err := eng.TriggerWorkflow(ctx, wf.ID, workflow.TriggerWorkflowInput{Source: ports.WorkflowSourceManual})
	if err != nil || trig.WorkflowRunID == nil {
		t.Fatalf("TriggerWorkflow: trig=%+v err=%v", trig, err)
	}

	detail, err := eng.GetWorkflowRun(ctx, wf.ID, *trig.WorkflowRunID)
	if err != nil {
		t.Fatalf("GetWorkflowRun: %v", err)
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

func reasonPtr(r workflow.DeliveryReason) *workflow.DeliveryReason {
	return &r
}
