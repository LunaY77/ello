package logger

import (
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	// RedactedPlaceholder replaces sensitive values across messages and fields.
	RedactedPlaceholder = eventbus.DefaultReplacement

	maxRedactDepth = eventbus.DefaultMaxRecursionDepth
)

// TextRedactor scrubs secret tokens and credentials from arbitrary strings.
// eventbus.SecretRedactor implements this interface directly.
type TextRedactor interface {
	Redact(input string) string
}

// RedactFunc adapts a plain func(string) string to TextRedactor.
type RedactFunc func(string) string

// Redact invokes f(input), returning input unchanged when f is nil.
func (f RedactFunc) Redact(input string) string {
	if f == nil {
		return input
	}
	return f(input)
}

var (
	// sensitiveExactKeys matches normalized field names whose values must always
	// be replaced with RedactedPlaceholder. Plural count metrics such as
	// input_tokens, output_tokens, max_tokens, and token_count are intentionally
	// excluded so LLM usage telemetry remains intact.
	sensitiveExactKeys = map[string]struct{}{
		"authorization":       {},
		"proxy_authorization": {},
		"cookie":              {},
		"set_cookie":          {},
		"x_api_key":           {},
		"x_auth_token":        {},
		"x_access_token":      {},
		"api_key":             {},
		"apikey":              {},
		"access_token":        {},
		"refresh_token":       {},
		"id_token":            {},
		"auth_token":          {},
		"session_token":       {},
		"run_token":           {},
		"device_token":        {},
		"bearer_token":        {},
		"bearer":              {},
		"token":               {},
		"client_secret":       {},
		"secret":              {},
		"secret_key":          {},
		"private_key":         {},
		"password":            {},
		"passwd":              {},
		"pwd":                 {},
		"credential":          {},
		"credentials":         {},
		"otlp_token":          {},
		"otlp_bearer_token":   {},
	}

	sensitiveKeySuffixes = []string{
		"_authorization",
		"_cookie",
		"_api_key",
		"_apikey",
		"_token",
		"_secret",
		"_secret_key",
		"_private_key",
		"_password",
		"_passwd",
		"_pwd",
		"_bearer",
		"_credential",
		"_credentials",
	}
)

type combinedSecretRegistry struct {
	registries []eventbus.SecretRegistry
}

// GetSecrets returns a merged snapshot of secrets from all backing registries.
func (c *combinedSecretRegistry) GetSecrets() []string {
	var out []string
	for _, reg := range c.registries {
		if reg == nil {
			continue
		}
		out = append(out, reg.GetSecrets()...)
	}
	return out
}

type fieldRedactor struct {
	base        *eventbus.SecretRedactor
	extras      []TextRedactor
	replacement string
}

func newFieldRedactor(
	custom TextRedactor,
	fn func(string) string,
	reg eventbus.SecretRegistry,
	internalSecrets ...string,
) *fieldRedactor {
	var regs []eventbus.SecretRegistry
	if reg != nil {
		regs = append(regs, reg)
	}
	if len(internalSecrets) > 0 {
		internalReg := eventbus.NewInMemorySecretRegistry(eventbus.DefaultMaxSecrets, eventbus.DefaultMinSecretLength)
		for _, s := range internalSecrets {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				internalReg.Register(trimmed)
			}
		}
		if internalReg.Len() > 0 {
			regs = append(regs, internalReg)
		}
	}

	var opts []eventbus.RedactorOption
	if len(regs) == 1 {
		opts = append(opts, eventbus.WithRegistry(regs[0]))
	} else if len(regs) > 1 {
		opts = append(opts, eventbus.WithRegistry(&combinedSecretRegistry{registries: regs}))
	}

	var extras []TextRedactor
	if custom != nil {
		extras = append(extras, custom)
	}
	if fn != nil {
		extras = append(extras, RedactFunc(fn))
	}

	return &fieldRedactor{
		base:        eventbus.NewSecretRedactor(opts...),
		extras:      extras,
		replacement: RedactedPlaceholder,
	}
}

func (r *fieldRedactor) redactText(input string) string {
	if input == "" {
		return ""
	}
	out := r.base.Redact(input)
	for _, extra := range r.extras {
		out = extra.Redact(out)
	}
	return out
}

func (r *fieldRedactor) redactFields(fields []zapcore.Field) []zapcore.Field {
	if len(fields) == 0 {
		return nil
	}
	out := make([]zapcore.Field, len(fields))
	for i, f := range fields {
		out[i] = r.redactField(f)
	}
	return out
}

func (r *fieldRedactor) redactField(f zapcore.Field) zapcore.Field {
	// Preserve context carrier fields (SkipType carrying context.Context) so
	// downstream otelzap.Core can bind active OpenTelemetry trace/span IDs.
	if f.Type == zapcore.SkipType {
		return f
	}
	if f.Type == zapcore.NamespaceType {
		return f
	}

	if isSensitiveFieldKey(f.Key) {
		return r.redactSensitiveField(f)
	}

	switch f.Type {
	case zapcore.StringType:
		f.String = r.redactText(f.String)
		return f
	case zapcore.ByteStringType:
		raw, _ := f.Interface.([]byte)
		if len(raw) == 0 {
			return f
		}
		f.Interface = []byte(r.redactText(string(raw)))
		return f
	case zapcore.BinaryType:
		raw, _ := f.Interface.([]byte)
		if len(raw) == 0 {
			return f
		}
		f.Interface = []byte(r.redactText(string(raw)))
		return f
	case zapcore.ErrorType:
		err, ok := f.Interface.(error)
		if !ok {
			return zap.Skip()
		}
		safeErr := r.redactError(err, 0)
		if safeErr == nil {
			return zap.Skip()
		}
		f.Interface = safeErr
		return f
	case zapcore.StringerType:
		if f.Interface == nil {
			return f
		}
		if s, ok := f.Interface.(fmt.Stringer); ok {
			return zap.String(f.Key, r.redactText(safeStringer(s)))
		}
		return f
	case zapcore.ReflectType:
		if f.Interface == nil {
			return f
		}
		f.Interface = r.redactValue(f.Interface, 0)
		return f
	case zapcore.ObjectMarshalerType:
		if m, ok := f.Interface.(zapcore.ObjectMarshaler); ok && m != nil {
			f.Interface = &redactingObjectMarshaler{inner: m, redactor: r}
		}
		return f
	case zapcore.InlineMarshalerType:
		if m, ok := f.Interface.(zapcore.ObjectMarshaler); ok && m != nil {
			f.Interface = &redactingObjectMarshaler{inner: m, redactor: r}
		}
		return f
	case zapcore.ArrayMarshalerType:
		if m, ok := f.Interface.(zapcore.ArrayMarshaler); ok && m != nil {
			f.Interface = &redactingArrayMarshaler{inner: m, redactor: r}
		}
		return f
	default:
		return f
	}
}

func (r *fieldRedactor) redactSensitiveField(f zapcore.Field) zapcore.Field {
	switch f.Type {
	case zapcore.StringType:
		if f.String == "" {
			return f
		}
		return zap.String(f.Key, r.replacement)
	case zapcore.ByteStringType, zapcore.BinaryType:
		raw, _ := f.Interface.([]byte)
		if len(raw) == 0 {
			return f
		}
		return zap.String(f.Key, r.replacement)
	case zapcore.ErrorType:
		err, ok := f.Interface.(error)
		if !ok {
			return zap.Skip()
		}
		if _, isNil := safeErrorString(err); isNil {
			return zap.Skip()
		}
		return zap.String(f.Key, r.replacement)
	case zapcore.ReflectType:
		if isTypedNil(f.Interface) {
			return zap.Any(f.Key, nil)
		}
		return zap.Any(f.Key, r.redactSensitiveValue(f.Interface, 0))
	default:
		return zap.String(f.Key, r.replacement)
	}
}

func (r *fieldRedactor) redactSensitiveValue(v any, depth int) any {
	if depth > maxRedactDepth {
		return r.replacement
	}
	if isTypedNil(v) {
		return nil
	}
	switch tv := v.(type) {
	case nil:
		return nil
	case string:
		if tv == "" {
			return ""
		}
		return r.replacement
	case []byte:
		if len(tv) == 0 {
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
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = r.redactSensitiveValue(item, depth+1)
		}
		return out
	case map[string]any, map[string]string:
		return r.redactValue(v, depth+1)
	default:
		return r.replacement
	}
}

func (r *fieldRedactor) redactValue(value any, depth int) any {
	if depth > maxRedactDepth {
		return r.replacement
	}
	if isTypedNil(value) {
		return nil
	}
	switch v := value.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v
	case string:
		return r.redactText(v)
	case []byte:
		return r.redactText(string(v))
	case *url.URL:
		return r.redactText(v.String())
	case url.URL:
		return r.redactText(v.String())
	case error:
		orig, isNil := safeErrorString(v)
		if isNil {
			return nil
		}
		return r.redactText(orig)
	case time.Time, time.Duration:
		return v
	case map[string]any:
		return r.redactMapAny(v, depth)
	case map[string]string:
		out := make(map[string]string, len(v))
		for k, item := range v {
			safeKey := r.redactText(k)
			if isSensitiveFieldKey(k) {
				if item != "" {
					out[safeKey] = r.replacement
				} else {
					out[safeKey] = ""
				}
				continue
			}
			out[safeKey] = r.redactText(item)
		}
		return out
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = r.redactText(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = r.redactValue(item, depth+1)
		}
		return out
	}

	if jm, ok := value.(json.Marshaler); ok {
		if raw, err := safeMarshalJSON(jm); err == nil {
			var decoded any
			if uErr := json.Unmarshal(raw, &decoded); uErr == nil {
				return r.redactValue(decoded, depth+1)
			}
			return r.redactText(string(raw))
		}
	}
	if tm, ok := value.(encoding.TextMarshaler); ok {
		if text, err := safeMarshalText(tm); err == nil {
			return r.redactText(string(text))
		}
	}

	if cloned, ok := r.redactReflect(value, depth); ok {
		return cloned
	}
	return r.redactText(fmt.Sprint(value))
}

func (r *fieldRedactor) redactMapAny(m map[string]any, depth int) map[string]any {
	out := make(map[string]any, len(m))
	for k, item := range m {
		safeKey := r.redactText(k)
		if isSensitiveFieldKey(k) {
			out[safeKey] = r.redactSensitiveValue(item, depth+1)
			continue
		}
		out[safeKey] = r.redactValue(item, depth+1)
	}
	return out
}

func (r *fieldRedactor) redactReflect(value any, depth int) (any, bool) {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() {
		return nil, false
	}
	switch rv.Kind() {
	case reflect.Pointer:
		if rv.IsNil() {
			return nil, true
		}
		return r.redactValue(rv.Elem().Interface(), depth+1), true
	case reflect.Map:
		if rv.IsNil() {
			return nil, true
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := fmt.Sprint(iter.Key().Interface())
			safeKey := r.redactText(k)
			if isSensitiveFieldKey(k) {
				out[safeKey] = r.redactSensitiveValue(iter.Value().Interface(), depth+1)
				continue
			}
			out[safeKey] = r.redactValue(iter.Value().Interface(), depth+1)
		}
		return out, true
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil, true
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			raw := extractBytes(rv)
			if _, isJSON := value.(json.Marshaler); isJSON {
				var decoded any
				if err := json.Unmarshal(raw, &decoded); err == nil {
					return r.redactValue(decoded, depth+1), true
				}
			}
			return r.redactText(string(raw)), true
		}
		n := rv.Len()
		out := make([]any, n)
		for i := range n {
			out[i] = r.redactValue(rv.Index(i).Interface(), depth+1)
		}
		return out, true
	case reflect.Struct:
		rt := rv.Type()
		out := make(map[string]any, rt.NumField())
		for i := range rt.NumField() {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			fieldKey := structFieldKey(sf)
			if fieldKey == "-" {
				continue
			}
			val := rv.Field(i).Interface()
			if isSensitiveFieldKey(fieldKey) || isSensitiveFieldKey(sf.Name) {
				out[fieldKey] = r.redactSensitiveValue(val, depth+1)
				continue
			}
			out[fieldKey] = r.redactValue(val, depth+1)
		}
		return out, true
	default:
		return nil, false
	}
}

func structFieldKey(sf reflect.StructField) string {
	tag := sf.Tag.Get("json")
	if tag != "" {
		name, _, _ := strings.Cut(tag, ",")
		if name != "" {
			return name
		}
	}
	return sf.Name
}

// isSensitiveFieldKey normalizes hyphenated, dotted, and camelCase key names
// (e.g. "Authorization", "x-api-key", "http.headers.cookie", "bearerToken")
// and reports whether the key identifies a secret credential field.
func isSensitiveFieldKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	// Check both the full key and the trailing dot-delimited segment.
	if matchNormalizedSensitiveKey(normalizeSensitiveKey(trimmed)) {
		return true
	}
	if idx := strings.LastIndexByte(trimmed, '.'); idx >= 0 {
		return matchNormalizedSensitiveKey(normalizeSensitiveKey(trimmed[idx+1:]))
	}
	return false
}

func matchNormalizedSensitiveKey(norm string) bool {
	if norm == "" {
		return false
	}
	if _, ok := sensitiveExactKeys[norm]; ok {
		return true
	}
	for _, suffix := range sensitiveKeySuffixes {
		if strings.HasSuffix(norm, suffix) {
			return true
		}
	}
	return false
}

func normalizeSensitiveKey(raw string) string {
	var b strings.Builder
	b.Grow(len(raw) + 4)
	runes := []rune(raw)
	prevSep := true
	for i, ch := range runes {
		if ch == '-' || ch == '_' || ch == '.' || ch == ' ' || ch == '/' {
			if !prevSep {
				b.WriteByte('_')
				prevSep = true
			}
			continue
		}
		if unicode.IsUpper(ch) {
			if !prevSep && i > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(ch))
			prevSep = false
			continue
		}
		b.WriteRune(unicode.ToLower(ch))
		prevSep = false
	}
	return strings.Trim(b.String(), "_")
}

func isTypedNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func extractBytes(rv reflect.Value) []byte {
	n := rv.Len()
	out := make([]byte, n)
	if rv.Kind() == reflect.Slice {
		copy(out, rv.Bytes())
		return out
	}
	for i := range n {
		out[i] = byte(rv.Index(i).Uint())
	}
	return out
}

func safeStringer(s fmt.Stringer) (out string) {
	if isTypedNil(s) {
		return "<nil>"
	}
	defer func() {
		if recover() != nil {
			out = "<nil>"
		}
	}()
	return s.String()
}

// safeErrorString evaluates err.Error() safely, detecting nil interfaces,
// typed-nil pointer/interface receivers, and panicking Error() methods.
func safeErrorString(err error) (msg string, isNil bool) {
	if isTypedNil(err) {
		return "", true
	}
	defer func() {
		if recover() != nil {
			msg = "<nil>"
			isNil = false
		}
	}()
	return err.Error(), false
}

func safeFormatVerbose(f fmt.Formatter) (out string) {
	if isTypedNil(f) {
		return ""
	}
	defer func() {
		if recover() != nil {
			out = ""
		}
	}()
	return fmt.Sprintf("%+v", f)
}

func safeErrorGroupCauses(eg errorGroup) (causes []error) {
	if isTypedNil(eg) {
		return nil
	}
	defer func() {
		if recover() != nil {
			causes = nil
		}
	}()
	return eg.Errors()
}

func safeMarshalJSON(jm json.Marshaler) (raw []byte, err error) {
	if isTypedNil(jm) {
		return nil, fmt.Errorf("nil json marshaler")
	}
	defer func() {
		if r := recover(); r != nil {
			raw = nil
			err = fmt.Errorf("panic in MarshalJSON: %v", r)
		}
	}()
	return jm.MarshalJSON()
}

func safeMarshalText(tm encoding.TextMarshaler) (raw []byte, err error) {
	if isTypedNil(tm) {
		return nil, fmt.Errorf("nil text marshaler")
	}
	defer func() {
		if r := recover(); r != nil {
			raw = nil
			err = fmt.Errorf("panic in MarshalText: %v", r)
		}
	}()
	return tm.MarshalText()
}

type errorGroup interface {
	Errors() []error
}

type redactedError struct {
	msg string
}

func (e redactedError) Error() string {
	return e.msg
}

type redactedVerboseError struct {
	msg     string
	verbose string
}

func (e redactedVerboseError) Error() string {
	return e.msg
}

// Format implements fmt.Formatter so zapcore emits the already-redacted
// verbose representation under ${key}Verbose without exposing the raw error.
func (e redactedVerboseError) Format(s fmt.State, verb rune) {
	if verb == 'v' && s.Flag('+') {
		_, _ = io.WriteString(s, e.verbose)
		return
	}
	_, _ = io.WriteString(s, e.msg)
}

type redactedErrorGroup struct {
	msg    string
	causes []error
}

func (e redactedErrorGroup) Error() string {
	return e.msg
}

// Errors implements zapcore's errorGroup contract with recursively redacted
// sub-errors so ${key}Causes cannot leak unredacted child messages.
func (e redactedErrorGroup) Errors() []error {
	return e.causes
}

// redactError wraps every non-nil error into a safe redacted wrapper so rich
// error interfaces (fmt.Formatter, multierr errorGroup) can never bypass text
// scrubbing through errorVerbose or errorCauses.
func (r *fieldRedactor) redactError(err error, depth int) error {
	orig, isNil := safeErrorString(err)
	if isNil {
		return nil
	}
	basic := r.redactText(orig)
	if depth > maxRedactDepth {
		return redactedError{msg: basic}
	}
	if eg, ok := err.(errorGroup); ok {
		rawCauses := safeErrorGroupCauses(eg)
		if len(rawCauses) > 0 {
			causes := make([]error, 0, len(rawCauses))
			for _, cause := range rawCauses {
				if safeCause := r.redactError(cause, depth+1); safeCause != nil {
					causes = append(causes, safeCause)
				}
			}
			if len(causes) > 0 {
				return redactedErrorGroup{msg: basic, causes: causes}
			}
		}
		return redactedError{msg: basic}
	}
	if formatter, ok := err.(fmt.Formatter); ok {
		verbose := safeFormatVerbose(formatter)
		if verbose != "" {
			redactedVerbose := r.redactText(verbose)
			if redactedVerbose != "" && redactedVerbose != basic {
				return redactedVerboseError{msg: basic, verbose: redactedVerbose}
			}
		}
	}
	return redactedError{msg: basic}
}

// redactingCore wraps a single zapcore.Core and redacts Entry messages, stack
// traces, and all structured fields before delegating to inner.
// Wrap individual leaf cores before combining them via zapcore.NewTee so
// per-core level filtering remains intact.
type redactingCore struct {
	inner    zapcore.Core
	redactor *fieldRedactor
}

// NewRedactingCore wraps a leaf zapcore.Core with secret redaction. If redactor
// is nil, the default built-in secret redactor is used.
func NewRedactingCore(inner zapcore.Core, redactor TextRedactor) zapcore.Core {
	if inner == nil {
		return zapcore.NewNopCore()
	}
	return newRedactingCore(inner, newFieldRedactor(redactor, nil, nil))
}

func newRedactingCore(inner zapcore.Core, redactor *fieldRedactor) zapcore.Core {
	if inner == nil {
		return zapcore.NewNopCore()
	}
	if _, already := inner.(*redactingCore); already {
		return inner
	}
	return &redactingCore{
		inner:    inner,
		redactor: redactor,
	}
}

// Enabled delegates level enablement to the wrapped core.
func (c *redactingCore) Enabled(lvl zapcore.Level) bool {
	return c.inner.Enabled(lvl)
}

// With redacts fields into a new slice before attaching them to the inner core.
func (c *redactingCore) With(fields []zapcore.Field) zapcore.Core {
	return &redactingCore{
		inner:    c.inner.With(c.redactor.redactFields(fields)),
		redactor: c.redactor,
	}
}

// Check adds c to ce when the wrapped core accepts ent.Level.
func (c *redactingCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}
	return ce
}

// Write scrubs entry message, stack trace, and fields before delegating to inner.
func (c *redactingCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	if ent.Message != "" {
		ent.Message = c.redactor.redactText(ent.Message)
	}
	if ent.Stack != "" {
		ent.Stack = c.redactor.redactText(ent.Stack)
	}
	return c.inner.Write(ent, c.redactor.redactFields(fields))
}

// Sync flushes the wrapped core.
func (c *redactingCore) Sync() error {
	return c.inner.Sync()
}

// redactingObjectMarshaler proxies MarshalLogObject through redactingObjectEncoder
// so nested zap.Dict / zap.Object payloads are scrubbed recursively.
type redactingObjectMarshaler struct {
	inner    zapcore.ObjectMarshaler
	redactor *fieldRedactor
}

// MarshalLogObject delegates marshaling through a redactingObjectEncoder.
func (m *redactingObjectMarshaler) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	return m.inner.MarshalLogObject(&redactingObjectEncoder{
		ObjectEncoder: enc,
		redactor:      m.redactor,
	})
}

type redactingArrayMarshaler struct {
	inner    zapcore.ArrayMarshaler
	redactor *fieldRedactor
}

// MarshalLogArray delegates marshaling through a redactingArrayEncoder.
func (m *redactingArrayMarshaler) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	return m.inner.MarshalLogArray(&redactingArrayEncoder{
		ArrayEncoder: enc,
		redactor:     m.redactor,
	})
}

type redactingObjectEncoder struct {
	zapcore.ObjectEncoder
	redactor *fieldRedactor
}

// AddString scrubs string values and masks sensitive keys before encoding.
func (e *redactingObjectEncoder) AddString(key, value string) {
	if isSensitiveFieldKey(key) {
		if value != "" {
			e.ObjectEncoder.AddString(key, e.redactor.replacement)
			return
		}
		e.ObjectEncoder.AddString(key, "")
		return
	}
	e.ObjectEncoder.AddString(key, e.redactor.redactText(value))
}

// AddByteString scrubs byte string values and masks sensitive keys before encoding.
func (e *redactingObjectEncoder) AddByteString(key string, value []byte) {
	if isSensitiveFieldKey(key) {
		if len(value) > 0 {
			e.ObjectEncoder.AddString(key, e.redactor.replacement)
			return
		}
		e.ObjectEncoder.AddByteString(key, nil)
		return
	}
	e.ObjectEncoder.AddByteString(key, []byte(e.redactor.redactText(string(value))))
}

// AddBinary scrubs binary values and masks sensitive keys before encoding.
func (e *redactingObjectEncoder) AddBinary(key string, value []byte) {
	if isSensitiveFieldKey(key) {
		if len(value) > 0 {
			e.ObjectEncoder.AddString(key, e.redactor.replacement)
			return
		}
		e.ObjectEncoder.AddBinary(key, nil)
		return
	}
	e.ObjectEncoder.AddBinary(key, []byte(e.redactor.redactText(string(value))))
}

// AddReflected deeply clones and redacts reflected values without mutating inputs.
func (e *redactingObjectEncoder) AddReflected(key string, value any) error {
	if isSensitiveFieldKey(key) {
		return e.ObjectEncoder.AddReflected(key, e.redactor.redactSensitiveValue(value, 0))
	}
	return e.ObjectEncoder.AddReflected(key, e.redactor.redactValue(value, 0))
}

// AddObject wraps nested object marshalers in redactingObjectMarshaler.
func (e *redactingObjectEncoder) AddObject(key string, marshaler zapcore.ObjectMarshaler) error {
	if isSensitiveFieldKey(key) {
		e.ObjectEncoder.AddString(key, e.redactor.replacement)
		return nil
	}
	if marshaler == nil {
		return e.ObjectEncoder.AddObject(key, nil)
	}
	return e.ObjectEncoder.AddObject(key, &redactingObjectMarshaler{
		inner:    marshaler,
		redactor: e.redactor,
	})
}

// AddArray wraps nested array marshalers in redactingArrayMarshaler.
func (e *redactingObjectEncoder) AddArray(key string, marshaler zapcore.ArrayMarshaler) error {
	if isSensitiveFieldKey(key) {
		e.ObjectEncoder.AddString(key, e.redactor.replacement)
		return nil
	}
	if marshaler == nil {
		return e.ObjectEncoder.AddArray(key, nil)
	}
	return e.ObjectEncoder.AddArray(key, &redactingArrayMarshaler{
		inner:    marshaler,
		redactor: e.redactor,
	})
}

type redactingArrayEncoder struct {
	zapcore.ArrayEncoder
	redactor *fieldRedactor
}

// AppendString scrubs string elements before appending.
func (e *redactingArrayEncoder) AppendString(v string) {
	e.ArrayEncoder.AppendString(e.redactor.redactText(v))
}

// AppendByteString scrubs byte string elements before appending.
func (e *redactingArrayEncoder) AppendByteString(v []byte) {
	e.ArrayEncoder.AppendByteString([]byte(e.redactor.redactText(string(v))))
}

// AppendReflected deeply clones and redacts reflected array elements.
func (e *redactingArrayEncoder) AppendReflected(v any) error {
	return e.ArrayEncoder.AppendReflected(e.redactor.redactValue(v, 0))
}

// AppendObject wraps object elements in redactingObjectMarshaler.
func (e *redactingArrayEncoder) AppendObject(m zapcore.ObjectMarshaler) error {
	if m == nil {
		return e.ArrayEncoder.AppendObject(nil)
	}
	return e.ArrayEncoder.AppendObject(&redactingObjectMarshaler{
		inner:    m,
		redactor: e.redactor,
	})
}

// AppendArray wraps nested array elements in redactingArrayMarshaler.
func (e *redactingArrayEncoder) AppendArray(m zapcore.ArrayMarshaler) error {
	if m == nil {
		return e.ArrayEncoder.AppendArray(nil)
	}
	return e.ArrayEncoder.AppendArray(&redactingArrayMarshaler{
		inner:    m,
		redactor: e.redactor,
	})
}

// otelContextField constructs a zapcore.SkipType carrier carrying ctx.
// JSON and console encoders ignore SkipType fields completely, whereas
// otelzap.Core inspects field.Interface.(context.Context) to bind the active
// OpenTelemetry SpanContext onto emitted OTLP LogRecords.
func otelContextField(ctx context.Context) zapcore.Field {
	return zapcore.Field{
		Type:      zapcore.SkipType,
		Interface: ctx,
	}
}
