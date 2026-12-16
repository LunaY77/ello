package eventbus

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// SpanAttributeRedactor scrubs OpenTelemetry span attributes, tool arguments,
// and tool results (parity with legacy tracing/redaction.py without importing
// opentelemetry SDK packages).
type SpanAttributeRedactor struct {
	inner *SecretRedactor
}

// NewSpanAttributeRedactor wraps inner (or a default SecretRedactor when nil).
func NewSpanAttributeRedactor(inner *SecretRedactor) *SpanAttributeRedactor {
	if inner == nil {
		inner = NewSecretRedactor()
	}
	return &SpanAttributeRedactor{inner: inner}
}

// RedactText delegates plain-text redaction to the underlying SecretRedactor.
func (s *SpanAttributeRedactor) RedactText(text string) string {
	return s.inner.RedactText(text)
}

// RedactToolArguments scrubs tool arguments (raw JSON string or structured map)
// by key name and text patterns and returns a JSON/text string safe for spans.
func (s *SpanAttributeRedactor) RedactToolArguments(arguments any) string {
	if raw, ok := arguments.(string); ok {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var parsed any
			if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
				cleaned := s.inner.RedactValue(parsed, nil, nil)
				if b, mErr := json.Marshal(cleaned); mErr == nil {
					return string(b)
				}
			}
		}
		return s.inner.RedactText(raw)
	}
	cleaned := s.inner.RedactValue(arguments, nil, nil)
	b, err := json.Marshal(cleaned)
	if err != nil {
		return s.inner.RedactText(fmt.Sprint(arguments))
	}
	return string(b)
}

// RedactToolResult scrubs a tool execution result for telemetry spans.
func (s *SpanAttributeRedactor) RedactToolResult(tool string, result any, meta ToolRedactionMeta) string {
	cleaned := s.inner.RedactToolOutput(tool, result, meta)
	if str, ok := cleaned.(string); ok {
		return str
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return s.inner.RedactText(fmt.Sprint(cleaned))
	}
	return string(b)
}

// RedactAttribute scrubs a single OpenTelemetry span attribute key/value pair.
// Returns (nil, false) when value is nil so callers can omit unset attributes.
func (s *SpanAttributeRedactor) RedactAttribute(key string, value any) (any, bool) {
	if value == nil {
		return nil, false
	}
	if isSensitiveAttrKey(key) {
		switch v := value.(type) {
		case string:
			if v == "" {
				return "", true
			}
			return s.inner.replacement, true
		case []string:
			out := make([]string, len(v))
			for i := range v {
				out[i] = s.inner.replacement
			}
			return out, true
		default:
			return s.inner.replacement, true
		}
	}
	switch v := value.(type) {
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v, true
	case string:
		return s.inner.RedactText(v), true
	case []byte:
		return s.inner.RedactText(string(v)), true
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = s.inner.RedactText(item)
		}
		return out, true
	case map[string]any, map[string]string, []any, []map[string]any, []map[string]string:
		return s.marshalRedactedStructured(v), true
	default:
		if isStructuredCollection(v) {
			return s.marshalRedactedStructured(v), true
		}
		return s.inner.RedactText(fmt.Sprint(v)), true
	}
}

func (s *SpanAttributeRedactor) marshalRedactedStructured(v any) string {
	cleaned := s.inner.RedactValue(v, nil, nil)
	b, err := json.Marshal(cleaned)
	if err != nil {
		return s.inner.replacement
	}
	return string(b)
}

func isStructuredCollection(v any) bool {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return false
	}
	k := rv.Kind()
	return k == reflect.Map || k == reflect.Slice || k == reflect.Array
}

// RedactAttributes scrubs every key/value pair in attrs, skipping nil values.
func (s *SpanAttributeRedactor) RedactAttributes(attrs map[string]any) map[string]any {
	out := make(map[string]any, len(attrs))
	for k, v := range attrs {
		if cleaned, ok := s.RedactAttribute(k, v); ok {
			out[k] = cleaned
		}
	}
	return out
}
