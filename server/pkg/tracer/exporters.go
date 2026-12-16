package tracer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	// LangfuseOTLPPath is the standard Langfuse v4 OTLP HTTP trace ingest path.
	LangfuseOTLPPath = "/api/public/otel/v1/traces"
	// LangfuseIngestionHeader declares the Langfuse OTLP ingestion schema version.
	LangfuseIngestionHeader = "x-langfuse-ingestion-version"
	// LangfuseIngestionVersion selects Langfuse v4 ingestion semantics.
	LangfuseIngestionVersion = "4"
	// DefaultOTLPTimeout caps outbound OTLP span export requests.
	DefaultOTLPTimeout = 5 * time.Second
)

type jsonlSpanRecord struct {
	TraceID      string                     `json:"trace_id"`
	SpanID       string                     `json:"span_id"`
	ParentSpanID string                     `json:"parent_span_id,omitempty"`
	Name         string                     `json:"name"`
	Kind         string                     `json:"kind"`
	StartTime    string                     `json:"start_time"`
	EndTime      string                     `json:"end_time"`
	StatusCode   string                     `json:"status_code"`
	StatusDesc   string                     `json:"status_description,omitempty"`
	Attributes   map[string]json.RawMessage `json:"attributes,omitempty"`
}

// JSONLSpanExporter appends each ended span as a compact JSON line to
// <dir>/traces-YYYY-MM-DD.jsonl for local development inspection.
type JSONLSpanExporter struct {
	dir   string
	clock func() time.Time
	mu    sync.Mutex
}

// NewJSONLSpanExporter constructs a local JSONL file span exporter writing into dir.
func NewJSONLSpanExporter(dir string, clock func() time.Time) *JSONLSpanExporter {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &JSONLSpanExporter{dir: strings.TrimSpace(dir), clock: clock}
}

// ExportSpans writes spans as newline-delimited JSON into the current UTC day's file.
func (e *JSONLSpanExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	if len(spans) == 0 {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, sp := range spans {
		rec := spanToJSONLRecord(sp)
		if err := enc.Encode(rec); err != nil {
			return fmt.Errorf("encode span jsonl: %w", err)
		}
	}
	filename := fmt.Sprintf("traces-%s.jsonl", e.clock().UTC().Format("2006-01-02"))
	path := filepath.Join(e.dir, filename)

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		return fmt.Errorf("create trace dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open trace file: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("write trace file: %w", err)
	}
	return nil
}

// Shutdown implements sdktrace.SpanExporter.
func (e *JSONLSpanExporter) Shutdown(_ context.Context) error {
	return nil
}

// LangfuseOTLPConfig configures the Langfuse v4 OTLP/HTTP JSON span exporter.
type LangfuseOTLPConfig struct {
	Endpoint   string
	PublicKey  string
	SecretKey  string
	Timeout    time.Duration
	HTTPClient *http.Client
	Policy     *netguard.OutboundPolicy
}

// LangfuseOTLPExporter exports OpenTelemetry spans over OTLP/HTTP JSON to a
// Langfuse v4 endpoint with HTTP Basic authentication and ingestion v4 header.
type LangfuseOTLPExporter struct {
	endpoint   string
	authHeader string
	client     *http.Client
}

// NewLangfuseOTLPExporter validates endpoint against SSRF/cleartext policy and
// constructs a Langfuse v4 OTLP/HTTP span exporter.
func NewLangfuseOTLPExporter(cfg LangfuseOTLPConfig) (*LangfuseOTLPExporter, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("otlp endpoint must not be empty")
	}
	if !strings.HasSuffix(endpoint, LangfuseOTLPPath) && !strings.Contains(endpoint, "/v1/traces") {
		endpoint = strings.TrimRight(endpoint, "/") + LangfuseOTLPPath
	}
	policy := netguard.OutboundPolicy{
		HasCredentials:     cfg.PublicKey != "" || cfg.SecretKey != "",
		AllowCleartextMode: netguard.BindModeLoopback,
	}
	if cfg.Policy != nil {
		policy = *cfg.Policy
	}
	if _, err := netguard.ValidateOutboundURL(endpoint, policy); err != nil {
		return nil, fmt.Errorf("invalid otlp endpoint: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultOTLPTimeout
	}
	client := newNoRedirectHTTPClient(cfg.HTTPClient, timeout)
	var authHeader string
	if cfg.PublicKey != "" || cfg.SecretKey != "" {
		token := base64.StdEncoding.EncodeToString([]byte(cfg.PublicKey + ":" + cfg.SecretKey))
		authHeader = "Basic " + token
	}
	return &LangfuseOTLPExporter{
		endpoint:   endpoint,
		authHeader: authHeader,
		client:     client,
	}, nil
}

// ExportSpans serializes spans into an OTLP/HTTP JSON ExportTraceServiceRequest
// and POSTs it to the configured Langfuse v4 OTLP endpoint.
func (e *LangfuseOTLPExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if len(spans) == 0 {
		return nil
	}
	payload, err := marshalOTLPTraceRequest(spans)
	if err != nil {
		return fmt.Errorf("marshal otlp spans: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build otlp request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(LangfuseIngestionHeader, LangfuseIngestionVersion)
	if e.authHeader != "" {
		req.Header.Set("Authorization", e.authHeader)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("post otlp spans: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("otlp export rejected with HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

// Shutdown implements sdktrace.SpanExporter.
func (e *LangfuseOTLPExporter) Shutdown(_ context.Context) error {
	return nil
}

// InstrumentedSpanExporter wraps a SpanExporter to update ExportHealth counters
// and sanitize error messages without propagating panics.
type InstrumentedSpanExporter struct {
	inner  sdktrace.SpanExporter
	health *ExportHealth
	name   string
}

// NewInstrumentedSpanExporter wraps inner with health metrics tracking.
func NewInstrumentedSpanExporter(
	inner sdktrace.SpanExporter,
	health *ExportHealth,
	redactor SecretRedactor,
	name string,
) *InstrumentedSpanExporter {
	if health == nil {
		health = ProcessExportHealth()
	}
	if redactor != nil {
		health.SetRedactor(redactor)
	}
	if strings.TrimSpace(name) == "" {
		name = "span_exporter"
	}
	return &InstrumentedSpanExporter{
		inner:  inner,
		health: health,
		name:   name,
	}
}

// ExportSpans delegates to the wrapped exporter and records success or failure.
func (e *InstrumentedSpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if len(spans) == 0 {
		return nil
	}
	err := e.inner.ExportSpans(ctx, spans)
	if err != nil {
		e.health.RecordFailure(len(spans), fmt.Sprintf("%s: %v", e.name, err))
		return err
	}
	e.health.RecordSuccess(len(spans))
	return nil
}

// Shutdown delegates to the wrapped exporter.
func (e *InstrumentedSpanExporter) Shutdown(ctx context.Context) error {
	return e.inner.Shutdown(ctx)
}

type otlpExportTraceRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []otlpKeyValue `json:"attributes,omitempty"`
}

type otlpScopeSpans struct {
	Scope otlpScope  `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpScope struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

type otlpSpan struct {
	TraceID           string         `json:"traceId"`
	SpanID            string         `json:"spanId"`
	ParentSpanID      string         `json:"parentSpanId,omitempty"`
	Name              string         `json:"name"`
	Kind              int            `json:"kind"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	EndTimeUnixNano   string         `json:"endTimeUnixNano"`
	Attributes        []otlpKeyValue `json:"attributes,omitempty"`
	Status            otlpStatus     `json:"status"`
}

type otlpStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpAnyValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	IntValue    *string  `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
}

func marshalOTLPTraceRequest(spans []sdktrace.ReadOnlySpan) ([]byte, error) {
	var resAttrs []otlpKeyValue
	if len(spans) > 0 && spans[0].Resource() != nil {
		resAttrs = toOTLPAttributes(spans[0].Resource().Attributes())
	}
	otlpSpans := make([]otlpSpan, 0, len(spans))
	scopeName := "ello-server"
	scopeVersion := ""
	for i, sp := range spans {
		if i == 0 && sp.InstrumentationScope().Name != "" {
			scopeName = sp.InstrumentationScope().Name
			scopeVersion = sp.InstrumentationScope().Version
		}
		sc := sp.SpanContext()
		var parentID string
		if sp.Parent().IsValid() {
			parentID = sp.Parent().SpanID().String()
		}
		otlpSpans = append(otlpSpans, otlpSpan{
			TraceID:           sc.TraceID().String(),
			SpanID:            sc.SpanID().String(),
			ParentSpanID:      parentID,
			Name:              sp.Name(),
			Kind:              otlpSpanKind(sp.SpanKind()),
			StartTimeUnixNano: strconv.FormatInt(sp.StartTime().UnixNano(), 10),
			EndTimeUnixNano:   strconv.FormatInt(sp.EndTime().UnixNano(), 10),
			Attributes:        toOTLPAttributes(sp.Attributes()),
			Status: otlpStatus{
				Code:    int(sp.Status().Code),
				Message: sp.Status().Description,
			},
		})
	}
	req := otlpExportTraceRequest{
		ResourceSpans: []otlpResourceSpans{{
			Resource: otlpResource{Attributes: resAttrs},
			ScopeSpans: []otlpScopeSpans{{
				Scope: otlpScope{Name: scopeName, Version: scopeVersion},
				Spans: otlpSpans,
			}},
		}},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(req); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func otlpSpanKind(k trace.SpanKind) int {
	switch k {
	case trace.SpanKindInternal:
		return 1
	case trace.SpanKindServer:
		return 2
	case trace.SpanKindClient:
		return 3
	case trace.SpanKindProducer:
		return 4
	case trace.SpanKindConsumer:
		return 5
	default:
		return 0
	}
}

func toOTLPAttributes(attrs []attribute.KeyValue) []otlpKeyValue {
	if len(attrs) == 0 {
		return nil
	}
	out := make([]otlpKeyValue, 0, len(attrs))
	for _, kv := range attrs {
		out = append(out, otlpKeyValue{
			Key:   string(kv.Key),
			Value: toOTLPAnyValue(kv.Value),
		})
	}
	return out
}

func toOTLPAnyValue(v attribute.Value) otlpAnyValue {
	switch v.Type() {
	case attribute.BOOL:
		b := v.AsBool()
		return otlpAnyValue{BoolValue: &b}
	case attribute.INT64:
		s := strconv.FormatInt(v.AsInt64(), 10)
		return otlpAnyValue{IntValue: &s}
	case attribute.FLOAT64:
		f := v.AsFloat64()
		return otlpAnyValue{DoubleValue: &f}
	default:
		s := fmt.Sprint(v.AsInterface())
		return otlpAnyValue{StringValue: &s}
	}
}

func newNoRedirectHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	if base == nil {
		return &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = timeout
	}
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

func spanToJSONLRecord(sp sdktrace.ReadOnlySpan) jsonlSpanRecord {
	sc := sp.SpanContext()
	var parentID string
	if sp.Parent().IsValid() {
		parentID = sp.Parent().SpanID().String()
	}
	attrs := make(map[string]json.RawMessage, len(sp.Attributes()))
	for _, kv := range sp.Attributes() {
		if encoded, err := json.Marshal(kv.Value.AsInterface()); err == nil {
			attrs[string(kv.Key)] = json.RawMessage(encoded)
		}
	}
	return jsonlSpanRecord{
		TraceID:      sc.TraceID().String(),
		SpanID:       sc.SpanID().String(),
		ParentSpanID: parentID,
		Name:         sp.Name(),
		Kind:         sp.SpanKind().String(),
		StartTime:    formatUTCISO(sp.StartTime()),
		EndTime:      formatUTCISO(sp.EndTime()),
		StatusCode:   sp.Status().Code.String(),
		StatusDesc:   sp.Status().Description,
		Attributes:   attrs,
	}
}
