package hostbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// decodeStrictObject strictly decodes raw JSON into dst (a pointer to a struct),
// enforcing:
//  1. non-empty JSON object (rejecting JSON null, arrays, and primitives);
//  2. exact case-sensitive top-level key membership (preventing case-variant
//     bypass against encoding/json's default case-insensitive matching);
//  3. unknown field rejection;
//  4. no trailing JSON tokens.
func decodeStrictObject(raw []byte, dst any) error {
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

// checkNestedStrictObjects validates nested struct fields (such as ExecArgs and
// LeaseMetadata) so JSON null or case-variant keys cannot bypass strict checks.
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
	if ft == reflect.TypeOf(json.RawMessage(nil)) {
		return rejectForbiddenKeyInRawJSON(rawVal)
	}
	if ft.Kind() != reflect.Struct {
		return nil
	}
	trimmed := bytes.TrimSpace(rawVal)
	if bytes.Equal(trimmed, []byte("null")) {
		if !isPtr {
			return fmt.Errorf("field %q must not be null", name)
		}
		return nil
	}
	nestedDst := reflect.New(ft).Interface()
	if err := decodeStrictObject(trimmed, nestedDst); err != nil {
		return fmt.Errorf("field %q: %w", name, err)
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
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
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
	return nil
}

func validateOptionalMetadataObject(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errors.New("metadata must be a JSON object")
	}
	for k := range obj {
		if strings.EqualFold(k, "browser_page_id") {
			return errors.New("use 'browser_tab_id' instead of forbidden 'browser_page_id'")
		}
	}
	return nil
}
