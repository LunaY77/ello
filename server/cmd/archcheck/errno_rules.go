package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	ruleNoUnregisteredErrno = "no-unregistered-errno"
	ruleErrnoOwnerBoundary  = "errno-owner-boundary"
	ruleNoRawHTTPErrorWrite = "no-raw-http-error-write"
	ruleNoOrphanErrno       = "no-orphan-errno"
)

// nonCommonSpecOwners maps every non-common registered errno.Spec identifier to
// the exact package directory prefixes permitted to reference it in production code.
var nonCommonSpecOwners = map[string][]string{
	// Auth domain
	"AuthPairingInvalid": {
		"biz/service/auth",
		"biz/handler/auth",
		"biz/dal",
	},
	"AuthUnauthenticated": {
		"biz/middleware",
		"biz/service/auth",
		"biz/handler/auth",
		"biz/app",
		"biz/handler/hostbridge",
		"biz/service/connector/github",
	},
	"AuthHostTokenRequired": {
		"biz/middleware",
		"biz/service/auth",
		"biz/handler/",
	},
	"AuthForbidden": {
		"biz/middleware",
		"biz/app",
		"biz/handler/",
		"biz/service/",
	},

	// Workspace domain
	"WorkspaceGitError": {
		"biz/service/workspace",
		"biz/handler/workspace",
	},
	"WorkspaceInvalidPath": {
		"biz/service/workspace",
		"biz/handler/workspace",
		"biz/service/workspacert",
		"biz/handler/workspacert",
		"biz/service/bot/memory",
		"biz/service/bot/workitem",
		"biz/service/session/visuals",
		"biz/service/session/journal",
		"biz/service/automation/browser",
		"biz/service/hostbridge",
		"biz/service/auth",
	},
	"WorkspacePathForbidden": {
		"biz/service/workspace",
		"biz/handler/workspace",
		"biz/service/workspacert",
		"biz/handler/workspacert",
		"biz/service/bot/memory",
		"biz/service/bot/workitem",
		"biz/service/session/visuals",
		"biz/service/session/journal",
		"biz/service/automation/browser",
		"biz/service/hostbridge",
		"biz/service/auth",
	},

	// Session domain
	"SessionRunCancelled": {
		"biz/service/session",
		"biz/handler/session",
		"biz/service/harness",
	},
	"SessionStopUnknown": {
		"biz/service/session",
		"biz/handler/session",
	},

	// Collab domain
	"CollabAlreadyResolved": {
		"biz/service/bot",
		"biz/handler/bot",
		"biz/service/session",
	},

	// Browser domain
	"BrowserDriverError": {
		"biz/service/automation",
		"biz/handler/automation",
	},

	// Connector domain
	"ConnectorAuthError": {
		"biz/service/connector",
		"biz/handler/connector",
		"biz/service/workspace/git",
		"biz/service/automation/browser",
	},

	// Harness domain
	"HarnessAuthRequired": {
		"biz/service/harness",
		"biz/handler/harness",
	},
	"HarnessModelUnavailable": {
		"biz/service/harness",
		"biz/handler/harness",
	},
	"HarnessContextOverflow": {
		"biz/service/harness",
		"biz/handler/harness",
	},
	"HarnessPolicyViolation": {
		"biz/service/harness",
		"biz/handler/harness",
		"biz/service/connector/core",
	},
	"HarnessExecutionError": {
		"biz/service/harness",
		"biz/handler/harness",
		"biz/service/session",
		"biz/service/orchestrate/automation",
	},

	// Host domain
	"HostUnavailable": {
		"biz/service/hostbridge",
		"biz/handler/hostbridge",
		"biz/service/automation",
	},
}

var httpErrorStatusConsts = map[string]bool{
	"StatusBadRequest":                    true,
	"StatusUnauthorized":                  true,
	"StatusPaymentRequired":               true,
	"StatusForbidden":                     true,
	"StatusNotFound":                      true,
	"StatusMethodNotAllowed":              true,
	"StatusNotAcceptable":                 true,
	"StatusRequestTimeout":                true,
	"StatusConflict":                      true,
	"StatusGone":                          true,
	"StatusLengthRequired":                true,
	"StatusPreconditionFailed":            true,
	"StatusRequestEntityTooLarge":         true,
	"StatusRequestURITooLong":             true,
	"StatusUnsupportedMediaType":          true,
	"StatusUnprocessableEntity":           true,
	"StatusLocked":                        true,
	"StatusTooManyRequests":               true,
	"StatusInternalServerError":           true,
	"StatusNotImplemented":                true,
	"StatusBadGateway":                    true,
	"StatusServiceUnavailable":            true,
	"StatusGatewayTimeout":                true,
	"StatusHTTPVersionNotSupported":       true,
	"StatusInsufficientStorage":           true,
	"StatusNetworkAuthenticationRequired": true,
}

// loadCatalogSpecs extracts the ordered list of registered Spec variable names
// from serverRoot/pkg/errno/catalog.go when present.
func loadCatalogSpecs(serverRoot string) ([]string, error) {
	catalogPath := filepath.Join(serverRoot, "pkg", "errno", "catalog.go")
	raw, err := os.ReadFile(catalogPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read pkg/errno/catalog.go: %w", err)
	}
	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, catalogPath, raw, 0)
	if err != nil {
		return nil, fmt.Errorf("parse pkg/errno/catalog.go: %w", err)
	}
	var specs []string
	for _, decl := range fileAST.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Values) != len(vs.Names) {
				continue
			}
			for i, name := range vs.Names {
				call, ok := vs.Values[i].(*ast.CallExpr)
				if !ok {
					continue
				}
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "register" {
					specs = append(specs, name.Name)
				}
			}
		}
	}
	return specs, nil
}

func isErrnoInfraPath(rel string) bool {
	return strings.HasPrefix(rel, "pkg/errno/") ||
		strings.HasPrefix(rel, "pkg/tracer/") ||
		strings.HasPrefix(rel, "cmd/idlgen/") ||
		strings.HasPrefix(rel, "cmd/archcheck/")
}

// checkUnregisteredErrnoRule forbids calling errno.New(...) or constructing
// errno.Spec / errno.Error composite literals outside server/pkg/errno/.
func checkUnregisteredErrnoRule(rel string, f *ast.File) (Finding, bool) {
	if strings.HasPrefix(rel, "pkg/errno/") || strings.HasPrefix(rel, "cmd/archcheck/") {
		return Finding{}, false
	}
	aliases := errnoImportAliases(f)
	if len(aliases) == 0 {
		return Finding{}, false
	}
	var details []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] && sel.Sel.Name == "New" {
					details = append(details, id.Name+".New(...)")
				}
			}
		case *ast.CompositeLit:
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] && (sel.Sel.Name == "Spec" || sel.Sel.Name == "Error") {
					details = append(details, id.Name+"."+sel.Sel.Name+"{...}")
				}
			}
		}
		return true
	})
	if len(details) == 0 {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleNoUnregisteredErrno,
		File:   rel,
		Count:  len(details),
		Detail: "forbidden unregistered errno construction outside pkg/errno: " + strings.Join(details, ", "),
	}, true
}

// checkErrnoOwnerBoundaryRule ensures non-common domain error codes are only
// referenced within their designated owner package prefixes.
func checkErrnoOwnerBoundaryRule(rel, pkgDir string, f *ast.File) []Finding {
	if isErrnoInfraPath(rel) {
		return nil
	}
	aliases := errnoImportAliases(f)
	if len(aliases) == 0 {
		return nil
	}
	var violations []string
	seen := make(map[string]struct{})
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || !aliases[id.Name] {
			return true
		}
		allowedPrefixes, restricted := nonCommonSpecOwners[sel.Sel.Name]
		if !restricted {
			return true
		}
		if matchesAnyPkgPrefix(pkgDir, allowedPrefixes) {
			return true
		}
		if _, dup := seen[sel.Sel.Name]; !dup {
			seen[sel.Sel.Name] = struct{}{}
			violations = append(violations, sel.Sel.Name)
		}
		return true
	})
	if len(violations) == 0 {
		return nil
	}
	return []Finding{{
		Rule:   ruleErrnoOwnerBoundary,
		File:   rel,
		Count:  len(violations),
		Detail: fmt.Sprintf("package %q references non-owned domain errno spec(s): %s", pkgDir, strings.Join(violations, ", ")),
	}}
}

func matchesAnyPkgPrefix(pkgDir string, allowed []string) bool {
	for _, prefix := range allowed {
		clean := strings.TrimSuffix(prefix, "/")
		if pkgDir == clean || strings.HasPrefix(pkgDir, clean+"/") {
			return true
		}
	}
	return false
}

// recordErrnoSpecUsage increments production reference counts for all
// errno.<SpecName> selectors in f for the no-orphan-errno check.
func recordErrnoSpecUsage(rel string, f *ast.File, counts map[string]int) {
	if isErrnoInfraPath(rel) {
		return
	}
	aliases := errnoImportAliases(f)
	if len(aliases) == 0 {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] {
			counts[sel.Sel.Name]++
		}
		return true
	})
}

// checkNoRawHTTPErrorWriteRule forbids handlers and routers from bypassing
// pack.Error / middleware.WriteError to write 4xx/5xx responses directly.
func checkNoRawHTTPErrorWriteRule(rel string, f *ast.File) (Finding, bool) {
	if !strings.HasPrefix(rel, "biz/handler/") && !strings.HasPrefix(rel, "biz/router/") {
		return Finding{}, false
	}
	var bad []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "WriteInternalError" {
			bad = append(bad, "WriteInternalError")
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if sel.Sel.Name == "WriteInternalError" {
			bad = append(bad, "WriteInternalError")
			return true
		}
		switch sel.Sel.Name {
		case "JSON", "AbortWithStatusJSON", "String", "Data", "AbortWithStatus":
			if len(call.Args) > 0 && isHTTPErrorStatusExpr(call.Args[0]) {
				bad = append(bad, sel.Sel.Name+"(4xx/5xx)")
			}
		}
		return true
	})
	if len(bad) == 0 {
		return Finding{}, false
	}
	return Finding{
		Rule:   ruleNoRawHTTPErrorWrite,
		File:   rel,
		Count:  len(bad),
		Detail: "handler/router must use pack.Error or middleware.WriteError instead of raw error write: " + strings.Join(bad, ", "),
	}, true
}

func isHTTPErrorStatusExpr(expr ast.Expr) bool {
	switch v := expr.(type) {
	case *ast.BasicLit:
		if v.Kind == token.INT {
			n, err := strconv.Atoi(v.Value)
			return err == nil && n >= 400 && n <= 599
		}
	case *ast.SelectorExpr:
		return httpErrorStatusConsts[v.Sel.Name]
	}
	return false
}

func errnoImportAliases(f *ast.File) map[string]bool {
	aliases := make(map[string]bool)
	for _, imp := range f.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if impPath != "github.com/LunaY77/ello/server/pkg/errno" {
			continue
		}
		if imp.Name != nil && imp.Name.Name != "" && imp.Name.Name != "_" && imp.Name.Name != "." {
			aliases[imp.Name.Name] = true
		} else {
			aliases["errno"] = true
		}
	}
	return aliases
}
