package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/pkg/errno"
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
	allSpecs := errno.All()
	enumCodes := make([]string, 0, len(allSpecs))
	for _, sp := range allSpecs {
		enumCodes = append(enumCodes, sp.Code)
	}
	openAPIDoc := map[string]any{
		"openapi": "3.0.3",
		"paths": map[string]any{
			"/v1/health": map[string]any{
				"get": map[string]any{
					"responses": map[string]any{
						"200":     map[string]any{"description": "OK"},
						"default": map[string]any{"$ref": "#/components/responses/DefaultError"},
					},
				},
			},
		},
		"components": map[string]any{
			"schemas": map[string]any{
				"ErrorCode": map[string]any{
					"type": "string",
					"enum": enumCodes,
				},
				"ProblemDetail": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"code":     map[string]any{"$ref": "#/components/schemas/ErrorCode"},
						"trace_id": map[string]any{"type": "string"},
					},
				},
			},
			"responses": map[string]any{
				"DefaultError": map[string]any{
					"description": "Error",
				},
			},
		},
	}
	openAPIBytes, err := json.Marshal(openAPIDoc)
	if err != nil {
		t.Fatalf("marshal clean openapi: %v", err)
	}
	openAPIJSON := string(openAPIBytes)
	writeFixture(t, repoRoot, "docs/openapi.json", openAPIJSON)
	gzBytes, err := deterministicBestGzip([]byte(openAPIJSON))
	if err != nil {
		t.Fatalf("deterministicBestGzip: %v", err)
	}
	gzPath := filepath.Join(repoRoot, "cli", "internal", "schemadata", "openapi.json.gz")
	if err := os.MkdirAll(filepath.Dir(gzPath), 0o755); err != nil {
		t.Fatalf("mkdir schemadata: %v", err)
	}
	if err := os.WriteFile(gzPath, gzBytes, 0o644); err != nil {
		t.Fatalf("write openapi.json.gz: %v", err)
	}

	writeFixture(t, repoRoot, ".github/workflows/go-server.yml", `name: Go Server & CLI CI
on:
  push:
    branches: [master, dev]
    paths:
      - "server/**"
      - "cli/**"
      - "skills/**"
      - "skills-src/**"
      - "resources/skills/**"
  pull_request:
    branches: [master, dev]
    paths:
      - "server/**"
      - "cli/**"
      - "skills/**"
      - "skills-src/**"
      - "resources/skills/**"
`)
	elloStub := "---\nname: ello\n---\n# Ello\nRun `ello skills get ello`.\n"
	helpStub := "---\nname: ello-help\n---\n# Ello Help\nRun `ello skills get ello-help`.\n"
	writeFixture(t, repoRoot, "skills-src/stubs/_shared/cli-resolution.md", "## CLI Resolution & Execution Rules\n- Use $ELLO_CLI_COMMAND.\n")
	writeFixture(t, repoRoot, "skills-src/stubs/ello.md", "---\nname: ello\n---\n"+sharedStubIncludeMarker+"\n")
	writeFixture(t, repoRoot, "skills-src/stubs/ello-help.md", "---\nname: ello-help\n---\n"+sharedStubIncludeMarker+"\n")
	writeFixture(t, repoRoot, "skills-src/guides/ello.md", "# Ello Guide\nUse `ello whoami`.\n")
	writeFixture(t, repoRoot, "skills-src/guides/ello/references/terminal-and-open.md", "# Terminal and Open\nUse `ello open url <url>`.\n")
	writeFixture(t, repoRoot, "skills/ello/SKILL.md", elloStub)
	writeFixture(t, repoRoot, "skills/ello-help/SKILL.md", helpStub)
	writeFixture(t, serverRoot, "biz/service/session/prompt/bundled/ello/SKILL.md", elloStub)
	writeFixture(t, serverRoot, "biz/service/session/prompt/bundled/ello-help/SKILL.md", helpStub)

	elloSum := sha256.Sum256([]byte(elloStub))
	helpSum := sha256.Sum256([]byte(helpStub))
	manifestBytes, _ := json.MarshalIndent(releasedDigestsDoc{
		SchemaVersion: 1,
		Skills: map[string][]string{
			"ello":      {hex.EncodeToString(elloSum[:])},
			"ello-help": {hex.EncodeToString(helpSum[:])},
		},
	}, "", "  ")
	writeFixture(t, repoRoot, "resources/skills/released-digests.json", string(manifestBytes)+"\n")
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
	writeFixture(t, repoRoot, clientErrorsRelPath, makeCleanClientErrorsTS(allSpecs))
	return repoRoot, serverRoot
}

func makeCleanClientErrorsTS(specs []errno.Spec) string {
	var zh, en strings.Builder
	for _, sp := range specs {
		zh.WriteString("  '" + sp.Code + "': '错误 " + sp.Code + "',\n")
		en.WriteString("  '" + sp.Code + "': 'Error " + sp.Code + "',\n")
	}
	return "const MESSAGES: Record<string, string> = {\n" +
		zh.String() +
		"  [DESKTOP_NOT_ELECTRON_CODE]: desktopNotElectronMessage('zh-CN'),\n" +
		"};\n\n" +
		"const MESSAGES_EN: Record<string, string> = {\n" +
		en.String() +
		"  [DESKTOP_NOT_ELECTRON_CODE]: desktopNotElectronMessage('en'),\n" +
		"};\n"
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
				writeFixture(t, repoRoot, "docs/openapi.json", `{"openapi":"3.0.3","paths":{"/v1/health":{"get":{}},"/internal/ask":{"post":{}}}}`)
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
		{
			name: "ci_missing_skills_paths",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, ".github/workflows/go-server.yml", "on:\n  push:\n    paths: [\"server/**\"]\n  pull_request:\n    paths: [\"server/**\"]\n")
			},
			wantRule: ruleCIPathsCoverage,
		},
		{
			name: "openapi_gzip_drifted",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "cli/internal/schemadata/openapi.json.gz", "corrupt-gzip")
			},
			wantRule: ruleGeneratedArtifactsSync,
		},
		{
			name: "bundled_stub_drifted_from_skills",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/session/prompt/bundled/ello/SKILL.md", "drifted\n")
			},
			wantRule: ruleGeneratedArtifactsSync,
		},
		{
			name: "stale_static_reference_under_skills",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "skills/ello/references/stale.md", "should not exist\n")
			},
			wantRule: ruleGeneratedArtifactsSync,
		},
		{
			name: "stub_missing_shared_include",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "skills-src/stubs/ello.md", "---\nname: ello\n---\nNo include\n")
			},
			wantRule: ruleSharedStubInclude,
		},
		{
			name: "stub_token_budget_exceeded",
			setup: func(t *testing.T, repoRoot, serverRoot string) {
				bloated := "---\nname: ello-help\n---\n" + strings.Repeat("diagnostic command verification output line ", 400) + "\n"
				writeFixture(t, repoRoot, "skills/ello-help/SKILL.md", bloated)
				writeFixture(t, serverRoot, "biz/service/session/prompt/bundled/ello-help/SKILL.md", bloated)
				sum := sha256.Sum256([]byte(bloated))
				rawManifest, _ := os.ReadFile(filepath.Join(repoRoot, "resources", "skills", "released-digests.json"))
				var doc releasedDigestsDoc
				_ = json.Unmarshal(rawManifest, &doc)
				doc.Skills["ello-help"] = append(doc.Skills["ello-help"], hex.EncodeToString(sum[:]))
				b, _ := json.MarshalIndent(doc, "", "  ")
				writeFixture(t, repoRoot, "resources/skills/released-digests.json", string(b)+"\n")
			},
			wantRule: ruleSkillTokenBudget,
		},
		{
			name: "released_digests_missing_current_stub",
			setup: func(t *testing.T, repoRoot, _ string) {
				writeFixture(t, repoRoot, "resources/skills/released-digests.json", `{"schema_version":1,"skills":{"ello":["0000000000000000000000000000000000000000000000000000000000000001"]}}`)
			},
			wantRule: ruleReleasedDigests,
		},
		{
			name: "unregistered_errno_new_call",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/auth/shadow.go", `package auth

import "github.com/LunaY77/ello/server/pkg/errno"

func Shadow() error { return errno.New("auth.shadow") }
`)
			},
			wantRule: ruleNoUnregisteredErrno,
		},
		{
			name: "unregistered_errno_spec_literal",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/auth/shadow_lit.go", `package auth

import "github.com/LunaY77/ello/server/pkg/errno"

var bad = errno.Spec{Code: "auth.fake"}
`)
			},
			wantRule: ruleNoUnregisteredErrno,
		},
		{
			name: "errno_owner_boundary_violation",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/workspace/cross_domain.go", `package workspace

import "github.com/LunaY77/ello/server/pkg/errno"

func Bad() error { return errno.HostUnavailable }
`)
			},
			wantRule: ruleErrnoOwnerBoundary,
		},
		{
			name: "errno_dot_import_rejected",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/service/workspace/dot_import.go", `package workspace

import . "github.com/LunaY77/ello/server/pkg/errno"

func BadDot() error { return HostUnavailable }
`)
			},
			wantRule: ruleErrnoOwnerBoundary,
		},
		{
			name: "errno_catalog_unmapped_non_common_spec",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "pkg/errno/catalog.go", `package errno

var HostUnmappedDemo = register(Spec{
	Code:  "host.unmapped_demo",
	Owner: DomainHost,
})
`)
				writeFixture(t, serverRoot, "biz/service/hostbridge/ref.go", `package hostbridge

import "github.com/LunaY77/ello/server/pkg/errno"

var _ = errno.HostUnmappedDemo
`)
			},
			wantRule: ruleErrnoOwnerBoundary,
		},
		{
			name: "raw_http_error_write_in_handler",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "biz/handler/auth/raw_err.go", `package auth

import "net/http"

func Raw(c interface{ JSON(int, any) }) { c.JSON(http.StatusBadRequest, map[string]string{"err": "no"}) }
`)
			},
			wantRule: ruleNoRawHTTPErrorWrite,
		},
		{
			name: "orphan_errno_spec_unused",
			setup: func(t *testing.T, _, serverRoot string) {
				writeFixture(t, serverRoot, "pkg/errno/catalog.go", `package errno

var UnusedDemoSpec = register(Spec{Code: "common.unused_demo"})
`)
			},
			wantRule: ruleNoOrphanErrno,
		},
		{
			name: "openapi_missing_default_error_contract",
			setup: func(t *testing.T, repoRoot, _ string) {
				raw := `{"openapi":"3.0.3","paths":{"/v1/health":{"get":{"responses":{"200":{"description":"OK"}}}}}}`
				writeFixture(t, repoRoot, "docs/openapi.json", raw)
				gz, _ := deterministicBestGzip([]byte(raw))
				_ = os.WriteFile(filepath.Join(repoRoot, "cli", "internal", "schemadata", "openapi.json.gz"), gz, 0o644)
			},
			wantRule: ruleOpenAPIContract,
		},
		{
			name: "errno_client_sync_missing_zh_code",
			setup: func(t *testing.T, repoRoot, _ string) {
				specs := errno.All()
				content := makeCleanClientErrorsTS(specs)
				content = strings.Replace(content, "  'common.timeout': '错误 common.timeout',\n", "", 1)
				writeFixture(t, repoRoot, clientErrorsRelPath, content)
			},
			wantRule: ruleErrnoClientSync,
		},
		{
			name: "errno_client_sync_missing_en_code",
			setup: func(t *testing.T, repoRoot, _ string) {
				specs := errno.All()
				content := makeCleanClientErrorsTS(specs)
				content = strings.Replace(content, "  'harness.context_overflow': 'Error harness.context_overflow',\n", "", 1)
				writeFixture(t, repoRoot, clientErrorsRelPath, content)
			},
			wantRule: ruleErrnoClientSync,
		},
		{
			name: "errno_client_sync_unregistered_stale_key",
			setup: func(t *testing.T, repoRoot, _ string) {
				specs := errno.All()
				content := makeCleanClientErrorsTS(specs)
				content = strings.Replace(
					content,
					"const MESSAGES: Record<string, string> = {\n",
					"const MESSAGES: Record<string, string> = {\n  INTERNAL_ERROR: 'stale key',\n",
					1,
				)
				writeFixture(t, repoRoot, clientErrorsRelPath, content)
			},
			wantRule: ruleErrnoClientSync,
		},
		{
			name: "errno_client_sync_unregistered_quoted_key",
			setup: func(t *testing.T, repoRoot, _ string) {
				specs := errno.All()
				content := makeCleanClientErrorsTS(specs)
				content = strings.Replace(
					content,
					"const MESSAGES_EN: Record<string, string> = {\n",
					"const MESSAGES_EN: Record<string, string> = {\n  'common.retired_fake': 'retired',\n",
					1,
				)
				writeFixture(t, repoRoot, clientErrorsRelPath, content)
			},
			wantRule: ruleErrnoClientSync,
		},
		{
			name: "errno_client_sync_missing_file",
			setup: func(t *testing.T, repoRoot, _ string) {
				_ = os.Remove(filepath.Join(repoRoot, filepath.FromSlash(clientErrorsRelPath)))
			},
			wantRule: ruleErrnoClientSync,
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
	// DI handlers using generic pack.RunJSON* adapters satisfy di-handler-missing-bind.
	writeFixture(t, serverRoot, "biz/handler/bot/handler.go", `package bot

type Handler struct{}

func (h *Handler) Ping(ctx, c any) {
	pack.RunJSON[struct{}, struct{}](ctx, c, nil)
}
`)
	writeFixture(t, serverRoot, "biz/handler/workspace/handler.go", `package workspace

type Handler struct{}

func (h *Handler) Ping(ctx, c any) {
	pack.RunVoid(ctx, c, nil)
}
`)
	// cmd/ello-node may import hostbridge/node and hostbridge/protocol without violating isolation.
	writeFixture(t, serverRoot, "cmd/ello-node/allowed_bridge.go", "package main\n\nimport (\n\t_ \"github.com/LunaY77/ello/server/biz/service/hostbridge/node\"\n\t_ \"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol\"\n)\n")
	writeFixture(t, serverRoot, "biz/service/hostbridge/node/agent.go", "package node\n\nimport _ \"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol\"\n")
	writeFixture(t, serverRoot, "biz/service/hostbridge/protocol/models.go", "package protocol\n")
	var out bytes.Buffer
	if err := run([]string{"--root", serverRoot}, &out, &out); err != nil {
		t.Fatalf("expected legitimate interface assertion, real generated file, >500-line file, and service map[string]any to pass, got: %v", err)
	}
}

func TestArchcheckReleasedDigestsMonotonicAgainstGitHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repoRoot, serverRoot := makeCleanRepoFixture(t)

	// Add a historical digest, commit as git HEAD, then delete it and verify archcheck fails.
	manifestPath := filepath.Join(repoRoot, "resources", "skills", "released-digests.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var doc releasedDigestsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	histDigest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	doc.Skills["ello"] = append([]string{histDigest}, doc.Skills["ello"]...)
	withHist, _ := json.MarshalIndent(doc, "", "  ")
	writeFixture(t, repoRoot, "resources/skills/released-digests.json", string(withHist)+"\n")

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoRoot}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, gErr := cmd.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gErr, string(out))
		}
	}
	runGit("init")
	runGit("add", "resources/skills/released-digests.json")
	runGit("commit", "-m", "chore: seed released digests")
	// Record an origin/dev ref pointing to the seeded commit to simulate PR base ref comparison.
	runGit("update-ref", "refs/remotes/origin/dev", "HEAD")

	// 1. Passes when historical digest is retained.
	var out bytes.Buffer
	if err := run([]string{"--root", serverRoot}, &out, &out); err != nil {
		t.Fatalf("expected monotonic manifest to pass: %v", err)
	}

	// 2. Uncommitted deletion of historical digest -> must fail against HEAD.
	writeFixture(t, repoRoot, "resources/skills/released-digests.json", string(raw))
	out.Reset()
	err = run([]string{"--root", serverRoot}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "["+ruleReleasedDigests+"]") || !strings.Contains(err.Error(), histDigest) {
		t.Fatalf("expected uncommitted append-only violation mentioning %s, got: %v", histDigest, err)
	}

	// 3. Committed deletion (as in a PR commit) -> must STILL fail against HEAD~1.
	runGit("add", "resources/skills/released-digests.json")
	runGit("commit", "-m", "chore: drop historical digest")
	out.Reset()
	err = run([]string{"--root", serverRoot}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "["+ruleReleasedDigests+"]") || !strings.Contains(err.Error(), histDigest) {
		t.Fatalf("expected committed deletion violation via HEAD~1 mentioning %s, got: %v", histDigest, err)
	}

	// 4. Subsequent unrelated commit (both HEAD and HEAD~1 lack histDigest) -> must
	//    STILL fail when GITHUB_BASE_REF points to origin/dev.
	writeFixture(t, repoRoot, "README.md", "# Follow-up commit\n")
	runGit("add", "README.md")
	runGit("commit", "-m", "docs: follow-up commit")
	t.Setenv("GITHUB_BASE_REF", "dev")
	out.Reset()
	err = run([]string{"--root", serverRoot}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "["+ruleReleasedDigests+"]") || !strings.Contains(err.Error(), histDigest) {
		t.Fatalf("expected multi-commit PR deletion violation via origin/$GITHUB_BASE_REF mentioning %s, got: %v", histDigest, err)
	}
}

func TestCheckErrnoOwnerCompletenessFailClosed(t *testing.T) {
	// Live catalog must pass with zero findings.
	if findings := checkErrnoOwnerCompleteness(nil, errno.All(), nonCommonSpecOwners); len(findings) != 0 {
		t.Fatalf("expected real errno.All() to be 100%% mapped in nonCommonSpecOwners, got: %+v", findings)
	}

	// Any unmapped non-common spec in errno.All() must fail closed.
	synthetic := append(errno.All(), errno.Spec{
		Code:  "host.unmapped_runtime",
		Owner: errno.DomainHost,
	})
	findings := checkErrnoOwnerCompleteness(nil, synthetic, nonCommonSpecOwners)
	if len(findings) != 1 || findings[0].Rule != ruleErrnoOwnerBoundary || !strings.Contains(findings[0].Detail, "host.unmapped_runtime") {
		t.Fatalf("expected fail-closed finding for host.unmapped_runtime, got: %+v", findings)
	}
}

func TestArchcheckForbiddenTermsAndTestStoryExemptions(t *testing.T) {
	t.Run("exempts_all_test_and_story_files_with_legacy_or_older_prose", func(t *testing.T) {
		repoRoot, serverRoot := makeCleanRepoFixture(t)
		writeFixture(t, serverRoot, "biz/service/demo/retention.go", "package demo\n// Prune entries older than 30 days.\nfunc Prune() {}\n")
		writeFixture(t, repoRoot, "docs/product/retention.md", "# Retention\nEntries older than 30 days are archived.\n")
		sample := "// Verify legacy format and older payload compatibility during redesign (ported from fixture)\n"
		writeFixture(t, serverRoot, "biz/service/demo/retention_test.go", "package demo\n"+sample+"func TestLegacy() {}\n")
		writeFixture(t, repoRoot, "cli/internal/commands/demo_test.go", "package commands\n"+sample+"func TestCLILegacy() {}\n")
		writeFixture(t, repoRoot, "client/packages/app/src/features/demo/model.test.ts", sample+"export const ok = true;\n")
		writeFixture(t, repoRoot, "client/packages/app/src/features/demo/View.test.tsx", sample+"export const View = () => null;\n")
		writeFixture(t, repoRoot, "client/packages/app/src/features/demo/View.stories.tsx", sample+"export default { title: 'Demo/Legacy' };\n")
		writeFixture(t, repoRoot, "client/packages/app/src/features/demo/flow.spec.ts", sample+"export const spec = 1;\n")
		writeFixture(t, repoRoot, "client/packages/app/src/features/demo/Flow.spec.tsx", sample+"export const FlowSpec = () => null;\n")
		var out bytes.Buffer
		if err := run([]string{"--root", serverRoot}, &out, &out); err != nil {
			t.Fatalf("expected test/story files and 'older' prose to pass, got:\n%v", err)
		}
	})

	for _, tc := range []struct {
		name, relRoot, relPath, content string
	}{
		{"server_go_legacy", "server", "biz/service/demo/bad.go", "package demo\n// Handles legacy fallback.\nfunc Run() {}\n"},
		{"cli_go_ported_from", "repo", "cli/cmd/ello/bad.go", "package main\n// Ported from old tool.\nfunc helper() {}\n"},
		{"idl_proto_redesign", "repo", "idl/public/demo.proto", "syntax = \"proto3\";\n// Layout redesign message.\nmessage Demo {}\n"},
		{"docs_md_legacy", "repo", "docs/guides/overview.md", "# Overview\nAvoid the legacy connector bridge.\n"},
		{"client_ts_redesign", "repo", "client/packages/app/src/features/demo/panel.ts", "// Sidebar redesign controller\nexport const panel = 1;\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot, serverRoot := makeCleanRepoFixture(t)
			root := repoRoot
			if tc.relRoot == "server" {
				root = serverRoot
			}
			writeFixture(t, root, tc.relPath, tc.content)
			var out bytes.Buffer
			if err := run([]string{"--root", serverRoot}, &out, &out); err == nil || !strings.Contains(err.Error(), "["+ruleNoMigrationTraces+"]") {
				t.Fatalf("expected [%s] violation for %s, got: %v", ruleNoMigrationTraces, tc.relPath, err)
			}
		})
	}
}

func TestArchcheckNewASTStaticGuards(t *testing.T) {
	t.Run("legitimate_http_pointer_gopool_and_disjoint_test_funcs_pass", func(t *testing.T) {
		_, serverRoot := makeCleanRepoFixture(t)
		writeFixture(t, serverRoot, "pkg/netguard/client.go", "package netguard\nimport \"net/http\"\nfunc NewSafe() *http.Client { return &http.Client{} }\n")
		writeFixture(t, serverRoot, "biz/service/demo/caller.go", "package demo\nimport \"net/http\"\ntype Caller struct { c *http.Client; pool []*http.Client; byKey map[string]*http.Client }\nfunc NewCaller(c *http.Client) *Caller { return &Caller{c: c, pool: []*http.Client{c}, byKey: map[string]*http.Client{\"a\": c}} }\n")
		writeFixture(t, serverRoot, "biz/handler/demo/async.go", "package demo\nfunc Dispatch(run func(func())) { run(func() {}) }\n")
		writeFixture(t, serverRoot, "biz/handler/demo/async_test.go", `package demo
import ("net/http"; "testing")
func TestHandlerAsync(t *testing.T) { t.Parallel(); _ = &http.Client{}; ch := make(chan struct{}); go func() { close(ch) }(); <-ch }
func TestHandlerEnvSerial(t *testing.T) { t.Setenv("DEMO_ENV", "1") }
func TestSubtestSiblingsDisjoint(t *testing.T) {
	t.Run("parallel_branch", func(t *testing.T) { t.Parallel() })
	t.Run("serial_env_branch", func(t *testing.T) { t.Setenv("DEMO_ENV", "2") })
}
`)
		var out bytes.Buffer
		if err := run([]string{"--root", serverRoot}, &out, &out); err != nil {
			t.Fatalf("expected legitimate patterns to pass new AST guards, got:\n%v", err)
		}
	})

	for _, tc := range []struct {
		name, relPath, content, wantRule string
	}{
		{"raw_http_client_lit", "biz/service/demo/raw.go", "package demo\nimport \"net/http\"\nfunc Bad() *http.Client { return &http.Client{} }\n", ruleNoRawHTTPClient},
		{"raw_http_client_aliased", "pkg/demo/raw.go", "package demo\nimport h \"net/http\"\nfunc Bad() h.Client { return h.Client{} }\n", ruleNoRawHTTPClient},
		{"raw_http_client_type_alias", "biz/service/demo/type_alias.go", "package demo\nimport \"net/http\"\ntype myClient = http.Client\nfunc Bad() *http.Client { return &myClient{} }\n", ruleNoRawHTTPClient},
		{"raw_http_client_defined_type", "biz/service/demo/defined_type.go", "package demo\nimport \"net/http\"\ntype myClient http.Client\nfunc Bad() myClient { return myClient{} }\n", ruleNoRawHTTPClient},
		{"raw_http_client_slice_elided", "biz/service/demo/slice_elided.go", "package demo\nimport \"net/http\"\nfunc Bad() []http.Client { return []http.Client{{}} }\n", ruleNoRawHTTPClient},
		{"raw_http_client_map_elided", "pkg/demo/map_elided.go", "package demo\nimport \"net/http\"\nfunc Bad() map[string]http.Client { return map[string]http.Client{\"x\": {}} }\n", ruleNoRawHTTPClient},
		{"raw_http_new_client", "biz/service/demo/new.go", "package demo\nimport \"net/http\"\nfunc Bad() *http.Client { return new(http.Client) }\n", ruleNoRawHTTPClient},
		{"raw_http_default_client", "biz/service/demo/def.go", "package demo\nimport \"net/http\"\nvar Bad = http.DefaultClient\n", ruleNoRawHTTPClient},
		{"raw_http_default_transport", "biz/service/demo/def_tr.go", "package demo\nimport \"net/http\"\nvar Bad = http.DefaultTransport\n", ruleNoRawHTTPClient},
		{"raw_http_func_param_value", "biz/service/demo/fn_param.go", "package demo\nimport \"net/http\"\nfunc Bad(c http.Client) { _ = c }\n", ruleNoRawHTTPClient},
		{"raw_http_func_named_return", "pkg/demo/fn_ret.go", "package demo\nimport \"net/http\"\nfunc Bad() (c http.Client) { return }\n", ruleNoRawHTTPClient},
		{"raw_http_direct_funcs", "pkg/demo/calls.go", "package demo\nimport \"net/http\"\nfunc Bad() { _, _ = http.Get(\"https://x\"); _, _ = http.Post(\"https://x\", \"\", nil); _, _ = http.PostForm(\"https://x\", nil); _, _ = http.Head(\"https://x\") }\n", ruleNoRawHTTPClient},
		{"raw_go_in_handler", "biz/handler/demo/bad_go.go", "package demo\nfunc BadHandler() { go func() {}() }\n", ruleNoRawGoInHandler},
		{"parallel_setenv_same", "biz/service/demo/c1_test.go", "package demo\nimport \"testing\"\nfunc TestC1(t *testing.T) { t.Parallel(); t.Setenv(\"K\", \"V\") }\n", ruleNoParallelWithSetenv},
		{"parallel_parent_setenv_child", "biz/service/demo/c2_test.go", "package demo\nimport \"testing\"\nfunc TestC2(t *testing.T) { t.Parallel(); t.Run(\"sub\", func(t *testing.T) { t.Setenv(\"K\", \"V\") }) }\n", ruleNoParallelWithSetenv},
		{"setenv_parent_parallel_child", "biz/service/demo/c3_test.go", "package demo\nimport \"testing\"\nfunc TestC3(t *testing.T) { t.Setenv(\"K\", \"V\"); t.Run(\"sub\", func(t *testing.T) { t.Parallel() }) }\n", ruleNoParallelWithSetenv},
		{"subtest_parallel_and_setenv", "pkg/demo/c4_test.go", "package demo\nimport \"testing\"\nfunc TestC4(t *testing.T) { t.Run(\"sub\", func(t *testing.T) { t.Parallel(); t.Setenv(\"K\", \"V\") }) }\n", ruleNoParallelWithSetenv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, serverRoot := makeCleanRepoFixture(t)
			writeFixture(t, serverRoot, tc.relPath, tc.content)
			var out bytes.Buffer
			if err := run([]string{"--root", serverRoot}, &out, &out); err == nil || !strings.Contains(err.Error(), "["+tc.wantRule+"]") {
				t.Fatalf("expected [%s] violation for %s, got: %v", tc.wantRule, tc.relPath, err)
			}
		})
	}
}
