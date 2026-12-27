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
	"strconv"
	"strings"
)

const (
	ruleNoMigrationTraces    = "no-migration-traces"
	ruleNoRawHTTPClient      = "no-raw-http-client"
	ruleNoRawGoInHandler     = "no-raw-go-in-handler"
	ruleNoParallelWithSetenv = "no-parallel-with-setenv"
)

// Split tokens so archcheck itself never embeds literal banned words.
var (
	coreForbiddenTermPattern = regexp.MustCompile(
		`(?i)(\b` + "ported " + `from\b|\b` + "migrated " + `from\b|\b` + "rewrite " + `transition\b|\b` + "leg" + `acy\b|\b` + "rede" + `sign\b)` +
			`|(` + "从" + `\s*Python\s*` + "迁移" + `|` + "重写" + "过渡" + `|parity\s*` + "对照" + `|` + "改" + "版" + `|` + "新" + "版" + `|` + "相比" + "之前" + `|` + "之前是" + "怎么样的" + `)`,
	)
	strictExtraForbiddenTermPattern = regexp.MustCompile(
		`(` + "重" + "构" + `|` + "旧" + "版" + `)|(?i)\b(` + "Wa" + `ve|` + "Ph" + `ase)\s+\d+\b`,
	)
	disallowedRawHTTPFuncs = map[string]bool{"Get": true, "Post": true, "PostForm": true, "Head": true}
	ignoredDocsSubdirs     = map[string]bool{"adr": true, "research": true, ".scratch": true, "implementation": true, "_build": true}
	ignoredClientSubdirs   = map[string]bool{
		"node_modules": true, "dist": true, "build": true, "coverage": true,
		"storybook-static": true, ".prettiercache": true, ".eslintcache": true, "testing": true, "e2e": true,
	}
)

// isExemptTestOrStoryFile reports whether rel is a Go/TypeScript test or
// Storybook story file exempt from forbidden-term and internal-ID scans.
func isExemptTestOrStoryFile(rel string) bool {
	lower := strings.ToLower(filepath.ToSlash(rel))
	for _, suffix := range []string{"_test.go", ".test.ts", ".test.tsx", ".stories.tsx", ".stories.ts", ".spec.ts", ".spec.tsx"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// checkForbiddenTermsInGoFile checks a production server Go file for banned
// historical/migration phrasing while always exempting *_test.go and archcheck.
func checkForbiddenTermsInGoFile(rel string, raw []byte) (Finding, bool) {
	if strings.HasPrefix(rel, "cmd/archcheck/") || isExemptTestOrStoryFile(rel) {
		return Finding{}, false
	}
	matches := findForbiddenTermMatches(raw, true)
	if len(matches) == 0 {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleNoMigrationTraces,
		File:   rel,
		Count:  len(matches),
		Detail: "forbidden phrasing in production source: " + strings.Join(matches, ", "),
	}, true
}

// scanRepoForbiddenTerms enforces clean phrasing across cli/, client/, idl/,
// and user-facing docs/ while explicitly exempting all test and Story files.
func scanRepoForbiddenTerms(repoRoot string) ([]Finding, error) {
	targets := []struct {
		dir         string
		prefix      string
		exts        map[string]bool
		strictExtra bool
	}{
		{filepath.Join(repoRoot, "cli"), "cli", map[string]bool{".go": true}, true},
		{filepath.Join(repoRoot, "idl"), "idl", map[string]bool{".proto": true}, true},
		{filepath.Join(repoRoot, "docs"), "docs", map[string]bool{".md": true}, true},
		{filepath.Join(repoRoot, "client"), "client", map[string]bool{".ts": true, ".tsx": true}, false},
	}

	var findings []Finding
	for _, tgt := range targets {
		if _, err := os.Stat(tgt.dir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(tgt.dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, rErr := filepath.Rel(tgt.dir, path)
			if rErr != nil {
				return rErr
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if shouldSkipWordScanDir(tgt.prefix, d.Name(), rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if !tgt.exts[strings.ToLower(filepath.Ext(d.Name()))] || isExemptTestOrStoryFile(rel) || shouldSkipWordScanFile(tgt.prefix, rel) {
				return nil
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return fmt.Errorf("read %s/%s: %w", tgt.prefix, rel, readErr)
			}
			if tgt.exts[".go"] && hasGeneratedHeader(raw) {
				return nil
			}
			displayFile := tgt.prefix + "/" + rel
			if idMatches := internalCodeIDPattern.FindAll(raw, -1); len(idMatches) > 0 {
				findings = append(findings, Finding{
					Rule:   ruleInternalCodeIDs,
					File:   displayFile,
					Count:  len(idMatches),
					Detail: fmt.Sprintf("%d internal tracking code reference(s) in non-test file", len(idMatches)),
				})
			}
			if termMatches := findForbiddenTermMatches(raw, tgt.strictExtra); len(termMatches) > 0 {
				findings = append(findings, Finding{
					Rule:   ruleNoMigrationTraces,
					File:   displayFile,
					Count:  len(termMatches),
					Detail: "forbidden phrasing: " + strings.Join(termMatches, ", "),
				})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return findings, nil
}

func shouldSkipWordScanDir(prefix, dirName, rel string) bool {
	if shouldSkipDir(dirName) {
		return true
	}
	switch prefix {
	case "idl":
		return dirName == "third_party"
	case "docs":
		return ignoredDocsSubdirs[strings.SplitN(rel, "/", 2)[0]]
	case "cli":
		return rel == "internal/api" || strings.HasPrefix(rel, "internal/api/")
	case "client":
		return ignoredClientSubdirs[dirName]
	default:
		return false
	}
}

func shouldSkipWordScanFile(prefix, rel string) bool {
	if prefix == "cli" {
		return isGeneratedPath(rel)
	}
	if prefix == "client" {
		base := filepath.Base(rel)
		return rel == "packages/app/src/lib/api/schema.d.ts" ||
			strings.HasSuffix(base, "-story-data.ts") ||
			base == "StoryShell.tsx" || base == "SettingsStoryBoundary.tsx"
	}
	return false
}

func findForbiddenTermMatches(raw []byte, includeStrictExtra bool) []string {
	seen := make(map[string]struct{})
	var out []string
	record := func(m []byte) {
		if s := strings.TrimSpace(string(m)); s != "" {
			if _, dup := seen[s]; !dup {
				seen[s] = struct{}{}
				out = append(out, fmt.Sprintf("%q", s))
			}
		}
	}
	for _, m := range coreForbiddenTermPattern.FindAll(raw, -1) {
		record(m)
	}
	if includeStrictExtra {
		for _, m := range strictExtraForbiddenTermPattern.FindAll(raw, -1) {
			record(m)
		}
	}
	return out
}

// checkNoRawHTTPClientRule forbids constructing bare http.Client values,
// referencing http.DefaultClient, or invoking http.Get/Post/PostForm/Head
// inside server/biz/** and server/pkg/** (outside server/pkg/netguard/**).
func checkNoRawHTTPClientRule(rel string, f *ast.File) (Finding, bool) {
	if (!strings.HasPrefix(rel, "biz/") && !strings.HasPrefix(rel, "pkg/")) || strings.HasPrefix(rel, "pkg/netguard/") {
		return Finding{}, false
	}
	aliases, hasDotImport := netHTTPImportAliases(f)
	var violations []string
	if hasDotImport {
		violations = append(violations, `dot-import of "net/http"`)
	}
	if len(aliases) > 0 {
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CompositeLit:
				if alias, ok := matchHTTPClientValueOrContainerType(node.Type, aliases); ok {
					violations = append(violations, alias+".Client{}")
				}
			case *ast.CallExpr:
				if id, ok := unparenExpr(node.Fun).(*ast.Ident); ok && len(node.Args) >= 1 {
					if id.Name == "new" && len(node.Args) == 1 {
						if alias, ok := matchHTTPClientValueOrContainerType(node.Args[0], aliases); ok {
							violations = append(violations, "new("+alias+".Client)")
						}
					} else if id.Name == "make" {
						if alias, ok := matchHTTPClientValueOrContainerType(node.Args[0], aliases); ok {
							violations = append(violations, "make("+alias+".Client)")
						}
					}
				}
			case *ast.TypeSpec:
				if alias, ok := matchHTTPClientValueOrContainerType(node.Type, aliases); ok {
					violations = append(violations, "type "+node.Name.Name+" "+alias+".Client")
				}
			case *ast.ValueSpec:
				if alias, ok := matchHTTPClientValueOrContainerType(node.Type, aliases); ok {
					violations = append(violations, "var "+alias+".Client")
				}
			case *ast.StructType:
				if node.Fields != nil {
					for _, field := range node.Fields.List {
						if alias, ok := matchHTTPClientValueOrContainerType(field.Type, aliases); ok {
							violations = append(violations, "field "+alias+".Client")
						}
					}
				}
			case *ast.FuncType:
				for _, list := range []*ast.FieldList{node.Params, node.Results} {
					if list == nil {
						continue
					}
					for _, field := range list.List {
						if alias, ok := matchHTTPClientValueOrContainerType(field.Type, aliases); ok {
							violations = append(violations, "func "+alias+".Client")
						}
					}
				}
			case *ast.SelectorExpr:
				if id, ok := unparenExpr(node.X).(*ast.Ident); ok && aliases[id.Name] {
					if node.Sel.Name == "DefaultClient" || node.Sel.Name == "DefaultTransport" || disallowedRawHTTPFuncs[node.Sel.Name] {
						violations = append(violations, id.Name+"."+node.Sel.Name)
					}
				}
			}
			return true
		})
	}
	if len(violations) == 0 {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleNoRawHTTPClient,
		File:   rel,
		Count:  len(violations),
		Detail: "raw net/http client usage bypassing pkg/netguard: " + strings.Join(violations, ", "),
	}, true
}

func netHTTPImportAliases(f *ast.File) (aliases map[string]bool, hasDotImport bool) {
	aliases = make(map[string]bool)
	for _, imp := range f.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || impPath != "net/http" {
			continue
		}
		if imp.Name == nil || imp.Name.Name == "" {
			aliases["http"] = true
			continue
		}
		switch imp.Name.Name {
		case ".":
			hasDotImport = true
		case "_":
		default:
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, hasDotImport
}

// matchHTTPClientValueOrContainerType matches value-typed net/http.Client
// expressions directly or as the element/value type of slices, arrays, and
// maps (catching elided composite literals such as []http.Client{{}} and
// map[string]http.Client{"x": {}}), while permitting pointer types (*http.Client,
// []*http.Client, map[string]*http.Client) used for dependency injection.
func matchHTTPClientValueOrContainerType(expr ast.Expr, aliases map[string]bool) (string, bool) {
	if expr == nil {
		return "", false
	}
	switch t := unparenExpr(expr).(type) {
	case *ast.SelectorExpr:
		if t.Sel.Name != "Client" {
			return "", false
		}
		id, ok := unparenExpr(t.X).(*ast.Ident)
		if !ok || !aliases[id.Name] {
			return "", false
		}
		return id.Name, true
	case *ast.ArrayType:
		return matchHTTPClientValueOrContainerType(t.Elt, aliases)
	case *ast.MapType:
		return matchHTTPClientValueOrContainerType(t.Value, aliases)
	default:
		return "", false
	}
}

func unparenExpr(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

// checkNoRawGoInHandlerRule forbids bare `go ...` statements in server/biz/handler/**,
// requiring handlers to dispatch asynchronous work via gopool.CtxGo.
func checkNoRawGoInHandlerRule(rel string, f *ast.File) (Finding, bool) {
	if !strings.HasPrefix(rel, "biz/handler/") {
		return Finding{}, false
	}
	count := 0
	ast.Inspect(f, func(n ast.Node) bool {
		if _, ok := n.(*ast.GoStmt); ok {
			count++
		}
		return true
	})
	if count == 0 {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleNoRawGoInHandler,
		File:   rel,
		Count:  count,
		Detail: fmt.Sprintf("%d bare go statement(s) in handler; use gopool.CtxGo instead", count),
	}, true
}

// scanParallelWithSetenv walks all *_test.go files under rootDir and reports
// any test function (or ancestor-to-subtest t.Run conflict path) that invokes
// both .Parallel() and .Setenv(...).
func scanParallelWithSetenv(rootDir, displayPrefix string) ([]Finding, error) {
	if _, err := os.Stat(rootDir); os.IsNotExist(err) {
		return nil, nil
	}
	fset := token.NewFileSet()
	var findings []Finding
	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, rErr := filepath.Rel(rootDir, path)
		if rErr != nil {
			return rErr
		}
		rel = filepath.ToSlash(rel)
		if displayPrefix != "" {
			rel = displayPrefix + "/" + rel
		}
		fileAST, pErr := parser.ParseFile(fset, path, nil, 0)
		if pErr != nil {
			return fmt.Errorf("parse %s: %w", rel, pErr)
		}
		var conflicts []string
		for _, decl := range fileAST.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				conflicts = append(conflicts, findParallelSetenvConflicts(fn.Name.Name, fn.Body, false, false)...)
			}
		}
		if len(conflicts) > 0 {
			findings = append(findings, Finding{
				Rule:   ruleNoParallelWithSetenv,
				File:   rel,
				Count:  len(conflicts),
				Detail: "test scope combines .Parallel() and .Setenv(): " + strings.Join(conflicts, ", "),
			})
		}
		return nil
	})
	return findings, err
}

func findParallelSetenvConflicts(scopeLabel string, body *ast.BlockStmt, inheritedParallel, inheritedSetenv bool) []string {
	if body == nil {
		return nil
	}
	type subtestClosure struct {
		label string
		fn    *ast.FuncLit
	}
	var (
		localParallel bool
		localSetenv   bool
		subtests      []subtestClosure
	)
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := unparenExpr(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Run":
			if len(call.Args) == 2 {
				if fnLit, ok := unparenExpr(call.Args[1]).(*ast.FuncLit); ok &&
					fnLit.Type != nil && fnLit.Type.Params != nil && fnLit.Type.Params.NumFields() == 1 {
					subName := "subtest"
					if bl, ok := unparenExpr(call.Args[0]).(*ast.BasicLit); ok && bl.Kind == token.STRING {
						if unq, err := strconv.Unquote(bl.Value); err == nil && unq != "" {
							subName = unq
						}
					}
					subtests = append(subtests, subtestClosure{label: scopeLabel + "/" + subName, fn: fnLit})
					return false
				}
			}
		case "Parallel":
			if len(call.Args) == 0 {
				localParallel = true
			}
		case "Setenv":
			if len(call.Args) == 2 {
				localSetenv = true
			}
		}
		return true
	})

	effParallel := inheritedParallel || localParallel
	effSetenv := inheritedSetenv || localSetenv
	if effParallel && effSetenv {
		return []string{scopeLabel}
	}
	var conflicts []string
	for _, sub := range subtests {
		conflicts = append(conflicts, findParallelSetenvConflicts(sub.label, sub.fn.Body, effParallel, effSetenv)...)
	}
	return conflicts
}
