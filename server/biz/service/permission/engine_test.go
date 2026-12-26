package permission

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/permission/shell"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestPermissionEngineModeResolutionAndMatrix(t *testing.T) {
	worktree, _, basePolicy := setupTestWorkspace(t)
	basePolicy.DefaultMode = ModeAcceptEdits
	basePolicy.AllowFullAccess = false
	basePolicy.WhitelistedComputerApps = map[string]struct{}{"com.apple.TextEdit": {}}

	engine := NewEngine(nil, nil)
	ctx := context.Background()

	// Mode precedence: session > bot > project > global.
	pWithProj := basePolicy
	pWithProj.ProjectDefaultMode = ModeSmartAuto
	if got := engine.ResolveMode(pWithProj, ModeInherit, ModeInherit); got != ModeSmartAuto {
		t.Fatalf("expected project default smart_auto, got %s", got)
	}
	if got := engine.ResolveMode(pWithProj, ModeInherit, ModeAsk); got != ModeAsk {
		t.Fatalf("expected bot override ask, got %s", got)
	}
	if got := engine.ResolveMode(pWithProj, ModeAcceptEdits, ModeAsk); got != ModeAcceptEdits {
		t.Fatalf("expected session override accept_edits, got %s", got)
	}

	// smart_auto falls back to ask when harness does not support it.
	noSmart := false
	dFallback, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "edit_file",
		NewPathInput(filepath.Join(worktree, "notes.txt")),
		&RiskMetadata{HarnessSupportsSmartAuto: &noSmart}, ModeInherit)
	if err != nil {
		t.Fatalf("Decide unexpected err: %v", err)
	}
	if !dFallback.FallbackApplied || dFallback.EffectiveMode != ModeAsk || dFallback.Action != ActionAsk {
		t.Fatalf("expected smart_auto fallback to ask, got %+v", dFallback)
	}

	// full_access disabled by host falls back to ask.
	dFullDisabled, err := engine.Decide(ctx, basePolicy, ModeFullAccess, "bash",
		NewCommandInput("rm -rf tmp"), nil, ModeInherit)
	if err != nil {
		t.Fatalf("Decide unexpected err: %v", err)
	}
	if !dFullDisabled.FallbackApplied || dFullDisabled.EffectiveMode != ModeAsk || dFullDisabled.Action != ActionAsk {
		t.Fatalf("expected full_access disabled fallback to ask, got %+v", dFullDisabled)
	}

	// accept_edits allows L1 workspace edit (including Codex file_edit) inside AllowedRoots,
	// asks for out-of-root file_edit, and asks for L1 shell.
	dEdit, err := engine.Decide(ctx, basePolicy, ModeAcceptEdits, "edit_file",
		NewPathInput(filepath.Join(worktree, "notes.txt")), nil, ModeInherit)
	if err != nil || dEdit.Action != ActionAllow || dEdit.RiskLevel != shell.RiskL1 {
		t.Fatalf("expected accept_edits allow L1 edit, got %+v err=%v", dEdit, err)
	}
	dCodexEdit, err := engine.Decide(ctx, basePolicy, ModeAcceptEdits, "file_edit",
		NewPathInput(filepath.Join(worktree, "notes.txt")), nil, ModeInherit)
	if err != nil || dCodexEdit.Action != ActionAllow || dCodexEdit.Category != CategoryWorkspaceFileEdit {
		t.Fatalf("expected accept_edits allow Codex file_edit, got %+v err=%v", dCodexEdit, err)
	}
	dCodexEditOutside, err := engine.Decide(ctx, basePolicy, ModeAcceptEdits, "file_edit",
		NewPathInput(filepath.Join(filepath.Dir(worktree), "outside.txt")), nil, ModeInherit)
	if err != nil || dCodexEditOutside.Action != ActionAsk || dCodexEditOutside.Category != CategoryOutOfRootAccess {
		t.Fatalf("expected accept_edits ask on out-of-root file_edit, got %+v err=%v", dCodexEditOutside, err)
	}
	dShellAsk, err := engine.Decide(ctx, basePolicy, ModeAcceptEdits, "bash",
		NewCommandInput("git status"), nil, ModeInherit)
	if err != nil || dShellAsk.Action != ActionAsk || dShellAsk.RiskLevel != shell.RiskL1 {
		t.Fatalf("expected accept_edits ask on L1 shell, got %+v err=%v", dShellAsk, err)
	}

	// smart_auto allows L1 shell, L1 localhost browser write, and L1 whitelisted computer background write.
	dShellAuto, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "bash",
		NewCommandInput("git status"), nil, ModeInherit)
	if err != nil || dShellAuto.Action != ActionAllow {
		t.Fatalf("expected smart_auto allow L1 shell, got %+v err=%v", dShellAuto, err)
	}
	dBrowserLocal, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "browser_act", ToolInput{}, &RiskMetadata{
		URLOrigin: "http://127.0.0.1:3000",
	}, ModeInherit)
	if err != nil || dBrowserLocal.Action != ActionAllow || dBrowserLocal.Category != CategoryBrowserLocalhostWrite {
		t.Fatalf("expected localhost browser L1 allow, got %+v err=%v", dBrowserLocal, err)
	}
	dBrowserExt, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "browser_act", ToolInput{}, &RiskMetadata{
		URLOrigin: "https://localhost.evil.com",
	}, ModeInherit)
	if err != nil || dBrowserExt.Action != ActionAsk || dBrowserExt.RiskLevel != shell.RiskL2 {
		t.Fatalf("expected external lookalike origin to ask L2, got %+v err=%v", dBrowserExt, err)
	}
	dHandoff, err := engine.Decide(ctx, Policy{AllowFullAccess: true}, ModeFullAccess, "browser_handoff", ToolInput{}, &RiskMetadata{
		HandoffReason: "2fa",
	}, ModeInherit)
	if err != nil || dHandoff.Action != ActionAsk || dHandoff.Category != CategoryBrowserHandoff {
		t.Fatalf("browser_handoff must always ask even under full_access, got %+v err=%v", dHandoff, err)
	}
	dCompBG, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "computer_act", ToolInput{}, &RiskMetadata{
		AppBundleID:        "com.apple.TextEdit",
		RequiresForeground: false,
	}, ModeInherit)
	if err != nil || dCompBG.Action != ActionAllow || dCompBG.RiskLevel != shell.RiskL1 {
		t.Fatalf("expected whitelisted background computer action allow, got %+v err=%v", dCompBG, err)
	}
}

func TestPermissionEngineEnforceHardBlocksL3With403(t *testing.T) {
	_, elloHome, policy := setupTestWorkspace(t)
	policy.AllowFullAccess = true
	engine := NewEngine(nil, nil)
	ctx := context.Background()

	cases := []struct {
		name string
		tool string
		args ToolInput
		meta *RiskMetadata
	}{
		{
			name: "l3_vault_app_bundle",
			tool: "computer_act",
			meta: &RiskMetadata{AppBundleID: "com.1password.mac"},
		},
		{
			name: "l3_browser_password_settings",
			tool: "browser_goto",
			meta: &RiskMetadata{URLOrigin: "chrome://settings/passwords"},
		},
		{
			name: "l3_ello_db_read",
			tool: "read_file",
			args: NewPathInput(filepath.Join(elloHome, "ello.db")),
		},
		{
			name: "l3_nested_powershell_op",
			tool: "bash",
			args: NewCommandInput(`powershell.exe -NoProfile -Command "op.exe item get prod"`),
		},
		{
			name: "l3_json_null_command_fallback_cmd",
			tool: "bash",
			args: ToolInputFromJSON(json.RawMessage(`{"command": null, "cmd": "op item get secret"}`)),
		},
		{
			name: "l3_json_null_element_in_paths_slice",
			tool: "read_file",
			args: ToolInputFromAny(map[string]any{
				"paths": []any{nil, filepath.Join(elloHome, "ello.db")},
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision, err := engine.Enforce(ctx, policy, ModeSmartAuto, tc.tool, tc.args, tc.meta, ModeSmartAuto)
			if !errors.Is(err, errno.PolicyBlocked) {
				t.Fatalf("expected errno.PolicyBlocked in controlled mode, got err=%v decision=%+v", err, decision)
			}
			errNo := errno.FromError(err)
			if errNo.HTTPStatus() != http.StatusForbidden {
				t.Fatalf("expected HTTP 403, got %d", errNo.HTTPStatus())
			}
			if decision.Action != ActionHardBlockedL3 || decision.RiskLevel != shell.RiskL3 {
				t.Fatalf("expected HARD_BLOCKED_L3 / L3, got %+v", decision)
			}

			// Under true full_access (AllowFullAccess=true), all non-handoff tool calls auto-allow with zero L3 block.
			fullDec, fullErr := engine.Enforce(ctx, policy, ModeFullAccess, tc.tool, tc.args, tc.meta, ModeFullAccess)
			if fullErr != nil || fullDec.Action != ActionAllow {
				t.Fatalf("expected true full_access auto-allow for %s, got dec=%+v err=%v", tc.name, fullDec, fullErr)
			}
		})
	}
}

func TestToolInputRejectsJSONNullAndNonStrings(t *testing.T) {
	t.Run("ExtractCommandText skips null and non-string command keys", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
			want string
		}{
			{
				name: "null command falls through to cmd",
				raw:  `{"command": null, "cmd": "op item get secret"}`,
				want: "op item get secret",
			},
			{
				name: "padded null and number fall through to script",
				raw:  `{"command":  null , "cmd": 123, "script": "echo ok"}`,
				want: "echo ok",
			},
			{
				name: "object command falls through to CommandLine",
				raw:  `{"command": {"nested": true}, "CommandLine": "git status"}`,
				want: "git status",
			},
			{
				name: "all null returns empty",
				raw:  `{"command": null, "cmd": null}`,
				want: "",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ti := ToolInputFromJSON(json.RawMessage(tc.raw))
				if got := ExtractCommandText(ti); got != tc.want {
					t.Fatalf("ExtractCommandText(%s) = %q, want %q", tc.raw, got, tc.want)
				}
			})
		}
	})

	t.Run("StringField rejects null and non-string tokens", func(t *testing.T) {
		ti := ToolInputFromJSON(json.RawMessage(`{
			"null_val": null,
			"padded_null":   null  ,
			"num_val": 42,
			"bool_val": true,
			"obj_val": {"a": 1},
			"arr_val": ["x"],
			"str_val": "hello",
			"empty_str": ""
		}`))
		for _, key := range []string{"null_val", "padded_null", "num_val", "bool_val", "obj_val", "arr_val", "missing"} {
			if got, ok := ti.StringField(key); ok || got != "" {
				t.Fatalf("StringField(%q) = (%q, %v), want (\"\", false)", key, got, ok)
			}
		}
		if got, ok := ti.StringField("str_val"); !ok || got != "hello" {
			t.Fatalf("StringField(str_val) = (%q, %v), want (\"hello\", true)", got, ok)
		}
		if got, ok := ti.StringField("empty_str"); !ok || got != "" {
			t.Fatalf("StringField(empty_str) = (%q, %v), want (\"\", true)", got, ok)
		}
	})

	t.Run("StringSliceField skips null and non-string elements", func(t *testing.T) {
		ti := ToolInputFromJSON(json.RawMessage(`{
			"paths": [null, "/etc/passwd", 123, {"a": 1}, true, "/tmp/demo"],
			"null_array": null,
			"not_array": "single"
		}`))
		want := []string{"/etc/passwd", "/tmp/demo"}
		if got := ti.StringSliceField("paths"); !slices.Equal(got, want) {
			t.Fatalf("StringSliceField(paths) = %#v, want %#v", got, want)
		}
		if got := ti.StringSliceField("null_array"); got != nil {
			t.Fatalf("StringSliceField(null_array) = %#v, want nil", got)
		}
		if got := ti.StringSliceField("not_array"); got != nil {
			t.Fatalf("StringSliceField(not_array) = %#v, want nil", got)
		}
	})

	t.Run("ToolInputFromJSON and ToolInputFromAny reject non-object payloads", func(t *testing.T) {
		for _, raw := range []string{"", "null", "  null  ", "[]", `"str"`, "123"} {
			if ti := ToolInputFromJSON(json.RawMessage(raw)); len(ti.Fields) != 0 {
				t.Fatalf("ToolInputFromJSON(%q) = %+v, want empty", raw, ti)
			}
		}
		var nilPtr *ToolInput
		if ti := ToolInputFromAny(nilPtr); len(ti.Fields) != 0 {
			t.Fatalf("ToolInputFromAny(nilPtr) = %+v, want empty", ti)
		}
	})
}

func TestToolInputCaseShadowingAndL3Protection(t *testing.T) {
	worktree, elloHome, policy := setupTestWorkspace(t)
	policy.DefaultMode = ModeSmartAuto
	policy.AllowFullAccess = true
	engine := NewEngine(nil, nil)
	ctx := context.Background()

	safeFile := filepath.Join(worktree, "ok.txt")
	protectedDB := filepath.Join(elloHome, "ello.db")
	safeFileJSON, _ := json.Marshal(safeFile)
	protectedDBJSON, _ := json.Marshal(protectedDB)

	shellCases := []struct {
		name string
		raw  string
	}{
		{"uppercase COMMAND op vault", `{"COMMAND":"op item get secret"}`},
		{"benign lowercase command shadowed by uppercase COMMAND", `{"command":"ls","COMMAND":"op item get secret"}`},
		{"benign lowercase command shadowed by uppercase CMD", `{"command":"ls","CMD":"op item get secret"}`},
		{"null command falls back to cmd", `{"command":null,"cmd":"op item get secret"}`},
		{"null uppercase COMMAND falls back to cmd", `{"COMMAND":null,"cmd":"op item get secret"}`},
		{"mixed-case CommandLine", `{"CommandLine":"op item get secret"}`},
		{"uppercase COMMAND_LINE", `{"COMMAND_LINE":"op item get secret"}`},
	}
	for _, tc := range shellCases {
		t.Run(tc.name, func(t *testing.T) {
			ti := ToolInputFromJSON(json.RawMessage(tc.raw))
			dec, err := engine.Decide(ctx, policy, ModeSmartAuto, "bash", ti, nil, "")
			if err != nil {
				t.Fatalf("Decide returned unexpected error: %v", err)
			}
			if dec.Action != ActionHardBlockedL3 || dec.RiskLevel != shell.RiskL3 {
				t.Fatalf("expected HARD_BLOCKED_L3 for %s, got action=%s risk=%s reason=%q", tc.name, dec.Action, dec.RiskLevel, dec.Reason)
			}
		})
	}

	// Verify shadowed L2 command is not masked by a benign lowercase L1 command under smart_auto.
	t.Run("smart_auto escalates shadowed L2 COMMAND over benign L1 command", func(t *testing.T) {
		ti := ToolInputFromJSON(json.RawMessage(`{"command":"ls","COMMAND":"rm -rf /"}`))
		dec, err := engine.Decide(ctx, policy, ModeSmartAuto, "bash", ti, nil, "")
		if err != nil {
			t.Fatalf("Decide returned unexpected error: %v", err)
		}
		if dec.Action != ActionAsk || dec.RiskLevel != shell.RiskL2 {
			t.Fatalf("expected ActionAsk/L2 for shadowed L2 COMMAND, got action=%s risk=%s reason=%q", dec.Action, dec.RiskLevel, dec.Reason)
		}
	})

	pathCases := []struct {
		name string
		raw  string
	}{
		{"uppercase FILE_PATH protected db", `{"FILE_PATH":` + string(protectedDBJSON) + `}`},
		{"benign file_path shadowed by uppercase FILE_PATH", `{"file_path":` + string(safeFileJSON) + `,"FILE_PATH":` + string(protectedDBJSON) + `}`},
		{"null file_path shadowed by uppercase FILE_PATH", `{"file_path":null,"FILE_PATH":` + string(protectedDBJSON) + `}`},
		{"uppercase PATHS slice with protected db", `{"PATHS":[` + string(safeFileJSON) + `,` + string(protectedDBJSON) + `]}`},
	}
	for _, tc := range pathCases {
		t.Run(tc.name, func(t *testing.T) {
			ti := ToolInputFromJSON(json.RawMessage(tc.raw))
			dec, err := engine.Decide(ctx, policy, ModeSmartAuto, "read_file", ti, nil, "")
			if err != nil {
				t.Fatalf("Decide returned unexpected error: %v", err)
			}
			if dec.Action != ActionHardBlockedL3 || dec.RiskLevel != shell.RiskL3 {
				t.Fatalf("expected HARD_BLOCKED_L3 for %s, got action=%s risk=%s reason=%q", tc.name, dec.Action, dec.RiskLevel, dec.Reason)
			}
		})
	}
}

func TestWindowsDPAPIAndCredentialVaultL3Protection(t *testing.T) {
	ctx := context.Background()
	_, _, policy := setupTestWorkspace(t)
	engine := NewEngine(nil, nil)

	sensitiveWinPaths := []string{
		`C:\Users\alice\AppData\Roaming\Microsoft\Protect\S-1-5-21-123\masterkey`,
		`C:\Users\alice\AppData\Roaming\Microsoft\Credentials\cred1`,
		`C:\Users\alice\AppData\Local\Microsoft\Credentials\cred2`,
		`C:\Users\alice\AppData\Local\Microsoft\Vault\Policy.vpol`,
	}
	for _, p := range sensitiveWinPaths {
		t.Run(p, func(t *testing.T) {
			pathJSON, _ := json.Marshal(p)
			ti := ToolInputFromJSON(json.RawMessage(`{"file_path":` + string(pathJSON) + `}`))
			dec, err := engine.Decide(ctx, policy, ModeSmartAuto, "read_file", ti, nil, "")
			if err != nil {
				t.Fatalf("Decide returned unexpected error: %v", err)
			}
			if dec.Action != ActionHardBlockedL3 || dec.RiskLevel != shell.RiskL3 {
				t.Fatalf("expected HARD_BLOCKED_L3 for %q, got action=%s risk=%s reason=%q", p, dec.Action, dec.RiskLevel, dec.Reason)
			}
		})
	}
}
