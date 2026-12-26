// Package output renders compact deterministic JSON results, RFC 7807 error
// envelopes, field projections, and 16 KiB bounded pagination for the ello CLI.
package output

import (
	"encoding/json"
	"io"
	"strings"
)

// Semantic process exit codes shared across all ello CLI subcommands.
const (
	ExitOK         = 0 // Command succeeded.
	ExitRuntime    = 1 // Server, transport, or managed subcommand execution failure.
	ExitValidation = 2 // Flag, argument, or untrusted input validation failure.
	ExitAuth       = 3 // Authentication, credential completeness, or scope denial.
	ExitNotFound   = 4 // Target resource or route does not exist.
	ExitConflict   = 5 // Optimistic lock conflict or safety guard rejection.
)

// NextAction describes one concrete follow-up CLI command suggested to an Agent.
type NextAction struct {
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
}

// ErrorDetail carries RFC 7807 structured error metadata for self-healing
// Agent and script callers.
type ErrorDetail struct {
	Type              string         `json:"type"`
	Code              string         `json:"code"`
	Message           string         `json:"message"`
	Hint              string         `json:"hint,omitempty"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds *int           `json:"retry_after_seconds,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
	Guidance          string         `json:"guidance,omitempty"`
	NextActions       []NextAction   `json:"next_actions,omitempty"`
}

// ErrorEnvelope is the uniform RFC 7807 JSON error envelope emitted to stderr.
type ErrorEnvelope struct {
	OK    bool        `json:"ok"`
	Error ErrorDetail `json:"error"`
}

// Printer writes compact deterministic JSON results to Out and RFC 7807 error
// envelopes to Err.
type Printer struct {
	Out io.Writer
	Err io.Writer
}

// NewPrinter constructs a Printer targeting out (stdout) and errOut (stderr).
func NewPrinter(out, errOut io.Writer) *Printer {
	return &Printer{
		Out: out,
		Err: errOut,
	}
}

// ErrorTypeURI formats a stable RFC 7807 URN error type identifier from code.
func ErrorTypeURI(code string) string {
	clean := strings.ToLower(strings.TrimSpace(code))
	if clean == "" {
		clean = "unknown_error"
	}
	clean = strings.ReplaceAll(clean, " ", "_")
	return "urn:ello:error:" + clean
}

// WriteJSON encodes v as compact single-line deterministic JSON onto Out.
func (p *Printer) WriteJSON(v any) error {
	enc := json.NewEncoder(p.Out)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// WriteError emits an RFC 7807 ErrorEnvelope to Err as compact JSON.
func (p *Printer) WriteError(detail ErrorDetail) error {
	if strings.TrimSpace(detail.Code) == "" {
		detail.Code = "INTERNAL_ERROR"
	}
	if strings.TrimSpace(detail.Type) == "" {
		detail.Type = ErrorTypeURI(detail.Code)
	}
	env := ErrorEnvelope{
		OK:    false,
		Error: detail,
	}
	enc := json.NewEncoder(p.Err)
	enc.SetEscapeHTML(false)
	return enc.Encode(env)
}
