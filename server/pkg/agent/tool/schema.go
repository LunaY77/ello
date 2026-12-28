package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// ValidationError reports one or more JSON Schema argument or schema violations
// so the model or caller receives an actionable error.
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

// CanonicalizeSchema normalizes a valid JSON Schema object into compact,
// deterministically key-sorted JSON bytes so tool definitions serialize to
// identical bytes across process restarts and map iterations. Malformed or
// non-object inputs are returned unchanged so ValidateArgs still fails closed.
func CanonicalizeSchema(schemaRaw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(schemaRaw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{"properties":{},"type":"object"}`)
	}
	if trimmed[0] != '{' {
		return schemaRaw
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return schemaRaw
	}
	canonical, err := json.Marshal(obj)
	if err != nil {
		return schemaRaw
	}
	return json.RawMessage(canonical)
}

// ValidateArgs validates rawArgs JSON against a JSON Schema definition using
// github.com/google/jsonschema-go. Empty rawArgs is treated as `{}` to match
// LLM tool-call conventions. Corrupted or unresolvable schemas always fail
// closed with a *ValidationError rather than silently skipping validation.
func ValidateArgs(schemaRaw, rawArgs json.RawMessage) error {
	trimmedArgs := bytes.TrimSpace(rawArgs)
	if len(trimmedArgs) == 0 {
		trimmedArgs = []byte("{}")
	}
	var payload any
	if err := json.Unmarshal(trimmedArgs, &payload); err != nil {
		return &ValidationError{Issues: []string{fmt.Sprintf("invalid JSON: %v", err)}}
	}

	trimmedSchema := bytes.TrimSpace(schemaRaw)
	if len(trimmedSchema) == 0 {
		if _, ok := payload.(map[string]any); !ok {
			return &ValidationError{Issues: []string{"arguments must be a JSON object"}}
		}
		return nil
	}

	var schema jsonschema.Schema
	if err := json.Unmarshal(trimmedSchema, &schema); err != nil {
		return &ValidationError{Issues: []string{fmt.Sprintf("invalid tool schema: %v", err)}}
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return &ValidationError{Issues: []string{fmt.Sprintf("invalid tool schema: %v", err)}}
	}
	if err := resolved.Validate(payload); err != nil {
		return &ValidationError{Issues: []string{err.Error()}}
	}
	return nil
}
