// Package errno defines the canonical Ello control-plane error catalog,
// flat RFC 9457 ProblemDetail wire representation, internal three-axis
// diagnostics, and zero-allocation 5xx stack capture.
//
// Security and contract invariants:
//   - Only package-registered Spec entries may be constructed; unregistered
//     Spec literals fail closed to common.internal_error.
//   - Public ProblemDetail JSON contains only the stable domain.reason code,
//     actionable client metadata (fields, hint, retry_after_seconds, details),
//     and correlation IDs (request_id, trace_id). Internal cause chains,
//     Diagnosis fields, and captured stack traces never enter HTTP JSON.
//   - Every builder method returns an immutable copy so package-level Spec
//     values and shared *Error values are safe for concurrent use.
package errno

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ProblemJSONContentType is the RFC 9457 media type emitted for all HTTP error responses.
const ProblemJSONContentType = "application/problem+json; charset=utf-8"

const urnPrefix = "urn:ello:error:"

// Origin identifies fault attribution for callers and automated retry policies.
type Origin string

// Canonical error origins.
const (
	OriginClient   Origin = "client"
	OriginSystem   Origin = "system"
	OriginUpstream Origin = "upstream"
)

// Domain identifies the owning subsystem for a registered error code.
type Domain string

// Canonical error code domains (single-word prefixes of domain.reason codes).
const (
	DomainCommon    Domain = "common"
	DomainAuth      Domain = "auth"
	DomainWorkspace Domain = "workspace"
	DomainSession   Domain = "session"
	DomainCollab    Domain = "collab"
	DomainConnector Domain = "connector"
	DomainHarness   Domain = "harness"
	DomainHost      Domain = "host"
)

// Category is the internal coarse classification axis attached to logs and OTel spans.
type Category string

// Canonical internal diagnostic categories (8 low-cardinality values).
const (
	CategoryValidation Category = "validation"
	CategoryAuth       Category = "auth"
	CategoryPolicy     Category = "policy"
	CategoryConflict   Category = "conflict"
	CategoryStorage    Category = "storage"
	CategoryRuntime    Category = "runtime"
	CategoryUpstream   Category = "upstream"
	CategoryInternal   Category = "internal"
)

// Stage identifies the internal execution stage where an error originated.
type Stage string

// Canonical internal diagnostic stages (10 low-cardinality values).
const (
	StageHTTPBind    Stage = "http_bind"
	StageAuthGate    Stage = "auth_gate"
	StagePolicyGuard Stage = "policy_guard"
	StageService     Stage = "service"
	StageDALTx       Stage = "dal_tx"
	StageGitFS       Stage = "git_fs"
	StageHarnessExec Stage = "harness_exec"
	StageToolCall    Stage = "tool_call"
	StageConnectorIO Stage = "connector_io"
	StageStreamBus   Stage = "stream_bus"
)

// FieldError describes a single request field validation failure using an
// RFC 6901 JSON Pointer path.
type FieldError struct {
	Path    string `json:"path"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// NextAction describes a concrete, self-healing follow-up command or HTTP route
// attached to an RFC 9457 error response.
type NextAction struct {
	Label   string `json:"label"`
	Command string `json:"command,omitempty"`
	Method  string `json:"method,omitempty"`
	Path    string `json:"path,omitempty"`
}

// ProblemDetail is the flat RFC 9457 error payload shared across HTTP error
// responses, CLI stderr, Session SSE error events, and projected run records.
type ProblemDetail struct {
	Type              string            `json:"type"`
	Title             string            `json:"title"`
	Status            int               `json:"status,omitempty"`
	Detail            string            `json:"detail"`
	Instance          string            `json:"instance,omitempty"`
	Code              string            `json:"code"`
	Origin            Origin            `json:"origin"`
	Retryable         bool              `json:"retryable"`
	RetryAfterSeconds *int              `json:"retry_after_seconds,omitempty"`
	Hint              string            `json:"hint,omitempty"`
	RequestID         string            `json:"request_id,omitempty"`
	TraceID           string            `json:"trace_id,omitempty"`
	Fields            []FieldError      `json:"fields,omitempty"`
	Details           map[string]string `json:"details,omitempty"`
	NextActions       []NextAction      `json:"next_actions,omitempty"`
}

// Diagnosis carries internal low-cardinality observability metadata for slog
// and OpenTelemetry spans. It is never serialized into public wire payloads.
type Diagnosis struct {
	Category Category
	Stage    Stage
	Reason   string
	Op       string
	Provider string
}

// Spec is an immutable registered error contract. The unexported registered
// field prevents external packages from forging valid error specs.
type Spec struct {
	Code            string
	Owner           Domain
	HTTPStatus      int
	Origin          Origin
	Retryable       bool
	CLIExitCode     int
	Title           string
	DefaultDetail   string
	DefaultHint     string
	defaultCategory Category
	registered      bool
}

type stackCapture struct {
	pcs [16]uintptr
	n   int
}

// Error is an immutable error instance derived from a registered Spec.
type Error struct {
	spec              Spec
	detail            string
	hint              string
	retryAfterSeconds *int
	fields            []FieldError
	details           map[string]string
	nextActions       []NextAction
	diag              Diagnosis
	cause             error
	stack             stackCapture
}

// TypeURI returns the RFC 9457 URN type identifier for s.
func (s Spec) TypeURI() string {
	return urnPrefix + s.Code
}

// Error implements the standard error interface on Spec so package-level Specs
// can be returned directly without extra boilerplate.
func (s Spec) Error() string {
	if !s.registered {
		return fmt.Sprintf("[%s] %s", InternalError.Code, InternalError.DefaultDetail)
	}
	return fmt.Sprintf("[%s] %s", s.Code, s.DefaultDetail)
}

// Is allows errors.Is comparisons against both Spec values and *Error instances.
func (s Spec) Is(target error) bool {
	if !s.registered {
		return false
	}
	switch t := target.(type) {
	case Spec:
		return t.registered && s.Code == t.Code
	case *Error:
		return t != nil && t.spec.registered && s.Code == t.spec.Code
	default:
		return false
	}
}

// As allows errors.As(specErr, &errPtr) to resolve directly to *Error.
func (s Spec) As(target any) bool {
	if ptr, ok := target.(**Error); ok {
		*ptr = s.newError(3)
		return true
	}
	return false
}

// Err constructs an *Error derived from s, capturing a zero-allocation stack
// snapshot for 5xx errors.
func (s Spec) Err() *Error {
	return s.newError(3)
}

// WithMessage returns a derived *Error with a specific human-readable detail.
func (s Spec) WithMessage(msg string) *Error {
	e := s.newError(3)
	if msg != "" {
		e.detail = msg
	}
	return e
}

// WithHint returns a derived *Error with an explicit actionable hint.
func (s Spec) WithHint(hint string) *Error {
	e := s.newError(3)
	e.hint = hint
	return e
}

// WithRetryAfter returns a derived *Error with an explicit retry delay in seconds.
func (s Spec) WithRetryAfter(seconds int) *Error {
	e := s.newError(3)
	if seconds > 0 {
		v := seconds
		e.retryAfterSeconds = &v
	}
	return e
}

// WithRetryAfterDuration returns a derived *Error with a retry delay rounded up
// to whole seconds (minimum 1s when d > 0).
func (s Spec) WithRetryAfterDuration(d time.Duration) *Error {
	e := s.newError(3)
	if d > 0 {
		sec := int((d + time.Second - 1) / time.Second)
		if sec < 1 {
			sec = 1
		}
		e.retryAfterSeconds = &sec
	}
	return e
}

// WithFields returns a derived *Error carrying structured field validation errors.
func (s Spec) WithFields(fields ...FieldError) *Error {
	e := s.newError(3)
	if len(fields) > 0 {
		e.fields = append([]FieldError(nil), fields...)
	}
	return e
}

// WithDetails returns a derived *Error carrying allowlisted public string metadata.
func (s Spec) WithDetails(details map[string]string) *Error {
	e := s.newError(3)
	if len(details) > 0 {
		e.details = maps.Clone(details)
	}
	return e
}

// WithNextActions returns a derived *Error carrying self-healing next_actions.
func (s Spec) WithNextActions(actions ...NextAction) *Error {
	e := s.newError(3)
	if len(actions) > 0 {
		e.nextActions = append([]NextAction(nil), actions...)
	}
	return e
}

// WithCause returns a derived *Error wrapping an internal cause for logs and OTel.
func (s Spec) WithCause(cause error) *Error {
	e := s.newError(3)
	e.cause = cause
	return e
}

// WithDiag returns a derived *Error carrying internal three-axis diagnostics.
func (s Spec) WithDiag(diag Diagnosis) *Error {
	e := s.newError(3)
	e.diag = mergeDiagnosis(e.diag, diag)
	return e
}

// WithDiagnosis is a shorthand for attaching Category, Stage, and Reason.
func (s Spec) WithDiagnosis(category Category, stage Stage, reason string) *Error {
	e := s.newError(3)
	e.diag = mergeDiagnosis(e.diag, Diagnosis{
		Category: category,
		Stage:    stage,
		Reason:   reason,
	})
	return e
}

// ToProblemDetail projects s into a flat RFC 9457 ProblemDetail payload.
func (s Spec) ToProblemDetail(instance, requestID, traceID string) ProblemDetail {
	return s.newError(3).ToProblemDetail(instance, requestID, traceID)
}

func (s Spec) newError(skip int) *Error {
	effective := s
	if !effective.registered {
		effective = InternalError
	}
	e := &Error{
		spec:   effective,
		detail: effective.DefaultDetail,
		hint:   effective.DefaultHint,
		diag: Diagnosis{
			Category: effective.defaultCategory,
		},
	}
	if effective.HTTPStatus >= http.StatusInternalServerError {
		e.stack.n = runtime.Callers(skip, e.stack.pcs[:])
	}
	return e
}

// Spec returns the registered Spec backing e.
func (e *Error) Spec() Spec {
	if e == nil || !e.spec.registered {
		return InternalError
	}
	return e.spec
}

// Code returns the stable domain.reason error code.
func (e *Error) Code() string { return e.Spec().Code }

// Owner returns the owning domain of e.
func (e *Error) Owner() Domain { return e.Spec().Owner }

// HTTPStatus returns the bound HTTP status code of e.
func (e *Error) HTTPStatus() int { return e.Spec().HTTPStatus }

// Origin returns the fault attribution origin (client, system, or upstream).
func (e *Error) Origin() Origin { return e.Spec().Origin }

// Retryable reports whether callers may retry the failed operation.
func (e *Error) Retryable() bool { return e.Spec().Retryable }

// CLIExitCode returns the semantic CLI exit code bound to e.
func (e *Error) CLIExitCode() int { return e.Spec().CLIExitCode }

// Detail returns the public human-readable detail message.
func (e *Error) Detail() string {
	if e == nil {
		return InternalError.DefaultDetail
	}
	if e.detail != "" {
		return e.detail
	}
	return e.Spec().DefaultDetail
}

// Hint returns the optional actionable recovery hint.
func (e *Error) Hint() string {
	if e == nil {
		return ""
	}
	return e.hint
}

// Fields returns a defensive copy of any attached field validation errors.
func (e *Error) Fields() []FieldError {
	if e == nil || len(e.fields) == 0 {
		return nil
	}
	return append([]FieldError(nil), e.fields...)
}

// Details returns a defensive copy of any attached public string details.
func (e *Error) Details() map[string]string {
	if e == nil || len(e.details) == 0 {
		return nil
	}
	return maps.Clone(e.details)
}

// NextActions returns a defensive copy of any attached self-healing actions.
func (e *Error) NextActions() []NextAction {
	if e == nil || len(e.nextActions) == 0 {
		return nil
	}
	return append([]NextAction(nil), e.nextActions...)
}

// Diagnosis returns the internal three-axis observability metadata.
func (e *Error) Diagnosis() Diagnosis {
	if e == nil {
		return Diagnosis{Category: CategoryInternal}
	}
	d := e.diag
	if d.Category == "" {
		d.Category = e.Spec().defaultCategory
	}
	return d
}

// Error implements the standard error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.cause != nil {
		return fmt.Sprintf("[%s] %s: %v", e.Code(), e.Detail(), e.cause)
	}
	return fmt.Sprintf("[%s] %s", e.Code(), e.Detail())
}

// Unwrap exposes the underlying internal cause for errors.Is / errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Is allows errors.Is comparisons against both Spec constants and *Error values.
func (e *Error) Is(target error) bool {
	if e == nil || !e.spec.registered {
		return false
	}
	switch t := target.(type) {
	case Spec:
		return t.registered && e.spec.Code == t.Code
	case *Error:
		return t != nil && t.spec.registered && e.spec.Code == t.spec.Code
	default:
		return false
	}
}

func (e *Error) clone() *Error {
	if e == nil || !e.spec.registered {
		return InternalError.newError(4)
	}
	cp := *e
	if e.retryAfterSeconds != nil {
		v := *e.retryAfterSeconds
		cp.retryAfterSeconds = &v
	}
	if len(e.fields) > 0 {
		cp.fields = append([]FieldError(nil), e.fields...)
	}
	if len(e.details) > 0 {
		cp.details = maps.Clone(e.details)
	}
	if len(e.nextActions) > 0 {
		cp.nextActions = append([]NextAction(nil), e.nextActions...)
	}
	return &cp
}

// WithMessage returns a copy of e with an updated public detail string.
func (e *Error) WithMessage(msg string) *Error {
	cp := e.clone()
	if msg != "" {
		cp.detail = msg
	}
	return cp
}

// WithHint returns a copy of e with an updated public recovery hint.
func (e *Error) WithHint(hint string) *Error {
	cp := e.clone()
	cp.hint = hint
	return cp
}

// WithRetryAfter returns a copy of e with an explicit retry delay in seconds.
func (e *Error) WithRetryAfter(seconds int) *Error {
	cp := e.clone()
	if seconds > 0 {
		v := seconds
		cp.retryAfterSeconds = &v
	}
	return cp
}

// WithRetryAfterDuration returns a copy of e with a retry delay rounded up to
// whole seconds (minimum 1s when d > 0).
func (e *Error) WithRetryAfterDuration(d time.Duration) *Error {
	cp := e.clone()
	if d > 0 {
		sec := int((d + time.Second - 1) / time.Second)
		if sec < 1 {
			sec = 1
		}
		cp.retryAfterSeconds = &sec
	}
	return cp
}

// WithFields returns a copy of e carrying structured field validation errors.
func (e *Error) WithFields(fields ...FieldError) *Error {
	cp := e.clone()
	if len(fields) > 0 {
		cp.fields = append([]FieldError(nil), fields...)
	}
	return cp
}

// WithDetails returns a copy of e with replaced allowlisted public details.
func (e *Error) WithDetails(details map[string]string) *Error {
	cp := e.clone()
	if len(details) > 0 {
		cp.details = maps.Clone(details)
	} else {
		cp.details = nil
	}
	return cp
}

// WithDetailEntry returns a copy of e with a single public detail key-value entry added.
func (e *Error) WithDetailEntry(key, value string) *Error {
	cp := e.clone()
	if cp.details == nil {
		cp.details = make(map[string]string, 1)
	}
	cp.details[key] = value
	return cp
}

// WithNextActions returns a copy of e carrying self-healing next_actions.
func (e *Error) WithNextActions(actions ...NextAction) *Error {
	cp := e.clone()
	if len(actions) > 0 {
		cp.nextActions = append([]NextAction(nil), actions...)
	} else {
		cp.nextActions = nil
	}
	return cp
}

// WithCause returns a copy of e wrapping an internal cause error.
func (e *Error) WithCause(cause error) *Error {
	cp := e.clone()
	cp.cause = cause
	return cp
}

// WithDiag returns a copy of e with merged internal diagnostic attributes.
func (e *Error) WithDiag(diag Diagnosis) *Error {
	cp := e.clone()
	cp.diag = mergeDiagnosis(cp.diag, diag)
	return cp
}

// WithDiagnosis returns a copy of e with Category, Stage, and Reason merged.
func (e *Error) WithDiagnosis(category Category, stage Stage, reason string) *Error {
	return e.WithDiag(Diagnosis{
		Category: category,
		Stage:    stage,
		Reason:   reason,
	})
}

// RetryAfterSeconds resolves the whole-second retry delay when explicitly set
// via WithRetryAfter/WithRetryAfterDuration or carried in Details on a 429
// response (retry_after_ms / retry_after_seconds). Returns nil when absent.
func (e *Error) RetryAfterSeconds() *int {
	if e == nil {
		return nil
	}
	if e.retryAfterSeconds != nil && *e.retryAfterSeconds > 0 {
		v := *e.retryAfterSeconds
		return &v
	}
	if e.Spec().HTTPStatus != http.StatusTooManyRequests || len(e.details) == 0 {
		return nil
	}
	if rawMS, ok := e.details["retry_after_ms"]; ok {
		if ms, err := strconv.ParseInt(strings.TrimSpace(rawMS), 10, 64); err == nil && ms > 0 {
			sec := int((ms + 999) / 1000)
			if sec < 1 {
				sec = 1
			}
			return &sec
		}
	}
	if rawSec, ok := e.details["retry_after_seconds"]; ok {
		if sec, err := strconv.ParseInt(strings.TrimSpace(rawSec), 10, 64); err == nil && sec > 0 {
			v := int(sec)
			return &v
		}
	}
	return nil
}

// RetryAfterHeader computes an HTTP Retry-After header value in whole seconds
// whenever HTTPStatus is 429 with retry timing or retryAfterSeconds > 0 was
// explicitly set (such as 503 backoff).
func (e *Error) RetryAfterHeader() (string, bool) {
	sec := e.RetryAfterSeconds()
	if sec == nil || *sec <= 0 {
		return "", false
	}
	return strconv.Itoa(*sec), true
}

// FormatStack lazily resolves any captured 5xx stack frames into compact lines
// for server-side boundary logs. It returns "" for 4xx errors and never enters
// public HTTP payloads.
func (e *Error) FormatStack() string {
	if e == nil || e.stack.n == 0 {
		return ""
	}
	frames := runtime.CallersFrames(e.stack.pcs[:e.stack.n])
	var b strings.Builder
	for {
		fr, more := frames.Next()
		if !isInternalErrnoFrame(fr.Function) {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(fr.Function)
			b.WriteString(" (")
			b.WriteString(fr.File)
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(fr.Line))
			b.WriteByte(')')
		}
		if !more {
			break
		}
	}
	return b.String()
}

func isInternalErrnoFrame(fn string) bool {
	return strings.HasSuffix(fn, "/pkg/errno.Spec.newError") ||
		strings.HasSuffix(fn, "/pkg/errno.(*Error).clone")
}

// ToProblemDetail converts e into the flat RFC 9457 ProblemDetail wire payload.
// Internal cause, Diagnosis, and captured stack traces are strictly excluded.
func (e *Error) ToProblemDetail(instance, requestID, traceID string) ProblemDetail {
	spec := e.Spec()
	hint := strings.TrimSpace(e.Hint())
	if (hint == "" || hint == spec.DefaultHint) && len(e.details) > 0 {
		if usageHint := strings.TrimSpace(e.details["usage_hint"]); usageHint != "" {
			hint = usageHint
		}
	}
	pd := ProblemDetail{
		Type:              spec.TypeURI(),
		Title:             spec.Title,
		Status:            spec.HTTPStatus,
		Detail:            e.Detail(),
		Instance:          strings.TrimSpace(instance),
		Code:              spec.Code,
		Origin:            spec.Origin,
		Retryable:         spec.Retryable,
		RetryAfterSeconds: e.RetryAfterSeconds(),
		Hint:              hint,
		RequestID:         strings.TrimSpace(requestID),
		TraceID:           strings.TrimSpace(traceID),
		Fields:            e.Fields(),
		Details:           e.Details(),
		NextActions:       e.NextActions(),
	}
	return pd
}

// AsError extracts a registered *Error (or Spec) from err, reporting whether
// err matched a registered control-plane error.
func AsError(err error) (*Error, bool) {
	if err == nil {
		return nil, false
	}
	var target *Error
	if errors.As(err, &target) && target != nil && target.spec.registered {
		return target, true
	}
	var spec Spec
	if errors.As(err, &spec) && spec.registered {
		return spec.newError(3), true
	}
	return nil, false
}

// FromError resolves err into a registered *Error. Unrecognized errors map to
// common.internal_error with the original error attached strictly as internal
// cause so raw messages, SQL details, and stack frames never leak into JSON.
func FromError(err error) *Error {
	if err == nil {
		return InternalError.newError(3)
	}
	if known, ok := AsError(err); ok {
		return known
	}
	e := InternalError.newError(3)
	e.cause = err
	e.diag = Diagnosis{
		Category: CategoryInternal,
		Stage:    StageService,
		Reason:   "unclassified_error",
	}
	return e
}

// Project builds a flat RFC 9457 ProblemDetail from a persisted domain.reason
// code and sanitized detail summary. Unknown codes fall back safely to
// common.internal_error.
func Project(code, safeDetail string) ProblemDetail {
	spec, ok := Lookup(strings.TrimSpace(code))
	if !ok {
		spec = InternalError
	}
	detail := strings.TrimSpace(safeDetail)
	if detail == "" {
		detail = spec.DefaultDetail
	}
	return ProblemDetail{
		Type:      spec.TypeURI(),
		Title:     spec.Title,
		Status:    spec.HTTPStatus,
		Detail:    detail,
		Code:      spec.Code,
		Origin:    spec.Origin,
		Retryable: spec.Retryable,
		Hint:      spec.DefaultHint,
	}
}

func mergeDiagnosis(base, override Diagnosis) Diagnosis {
	out := base
	if override.Category != "" {
		out.Category = override.Category
	}
	if override.Stage != "" {
		out.Stage = override.Stage
	}
	if override.Reason != "" {
		out.Reason = override.Reason
	}
	if override.Op != "" {
		out.Op = override.Op
	}
	if override.Provider != "" {
		out.Provider = override.Provider
	}
	return out
}
