package main

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const serverModulePrefix = "github.com/LunaY77/ello/server/"

// Split tokens so archcheck itself does not trigger its own stub scanner.
var forbiddenStubPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b` + "TO" + `DO\b`),
	regexp.MustCompile(`(?i)\b` + "FIX" + `ME\b`),
	regexp.MustCompile(`(?i)not ` + `implemented`),
	regexp.MustCompile(`\bErrNot` + `Implemented\b`),
	regexp.MustCompile(`(?i)panic\("` + `implement`),
}

var cliForbiddenDeps = []string{
	"github.com/LunaY77/ello/server",
	"github.com/cloudwego/hertz",
	"github.com/cloudwego/eino",
	"github.com/cloudwego/cwgo",
	"gorm.io/",
	"github.com/ncruces/go-sqlite3",
	"github.com/openai/openai-go",
	"github.com/anthropics/anthropic-sdk-go",
	"google.golang.org/genai",
}

var nodeForbiddenImportPrefixes = []string{
	"github.com/LunaY77/ello/server/biz/dal",
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub",
	"gorm.io/",
	"github.com/ncruces/go-sqlite3",
	"github.com/cloudwego/hertz",
}

type openAPIDocument struct {
	OpenAPI    string                            `json:"openapi"`
	Paths      map[string]map[string]interface{} `json:"paths"`
	Components map[string]map[string]interface{} `json:"components"`
}

// ScanIsolation enforces repository-level contract and isolation invariants:
//   - Canonical docs/openapi.json is valid OpenAPI 3.x with non-empty operations and zero /internal/ routes
//   - cli/go.mod has zero dependency on server/ or heavy backend packages
//   - cmd/ello-node has zero direct or transitive dependency on hostbridge/hub, SQLite, GORM, Hertz, or biz/dal
//   - server/ and cli/ production Go files contain zero stub/placeholder markers
func ScanIsolation(repoRoot, serverRoot string) ([]Finding, error) {
	var findings []Finding
	findings = append(findings, checkOpenAPIContract(repoRoot)...)
	findings = append(findings, checkCLIGoModIsolation(repoRoot)...)

	nodeFindings, err := checkNodeStatelessIsolation(serverRoot)
	if err != nil {
		return nil, err
	}
	findings = append(findings, nodeFindings...)

	stubFindings, err := checkZeroStubs(repoRoot, serverRoot)
	if err != nil {
		return nil, err
	}
	findings = append(findings, stubFindings...)

	termFindings, err := scanRepoForbiddenTerms(repoRoot)
	if err != nil {
		return nil, err
	}
	findings = append(findings, termFindings...)

	cliParallelFindings, err := scanParallelWithSetenv(filepath.Join(repoRoot, "cli"), "cli")
	if err != nil {
		return nil, err
	}
	findings = append(findings, cliParallelFindings...)

	findings = append(findings, scanSkillDriftGates(repoRoot)...)
	findings = append(findings, checkErrnoClientSync(repoRoot, serverRoot)...)
	return findings, nil
}

func checkOpenAPIContract(repoRoot string) []Finding {
	specPath := filepath.Join(repoRoot, "docs", "openapi.json")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return []Finding{{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: fmt.Sprintf("read docs/openapi.json: %v", err),
		}}
	}
	var spec openAPIDocument
	if err := json.Unmarshal(raw, &spec); err != nil {
		return []Finding{{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: fmt.Sprintf("parse docs/openapi.json: %v", err),
		}}
	}
	if !strings.HasPrefix(spec.OpenAPI, "3.") {
		return []Finding{{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: fmt.Sprintf("invalid openapi version %q (expected 3.x)", spec.OpenAPI),
		}}
	}
	if len(spec.Paths) == 0 {
		return []Finding{{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: "docs/openapi.json contains zero paths",
		}}
	}
	findings := inspectOpenAPIPaths(spec.Paths)
	findings = append(findings, inspectOpenAPIErrorContract(spec)...)
	return findings
}

func inspectOpenAPIErrorContract(spec openAPIDocument) []Finding {
	var findings []Finding
	schemas, _ := spec.Components["schemas"]
	responses, _ := spec.Components["responses"]

	if _, ok := responses["DefaultError"]; !ok {
		findings = append(findings, Finding{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: "docs/openapi.json missing components.responses.DefaultError",
		})
	}

	if pdSchema, ok := schemas["ProblemDetail"].(map[string]any); !ok {
		findings = append(findings, Finding{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: "docs/openapi.json missing components.schemas.ProblemDetail",
		})
	} else if props, _ := pdSchema["properties"].(map[string]any); props == nil || props["trace_id"] == nil {
		findings = append(findings, Finding{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: "docs/openapi.json ProblemDetail schema missing trace_id property",
		})
	}

	if ecSchema, ok := schemas["ErrorCode"].(map[string]any); !ok {
		findings = append(findings, Finding{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: "docs/openapi.json missing components.schemas.ErrorCode enum",
		})
	} else {
		rawEnum, _ := ecSchema["enum"].([]any)
		gotSet := make(map[string]bool, len(rawEnum))
		for _, v := range rawEnum {
			if s, ok := v.(string); ok {
				gotSet[s] = true
			}
		}
		wantSpecs := errno.All()
		if len(rawEnum) != len(wantSpecs) {
			findings = append(findings, Finding{
				Rule:   ruleOpenAPIContract,
				File:   "docs/openapi.json",
				Count:  1,
				Detail: fmt.Sprintf("docs/openapi.json ErrorCode enum has %d entries, want %d from pkg/errno", len(rawEnum), len(wantSpecs)),
			})
		}
		for _, sp := range wantSpecs {
			if !gotSet[sp.Code] {
				findings = append(findings, Finding{
					Rule:   ruleOpenAPIContract,
					File:   "docs/openapi.json",
					Count:  1,
					Detail: fmt.Sprintf("docs/openapi.json ErrorCode enum missing registered code %q", sp.Code),
				})
			}
		}
	}

	httpMethods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true, "delete": true, "options": true, "head": true,
	}
	for routePath, ops := range spec.Paths {
		for m, rawOp := range ops {
			if !httpMethods[strings.ToLower(m)] {
				continue
			}
			op, _ := rawOp.(map[string]any)
			opResps, _ := op["responses"].(map[string]any)
			if opResps == nil || opResps["default"] == nil {
				findings = append(findings, Finding{
					Rule:   ruleOpenAPIContract,
					File:   "docs/openapi.json",
					Count:  1,
					Detail: fmt.Sprintf("operation %s %s missing default error response", strings.ToUpper(m), routePath),
				})
			}
		}
	}
	return findings
}

func inspectOpenAPIPaths(paths map[string]map[string]interface{}) []Finding {
	httpMethods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true, "delete": true, "options": true, "head": true,
	}
	var findings []Finding
	opCount := 0
	for routePath, ops := range paths {
		if strings.Contains(routePath, "/internal/") {
			findings = append(findings, Finding{
				Rule:   ruleOpenAPIContract,
				File:   "docs/openapi.json",
				Count:  1,
				Detail: fmt.Sprintf("internal path leaked into public docs/openapi.json: %s", routePath),
			})
		}
		for m := range ops {
			if httpMethods[strings.ToLower(m)] {
				opCount++
			}
		}
	}
	if opCount == 0 {
		findings = append(findings, Finding{
			Rule:   ruleOpenAPIContract,
			File:   "docs/openapi.json",
			Count:  1,
			Detail: "docs/openapi.json contains zero HTTP operations",
		})
	}
	return findings
}

func checkCLIGoModIsolation(repoRoot string) []Finding {
	modPath := filepath.Join(repoRoot, "cli", "go.mod")
	raw, err := os.ReadFile(modPath)
	if err != nil {
		return []Finding{{
			Rule:   ruleCLIIsolation,
			File:   "cli/go.mod",
			Count:  1,
			Detail: fmt.Sprintf("read cli/go.mod: %v", err),
		}}
	}
	text := string(raw)
	var findings []Finding
	for _, dep := range cliForbiddenDeps {
		if strings.Contains(text, dep) {
			findings = append(findings, Finding{
				Rule:   ruleCLIIsolation,
				File:   "cli/go.mod",
				Count:  1,
				Detail: fmt.Sprintf("cli/go.mod violates isolation boundary by referencing %q", dep),
			})
		}
	}
	return findings
}

// checkNodeStatelessIsolation walks cmd/ello-node and all transitive local
// server packages it imports to guarantee zero hostbridge/hub, SQLite, GORM,
// Hertz, or biz/dal dependencies in the stateless execution node binary.
func checkNodeStatelessIsolation(serverRoot string) ([]Finding, error) {
	nodeDir := filepath.Join(serverRoot, "cmd", "ello-node")
	if _, err := os.Stat(nodeDir); os.IsNotExist(err) {
		return nil, nil
	}
	fset := token.NewFileSet()
	visited := make(map[string]bool)
	queue := []string{"cmd/ello-node"}
	var findings []Finding

	for len(queue) > 0 {
		pkgRel := queue[0]
		queue = queue[1:]
		if visited[pkgRel] {
			continue
		}
		visited[pkgRel] = true

		pkgFindings, nextPkgs, err := inspectNodePkgImports(fset, serverRoot, pkgRel)
		if err != nil {
			return nil, err
		}
		findings = append(findings, pkgFindings...)
		for _, next := range nextPkgs {
			if !visited[next] {
				queue = append(queue, next)
			}
		}
	}
	return findings, nil
}

func inspectNodePkgImports(fset *token.FileSet, serverRoot, pkgRel string) ([]Finding, []string, error) {
	dir := filepath.Join(serverRoot, filepath.FromSlash(pkgRel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read package dir %s: %w", pkgRel, err)
	}
	var (
		findings []Finding
		nextPkgs []string
	)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		filePath := filepath.Join(dir, e.Name())
		astFile, pErr := parser.ParseFile(fset, filePath, nil, parser.ImportsOnly)
		if pErr != nil {
			return nil, nil, fmt.Errorf("parse imports %s/%s: %w", pkgRel, e.Name(), pErr)
		}
		fileRel := pkgRel + "/" + e.Name()
		for _, spec := range astFile.Imports {
			impPath, uErr := strconv.Unquote(spec.Path.Value)
			if uErr != nil {
				continue
			}
			if forbidden, ok := matchNodeForbiddenImport(impPath); ok {
				findings = append(findings, Finding{
					Rule:   ruleNodeIsolation,
					File:   fileRel,
					Count:  1,
					Detail: fmt.Sprintf("ello-node dependency graph imports forbidden package %q (matched %q)", impPath, forbidden),
				})
				continue
			}
			if strings.HasPrefix(impPath, serverModulePrefix) {
				nextPkgs = append(nextPkgs, strings.TrimPrefix(impPath, serverModulePrefix))
			}
		}
	}
	return findings, nextPkgs, nil
}

func matchNodeForbiddenImport(impPath string) (string, bool) {
	for _, prefix := range nodeForbiddenImportPrefixes {
		if impPath == prefix || strings.HasPrefix(impPath, prefix) {
			return prefix, true
		}
	}
	return "", false
}

func checkZeroStubs(repoRoot, serverRoot string) ([]Finding, error) {
	roots := []struct {
		dir    string
		prefix string
	}{
		{dir: serverRoot, prefix: "server"},
		{dir: filepath.Join(repoRoot, "cli"), prefix: "cli"},
	}
	var findings []Finding
	for _, item := range roots {
		if _, err := os.Stat(item.dir); os.IsNotExist(err) {
			continue
		}
		subFindings, err := scanStubRoot(item.dir, item.prefix)
		if err != nil {
			return nil, err
		}
		findings = append(findings, subFindings...)
	}
	return findings, nil
}

func scanStubRoot(rootDir, displayPrefix string) ([]Finding, error) {
	var findings []Finding
	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) || d.Name() == "docs" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		fileFindings, err := scanFileForStubs(rootDir, path, displayPrefix)
		if err != nil {
			return err
		}
		findings = append(findings, fileFindings...)
		return nil
	})
	return findings, err
}

func scanFileForStubs(rootDir, path, displayPrefix string) ([]Finding, error) {
	rel, err := filepath.Rel(rootDir, path)
	if err != nil {
		return nil, err
	}
	rel = filepath.ToSlash(rel)
	if isGeneratedPath(rel) {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s/%s: %w", displayPrefix, rel, err)
	}
	if hasGeneratedHeader(raw) {
		return nil, nil
	}
	var findings []Finding
	content := string(raw)
	for _, re := range forbiddenStubPatterns {
		if match := re.FindString(content); match != "" {
			findings = append(findings, Finding{
				Rule:   ruleNoStubs,
				File:   displayPrefix + "/" + rel,
				Count:  1,
				Detail: fmt.Sprintf("forbidden stub/placeholder marker %q", match),
			})
		}
	}
	return findings, nil
}
