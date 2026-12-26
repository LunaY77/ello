package tracer_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

func TestInitNoOpZeroOverhead(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prevTP) })

	// Install an active SDK provider first to verify Init(ExporterNone)
	// explicitly resets the global provider back to no-op.
	memExp := tracetest.NewInMemoryExporter()
	activeTP := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	defer func() { _ = activeTP.Shutdown(context.Background()) }()
	otel.SetTracerProvider(activeTP)
	activeCtx, activeSpan := tracer.StartSpan(context.Background(), "before.noop")
	if !activeSpan.IsRecording() || tracer.ActiveTraceID(activeCtx) == "" {
		t.Fatal("expected recording span before Init(ExporterNone)")
	}
	activeSpan.End()

	health := tracer.NewExportHealth(nil, nil)
	shutdown, err := tracer.Init(tracer.Config{
		ServiceName: "ello-test",
		Exporter:    tracer.ExporterNone,
		Health:      health,
	})
	if err != nil {
		t.Fatalf("Init(none) error = %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	noopCtx, noopSpan := tracer.StartSpan(context.Background(), "after.noop")
	noopSpan.End()
	if noopSpan.IsRecording() || tracer.ActiveTraceID(noopCtx) != "" {
		t.Fatalf("expected non-recording no-op span after Init(ExporterNone), got trace=%q", tracer.ActiveTraceID(noopCtx))
	}

	st := tracer.ActiveState()
	if st.Exporter != tracer.ExporterNone || st.LangfuseConfigured {
		t.Fatalf("unexpected state: %+v", st)
	}
	snap := health.Snapshot()
	if snap.ExportedSpans != 0 || snap.FailedExports != 0 {
		t.Fatalf("expected zero health counts, got %+v", snap)
	}
}

func TestJSONLSpanExporterAndHealth(t *testing.T) {
	dir := t.TempDir()
	health := tracer.NewExportHealth(nil, nil)
	shutdown, err := tracer.Init(tracer.Config{
		ServiceName: "ello-file-test",
		Exporter:    tracer.ExporterFile,
		FileDir:     dir,
		Health:      health,
		SyncExport:  true,
	})
	if err != nil {
		t.Fatalf("Init(file) error = %v", err)
	}
	ctx, sp := tracer.StartSpan(context.Background(), "ello.test.span", attribute.String("ello.run_id", "run_1"))
	if tid := tracer.ActiveTraceID(ctx); !tracer.IsValidTraceID(tid) {
		t.Fatalf("expected valid trace id, got %q", tid)
	}
	sp.End()
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown error = %v", err)
	}

	snap := health.Snapshot()
	if snap.ExportedSpans != 1 || snap.FailedExports != 0 || snap.LastExportAt == nil {
		t.Fatalf("unexpected export health: %+v", snap)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 jsonl trace file, got %d (err=%v)", len(entries), err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatalf("read trace file: %v", err)
	}
	if !strings.Contains(string(raw), `"name":"ello.test.span"`) {
		t.Fatalf("expected span record in jsonl, got %s", string(raw))
	}
}

func TestLangfuseOTLPExporterAndFailureRedaction(t *testing.T) {
	const (
		pubKey = "pk-lf-test-123"
		secKey = "sk-lf-super-secret-999"
	)
	var (
		mu          sync.Mutex
		gotAuth     string
		gotVersion  string
		gotPath     string
		gotBody     []byte
		failRequest bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		gotVersion = r.Header.Get(tracer.LangfuseIngestionHeader)
		gotPath = r.URL.Path
		gotBody = body
		shouldFail := failRequest
		mu.Unlock()
		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upstream failed with " + secKey))
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		respBytes, _ := proto.Marshal(&coltracepb.ExportTraceServiceResponse{})
		_, _ = w.Write(respBytes)
	}))
	defer srv.Close()

	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, secKey, pubKey)))
	health := tracer.NewExportHealth(redactor, nil)
	shutdown, err := tracer.Init(tracer.Config{
		ServiceName:       "ello-otlp-test",
		Exporter:          tracer.ExporterLangfuse,
		LangfuseBaseURL:   srv.URL,
		LangfusePublicKey: pubKey,
		LangfuseSecretKey: secKey,
		Health:            health,
		Redactor:          redactor,
		SyncExport:        true,
	})
	if err != nil {
		t.Fatalf("Init(langfuse) error = %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	_, sp := tracer.StartSpan(context.Background(), "ello.native.run", attribute.String("ello.bot_id", "bot_1"))
	sp.End()

	expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(pubKey+":"+secKey))
	mu.Lock()
	if gotAuth != expectedAuth {
		t.Fatalf("Authorization = %q, want %q", gotAuth, expectedAuth)
	}
	if gotVersion != tracer.LangfuseIngestionVersion {
		t.Fatalf("ingestion version = %q, want %q", gotVersion, tracer.LangfuseIngestionVersion)
	}
	if gotPath != tracer.LangfuseOTLPPath {
		t.Fatalf("path = %q, want %q", gotPath, tracer.LangfuseOTLPPath)
	}
	var reqPB coltracepb.ExportTraceServiceRequest
	if err := proto.Unmarshal(gotBody, &reqPB); err != nil {
		t.Fatalf("unmarshal OTLP protobuf body: %v", err)
	}
	foundSpan := false
	for _, rs := range reqPB.GetResourceSpans() {
		for _, ss := range rs.GetScopeSpans() {
			for _, spPB := range ss.GetSpans() {
				if spPB.GetName() == "ello.native.run" {
					foundSpan = true
				}
			}
		}
	}
	if !foundSpan {
		t.Fatalf("OTLP protobuf payload missing expected span 'ello.native.run': %+v", &reqPB)
	}
	failRequest = true
	mu.Unlock()

	_, sp2 := tracer.StartSpan(context.Background(), "ello.failing.span")
	sp2.End()

	snap := health.Snapshot()
	if snap.ExportedSpans != 1 || snap.FailedExports != 1 || snap.DroppedSpans != 1 {
		t.Fatalf("unexpected health after failure: %+v", snap)
	}
	if snap.LastError == nil || strings.Contains(*snap.LastError, secKey) {
		t.Fatalf("expected redacted last_error, got %v", snap.LastError)
	}
}

func TestSanitizeLangfuseBaseURLAndScoresClient(t *testing.T) {
	clean := tracer.SanitizeLangfuseBaseURL("https://user:pass@cloud.langfuse.com/sub/?token=abc#frag")
	if clean == nil || *clean != "https://cloud.langfuse.com/sub" {
		t.Fatalf("unexpected sanitized URL: %v", clean)
	}
	tmpl := tracer.LangfuseTraceURLTemplate(clean)
	if tmpl == nil || *tmpl != "https://cloud.langfuse.com/sub/trace/{trace_id}" {
		t.Fatalf("unexpected trace template: %v", tmpl)
	}

	const secKey = "sk-lf-score-secret"
	var failMode bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tracer.LangfuseScoresAPIPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if failMode {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway leak " + secKey))
			return
		}
		var payload struct {
			TraceID  string `json:"traceId"`
			DataType string `json:"dataType"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if payload.TraceID != "trace_abc" || payload.DataType != "BOOLEAN" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"score_remote_1"}`))
	}))
	defer srv.Close()

	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, secKey)))
	client, err := tracer.NewLangfuseScoresClient(tracer.LangfuseScoresConfig{
		BaseURL:   srv.URL,
		PublicKey: "pk-lf-1",
		SecretKey: secKey,
		Timeout:   2 * time.Second,
		Redactor:  redactor,
	})
	if err != nil {
		t.Fatalf("NewLangfuseScoresClient error = %v", err)
	}

	res := client.SubmitScore(context.Background(), tracer.ScoreSubmission{
		TraceID:  "trace_abc",
		Name:     "user_feedback",
		Value:    true,
		DataType: tracer.ScoreDataTypeBoolean,
		ScoreID:  "score_local_1",
	})
	if !res.Delivered || res.ScoreID != "score_remote_1" || res.Error != nil {
		t.Fatalf("unexpected delivered score result: %+v", res)
	}

	failMode = true
	resFail := client.SubmitScore(context.Background(), tracer.ScoreSubmission{
		TraceID:  "trace_abc",
		Name:     "user_feedback",
		Value:    1.0,
		DataType: tracer.ScoreDataTypeNumeric,
		ScoreID:  "score_local_2",
	})
	if resFail.Delivered || resFail.Error == nil || strings.Contains(*resFail.Error, secKey) {
		t.Fatalf("expected degraded redacted error, got %+v", resFail)
	}
}

func TestTracerBlocksHTTPRedirectSSRF(t *testing.T) {
	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ssrf_target"}`))
	}))
	defer targetSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirectSrv.Close()

	otlpExp, err := tracer.NewLangfuseOTLPExporter(tracer.LangfuseOTLPConfig{
		Endpoint:  redirectSrv.URL + tracer.LangfuseOTLPPath,
		PublicKey: "pk-lf-redir",
		SecretKey: "sk-lf-redir",
		Timeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewLangfuseOTLPExporter error = %v", err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(otlpExp))
	_, sp := tp.Tracer("test").Start(context.Background(), "redirect_probe")
	sp.End()
	_ = tp.Shutdown(context.Background())

	if got := targetHits.Load(); got != 0 {
		t.Fatalf("OTLP exporter followed HTTP 302 redirect to target (%d hits)", got)
	}

	scoresClient, err := tracer.NewLangfuseScoresClient(tracer.LangfuseScoresConfig{
		BaseURL:   redirectSrv.URL,
		PublicKey: "pk-lf-redir",
		SecretKey: "sk-lf-redir",
		Timeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewLangfuseScoresClient error = %v", err)
	}
	res := scoresClient.SubmitScore(context.Background(), tracer.ScoreSubmission{
		TraceID:  "trace_redir",
		Name:     "user_feedback",
		Value:    true,
		DataType: tracer.ScoreDataTypeBoolean,
		ScoreID:  "score_redir_1",
	})
	if res.Delivered || res.Error == nil {
		t.Fatalf("expected HTTP 302 redirect to be rejected by scores client, got %+v", res)
	}
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("scores client followed HTTP 302 redirect to target (%d hits)", got)
	}
}

func TestScoresClientRejectsInvalidScoreValuesWithoutZeroing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"should_not_send"}`))
	}))
	defer srv.Close()

	client, err := tracer.NewLangfuseScoresClient(tracer.LangfuseScoresConfig{
		BaseURL:   srv.URL,
		PublicKey: "pk-lf-val",
		SecretKey: "sk-lf-val",
		Timeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewLangfuseScoresClient: %v", err)
	}

	invalidCases := []tracer.ScoreSubmission{
		{TraceID: "t1", Name: "bad_num", Value: "not-a-number", DataType: tracer.ScoreDataTypeNumeric},
		{TraceID: "t1", Name: "bad_bool", Value: "maybe", DataType: tracer.ScoreDataTypeBoolean},
		{TraceID: "t1", Name: "bad_bool_int", Value: 2, DataType: tracer.ScoreDataTypeBoolean},
		{TraceID: "t1", Name: "bad_cat", Value: "", DataType: tracer.ScoreDataTypeCategorical},
		{TraceID: "t1", Name: "bad_type", Value: 1, DataType: tracer.ScoreDataType("UNKNOWN")},
	}
	for _, sub := range invalidCases {
		res := client.SubmitScore(context.Background(), sub)
		if res.Delivered || res.Error == nil {
			t.Errorf("SubmitScore(%s) = %+v, want Delivered=false with explicit error", sub.Name, res)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests for invalid scores, got %d", hits.Load())
	}
}

func TestNewHertzSuiteCreatesRealServerTracerAndMiddleware(t *testing.T) {
	opt, mwFn := tracer.NewHertzSuite()
	if opt.F == nil || mwFn == nil {
		t.Fatal("expected non-nil server option and middleware from NewHertzSuite")
	}
	h := server.New(opt, server.WithTransport(standard.NewTransporter))
	h.Use(mwFn)
	h.GET("/ping", func(_ context.Context, c *app.RequestContext) {
		c.String(consts.StatusOK, "pong")
	})
	w := ut.PerformRequest(h.Engine, consts.MethodGet, "/ping", nil)
	if w.Code != http.StatusOK || w.Body.String() != "pong" {
		t.Fatalf("GET /ping = (%d, %q), want (200, pong)", w.Code, w.Body.String())
	}
}

func TestExporterBothFileAndLangfuseWithEnvResolution(t *testing.T) {
	defaultDir := filepath.Join(t.TempDir(), "default-traces")
	customDir := filepath.Join(t.TempDir(), "custom-traces")

	// 1. Providing DefaultFileDir alone MUST NOT enable file export when no
	// exporter or Langfuse endpoint is configured.
	t.Setenv("ELLO_TELEMETRY_EXPORTER", "")
	t.Setenv("ELLO_TELEMETRY_CONTENT_POLICY", "")
	t.Setenv("ELLO_TELEMETRY_FILE_DIR", "")
	t.Setenv("LANGFUSE_BASE_URL", "")
	t.Setenv("LANGFUSE_PUBLIC_KEY", "")
	t.Setenv("LANGFUSE_SECRET_KEY", "")

	shutdownNone, err := tracer.Init(tracer.Config{
		ServiceName:    "ello-default-none",
		DefaultFileDir: defaultDir,
	})
	if err != nil {
		t.Fatalf("Init(default none): %v", err)
	}
	_ = shutdownNone(context.Background())
	if st := tracer.ActiveState(); st.Exporter != tracer.ExporterNone || tracer.CurrentContentPolicy() != tracer.ContentPolicyMetadata {
		t.Fatalf("expected default ExporterNone + metadata policy, got %+v", st)
	}

	// 2. Invalid content policy fails closed with an explicit error.
	if _, err := tracer.Init(tracer.Config{
		Exporter:      tracer.ExporterNone,
		ContentPolicy: tracer.ContentPolicy("invalid_policy"),
	}); err == nil {
		t.Fatal("expected Init to reject unsupported content policy")
	}

	// 3. ELLO_TELEMETRY_EXPORTER=file uses DefaultFileDir when FileDir is unset.
	t.Setenv("ELLO_TELEMETRY_EXPORTER", "file")
	t.Setenv("ELLO_TELEMETRY_CONTENT_POLICY", "none")
	healthFile := tracer.NewExportHealth(nil, nil)
	shutdownFile, err := tracer.Init(tracer.Config{
		ServiceName:    "ello-file-default",
		DefaultFileDir: defaultDir,
		Health:         healthFile,
		SyncExport:     true,
	})
	if err != nil {
		t.Fatalf("Init(env file): %v", err)
	}
	_, spFile := tracer.StartSpan(context.Background(), "ello.file.default")
	spFile.End()
	_ = shutdownFile(context.Background())
	if tracer.CurrentContentPolicy() != tracer.ContentPolicyNone {
		t.Fatalf("CurrentContentPolicy = %q, want none", tracer.CurrentContentPolicy())
	}
	entries, err := os.ReadDir(defaultDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 jsonl trace file in DefaultFileDir, got %d (err=%v)", len(entries), err)
	}

	// 4. ELLO_TELEMETRY_EXPORTER=both exports to BOTH local JSONL and Langfuse OTLP.
	var otlpHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tracer.LangfuseOTLPPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		otlpHits.Add(1)
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		respBytes, _ := proto.Marshal(&coltracepb.ExportTraceServiceResponse{})
		_, _ = w.Write(respBytes)
	}))
	defer srv.Close()

	t.Setenv("ELLO_TELEMETRY_EXPORTER", "both")
	t.Setenv("ELLO_TELEMETRY_CONTENT_POLICY", "full")
	t.Setenv("ELLO_TELEMETRY_FILE_DIR", customDir)
	t.Setenv("LANGFUSE_BASE_URL", srv.URL)
	t.Setenv("LANGFUSE_PUBLIC_KEY", "pk-lf-both")
	t.Setenv("LANGFUSE_SECRET_KEY", "sk-lf-both-secret")

	healthBoth := tracer.NewExportHealth(nil, nil)
	shutdownBoth, err := tracer.Init(tracer.Config{
		ServiceName: "ello-both",
		Health:      healthBoth,
		SyncExport:  true,
	})
	if err != nil {
		t.Fatalf("Init(both): %v", err)
	}
	defer func() { _ = shutdownBoth(context.Background()) }()

	st := tracer.ActiveState()
	if st.Exporter != tracer.ExporterBoth || !st.LangfuseConfigured || tracer.CurrentContentPolicy() != tracer.ContentPolicyFull {
		t.Fatalf("unexpected both state: %+v", st)
	}

	_, spBoth := tracer.StartSpan(context.Background(), "ello.both.span")
	spBoth.End()

	if otlpHits.Load() != 1 {
		t.Fatalf("expected 1 OTLP export hit in both mode, got %d", otlpHits.Load())
	}
	bothFiles, err := os.ReadDir(customDir)
	if err != nil || len(bothFiles) != 1 {
		t.Fatalf("expected 1 JSONL file in customDir, got %d (err=%v)", len(bothFiles), err)
	}
	raw, err := os.ReadFile(filepath.Join(customDir, bothFiles[0].Name()))
	if err != nil || !strings.Contains(string(raw), `"name":"ello.both.span"`) {
		t.Fatalf("expected ello.both.span in JSONL file, got %q (err=%v)", string(raw), err)
	}
	if snap := healthBoth.Snapshot(); snap.ExportedSpans != 2 || snap.FailedExports != 0 {
		t.Fatalf("expected 2 exported spans across both backends, got %+v", snap)
	}
}

func TestSpanAttributeRedactorScrubAndTruncation(t *testing.T) {
	const (
		dynSecret     = "dyn-runtime-secret-token-987654"
		apiKey        = "sk-ant-api03-secretvalue1234567890abcdef"
		bearerTok     = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signaturevalue"
		basicTok      = "dXNlcjpzdXBlcnNlY3JldHBhc3N3b3Jk"
		pemKey        = "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAtestkeymaterial\n-----END RSA PRIVATE KEY-----"
		envSecret     = "OPENAI_API_KEY=sk-proj-envsecretvalue9876543210"
		runToken      = "ert_0123456789abcdef0123456789"
		lfPubShort    = "pk-lf-12345678"
		lfSecShort    = "sk-lf-87654321"
		dynLangfusePK = "custom-selfhosted-lf-pub-9911"
		dynLangfuseSK = "custom-selfhosted-lf-sec-8822"
	)
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, dynSecret)))
	shutdown, err := tracer.Init(tracer.Config{
		Exporter:          tracer.ExporterNone,
		ContentPolicy:     tracer.ContentPolicyFull,
		LangfusePublicKey: dynLangfusePK,
		LangfuseSecretKey: dynLangfuseSK,
		Redactor:          redactor,
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	rawText := strings.Join([]string{
		"dynamic=" + dynSecret,
		"key=" + apiKey,
		"Authorization: Bearer " + bearerTok,
		"Authorization: Basic " + basicTok,
		pemKey,
		envSecret,
		"token=" + runToken,
		"lf_pub=" + lfPubShort,
		"lf_sec=" + lfSecShort,
		"dyn_lf_pub=" + dynLangfusePK,
		"dyn_lf_sec=" + dynLangfuseSK,
		"ELLO_RUN_TOKEN=envrunsecretvalue99",
		"LANGFUSE_PUBLIC_KEY=envlfpubsecret88",
	}, "\n")
	scrubbed := tracer.RedactSpanText(rawText)
	for _, secret := range []string{
		dynSecret, apiKey, bearerTok, basicTok,
		"MIIEpAIBAAKCAQEAtestkeymaterial",
		"sk-proj-envsecretvalue9876543210",
		runToken, lfPubShort, lfSecShort,
		dynLangfusePK, dynLangfuseSK,
		"envrunsecretvalue99", "envlfpubsecret88",
	} {
		if strings.Contains(scrubbed, secret) {
			t.Fatalf("RedactSpanText leaked secret %q in output:\n%s", secret, scrubbed)
		}
	}

	// Structured tool arguments, escaped JSON string literals, nested JSON
	// payloads, and tool results scrub sensitive JSON keys cleanly.
	argsOut := tracer.RedactToolArguments(`{"password":"my-secret-password","api_key":"abc123456","run_token":"rt-secret-111","command":"echo hi"}`)
	if strings.Contains(argsOut, "my-secret-password") || strings.Contains(argsOut, "abc123456") || strings.Contains(argsOut, "rt-secret-111") || !strings.Contains(argsOut, "echo hi") {
		t.Fatalf("unexpected RedactToolArguments output: %s", argsOut)
	}
	escapedArgs := `"{\"password\":\"escaped-pass-123\",\"nested\":{\"secret\":\"escaped-sec-456\",\"pwd\":\"escaped-pwd-789\",\"device_token\":\"escaped-dev-000\"},\"safe\":\"keep\"}"`
	escapedOut := tracer.RedactToolArguments(escapedArgs)
	for _, leak := range []string{"escaped-pass-123", "escaped-sec-456", "escaped-pwd-789", "escaped-dev-000"} {
		if strings.Contains(escapedOut, leak) {
			t.Fatalf("RedactToolArguments(escaped JSON) leaked %q in output: %s", leak, escapedOut)
		}
	}
	if !strings.Contains(escapedOut, "keep") {
		t.Fatalf("RedactToolArguments(escaped JSON) dropped non-secret field: %s", escapedOut)
	}
	rawJSONArgs := json.RawMessage(`{"payload":"{\"secret\":\"inline-sec-321\",\"run_token\":\"inline-rt-654\"}"}`)
	rawJSONOut := tracer.RedactToolArguments(rawJSONArgs)
	if strings.Contains(rawJSONOut, "inline-sec-321") || strings.Contains(rawJSONOut, "inline-rt-654") {
		t.Fatalf("RedactToolArguments(nested JSON string) leaked secret: %s", rawJSONOut)
	}
	resOut := tracer.RedactToolResult("bash", json.RawMessage(`{"access_token":"tok-secret-999","output":"ok Bearer `+bearerTok+`"}`))
	if strings.Contains(resOut, "tok-secret-999") || strings.Contains(resOut, bearerTok) || !strings.Contains(resOut, "ok") {
		t.Fatalf("unexpected RedactToolResult output: %s", resOut)
	}

	// Secret straddling truncation boundary must be fully scrubbed BEFORE cutting.
	straddling := strings.Repeat("a", 50) + dynSecret + strings.Repeat("b", 100)
	truncated := tracer.RedactSpanText(straddling, 64)
	if len(truncated) > 64 {
		t.Fatalf("expected truncated length <= 64, got %d (%q)", len(truncated), truncated)
	}
	if strings.Contains(truncated, "dyn-runtime") || !strings.HasSuffix(truncated, "...[truncated]") {
		t.Fatalf("expected fully scrubbed truncated output, got %q", truncated)
	}

	// RecordRedactedError must scrub both span exception events and status description.
	memExp := tracetest.NewInMemoryExporter()
	prevTP := otel.GetTracerProvider()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	otel.SetTracerProvider(tp)
	defer func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
	}()
	_, errSpan := tracer.StartSpan(context.Background(), "ello.err.redaction")
	tracer.RecordRedactedError(errSpan, errors.New("upstream failed key="+apiKey+" Authorization: Bearer "+bearerTok))
	errSpan.End()

	spans := memExp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	gotSpan := spans[0]
	if gotSpan.Status.Code != codes.Error || strings.Contains(gotSpan.Status.Description, apiKey) || strings.Contains(gotSpan.Status.Description, bearerTok) {
		t.Fatalf("RecordRedactedError leaked secret in status: %+v", gotSpan.Status)
	}
	if len(gotSpan.Events) == 0 {
		t.Fatal("expected RecordRedactedError to record an exception event")
	}
	for _, ev := range gotSpan.Events {
		for _, kv := range ev.Attributes {
			val := kv.Value.String()
			if strings.Contains(val, apiKey) || strings.Contains(val, bearerTok) {
				t.Fatalf("RecordRedactedError leaked secret in event %q attr %q = %q", ev.Name, kv.Key, val)
			}
		}
	}
}

func TestGlobalW3CPropagatorInjectExtractAndMalformedFallback(t *testing.T) {
	memExp := tracetest.NewInMemoryExporter()
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	shutdown, err := tracer.Init(tracer.Config{Exporter: tracer.ExporterNone})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	defer func() { _ = tp.Shutdown(context.Background()) }()
	otel.SetTracerProvider(tp)

	fields := otel.GetTextMapPropagator().Fields()
	joined := strings.Join(fields, ",")
	if !strings.Contains(joined, "traceparent") || !strings.Contains(joined, "baggage") {
		t.Fatalf("expected global W3C propagator fields, got %v", fields)
	}

	parentCtx, parentSpan := tracer.StartSpan(context.Background(), "parent.op")
	if tracer.HasRemoteParent(parentCtx) {
		t.Fatal("local root span must not report HasRemoteParent == true")
	}
	parentSC := parentSpan.SpanContext()
	headerTP, headerTS := tracer.InjectTraceHeaders(parentCtx)
	if !strings.Contains(headerTP, parentSC.TraceID().String()) || !strings.Contains(headerTP, parentSC.SpanID().String()) {
		t.Fatalf("unexpected injected traceparent %q (parent=%s/%s)", headerTP, parentSC.TraceID(), parentSC.SpanID())
	}

	extractedCtx := tracer.ExtractTraceContext(context.Background(), headerTP, headerTS)
	if !tracer.HasRemoteParent(extractedCtx) {
		t.Fatal("extracted remote context must report HasRemoteParent == true")
	}
	childCtx, childSpan := tracer.StartSpan(extractedCtx, "child.op")
	if !tracer.HasRemoteParent(childCtx) {
		t.Fatal("local span created from extracted remote parent must report HasRemoteParent == true")
	}
	childSC := childSpan.SpanContext()
	childSpan.End()
	parentSpan.End()

	if childSC.TraceID() != parentSC.TraceID() {
		t.Fatalf("child TraceID = %s, want parent TraceID %s", childSC.TraceID(), parentSC.TraceID())
	}

	// Malformed traceparent safely degrades to a fresh root trace with zero errors.
	malformedCtx := tracer.ExtractTraceContext(parentCtx, "not-a-valid-traceparent", "")
	_, freshSpan := tracer.StartSpan(malformedCtx, "fresh.root")
	freshSC := freshSpan.SpanContext()
	freshSpan.End()
	if !freshSC.IsValid() || freshSC.TraceID() == parentSC.TraceID() {
		t.Fatalf("expected fresh root trace for malformed traceparent, got %s (parent=%s)", freshSC.TraceID(), parentSC.TraceID())
	}

	spans := memExp.GetSpans()
	byName := make(map[string]tracetest.SpanStub, len(spans))
	for _, s := range spans {
		byName[s.Name] = s
	}
	childStub, ok := byName["child.op"]
	if !ok || childStub.Parent.SpanID() != parentSC.SpanID() {
		t.Fatalf("expected child.op ParentSpanID=%s, got %+v", parentSC.SpanID(), childStub.Parent)
	}
	if freshStub := byName["fresh.root"]; freshStub.Parent.IsValid() {
		t.Fatalf("expected fresh.root to have no parent span, got %+v", freshStub.Parent)
	}
}

func TestRecordRedactedErrorTypedAttributesAndUnwrapScrubbing(t *testing.T) {
	const dynSec = "sk-ant-api03-wrappedsecret1234567890abcdef"
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, dynSec)))
	shutdown, err := tracer.Init(tracer.Config{
		Exporter:      tracer.ExporterNone,
		ContentPolicy: tracer.ContentPolicyFull,
		Redactor:      redactor,
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	memExp := tracetest.NewInMemoryExporter()
	prevTP := otel.GetTracerProvider()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(memExp))
	otel.SetTracerProvider(tp)
	defer func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
	}()

	// 1. Typed *errno.Error preserves *errno.Error exception.type, emits error.type/ello.error.*/langfuse metadata, and scrubs wrapped cause.
	_, spErrno := tracer.StartSpan(context.Background(), "typed.errno")
	appErr := errno.ConnectorAuthError.
		WithMessage("GitHub auth rejected").
		WithCause(errors.New("token failed: "+dynSec)).
		WithDiagnosis(errno.CategoryUpstream, errno.StageConnectorIO, "github_auth_failed")
	tracer.RecordRedactedError(spErrno, appErr)
	spErrno.End()

	// 2. Typed *agent.RuntimeError preserves *agent.RuntimeError exception.type and maps code attributes.
	_, spAgent := tracer.StartSpan(context.Background(), "typed.agent")
	rtErr := &agent.RuntimeError{
		Kind:      agent.ErrKindRateLimited,
		Message:   "429 upstream key=" + dynSec,
		Retryable: true,
	}
	tracer.RecordRedactedError(spAgent, rtErr)
	spAgent.End()

	spans := memExp.GetSpans()
	byName := make(map[string]tracetest.SpanStub, len(spans))
	for _, s := range spans {
		byName[s.Name] = s
	}

	assertAttrs := func(t *testing.T, sp tracetest.SpanStub, wantExType string, wantAttrs map[string]string) {
		t.Helper()
		if sp.Status.Code != codes.Error || strings.Contains(sp.Status.Description, dynSec) {
			t.Fatalf("span %s bad status: %+v", sp.Name, sp.Status)
		}
		got := make(map[string]string, len(sp.Attributes))
		for _, kv := range sp.Attributes {
			got[string(kv.Key)] = kv.Value.String()
		}
		for k, want := range wantAttrs {
			if got[k] != want {
				t.Fatalf("span %s attr %q = %q, want %q (all=%+v)", sp.Name, k, got[k], want, got)
			}
		}
		if len(sp.Events) == 0 {
			t.Fatalf("span %s missing exception event", sp.Name)
		}
		evAttrs := make(map[string]string)
		for _, kv := range sp.Events[0].Attributes {
			evAttrs[string(kv.Key)] = kv.Value.String()
		}
		if evAttrs["exception.type"] != wantExType {
			t.Fatalf("span %s exception.type = %q, want %q", sp.Name, evAttrs["exception.type"], wantExType)
		}
		if strings.Contains(evAttrs["exception.message"], dynSec) {
			t.Fatalf("span %s leaked secret in exception.message: %q", sp.Name, evAttrs["exception.message"])
		}
	}

	assertAttrs(t, byName["typed.errno"], "*errno.Error", map[string]string{
		"error.type":          errno.ConnectorAuthError.Code,
		"ello.error.code":     errno.ConnectorAuthError.Code,
		"ello.error.origin":   string(errno.OriginUpstream),
		"ello.error.category": string(errno.CategoryUpstream),
		"ello.error.stage":    string(errno.StageConnectorIO),
		"ello.error.reason":   "github_auth_failed",
		"langfuse.observation.metadata.ello_error_code":     errno.ConnectorAuthError.Code,
		"langfuse.observation.metadata.ello_error_stage":    string(errno.StageConnectorIO),
		"langfuse.observation.metadata.ello_error_reason":   "github_auth_failed",
		"langfuse.observation.metadata.ello_error_category": string(errno.CategoryUpstream),
	})
	assertAttrs(t, byName["typed.agent"], "*agent.RuntimeError", map[string]string{
		"error.type":        errno.UpstreamRateLimited.Code,
		"ello.error.code":   errno.UpstreamRateLimited.Code,
		"ello.error.reason": string(agent.ErrKindRateLimited),
		"langfuse.observation.metadata.ello_error_code": errno.UpstreamRateLimited.Code,
	})
}

type unhashableValueError struct {
	tags  []string
	meta  map[string]string
	msg   string
	cause error
}

func (e unhashableValueError) Error() string {
	if e.cause != nil {
		return e.msg + ": " + e.cause.Error()
	}
	return e.msg
}

func (e unhashableValueError) Unwrap() error { return e.cause }

type cyclicError struct {
	msg  string
	next error
}

func (e *cyclicError) Error() string { return e.msg }
func (e *cyclicError) Unwrap() error { return e.next }

func TestRedactErrorMessageUnhashableAndMultiBranchJoin(t *testing.T) {
	const (
		secA = "sk-branch-alpha-secret-9988776655"
		secB = "sk-branch-beta-secret-1122334455"
		secU = "sk-unhashable-secret-abcdef123456"
	)
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(
		eventbus.NewInMemorySecretRegistry(16, 4, secA, secB, secU),
	))
	shutdown, err := tracer.Init(tracer.Config{
		Exporter:      tracer.ExporterNone,
		ContentPolicy: tracer.ContentPolicyFull,
		Redactor:      redactor,
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	// 1. Value-receiver unhashable error (contains slice + map) must NEVER panic.
	unhashable := unhashableValueError{
		tags:  []string{"db", "retry"},
		meta:  map[string]string{"op": "query"},
		msg:   "unhashable wrapper",
		cause: errors.New("inner secret=" + secU),
	}
	gotUnhashable := tracer.RedactErrorMessage(unhashable)
	if strings.Contains(gotUnhashable, secU) {
		t.Fatalf("unhashable error leaked secret: %q", gotUnhashable)
	}
	if !strings.Contains(gotUnhashable, "unhashable wrapper") {
		t.Fatalf("unexpected redacted unhashable message: %q", gotUnhashable)
	}

	// 2. errors.Join multi-branch error tree scrubs secrets across every branch.
	joined := errors.Join(
		unhashableValueError{tags: []string{"a"}, msg: "branch A token=" + secA},
		errors.New("branch B token="+secB),
	)
	wrappedJoined := fmt.Errorf("aggregate failure: %w", joined)
	gotJoined := tracer.RedactErrorMessage(wrappedJoined)
	for _, sec := range []string{secA, secB} {
		if strings.Contains(gotJoined, sec) {
			t.Fatalf("errors.Join redaction leaked %q in %q", sec, gotJoined)
		}
	}
	if !strings.Contains(gotJoined, "branch A") || !strings.Contains(gotJoined, "branch B") {
		t.Fatalf("expected both branches preserved after scrubbing, got %q", gotJoined)
	}

	// 3. Cyclic unwrap chains terminate safely under the bounded depth guard.
	c1 := &cyclicError{msg: "cycle leak=" + secA}
	c2 := &cyclicError{msg: "cycle step", next: c1}
	c1.next = c2
	gotCycle := tracer.RedactErrorMessage(c1)
	if strings.Contains(gotCycle, secA) {
		t.Fatalf("cyclic error leaked secret: %q", gotCycle)
	}
}
