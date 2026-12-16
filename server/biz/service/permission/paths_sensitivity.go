package permission

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var elloDBFilenames = map[string]struct{}{
	"ello.db":         {},
	"ello.db-wal":     {},
	"ello.db-shm":     {},
	"ello.db-journal": {},
}

var sshPrivateExact = map[string]struct{}{
	"authorized_keys":  {},
	"authorized_keys2": {},
	"identity":         {},
	"id_rsa":           {},
	"id_dsa":           {},
	"id_ecdsa":         {},
	"id_ed25519":       {},
	"id_ecdsa_sk":      {},
	"id_ed25519_sk":    {},
}

var keyFileExts = map[string]struct{}{
	".pem":         {},
	".key":         {},
	".p12":         {},
	".pfx":         {},
	".kdbx":        {},
	".keychain":    {},
	".keychain-db": {},
}

func checkElloDBPath(resolved, rawPath string, policy Policy) (string, string, bool) {
	parts, nameLower, _ := sanitizeSegmentsForSensitivity(resolved)
	rawLower := strings.ToLower(strings.ReplaceAll(rawPath, `\`, "/"))
	if strings.Contains(rawLower, "$ello_home/ello.db") || strings.Contains(rawLower, "${ello_home}/ello.db") {
		return "l3_ello_db", fmt.Sprintf("Hard-blocked L3 access to Ello control-plane database '%s'.", rawPath), true
	}
	if _, isDB := elloDBFilenames[nameLower]; !isDB {
		return "", "", false
	}
	parentNorm := normCasePath(filepath.Dir(stripWindowsExtendedPrefix(resolved)))
	for _, candidateHome := range collectElloHomes(policy) {
		if parentNorm == normCasePath(candidateHome) {
			return "l3_ello_db", fmt.Sprintf("Hard-blocked L3 access to Ello control-plane database '%s'.", rawPath), true
		}
	}
	for _, part := range parts {
		if part == ".ello" || part == "ello_home" {
			return "l3_ello_db", fmt.Sprintf("Hard-blocked L3 access to Ello database '%s'.", rawPath), true
		}
	}
	return "", "", false
}

func collectElloHomes(policy Policy) []string {
	homes := make([]string, 0, 2)
	if strings.TrimSpace(policy.ElloHome) != "" {
		homes = append(homes, realpathClean(expandHome(stripWindowsExtendedPrefix(policy.ElloHome))))
	}
	if envHome := strings.TrimSpace(os.Getenv("ELLO_HOME")); envHome != "" {
		homes = append(homes, realpathClean(expandHome(stripWindowsExtendedPrefix(envHome))))
	}
	return homes
}

func checkL3ProtectedPath(resolved, rawPath string, policy Policy) (string, string, bool) {
	if code, reason, hit := checkElloDBPath(resolved, rawPath, policy); hit {
		return code, reason, true
	}
	parts, nameLower, ext := sanitizeSegmentsForSensitivity(resolved)
	if isSSHPrivateKeyPath(parts, nameLower, ext, rawPath) {
		return "l3_ssh_private_key", fmt.Sprintf("Hard-blocked L3 access to SSH private/auth key '%s'.", rawPath), true
	}
	if isGPGPrivateKeyPath(parts, nameLower, ext) {
		return "l3_gpg_private_key", fmt.Sprintf("Hard-blocked L3 access to GPG private key material '%s'.", rawPath), true
	}
	if isKeychainOrVaultPath(parts, ext, rawPath) {
		return "l3_keychain_or_vault", fmt.Sprintf("Hard-blocked L3 access to OS keychain/privacy/vault path '%s'.", rawPath), true
	}
	return "", "", false
}

func isSSHPrivateKeyPath(parts []string, nameLower, ext, rawPath string) bool {
	if containsPart(parts, ".ssh") && isPrivateSSHName(nameLower, ext) {
		return true
	}
	rawLower := strings.ToLower(strings.ReplaceAll(stripWindowsExtendedPrefix(rawPath), `\`, "/"))
	if strings.Contains(rawLower, "/.ssh/") || strings.HasPrefix(rawLower, ".ssh/") {
		tail := rawLower
		if idx := strings.LastIndexByte(rawLower, '/'); idx >= 0 {
			tail = rawLower[idx+1:]
		}
		cleanTail := cleanWinFilenameSegment(tail)
		tailExt := ""
		if dot := strings.LastIndexByte(cleanTail, '.'); dot > 0 {
			tailExt = cleanTail[dot:]
		}
		return isPrivateSSHName(cleanTail, tailExt)
	}
	return false
}

func isPrivateSSHName(nameLower, ext string) bool {
	if strings.HasSuffix(nameLower, ".pub") {
		return false
	}
	if _, exact := sshPrivateExact[nameLower]; exact {
		return true
	}
	return strings.HasPrefix(nameLower, "id_") || ext == ".pem" || ext == ".key"
}

func isGPGPrivateKeyPath(parts []string, nameLower, ext string) bool {
	if !containsPart(parts, ".gnupg") {
		return false
	}
	return containsPart(parts, "private-keys-v1.d") ||
		containsPart(parts, "openpgp-revocs.d") ||
		strings.HasPrefix(nameLower, "secring") ||
		ext == ".key" || ext == ".gpg" || ext == ".kbx"
}

func matchesKeychainOrVaultSanitizedPath(sanitized string) bool {
	if sanitized == "/etc/shadow" || sanitized == "/etc/gshadow" ||
		sanitized == "/etc/sudoers" || sanitized == "/private/etc/sudoers" {
		return true
	}
	return containsAnySubstring(sanitized,
		"/library/keychains",
		"com.apple.tcc",
		"/.local/share/keyrings",
		"com.1password",
		"/bitwarden",
		"/keepassxc",
	)
}

func isKeychainOrVaultPath(parts []string, ext, rawPath string) bool {
	if ext == ".kdbx" || ext == ".keychain" || ext == ".keychain-db" {
		return true
	}
	// Match against ADS-stripped, trailing-dot/space-cleaned segments so paths
	// like "/etc/shadow::$DATA" or "/etc/shadow." cannot downgrade L3 to L2.
	sanitized := "/" + strings.Join(parts, "/")
	if matchesKeychainOrVaultSanitizedPath(sanitized) {
		return true
	}
	if len(parts) > 1 && len(parts[0]) == 2 && isASCIIAlpha(parts[0][0]) && parts[0][1] == ':' {
		if matchesKeychainOrVaultSanitizedPath("/" + strings.Join(parts[1:], "/")) {
			return true
		}
	}
	if strings.HasPrefix(rawPath, "/") {
		rawParts, _, _ := sanitizeSegmentsForSensitivity(rawPath)
		if matchesKeychainOrVaultSanitizedPath("/" + strings.Join(rawParts, "/")) {
			return true
		}
	}
	return false
}

func containsPart(parts []string, needle string) bool {
	for _, p := range parts {
		if p == needle {
			return true
		}
	}
	return false
}

func checkL2SensitiveWorktreePath(resolved, rawPath string) (string, string, bool) {
	parts, nameLower, ext := sanitizeSegmentsForSensitivity(resolved)
	for i, part := range parts {
		if part != ".git" || i+1 >= len(parts) {
			continue
		}
		if parts[i+1] == "hooks" {
			return "l2_sensitive_git_hooks",
				fmt.Sprintf("Sensitive worktree path '%s' (.git/hooks) requires L2 approval.", rawPath),
				true
		}
		if parts[i+1] == "config" {
			return "l2_sensitive_git_config",
				fmt.Sprintf("Sensitive worktree path '%s' (.git/config) requires L2 approval.", rawPath),
				true
		}
	}
	if nameLower == ".env" || strings.HasPrefix(nameLower, ".env.") || nameLower == ".envrc" {
		return "l2_sensitive_dotenv",
			fmt.Sprintf("Sensitive environment file '%s' (.env*) requires L2 approval.", rawPath),
			true
	}
	if _, isKey := keyFileExts[ext]; isKey {
		return "l2_sensitive_key_file",
			fmt.Sprintf("Sensitive key/certificate file '%s' requires L2 approval.", rawPath),
			true
	}
	return "", "", false
}
