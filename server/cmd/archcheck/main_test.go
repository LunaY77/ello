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

func makeCleanRepoFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, "cmd/ello-server/main.go", "package main\n\nfunc main() {}\n")
	writeFixture(t, root, "biz/pack/pack.go", "package pack\n\nfunc decodeStrictJSON() {}\n")
	writeFixture(t, root, "biz/handler/auth/handler.go", `package auth

type Handler struct{}

func (h *Handler) Ping(c any) {
	_ = pack.Bind(c, nil)
}
`)
	writeFixture(t, root, "biz/service/auth/service.go", "package auth\n\ntype Service struct{}\n")
	writeFixture(t, root, "docs/archcheck-baseline.json", "{\"entries\": []}\n")
	return root
}

func TestArchcheckPassesCleanFixture(t *testing.T) {
	root := makeCleanRepoFixture(t)
	var out bytes.Buffer
	if err := run([]string{"--root", root}, &out, &out); err != nil {
		t.Fatalf("expected clean fixture to pass, got error: %v", err)
	}
	if !strings.Contains(out.String(), "archcheck PASSED") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestArchcheckAllEightRulesInterceptViolations(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T, root string)
		wantRule string
	}{
		{
			name: "rule1_fake_model_anchor",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/handler/demo/handler.go", "package demo\n\nvar _ *HealthResponse\n")
			},
			wantRule: ruleFakeModelAnchor,
		},
		{
			name: "rule2a_di_handler_missing_bind",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/handler/auth/handler.go", "package auth\n\ntype Handler struct{}\n\nfunc (h *Handler) Ping() {}\n")
			},
			wantRule: ruleDIMissingBind,
		},
		{
			name: "rule2b_di_handler_private_named_body_struct",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/handler/auth/handler.go", "package auth\n\ntype privateReq struct{ Name string }\n\nfunc Ping(c any) { _ = pack.Bind(c, &privateReq{}) }\n")
			},
			wantRule: ruleDIPrivateBody,
		},
		{
			name: "rule2b_di_handler_inline_anonymous_body_struct",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/handler/auth/handler.go", "package auth\n\nfunc Ping(c any) {\n\tvar body struct{ Name string }\n\t_ = pack.Bind(c, &body)\n}\n")
			},
			wantRule: ruleDIPrivateBody,
		},
		{
			name: "rule3_legacy_handler_glue_outside_pack",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/handler/demo/glue.go", "package demo\n\nvar currentHandler any\n\nfunc ConfigureDefault() {}\nfunc writeJSON() {}\n")
			},
			wantRule: ruleLegacyHandlerGlue,
		},
		{
			name: "rule4a_handler_map_string_any",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/handler/demo/h.go", "package demo\n\nfunc Foo() map[string]any { return nil }\n")
			},
			wantRule: ruleHandlerMapAny,
		},
		{
			name: "rule4b_service_map_string_any",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/service/auth/s.go", "package auth\n\nfunc Foo() map[string]interface{} { return nil }\n")
			},
			wantRule: ruleServiceMapAny,
		},
		{
			name: "rule5a_max_file_lines",
			setup: func(t *testing.T, root string) {
				body := "package big\n" + strings.Repeat("// filler line\n", 505)
				writeFixture(t, root, "biz/service/demo/big.go", body)
			},
			wantRule: ruleMaxFileLines,
		},
		{
			name: "rule5b_max_main_lines",
			setup: func(t *testing.T, root string) {
				body := "package main\nfunc main() {}\n" + strings.Repeat("// filler\n", 125)
				writeFixture(t, root, "cmd/ello-server/main.go", body)
			},
			wantRule: ruleMaxMainLines,
		},
		{
			name: "rule6_internal_code_ids_in_comment",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/service/demo/code.go", "package demo\n\n// Implements HTTP-001 and M1-A2.\nfunc Foo() {}\n")
			},
			wantRule: ruleInternalCodeIDs,
		},
		{
			name: "rule7a_auth_store_deleted",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/dal/adapters/auth_store.go", "package adapters\n")
			},
			wantRule: ruleNoNewDALAdapters,
		},
		{
			name: "rule7b_no_new_adapter_file",
			setup: func(t *testing.T, root string) {
				writeFixture(t, root, "biz/dal/adapters/custom_store.go", "package adapters\n")
			},
			wantRule: ruleNoNewDALAdapters,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := makeCleanRepoFixture(t)
			tc.setup(t, root)
			var out bytes.Buffer
			err := run([]string{"--root", root}, &out, &out)
			if err == nil {
				t.Fatalf("expected violation for %s, got PASS", tc.wantRule)
			}
			if !strings.Contains(err.Error(), "["+tc.wantRule+"]") {
				t.Fatalf("expected error containing [%s], got:\n%v", tc.wantRule, err)
			}
		})
	}
}

func TestArchcheckRatchetRejectsStaleAndStage1BaselineEntries(t *testing.T) {
	t.Run("stale_zero_violation_entry_fails", func(t *testing.T) {
		root := makeCleanRepoFixture(t)
		writeFixture(t, root, "docs/archcheck-baseline.json", `{"entries":[{"rule":"handler-map-string-any","file":"biz/handler/bot/handler.go","count":2}]}`)
		var out bytes.Buffer
		err := run([]string{"--root", root}, &out, &out)
		if err == nil || !strings.Contains(err.Error(), "stale baseline entry") {
			t.Fatalf("expected stale baseline error, got: %v", err)
		}
	})

	t.Run("loose_count_entry_fails", func(t *testing.T) {
		root := makeCleanRepoFixture(t)
		writeFixture(t, root, "biz/service/bot/s.go", "package bot\n\nfunc F() map[string]any { return nil }\n")
		writeFixture(t, root, "docs/archcheck-baseline.json", `{"entries":[{"rule":"service-map-string-any","file":"biz/service/bot/s.go","count":3}]}`)
		var out bytes.Buffer
		err := run([]string{"--root", root}, &out, &out)
		if err == nil || !strings.Contains(err.Error(), "stale baseline count 3 exceeds actual 1") {
			t.Fatalf("expected loose baseline count error, got: %v", err)
		}
	})

	t.Run("stage1_exemption_forbidden", func(t *testing.T) {
		root := makeCleanRepoFixture(t)
		writeFixture(t, root, "docs/archcheck-baseline.json", `{"entries":[{"rule":"no-internal-code-ids","file":"biz/service/auth/service.go","count":1}]}`)
		var out bytes.Buffer
		err := run([]string{"--root", root}, &out, &out)
		if err == nil || !strings.Contains(err.Error(), "Stage 1 path biz/service/auth/service.go must have 0 baseline exemptions") {
			t.Fatalf("expected Stage 1 zero-exemption error, got: %v", err)
		}
	})

	t.Run("exact_legacy_baseline_passes", func(t *testing.T) {
		root := makeCleanRepoFixture(t)
		writeFixture(t, root, "biz/service/bot/s.go", "package bot\n\nfunc F() map[string]any { return nil }\n")
		writeFixture(t, root, "docs/archcheck-baseline.json", `{"entries":[{"rule":"service-map-string-any","file":"biz/service/bot/s.go","count":1}]}`)
		var out bytes.Buffer
		if err := run([]string{"--root", root}, &out, &out); err != nil {
			t.Fatalf("expected exact legacy baseline to pass, got: %v", err)
		}
	})
}
