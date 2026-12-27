package live_test

import (
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/tests/live"
)

func TestCleanChildEnv_PreservesWindowsSystemKeysAndOverridesCaseInsensitively(t *testing.T) {
	t.Parallel()
	base := []string{
		`SystemRoot=C:\Windows`, `ComSpec=C:\Windows\System32\cmd.exe`,
		`TEMP=C:\Temp`, `TMP=C:\Tmp`, `PATHEXT=.COM;.EXE;.BAT;.CMD`,
		`windir=C:\Windows`, `USERPROFILE=C:\Users\Host`,
		`LOCALAPPDATA=C:\Users\Host\AppData\Local`, `APPDATA=C:\Users\Host\AppData\Roaming`,
		`Path=C:\Windows\System32;C:\Tools`, `HOME=/Users/host`, `LC_CTYPE=UTF-8`,
		`OPENAI_API_KEY=sk-host-secret`, `ELLO_TOKEN=ert_host_token`,
		`ELLO_API_TOKEN=ello_host_api`, `GITHUB_TOKEN=ghp_host`, `HTTPS_PROXY=http://127.0.0.1:7890`,
		`RANDOM_HOST_VAR=drop_me`,
	}

	got := live.CleanChildEnvFrom(
		base,
		`PATH=C:\Isolated\bin;C:\Windows\System32`,
		`userprofile=C:\Temp\IsolatedHome`,
		`HOME=/tmp/isolated-home`,
		`ELLO_HOME=/tmp/isolated-ello`,
		`ELLO_TOKEN=ert_canary_override`,
	)

	byUpper := make(map[string][]string, len(got))
	for _, kv := range got {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", kv)
		}
		byUpper[strings.ToUpper(k)] = append(byUpper[strings.ToUpper(k)], kv)
	}

	wantExact := map[string]string{
		"SYSTEMROOT":   `SystemRoot=C:\Windows`,
		"COMSPEC":      `ComSpec=C:\Windows\System32\cmd.exe`,
		"TEMP":         `TEMP=C:\Temp`,
		"TMP":          `TMP=C:\Tmp`,
		"PATHEXT":      `PATHEXT=.COM;.EXE;.BAT;.CMD`,
		"WINDIR":       `windir=C:\Windows`,
		"LOCALAPPDATA": `LOCALAPPDATA=C:\Users\Host\AppData\Local`,
		"APPDATA":      `APPDATA=C:\Users\Host\AppData\Roaming`,
		"LC_CTYPE":     `LC_CTYPE=UTF-8`,
		"PATH":         `PATH=C:\Isolated\bin;C:\Windows\System32`,
		"USERPROFILE":  `userprofile=C:\Temp\IsolatedHome`,
		"HOME":         `HOME=/tmp/isolated-home`,
		"ELLO_HOME":    `ELLO_HOME=/tmp/isolated-ello`,
		"ELLO_TOKEN":   `ELLO_TOKEN=ert_canary_override`,
	}
	for upperKey, wantEntry := range wantExact {
		if entries := byUpper[upperKey]; len(entries) != 1 || entries[0] != wantEntry {
			t.Fatalf("key %s = %v, want [%q]", upperKey, entries, wantEntry)
		}
	}
	for _, stripped := range []string{"OPENAI_API_KEY", "ELLO_API_TOKEN", "GITHUB_TOKEN", "HTTPS_PROXY", "RANDOM_HOST_VAR"} {
		if entries, exists := byUpper[stripped]; exists {
			t.Fatalf("expected %s to be stripped, found %v", stripped, entries)
		}
	}
}

func TestCleanChildEnv_UsesHostEnvironSafely(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-ambient-host-key-999")
	t.Setenv("SYSTEMROOT", `C:\Windows`)

	got := live.CleanChildEnv("CUSTOM_KEY=alpha", "custom_key=beta")
	var customMatches []string
	hasSystemRoot := false
	for _, kv := range got {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "OPENAI_API_KEY=") {
			t.Fatalf("CleanChildEnv leaked OPENAI_API_KEY: %q", kv)
		}
		if strings.HasPrefix(upper, "SYSTEMROOT=") {
			hasSystemRoot = true
		}
		if strings.HasPrefix(upper, "CUSTOM_KEY=") {
			customMatches = append(customMatches, kv)
		}
	}
	if !hasSystemRoot {
		t.Fatal("expected SYSTEMROOT to be preserved by CleanChildEnv")
	}
	if len(customMatches) != 1 || customMatches[0] != "custom_key=beta" {
		t.Fatalf("expected case-insensitive override custom_key=beta, got %v", customMatches)
	}
}
