package logger

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const slogSourceTag = "slog"

type slogScope struct {
	group string
	attrs []slog.Attr
}

// slogHandler adapts Ello's *Logger to Go's standard log/slog.Handler so
// third-party libraries and stdlib slog calls inherit context fields,
// OpenTelemetry trace/span IDs, redaction, and zapcore.NewTee fan-out.
type slogHandler struct {
	logger *Logger
	scopes []slogScope
}

var _ slog.Handler = (*slogHandler)(nil)

// NewSlogHandler returns a log/slog.Handler backed by l. Downstream calls such
// as slog.InfoContext(ctx, ...) automatically carry With(ctx, ...) fields,
// active OpenTelemetry trace_id/span_id, source="slog", secret redaction, and
// dual-file/OTLP fan-out.
func NewSlogHandler(l *Logger) slog.Handler {
	if l == nil {
		l = Default()
	}
	return &slogHandler{
		logger: l,
		scopes: []slogScope{{}},
	}
}

// Enabled reports whether the underlying zap core accepts level.
func (h *slogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return h.logger.enabled(mapSlogLevel(level))
}

// WithAttrs returns a new Handler carrying attrs in the current group scope
// without mutating the receiver.
func (h *slogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	scopes := cloneSlogScopes(h.scopes)
	last := len(scopes) - 1
	existing := scopes[last].attrs
	next := make([]slog.Attr, len(existing)+len(attrs))
	copy(next, existing)
	copy(next[len(existing):], attrs)
	scopes[last].attrs = next
	return &slogHandler{
		logger: h.logger,
		scopes: scopes,
	}
}

// WithGroup returns a new Handler nesting subsequent attributes under name.
// Per log/slog.Handler rules, an empty name returns the receiver unchanged.
func (h *slogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	scopes := make([]slogScope, len(h.scopes)+1)
	copy(scopes, h.scopes)
	scopes[len(h.scopes)] = slogScope{group: name}
	return &slogHandler{
		logger: h.logger,
		scopes: scopes,
	}
}

// Handle converts r into a zapcore.Entry enriched with ctx fields, OTel
// trace/span IDs, and source="slog", then writes through the Logger's core.
func (h *slogHandler) Handle(ctx context.Context, r slog.Record) error {
	zapLvl := mapSlogLevel(r.Level)
	core := h.logger.base.Core()
	if !core.Enabled(zapLvl) {
		return nil
	}

	var recordAttrs []slog.Attr
	if n := r.NumAttrs(); n > 0 {
		recordAttrs = make([]slog.Attr, 0, n)
		r.Attrs(func(a slog.Attr) bool {
			recordAttrs = append(recordAttrs, a)
			return true
		})
	}

	slogFields := buildScopedSlogFields(h.scopes, recordAttrs)
	fields := collectCallFields(ctx, nil, nil, slogFields...)
	if !hasFieldKey(fields, "source") {
		fields = append(fields, zap.String("source", slogSourceTag))
	}

	ts := r.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	ent := zapcore.Entry{
		Level:      zapLvl,
		Time:       ts,
		LoggerName: h.logger.base.Name(),
		Message:    r.Message,
		Caller:     slogEntryCaller(r.PC),
	}
	if ce := core.Check(ent, nil); ce != nil {
		ce.Write(fields...)
	}
	return nil
}

func mapSlogLevel(level slog.Level) zapcore.Level {
	switch {
	case level < slog.LevelInfo:
		return zapcore.DebugLevel
	case level < slog.LevelWarn:
		return zapcore.InfoLevel
	case level < slog.LevelError:
		return zapcore.WarnLevel
	default:
		return zapcore.ErrorLevel
	}
}

func slogEntryCaller(pc uintptr) zapcore.EntryCaller {
	if pc == 0 {
		return zapcore.EntryCaller{}
	}
	frames := runtime.CallersFrames([]uintptr{pc})
	frame, _ := frames.Next()
	return zapcore.NewEntryCaller(frame.PC, frame.File, frame.Line, frame.PC != 0)
}

func cloneSlogScopes(src []slogScope) []slogScope {
	out := make([]slogScope, len(src))
	copy(out, src)
	return out
}

func buildScopedSlogFields(scopes []slogScope, recordAttrs []slog.Attr) []zap.Field {
	var nested []zap.Field
	for i := len(scopes) - 1; i >= 0; i-- {
		scope := scopes[i]
		var current []zap.Field
		for _, a := range scope.attrs {
			current = appendSlogAttr(current, a)
		}
		if i == len(scopes)-1 {
			for _, a := range recordAttrs {
				current = appendSlogAttr(current, a)
			}
		}
		if len(nested) > 0 {
			current = append(current, nested...)
		}
		if scope.group == "" {
			nested = current
			continue
		}
		if len(current) == 0 {
			nested = nil
			continue
		}
		nested = []zap.Field{zap.Dict(scope.group, current...)}
	}
	return nested
}

func appendSlogAttr(dst []zap.Field, attr slog.Attr) []zap.Field {
	attr.Value = attr.Value.Resolve()
	if attr.Equal(slog.Attr{}) {
		return dst
	}
	if attr.Value.Kind() == slog.KindGroup {
		groupAttrs := attr.Value.Group()
		if len(groupAttrs) == 0 {
			return dst
		}
		var children []zap.Field
		for _, child := range groupAttrs {
			children = appendSlogAttr(children, child)
		}
		if len(children) == 0 {
			return dst
		}
		if attr.Key == "" {
			return append(dst, children...)
		}
		return append(dst, zap.Dict(attr.Key, children...))
	}
	if attr.Key == "" {
		return dst
	}
	return append(dst, slogAttrToZapField(attr.Key, attr.Value))
}

func slogAttrToZapField(key string, val slog.Value) zap.Field {
	switch val.Kind() {
	case slog.KindBool:
		return zap.Bool(key, val.Bool())
	case slog.KindDuration:
		return zap.Duration(key, val.Duration())
	case slog.KindFloat64:
		return zap.Float64(key, val.Float64())
	case slog.KindInt64:
		return zap.Int64(key, val.Int64())
	case slog.KindString:
		return zap.String(key, val.String())
	case slog.KindTime:
		return zap.Time(key, val.Time())
	case slog.KindUint64:
		return zap.Uint64(key, val.Uint64())
	case slog.KindAny:
		return fieldFromPair(key, val.Any())
	default:
		return zap.Any(key, val.Any())
	}
}

func hasFieldKey(fields []zap.Field, key string) bool {
	for _, f := range fields {
		if f.Key == key && f.Type != zapcore.SkipType {
			return true
		}
	}
	return false
}
