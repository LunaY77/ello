// Package errno defines structured control-plane business error codes and
// HTTP status mappings following ByteDance Go conventions.
package errno

import (
	"errors"
	"fmt"
	"strconv"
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

// RetryAfterHeader computes an HTTP Retry-After header value in whole seconds
// when e is a rate-limit error carrying retry_after_ms or retry_after_seconds
// in Details. It returns ("", false) when no retry hint is present.
func (e ErrNo) RetryAfterHeader() (string, bool) {
	if e.Key != RateLimited.Key || len(e.Details) == 0 {
		return "", false
	}
	if rawMS, ok := e.Details["retry_after_ms"]; ok {
		if ms, err := strconv.ParseInt(rawMS, 10, 64); err == nil {
			sec := (ms + 999) / 1000
			if sec < 1 {
				sec = 1
			}
			return strconv.FormatInt(sec, 10), true
		}
	}
	if rawSec, ok := e.Details["retry_after_seconds"]; ok {
		if sec, err := strconv.ParseInt(rawSec, 10, 64); err == nil {
			if sec < 1 {
				sec = 1
			}
			return strconv.FormatInt(sec, 10), true
		}
	}
	return "", false
}

// FromError extracts a structured ErrNo from err. Unknown errors map to
// InternalError without leaking underlying messages or stack details.
func FromError(err error) ErrNo {
	if err == nil {
		return InternalError
	}
	var target ErrNo
	if errors.As(err, &target) {
		return target
	}
	return InternalError
}
