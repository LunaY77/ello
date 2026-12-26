package main

import (
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

type protoCommentIndex struct {
	serviceDesc map[string]string            // serviceName -> description
	methodDocs  map[string]protoMethodDoc    // "METHOD /path" -> summary + description
	fieldDocs   map[string]map[string]string // msgName -> fieldName -> description
}

type protoMethodDoc struct {
	summary     string
	description string
}

// applyProtoCommentsToOpenAPI extracts leading comments from protobuf
// SourceCodeInfo so every public OpenAPI operation carries a clean English
// summary and description, section-banner comments never leak onto operations,
// service tags carry descriptions, and documented fields/parameters surface
// their descriptions in docs/openapi.json.
func applyProtoCommentsToOpenAPI(doc, schemas map[string]any, fds *descriptorpb.FileDescriptorSet) {
	idx := extractProtoComments(fds)
	applyTagDescriptions(doc, idx.serviceDesc)
	applyOperationAndParamDocs(doc, fds, idx)
	applySchemaPropertyDocs(schemas, idx.fieldDocs)
}

func extractProtoComments(fds *descriptorpb.FileDescriptorSet) protoCommentIndex {
	idx := protoCommentIndex{
		serviceDesc: make(map[string]string),
		methodDocs:  make(map[string]protoMethodDoc),
		fieldDocs:   make(map[string]map[string]string),
	}
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") || isOptionOnlyProto(f) {
			continue
		}
		sci := f.GetSourceCodeInfo()
		if sci == nil {
			continue
		}
		for _, loc := range sci.GetLocation() {
			raw := cleanProtoComment(loc.GetLeadingComments())
			if raw == "" {
				continue
			}
			p := loc.GetPath()
			switch {
			// Service comment: [6, svcIdx]
			case len(p) == 2 && p[0] == 6:
				svcIdx := int(p[1])
				if svcIdx >= 0 && svcIdx < len(f.GetService()) {
					idx.serviceDesc[f.GetService()[svcIdx].GetName()] = raw
				}
			// Method comment: [6, svcIdx, 2, methodIdx]
			case len(p) == 4 && p[0] == 6 && p[2] == 2:
				svcIdx, mIdx := int(p[1]), int(p[3])
				if svcIdx >= 0 && svcIdx < len(f.GetService()) {
					svc := f.GetService()[svcIdx]
					if mIdx >= 0 && mIdx < len(svc.GetMethod()) {
						m := svc.GetMethod()[mIdx]
						if httpMethod, httpPath, ok := extractMethodRoute(m.GetOptions()); ok {
							key := strings.ToUpper(httpMethod) + " " + hertzPathToOpenAPIPath(httpPath)
							sum, desc := splitSummaryAndDescription(raw)
							idx.methodDocs[key] = protoMethodDoc{summary: sum, description: desc}
						}
					}
				}
			// Top-level message field comment: [4, msgIdx, 2, fieldIdx]
			case len(p) == 4 && p[0] == 4 && p[2] == 2:
				msgIdx, fIdx := int(p[1]), int(p[3])
				if msgIdx >= 0 && msgIdx < len(f.GetMessageType()) {
					msg := f.GetMessageType()[msgIdx]
					if fIdx >= 0 && fIdx < len(msg.GetField()) {
						fld := msg.GetField()[fIdx]
						if idx.fieldDocs[msg.GetName()] == nil {
							idx.fieldDocs[msg.GetName()] = make(map[string]string)
						}
						idx.fieldDocs[msg.GetName()][fld.GetName()] = raw
					}
				}
			}
		}
	}
	return idx
}

func cleanProtoComment(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if isSectionBannerComment(t) {
			continue
		}
		cleaned = append(cleaned, t)
	}
	return strings.Join(cleaned, " ")
}

func isSectionBannerComment(line string) bool {
	if strings.HasPrefix(line, "---") && strings.HasSuffix(line, "---") {
		return true
	}
	if strings.HasPrefix(line, "===") && strings.HasSuffix(line, "===") {
		return true
	}
	return false
}

func splitSummaryAndDescription(comment string) (summary, description string) {
	trimmed := strings.TrimSpace(comment)
	if trimmed == "" {
		return "", ""
	}
	description = trimmed
	summary = trimmed
	if idx := strings.Index(trimmed, ". "); idx > 0 {
		summary = strings.TrimSpace(trimmed[:idx])
	}
	summary = strings.TrimSuffix(summary, ".")
	if len(summary) > 120 {
		cut := strings.LastIndexByte(summary[:120], ' ')
		if cut > 20 {
			summary = strings.TrimSpace(summary[:cut])
		} else {
			summary = summary[:120]
		}
	}
	return summary, description
}

func applyTagDescriptions(doc map[string]any, serviceDesc map[string]string) {
	tags, ok := doc["tags"].([]any)
	if !ok {
		return
	}
	for _, rawTag := range tags {
		tag, ok := rawTag.(map[string]any)
		if !ok {
			continue
		}
		name, _ := tag["name"].(string)
		if desc := strings.TrimSpace(serviceDesc[name]); desc != "" {
			tag["description"] = desc
		}
	}
}

func applyOperationAndParamDocs(doc map[string]any, fds *descriptorpb.FileDescriptorSet, idx protoCommentIndex) {
	opReqMsgs := collectOperationRequestMessages(fds)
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
			key := strings.ToUpper(method) + " " + routePath
			if mdoc, found := idx.methodDocs[key]; found {
				if mdoc.summary != "" {
					op["summary"] = mdoc.summary
				}
				if mdoc.description != "" {
					op["description"] = mdoc.description
				}
			} else if rawDesc, ok := op["description"].(string); ok && isSectionBannerComment(strings.TrimSpace(rawDesc)) {
				delete(op, "description")
			}
			reqMsgName := opReqMsgs[key]
			if fieldDocs := idx.fieldDocs[reqMsgName]; len(fieldDocs) > 0 {
				applyParamDescriptions(op, fieldDocs)
			}
		}
	}
}

func applyParamDescriptions(op map[string]any, fieldDocs map[string]string) {
	params, ok := op["parameters"].([]any)
	if !ok {
		return
	}
	for _, rawParam := range params {
		p, ok := rawParam.(map[string]any)
		if !ok {
			continue
		}
		name, _ := p["name"].(string)
		if desc := strings.TrimSpace(fieldDocs[name]); desc != "" {
			p["description"] = desc
		}
	}
}

func applySchemaPropertyDocs(schemas map[string]any, fieldDocs map[string]map[string]string) {
	for msgName, fMap := range fieldDocs {
		schema, ok := schemas[msgName].(map[string]any)
		if !ok {
			continue
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			continue
		}
		for fieldName, desc := range fMap {
			if strings.TrimSpace(desc) == "" {
				continue
			}
			prop, ok := props[fieldName].(map[string]any)
			if !ok {
				continue
			}
			// OpenAPI 3.0 forbids sibling description directly alongside $ref
			// without wrapping; only attach when $ref is not the sole key.
			if _, hasRef := prop["$ref"]; !hasRef {
				prop["description"] = desc
			}
		}
	}
}

func ensureSecuritySchemes(doc map[string]any) {
	components, ok := doc["components"].(map[string]any)
	if !ok {
		components = make(map[string]any)
		doc["components"] = components
	}
	components["securitySchemes"] = map[string]any{
		"BearerAuth": map[string]any{
			"type":        "http",
			"scheme":      "bearer",
			"description": "Control-plane Bearer token: local daemon api.token (local_admin), paired device ello_dev_* token (ui_client or execution_node), or loopback-only single-run ert_* token (agent_run).",
		},
	}
}
