package tracer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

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

// LangfuseOTLPConfig configures the Langfuse v4 OTLP/HTTP span exporter.
type LangfuseOTLPConfig struct {
	Endpoint   string
	PublicKey  string
	SecretKey  string
	Timeout    time.Duration
	HTTPClient *http.Client
	Policy     *netguard.OutboundPolicy
}

// LangfuseOTLPExporter exports OpenTelemetry spans over official OTLP/HTTP
// (otlptracehttp) to a Langfuse v4 endpoint with HTTP Basic authentication,
// ingestion v4 header, disabled redirects, and netguard SSRF DialContext.
type LangfuseOTLPExporter struct {
	inner   *otlptrace.Exporter
	mu      sync.Mutex
	started bool
}

// NewLangfuseOTLPExporter validates endpoint against SSRF/cleartext policy and
// constructs an official OTLP/HTTP span exporter backed by a netguard-hardened
// HTTP client (no proxies, no redirects, DNS-rebinding-safe DialContext).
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
	parsedURL, err := netguard.ValidateOutboundURL(endpoint, policy)
	if err != nil {
		return nil, fmt.Errorf("invalid otlp endpoint: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultOTLPTimeout
	}
	client := newHardenedNoRedirectHTTPClient(cfg.HTTPClient, parsedURL, timeout)

	headers := map[string]string{
		LangfuseIngestionHeader: LangfuseIngestionVersion,
	}
	if cfg.PublicKey != "" || cfg.SecretKey != "" {
		token := base64.StdEncoding.EncodeToString([]byte(cfg.PublicKey + ":" + cfg.SecretKey))
		headers["Authorization"] = "Basic " + token
	}

	inner := otlptracehttp.NewUnstarted(
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithHeaders(headers),
		otlptracehttp.WithHTTPClient(client),
		otlptracehttp.WithTimeout(timeout),
		otlptracehttp.WithCompression(otlptracehttp.NoCompression),
		otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}),
	)
	return &LangfuseOTLPExporter{inner: inner}, nil
}

// ExportSpans lazily starts the underlying OTLP/HTTP exporter with the caller's
// context and delegates span serialization and transport to OpenTelemetry.
func (e *LangfuseOTLPExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if len(spans) == 0 {
		return nil
	}
	if err := e.ensureStarted(ctx); err != nil {
		return fmt.Errorf("start otlptracehttp exporter: %w", err)
	}
	return e.inner.ExportSpans(ctx, spans)
}

func (e *LangfuseOTLPExporter) ensureStarted(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return nil
	}
	if err := e.inner.Start(ctx); err != nil {
		return err
	}
	e.started = true
	return nil
}

// Shutdown flushes and shuts down the underlying OTLP exporter if started.
func (e *LangfuseOTLPExporter) Shutdown(ctx context.Context) error {
	if e == nil || e.inner == nil {
		return nil
	}
	e.mu.Lock()
	wasStarted := e.started
	e.mu.Unlock()
	if !wasStarted {
		return nil
	}
	return e.inner.Shutdown(ctx)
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

func dialPolicyForEndpoint(target *url.URL) netguard.DialPolicy {
	return netguard.DialPolicy{
		AllowLoopback: target != nil && netguard.IsLoopbackHost(target.Hostname()),
		AllowPrivate:  false,
	}
}

func newHardenedNoRedirectHTTPClient(base *http.Client, target *url.URL, timeout time.Duration) *http.Client {
	policy := dialPolicyForEndpoint(target)
	noRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if base == nil {
		return &http.Client{
			Transport:     netguard.NewSafeHTTPTransport(min(timeout, 10*time.Second), policy),
			Timeout:       timeout,
			CheckRedirect: noRedirect,
		}
	}
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = timeout
	}
	cloned.Transport = netguard.WrapRoundTripperWithPolicy(cloned.Transport, net.DefaultResolver, policy)
	cloned.CheckRedirect = noRedirect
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
