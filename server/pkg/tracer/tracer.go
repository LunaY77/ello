// Package tracer initializes OpenTelemetry tracing with zero overhead when no
// exporter is configured, registers the global W3C TraceContext/Baggage
// propagator, exports spans to local JSONL, Langfuse OTLP/HTTP, or both,
// redacts span payloads via SpanAttributeRedactor, tracks sanitized export
// health, and forwards run scores to Langfuse.
package tracer

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"
	serverconfig "github.com/cloudwego/hertz/pkg/common/config"
	hertztracing "github.com/hertz-contrib/obs-opentelemetry/tracing"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// ExporterKind selects the active OpenTelemetry span export destination.
type ExporterKind string

// Supported OpenTelemetry span exporters.
const (
	ExporterNone     ExporterKind = "none"
	ExporterFile     ExporterKind = "file"
	ExporterLangfuse ExporterKind = "langfuse"
	ExporterBoth     ExporterKind = "both"
)

// ContentPolicy controls whether prompt/completion and tool payloads are
// attached to OpenTelemetry spans.
type ContentPolicy string

// Supported tracing content recording policies.
const (
	ContentPolicyMetadata ContentPolicy = "metadata"
	ContentPolicyFull     ContentPolicy = "full"
	ContentPolicyNone     ContentPolicy = "none"
)

// Config controls OpenTelemetry tracing and Langfuse OTLP initialization.
type Config struct {
	ServiceName       string
	Exporter          ExporterKind
	ContentPolicy     ContentPolicy
	OTLPEndpoint      string
	LangfuseBaseURL   string
	LangfusePublicKey string
	LangfuseSecretKey string
	FileDir           string
	// DefaultFileDir is used as the local JSONL trace directory only when
	// Exporter resolves to ExporterFile or ExporterBoth and FileDir is empty.
	// Providing DefaultFileDir alone does not activate file exporting.
	DefaultFileDir string
	HTTPClient     *http.Client
	Health         *ExportHealth
	Redactor       SecretRedactor
	SyncExport     bool
}

// ShutdownFunc flushes pending spans during graceful server shutdown.
type ShutdownFunc func(ctx context.Context) error

// StateSnapshot reports the active runtime tracer configuration (secret-free).
type StateSnapshot struct {
	Exporter           ExporterKind
	ContentPolicy      ContentPolicy
	LangfuseConfigured bool
	LangfuseBaseURL    *string
}

var (
	activeStateMu sync.RWMutex
	activeState   = StateSnapshot{
		Exporter:      ExporterNone,
		ContentPolicy: ContentPolicyMetadata,
	}
)

// ActiveState returns the current process-level secret-free tracing state.
func ActiveState() StateSnapshot {
	activeStateMu.RLock()
	defer activeStateMu.RUnlock()
	return StateSnapshot{
		Exporter:           activeState.Exporter,
		ContentPolicy:      activeState.ContentPolicy,
		LangfuseConfigured: activeState.LangfuseConfigured,
		LangfuseBaseURL:    cloneStringPtr(activeState.LangfuseBaseURL),
	}
}

// CurrentContentPolicy returns the active process-level span content recording
// policy ("none", "metadata", or "full"), defaulting to ContentPolicyMetadata.
func CurrentContentPolicy() ContentPolicy {
	st := ActiveState()
	if st.ContentPolicy == "" {
		return ContentPolicyMetadata
	}
	return st.ContentPolicy
}

// NewW3CPropagator returns the composite W3C TraceContext + Baggage propagator
// registered globally by Init.
func NewW3CPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

func activePropagator() propagation.TextMapPropagator {
	prop := otel.GetTextMapPropagator()
	if prop != nil && len(prop.Fields()) > 0 {
		return prop
	}
	return NewW3CPropagator()
}

// InjectTraceHeaders serializes the active SpanContext in ctx into W3C
// traceparent (and optional tracestate) header values via the globally
// registered TextMapPropagator. Returns empty strings when ctx carries no
// valid SpanContext.
func InjectTraceHeaders(ctx context.Context) (traceparent, tracestate string) {
	if ctx == nil || !trace.SpanContextFromContext(ctx).IsValid() {
		return "", ""
	}
	carrier := propagation.MapCarrier{}
	activePropagator().Inject(ctx, carrier)
	return strings.TrimSpace(carrier["traceparent"]), strings.TrimSpace(carrier["tracestate"])
}

// HasRemoteParent reports whether ctx carries a propagated remote trace —
// either directly via an extracted remote SpanContext or via an active local
// SDK span whose parent SpanContext is remote (such as an HTTP server span
// created from an inbound W3C traceparent header).
func HasRemoteParent(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() && sc.IsRemote() {
		return true
	}
	if ro, ok := trace.SpanFromContext(ctx).(sdktrace.ReadOnlySpan); ok {
		parent := ro.Parent()
		return parent.IsValid() && parent.IsRemote()
	}
	return false
}

// ExtractTraceContext restores a remote W3C TraceContext (and optional
// tracestate) onto ctx via the globally registered TextMapPropagator.
// When traceparent is empty, ctx is returned unchanged. When traceparent is
// non-empty but malformed, any inherited span context is cleared so the caller
// safely degrades to starting a new root trace without returning an error.
func ExtractTraceContext(ctx context.Context, traceparent, tracestate string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	tp := strings.TrimSpace(traceparent)
	if tp == "" {
		return ctx
	}
	carrier := propagation.MapCarrier{
		"traceparent": tp,
	}
	if ts := strings.TrimSpace(tracestate); ts != "" {
		carrier["tracestate"] = ts
	}
	cleanParent := trace.ContextWithSpanContext(ctx, trace.SpanContext{})
	return activePropagator().Extract(cleanParent, carrier)
}

// Init initializes OpenTelemetry tracing and registers the global W3C
// TraceContext + Baggage TextMapPropagator. When no exporter or endpoint is
// configured, it runs in zero-overhead no-op mode without allocating an SDK
// TracerProvider or background batch goroutines.
func Init(cfg Config) (ShutdownFunc, error) {
	otel.SetTextMapPropagator(NewW3CPropagator())

	resolved := resolveConfig(cfg)
	if err := validateContentPolicy(resolved.ContentPolicy); err != nil {
		return nil, err
	}
	setActiveSpanRedactor(resolved.Redactor, resolved.LangfusePublicKey, resolved.LangfuseSecretKey)
	effectiveRedactor := composeSecretRedactor(resolved.Redactor, resolved.LangfusePublicKey, resolved.LangfuseSecretKey)
	resolved.Redactor = effectiveRedactor

	health := resolved.Health
	if health == nil {
		health = ProcessExportHealth()
	}
	if effectiveRedactor != nil {
		health.SetRedactor(effectiveRedactor)
	}

	if resolved.Exporter == ExporterNone {
		otel.SetTracerProvider(noop.NewTracerProvider())
		setActiveState(StateSnapshot{
			Exporter:      ExporterNone,
			ContentPolicy: resolved.ContentPolicy,
		})
		return func(context.Context) error { return nil }, nil
	}

	exporters, err := buildExporters(resolved, health)
	if err != nil {
		return nil, err
	}
	serviceName := strings.TrimSpace(resolved.ServiceName)
	if serviceName == "" {
		serviceName = "ello-server"
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", serviceName),
	)
	tpOpts := make([]sdktrace.TracerProviderOption, 0, 1+len(exporters))
	tpOpts = append(tpOpts, sdktrace.WithResource(res))
	for _, exp := range exporters {
		if resolved.SyncExport {
			tpOpts = append(tpOpts, sdktrace.WithSyncer(exp))
		} else {
			tpOpts = append(tpOpts, sdktrace.WithBatcher(exp))
		}
	}
	tp := sdktrace.NewTracerProvider(tpOpts...)
	otel.SetTracerProvider(tp)

	usesLangfuse := resolved.Exporter == ExporterLangfuse || resolved.Exporter == ExporterBoth
	sanitizedBase := SanitizeLangfuseBaseURL(resolved.LangfuseBaseURL)
	if sanitizedBase == nil && usesLangfuse {
		sanitizedBase = SanitizeLangfuseBaseURL(strings.TrimSuffix(resolved.OTLPEndpoint, LangfuseOTLPPath))
	}
	setActiveState(StateSnapshot{
		Exporter:           resolved.Exporter,
		ContentPolicy:      resolved.ContentPolicy,
		LangfuseConfigured: usesLangfuse && sanitizedBase != nil,
		LangfuseBaseURL:    sanitizedBase,
	})
	return tp.Shutdown, nil
}

// NewHertzSuite constructs the official hertz-contrib/obs-opentelemetry server
// tracer option and Hertz middleware pair. When no OTel SDK provider is
// installed globally, it runs in zero-overhead no-op mode.
func NewHertzSuite(opts ...hertztracing.Option) (serverconfig.Option, app.HandlerFunc) {
	tracerOpt, cfg := hertztracing.NewServerTracer(opts...)
	return tracerOpt, hertztracing.ServerMiddleware(cfg)
}

// StartSpan begins an OpenTelemetry span on the global tracer provider. When no
// SDK provider is installed, the global no-op tracer returns a zero-allocation
// non-recording span.
func StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	tr := otel.Tracer("github.com/LunaY77/ello/server")
	if len(attrs) > 0 {
		return tr.Start(ctx, name, trace.WithAttributes(attrs...))
	}
	return tr.Start(ctx, name)
}

// ActiveTraceID extracts the 32-character lowercase hex OTel trace ID from ctx
// when an active, valid non-zero SpanContext is present; otherwise returns "".
func ActiveTraceID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() || !sc.TraceID().IsValid() {
		return ""
	}
	id := strings.ToLower(sc.TraceID().String())
	if !IsValidTraceID(id) {
		return ""
	}
	return id
}

// IsValidTraceID reports whether raw is a valid 32-character non-zero lowercase hex trace ID.
func IsValidTraceID(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 32 {
		return false
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != 16 {
		return false
	}
	for _, b := range decoded {
		if b != 0 {
			return true
		}
	}
	return false
}

func resolveConfig(cfg Config) Config {
	out := cfg
	out.Exporter = ExporterKind(strings.ToLower(strings.TrimSpace(string(out.Exporter))))
	if out.Exporter == "" {
		out.Exporter = ExporterKind(strings.ToLower(strings.TrimSpace(os.Getenv("ELLO_TELEMETRY_EXPORTER"))))
	}
	out.ContentPolicy = ContentPolicy(strings.ToLower(strings.TrimSpace(string(out.ContentPolicy))))
	if out.ContentPolicy == "" {
		out.ContentPolicy = ContentPolicy(strings.ToLower(strings.TrimSpace(os.Getenv("ELLO_TELEMETRY_CONTENT_POLICY"))))
	}
	if out.ContentPolicy == "" {
		out.ContentPolicy = ContentPolicyMetadata
	}
	out.FileDir = strings.TrimSpace(out.FileDir)
	if out.FileDir == "" {
		out.FileDir = strings.TrimSpace(os.Getenv("ELLO_TELEMETRY_FILE_DIR"))
	}
	if out.LangfuseBaseURL == "" {
		out.LangfuseBaseURL = strings.TrimSpace(os.Getenv("LANGFUSE_BASE_URL"))
	}
	if out.LangfusePublicKey == "" {
		out.LangfusePublicKey = strings.TrimSpace(os.Getenv("LANGFUSE_PUBLIC_KEY"))
	}
	if out.LangfuseSecretKey == "" {
		out.LangfuseSecretKey = strings.TrimSpace(os.Getenv("LANGFUSE_SECRET_KEY"))
	}
	if out.Exporter == "" {
		switch {
		case strings.TrimSpace(out.OTLPEndpoint) != "":
			out.Exporter = ExporterLangfuse
		case strings.TrimSpace(out.LangfuseBaseURL) != "" && out.LangfusePublicKey != "" && out.LangfuseSecretKey != "":
			out.Exporter = ExporterLangfuse
		case out.FileDir != "":
			out.Exporter = ExporterFile
		default:
			out.Exporter = ExporterNone
		}
	}
	if (out.Exporter == ExporterFile || out.Exporter == ExporterBoth) && out.FileDir == "" {
		out.FileDir = strings.TrimSpace(out.DefaultFileDir)
	}
	return out
}

func validateContentPolicy(policy ContentPolicy) error {
	switch policy {
	case ContentPolicyNone, ContentPolicyMetadata, ContentPolicyFull:
		return nil
	default:
		return fmt.Errorf("unsupported trace content policy %q", policy)
	}
}

func buildExporters(cfg Config, health *ExportHealth) ([]sdktrace.SpanExporter, error) {
	switch cfg.Exporter {
	case ExporterFile:
		exp, err := buildFileExporter(cfg, health)
		if err != nil {
			return nil, err
		}
		return []sdktrace.SpanExporter{exp}, nil
	case ExporterLangfuse:
		exp, err := buildLangfuseExporter(cfg, health)
		if err != nil {
			return nil, err
		}
		return []sdktrace.SpanExporter{exp}, nil
	case ExporterBoth:
		fileExp, err := buildFileExporter(cfg, health)
		if err != nil {
			return nil, err
		}
		lfExp, err := buildLangfuseExporter(cfg, health)
		if err != nil {
			return nil, err
		}
		return []sdktrace.SpanExporter{fileExp, lfExp}, nil
	default:
		return nil, fmt.Errorf("unsupported trace exporter %q", cfg.Exporter)
	}
}

func buildFileExporter(cfg Config, health *ExportHealth) (sdktrace.SpanExporter, error) {
	if strings.TrimSpace(cfg.FileDir) == "" {
		return nil, fmt.Errorf("file trace exporter requires FileDir")
	}
	raw := NewJSONLSpanExporter(cfg.FileDir, nil)
	return NewInstrumentedSpanExporter(raw, health, cfg.Redactor, "file_jsonl"), nil
}

func buildLangfuseExporter(cfg Config, health *ExportHealth) (sdktrace.SpanExporter, error) {
	endpoint := strings.TrimSpace(cfg.OTLPEndpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(cfg.LangfuseBaseURL)
	}
	raw, err := NewLangfuseOTLPExporter(LangfuseOTLPConfig{
		Endpoint:   endpoint,
		PublicKey:  cfg.LangfusePublicKey,
		SecretKey:  cfg.LangfuseSecretKey,
		HTTPClient: cfg.HTTPClient,
	})
	if err != nil {
		return nil, err
	}
	return NewInstrumentedSpanExporter(raw, health, cfg.Redactor, "langfuse_otlp"), nil
}

func setActiveState(st StateSnapshot) {
	activeStateMu.Lock()
	activeState = st
	activeStateMu.Unlock()
}
