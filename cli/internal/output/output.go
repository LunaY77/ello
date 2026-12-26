// Package output renders compact deterministic JSON results, flat RFC 9457
// ProblemDetail stderr payloads, 7-tier semantic exit codes, field
// projections, and 16 KiB bounded pagination for the ello CLI.
package output

import (
	"encoding/json"
	"io"
	"strings"
)

// Semantic 7-tier process exit codes shared across all ello CLI subcommands.
const (
	ExitOK         = 0 // Command succeeded.
	ExitRuntime    = 1 // Non-retryable internal/runtime error, run cancelled, local asset error, or failed managed subcommand.
	ExitValidation = 2 // Request, argument, HTTP 400/405/413/415/422, or context-overflow validation error.
	ExitAuth       = 3 // Authentication, credential completeness, policy block, or scope denial.
	ExitNotFound   = 4 // Target resource, route, or local asset does not exist.
	ExitConflict   = 5 // Optimistic lock conflict, busy resource, state conflict, or missing confirmation flag.
	ExitRetryable  = 6 // Non-409 retryable fault: rate limit, upstream/driver/host error, unavailable service, or timeout.
)

// NextAction describes one concrete follow-up CLI command suggested to an Agent.
type NextAction struct {
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
}

// FieldError describes a single request field validation failure using an
// RFC 6901 JSON Pointer path.
type FieldError struct {
	Path    string `json:"path"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// ProblemDetail is the flat RFC 9457 error payload emitted directly to stderr,
// isomorphic with ello-server HTTP error responses and extended with
// caller-aware CLI guidance and next_actions.
type ProblemDetail struct {
	Type              string         `json:"type"`
	Title             string         `json:"title"`
	Status            int            `json:"status,omitempty"`
	Detail            string         `json:"detail"`
	Instance          string         `json:"instance,omitempty"`
	Code              string         `json:"code"`
	Origin            string         `json:"origin"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds *int           `json:"retry_after_seconds,omitempty"`
	Hint              string         `json:"hint,omitempty"`
	RequestID         string         `json:"request_id,omitempty"`
	TraceID           string         `json:"trace_id,omitempty"`
	Fields            []FieldError   `json:"fields,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
	Guidance          string         `json:"guidance,omitempty"`
	NextActions       []NextAction   `json:"next_actions,omitempty"`
}

// Printer writes compact deterministic JSON results to Out and flat RFC 9457
// ProblemDetail objects to Err.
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

// ErrorTypeURI formats a stable RFC 9457 URN error type identifier from code.
func ErrorTypeURI(code string) string {
	clean := strings.ToLower(strings.TrimSpace(code))
	if clean == "" {
		clean = CodeInternalError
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

// WriteError emits a flat RFC 9457 ProblemDetail directly to Err as compact
// single-line JSON, populating canonical catalog defaults for any omitted
// required metadata fields.
func (p *Printer) WriteError(problem ProblemDetail) error {
	problem.Code = strings.TrimSpace(problem.Code)
	if problem.Code == "" {
		problem.Code = CodeInternalError
	}
	spec, known := LookupErrorSpec(problem.Code)
	if strings.TrimSpace(problem.Type) == "" {
		problem.Type = ErrorTypeURI(problem.Code)
	}
	if strings.TrimSpace(problem.Title) == "" {
		if known {
			problem.Title = spec.Title
		} else {
			problem.Title = "Error"
		}
	}
	if problem.Status == 0 && known {
		problem.Status = spec.HTTPStatus
	}
	if strings.TrimSpace(problem.Origin) == "" {
		if known {
			problem.Origin = spec.Origin
		} else {
			problem.Origin = OriginSystem
		}
	}
	if strings.TrimSpace(problem.Detail) == "" {
		problem.Detail = problem.Title
	}
	problem.Instance = strings.TrimSpace(problem.Instance)
	problem.Hint = strings.TrimSpace(problem.Hint)
	problem.RequestID = strings.TrimSpace(problem.RequestID)
	problem.TraceID = strings.TrimSpace(problem.TraceID)
	problem.Guidance = strings.TrimSpace(problem.Guidance)
	if len(problem.Details) == 0 {
		problem.Details = nil
	}

	enc := json.NewEncoder(p.Err)
	enc.SetEscapeHTML(false)
	return enc.Encode(problem)
}
