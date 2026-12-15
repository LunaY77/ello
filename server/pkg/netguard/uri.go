package netguard

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"runtime"
	"strconv"
	"strings"
)

// Sentinel errors returned by URI and outbound URL security guards.
var (
	// ErrInvalidFileURI indicates a malformed or unsafe file:// URI.
	ErrInvalidFileURI = errors.New("invalid or unsafe file URI")
	// ErrInvalidOutboundURL indicates a malformed or smuggled outbound URL.
	ErrInvalidOutboundURL = errors.New("invalid or unsafe outbound URL")
	// ErrCleartextTokenLeak indicates cleartext HTTP/WS to a disallowed remote host.
	ErrCleartextTokenLeak = errors.New("refusing cleartext HTTP/WS to disallowed host")
	// ErrInvalidElloURI indicates a malformed or traversal-bearing ello:// URI.
	ErrInvalidElloURI = errors.New("invalid ello URI")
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

// OutboundPolicy controls ValidateOutboundURL enforcement.
type OutboundPolicy struct {
	// HasCredentials indicates bearer tokens or secrets will be sent.
	HasCredentials bool
	// AllowCleartextMode sets which network tiers permit cleartext http/ws.
	// Defaults to BindModeLoopback when empty.
	AllowCleartextMode BindMode
	// AllowQuery permits query parameters (default false to block smuggling).
	AllowQuery bool
	// AllowWebSocket permits ws:// and wss:// schemes in addition to http/https.
	AllowWebSocket bool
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

// ValidateOutboundURL validates an outbound HTTP(S)/WS(S) URL against fragment,
// query, userinfo, and path-traversal smuggling as well as cleartext HTTP
// credential leakage to disallowed hosts.
func ValidateOutboundURL(rawURL string, policy OutboundPolicy) (*url.URL, error) {
	if err := checkRawURISyntax(rawURL, ErrInvalidOutboundURL); err != nil {
		return nil, err
	}
	if strings.ContainsRune(rawURL, '#') {
		return nil, fmt.Errorf("%w: fragment '#' is forbidden", ErrInvalidOutboundURL)
	}
	if !policy.AllowQuery && strings.ContainsRune(rawURL, '?') {
		return nil, fmt.Errorf("%w: query '?' is forbidden", ErrInvalidOutboundURL)
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidOutboundURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if !isAllowedOutboundScheme(scheme, policy.AllowWebSocket) {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidOutboundURL, u.Scheme)
	}
	if u.Host == "" || strings.TrimSpace(u.Hostname()) == "" {
		return nil, fmt.Errorf("%w: host must not be empty", ErrInvalidOutboundURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded userinfo is forbidden", ErrInvalidOutboundURL)
	}
	if !policy.AllowQuery && (u.ForceQuery || u.RawQuery != "") {
		return nil, fmt.Errorf("%w: query parameters are forbidden", ErrInvalidOutboundURL)
	}
	if err := validateOutboundPath(u); err != nil {
		return nil, err
	}
	if scheme == "http" || scheme == "ws" {
		if err := enforceCleartextPolicy(u.Hostname(), policy); err != nil {
			return nil, err
		}
	}
	return u, nil
}

func isAllowedOutboundScheme(scheme string, allowWS bool) bool {
	if scheme == "http" || scheme == "https" {
		return true
	}
	return allowWS && (scheme == "ws" || scheme == "wss")
}

func validateOutboundPath(u *url.URL) error {
	if strings.ContainsRune(u.Path, '\\') || strings.ContainsRune(u.RawPath, '\\') {
		return fmt.Errorf("%w: backslash in URL path is forbidden", ErrInvalidOutboundURL)
	}
	rawPath := u.EscapedPath()
	if rawPath == "" || rawPath == "/" {
		return nil
	}
	for _, rawSeg := range strings.Split(strings.TrimPrefix(rawPath, "/"), "/") {
		if rawSeg == "" {
			continue
		}
		if rawSeg == "." || rawSeg == ".." {
			return fmt.Errorf("%w: traversal segment in URL path", ErrInvalidOutboundURL)
		}
		decoded, err := url.PathUnescape(rawSeg)
		if err != nil {
			return fmt.Errorf("%w: malformed percent-encoding: %w", ErrInvalidOutboundURL, err)
		}
		if decoded == "." || decoded == ".." || strings.ContainsAny(decoded, `/\?#`) || hasControlChar(decoded) || containsDoubleEncodedTraversal(decoded) {
			return fmt.Errorf("%w: forbidden encoded traversal or separator in path segment", ErrInvalidOutboundURL)
		}
	}
	return nil
}

func enforceCleartextPolicy(hostname string, policy OutboundPolicy) error {
	mode := policy.AllowCleartextMode
	if mode == "" {
		mode = BindModeLoopback
	}
	if policy.HasCredentials && mode == BindModePublic {
		return fmt.Errorf("%w: public cleartext HTTP is forbidden when credentials are present", ErrCleartextTokenLeak)
	}

	h := strings.TrimSuffix(strings.TrimSpace(strings.ToLower(hostname)), ".")
	if h == "localhost" {
		return nil
	}
	addr, ok := NormalizeIP(h)
	if !ok {
		if mode == BindModePublic && !policy.HasCredentials {
			return nil
		}
		return fmt.Errorf("%w: host %q is not permitted for cleartext HTTP under mode %q", ErrCleartextTokenLeak, hostname, mode)
	}
	if !NewNetworkClassifier().Allow(addr, mode) {
		return fmt.Errorf("%w: IP %s is not permitted for cleartext HTTP under mode %q", ErrCleartextTokenLeak, addr, mode)
	}
	return nil
}

// ElloURIKind identifies one of the 4 active plural ello:// URI namespaces.
type ElloURIKind string

// Active ello:// URI namespaces aligned with legacy core/uris.py.
const (
	ElloURISession       ElloURIKind = "sessions"
	ElloURIBotMemory     ElloURIKind = "bot_memory"
	ElloURIProjectFile   ElloURIKind = "project_file"
	ElloURIProjectMemory ElloURIKind = "project_memory"
)

// ElloURI holds a parsed and validated ello:// resource URI.
type ElloURI struct {
	Kind      ElloURIKind
	SessionID string
	NodeID    string
	BotID     string
	ProjectID string
	Path      string
	Topic     string
	StartLine int
	EndLine   int
}

// ParseElloURI parses and validates a canonical ello:// URI using single-pass
// percent-decoding and strict segment traversal defense (parity with core/uris.py).
func ParseElloURI(raw string) (*ElloURI, error) {
	if raw == "" || hasWhitespace(raw) || hasControlChar(raw) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidElloURI, raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ello" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Host == "" {
		return nil, fmt.Errorf("%w: malformed structure %q", ErrInvalidElloURI, raw)
	}
	if strings.ContainsRune(raw, '#') && u.Fragment == "" {
		return nil, fmt.Errorf("%w: bare '#' fragment is forbidden in %q", ErrInvalidElloURI, raw)
	}
	if !strings.HasPrefix(u.Path, "/") {
		return nil, fmt.Errorf("%w: missing path in %q", ErrInvalidElloURI, raw)
	}
	rawPath := strings.TrimPrefix(u.EscapedPath(), "/")
	if rawPath == "" || strings.HasPrefix(rawPath, "/") || strings.HasSuffix(rawPath, "/") {
		return nil, fmt.Errorf("%w: malformed path in %q", ErrInvalidElloURI, raw)
	}
	rawSegs := strings.Split(rawPath, "/")
	segs := make([]string, len(rawSegs))
	for i, s := range rawSegs {
		decoded, uErr := url.PathUnescape(s)
		if uErr != nil {
			return nil, fmt.Errorf("%w: bad percent-encoding: %w", ErrInvalidElloURI, uErr)
		}
		segs[i] = decoded
	}

	switch u.Host {
	case "sessions":
		return parseElloSessionURI(segs, u.Fragment)
	case "bots":
		return parseElloBotURI(segs, u.Fragment)
	case "projects":
		return parseElloProjectURI(segs, u.Fragment)
	default:
		return nil, fmt.Errorf("%w: unsupported collection %q", ErrInvalidElloURI, u.Host)
	}
}

func validateElloID(val string) error {
	if val == "" || val == "." || val == ".." || strings.ContainsAny(val, "/\\#?\x00") {
		return fmt.Errorf("%w: invalid identifier %q", ErrInvalidElloURI, val)
	}
	return nil
}

func validateElloRelSegments(segs []string) (string, error) {
	if len(segs) == 0 {
		return "", fmt.Errorf("%w: empty resource path", ErrInvalidElloURI)
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\\x00") {
			return "", fmt.Errorf("%w: invalid relative path segment %q", ErrInvalidElloURI, s)
		}
	}
	return strings.Join(segs, "/"), nil
}

func parseElloSessionURI(segs []string, fragment string) (*ElloURI, error) {
	if len(segs) != 1 {
		return nil, fmt.Errorf("%w: sessions URI expects 1 segment", ErrInvalidElloURI)
	}
	if err := validateElloID(segs[0]); err != nil {
		return nil, err
	}
	if fragment != "" {
		if err := validateElloID(fragment); err != nil {
			return nil, err
		}
	}
	return &ElloURI{Kind: ElloURISession, SessionID: segs[0], NodeID: fragment}, nil
}

func parseElloBotURI(segs []string, fragment string) (*ElloURI, error) {
	if len(segs) < 3 || segs[1] != "memory" || fragment != "" {
		return nil, fmt.Errorf("%w: invalid bots memory URI", ErrInvalidElloURI)
	}
	if err := validateElloID(segs[0]); err != nil {
		return nil, err
	}
	topic, err := validateElloRelSegments(segs[2:])
	if err != nil {
		return nil, err
	}
	return &ElloURI{Kind: ElloURIBotMemory, BotID: segs[0], Topic: topic}, nil
}

func parseElloProjectURI(segs []string, fragment string) (*ElloURI, error) {
	if len(segs) < 3 {
		return nil, fmt.Errorf("%w: project URI requires project_id, subcollection, and path", ErrInvalidElloURI)
	}
	if err := validateElloID(segs[0]); err != nil {
		return nil, err
	}
	rel, err := validateElloRelSegments(segs[2:])
	if err != nil {
		return nil, err
	}
	switch segs[1] {
	case "memory":
		if fragment != "" {
			return nil, fmt.Errorf("%w: project memory URI forbids fragment", ErrInvalidElloURI)
		}
		return &ElloURI{Kind: ElloURIProjectMemory, ProjectID: segs[0], Topic: rel}, nil
	case "files":
		start, end, lErr := parseLineRangeFragment(fragment)
		if lErr != nil {
			return nil, lErr
		}
		return &ElloURI{Kind: ElloURIProjectFile, ProjectID: segs[0], Path: rel, StartLine: start, EndLine: end}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported project subcollection %q", ErrInvalidElloURI, segs[1])
	}
}

func parseLineRangeFragment(fragment string) (int, int, error) {
	if fragment == "" {
		return 0, 0, nil
	}
	parts := strings.Split(fragment, "-")
	if len(parts) > 2 {
		return 0, 0, fmt.Errorf("%w: malformed line range #%s", ErrInvalidElloURI, fragment)
	}
	start, err := parseLineToken(parts[0])
	if err != nil {
		return 0, 0, err
	}
	if len(parts) == 1 {
		return start, 0, nil
	}
	end, err := parseLineToken(parts[1])
	if err != nil {
		return 0, 0, err
	}
	if end < start {
		return 0, 0, fmt.Errorf("%w: end_line %d < start_line %d", ErrInvalidElloURI, end, start)
	}
	return start, end, nil
}

func parseLineToken(tok string) (int, error) {
	if !strings.HasPrefix(tok, "L") || len(tok) < 2 {
		return 0, fmt.Errorf("%w: invalid line token %q", ErrInvalidElloURI, tok)
	}
	n, err := strconv.Atoi(tok[1:])
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%w: invalid line number %q", ErrInvalidElloURI, tok)
	}
	return n, nil
}

func checkRawURISyntax(raw string, sentinel error) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%w: empty URI", sentinel)
	}
	if strings.ContainsRune(raw, '\x00') || hasControlChar(raw) {
		return fmt.Errorf("%w: control or NUL byte is forbidden", sentinel)
	}
	return nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasWhitespace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' {
			return true
		}
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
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
