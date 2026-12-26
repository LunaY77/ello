package logger

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap/zapcore"

	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// Default log file and rotation settings.
const (
	// DefaultServerLogFile is the full operational JSONL log filename.
	DefaultServerLogFile = "ello-server.jsonl"
	// DefaultErrorLogFile is the dedicated ERROR+ JSONL log filename.
	DefaultErrorLogFile = "ello-error.jsonl"

	// DefaultServerMaxSizeMB caps each active ello-server.jsonl file before rotation.
	DefaultServerMaxSizeMB = 20
	// DefaultServerMaxBackups retains rotated ello-server.jsonl archives.
	DefaultServerMaxBackups = 5
	// DefaultErrorMaxSizeMB caps each active ello-error.jsonl file before rotation.
	DefaultErrorMaxSizeMB = 10
	// DefaultErrorMaxBackups retains rotated ello-error.jsonl archives.
	DefaultErrorMaxBackups = 3

	// DefaultServiceName populates the OpenTelemetry service.name resource attribute.
	DefaultServiceName = "ello-server"
	// DefaultOTLPTimeout caps outbound OTLP/HTTP log batch requests.
	DefaultOTLPTimeout = 5 * time.Second
	// DefaultOTLPLogsPath is appended to OTLP endpoints that omit a path.
	DefaultOTLPLogsPath = "/v1/logs"
)

// ConsoleFormat selects how optional console output is encoded.
type ConsoleFormat string

// Supported console output encodings.
const (
	ConsoleFormatConsole ConsoleFormat = "console"
	ConsoleFormatJSON    ConsoleFormat = "json"
)

// RotationConfig configures size-based file rotation for a single JSONL log file.
type RotationConfig struct {
	// Filename overrides the default basename inside Config.LogDir when non-empty.
	Filename string
	// MaxSizeMB is the maximum size in megabytes before rotation.
	MaxSizeMB int
	// MaxBackups is the maximum number of archived log files to retain.
	MaxBackups int
	// MaxAgeDays optionally caps archived file retention in days (0 disables age pruning).
	MaxAgeDays int
	// DisableCompress disables gzip (.gz) compression of rotated archives when true.
	// Compression is enabled by default.
	DisableCompress bool
}

// OTLPConfig configures asynchronous OpenTelemetry OTLP/HTTP log export via
// otelzap + sdk/log.BatchProcessor + otlploghttp. Leaving Endpoint empty
// disables remote export with zero background goroutines.
type OTLPConfig struct {
	// Endpoint accepts a full URL (e.g. "https://collector.example:8451/v1/logs"
	// or "https://collector.example:8451") or bare host[:port] (defaulting to
	// https unless Insecure is true).
	Endpoint string
	// BearerToken sets the Authorization: Bearer <token> header when non-empty.
	// It is automatically registered with the logger redactor and never logged.
	BearerToken string
	// Headers appends extra HTTP headers to every OTLP request. Caller maps are
	// copied and never mutated.
	Headers map[string]string
	// Insecure selects http:// when Endpoint has no scheme. Outbound validation
	// still enforces cleartext credential rules via netguard.
	Insecure bool
	// Level optionally overrides the minimum zap level forwarded to OTLP.
	// When empty, the logger's primary level is used.
	Level string
	// ServiceName sets the OTel resource service.name attribute (default "ello-server").
	ServiceName string
	// ServiceVersion optionally sets the OTel resource service.version attribute.
	ServiceVersion string
	// ScopeName sets the otelzap instrumentation scope name (default package path).
	ScopeName string
	// Timeout caps each OTLP HTTP request (default 5s).
	Timeout time.Duration
	// ExportInterval overrides BatchProcessor flush interval when > 0.
	ExportInterval time.Duration
	// ExportMaxBatchSize overrides BatchProcessor max batch size when > 0.
	ExportMaxBatchSize int
	// MaxQueueSize overrides BatchProcessor queue size when > 0.
	MaxQueueSize int
	// UseGzip enables gzip compression on OTLP HTTP requests when true.
	UseGzip bool
	// HTTPClient optionally supplies a base HTTP client; its transport is still
	// hardened through netguard unless an explicit DialPolicy permits the target.
	HTTPClient *http.Client
	// OutboundPolicy optionally overrides the default netguard.OutboundPolicy.
	OutboundPolicy *netguard.OutboundPolicy
	// DialPolicy optionally overrides the default netguard.DialPolicy.
	DialPolicy *netguard.DialPolicy
}

// Config configures a Logger constructed via New.
type Config struct {
	// Level sets the minimum log level for operational logs ("debug", "info",
	// "warn", "error", "dpanic", "panic", "fatal"). Defaults to "info".
	Level string
	// LogDir is the directory storing ello-server.jsonl and ello-error.jsonl.
	// On Unix systems the directory is enforced to 0700 and log files to 0600.
	// When empty, local file sinks are disabled.
	LogDir string
	// ServerFile tunes rotation for the INFO+ operational JSONL log file.
	ServerFile RotationConfig
	// ErrorFile tunes rotation for the ERROR+ dedicated JSONL log file.
	ErrorFile RotationConfig
	// Console enables writing operational logs to stderr (or ConsoleWriter).
	Console bool
	// ConsoleFormat selects "console" (default) or "json" encoding for console output.
	ConsoleFormat ConsoleFormat
	// ConsoleWriter optionally overrides os.Stderr when Console is true.
	ConsoleWriter io.Writer
	// DisableCaller suppresses the caller file:line field when true.
	DisableCaller bool
	// Redactor optionally supplies a TextRedactor implementation. When nil, an
	// eventbus.SecretRedactor is constructed automatically.
	Redactor TextRedactor
	// RedactFunc optionally adds a custom string redaction pass on top of the
	// built-in secret redactor.
	RedactFunc func(string) string
	// SecretRegistry optionally supplies dynamic runtime secrets to redact.
	SecretRegistry eventbus.SecretRegistry
	// OTLP optionally enables remote OTLP/HTTP log shipping.
	OTLP OTLPConfig
}

// ParseLevel parses a case-insensitive log level string into a zapcore.Level.
// An empty string defaults to zapcore.InfoLevel.
func ParseLevel(raw string) (zapcore.Level, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return zapcore.InfoLevel, nil
	}
	var lvl zapcore.Level
	if err := lvl.UnmarshalText([]byte(trimmed)); err != nil {
		return zapcore.InfoLevel, fmt.Errorf("invalid log level %q: %w", raw, err)
	}
	return lvl, nil
}

func resolveServerRotation(cfg RotationConfig) RotationConfig {
	out := cfg
	if strings.TrimSpace(out.Filename) == "" {
		out.Filename = DefaultServerLogFile
	}
	if out.MaxSizeMB <= 0 {
		out.MaxSizeMB = DefaultServerMaxSizeMB
	}
	if out.MaxBackups <= 0 {
		out.MaxBackups = DefaultServerMaxBackups
	}
	return out
}

func resolveErrorRotation(cfg RotationConfig) RotationConfig {
	out := cfg
	if strings.TrimSpace(out.Filename) == "" {
		out.Filename = DefaultErrorLogFile
	}
	if out.MaxSizeMB <= 0 {
		out.MaxSizeMB = DefaultErrorMaxSizeMB
	}
	if out.MaxBackups <= 0 {
		out.MaxBackups = DefaultErrorMaxBackups
	}
	return out
}

func resolveConsoleFormat(format ConsoleFormat) (ConsoleFormat, error) {
	norm := ConsoleFormat(strings.ToLower(strings.TrimSpace(string(format))))
	if norm == "" {
		return ConsoleFormatConsole, nil
	}
	switch norm {
	case ConsoleFormatConsole, ConsoleFormatJSON:
		return norm, nil
	default:
		return "", fmt.Errorf("unsupported console format %q", format)
	}
}
