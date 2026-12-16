package automation

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

var extraRedactedBracketsRe = regexp.MustCompile(`\[REDACTED\]+`)

// ValidateNavigationURL enforces allowed browser navigation schemes (http,
// https, and workspace-contained file://) while blocking javascript:, data:,
// vbscript:, about: injection, UNC shares, mixed slashes, Windows NT object
// prefixes (\??\, \\?\), ADS, and symlink/NTFS Junction escapes.
//
// When allowBlankTab is true, the exact literal "about:blank" is accepted for
// initial tab state; goto navigation passes allowBlankTab=false.
func ValidateNavigationURL(rawURL string, allowedRoots []string, allowBlankTab bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errno.ValidationError.WithMessage("Navigation URL must not be empty.")
	}
	if hasControlChar(rawURL) || strings.ContainsRune(rawURL, '\x00') {
		return errno.ValidationError.WithMessage("Navigation URL contains forbidden control or NUL characters.")
	}
	if allowBlankTab && trimmed == "about:blank" {
		return nil
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid navigation URL: %v", err))
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "http", "https":
		return validateHTTPNavigationURL(trimmed, parsed)
	case "file":
		return validateWorkspaceFileURL(trimmed, allowedRoots)
	default:
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported or forbidden browser navigation URL scheme %q.", scheme),
		)
	}
}

func validateHTTPNavigationURL(raw string, parsed *url.URL) error {
	if strings.TrimSpace(parsed.Hostname()) == "" {
		return errno.ValidationError.WithMessage("HTTP(S) navigation URL requires a non-empty host.")
	}
	if strings.ContainsRune(parsed.Host, '\\') || strings.ContainsRune(parsed.Path, '\\') {
		return errno.ValidationError.WithMessage("Backslashes are forbidden in HTTP(S) navigation URLs.")
	}
	if strings.ContainsAny(raw, "\r\n\t") {
		return errno.ValidationError.WithMessage("Whitespace control characters are forbidden in navigation URLs.")
	}
	return nil
}

func validateWorkspaceFileURL(rawURI string, allowedRoots []string) error {
	if len(allowedRoots) == 0 {
		return errno.PathAccessDenied.WithMessage("Local file:// navigation requires configured workspace roots.")
	}
	if hasForbiddenRawFilePattern(rawURI) {
		return errno.PathAccessDenied.WithMessage("Local file:// URL contains forbidden prefix or mixed-slash smuggling.")
	}
	localPath, err := netguard.ValidateFileURI(rawURI, netguard.FileURIOptions{
		AllowRemoteHost: false,
		AllowedRoots:    allowedRoots,
	})
	if err != nil {
		return errno.PathAccessDenied.WithMessage(fmt.Sprintf("Unsafe local file:// URL: %v", err))
	}
	matchedRoot, relPath, ok := matchAllowedRoot(localPath, allowedRoots)
	if !ok {
		return errno.PathAccessDenied.WithMessage("Local file:// URL is outside allowed workspace roots.")
	}
	if err := assertNoReparseChain(filepath.FromSlash(localPath), matchedRoot); err != nil {
		return err
	}
	return verifyFileContainedInRoot(matchedRoot, relPath)
}

func hasForbiddenRawFilePattern(rawURI string) bool {
	lower := strings.ToLower(rawURI)
	if strings.Contains(lower, `\??\`) ||
		strings.Contains(lower, `/??/`) ||
		strings.Contains(lower, `\\?\`) ||
		strings.Contains(lower, `\\.\`) ||
		strings.Contains(lower, `%5c??`) ||
		strings.Contains(lower, `%2f??`) ||
		strings.Contains(rawURI, `\`) {
		return true
	}
	rest := strings.TrimPrefix(lower, "file:")
	if strings.HasPrefix(rest, "////") || strings.HasPrefix(rest, `//\\`) || strings.HasPrefix(rest, `/\`) {
		return true
	}
	return false
}

func matchAllowedRoot(localSlashPath string, roots []string) (string, string, bool) {
	targetNative := filepath.Clean(filepath.FromSlash(localSlashPath))
	for _, root := range roots {
		cleanRoot := filepath.Clean(stripWindowsExtendedPrefix(root))
		if cleanRoot == "" || cleanRoot == "." {
			continue
		}
		if sameOrSubPath(targetNative, cleanRoot) {
			rel, err := filepath.Rel(cleanRoot, targetNative)
			if err != nil {
				continue
			}
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			return cleanRoot, rel, true
		}
	}
	return "", "", false
}

func sameOrSubPath(target, root string) bool {
	if runtime.GOOS == "windows" {
		tLower := strings.ToLower(target)
		rLower := strings.ToLower(root)
		return tLower == rLower || strings.HasPrefix(tLower, strings.TrimRight(rLower, `\/`)+string(filepath.Separator))
	}
	return target == root || strings.HasPrefix(target, strings.TrimRight(root, "/")+string(filepath.Separator))
}

func stripWindowsExtendedPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 8 && (trimmed[:4] == `\\?\` || trimmed[:4] == `//?/`) {
		if strings.EqualFold(trimmed[4:8], `UNC\`) || strings.EqualFold(trimmed[4:8], `UNC/`) {
			return `\\` + trimmed[8:]
		}
	}
	if len(trimmed) >= 4 {
		p := trimmed[:4]
		if p == `\\?\` || p == `\\.\` || p == `//?/` || p == `//./` || p == `\??\` {
			return trimmed[4:]
		}
	}
	return trimmed
}

func assertNoReparseChain(targetPath, stopRoot string) error {
	cur := filepath.Clean(targetPath)
	cleanStop := filepath.Clean(stopRoot)
	for cur != "" && cur != "." {
		isLink, err := isSymlinkOrReparsePoint(cur)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return errno.PathAccessDenied.WithMessage(fmt.Sprintf("Inspect local file:// path failed: %v", err))
		}
		if isLink {
			return errno.SymlinkNotAllowed.WithMessage("Symbolic links and NTFS junctions are forbidden in file:// URLs.")
		}
		if samePathEqual(cur, cleanStop) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func verifyFileContainedInRoot(rootPath, relPath string) error {
	if relPath == "" || relPath == "." {
		return nil
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errno.PathAccessDenied.WithMessage(fmt.Sprintf("Workspace root is inaccessible: %v", err))
	}
	defer func() {
		_ = root.Close()
	}()
	fi, err := root.Lstat(relPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errno.PathAccessDenied.WithMessage(fmt.Sprintf("File escapes workspace root sandbox: %v", err))
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errno.SymlinkNotAllowed.WithMessage("Symbolic links are forbidden in file:// URLs.")
	}
	return nil
}

func samePathEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// ExtractOrigin returns scheme://host[:port] from rawURL, stripping path,
// query string, fragment, and embedded credentials.
func ExtractOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "about:blank"
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "about:blank"
	}
	if parsed.Scheme != "" && parsed.Host != "" {
		return strings.ToLower(parsed.Scheme) + "://" + parsed.Host
	}
	if parsed.Scheme != "" {
		opaque := parsed.Opaque
		if opaque == "" {
			opaque = parsed.Path
		}
		if opaque == "" {
			opaque = "blank"
		}
		return strings.ToLower(parsed.Scheme) + ":" + opaque
	}
	return "about:blank"
}

// RedactURL removes embedded URL credentials, sensitive query parameters, and
// registered secrets from rawURL, collapsing repeated redaction placeholders.
func RedactURL(redactor *eventbus.SecretRedactor, rawURL string) string {
	if rawURL == "" {
		return ""
	}
	const sentinel = "__ELLO_ALREADY_REDACTED__"
	prepared := extraRedactedBracketsRe.ReplaceAllString(rawURL, sentinel)
	r := redactor
	if r == nil {
		r = eventbus.NewSecretRedactor()
	}
	redacted := r.RedactText(prepared)
	restored := strings.ReplaceAll(redacted, sentinel, "[REDACTED]")
	collapsed := extraRedactedBracketsRe.ReplaceAllString(restored, "[REDACTED]")
	return NormalizePasswordMasks(collapsed)
}
