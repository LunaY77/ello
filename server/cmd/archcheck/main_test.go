package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func makeCleanRepoFixture(t *testing.T) (repoRoot, serverRoot string) {
	t.Helper()
	repoRoot = t.TempDir()
	serverRoot = filepath.Join(repoRoot, "server")
	writeFixture(t, repoRoot, "go.work", "go 1.25.0\n\nuse (\n\t./cli\n\t./server\n)\n")
	writeFixture(t, repoRoot, "cli/go.mod", "module github.com/LunaY77/ello/cli\n\ngo 1.25.0\n\nrequire github.com/spf13/cobra v1.9.1\n")
	writeFixture(t, repoRoot, "cli/cmd/ello/main.go", "package main\n\nfunc main() {}\n")
	writeFixture(t, repoRoot, "docs/openapi.json", `{"openapi":"3.0.3","paths":{"/v1/health":{"get":{}}}}`)
	writeFixture(t, serverRoot, "cmd/ello-server/main.go", "package main\n\nfunc main() {}\n")
	writeFixture(t, serverRoot, "cmd/ello-node/main.go", "package main\n\nimport _ \"github.com/LunaY77/ello/server/pkg/netguard\"\n\nfunc main() {}\n")
	writeFixture(t, serverRoot, "pkg/netguard/guard.go", "package netguard\n")
	writeFixture(t, serverRoot, "biz/pack/pack.go", "package pack\n\nfunc decodeStrictJSON() {}\n")
	writeFixture(t, serverRoot, "biz/handler/auth/handler.go", `package auth

type Handler struct{}

func (h *Handler) Ping(c any) {
	_ = pack.Bind(c, nil)
}
`)
	writeFixture(t, serverRoot, "biz/service/auth/service.go", "package auth\n\ntype Service struct{}\n")
	return repoRoot, serverRoot
}

func TestArchcheckPassesCleanFixture(t *testing.T) {
	_, serverRoot := makeCleanRepoFixture(t)
	var out bytes.Buffer
	if err := run([]string{"--root", serverRoot}, &out, &out); err != nil {
		t.Fatalf("expected clean fixture to pass, got error: %v", err)
	}
	if !strings.Contains(out.String(), "archcheck PASSED") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestArchcheckAllRulesInterceptViolations(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T, repoRoot, serverRoot string)
		wantRule string
	}{
		{
			name: "fake_model_anchor_pointer",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/handler.go", "package demo\n\nvar _ *HealthResponse\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "fake_model_anchor_value",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/handler.go", "package demo\n\nvar _ authmodel.HealthResponse\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "fake_model_anchor_untyped_assign",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/handler.go", "package demo\n\nvar _ = (*authmodel.HealthResponse)(nil)\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "fake_model_anchor_empty_interface",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/handler.go", "package demo\n\nvar _ any = (*authmodel.HealthResponse)(nil)\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "fake_model_anchor_type_alias",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/handler.go", "package demo\n\ntype _ = *authmodel.HealthResponse\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "di_handler_missing_bind",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/auth/handler.go", "package auth\n\ntype Handler struct{}\n\nfunc (h *Handler) Ping() {}\n")
			},
			wantRule: ruleDIMissingBind,
		},
		{
			name: "di_handler_private_named_body_struct",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/auth/handler.go", "package auth\n\ntype privateReq struct{ Name string }\n\nfunc Ping(c any) { _ = pack.Bind(c, &privateReq{}) }\n")
			},
			wantRule: ruleDIPrivateBody,
		},
		{
			name: "di_handler_inline_anonymous_body_struct",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/auth/handler.go", "package auth\n\nfunc Ping(c any) {\n\tvar body struct{ Name string }\n\t_ = pack.Bind(c, &body)\n}\n")
			},
			wantRule: ruleDIPrivateBody,
		},
		{
			name: "duplicate_handler_helper_outside_pack",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/glue.go", "package demo\n\nvar currentHandler any\n\nfunc ConfigureDefault() {}\nfunc writeJSON() {}\n")
			},
			wantRule: ruleDuplicateHandlerHelper,
		},
		{
			name: "duplicate_handler_helper_receiver_method",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/glue.go", "package demo\n\ntype Handler struct{}\n\nfunc (*Handler) writeJSON() {}\nfunc (*Handler) decodeStrictJSON() {}\n")
			},
			wantRule: ruleDuplicateHandlerHelper,
		},
		{
			name: "handler_map_string_any",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/h.go", "package demo\n\nfunc Foo() map[string]any { return nil }\n")
			},
			wantRule: ruleHandlerMapAny,
		},
		{
			name: "handler_map_string_interface",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/h.go", "package demo\n\nfunc Foo() map[string]interface{} { return nil }\n")
			},
			wantRule: ruleHandlerMapAny,
		},
		{
			name: "max_main_lines",
			setup: func(t *testing.T, _, serverRoot string) {
				body := "package main\nfunc main() {}\n" + strings.Repeat("// filler\n", 125)
				writeFixture(t, serverRoot, "cmd/ello-server/main.go", body)
			},
			wantRule: ruleMaxMainLines,
		},
		{
			name: "internal_code_ids_in_comment",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/demo/code.go", "package demo\n\n// Implements "+"HTTP"+"-001"+" and "+"M1"+"-A2"+".\nfunc Foo() {}\n")
			},
			wantRule: ruleInternalCodeIDs,
		},
		{
			name: "internal_code_ids_cli_ref",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/demo/code.go", "package demo\n\n// Handles "+"CLI"+"-002"+" command.\nfunc Foo() {}\n")
			},
			wantRule: ruleInternalCodeIDs,
		},
		{
			name: "spoofed_generated_header_does_not_skip_scan",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/spoof.go", "// Note: discusses Code generated files, DO NOT EDIT casually\npackage demo\n\nvar _ *HealthResponse\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "generated_header_after_package_does_not_skip_scan",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/demo/after.go", "package demo\n\n// Code generated by tool. DO NOT EDIT.\nvar _ *HealthResponse\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "dal_adapters_disallowed",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/dal/adapters/custom_store.go", "package adapters\n")
			},
			wantRule: ruleNoDALAdapters,
		},
		{
			name: "openapi_internal_route_leak",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "docs/openapi.json", `{"openapi":"3.0.3","paths":{"/v1/health":{"get":{}},"/internal/v1/ask":{"post":{}}}}`)
			},
			wantRule: ruleOpenAPIContract,
		},
		{
			name: "openapi_invalid_json",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "docs/openapi.json", `{not-valid-json`)
			},
			wantRule: ruleOpenAPIContract,
		},
		{
			name: "cli_go_mod_imports_server",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "cli/go.mod", "module github.com/LunaY77/ello/cli\n\nrequire github.com/LunaY77/ello/server v0.0.0\n")
			},
			wantRule: ruleCLIIsolation,
		},
		{
			name: "node_imports_hertz_directly",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "cmd/ello-node/bad.go", "package main\n\nimport _ \"github.com/cloudwego/hertz/pkg/app\"\n")
			},
			wantRule: ruleNodeIsolation,
		},
		{
			name: "node_imports_dal_transitively",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "pkg/netguard/guard.go", "package netguard\n\nimport _ \"github.com/LunaY77/ello/server/biz/dal\"\n")
			},
			wantRule: ruleNodeIsolation,
		},
		{
			name: "node_imports_hostbridge_hub_directly",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "cmd/ello-node/bad_hub.go", "package main\n\nimport _ \"github.com/LunaY77/ello/server/biz/service/hostbridge/hub\"\n")
			},
			wantRule: ruleNodeIsolation,
		},
		{
			name: "node_imports_hostbridge_hub_transitively",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "cmd/ello-node/node_ref.go", "package main\n\nimport _ \"github.com/LunaY77/ello/server/biz/service/hostbridge/node\"\n")
				writeFixture(t, serverRoot, "biz/service/hostbridge/node/agent.go", "package node\n\nimport _ \"github.com/LunaY77/ello/server/biz/service/hostbridge/hub\"\n")
			},
			wantRule: ruleNodeIsolation,
		},
		{
			name: "stub_marker_in_server",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/auth/stub.go", "package auth\n\n// "+"TO"+"DO: finish later\nfunc Stub() {}\n")
			},
			wantRule: ruleNoStubs,
		},
		{
			name: "stub_marker_in_cli",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "cli/cmd/ello/stub.go", "package main\n\nfunc Stub() { panic(\"imp"+"lement me\") }\n")
			},
			wantRule: ruleNoStubs,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot, serverRoot := makeCleanRepoFixture(t)
			tc.setup(t, repoRoot, serverRoot)
			var out bytes.Buffer
			err := run([]string{"--root", serverRoot}, &out, &out)
			if err == nil {
				t.Fatalf("expected violation for %s, got PASS", tc.wantRule)
			}
			if !strings.Contains(err.Error(), "["+tc.wantRule+"]") {
				t.Fatalf("expected error containing [%s], got:\n%v", tc.wantRule, err)
			}
		})
	}
}

func TestArchcheckLegitimatePatternsPass(t *testing.T) {
	_, serverRoot := makeCleanRepoFixture(t)
	writeFixture(t, serverRoot, "biz/handler/demo/iface.go", "package demo\n\ntype Runner interface{ Run() }\ntype Impl struct{}\nfunc (*Impl) Run() {}\n\nvar _ Runner = (*Impl)(nil)\n")
	writeFixture(t, serverRoot, "biz/handler/demo/generated.go", "// Code generated by hz. DO NOT EDIT.\r\npackage demo\n\nvar _ *IgnoredGenerated\n")
	// Production files exceeding 500 lines and dynamic JSON payloads in biz/service are permitted.
	largeService := "package demo\n\nfunc DynamicPayload() (map[string]any, map[string]interface{}) { return nil, nil }\n" +
		strings.Repeat("// cohesive domain logic line\n", 600)
	writeFixture(t, serverRoot, "biz/service/demo/large.go", largeService)
	// cmd/ello-node may import hostbridge/node and hostbridge/protocol without violating isolation.
	writeFixture(t, serverRoot, "cmd/ello-node/allowed_bridge.go", "package main\n\nimport (\n\t_ \"github.com/LunaY77/ello/server/biz/service/hostbridge/node\"\n\t_ \"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol\"\n)\n")
	writeFixture(t, serverRoot, "biz/service/hostbridge/node/agent.go", "package node\n\nimport _ \"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol\"\n")
	writeFixture(t, serverRoot, "biz/service/hostbridge/protocol/models.go", "package protocol\n")
	var out bytes.Buffer
	if err := run([]string{"--root", serverRoot}, &out, &out); err != nil {
		t.Fatalf("expected legitimate interface assertion, real generated file, >500-line file, and service map[string]any to pass, got: %v", err)
	}
}
