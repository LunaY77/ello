// Package pack centralizes HTTP responses, RFC 9457 error dispatch, strict
// Hertz binding, and structured field validation normalization.
package pack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server/binding"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/cloudwego/hertz/pkg/route/param"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// OK writes a 200 OK UTF-8 JSON response.
func OK(c *app.RequestContext, data any) { JSON(c, consts.StatusOK, data) }

// Created writes a 201 Created UTF-8 JSON response.
func Created(c *app.RequestContext, data any) { JSON(c, consts.StatusCreated, data) }

// NoContent writes a 204 No Content response.
func NoContent(c *app.RequestContext) { c.Status(consts.StatusNoContent) }

// JSON writes payload with status and UTF-8 JSON content type.
func JSON(c *app.RequestContext, status int, data any) {
	c.Response.Header.Set("Content-Type", "application/json; charset=utf-8")
	c.JSON(status, data)
}

// Error writes err as a canonical flat RFC 9457 error response, recovering the
// active request OTel span and trace ID from RequestContext.
func Error(c *app.RequestContext, err error) {
	middleware.WriteErrorFromRequest(c, err)
}

// ErrorContext writes err as a canonical flat RFC 9457 error response using ctx
// for active OTel span and slog correlation.
func ErrorContext(ctx context.Context, c *app.RequestContext, err error) {
	middleware.WriteError(ctx, c, err)
}

// ClientIP resolves the verified client IP for rate limiting and audit, defaulting to 127.0.0.1.
func ClientIP(c *app.RequestContext) string {
	if addr, isUnix, ok := middleware.ExtractRealClientIP(c); ok && !isUnix {
		return addr.String()
	}
	return "127.0.0.1"
}

// FieldSet records top-level JSON keys so PATCH handlers distinguish omitted vs null.
type FieldSet map[string]json.RawMessage

// Has reports whether key was explicitly present in the request JSON object.
func (f FieldSet) Has(key string) bool { _, ok := f[key]; return ok }

// IsNull reports whether key was explicitly set to JSON null in the request object.
func (f FieldSet) IsNull(key string) bool {
	raw, ok := f[key]
	return ok && bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// Nested parses a nested JSON object field into a child FieldSet so handlers
// can distinguish omitted nested keys from explicit empty arrays or nulls.
func (f FieldSet) Nested(key string) FieldSet {
	raw, ok := f[key]
	if !ok {
		return nil
	}
	sub, err := parseFieldSet(raw)
	if err != nil {
		return nil
	}
	return sub
}

type strictBinder struct{ binding.Binder }

// structBindMeta caches reflection metadata per request DTO reflect.Type so
// hot-path HTTP requests avoid per-call recursive struct traversal and map
// allocations.
type structBindMeta struct {
	hasHeader   bool
	allOptional bool
	allowed     map[string]struct{}
	forbidden   map[string]struct{}
	tagFields   map[string]struct{}
	fieldIndex  map[string][]int
}

var (
	bindMetaCache sync.Map // map[reflect.Type]*structBindMeta
	emptyBindMeta = &structBindMeta{}
)

func metaFor(v any) *structBindMeta {
	if v == nil {
		return emptyBindMeta
	}
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return emptyBindMeta
	}
	if cached, ok := bindMetaCache.Load(t); ok {
		return cached.(*structBindMeta)
	}
	built := buildStructBindMeta(t)
	actual, _ := bindMetaCache.LoadOrStore(t, built)
	return actual.(*structBindMeta)
}

func buildStructBindMeta(t reflect.Type) *structBindMeta {
	meta := &structBindMeta{
		hasHeader:   typeHasHeaderTag(t, make(map[reflect.Type]bool)),
		allOptional: true,
		allowed:     make(map[string]struct{}),
		forbidden:   make(map[string]struct{}),
		tagFields:   make(map[string]struct{}),
		fieldIndex:  make(map[string][]int),
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if tagName := wireTagName(f); tagName != "" {
			meta.tagFields[tagName] = struct{}{}
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		if f.Tag.Get("form") == "" && (f.Tag.Get("path") != "" || f.Tag.Get("query") != "" || f.Tag.Get("header") != "") {
			meta.forbidden[strings.ToLower(name)] = struct{}{}
		} else {
			meta.allowed[name] = struct{}{}
			meta.fieldIndex[name] = append([]int(nil), f.Index...)
			isProtoOptional := f.Type.Kind() == reflect.Pointer && strings.Contains(f.Tag.Get("protobuf"), ",oneof")
			if !isProtoOptional {
				meta.allOptional = false
			}
		}
	}
	if len(meta.allowed) == 0 {
		meta.allOptional = false
	}
	return meta
}

// NewStrictBinder returns a Hertz binder enforcing strict JSON body decoding.
func NewStrictBinder() binding.Binder {
	cfg := binding.NewBindConfig()
	cfg.LooseZeroMode = false
	cfg.EnableDecoderDisallowUnknownFields = true
	return &strictBinder{Binder: binding.NewDefaultBinder(cfg)}
}

// Bind runs native path/query binding, optional explicit header binding, and strict JSON body decoding.
// Hertz's default BindHeader falls back to Go field names (such as Host) even when a struct
// has no `header:"..."` tags, which would let HTTP headers silently overwrite query/body fields.
// Therefore BindHeader is invoked only when v recursively declares an explicit header tag.
func (b *strictBinder) Bind(req *protocol.Request, v any, params param.Params) error {
	meta := metaFor(v)
	bindErrs := []error{b.BindPath(req, v, params), b.BindQuery(req, v)}
	if meta.hasHeader {
		bindErrs = append(bindErrs, b.BindHeader(req, v))
	}
	if err := errors.Join(bindErrs...); err != nil {
		return err
	}
	if len(meta.allowed) > 0 {
		if meta.allOptional && len(bytes.TrimSpace(req.Body())) == 0 {
			return nil
		}
		_, err := decodeStrictJSONWithFields(req.Body(), v, meta)
		return err
	}
	return nil
}

// Bind invokes Hertz native c.BindAndValidate and normalizes syntax errors to
// 400 common.invalid_request and schema/field errors to 422 common.validation_error.
func Bind(c *app.RequestContext, req any) error {
	if err := c.BindAndValidate(req); err != nil {
		return normalizeBindErr(err, req)
	}
	return nil
}

// BindPatch binds path, query, explicit headers, and a strict JSON body in a
// single JSON parse pass, runs struct validation, and returns the explicit
// top-level JSON key set without re-parsing the request body.
func BindPatch(c *app.RequestContext, req any) (FieldSet, error) {
	meta := metaFor(req)
	bindErrs := []error{c.BindPath(req), c.BindQuery(req)}
	if meta.hasHeader {
		bindErrs = append(bindErrs, c.BindHeader(req))
	}
	if err := errors.Join(bindErrs...); err != nil {
		return nil, normalizeBindErr(err, req)
	}
	var fields FieldSet
	if len(meta.allowed) > 0 {
		trimmed := bytes.TrimSpace(c.Request.Body())
		if meta.allOptional && len(trimmed) == 0 {
			fields = FieldSet{}
		} else {
			var err error
			fields, err = decodeStrictJSONWithFields(trimmed, req, meta)
			if err != nil {
				return nil, normalizeBindErr(err, req)
			}
		}
	} else {
		var err error
		fields, err = parseFieldSet(c.Request.Body())
		if err != nil {
			return nil, err
		}
	}
	if err := c.Validate(req); err != nil {
		return nil, normalizeBindErr(err, req)
	}
	return fields, nil
}

// BindOptional binds path, query, and explicit header fields and, when a non-empty JSON
// body (other than literal null) is provided, runs strict JSON body decoding
// and returns the explicit top-level JSON key set.
func BindOptional(c *app.RequestContext, req any) (FieldSet, error) {
	trimmed := bytes.TrimSpace(c.Request.Body())
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		bindErrs := []error{c.BindPath(req), c.BindQuery(req)}
		if metaFor(req).hasHeader {
			bindErrs = append(bindErrs, c.BindHeader(req))
		}
		if err := errors.Join(bindErrs...); err != nil {
			return nil, normalizeBindErr(err, req)
		}
		if err := c.Validate(req); err != nil {
			return nil, normalizeBindErr(err, req)
		}
		return FieldSet{}, nil
	}
	return BindPatch(c, req)
}

func typeHasHeaderTag(t reflect.Type, visited map[reflect.Type]bool) bool {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return false
	}
	if visited[t] {
		return false
	}
	visited[t] = true

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() && !f.Anonymous {
			continue
		}
		if tag := strings.TrimSpace(f.Tag.Get("header")); tag != "" && tag != "-" {
			return true
		}
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && typeHasHeaderTag(ft, visited) {
			return true
		}
	}
	return false
}

var (
	paramNamePattern      = regexp.MustCompile(`paramName='([^']+)'`)
	goStructFieldLeakRe   = regexp.MustCompile(`Go struct field [^\s]+ of type [^\s]+`)
	leadingFieldTokenRe   = regexp.MustCompile(`^([a-z][a-z0-9_]*)\b`)
	unknownJSONFieldRe    = regexp.MustCompile(`json: unknown field "([^"]+)"`)
	invalidParamPrefixStr = "invalid parameter: "
)

func normalizeBindErr(err error, req any) error {
	if err == nil {
		return nil
	}
	if appErr, ok := errno.AsError(err); ok {
		return appErr
	}

	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errno.InvalidRequest.
			WithMessage("Malformed JSON request body.").
			WithCause(err).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "malformed_json")
	}

	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		ptr := dotPathToJSONPointer(typeErr.Field)
		msg := fmt.Sprintf("expected %s, got %s", friendlyJSONType(typeErr.Type), sanitizeJSONValueKind(typeErr.Value))
		return errno.ValidationError.
			WithMessage("Request field type validation failed.").
			WithFields(errno.FieldError{
				Path:    ptr,
				Reason:  "invalid_type",
				Message: msg,
			}).
			WithCause(err).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "invalid_json_type")
	}

	if failPath, msg, ok := extractValidationFieldError(err); ok {
		ptr := structFieldPathToJSONPointer(req, failPath)
		if msg == "" {
			msg = "validation failed"
		}
		return errno.ValidationError.
			WithMessage(msg).
			WithFields(errno.FieldError{
				Path:    ptr,
				Reason:  "validation_failed",
				Message: msg,
			}).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "vd_validation_failed")
	}

	rawMsg := strings.TrimSpace(err.Error())
	if m := unknownJSONFieldRe.FindStringSubmatch(rawMsg); len(m) == 2 {
		fieldName := m[1]
		msg := fmt.Sprintf("Unknown field %q.", fieldName)
		return errno.ValidationError.
			WithMessage(msg).
			WithFields(errno.FieldError{
				Path:    "/" + escapeJSONPointer(fieldName),
				Reason:  "unknown_field",
				Message: msg,
			}).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "unknown_field")
	}

	if fields := extractFieldErrorsFromJoined(err, req); len(fields) > 0 {
		detail := fields[0].Message
		if detail == "" {
			detail = errno.ValidationError.DefaultDetail
		}
		return errno.ValidationError.
			WithMessage(detail).
			WithFields(fields...).
			WithCause(err).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "bind_validation_failed")
	}

	cleanMsg := sanitizeBindMessage(rawMsg)
	return errno.ValidationError.
		WithMessage(cleanMsg).
		WithCause(err).
		WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "bind_validation_failed")
}

// extractValidationFieldError inspects err and its unwrap chain for Hertz's
// built-in tagexpr validation error struct (which exposes exported FailPath
// and Msg string fields) without importing deprecated validator constructors.
func extractValidationFieldError(err error) (failPath, msg string, ok bool) {
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		v := reflect.ValueOf(cur)
		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				break
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			continue
		}
		fp := v.FieldByName("FailPath")
		mf := v.FieldByName("Msg")
		if fp.IsValid() && fp.Kind() == reflect.String && mf.IsValid() && mf.Kind() == reflect.String {
			pathStr := strings.TrimSpace(fp.String())
			msgStr := strings.TrimSpace(mf.String())
			if pathStr != "" {
				return pathStr, msgStr, true
			}
		}
	}
	return "", "", false
}

func extractFieldErrorsFromJoined(err error, req any) []errno.FieldError {
	type multiUnwrapper interface {
		Unwrap() []error
	}
	var subs []error
	if mu, ok := err.(multiUnwrapper); ok {
		subs = mu.Unwrap()
	} else {
		subs = []error{err}
	}
	fields := make([]errno.FieldError, 0, len(subs))
	for _, sub := range subs {
		if sub == nil {
			continue
		}
		if fe, ok := extractSingleFieldError(sub, req); ok {
			fields = append(fields, fe)
		}
	}
	return fields
}

func extractSingleFieldError(err error, req any) (errno.FieldError, bool) {
	raw := strings.TrimSpace(err.Error())
	if raw == "" {
		return errno.FieldError{}, false
	}
	if m := paramNamePattern.FindStringSubmatch(raw); len(m) == 2 {
		paramName := strings.TrimSpace(m[1])
		return errno.FieldError{
			Path:    "/" + escapeJSONPointer(paramName),
			Reason:  "invalid_parameter",
			Message: fmt.Sprintf("invalid value for parameter %q", paramName),
		}, true
	}
	if strings.HasPrefix(raw, invalidParamPrefixStr) {
		failPath := strings.TrimSpace(strings.TrimPrefix(raw, invalidParamPrefixStr))
		ptr := structFieldPathToJSONPointer(req, failPath)
		return errno.FieldError{
			Path:    ptr,
			Reason:  "validation_failed",
			Message: fmt.Sprintf("invalid value for %q", strings.TrimPrefix(ptr, "/")),
		}, true
	}
	if m := leadingFieldTokenRe.FindStringSubmatch(raw); len(m) == 2 && structHasTagField(req, m[1]) {
		clean := sanitizeBindMessage(raw)
		return errno.FieldError{
			Path:    "/" + escapeJSONPointer(m[1]),
			Reason:  "validation_failed",
			Message: clean,
		}, true
	}
	return errno.FieldError{}, false
}

func sanitizeBindMessage(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return errno.ValidationError.DefaultDetail
	}
	if goStructFieldLeakRe.MatchString(cleaned) ||
		strings.Contains(cleaned, "json: cannot unmarshal") ||
		strings.Contains(cleaned, "strconv.") {
		return errno.ValidationError.DefaultDetail
	}
	return cleaned
}

func friendlyJSONType(t reflect.Type) string {
	if t == nil {
		return "value"
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		return "array"
	case reflect.Map, reflect.Struct:
		return "object"
	default:
		return "value"
	}
}

func sanitizeJSONValueKind(val string) string {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "string", "number", "bool", "boolean", "object", "array", "null":
		return strings.ToLower(strings.TrimSpace(val))
	default:
		return "unexpected value"
	}
}

func escapeJSONPointer(seg string) string {
	seg = strings.ReplaceAll(seg, "~", "~0")
	seg = strings.ReplaceAll(seg, "/", "~1")
	return seg
}

func dotPathToJSONPointer(dotPath string) string {
	trimmed := strings.TrimSpace(dotPath)
	if trimmed == "" {
		return "/"
	}
	parts := strings.Split(trimmed, ".")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteByte('/')
		b.WriteString(escapeJSONPointer(p))
	}
	if b.Len() == 0 {
		return "/"
	}
	return b.String()
}

func structFieldPathToJSONPointer(req any, failPath string) string {
	trimmed := strings.TrimSpace(failPath)
	if trimmed == "" {
		return "/"
	}
	trimmed = strings.TrimPrefix(trimmed, ".")
	if req == nil {
		return dotPathToJSONPointer(trimmed)
	}
	t := reflect.TypeOf(req)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return dotPathToJSONPointer(trimmed)
	}
	segs := strings.Split(trimmed, ".")
	resolved := make([]string, 0, len(segs))
	cur := t
	for _, seg := range segs {
		if seg == "" {
			continue
		}
		name := seg
		if cur != nil && cur.Kind() == reflect.Struct {
			if fld, ok := cur.FieldByName(seg); ok {
				if tagName := wireTagName(fld); tagName != "" {
					name = tagName
				}
				ft := fld.Type
				for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
					ft = ft.Elem()
				}
				cur = ft
			} else {
				cur = nil
			}
		}
		resolved = append(resolved, escapeJSONPointer(name))
	}
	if len(resolved) == 0 {
		return "/"
	}
	return "/" + strings.Join(resolved, "/")
}

func wireTagName(f reflect.StructField) string {
	for _, key := range []string{"json", "query", "path", "header"} {
		raw := strings.TrimSpace(f.Tag.Get(key))
		if raw == "" || raw == "-" {
			continue
		}
		name, _, _ := strings.Cut(raw, ",")
		if name != "" && name != "-" {
			return name
		}
	}
	return ""
}

func structHasTagField(req any, fieldName string) bool {
	if req == nil || fieldName == "" {
		return false
	}
	_, ok := metaFor(req).tagFields[fieldName]
	return ok
}

func decodeStrictJSONWithFields(raw []byte, dst any, meta *structBindMeta) (FieldSet, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errno.InvalidRequest.
			WithMessage("Request JSON body is required.").
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "empty_body")
	}

	// Single top-level pass: decode object keys into FieldSet and verify no
	// trailing JSON tokens exist after the root object.
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var keys FieldSet
	if err := dec.Decode(&keys); err != nil || keys == nil {
		return nil, errno.InvalidRequest.
			WithMessage("Request body must be a valid JSON object.").
			WithCause(err).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "malformed_json")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errno.InvalidRequest.
			WithMessage("Unexpected trailing tokens in JSON body.").
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "trailing_json_tokens")
	}

	// Enforce exact case-sensitive top-level key membership against allowed body
	// fields (and case-insensitive rejection against path/query/header fields)
	// before decoding values, since encoding/json struct tag matching is
	// case-insensitive even with DisallowUnknownFields enabled.
	for k := range keys {
		if _, isForbidden := meta.forbidden[strings.ToLower(k)]; isForbidden {
			msg := fmt.Sprintf("Field %q cannot be provided in the JSON body.", k)
			return nil, errno.ValidationError.
				WithMessage(msg).
				WithFields(errno.FieldError{
					Path:    "/" + escapeJSONPointer(k),
					Reason:  "forbidden_field",
					Message: msg,
				}).
				WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "forbidden_body_field")
		}
		if _, isAllowed := meta.allowed[k]; !isAllowed {
			msg := fmt.Sprintf("Unknown field %q.", k)
			return nil, errno.ValidationError.
				WithMessage(msg).
				WithFields(errno.FieldError{
					Path:    "/" + escapeJSONPointer(k),
					Reason:  "unknown_field",
					Message: msg,
				}).
				WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "unknown_field")
		}
	}

	if _, custom := dst.(json.Unmarshaler); custom {
		fullDec := json.NewDecoder(bytes.NewReader(trimmed))
		fullDec.DisallowUnknownFields()
		if err := fullDec.Decode(dst); err != nil {
			return nil, normalizeBindErr(err, dst)
		}
		return keys, nil
	}

	rv := reflect.ValueOf(dst)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, errno.InvalidRequest.WithMessage("Request destination must be non-nil.")
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil, errno.InvalidRequest.WithMessage("Request destination must be a struct pointer.")
	}

	for k, rawVal := range keys {
		idx, ok := meta.fieldIndex[k]
		if !ok {
			continue
		}
		fieldPtr := rv.FieldByIndex(idx).Addr().Interface()
		fieldDec := json.NewDecoder(bytes.NewReader(rawVal))
		fieldDec.DisallowUnknownFields()
		if err := fieldDec.Decode(fieldPtr); err != nil {
			var typeErr *json.UnmarshalTypeError
			if errors.As(err, &typeErr) {
				if typeErr.Field == "" {
					typeErr.Field = k
				} else {
					typeErr.Field = k + "." + typeErr.Field
				}
			}
			return nil, normalizeBindErr(err, dst)
		}
	}
	return keys, nil
}

func parseFieldSet(raw []byte) (FieldSet, error) {
	trimmed := bytes.TrimSpace(raw)
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var fields FieldSet
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return nil, errno.InvalidRequest.
			WithMessage("Request body must be a valid JSON object.").
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "malformed_json")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errno.InvalidRequest.
			WithMessage("Unexpected trailing tokens in JSON body.").
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "trailing_json_tokens")
	}
	return fields, nil
}
