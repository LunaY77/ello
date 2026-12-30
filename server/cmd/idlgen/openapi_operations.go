package main

import (
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

func applyOptionalRequestBodies(doc, schemas map[string]any) {
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return
	}
	for _, rawOps := range paths {
		ops, ok := rawOps.(map[string]any)
		if !ok {
			continue
		}
		for _, rawOp := range ops {
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			rb, ok := op["requestBody"].(map[string]any)
			if !ok {
				continue
			}
			if !requestBodyHasRequiredFields(rb, schemas) {
				rb["required"] = false
			}
		}
	}
}

func requestBodyHasRequiredFields(rb, schemas map[string]any) bool {
	content, ok := rb["content"].(map[string]any)
	if !ok {
		return false
	}
	for _, rawMedia := range content {
		media, ok := rawMedia.(map[string]any)
		if !ok {
			continue
		}
		s, ok := media["schema"].(map[string]any)
		if !ok {
			continue
		}
		if ref, ok := s["$ref"].(string); ok {
			if name, found := strings.CutPrefix(ref, "#/components/schemas/"); found {
				if target, ok := schemas[name].(map[string]any); ok {
					s = target
				}
			}
		}
		if req, ok := s["required"].([]any); ok && len(req) > 0 {
			return true
		}
	}
	return false
}

func markSchemaNullable(prop map[string]any) {
	if ref, ok := prop["$ref"].(string); ok {
		delete(prop, "$ref")
		prop["allOf"] = []any{map[string]any{"$ref": ref}}
	}
	prop["nullable"] = true
}

func applyOpenAPIEnums(doc, schemas map[string]any) {
	for name, def := range openAPIEnumDefs {
		vals := make([]any, len(def.Values))
		copy(vals, def.Values)
		schemas[name] = map[string]any{
			"type": def.Type,
			"enum": vals,
		}
	}
	for binding, enumName := range openAPIFieldEnumBindings {
		schemaName, fieldName, ok := strings.Cut(binding, ".")
		if !ok {
			continue
		}
		schema, ok := schemas[schemaName].(map[string]any)
		if !ok {
			continue
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			continue
		}
		prop, ok := props[fieldName].(map[string]any)
		if !ok {
			continue
		}
		rewriteSchemaToEnumRef(prop, enumName)
	}
	applyQueryParamEnumBindings(doc)
}

func rewriteSchemaToEnumRef(prop map[string]any, enumName string) {
	ref := "#/components/schemas/" + enumName
	nullable, _ := prop["nullable"].(bool)
	if prop["type"] == "array" {
		prop["items"] = map[string]any{"$ref": ref}
		return
	}
	for k := range prop {
		delete(prop, k)
	}
	if nullable {
		prop["allOf"] = []any{map[string]any{"$ref": ref}}
		prop["nullable"] = true
		return
	}
	prop["$ref"] = ref
}

func applyQueryParamEnumBindings(doc map[string]any) {
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return
	}
	for routePath, rawOps := range paths {
		ops, ok := rawOps.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOp := range ops {
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			applyOperationQueryEnums(op, strings.ToUpper(method)+" "+routePath+":")
		}
	}
}

func applyOperationQueryEnums(op map[string]any, prefix string) {
	params, ok := op["parameters"].([]any)
	if !ok {
		return
	}
	for _, rawParam := range params {
		p, ok := rawParam.(map[string]any)
		if !ok || p["in"] != "query" {
			continue
		}
		name, _ := p["name"].(string)
		enumName, found := openAPIQueryEnumBindings[prefix+name]
		if !found {
			continue
		}
		if s, ok := p["schema"].(map[string]any); ok {
			rewriteSchemaToEnumRef(s, enumName)
		}
	}
}

func applyResponseStatusCodes(doc map[string]any) {
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return
	}
	for routePath, rawOps := range paths {
		ops, ok := rawOps.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOp := range ops {
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			status, found := openAPISuccessStatusCodes[strings.ToUpper(method)+" "+routePath]
			if !found {
				continue
			}
			applyOperationStatusCode(op, status)
		}
	}
}

func applyOperationStatusCode(op map[string]any, status string) {
	responses, ok := op["responses"].(map[string]any)
	if !ok {
		return
	}
	if status == "204" {
		delete(responses, "200")
		responses["204"] = map[string]any{"description": "No Content"}
		return
	}
	resp200, ok := responses["200"].(map[string]any)
	if !ok {
		return
	}
	delete(responses, "200")
	switch status {
	case "201":
		resp200["description"] = "Created"
	case "202":
		resp200["description"] = "Accepted"
	}
	responses[status] = resp200
}

func ensureErrorSchemas(doc, schemas map[string]any) {
	specs := errno.All()
	codeVals := make([]any, len(specs))
	for i, s := range specs {
		codeVals[i] = s.Code
	}
	schemas["ErrorCode"] = map[string]any{
		"type":        "string",
		"description": "Canonical stable domain.reason control-plane error code.",
		"enum":        codeVals,
	}
	schemas["ErrorOrigin"] = map[string]any{
		"type":        "string",
		"description": "Fault attribution for error handling and retry decisions.",
		"enum":        []any{string(errno.OriginClient), string(errno.OriginSystem), string(errno.OriginUpstream)},
	}
	schemas["FieldError"] = map[string]any{
		"type":     "object",
		"required": []any{"path", "reason", "message"},
		"properties": map[string]any{
			"path":    map[string]any{"type": "string", "description": "RFC 6901 JSON Pointer referencing the invalid field."},
			"reason":  map[string]any{"type": "string", "description": "Machine-readable validation failure reason."},
			"message": map[string]any{"type": "string", "description": "Human-readable validation failure detail."},
		},
	}
	schemas["NextAction"] = map[string]any{
		"type":     "object",
		"required": []any{"label"},
		"properties": map[string]any{
			"label":   map[string]any{"type": "string", "description": "Short human-readable description of the suggested follow-up action."},
			"command": map[string]any{"type": "string", "nullable": true, "description": "Suggested CLI command for self-healing discovery or recovery."},
			"method":  map[string]any{"type": "string", "nullable": true, "description": "Suggested HTTP method for control-plane recovery."},
			"path":    map[string]any{"type": "string", "nullable": true, "description": "Suggested HTTP route path for control-plane recovery."},
		},
	}
	schemas["ProblemDetail"] = map[string]any{
		"type":        "object",
		"description": "Flat RFC 9457 Problem Details error payload returned by all control-plane HTTP error responses.",
		"required":    []any{"type", "title", "detail", "code", "origin", "retryable"},
		"properties": map[string]any{
			"type":                map[string]any{"type": "string", "description": "URN identifying the error code (urn:ello:error:<domain.reason>)."},
			"title":               map[string]any{"type": "string", "description": "Short human-readable summary of the error type."},
			"status":              map[string]any{"type": "integer", "format": "int32", "nullable": true},
			"detail":              map[string]any{"type": "string", "description": "Specific human-readable explanation for this occurrence."},
			"instance":            map[string]any{"type": "string", "nullable": true},
			"code":                map[string]any{"$ref": "#/components/schemas/ErrorCode"},
			"origin":              map[string]any{"$ref": "#/components/schemas/ErrorOrigin"},
			"retryable":           map[string]any{"type": "boolean"},
			"retry_after_seconds": map[string]any{"type": "integer", "format": "int32", "nullable": true},
			"hint":                map[string]any{"type": "string", "nullable": true},
			"request_id":          map[string]any{"type": "string", "nullable": true},
			"trace_id":            map[string]any{"type": "string", "nullable": true, "description": "32-character trace correlation ID attached to every response."},
			"fields": map[string]any{
				"type":     "array",
				"nullable": true,
				"items":    map[string]any{"$ref": "#/components/schemas/FieldError"},
			},
			"details": map[string]any{
				"type":                 "object",
				"nullable":             true,
				"additionalProperties": map[string]any{"type": "string"},
			},
			"next_actions": map[string]any{
				"type":     "array",
				"nullable": true,
				"items":    map[string]any{"$ref": "#/components/schemas/NextAction"},
			},
		},
	}
	schemas["ErrorResponse"] = map[string]any{
		"$ref": "#/components/schemas/ProblemDetail",
	}

	components, ok := doc["components"].(map[string]any)
	if !ok {
		components = make(map[string]any)
		doc["components"] = components
	}
	responses, ok := components["responses"].(map[string]any)
	if !ok {
		responses = make(map[string]any)
		components["responses"] = responses
	}
	responses["DefaultError"] = map[string]any{
		"description": "RFC 9457 Problem Details error response.",
		"content": map[string]any{
			"application/problem+json": map[string]any{
				"schema": map[string]any{"$ref": "#/components/schemas/ProblemDetail"},
			},
		},
	}

	attachDefaultErrorResponses(doc)
}

func attachDefaultErrorResponses(doc map[string]any) {
	httpMethods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true, "delete": true, "options": true, "head": true,
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return
	}
	for _, rawOps := range paths {
		ops, ok := rawOps.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOp := range ops {
			if !httpMethods[strings.ToLower(method)] {
				continue
			}
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			opResps, ok := op["responses"].(map[string]any)
			if !ok {
				opResps = make(map[string]any)
				op["responses"] = opResps
			}
			opResps["default"] = map[string]any{
				"$ref": "#/components/responses/DefaultError",
			}
		}
	}
}
