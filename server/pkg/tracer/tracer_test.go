package tracer_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

func TestInitNoOpZeroOverhead(t *testing.T) {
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
