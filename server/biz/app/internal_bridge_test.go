package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/envguard"
)

func writeFakeExecutable(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho fake-ello\n"), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestResolveBundledElloCLIPriorityAndSymlinks(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	binA := filepath.Join(tmp, "explicit-bin", "ello")
	binB := filepath.Join(tmp, "explicit-cmd", "ello")
	nonExec := filepath.Join(tmp, "nonexec", "ello")
	dirAsFile := filepath.Join(tmp, "dir-not-file")
	realDir := filepath.Join(tmp, "bundle", "bin")
	realSrv := filepath.Join(realDir, "ello-server")
	realCLI := filepath.Join(realDir, "ello")
	winCLI := filepath.Join(realDir, "ello.exe")

	writeFakeExecutable(t, binA, 0o755)
	writeFakeExecutable(t, binB, 0o755)
	writeFakeExecutable(t, nonExec, 0o644)
	if err := os.MkdirAll(dirAsFile, 0o755); err != nil {
		t.Fatalf("mkdir dirAsFile: %v", err)
	}
	writeFakeExecutable(t, realSrv, 0o755)
	writeFakeExecutable(t, realCLI, 0o755)
	writeFakeExecutable(t, winCLI, 0o644)

	noEnv := func(string) string { return "" }
	realExeFn := func() (string, error) { return realSrv, nil }

	// 1. ELLO_CLI_BIN wins over ELLO_CLI_COMMAND and sibling.
	got, ok := resolveBundledElloCLI(func(k string) string {
		switch k {
		case "ELLO_CLI_BIN":
			return binA
		case "ELLO_CLI_COMMAND":
			return binB
		default:
			return ""
		}
	}, realExeFn, runtime.GOOS)
	if !ok || got != binA {
		t.Fatalf("priority 1 (ELLO_CLI_BIN) = (%q, %v), want (%q, true)", got, ok, binA)
	}

	// 2. Invalid ELLO_CLI_BIN (missing/dir/non-executable on Unix) falls through to ELLO_CLI_COMMAND.
	invalidBin := nonExec
	if runtime.GOOS == "windows" {
		invalidBin = dirAsFile
	}
	got, ok = resolveBundledElloCLI(func(k string) string {
		switch k {
		case "ELLO_CLI_BIN":
			return invalidBin
		case "ELLO_CLI_COMMAND":
			return binB
		default:
			return ""
		}
	}, realExeFn, runtime.GOOS)
	if !ok || got != binB {
		t.Fatalf("priority 1b (ELLO_CLI_COMMAND fallback) = (%q, %v), want (%q, true)", got, ok, binB)
	}

	// 3. Direct sibling of os.Executable() on the host OS, plus pure binary-name mapping.
	if gotName := elloCLIBinaryName("darwin"); gotName != "ello" {
		t.Fatalf("elloCLIBinaryName(darwin) = %q, want ello", gotName)
	}
	if gotName := elloCLIBinaryName("windows"); gotName != "ello.exe" {
		t.Fatalf("elloCLIBinaryName(windows) = %q, want ello.exe", gotName)
	}
	wantHostSibling := realCLI
	if runtime.GOOS == "windows" {
		wantHostSibling = winCLI
	}
	got, ok = resolveBundledElloCLI(noEnv, realExeFn, runtime.GOOS)
	if !ok || got != wantHostSibling {
		t.Fatalf("priority 2a (direct sibling %s) = (%q, %v), want (%q, true)", runtime.GOOS, got, ok, wantHostSibling)
	}

	// 4. Windows sibling looks for ello.exe (IsRegular check works on all host OSes).
	got, ok = resolveBundledElloCLI(noEnv, realExeFn, "windows")
	if !ok || got != winCLI {
		t.Fatalf("priority 2a (direct sibling windows) = (%q, %v), want (%q, true)", got, ok, winCLI)
	}

	// 5. POSIX execute-bit sibling check and symlinked launcher EvalSymlinks fallback.
	if runtime.GOOS != "windows" {
		got, ok = resolveBundledElloCLI(noEnv, realExeFn, "darwin")
		if !ok || got != realCLI {
			t.Fatalf("priority 2a (direct sibling darwin) = (%q, %v), want (%q, true)", got, ok, realCLI)
		}
		linkDir := filepath.Join(tmp, "launcher-links")
		if err := os.MkdirAll(linkDir, 0o755); err != nil {
			t.Fatalf("mkdir linkDir: %v", err)
		}
		symlinkSrv := filepath.Join(linkDir, "ello-server")
		if err := os.Symlink(realSrv, symlinkSrv); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		got, ok = resolveBundledElloCLI(noEnv, func() (string, error) { return symlinkSrv, nil }, runtime.GOOS)
		realResolvedCLI, _ := filepath.EvalSymlinks(realCLI)
		if !ok || (got != realCLI && got != realResolvedCLI) {
			t.Fatalf("priority 2b (EvalSymlinks sibling) = (%q, %v), want %q or %q", got, ok, realCLI, realResolvedCLI)
		}
	}

	// 6. Security rejections for Windows ADS, trailing dot/space (final & intermediate),
	//    relative/bare/traversal paths, reserved device names, PATH separators, and NUL byte.
	for _, bad := range []string{
		`ello.exe`,
		`.\ello.exe`,
		`bin\ello.exe`,
		`C:ello.exe`,
		`\ello.exe`,
		`C:\opt\..\bin\ello.exe`,
		`C:\bundle\ello.exe:evil`,
		`C:\bundle\ello.exe.`,
		`C:\bundle\ello.exe `,
		`C:\bundle.\bin\ello.exe`,
		`C:\bundle \bin\ello.exe`,
		`C:\bundle\NUL.exe`,
		`C:\CON\ello.exe`,
		`C:\evil;inject\ello.exe`,
		"C:\\bundle\\ello\x00.exe",
	} {
		if _, valid := validateCLIPathCandidate(bad, "windows"); valid {
			t.Fatalf("expected invalid Windows CLI candidate %q to be rejected", bad)
		}
	}

	// Valid Windows absolute paths (drive-letter, extended prefix, and UNC) must still pass.
	for _, good := range []string{
		`C:\Program Files\Ello\bin\ello.exe`,
		`\\?\C:\Program Files\Ello\bin\ello.exe`,
		`\\fileserver\share\bin\ello.exe`,
	} {
		if _, valid := validateCLIPathCandidate(good, "windows"); !valid {
			t.Fatalf("expected valid Windows CLI candidate %q to pass", good)
		}
	}

	// POSIX security rejections: bare name, relative path, traversal, trailing space, and ':' in dir.
	for _, bad := range []string{
		"ello",
		"./ello",
		"bin/ello",
		"/opt/ello/../bin/ello",
		"/opt/ello/bin/ello ",
		" /opt/ello/bin/ello",
		"/tmp/evil:inject/ello",
		"/tmp/bin/ello/",
		"/tmp/bin/ello\x00",
	} {
		if _, valid := validateCLIPathCandidate(bad, "darwin"); valid {
			t.Fatalf("expected invalid POSIX CLI candidate %q to be rejected", bad)
		}
	}
}

func TestResolveBundledElloCLIRejectsRelativeCWDAndUnsafeEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CWD/colon path test")
	}
	tmp := t.TempDir()
	binA := filepath.Join(tmp, "explicit-bin", "ello")
	writeFakeExecutable(t, binA, 0o755)
	cwdDir := filepath.Join(tmp, "cwd-hijack")
	writeFakeExecutable(t, filepath.Join(cwdDir, "ello"), 0o755)
	colonDir := filepath.Join(tmp, "evil:inject")
	colonCLI := filepath.Join(colonDir, "ello")
	writeFakeExecutable(t, colonCLI, 0o755)

	t.Chdir(cwdDir)
	for _, badEnvVal := range []string{
		"./ello",
		"ello",
		binA + " ",
		colonCLI,
		tmp + "/explicit-bin/../explicit-bin/ello",
	} {
		got, ok := resolveBundledElloCLI(func(k string) string {
			if k == "ELLO_CLI_BIN" {
				return badEnvVal
			}
			return ""
		}, nil, runtime.GOOS)
		if ok {
			t.Fatalf("resolveBundledElloCLI unexpectedly accepted unsafe ELLO_CLI_BIN=%q => %q", badEnvVal, got)
		}
	}
}

func TestApplyBundledElloCLIEnvRejectsPathSeparatorInDir(t *testing.T) {
	t.Parallel()

	unixEnv := map[string]string{}
	applyBundledElloCLIEnv(unixEnv, "/tmp/evil:inject/ello", []string{"PATH=/usr/bin:/bin"}, "darwin")
	if _, injected := unixEnv["PATH"]; injected {
		t.Fatalf("expected Unix PATH not to be modified when cliDir contains ':', got PATH=%q", unixEnv["PATH"])
	}

	winEnv := map[string]string{}
	applyBundledElloCLIEnv(winEnv, `C:\evil;inject\ello.exe`, []string{`Path=C:\Windows\System32`}, "windows")
	if _, injected := winEnv["PATH"]; injected {
		t.Fatalf("expected Windows PATH not to be modified when cliDir contains ';', got PATH=%q", winEnv["PATH"])
	}
}

func TestPrependPathDirAndWindowsCaseHandling(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name            string
		existing        string
		dir             string
		sep             byte
		caseInsensitive bool
		want            string
	}{
		{
			name:     "unix empty PATH",
			existing: "",
			dir:      "/opt/ello/bin",
			sep:      ':',
			want:     "/opt/ello/bin",
		},
		{
			name:     "unix minimal PATH",
			existing: "/usr/bin:/bin",
			dir:      "/opt/ello/bin",
			sep:      ':',
			want:     "/opt/ello/bin:/usr/bin:/bin",
		},
		{
			name:     "unix deduplicate existing entry with trailing slash",
			existing: "/usr/bin:/opt/ello/bin/:/bin:/opt/ello/bin",
			dir:      "/opt/ello/bin",
			sep:      ':',
			want:     "/opt/ello/bin:/usr/bin:/bin",
		},
		{
			name:            "windows empty PATH",
			existing:        "",
			dir:             `C:\Ello\bin`,
			sep:             ';',
			caseInsensitive: true,
			want:            `C:\Ello\bin`,
		},
		{
			name:            "windows prepend and case-insensitive slash/quote dedup",
			existing:        `C:\Windows\System32;"c:/ello/bin\";C:\Tools`,
			dir:             `C:\Ello\bin`,
			sep:             ';',
			caseInsensitive: true,
			want:            `C:\Ello\bin;C:\Windows\System32;C:\Tools`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := prependPathDir(tc.existing, tc.dir, tc.sep, tc.caseInsensitive); got != tc.want {
				t.Fatalf("prependPathDir(%q, %q) = %q, want %q", tc.existing, tc.dir, got, tc.want)
			}
		})
	}

	// Verify applyBundledElloCLIEnv reads mixed-case Windows `Path=` and strips `\\?\`.
	winEnv := map[string]string{}
	applyBundledElloCLIEnv(
		winEnv,
		`\\?\C:\Program Files\Ello\bin\ello.exe`,
		[]string{`Path=C:\Windows\System32;c:\program files\ello\bin\`, `SystemRoot=C:\Windows`},
		"windows",
	)
	if winEnv["ELLO_CLI_COMMAND"] != `C:\Program Files\Ello\bin\ello.exe` {
		t.Fatalf("windows ELLO_CLI_COMMAND = %q", winEnv["ELLO_CLI_COMMAND"])
	}
	wantWinPath := `C:\Program Files\Ello\bin;C:\Windows\System32`
	if winEnv["PATH"] != wantWinPath {
		t.Fatalf("windows PATH = %q, want %q", winEnv["PATH"], wantWinPath)
	}
}

func TestMintRunSubprocessEnvPreservedAcrossAllFourHarnessChains(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "resources", "bin")
	cliBin := filepath.Join(binDir, elloCLIBinaryName(runtime.GOOS))
	writeFakeExecutable(t, cliBin, 0o755)

	t.Setenv("ELLO_CLI_BIN", cliBin)
	t.Setenv("ELLO_CLI_COMMAND", "")

	tokens := NewRunTokenStore()

	// Case 1: empty host PATH produces clean single-entry PATH without trailing separator.
	t.Setenv("PATH", "")
	emptyEnv, _, emptyCleanup := MintRunSubprocessEnv(ctx, nil, tokens, "http://127.0.0.1:43120", scheduler.RunExecRequest{
		RunID: "run_empty_path", SessionID: "sess_1", BotID: "bot_1",
	})
	if emptyCleanup != nil {
		defer emptyCleanup()
	}
	if emptyEnv["PATH"] != binDir {
		t.Fatalf("empty host PATH => PATH = %q, want %q", emptyEnv["PATH"], binDir)
	}
	if emptyEnv["ELLO_CLI_COMMAND"] != cliBin {
		t.Fatalf("ELLO_CLI_COMMAND = %q, want %q", emptyEnv["ELLO_CLI_COMMAND"], cliBin)
	}

	// Case 2: minimal host PATH (/usr/bin:/bin) prepends binDir and survives all 4 harness filter chains.
	minPath := "/usr/bin" + string(os.PathListSeparator) + "/bin"
	t.Setenv("PATH", minPath)
	envMap, extraPass, cleanup := MintRunSubprocessEnv(ctx, nil, tokens, "http://127.0.0.1:43120", scheduler.RunExecRequest{
		RunID: "run_all_harnesses", SessionID: "sess_2", BotID: "bot_2",
	}, "http://0.0.0.0:8765")
	if envMap == nil || cleanup == nil {
		t.Fatal("MintRunSubprocessEnv returned nil envMap or cleanup")
	}
	defer cleanup()

	wantPath := binDir + string(os.PathListSeparator) + minPath
	if envMap["PATH"] != wantPath {
		t.Fatalf("minted PATH = %q, want %q", envMap["PATH"], wantPath)
	}
	if envMap["ELLO_CLI_COMMAND"] != cliBin {
		t.Fatalf("minted ELLO_CLI_COMMAND = %q, want %q", envMap["ELLO_CLI_COMMAND"], cliBin)
	}
	if envMap["ELLO_URL"] != "http://127.0.0.1:8765" {
		t.Fatalf("minted ELLO_URL = %q, want %q", envMap["ELLO_URL"], "http://127.0.0.1:8765")
	}
	if _, leaked := envMap["ELLO_API_TOKEN"]; leaked {
		t.Fatal("MintRunSubprocessEnv must never inject ELLO_API_TOKEN")
	}

	hostBase := []string{
		"Path=" + minPath, // mixed-case base key verifies Windows-style dedup on FilterSubprocessEnv
		"PATH=" + minPath,
		"ELLO_API_TOKEN=master_host_secret_123456",
		"OPENAI_API_KEY=sk-host-secret-987654321",
		"HOME=" + tmp,
	}

	checkFiltered := func(name string, filtered []string) {
		t.Helper()
		kv := make(map[string]string, len(filtered))
		pathCount := 0
		for _, entry := range filtered {
			k, v, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			if strings.EqualFold(k, "PATH") {
				pathCount++
			}
			kv[k] = v
		}
		if kv["PATH"] != wantPath {
			t.Fatalf("%s: PATH = %q, want %q (all=%v)", name, kv["PATH"], wantPath, filtered)
		}
		if kv["ELLO_CLI_COMMAND"] != cliBin {
			t.Fatalf("%s: ELLO_CLI_COMMAND = %q, want %q", name, kv["ELLO_CLI_COMMAND"], cliBin)
		}
		if kv["ELLO_RUN_TOKEN"] != envMap["ELLO_RUN_TOKEN"] {
			t.Fatalf("%s: ELLO_RUN_TOKEN missing or mutated", name)
		}
		if kv["ELLO_INTERNAL_URL"] != "http://127.0.0.1:43120" {
			t.Fatalf("%s: ELLO_INTERNAL_URL = %q", name, kv["ELLO_INTERNAL_URL"])
		}
		if kv["ELLO_URL"] != "http://127.0.0.1:8765" {
			t.Fatalf("%s: ELLO_URL = %q, want http://127.0.0.1:8765", name, kv["ELLO_URL"])
		}
		for _, forbidden := range []string{"ELLO_API_TOKEN", "OPENAI_API_KEY"} {
			if _, leaked := kv[forbidden]; leaked {
				t.Fatalf("%s: leaked forbidden host secret %s", name, forbidden)
			}
		}
		if name != "native/envguard" && pathCount != 1 {
			t.Fatalf("%s: expected 1 PATH/Path entry after case-folding, got %d (%v)", name, pathCount, filtered)
		}
	}

	// Claude & Codex chain.
	checkFiltered("claude_codex/core.FilterSubprocessEnv", core.FilterSubprocessEnv(hostBase, envMap, extraPass))
	// AGY ACP chain.
	checkFiltered("agy/SanitizeACPEnvWithExtraPass", agy.SanitizeACPEnvWithExtraPass(hostBase, envMap, extraPass))
	// Native Bash chain.
	nativeBase := []string{
		"PATH=" + minPath,
		"ELLO_API_TOKEN=master_host_secret_123456",
		"OPENAI_API_KEY=sk-host-secret-987654321",
		"HOME=" + tmp,
	}
	checkFiltered("native/envguard", envguard.SanitizeEnvWithExtraPass(nativeBase, envMap, extraPass, []string{"PAGER=cat"}))
}
