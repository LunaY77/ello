// Package eventbus provides SecretRedactor, InMemorySecretRegistry, and
// SpanAttributeRedactor for full-pipeline credential scrubbing across plain
// text, structured JSON payloads, tool outputs, and OpenTelemetry span
// attributes.
package eventbus

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// RedactorOption customizes a SecretRedactor instance.
type RedactorOption func(*SecretRedactor)

// WithRegistry binds a dynamic SecretRegistry to the SecretRedactor.
func WithRegistry(reg SecretRegistry) RedactorOption {
	return func(r *SecretRedactor) {
		r.registry = reg
	}
}

// WithReplacement overrides the redaction placeholder string (default "[REDACTED]").
func WithReplacement(rep string) RedactorOption {
	return func(r *SecretRedactor) {
		if rep != "" {
			r.replacement = rep
		}
	}
}

// WithMinSecretLength sets the minimum length for dynamic secret scrubbing.
func WithMinSecretLength(n int) RedactorOption {
	return func(r *SecretRedactor) {
		if n >= 1 {
			r.minSecretLen = n
		}
	}
}

// WithMaxDepth sets the maximum recursion depth for structured value redaction.
func WithMaxDepth(n int) RedactorOption {
	return func(r *SecretRedactor) {
		if n >= 1 {
			r.maxDepth = n
		}
	}
}

// ToolRedactionMeta carries optional metadata about a tool invocation (such as
// password readback flags, extra sensitive field names, or ad-hoc secrets).
type ToolRedactionMeta struct {
	InputType      string
	IsPassword     bool
	Sensitive      bool
	ExtraSecrets   []string
	RedactedFields []string
}

func (m ToolRedactionMeta) isSensitiveReadback() bool {
	return m.IsPassword || m.Sensitive || strings.EqualFold(strings.TrimSpace(m.InputType), "password")
}

// SecretRedactor masks PEM private keys, dynamic registered secrets, embedded
// URL/DSN credentials, HTTP headers, JWTs, Bearer tokens, and platform/LLM API
// keys across plain text, recursive JSON structures, and OTel span attributes.
type SecretRedactor struct {
	registry     SecretRegistry
	replacement  string
	minSecretLen int
	maxDepth     int

	customCacheMu       sync.RWMutex
	customCacheSecrets  []string
	customCacheVariants []secretVariant
}

// NewSecretRedactor constructs a SecretRedactor with full secret-scrubbing rules.
func NewSecretRedactor(opts ...RedactorOption) *SecretRedactor {
	r := &SecretRedactor{
		replacement:  DefaultReplacement,
		minSecretLen: DefaultMinSecretLength,
		maxDepth:     DefaultMaxRecursionDepth,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Replacement returns the placeholder string used for redacted values.
func (r *SecretRedactor) Replacement() string {
	return r.replacement
}

// IsSensitiveKey reports whether key names a sensitive credential field
// (case- and hyphen/underscore-insensitive) using O(1) map lookup without
// regex evaluation or reflection.
func (r *SecretRedactor) IsSensitiveKey(key string) bool {
	if r == nil {
		return false
	}
	_, ok := sensitiveMappingKeys[normalizeKey(key)]
	return ok
}

// Redact replaces matched secret tokens in input with the configured placeholder.
func (r *SecretRedactor) Redact(input string) string {
	return r.RedactText(input)
}

// ContainsRegisteredSecret reports whether text contains any secret currently
// registered in the dynamic SecretRegistry (including percent-encoded variants),
// without evaluating broad static log-redaction heuristics.
func (r *SecretRedactor) ContainsRegisteredSecret(text string) bool {
	if r == nil || text == "" {
		return false
	}
	variants := r.resolveDynamicVariants(nil)
	for _, v := range variants {
		if v.re == nil {
			if strings.Contains(text, v.literal) {
				return true
			}
		} else if v.re.MatchString(text) {
			return true
		}
	}
	return false
}

// RedactText scrubs all static secret patterns and registered/extra dynamic
// secrets in fixed deterministic order.
func (r *SecretRedactor) RedactText(text string, extraSecrets ...string) string {
	if text == "" {
		return ""
	}
	rep := r.replacement
	// Escape '$' in replacement for capture-group templates so custom
	// replacements like "$MASK" or "$1" are never expanded as backreferences.
	escapedRep := strings.ReplaceAll(rep, "$", "$$")
	out := pemPrivateKeyRe.ReplaceAllLiteralString(text, rep)
	out = r.applyDynamicSecretVariants(out, r.resolveDynamicVariants(extraSecrets))
	out = urlUserinfoRe.ReplaceAllString(out, "${1}://${2}:"+escapedRep+"@")
	out = urlQuerySecretRe.ReplaceAllString(out, "${1}${2}="+escapedRep)
	out = doubleQuotedHeaderRe.ReplaceAllString(out, "${1}${2}"+escapedRep+"${4}")
	out = singleQuotedHeaderRe.ReplaceAllString(out, "${1}${2}"+escapedRep+"${4}")
	out = jsonHeaderSecretRe.ReplaceAllString(out, "${1}"+escapedRep+"${3}")
	out = headerLineRe.ReplaceAllString(out, "${1}"+escapedRep)
	out = inlineHeaderRe.ReplaceAllString(out, "${1}${2}"+escapedRep)
	out = envAssignmentRe.ReplaceAllString(out, "${1}="+escapedRep)
	out = bearerBasicRe.ReplaceAllString(out, "${1} "+escapedRep)
	out = jwtRe.ReplaceAllLiteralString(out, rep)
	for _, pattern := range apiKeyPatterns {
		out = pattern.ReplaceAllLiteralString(out, rep)
	}
	return out
}

// RedactAndTruncate ALWAYS runs full RedactText before truncating to maxRunes
// so a secret straddling the truncation boundary is never partially leaked.
func (r *SecretRedactor) RedactAndTruncate(text string, maxRunes int, extraSecrets ...string) string {
	if maxRunes <= 0 {
		return ""
	}
	redacted := r.RedactText(text, extraSecrets...)
	runes := []rune(redacted)
	if len(runes) <= maxRunes {
		return redacted
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	cut := adjustCutForPlaceholder(runes, maxRunes-3, []rune(r.replacement))
	return string(runes[:cut]) + "..."
}

// TruncateRunesPreservingPlaceholder truncates already-redacted text to at most
// maxRunes Unicode code points without slicing through the middle of
// placeholder (defaulting to DefaultReplacement when empty). If placeholder
// straddles the truncation boundary, truncation backs up immediately before
// that placeholder so a partial marker such as "[REDA" is never emitted.
func TruncateRunesPreservingPlaceholder(text string, maxRunes int, placeholder string) string {
	if maxRunes <= 0 || text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	if placeholder == "" {
		placeholder = DefaultReplacement
	}
	cut := adjustCutForPlaceholder(runes, maxRunes, []rune(placeholder))
	return string(runes[:cut])
}

func adjustCutForPlaceholder(runes []rune, cut int, repRunes []rune) int {
	if cut <= 0 || len(repRunes) <= 1 {
		return cut
	}
	start := max(0, cut-len(repRunes)+1)
	for idx := start; idx < cut; idx++ {
		if idx+len(repRunes) <= len(runes) && runesEqual(runes[idx:idx+len(repRunes)], repRunes) {
			return idx
		}
	}
	return cut
}

func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// RedactValue recursively scrubs maps, slices, and strings without mutating the
// input value. Exceeding maxDepth safely truncates the branch to Replacement().
func (r *SecretRedactor) RedactValue(value any, extraSecrets []string, extraSensitiveKeys map[string]struct{}) any {
	return r.redactRecursive(value, extraSecrets, extraSensitiveKeys, 0)
}

// RedactToolOutput scrubs a tool output string or structured payload, forcibly
// masking password-field / sensitive readbacks.
func (r *SecretRedactor) RedactToolOutput(_ string, content any, meta ToolRedactionMeta) any {
	extraKeys := make(map[string]struct{}, len(meta.RedactedFields)+len(readbackSensitiveKeys))
	for _, k := range meta.RedactedFields {
		if norm := normalizeKey(k); norm != "" {
			extraKeys[norm] = struct{}{}
		}
	}
	if meta.isSensitiveReadback() {
		if m, ok := content.(map[string]any); ok {
			for k := range readbackSensitiveKeys {
				extraKeys[k] = struct{}{}
			}
			return r.redactMap(m, meta.ExtraSecrets, extraKeys, 0)
		}
		return r.replacement
	}
	if s, ok := content.(string); ok {
		return r.RedactText(s, meta.ExtraSecrets...)
	}
	return r.redactRecursive(content, meta.ExtraSecrets, extraKeys, 0)
}

func (r *SecretRedactor) collectSecrets(extra []string) []string {
	var regSecrets []string
	if r.registry != nil {
		regSecrets = r.registry.GetSecrets()
	}
	if len(extra) == 0 {
		return regSecrets
	}
	if len(regSecrets) == 0 {
		return extra
	}
	out := make([]string, 0, len(regSecrets)+len(extra))
	out = append(out, regSecrets...)
	out = append(out, extra...)
	return out
}

func (r *SecretRedactor) resolveDynamicVariants(extra []string) []secretVariant {
	if len(extra) == 0 {
		if r.registry == nil {
			return nil
		}
		if memReg, ok := r.registry.(*InMemorySecretRegistry); ok {
			return memReg.compiledVariants(r.minSecretLen)
		}
		secrets := r.registry.GetSecrets()
		if len(secrets) == 0 {
			return nil
		}
		r.customCacheMu.RLock()
		if slices.Equal(r.customCacheSecrets, secrets) {
			variants := r.customCacheVariants
			r.customCacheMu.RUnlock()
			return variants
		}
		r.customCacheMu.RUnlock()

		variants := expandSecretVariants(secrets, r.minSecretLen)
		r.customCacheMu.Lock()
		r.customCacheSecrets = slices.Clone(secrets)
		r.customCacheVariants = variants
		r.customCacheMu.Unlock()
		return variants
	}
	secrets := r.collectSecrets(extra)
	if len(secrets) == 0 {
		return nil
	}
	return expandSecretVariants(secrets, r.minSecretLen)
}

func (r *SecretRedactor) applyDynamicSecretVariants(text string, variants []secretVariant) string {
	if text == "" || len(variants) == 0 {
		return text
	}
	out := text
	for _, v := range variants {
		if v.re == nil {
			out = strings.ReplaceAll(out, v.literal, r.replacement)
		} else {
			out = v.re.ReplaceAllLiteralString(out, r.replacement)
		}
	}
	return out
}

func (r *SecretRedactor) isSensitiveKey(key string, extra map[string]struct{}) bool {
	norm := normalizeKey(key)
	if _, ok := sensitiveMappingKeys[norm]; ok {
		return true
	}
	if extra != nil {
		_, ok := extra[norm]
		return ok
	}
	return false
}

func (r *SecretRedactor) redactMap(
	m map[string]any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) map[string]any {
	cleaned := make(map[string]any, len(m))
	variants := r.resolveDynamicVariants(extraSecrets)
	for k, v := range m {
		safeKey := r.applyDynamicSecretVariants(k, variants)
		if r.isSensitiveKey(k, extraKeys) {
			cleaned[safeKey] = r.redactSensitiveFieldValue(v, extraSecrets, extraKeys, depth)
			continue
		}
		cleaned[safeKey] = r.redactRecursive(v, extraSecrets, extraKeys, depth+1)
	}
	return cleaned
}

func (r *SecretRedactor) redactSensitiveFieldValue(
	v any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) any {
	switch tv := v.(type) {
	case string:
		if tv == "" {
			return ""
		}
		return r.replacement
	case []string:
		out := make([]string, len(tv))
		for i, item := range tv {
			if item != "" {
				out[i] = r.replacement
			}
		}
		return out
	case []any:
		return r.redactSensitiveSlice(tv, extraSecrets, extraKeys, depth)
	default:
		return r.redactRecursive(v, extraSecrets, extraKeys, depth+1)
	}
}

func (r *SecretRedactor) redactSensitiveSlice(
	items []any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) []any {
	if depth > r.maxDepth {
		return []any{r.replacement}
	}
	out := make([]any, len(items))
	for i, item := range items {
		switch tv := item.(type) {
		case string:
			if tv != "" {
				out[i] = r.replacement
			} else {
				out[i] = ""
			}
		case []any:
			out[i] = r.redactSensitiveSlice(tv, extraSecrets, extraKeys, depth+1)
		default:
			out[i] = r.redactRecursive(item, extraSecrets, extraKeys, depth+1)
		}
	}
	return out
}

func (r *SecretRedactor) redactRecursive(
	value any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) any {
	if depth > r.maxDepth {
		return r.replacement
	}
	switch v := value.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v
	case string:
		return r.RedactText(v, extraSecrets...)
	case map[string]any:
		return r.redactMap(v, extraSecrets, extraKeys, depth)
	case map[string]string:
		return r.redactStringMap(v, extraSecrets, extraKeys, depth)
	case []any:
		return r.redactAnySlice(v, extraSecrets, extraKeys, depth)
	case []string:
		return r.redactStringSlice(v, extraSecrets)
	case []map[string]any:
		return r.redactMapSlice(v, extraSecrets, extraKeys, depth)
	case []map[string]string:
		return r.redactStringMapSlice(v, extraSecrets, extraKeys, depth)
	case []byte:
		return r.RedactText(string(v), extraSecrets...)
	default:
		if structured, ok := r.redactReflectCollection(v, extraSecrets, extraKeys, depth); ok {
			return structured
		}
		return r.RedactText(fmt.Sprint(v), extraSecrets...)
	}
}

func (r *SecretRedactor) redactStringMap(
	m map[string]string,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) map[string]any {
	converted := make(map[string]any, len(m))
	for k, val := range m {
		converted[k] = val
	}
	return r.redactMap(converted, extraSecrets, extraKeys, depth)
}

func (r *SecretRedactor) redactAnySlice(
	items []any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = r.redactRecursive(item, extraSecrets, extraKeys, depth+1)
	}
	return out
}

func (r *SecretRedactor) redactStringSlice(items []string, extraSecrets []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = r.RedactText(item, extraSecrets...)
	}
	return out
}

func (r *SecretRedactor) redactMapSlice(
	items []map[string]any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) []map[string]any {
	out := make([]map[string]any, len(items))
	for i, item := range items {
		if item != nil {
			out[i] = r.redactMap(item, extraSecrets, extraKeys, depth+1)
		}
	}
	return out
}

func (r *SecretRedactor) redactStringMapSlice(
	items []map[string]string,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) []map[string]any {
	out := make([]map[string]any, len(items))
	for i, item := range items {
		if item != nil {
			out[i] = r.redactStringMap(item, extraSecrets, extraKeys, depth+1)
		}
	}
	return out
}

// redactReflectCollection handles arbitrary typed maps and slices/arrays (such
// as map[string]int or []customMap) so structured collections never fall back
// to fmt.Sprint and leak sensitive key values.
func (r *SecretRedactor) redactReflectCollection(
	value any,
	extraSecrets []string,
	extraKeys map[string]struct{},
	depth int,
) (any, bool) {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() {
		return nil, false
	}
	switch rv.Kind() {
	case reflect.Map:
		if rv.IsNil() {
			return nil, true
		}
		converted := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			converted[fmt.Sprint(iter.Key().Interface())] = iter.Value().Interface()
		}
		return r.redactMap(converted, extraSecrets, extraKeys, depth), true
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil, true
		}
		n := rv.Len()
		out := make([]any, n)
		for i := range n {
			out[i] = r.redactRecursive(rv.Index(i).Interface(), extraSecrets, extraKeys, depth+1)
		}
		return out, true
	default:
		return nil, false
	}
}
