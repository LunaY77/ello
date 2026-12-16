package netguard

import (
	"fmt"
	"net/url"
	"path"
	"runtime"
	"strings"
)

var winReservedDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// FileURIOptions configures optional constraints on ValidateFileURI.
type FileURIOptions struct {
	// AllowRemoteHost permits non-localhost UNC file:// hosts when validated.
	AllowRemoteHost bool
	// AllowedRoots restricts the decoded path to lie within one of these roots.
	AllowedRoots []string
}

// ValidateFileURI performs strict single-pass percent decoding of a file:// URI
// (preventing %252e%252e double-decode bypasses) and rejects Windows extended
// device prefixes, drive-relative paths, NTFS ADS, trailing dots/spaces,
// reserved Windows device names, traversal segments, and unauthorized hosts.
func ValidateFileURI(rawURI string, opts ...FileURIOptions) (string, error) {
	var opt FileURIOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	if err := checkRawURISyntax(rawURI, ErrInvalidFileURI); err != nil {
		return "", err
	}
	if strings.ContainsAny(rawURI, "?#") {
		return "", fmt.Errorf("%w: query or fragment is forbidden", ErrInvalidFileURI)
	}
	u, err := url.Parse(rawURI)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidFileURI, err)
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrInvalidFileURI, u.Scheme)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: userinfo is forbidden", ErrInvalidFileURI)
	}

	// Single-pass decode ONLY: url.Parse already percent-decoded u.Path once
	// from raw bytes; never call PathUnescape on u.Path a second time.
	rawEscapedPath := u.EscapedPath()
	decodedPath, err := url.PathUnescape(rawEscapedPath)
	if err != nil {
		return "", fmt.Errorf("%w: malformed percent-encoding: %w", ErrInvalidFileURI, err)
	}
	if strings.ContainsRune(decodedPath, '\x00') || hasControlChar(decodedPath) {
		return "", fmt.Errorf("%w: decoded path contains control or NUL byte", ErrInvalidFileURI)
	}

	localPath, err := assembleFileURIPath(u.Host, decodedPath, opt.AllowRemoteHost)
	if err != nil {
		return "", err
	}
	if !opt.AllowRemoteHost && (strings.HasPrefix(localPath, "//") || strings.HasPrefix(localPath, `\\`)) {
		return "", fmt.Errorf("%w: UNC or remote double-slash path %q is forbidden", ErrInvalidFileURI, localPath)
	}
	if err := validateDecodedLocalPath(localPath); err != nil {
		return "", err
	}
	if len(opt.AllowedRoots) > 0 && !pathWithinAnyRoot(localPath, opt.AllowedRoots) {
		return "", fmt.Errorf("%w: path %q is outside allowed roots", ErrInvalidFileURI, localPath)
	}
	return localPath, nil
}

func assembleFileURIPath(host, decodedPath string, allowRemoteHost bool) (string, error) {
	if host != "" && !strings.EqualFold(host, "localhost") {
		if isDriveLetterHost(host) {
			if decodedPath == "" || !strings.HasPrefix(decodedPath, "/") {
				return "", fmt.Errorf("%w: drive-relative file URI %q", ErrInvalidFileURI, host+decodedPath)
			}
			return host + decodedPath, nil
		}
		if !allowRemoteHost {
			return "", fmt.Errorf("%w: non-local host %q is forbidden", ErrInvalidFileURI, host)
		}
		return validateRemoteFileHost(host, decodedPath)
	}

	if decodedPath == "" {
		return "", fmt.Errorf("%w: empty file path", ErrInvalidFileURI)
	}
	// Reject UNC / double-slash smuggling under empty or localhost authority
	// (e.g. file:////attacker/share, file://localhost//attacker/share,
	// file:///%2fattacker/share) which Windows resolves as remote SMB UNC paths.
	if strings.HasPrefix(decodedPath, "//") || strings.HasPrefix(decodedPath, `\\`) ||
		strings.HasPrefix(decodedPath, `/\`) || strings.HasPrefix(decodedPath, `\/`) {
		return "", fmt.Errorf("%w: UNC or double-slash path %q is forbidden", ErrInvalidFileURI, decodedPath)
	}
	// Strip single leading slash before Windows drive letter: /C:/foo -> C:/foo.
	if len(decodedPath) >= 3 && decodedPath[0] == '/' && isASCIIAlpha(decodedPath[1]) && decodedPath[2] == ':' {
		stripped := decodedPath[1:]
		if len(stripped) == 2 || (stripped[2] != '/' && stripped[2] != '\\') {
			return "", fmt.Errorf("%w: Windows drive-relative path %q", ErrInvalidFileURI, stripped)
		}
		return stripped, nil
	}
	return decodedPath, nil
}

func validateRemoteFileHost(host, decodedPath string) (string, error) {
	if host == "." || host == ".." || strings.ContainsAny(host, `/\:`+"\x00") || hasWhitespace(host) {
		return "", fmt.Errorf("%w: malformed remote host %q", ErrInvalidFileURI, host)
	}
	if len(decodedPath) >= 3 && decodedPath[0] == '/' && isASCIIAlpha(decodedPath[1]) && (decodedPath[2] == ':' || decodedPath[2] == '|') {
		return "", fmt.Errorf("%w: remote host cannot combine with Windows drive letter", ErrInvalidFileURI)
	}
	if strings.ContainsRune(decodedPath, ':') {
		return "", fmt.Errorf("%w: remote host path contains colon/ADS", ErrInvalidFileURI)
	}
	if !strings.HasPrefix(decodedPath, "/") {
		return "", fmt.Errorf("%w: malformed UNC path %q", ErrInvalidFileURI, decodedPath)
	}
	return "//" + host + decodedPath, nil
}

func validateDecodedLocalPath(localPath string) error {
	if hasExtendedPrefix(localPath) {
		return fmt.Errorf("%w: Windows extended device prefix is forbidden", ErrInvalidFileURI)
	}
	if isDriveRelative(localPath) {
		return fmt.Errorf("%w: Windows drive-relative path is forbidden", ErrInvalidFileURI)
	}
	if hasNTFSADS(localPath) {
		return fmt.Errorf("%w: NTFS alternate data stream is forbidden", ErrInvalidFileURI)
	}
	if strings.ContainsRune(localPath, '\\') {
		// Reject backslash smuggling inside decoded file:// paths (e.g. %5c..%5c or \\?\).
		return fmt.Errorf("%w: backslash is forbidden in decoded file URI", ErrInvalidFileURI)
	}
	if containsDoubleEncodedTraversal(localPath) {
		return fmt.Errorf("%w: double-encoded traversal or separator detected", ErrInvalidFileURI)
	}
	for _, seg := range splitPathSegments(localPath) {
		if err := validateLocalSegment(seg); err != nil {
			return err
		}
	}
	return nil
}

func validateLocalSegment(seg string) error {
	if seg == "" {
		return nil
	}
	if seg == "." || seg == ".." {
		return fmt.Errorf("%w: path traversal segment %q is forbidden", ErrInvalidFileURI, seg)
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return fmt.Errorf("%w: trailing dot or space in segment %q is forbidden", ErrInvalidFileURI, seg)
	}
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	if _, reserved := winReservedDeviceNames[strings.ToUpper(base)]; reserved {
		return fmt.Errorf("%w: Windows reserved device name %q is forbidden", ErrInvalidFileURI, seg)
	}
	return nil
}

func isDriveLetterHost(host string) bool {
	return len(host) == 2 && isASCIIAlpha(host[0]) && host[1] == ':'
}

func hasExtendedPrefix(p string) bool {
	if len(p) < 4 {
		return false
	}
	pref := p[:4]
	return pref == `\\?\` || pref == `\\.\` || pref == `//?/` || pref == `//./`
}

func isDriveRelative(p string) bool {
	return len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':' && (len(p) == 2 || (p[2] != '/' && p[2] != '\\'))
}

func hasNTFSADS(p string) bool {
	if len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		return strings.ContainsRune(p[2:], ':')
	}
	return strings.ContainsRune(p, ':')
}

func containsDoubleEncodedTraversal(s string) bool {
	lower := strings.ToLower(s)
	if strings.Contains(lower, "%2e%2e") ||
		strings.Contains(lower, ".%2e") ||
		strings.Contains(lower, "%2e.") ||
		strings.Contains(lower, "%2f") ||
		strings.Contains(lower, "%5c") ||
		strings.Contains(lower, "%00") {
		return true
	}
	if !strings.ContainsRune(s, '%') {
		return false
	}
	// Inspect each segment across up to 4 simulated percent-decode passes
	// (without mutating the caller's single-decoded path) to catch mixed,
	// standalone (%252e), or triple-encoded traversal/separator smuggling.
	for _, seg := range splitPathSegments(s) {
		if !strings.ContainsRune(seg, '%') {
			continue
		}
		cur := seg
		for range 4 {
			next, err := url.PathUnescape(cur)
			if err != nil || next == cur {
				break
			}
			cur = next
			if cur == "." || cur == ".." || strings.ContainsAny(cur, `/\?#`+"\x00") {
				return true
			}
		}
	}
	return false
}

func splitPathSegments(p string) []string {
	rest := p
	if len(rest) >= 3 && isASCIIAlpha(rest[0]) && rest[1] == ':' && rest[2] == '/' {
		rest = rest[3:]
	}
	return strings.Split(strings.TrimPrefix(rest, "/"), "/")
}

func stripExtendedPrefixForRoot(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 8 && (trimmed[:4] == `\\?\` || trimmed[:4] == `//?/`) {
		upper := strings.ToUpper(trimmed[4:8])
		if upper == `UNC\` || upper == `UNC/` {
			return "//" + trimmed[8:]
		}
	}
	if hasExtendedPrefix(trimmed) {
		return trimmed[4:]
	}
	return trimmed
}

func normalizePathForRootCompare(raw string) string {
	s := strings.ReplaceAll(stripExtendedPrefixForRoot(raw), `\`, "/")
	if s == "" {
		return ""
	}
	isUNC := strings.HasPrefix(s, "//")
	cleaned := path.Clean(s)
	if isUNC && !strings.HasPrefix(cleaned, "//") {
		cleaned = "/" + cleaned
	}
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	} else if len(cleaned) >= 2 && isASCIIAlpha(cleaned[0]) && cleaned[1] == ':' {
		cleaned = strings.ToUpper(cleaned[:1]) + cleaned[1:]
	}
	return cleaned
}

func pathWithinAnyRoot(target string, roots []string) bool {
	tClean := normalizePathForRootCompare(target)
	if tClean == "" {
		return false
	}
	for _, root := range roots {
		rClean := normalizePathForRootCompare(root)
		if rClean == "" {
			continue
		}
		if tClean == rClean || strings.HasPrefix(tClean, strings.TrimRight(rClean, "/")+"/") {
			return true
		}
	}
	return false
}
