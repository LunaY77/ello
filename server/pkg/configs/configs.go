// Package configs loads and validates YAML and environment configuration for
// ello-server.
package configs

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/LunaY77/ello/server/pkg/constants"
)

// Config is the top-level server configuration loaded from conf/*.yaml.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Telemetry TelemetryConfig `yaml:"telemetry"`
	Log       LogConfig       `yaml:"log"`
}

// ServerConfig configures the Hertz HTTP/SSE/WS listener and optional local
// Tailscale WhoIs verification parameters.
type ServerConfig struct {
	Addr                   string `yaml:"addr"`
	Mode                   string `yaml:"mode"`
	SSEHeartbeatIntervalMS int    `yaml:"sse_heartbeat_interval_ms"`
	ReadTimeoutMS          int    `yaml:"read_timeout_ms"`
	WriteTimeoutMS         int    `yaml:"write_timeout_ms"`
	MaxBodyBytes           int64  `yaml:"max_body_bytes"`
	TailscaleWhoIs         bool   `yaml:"tailscale_whois"`
	TailscaleSocket        string `yaml:"tailscale_socket"`
}

// DatabaseConfig configures explicit SQLite WAL WriterDB and ReaderDB pools.
type DatabaseConfig struct {
	Path               string `yaml:"path"`
	WriterMaxOpenConns int    `yaml:"writer_max_open_conns"`
	ReaderMaxOpenConns int    `yaml:"reader_max_open_conns"`
	BusyTimeoutMS      int    `yaml:"busy_timeout_ms"`
	SlowTxWarnMS       int    `yaml:"slow_tx_warn_ms"`
}

// TelemetryConfig configures OpenTelemetry span export (none, file, langfuse,
// or both) and span payload content recording policy.
type TelemetryConfig struct {
	ServiceName   string `yaml:"service_name"`
	Exporter      string `yaml:"exporter"`
	ContentPolicy string `yaml:"content_policy"`
	OTLPEndpoint  string `yaml:"otlp_endpoint"`
	FileDir       string `yaml:"file_dir"`
}

// LogConfig configures structured operational logging and JSONL file rotation
// for ello-server. Remote OTLP log export endpoints and credentials are sourced
// exclusively from environment variables via LoadOTLPLogEnv and are never
// persisted in YAML configuration templates.
type LogConfig struct {
	Level           string `yaml:"level"`
	Dir             string `yaml:"dir"`
	Console         *bool  `yaml:"console"`
	ConsoleFormat   string `yaml:"console_format"`
	MaxSizeMB       int    `yaml:"max_size_mb"`
	MaxBackups      int    `yaml:"max_backups"`
	ErrorMaxSizeMB  int    `yaml:"error_max_size_mb"`
	ErrorMaxBackups int    `yaml:"error_max_backups"`
	MaxAgeDays      int    `yaml:"max_age_days"`
}

// OTLPLogEnvConfig captures environment-driven OTLP/HTTP log export settings.
// Leaving Endpoint empty disables remote log export with zero outbound traffic.
type OTLPLogEnvConfig struct {
	Endpoint    string
	BearerToken string
	Headers     map[string]string
	Level       string
	Insecure    bool
	UseGzip     bool
}

// Load reads and validates a YAML configuration file from path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("decode config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate enforces mandatory configuration invariants before server startup.
func (c *Config) Validate() error {
	if c.Server.Addr == "" {
		return errors.New("server.addr is required")
	}
	if c.Server.SSEHeartbeatIntervalMS <= 0 {
		return errors.New("server.sse_heartbeat_interval_ms must be positive")
	}
	if c.Database.Path == "" {
		return errors.New("database.path is required")
	}
	if c.Database.WriterMaxOpenConns != 1 {
		return fmt.Errorf("database.writer_max_open_conns must be 1 for SQLite WAL, got %d", c.Database.WriterMaxOpenConns)
	}
	if c.Database.ReaderMaxOpenConns < 1 {
		return fmt.Errorf("database.reader_max_open_conns must be >= 1, got %d", c.Database.ReaderMaxOpenConns)
	}
	return c.Log.Validate()
}

// Validate checks LogConfig level, console format, and rotation bounds.
func (c LogConfig) Validate() error {
	if lvl := strings.ToLower(strings.TrimSpace(c.Level)); lvl != "" {
		switch lvl {
		case "debug", "info", "warn", "error", "dpanic", "panic", "fatal":
		default:
			return fmt.Errorf("log.level %q is invalid (allowed: debug, info, warn, error, dpanic, panic, fatal)", c.Level)
		}
	}
	if format := strings.ToLower(strings.TrimSpace(c.ConsoleFormat)); format != "" {
		switch format {
		case "console", "json":
		default:
			return fmt.Errorf("log.console_format %q is invalid (allowed: console, json)", c.ConsoleFormat)
		}
	}
	if c.MaxSizeMB < 0 {
		return fmt.Errorf("log.max_size_mb must be >= 0, got %d", c.MaxSizeMB)
	}
	if c.MaxBackups < 0 {
		return fmt.Errorf("log.max_backups must be >= 0, got %d", c.MaxBackups)
	}
	if c.ErrorMaxSizeMB < 0 {
		return fmt.Errorf("log.error_max_size_mb must be >= 0, got %d", c.ErrorMaxSizeMB)
	}
	if c.ErrorMaxBackups < 0 {
		return fmt.Errorf("log.error_max_backups must be >= 0, got %d", c.ErrorMaxBackups)
	}
	if c.MaxAgeDays < 0 {
		return fmt.Errorf("log.max_age_days must be >= 0, got %d", c.MaxAgeDays)
	}
	return nil
}

// EffectiveLevel returns the active log level with precedence:
// ELLO_LOG_LEVEL > log.level > "info".
func (c LogConfig) EffectiveLevel() string {
	return c.effectiveLevel(os.Getenv)
}

func (c LogConfig) effectiveLevel(getenv func(string) string) string {
	if env := strings.TrimSpace(getenv("ELLO_LOG_LEVEL")); env != "" {
		return env
	}
	if cfgLvl := strings.TrimSpace(c.Level); cfgLvl != "" {
		return cfgLvl
	}
	return "info"
}

// EffectiveDir returns the active local JSONL log directory with precedence:
// ELLO_LOG_DIR > log.dir > filepath.Join(dataDir, "logs").
// Leading "~" prefixes are expanded without cleaning traversal segments so
// downstream safefs validators still reject unsafe paths fail-closed.
func (c LogConfig) EffectiveDir(dataDir string) string {
	return c.effectiveDir(dataDir, os.Getenv)
}

func (c LogConfig) effectiveDir(dataDir string, getenv func(string) string) string {
	if env := strings.TrimSpace(getenv("ELLO_LOG_DIR")); env != "" {
		return expandLeadingTildePreservingSyntax(env)
	}
	if cfgDir := strings.TrimSpace(c.Dir); cfgDir != "" {
		return expandLeadingTildePreservingSyntax(cfgDir)
	}
	base := strings.TrimSpace(dataDir)
	if base == "" {
		base = constants.DefaultDataDir()
	}
	return filepath.Join(base, "logs")
}

// EffectiveConsole reports whether operational logs should also mirror to
// stderr (never stdout), with precedence: ELLO_LOG_CONSOLE > log.console > true.
func (c LogConfig) EffectiveConsole() bool {
	return c.effectiveConsole(os.Getenv)
}

func (c LogConfig) effectiveConsole(getenv func(string) string) bool {
	if raw := strings.TrimSpace(getenv("ELLO_LOG_CONSOLE")); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			return parsed
		}
	}
	if c.Console != nil {
		return *c.Console
	}
	return true
}

// EffectiveConsoleFormat returns the stderr console encoder format with
// precedence: ELLO_LOG_CONSOLE_FORMAT > log.console_format > "console".
func (c LogConfig) EffectiveConsoleFormat() string {
	return c.effectiveConsoleFormat(os.Getenv)
}

func (c LogConfig) effectiveConsoleFormat(getenv func(string) string) string {
	if env := strings.TrimSpace(getenv("ELLO_LOG_CONSOLE_FORMAT")); env != "" {
		return env
	}
	if cfgFmt := strings.TrimSpace(c.ConsoleFormat); cfgFmt != "" {
		return cfgFmt
	}
	return "console"
}

// LoadOTLPLogEnv reads OTLP/HTTP log export settings strictly from environment
// variables. When no OTLP log endpoint variable is set, it returns a zero
// value so remote export remains disabled with zero outbound requests.
func LoadOTLPLogEnv() OTLPLogEnvConfig {
	return loadOTLPLogEnv(os.Getenv)
}

func loadOTLPLogEnv(getenv func(string) string) OTLPLogEnvConfig {
	var (
		endpoint  string
		isGeneric bool
	)
	for _, key := range []string{
		"ELLO_OTLP_LOGS_ENDPOINT",
		"ELLO_LOG_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			endpoint = v
			break
		}
	}
	if endpoint == "" {
		for _, key := range []string{
			"ELLO_OTLP_ENDPOINT",
			"OTEL_EXPORTER_OTLP_ENDPOINT",
			"ELLO_TELEMETRY_OTLP_ENDPOINT",
		} {
			if v := strings.TrimSpace(getenv(key)); v != "" {
				endpoint = v
				isGeneric = true
				break
			}
		}
	}
	if endpoint == "" {
		return OTLPLogEnvConfig{}
	}
	if isGeneric {
		endpoint = normalizeGenericOTLPLogsEndpoint(endpoint)
	}

	headers := loadOTLPLogHeadersEnv(getenv)

	insecure := parseOptionalEnvBool(getenv, "ELLO_OTLP_LOGS_INSECURE", "ELLO_OTLP_INSECURE")
	useGzip := parseOptionalEnvBool(getenv, "ELLO_OTLP_LOGS_GZIP")

	return OTLPLogEnvConfig{
		Endpoint:    endpoint,
		BearerToken: strings.TrimSpace(getenv("ELLO_OTLP_BEARER_TOKEN")),
		Headers:     headers,
		Level:       strings.TrimSpace(getenv("ELLO_OTLP_LOGS_LEVEL")),
		Insecure:    insecure,
		UseGzip:     useGzip,
	}
}

// normalizeGenericOTLPLogsEndpoint appends /v1/logs to a generic OTLP base URL
// carrying a non-root prefix path (e.g. https://collector.example/otlp ->
// https://collector.example/otlp/v1/logs) while leaving root URLs and bare
// host:port strings for pkg/logger's validator to normalize.
func normalizeGenericOTLPLogsEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(trimmed, "://") {
		return trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if parsed.Path == "" || parsed.Path == "/" {
		return trimmed
	}
	cleanPath := strings.TrimRight(parsed.Path, "/")
	if strings.HasSuffix(cleanPath, "/v1/logs") {
		return trimmed
	}
	parsed.Path = cleanPath + "/v1/logs"
	return parsed.String()
}

// parseMergedOTLPHeaders parses comma-separated key=value OTLP header strings
// in ascending precedence order. Percent-encoded values are decoded with
// url.PathUnescape so literal '+' characters (such as Base64 tokens) remain
// intact; later layers override earlier case-insensitive keys.
func parseMergedOTLPHeaders(rawLayers ...string) map[string]string {
	var out map[string]string
	for _, raw := range rawLayers {
		for entry := range strings.SplitSeq(raw, ",") {
			part := strings.TrimSpace(entry)
			if part == "" {
				continue
			}
			key, val, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			val = strings.TrimSpace(val)
			if unescaped, err := url.PathUnescape(val); err == nil {
				val = unescaped
			}
			if out == nil {
				out = make(map[string]string)
			}
			for existing := range out {
				if strings.EqualFold(existing, key) {
					delete(out, existing)
				}
			}
			out[key] = val
		}
	}
	return out
}

// LoadOTLPLogHeadersEnv parses merged OTLP headers from process environment
// variables regardless of whether an OTLP endpoint is configured. Callers use
// this to register sensitive header credentials with the log redactor even when
// remote OTLP export is inactive.
func LoadOTLPLogHeadersEnv() map[string]string {
	return loadOTLPLogHeadersEnv(os.Getenv)
}

func loadOTLPLogHeadersEnv(getenv func(string) string) map[string]string {
	return parseMergedOTLPHeaders(
		getenv("OTEL_EXPORTER_OTLP_HEADERS"),
		getenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS"),
		getenv("ELLO_OTLP_HEADERS"),
	)
}

func parseOptionalEnvBool(getenv func(string) string, keys ...string) bool {
	for _, key := range keys {
		if raw := strings.TrimSpace(getenv(key)); raw != "" {
			if parsed, err := strconv.ParseBool(raw); err == nil {
				return parsed
			}
		}
	}
	return false
}

func expandLeadingTildePreservingSyntax(raw string) string {
	if raw == "~" {
		if home := constants.ResolveUserHomeDir(); home != "" {
			return filepath.Clean(filepath.FromSlash(home))
		}
		return raw
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home := constants.ResolveUserHomeDir(); home != "" {
			cleanHome := filepath.Clean(filepath.FromSlash(home))
			restSlash := strings.ReplaceAll(raw[2:], `\`, "/")
			// Preserve explicit ".." traversal segments verbatim (with OS-native
			// separators) so downstream safefs validators reject traversal fail-closed
			// instead of filepath.Join silently collapsing "..".
			if hasDotDotSegment(restSlash) {
				return strings.TrimRight(cleanHome, `/\`) + string(filepath.Separator) + filepath.FromSlash(restSlash)
			}
			return filepath.Join(cleanHome, filepath.FromSlash(restSlash))
		}
	}
	return raw
}

func hasDotDotSegment(slashPath string) bool {
	for seg := range strings.SplitSeq(slashPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// SSEHeartbeatInterval returns the configured SSE ping interval as time.Duration.
func (c ServerConfig) SSEHeartbeatInterval() time.Duration {
	return time.Duration(c.SSEHeartbeatIntervalMS) * time.Millisecond
}

// SlowTxWarnThreshold returns the configured slow write-transaction warning threshold.
func (c DatabaseConfig) SlowTxWarnThreshold() time.Duration {
	if c.SlowTxWarnMS <= 0 {
		return 100 * time.Millisecond
	}
	return time.Duration(c.SlowTxWarnMS) * time.Millisecond
}
