package logger

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

//go:noinline
func captureHelperLevel1(skip int) StackTrace {
	return CaptureStack(skip)
}

//go:noinline
func captureHelperLevel2(skip int) StackTrace {
	return captureHelperLevel1(skip)
}

func TestCaptureStackZeroAllocs(t *testing.T) {
	// Not parallel because testing.AllocsPerRun measures process-wide allocations.
	var sink StackTrace
	allocs := testing.AllocsPerRun(1000, func() {
		sink = CaptureStack(0)
	})
	if allocs != 0 {
		t.Fatalf("CaptureStack allocated %.2f times/op, want 0", allocs)
	}
	if sink.IsEmpty() || sink.Len() == 0 {
		t.Fatalf("expected non-empty stack trace")
	}
}

func TestStackTraceFramesSkipAndFormatting(t *testing.T) {
	t.Parallel()

	var empty StackTrace
	if !empty.IsEmpty() || empty.Len() != 0 || empty.PCs() != nil || empty.Frames() != nil || empty.String() != "" {
		t.Fatalf("zero StackTrace should report empty state")
	}

	st0 := captureHelperLevel2(0)
	frames0 := st0.Frames()
	if len(frames0) < 2 {
		t.Fatalf("expected at least 2 frames, got %v", frames0)
	}
	if !strings.Contains(frames0[0], "captureHelperLevel1") {
		t.Fatalf("skip=0 first frame = %q, want captureHelperLevel1", frames0[0])
	}

	st1 := captureHelperLevel2(1)
	frames1 := st1.Frames()
	if len(frames1) == 0 || !strings.Contains(frames1[0], "captureHelperLevel2") {
		t.Fatalf("skip=1 first frame = %q, want captureHelperLevel2", frames1)
	}

	pcs := st1.PCs()
	if len(pcs) != st1.Len() {
		t.Fatalf("len(PCs) = %d, want %d", len(pcs), st1.Len())
	}
	// Mutating returned PCs slice must not affect StackTrace.
	pcs[0] = 0
	if st1.PCs()[0] == 0 {
		t.Fatalf("PCs() did not return a defensive copy")
	}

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

	l.Error(context.Background(), "unexpected 5xx", "stacktrace", st1)
	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	stackStr, _ := recs[0]["stacktrace"].(string)
	if !strings.Contains(stackStr, "captureHelperLevel2") || !strings.Contains(stackStr, "stack_test.go:") {
		t.Fatalf("logged stacktrace missing expected frame: %q", stackStr)
	}
}
