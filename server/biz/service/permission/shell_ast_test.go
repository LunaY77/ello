package permission

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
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
		`rg "TODO:" src/`,
		`grep "error:" src/main.py`,
		`echo "key:value"`,
	}

	for _, winMode := range []bool{true, false} {
		p := basePolicy
		p.PreserveWinBackslash = boolPtr(winMode)
		for _, cmd := range commands {
			res := analyzer.Analyze(ctx, cmd, &p)
			if !res.IsSafeL1 || res.RiskLevel != RiskL1 || res.ParseError != "" {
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
			if res.RiskLevel.Severity() < RiskL2.Severity() || res.IsSafeL1 {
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
			if res.RiskLevel != RiskL3 || res.IsSafeL1 {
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

	// Cross-platform verification of Windows backslash preservation in lexer.
	tokens, err := TokenizePOSIX(`cat C:\Users\alice\.ssh\id_rsa ..\Outside\secret.txt`, boolPtr(true))
	if err != nil {
		t.Fatalf("TokenizePOSIX failed: %v", err)
	}
	if len(tokens) != 3 || tokens[1].Value != `C:\Users\alice\.ssh\id_rsa` || tokens[2].Value != `..\Outside\secret.txt` {
		t.Fatalf("unexpected win tokens: %+v", tokens)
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
		if res.RiskLevel != RiskL3 || res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L3, got risk=%s reasons=%v", cmd, res.RiskLevel, res.Reasons)
		}
	}

	// Unrelated PowerShell flags (-ConfigurationName, -File) must remain L2, not false L3.
	for _, cmd := range []string{
		`powershell.exe -NoProfile -ConfigurationName "op item get secret"`,
		"powershell.exe -NoProfile -File script.ps1",
	} {
		res := analyzer.Analyze(ctx, cmd, &basePolicy)
		if res.RiskLevel != RiskL2 || res.IsSafeL1 {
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
		if res.RiskLevel != RiskL3 || res.IsSafeL1 {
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
		"ello bot create --name helper",
	} {
		res := analyzer.Analyze(ctx, safeEllo, &policy)
		if res.RiskLevel != RiskL0 || !res.IsElloHostPrimitive || !res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L0 host primitive, got %+v", safeEllo, res)
		}
	}

	for _, escalated := range []string{
		"ello memory read --token leaked",
		"ello memory read && ls",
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
		if res.RiskLevel != RiskL2 || res.IsSafeL1 {
			t.Errorf("cmd=%q: expected L2 escalation, got risk=%s reasons=%v", escalated, res.RiskLevel, res.Reasons)
		}
	}
}
