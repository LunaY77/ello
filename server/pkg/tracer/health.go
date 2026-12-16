package tracer

import (
	"strings"
	"sync"
	"time"
)

const maxSanitizedErrorRunes = 512

// SecretRedactor scrubs sensitive tokens and credentials from strings before
// they are recorded in health diagnostics or forwarded externally.
type SecretRedactor interface {
	RedactText(text string, extraSecrets ...string) string
}

// ExportHealthSnapshot is an immutable snapshot of process-level span export
// counters and sanitized error diagnostics.
type ExportHealthSnapshot struct {
	ExportedSpans int64   `json:"exported_spans"`
	FailedExports int64   `json:"failed_exports"`
	DroppedSpans  int64   `json:"dropped_spans"`
	LastError     *string `json:"last_error"`
	LastExportAt  *string `json:"last_export_at"`
	LastErrorAt   *string `json:"last_error_at"`
}

// ExportHealth maintains concurrency-safe span export health counters with
// secret-redacted error reporting.
type ExportHealth struct {
	mu            sync.Mutex
	redactor      SecretRedactor
	clock         func() time.Time
	exportedSpans int64
	failedExports int64
	droppedSpans  int64
	lastError     *string
	lastExportAt  *string
	lastErrorAt   *string
}

// NewExportHealth constructs an ExportHealth tracker using optional redactor
// and UTC clock.
func NewExportHealth(redactor SecretRedactor, clock func() time.Time) *ExportHealth {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &ExportHealth{
		redactor: redactor,
		clock:    clock,
	}
}

// SetRedactor updates the secret redactor and re-sanitizes any stored error.
func (h *ExportHealth) SetRedactor(redactor SecretRedactor) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.redactor = redactor
	if h.lastError != nil {
		cleaned := h.sanitizeErrorLocked(*h.lastError)
		h.lastError = &cleaned
	}
}

// RecordSuccess records a successful span batch export.
func (h *ExportHealth) RecordSuccess(spanCount int) {
	if h == nil || spanCount < 0 {
		return
	}
	now := formatUTCISO(h.clock())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.exportedSpans += int64(spanCount)
	h.lastExportAt = &now
}

// RecordFailure records a failed span batch export, increments dropped spans,
// and stores a sanitized, length-bounded error string.
func (h *ExportHealth) RecordFailure(spanCount int, errMsg string) {
	if h == nil {
		return
	}
	if spanCount < 0 {
		spanCount = 0
	}
	now := formatUTCISO(h.clock())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failedExports++
	h.droppedSpans += int64(spanCount)
	h.lastErrorAt = &now
	if trimmed := strings.TrimSpace(errMsg); trimmed != "" {
		cleaned := h.sanitizeErrorLocked(trimmed)
		h.lastError = &cleaned
	}
}

// RecordDropped increments dropped span counters (for example on backpressure).
func (h *ExportHealth) RecordDropped(spanCount int, errMsg string) {
	if h == nil {
		return
	}
	if spanCount < 0 {
		spanCount = 0
	}
	now := formatUTCISO(h.clock())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.droppedSpans += int64(spanCount)
	if trimmed := strings.TrimSpace(errMsg); trimmed != "" {
		cleaned := h.sanitizeErrorLocked(trimmed)
		h.lastError = &cleaned
		h.lastErrorAt = &now
	}
}

// Snapshot returns a point-in-time copy of all health metrics.
func (h *ExportHealth) Snapshot() ExportHealthSnapshot {
	if h == nil {
		return ExportHealthSnapshot{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return ExportHealthSnapshot{
		ExportedSpans: h.exportedSpans,
		FailedExports: h.failedExports,
		DroppedSpans:  h.droppedSpans,
		LastError:     cloneStringPtr(h.lastError),
		LastExportAt:  cloneStringPtr(h.lastExportAt),
		LastErrorAt:   cloneStringPtr(h.lastErrorAt),
	}
}

// Reset clears all counters and timestamps for test isolation.
func (h *ExportHealth) Reset() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.exportedSpans = 0
	h.failedExports = 0
	h.droppedSpans = 0
	h.lastError = nil
	h.lastExportAt = nil
	h.lastErrorAt = nil
}

func (h *ExportHealth) sanitizeErrorLocked(msg string) string {
	cleaned := msg
	if h.redactor != nil {
		cleaned = h.redactor.RedactText(cleaned)
	}
	return truncateRunes(strings.TrimSpace(cleaned), maxSanitizedErrorRunes)
}

var processExportHealth = NewExportHealth(nil, nil)

// ProcessExportHealth returns the shared process-wide ExportHealth tracker.
func ProcessExportHealth() *ExportHealth {
	return processExportHealth
}

func formatUTCISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func cloneStringPtr(src *string) *string {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
