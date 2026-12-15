// Command idlgen drives three-way code generation from top-level idl/:
//  1. CloudWeGo hz model + DI descriptor reflection -> server/biz/{model,router}
//  2. protoc-gen-openapi (idl/public/*.proto ONLY) -> server/docs/poc-openapi.json
//  3. Protobuf descriptor reflection -> cli/internal/api/client_gen.go (pure stdlib)
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"gopkg.in/yaml.v3"
)

const (
	extFieldQuery  = 50102
	extFieldHeader = 50103
	extFieldBody   = 50105
	extFieldPath   = 50106

	extMethodGet    = 50201
	extMethodPost   = 50202
	extMethodPut    = 50203
	extMethodDelete = 50204
	extMethodPatch  = 50205
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "idlgen error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}
	serverDir := filepath.Join(repoRoot, "server")
	idlDir := filepath.Join(repoRoot, "idl")
	thirdPartyDir := filepath.Join(idlDir, "third_party")

	publicProtos, err := globProtos(filepath.Join(idlDir, "public"))
	if err != nil {
		return err
	}
	internalProtos, err := globProtos(filepath.Join(idlDir, "internal"))
	if err != nil {
		return err
	}
	serviceProtos := make([]string, 0, len(publicProtos)+len(internalProtos))
	for _, p := range append(append([]string{}, publicProtos...), internalProtos...) {
		if filepath.Base(p) == "base.proto" {
			continue
		}
		serviceProtos = append(serviceProtos, p)
	}

	if err := runHzModels(serverDir, idlDir, thirdPartyDir, serviceProtos); err != nil {
		return err
	}
	if err := generateDIRouters(serverDir, idlDir, thirdPartyDir, serviceProtos); err != nil {
		return err
	}
	if err := generatePublicOpenAPI(repoRoot, idlDir, thirdPartyDir, publicProtos); err != nil {
		return err
	}
	allProtos := append(append([]string{}, publicProtos...), internalProtos...)
	if err := generateCLIClient(repoRoot, idlDir, thirdPartyDir, allProtos); err != nil {
		return err
	}
	fmt.Println("idlgen completed successfully (server/biz, server/docs/poc-openapi.json, cli/internal/api/client_gen.go)")
	return nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate repository root containing go.work")
		}
		dir = parent
	}
}

func globProtos(dir string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.proto"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		return nil, fmt.Errorf("no .proto files found in %s", dir)
	}
	return matches, nil
}

func runHzModels(serverDir, idlDir, thirdPartyDir string, serviceProtos []string) error {
	relIDLDir, err := filepath.Rel(serverDir, idlDir)
	if err != nil {
		return err
	}
	relThirdParty, err := filepath.Rel(serverDir, thirdPartyDir)
	if err != nil {
		return err
	}
	for _, protoPath := range serviceProtos {
		relIDL, err := filepath.Rel(serverDir, protoPath)
		if err != nil {
			return err
		}
		if err := runHzModel(serverDir, filepath.ToSlash(relIDL), relIDLDir, relThirdParty); err != nil {
			return err
		}
	}
	return nil
}

func generatePublicOpenAPI(repoRoot, idlDir, thirdPartyDir string, publicProtos []string) error {
	tmpDir, err := os.MkdirTemp("", "ello-openapi-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	args := []string{
		"-I", idlDir,
		"-I", thirdPartyDir,
		"--openapi_out=naming=proto,default_response=false:" + tmpDir,
	}
	for _, p := range publicProtos {
		rel, err := filepath.Rel(idlDir, p)
		if err != nil {
			return err
		}
		args = append(args, filepath.ToSlash(rel))
	}
	cmd := exec.Command("protoc", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("protoc --openapi_out failed: %w\n%s", err, string(out))
	}

	rawYAML, err := os.ReadFile(filepath.Join(tmpDir, "openapi.yaml"))
	if err != nil {
		return fmt.Errorf("read generated openapi.yaml: %w", err)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
		return fmt.Errorf("parse generated openapi.yaml: %w", err)
	}
	publicFDS, err := loadFileDescriptorSet(idlDir, thirdPartyDir, publicProtos)
	if err != nil {
		return err
	}
	stripNonBodyFieldsFromOpenAPISchemas(doc, publicFDS)
	if err := validatePublicOpenAPIDoc(doc); err != nil {
		return err
	}

	// Ensure deterministic info metadata for PoC OpenAPI.
	doc["info"] = map[string]any{
		"title":   "Ello Control-Plane PoC OpenAPI (Generated from idl/public)",
		"version": "0.1.0-m0",
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}

	outPath := filepath.Join(repoRoot, "server", "docs", "poc-openapi.json")
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, buf.Bytes(), 0o644)
}

func validatePublicOpenAPIDoc(doc map[string]any) error {
	paths, ok := doc["paths"].(map[string]any)
	if !ok || len(paths) == 0 {
		return errors.New("generated poc-openapi.json contains no paths")
	}
	for p := range paths {
		if strings.Contains(p, "/internal/") {
			return fmt.Errorf("internal route leaked into public poc-openapi.json: %s", p)
		}
	}
	return nil
}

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
	GoName    string
	JSONName  string
	ParamName string
	GoType    string
	IsInt     bool
	IsBool    bool
	IsNonBody bool
}

type cliMessage struct {
	GoName string
	Fields []cliField
}

func loadFileDescriptorSet(idlDir, thirdPartyDir string, protos []string) (*descriptorpb.FileDescriptorSet, error) {
	tmpFile, err := os.CreateTemp("", "ello-fds-*.pb")
	if err != nil {
		return nil, err
	}
	fdsPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() {
		_ = os.Remove(fdsPath)
	}()

	args := []string{
		"-I", idlDir,
		"-I", thirdPartyDir,
		"--include_imports",
		"--descriptor_set_out=" + fdsPath,
	}
	for _, p := range protos {
		rel, err := filepath.Rel(idlDir, p)
		if err != nil {
			return nil, err
		}
		args = append(args, filepath.ToSlash(rel))
	}
	cmd := exec.Command("protoc", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("protoc descriptor_set_out failed: %w\n%s", err, string(out))
	}

	raw, err := os.ReadFile(fdsPath)
	if err != nil {
		return nil, err
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &fds); err != nil {
		return nil, err
	}
	return &fds, nil
}

func isNonBodyField(opts *descriptorpb.FieldOptions) bool {
	return readStringExt(opts, extFieldPath) != "" ||
		readStringExt(opts, extFieldQuery) != "" ||
		readStringExt(opts, extFieldHeader) != ""
}

func collectNonBodyFieldsByMessage(fds *descriptorpb.FileDescriptorSet) map[string]map[string]struct{} {
	result := make(map[string]map[string]struct{})
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") {
			continue
		}
		for _, m := range f.GetMessageType() {
			for _, fld := range m.GetField() {
				if !isNonBodyField(fld.GetOptions()) {
					continue
				}
				if result[m.GetName()] == nil {
					result[m.GetName()] = make(map[string]struct{})
				}
				result[m.GetName()][fld.GetName()] = struct{}{}
			}
		}
	}
	return result
}

func stripNonBodyFieldsFromOpenAPISchemas(doc map[string]any, fds *descriptorpb.FileDescriptorSet) {
	components, ok := doc["components"].(map[string]any)
	if !ok {
		return
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		return
	}
	for msgName, nonBody := range collectNonBodyFieldsByMessage(fds) {
		schema, ok := schemas[msgName].(map[string]any)
		if !ok {
			continue
		}
		stripFieldsFromSchema(schema, nonBody)
	}
}

func stripFieldsFromSchema(schema map[string]any, nonBody map[string]struct{}) {
	if props, ok := schema["properties"].(map[string]any); ok {
		for fieldName := range nonBody {
			delete(props, fieldName)
		}
	}
	reqList, ok := schema["required"].([]any)
	if !ok {
		return
	}
	filtered := make([]any, 0, len(reqList))
	for _, item := range reqList {
		if name, isStr := item.(string); isStr {
			if _, drop := nonBody[name]; drop {
				continue
			}
		}
		filtered = append(filtered, item)
	}
	if len(filtered) == 0 {
		delete(schema, "required")
	} else {
		schema["required"] = filtered
	}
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
	methods := collectElloMethods(fds, msgByFullName)
	return messages, methods, nil
}

func collectElloMessages(fds *descriptorpb.FileDescriptorSet) (map[string]*descriptorpb.DescriptorProto, []cliMessage) {
	msgByFullName := make(map[string]*descriptorpb.DescriptorProto)
	for _, f := range fds.GetFile() {
		pkg := f.GetPackage()
		if !strings.HasPrefix(pkg, "ello.") {
			continue
		}
		for _, m := range f.GetMessageType() {
			indexDescriptorTree("."+pkg, m, msgByFullName)
		}
	}

	var messages []cliMessage
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") {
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
		if !strings.HasPrefix(f.GetPackage(), "ello.") {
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
	goType, isInt, isBool := protoToGoType(f, msgByFullName)
	return cliField{
		GoName:    goName,
		JSONName:  f.GetName(),
		GoType:    goType,
		IsInt:     isInt,
		IsBool:    isBool,
		IsNonBody: isNonBodyField(f.GetOptions()),
	}
}

func protoToGoType(f *descriptorpb.FieldDescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) (string, bool, bool) {
	isRepeated := f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	var base string
	var isInt, isBool bool
	switch f.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		base = "string"
	case descriptorpb.FieldDescriptorProto_TYPE_INT32, descriptorpb.FieldDescriptorProto_TYPE_SINT32:
		base = "int32"
		isInt = true
	case descriptorpb.FieldDescriptorProto_TYPE_INT64, descriptorpb.FieldDescriptorProto_TYPE_SINT64:
		base = "int64"
		isInt = true
	case descriptorpb.FieldDescriptorProto_TYPE_DOUBLE:
		base = "float64"
	case descriptorpb.FieldDescriptorProto_TYPE_FLOAT:
		base = "float32"
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		base = "bool"
		isBool = true
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE:
		if f.GetTypeName() == ".google.protobuf.Struct" {
			if isRepeated {
				return "[]map[string]any", false, false
			}
			return "map[string]any", false, false
		}
		if f.GetTypeName() == ".google.protobuf.Value" {
			if isRepeated {
				return "[]any", false, false
			}
			return "any", false, false
		}
		if desc := msgByFullName[f.GetTypeName()]; desc != nil && desc.GetOptions().GetMapEntry() {
			return mapEntryGoType(desc, msgByFullName), false, false
		}
		tn := shortTypeName(f.GetTypeName())
		if isRepeated {
			return "[]" + tn, false, false
		}
		return "*" + tn, false, false
	default:
		base = "string"
	}
	if isRepeated {
		return "[]" + base, false, false
	}
	return base, isInt, isBool
}

func mapEntryGoType(desc *descriptorpb.DescriptorProto, msgByFullName map[string]*descriptorpb.DescriptorProto) string {
	keyType := "string"
	valType := "string"
	for _, f := range desc.GetField() {
		switch f.GetNumber() {
		case 1:
			keyType, _, _ = protoToGoType(f, msgByFullName)
		case 2:
			valType, _, _ = protoToGoType(f, msgByFullName)
		}
	}
	return "map[" + keyType + "]" + valType
}

func extractMethodRoute(opts *descriptorpb.MethodOptions) (string, string, bool) {
	if opts == nil {
		return "", "", false
	}
	checks := []struct {
		num    uint64
		method string
	}{
		{extMethodGet, "GET"},
		{extMethodPost, "POST"},
		{extMethodPut, "PUT"},
		{extMethodDelete, "DELETE"},
		{extMethodPatch, "PATCH"},
	}
	for _, c := range checks {
		if v := readStringExt(opts, c.num); v != "" {
			return c.method, v, true
		}
	}
	return "", "", false
}

// readStringExt decodes a proto2 length-delimited string extension from unknown
// fields without importing generated api.pb.go.
func readStringExt(msg proto.Message, fieldNum uint64) string {
	if msg == nil {
		return ""
	}
	raw := msg.ProtoReflect().GetUnknown()
	for len(raw) > 0 {
		num, wireType, rest, ok := consumeFieldHeader(raw)
		if !ok {
			return ""
		}
		val, next, ok := consumeFieldValue(wireType, rest)
		if !ok {
			return ""
		}
		if wireType == 2 && num == fieldNum {
			return string(val)
		}
		raw = next
	}
	return ""
}

func consumeFieldHeader(raw []byte) (uint64, uint64, []byte, bool) {
	tag, n := consumeVarint(raw)
	if n <= 0 {
		return 0, 0, nil, false
	}
	return tag >> 3, tag & 7, raw[n:], true
}

func consumeFieldValue(wireType uint64, raw []byte) ([]byte, []byte, bool) {
	switch wireType {
	case 0:
		_, m := consumeVarint(raw)
		if m <= 0 {
			return nil, nil, false
		}
		return nil, raw[m:], true
	case 1:
		if len(raw) < 8 {
			return nil, nil, false
		}
		return nil, raw[8:], true
	case 2:
		l, m := consumeVarint(raw)
		if m <= 0 || int(l) > len(raw[m:]) {
			return nil, nil, false
		}
		return raw[m : m+int(l)], raw[m+int(l):], true
	case 5:
		if len(raw) < 4 {
			return nil, nil, false
		}
		return nil, raw[4:], true
	default:
		return nil, nil, false
	}
}

func consumeVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func shortTypeName(full string) string {
	parts := strings.Split(full, ".")
	return parts[len(parts)-1]
}

func camelCase(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}

func renderCLIClientGo(messages []cliMessage, methods []cliMethod) ([]byte, error) {
	var b strings.Builder
	writeCLIHeader(&b)
	for _, msg := range messages {
		writeCLIMessage(&b, msg)
	}
	b.WriteString("// Client invokes Ello public and internal HTTP/UDS endpoints using pure stdlib.\n")
	b.WriteString("type Client struct {\n\ttr *transport.Client\n}\n\n")
	b.WriteString("// NewClient creates a typed API Client backed by tr.\n")
	b.WriteString("func NewClient(tr *transport.Client) *Client {\n\treturn &Client{tr: tr}\n}\n\n")
	writeCLIPathParamHelper(&b)
	for _, m := range methods {
		writeCLIMethod(&b, m)
	}
	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return nil, fmt.Errorf("gofmt generated client_gen.go: %w\n%s", err, b.String())
	}
	return formatted, nil
}

func writeCLIHeader(b *strings.Builder) {
	b.WriteString("// Code generated by server/cmd/idlgen from top-level idl/. DO NOT EDIT.\n\n")
	b.WriteString("package api\n\n")
	b.WriteString("import (\n")
	b.WriteString("\t\"context\"\n")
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
		if f.IsNonBody {
			fmt.Fprintf(b, "\t%s %s `json:\"-\"`\n", f.GoName, f.GoType)
			continue
		}
		fmt.Fprintf(b, "\t%s %s `json:\"%s,omitempty\"`\n", f.GoName, f.GoType, f.JSONName)
	}
	b.WriteString("}\n\n")
}

func writeCLIMethod(b *strings.Builder, m cliMethod) {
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
	if qf.IsInt {
		fmt.Fprintf(b, "\t\tif req.%s != 0 {\n\t\t\tquery.Set(%q, strconv.FormatInt(int64(req.%s), 10))\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
		return
	}
	if qf.IsBool {
		fmt.Fprintf(b, "\t\tif req.%s {\n\t\t\tquery.Set(%q, \"true\")\n\t\t}\n", qf.GoName, qf.ParamName)
		return
	}
	fmt.Fprintf(b, "\t\tif req.%s != \"\" {\n\t\t\tquery.Set(%q, req.%s)\n\t\t}\n", qf.GoName, qf.ParamName, qf.GoName)
}
