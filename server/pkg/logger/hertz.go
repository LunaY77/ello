package logger

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const hertzSourceTag = "hertz"

// hertzAdapter bridges CloudWeGo Hertz's hlog.FullLogger onto Ello's zap
// pipeline with a fixed source="hertz" attribute.
type hertzAdapter struct {
	mu       sync.RWMutex
	parent   *Logger
	target   *zap.Logger
	minLevel atomic.Int32
}

var _ hlog.FullLogger = (*hertzAdapter)(nil)

// NewHertzLogger adapts l to CloudWeGo Hertz's hlog.FullLogger interface,
// attaching source="hertz" to every emitted record and preserving context
// fields and OpenTelemetry trace/span IDs on Ctx*f calls.
func NewHertzLogger(l *Logger) hlog.FullLogger {
	if l == nil {
		l = Default()
	}
	derived := l.base.With(zap.String("source", hertzSourceTag)).WithOptions(zap.AddCallerSkip(2))
	a := &hertzAdapter{
		parent: l,
		target: derived,
	}
	a.minLevel.Store(int32(hlog.LevelTrace))
	return a
}

// SetLevel updates the Hertz-specific minimum threshold without mutating the
// underlying Logger's global level.
func (h *hertzAdapter) SetLevel(lvl hlog.Level) {
	h.minLevel.Store(int32(lvl))
}

// SetOutput redirects Hertz adapter logs to w using a redacted JSON core while
// preserving the source="hertz" attribute. Passing nil is a no-op.
func (h *hertzAdapter) SetOutput(w io.Writer) {
	if w == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	core := newRedactingCore(
		zapcore.NewCore(newJSONEncoder(), wrapWriteSyncer(w), h.parent.level),
		h.parent.redactor,
	)
	h.target = zap.New(core, zap.AddCaller(), zap.AddCallerSkip(2)).With(zap.String("source", hertzSourceTag))
}

func (h *hertzAdapter) activeTarget() *zap.Logger {
	h.mu.RLock()
	t := h.target
	h.mu.RUnlock()
	return t
}

func (h *hertzAdapter) log(ctx context.Context, hertzLvl hlog.Level, msg string) {
	if int32(hertzLvl) < h.minLevel.Load() {
		return
	}
	zapLvl := mapHertzLevel(hertzLvl)
	target := h.activeTarget()
	if !target.Core().Enabled(zapLvl) {
		return
	}
	fields := collectCallFields(ctx, nil, nil)
	if ce := target.Check(zapLvl, msg); ce != nil {
		ce.Write(fields...)
	}
}

func (h *hertzAdapter) logf(ctx context.Context, hertzLvl hlog.Level, format string, v ...any) {
	if int32(hertzLvl) < h.minLevel.Load() {
		return
	}
	zapLvl := mapHertzLevel(hertzLvl)
	target := h.activeTarget()
	if !target.Core().Enabled(zapLvl) {
		return
	}
	fields := collectCallFields(ctx, nil, nil)
	if ce := target.Check(zapLvl, fmt.Sprintf(format, v...)); ce != nil {
		ce.Write(fields...)
	}
}

func mapHertzLevel(lvl hlog.Level) zapcore.Level {
	switch lvl {
	case hlog.LevelTrace, hlog.LevelDebug:
		return zapcore.DebugLevel
	case hlog.LevelInfo, hlog.LevelNotice:
		return zapcore.InfoLevel
	case hlog.LevelWarn:
		return zapcore.WarnLevel
	case hlog.LevelError:
		return zapcore.ErrorLevel
	case hlog.LevelFatal:
		return zapcore.FatalLevel
	default:
		return zapcore.InfoLevel
	}
}

// Trace logs at DEBUG level.
func (h *hertzAdapter) Trace(v ...any) {
	h.log(context.Background(), hlog.LevelTrace, fmt.Sprint(v...))
}

// Debug logs at DEBUG level.
func (h *hertzAdapter) Debug(v ...any) {
	h.log(context.Background(), hlog.LevelDebug, fmt.Sprint(v...))
}

// Info logs at INFO level.
func (h *hertzAdapter) Info(v ...any) {
	h.log(context.Background(), hlog.LevelInfo, fmt.Sprint(v...))
}

// Notice logs at INFO level.
func (h *hertzAdapter) Notice(v ...any) {
	h.log(context.Background(), hlog.LevelNotice, fmt.Sprint(v...))
}

// Warn logs at WARN level.
func (h *hertzAdapter) Warn(v ...any) {
	h.log(context.Background(), hlog.LevelWarn, fmt.Sprint(v...))
}

// Error logs at ERROR level.
func (h *hertzAdapter) Error(v ...any) {
	h.log(context.Background(), hlog.LevelError, fmt.Sprint(v...))
}

// Fatal logs at FATAL level.
func (h *hertzAdapter) Fatal(v ...any) {
	h.log(context.Background(), hlog.LevelFatal, fmt.Sprint(v...))
}

// Tracef logs a formatted message at DEBUG level.
func (h *hertzAdapter) Tracef(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelTrace, format, v...)
}

// Debugf logs a formatted message at DEBUG level.
func (h *hertzAdapter) Debugf(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelDebug, format, v...)
}

// Infof logs a formatted message at INFO level.
func (h *hertzAdapter) Infof(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelInfo, format, v...)
}

// Noticef logs a formatted message at INFO level.
func (h *hertzAdapter) Noticef(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelNotice, format, v...)
}

// Warnf logs a formatted message at WARN level.
func (h *hertzAdapter) Warnf(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelWarn, format, v...)
}

// Errorf logs a formatted message at ERROR level.
func (h *hertzAdapter) Errorf(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelError, format, v...)
}

// Fatalf logs a formatted message at FATAL level.
func (h *hertzAdapter) Fatalf(format string, v ...any) {
	h.logf(context.Background(), hlog.LevelFatal, format, v...)
}

// CtxTracef logs a formatted message with ctx at DEBUG level.
func (h *hertzAdapter) CtxTracef(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelTrace, format, v...)
}

// CtxDebugf logs a formatted message with ctx at DEBUG level.
func (h *hertzAdapter) CtxDebugf(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelDebug, format, v...)
}

// CtxInfof logs a formatted message with ctx at INFO level.
func (h *hertzAdapter) CtxInfof(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelInfo, format, v...)
}

// CtxNoticef logs a formatted message with ctx at INFO level.
func (h *hertzAdapter) CtxNoticef(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelNotice, format, v...)
}

// CtxWarnf logs a formatted message with ctx at WARN level.
func (h *hertzAdapter) CtxWarnf(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelWarn, format, v...)
}

// CtxErrorf logs a formatted message with ctx at ERROR level.
func (h *hertzAdapter) CtxErrorf(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelError, format, v...)
}

// CtxFatalf logs a formatted message with ctx at FATAL level.
func (h *hertzAdapter) CtxFatalf(ctx context.Context, format string, v ...any) {
	h.logf(ctx, hlog.LevelFatal, format, v...)
}
