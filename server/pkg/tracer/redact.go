package tracer

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// DefaultMaxSpanPayloadBytes caps redacted prompt, response, and tool
// argument/result strings attached to OpenTelemetry spans (24 KiB) so
// oversized single-span payloads never trigger OTLP collector rejections.
const DefaultMaxSpanPayloadBytes = 24 * 1024

const (
	truncatedPayloadSuffix = "...[truncated]"
	maxSpanErrorDescBytes  = 512
)

type spanRedactorHolder struct {
	span    *eventbus.SpanAttributeRedactor
	dynamic *eventbus.SecretRedactor
	extra   SecretRedactor
}

type compositeSecretRedactor struct {
	first  SecretRedactor
	second SecretRedactor
}

// RedactText sequentially scrubs text through both composed secret redactors.
func (c compositeSecretRedactor) RedactText(text string, extraSecrets ...string) string {
	out := text
	if c.first != nil {
		out = c.first.RedactText(out, extraSecrets...)
	}
	if c.second != nil {
		out = c.second.RedactText(out, extraSecrets...)
	}
	return out
}

var (
	activeRedactorMu sync.RWMutex
	activeRedactor   = spanRedactorHolder{
		span: eventbus.NewSpanAttributeRedactor(nil),
	}
)

func buildDynamicSecretRedactor(secrets ...string) *eventbus.SecretRedactor {
	cleaned := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	reg := eventbus.NewInMemorySecretRegistry(
		eventbus.DefaultMaxSecrets,
		eventbus.DefaultMinSecretLength,
		cleaned...,
	)
	return eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
}

func composeSecretRedactor(base SecretRedactor, dynamicSecrets ...string) SecretRedactor {
	dyn := buildDynamicSecretRedactor(dynamicSecrets...)
	if dyn == nil {
		return base
	}
	if base == nil {
		return dyn
	}
	return compositeSecretRedactor{first: base, second: dyn}
}

func setActiveSpanRedactor(redactor SecretRedactor, dynamicSecrets ...string) {
	dyn := buildDynamicSecretRedactor(dynamicSecrets...)
	var holder spanRedactorHolder
	switch r := redactor.(type) {
	case *eventbus.SecretRedactor:
		holder = spanRedactorHolder{
			span:    eventbus.NewSpanAttributeRedactor(r),
			dynamic: dyn,
		}
	case nil:
		holder = spanRedactorHolder{
			span: eventbus.NewSpanAttributeRedactor(dyn),
		}
	default:
		holder = spanRedactorHolder{
			span:  eventbus.NewSpanAttributeRedactor(dyn),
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

func applyExtraRedaction(h spanRedactorHolder, text string) string {
	out := text
	if h.dynamic != nil {
		out = h.dynamic.RedactText(out)
	}
	if h.extra != nil {
		out = h.extra.RedactText(out)
	}
	return out
}

// RecordRedactedError records err on span as an OpenTelemetry exception event
// and sets span status to codes.Error using strictly secret-scrubbed,
// byte-bounded text. Always prefer this helper over raw span.RecordError so
// credentials embedded in error messages can never bypass redaction.
func RecordRedactedError(span trace.Span, err error) {
	if span == nil || err == nil || !span.IsRecording() {
		return
	}
	safeDesc := RedactSpanText(strings.TrimSpace(err.Error()), maxSpanErrorDescBytes)
	if safeDesc == "" {
		safeDesc = "error"
	}
	span.RecordError(errors.New(safeDesc))
	span.SetStatus(codes.Error, safeDesc)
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
	cleaned := applyExtraRedaction(h, h.span.RedactText(text))
	return truncateUTF8Bytes(cleaned, resolvePayloadByteLimit(maxBytes...))
}

// RedactToolArguments scrubs structured or JSON-encoded tool arguments via
// SpanAttributeRedactor (masking both sensitive JSON key names and secret text
// patterns) and bounds the UTF-8 byte length. Raw JSON objects, arrays, and
// escaped JSON string literals are normalized before recursive redaction.
func RedactToolArguments(arguments any, maxBytes ...int) string {
	if arguments == nil {
		return ""
	}
	normalized := normalizeJSONPayloadForRedaction(arguments)
	h := currentSpanRedactor()
	cleaned := applyExtraRedaction(h, h.span.RedactToolArguments(normalized))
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
	cleaned := applyExtraRedaction(h, h.span.RedactToolResult(toolName, normalized, eventbus.ToolRedactionMeta{}))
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
	switch v := cleaned.(type) {
	case string:
		str := applyExtraRedaction(h, v)
		return truncateUTF8Bytes(str, DefaultMaxSpanPayloadBytes), true
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = truncateUTF8Bytes(applyExtraRedaction(h, item), DefaultMaxSpanPayloadBytes)
		}
		return out, true
	default:
		return cleaned, true
	}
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
	// Unwrap escaped JSON string literals (up to two layers) so embedded JSON
	// objects or plain-text secret patterns are parsed and scrubbed by key name.
	cur := trimmed
	for range 2 {
		if !strings.HasPrefix(cur, "\"") {
			break
		}
		var s string
		if err := json.Unmarshal([]byte(cur), &s); err != nil {
			break
		}
		cur = strings.TrimSpace(s)
		raw = s
	}
	if strings.HasPrefix(cur, "{") || strings.HasPrefix(cur, "[") {
		var parsed any
		if json.Unmarshal([]byte(cur), &parsed) == nil {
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
