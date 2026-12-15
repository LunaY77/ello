package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// ValidationError reports one or more JSON Schema argument violations so the
// model receives an actionable retry message.
type ValidationError struct {
	Issues []string
}

// Error formats all collected validation issues.
func (e *ValidationError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return "validation failed"
	}
	return fmt.Sprintf("argument validation failed: %s", strings.Join(e.Issues, "; "))
}

// ValidateArgs validates rawArgs JSON against a JSON Schema object definition.
// Empty rawArgs is treated as `{}` to match LLM tool-call conventions.
func ValidateArgs(schemaRaw, rawArgs json.RawMessage) error {
	trimmed := bytes.TrimSpace(rawArgs)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	var payload any
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return &ValidationError{Issues: []string{fmt.Sprintf("invalid JSON: %v", err)}}
	}
	if len(bytes.TrimSpace(schemaRaw)) == 0 {
		if _, ok := payload.(map[string]any); !ok {
			return &ValidationError{Issues: []string{"arguments must be a JSON object"}}
		}
		return nil
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		return nil
	}
	var issues []string
	validateNode("$", schema, payload, &issues)
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func validateNode(path string, schema map[string]any, val any, issues *[]string) {
	if typeName, ok := schema["type"].(string); ok {
		if !matchesJSONType(typeName, val) {
			*issues = append(*issues, fmt.Sprintf("%s: expected %s", path, typeName))
			return
		}
	}
	if enumRaw, ok := schema["enum"].([]any); ok && len(enumRaw) > 0 {
		if !inEnum(val, enumRaw) {
			*issues = append(*issues, fmt.Sprintf("%s: value not in allowed enum", path))
		}
	}
	switch typed := val.(type) {
	case string:
		validateStringConstraints(path, schema, typed, issues)
	case float64:
		validateNumberConstraints(path, schema, typed, issues)
	case map[string]any:
		validateObjectConstraints(path, schema, typed, issues)
	case []any:
		validateArrayConstraints(path, schema, typed, issues)
	}
}

func validateStringConstraints(path string, schema map[string]any, s string, issues *[]string) {
	if minLen, ok := asFloat(schema["minLength"]); ok && len([]rune(s)) < int(minLen) {
		*issues = append(*issues, fmt.Sprintf("%s: length must be >= %d", path, int(minLen)))
	}
	if maxLen, ok := asFloat(schema["maxLength"]); ok && len([]rune(s)) > int(maxLen) {
		*issues = append(*issues, fmt.Sprintf("%s: length must be <= %d", path, int(maxLen)))
	}
}

func validateNumberConstraints(path string, schema map[string]any, n float64, issues *[]string) {
	if minVal, ok := asFloat(schema["minimum"]); ok && n < minVal {
		*issues = append(*issues, fmt.Sprintf("%s: must be >= %v", path, minVal))
	}
	if maxVal, ok := asFloat(schema["maximum"]); ok && n > maxVal {
		*issues = append(*issues, fmt.Sprintf("%s: must be <= %v", path, maxVal))
	}
}

func validateObjectConstraints(path string, schema map[string]any, obj map[string]any, issues *[]string) {
	if reqRaw, ok := schema["required"].([]any); ok {
		for _, r := range reqRaw {
			key, ok := r.(string)
			if !ok {
				continue
			}
			if _, exists := obj[key]; !exists {
				*issues = append(*issues, fmt.Sprintf("%s.%s: required field missing", path, key))
			}
		}
	}
	props, _ := schema["properties"].(map[string]any)
	disallowExtra := false
	if ap, ok := schema["additionalProperties"].(bool); ok && !ap {
		disallowExtra = true
	}
	for k, v := range obj {
		if props != nil {
			if propSchema, ok := props[k].(map[string]any); ok {
				validateNode(path+"."+k, propSchema, v, issues)
				continue
			}
		}
		if disallowExtra {
			*issues = append(*issues, fmt.Sprintf("%s.%s: unexpected property", path, k))
		}
	}
}

func validateArrayConstraints(path string, schema map[string]any, arr []any, issues *[]string) {
	if minItems, ok := asFloat(schema["minItems"]); ok && len(arr) < int(minItems) {
		*issues = append(*issues, fmt.Sprintf("%s: must contain at least %d items", path, int(minItems)))
	}
	if itemSchema, ok := schema["items"].(map[string]any); ok {
		for i, item := range arr {
			validateNode(fmt.Sprintf("%s[%d]", path, i), itemSchema, item, issues)
		}
	}
}

func matchesJSONType(expected string, val any) bool {
	if val == nil {
		return expected == "null"
	}
	switch expected {
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "number":
		_, ok := val.(float64)
		return ok
	case "integer":
		f, ok := val.(float64)
		return ok && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
	default:
		return true
	}
}

func inEnum(val any, enum []any) bool {
	valJSON, err := json.Marshal(val)
	if err != nil {
		return false
	}
	for _, item := range enum {
		itemJSON, err := json.Marshal(item)
		if err == nil && bytes.Equal(valJSON, itemJSON) {
			return true
		}
	}
	return false
}

func asFloat(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}
