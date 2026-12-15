package permission

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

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
	dFallback, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "edit_file", map[string]any{
		"file_path": filepath.Join(worktree, "notes.txt"),
	}, &RiskMetadata{HarnessSupportsSmartAuto: &noSmart}, ModeInherit)
	if err != nil {
		t.Fatalf("Decide unexpected err: %v", err)
	}
	if !dFallback.FallbackApplied || dFallback.EffectiveMode != ModeAsk || dFallback.Action != ActionAsk {
		t.Fatalf("expected smart_auto fallback to ask, got %+v", dFallback)
	}

	// full_access disabled by host falls back to ask.
	dFullDisabled, err := engine.Decide(ctx, basePolicy, ModeFullAccess, "bash", map[string]any{
		"command": "rm -rf tmp",
	}, nil, ModeInherit)
	if err != nil {
		t.Fatalf("Decide unexpected err: %v", err)
	}
	if !dFullDisabled.FallbackApplied || dFullDisabled.EffectiveMode != ModeAsk || dFullDisabled.Action != ActionAsk {
		t.Fatalf("expected full_access disabled fallback to ask, got %+v", dFullDisabled)
	}

	// accept_edits allows L1 workspace edit but asks for L1 shell.
	dEdit, err := engine.Decide(ctx, basePolicy, ModeAcceptEdits, "edit_file", map[string]any{
		"file_path": filepath.Join(worktree, "notes.txt"),
	}, nil, ModeInherit)
	if err != nil || dEdit.Action != ActionAllow || dEdit.RiskLevel != RiskL1 {
		t.Fatalf("expected accept_edits allow L1 edit, got %+v err=%v", dEdit, err)
	}
	dShellAsk, err := engine.Decide(ctx, basePolicy, ModeAcceptEdits, "bash", map[string]any{
		"command": "git status",
	}, nil, ModeInherit)
	if err != nil || dShellAsk.Action != ActionAsk || dShellAsk.RiskLevel != RiskL1 {
		t.Fatalf("expected accept_edits ask on L1 shell, got %+v err=%v", dShellAsk, err)
	}

	// smart_auto allows L1 shell, L1 localhost browser write, and L1 whitelisted computer background write.
	dShellAuto, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "bash", map[string]any{
		"command": "git status",
	}, nil, ModeInherit)
	if err != nil || dShellAuto.Action != ActionAllow {
		t.Fatalf("expected smart_auto allow L1 shell, got %+v err=%v", dShellAuto, err)
	}
	dBrowserLocal, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "browser_act", nil, &RiskMetadata{
		URLOrigin: "http://127.0.0.1:3000",
	}, ModeInherit)
	if err != nil || dBrowserLocal.Action != ActionAllow || dBrowserLocal.Category != CategoryBrowserLocalhostWrite {
		t.Fatalf("expected localhost browser L1 allow, got %+v err=%v", dBrowserLocal, err)
	}
	dBrowserExt, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "browser_act", nil, &RiskMetadata{
		URLOrigin: "https://localhost.evil.com",
	}, ModeInherit)
	if err != nil || dBrowserExt.Action != ActionAsk || dBrowserExt.RiskLevel != RiskL2 {
		t.Fatalf("expected external lookalike origin to ask L2, got %+v err=%v", dBrowserExt, err)
	}
	dHandoff, err := engine.Decide(ctx, Policy{AllowFullAccess: true}, ModeFullAccess, "browser_handoff", nil, &RiskMetadata{
		HandoffReason: "2fa",
	}, ModeInherit)
	if err != nil || dHandoff.Action != ActionAsk || dHandoff.Category != CategoryBrowserHandoff {
		t.Fatalf("browser_handoff must always ask even under full_access, got %+v err=%v", dHandoff, err)
	}
	dCompBG, err := engine.Decide(ctx, basePolicy, ModeSmartAuto, "computer_act", nil, &RiskMetadata{
		AppBundleID:        "com.apple.TextEdit",
		RequiresForeground: false,
	}, ModeInherit)
	if err != nil || dCompBG.Action != ActionAllow || dCompBG.RiskLevel != RiskL1 {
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
		args map[string]any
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
			args: map[string]any{"file_path": filepath.Join(elloHome, "ello.db")},
		},
		{
			name: "l3_nested_powershell_op",
			tool: "bash",
			args: map[string]any{"command": `powershell.exe -NoProfile -Command "op.exe item get prod"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision, err := engine.Enforce(ctx, policy, ModeFullAccess, tc.tool, tc.args, tc.meta, ModeFullAccess)
			if !errors.Is(err, errno.HardBlockedL3) {
				t.Fatalf("expected errno.HardBlockedL3, got err=%v decision=%+v", err, decision)
			}
			errNo := errno.FromError(err)
			if errNo.HTTPStatus != http.StatusForbidden {
				t.Fatalf("expected HTTP 403, got %d", errNo.HTTPStatus)
			}
			if decision.Action != ActionHardBlockedL3 || decision.RiskLevel != RiskL3 {
				t.Fatalf("expected HARD_BLOCKED_L3 / L3, got %+v", decision)
			}
		})
	}
}
