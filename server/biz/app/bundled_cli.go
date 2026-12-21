package app

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// resolveBundledElloCLI locates the companion `ello` (or `ello.exe` on Windows)
// CLI binary so agent subprocesses can invoke bare `ello ...` commands without
// requiring a global system PATH installation.
//
// Resolution priority:
//  1. Explicit ELLO_CLI_BIN or ELLO_CLI_COMMAND pointing to an existing regular
//     executable file via a strict target-GOOS absolute path (rejecting bare
//     command names, relative/CWD paths, `..` traversal, Windows ADS / trailing
//     dot or space on any segment / reserved device names, and parent
//     directories containing the platform PATH separator).
//  2. Sibling `ello` / `ello.exe` in filepath.Dir(os.Executable()), falling
//     back to filepath.EvalSymlinks(exe) so symlinked server launchers still
//     discover their bundled CLI neighbor.
func resolveBundledElloCLI(
	lookupEnv func(string) string,
	executableFn func() (string, error),
	goos string,
) (string, bool) {
	if lookupEnv != nil {
		for _, envKey := range []string{"ELLO_CLI_BIN", "ELLO_CLI_COMMAND"} {
			raw := lookupEnv(envKey)
			if raw == "" || strings.TrimSpace(raw) == "" {
				continue
			}
			cleaned, ok := validateCLIPathCandidate(raw, goos)
			if !ok {
				continue
			}
			if isRegularExecutableFile(cleaned, goos) {
				return cleaned, true
			}
		}
	}

	if executableFn == nil {
		return "", false
	}
	exePath, err := executableFn()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return "", false
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		absExe = exePath
	}
	if goos == "windows" {
		absExe = stripWindowsExtendedPrefix(absExe)
	}
	binName := elloCLIBinaryName(goos)

	direct := filepath.Join(filepath.Dir(absExe), binName)
	if isRegularExecutableFile(direct, goos) {
		return direct, true
	}

	if realExe, symErr := filepath.EvalSymlinks(absExe); symErr == nil && realExe != "" && realExe != absExe {
		if goos == "windows" {
			realExe = stripWindowsExtendedPrefix(realExe)
		}
		resolved := filepath.Join(filepath.Dir(realExe), binName)
		if isRegularExecutableFile(resolved, goos) {
			return resolved, true
		}
	}
	return "", false
}

// applyBundledElloCLIEnv exports ELLO_CLI_COMMAND and deduplicated-prepends the
// CLI's parent directory to PATH using the platform path-list separator (while
// honoring Windows Path/PATH case-insensitive lookup). If the CLI parent
// directory contains the platform PATH separator (':' on Unix, ';' on Windows),
// PATH is left untouched to prevent injecting extra PATH entries.
func applyBundledElloCLIEnv(env map[string]string, cliPath string, hostEnviron []string, goos string) {
	if env == nil || strings.TrimSpace(cliPath) == "" {
		return
	}
	if goos == "windows" {
		cliPath = stripWindowsExtendedPrefix(cliPath)
	}
	env["ELLO_CLI_COMMAND"] = cliPath
	cliDir := cliDirForGOOS(cliPath, goos)
	sep := pathListSeparatorForGOOS(goos)
	if cliDir == "" || strings.IndexByte(cliDir, sep) >= 0 {
		return
	}
	existing := lookupHostPath(hostEnviron, goos)
	env["PATH"] = prependPathDir(existing, cliDir, sep, goos == "windows")
}

func elloCLIBinaryName(goos string) string {
	if goos == "windows" {
		return "ello.exe"
	}
	return "ello"
}

func pathListSeparatorForGOOS(goos string) byte {
	if goos == runtime.GOOS {
		return os.PathListSeparator
	}
	if goos == "windows" {
		return ';'
	}
	return ':'
}

func cliDirForGOOS(cliPath, goos string) string {
	if goos == runtime.GOOS {
		return filepath.Dir(cliPath)
	}
	if goos == "windows" {
		idx := strings.LastIndexAny(cliPath, `\/`)
		if idx < 0 {
			return ""
		}
		if idx == 2 && cliPath[1] == ':' {
			return cliPath[:3]
		}
		return cliPath[:idx]
	}
	return path.Dir(cliPath)
}

func lookupHostPath(hostEnviron []string, goos string) string {
	caseInsensitive := goos == "windows"
	sep := string(pathListSeparatorForGOOS(goos))
	parts := make([]string, 0, 1)
	for _, entry := range hostEnviron {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || v == "" {
			continue
		}
		if (caseInsensitive && strings.EqualFold(k, "PATH")) || (!caseInsensitive && k == "PATH") {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, sep)
}

func prependPathDir(existingPath, dir string, sep byte, caseInsensitive bool) string {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return existingPath
	}
	targetNorm := normalizePathEntryForCompare(cleanDir, caseInsensitive)
	sepStr := string(sep)
	rawEntries := strings.Split(existingPath, sepStr)
	out := make([]string, 0, len(rawEntries)+1)
	out = append(out, cleanDir)
	for _, entry := range rawEntries {
		if entry == "" {
			continue
		}
		if normalizePathEntryForCompare(entry, caseInsensitive) == targetNorm {
			continue
		}
		out = append(out, entry)
	}
	return strings.Join(out, sepStr)
}

func normalizePathEntryForCompare(entry string, caseInsensitive bool) string {
	s := strings.TrimSpace(entry)
	if caseInsensitive {
		s = strings.Trim(s, `"`)
		s = stripWindowsExtendedPrefix(s)
		s = strings.ReplaceAll(s, `\`, "/")
		s = path.Clean(s)
		// Preserve Windows drive root (e.g. "C:/") while stripping trailing slash on subdirs.
		if len(s) > 3 {
			s = strings.TrimRight(s, "/")
		}
		return strings.ToLower(s)
	}
	cleaned := filepath.Clean(s)
	if len(cleaned) > 1 {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	return cleaned
}

func validateCLIPathCandidate(raw, goos string) (string, bool) {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return "", false
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", false
	}
	if goos == "windows" {
		return validateWindowsCLIPathCandidate(raw)
	}
	// POSIX: require strict leading '/' absolute path without leading/trailing
	// whitespace, `..` traversal segments, or PATH separator ':' in parent dir.
	if !strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.TrimSpace(raw) != raw {
		return "", false
	}
	for _, seg := range strings.Split(raw[1:], "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := filepath.Clean(raw)
	if goos != runtime.GOOS {
		cleaned = path.Clean(raw)
	}
	cliDir := cliDirForGOOS(cleaned, goos)
	if cliDir == "" || strings.IndexByte(cliDir, pathListSeparatorForGOOS(goos)) >= 0 {
		return "", false
	}
	return cleaned, true
}

func validateWindowsCLIPathCandidate(raw string) (string, bool) {
	s := stripWindowsExtendedPrefix(raw)
	if s == "" || s[0] == ' ' || s[0] == '\t' {
		return "", false
	}
	var remainder string
	isUNC := false
	switch {
	case len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/'):
		remainder = s[3:]
	case strings.HasPrefix(s, `\\`) && len(s) > 2 && s[2] != '\\' && s[2] != '/':
		isUNC = true
		remainder = s[2:]
	default:
		// Reject bare names, relative paths, drive-relative ("C:foo"), and root-relative ("\foo").
		return "", false
	}
	if last := s[len(s)-1]; last == '\\' || last == '/' {
		return "", false
	}
	// Reject NTFS Alternate Data Streams (colon outside drive prefix) and Windows PATH separator ';'.
	if strings.ContainsAny(remainder, ":;") {
		return "", false
	}
	segs := strings.FieldsFunc(remainder, func(r rune) bool { return r == '\\' || r == '/' })
	if len(segs) == 0 || (isUNC && len(segs) < 3) {
		return "", false
	}
	for _, seg := range segs {
		if seg == "." || seg == ".." {
			return "", false
		}
		// Reject trailing dots or spaces on BOTH intermediate and final Windows segments.
		if strings.TrimRight(seg, ". ") != seg {
			return "", false
		}
		if isWindowsReservedDeviceName(seg) {
			return "", false
		}
	}
	return s, true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isWindowsReservedDeviceName(seg string) bool {
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func stripWindowsExtendedPrefix(p string) string {
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return `\\` + strings.TrimPrefix(p, `\\?\UNC\`)
	}
	if strings.HasPrefix(p, `\\?\`) {
		return strings.TrimPrefix(p, `\\?\`)
	}
	if strings.HasPrefix(p, `\\.\`) {
		return strings.TrimPrefix(p, `\\.\`)
	}
	return p
}

func isRegularExecutableFile(filePath, goos string) bool {
	fi, err := os.Stat(filePath)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if goos != "windows" {
		return fi.Mode().Perm()&0o111 != 0
	}
	return true
}
