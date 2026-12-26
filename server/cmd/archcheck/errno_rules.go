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

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	ruleNoUnregisteredErrno = "no-unregistered-errno"
	ruleErrnoOwnerBoundary  = "errno-owner-boundary"
	ruleNoRawHTTPErrorWrite = "no-raw-http-error-write"
	ruleNoOrphanErrno       = "no-orphan-errno"
)

type specOwnerRule struct {
	code    string
	allowed []string
}

type catalogSpec struct {
	name  string
	code  string
	owner string
}

// nonCommonSpecOwners maps every non-common registered errno.Spec identifier to
// its canonical domain.reason code and the exact package directory prefixes
// permitted to reference it in production code. checkErrnoOwnerCompleteness
// verifies fail-closed that every non-common spec in errno.All() and
// pkg/errno/catalog.go appears in this table.
var nonCommonSpecOwners = map[string]specOwnerRule{
	// Auth domain
	"AuthPairingInvalid": {
		code: "auth.pairing_invalid",
		allowed: []string{
			"biz/service/auth",
			"biz/handler/auth",
			"biz/dal",
		},
	},
	"AuthUnauthenticated": {
		code: "auth.unauthenticated",
		allowed: []string{
			"biz/middleware",
			"biz/service/auth",
			"biz/handler/auth",
			"biz/app",
			"biz/handler/hostbridge",
			"biz/service/connector/github",
		},
	},
	"AuthHostTokenRequired": {
		code: "auth.host_token_required",
		allowed: []string{
			"biz/middleware",
			"biz/service/auth",
			"biz/handler/",
		},
	},
	"AuthForbidden": {
		code: "auth.forbidden",
		allowed: []string{
			"biz/middleware",
			"biz/app",
			"biz/handler/",
			"biz/service/",
		},
	},

	// Workspace domain
	"WorkspaceGitError": {
		code: "workspace.git_error",
		allowed: []string{
			"biz/service/workspace",
			"biz/handler/workspace",
		},
	},
	"WorkspaceInvalidPath": {
		code: "workspace.invalid_path",
		allowed: []string{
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
	},
	"WorkspacePathForbidden": {
		code: "workspace.path_forbidden",
		allowed: []string{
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
	},

	// Session domain
	"SessionRunCancelled": {
		code: "session.run_cancelled",
		allowed: []string{
			"biz/service/session",
			"biz/handler/session",
			"biz/service/harness",
		},
	},
	"SessionStopUnknown": {
		code: "session.stop_unknown",
		allowed: []string{
			"biz/service/session",
			"biz/handler/session",
		},
	},

	// Collab domain
	"CollabAlreadyResolved": {
		code: "collab.already_resolved",
		allowed: []string{
			"biz/service/bot",
			"biz/handler/bot",
			"biz/service/session",
		},
	},

	// Browser domain
	"BrowserDriverError": {
		code: "browser.driver_error",
		allowed: []string{
			"biz/service/automation",
			"biz/handler/automation",
		},
	},

	// Connector domain
	"ConnectorAuthError": {
		code: "connector.auth_error",
		allowed: []string{
			"biz/service/connector",
			"biz/handler/connector",
			"biz/service/workspace/git",
			"biz/service/automation/browser",
		},
	},

	// Harness domain
	"HarnessAuthRequired": {
		code: "harness.auth_required",
		allowed: []string{
			"biz/service/harness",
			"biz/handler/harness",
		},
	},
	"HarnessModelUnavailable": {
		code: "harness.model_unavailable",
		allowed: []string{
			"biz/service/harness",
			"biz/handler/harness",
		},
	},
	"HarnessContextOverflow": {
		code: "harness.context_overflow",
		allowed: []string{
			"biz/service/harness",
			"biz/handler/harness",
		},
	},
	"HarnessPolicyViolation": {
		code: "harness.policy_violation",
		allowed: []string{
			"biz/service/harness",
			"biz/handler/harness",
			"biz/service/connector/core",
		},
	},
	"HarnessExecutionError": {
		code: "harness.execution_error",
		allowed: []string{
			"biz/service/harness",
			"biz/handler/harness",
			"biz/service/session",
			"biz/service/orchestrate/automation",
		},
	},

	// Host domain
	"HostUnavailable": {
		code: "host.unavailable",
		allowed: []string{
			"biz/service/hostbridge",
			"biz/handler/hostbridge",
			"biz/service/automation",
		},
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

// loadCatalogSpecs extracts the ordered list of registered Spec declarations
// (variable name, domain.reason code, and domain owner) from
// serverRoot/pkg/errno/catalog.go when present.
func loadCatalogSpecs(serverRoot string) ([]catalogSpec, error) {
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
	var specs []catalogSpec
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
					code, owner := parseCatalogSpecLiteral(call)
					specs = append(specs, catalogSpec{
						name:  name.Name,
						code:  code,
						owner: owner,
					})
				}
			}
		}
	}
	return specs, nil
}

func parseCatalogSpecLiteral(call *ast.CallExpr) (code, owner string) {
	if len(call.Args) == 0 {
		return "", ""
	}
	lit, ok := call.Args[0].(*ast.CompositeLit)
	if !ok {
		return "", ""
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		switch key.Name {
		case "Code":
			if bl, ok := kv.Value.(*ast.BasicLit); ok && bl.Kind == token.STRING {
				if unq, err := strconv.Unquote(bl.Value); err == nil {
					code = unq
				}
			}
		case "Owner":
			switch v := kv.Value.(type) {
			case *ast.BasicLit:
				if v.Kind == token.STRING {
					if unq, err := strconv.Unquote(v.Value); err == nil {
						owner = unq
					}
				}
			case *ast.Ident:
				owner = domainIdentToName(v.Name)
			}
		}
	}
	if owner == "" && strings.Contains(code, ".") {
		owner = strings.SplitN(code, ".", 2)[0]
	}
	return code, owner
}

func domainIdentToName(ident string) string {
	if strings.HasPrefix(ident, "Domain") && len(ident) > len("Domain") {
		return strings.ToLower(ident[len("Domain"):])
	}
	return ""
}

// checkErrnoOwnerCompleteness enforces fail-closed coverage of nonCommonSpecOwners
// against both the compiled errno.All() catalog and any parsed pkg/errno/catalog.go
// declarations, ensuring newly added non-common error specs cannot silently bypass
// owner-boundary restrictions.
func checkErrnoOwnerCompleteness(catalogSpecs []catalogSpec, allSpecs []errno.Spec, owners map[string]specOwnerRule) []Finding {
	mappedCodes := make(map[string]bool, len(owners))
	for _, rule := range owners {
		if rule.code != "" {
			mappedCodes[rule.code] = true
		}
	}
	var findings []Finding
	for _, sp := range allSpecs {
		if sp.Owner == errno.DomainCommon {
			continue
		}
		if !mappedCodes[sp.Code] {
			findings = append(findings, Finding{
				Rule:   ruleErrnoOwnerBoundary,
				File:   "cmd/archcheck/errno_rules.go",
				Count:  1,
				Detail: fmt.Sprintf("registered non-common errno code %q (owner %q) is missing from nonCommonSpecOwners", sp.Code, sp.Owner),
			})
		}
	}
	for _, cs := range catalogSpecs {
		if cs.owner == "" || cs.owner == string(errno.DomainCommon) {
			continue
		}
		if _, ok := owners[cs.name]; !ok {
			findings = append(findings, Finding{
				Rule:   ruleErrnoOwnerBoundary,
				File:   "pkg/errno/catalog.go",
				Count:  1,
				Detail: fmt.Sprintf("catalog non-common spec errno.%s (%q, owner %q) is missing from nonCommonSpecOwners", cs.name, cs.code, cs.owner),
			})
		}
	}
	return findings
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
	aliases, _ := errnoImportAliases(f)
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
// referenced within their designated owner package prefixes and rejects dot
// imports of pkg/errno that would bypass selector-based AST enforcement.
func checkErrnoOwnerBoundaryRule(rel, pkgDir string, f *ast.File) []Finding {
	if isErrnoInfraPath(rel) {
		return nil
	}
	aliases, hasDotImport := errnoImportAliases(f)
	var findings []Finding
	if hasDotImport {
		findings = append(findings, Finding{
			Rule:   ruleErrnoOwnerBoundary,
			File:   rel,
			Count:  1,
			Detail: `dot-import of "github.com/LunaY77/ello/server/pkg/errno" is forbidden`,
		})
	}
	if len(aliases) == 0 {
		return findings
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
		rule, restricted := nonCommonSpecOwners[sel.Sel.Name]
		if !restricted {
			return true
		}
		if matchesAnyPkgPrefix(pkgDir, rule.allowed) {
			return true
		}
		if _, dup := seen[sel.Sel.Name]; !dup {
			seen[sel.Sel.Name] = struct{}{}
			violations = append(violations, sel.Sel.Name)
		}
		return true
	})
	if len(violations) > 0 {
		findings = append(findings, Finding{
			Rule:   ruleErrnoOwnerBoundary,
			File:   rel,
			Count:  len(violations),
			Detail: fmt.Sprintf("package %q references non-owned domain errno spec(s): %s", pkgDir, strings.Join(violations, ", ")),
		})
	}
	return findings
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
	aliases, _ := errnoImportAliases(f)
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

func errnoImportAliases(f *ast.File) (aliases map[string]bool, hasDotImport bool) {
	aliases = make(map[string]bool)
	for _, imp := range f.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if impPath != "github.com/LunaY77/ello/server/pkg/errno" {
			continue
		}
		if imp.Name != nil {
			switch imp.Name.Name {
			case ".":
				hasDotImport = true
			case "_":
				continue
			case "":
				aliases["errno"] = true
			default:
				aliases[imp.Name.Name] = true
			}
			continue
		}
		aliases["errno"] = true
	}
	return aliases, hasDotImport
}
