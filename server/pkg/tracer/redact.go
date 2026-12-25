package tracer

import (
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// DefaultMaxSpanPayloadBytes caps redacted prompt, response, and tool
// argument/result strings attached to OpenTelemetry spans (24 KiB) so
// oversized single-span payloads never trigger OTLP collector rejections.
const DefaultMaxSpanPayloadBytes = 24 * 1024

const truncatedPayloadSuffix = "...[truncated]"

type spanRedactorHolder struct {
	span  *eventbus.SpanAttributeRedactor
	extra SecretRedactor
}

var (
	activeRedactorMu sync.RWMutex
	activeRedactor   = spanRedactorHolder{
		span: eventbus.NewSpanAttributeRedactor(nil),
	}
)

func setActiveSpanRedactor(redactor SecretRedactor) {
	var holder spanRedactorHolder
	switch r := redactor.(type) {
	case *eventbus.SecretRedactor:
		holder = spanRedactorHolder{span: eventbus.NewSpanAttributeRedactor(r)}
	case nil:
		holder = spanRedactorHolder{span: eventbus.NewSpanAttributeRedactor(nil)}
	default:
		holder = spanRedactorHolder{
			span:  eventbus.NewSpanAttributeRedactor(nil),
			extra: r,
		}
	}
	activeRedactorMu.Lock()
	activeRedactor = holder
	activeRedactorMu.Unlock()
}

func currentSpanRedactor() spanRedactorHolder {
	activeRedactorMu.RLock()
	h := activeRedactor
	activeRedactorMu.RUnlock()
	if h.span == nil {
		h.span = eventbus.NewSpanAttributeRedactor(nil)
	}
	return h
}

// RedactSpanText scrubs sensitive credentials (API keys, Bearer/Basic auth,
// PEM private keys, sensitive env assignments, and dynamic registered secrets)
// from text via SpanAttributeRedactor and bounds the UTF-8 byte length.
//
// Security invariant: full redaction ALWAYS executes before truncation so a
// secret straddling the byte limit can never be partially emitted.
func RedactSpanText(text string, maxBytes ...int) string {
	if text == "" {
		return ""
	}
	h := currentSpanRedactor()
	cleaned := h.span.RedactText(text)
	if h.extra != nil {
		cleaned = h.extra.RedactText(cleaned)
	}
	return truncateUTF8Bytes(cleaned, resolvePayloadByteLimit(maxBytes...))
}

// RedactToolArguments scrubs structured or JSON-encoded tool arguments via
// SpanAttributeRedactor (masking both sensitive JSON key names and secret text
// patterns) and bounds the UTF-8 byte length.
func RedactToolArguments(arguments any, maxBytes ...int) string {
	if arguments == nil {
		return ""
	}
	h := currentSpanRedactor()
	cleaned := h.span.RedactToolArguments(arguments)
	if h.extra != nil {
		cleaned = h.extra.RedactText(cleaned)
	}
	return truncateUTF8Bytes(cleaned, resolvePayloadByteLimit(maxBytes...))
}

// RedactToolResult scrubs a tool execution result via SpanAttributeRedactor.
// When result is a raw JSON object or array (string or json.RawMessage), it is
// decoded before recursive key/value redaction so sensitive JSON keys inside
// tool outputs are always masked.
func RedactToolResult(toolName string, result any, maxBytes ...int) string {
	if result == nil {
		return ""
	}
	normalized := normalizeJSONPayloadForRedaction(result)
	h := currentSpanRedactor()
	cleaned := h.span.RedactToolResult(toolName, normalized, eventbus.ToolRedactionMeta{})
	if h.extra != nil {
		cleaned = h.extra.RedactText(cleaned)
	}
	return truncateUTF8Bytes(cleaned, resolvePayloadByteLimit(maxBytes...))
}

// RedactSpanAttribute scrubs a single attribute key/value pair via
// SpanAttributeRedactor, returning (nil, false) when value is nil.
func RedactSpanAttribute(key string, value any) (any, bool) {
	h := currentSpanRedactor()
	cleaned, ok := h.span.RedactAttribute(key, value)
	if !ok {
		return nil, false
	}
	if str, isStr := cleaned.(string); isStr {
		if h.extra != nil {
			str = h.extra.RedactText(str)
		}
		return truncateUTF8Bytes(str, DefaultMaxSpanPayloadBytes), true
	}
	return cleaned, true
}

func normalizeJSONPayloadForRedaction(v any) any {
	var raw string
	switch tv := v.(type) {
	case json.RawMessage:
		raw = string(tv)
	case []byte:
		raw = string(tv)
	case string:
		raw = tv
	default:
		return v
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// Decode JSON string literals (for example `"plain output"`) first so
	// embedded JSON objects or plain-text secret patterns are redacted cleanly.
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal([]byte(trimmed), &s); err == nil {
			innerTrim := strings.TrimSpace(s)
			if strings.HasPrefix(innerTrim, "{") || strings.HasPrefix(innerTrim, "[") {
				var parsed any
				if json.Unmarshal([]byte(innerTrim), &parsed) == nil {
					return parsed
				}
			}
			return s
		}
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			return parsed
		}
	}
	return raw
}

func resolvePayloadByteLimit(maxBytes ...int) int {
	if len(maxBytes) > 0 && maxBytes[0] > 0 {
		return maxBytes[0]
	}
	return DefaultMaxSpanPayloadBytes
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(truncatedPayloadSuffix) {
		return cutUTF8Prefix(s, maxBytes)
	}
	budget := maxBytes - len(truncatedPayloadSuffix)
	cut := len(cutUTF8Prefix(s, budget))
	// Avoid splitting a "[REDACTED]" marker across the truncation boundary.
	const rep = eventbus.DefaultReplacement
	if idx := strings.LastIndex(s[:cut], "["); idx >= 0 && cut-idx < len(rep) {
		if idx+len(rep) <= len(s) && s[idx:idx+len(rep)] == rep {
			cut = idx
		}
	}
	return s[:cut] + truncatedPayloadSuffix
}

func cutUTF8Prefix(s string, limit int) string {
	if limit <= 0 || s == "" {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
