// Package live provides cross-platform subprocess environment isolation helpers
// shared by Ello's L1 compiled-binary live regression tests.
package live

import (
	"os"
	"strings"

	"github.com/LunaY77/ello/server/pkg/envguard"
)

// allowedSystemEnvKeys lists the exact case-insensitive OS environment
// variables preserved for child processes across POSIX and Windows (including
// Winsock initialization, temporary directories, executable resolution, and
// user profile roots).
var allowedSystemEnvKeys = map[string]struct{}{
	"PATH":                 {},
	"HOME":                 {},
	"SYSTEMROOT":           {},
	"SYSTEMDRIVE":          {},
	"WINDIR":               {},
	"COMSPEC":              {},
	"PATHEXT":              {},
	"TEMP":                 {},
	"TMP":                  {},
	"TMPDIR":               {},
	"USERPROFILE":          {},
	"HOMEDRIVE":            {},
	"HOMEPATH":             {},
	"LOCALAPPDATA":         {},
	"APPDATA":              {},
	"PROGRAMDATA":          {},
	"PROGRAMFILES":         {},
	"PROGRAMFILES(X86)":    {},
	"LANG":                 {},
	"TZ":                   {},
	"TERM":                 {},
	"USER":                 {},
	"USERNAME":             {},
	"LOGNAME":              {},
	"OS":                   {},
	"NUMBER_OF_PROCESSORS": {},
}

var allowedSystemEnvPrefixes = []string{
	"LC_",
	"PROCESSOR_",
}

// CleanChildEnv builds a sanitized subprocess environment slice from
// os.Environ(), stripping host secrets, proxies, and ambient variables while
// preserving essential POSIX and Windows system keys (case-insensitively) and
// applying extra KEY=VALUE entries as case-insensitive overrides.
func CleanChildEnv(extra ...string) []string {
	return CleanChildEnvFrom(os.Environ(), extra...)
}

// CleanChildEnvFrom applies CleanChildEnv's filtering and case-insensitive
// override semantics against an explicit base environment slice.
func CleanChildEnvFrom(base []string, extra ...string) []string {
	out := make([]string, 0, len(allowedSystemEnvKeys)+len(extra))
	indexByUpper := make(map[string]int, len(allowedSystemEnvKeys)+len(extra))

	setEntry := func(key, entry string) {
		upper := strings.ToUpper(key)
		if idx, exists := indexByUpper[upper]; exists {
			out[idx] = entry
			return
		}
		indexByUpper[upper] = len(out)
		out = append(out, entry)
	}

	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || envguard.IsSensitiveKey(key) {
			continue
		}
		if isAllowedSystemEnvKey(key) {
			setEntry(key, entry)
		}
	}

	for _, entry := range extra {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		setEntry(key, entry)
	}
	return out
}

func isAllowedSystemEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	if _, ok := allowedSystemEnvKeys[upper]; ok {
		return true
	}
	for _, prefix := range allowedSystemEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}
