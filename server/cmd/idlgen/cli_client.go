package main

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

type cliMethod struct {
	Name       string
	HTTPMethod string
	Path       string
	ReqType    string
	RespType   string
	PathFields []cliField
	QueryField []cliField
	HasBody    bool
}

type cliField struct {
	GoName          string
	JSONName        string
	JSONTag         string
	ParamName       string
	GoType          string
	IsInt           bool
	IsFloat         bool
	IsBool          bool
	IsOptional      bool
	IsNonBody       bool
	NeedsEmptySlice bool
}

type cliMessage struct {
	GoName string
	Fields []cliField
}

func generateCLIClient(repoRoot, idlDir, thirdPartyDir string, protos []string) error {
	fds, err := loadFileDescriptorSet(idlDir, thirdPartyDir, protos)
	if err != nil {
		return err
	}

	messages, methods, err := extractCLISchema(fds)
	if err != nil {
		return err
	}

	src, err := renderCLIClientGo(messages, methods)
	if err != nil {
		return err
	}
	outPath := filepath.Join(repoRoot, "cli", "internal", "api", "client_gen.go")
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, src, 0o644)
}

func extractCLISchema(fds *descriptorpb.FileDescriptorSet) ([]cliMessage, []cliMethod, error) {
	msgByFullName, messages := collectElloMessages(fds)
	seenMsgs := make(map[string]struct{}, len(messages))
	for _, msg := range messages {
		if _, dup := seenMsgs[msg.GoName]; dup {
			return nil, nil, fmt.Errorf("duplicate CLI DTO message name %q across idl/*.proto", msg.GoName)
		}
		seenMsgs[msg.GoName] = struct{}{}
	}
	methods := collectElloMethods(fds, msgByFullName)
	seenMethods := make(map[string]struct{}, len(methods))
	for _, m := range methods {
		if _, dup := seenMethods[m.Name]; dup {
			return nil, nil, fmt.Errorf("duplicate CLI method name %q across idl/*.proto", m.Name)
		}
		seenMethods[m.Name] = struct{}{}
	}
	return messages, methods, nil
}

func collectElloMessages(fds *descriptorpb.FileDescriptorSet) (map[string]*descriptorpb.DescriptorProto, []cliMessage) {
	msgByFullName := make(map[string]*descriptorpb.DescriptorProto)
	for _, f := range fds.GetFile() {
		pkg := f.GetPackage()
		if !strings.HasPrefix(pkg, "ello.") || isOptionOnlyProto(f) {
			continue
		}
		for _, m := range f.GetMessageType() {
			indexDescriptorTree("."+pkg, m, msgByFullName)
		}
	}

	var messages []cliMessage
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") || isOptionOnlyProto(f) {
			continue
		}
		for _, m := range f.GetMessageType() {
			messages = append(messages, buildCLIMessage(m, msgByFullName))
		}
	}
	sort.Slice(messages, func(i, j int) bool { return messages[i].GoName < messages[j].GoName })
	return msgByFullName, messages
}

func indexDescriptorTree(prefix string, m *descriptorpb.DescriptorProto, dst map[string]*descriptorpb.DescriptorProto) {
	fullName := prefix + "." + m.GetName()
	dst[fullName] = m
	for _, nested := range m.GetNestedType() {
		indexDescriptorTree(fullName, nested, dst)
	}
}

func collectElloMethods(fds *descriptorpb.FileDescriptorSet, msgByFullName map[string]*descriptorpb.DescriptorProto) []cliMethod {
	var methods []cliMethod
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") || isOptionOnlyProto(f) {
			continue
		}
		for _, svc := range f.GetService() {
			for _, m := range svc.GetMethod() {
				if cm, ok := buildCLIMethod(m, msgByFullName); ok {
					methods = append(methods, cm)
				}
			}
		}
	}
	sort.Slice(methods, func(i, j int) bool { return methods[i].Name < methods[j].Name })
	return methods
}

func buildCLIMethod(m *descriptorpb.MethodDescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) (cliMethod, bool) {
	httpMethod, routePath, ok := extractMethodRoute(m.GetOptions())
	if !ok {
		return cliMethod{}, false
	}
	cm := cliMethod{
		Name:       m.GetName(),
		HTTPMethod: httpMethod,
		Path:       routePath,
		ReqType:    shortTypeName(m.GetInputType()),
		RespType:   shortTypeName(m.GetOutputType()),
	}
	reqDesc := msgByFullName[m.GetInputType()]
	if reqDesc == nil {
		return cm, true
	}
	for _, fld := range reqDesc.GetField() {
		classifyMethodField(&cm, fld, msgByFullName)
	}
	return cm, true
}

func classifyMethodField(cm *cliMethod, fld *descriptorpb.FieldDescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) {
	cf := toCLIField(fld, msgByFullName)
	if pathTag := readStringExt(fld.GetOptions(), extFieldPath); pathTag != "" {
		cf.ParamName = pathTag
		cm.PathFields = append(cm.PathFields, cf)
		return
	}
	if queryTag := readStringExt(fld.GetOptions(), extFieldQuery); queryTag != "" {
		cf.ParamName = queryTag
		cm.QueryField = append(cm.QueryField, cf)
		return
	}
	if readStringExt(fld.GetOptions(), extFieldBody) != "" {
		cm.HasBody = true
	}
}

func buildCLIMessage(m *descriptorpb.DescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) cliMessage {
	fields := make([]cliField, 0, len(m.GetField()))
	for _, f := range m.GetField() {
		fields = append(fields, toCLIField(f, msgByFullName))
	}
	return cliMessage{
		GoName: m.GetName(),
		Fields: fields,
	}
}

func toCLIField(f *descriptorpb.FieldDescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) cliField {
	goName := camelCase(f.GetName())
	goType, isInt, isFloat, isBool, isScalar := protoToGoType(f, msgByFullName)
	isOptional := f.GetProto3Optional() && isScalar
	if isOptional {
		goType = "*" + goType
	}
	nonBody := isNonBodyField(f.GetOptions())
	jsonTag := resolveCLIJSONTag(f, nonBody)
	needsEmptySlice := !nonBody &&
		f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED &&
		strings.HasPrefix(goType, "[]") &&
		!strings.Contains(jsonTag, ",omitempty")
	return cliField{
		GoName:          goName,
		JSONName:        f.GetName(),
		JSONTag:         jsonTag,
		GoType:          goType,
		IsInt:           isInt,
		IsFloat:         isFloat,
		IsBool:          isBool,
		IsOptional:      isOptional,
		IsNonBody:       nonBody,
		NeedsEmptySlice: needsEmptySlice,
	}
}

// resolveCLIJSONTag respects explicit proto [(api.go_tag) = 'json:"..."']
// directives and proto3 optional semantics so required response slices and
// zero-valued counts/booleans retain their JSON keys when re-serialized by the CLI.
func resolveCLIJSONTag(f *descriptorpb.FieldDescriptorProto, nonBody bool) string {
	if nonBody {
		return "-"
	}
	if !f.GetProto3Optional() {
		if explicit, ok := extractJSONTagFromGoTag(readStringExt(f.GetOptions(), extFieldGoTag)); ok {
			return explicit
		}
	}
	return f.GetName() + ",omitempty"
}

func extractJSONTagFromGoTag(rawGoTag string) (string, bool) {
	const prefix = `json:"`
	idx := strings.Index(rawGoTag, prefix)
	if idx < 0 {
		return "", false
	}
	rest := rawGoTag[idx+len(prefix):]
	end := strings.IndexByte(rest, '"')
	if end <= 0 {
		return "", false
	}
	return rest[:end], true
}

func protoToGoType(f *descriptorpb.FieldDescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) (goType string, isInt, isFloat, isBool, isScalar bool) {
	isRepeated := f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	var base string
	switch f.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		base = "string"
		isScalar = !isRepeated
	case descriptorpb.FieldDescriptorProto_TYPE_INT32, descriptorpb.FieldDescriptorProto_TYPE_SINT32:
		base = "int32"
		isInt = true
		isScalar = !isRepeated
	case descriptorpb.FieldDescriptorProto_TYPE_INT64, descriptorpb.FieldDescriptorProto_TYPE_SINT64:
		base = "int64"
		isInt = true
		isScalar = !isRepeated
	case descriptorpb.FieldDescriptorProto_TYPE_DOUBLE:
		base = "float64"
		isFloat = true
		isScalar = !isRepeated
	case descriptorpb.FieldDescriptorProto_TYPE_FLOAT:
		base = "float32"
		isFloat = true
		isScalar = !isRepeated
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		base = "bool"
		isBool = true
		isScalar = !isRepeated
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE:
		if f.GetTypeName() == ".google.protobuf.Struct" {
			if isRepeated {
				return "[]json.RawMessage", false, false, false, false
			}
			return "json.RawMessage", false, false, false, false
		}
		if f.GetTypeName() == ".google.protobuf.Value" {
			if isRepeated {
				return "[]any", false, false, false, false
			}
			return "any", false, false, false, false
		}
		if desc := msgByFullName[f.GetTypeName()]; desc != nil && desc.GetOptions().GetMapEntry() {
			return mapEntryGoType(desc, msgByFullName), false, false, false, false
		}
		tn := shortTypeName(f.GetTypeName())
		if isRepeated {
			return "[]" + tn, false, false, false, false
		}
		return "*" + tn, false, false, false, false
	default:
		base = "string"
		isScalar = !isRepeated
	}
	if isRepeated {
		return "[]" + base, false, false, false, false
	}
	return base, isInt, isFloat, isBool, isScalar
}

func mapEntryGoType(desc *descriptorpb.DescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) string {
	keyType := "string"
	valType := "string"
	for _, f := range desc.GetField() {
		switch f.GetNumber() {
		case 1:
			keyType, _, _, _, _ = protoToGoType(f, msgByFullName)
		case 2:
			valType, _, _, _, _ = protoToGoType(f, msgByFullName)
		}
	}
	return "map[" + keyType + "]" + valType
}

func renderCLIClientGo(messages []cliMessage, methods []cliMethod) ([]byte, error) {
	respTypes := make(map[string]struct{}, len(methods))
	for _, m := range methods {
		respTypes[m.RespType] = struct{}{}
	}
	sliceInitTypes := make(map[string]struct{}, len(messages))
	for _, msg := range messages {
		if _, isResp := respTypes[msg.GoName]; !isResp {
			continue
		}
		if messageNeedsEmptySliceInit(msg) {
			sliceInitTypes[msg.GoName] = struct{}{}
		}
	}

	var b strings.Builder
	writeCLIHeader(&b, messagesUseRawMessage(messages))
	for _, msg := range messages {
		writeCLIMessage(&b, msg)
		if _, needs := sliceInitTypes[msg.GoName]; needs {
			writeCLIEnsureSlicesMethod(&b, msg)
		}
	}
	b.WriteString("// Client invokes Ello public and internal HTTP/UDS endpoints using pure stdlib.\n")
	b.WriteString("type Client struct {\n\ttr *transport.Client\n}\n\n")
	b.WriteString("// NewClient creates a typed API Client backed by tr.\n")
	b.WriteString("func NewClient(tr *transport.Client) *Client {\n\treturn &Client{tr: tr}\n}\n\n")
	writeCLIPathParamHelper(&b)
	for _, m := range methods {
		_, initSlices := sliceInitTypes[m.RespType]
		writeCLIMethod(&b, m, initSlices)
	}
	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return nil, fmt.Errorf("gofmt generated client_gen.go: %w\n%s", err, b.String())
	}
	return formatted, nil
}

func messageNeedsEmptySliceInit(msg cliMessage) bool {
	for _, f := range msg.Fields {
		if f.NeedsEmptySlice {
			return true
		}
	}
	return false
}

func writeCLIEnsureSlicesMethod(b *strings.Builder, msg cliMessage) {
	fmt.Fprintf(b, "func (m *%s) ensureNonNilSlices() {\n", msg.GoName)
	for _, f := range msg.Fields {
		if !f.NeedsEmptySlice {
			continue
		}
		fmt.Fprintf(b, "\tif m.%s == nil {\n\t\tm.%s = %s{}\n\t}\n", f.GoName, f.GoName, f.GoType)
	}
	b.WriteString("}\n\n")
}

func messagesUseRawMessage(messages []cliMessage) bool {
	for _, msg := range messages {
		for _, f := range msg.Fields {
			if strings.Contains(f.GoType, "json.RawMessage") {
				return true
			}
		}
	}
	return false
}

func writeCLIHeader(b *strings.Builder, needsJSON bool) {
	b.WriteString("// Code generated by server/cmd/idlgen from top-level idl/. DO NOT EDIT.\n\n")
	b.WriteString("package api\n\n")
	b.WriteString("import (\n")
	b.WriteString("\t\"context\"\n")
	if needsJSON {
		b.WriteString("\t\"encoding/json\"\n")
	}
	b.WriteString("\t\"fmt\"\n")
	b.WriteString("\t\"net/url\"\n")
	b.WriteString("\t\"strconv\"\n")
	b.WriteString("\t\"strings\"\n\n")
	b.WriteString("\t\"github.com/LunaY77/ello/cli/internal/transport\"\n")
	b.WriteString(")\n\n")
}

func writeCLIMessage(b *strings.Builder, msg cliMessage) {
	fmt.Fprintf(b, "// %s is an IDL-generated DTO for the Ello CLI.\n", msg.GoName)
	fmt.Fprintf(b, "type %s struct {\n", msg.GoName)
	for _, f := range msg.Fields {
		fmt.Fprintf(b, "\t%s %s `json:\"%s\"`\n", f.GoName, f.GoType, f.JSONTag)
	}
	b.WriteString("}\n\n")
}

func writeCLIMethod(b *strings.Builder, m cliMethod, initSlices bool) {
	fmt.Fprintf(b, "// %s calls %s %s.\n", m.Name, m.HTTPMethod, m.Path)
	fmt.Fprintf(b, "func (c *Client) %s(ctx context.Context, req *%s) (*%s, error) {\n", m.Name, m.ReqType, m.RespType)
	fmt.Fprintf(b, "\troutePath := %q\n", m.Path)
	b.WriteString("\tvar query url.Values\n")
	writeCLIMethodParams(b, m)
	if m.HasBody {
		b.WriteString("\tvar body any\n\tif req != nil {\n\t\tbody = req\n\t}\n")
	} else {
		b.WriteString("\tvar body any\n")
	}
	fmt.Fprintf(b, "\tvar resp %s\n", m.RespType)
	fmt.Fprintf(b, "\tif err := c.tr.DoJSON(ctx, %q, routePath, query, body, &resp); err != nil {\n", m.HTTPMethod)
	fmt.Fprintf(b, "\t\treturn nil, fmt.Errorf(\"%s: %%w\", err)\n", m.Name)
	b.WriteString("\t}\n")
	if initSlices {
		b.WriteString("\tresp.ensureNonNilSlices()\n")
	}
	b.WriteString("\treturn &resp, nil\n")
	b.WriteString("}\n\n")
}

func writeCLIPathParamHelper(b *strings.Builder) {
	b.WriteString("func encodePathParam(name, value string) (string, error) {\n")
	b.WriteString("\tif value == \"\" {\n")
	b.WriteString("\t\treturn \"\", fmt.Errorf(\"path parameter %q must not be empty\", name)\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif value == \".\" || value == \"..\" {\n")
	b.WriteString("\t\treturn \"\", fmt.Errorf(\"path parameter %q must not be a dot traversal segment\", name)\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif strings.ContainsAny(value, \"/\\\\?#\") {\n")
	b.WriteString("\t\treturn \"\", fmt.Errorf(\"path parameter %q contains forbidden separator or URL characters\", name)\n")
	b.WriteString("\t}\n")
	b.WriteString("\tfor i := 0; i < len(value); i++ {\n")
	b.WriteString("\t\tif value[i] < 0x20 || value[i] == 0x7f {\n")
	b.WriteString("\t\t\treturn \"\", fmt.Errorf(\"path parameter %q contains control characters\", name)\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn url.PathEscape(value), nil\n")
	b.WriteString("}\n\n")
}

func writeCLIMethodParams(b *strings.Builder, m cliMethod) {
	if len(m.PathFields) > 0 {
		fmt.Fprintf(b, "\tif req == nil {\n\t\treturn nil, fmt.Errorf(\"%s: request with required path parameters is nil\")\n\t}\n", m.Name)
		for _, pf := range m.PathFields {
			fmt.Fprintf(b, "\tencoded%s, err := encodePathParam(%q, req.%s)\n", pf.GoName, pf.ParamName, pf.GoName)
			fmt.Fprintf(b, "\tif err != nil {\n\t\treturn nil, fmt.Errorf(\"%s: %%w\", err)\n\t}\n", m.Name)
			fmt.Fprintf(b, "\troutePath = strings.ReplaceAll(routePath, \":%s\", encoded%s)\n", pf.ParamName, pf.GoName)
			fmt.Fprintf(b, "\troutePath = strings.ReplaceAll(routePath, \"{%s}\", encoded%s)\n", pf.ParamName, pf.GoName)
		}
	}
	if len(m.QueryField) > 0 {
		b.WriteString("\tif req != nil {\n")
		b.WriteString("\t\tquery = make(url.Values)\n")
		for _, qf := range m.QueryField {
			writeCLIQueryParam(b, qf)
		}
		b.WriteString("\t}\n")
	}
}

func writeCLIQueryParam(b *strings.Builder, qf cliField) {
	if qf.IsOptional {
		switch {
		case qf.IsInt:
			fmt.Fprintf(b, "\t\tif req.%s != nil {\n\t\t\tquery.Set(%q, strconv.FormatInt(int64(*req.%s), 10))\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
		case qf.IsFloat:
			fmt.Fprintf(b, "\t\tif req.%s != nil {\n\t\t\tquery.Set(%q, strconv.FormatFloat(float64(*req.%s), 'f', -1, 64))\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
		case qf.IsBool:
			fmt.Fprintf(b, "\t\tif req.%s != nil {\n\t\t\tquery.Set(%q, strconv.FormatBool(*req.%s))\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
		default:
			fmt.Fprintf(b, "\t\tif req.%s != nil && *req.%s != \"\" {\n\t\t\tquery.Set(%q, *req.%s)\n\t\t}\n", qf.GoName, qf.GoName, qf.ParamName, qf.GoName)
		}
		return
	}
	if qf.IsInt {
		fmt.Fprintf(b, "\t\tif req.%s != 0 {\n\t\t\tquery.Set(%q, strconv.FormatInt(int64(req.%s), 10))\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
		return
	}
	if qf.IsFloat {
		fmt.Fprintf(b, "\t\tif req.%s != 0 {\n\t\t\tquery.Set(%q, strconv.FormatFloat(float64(req.%s), 'f', -1, 64))\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
		return
	}
	if qf.IsBool {
		fmt.Fprintf(b, "\t\tif req.%s {\n\t\t\tquery.Set(%q, \"true\")\n\t\t}\n", qf.GoName, qf.ParamName)
		return
	}
	fmt.Fprintf(b, "\t\tif req.%s != \"\" {\n\t\t\tquery.Set(%q, req.%s)\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
}
