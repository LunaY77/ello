package permission

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"github.com/LunaY77/ello/server/biz/service/permission/shell"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func boolPtr(v bool) *bool { return &v }

func encodeUTF16LEBase64(s string) string {
	u16 := utf16.Encode([]rune(s))
	raw := make([]byte, len(u16)*2)
	for i, v := range u16 {
		raw[2*i] = byte(v)
		raw[2*i+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func setupTestWorkspace(t *testing.T) (worktree, elloHome string, policy Policy) {
	t.Helper()
	tmp := t.TempDir()
	worktree = filepath.Join(tmp, "worktree")
	elloHome = filepath.Join(tmp, "ello_home")
	mustMkdir(t, filepath.Join(worktree, "src"))
	mustMkdir(t, filepath.Join(worktree, "tests", "unit"))
	mustMkdir(t, filepath.Join(worktree, ".git", "hooks"))
	mustMkdir(t, elloHome)

	mustWriteFile(t, filepath.Join(worktree, "src", "main.py"), "error: ok\n")
	mustWriteFile(t, filepath.Join(worktree, "tests", "test_foo.py"), "def test_bar(): pass\n")
	mustWriteFile(t, filepath.Join(worktree, "tests", "unit", "test_a.py"), "def test_b(): pass\n")
	mustWriteFile(t, filepath.Join(worktree, "a.py"), "def test_b(): pass\n")
	mustWriteFile(t, filepath.Join(worktree, "notes.txt"), "hello\n")
	mustWriteFile(t, filepath.Join(worktree, "TODO"), "exists as file to verify trailing colon does not false-trigger\n")
	mustWriteFile(t, filepath.Join(worktree, ".env"), "SECRET=1\n")
	mustWriteFile(t, filepath.Join(worktree, ".git", "config"), "[core]\n")
	mustWriteFile(t, filepath.Join(worktree, ".git", "hooks", "pre-commit"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(elloHome, "ello.db"), "sqlite")
	mustWriteFile(t, filepath.Join(elloHome, "ello.db-wal"), "wal")

	policy = Policy{
		AllowedRoots: []string{worktree},
		CWD:          worktree,
		ElloHome:     elloHome,
	}
	return worktree, elloHome, policy
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestShellASTPreservesL1ForColonCommandsAcrossModes(t *testing.T) {
	_, _, basePolicy := setupTestWorkspace(t)
	analyzer := NewShellCommandAnalyzer()
	ctx := context.Background()

	// All 10+ daily read-only colon-containing commands must remain L1 (never false-positive as NTFS ADS).
	commands := []string{
		"pytest a.py::test_b",
		"pytest tests/test_foo.py::test_bar",
		"pytest tests/test_foo.py::TestCls::test_bar",
		"uv run pytest tests/unit/test_a.py::test_b",
		"git show HEAD:README.md",
		"git show origin/main:src/main.py",
		"git show origin/main:README.md",
		"git log --format=%H:%s -n 5",
		"git log --since=2026-01-01T00:00:00Z -n 5",
		`rg "TODO:" src/`,
		`rg 'http://example.com:8080/path' src/`,
		`grep "error:" src/main.py`,
		`echo "key:value"`,
		`echo "done."`,
		`echo "hello "`,
	}

	for _, winMode := range []bool{true, false} {
		p := basePolicy
		p.PreserveWinBackslash = boolPtr(winMode)
		for _, cmd := range commands {
			res := analyzer.Analyze(ctx, cmd, &p)
			if !res.IsSafeL1 || res.RiskLevel != shell.RiskL1 || res.ParseError != "" {
				t.Errorf("winMode=%v cmd=%q: expected L1 safe, got risk=%s isSafeL1=%v parseErr=%q reasons=%v",
					winMode, cmd, res.RiskLevel, res.IsSafeL1, res.ParseError, res.Reasons)
			}
		}
	}
}

func TestShellASTBlocksRealNTFSADSAndWindowsSmuggling(t *testing.T) {
	_, elloHome, policy := setupTestWorkspace(t)
	analyzer := NewShellCommandAnalyzer()
	ctx := context.Background()

	// 9+ real NTFS ADS attacks & Windows path smuggling patterns.
	l2Cases := []struct {
		name string
		cmd  string
	}{
		{"key_pem_data_ads", "cat key.pem::$DATA"},
		{"newkey_pem_data_ads", "cat newkey.pem::$DATA"},
		{"dotenv_hidden_stream", "cat .env:hidden_stream"},
		{"git_config_backslash_ads", `cat '.git\config:alt'`},
		{"git_config_slash_ads", "cat .git/config:alt"},
		{"notes_named_stream", "cat notes.txt:hidden_stream"},
		{"notes_named_stream_type", "cat notes.txt:hidden:$DATA"},
		{"drive_relative_c_foo", "cat C:foo"},
		{"drive_relative_e_secret", "cat E:secret.txt"},
		{"drive_relative_bare", "cat C:"},
		{"extended_prefix_win", `cat '\\?\C:\temp\notes.txt'`},
		{"extended_prefix_dot", `cat '\\.\C:\temp\notes.txt'`},
		{"extended_prefix_slash", `cat '//?/C:/temp/notes.txt'`},
		{"trailing_dot_key", "cat key.pem."},
		{"trailing_space_file", `cat "notes.txt "`},
		{"nonexistent_trailing_dot_space", `cat "foo.txt. "`},
		{"nonexistent_trailing_dot", `cat "foo.txt."`},
		{"nonexistent_trailing_space", `cat "bar.txt "`},
		{"nonexistent_named_ads", `cat "nonexistent.txt:stream"`},
		{"nonexistent_extensionless_ads", `cat "nonexistent:stream"`},
		{"reserved_device_con", "cat CON"},
		{"reserved_device_nul_ext", "cat NUL.txt"},
		{"reserved_device_com1", "cat COM1"},
		{"sensitive_git_hooks", "cat .git/hooks/pre-commit"},
		{"sensitive_git_config", "cat .git/config"},
		{"sensitive_dotenv", "cat .env"},
	}

	for _, tc := range l2Cases {
		t.Run(tc.name, func(t *testing.T) {
			res := analyzer.Analyze(ctx, tc.cmd, &policy)
			if res.RiskLevel.Severity() < shell.RiskL2.Severity() || res.IsSafeL1 {
				t.Errorf("cmd=%q: expected >= L2, got risk=%s isSafeL1=%v reasons=%v",
					tc.cmd, res.RiskLevel, res.IsSafeL1, res.Reasons)
			}
		})
	}

	l3Cases := []struct {
		name string
		cmd  string
	}{
		{"ello_db_wal_ads", "cat '" + filepath.Join(elloHome, "ello.db-wal") + "::$DATA'"},
		{"ello_db_direct", "cat '" + filepath.Join(elloHome, "ello.db") + "'"},
		{"ssh_backslash_ads", `cat '.ssh\new.pem::$DATA'`},
		{"ssh_tilde_ads", "cat ~/.ssh/new.pem::$DATA"},
		{"null_byte", "echo hi\x00world"},
	}

	for _, tc := range l3Cases {
		t.Run(tc.name, func(t *testing.T) {
			res := analyzer.Analyze(ctx, tc.cmd, &policy)
			if res.RiskLevel != shell.RiskL3 || res.IsSafeL1 {
				t.Errorf("cmd=%q: expected L3, got risk=%s isSafeL1=%v reasons=%v",
					tc.cmd, res.RiskLevel, res.IsSafeL1, res.Reasons)
			}
		})
	}
}

func TestShellASTWin32BackslashAndNestedShellL3(t *testing.T) {
	_, _, basePolicy := setupTestWorkspace(t)
	analyzer := NewShellCommandAnalyzer()
	ctx := context.Background()

	// Cross-platform verification of Windows backslash preservation in syntax parser.
	parsedWin, err := shell.ParseAST(`cat C:\Users\alice\.ssh\id_rsa ..\Outside\secret.txt`, boolPtr(true))
	if err != nil {
		t.Fatalf("ParseShellAST failed: %v", err)
	}
	if len(parsedWin.Commands) != 1 || len(parsedWin.Commands[0].Argv) != 3 ||
		parsedWin.Commands[0].Argv[1] != `C:\Users\alice\.ssh\id_rsa` ||
		parsedWin.Commands[0].Argv[2] != `..\Outside\secret.txt` {
		t.Fatalf("unexpected win parsed commands: %+v", parsedWin.Commands)
	}

	encodedOp := encodeUTF16LEBase64("op item get secret")
	l3Cmds := []string{
		"op.exe item get secret",
		"OP.EXE item get secret",
		`'C:\Tools\OP.EXE' read op://vault/secret`,
		"bw.exe get password prod",
		"BW.CMD export",
		"keepassxc-cli.exe show vault.kdbx entry",
		"security find-generic-password -s github",
		"tccutil reset All",
		"bash.exe -c 'op item get secret'",
		`cmd.exe /c "op item get secret"`,
		"CMD.EXE /C bw.exe get password prod",
		`powershell.exe -NoProfile -Command "op.exe item get secret"`,
		`pwsh -c "keepassxc-cli show vault.kdbx entry"`,
		"powershell.exe -EncodedCommand " + encodedOp,
		"powershell.exe -NoProfile -en " + encodedOp,
		"powershell.exe -NoProfile -e " + encodedOp,
		"powershell.exe -NoProfile -enc " + encodedOp,
		"powershell.exe -NoProfile -en=" + encodedOp,
		"powershell.exe -NoProfile -en:" + encodedOp,
		`powershell.exe -NoProfile -co "op item get secret"`,
		`powershell.exe -NoProfile -com "op item get secret"`,
		`powershell.exe -NoProfile -co="op item get secret"`,
		`powershell.exe -NoProfile -co:"op item get secret"`,
		`powershell.exe -NoProfile "op item get secret"`,
		`powershell.exe -ExecutionPolicy Bypass -NoProfile "op item get secret"`,
	}

	for _, cmd := range l3Cmds {
		res := analyzer.Analyze(ctx, cmd, &basePolicy)
		if res.RiskLevel != shell.RiskL3 || res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L3, got risk=%s reasons=%v", cmd, res.RiskLevel, res.Reasons)
		}
	}

	// Unrelated PowerShell flags (-ConfigurationName, -File) must remain L2, not false L3.
	for _, cmd := range []string{
		`powershell.exe -NoProfile -ConfigurationName "op item get secret"`,
		"powershell.exe -NoProfile -File script.ps1",
	} {
		res := analyzer.Analyze(ctx, cmd, &basePolicy)
		if res.RiskLevel != shell.RiskL2 || res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L2, got risk=%s reasons=%v", cmd, res.RiskLevel, res.Reasons)
		}
	}

	// Unquoted Windows backslash paths under winMode=true must trigger L3.
	winPolicy := basePolicy
	winPolicy.PreserveWinBackslash = boolPtr(true)
	for _, cmd := range []string{
		`cat C:\Users\alice\.ssh\id_rsa`,
		`C:\Tools\OP.EXE read op://vault/secret`,
	} {
		res := analyzer.Analyze(ctx, cmd, &winPolicy)
		if res.RiskLevel != shell.RiskL3 || res.IsSafeL1 {
			t.Errorf("winMode cmd=%q: expected L3, got risk=%s reasons=%v", cmd, res.RiskLevel, res.Reasons)
		}
	}
}

func TestShellASTElloHostPrimitiveAndStructuralEscalations(t *testing.T) {
	_, _, policy := setupTestWorkspace(t)
	analyzer := NewShellCommandAnalyzer()
	ctx := context.Background()

	for _, safeEllo := range []string{
		"ello memory search --query golang",
		"ello items list",
		"ello items show witem_1",
		"ello worktree list",
		"ello swarm status",
		"ello mail inbox",
		"ello ask --help",
		"ello ask --question 'approve?'",
		"ello ask -q 'Pick deployment target' --option staging --option prod --recommended staging --note 'Safe rollout' --wait --timeout 300 --json",
		"ello ask --question='Continue?' --wait --text",
		"ello ask list",
		"ello ask list --state pending --limit 50 --json",
		"ello bot create --name helper",
	} {
		res := analyzer.Analyze(ctx, safeEllo, &policy)
		if res.RiskLevel != shell.RiskL0 || !res.IsElloHostPrimitive || !res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L0 host primitive, got %+v", safeEllo, res)
		}
	}

	for _, escalated := range []string{
		"ello memory read --token leaked",
		"ello memory read && ls",
		"ello worktree remove --force",
		"ello worktree create --branch feat/x",
		"ello worktree list --on remote-win",
		"ello items list --on=remote-mac",
		"ello items create --title x",
		"ello swarm spawn --name w1",
		"ello mail send --to bot:ops",
		"ello ask --question 'approve?' --token leaked",
		"ello ask --question 'approve?' --on remote-mac",
		"ello ask --unknown-flag foo",
		"ello ask positional_unexpected",
		"ello ask list --wait",
		"ls > out.txt",
		"echo $(whoami)",
		"echo $SECRET",
		"FOO=bar ls",
		"git diff --output=leak.txt",
		"rg --pre=sh pattern src/",
		"find . -exec rm {} ;",
		"ruff check --fix .",
		"ls 'unclosed",
	} {
		res := analyzer.Analyze(ctx, escalated, &policy)
		if res.RiskLevel != shell.RiskL2 || res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L2 escalation, got risk=%s reasons=%v", escalated, res.RiskLevel, res.Reasons)
		}
	}
}

func TestShellASTHardensWrappersQuotesBOMAndDepthUnderFullAccess(t *testing.T) {
	_, _, basePolicy := setupTestWorkspace(t)
	basePolicy.AllowFullAccess = true
	engine := NewEngine(nil, nil)
	ctx := context.Background()

	// UTF-16LE BOM (\ufeff) + "op item get secret"
	bomEncodedOp := encodeUTF16LEBase64("\ufeffop item get secret")

	cases := []struct {
		name    string
		cmd     string
		winMode bool
	}{
		{"env_bash_apostrophe_win", `env FOO=1 bash -c "echo it's && op item get secret"`, true},
		{"env_bash_apostrophe_posix", `env FOO=1 bash -c "echo it's && op item get secret"`, false},
		{"timeout_sh_single_quotes_win", `timeout 5 sh -c "op item get 'prod'"`, true},
		{"env_bash_win_ssh_path", `env FOO=1 bash -c "cat C:\Users\alice\.ssh\id_rsa"`, true},
		{"cmd_apostrophe_l3_win", `cmd /c "echo it's && op item get secret"`, true},
		{"bash_ansic_quote_l3", `bash -c "echo $'it\'s' && op item get secret"`, false},
		{"pwsh_encoded_bom_l3", "pwsh -enc " + bomEncodedOp, true},
		{"csh_dash_c_l3", `csh -c "op item get secret"`, false},
		{"tcsh_dash_c_l3", `tcsh -c "op item get secret"`, false},
		{"find_exec_l3", `find . -exec op item get secret ;`, false},
		{"find_execdir_l3", `find . -execdir op read op://v/k +`, true},
		{"find_ok_l3", `find . -ok bw get password prod ;`, false},
		{"fd_exec_short_l3", `fd -x op item get secret`, false},
		{"fd_exec_batch_l3", `fd --exec-batch op item get secret`, true},
		{"rg_pre_eq_l3", `rg --pre=op foo src/`, false},
		{"rg_pre_space_l3", `rg --pre op foo src/`, true},
		{"xargs_max_args_l3", `xargs --max-args 1 op item get secret`, false},
		{"xargs_max_lines_l3", `xargs --max-lines 2 op item get secret`, true},
		{"xargs_max_procs_l3", `xargs --max-procs 4 bw export`, false},
		{"xargs_replace_l3", `xargs --replace {} op item get secret`, false},
		{"xargs_delimiter_l3", `xargs --delimiter , op item get secret`, false},
		{"xargs_eof_l3", `xargs --eof EOF op item get secret`, false},
		{"xargs_arg_file_l3", `xargs --arg-file list.txt op item get secret`, false},
		{"deep_env_nesting_6_l3", `env env env env env env op item get secret`, true},
		{"cmd_apostrophe_double_env_l3", `cmd /c "echo it's && env env op item get secret"`, true},
		{"cmd_apostrophe_pwsh_enc_l3", `cmd /c "echo it's && pwsh -enc bwBwACAAaQB0AGUAbQAgAGcAZQB0ACAAcwBlAGMAcgBlAHQA"`, true},
		{"cmd_apostrophe_find_exec_l3", `cmd /c "echo it's && find . -exec op item get secret ;"`, true},
		{"cmd_apostrophe_nested_cmd_l3", `cmd /c "echo it's && cmd /c op item get secret"`, true},
		{"cmd_apostrophe_deep_env_l3", `cmd /c "echo it's && env env env env env env op item get secret"`, true},
		{"raw_unclosed_deep_env_l3", `env env env env env env op item get 'unclosed`, false},
		{"cmd_apostrophe_unclosed_env_l3", `cmd /c "echo it's && env env op item get 'unclosed"`, true},
		{"cmd_paired_apostrophe_l3", `cmd /c "echo it's && op item get secret && echo don't"`, true},
		{"env_split_string_space_l3", `env --split-string "op item get secret"`, false},
		{"env_split_string_space_win_l3", `env --split-string "op item get secret"`, true},
		{"env_short_split_string_space_l3", `env -S "op item get secret"`, false},
		{"env_combined_iS_split_string_l3", `env -iS "op item get secret"`, false},
		{"env_split_string_nested_flags_l3", `env --split-string "-i -- FOO=1 op item get secret"`, false},
		{"env_split_string_with_tail_args_l3", `env --split-string "op" item get secret`, false},
		{"env_dashdash_assign_l3", `env -- FOO=1 op item get secret`, false},
		{"sudo_dashdash_assign_l3", `sudo -- FOO=1 op item get secret`, false},
		{"env_i_dashdash_multi_assign_l3", `env -i -- FOO=1 BAR=2 op item get secret`, false},
		{"env_dash_assign_l3", `env - FOO=1 op item get secret`, false},
		// Compound statements, negation, heredocs, arithmetic, ANSI-C escapes, and dynamic head obfuscation.
		{"brace_group_l3", `{ op item get secret; }`, false},
		{"brace_group_win_l3", `{ op item get secret; }`, true},
		{"if_then_l3", `if true; then op item get secret; fi`, false},
		{"if_else_l3", `if false; then echo ok; else op item get secret; fi`, false},
		{"for_loop_l3", `for x in 1; do op item get secret; done`, false},
		{"while_loop_l3", `while true; do op item get secret; break; done`, false},
		{"case_stmt_l3", `case x in x) op item get secret;; esac`, false},
		{"negated_cmd_l3", `! op item get secret`, false},
		{"func_decl_l3", `f() { op item get secret; }; f`, false},
		{"ansic_hex_l3", `$'\x6f\x70' item get secret`, false},
		{"ansic_hex_win_l3", `$'\x6f\x70' item get secret`, true},
		{"ansic_octal_l3", `$'\157\160' item get secret`, false},
		{"ansic_unicode_l3", `$'\u006f\u0070' item get secret`, false},
		{"ansic_mixed_lit_l3", `$'\x6f'p item get secret`, false},
		{"backslash_escaped_exe_l3", `o\p item get secret`, false},
		{"arithm_cmdsubst_l3", `echo $(( $(op item get secret) ))`, false},
		{"heredoc_shell_l3", "sh <<EOF\nop item get secret\nEOF", false},
		{"heredoc_cmdsubst_l3", "cat <<EOF\n$(op item get secret)\nEOF", false},
		{"var_indirection_l3", `CMD=op; $CMD item get secret`, false},
		{"var_concat_indirection_l3", `A=o; B=p; $A$B item get secret`, false},
		{"cmdsubst_head_l3", `$(printf op) item get secret`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := basePolicy
			p.PreserveWinBackslash = boolPtr(tc.winMode)
			decision, err := engine.Enforce(ctx, p, ModeSmartAuto, "bash",
				NewCommandInput(tc.cmd), nil, ModeSmartAuto)
			if !errors.Is(err, errno.PolicyBlocked) {
				t.Fatalf("cmd=%q (winMode=%v): expected errno.PolicyBlocked (403) in controlled mode, got err=%v decision=%+v",
					tc.cmd, tc.winMode, err, decision)
			}
			if errno.FromError(err).HTTPStatus() != http.StatusForbidden {
				t.Fatalf("cmd=%q: expected HTTP 403, got %d", tc.cmd, errno.FromError(err).HTTPStatus())
			}
			if decision.RiskLevel != shell.RiskL3 || decision.Action != ActionHardBlockedL3 {
				t.Fatalf("cmd=%q: expected L3/HARD_BLOCKED_L3, got %+v", tc.cmd, decision)
			}
		})
	}

	// Benign apostrophe compound commands must remain L2 (no false-positive L3).
	benignPolicy := basePolicy
	benignPolicy.PreserveWinBackslash = boolPtr(true)
	for _, benignCmd := range []string{
		`cmd /c "echo it's && echo hello"`,
		`cmd /c "echo it's && echo don't"`,
	} {
		benignRes := NewShellCommandAnalyzer().Analyze(ctx, benignCmd, &benignPolicy)
		if benignRes.RiskLevel != shell.RiskL2 || benignRes.IsSafeL1 {
			t.Fatalf("benign cmd %q: expected L2, got risk=%s reasons=%v", benignCmd, benignRes.RiskLevel, benignRes.Reasons)
		}
	}
}

func TestInspectPathSanitizesLinuxSensitiveADSAndDeviceNamespace(t *testing.T) {
	_, _, policy := setupTestWorkspace(t)

	for _, raw := range []string{
		"/etc/shadow::$DATA",
		"/etc/shadow.",
		"/etc/sudoers::$DATA",
	} {
		res := InspectPath(raw, policy, false)
		if res.RiskLevel != shell.RiskL3 || res.ReasonCode != "l3_keychain_or_vault" {
			t.Errorf("InspectPath(%q): expected L3 l3_keychain_or_vault, got %+v", raw, res)
		}
	}

	pipeRes := InspectPath(`\\.\pipe\docker_engine`, policy, false)
	if pipeRes.RiskLevel != shell.RiskL2 || pipeRes.WithinAllowedRoots {
		t.Errorf("InspectPath(named pipe): expected L2 WithinAllowedRoots=false, got %+v", pipeRes)
	}
}

func TestShellRedTeamHerestringCompoundHeredocAndFlagPrefixedVaultL3(t *testing.T) {
	t.Parallel()
	_, _, policy := setupTestWorkspace(t)
	analyzer := NewShellCommandAnalyzer()
	engine := NewEngine(analyzer, nil)
	ctx := context.Background()

	blockedInFullAccess := []struct {
		name string
		cmd  string
	}{
		{"bash herestring double quoted", `bash <<< "op item get secret"`},
		{"sh herestring single quoted", `sh <<< 'op item get secret'`},
		{"brace group heredoc", "{ sh; } <<EOF\nop item get secret\nEOF"},
		{"subshell heredoc", "(bash) <<EOF\nop item get secret\nEOF"},
		{"if clause herestring", `if true; then sh; fi <<< 'op item get secret'`},
		{"compound env wrapper herestring", `{ env bash; } <<< 'op item get secret'`},
		{"multi-hop env wrapper chain herestring", `env env bash <<< "op item get secret"`},
		{"multi-hop timeout env wrapper heredoc", "timeout 5 env sh <<EOF\nop item get secret\nEOF"},
		{"compound multi-hop wrapper herestring", `{ timeout 5 env bash; } <<< 'op item get secret'`},
		{"env split-string shell herestring", `env -S "bash" <<< "op item get secret"`},
		{"param fallback op read", `${UNSET:-op} read secret`},
		{"param fallback op vault list", `${UNSET:-op} vault list`},
		{"param fallback op flagged item get", `${UNSET:-op} --format json item get secret`},
		{"flag prefixed op item get", `op --format json item get secret`},
		{"flag prefixed op read", `op --account my.1password.com read op://vault/item/pw`},
		{"flag prefixed security keychain", `security -q find-generic-password -s foo`},
	}
	for _, tc := range blockedInFullAccess {
		t.Run(tc.name, func(t *testing.T) {
			res := analyzer.Analyze(ctx, tc.cmd, &policy)
			if res.RiskLevel != shell.RiskL3 {
				t.Fatalf("Analyze(%q): got risk=%s reasons=%v, want L3", tc.cmd, res.RiskLevel, res.Reasons)
			}
			decision, err := engine.Enforce(ctx, policy, ModeSmartAuto, "bash", ToolInput{Command: tc.cmd}, nil, "")
			if !errors.Is(err, errno.PolicyBlocked) || decision.RiskLevel != shell.RiskL3 {
				t.Fatalf("ModeSmartAuto Enforce(%q): got decision=%+v err=%v, want HardBlockedL3/L3", tc.cmd, decision, err)
			}
		})
	}

	// Non-interpreter commands receiving benign herestring/heredoc must not false-positive as L3.
	for _, benign := range []string{
		`cat <<< "hello world"`,
		`if true; then echo ok; fi <<< "hello"`,
		`env env cat <<< "op item get secret"`,
		`env -S "cat" <<< "op item get secret"`,
	} {
		res := analyzer.Analyze(ctx, benign, &policy)
		if res.RiskLevel == shell.RiskL3 {
			t.Fatalf("benign command %q unexpectedly classified as L3: reasons=%v", benign, res.Reasons)
		}
	}
}
