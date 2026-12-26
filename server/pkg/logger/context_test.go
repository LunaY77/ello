package logger

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.uber.org/zap"
)

func TestWithContextCopyOnWriteConcurrency(t *testing.T) {
	t.Parallel()

	base := With(context.Background(), "shared", "root", zap.String("env", "test"))

	const workers = 32
	const depth = 16
	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ctx := base
			for d := range depth {
				ctx = With(ctx,
					"worker", id,
					fmt.Sprintf("k_%d", d), fmt.Sprintf("w%d_d%d", id, d),
				)
			}
			fields := ContextFields(ctx)
			found := make(map[string]any, len(fields))
			for _, f := range fields {
				if f.Type == zap.String("", "").Type {
					found[f.Key] = f.String
				} else {
					found[f.Key] = f.Integer
				}
			}
			if found["shared"] != "root" || found["env"] != "test" {
				t.Errorf("worker %d lost shared fields: %v", id, found)
			}
			if found["worker"] != int64(id) {
				t.Errorf("worker %d saw cross-contaminated worker=%v", id, found["worker"])
			}
			wantLast := fmt.Sprintf("w%d_d%d", id, depth-1)
			if found[fmt.Sprintf("k_%d", depth-1)] != wantLast {
				t.Errorf("worker %d last field = %v, want %s", id, found[fmt.Sprintf("k_%d", depth-1)], wantLast)
			}
		}(w)
	}
	wg.Wait()

	// Parent context must remain unmodified with only the two initial fields.
	parentFields := ContextFields(base)
	if len(parentFields) != 2 {
		t.Fatalf("parent context fields mutated: got %d, want 2", len(parentFields))
	}
}

func TestWithContextKeyOverrideAndOddKV(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l, err := New(Config{
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	ctx := With(context.Background(), "bot_id", "b1", "step", 1)
	ctx = With(ctx, "bot_id", "b2", "dangling")

	l.Info(ctx, "override check", "step", 2)

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	rec := recs[0]
	if rec["bot_id"] != "b2" {
		t.Fatalf("bot_id = %v, want b2", rec["bot_id"])
	}
	if rec["step"] != float64(2) {
		t.Fatalf("step = %v, want 2", rec["step"])
	}
	if rec[danglingKVKey] != "dangling" {
		t.Fatalf("dangling arg = %v, want dangling", rec[danglingKVKey])
	}
}

func TestOTelTraceAndSpanIDExtraction(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l, err := New(Config{
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	// Without an active span, trace_id and span_id must be completely omitted.
	l.Info(context.Background(), "no span")

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()

	spanCtx, span := tp.Tracer("pkg-logger-test").Start(context.Background(), "op")
	sc := span.SpanContext()
	l.Info(With(spanCtx, "bot_id", "b_trace"), "with span")
	span.End()

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2", len(recs))
	}

	if _, exists := recs[0][traceIDKey]; exists {
		t.Fatalf("trace_id should be omitted without active span, got %v", recs[0][traceIDKey])
	}
	if _, exists := recs[0][spanIDKey]; exists {
		t.Fatalf("span_id should be omitted without active span, got %v", recs[0][spanIDKey])
	}

	gotTraceID, _ := recs[1][traceIDKey].(string)
	gotSpanID, _ := recs[1][spanIDKey].(string)
	if len(gotTraceID) != 32 || gotTraceID != sc.TraceID().String() {
		t.Fatalf("trace_id = %q, want 32-hex %q", gotTraceID, sc.TraceID().String())
	}
	if len(gotSpanID) != 16 || gotSpanID != sc.SpanID().String() {
		t.Fatalf("span_id = %q, want 16-hex %q", gotSpanID, sc.SpanID().String())
	}
	if recs[1]["bot_id"] != "b_trace" {
		t.Fatalf("bot_id = %v, want b_trace", recs[1]["bot_id"])
	}
}
