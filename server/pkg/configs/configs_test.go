package configs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTestConfig(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "conf", "test.yaml"))
	if err != nil {
		t.Fatalf("Load conf/test.yaml failed: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:0" {
		t.Fatalf("unexpected addr: %q", cfg.Server.Addr)
	}
	if cfg.Database.WriterMaxOpenConns != 1 || cfg.Database.ReaderMaxOpenConns != 4 {
		t.Fatalf("unexpected db pool sizes: writer=%d reader=%d", cfg.Database.WriterMaxOpenConns, cfg.Database.ReaderMaxOpenConns)
	}
	if cfg.Log.EffectiveLevel() != "info" {
		t.Fatalf("default log level = %q, want info", cfg.Log.EffectiveLevel())
	}
}

func TestLogConfigYAMLValidationAndEffectivePrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	yamlPath := filepath.Join(t.TempDir(), "server.yaml")
	yamlBody := `
server:
  addr: "127.0.0.1:18421"
  mode: "dev"
  sse_heartbeat_interval_ms: 15000
database:
  path: ":memory:"
  writer_max_open_conns: 1
  reader_max_open_conns: 4
log:
  level: "debug"
  dir: "~/.ello/custom-logs"
  console: false
  console_format: "json"
  max_size_mb: 32
  max_backups: 7
  error_max_size_mb: 16
  error_max_backups: 4
  max_age_days: 14
`
	if err := os.WriteFile(yamlPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	cfg, err := Load(yamlPath)
	if err != nil {
		t.Fatalf("Load valid log yaml failed: %v", err)
	}
	if cfg.Log.Level != "debug" || cfg.Log.Console == nil || *cfg.Log.Console {
		t.Fatalf("unexpected parsed log config: %+v", cfg.Log)
	}
	if cfg.Log.MaxSizeMB != 32 || cfg.Log.MaxBackups != 7 || cfg.Log.ErrorMaxSizeMB != 16 || cfg.Log.ErrorMaxBackups != 4 || cfg.Log.MaxAgeDays != 14 {
		t.Fatalf("unexpected parsed log rotation config: %+v", cfg.Log)
	}

	emptyEnv := func(string) string { return "" }
	wantTildeDir := filepath.Join(filepath.Clean(home), ".ello", "custom-logs")
	if got := cfg.Log.effectiveDir("/unused/data", emptyEnv); got != wantTildeDir {
		t.Fatalf("effectiveDir tilde = %q, want %q", got, wantTildeDir)
	}
	// Verify both forward-slash and backslash tilde inputs normalize to OS-native cleaned paths.
	for _, rawTilde := range []string{
		"~/.ello/custom-logs",
		`~\.ello\custom-logs`,
		"~/.ello//sub/../custom-logs", // contains ".." -> handled below
	} {
		if strings.Contains(rawTilde, "..") {
			got := (LogConfig{Dir: rawTilde}).effectiveDir("/unused/data", emptyEnv)
			if !strings.Contains(got, "..") {
				t.Fatalf("effectiveDir(%q) must preserve '..' for downstream safefs validation, got %q", rawTilde, got)
			}
			continue
		}
		got := (LogConfig{Dir: rawTilde}).effectiveDir("/unused/data", emptyEnv)
		if got != wantTildeDir {
			t.Fatalf("effectiveDir(%q) = %q, want %q", rawTilde, got, wantTildeDir)
		}
		if got != filepath.Clean(got) {
			t.Fatalf("effectiveDir(%q) = %q is not filepath.Clean", rawTilde, got)
		}
	}
	if got := (LogConfig{Dir: "~/.ello//nested/./logs/"}).effectiveDir("/unused/data", emptyEnv); got != filepath.Join(filepath.Clean(home), ".ello", "nested", "logs") {
		t.Fatalf("effectiveDir clean normalization = %q", got)
	}
	if cfg.Log.effectiveConsole(emptyEnv) {
		t.Fatalf("expected effectiveConsole=false from YAML")
	}
	if got := cfg.Log.effectiveConsoleFormat(emptyEnv); got != "json" {
		t.Fatalf("effectiveConsoleFormat = %q, want json", got)
	}

	// Environment overrides YAML values cleanly.
	envMap := map[string]string{
		"ELLO_LOG_LEVEL":          "warn",
		"ELLO_LOG_DIR":            "~/../traversal-preserved",
		"ELLO_LOG_CONSOLE":        "true",
		"ELLO_LOG_CONSOLE_FORMAT": "console",
	}
	getenv := func(k string) string { return envMap[k] }
	if got := cfg.Log.effectiveLevel(getenv); got != "warn" {
		t.Fatalf("effectiveLevel env override = %q, want warn", got)
	}
	if got := cfg.Log.effectiveDir("/unused/data", getenv); !strings.Contains(got, "..") {
		t.Fatalf("effectiveDir must preserve '..' for downstream safefs rejection, got %q", got)
	}
	if !cfg.Log.effectiveConsole(getenv) {
		t.Fatalf("expected ELLO_LOG_CONSOLE=true to override YAML false")
	}
	if got := cfg.Log.effectiveConsoleFormat(getenv); got != "console" {
		t.Fatalf("effectiveConsoleFormat env override = %q, want console", got)
	}

	// Zero-value LogConfig falls back to <dataDir>/logs, level=info, console=true.
	var zero LogConfig
	dataDir := filepath.Join(home, "ello-data")
	if got := zero.effectiveDir(dataDir, emptyEnv); got != filepath.Join(dataDir, "logs") {
		t.Fatalf("zero effectiveDir = %q, want %q", got, filepath.Join(dataDir, "logs"))
	}
	if !zero.effectiveConsole(emptyEnv) {
		t.Fatalf("zero effectiveConsole = false, want true")
	}

	// Invalid LogConfig values must be rejected.
	invalidCases := []struct {
		name string
		cfg  LogConfig
	}{
		{name: "bad level", cfg: LogConfig{Level: "verbose"}},
		{name: "bad console format", cfg: LogConfig{ConsoleFormat: "xml"}},
		{name: "negative max_size_mb", cfg: LogConfig{MaxSizeMB: -1}},
		{name: "negative max_backups", cfg: LogConfig{MaxBackups: -1}},
		{name: "negative error_max_size_mb", cfg: LogConfig{ErrorMaxSizeMB: -1}},
		{name: "negative error_max_backups", cfg: LogConfig{ErrorMaxBackups: -1}},
		{name: "negative max_age_days", cfg: LogConfig{MaxAgeDays: -1}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("expected LogConfig{%+v}.Validate() error, got nil", tc.cfg)
			}
		})
	}
}

func TestLoadOTLPLogEnvPrecedenceAndHeaderParsing(t *testing.T) {
	t.Parallel()

	// Empty env disables OTLP cleanly with zero endpoint/headers.
	disabled := loadOTLPLogEnv(func(string) string { return "" })
	if disabled.Endpoint != "" || disabled.BearerToken != "" || len(disabled.Headers) != 0 {
		t.Fatalf("expected empty OTLPLogEnvConfig when unset, got %+v", disabled)
	}

	// Generic ELLO_OTLP_ENDPOINT appends /v1/logs when carrying a base prefix path.
	genericEnv := map[string]string{
		"ELLO_OTLP_ENDPOINT":     "https://collector.example:8451/otlp",
		"ELLO_OTLP_BEARER_TOKEN": "tok-generic-12345",
		"ELLO_OTLP_INSECURE":     "true",
		"ELLO_OTLP_LOGS_GZIP":    "true",
		"ELLO_OTLP_LOGS_LEVEL":   "warn",
	}
	gotGeneric := loadOTLPLogEnv(func(k string) string { return genericEnv[k] })
	if gotGeneric.Endpoint != "https://collector.example:8451/otlp/v1/logs" {
		t.Fatalf("generic endpoint = %q, want .../otlp/v1/logs", gotGeneric.Endpoint)
	}
	if gotGeneric.BearerToken != "tok-generic-12345" || !gotGeneric.Insecure || !gotGeneric.UseGzip || gotGeneric.Level != "warn" {
		t.Fatalf("unexpected generic OTLP env config: %+v", gotGeneric)
	}

	// ELLO_OTLP_LOGS_ENDPOINT takes precedence over generic endpoints and keeps explicit path.
	specificEnv := map[string]string{
		"ELLO_OTLP_LOGS_ENDPOINT":         "https://collector.example:8451/custom/logs",
		"ELLO_OTLP_ENDPOINT":              "https://ignored.example:8451",
		"OTEL_EXPORTER_OTLP_HEADERS":      "x-env=base,x-b64=abc+def%3D%3D,x-team=core",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "X-Env=logs-layer",
		"ELLO_OTLP_HEADERS":               "x-env=ello-final,X-Trace-Source=ello%20server",
	}
	gotSpecific := loadOTLPLogEnv(func(k string) string { return specificEnv[k] })
	if gotSpecific.Endpoint != "https://collector.example:8451/custom/logs" {
		t.Fatalf("specific endpoint = %q, want custom path", gotSpecific.Endpoint)
	}
	if gotSpecific.Headers["x-env"] != "ello-final" {
		t.Fatalf("x-env header = %q, want ello-final (full=%v)", gotSpecific.Headers["x-env"], gotSpecific.Headers)
	}
	if gotSpecific.Headers["x-b64"] != "abc+def==" {
		t.Fatalf("x-b64 header = %q, want abc+def== (preserving literal '+')", gotSpecific.Headers["x-b64"])
	}
	if gotSpecific.Headers["X-Trace-Source"] != "ello server" {
		t.Fatalf("X-Trace-Source = %q, want 'ello server'", gotSpecific.Headers["X-Trace-Source"])
	}
	if gotSpecific.Headers["x-team"] != "core" {
		t.Fatalf("x-team = %q, want core", gotSpecific.Headers["x-team"])
	}

	// ELLO_TELEMETRY_OTLP_ENDPOINT serves as the final generic OTLP fallback aligned with ello doctor.
	telemetryFallback := loadOTLPLogEnv(func(k string) string {
		if k == "ELLO_TELEMETRY_OTLP_ENDPOINT" {
			return "https://collector.example:8451/telemetry"
		}
		return ""
	})
	if telemetryFallback.Endpoint != "https://collector.example:8451/telemetry/v1/logs" {
		t.Fatalf("ELLO_TELEMETRY_OTLP_ENDPOINT fallback = %q, want .../telemetry/v1/logs", telemetryFallback.Endpoint)
	}
}
