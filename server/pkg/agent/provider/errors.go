// Package provider adapts the official OpenAI, Anthropic, and Gemini Go SDKs
// behind the domain-agnostic agent.Provider streaming interface, together with
// retry policies, error classification, secret sanitization, model profile
// resolution, and a deterministic offline ScriptedProvider.
package provider

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	openai "github.com/openai/openai-go/v3"
	"google.golang.org/genai"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

var overflowPatterns = []string{
	"prompt is too long",
	"context_length_exceeded",
	"context length",
	"maximum context length",
	"context window",
	"too many tokens",
	"input is too long",
	"exceeds the context",
	"token limit",
	"reduce the length",
	"request too large",
	"exceeded model token limit",
	"input tokens exceed",
}

var defaultErrorRedactor = eventbus.NewSecretRedactor()

// SanitizeMessage scrubs API keys, bearer tokens, and any extraSecrets from text
// so upstream credentials can never leak into logs, errors, or stream events.
func SanitizeMessage(text string, extraSecrets ...string) string {
	return defaultErrorRedactor.RedactText(text, extraSecrets...)
}

// ClassifyError maps raw SDK, HTTP, and transport errors into a secret-safe
// *agent.RuntimeError with accurate Kind, StatusCode, Retryable, and RetryAfter.
func ClassifyError(err error, extraSecrets ...string) *agent.RuntimeError {
	if err == nil {
		return nil
	}
	var existing *agent.RuntimeError
	if errors.As(err, &existing) {
		cloned := *existing
		msg := cloned.Message
		if msg == "" && cloned.Cause != nil {
			msg = cloned.Cause.Error()
		}
		cloned.Message = SanitizeMessage(msg, extraSecrets...)
		cloned.Cause = nil
		return &cloned
	}

	status, headers, rawMsg := extractUpstreamMeta(err)
	safeMsg := SanitizeMessage(rawMsg, extraSecrets...)
	retryAfter := ParseRetryAfter(headers)

	if IsContextOverflow(status, rawMsg) {
		return &agent.RuntimeError{
			Kind:       agent.ErrKindContextOverflow,
			Message:    safeMsg,
			StatusCode: status,
			Retryable:  false,
		}
	}
	return classifyByStatusOrType(err, status, safeMsg, retryAfter)
}

func classifyByStatusOrType(err error, status int, safeMsg string, retryAfter time.Duration) *agent.RuntimeError {
	if errors.Is(err, context.Canceled) {
		return &agent.RuntimeError{Kind: agent.ErrKindCancelled, Message: "request cancelled", Retryable: false}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return &agent.RuntimeError{Kind: agent.ErrKindAuth, Message: safeMsg, StatusCode: status, Retryable: false}
	}
	if status == http.StatusTooManyRequests {
		return &agent.RuntimeError{
			Kind:       agent.ErrKindRateLimited,
			Message:    safeMsg,
			StatusCode: status,
			Retryable:  true,
			RetryAfter: retryAfter,
		}
	}
	if status == http.StatusRequestTimeout || errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err) {
		return &agent.RuntimeError{
			Kind:       agent.ErrKindTimeout,
			Message:    safeMsg,
			StatusCode: status,
			Retryable:  true,
			RetryAfter: retryAfter,
		}
	}
	if status == http.StatusConflict || status >= http.StatusInternalServerError {
		return &agent.RuntimeError{
			Kind:       agent.ErrKindProvider,
			Message:    safeMsg,
			StatusCode: status,
			Retryable:  true,
			RetryAfter: retryAfter,
		}
	}
	if status >= 400 && status < 500 {
		return &agent.RuntimeError{Kind: agent.ErrKindProvider, Message: safeMsg, StatusCode: status, Retryable: false}
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return &agent.RuntimeError{Kind: agent.ErrKindProvider, Message: safeMsg, Retryable: true}
	}
	return &agent.RuntimeError{Kind: agent.ErrKindProvider, Message: safeMsg, Retryable: false}
}

func extractUpstreamMeta(err error) (int, http.Header, string) {
	var oaErr *openai.Error
	if errors.As(err, &oaErr) {
		var hdrs http.Header
		if oaErr.Response != nil {
			hdrs = oaErr.Response.Header
		}
		return oaErr.StatusCode, hdrs, oaErr.Error()
	}
	var antErr *anthropic.Error
	if errors.As(err, &antErr) {
		var hdrs http.Header
		if antErr.Response != nil {
			hdrs = antErr.Response.Header
		}
		return antErr.StatusCode, hdrs, antErr.Error()
	}
	var gErr genai.APIError
	if errors.As(err, &gErr) {
		return gErr.Code, nil, gErr.Error()
	}
	var gErrPtr *genai.APIError
	if errors.As(err, &gErrPtr) && gErrPtr != nil {
		return gErrPtr.Code, nil, gErrPtr.Error()
	}
	return 0, nil, err.Error()
}

func isNetTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// IsContextOverflow reports whether status and message indicate the model
// context window was exceeded.
func IsContextOverflow(status int, message string) bool {
	if status != 0 && status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge && status != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(message)
	for _, pattern := range overflowPatterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}

// IsRetryable reports whether err is a transient failure eligible for retry.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	classified := ClassifyError(err)
	if classified.Kind == agent.ErrKindContextOverflow || classified.Kind == agent.ErrKindCancelled || classified.Kind == agent.ErrKindAuth {
		return false
	}
	return classified.Retryable || classified.Kind == agent.ErrKindIncompleteResponse
}

// ParseRetryAfter extracts a positive retry delay from Retry-After-Ms or Retry-After headers.
func ParseRetryAfter(headers http.Header) time.Duration {
	if headers == nil {
		return 0
	}
	if msRaw := strings.TrimSpace(headers.Get("Retry-After-Ms")); msRaw != "" {
		if ms, err := strconv.ParseFloat(msRaw, 64); err == nil && !math.IsNaN(ms) && ms > 0 {
			return time.Duration(ms * float64(time.Millisecond))
		}
	}
	raw := strings.TrimSpace(headers.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(secs) && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if dt, err := http.ParseTime(raw); err == nil {
		if delta := time.Until(dt); delta > 0 {
			return delta
		}
	}
	return 0
}
