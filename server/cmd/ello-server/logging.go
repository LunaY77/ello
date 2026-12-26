package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"

	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/logger"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	loggerShutdownTimeout = 3 * time.Second
	maxAPITokenFileBytes  = 4096
)

type serveLoggerHandle struct {
	logger       *logger.Logger
	secrets      *eventbus.InMemorySecretRegistry
	logDir       string
	level        string
	otlpEnabled  bool
	prevLogger   *logger.Logger
	hasPrevLog   bool
	prevSlog     *slog.Logger
	prevHertzLog hlog.FullLogger
}

// initServeLogger constructs Ello's structured zap logger for ello-server serve
// and wires it onto process-wide logger.Default, standard-library slog.Default,
// and CloudWeGo Hertz hlog before database and HTTP server initialization.
// Short-lived offline maintenance subcommands (db migrate, devices, telemetry)
// intentionally skip daemon file/OTLP logger wiring to avoid competing with a
// running server's log rotation handles.
func initServeLogger(
	ctx context.Context,
	cfg *configs.Config,
	version, dataDir, tokenPath, tokenOverride string,
	stderr io.Writer,
) (*serveLoggerHandle, error) {
	if stderr == nil {
		stderr = os.Stderr
	}
	logDir := cfg.Log.EffectiveDir(dataDir)
	level := cfg.Log.EffectiveLevel()
	otlpEnv := configs.LoadOTLPLogEnv()

	serviceName := strings.TrimSpace(cfg.Telemetry.ServiceName)
	if serviceName == "" {
		serviceName = logger.DefaultServiceName
	}

	secretReg := buildServeLogSecretRegistry(tokenPath, tokenOverride)

	logCfg := logger.Config{
		Level:  level,
		LogDir: logDir,
		ServerFile: logger.RotationConfig{
			MaxSizeMB:  cfg.Log.MaxSizeMB,
			MaxBackups: cfg.Log.MaxBackups,
			MaxAgeDays: cfg.Log.MaxAgeDays,
		},
		ErrorFile: logger.RotationConfig{
			MaxSizeMB:  cfg.Log.ErrorMaxSizeMB,
			MaxBackups: cfg.Log.ErrorMaxBackups,
			MaxAgeDays: cfg.Log.MaxAgeDays,
		},
		Console:        cfg.Log.EffectiveConsole(),
		ConsoleFormat:  logger.ConsoleFormat(cfg.Log.EffectiveConsoleFormat()),
		ConsoleWriter:  stderr,
		SecretRegistry: secretReg,
		OTLP: logger.OTLPConfig{
			Endpoint:       otlpEnv.Endpoint,
			BearerToken:    otlpEnv.BearerToken,
			Headers:        otlpEnv.Headers,
			Insecure:       otlpEnv.Insecure,
			Level:          otlpEnv.Level,
			ServiceName:    serviceName,
			ServiceVersion: strings.TrimSpace(version),
			UseGzip:        otlpEnv.UseGzip,
		},
	}

	srvLog, err := logger.NewWithContext(ctx, logCfg)
	if err != nil {
		return nil, fmt.Errorf("init server logger: %w", err)
	}

	prevLog, hasPrev := logger.InstalledDefault()
	handle := &serveLoggerHandle{
		logger:       srvLog,
		secrets:      secretReg,
		logDir:       logDir,
		level:        level,
		otlpEnabled:  otlpEnv.Endpoint != "",
		prevLogger:   prevLog,
		hasPrevLog:   hasPrev,
		prevSlog:     slog.Default(),
		prevHertzLog: hlog.DefaultLogger(),
	}

	logger.SetDefault(srvLog)
	slog.SetDefault(slog.New(logger.NewSlogHandler(srvLog)))
	hlog.SetLogger(logger.NewHertzLogger(srvLog))
	return handle, nil
}

// RegisterSecret registers a runtime credential into the live redaction
// registry so subsequent local JSONL and OTLP log emissions scrub it to
// [REDACTED].
func (h *serveLoggerHandle) RegisterSecret(secret string) {
	if h == nil || h.secrets == nil {
		return
	}
	if trimmed := strings.TrimSpace(secret); trimmed != "" {
		h.secrets.Register(trimmed)
	}
}

// RegisterTokenFile reads a persisted host api.token file (if present as a safe
// regular non-symlink file) and registers its value into the live redaction
// registry. Calling this after app.New ensures freshly generated cold-start
// host tokens are always scrubbed in subsequent logs.
func (h *serveLoggerHandle) RegisterTokenFile(tokenPath string) {
	if h == nil || h.secrets == nil {
		return
	}
	registerTokenFileIntoRegistry(h.secrets, tokenPath)
}

// Shutdown restores process-wide logger hooks, flushes local JSONL buffers and
// remote OTLP batches within a bounded timeout, and closes rotating file handles.
func (h *serveLoggerHandle) Shutdown(ctx context.Context) error {
	if h == nil || h.logger == nil {
		return nil
	}
	if h.prevHertzLog != nil {
		hlog.SetLogger(h.prevHertzLog)
	}
	if h.prevSlog != nil {
		slog.SetDefault(h.prevSlog)
	}
	if h.hasPrevLog {
		logger.SetDefault(h.prevLogger)
	} else {
		logger.SetDefault(nil)
	}

	shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loggerShutdownTimeout)
	defer cancel()
	return h.logger.Shutdown(shutCtx)
}

func buildServeLogSecretRegistry(tokenPath, tokenOverride string) *eventbus.InMemorySecretRegistry {
	reg := eventbus.NewInMemorySecretRegistry(eventbus.DefaultMaxSecrets, eventbus.DefaultMinSecretLength)
	if tok := strings.TrimSpace(tokenOverride); tok != "" {
		reg.Register(tok)
	}
	for _, envKey := range []string{
		"ELLO_API_TOKEN",
		"ELLO_OTLP_BEARER_TOKEN",
		"LANGFUSE_PUBLIC_KEY",
		"LANGFUSE_SECRET_KEY",
	} {
		if secret := strings.TrimSpace(os.Getenv(envKey)); secret != "" {
			reg.Register(secret)
		}
	}
	// Register sensitive OTLP header credentials even when no OTLP endpoint is configured.
	for _, secret := range logger.ExtractSensitiveHeaderSecrets(configs.LoadOTLPLogHeadersEnv()) {
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			reg.Register(trimmed)
		}
	}
	registerTokenFileIntoRegistry(reg, tokenPath)
	return reg
}

func registerTokenFileIntoRegistry(reg *eventbus.InMemorySecretRegistry, tokenPath string) {
	if reg == nil {
		return
	}
	trimmedPath := strings.TrimSpace(tokenPath)
	if trimmedPath == "" {
		return
	}
	if err := safefs.ValidateSecretFilePath(trimmedPath); err != nil {
		return
	}
	parent := filepath.Dir(trimmedPath)
	if err := safefs.AssertSafeParentDirChain(parent); err != nil {
		return
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()

	base := filepath.Base(trimmedPath)
	lstatInfo, err := root.Lstat(base)
	if err != nil {
		return
	}
	if err := safefs.AssertSafeRegularFile(trimmedPath, lstatInfo); err != nil {
		return
	}
	if lstatInfo.Size() <= 0 || lstatInfo.Size() > maxAPITokenFileBytes {
		return
	}

	f, err := root.Open(base)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	openInfo, err := f.Stat()
	if err != nil || !openInfo.Mode().IsRegular() || openInfo.Size() <= 0 || openInfo.Size() > maxAPITokenFileBytes {
		return
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxAPITokenFileBytes+1))
	if err != nil || int64(len(raw)) > maxAPITokenFileBytes {
		return
	}
	tok := strings.TrimSpace(string(raw))
	if !isPrintableNonWhitespaceASCII(tok) {
		return
	}
	reg.Register(tok)
}

func isPrintableNonWhitespaceASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
