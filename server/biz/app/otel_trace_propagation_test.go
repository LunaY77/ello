package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	hcore "github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type crossBotStubRunner struct {
	mu      sync.Mutex
	onStart func(ctx context.Context, req hcore.RunRequest) (scheduler.RunOutcome, error)
}

func (r *crossBotStubRunner) ID() sse.HarnessID                { return sse.HarnessClaude }
func (r *crossBotStubRunner) Capabilities() hcore.Capabilities { return hcore.Capabilities{} }
func (r *crossBotStubRunner) Close() error                     { return nil }
func (r *crossBotStubRunner) Probe(context.Context) (hcore.ProbeResult, error) {
	return hcore.ProbeResult{HarnessID: sse.HarnessClaude, Installed: true, Healthy: true}, nil
}

func (r *crossBotStubRunner) Start(ctx context.Context, req hcore.RunRequest) (hcore.RunHandle, error) {
	r.mu.Lock()
	fn := r.onStart
	r.mu.Unlock()
	outcome := scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "ok"}
	var err error
	if fn != nil {
		outcome, err = fn(ctx, req)
	}
	return &crossBotStubHandle{runID: req.RunID, outcome: outcome, err: err}, nil
}

type crossBotStubHandle struct {
	runID   string
	outcome scheduler.RunOutcome
	err     error
}

func (h *crossBotStubHandle) RunID() string { return h.runID }
func (h *crossBotStubHandle) PID() int      { return 0 }
func (h *crossBotStubHandle) Steer(context.Context, scheduler.RunInputItem) (bool, error) {
	return false, nil
}
func (h *crossBotStubHandle) Cancel(context.Context) error    { return nil }
func (h *crossBotStubHandle) ForceKill(context.Context) error { return nil }
func (h *crossBotStubHandle) Wait(context.Context) (scheduler.RunOutcome, error) {
	return h.outcome, h.err
}

func TestCrossBotTraceparentPropagationEventWaitsAndScoreResolution(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	prevState := tracer.ActiveState()
	t.Cleanup(func() {
		_, _ = tracer.Init(tracer.Config{Exporter: tracer.ExporterNone, ContentPolicy: prevState.ContentPolicy})
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	// 1. Boot a real App instance (with Internal Agent Bridge mounted with OTel
	// middleware) and swap the global TracerProvider to an in-memory exporter.
	cfg := &configs.Config{
		Server: configs.ServerConfig{
			Addr:                   "127.0.0.1:0",
			Mode:                   "test",
			SSEHeartbeatIntervalMS: 15000,
			ReadTimeoutMS:          5000,
			MaxBodyBytes:           10 * 1024 * 1024,
		},
		Database: configs.DatabaseConfig{
			Path:               filepath.Join(tmp, "trace_prop.db"),
			WriterMaxOpenConns: 1,
			ReaderMaxOpenConns: 4,
			BusyTimeoutMS:      5000,
		},
		Telemetry: configs.TelemetryConfig{
			ServiceName: "ello-trace-prop-test",
			Exporter:    "file",
			FileDir:     filepath.Join(tmp, "traces"),
		},
	}
	readyCh := make(chan struct{}, 1)
	appInst, err := New(ctx, Options{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		ErrorWriter:  io.Discard,
		ReadyWriter:  readySignalWriter{ch: readyCh},
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	// Attach a synchronous in-memory span processor to the real TracerProvider
	// initialized by app.New so both Hertz Internal Agent Bridge server spans
	// and ello.run spans are captured deterministically.
	memExp := tracetest.NewInMemoryExporter()
	sdkTP, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider)
	if !ok {
		t.Fatalf("expected *sdktrace.TracerProvider initialized by app.New, got %T", otel.GetTracerProvider())
	}
	sdkTP.RegisterSpanProcessor(sdktrace.NewSimpleSpanProcessor(memExp))

	serveCtx, cancelServe := context.WithCancel(context.Background())
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- appInst.Serve(serveCtx)
	}()
	t.Cleanup(func() {
		cancelServe()
		select {
		case serveErr := <-serveErrCh:
			if serveErr != nil {
				t.Logf("app.Serve shutdown returned: %v", serveErr)
			}
		case <-time.After(5 * time.Second):
		}
	})
	select {
	case <-readyCh:
	case sErr := <-serveErrCh:
		t.Fatalf("app.Serve exited before ready: %v", sErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for app.Serve ready signal")
	}

	// Seed lead and worker Bots + Sessions.
	now := appInst.DB.NowISO()
	if err := appInst.DB.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, bot := range []*model.Bot{
			{ID: "bot_lead", Name: "Lead", NameKey: "lead", DefaultHarnessID: "claude", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
			{ID: "bot_worker", Name: "Worker", NameKey: "worker", DefaultHarnessID: "claude", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		} {
			if err := tx.Bot.WithContext(ctx).Create(bot); err != nil {
				return nil, err
			}
		}
		for _, sess := range []*model.Session{
			{ID: "sess_lead", SessionKind: "home", BotID: "bot_lead", HarnessID: "claude", Title: "Lead Home", Revision: 1, CreatedAt: now, UpdatedAt: now},
			{ID: "sess_worker", SessionKind: "home", BotID: "bot_worker", HarnessID: "claude", Title: "Worker Home", Revision: 1, CreatedAt: now, UpdatedAt: now},
		} {
			if err := tx.Session.WithContext(ctx).Create(sess); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed bots/sessions: %v", err)
	}

	// Build a real SessionService backed by SessionRunnerBridge + crossBotStubRunner
	// sharing the same SQLite DB & RunTokenStore.
	var (
		capturedMu      sync.Mutex
		leadEnv         map[string]string
		leadExtraPass   map[string]struct{}
		workerBlockCh   = make(chan struct{})
		workerStartedCh = make(chan struct{}, 4)
		workerRunCount  int
		untracedRunID   string
	)
	stubRunner := &crossBotStubRunner{
		onStart: func(runCtx context.Context, req hcore.RunRequest) (scheduler.RunOutcome, error) {
			switch req.SessionID {
			case "sess_lead":
				if req.Inputs[0].InputID == "in_lead_root" {
					capturedMu.Lock()
					leadEnv = req.Boundary.Env
					leadExtraPass = req.Boundary.ExtraPass
					capturedMu.Unlock()
				}
			case "sess_worker":
				capturedMu.Lock()
				workerRunCount++
				idx := workerRunCount
				if len(req.Inputs) > 0 && req.Inputs[0].InputID == "in_worker_3_untraced" {
					untracedRunID = req.RunID
				}
				capturedMu.Unlock()
				workerStartedCh <- struct{}{}
				if idx == 1 {
					<-workerBlockCh
				}
			}
			_ = runCtx
			return scheduler.RunOutcome{
				Status:        scheduler.RunStatusCompleted,
				AssistantText: "completed " + req.RunID,
			}, nil
		},
	}
	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{})
	reg.Register(stubRunner)
	runnerBridge := &harnesssvc.SessionRunnerBridge{
		Registry: reg,
		Redactor: appInst.Redactor.Redactor(),
		EnvBuilder: func(runCtx context.Context, req scheduler.RunExecRequest) (map[string]string, map[string]struct{}, func()) {
			return MintRunSubprocessEnv(runCtx, appInst.DB, appInst.RunTokens, appInst.InternalURL, req, appInst.BaseURL)
		},
	}
	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmp, "sessions-trace")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	sessBus := sse.NewEventBus(sse.BusOptions{HeartbeatInterval: 15 * time.Second})
	t.Cleanup(sessBus.Close)
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           appInst.DB,
		JournalStore: jStore,
		Journal:      sessjournal.NewCoordinator(appInst.DB, jStore),
		Runner:       runnerBridge,
		Bus:          sessBus,
		Gate:         scheduler.NewConcurrencyGate(nil, nil),
		Redactor:     appInst.Redactor.Redactor(),
		ElloHome:     tmp,
	})
	if err != nil {
		t.Fatalf("sessionsvc.NewService: %v", err)
	}

	schedAdapter := &orchestrateSchedulerAdapter{db: appInst.DB, sessions: sessSvc}
	ewSvc, err := eventwait.NewService(appInst.DB, eventwait.WithScheduler(schedAdapter))
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}

	// Step A: Execute Lead Bot's root run -> verify MintRunSubprocessEnv injects
	// TRACEPARENT + extraPass + AGY ACP session payload preserves it.
	leadSub, err := sessSvc.Scheduler().SubmitMessage(ctx, "sess_lead", scheduler.RunInputItem{
		InputID: "in_lead_root",
		Text:    "Coordinate worker",
	}, scheduler.DeliveryAuto, "user", nil)
	if err != nil || leadSub.RunID == nil {
		t.Fatalf("SubmitMessage lead root: %+v err=%v", leadSub, err)
	}
	if err := sessSvc.Scheduler().WaitActiveRun(ctx, "sess_lead"); err != nil {
		t.Fatalf("WaitActiveRun lead: %v", err)
	}

	capturedMu.Lock()
	gotLeadTP := leadEnv["TRACEPARENT"]
	_, hasExtraPass := leadExtraPass["TRACEPARENT"]
	gotLeadEnvCopy := make(map[string]string, len(leadEnv))
	for k, v := range leadEnv {
		gotLeadEnvCopy[k] = v
	}
	capturedMu.Unlock()

	if gotLeadTP == "" || !hasExtraPass {
		t.Fatalf("MintRunSubprocessEnv missing TRACEPARENT or extraPass: env=%+v extra=%+v", gotLeadEnvCopy, leadExtraPass)
	}
	// Verify AGY pooled auth payload extracts TRACEPARENT cleanly while stripping it from process env.
	acpAuth, ok := agy.ExtractSessionAuthPayload(gotLeadEnvCopy)
	if !ok || acpAuth.Traceparent != gotLeadTP {
		t.Fatalf("AGY ExtractSessionAuthPayload missing traceparent: %+v ok=%v", acpAuth, ok)
	}
	strippedEnv, _ := agy.StripPerRunBridgeEnv(gotLeadEnvCopy, leadExtraPass, tmp)
	if _, leaked := strippedEnv["TRACEPARENT"]; leaked {
		t.Fatal("AGY StripPerRunBridgeEnv must strip per-run TRACEPARENT from shared process env")
	}

	leadRunRow, err := appInst.DB.ReaderQuery.Run.WithContext(ctx).
		Where(appInst.DB.ReaderQuery.Run.ID.Eq(*leadSub.RunID)).First()
	if err != nil || leadRunRow.TraceID == nil || !tracer.IsValidTraceID(*leadRunRow.TraceID) {
		t.Fatalf("expected persisted lead runs.trace_id, got row=%+v err=%v", leadRunRow, err)
	}
	leadTraceID := *leadRunRow.TraceID
	if !strings.Contains(gotLeadTP, leadTraceID) {
		t.Fatalf("TRACEPARENT %q does not match lead runs.trace_id %q", gotLeadTP, leadTraceID)
	}

	// Step B: Call the real Internal Agent Bridge (`POST /internal/v1/waits`)
	// with `Traceparent: gotLeadTP` -> verifies Internal Bridge OTel middleware
	// and event_waits.traceparent persistence.
	waitTok, err := appInst.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     *leadSub.RunID,
		SessionID: "sess_lead",
		BotID:     "bot_lead",
	}, DefaultRunTokenTTL)
	if err != nil {
		t.Fatalf("issue run token: %v", err)
	}
	defer appInst.RunTokens.Revoke(waitTok)

	waitReqBody := bytes.NewBufferString(`{"wait_kind":"mail_reply","match_ref_id":"bmsg_trace_1","timeout_seconds":300,"prompt_note":"resume after reply"}`)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, appInst.InternalURL+"/internal/v1/waits", waitReqBody)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+waitTok)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Traceparent", gotLeadTP)

	client := &http.Client{Timeout: 5 * time.Second}
	waitResp, err := client.Do(httpReq)
	if err != nil {
		t.Fatalf("POST /internal/v1/waits failed: %v", err)
	}
	respBytes, _ := io.ReadAll(waitResp.Body)
	_ = waitResp.Body.Close()
	if waitResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /internal/v1/waits status=%d body=%s", waitResp.StatusCode, string(respBytes))
	}
	var parsedWait struct {
		OK   bool `json:"ok"`
		Wait struct {
			ID string `json:"id"`
		} `json:"wait"`
	}
	if err := json.Unmarshal(respBytes, &parsedWait); err != nil || parsedWait.Wait.ID == "" {
		t.Fatalf("decode wait response: %s (err=%v)", string(respBytes), err)
	}
	ewRow, err := appInst.DB.ReaderQuery.EventWait.WithContext(ctx).
		Where(appInst.DB.ReaderQuery.EventWait.ID.Eq(parsedWait.Wait.ID)).First()
	if err != nil || ewRow.Traceparent != gotLeadTP {
		t.Fatalf("expected persisted event_waits.traceparent=%q, got %+v err=%v", gotLeadTP, ewRow, err)
	}

	// Step C: Submit cross-bot turn via orchestrateSchedulerAdapter (idle + queued)
	// and verify BOTH sub-bot runs share leadTraceID and Lead's parent SpanID.
	workerSub1, err := schedAdapter.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    "sess_worker",
		InputID:      "in_worker_1",
		Text:         "Handle delegated task",
		SourceKind:   "swarm",
		TriggerKind:  "delegation",
		DeliveryMode: "auto",
		Traceparent:  &gotLeadTP,
	})
	if err != nil || workerSub1.RunID == nil {
		t.Fatalf("worker SubmitMessage #1: %+v err=%v", workerSub1, err)
	}
	<-workerStartedCh

	// While worker #1 is running, queue BOTH a traced turn (#2) and an
	// independent untraced user turn (#3) to verify:
	//  - queued turn #2 restores its persisted Traceparent, while
	//  - queued turn #3 starts a fresh root trace instead of inheriting worker #1's trace.
	workerSub2, err := schedAdapter.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    "sess_worker",
		InputID:      "in_worker_2",
		Text:         "Follow-up queued turn",
		SourceKind:   "mailbox",
		TriggerKind:  "mailbox_wake",
		DeliveryMode: "queue",
		Traceparent:  &gotLeadTP,
	})
	if err != nil || workerSub2.QueueItemID == nil {
		t.Fatalf("worker SubmitMessage #2 (queued): %+v err=%v", workerSub2, err)
	}
	qRow, err := appInst.DB.ReaderQuery.RunQueueItem.WithContext(ctx).
		Where(appInst.DB.ReaderQuery.RunQueueItem.ID.Eq(*workerSub2.QueueItemID)).First()
	if err != nil || qRow.Traceparent == nil || *qRow.Traceparent != gotLeadTP {
		t.Fatalf("expected persisted run_queue_items.traceparent=%q, got %+v err=%v", gotLeadTP, qRow, err)
	}

	untracedQueueSub, err := sessSvc.Scheduler().SubmitMessage(ctx, "sess_worker", scheduler.RunInputItem{
		InputID: "in_worker_3_untraced",
		Text:    "Independent queued user message",
	}, scheduler.DeliveryQueue, "user", nil)
	if err != nil || untracedQueueSub.QueueItemID == nil {
		t.Fatalf("worker SubmitMessage #3 (untraced queued): %+v err=%v", untracedQueueSub, err)
	}

	// Unblock worker #1 and wait for worker #1, drained #2, and drained #3 to finish.
	close(workerBlockCh)
	<-workerStartedCh
	<-workerStartedCh
	if err := sessSvc.Scheduler().WaitActiveRun(ctx, "sess_worker"); err != nil {
		t.Fatalf("WaitActiveRun worker: %v", err)
	}
	capturedMu.Lock()
	gotUntracedRunID := untracedRunID
	capturedMu.Unlock()
	if gotUntracedRunID == "" {
		t.Fatal("expected untraced queued item to have launched a run")
	}

	// Step D: Resolve the persisted event_wait -> wakes Lead session on the SAME trace!
	resolved, err := ewSvc.ResolveMatching(ctx, eventwait.WaitKindMailReply, []string{"bmsg_trace_1"}, "Reply arrived")
	if err != nil || len(resolved) != 1 || resolved[0].Traceparent != gotLeadTP {
		t.Fatalf("ResolveMatching event_wait: %+v err=%v", resolved, err)
	}
	if err := sessSvc.Scheduler().WaitActiveRun(ctx, "sess_lead"); err != nil {
		t.Fatalf("WaitActiveRun lead wakeup: %v", err)
	}

	// Step E: Verify invalid traceparent safely degrades to a new root trace.
	badTP := "invalid-traceparent-format"
	badSub, err := schedAdapter.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    "sess_worker",
		InputID:      "in_worker_bad_tp",
		Text:         "Run with malformed traceparent",
		SourceKind:   "mailbox",
		TriggerKind:  "mailbox_wake",
		DeliveryMode: "auto",
		Traceparent:  &badTP,
	})
	if err != nil || badSub.RunID == nil {
		t.Fatalf("SubmitMessage malformed traceparent: %+v err=%v", badSub, err)
	}
	if err := sessSvc.Scheduler().WaitActiveRun(ctx, "sess_worker"); err != nil {
		t.Fatalf("WaitActiveRun worker bad tp: %v", err)
	}

	// Assert span tree: Lead root span, Internal Bridge server span, Worker #1,
	// Worker #2 (queued), and Lead event_wait wakeup ALL share leadTraceID and
	// correct ParentSpanID.
	leadRunSpanID := extractSpanIDFromTraceparent(t, gotLeadTP)
	spans := memExp.GetSpans()
	var (
		seenBridgeServer bool
		childRunCount    int
		badTPRunTraceID  string
	)
	for _, sp := range spans {
		if sp.Name == "ello.run" {
			runIDAttr := ""
			for _, kv := range sp.Attributes {
				if string(kv.Key) == hcore.AttrLangfuseMetaRunID {
					runIDAttr = kv.Value.AsString()
				}
			}
			if runIDAttr == *badSub.RunID {
				badTPRunTraceID = sp.SpanContext.TraceID().String()
				if badTPRunTraceID == leadTraceID || sp.Parent.IsValid() {
					t.Fatalf("malformed traceparent run must start fresh root trace, got trace=%s parent=%+v", badTPRunTraceID, sp.Parent)
				}
				continue
			}
			if runIDAttr == gotUntracedRunID {
				if sp.SpanContext.TraceID().String() == leadTraceID || sp.Parent.IsValid() {
					t.Fatalf("untraced queued run must detach from prior trace and start a fresh root trace, got trace=%s parent=%+v", sp.SpanContext.TraceID(), sp.Parent)
				}
				continue
			}
			if runIDAttr == *leadSub.RunID {
				continue
			}
			if sp.SpanContext.TraceID().String() != leadTraceID {
				t.Fatalf("child ello.run (%s) TraceID=%s, want %s", runIDAttr, sp.SpanContext.TraceID(), leadTraceID)
			}
			if sp.Parent.SpanID() != leadRunSpanID {
				t.Fatalf("child ello.run (%s) ParentSpanID=%s, want %s", runIDAttr, sp.Parent.SpanID(), leadRunSpanID)
			}
			childRunCount++
		}
		if sp.SpanKind == trace.SpanKindServer && sp.SpanContext.TraceID().String() == leadTraceID && sp.Parent.SpanID() == leadRunSpanID {
			seenBridgeServer = true
		}
	}
	if !seenBridgeServer {
		t.Fatalf("expected Internal Agent Bridge server span linked to lead trace %s/%s; spans=%d", leadTraceID, leadRunSpanID, len(spans))
	}
	if childRunCount < 3 {
		t.Fatalf("expected >= 3 linked child ello.run spans (worker1, worker2 queued, event_wait wake), got %d", childRunCount)
	}

	// Step F: Verify SQLite runs.trace_id and POST /v1/runs/{id}/score resolve
	// the real trace_id automatically (never falling back to run_id).
	workerRun1, err := appInst.DB.ReaderQuery.Run.WithContext(ctx).
		Where(appInst.DB.ReaderQuery.Run.ID.Eq(*workerSub1.RunID)).First()
	if err != nil || workerRun1.TraceID == nil || *workerRun1.TraceID != leadTraceID {
		t.Fatalf("worker runs.trace_id = %+v (err=%v), want %q", workerRun1, err, leadTraceID)
	}

	var forwardedTraceID string
	scoreSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TraceID string `json:"traceId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		forwardedTraceID = body.TraceID
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"score_remote_trace"}`))
	}))
	defer scoreSrv.Close()

	scoresClient, err := tracer.NewLangfuseScoresClient(tracer.LangfuseScoresConfig{
		BaseURL:   scoreSrv.URL,
		PublicKey: "pk-lf-score",
		SecretKey: "sk-lf-score",
	})
	if err != nil {
		t.Fatalf("NewLangfuseScoresClient: %v", err)
	}
	obsSvc := harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{
		DB:           appInst.DB,
		DataDir:      tmp,
		ScoresClient: scoresClient,
		Redactor:     appInst.Redactor.Redactor(),
	})
	scoreResp, err := obsSvc.CreateRunScore(ctx, harnesssvc.RunScoreInput{
		RunID: *workerSub1.RunID,
		Value: harnesssvc.ScoreValue{Kind: harnesssvc.ScoreValueBool, Bool: true},
	})
	if err != nil {
		t.Fatalf("CreateRunScore: %v", err)
	}
	if scoreResp.TraceID != leadTraceID || forwardedTraceID != leadTraceID || scoreResp.TraceID == *workerSub1.RunID {
		t.Fatalf("expected score to resolve real runs.trace_id=%q, got resp=%+v forwarded=%q", leadTraceID, scoreResp, forwardedTraceID)
	}

	// Also verify the live HTTP route POST /v1/runs/{run_id}/score resolves the persisted trace_id.
	scoreHTTPReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		appInst.BaseURL+"/v1/runs/"+*workerSub1.RunID+"/score",
		bytes.NewBufferString(`{"value":true,"name":"trace_check"}`),
	)
	if err != nil {
		t.Fatalf("NewRequest score: %v", err)
	}
	scoreHTTPReq.Header.Set("Authorization", "Bearer "+appInst.APIToken)
	scoreHTTPReq.Header.Set("Content-Type", "application/json")
	scoreHTTPResp, err := client.Do(scoreHTTPReq)
	if err != nil {
		t.Fatalf("POST /v1/runs/{id}/score: %v", err)
	}
	scoreRaw, _ := io.ReadAll(scoreHTTPResp.Body)
	_ = scoreHTTPResp.Body.Close()
	if scoreHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/runs/{id}/score status=%d body=%s", scoreHTTPResp.StatusCode, string(scoreRaw))
	}
	var scoreHTTPBody struct {
		TraceID string `json:"trace_id"`
	}
	if err := json.Unmarshal(scoreRaw, &scoreHTTPBody); err != nil || scoreHTTPBody.TraceID != leadTraceID {
		t.Fatalf("HTTP POST /v1/runs/{id}/score returned trace_id=%q (raw=%s), want %q", scoreHTTPBody.TraceID, string(scoreRaw), leadTraceID)
	}
}

type readySignalWriter struct {
	ch chan struct{}
}

func (w readySignalWriter) Write(p []byte) (int, error) {
	select {
	case w.ch <- struct{}{}:
	default:
	}
	return len(p), nil
}

func extractSpanIDFromTraceparent(t *testing.T, tp string) trace.SpanID {
	t.Helper()
	parts := strings.Split(tp, "-")
	if len(parts) != 4 {
		t.Fatalf("invalid traceparent %q", tp)
	}
	sid, err := trace.SpanIDFromHex(parts[2])
	if err != nil {
		t.Fatalf("parse span id from %q: %v", tp, err)
	}
	return sid
}
