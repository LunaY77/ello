// Package tracer initializes OpenTelemetry tracing with zero overhead when no
// exporter is configured, exports spans to local JSONL or Langfuse v4 OTLP/HTTP,
// tracks sanitized export health, and forwards run scores to Langfuse.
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
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// ExporterKind selects the active OpenTelemetry span export destination.
type ExporterKind string

// Supported OpenTelemetry span exporters.
const (
	ExporterNone     ExporterKind = "none"
	ExporterFile     ExporterKind = "file"
	ExporterLangfuse ExporterKind = "langfuse"
)

// ContentPolicy controls whether prompt/completion payloads are attached to spans.
type ContentPolicy string

// Supported tracing content redaction policies.
const (
	ContentPolicyMetadata ContentPolicy = "metadata"
	ContentPolicyFull     ContentPolicy = "full"
	ContentPolicyNone     ContentPolicy = "none"
)

// Config controls OpenTelemetry tracing and Langfuse v4 OTLP initialization.
type Config struct {
	ServiceName       string
	Exporter          ExporterKind
	ContentPolicy     ContentPolicy
	OTLPEndpoint      string
	LangfuseBaseURL   string
	LangfusePublicKey string
	LangfuseSecretKey string
	FileDir           string
	HTTPClient        *http.Client
	Health            *ExportHealth
	Redactor          SecretRedactor
	SyncExport        bool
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

// Init initializes OpenTelemetry tracing. When no exporter or endpoint is
// configured, it runs in zero-overhead no-op mode without allocating an SDK
// TracerProvider or background batch goroutines.
func Init(cfg Config) (ShutdownFunc, error) {
	resolved := resolveConfig(cfg)
	health := resolved.Health
	if health == nil {
		health = ProcessExportHealth()
	}
	if resolved.Redactor != nil {
		health.SetRedactor(resolved.Redactor)
	}

	if resolved.Exporter == ExporterNone {
		setActiveState(StateSnapshot{
			Exporter:      ExporterNone,
			ContentPolicy: resolved.ContentPolicy,
		})
		return func(context.Context) error { return nil }, nil
	}

	exp, expName, err := buildExporter(resolved, health)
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
	var spanOpt sdktrace.TracerProviderOption
	if resolved.SyncExport {
		spanOpt = sdktrace.WithSyncer(exp)
	} else {
		spanOpt = sdktrace.WithBatcher(exp)
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		spanOpt,
	)
	otel.SetTracerProvider(tp)

	sanitizedBase := SanitizeLangfuseBaseURL(resolved.LangfuseBaseURL)
	if sanitizedBase == nil && resolved.Exporter == ExporterLangfuse {
		sanitizedBase = SanitizeLangfuseBaseURL(strings.TrimSuffix(resolved.OTLPEndpoint, LangfuseOTLPPath))
	}
	setActiveState(StateSnapshot{
		Exporter:           resolved.Exporter,
		ContentPolicy:      resolved.ContentPolicy,
		LangfuseConfigured: resolved.Exporter == ExporterLangfuse && sanitizedBase != nil,
		LangfuseBaseURL:    sanitizedBase,
	})
	_ = expName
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

// ActiveTraceID extracts the 32-hex OTel trace ID from ctx, if valid.
func ActiveTraceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return ""
	}
	return sc.TraceID().String()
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
	if out.ContentPolicy == "" {
		out.ContentPolicy = ContentPolicyMetadata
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
		case strings.TrimSpace(out.FileDir) != "":
			out.Exporter = ExporterFile
		default:
			out.Exporter = ExporterNone
		}
	}
	return out
}

func buildExporter(cfg Config, health *ExportHealth) (sdktrace.SpanExporter, string, error) {
	switch cfg.Exporter {
	case ExporterFile:
		if strings.TrimSpace(cfg.FileDir) == "" {
			return nil, "", fmt.Errorf("file trace exporter requires FileDir")
		}
		raw := NewJSONLSpanExporter(cfg.FileDir, nil)
		return NewInstrumentedSpanExporter(raw, health, cfg.Redactor, "file_jsonl"), "file_jsonl", nil
	case ExporterLangfuse:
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
			return nil, "", err
		}
		return NewInstrumentedSpanExporter(raw, health, cfg.Redactor, "langfuse_otlp"), "langfuse_otlp", nil
	default:
		return nil, "", fmt.Errorf("unsupported trace exporter %q", cfg.Exporter)
	}
}

func setActiveState(st StateSnapshot) {
	activeStateMu.Lock()
	activeState = st
	activeStateMu.Unlock()
}
