package orchestrate_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	orchhandler "github.com/LunaY77/ello/server/biz/handler/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
)

type stubHandlerAuthResolver struct {
	modes map[string]ports.AuthMode
}

func (s stubHandlerAuthResolver) ResolveAuthMode(_ context.Context, harnessID string) (ports.AuthMode, error) {
	if m, ok := s.modes[strings.ToLower(strings.TrimSpace(harnessID))]; ok {
		return m, nil
	}
	return ports.AuthModeUnknown, nil
}

type stubHandlerAutomationExec struct {
	summary string
}

func (s stubHandlerAutomationExec) Execute(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
	return ports.AutomationExecutionOutcome{Status: "completed", Summary: s.summary}, nil
}

func TestPublicAutomationObservabilityRunShowAndConstraintsRoutes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(t.TempDir(), "handler_obs.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	now := db.NowISO()
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:               botID,
		Name:             "auto-obs-bot",
		NameKey:          "auto-obs-bot",
		DefaultHarnessID: "agy",
		Enabled:          1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	autoEngine, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }),
		automation.WithAutomationExecutor(stubHandlerAutomationExec{summary: "Detailed run summary output."}),
		automation.WithAutomationAuthResolver(stubHandlerAuthResolver{
			modes: map[string]ports.AuthMode{
				"claude": ports.AuthModeAPIKey,
				"agy":    ports.AuthModeSubscription,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer autoEngine.Close()

	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	handler := orchhandler.NewHandler(orchhandler.Config{Automation: autoEngine})
	orchrouter.Register(h, handler)

	// 1. GET /v1/automations/constraints (static route must win ahead of /:automation_id).
	w := ut.PerformRequest(h.Engine, http.MethodGet, "/v1/automations/constraints?bot_id="+botID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/automations/constraints = %d %s", w.Code, w.Body.String())
	}
	var cResp struct {
		BotID                   string   `json:"bot_id"`
		ResolvedHarnessID       string   `json:"resolved_harness_id"`
		CLIMinCadenceSeconds    int64    `json:"cli_min_cadence_seconds"`
		AllowedTriggerKinds     []string `json:"allowed_trigger_kinds"`
		AllowedDeliveryPolicies []string `json:"allowed_delivery_policies"`
		Harnesses               []struct {
			HarnessID                   string `json:"harness_id"`
			AuthMode                    string `json:"auth_mode"`
			SubscriptionGuardrailActive bool   `json:"subscription_guardrail_active"`
			MinIntervalSeconds          int64  `json:"min_interval_seconds"`
		} `json:"harnesses"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cResp); err != nil {
		t.Fatalf("decode constraints: %v (%s)", err, w.Body.String())
	}
	if cResp.ResolvedHarnessID != "agy" || cResp.CLIMinCadenceSeconds != 900 || len(cResp.Harnesses) != 1 ||
		cResp.Harnesses[0].AuthMode != "personal_subscription" || !cResp.Harnesses[0].SubscriptionGuardrailActive {
		t.Fatalf("unexpected constraints payload: %+v", cResp)
	}

	// 2. Invalid trigger_kind returns 422 listing cron|interval|event|manual.
	badBody := `{"name":"Bad","bot_id":"` + botID + `","trigger_kind":"bogus","prompt":"hi"}`
	badCreate := ut.PerformRequest(h.Engine, http.MethodPost, "/v1/automations",
		&ut.Body{Body: strings.NewReader(badBody), Len: len(badBody)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	)
	if badCreate.Code != http.StatusUnprocessableEntity || !strings.Contains(badCreate.Body.String(), "cron|interval|event|manual") {
		t.Fatalf("expected 422 with enum list, got %d %s", badCreate.Code, badCreate.Body.String())
	}

	// 3. Create manual automation, trigger run, verify GET /v1/automations/:automation_id/runs/:run_id and last_run_at.
	autoView, err := autoEngine.CreateAutomation(ctx, automation.CreateAutomationInput{
		Name:        "HTTP Detail Automation",
		BotID:       botID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Inspect state",
	})
	if err != nil {
		t.Fatalf("CreateAutomation: %v", err)
	}
	trig, err := autoEngine.TriggerAutomation(ctx, autoView.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || trig.AutomationRunID == nil {
		t.Fatalf("TriggerAutomation: %+v err=%v", trig, err)
	}

	detailResp := ut.PerformRequest(h.Engine, http.MethodGet, "/v1/automations/"+autoView.ID+"/runs/"+*trig.AutomationRunID, nil)
	if detailResp.Code != http.StatusOK {
		t.Fatalf("GET /v1/automations/:automation_id/runs/:run_id = %d %s", detailResp.Code, detailResp.Body.String())
	}
	var runView map[string]any
	if err := json.Unmarshal(detailResp.Body.Bytes(), &runView); err != nil {
		t.Fatalf("decode run detail: %v", err)
	}
	if runView["delivery_reason"] != "no_target" || runView["output_summary"] != "Detailed run summary output." {
		t.Fatalf("unexpected run detail fields: %+v", runView)
	}

	// 4. Nonexistent run returns JSON 404 RESOURCE_NOT_FOUND.
	missResp := ut.PerformRequest(h.Engine, http.MethodGet, "/v1/automations/"+autoView.ID+"/runs/arun_missing", nil)
	if missResp.Code != http.StatusNotFound || !strings.Contains(missResp.Body.String(), "RESOURCE_NOT_FOUND") {
		t.Fatalf("expected JSON 404 RESOURCE_NOT_FOUND, got %d %s", missResp.Code, missResp.Body.String())
	}
}
