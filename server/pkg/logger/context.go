package logger

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const (
	danglingKVKey = "logger.dangling_arg"
	traceIDKey    = "trace_id"
	spanIDKey     = "span_id"
)

type ctxFieldsKey struct{}

// With returns a derived context carrying copy-on-write structured zap fields.
// Each element of kv may be either a pre-built zap.Field or a key/value pair.
// Concurrent goroutines branching from the same parent context never share a
// mutable backing slice; duplicate keys override earlier values cleanly.
func With(ctx context.Context, kv ...any) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	added := fieldsFromKV(kv...)
	if len(added) == 0 {
		return ctx
	}
	existing := rawContextFields(ctx)
	merged := mergeFieldsCOW(existing, added)
	return context.WithValue(ctx, ctxFieldsKey{}, merged)
}

// ContextFields returns a defensive copy of the zap fields attached to ctx via With.
func ContextFields(ctx context.Context) []zap.Field {
	raw := rawContextFields(ctx)
	if len(raw) == 0 {
		return nil
	}
	out := make([]zap.Field, len(raw))
	copy(out, raw)
	return out
}

func rawContextFields(ctx context.Context) []zap.Field {
	if ctx == nil {
		return nil
	}
	fields, _ := ctx.Value(ctxFieldsKey{}).([]zap.Field)
	return fields
}

// mergeFieldsCOW creates a brand-new tightly sized slice (len == cap) combining
// existing and added with last-write-wins key deduplication. Neither existing
// nor added is mutated.
func mergeFieldsCOW(existing, added []zap.Field) []zap.Field {
	buf := make([]zap.Field, 0, len(existing)+len(added))
	indexByKey := make(map[string]int, len(existing)+len(added))

	appendOne := func(f zap.Field) {
		if f.Key != "" && f.Type != zapcore.SkipType && f.Type != zapcore.NamespaceType {
			if idx, ok := indexByKey[f.Key]; ok {
				buf[idx] = f
				return
			}
			indexByKey[f.Key] = len(buf)
		}
		buf = append(buf, f)
	}
	for _, f := range existing {
		appendOne(f)
	}
	for _, f := range added {
		appendOne(f)
	}
	// Clip capacity so no subsequent append can alias this slice's backing array.
	return buf[:len(buf):len(buf)]
}

func fieldsFromKV(kv ...any) []zap.Field {
	if len(kv) == 0 {
		return nil
	}
	out := make([]zap.Field, 0, (len(kv)+1)/2)
	for i := 0; i < len(kv); {
		if f, ok := kv[i].(zap.Field); ok {
			out = append(out, f)
			i++
			continue
		}
		if i+1 >= len(kv) {
			out = append(out, zap.Any(danglingKVKey, kv[i]))
			break
		}
		key, ok := kv[i].(string)
		if !ok {
			key = fmt.Sprint(kv[i])
		}
		out = append(out, fieldFromPair(key, kv[i+1]))
		i += 2
	}
	return out
}

func fieldFromPair(key string, val any) zap.Field {
	switch v := val.(type) {
	case string:
		return zap.String(key, v)
	case int:
		return zap.Int(key, v)
	case int64:
		return zap.Int64(key, v)
	case int32:
		return zap.Int32(key, v)
	case uint:
		return zap.Uint(key, v)
	case uint64:
		return zap.Uint64(key, v)
	case uint32:
		return zap.Uint32(key, v)
	case float64:
		return zap.Float64(key, v)
	case float32:
		return zap.Float32(key, v)
	case bool:
		return zap.Bool(key, v)
	case time.Duration:
		return zap.Duration(key, v)
	case time.Time:
		return zap.Time(key, v)
	case []string:
		return zap.Strings(key, v)
	case []byte:
		return zap.ByteString(key, v)
	case StackTrace:
		return zap.String(key, v.String())
	case *StackTrace:
		if v == nil {
			return zap.String(key, "")
		}
		return zap.String(key, v.String())
	case error:
		if key == "error" {
			return zap.Error(v)
		}
		return zap.NamedError(key, v)
	default:
		return zap.Any(key, v)
	}
}

// extractSpanFields reads the active OpenTelemetry SpanContext from ctx and
// appends valid non-zero trace_id (32-char hex) and span_id (16-char hex).
func extractSpanFields(ctx context.Context, dst []zap.Field) []zap.Field {
	if ctx == nil {
		return dst
	}
	sc := trace.SpanFromContext(ctx).SpanContext()
	if !sc.IsValid() {
		return dst
	}
	if sc.HasTraceID() {
		dst = append(dst, zap.String(traceIDKey, sc.TraceID().String()))
	}
	if sc.HasSpanID() {
		dst = append(dst, zap.String(spanIDKey, sc.SpanID().String()))
	}
	return dst
}

// collectCallFields assembles active OTel span IDs, context-scoped fields,
// optional error, call-site kv pairs, and the SkipType context carrier for
// otelzap without mutating any caller or context slice.
func collectCallFields(ctx context.Context, err error, kv []any, extra ...zap.Field) []zap.Field {
	ctxFields := rawContextFields(ctx)
	callFields := fieldsFromKV(kv...)
	capacity := len(ctxFields) + len(callFields) + len(extra) + 4
	out := make([]zap.Field, 0, capacity)

	if ctx != nil {
		out = append(out, otelContextField(ctx))
	}
	out = extractSpanFields(ctx, out)
	out = append(out, ctxFields...)
	if err != nil {
		out = append(out, zap.Error(err))
	}
	out = append(out, extra...)
	out = append(out, callFields...)
	return dedupeFieldsLastWins(out)
}

func dedupeFieldsLastWins(fields []zap.Field) []zap.Field {
	if len(fields) <= 1 {
		return fields
	}
	seen := make(map[string]int, len(fields))
	out := make([]zap.Field, 0, len(fields))
	for _, f := range fields {
		if f.Key != "" && f.Type != zapcore.SkipType && f.Type != zapcore.NamespaceType {
			if idx, ok := seen[f.Key]; ok {
				out[idx] = f
				continue
			}
			seen[f.Key] = len(out)
		}
		out = append(out, f)
	}
	return out
}
