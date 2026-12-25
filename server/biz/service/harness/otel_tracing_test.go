package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type stubOTelRunner struct {
	id      sse.HarnessID
	onStart func(ctx context.Context, req core.RunRequest) (scheduler.RunOutcome, error)
}

func (r *stubOTelRunner) ID() sse.HarnessID               { return r.id }
func (r *stubOTelRunner) Capabilities() core.Capabilities { return core.Capabilities{} }
func (r *stubOTelRunner) Close() error                    { return nil }
func (r *stubOTelRunner) Probe(context.Context) (core.ProbeResult, error) {
	return core.ProbeResult{HarnessID: r.id, Installed: true, Healthy: true}, nil
}

func (r *stubOTelRunner) Start(ctx context.Context, req core.RunRequest) (core.RunHandle, error) {
	outcome, err := r.onStart(ctx, req)
	return &stubOTelRunHandle{
		runID:   req.RunID,
		outcome: outcome,
		err:     err,
	}, nil
}

type stubOTelRunHandle struct {
	runID   string
	outcome scheduler.RunOutcome
	err     error
}

func (h *stubOTelRunHandle) RunID() string { return h.runID }
func (h *stubOTelRunHandle) PID() int      { return 0 }
func (h *stubOTelRunHandle) Steer(context.Context, scheduler.RunInputItem) (bool, error) {
	return false, nil
}
func (h *stubOTelRunHandle) Cancel(context.Context) error    { return nil }
func (h *stubOTelRunHandle) ForceKill(context.Context) error { return nil }
func (h *stubOTelRunHandle) Wait(context.Context) (scheduler.RunOutcome, error) {
	return h.outcome, h.err
}

func installInMemoryOTel(t *testing.T, policy tracer.ContentPolicy, redactor *eventbus.SecretRedactor) *tracetest.InMemoryExporter {
	t.Helper()
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	prevState := tracer.ActiveState()

	shutdown, err := tracer.Init(tracer.Config{
		Exporter:      tracer.ExporterNone,
		ContentPolicy: policy,
		Redactor:      redactor,
	})
	if err != nil {
		t.Fatalf("tracer.Init: %v", err)
	}
	memExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	otel.SetTracerProvider(tp)

	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_, _ = tracer.Init(tracer.Config{
			Exporter:      tracer.ExporterNone,
			ContentPolicy: prevState.ContentPolicy,
		})
	})
	return memExp
}

func spanAttrMap(attrs []attribute.KeyValue) map[string]attribute.Value {
	m := make(map[string]attribute.Value, len(attrs))
	for _, kv := range attrs {
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func TestSessionRunnerBridgeAndOTelEventSinkSpans(t *testing.T) {
	const (
		apiSecret    = "sk-ant-api03-toolsecretvalue1234567890"
		bearerSecret = "super-secret-bearer-token-value-999"
	)
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, bearerSecret)))

	t.Run("full_policy_run_tools_ttft_usage_cost_redaction_and_unclosed_cleanup", func(t *testing.T) {
		memExp := installInMemoryOTel(t, tracer.ContentPolicyFull, redactor)

		runner := &stubOTelRunner{
			id: sse.HarnessClaude,
			onStart: func(_ context.Context, req core.RunRequest) (scheduler.RunOutcome, error) {
				core.EmitEvent(req, sse.EventTextDelta, core.DeltaEventPayload{Delta: "Thinking..."})
				core.EmitEvent(req, sse.EventTextDelta, core.DeltaEventPayload{Delta: "more text"})

				core.EmitEvent(req, sse.EventToolStarted, core.ToolStartedEventPayload{
					CallID:    "call_read",
					Name:      "read",
					Arguments: json.RawMessage(`{"path":"main.go","api_key":"` + apiSecret + `"}`),
				})
				core.EmitEvent(req, sse.EventToolFinished, core.ToolFinishedEventPayload{
					CallID:  "call_read",
					Name:    "read",
					Outcome: "ok",
					Output:  json.RawMessage(`"file body Authorization: Bearer ` + bearerSecret + `"`),
				})

				core.EmitEvent(req, sse.EventToolStarted, core.ToolStartedEventPayload{
					CallID:    "call_fail",
					Name:      "bash",
					Arguments: json.RawMessage(`{"command":"exit 1"}`),
				})
				core.EmitEvent(req, sse.EventToolFinished, core.ToolFinishedEventPayload{
					CallID:  "call_fail",
					Name:    "bash",
					Outcome: "failed",
					Output:  json.RawMessage(`"boom ` + apiSecret + `"`),
				})

				// Unclosed tool span must be closed automatically when Wait finishes.
				core.EmitEvent(req, sse.EventToolStarted, core.ToolStartedEventPayload{
					CallID:    "call_dangling",
					Name:      "edit",
					Arguments: json.RawMessage(`{"path":"broken.go"}`),
				})

				return scheduler.RunOutcome{
					Status:        scheduler.RunStatusCompleted,
					AssistantText: "Done! Token Bearer " + bearerSecret,
					Usage: &scheduler.RunUsage{
						Model:           "claude-sonnet-4-6",
						InputTokens:     1200,
						OutputTokens:    450,
						CacheReadTokens: 300,
						ReasoningTokens: 80,
					},
				}, nil
			},
		}
		reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{})
		reg.Register(runner)
		bridge := &harnesssvc.SessionRunnerBridge{Registry: reg, Redactor: redactor}

		handle, err := bridge.StartRun(context.Background(), scheduler.RunExecRequest{
			RunID:     "run_otel_1",
			SessionID: "sess_otel_1",
			BotID:     "bot_dev",
			BotName:   "Developer",
			HarnessID: sse.HarnessClaude,
			Model:     "claude-sonnet-4-6",
			Inputs:    []scheduler.RunInputItem{{InputID: "in_1", Text: "Inspect key " + apiSecret}},
		})
		if err != nil {
			t.Fatalf("StartRun: %v", err)
		}
		if _, err := handle.Wait(context.Background()); err != nil {
			t.Fatalf("Wait: %v", err)
		}

		spans := memExp.GetSpans()
		byName := make(map[string]tracetest.SpanStub, len(spans))
		for _, sp := range spans {
			byName[sp.Name] = sp
		}

		runSpan, ok := byName["ello.run"]
		if !ok {
			t.Fatalf("missing ello.run span; got %d spans: %+v", len(spans), byName)
		}
		runAttrs := spanAttrMap(runSpan.Attributes)
		if got := runAttrs[core.AttrLangfuseSessionID].AsString(); got != "sess_otel_1" {
			t.Fatalf("langfuse.session.id = %q, want sess_otel_1", got)
		}
		if got := runAttrs[core.AttrLangfuseUserID].AsString(); got != "bot_dev" {
			t.Fatalf("langfuse.user.id = %q, want bot_dev", got)
		}
		if got := runAttrs[core.AttrLangfuseObservationType].AsString(); got != "agent" {
			t.Fatalf("langfuse.observation.type = %q, want agent", got)
		}
		if got := runAttrs[core.AttrLangfuseMetaBotName].AsString(); got != "Developer" {
			t.Fatalf("ello_bot_name = %q, want Developer", got)
		}
		if got := runAttrs[core.AttrLangfuseMetaHarness].AsString(); got != "claude" {
			t.Fatalf("ello_harness = %q, want claude", got)
		}
		if got := runAttrs[core.AttrGenAIRequestModel].AsString(); got != "claude-sonnet-4-6" {
			t.Fatalf("gen_ai.request.model = %q, want claude-sonnet-4-6", got)
		}
		if ttft := runAttrs[core.AttrLangfuseCompletionStartTime].AsString(); ttft == "" {
			t.Fatal("expected completion_start_time (TTFT) on ello.run")
		} else if _, err := time.Parse(time.RFC3339Nano, ttft); err != nil {
			t.Fatalf("completion_start_time %q is not valid RFC3339Nano: %v", ttft, err)
		}
		if runAttrs[core.AttrGenAIUsageInputTokens].AsInt64() != 1200 || runAttrs[core.AttrGenAIUsageOutputTokens].AsInt64() != 450 {
			t.Fatalf("unexpected token attrs: in=%d out=%d",
				runAttrs[core.AttrGenAIUsageInputTokens].AsInt64(),
				runAttrs[core.AttrGenAIUsageOutputTokens].AsInt64(),
			)
		}
		var usageDetails map[string]int64
		if err := json.Unmarshal([]byte(runAttrs[core.AttrLangfuseUsageDetails].AsString()), &usageDetails); err != nil {
			t.Fatalf("unmarshal usage_details: %v", err)
		}
		if usageDetails["input"] != 1200 || usageDetails["output"] != 450 || usageDetails["cache_read"] != 300 || usageDetails["reasoning"] != 80 {
			t.Fatalf("unexpected usage_details: %+v", usageDetails)
		}
		var costDetails map[string]float64
		if err := json.Unmarshal([]byte(runAttrs[core.AttrLangfuseCostDetails].AsString()), &costDetails); err != nil || costDetails["total"] <= 0 {
			t.Fatalf("expected positive cost_details total, got %q (err=%v)", runAttrs[core.AttrLangfuseCostDetails].AsString(), err)
		}
		runIn := runAttrs[core.AttrLangfuseObservationInput].AsString()
		runOut := runAttrs[core.AttrLangfuseObservationOutput].AsString()
		if !strings.Contains(runIn, "Inspect key") || strings.Contains(runIn, apiSecret) {
			t.Fatalf("expected redacted run input, got %q", runIn)
		}
		if !strings.Contains(runOut, "Done!") || strings.Contains(runOut, bearerSecret) {
			t.Fatalf("expected redacted run output, got %q", runOut)
		}

		// Verify all 3 child tool spans share trace_id + parent_span_id + session/user attribution.
		for _, toolSpanName := range []string{"ello.tool.read", "ello.tool.bash", "ello.tool.edit"} {
			sp, exists := byName[toolSpanName]
			if !exists {
				t.Fatalf("missing child tool span %q", toolSpanName)
			}
			if sp.SpanContext.TraceID() != runSpan.SpanContext.TraceID() || sp.Parent.SpanID() != runSpan.SpanContext.SpanID() {
				t.Fatalf("tool span %q wrong hierarchy: trace=%s parent=%s (want trace=%s parent=%s)",
					toolSpanName, sp.SpanContext.TraceID(), sp.Parent.SpanID(), runSpan.SpanContext.TraceID(), runSpan.SpanContext.SpanID())
			}
			attrs := spanAttrMap(sp.Attributes)
			if attrs[core.AttrLangfuseSessionID].AsString() != "sess_otel_1" ||
				attrs[core.AttrLangfuseUserID].AsString() != "bot_dev" ||
				attrs[core.AttrLangfuseObservationType].AsString() != "tool" {
				t.Fatalf("tool span %q missing Langfuse attribution: %+v", toolSpanName, attrs)
			}
		}

		readAttrs := spanAttrMap(byName["ello.tool.read"].Attributes)
		if args := readAttrs[core.AttrGenAIToolCallArguments].AsString(); strings.Contains(args, apiSecret) || !strings.Contains(args, "main.go") {
			t.Fatalf("expected redacted tool arguments on ello.tool.read, got %q", args)
		}
		if res := readAttrs[core.AttrGenAIToolCallResult].AsString(); strings.Contains(res, bearerSecret) || !strings.Contains(res, "file body") {
			t.Fatalf("expected redacted tool result on ello.tool.read, got %q", res)
		}
		if bashSpan := byName["ello.tool.bash"]; bashSpan.Status.Code != codes.Error || strings.Contains(bashSpan.Status.Description, apiSecret) {
			t.Fatalf("expected redacted error status on ello.tool.bash, got %+v", bashSpan.Status)
		}
		if editSpan := byName["ello.tool.edit"]; editSpan.Status.Code != codes.Error {
			t.Fatalf("expected dangling ello.tool.edit to be force-closed with codes.Error, got %+v", editSpan.Status)
		}
	})

	t.Run("metadata_policy_omits_prompts_and_tool_payloads", func(t *testing.T) {
		memExp := installInMemoryOTel(t, tracer.ContentPolicyMetadata, redactor)

		runner := &stubOTelRunner{
			id: sse.HarnessCodex,
			onStart: func(_ context.Context, req core.RunRequest) (scheduler.RunOutcome, error) {
				core.EmitEvent(req, sse.EventToolStarted, core.ToolStartedEventPayload{
					CallID: "c1", Name: "grep", Arguments: json.RawMessage(`{"pattern":"secret"}`),
				})
				core.EmitEvent(req, sse.EventToolFinished, core.ToolFinishedEventPayload{
					CallID: "c1", Name: "grep", Outcome: "ok", Output: json.RawMessage(`"matched line"`),
				})
				return scheduler.RunOutcome{
					Status:        scheduler.RunStatusFailed,
					AssistantText: "should not appear in metadata mode",
					ErrorMessage:  ptrStr("execution failed"),
				}, errors.New("upstream error")
			},
		}
		reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{})
		reg.Register(runner)
		bridge := &harnesssvc.SessionRunnerBridge{Registry: reg, Redactor: redactor}

		handle, err := bridge.StartRun(context.Background(), scheduler.RunExecRequest{
			RunID:     "run_meta_1",
			SessionID: "sess_meta_1",
			BotID:     "bot_codex",
			HarnessID: sse.HarnessCodex,
			Model:     "gpt-5.3-codex",
			Inputs:    []scheduler.RunInputItem{{InputID: "in_m1", Text: "sensitive user prompt"}},
		})
		if err != nil {
			t.Fatalf("StartRun: %v", err)
		}
		_, _ = handle.Wait(context.Background())

		byName := make(map[string]tracetest.SpanStub)
		for _, sp := range memExp.GetSpans() {
			byName[sp.Name] = sp
		}
		runSpan := byName["ello.run"]
		runAttrs := spanAttrMap(runSpan.Attributes)
		if _, hasIn := runAttrs[core.AttrLangfuseObservationInput]; hasIn {
			t.Fatal("metadata policy must omit langfuse.observation.input")
		}
		if _, hasOut := runAttrs[core.AttrLangfuseObservationOutput]; hasOut {
			t.Fatal("metadata policy must omit langfuse.observation.output")
		}
		if runSpan.Status.Code != codes.Error {
			t.Fatalf("expected codes.Error on failed run, got %+v", runSpan.Status)
		}
		grepAttrs := spanAttrMap(byName["ello.tool.grep"].Attributes)
		if _, hasArgs := grepAttrs[core.AttrGenAIToolCallArguments]; hasArgs {
			t.Fatal("metadata policy must omit gen_ai.tool.call.arguments")
		}
		if _, hasRes := grepAttrs[core.AttrGenAIToolCallResult]; hasRes {
			t.Fatal("metadata policy must omit gen_ai.tool.call.result")
		}
	})
}

func TestNativeAdapterMultiTurnGenerationSpansNoDuplicateWrapper(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	redactor := eventbus.NewSecretRedactor()
	memExp := installInMemoryOTel(t, tracer.ContentPolicyFull, redactor)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "native_otel.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()
	seedBotAndSession(ctx, t, pair, "bot_nat_otel", "sess_nat_otel", "run_nat_otel_1")

	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{
					ToolCallDelta: &agent.ToolCallDelta{
						Index:          0,
						ID:             "call_ping_1",
						Name:           "echo_probe",
						ArgumentsDelta: `{"msg":"hi"}`,
					},
				},
				{
					Model:      "gpt-4o-mini",
					Usage:      &agent.Usage{InputTokens: 80, OutputTokens: 20},
					StopReason: agent.StopReasonToolUse,
					Done:       true,
				},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "All set!"},
				{
					Model:      "gpt-4o-mini",
					Usage:      &agent.Usage{InputTokens: 110, OutputTokens: 15, CachedTokens: 40},
					StopReason: agent.StopReasonEndTurn,
					Done:       true,
				},
			},
		},
	)
	nativeAdapter := native.NewAdapter(native.Options{
		ElloHome:           tmp,
		DB:                 pair,
		Journal:            jStore,
		JournalCoordinator: sessjournal.NewCoordinator(pair, jStore),
		Redactor:           redactor,
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Provider: script,
				Profile: provider.ModelProfile{
					Name:            "gpt-4o-mini",
					Vendor:          provider.VendorOpenAI,
					APIModel:        "gpt-4o-mini",
					ContextWindow:   128000,
					MaxOutputTokens: 4096,
				},
			},
		},
		ExtraTools: []tool.Tool{echoProbeTool{}},
	})
	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{Native: nativeAdapter})
	bridge := &harnesssvc.SessionRunnerBridge{
		Registry: reg,
		Redactor: redactor,
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		},
	}

	handle, err := bridge.StartRun(ctx, scheduler.RunExecRequest{
		RunID:          "run_nat_otel_1",
		SessionID:      "sess_nat_otel",
		BotID:          "bot_nat_otel",
		BotName:        "Native Bot",
		HarnessID:      sse.HarnessNative,
		Model:          "gpt-4o-mini",
		PermissionMode: "accept_edits",
		CWD:            tmp,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_nat_1", Text: "Run echo probe"}},
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	out, err := handle.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait: out=%+v err=%v", out, err)
	}

	var (
		runSpans  []tracetest.SpanStub
		genSpans  []tracetest.SpanStub
		toolSpans []tracetest.SpanStub
	)
	for _, sp := range memExp.GetSpans() {
		switch sp.Name {
		case "ello.native.run":
			t.Fatalf("duplicate ello.native.run span must not be emitted")
		case "ello.run":
			runSpans = append(runSpans, sp)
		case "ello.generation":
			genSpans = append(genSpans, sp)
		case "ello.tool.echo_probe":
			toolSpans = append(toolSpans, sp)
		}
	}
	if len(runSpans) != 1 {
		t.Fatalf("expected 1 ello.run span, got %d", len(runSpans))
	}
	if len(genSpans) != 2 {
		t.Fatalf("expected 2 ello.generation child spans for 2 LLM turns, got %d", len(genSpans))
	}
	if len(toolSpans) != 1 {
		t.Fatalf("expected 1 ello.tool.echo_probe span, got %d", len(toolSpans))
	}

	runSC := runSpans[0].SpanContext
	for i, gs := range genSpans {
		if gs.SpanContext.TraceID() != runSC.TraceID() || gs.Parent.SpanID() != runSC.SpanID() {
			t.Fatalf("generation[%d] wrong parent: trace=%s parent=%s (want %s/%s)",
				i, gs.SpanContext.TraceID(), gs.Parent.SpanID(), runSC.TraceID(), runSC.SpanID())
		}
		attrs := spanAttrMap(gs.Attributes)
		if attrs[core.AttrLangfuseObservationType].AsString() != "generation" ||
			attrs[core.AttrLangfuseSessionID].AsString() != "sess_nat_otel" ||
			attrs[core.AttrLangfuseUserID].AsString() != "bot_nat_otel" ||
			attrs[core.AttrGenAIRequestModel].AsString() != "gpt-4o-mini" ||
			attrs[core.AttrLangfuseCompletionStartTime].AsString() == "" ||
			attrs[core.AttrGenAIUsageInputTokens].AsInt64() <= 0 {
			t.Fatalf("generation[%d] missing expected attributes: %+v", i, attrs)
		}
	}
}

type echoProbeTool struct{}

func (echoProbeTool) Name() string        { return "echo_probe" }
func (echoProbeTool) Description() string { return "echoes probe payload" }
func (echoProbeTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`)
}
func (echoProbeTool) ReadOnly() bool         { return true }
func (echoProbeTool) ConcurrentSafe() bool   { return true }
func (echoProbeTool) Timeout() time.Duration { return 5 * time.Second }
func (echoProbeTool) Execute(_ context.Context, raw json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "echo:" + string(raw), Outcome: agent.OutcomeSuccess}, nil
}

func ptrStr(s string) *string { return &s }
