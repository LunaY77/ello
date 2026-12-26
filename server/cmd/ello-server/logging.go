package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"

	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/logger"
)

const loggerShutdownTimeout = 3 * time.Second

type serveLoggerHandle struct {
	logger       *logger.Logger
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
	version, dataDir, tokenOverride string,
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

	secretReg := buildServeLogSecretRegistry(tokenOverride)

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

func buildServeLogSecretRegistry(tokenOverride string) eventbus.SecretRegistry {
	reg := eventbus.NewInMemorySecretRegistry(eventbus.DefaultMaxSecrets, eventbus.DefaultMinSecretLength)
	if tok := strings.TrimSpace(tokenOverride); tok != "" {
		reg.Register(tok)
	}
	for _, envKey := range []string{"ELLO_API_TOKEN", "LANGFUSE_PUBLIC_KEY", "LANGFUSE_SECRET_KEY"} {
		if secret := strings.TrimSpace(os.Getenv(envKey)); secret != "" {
			reg.Register(secret)
		}
	}
	if reg.Len() == 0 {
		return nil
	}
	return reg
}
