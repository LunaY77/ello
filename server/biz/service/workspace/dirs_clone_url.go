package workspace

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	allowedCloneSchemes = map[string]struct{}{
		"https": {}, "http": {}, "ssh": {}, "git": {}, "file": {},
	}
	scpCloneURLRe   = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*@[A-Za-z0-9._][A-Za-z0-9._-]*:[A-Za-z0-9._/~-]+$`)
	cloneProgressRe = regexp.MustCompile(`(?i)(Counting objects|Compressing objects|Receiving objects|Resolving deltas|Updating files):\s+(\d{1,3})%`)
)

// ValidateCloneURL validates a Git clone source URL, blocking option injection,
// ext::/fd:: transports, remote file:// hosts, double-decoded file:// traversal,
// and local sources outside allowedRoots.
func ValidateCloneURL(rawURL string, allowedRoots []string) (execURL, redactedURL string, err error) {
	if err := RejectNullBytes(rawURL, "git_url"); err != nil {
		return "", "", err
	}
	cleaned := strings.TrimSpace(rawURL)
	lower := strings.ToLower(cleaned)
	if strings.HasPrefix(lower, "ext::") || strings.HasPrefix(lower, "fd::") {
		return "", "", errno.PathAccessDenied.WithMessage("Unsupported or unsafe Git transport protocol.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	if cleaned == "" || strings.HasPrefix(cleaned, "-") || strings.ContainsAny(cleaned, " \t\r\n") {
		return "", "", errno.InvalidWorkspacePath.WithMessage(
			"git_url must be non-empty without whitespace or leading '-'.",
		).WithDetails(map[string]string{"field": "git_url"})
	}
	if strings.Contains(cleaned, "://") {
		return validateSchemeCloneURL(cleaned, allowedRoots)
	}
	if scpCloneURLRe.MatchString(cleaned) {
		return cleaned, cleaned, nil
	}
	if strings.HasPrefix(cleaned, "~") || filepath.IsAbs(cleaned) {
		localReal, err := ResolveBrowsePath(cleaned, allowedRoots)
		if err != nil {
			return "", "", err
		}
		return localReal, localReal, nil
	}
	return "", "", errno.InvalidWorkspacePath.WithMessage("Unsupported git_url format.").
		WithDetails(map[string]string{"field": "git_url"})
}

func validateSchemeCloneURL(cleaned string, allowedRoots []string) (string, string, error) {
	parsed, err := url.Parse(cleaned)
	if err != nil {
		return "", "", errno.InvalidWorkspacePath.WithMessage("Invalid git_url syntax.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	scheme := strings.ToLower(parsed.Scheme)
	if _, ok := allowedCloneSchemes[scheme]; !ok {
		return "", "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Unsupported git_url scheme: %s.", scheme),
		).WithDetails(map[string]string{"field": "git_url", "scheme": scheme})
	}
	if scheme == "file" {
		localPath, fErr := FileCloneURLToLocalPath(cleaned)
		if fErr != nil {
			return "", "", fErr
		}
		localReal, cErr := CanonicalizePath(localPath)
		if cErr != nil || !IsWithinRoots(localReal, allowedRoots) {
			return "", "", errno.PathAccessDenied.WithMessage(
				"Local file:// clone source is outside allowed browse roots.",
			).WithDetails(map[string]string{"field": "git_url"})
		}
		return localReal, localReal, nil
	}
	host := parsed.Hostname()
	if host == "" {
		return "", "", errno.InvalidWorkspacePath.WithMessage("git_url is missing a host.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	if strings.HasPrefix(host, "-") {
		return "", "", errno.InvalidWorkspacePath.WithMessage("git_url host must not start with '-'.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	if parsed.User != nil && strings.HasPrefix(parsed.User.Username(), "-") {
		return "", "", errno.InvalidWorkspacePath.WithMessage("git_url username must not start with '-'.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	return cleaned, RedactURLCredentials(cleaned), nil
}

// FileCloneURLToLocalPath performs a single-pass percent-decode of a local
// file:// URL to a native filesystem path (never double-decoding %252e%252e),
// rejecting remote SMB hosts, drive-relative paths, NUL bytes, and NTFS ADS.
func FileCloneURLToLocalPath(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "file") {
		return "", errno.InvalidWorkspacePath.WithMessage("Unsupported file clone URL scheme.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	host := parsed.Host
	// Use EscapedPath + a single PathUnescape pass to guarantee single decoding.
	decodedPath, err := url.PathUnescape(parsed.EscapedPath())
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage("Malformed percent-encoding in file:// URL.").
			WithDetails(map[string]string{"field": "git_url"})
	}

	var localPath string
	if runtime.GOOS == "windows" && len(host) == 2 && isASCIIAlpha(host[0]) && host[1] == ':' {
		localPath = filepath.FromSlash(host + decodedPath)
	} else {
		if host != "" && !strings.EqualFold(host, "localhost") {
			return "", errno.PathAccessDenied.WithMessage(
				fmt.Sprintf("Remote host in file:// clone URL is forbidden: %q", host),
			).WithDetails(map[string]string{"field": "git_url"})
		}
		if runtime.GOOS == "windows" && len(decodedPath) >= 3 &&
			decodedPath[0] == '/' && isASCIIAlpha(decodedPath[1]) && decodedPath[2] == ':' {
			localPath = filepath.FromSlash(decodedPath[1:])
		} else {
			localPath = filepath.FromSlash(decodedPath)
		}
	}

	if strings.ContainsRune(localPath, '\x00') ||
		HasWindowsExtendedPrefix(localPath) ||
		IsWindowsUNCPath(localPath) ||
		IsWindowsDriveRelative(localPath) ||
		IsWindowsRootRelative(localPath) ||
		HasNTFSADSSyntax(localPath) {
		return "", errno.PathAccessDenied.WithMessage(
			"Local file:// clone source resolves to an unsafe or non-absolute path.",
		).WithDetails(map[string]string{"field": "git_url"})
	}
	if err := checkPathSegmentsSafety(localPath, "git_url"); err != nil {
		return "", err
	}
	return localPath, nil
}

// DeriveRepoNameFromURL extracts a clean default repository directory name from gitURL.
func DeriveRepoNameFromURL(gitURL string) (string, error) {
	trimmed := strings.TrimRight(gitURL, `/\`)
	var pathPart string
	switch {
	case strings.Contains(trimmed, "://"):
		parsed, err := url.Parse(trimmed)
		if err == nil {
			pathPart = strings.TrimRight(parsed.Path, "/")
		} else {
			pathPart = trimmed
		}
	case strings.ContainsRune(trimmed, ':') && !filepath.IsAbs(trimmed):
		idx := strings.LastIndexByte(trimmed, ':')
		pathPart = strings.TrimRight(trimmed[idx+1:], `/\`)
	default:
		pathPart = trimmed
	}
	norm := strings.ReplaceAll(pathPart, `\`, "/")
	leaf := norm
	if slash := strings.LastIndexByte(norm, '/'); slash >= 0 {
		leaf = norm[slash+1:]
	}
	leaf = strings.TrimSuffix(leaf, ".git")
	return ValidateSingleName(leaf, "name")
}

// ParseCloneProgressLine extracts (stage, percentage) from a git clone stderr line.
func ParseCloneProgressLine(line string) (string, int32, bool) {
	m := cloneProgressRe.FindStringSubmatch(line)
	if len(m) < 3 {
		return "", 0, false
	}
	pctVal, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, false
	}
	pct := int32(min(100, max(0, pctVal)))
	switch strings.ToLower(m[1]) {
	case "counting objects":
		return "counting", pct, true
	case "compressing objects":
		return "compressing", pct, true
	case "receiving objects":
		return "receiving", pct, true
	case "resolving deltas":
		return "resolving", pct, true
	case "updating files":
		return "updating", pct, true
	default:
		return "cloning", pct, true
	}
}

// ClassifyCloneError maps git clone stderr into a stable CloneJob error_code and redacted summary.
func ClassifyCloneError(stderrText string) (reason, summary string) {
	code, _, _ := ClassifyGitError(stderrText)
	rawLines := strings.Split(strings.ReplaceAll(stderrText, "\r", "\n"), "\n")
	summary = "Git clone failed."
	for i := len(rawLines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(rawLines[i]); trimmed != "" {
			summary = trimmed
			break
		}
	}
	summary = RedactURLCredentialsInText(summary)
	if len(summary) > 300 {
		summary = summary[:297] + "..."
	}
	switch code {
	case "GIT_AUTH_FAILED":
		return "auth_failed", summary
	case "GIT_REPO_NOT_FOUND":
		return "not_found", summary
	case "GIT_NETWORK_ERROR":
		return "network_error", summary
	default:
		return "clone_failed", summary
	}
}
