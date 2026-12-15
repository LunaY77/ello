// Package errno defines structured control-plane business error codes and
// HTTP status mappings following ByteDance Go conventions.
package errno

import (
	"fmt"
	"net/http"
)

// ErrNo represents a structured domain error that maps cleanly to an HTTP
// status code and canonical JSON error envelope.
type ErrNo struct {
	Code       int               `json:"-"`
	Key        string            `json:"code"`
	Message    string            `json:"message"`
	HTTPStatus int               `json:"-"`
	Retryable  bool              `json:"retryable"`
	Details    map[string]string `json:"details,omitempty"`
	cause      error
}

// Envelope wraps ErrNo in the control-plane {"error": ...} JSON shape.
type Envelope struct {
	Error ErrNo `json:"error"`
}

// New constructs a new canonical ErrNo definition.
func New(code int, key string, httpStatus int, retryable bool, message string) ErrNo {
	return ErrNo{
		Code:       code,
		Key:        key,
		Message:    message,
		HTTPStatus: httpStatus,
		Retryable:  retryable,
	}
}

// Error implements the standard error interface.
func (e ErrNo) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("[%s] %s: %v", e.Key, e.Message, e.cause)
	}
	return fmt.Sprintf("[%s] %s", e.Key, e.Message)
}

// Unwrap returns the underlying cause error for errors.Is / errors.As.
func (e ErrNo) Unwrap() error {
	return e.cause
}

// Is allows errors.Is comparisons against sentinel ErrNo constants by Key.
func (e ErrNo) Is(target error) bool {
	t, ok := target.(ErrNo)
	if !ok {
		return false
	}
	return e.Key == t.Key
}

// WithMessage returns a copy of e with a specific human-readable message.
func (e ErrNo) WithMessage(msg string) ErrNo {
	e.Message = msg
	return e
}

// WithCause attaches an underlying error while preserving the public Key.
func (e ErrNo) WithCause(err error) ErrNo {
	e.cause = err
	return e
}

// WithDetails attaches structured key-value diagnostic metadata.
func (e ErrNo) WithDetails(details map[string]string) ErrNo {
	copied := make(map[string]string, len(details))
	for k, v := range details {
		copied[k] = v
	}
	e.Details = copied
	return e
}

// ToEnvelope converts e into the wire JSON error envelope.
func (e ErrNo) ToEnvelope() Envelope {
	return Envelope{Error: e}
}

// Core control-plane sentinel error codes aligned with legacy core/errors.py.
var (
	InvalidRequest      = New(40001, "INVALID_REQUEST", http.StatusBadRequest, false, "Invalid request.")
	ValidationError     = New(42201, "VALIDATION_ERROR", http.StatusUnprocessableEntity, false, "Request validation failed.")
	Unauthorized        = New(40101, "UNAUTHORIZED", http.StatusUnauthorized, false, "Unauthorized.")
	MissingAuth         = New(40102, "MISSING_AUTH", http.StatusUnauthorized, false, "Missing authentication credentials.")
	PairingCodeInvalid  = New(40103, "PAIRING_CODE_INVALID", http.StatusUnauthorized, false, "Pairing code is invalid or expired.")
	Forbidden           = New(40301, "FORBIDDEN", http.StatusForbidden, false, "Operation is forbidden.")
	HardBlockedL3       = New(40302, "HARD_BLOCKED_L3", http.StatusForbidden, false, "Operation is hard-blocked by L3 security guardrail.")
	ResourceNotFound    = New(40401, "RESOURCE_NOT_FOUND", http.StatusNotFound, false, "Requested resource was not found.")
	Conflict            = New(40901, "CONFLICT", http.StatusConflict, false, "Resource state conflict.")
	RevisionConflict    = New(40902, "REVISION_CONFLICT", http.StatusConflict, true, "Resource was modified concurrently; refresh and retry.")
	IdempotencyConflict = New(40903, "IDEMPOTENCY_CONFLICT", http.StatusConflict, false, "Idempotency-Key was reused with conflicting parameters.")
	PayloadTooLarge     = New(41301, "PAYLOAD_TOO_LARGE", http.StatusRequestEntityTooLarge, false, "Request payload exceeds allowed limit.")
	RateLimited         = New(42901, "RATE_LIMITED", http.StatusTooManyRequests, true, "Too many requests; retry later.")
	ServiceUnavailable  = New(50301, "SERVICE_UNAVAILABLE", http.StatusServiceUnavailable, true, "Service is temporarily unavailable.")
	ServerDraining      = New(50302, "SERVER_DRAINING", http.StatusServiceUnavailable, true, "Server is draining and not accepting new work.")
	InternalError       = New(50001, "INTERNAL_ERROR", http.StatusInternalServerError, false, "Internal server error.")
)
