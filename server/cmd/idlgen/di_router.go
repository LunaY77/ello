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
)

type diRouterTarget struct {
	routerDir      string
	pkgName        string
	fileName       string
	ifaceName      string
	registerPrefix string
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
	},
	"public/automation.proto": {
		routerDir: "biz/router/automation",
		pkgName:   "automation",
	},
	"public/bot.proto": {
		routerDir: "biz/router/bot",
		pkgName:   "bot",
	},
	"public/connector.proto": {
		routerDir: "biz/router/connector",
		pkgName:   "connector",
	},
	"public/harness.proto": {
		routerDir: "biz/router/harness",
		pkgName:   "harness",
	},
	"public/hostbridge.proto": {
		routerDir: "biz/router/hostbridge",
		pkgName:   "hostbridge",
	},
	"public/orchestrate.proto": {
		routerDir: "biz/router/orchestrate",
		pkgName:   "orchestrate",
	},
	"public/session.proto": {
		routerDir: "biz/router/session",
		pkgName:   "session",
	},
	"public/workspace_git.proto": {
		routerDir: "biz/router/workspace",
		pkgName:   "workspace",
	},
	"public/workspace_runtime.proto": {
		routerDir: "biz/router/workspacert",
		pkgName:   "workspacert",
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

type diRouteEntry struct {
	Name       string
	HTTPMethod string
	Path       string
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
	var routes []diRouteEntry
	svcName := "Service"
	for _, svc := range f.GetService() {
		svcName = svc.GetName()
		for _, m := range svc.GetMethod() {
			httpMethod, routePath, ok := extractMethodRoute(m.GetOptions())
			if !ok {
				continue
			}
			routes = append(routes, diRouteEntry{
				Name:       m.GetName(),
				HTTPMethod: httpMethod,
				Path:       routePath,
			})
		}
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Name < routes[j].Name })
	mountRoutes := append([]diRouteEntry(nil), routes...)
	sort.Slice(mountRoutes, func(i, j int) bool { return compareMountOrder(mountRoutes[i], mountRoutes[j]) < 0 })

	ifaceName := target.handlerInterfaceName()
	regPrefix := target.registerFuncPrefix()

	var b strings.Builder
	fmt.Fprintf(&b, "// Code generated by server/cmd/idlgen from idl/%s. DO NOT EDIT.\n\n", filepath.ToSlash(f.GetName()))
	fmt.Fprintf(&b, "package %s\n\n", target.pkgName)
	b.WriteString("import (\n")
	b.WriteString("\t\"context\"\n\n")
	b.WriteString("\t\"github.com/cloudwego/hertz/pkg/app\"\n")
	b.WriteString("\t\"github.com/cloudwego/hertz/pkg/route\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// %s defines the strongly typed Hertz handler contract for %s.\n", ifaceName, svcName)
	fmt.Fprintf(&b, "type %s interface {\n", ifaceName)
	for _, rt := range routes {
		fmt.Fprintf(&b, "\t%s(ctx context.Context, c *app.RequestContext)\n", rt.Name)
	}
	b.WriteString("}\n\n")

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
