package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

var rawMessageType = reflect.TypeOf(json.RawMessage(nil))

// DecodeStrictObject strictly decodes raw JSON into dst (a pointer to a struct),
// enforcing:
//  1. non-empty JSON object (rejecting JSON null, arrays, and primitives);
//  2. exact case-sensitive key membership across top-level, nested structs, and
//     slice-of-struct elements;
//  3. rejection of explicit JSON null on non-pointer fields;
//  4. unknown field rejection and no trailing JSON tokens.
func DecodeStrictObject(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errors.New("JSON-RPC params must be a JSON object")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &keys); err != nil || keys == nil {
		return errors.New("JSON-RPC params must be a JSON object")
	}
	allowed := allowedStructJSONKeys(dst)
	for k := range keys {
		if strings.EqualFold(k, "browser_page_id") {
			return errors.New("use 'browser_tab_id' instead of forbidden 'browser_page_id'")
		}
		if _, ok := allowed[k]; !ok {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	if err := checkNestedStrictObjects(keys, dst); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON tokens")
	}
	return nil
}

// ValidateOptionalMetadataObject validates that an optional json.RawMessage
// metadata/event payload is either empty, null, or a JSON object free of
// forbidden nested keys.
func ValidateOptionalMetadataObject(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errors.New("metadata must be a JSON object")
	}
	return rejectForbiddenKeyInRawJSON(trimmed)
}

// checkNestedStrictObjects validates nested struct, slice, map, and non-pointer
// fields so JSON null or case-variant keys cannot bypass strict decoding.
func checkNestedStrictObjects(keys map[string]json.RawMessage, dst any) error {
	t := derefStructType(dst)
	if t == nil {
		return nil
	}
	for i := range t.NumField() {
		if err := validateNestedStructField(t.Field(i), keys); err != nil {
			return err
		}
	}
	return nil
}

func validateNestedStructField(f reflect.StructField, keys map[string]json.RawMessage) error {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if !f.IsExported() || name == "" || name == "-" {
		return nil
	}
	rawVal, exists := keys[name]
	if !exists {
		return nil
	}
	ft := f.Type
	isPtr := ft.Kind() == reflect.Pointer
	if isPtr {
		ft = ft.Elem()
	}
	if ft == rawMessageType {
		return rejectForbiddenKeyInRawJSON(rawVal)
	}
	trimmed := bytes.TrimSpace(rawVal)
	if bytes.Equal(trimmed, []byte("null")) {
		if !isPtr {
			return fmt.Errorf("field %q must not be null", name)
		}
		return nil
	}

	switch ft.Kind() {
	case reflect.Struct:
		nestedDst := reflect.New(ft).Interface()
		if err := DecodeStrictObject(trimmed, nestedDst); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	case reflect.Slice:
		return validateStrictSliceField(name, ft.Elem(), trimmed)
	case reflect.Map:
		return validateStrictMapField(name, ft.Elem(), trimmed)
	}
	return nil
}

func validateStrictSliceField(name string, elemType reflect.Type, trimmed []byte) error {
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return fmt.Errorf("field %q must be a JSON array", name)
	}
	isElemPtr := elemType.Kind() == reflect.Pointer
	baseElem := elemType
	if isElemPtr {
		baseElem = elemType.Elem()
	}
	for i, rawElem := range elems {
		elemTrim := bytes.TrimSpace(rawElem)
		if bytes.Equal(elemTrim, []byte("null")) {
			if !isElemPtr {
				return fmt.Errorf("field %q[%d] must not be null", name, i)
			}
			continue
		}
		if baseElem == rawMessageType {
			if err := rejectForbiddenKeyInRawJSON(elemTrim); err != nil {
				return fmt.Errorf("field %q[%d]: %w", name, i, err)
			}
			continue
		}
		if baseElem.Kind() == reflect.Struct {
			nestedDst := reflect.New(baseElem).Interface()
			if err := DecodeStrictObject(elemTrim, nestedDst); err != nil {
				return fmt.Errorf("field %q[%d]: %w", name, i, err)
			}
		}
	}
	return nil
}

func validateStrictMapField(name string, valType reflect.Type, trimmed []byte) error {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &entries); err != nil || entries == nil {
		return fmt.Errorf("field %q must be a JSON object", name)
	}
	isValPtr := valType.Kind() == reflect.Pointer
	baseVal := valType
	if isValPtr {
		baseVal = valType.Elem()
	}
	for k, rawVal := range entries {
		valTrim := bytes.TrimSpace(rawVal)
		if bytes.Equal(valTrim, []byte("null")) {
			if !isValPtr {
				return fmt.Errorf("field %q.%s must not be null", name, k)
			}
			continue
		}
		if baseVal.Kind() == reflect.Struct {
			nestedDst := reflect.New(baseVal).Interface()
			if err := DecodeStrictObject(valTrim, nestedDst); err != nil {
				return fmt.Errorf("field %q.%s: %w", name, k, err)
			}
		}
	}
	return nil
}

func allowedStructJSONKeys(v any) map[string]struct{} {
	t := derefStructType(v)
	if t == nil {
		return nil
	}
	out := make(map[string]struct{}, t.NumField())
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		out[name] = struct{}{}
	}
	return out
}

func derefStructType(v any) reflect.Type {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	return t
}

func rejectForbiddenKeyInRawJSON(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil
		}
		for k, v := range obj {
			if strings.EqualFold(k, "browser_page_id") {
				return errors.New("use 'browser_tab_id' instead of forbidden 'browser_page_id'")
			}
			if err := rejectForbiddenKeyInRawJSON(v); err != nil {
				return err
			}
		}
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil
		}
		for _, elem := range arr {
			if err := rejectForbiddenKeyInRawJSON(elem); err != nil {
				return err
			}
		}
	}
	return nil
}
