package main

import (
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/LunaY77/ello/server/biz/middleware"
)

type diRouterTarget struct {
	routerDir      string
	pkgName        string
	fileName       string
	ifaceName      string
	registerPrefix string
	isPublic       bool
}

func (t diRouterTarget) outputFileName() string {
	if t.fileName != "" {
		return t.fileName
	}
	return "routes_gen.go"
}

func (t diRouterTarget) handlerInterfaceName() string {
	if t.ifaceName != "" {
		return t.ifaceName
	}
	return "ServiceHandler"
}

func (t diRouterTarget) registerFuncPrefix() string {
	if t.registerPrefix != "" {
		return t.registerPrefix
	}
	return "Register"
}

// diRouterTargets maps every service proto file under idl/ to its generated
// strongly typed DI router package under server/biz/router/.
var diRouterTargets = map[string]diRouterTarget{
	"public/auth.proto": {
		routerDir: "biz/router/auth",
		pkgName:   "auth",
		isPublic:  true,
	},
	"public/automation.proto": {
		routerDir: "biz/router/automation",
		pkgName:   "automation",
		isPublic:  true,
	},
	"public/bot.proto": {
		routerDir: "biz/router/bot",
		pkgName:   "bot",
		isPublic:  true,
	},
	"public/connector.proto": {
		routerDir: "biz/router/connector",
		pkgName:   "connector",
		isPublic:  true,
	},
	"public/harness.proto": {
		routerDir: "biz/router/harness",
		pkgName:   "harness",
		isPublic:  true,
	},
	"public/hostbridge.proto": {
		routerDir: "biz/router/hostbridge",
		pkgName:   "hostbridge",
		isPublic:  true,
	},
	"public/orchestrate.proto": {
		routerDir: "biz/router/orchestrate",
		pkgName:   "orchestrate",
		isPublic:  true,
	},
	"public/session.proto": {
		routerDir: "biz/router/session",
		pkgName:   "session",
		isPublic:  true,
	},
	"public/workspace_git.proto": {
		routerDir: "biz/router/workspace",
		pkgName:   "workspace",
		isPublic:  true,
	},
	"public/workspace_runtime.proto": {
		routerDir: "biz/router/workspacert",
		pkgName:   "workspacert",
		isPublic:  true,
	},
	"internal/agent_bridge.proto": {
		routerDir: "biz/router/agentbridge",
		pkgName:   "agentbridge",
	},
	"internal/automation_bridge.proto": {
		routerDir:      "biz/router/automation",
		pkgName:        "automation",
		fileName:       "internal_routes_gen.go",
		ifaceName:      "InternalServiceHandler",
		registerPrefix: "RegisterInternal",
	},
	"internal/connector_bridge.proto": {
		routerDir:      "biz/router/connector",
		pkgName:        "connector",
		fileName:       "internal_routes_gen.go",
		ifaceName:      "InternalServiceHandler",
		registerPrefix: "RegisterInternal",
	},
	"internal/orchestrate_bridge.proto": {
		routerDir:      "biz/router/orchestrate",
		pkgName:        "orchestrate",
		fileName:       "internal_routes_gen.go",
		ifaceName:      "InternalServiceHandler",
		registerPrefix: "RegisterInternal",
	},
}

var allowedRouteRoles = map[string]string{
	string(middleware.RoleLocalAdmin):    "middleware.RoleLocalAdmin",
	string(middleware.RoleUIClient):      "middleware.RoleUIClient",
	string(middleware.RoleExecutionNode): "middleware.RoleExecutionNode",
	string(middleware.RoleAgentRun):      "middleware.RoleAgentRun",
}

var allowedRouteScopes = map[string]string{
	middleware.ScopeAPIRead:            "middleware.ScopeAPIRead",
	middleware.ScopeAPIWrite:           "middleware.ScopeAPIWrite",
	middleware.ScopeHostBridge:         "middleware.ScopeHostBridge",
	middleware.ScopeHostArtifactUpload: "middleware.ScopeHostArtifactUpload",
	middleware.ScopeAuthWhoAmI:         "middleware.ScopeAuthWhoAmI",
	middleware.ScopeBotsRead:           "middleware.ScopeBotsRead",
	middleware.ScopeBotsSoulRead:       "middleware.ScopeBotsSoulRead",
	middleware.ScopeProjectsRead:       "middleware.ScopeProjectsRead",
	middleware.ScopeSessionsRead:       "middleware.ScopeSessionsRead",
	middleware.ScopeItemsRead:          "middleware.ScopeItemsRead",
	middleware.ScopeItemsWrite:         "middleware.ScopeItemsWrite",
	middleware.ScopeMemoryRead:         "middleware.ScopeMemoryRead",
	middleware.ScopeMemoryWrite:        "middleware.ScopeMemoryWrite",
	middleware.ScopeAutomationsRead:    "middleware.ScopeAutomationsRead",
	middleware.ScopeAutomationsWrite:   "middleware.ScopeAutomationsWrite",
	middleware.ScopeWorktreesRead:      "middleware.ScopeWorktreesRead",
	middleware.ScopeWorktreesWrite:     "middleware.ScopeWorktreesWrite",
	middleware.ScopeWorkbenchRead:      "middleware.ScopeWorkbenchRead",
	middleware.ScopeWorkbenchWrite:     "middleware.ScopeWorkbenchWrite",
	middleware.ScopeWorkbenchFocus:     "middleware.ScopeWorkbenchFocus",
	middleware.ScopeGitHubRead:         "middleware.ScopeGitHubRead",
	middleware.ScopeGitHubWrite:        "middleware.ScopeGitHubWrite",
	middleware.ScopeMailAccess:         "middleware.ScopeMailAccess",
	middleware.ScopeDelegateAccess:     "middleware.ScopeDelegateAccess",
	middleware.ScopeWaitAccess:         "middleware.ScopeWaitAccess",
}

var allowedStreamChannels = map[string]struct{}{
	"events":      {},
	"session":     {},
	"terminal":    {},
	"host_bridge": {},
}

type diRouteEntry struct {
	Name       string
	HTTPMethod string
	Path       string
	Auth       protoRouteAuth
}

func runHzModel(serverDir, relIDLR, relIDLDir, relThirdParty string) error {
	args := []string{
		"model",
		"-idl", relIDLR,
		"-I", filepath.ToSlash(relIDLDir),
		"-I", filepath.ToSlash(relThirdParty),
		"--model_dir", "biz/model",
		"--snake_tag",
	}
	cmd := exec.Command("hz", args...)
	cmd.Dir = serverDir
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		return fmt.Errorf("hz model %s failed: %w\n%s", relIDLR, err, text)
	}
	if strings.Contains(text, "[ERROR]") || strings.Contains(text, "can not load") {
		return fmt.Errorf("hz model %s reported error:\n%s", relIDLR, text)
	}
	return nil
}

func generateDIRouters(serverDir, idlDir, thirdPartyDir string, serviceProtos []string) error {
	for _, p := range serviceProtos {
		rel, err := filepath.Rel(idlDir, p)
		if err != nil {
			return err
		}
		if _, ok := diRouterTargets[filepath.ToSlash(rel)]; !ok {
			return fmt.Errorf("unmapped service proto %q: add it to diRouterTargets", filepath.ToSlash(rel))
		}
	}
	if len(serviceProtos) == 0 {
		return nil
	}

	fds, err := loadFileDescriptorSet(idlDir, thirdPartyDir, serviceProtos)
	if err != nil {
		return err
	}
	for _, f := range fds.GetFile() {
		target, ok := diRouterTargets[filepath.ToSlash(f.GetName())]
		if !ok {
			continue
		}
		src, err := renderDIRouterGo(f, target)
		if err != nil {
			return err
		}
		outPath := filepath.Join(serverDir, filepath.FromSlash(target.routerDir), target.outputFileName())
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(outPath, src, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func renderDIRouterGo(f *descriptorpb.FileDescriptorProto, target diRouterTarget) ([]byte, error) {
	protoFile := filepath.ToSlash(f.GetName())
	var routes []diRouteEntry
	svcName := "Service"
	for _, svc := range f.GetService() {
		svcName = svc.GetName()
		for _, m := range svc.GetMethod() {
			httpMethod, routePath, ok := extractMethodRoute(m.GetOptions())
			if !ok {
				continue
			}
			var authPolicy protoRouteAuth
			if target.isPublic {
				parsed, err := extractMethodRouteAuth(m.GetOptions())
				if err != nil {
					return nil, fmt.Errorf("idl/%s rpc %s: %w", protoFile, m.GetName(), err)
				}
				if err := validatePublicRouteAuth(protoFile, m.GetName(), parsed); err != nil {
					return nil, err
				}
				authPolicy = parsed
			}
			routes = append(routes, diRouteEntry{
				Name:       m.GetName(),
				HTTPMethod: httpMethod,
				Path:       routePath,
				Auth:       authPolicy,
			})
		}
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Name < routes[j].Name })
	mountRoutes := append([]diRouteEntry(nil), routes...)
	sort.Slice(mountRoutes, func(i, j int) bool { return compareMountOrder(mountRoutes[i], mountRoutes[j]) < 0 })

	ifaceName := target.handlerInterfaceName()
	regPrefix := target.registerFuncPrefix()

	var b strings.Builder
	fmt.Fprintf(&b, "// Code generated by server/cmd/idlgen from idl/%s. DO NOT EDIT.\n\n", protoFile)
	fmt.Fprintf(&b, "package %s\n\n", target.pkgName)
	b.WriteString("import (\n")
	b.WriteString("\t\"context\"\n\n")
	b.WriteString("\t\"github.com/cloudwego/hertz/pkg/app\"\n")
	b.WriteString("\t\"github.com/cloudwego/hertz/pkg/route\"\n")
	if target.isPublic {
		b.WriteString("\n\t\"github.com/LunaY77/ello/server/biz/middleware\"\n")
	}
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %s defines the strongly typed Hertz handler contract for %s.\n", ifaceName, svcName)
	fmt.Fprintf(&b, "type %s interface {\n", ifaceName)
	for _, rt := range routes {
		fmt.Fprintf(&b, "\t%s(ctx context.Context, c *app.RequestContext)\n", rt.Name)
	}
	b.WriteString("}\n\n")

	if target.isPublic {
		writePublicRouteAuthSection(&b, svcName, protoFile, ifaceName, routes)
	}

	fmt.Fprintf(&b, "// %s mounts all %s routes onto r with optional common middleware.\n", regPrefix, svcName)
	fmt.Fprintf(&b, "func %s(r route.IRouter, h %s, mw ...app.HandlerFunc) {\n", regPrefix, ifaceName)
	fmt.Fprintf(&b, "\t%sWithMiddleware(r, h, nil, mw...)\n", regPrefix)
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "// %sWithMiddleware mounts all %s routes onto r, applying commonMW\n", regPrefix, svcName)
	b.WriteString("// followed by any per-operation middleware returned by routeMW.\n")
	fmt.Fprintf(&b, "func %sWithMiddleware(\n", regPrefix)
	b.WriteString("\tr route.IRouter,\n")
	fmt.Fprintf(&b, "\th %s,\n", ifaceName)
	b.WriteString("\trouteMW func(method string) []app.HandlerFunc,\n")
	b.WriteString("\tcommonMW ...app.HandlerFunc,\n")
	b.WriteString(") {\n")
	b.WriteString("\tmount := func(httpMethod, routePath, op string, fn app.HandlerFunc) {\n")
	b.WriteString("\t\tchain := make([]app.HandlerFunc, 0, len(commonMW)+4)\n")
	b.WriteString("\t\tchain = append(chain, commonMW...)\n")
	b.WriteString("\t\tif routeMW != nil {\n")
	b.WriteString("\t\t\tchain = append(chain, routeMW(op)...)\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t\tchain = append(chain, fn)\n")
	b.WriteString("\t\tr.Handle(httpMethod, routePath, chain...)\n")
	b.WriteString("\t}\n")
	for _, rt := range mountRoutes {
		fmt.Fprintf(&b, "\tmount(%q, %q, %q, h.%s)\n", rt.HTTPMethod, rt.Path, rt.Name, rt.Name)
	}
	b.WriteString("}\n")

	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return nil, fmt.Errorf("gofmt generated %s: %w\n%s", target.outputFileName(), err, b.String())
	}
	return formatted, nil
}

// validatePublicRouteAuth enforces zero-omission, known-role, known-scope, and
// non-contradictory auth declarations for every RPC in idl/public/*.proto.
func validatePublicRouteAuth(protoFile, rpcName string, auth protoRouteAuth) error {
	if !auth.Present {
		return fmt.Errorf("idl/%s rpc %s: missing required option (ello.auth.route_auth)", protoFile, rpcName)
	}
	if auth.MaxBodyBytes < 0 {
		return fmt.Errorf("idl/%s rpc %s: route_auth.max_body_bytes must be non-negative (got %d)", protoFile, rpcName, auth.MaxBodyBytes)
	}
	if auth.Public {
		if len(auth.Roles) > 0 {
			return fmt.Errorf("idl/%s rpc %s: public route must not declare roles", protoFile, rpcName)
		}
		if strings.TrimSpace(auth.Scope) != "" {
			return fmt.Errorf("idl/%s rpc %s: public route must not declare scope %q", protoFile, rpcName, auth.Scope)
		}
		if strings.TrimSpace(auth.StreamChannel) != "" {
			return fmt.Errorf("idl/%s rpc %s: public route must not declare stream_channel %q", protoFile, rpcName, auth.StreamChannel)
		}
		if auth.Idempotent {
			return fmt.Errorf("idl/%s rpc %s: public route must not declare idempotent=true", protoFile, rpcName)
		}
		return nil
	}
	if len(auth.Roles) == 0 {
		return fmt.Errorf("idl/%s rpc %s: route_auth must declare non-empty roles or explicit public: true", protoFile, rpcName)
	}
	if auth.DrainGuard {
		return fmt.Errorf("idl/%s rpc %s: route_auth.drain_guard is only valid when public: true", protoFile, rpcName)
	}
	seenRoles := make(map[string]struct{}, len(auth.Roles))
	for _, r := range auth.Roles {
		if _, ok := allowedRouteRoles[r]; !ok {
			return fmt.Errorf("idl/%s rpc %s: unknown route_auth role %q", protoFile, rpcName, r)
		}
		if _, dup := seenRoles[r]; dup {
			return fmt.Errorf("idl/%s rpc %s: duplicate route_auth role %q", protoFile, rpcName, r)
		}
		seenRoles[r] = struct{}{}
	}
	if auth.Scope != "" {
		if _, ok := allowedRouteScopes[auth.Scope]; !ok {
			return fmt.Errorf("idl/%s rpc %s: unknown route_auth scope %q", protoFile, rpcName, auth.Scope)
		}
	}
	if auth.StreamChannel != "" {
		if _, ok := allowedStreamChannels[auth.StreamChannel]; !ok {
			return fmt.Errorf("idl/%s rpc %s: unknown route_auth stream_channel %q", protoFile, rpcName, auth.StreamChannel)
		}
	}
	return nil
}

func writePublicRouteAuthSection(b *strings.Builder, svcName, protoFile, ifaceName string, routes []diRouteEntry) {
	b.WriteString("var routeAuthPolicies = map[string]middleware.RoutePolicy{\n")
	for _, rt := range routes {
		fmt.Fprintf(b, "\t%q: %s,\n", rt.Name, formatRoutePolicyLiteral(rt.Auth))
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(b, "// RouteAuthPolicy returns a copy of the declarative auth policy for a %s RPC.\n", svcName)
	b.WriteString("func RouteAuthPolicy(method string) (middleware.RoutePolicy, bool) {\n")
	b.WriteString("\tpolicy, ok := routeAuthPolicies[method]\n")
	b.WriteString("\tif !ok {\n")
	b.WriteString("\t\treturn middleware.RoutePolicy{}, false\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif len(policy.Roles) > 0 {\n")
	b.WriteString("\t\tpolicy.Roles = append([]middleware.Role(nil), policy.Roles...)\n")
	b.WriteString("\t}\n")
	b.WriteString("\treturn policy, true\n")
	b.WriteString("}\n\n")

	fmt.Fprintf(b, "// RegisterProtected mounts all %s routes onto r with declarative\n", svcName)
	fmt.Fprintf(b, "// authentication, RBAC, scope, idempotency, and drain policies from idl/%s.\n", protoFile)
	b.WriteString("// Any extraMW handlers execute after the route auth policy and before the handler.\n")
	b.WriteString("func RegisterProtected(\n")
	b.WriteString("\tr route.IRouter,\n")
	fmt.Fprintf(b, "\th %s,\n", ifaceName)
	b.WriteString("\tcfg middleware.RouteMiddlewareConfig,\n")
	b.WriteString("\textraMW ...app.HandlerFunc,\n")
	b.WriteString(") {\n")
	b.WriteString("\tRegisterWithMiddleware(r, h, func(op string) []app.HandlerFunc {\n")
	b.WriteString("\t\tchain := middleware.BuildRouteMiddleware(cfg, routeAuthPolicies[op])\n")
	b.WriteString("\t\tif len(extraMW) == 0 {\n")
	b.WriteString("\t\t\treturn chain\n")
	b.WriteString("\t\t}\n")
	b.WriteString("\t\tout := make([]app.HandlerFunc, 0, len(chain)+len(extraMW))\n")
	b.WriteString("\t\tout = append(out, chain...)\n")
	b.WriteString("\t\tout = append(out, extraMW...)\n")
	b.WriteString("\t\treturn out\n")
	b.WriteString("\t})\n")
	b.WriteString("}\n\n")
}

func formatRoutePolicyLiteral(auth protoRouteAuth) string {
	parts := make([]string, 0, 7)
	if len(auth.Roles) > 0 {
		roleExprs := make([]string, 0, len(auth.Roles))
		for _, r := range auth.Roles {
			roleExprs = append(roleExprs, allowedRouteRoles[r])
		}
		parts = append(parts, fmt.Sprintf("Roles: []middleware.Role{%s}", strings.Join(roleExprs, ", ")))
	}
	if auth.Scope != "" {
		parts = append(parts, fmt.Sprintf("Scope: %s", allowedRouteScopes[auth.Scope]))
	}
	if auth.Idempotent {
		parts = append(parts, "Idempotent: true")
	}
	if auth.StreamChannel != "" {
		parts = append(parts, fmt.Sprintf("StreamChannel: %q", auth.StreamChannel))
	}
	if auth.Public {
		parts = append(parts, "Public: true")
	}
	if auth.DrainGuard {
		parts = append(parts, "DrainGuard: true")
	}
	if auth.MaxBodyBytes > 0 {
		parts = append(parts, fmt.Sprintf("MaxBodyBytes: %d", auth.MaxBodyBytes))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// compareMountOrder orders routes deterministically so static path segments
// always register ahead of parameterized or wildcard segments at the same depth.
func compareMountOrder(a, b diRouteEntry) int {
	sa := strings.Split(strings.Trim(a.Path, "/"), "/")
	sb := strings.Split(strings.Trim(b.Path, "/"), "/")
	limit := min(len(sa), len(sb))
	for i := range limit {
		aParam := isDynamicSegment(sa[i])
		bParam := isDynamicSegment(sb[i])
		if aParam != bParam {
			if !aParam {
				return -1
			}
			return 1
		}
		if c := strings.Compare(sa[i], sb[i]); c != 0 {
			return c
		}
	}
	if len(sa) != len(sb) {
		if len(sa) < len(sb) {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.HTTPMethod, b.HTTPMethod); c != 0 {
		return c
	}
	return strings.Compare(a.Name, b.Name)
}

func isDynamicSegment(seg string) bool {
	return strings.HasPrefix(seg, ":") || strings.HasPrefix(seg, "*")
}
