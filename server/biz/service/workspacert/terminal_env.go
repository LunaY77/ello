package workspacert

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

var exactBlockedEnvNames = map[string]struct{}{
	"ELLO_API_TOKEN":            {},
	"ELLO_AUTH_TOKEN":           {},
	"ELLO_SERVER_TOKEN":         {},
	"ELLO_TOKEN":                {},
	"ELLO_BRIDGE_TOKEN":         {},
	"ELLO_BRIDGE_URL":           {},
	"ELLO_RUN_TOKEN":            {},
	"ELLO_SECRET":               {},
	"ELLO_SECRET_KEY":           {},
	"ELLO_ENCRYPTION_KEY":       {},
	"ELLO_MASTER_KEY":           {},
	"ELLO_KEYRING_SECRET":       {},
	"ELLO_STREAM_TICKET_SECRET": {},
	"ELLO_RUN_ID":               {},
	"ELLO_SESSION_ID":           {},
	"ELLO_BOT_ID":               {},
	"ELLO_DISPATCH_ID":          {},
	"LARK_APP_SECRET":           {},
	"LARK_ENCRYPT_KEY":          {},
	"LARK_VERIFICATION_TOKEN":   {},
	"LARK_APP_TOKEN":            {},
	"ONEBOT_ACCESS_TOKEN":       {},
	"QQ_ONEBOT_TOKEN":           {},
	"QQ_ACCESS_TOKEN":           {},
	"CONNECTOR_SECRET":          {},
	"CONNECTOR_TOKEN":           {},
}

var scopedSecretPrefixes = []string{
	"ELLO_",
	"LARK_",
	"ONEBOT_",
	"QQ_ONEBOT_",
	"CONNECTOR_",
}

var connectorSecretSuffixes = []string{
	"_APP_SECRET",
	"_APP_TOKEN",
	"_ENCRYPT_KEY",
	"_VERIFICATION_TOKEN",
	"_TENANT_ACCESS_TOKEN",
}

var sensitiveNameTokens = []string{
	"TOKEN",
	"SECRET",
	"KEY",
	"PASSWORD",
	"PASSWD",
	"CREDENTIAL",
	"AUTH",
	"COOKIE",
	"SIGNING",
	"PRIVATE",
}

var loginCapableShells = map[string]struct{}{
	"zsh": {}, "bash": {}, "sh": {}, "fish": {}, "ksh": {}, "dash": {},
}

var winPowerShellNames = map[string]struct{}{
	"pwsh.exe": {}, "powershell.exe": {}, "pwsh": {}, "powershell": {},
}

var winCmdNames = map[string]struct{}{
	"cmd.exe": {}, "cmd": {},
}

// CredentialFilter strips Ello server tokens, connector secrets, and registered
// sensitive values from PTY child process environments.
type CredentialFilter struct {
	redactor        *eventbus.SecretRedactor
	blockedNames    map[string]struct{}
	blockedPrefixes []string
	blockedValues   []string
	minValueLen     int
}

// CredentialFilterConfig customizes CredentialFilter rules.
type CredentialFilterConfig struct {
	Redactor             *eventbus.SecretRedactor
	ExtraBlockedNames    []string
	ExtraBlockedPrefixes []string
	ExtraBlockedValues   []string
	MinValueLength       int
}

// NewCredentialFilter creates a CredentialFilter that strips sensitive host environment variables.
func NewCredentialFilter(cfg CredentialFilterConfig) *CredentialFilter {
	minLen := cfg.MinValueLength
	if minLen <= 0 {
		minLen = 4
	}
	names := make(map[string]struct{}, len(exactBlockedEnvNames)+len(cfg.ExtraBlockedNames))
	for k := range exactBlockedEnvNames {
		names[k] = struct{}{}
	}
	for _, n := range cfg.ExtraBlockedNames {
		if t := strings.ToUpper(strings.TrimSpace(n)); t != "" {
			names[t] = struct{}{}
		}
	}
	prefixes := make([]string, 0, len(scopedSecretPrefixes)+len(cfg.ExtraBlockedPrefixes))
	prefixes = append(prefixes, scopedSecretPrefixes...)
	for _, p := range cfg.ExtraBlockedPrefixes {
		if t := strings.ToUpper(strings.TrimSpace(p)); t != "" {
			prefixes = append(prefixes, t)
		}
	}
	vals := make([]string, 0, len(cfg.ExtraBlockedValues))
	for _, v := range cfg.ExtraBlockedValues {
		if len(v) >= minLen {
			vals = append(vals, v)
		}
	}
	return &CredentialFilter{
		redactor:        cfg.Redactor,
		blockedNames:    names,
		blockedPrefixes: prefixes,
		blockedValues:   vals,
		minValueLen:     minLen,
	}
}

// IsBlockedName reports whether key matches a blocked server/connector credential name.
func (f *CredentialFilter) IsBlockedName(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if _, blocked := f.blockedNames[upper]; blocked {
		return true
	}
	for _, sfx := range connectorSecretSuffixes {
		if strings.HasSuffix(upper, sfx) {
			return true
		}
	}
	for _, pref := range f.blockedPrefixes {
		if strings.HasPrefix(upper, pref) {
			for _, tok := range sensitiveNameTokens {
				if strings.Contains(upper, tok) {
					return true
				}
			}
		}
	}
	return false
}

// SanitizeEnv builds a fresh KEY=VALUE slice with all sensitive variables stripped.
func (f *CredentialFilter) SanitizeEnv(baseEnv []string, overrides map[string]string, cwd, term string) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	if term == "" {
		term = "xterm-256color"
	}
	cleaned := make(map[string]string, len(baseEnv)+len(overrides)+4)
	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if f.isSafePair(k, v) {
			cleaned[k] = v
		}
	}
	for k, v := range overrides {
		if f.isSafePair(k, v) {
			cleaned[k] = v
		}
	}
	delete(cleaned, "SHLVL")
	if _, ok := cleaned["TERM"]; !ok {
		cleaned["TERM"] = term
	}
	if _, ok := cleaned["COLORTERM"]; !ok {
		cleaned["COLORTERM"] = "truecolor"
	}
	if _, hasLang := cleaned["LANG"]; !hasLang {
		if _, hasLC := cleaned["LC_ALL"]; !hasLC {
			cleaned["LANG"] = "en_US.UTF-8"
		}
	}
	if cwd != "" {
		cleaned["PWD"] = cwd
	}
	out := make([]string, 0, len(cleaned))
	for k, v := range cleaned {
		out = append(out, k+"="+v)
	}
	return out
}

func (f *CredentialFilter) isSafePair(key, value string) bool {
	if strings.ContainsRune(key, '\x00') || strings.ContainsRune(value, '\x00') {
		return false
	}
	if f.IsBlockedName(key) {
		return false
	}
	for _, secret := range f.blockedValues {
		if strings.Contains(value, secret) {
			return false
		}
	}
	if f.redactor != nil && len(value) >= f.minValueLen {
		if f.redactor.Redact(value) != value {
			return false
		}
	}
	return true
}

// ValidateTerminalCwd enforces step-by-step reparse/junction/symlink boundary
// validation for requestedCwd inside worktreeRoot.
func ValidateTerminalCwd(worktreeRoot, requestedCwd string) (string, error) {
	if strings.TrimSpace(worktreeRoot) == "" || strings.ContainsRune(worktreeRoot, '\x00') {
		return "", errno.InvalidWorkspacePath.WithMessage("Worktree root path is empty or contains null bytes.")
	}
	rootReal, err := ResolveRootReal(worktreeRoot)
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage("Worktree directory does not exist.")
	}
	trimmed := strings.TrimSpace(requestedCwd)
	if trimmed == "" {
		return rootReal, nil
	}
	candidate, err := resolveCwdCandidate(rootReal, trimmed, requestedCwd)
	if err != nil {
		return "", err
	}
	targetReal, err := workspace.CanonicalizePath(candidate)
	if err != nil || !workspace.IsWithinRoot(rootReal, targetReal) {
		return "", errno.HardBlockedL3.WithMessage("Requested terminal cwd escapes worktree boundary.").
			WithDetails(map[string]string{"requested_cwd": requestedCwd})
	}
	fi, statErr := os.Stat(targetReal)
	if statErr != nil || !fi.IsDir() {
		return "", errno.InvalidWorkspacePath.WithMessage("Requested terminal cwd does not exist or is not a directory.").
			WithDetails(map[string]string{"requested_cwd": requestedCwd})
	}
	return targetReal, nil
}

func resolveCwdCandidate(rootReal, trimmed, requestedCwd string) (string, error) {
	if strings.ContainsRune(trimmed, '\x00') {
		return "", errno.InvalidWorkspacePath.WithMessage("Requested cwd contains null bytes.")
	}
	if err := assertCwdSyntaxSafe(trimmed); err != nil {
		return "", err
	}
	expanded, err := workspace.ExpandHome(workspace.StripWindowsExtendedPrefix(trimmed))
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	if err := assertCwdSyntaxSafe(expanded); err != nil {
		return "", err
	}
	if filepath.IsAbs(expanded) {
		if err := walkAbsoluteCwd(rootReal, expanded, requestedCwd); err != nil {
			return "", err
		}
		return expanded, nil
	}
	resolved, rErr := workspace.ResolveContainedPath(rootReal, expanded, "cwd")
	if rErr != nil {
		if errors.Is(rErr, errno.PathAccessDenied) {
			return "", errno.HardBlockedL3.WithMessage(rErr.Error())
		}
		return "", rErr
	}
	return resolved, nil
}

func assertCwdSyntaxSafe(raw string) error {
	if workspace.HasWindowsExtendedPrefix(raw) || workspace.IsWindowsUNCPath(raw) ||
		workspace.IsWindowsDriveRelative(raw) || workspace.IsWindowsRootRelative(raw) ||
		workspace.HasNTFSADSSyntax(raw) {
		return errno.HardBlockedL3.WithMessage(
			"Requested terminal cwd uses forbidden extended prefix, UNC, drive-relative, root-relative, or NTFS ADS syntax.",
		).WithDetails(map[string]string{"requested_cwd": raw})
	}
	norm := strings.ReplaceAll(raw, `\`, "/")
	for i, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == "~" {
			continue
		}
		if i == 0 && len(seg) == 2 && seg[1] == ':' {
			continue
		}
		if err := workspace.ValidateSegmentSafety(seg, "cwd", raw); err != nil {
			return errno.HardBlockedL3.WithMessage(err.Error()).WithDetails(map[string]string{"requested_cwd": raw})
		}
	}
	return nil
}

func walkAbsoluteCwd(rootReal, expanded, rawReq string) error {
	if strings.Contains(strings.ReplaceAll(expanded, `\`, "/"), "/../") ||
		strings.HasSuffix(strings.ReplaceAll(expanded, `\`, "/"), "/..") {
		return errno.HardBlockedL3.WithMessage("Absolute terminal cwd must not contain parent traversal ('..').").
			WithDetails(map[string]string{"requested_cwd": rawReq})
	}
	targetReal, err := workspace.CanonicalizePath(expanded)
	if err != nil || !workspace.IsWithinRoot(rootReal, targetReal) {
		return errno.HardBlockedL3.WithMessage("Requested terminal cwd escapes worktree boundary.").
			WithDetails(map[string]string{"requested_cwd": rawReq})
	}
	return nil
}

// ResolveShell resolves and verifies an executable shell binary for the host OS.
func ResolveShell(requestedShell, configDefault string) (string, error) {
	if strings.TrimSpace(requestedShell) != "" {
		trimmed := strings.TrimSpace(requestedShell)
		if strings.ContainsRune(trimmed, '\x00') {
			return "", errno.InvalidParameter.WithMessage("Shell path must not contain null bytes.")
		}
		found, ok := locateShellExecutable(trimmed)
		if !ok {
			return "", errno.InvalidParameter.WithMessage(
				fmt.Sprintf("Shell executable not found or not executable: %s", requestedShell),
			)
		}
		return found, nil
	}
	for _, cand := range defaultShellCandidates(configDefault) {
		if found, ok := locateShellExecutable(cand); ok {
			return found, nil
		}
	}
	return "", errno.InvalidParameter.WithMessage("No usable shell executable found on host.")
}

func defaultShellCandidates(configDefault string) []string {
	cands := make([]string, 0, 6)
	if t := strings.TrimSpace(configDefault); t != "" {
		cands = append(cands, t)
	}
	if runtime.GOOS == "windows" {
		cands = append(cands, "pwsh.exe", "powershell.exe")
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			cands = append(cands, comspec)
		}
		cands = append(cands, "cmd.exe")
		return cands
	}
	if envShell := strings.TrimSpace(os.Getenv("SHELL")); envShell != "" {
		cands = append(cands, envShell)
	}
	cands = append(cands, "/bin/zsh", "/bin/bash", "/bin/sh")
	return cands
}

func locateShellExecutable(candidate string) (string, bool) {
	if strings.ContainsRune(candidate, '\x00') {
		return "", false
	}
	if strings.ContainsAny(candidate, `/\`) {
		fi, err := os.Stat(candidate)
		if err != nil || fi.IsDir() {
			return "", false
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
			return "", false
		}
		realPath, err := workspace.CanonicalizePath(candidate)
		if err != nil {
			return candidate, true
		}
		return realPath, true
	}
	found, err := exec.LookPath(candidate)
	if err != nil {
		return "", false
	}
	realPath, rErr := workspace.CanonicalizePath(found)
	if rErr != nil {
		return found, true
	}
	return realPath, true
}

func shellBasename(shellPath string) string {
	norm := strings.ReplaceAll(shellPath, `\`, "/")
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		return norm[idx+1:]
	}
	return norm
}

// BuildShellArgs constructs launch arguments (excluding argv[0]) for a PTY shell.
func BuildShellArgs(shellPath string, args []string, loginShell bool) ([]string, error) {
	if args != nil {
		for _, a := range args {
			if strings.ContainsRune(a, '\x00') {
				return nil, errno.InvalidParameter.WithMessage("Shell arguments must not contain null bytes.")
			}
		}
		return append([]string(nil), args...), nil
	}
	base := shellBasename(shellPath)
	lower := strings.ToLower(base)
	if runtime.GOOS == "windows" || strings.HasSuffix(lower, ".exe") {
		return nil, nil
	}
	if _, isPS := winPowerShellNames[lower]; isPS {
		return nil, nil
	}
	if _, isCmd := winCmdNames[lower]; isCmd {
		return nil, nil
	}
	if loginShell {
		if _, ok := loginCapableShells[base]; ok {
			return []string{"-l"}, nil
		}
	}
	return nil, nil
}

// BuildShellCommandArgs constructs non-interactive single-command shell arguments,
// using UTF-16LE -EncodedCommand on PowerShell to avoid quoting ambiguity.
func BuildShellCommandArgs(shellPath, command string) []string {
	lower := strings.ToLower(shellBasename(shellPath))
	if _, isPS := winPowerShellNames[lower]; isPS {
		script := "$global:LASTEXITCODE = 0\n" +
			command + "\n" +
			"$__ello_ok = $?\n" +
			"$__ello_code = $LASTEXITCODE\n" +
			"if ($null -ne $__ello_code -and $__ello_code -ne 0) { exit $__ello_code }\n" +
			"if (-not $__ello_ok) { exit 1 }\n" +
			"exit 0"
		encoded := encodeUTF16LEBase64(script)
		return []string{"-NoLogo", "-NoProfile", "-EncodedCommand", encoded}
	}
	if _, isCmd := winCmdNames[lower]; isCmd {
		return []string{"/d", "/c", command}
	}
	return []string{"-c", command}
}

func encodeUTF16LEBase64(s string) string {
	u16 := utf16.Encode([]rune(s))
	raw := make([]byte, len(u16)*2)
	for i, code := range u16 {
		raw[2*i] = byte(code)
		raw[2*i+1] = byte(code >> 8)
	}
	return base64.StdEncoding.EncodeToString(raw)
}
