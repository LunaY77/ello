package main

import (
	"sort"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// postProcessPublicOpenAPI aligns the protoc-gen-openapi output with the real
// Go Hertz JSON wire contract:
//  1. 64-bit integer fields serialize as JSON numbers (integer/int64), not strings.
//  2. google.protobuf.Struct / Value map to open JSON object / any schemas.
//  3. proto3 optional fields and optional query parameters are marked nullable;
//     non-optional fields on response-referenced schemas are marked required.
//  4. Operation 2xx status codes match actual HTTP 201/202/204 handler responses.
//  5. Canonical control-plane error and string/integer enum schemas are attached.
func postProcessPublicOpenAPI(doc map[string]any, fds *descriptorpb.FileDescriptorSet) {
	schemas := ensureSchemasMap(doc)
	if schemas == nil {
		return
	}

	msgIndex := indexProtoMessages(fds)
	fixInt64AndWellKnownSchemas(schemas, msgIndex)
	fixParamTypesAndNullability(doc, fds, msgIndex)

	responseSchemas := collectResponseSchemas(doc, schemas)
	applySchemaNullabilityAndRequired(schemas, msgIndex, responseSchemas)
	applyOptionalRequestBodies(doc, schemas)
	applyOpenAPIEnums(doc, schemas)
	applyResponseStatusCodes(doc)
	applyProtoCommentsToOpenAPI(doc, schemas, fds)
	ensureSecuritySchemes(doc)
	ensureErrorSchemas(doc, schemas)
}

func ensureSchemasMap(doc map[string]any) map[string]any {
	components, ok := doc["components"].(map[string]any)
	if !ok {
		components = make(map[string]any)
		doc["components"] = components
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		schemas = make(map[string]any)
		components["schemas"] = schemas
	}
	return schemas
}

func indexProtoMessages(fds *descriptorpb.FileDescriptorSet) map[string]*descriptorpb.DescriptorProto {
	index := make(map[string]*descriptorpb.DescriptorProto, 256)
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") || isOptionOnlyProto(f) {
			continue
		}
		for _, m := range f.GetMessageType() {
			index[m.GetName()] = m
		}
	}
	return index
}

func isInt64FieldType(t descriptorpb.FieldDescriptorProto_Type) bool {
	switch t {
	case descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return true
	default:
		return false
	}
}

func mapValueField(msg *descriptorpb.DescriptorProto, fld *descriptorpb.FieldDescriptorProto) *descriptorpb.FieldDescriptorProto {
	if fld.GetType() != descriptorpb.FieldDescriptorProto_TYPE_MESSAGE {
		return nil
	}
	typeName := fld.GetTypeName()
	lastDot := strings.LastIndexByte(typeName, '.')
	short := typeName
	if lastDot >= 0 {
		short = typeName[lastDot+1:]
	}
	for _, nested := range msg.GetNestedType() {
		if nested.GetName() == short && nested.GetOptions().GetMapEntry() {
			for _, nf := range nested.GetField() {
				if nf.GetName() == "value" {
					return nf
				}
			}
		}
	}
	return nil
}

func fixInt64AndWellKnownSchemas(schemas map[string]any, msgIndex map[string]*descriptorpb.DescriptorProto) {
	if _, exists := schemas["GoogleProtobufValue"]; exists {
		schemas["GoogleProtobufValue"] = map[string]any{}
	}
	for msgName, msg := range msgIndex {
		schema, ok := schemas[msgName].(map[string]any)
		if !ok {
			continue
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			continue
		}
		for _, fld := range msg.GetField() {
			prop, ok := props[fld.GetName()].(map[string]any)
			if !ok {
				continue
			}
			fixFieldSchemaType(msg, fld, prop)
		}
	}
}

func fixFieldSchemaType(msg *descriptorpb.DescriptorProto, fld *descriptorpb.FieldDescriptorProto, prop map[string]any) {
	if valFld := mapValueField(msg, fld); valFld != nil {
		fixMapValueSchema(valFld, prop)
		return
	}
	if fld.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		items, ok := prop["items"].(map[string]any)
		if !ok {
			return
		}
		applyScalarOrWellKnownType(fld, items)
		return
	}
	applyScalarOrWellKnownType(fld, prop)
}

func fixMapValueSchema(valFld *descriptorpb.FieldDescriptorProto, prop map[string]any) {
	if valFld.GetTypeName() == ".google.protobuf.Value" {
		prop["type"] = "object"
		prop["additionalProperties"] = map[string]any{}
		return
	}
	if valFld.GetTypeName() == ".google.protobuf.Struct" {
		prop["type"] = "object"
		prop["additionalProperties"] = map[string]any{"type": "object", "additionalProperties": true}
		return
	}
	if isInt64FieldType(valFld.GetType()) {
		if ap, ok := prop["additionalProperties"].(map[string]any); ok {
			ap["type"] = "integer"
			ap["format"] = "int64"
		}
	}
}

func applyScalarOrWellKnownType(fld *descriptorpb.FieldDescriptorProto, target map[string]any) {
	if isInt64FieldType(fld.GetType()) {
		target["type"] = "integer"
		target["format"] = "int64"
		return
	}
	switch fld.GetTypeName() {
	case ".google.protobuf.Struct":
		delete(target, "$ref")
		target["type"] = "object"
		target["additionalProperties"] = true
	case ".google.protobuf.Value":
		for k := range target {
			delete(target, k)
		}
	}
}

func fixParamTypesAndNullability(doc map[string]any, fds *descriptorpb.FileDescriptorSet, msgIndex map[string]*descriptorpb.DescriptorProto) {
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
			reqMsg := msgIndex[opReqMsgs[strings.ToUpper(method)+" "+routePath]]
			if reqMsg == nil {
				continue
			}
			applyFieldMetaToParams(op, reqMsg)
		}
	}
}

func collectOperationRequestMessages(fds *descriptorpb.FileDescriptorSet) map[string]string {
	out := make(map[string]string, 256)
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") || isOptionOnlyProto(f) {
			continue
		}
		for _, svc := range f.GetService() {
			for _, m := range svc.GetMethod() {
				httpMethod, httpPath, ok := extractMethodRoute(m.GetOptions())
				if !ok {
					continue
				}
				openAPIPath := hertzPathToOpenAPIPath(httpPath)
				out[strings.ToUpper(httpMethod)+" "+openAPIPath] = shortTypeName(m.GetInputType())
			}
		}
	}
	return out
}

func hertzPathToOpenAPIPath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if strings.HasPrefix(s, ":") && len(s) > 1 {
			segs[i] = "{" + s[1:] + "}"
		}
	}
	return strings.Join(segs, "/")
}

func applyFieldMetaToParams(op map[string]any, reqMsg *descriptorpb.DescriptorProto) {
	params, ok := op["parameters"].([]any)
	if !ok {
		return
	}
	byName := make(map[string]*descriptorpb.FieldDescriptorProto, len(reqMsg.GetField()))
	for _, fld := range reqMsg.GetField() {
		byName[fld.GetName()] = fld
	}
	for _, rawParam := range params {
		p, ok := rawParam.(map[string]any)
		if !ok {
			continue
		}
		name, _ := p["name"].(string)
		fld := byName[name]
		if fld == nil {
			continue
		}
		schema, ok := p["schema"].(map[string]any)
		if !ok {
			continue
		}
		if isInt64FieldType(fld.GetType()) {
			schema["type"] = "integer"
			schema["format"] = "int64"
		}
		if p["in"] == "query" {
			req, _ := p["required"].(bool)
			if !req || fld.GetProto3Optional() {
				schema["nullable"] = true
			}
		}
	}
}

func collectResponseSchemas(doc, schemas map[string]any) map[string]struct{} {
	visited := make(map[string]struct{}, len(schemas))
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return visited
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
			collectSchemaRefsRecursive(op["responses"], schemas, visited)
		}
	}
	return visited
}

func collectSchemaRefsRecursive(node any, schemas map[string]any, visited map[string]struct{}) {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			const prefix = "#/components/schemas/"
			if name, found := strings.CutPrefix(ref, prefix); found {
				if _, seen := visited[name]; !seen {
					visited[name] = struct{}{}
					collectSchemaRefsRecursive(schemas[name], schemas, visited)
				}
			}
		}
		for _, child := range v {
			collectSchemaRefsRecursive(child, schemas, visited)
		}
	case []any:
		for _, item := range v {
			collectSchemaRefsRecursive(item, schemas, visited)
		}
	}
}

func applySchemaNullabilityAndRequired(
	schemas map[string]any,
	msgIndex map[string]*descriptorpb.DescriptorProto,
	responseSchemas map[string]struct{},
) {
	for msgName, msg := range msgIndex {
		schema, ok := schemas[msgName].(map[string]any)
		if !ok {
			continue
		}
		_, isResponse := responseSchemas[msgName]
		applyMessageNullabilityAndRequired(schema, msg, isResponse)
	}
}

func applyMessageNullabilityAndRequired(
	schema map[string]any,
	msg *descriptorpb.DescriptorProto,
	isResponse bool,
) {
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}
	reqFields := make([]string, 0, len(msg.GetField()))
	for _, fld := range msg.GetField() {
		prop, exists := props[fld.GetName()].(map[string]any)
		if !exists {
			continue
		}
		if isFieldRequiredInSchema(fld, prop, isResponse) {
			reqFields = append(reqFields, fld.GetName())
		}
	}
	if len(reqFields) == 0 {
		return
	}
	sort.Strings(reqFields)
	reqAny := make([]any, len(reqFields))
	for i, name := range reqFields {
		reqAny[i] = name
	}
	schema["required"] = reqAny
}

func isFieldRequiredInSchema(fld *descriptorpb.FieldDescriptorProto, prop map[string]any, isResponse bool) bool {
	if fld.GetProto3Optional() {
		markSchemaNullable(prop)
		return false
	}
	if hasOmitEmptyGoTag(fld.GetOptions()) {
		if fld.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE &&
			fld.GetLabel() != descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
			markSchemaNullable(prop)
		}
		return false
	}
	return isResponse
}

func hasOmitEmptyGoTag(opts *descriptorpb.FieldOptions) bool {
	if opts == nil {
		return true
	}
	tag := readStringExt(opts, extFieldGoTag)
	return tag == "" || strings.Contains(tag, ",omitempty")
}
