package agent

import (
	"errors"
	"fmt"
	"time"
)

// ErrorKind classifies domain-agnostic runtime errors returned by pkg/agent.
type ErrorKind string

// Canonical runtime error kinds aligned with legacy ello_agent error classes.
const (
	ErrKindConfig             ErrorKind = "model_config_error"
	ErrKindAuth               ErrorKind = "model_auth_error"
	ErrKindRateLimited        ErrorKind = "model_rate_limited"
	ErrKindTimeout            ErrorKind = "model_timeout"
	ErrKindContextOverflow    ErrorKind = "context_overflow"
	ErrKindProvider           ErrorKind = "model_provider_error"
	ErrKindIncompleteResponse ErrorKind = "incomplete_response"
	ErrKindCancelled          ErrorKind = "run_cancelled"
	ErrKindRunLimit           ErrorKind = "run_limit_exceeded"
	ErrKindLoopDetected       ErrorKind = "loop_detected"
	ErrKindTool               ErrorKind = "tool_error"
	ErrKindToolTimeout        ErrorKind = "tool_timeout"
	ErrKindToolRetryExhausted ErrorKind = "tool_retry_exhausted"
	ErrKindCompaction         ErrorKind = "compaction_error"
	ErrKindMCP                ErrorKind = "mcp_error"
	ErrKindSecurity           ErrorKind = "security_violation"
)

// RuntimeError is a structured, secret-safe error emitted by pkg/agent packages.
type RuntimeError struct {
	Kind       ErrorKind
	Message    string
	StatusCode int
	Retryable  bool
	RetryAfter time.Duration
	Cause      error
}

// NewError constructs a RuntimeError with kind and safe message.
func NewError(kind ErrorKind, message string) *RuntimeError {
	return &RuntimeError{Kind: kind, Message: message}
}

// WrapError constructs a RuntimeError wrapping cause with kind and safe message.
func WrapError(kind ErrorKind, message string, cause error) *RuntimeError {
	return &RuntimeError{Kind: kind, Message: message, Cause: cause}
}

// Error implements the error interface without exposing raw secret payloads.
func (e *RuntimeError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Kind, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s", e.Kind, e.Cause.Error())
	}
	return string(e.Kind)
}

// Unwrap returns the underlying error for errors.Is / errors.As matching.
func (e *RuntimeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsKind reports whether err contains a *RuntimeError with the specified kind.
func IsKind(err error, kind ErrorKind) bool {
	var re *RuntimeError
	return errors.As(err, &re) && re.Kind == kind
}
