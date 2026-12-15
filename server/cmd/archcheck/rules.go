// Command archcheck enforces Ello Go architectural invariants and technical-debt
// ratchets using pure Go stdlib AST/source inspection.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	ruleFakeModelAnchor    = "no-fake-model-anchor"
	ruleDIMissingBind      = "di-handler-missing-bind"
	ruleDIPrivateBody      = "di-handler-private-body-struct"
	ruleLegacyHandlerGlue  = "no-legacy-handler-glue"
	ruleHandlerMapAny      = "handler-map-string-any"
	ruleServiceMapAny      = "service-map-string-any"
	ruleMaxFileLines       = "max-file-lines"
	ruleMaxMainLines       = "max-main-lines"
	ruleInternalCodeIDs    = "no-internal-code-ids"
	ruleNoNewDALAdapters   = "no-new-dal-adapters"
	maxProdFileLines       = 500
	maxServerMainFileLines = 120
)

var (
	migratedDIHandlerPkgs = map[string]bool{
		"biz/handler/auth": true,
	}

	legacyGlueNames = map[string]bool{
		"ConfigureDefault":         true,
		"currentHandler":           true,
		"writeJSON":                true,
		"decodeStrictJSON":         true,
		"decodeOptionalStrictJSON": true,
		"parseBoolQuery":           true,
		"parseIntQuery":            true,
		"requireService":           true,
	}

	frozenDALAdapters = map[string]bool{
		"biz/dal/adapters/idempotency_store.go": true,
		"biz/dal/adapters/netguard_adapter.go":  true,
		"biz/dal/adapters/redactor_adapter.go":  true,
		"biz/dal/adapters/run_token_store.go":   true,
		"biz/dal/adapters/runtime_bridges.go":   true,
	}

	internalCodeIDPattern = regexp.MustCompile(
		`\b(M[0-3]-[AB]\d[a-z]?|HTTP-\d{3}|INTERNAL-\d{3}|RT-SSE-[GS]-\d{3}|RT-WS-\d{3}|SEC-\d{3}|ERR-\d{3})\b`,
	)
)

// Finding represents a single rule violation count for a file or package path.
type Finding struct {
	Rule   string
	File   string
	Count  int
	Detail string
}

// Key returns the unique ratchet lookup key (rule + normalized path).
func (f Finding) Key() string {
	return f.Rule + "::" + f.File
}

type scanState struct {
	root        string
	fset        *token.FileSet
	findings    []Finding
	diBindCalls map[string]int
	diPkgSeen   map[string]bool
}

// Scan inspects all non-test, non-generated production Go files under serverRoot.
func Scan(serverRoot string) ([]Finding, error) {
	st := &scanState{
		root:        serverRoot,
		fset:        token.NewFileSet(),
		diBindCalls: make(map[string]int, len(migratedDIHandlerPkgs)),
		diPkgSeen:   make(map[string]bool, len(migratedDIHandlerPkgs)),
	}
	if err := filepath.WalkDir(serverRoot, st.visit); err != nil {
		return nil, err
	}
	st.appendMissingBindFindings()
	slices.SortFunc(st.findings, func(a, b Finding) int {
		if c := strings.Compare(a.Rule, b.Rule); c != 0 {
			return c
		}
		return strings.Compare(a.File, b.File)
	})
	return st.findings, nil
}

func (st *scanState) visit(path string, d fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		return walkErr
	}
	if d.IsDir() {
		if shouldSkipDir(d.Name()) {
			return filepath.SkipDir
		}
		return nil
	}
	if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
		return nil
	}
	rel, err := filepath.Rel(st.root, path)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	if isGeneratedPath(rel) {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", rel, err)
	}
	if hasGeneratedHeader(raw) {
		return nil
	}
	fileAST, err := parser.ParseFile(st.fset, path, raw, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("parse %s: %w", rel, err)
	}
	pkgDir := filepath.ToSlash(filepath.Dir(rel))
	if migratedDIHandlerPkgs[pkgDir] {
		st.diPkgSeen[pkgDir] = true
		st.diBindCalls[pkgDir] += countBindCalls(fileAST)
	}
	st.findings = append(st.findings, scanFile(rel, pkgDir, raw, fileAST)...)
	return nil
}

func (st *scanState) appendMissingBindFindings() {
	for pkgDir := range migratedDIHandlerPkgs {
		if st.diPkgSeen[pkgDir] && st.diBindCalls[pkgDir] == 0 {
			st.findings = append(st.findings, Finding{
				Rule:   ruleDIMissingBind,
				File:   pkgDir,
				Count:  1,
				Detail: "migrated DI handler package must call pack.Bind, pack.BindPatch, or BindAndValidate",
			})
		}
	}
}

func shouldSkipDir(name string) bool {
	return name == ".git" || name == "vendor" || name == "testdata" || name == "node_modules"
}

func scanFile(rel, pkgDir string, raw []byte, f *ast.File) []Finding {
	var out []Finding
	if fnd, ok := checkDALAdapterRule(rel); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkLineLimitRule(rel, raw); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkHandlerRules(rel, pkgDir, f); ok {
		out = append(out, fnd...)
	}
	if fnd, ok := checkLegacyGlueRule(rel, f); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkMapAnyRule(rel, f); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkInternalCodeIDsRule(rel, raw); ok {
		out = append(out, fnd)
	}
	return out
}

func checkDALAdapterRule(rel string) (Finding, bool) {
	if !strings.HasPrefix(rel, "biz/dal/adapters/") {
		return Finding{}, false
	}
	if rel == "biz/dal/adapters/auth_store.go" || !frozenDALAdapters[rel] {
		return Finding{
			Rule:   ruleNoNewDALAdapters,
			File:   rel,
			Count:  1,
			Detail: "biz/dal/adapters/ is frozen; consume biz/dal directly instead",
		}, true
	}
	return Finding{}, false
}

func checkLineLimitRule(rel string, raw []byte) (Finding, bool) {
	lines := countLines(raw)
	if rel == "cmd/ello-server/main.go" && lines > maxServerMainFileLines {
		return Finding{
			Rule:   ruleMaxMainLines,
			File:   rel,
			Count:  lines,
			Detail: fmt.Sprintf("cmd/ello-server/main.go has %d lines (limit %d)", lines, maxServerMainFileLines),
		}, true
	}
	if lines > maxProdFileLines {
		return Finding{
			Rule:   ruleMaxFileLines,
			File:   rel,
			Count:  lines,
			Detail: fmt.Sprintf("production file has %d lines (limit %d)", lines, maxProdFileLines),
		}, true
	}
	return Finding{}, false
}

func checkHandlerRules(rel, pkgDir string, f *ast.File) ([]Finding, bool) {
	var out []Finding
	if strings.HasPrefix(rel, "biz/handler/") {
		if n := countFakeModelAnchors(f); n > 0 {
			out = append(out, Finding{
				Rule:   ruleFakeModelAnchor,
				File:   rel,
				Count:  n,
				Detail: fmt.Sprintf("%d fake var _ *Model anchor(s) in handler", n),
			})
		}
	}
	if migratedDIHandlerPkgs[pkgDir] {
		if n := countPrivateBodyStructs(f); n > 0 {
			out = append(out, Finding{
				Rule:   ruleDIPrivateBody,
				File:   rel,
				Count:  n,
				Detail: fmt.Sprintf("%d private request body struct(s) in migrated DI handler", n),
			})
		}
	}
	return out, len(out) > 0
}

func checkLegacyGlueRule(rel string, f *ast.File) (Finding, bool) {
	if strings.HasPrefix(rel, "biz/pack/") || strings.HasPrefix(rel, "cmd/archcheck/") {
		return Finding{}, false
	}
	if n, names := countLegacyGlueDecls(f); n > 0 {
		return Finding{
			Rule:   ruleLegacyHandlerGlue,
			File:   rel,
			Count:  n,
			Detail: "forbidden legacy glue declaration(s): " + strings.Join(names, ", "),
		}, true
	}
	return Finding{}, false
}

func checkMapAnyRule(rel string, f *ast.File) (Finding, bool) {
	n := countMapStringAny(f)
	if n == 0 {
		return Finding{}, false
	}
	if strings.HasPrefix(rel, "biz/handler/") {
		return Finding{
			Rule:   ruleHandlerMapAny,
			File:   rel,
			Count:  n,
			Detail: fmt.Sprintf("%d map[string]any usage(s) in handler", n),
		}, true
	}
	if strings.HasPrefix(rel, "biz/service/") {
		return Finding{
			Rule:   ruleServiceMapAny,
			File:   rel,
			Count:  n,
			Detail: fmt.Sprintf("%d map[string]any usage(s) in service", n),
		}, true
	}
	return Finding{}, false
}

func checkInternalCodeIDsRule(rel string, raw []byte) (Finding, bool) {
	if strings.HasPrefix(rel, "cmd/archcheck/") || strings.HasPrefix(rel, "cmd/paritycheck/") {
		return Finding{}, false
	}
	if matches := internalCodeIDPattern.FindAll(raw, -1); len(matches) > 0 {
		return Finding{
			Rule:   ruleInternalCodeIDs,
			File:   rel,
			Count:  len(matches),
			Detail: fmt.Sprintf("%d internal tracking code reference(s) in production source/comments", len(matches)),
		}, true
	}
	return Finding{}, false
}

func isGeneratedPath(rel string) bool {
	return strings.HasPrefix(rel, "biz/model/") ||
		strings.HasPrefix(rel, "biz/dal/query/") ||
		strings.HasSuffix(rel, "_gen.go") ||
		strings.HasSuffix(rel, ".pb.go")
}

func hasGeneratedHeader(raw []byte) bool {
	head := raw
	if len(head) > 512 {
		head = head[:512]
	}
	return bytes.Contains(head, []byte("Code generated")) && bytes.Contains(head, []byte("DO NOT EDIT"))
}

func countLines(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	n := bytes.Count(raw, []byte{'\n'})
	if raw[len(raw)-1] != '\n' {
		n++
	}
	return n
}

func countFakeModelAnchors(f *ast.File) int {
	count := 0
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			count += countFakeAnchorsInSpec(spec)
		}
	}
	return count
}

func countFakeAnchorsInSpec(spec ast.Spec) int {
	vs, ok := spec.(*ast.ValueSpec)
	if !ok {
		return 0
	}
	if _, isPtr := vs.Type.(*ast.StarExpr); !isPtr {
		return 0
	}
	count := 0
	for _, name := range vs.Names {
		if name.Name == "_" {
			count++
		}
	}
	return count
}

func countBindCalls(f *ast.File) int {
	count := 0
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "BindAndValidate":
			count++
		case "Bind", "BindPatch":
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "pack" {
				count++
			}
		}
		return true
	})
	return count
}

func countPrivateBodyStructs(f *ast.File) int {
	count := 0
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			count += countPrivateTypeStructSpecs(d)
		case *ast.FuncDecl:
			count += countInlineBodyStructs(d.Body)
		}
	}
	return count
}

func countPrivateTypeStructSpecs(gd *ast.GenDecl) int {
	if gd.Tok != token.TYPE {
		return 0
	}
	count := 0
	for _, spec := range gd.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ast.IsExported(ts.Name.Name) {
			continue
		}
		if _, isStruct := ts.Type.(*ast.StructType); isStruct {
			count++
		}
	}
	return count
}

func countInlineBodyStructs(body *ast.BlockStmt) int {
	if body == nil {
		return 0
	}
	count := 0
	ast.Inspect(body, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if ok && st.Fields != nil && len(st.Fields.List) > 0 {
			count++
		}
		return true
	})
	return count
}

func countLegacyGlueDecls(f *ast.File) (int, []string) {
	var names []string
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && legacyGlueNames[d.Name.Name] {
				names = append(names, d.Name.Name)
			}
		case *ast.GenDecl:
			names = append(names, collectLegacyVarNames(d)...)
		}
	}
	return len(names), names
}

func collectLegacyVarNames(gd *ast.GenDecl) []string {
	if gd.Tok != token.VAR {
		return nil
	}
	var names []string
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, ident := range vs.Names {
			if legacyGlueNames[ident.Name] {
				names = append(names, ident.Name)
			}
		}
	}
	return names
}

func countMapStringAny(f *ast.File) int {
	count := 0
	ast.Inspect(f, func(n ast.Node) bool {
		mt, ok := n.(*ast.MapType)
		if !ok {
			return true
		}
		key, ok := mt.Key.(*ast.Ident)
		if !ok || key.Name != "string" {
			return true
		}
		if isAnyTypeExpr(mt.Value) {
			count++
		}
		return true
	})
	return count
}

func isAnyTypeExpr(expr ast.Expr) bool {
	switch val := expr.(type) {
	case *ast.Ident:
		return val.Name == "any"
	case *ast.InterfaceType:
		return val.Methods == nil || len(val.Methods.List) == 0
	default:
		return false
	}
}
