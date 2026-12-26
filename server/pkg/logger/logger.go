package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Option customizes Logger construction via NewWithCore.
type Option func(*buildOptions)

type buildOptions struct {
	level      zap.AtomicLevel
	redactor   *fieldRedactor
	zapOptions []zap.Option
	noCaller   bool
}

// WithZapOptions appends raw zap.Option values (such as zap.WithFatalHook or
// zap.WithClock) when constructing a Logger via NewWithCore.
func WithZapOptions(opts ...zap.Option) Option {
	return func(o *buildOptions) {
		o.zapOptions = append(o.zapOptions, opts...)
	}
}

// WithCoreRedactor overrides the TextRedactor applied by NewWithCore.
func WithCoreRedactor(redactor TextRedactor) Option {
	return func(o *buildOptions) {
		o.redactor = newFieldRedactor(redactor, nil, nil)
	}
}

// WithCoreLevel binds an explicit zap.AtomicLevel to a Logger created via NewWithCore.
func WithCoreLevel(level zap.AtomicLevel) Option {
	return func(o *buildOptions) {
		o.level = level
	}
}

// WithoutCaller disables caller file:line capture on a Logger created via NewWithCore.
func WithoutCaller() Option {
	return func(o *buildOptions) {
		o.noCaller = true
	}
}

type loggerLifecycle struct {
	closeOnce  sync.Once
	closeErr   error
	closers    []io.Closer
	otlp       *sdklog.LoggerProvider
	otlpClient *http.Client
	sinks      []*rotatingFileSink
}

// Logger is Ello's structured logger wrapping go.uber.org/zap with redaction,
// context-field propagation, OTel trace/span binding, dual rotating JSONL
// files, and optional OTLP/HTTP export.
type Logger struct {
	base      *zap.Logger
	caller    *zap.Logger
	level     zap.AtomicLevel
	redactor  *fieldRedactor
	lifecycle *loggerLifecycle
	ownsLife  bool
}

var (
	defaultLogger   atomic.Pointer[Logger]
	fallbackOnce    sync.Once
	fallbackDefault *Logger
)

// New constructs a Logger configured according to cfg using context.Background().
// Callers with a lifecycle context should prefer NewWithContext. Callers must
// invoke Shutdown(ctx) during graceful teardown to flush OTLP batches and
// release rotating log file handles.
func New(cfg Config) (*Logger, error) {
	return NewWithContext(context.Background(), cfg)
}

// NewWithContext constructs a Logger configured according to cfg, propagating
// ctx into optional OTLP exporter initialization. Callers must invoke
// Shutdown(ctx) during graceful teardown to flush OTLP batches and release
// rotating log file handles.
func NewWithContext(ctx context.Context, cfg Config) (*Logger, error) {
	minLevel, err := ParseLevel(cfg.Level)
	if err != nil {
		return nil, err
	}
	atomicLvl := zap.NewAtomicLevelAt(minLevel)

	consoleFmt, err := resolveConsoleFormat(cfg.ConsoleFormat)
	if err != nil {
		return nil, err
	}

	otlpComp, err := buildOTLPComponent(ctx, cfg.OTLP, atomicLvl)
	if err != nil {
		return nil, err
	}

	redactor := newFieldRedactor(cfg.Redactor, cfg.RedactFunc, cfg.SecretRegistry, otlpComp.secrets...)

	life := &loggerLifecycle{
		otlp:       otlpComp.provider,
		otlpClient: otlpComp.httpClient,
	}
	cleanupOnErr := func() {
		for _, c := range life.closers {
			_ = c.Close()
		}
		if life.otlp != nil {
			_ = life.otlp.Shutdown(context.WithoutCancel(ctx))
		}
		if life.otlpClient != nil {
			life.otlpClient.CloseIdleConnections()
		}
	}

	var cores []zapcore.Core

	if logDir := strings.TrimSpace(cfg.LogDir); logDir != "" {
		if err := ensureSecureLogDir(logDir); err != nil {
			cleanupOnErr()
			return nil, err
		}
		serverRot := resolveServerRotation(cfg.ServerFile)
		serverSink, err := newRotatingFileSink(logDir, serverRot)
		if err != nil {
			cleanupOnErr()
			return nil, err
		}
		life.closers = append(life.closers, serverSink)
		life.sinks = append(life.sinks, serverSink)

		errorRot := resolveErrorRotation(cfg.ErrorFile)
		errorSink, err := newRotatingFileSink(logDir, errorRot)
		if err != nil {
			cleanupOnErr()
			return nil, err
		}
		life.closers = append(life.closers, errorSink)
		life.sinks = append(life.sinks, errorSink)

		stdCore := zapcore.NewCore(newJSONEncoder(), serverSink, atomicLvl)
		errEnabler := zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= zapcore.ErrorLevel && atomicLvl.Enabled(lvl)
		})
		errCore := zapcore.NewCore(newJSONEncoder(), errorSink, errEnabler)

		cores = append(cores,
			newRedactingCore(stdCore, redactor),
			newRedactingCore(errCore, redactor),
		)
	}

	if cfg.Console {
		writer := cfg.ConsoleWriter
		if writer == nil {
			writer = os.Stderr
		}
		consoleCore := zapcore.NewCore(newConsoleEncoder(consoleFmt), wrapWriteSyncer(writer), atomicLvl)
		cores = append(cores, newRedactingCore(consoleCore, redactor))
	}

	if otlpComp.core != nil {
		cores = append(cores, newRedactingCore(otlpComp.core, redactor))
	}

	rootCore := zapcore.NewTee(cores...)
	var zapOpts []zap.Option
	if !cfg.DisableCaller {
		zapOpts = append(zapOpts, zap.AddCaller())
	}
	base := zap.New(rootCore, zapOpts...)
	return &Logger{
		base:      base,
		caller:    base.WithOptions(zap.AddCallerSkip(2)),
		level:     atomicLvl,
		redactor:  redactor,
		lifecycle: life,
		ownsLife:  true,
	}, nil
}

// NewWithCore wraps an explicit zapcore.Core in a Logger with redaction. It is
// intended for isolated unit tests and custom pipelines without touching
// process-global state.
func NewWithCore(core zapcore.Core, opts ...Option) *Logger {
	bo := buildOptions{
		level:    zap.NewAtomicLevelAt(zapcore.DebugLevel),
		redactor: newFieldRedactor(nil, nil, nil),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&bo)
		}
	}
	wrapped := newRedactingCore(core, bo.redactor)
	zapOpts := make([]zap.Option, 0, len(bo.zapOptions)+1)
	if !bo.noCaller {
		zapOpts = append(zapOpts, zap.AddCaller())
	}
	zapOpts = append(zapOpts, bo.zapOptions...)
	base := zap.New(wrapped, zapOpts...)
	return &Logger{
		base:     base,
		caller:   base.WithOptions(zap.AddCallerSkip(2)),
		level:    bo.level,
		redactor: bo.redactor,
		ownsLife: false,
	}
}

// Default returns the process-wide default Logger. Before SetDefault is called,
// it lazily initializes a safe redacted JSON logger writing INFO+ to stderr.
func Default() *Logger {
	if l := defaultLogger.Load(); l != nil {
		return l
	}
	fallbackOnce.Do(func() {
		redactor := newFieldRedactor(nil, nil, nil)
		lvl := zap.NewAtomicLevelAt(zapcore.InfoLevel)
		core := newRedactingCore(
			zapcore.NewCore(newJSONEncoder(), wrapWriteSyncer(os.Stderr), lvl),
			redactor,
		)
		base := zap.New(core, zap.AddCaller())
		fallbackDefault = &Logger{
			base:     base,
			caller:   base.WithOptions(zap.AddCallerSkip(2)),
			level:    lvl,
			redactor: redactor,
		}
	})
	return fallbackDefault
}

// SetDefault atomically replaces the process-wide default Logger. Passing nil
// restores the built-in stderr fallback logger.
func SetDefault(l *Logger) {
	defaultLogger.Store(l)
}

// InstalledDefault returns the process-wide Logger installed via SetDefault,
// or (nil, false) when no explicit default logger is currently installed.
// Infrastructure packages such as DAL initialization use this check to mount
// structured logging only when the host process has initialized logging,
// keeping isolated unit tests silent with zero stderr side effects.
func InstalledDefault() (*Logger, bool) {
	l := defaultLogger.Load()
	return l, l != nil
}

// Zap returns the underlying redacted *zap.Logger for advanced integrations.
func (l *Logger) Zap() *zap.Logger {
	if l == nil {
		return Default().base
	}
	return l.base
}

// Level returns the Logger's current dynamic minimum level.
func (l *Logger) Level() zapcore.Level {
	if l == nil {
		return Default().Level()
	}
	return l.level.Level()
}

// SetLevel dynamically updates the Logger's minimum level at runtime.
func (l *Logger) SetLevel(lvl zapcore.Level) {
	if l == nil {
		return
	}
	l.level.SetLevel(lvl)
}

// WithFields returns a derived Logger that permanently attaches kv to every
// record it emits. The derived Logger shares sinks with its parent and does
// not take ownership of Shutdown.
func (l *Logger) WithFields(kv ...any) *Logger {
	if l == nil {
		l = Default()
	}
	fields := fieldsFromKV(kv...)
	if len(fields) == 0 {
		return l
	}
	child := l.base.With(fields...)
	return &Logger{
		base:      child,
		caller:    child.WithOptions(zap.AddCallerSkip(2)),
		level:     l.level,
		redactor:  l.redactor,
		lifecycle: l.lifecycle,
		ownsLife:  false,
	}
}

// Named returns a derived Logger with a sub-logger name attached.
func (l *Logger) Named(name string) *Logger {
	if l == nil {
		l = Default()
	}
	child := l.base.Named(name)
	return &Logger{
		base:      child,
		caller:    child.WithOptions(zap.AddCallerSkip(2)),
		level:     l.level,
		redactor:  l.redactor,
		lifecycle: l.lifecycle,
		ownsLife:  false,
	}
}

// Sync flushes buffered zap entries, ignoring benign non-syncable device errors
// on stderr/stdout pipes.
func (l *Logger) Sync() error {
	if l == nil {
		return nil
	}
	if err := l.base.Sync(); err != nil && !isIgnorableSyncError(err) {
		return err
	}
	return nil
}

// ForceFlush flushes pending OTLP log batches without shutting down the Logger.
func (l *Logger) ForceFlush(ctx context.Context) error {
	if l == nil || l.lifecycle == nil || l.lifecycle.otlp == nil {
		return nil
	}
	return l.lifecycle.otlp.ForceFlush(ctx)
}

// Shutdown deterministically flushes local sinks and OTLP batches, stops the
// OTLP BatchProcessor goroutines, and closes rotating log file handles.
// Calling Shutdown multiple times is safe and idempotent.
func (l *Logger) Shutdown(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if !l.ownsLife || l.lifecycle == nil {
		return l.Sync()
	}
	l.lifecycle.closeOnce.Do(func() {
		var errs []error
		if err := l.Sync(); err != nil {
			errs = append(errs, err)
		}
		if l.lifecycle.otlp != nil {
			if err := l.lifecycle.otlp.Shutdown(ctx); err != nil {
				errs = append(errs, fmt.Errorf("shutdown otlp log provider: %w", err))
			}
		}
		if l.lifecycle.otlpClient != nil {
			l.lifecycle.otlpClient.CloseIdleConnections()
		}
		for _, c := range l.lifecycle.closers {
			if err := c.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close log sink: %w", err))
			}
		}
		l.lifecycle.closeErr = errors.Join(errs...)
	})
	return l.lifecycle.closeErr
}

func (l *Logger) enabled(lvl zapcore.Level) bool {
	if l == nil {
		return Default().base.Core().Enabled(lvl)
	}
	return l.base.Core().Enabled(lvl)
}

func (l *Logger) emit(ctx context.Context, target *zap.Logger, lvl zapcore.Level, msg string, err error, kv []any) {
	if !target.Core().Enabled(lvl) {
		return
	}
	fields := collectCallFields(ctx, err, kv)
	if ce := target.Check(lvl, msg); ce != nil {
		ce.Write(fields...)
	}
}

// Debug emits a DEBUG-level structured log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Debug(ctx context.Context, msg string, kv ...any) {
	if l == nil {
		l = Default()
	}
	l.emit(ctx, l.caller, zapcore.DebugLevel, msg, nil, kv)
}

// Info emits an INFO-level structured log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Info(ctx context.Context, msg string, kv ...any) {
	if l == nil {
		l = Default()
	}
	l.emit(ctx, l.caller, zapcore.InfoLevel, msg, nil, kv)
}

// Warn emits a WARN-level structured log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Warn(ctx context.Context, msg string, kv ...any) {
	if l == nil {
		l = Default()
	}
	l.emit(ctx, l.caller, zapcore.WarnLevel, msg, nil, kv)
}

// Error emits an ERROR-level structured log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Error(ctx context.Context, msg string, kv ...any) {
	if l == nil {
		l = Default()
	}
	l.emit(ctx, l.caller, zapcore.ErrorLevel, msg, nil, kv)
}

// WarnErr emits a WARN-level structured log with err attached under the
// canonical "error" field when non-nil.
func (l *Logger) WarnErr(ctx context.Context, msg string, err error, kv ...any) {
	if l == nil {
		l = Default()
	}
	l.emit(ctx, l.caller, zapcore.WarnLevel, msg, err, kv)
}

// ErrorErr emits an ERROR-level structured log with err attached under the
// canonical "error" field when non-nil.
func (l *Logger) ErrorErr(ctx context.Context, msg string, err error, kv ...any) {
	if l == nil {
		l = Default()
	}
	l.emit(ctx, l.caller, zapcore.ErrorLevel, msg, err, kv)
}

// Debugf emits a formatted DEBUG-level log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Debugf(ctx context.Context, format string, args ...any) {
	if l == nil {
		l = Default()
	}
	if !l.caller.Core().Enabled(zapcore.DebugLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.DebugLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Infof emits a formatted INFO-level log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Infof(ctx context.Context, format string, args ...any) {
	if l == nil {
		l = Default()
	}
	if !l.caller.Core().Enabled(zapcore.InfoLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.InfoLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Warnf emits a formatted WARN-level log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Warnf(ctx context.Context, format string, args ...any) {
	if l == nil {
		l = Default()
	}
	if !l.caller.Core().Enabled(zapcore.WarnLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.WarnLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Errorf emits a formatted ERROR-level log enriched with context fields and
// active OpenTelemetry trace/span IDs.
func (l *Logger) Errorf(ctx context.Context, format string, args ...any) {
	if l == nil {
		l = Default()
	}
	if !l.caller.Core().Enabled(zapcore.ErrorLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.ErrorLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Debug emits a DEBUG-level structured log via Default().
func Debug(ctx context.Context, msg string, kv ...any) {
	l := Default()
	l.emit(ctx, l.caller, zapcore.DebugLevel, msg, nil, kv)
}

// Info emits an INFO-level structured log via Default().
func Info(ctx context.Context, msg string, kv ...any) {
	l := Default()
	l.emit(ctx, l.caller, zapcore.InfoLevel, msg, nil, kv)
}

// Warn emits a WARN-level structured log via Default().
func Warn(ctx context.Context, msg string, kv ...any) {
	l := Default()
	l.emit(ctx, l.caller, zapcore.WarnLevel, msg, nil, kv)
}

// Error emits an ERROR-level structured log via Default().
func Error(ctx context.Context, msg string, kv ...any) {
	l := Default()
	l.emit(ctx, l.caller, zapcore.ErrorLevel, msg, nil, kv)
}

// WarnErr emits a WARN-level structured log with err via Default().
func WarnErr(ctx context.Context, msg string, err error, kv ...any) {
	l := Default()
	l.emit(ctx, l.caller, zapcore.WarnLevel, msg, err, kv)
}

// ErrorErr emits an ERROR-level structured log with err via Default().
func ErrorErr(ctx context.Context, msg string, err error, kv ...any) {
	l := Default()
	l.emit(ctx, l.caller, zapcore.ErrorLevel, msg, err, kv)
}

// Debugf emits a formatted DEBUG-level log via Default().
func Debugf(ctx context.Context, format string, args ...any) {
	l := Default()
	if !l.caller.Core().Enabled(zapcore.DebugLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.DebugLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Infof emits a formatted INFO-level log via Default().
func Infof(ctx context.Context, format string, args ...any) {
	l := Default()
	if !l.caller.Core().Enabled(zapcore.InfoLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.InfoLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Warnf emits a formatted WARN-level log via Default().
func Warnf(ctx context.Context, format string, args ...any) {
	l := Default()
	if !l.caller.Core().Enabled(zapcore.WarnLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.WarnLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Errorf emits a formatted ERROR-level log via Default().
func Errorf(ctx context.Context, format string, args ...any) {
	l := Default()
	if !l.caller.Core().Enabled(zapcore.ErrorLevel) {
		return
	}
	l.emit(ctx, l.caller, zapcore.ErrorLevel, fmt.Sprintf(format, args...), nil, nil)
}

// Sync flushes the default Logger.
func Sync() error {
	return Default().Sync()
}

// Shutdown flushes and closes the default Logger.
func Shutdown(ctx context.Context) error {
	return Default().Shutdown(ctx)
}
