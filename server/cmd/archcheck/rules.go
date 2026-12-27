// Command archcheck enforces Ello Go architectural invariants, module isolation,
// OpenAPI public boundary compliance, and zero-stub rules using pure Go AST and
// source inspection with zero exemptions.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	ruleFakeModelAnchor        = "no-fake-model-anchor"
	ruleDIMissingBind          = "di-handler-missing-bind"
	ruleDIPrivateBody          = "di-handler-private-body-struct"
	ruleDuplicateHandlerHelper = "no-duplicate-handler-helper"
	ruleHandlerMapAny          = "handler-map-string-any"
	ruleMaxMainLines           = "max-main-lines"
	ruleInternalCodeIDs        = "no-internal-code-ids"
	ruleNoDALAdapters          = "no-dal-adapters"
	ruleNoStubs                = "no-stubs"
	ruleCLIIsolation           = "cli-module-isolation"
	ruleNodeIsolation          = "node-stateless-isolation"
	ruleOpenAPIContract        = "openapi-public-contract"
	maxServerMainFileLines     = 120
)

var (
	diHandlerPkgs = map[string]bool{
		"biz/handler/auth":        true,
		"biz/handler/automation":  true,
		"biz/handler/bot":         true,
		"biz/handler/connector":   true,
		"biz/handler/harness":     true,
		"biz/handler/hostbridge":  true,
		"biz/handler/orchestrate": true,
		"biz/handler/session":     true,
		"biz/handler/workspace":   true,
		"biz/handler/workspacert": true,
	}

	duplicateHandlerHelperNames = map[string]bool{
		"ConfigureDefault":         true,
		"currentHandler":           true,
		"writeJSON":                true,
		"decodeStrictJSON":         true,
		"decodeOptionalStrictJSON": true,
		"parseBoolQuery":           true,
		"parseIntQuery":            true,
		"requireService":           true,
	}

	internalCodeIDPattern = regexp.MustCompile(
		`\b(M[0-3]-(?:[AB])?\d+[a-z]?|HTTP-\d{3}|INTERNAL-\d{3}|RT-SSE-[GS]-\d{3}|RT-WS-\d{3}|SEC-\d{3}|ERR-\d{3}|CLI-\d{3})\b`,
	)

	generatedHeaderPattern = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)
)

// Finding represents a single architectural rule violation for a file or package path.
type Finding struct {
	Rule   string
	File   string
	Count  int
	Detail string
}

type scanState struct {
	root          string
	fset          *token.FileSet
	findings      []Finding
	diBindCalls   map[string]int
	diPkgSeen     map[string]bool
	catalogSpecs  []catalogSpec
	errnoRefCount map[string]int
}

// Scan inspects all non-test, non-generated production Go files under serverRoot.
func Scan(serverRoot string) ([]Finding, error) {
	catalogSpecs, err := loadCatalogSpecs(serverRoot)
	if err != nil {
		return nil, err
	}
	st := &scanState{
		root:          serverRoot,
		fset:          token.NewFileSet(),
		diBindCalls:   make(map[string]int, len(diHandlerPkgs)),
		diPkgSeen:     make(map[string]bool, len(diHandlerPkgs)),
		catalogSpecs:  catalogSpecs,
		errnoRefCount: make(map[string]int, len(catalogSpecs)),
	}
	st.findings = append(st.findings, checkErrnoOwnerCompleteness(catalogSpecs, errno.All(), nonCommonSpecOwners)...)
	if err := filepath.WalkDir(serverRoot, st.visit); err != nil {
		return nil, err
	}
	st.appendMissingBindFindings()
	st.appendOrphanErrnoFindings()
	parallelFindings, err := scanParallelWithSetenv(serverRoot, "")
	if err != nil {
		return nil, err
	}
	st.findings = append(st.findings, parallelFindings...)
	sortFindings(st.findings)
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
	if diHandlerPkgs[pkgDir] {
		st.diPkgSeen[pkgDir] = true
		st.diBindCalls[pkgDir] += countBindCalls(fileAST)
	}
	recordErrnoSpecUsage(rel, fileAST, st.errnoRefCount)
	st.findings = append(st.findings, scanFile(rel, pkgDir, raw, fileAST)...)
	return nil
}

func (st *scanState) appendOrphanErrnoFindings() {
	for _, spec := range st.catalogSpecs {
		if st.errnoRefCount[spec.name] == 0 {
			st.findings = append(st.findings, Finding{
				Rule:   ruleNoOrphanErrno,
				File:   "pkg/errno/catalog.go",
				Count:  1,
				Detail: fmt.Sprintf("registered errno.%s has zero production references", spec.name),
			})
		}
	}
}

func (st *scanState) appendMissingBindFindings() {
	for pkgDir := range diHandlerPkgs {
		if st.diPkgSeen[pkgDir] && st.diBindCalls[pkgDir] == 0 {
			st.findings = append(st.findings, Finding{
				Rule:   ruleDIMissingBind,
				File:   pkgDir,
				Count:  1,
				Detail: "DI handler package must call pack.Bind, pack.BindPatch, pack.BindOptional, pack.Run*, or BindAndValidate",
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
	if fnd, ok := checkMainLineLimitRule(rel, raw); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkHandlerRules(rel, pkgDir, f); ok {
		out = append(out, fnd...)
	}
	if fnd, ok := checkDuplicateHandlerHelperRule(rel, f); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkHandlerMapAnyRule(rel, f); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkInternalCodeIDsRule(rel, raw); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkForbiddenTermsInGoFile(rel, raw); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkNoRawHTTPClientRule(rel, f); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkNoRawGoInHandlerRule(rel, f); ok {
		out = append(out, fnd)
	}
	if fnd, ok := checkUnregisteredErrnoRule(rel, f); ok {
		out = append(out, fnd)
	}
	out = append(out, checkErrnoOwnerBoundaryRule(rel, pkgDir, f)...)
	if fnd, ok := checkNoRawHTTPErrorWriteRule(rel, f); ok {
		out = append(out, fnd)
	}
	return out
}

func checkDALAdapterRule(rel string) (Finding, bool) {
	if !strings.HasPrefix(rel, "biz/dal/adapters/") {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleNoDALAdapters,
		File:   rel,
		Count:  1,
		Detail: "biz/dal/adapters/ is disallowed; consume biz/dal repositories directly instead",
	}, true
}

// checkMainLineLimitRule keeps cmd/ello-server/main.go a thin Cobra entrypoint
// (<= 120 lines). Regular production Go files have no hard line-count cap;
// cohesive file sizing is guided by engineering standards rather than CI blocks.
func checkMainLineLimitRule(rel string, raw []byte) (Finding, bool) {
	if rel != "cmd/ello-server/main.go" {
		return Finding{}, false
	}
	lines := countLines(raw)
	if lines > maxServerMainFileLines {
		return Finding{
			Rule:   ruleMaxMainLines,
			File:   rel,
			Count:  lines,
			Detail: fmt.Sprintf("cmd/ello-server/main.go has %d lines (limit %d)", lines, maxServerMainFileLines),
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
				Detail: fmt.Sprintf("%d fake model anchor(s) in handler", n),
			})
		}
	}
	if diHandlerPkgs[pkgDir] {
		if n := countPrivateBodyStructs(f); n > 0 {
			out = append(out, Finding{
				Rule:   ruleDIPrivateBody,
				File:   rel,
				Count:  n,
				Detail: fmt.Sprintf("%d private request body struct(s) in DI handler", n),
			})
		}
	}
	return out, len(out) > 0
}

func checkDuplicateHandlerHelperRule(rel string, f *ast.File) (Finding, bool) {
	if strings.HasPrefix(rel, "biz/pack/") || strings.HasPrefix(rel, "cmd/archcheck/") {
		return Finding{}, false
	}
	if n, names := countDuplicateHandlerHelpers(f); n > 0 {
		return Finding{
			Rule:   ruleDuplicateHandlerHelper,
			File:   rel,
			Count:  n,
			Detail: "forbidden duplicate handler helper declaration(s) outside biz/pack: " + strings.Join(names, ", "),
		}, true
	}
	return Finding{}, false
}

// checkHandlerMapAnyRule enforces strongly-typed Proto DTOs at the HTTP
// handler boundary while permitting legitimate dynamic JSON map[string]any
// payloads inside biz/service/ for code review rather than mechanical blocking.
func checkHandlerMapAnyRule(rel string, f *ast.File) (Finding, bool) {
	if !strings.HasPrefix(rel, "biz/handler/") {
		return Finding{}, false
	}
	n := countMapStringAny(f)
	if n == 0 {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleHandlerMapAny,
		File:   rel,
		Count:  n,
		Detail: fmt.Sprintf("%d map[string]any usage(s) in handler", n),
	}, true
}

func checkInternalCodeIDsRule(rel string, raw []byte) (Finding, bool) {
	if strings.HasPrefix(rel, "cmd/archcheck/") || isExemptTestOrStoryFile(rel) {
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
