package main

import "strings"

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

func ensureErrorSchemas(schemas map[string]any) {
	schemas["ErrorDetail"] = map[string]any{
		"type":     "object",
		"required": []any{"code", "message"},
		"properties": map[string]any{
			"code":       map[string]any{"type": "string"},
			"message":    map[string]any{"type": "string"},
			"retryable":  map[string]any{"type": "boolean"},
			"request_id": map[string]any{"type": "string", "nullable": true},
			"details":    map[string]any{"type": "object", "additionalProperties": true, "nullable": true},
		},
	}
	schemas["ErrorResponse"] = map[string]any{
		"type":     "object",
		"required": []any{"error"},
		"properties": map[string]any{
			"error": map[string]any{"$ref": "#/components/schemas/ErrorDetail"},
		},
	}
}
