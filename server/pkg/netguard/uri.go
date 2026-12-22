package netguard

import (
	"errors"
	"fmt"
	"net/url"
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

// SanitizeURLForLog strips embedded userinfo, query parameters, and fragments
// from rawURL so outbound URL rejection warnings never log credentials.
// Malformed URLs or strings without a scheme and host are replaced with
// "<invalid-url>" rather than echoing raw untrusted input.
func SanitizeURLForLog(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<invalid-url>"
	}
	clean := &url.URL{
		Scheme: strings.ToLower(u.Scheme),
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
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

// Active ello:// URI namespaces.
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
// percent-decoding and strict segment traversal defense.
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
