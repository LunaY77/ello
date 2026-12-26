// Package pack centralizes HTTP responses, error envelopes, and strict Hertz binding.
package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"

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

// Error writes err as a canonical Ello REST error envelope preserving status codes.
func Error(c *app.RequestContext, err error) { middleware.WriteError(c, err) }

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
	bindErrs := []error{b.BindPath(req, v, params), b.BindQuery(req, v)}
	if hasHeaderTag(v) {
		bindErrs = append(bindErrs, b.BindHeader(req, v))
	}
	if err := errors.Join(bindErrs...); err != nil {
		return err
	}
	if allowed, forbidden, allOptional := inspectBodyFields(v); len(allowed) > 0 {
		if allOptional && len(bytes.TrimSpace(req.Body())) == 0 {
			return nil
		}
		return decodeStrictJSON(req.Body(), v, allowed, forbidden)
	}
	return nil
}

// Bind invokes Hertz native c.BindAndValidate and normalizes errors to 422.
func Bind(c *app.RequestContext, req any) error {
	if err := c.BindAndValidate(req); err != nil {
		return normalizeBindErr(err)
	}
	return nil
}

// BindPatch invokes Bind and returns the explicit top-level JSON key set.
func BindPatch(c *app.RequestContext, req any) (FieldSet, error) {
	if err := Bind(c, req); err != nil {
		return nil, err
	}
	return parseFieldSet(c.Request.Body())
}

// BindOptional binds path, query, and explicit header fields and, when a non-empty JSON
// body (other than literal null) is provided, runs strict JSON body decoding
// and returns the explicit top-level JSON key set.
func BindOptional(c *app.RequestContext, req any) (FieldSet, error) {
	trimmed := bytes.TrimSpace(c.Request.Body())
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		bindErrs := []error{c.BindPath(req), c.BindQuery(req)}
		if hasHeaderTag(req) {
			bindErrs = append(bindErrs, c.BindHeader(req))
		}
		if err := errors.Join(bindErrs...); err != nil {
			return nil, normalizeBindErr(err)
		}
		if err := c.Validate(req); err != nil {
			return nil, normalizeBindErr(err)
		}
		return FieldSet{}, nil
	}
	return BindPatch(c, req)
}

// hasHeaderTag reports whether v (or any nested/embedded struct reachable from v)
// declares at least one exported field with an explicit non-ignored `header:"..."` tag.
func hasHeaderTag(v any) bool {
	if v == nil {
		return false
	}
	return typeHasHeaderTag(reflect.TypeOf(v), make(map[reflect.Type]bool))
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

func normalizeBindErr(err error) error {
	var appErr errno.ErrNo
	if errors.As(err, &appErr) {
		return appErr
	}
	return errno.ValidationError.WithMessage(err.Error())
}

func decodeStrictJSON(raw []byte, dst any, allowed, forbidden FieldSet) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errno.ValidationError.WithMessage("Request JSON body is required.")
	}
	keys, err := parseFieldSet(trimmed)
	if err != nil {
		return err
	}
	// Enforce exact case-sensitive top-level key membership against allowed body
	// fields (and case-insensitive rejection against path/query/header fields)
	// before handing off to encoding/json, whose struct tag matcher is
	// case-insensitive even with DisallowUnknownFields enabled.
	for k := range keys {
		if forbidden.Has(strings.ToLower(k)) || !allowed.Has(k) {
			return errno.ValidationError.WithMessage(`json: unknown field "` + k + `"`)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errno.ValidationError.WithMessage(err.Error())
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errno.ValidationError.WithMessage("Unexpected trailing tokens in JSON body.")
	}
	return nil
}

func parseFieldSet(raw []byte) (FieldSet, error) {
	var fields FieldSet
	if err := json.Unmarshal(bytes.TrimSpace(raw), &fields); err != nil || fields == nil {
		return nil, errno.ValidationError.WithMessage("Invalid JSON request body.")
	}
	return fields, nil
}

// inspectBodyFields returns the exact allowed top-level JSON body field names,
// the lowercased forbidden (path/query/header-only) field names for v, and
// whether every allowed body field is declared as a proto3 optional pointer.
func inspectBodyFields(v any) (allowed, forbidden FieldSet, allOptional bool) {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, nil, false
	}
	allowed = FieldSet{}
	forbidden = FieldSet{}
	allOptional = true
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		if f.Tag.Get("form") == "" && (f.Tag.Get("path") != "" || f.Tag.Get("query") != "" || f.Tag.Get("header") != "") {
			forbidden[strings.ToLower(name)] = nil
		} else {
			allowed[name] = nil
			isProtoOptional := f.Type.Kind() == reflect.Pointer && strings.Contains(f.Tag.Get("protobuf"), ",oneof")
			if !isProtoOptional {
				allOptional = false
			}
		}
	}
	if len(allowed) == 0 {
		allOptional = false
	}
	return allowed, forbidden, allOptional
}
