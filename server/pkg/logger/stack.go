package logger

import (
	"fmt"
	"runtime"
	"strings"
)

// MaxStackDepth is the fixed number of program counters captured inline by
// StackTrace without heap allocation.
const MaxStackDepth = 16

// StackTrace stores up to MaxStackDepth raw program counters inline so error
// creation paths incur zero heap allocations. Symbol lookup and formatting are
// deferred until Frames or String is called at the logging boundary.
type StackTrace struct {
	pcs [MaxStackDepth]uintptr
	n   int
}

// CaptureStack captures up to MaxStackDepth program counters starting at the
// immediate caller of CaptureStack plus skip additional frames. It performs
// zero heap allocations.
func CaptureStack(skip int) StackTrace {
	if skip < 0 {
		skip = 0
	}
	var st StackTrace
	// runtime.Callers skip=0 is runtime.Callers and skip=1 is CaptureStack,
	// so skip+2 starts at the direct caller of CaptureStack.
	st.n = runtime.Callers(skip+2, st.pcs[:])
	return st
}

// IsEmpty reports whether s holds zero captured frames.
func (s StackTrace) IsEmpty() bool {
	return s.n <= 0
}

// Len returns the number of captured program counters.
func (s StackTrace) Len() int {
	if s.n <= 0 {
		return 0
	}
	return min(s.n, MaxStackDepth)
}

// PCs returns a copy of the captured program counters, or nil when empty.
func (s StackTrace) PCs() []uintptr {
	n := s.Len()
	if n == 0 {
		return nil
	}
	out := make([]uintptr, n)
	copy(out, s.pcs[:n])
	return out
}

// Frames resolves the captured program counters on demand into human-readable
// "<function> (<file>:<line>)" lines.
func (s StackTrace) Frames() []string {
	n := s.Len()
	if n == 0 {
		return nil
	}
	frames := runtime.CallersFrames(s.pcs[:n])
	out := make([]string, 0, n)
	for {
		frame, more := frames.Next()
		if frame.Function != "" || frame.File != "" {
			out = append(out, fmt.Sprintf("%s (%s:%d)", frame.Function, frame.File, frame.Line))
		}
		if !more {
			break
		}
	}
	return out
}

// String lazily formats the captured stack frames as newline-delimited text.
// Returns an empty string when no frames were captured.
func (s StackTrace) String() string {
	lines := s.Frames()
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}
