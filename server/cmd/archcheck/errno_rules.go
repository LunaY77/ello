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
	ruleErrnoClientSync     = "errno-client-sync"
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
			"biz/service/peer",
			"biz/handler/peer",
			"biz/dal",
		},
	},
	"AuthUnauthenticated": {
		code: "auth.unauthenticated",
		allowed: []string{
			"biz/middleware",
			"biz/service/auth",
			"biz/handler/auth",
			"biz/service/peer",
			"biz/handler/peer",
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
			"biz/service/peer",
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
			"biz/service/peer",
			"biz/handler/peer",
		},
	},

	// Collab domain
	"CollabAlreadyResolved": {
		code: "collab.already_resolved",
		allowed: []string{
			"biz/service/bot",
			"biz/handler/bot",
			"biz/service/session",
			"biz/service/peer",
			"biz/handler/peer",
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
			"biz/service/peer",
			"biz/handler/peer",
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

const clientErrorsRelPath = "client/packages/app/src/lib/errors.ts"

// allowedClientLocalErrorKeys lists the sole client-only computed constant key
// permitted in MESSAGES / MESSAGES_EN alongside the 35 server errno codes.
var allowedClientLocalErrorKeys = map[string]bool{
	"DESKTOP_NOT_ELECTRON_CODE": true,
}

// checkErrnoClientSync enforces 100% bidirectional alignment between all
// registered domain.reason codes in server/pkg/errno and both bilingual
// dictionaries (MESSAGES and MESSAGES_EN) in client/packages/app/src/lib/errors.ts:
//   - Every registered server code must appear in both MESSAGES and MESSAGES_EN.
//   - No unregistered or retired error key may linger in either dictionary.
func checkErrnoClientSync(repoRoot, serverRoot string) []Finding {
	wantCodes, err := expectedErrnoCodes(serverRoot)
	if err != nil {
		return []Finding{{
			Rule:   ruleErrnoClientSync,
			File:   "pkg/errno/catalog.go",
			Count:  1,
			Detail: err.Error(),
		}}
	}

	fullPath := filepath.Join(repoRoot, filepath.FromSlash(clientErrorsRelPath))
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		return []Finding{{
			Rule:   ruleErrnoClientSync,
			File:   clientErrorsRelPath,
			Count:  1,
			Detail: fmt.Sprintf("read %s: %v", clientErrorsRelPath, err),
		}}
	}

	src := string(raw)
	var findings []Finding
	for _, dictName := range []string{"MESSAGES", "MESSAGES_EN"} {
		body, ok := extractTSObjectLiteral(src, dictName)
		if !ok {
			findings = append(findings, Finding{
				Rule:   ruleErrnoClientSync,
				File:   clientErrorsRelPath,
				Count:  1,
				Detail: fmt.Sprintf("missing bilingual error catalog dictionary %s", dictName),
			})
			continue
		}
		entries, parseErr := parseTSObjectKeys(body)
		if parseErr != nil {
			findings = append(findings, Finding{
				Rule:   ruleErrnoClientSync,
				File:   clientErrorsRelPath,
				Count:  1,
				Detail: fmt.Sprintf("parse %s: %v", dictName, parseErr),
			})
			continue
		}
		findings = append(findings, diffClientErrorCatalog(dictName, wantCodes, entries)...)
	}
	return findings
}

func expectedErrnoCodes(serverRoot string) (map[string]bool, error) {
	catalogSpecs, err := loadCatalogSpecs(serverRoot)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool)
	if len(catalogSpecs) > 0 {
		for _, cs := range catalogSpecs {
			if cs.code != "" {
				want[cs.code] = true
			}
		}
	} else {
		for _, sp := range errno.All() {
			want[sp.Code] = true
		}
	}
	return want, nil
}

type tsObjectKeyEntry struct {
	key      string
	computed bool
}

func diffClientErrorCatalog(dictName string, wantCodes map[string]bool, entries []tsObjectKeyEntry) []Finding {
	seen := make(map[string]bool, len(entries))
	var findings []Finding
	for _, entry := range entries {
		if entry.computed {
			if !allowedClientLocalErrorKeys[entry.key] {
				findings = append(findings, Finding{
					Rule:   ruleErrnoClientSync,
					File:   clientErrorsRelPath,
					Count:  1,
					Detail: fmt.Sprintf("%s contains disallowed computed error key [%s]", dictName, entry.key),
				})
			}
			continue
		}
		if seen[entry.key] {
			findings = append(findings, Finding{
				Rule:   ruleErrnoClientSync,
				File:   clientErrorsRelPath,
				Count:  1,
				Detail: fmt.Sprintf("%s contains duplicate error key %q", dictName, entry.key),
			})
			continue
		}
		seen[entry.key] = true
		if !wantCodes[entry.key] {
			findings = append(findings, Finding{
				Rule:   ruleErrnoClientSync,
				File:   clientErrorsRelPath,
				Count:  1,
				Detail: fmt.Sprintf("%s contains unregistered error key %q", dictName, entry.key),
			})
		}
	}
	for code := range wantCodes {
		if !seen[code] {
			findings = append(findings, Finding{
				Rule:   ruleErrnoClientSync,
				File:   clientErrorsRelPath,
				Count:  1,
				Detail: fmt.Sprintf("%s is missing registered errno code %q", dictName, code),
			})
		}
	}
	return findings
}

// extractTSObjectLiteral locates `const <name>... = { ... }` in TypeScript
// source and returns the raw text inside its outer braces while respecting
// string literals, template literals, and line/block comments.
func extractTSObjectLiteral(src, constName string) (string, bool) {
	declPrefix := "const " + constName
	offset := 0
	for {
		idx := strings.Index(src[offset:], declPrefix)
		if idx < 0 {
			return "", false
		}
		pos := offset + idx
		afterName := pos + len(declPrefix)
		if afterName < len(src) && isTSIdentContinue(src[afterName]) {
			offset = afterName
			continue
		}
		eqRel := strings.IndexByte(src[afterName:], '=')
		if eqRel < 0 {
			return "", false
		}
		openPos := afterName + eqRel + 1
		for openPos < len(src) && (src[openPos] == ' ' || src[openPos] == '\t' || src[openPos] == '\n' || src[openPos] == '\r') {
			openPos++
		}
		if openPos >= len(src) || src[openPos] != '{' {
			offset = afterName
			continue
		}
		endPos := findMatchingTSBrace(src, openPos)
		if endPos < 0 {
			return "", false
		}
		return src[openPos+1 : endPos], true
	}
}

func findMatchingTSBrace(src string, openPos int) int {
	depth := 0
	i := openPos
	for i < len(src) {
		ch := src[i]
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i = skipToEndOfLine(src, i+2)
				continue
			}
			if src[i+1] == '*' {
				i = skipTSBlockComment(src, i+2)
				continue
			}
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			i = skipTSQuoted(src, i)
			continue
		}
		switch ch {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

// parseTSObjectKeys scans top-level property keys inside a flat TypeScript
// object literal body. It handles single-quoted, double-quoted, bare identifier,
// and bracketed computed keys while skipping comments and property values.
func parseTSObjectKeys(body string) ([]tsObjectKeyEntry, error) {
	var out []tsObjectKeyEntry
	i := 0
	for i < len(body) {
		i = skipTSWhitespaceAndComments(body, i)
		if i >= len(body) {
			break
		}
		if body[i] == ',' {
			i++
			continue
		}

		var entry tsObjectKeyEntry
		switch body[i] {
		case '\'', '"':
			quote := body[i]
			end := skipTSQuoted(body, i)
			if end <= i+1 || end > len(body) || body[end-1] != quote {
				return nil, fmt.Errorf("unterminated quoted key near offset %d", i)
			}
			entry = tsObjectKeyEntry{key: body[i+1 : end-1]}
			i = end
		case '[':
			closeIdx := strings.IndexByte(body[i+1:], ']')
			if closeIdx < 0 {
				return nil, fmt.Errorf("unterminated computed key near offset %d", i)
			}
			entry = tsObjectKeyEntry{
				key:      strings.TrimSpace(body[i+1 : i+1+closeIdx]),
				computed: true,
			}
			i = i + 1 + closeIdx + 1
		default:
			start := i
			for i < len(body) && isTSIdentContinue(body[i]) {
				i++
			}
			if i == start {
				return nil, fmt.Errorf("unexpected token %q near offset %d", string(body[i]), i)
			}
			entry = tsObjectKeyEntry{key: body[start:i]}
		}

		i = skipTSWhitespaceAndComments(body, i)
		if i >= len(body) || body[i] != ':' {
			return nil, fmt.Errorf("expected ':' after key %q", entry.key)
		}
		i++
		out = append(out, entry)

		// Advance past the property value to the next top-level comma.
		i = skipTSPropertyValue(body, i)
	}
	return out, nil
}

func skipTSPropertyValue(s string, i int) int {
	depth := 0
	for i < len(s) {
		ch := s[i]
		if ch == '/' && i+1 < len(s) {
			if s[i+1] == '/' {
				i = skipToEndOfLine(s, i+2)
				continue
			}
			if s[i+1] == '*' {
				i = skipTSBlockComment(s, i+2)
				continue
			}
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			i = skipTSQuoted(s, i)
			continue
		}
		switch ch {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return i
}

func skipTSWhitespaceAndComments(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			i++
		case '/':
			if i+1 < len(s) && s[i+1] == '/' {
				i = skipToEndOfLine(s, i+2)
			} else if i+1 < len(s) && s[i+1] == '*' {
				i = skipTSBlockComment(s, i+2)
			} else {
				return i
			}
		default:
			return i
		}
	}
	return i
}

func skipToEndOfLine(s string, i int) int {
	for i < len(s) && s[i] != '\n' {
		i++
	}
	return i
}

func skipTSBlockComment(s string, i int) int {
	for i+1 < len(s) {
		if s[i] == '*' && s[i+1] == '/' {
			return i + 2
		}
		i++
	}
	return len(s)
}

func skipTSQuoted(s string, start int) int {
	quote := s[start]
	i := start + 1
	for i < len(s) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		i++
	}
	return len(s)
}

func isTSIdentContinue(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') ||
		(ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') ||
		ch == '_' || ch == '$'
}
