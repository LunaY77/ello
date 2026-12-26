package logger

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelzap"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.uber.org/zap/zapcore"

	"github.com/LunaY77/ello/server/pkg/netguard"
)

const defaultOTLPScopeName = "github.com/LunaY77/ello/server/pkg/logger"

type otlpComponent struct {
	core       zapcore.Core
	provider   *sdklog.LoggerProvider
	httpClient *http.Client
	secrets    []string
}

func buildOTLPComponent(ctx context.Context, cfg OTLPConfig, defaultEnabler zapcore.LevelEnabler) (otlpComponent, error) {
	rawEndpoint := strings.TrimSpace(cfg.Endpoint)
	if rawEndpoint == "" {
		return otlpComponent{}, nil
	}

	headers, secrets := prepareOTLPHeaders(cfg.Headers, cfg.BearerToken)
	parsedURL, err := normalizeAndValidateOTLPEndpoint(rawEndpoint, cfg, len(secrets) > 0)
	if err != nil {
		return otlpComponent{}, err
	}

	enabler := defaultEnabler
	if strings.TrimSpace(cfg.Level) != "" {
		lvl, parseErr := ParseLevel(cfg.Level)
		if parseErr != nil {
			return otlpComponent{}, fmt.Errorf("otlp level: %w", parseErr)
		}
		enabler = lvl
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultOTLPTimeout
	}
	dialPolicy := resolveOTLPDialPolicy(parsedURL, cfg.DialPolicy)
	if err := preflightOTLPDialTarget(parsedURL, dialPolicy); err != nil {
		return otlpComponent{}, fmt.Errorf("invalid otlp endpoint target: %w", err)
	}
	httpClient := newHardenedOTLPHTTPClient(cfg.HTTPClient, dialPolicy, timeout)

	compression := otlploghttp.NoCompression
	if cfg.UseGzip {
		compression = otlploghttp.GzipCompression
	}

	expOpts := []otlploghttp.Option{
		otlploghttp.WithEndpointURL(parsedURL.String()),
		otlploghttp.WithHTTPClient(httpClient),
		otlploghttp.WithTimeout(timeout),
		otlploghttp.WithHeaders(headers),
		otlploghttp.WithCompression(compression),
		otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}),
	}

	exporter, err := otlploghttp.New(ctx, expOpts...)
	if err != nil {
		return otlpComponent{}, fmt.Errorf("create otlp log exporter: %w", err)
	}

	bpOpts := []sdklog.BatchProcessorOption{
		sdklog.WithExportTimeout(timeout),
	}
	if cfg.ExportInterval > 0 {
		bpOpts = append(bpOpts, sdklog.WithExportInterval(cfg.ExportInterval))
	}
	if cfg.ExportMaxBatchSize > 0 {
		bpOpts = append(bpOpts, sdklog.WithExportMaxBatchSize(cfg.ExportMaxBatchSize))
	}
	if cfg.MaxQueueSize > 0 {
		bpOpts = append(bpOpts, sdklog.WithMaxQueueSize(cfg.MaxQueueSize))
	}
	processor := sdklog.NewBatchProcessor(exporter, bpOpts...)

	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = DefaultServiceName
	}
	resAttrs := []attribute.KeyValue{
		attribute.String("service.name", serviceName),
	}
	if ver := strings.TrimSpace(cfg.ServiceVersion); ver != "" {
		resAttrs = append(resAttrs, attribute.String("service.version", ver))
	}
	res := resource.NewSchemaless(resAttrs...)

	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(processor),
	)

	scopeName := strings.TrimSpace(cfg.ScopeName)
	if scopeName == "" {
		scopeName = defaultOTLPScopeName
	}
	rawCore := otelzap.NewCore(scopeName, otelzap.WithLoggerProvider(provider))
	return otlpComponent{
		core:       &levelFilterCore{inner: rawCore, enabler: enabler},
		provider:   provider,
		httpClient: httpClient,
		secrets:    secrets,
	}, nil
}

func normalizeAndValidateOTLPEndpoint(raw string, cfg OTLPConfig, hasCreds bool) (*url.URL, error) {
	candidate := strings.TrimSpace(raw)
	if !strings.Contains(candidate, "://") {
		if cfg.Insecure {
			candidate = "http://" + candidate
		} else {
			candidate = "https://" + candidate
		}
	}

	policy := netguard.OutboundPolicy{
		HasCredentials:     hasCreds,
		AllowCleartextMode: netguard.BindModeLoopback,
	}
	if cfg.OutboundPolicy != nil {
		policy = *cfg.OutboundPolicy
	}

	parsed, err := netguard.ValidateOutboundURL(candidate, policy)
	if err != nil {
		return nil, fmt.Errorf("invalid otlp endpoint %s: %w", netguard.SanitizeURLForLog(candidate), err)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = DefaultOTLPLogsPath
	}
	return parsed, nil
}

func resolveOTLPDialPolicy(target *url.URL, override *netguard.DialPolicy) netguard.DialPolicy {
	if override != nil {
		return *override
	}
	return netguard.DialPolicy{
		AllowLoopback: target != nil && netguard.IsLoopbackHost(target.Hostname()),
		AllowPrivate:  target != nil && strings.EqualFold(target.Scheme, "https"),
	}
}

func preflightOTLPDialTarget(target *url.URL, policy netguard.DialPolicy) error {
	if target == nil {
		return fmt.Errorf("nil target url")
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target.Hostname())), ".")
	if host == "metadata.google.internal" {
		return fmt.Errorf("%w: metadata hostname %q is forbidden", netguard.ErrSSRFBlocked, host)
	}
	if addr, ok := netguard.NormalizeIP(host); ok {
		return netguard.VerifyDialIP(addr, policy)
	}
	return nil
}

func newHardenedOTLPHTTPClient(base *http.Client, policy netguard.DialPolicy, timeout time.Duration) *http.Client {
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

// prepareOTLPHeaders clones caller headers without mutating the input map,
// removes case-insensitive Authorization collisions when BearerToken is set,
// and returns every secret value (including bare credentials stripped from
// Authorization Bearer/Basic prefixes) that must be registered with the redactor.
func prepareOTLPHeaders(input map[string]string, bearerToken string) (map[string]string, []string) {
	headers := make(map[string]string, len(input)+1)
	var secrets []string
	for k, v := range input {
		trimmedKey := strings.TrimSpace(k)
		if trimmedKey == "" {
			continue
		}
		headers[trimmedKey] = v
		secrets = append(secrets, extractHeaderSecrets(trimmedKey, v)...)
	}
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		for k := range headers {
			if strings.EqualFold(k, "Authorization") {
				delete(headers, k)
			}
		}
		headers["Authorization"] = "Bearer " + tok
		secrets = append(secrets, tok)
	}
	return headers, secrets
}

// ExtractSensitiveHeaderSecrets inspects headers using the logger's canonical
// sensitive-key rules and returns every secret value (including bare tokens
// stripped from Authorization Bearer/Basic prefixes) that should be registered
// with a SecretRegistry.
func ExtractSensitiveHeaderSecrets(headers map[string]string) []string {
	if len(headers) == 0 {
		return nil
	}
	var secrets []string
	for k, v := range headers {
		trimmedKey := strings.TrimSpace(k)
		if trimmedKey == "" {
			continue
		}
		secrets = append(secrets, extractHeaderSecrets(trimmedKey, v)...)
	}
	return secrets
}

func extractHeaderSecrets(key, value string) []string {
	if !isSensitiveFieldKey(key) {
		return nil
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	out := []string{trimmed}
	if strings.EqualFold(key, "Authorization") || strings.EqualFold(key, "Proxy-Authorization") {
		if scheme, bare, ok := strings.Cut(trimmed, " "); ok {
			if strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic") {
				if bare = strings.TrimSpace(bare); bare != "" && bare != trimmed {
					out = append(out, bare)
				}
			}
		}
	}
	return out
}

// levelFilterCore enforces a zapcore.LevelEnabler ahead of cores (such as
// otelzap.Core) that accept all severities by default.
type levelFilterCore struct {
	inner   zapcore.Core
	enabler zapcore.LevelEnabler
}

// Enabled reports whether both the configured enabler and inner core accept lvl.
func (c *levelFilterCore) Enabled(lvl zapcore.Level) bool {
	return c.enabler.Enabled(lvl) && c.inner.Enabled(lvl)
}

// With attaches fields to the inner core while keeping level filtering active.
func (c *levelFilterCore) With(fields []zapcore.Field) zapcore.Core {
	return &levelFilterCore{
		inner:   c.inner.With(fields),
		enabler: c.enabler,
	}
}

// Check gates entry admission through enabler before delegating to inner.
func (c *levelFilterCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if !c.enabler.Enabled(ent.Level) {
		return ce
	}
	return c.inner.Check(ent, ce)
}

// Write forwards ent and fields to the inner core.
func (c *levelFilterCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	return c.inner.Write(ent, fields)
}

// Sync flushes the inner core.
func (c *levelFilterCore) Sync() error {
	return c.inner.Sync()
}
