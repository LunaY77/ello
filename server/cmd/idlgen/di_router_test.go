package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	publicauth "github.com/LunaY77/ello/server/biz/model/public/auth"
	publicautomation "github.com/LunaY77/ello/server/biz/model/public/automation"
	publicbot "github.com/LunaY77/ello/server/biz/model/public/bot"
	publicconnector "github.com/LunaY77/ello/server/biz/model/public/connector"
	publicharness "github.com/LunaY77/ello/server/biz/model/public/harness"
	publichostbridge "github.com/LunaY77/ello/server/biz/model/public/hostbridge"
	publicorchestrate "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	publicpeer "github.com/LunaY77/ello/server/biz/model/public/peer"
	publicsession "github.com/LunaY77/ello/server/biz/model/public/session"
	publicworkspace "github.com/LunaY77/ello/server/biz/model/public/workspace"
	publicworkspacert "github.com/LunaY77/ello/server/biz/model/public/workspacert"
)

func buildMethodOptions(httpField protowire.Number, routePath string, auth *protoRouteAuth) *descriptorpb.MethodOptions {
	var raw []byte
	raw = protowire.AppendTag(raw, httpField, protowire.BytesType)
	raw = protowire.AppendString(raw, routePath)
	if auth != nil {
		var msg []byte
		for _, r := range auth.Roles {
			msg = protowire.AppendTag(msg, 1, protowire.BytesType)
			msg = protowire.AppendString(msg, r)
		}
		if auth.Scope != "" {
			msg = protowire.AppendTag(msg, 2, protowire.BytesType)
			msg = protowire.AppendString(msg, auth.Scope)
		}
		if auth.Idempotent {
			msg = protowire.AppendTag(msg, 3, protowire.VarintType)
			msg = protowire.AppendVarint(msg, 1)
		}
		if auth.StreamChannel != "" {
			msg = protowire.AppendTag(msg, 4, protowire.BytesType)
			msg = protowire.AppendString(msg, auth.StreamChannel)
		}
		if auth.Public {
			msg = protowire.AppendTag(msg, 5, protowire.VarintType)
			msg = protowire.AppendVarint(msg, 1)
		}
		if auth.DrainGuard {
			msg = protowire.AppendTag(msg, 6, protowire.VarintType)
			msg = protowire.AppendVarint(msg, 1)
		}
		if auth.MaxBodyBytes != 0 {
			msg = protowire.AppendTag(msg, 7, protowire.VarintType)
			msg = protowire.AppendVarint(msg, uint64(auth.MaxBodyBytes))
		}
		raw = protowire.AppendTag(raw, extMethodRouteAuth, protowire.BytesType)
		raw = protowire.AppendBytes(raw, msg)
	}
	opts := &descriptorpb.MethodOptions{}
	opts.ProtoReflect().SetUnknown(raw)
	return opts
}

func makePublicTestFile(methods ...*descriptorpb.MethodDescriptorProto) *descriptorpb.FileDescriptorProto {
	return &descriptorpb.FileDescriptorProto{
		Name:    proto.String("public/sample.proto"),
		Package: proto.String("ello.public.sample"),
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name:   proto.String("SampleService"),
				Method: methods,
			},
		},
	}
}

func TestRenderDIRouterRejectsInvalidPublicRouteAuth(t *testing.T) {
	target := diRouterTarget{
		routerDir: "biz/router/sample",
		pkgName:   "sample",
		isPublic:  true,
	}

	cases := []struct {
		name      string
		auth      *protoRouteAuth
		wantError string
	}{
		{
			name:      "missing route_auth option",
			auth:      nil,
			wantError: "missing required option (ello.auth.route_auth)",
		},
		{
			name:      "empty route_auth neither public nor roles",
			auth:      &protoRouteAuth{},
			wantError: "must declare non-empty roles or explicit public: true",
		},
		{
			name:      "unknown role",
			auth:      &protoRouteAuth{Roles: []string{"super_admin"}, Scope: "api:read"},
			wantError: `unknown route_auth role "super_admin"`,
		},
		{
			name:      "duplicate role",
			auth:      &protoRouteAuth{Roles: []string{"local_admin", "local_admin"}, Scope: "api:read"},
			wantError: `duplicate route_auth role "local_admin"`,
		},
		{
			name:      "unknown scope",
			auth:      &protoRouteAuth{Roles: []string{"local_admin"}, Scope: "admin:nuke"},
			wantError: `unknown route_auth scope "admin:nuke"`,
		},
		{
			name:      "wildcard scope forbidden on route",
			auth:      &protoRouteAuth{Roles: []string{"local_admin"}, Scope: "*"},
			wantError: `unknown route_auth scope "*"`,
		},
		{
			name:      "unknown stream channel",
			auth:      &protoRouteAuth{Roles: []string{"local_admin"}, Scope: "api:read", StreamChannel: "bogus"},
			wantError: `unknown route_auth stream_channel "bogus"`,
		},
		{
			name:      "public route with roles",
			auth:      &protoRouteAuth{Public: true, Roles: []string{"local_admin"}},
			wantError: "public route must not declare roles",
		},
		{
			name:      "public route with scope",
			auth:      &protoRouteAuth{Public: true, Scope: "api:read"},
			wantError: "public route must not declare scope",
		},
		{
			name:      "public route with stream_channel",
			auth:      &protoRouteAuth{Public: true, StreamChannel: "events"},
			wantError: "public route must not declare stream_channel",
		},
		{
			name:      "public route with idempotent",
			auth:      &protoRouteAuth{Public: true, Idempotent: true},
			wantError: "public route must not declare idempotent=true",
		},
		{
			name:      "protected route with drain_guard",
			auth:      &protoRouteAuth{Roles: []string{"local_admin"}, DrainGuard: true},
			wantError: "drain_guard is only valid when public: true",
		},
		{
			name:      "negative max_body_bytes",
			auth:      &protoRouteAuth{Public: true, MaxBodyBytes: -1},
			wantError: "max_body_bytes must be non-negative",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := makePublicTestFile(&descriptorpb.MethodDescriptorProto{
				Name:    proto.String("DoThing"),
				Options: buildMethodOptions(extMethodPost, "/v1/things", tc.auth),
			})
			_, err := renderDIRouterGo(f, target)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantError)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantError)
			}
		})
	}
}

func TestRenderDIRouterGeneratesDeterministicProtectedCode(t *testing.T) {
	target := diRouterTarget{
		routerDir: "biz/router/sample",
		pkgName:   "sample",
		isPublic:  true,
	}
	f := makePublicTestFile(
		&descriptorpb.MethodDescriptorProto{
			Name: proto.String("ReceiveWebhook"),
			Options: buildMethodOptions(extMethodPost, "/v1/webhooks/github", &protoRouteAuth{
				Public:       true,
				DrainGuard:   true,
				MaxBodyBytes: 1048576,
			}),
		},
		&descriptorpb.MethodDescriptorProto{
			Name: proto.String("CreateItem"),
			Options: buildMethodOptions(extMethodPost, "/v1/items", &protoRouteAuth{
				Roles:      []string{"local_admin", "ui_client", "agent_run"},
				Scope:      "items:write",
				Idempotent: true,
			}),
		},
		&descriptorpb.MethodDescriptorProto{
			Name: proto.String("StreamEvents"),
			Options: buildMethodOptions(extMethodGet, "/v1/events/stream", &protoRouteAuth{
				Roles:         []string{"local_admin", "ui_client"},
				Scope:         "api:read",
				StreamChannel: "events",
			}),
		},
	)

	first, err := renderDIRouterGo(f, target)
	if err != nil {
		t.Fatalf("first renderDIRouterGo failed: %v", err)
	}
	second, err := renderDIRouterGo(f, target)
	if err != nil {
		t.Fatalf("second renderDIRouterGo failed: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("renderDIRouterGo output is not deterministic across repeated runs")
	}

	src := string(first)
	for _, want := range []string{
		`func RegisterProtected(`,
		`func RouteAuthPolicy(method string) (middleware.RoutePolicy, bool)`,
		`cfg = cfg.WithSharedIdempotency()`,
		`middleware.BuildRouteMiddleware(cfg, routeAuthPolicies[op])`,
		`"CreateItem":     {Roles: []middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun}, Scope: middleware.ScopeItemsWrite, Idempotent: true}`,
		`"ReceiveWebhook": {Public: true, DrainGuard: true, MaxBodyBytes: 1048576}`,
		`"StreamEvents":   {Roles: []middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient}, Scope: middleware.ScopeAPIRead, StreamChannel: "events"}`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("generated router missing %q:\n%s", want, src)
		}
	}
}

func TestCompiledPublicDescriptorsValidateRouteAuthAndMatchCommittedRouters(t *testing.T) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		t.Fatalf("findRepoRoot: %v", err)
	}
	serverDir := filepath.Join(repoRoot, "server")

	compiledPublic := map[string]protoreflect.FileDescriptor{
		"public/auth.proto":              publicauth.File_auth_proto,
		"public/automation.proto":        publicautomation.File_automation_proto,
		"public/bot.proto":               publicbot.File_bot_proto,
		"public/connector.proto":         publicconnector.File_connector_proto,
		"public/harness.proto":           publicharness.File_harness_proto,
		"public/hostbridge.proto":        publichostbridge.File_hostbridge_proto,
		"public/orchestrate.proto":       publicorchestrate.File_orchestrate_proto,
		"public/peer.proto":              publicpeer.File_peer_proto,
		"public/session.proto":           publicsession.File_session_proto,
		"public/workspace_git.proto":     publicworkspace.File_workspace_git_proto,
		"public/workspace_runtime.proto": publicworkspacert.File_workspace_runtime_proto,
	}

	expectedPublicTargets := 0
	for protoRel, target := range diRouterTargets {
		if !target.isPublic {
			continue
		}
		expectedPublicTargets++
		if _, ok := compiledPublic[protoRel]; !ok {
			t.Fatalf("compiledPublic test map missing public diRouterTargets entry %s", protoRel)
		}
	}
	if len(compiledPublic) != expectedPublicTargets {
		t.Fatalf("compiledPublic has %d entries, want %d matching diRouterTargets", len(compiledPublic), expectedPublicTargets)
	}

	for protoRel, fd := range compiledPublic {
		target, ok := diRouterTargets[protoRel]
		if !ok || !target.isPublic {
			t.Fatalf("missing public diRouterTargets entry for %s", protoRel)
		}
		fdp := protodesc.ToFileDescriptorProto(fd)
		fdp.Name = proto.String(protoRel)
		raw, err := proto.Marshal(fdp)
		if err != nil {
			t.Fatalf("marshal FileDescriptorProto(%s): %v", protoRel, err)
		}
		var wireFDP descriptorpb.FileDescriptorProto
		if err := (proto.UnmarshalOptions{Resolver: &protoregistry.Types{}}).Unmarshal(raw, &wireFDP); err != nil {
			t.Fatalf("unmarshal raw FileDescriptorProto(%s): %v", protoRel, err)
		}

		services := wireFDP.GetService()
		if len(services) == 0 {
			t.Fatalf("%s defines zero services", protoRel)
		}
		var protoRPCs []string
		for _, svc := range services {
			methods := svc.GetMethod()
			if len(methods) == 0 {
				t.Fatalf("%s service %s defines zero RPC methods", protoRel, svc.GetName())
			}
			for _, m := range methods {
				if _, _, hasRoute := extractMethodRoute(m.GetOptions()); !hasRoute {
					t.Fatalf("%s rpc %s.%s is missing HTTP route option", protoRel, svc.GetName(), m.GetName())
				}
				protoRPCs = append(protoRPCs, m.GetName())
			}
		}

		rendered, err := renderDIRouterGo(&wireFDP, target)
		if err != nil {
			t.Fatalf("renderDIRouterGo(%s): %v", protoRel, err)
		}
		renderedAgain, err := renderDIRouterGo(&wireFDP, target)
		if err != nil {
			t.Fatalf("second renderDIRouterGo(%s): %v", protoRel, err)
		}
		if !bytes.Equal(rendered, renderedAgain) {
			t.Fatalf("renderDIRouterGo(%s) is not deterministic", protoRel)
		}

		renderedSrc := string(rendered)
		mountCount := strings.Count(renderedSrc, "\tmount(")
		if mountCount != len(protoRPCs) {
			t.Fatalf("%s generated %d mounted routes, want 1:1 match with %d RPC methods", protoRel, mountCount, len(protoRPCs))
		}
		for _, rpcName := range protoRPCs {
			ifaceDecl := "\t" + rpcName + "(ctx context.Context, c *app.RequestContext)\n"
			if !strings.Contains(renderedSrc, ifaceDecl) {
				t.Fatalf("%s generated router missing ServiceHandler method %q", protoRel, rpcName)
			}
			policyKey := `"` + rpcName + `":`
			if !strings.Contains(renderedSrc, policyKey) {
				t.Fatalf("%s generated router missing routeAuthPolicies entry for %q", protoRel, rpcName)
			}
			mountRef := ", h." + rpcName + ")\n"
			if !strings.Contains(renderedSrc, mountRef) {
				t.Fatalf("%s generated router missing mount call for %q", protoRel, rpcName)
			}
		}

		committedPath := filepath.Join(serverDir, filepath.FromSlash(target.routerDir), target.outputFileName())
		committed, err := os.ReadFile(committedPath)
		if err != nil {
			t.Fatalf("read committed router %s: %v", committedPath, err)
		}
		committed = bytes.ReplaceAll(committed, []byte("\r\n"), []byte("\n"))
		if !bytes.Equal(rendered, committed) {
			t.Fatalf("committed %s does not match generated output for %s (re-run bash server/script/gen_idl.sh)", committedPath, protoRel)
		}
	}
}

func TestAllRealPublicProtosDeclareValidRouteAuthAndRenderIdempotently(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available in PATH")
	}
	repoRoot, err := findRepoRoot()
	if err != nil {
		t.Fatalf("findRepoRoot: %v", err)
	}
	idlDir := filepath.Join(repoRoot, "idl")
	thirdPartyDir := filepath.Join(idlDir, "third_party")
	publicProtos, err := globProtos(filepath.Join(idlDir, "public"))
	if err != nil {
		t.Fatalf("globProtos: %v", err)
	}
	var serviceProtos []string
	for _, p := range publicProtos {
		base := filepath.Base(p)
		if base == "base.proto" || base == "auth_options.proto" {
			continue
		}
		serviceProtos = append(serviceProtos, p)
	}
	fds, err := loadFileDescriptorSet(idlDir, thirdPartyDir, serviceProtos)
	if err != nil {
		t.Fatalf("loadFileDescriptorSet: %v", err)
	}
	checked := 0
	for _, f := range fds.GetFile() {
		target, ok := diRouterTargets[filepath.ToSlash(f.GetName())]
		if !ok || !target.isPublic {
			continue
		}
		first, err := renderDIRouterGo(f, target)
		if err != nil {
			t.Fatalf("renderDIRouterGo(%s): %v", f.GetName(), err)
		}
		second, err := renderDIRouterGo(f, target)
		if err != nil {
			t.Fatalf("second renderDIRouterGo(%s): %v", f.GetName(), err)
		}
		if !bytes.Equal(first, second) {
			t.Fatalf("renderDIRouterGo(%s) is not idempotent", f.GetName())
		}
		checked++
	}
	wantPublic := 0
	for _, target := range diRouterTargets {
		if target.isPublic {
			wantPublic++
		}
	}
	if checked != wantPublic {
		t.Fatalf("checked %d public service protos, want %d", checked, wantPublic)
	}
}
