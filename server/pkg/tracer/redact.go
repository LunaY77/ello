package tracer

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// DefaultMaxSpanPayloadBytes caps redacted prompt, response, and tool
// argument/result strings attached to OpenTelemetry spans (24 KiB) so
// oversized single-span payloads never trigger OTLP collector rejections.
const DefaultMaxSpanPayloadBytes = 24 * 1024

const (
	truncatedPayloadSuffix = "...[truncated]"
	maxSpanErrorDescBytes  = 512
	otelExceptionEventName = "exception"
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

// AttachErrorAttributes writes structured, low-cardinality error attributes
// (OTel SemConv error.type, ello.error.*, and Langfuse observation metadata)
// onto span without altering span status. Safe for both 4xx and 5xx paths.
func AttachErrorAttributes(span trace.Span, err error) {
	if span == nil || err == nil || !span.IsRecording() {
		return
	}
	attrs := buildStructuredErrorAttributes(err)
	if len(attrs) > 0 {
		span.SetAttributes(attrs...)
	}
}

// AttachErrorCodeAttributes writes structured error attributes from a stable
// domain.reason code and optional diagnostic fields when only serialized error
// metadata is available (such as run completion spans).
func AttachErrorCodeAttributes(span trace.Span, code string, diag errno.Diagnosis) {
	if span == nil || !span.IsRecording() {
		return
	}
	spec, ok := errno.Lookup(strings.TrimSpace(code))
	if !ok {
		if strings.TrimSpace(code) == "" {
			return
		}
		spec = errno.InternalError
	}
	attrs := make([]attribute.KeyValue, 0, 12)
	attrs = append(attrs,
		attribute.String("error.type", spec.Code),
		attribute.String("ello.error.code", spec.Code),
		attribute.String("ello.error.origin", string(spec.Origin)),
		attribute.Bool("ello.error.retryable", spec.Retryable),
		attribute.String("langfuse.observation.metadata.ello_error_code", spec.Code),
		attribute.String("langfuse.observation.metadata.ello_error_origin", string(spec.Origin)),
	)
	if diag.Category != "" {
		attrs = append(attrs,
			attribute.String("ello.error.category", string(diag.Category)),
			attribute.String("langfuse.observation.metadata.ello_error_category", string(diag.Category)),
		)
	}
	if diag.Stage != "" {
		attrs = append(attrs,
			attribute.String("ello.error.stage", string(diag.Stage)),
			attribute.String("langfuse.observation.metadata.ello_error_stage", string(diag.Stage)),
		)
	}
	if diag.Reason != "" {
		attrs = append(attrs,
			attribute.String("ello.error.reason", diag.Reason),
			attribute.String("langfuse.observation.metadata.ello_error_reason", diag.Reason),
		)
	}
	span.SetAttributes(attrs...)
}

// RecordRedactedError attaches structured error attributes, records err on span
// as an OpenTelemetry exception event preserving the real Go error type name
// (never collapsing typed errors into *errors.errorString), and marks span
// status as codes.Error using strictly secret-scrubbed, byte-bounded text.
//
// Security invariant: every segment along the error unwrap chain is scrubbed
// against both static patterns and registered dynamic secrets before truncation.
func RecordRedactedError(span trace.Span, err error) {
	if span == nil || err == nil || !span.IsRecording() {
		return
	}
	AttachErrorAttributes(span, err)

	exType := resolveExceptionTypeName(err)
	safeDesc := RedactErrorMessage(err, maxSpanErrorDescBytes)
	if safeDesc == "" {
		safeDesc = "error"
	}
	span.AddEvent(otelExceptionEventName, trace.WithAttributes(
		attribute.String("exception.type", exType),
		attribute.String("exception.message", safeDesc),
	))
	span.SetStatus(codes.Error, safeDesc)
}

const (
	maxRedactErrorWalkDepth = 32
	maxRedactErrorWalkNodes = 256
)

// RedactErrorMessage scrubs err and every branch in its single- or multi-error
// unwrap tree via the active secret redactor before bounding UTF-8 byte length.
// Traversal uses bounded recursion without hashing error values, so unhashable
// value-receiver error types (such as structs containing slices or maps) never
// panic and errors.Join trees are scrubbed across all branches.
func RedactErrorMessage(err error, maxBytes ...int) string {
	if err == nil {
		return ""
	}
	full := strings.TrimSpace(err.Error())
	if full == "" {
		return ""
	}
	// Scrub full message and recursively replace secret substrings found across
	// both single-cause (Unwrap() error) and multi-cause (Unwrap() []error) trees.
	scrubbed := full
	remaining := maxRedactErrorWalkNodes
	var walk func(cur error, depth int)
	walk = func(cur error, depth int) {
		if cur == nil || depth > maxRedactErrorWalkDepth || remaining <= 0 {
			return
		}
		remaining--
		if curMsg := strings.TrimSpace(cur.Error()); curMsg != "" {
			cleanCur := redactFullUnbounded(curMsg)
			if cleanCur != curMsg && strings.Contains(scrubbed, curMsg) {
				scrubbed = strings.ReplaceAll(scrubbed, curMsg, cleanCur)
			}
		}
		if next := errors.Unwrap(cur); next != nil {
			walk(next, depth+1)
			return
		}
		if multi, ok := any(cur).(interface{ Unwrap() []error }); ok {
			for _, child := range multi.Unwrap() {
				walk(child, depth+1)
			}
		}
	}
	walk(err, 0)
	return RedactSpanText(scrubbed, maxBytes...)
}

func redactFullUnbounded(text string) string {
	if text == "" {
		return ""
	}
	h := currentSpanRedactor()
	return applyExtraRedaction(h, h.span.RedactText(text))
}

func buildStructuredErrorAttributes(err error) []attribute.KeyValue {
	if appErr, ok := errno.AsError(err); ok {
		diag := appErr.Diagnosis()
		attrs := make([]attribute.KeyValue, 0, 12)
		attrs = append(attrs,
			attribute.String("error.type", appErr.Code()),
			attribute.String("ello.error.code", appErr.Code()),
			attribute.String("ello.error.origin", string(appErr.Origin())),
			attribute.Bool("ello.error.retryable", appErr.Retryable()),
			attribute.String("langfuse.observation.metadata.ello_error_code", appErr.Code()),
			attribute.String("langfuse.observation.metadata.ello_error_origin", string(appErr.Origin())),
		)
		if diag.Category != "" {
			attrs = append(attrs,
				attribute.String("ello.error.category", string(diag.Category)),
				attribute.String("langfuse.observation.metadata.ello_error_category", string(diag.Category)),
			)
		}
		if diag.Stage != "" {
			attrs = append(attrs,
				attribute.String("ello.error.stage", string(diag.Stage)),
				attribute.String("langfuse.observation.metadata.ello_error_stage", string(diag.Stage)),
			)
		}
		if diag.Reason != "" {
			attrs = append(attrs,
				attribute.String("ello.error.reason", diag.Reason),
				attribute.String("langfuse.observation.metadata.ello_error_reason", diag.Reason),
			)
		}
		return attrs
	}

	var runtimeErr *agent.RuntimeError
	if errors.As(err, &runtimeErr) && runtimeErr != nil {
		kind := strings.TrimSpace(string(runtimeErr.Kind))
		if kind == "" {
			kind = "runtime_error"
		}
		code := mapAgentKindToCode(runtimeErr.Kind)
		origin := string(errno.OriginUpstream)
		if spec, ok := errno.Lookup(code); ok {
			origin = string(spec.Origin)
		}
		return []attribute.KeyValue{
			attribute.String("error.type", code),
			attribute.String("ello.error.code", code),
			attribute.String("ello.error.origin", origin),
			attribute.String("ello.error.category", string(errno.CategoryUpstream)),
			attribute.String("ello.error.stage", string(errno.StageHarnessExec)),
			attribute.String("ello.error.reason", kind),
			attribute.Bool("ello.error.retryable", runtimeErr.Retryable),
			attribute.String("langfuse.observation.metadata.ello_error_code", code),
			attribute.String("langfuse.observation.metadata.ello_error_origin", origin),
			attribute.String("langfuse.observation.metadata.ello_error_category", string(errno.CategoryUpstream)),
			attribute.String("langfuse.observation.metadata.ello_error_stage", string(errno.StageHarnessExec)),
			attribute.String("langfuse.observation.metadata.ello_error_reason", kind),
		}
	}

	return []attribute.KeyValue{
		attribute.String("error.type", resolveExceptionTypeName(err)),
	}
}

func mapAgentKindToCode(kind agent.ErrorKind) string {
	switch kind {
	case agent.ErrKindAuth, agent.ErrKindConfig:
		return errno.HarnessAuthRequired.Code
	case agent.ErrKindRateLimited:
		return errno.UpstreamRateLimited.Code
	case agent.ErrKindContextOverflow:
		return errno.HarnessContextOverflow.Code
	case agent.ErrKindSecurity:
		return errno.HarnessPolicyViolation.Code
	case agent.ErrKindCancelled:
		return errno.SessionRunCancelled.Code
	default:
		return errno.HarnessExecutionError.Code
	}
}

func resolveExceptionTypeName(err error) string {
	if err == nil {
		return "error"
	}
	var appErr *errno.Error
	if errors.As(err, &appErr) && appErr != nil {
		return "*errno.Error"
	}
	var spec errno.Spec
	if errors.As(err, &spec) {
		return "errno.Spec"
	}
	var runtimeErr *agent.RuntimeError
	if errors.As(err, &runtimeErr) && runtimeErr != nil {
		return "*agent.RuntimeError"
	}
	t := reflect.TypeOf(err)
	if t == nil {
		return "error"
	}
	if t.PkgPath() == "" && t.Name() == "" {
		return t.String()
	}
	return fmt.Sprintf("%s.%s", t.PkgPath(), t.Name())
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
