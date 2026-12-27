package pairing

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/netguard"
)

// ParsedURI holds the validated fields decoded from ello://pair?v=1&....
type ParsedURI struct {
	Version       string
	Endpoint      string
	Code          string
	Fingerprint   string
	Role          string
	ExpiresUnix   int64
	TransportHint string
}

// FormatURI builds a canonical ello://pair?v=1&e=...&c=...&fp=...&r=<u|n|p>&x=<unix>[&m=r] URI.
func FormatURI(endpoint, code, fingerprint, role string, expiresUnix int64, transportHint string) (string, error) {
	trimmedEndpoint := strings.TrimSpace(endpoint)
	if trimmedEndpoint == "" {
		return "", errors.New("endpoint must not be empty")
	}
	if !IsValidCode(code) {
		return "", errors.New("code must be a valid 128-bit urlsafe pairing code")
	}
	if len(fingerprint) != 11 {
		return "", errors.New("fingerprint must be an 11-char urlsafe base64 string")
	}
	if rawFP, ok := B64URLDecodeNoPad(fingerprint); !ok || len(rawFP) != 8 {
		return "", errors.New("fingerprint must decode to 8 bytes")
	}
	var roleShort string
	switch role {
	case "ui_client":
		roleShort = "u"
	case "execution_node":
		roleShort = "n"
	case "paired_server":
		roleShort = "p"
	default:
		return "", fmt.Errorf("unsupported pairing role %q", role)
	}
	if transportHint == "" {
		transportHint = "direct"
	}
	if !IsValidTransportHint(transportHint) {
		return "", fmt.Errorf("unsupported transport hint %q", transportHint)
	}

	var b strings.Builder
	b.WriteString(URIScheme)
	b.WriteString("://")
	b.WriteString(URIHost)
	b.WriteString("?v=")
	b.WriteString(URIVersion)
	b.WriteString("&e=")
	b.WriteString(B64URLEncodeNoPad([]byte(trimmedEndpoint)))
	b.WriteString("&c=")
	b.WriteString(code)
	b.WriteString("&fp=")
	b.WriteString(fingerprint)
	b.WriteString("&r=")
	b.WriteString(roleShort)
	b.WriteString("&x=")
	b.WriteString(strconv.FormatInt(expiresUnix, 10))
	if transportHint == "relay" {
		b.WriteString("&m=r")
	}
	return b.String(), nil
}

// ParseURI strictly parses and validates an ello://pair?v=1&... URI,
// rejecting authority smuggling (userinfo/port/fragment), duplicate query keys,
// malleable base64url, endpoint URL smuggling, and public cleartext HTTP.
func ParseURI(rawURI string) (*ParsedURI, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil {
		return nil, fmt.Errorf("invalid pairing URI: %w", err)
	}
	if parsed.Scheme != URIScheme || parsed.Host != URIHost || parsed.User != nil || parsed.Fragment != "" {
		return nil, errors.New("invalid pairing URI scheme or host")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, errors.New("invalid pairing URI path")
	}
	params, err := parseStrictUniqueQuery(parsed.RawQuery)
	if err != nil {
		return nil, err
	}
	if params["v"] != URIVersion {
		return nil, fmt.Errorf("unsupported pairing URI version: %q", params["v"])
	}
	endpoint, err := decodeAndValidateEndpoint(params["e"])
	if err != nil {
		return nil, err
	}
	code := params["c"]
	if !IsValidCode(code) {
		return nil, errors.New("invalid pairing code in pairing URI")
	}
	fp := params["fp"]
	if rawFP, ok := B64URLDecodeNoPad(fp); len(fp) != 11 || !ok || len(rawFP) != 8 {
		return nil, errors.New("invalid server fingerprint in pairing URI")
	}
	role, err := parseRoleCode(params["r"])
	if err != nil {
		return nil, err
	}
	expiresUnix, err := parseExpiration(params["x"])
	if err != nil {
		return nil, err
	}
	hint, err := parseTransportHint(params)
	if err != nil {
		return nil, err
	}
	return &ParsedURI{
		Version:       URIVersion,
		Endpoint:      endpoint,
		Code:          code,
		Fingerprint:   fp,
		Role:          role,
		ExpiresUnix:   expiresUnix,
		TransportHint: hint,
	}, nil
}

func parseRoleCode(raw string) (string, error) {
	switch raw {
	case "u":
		return "ui_client", nil
	case "n":
		return "execution_node", nil
	case "p":
		return "paired_server", nil
	default:
		return "", fmt.Errorf("invalid role code in pairing URI: %q", raw)
	}
}

func parseExpiration(rawExp string) (int64, error) {
	if rawExp == "" {
		return 0, errors.New("missing expiration timestamp in pairing URI")
	}
	expiresUnix, err := strconv.ParseInt(rawExp, 10, 64)
	if err != nil || expiresUnix < 0 {
		return 0, errors.New("invalid expiration timestamp in pairing URI")
	}
	return expiresUnix, nil
}

func parseTransportHint(params map[string]string) (string, error) {
	rawMode, exists := params["m"]
	if !exists {
		return "direct", nil
	}
	switch rawMode {
	case "d":
		return "direct", nil
	case "r":
		return "relay", nil
	default:
		return "", fmt.Errorf("invalid transport mode in pairing URI: %q", rawMode)
	}
}

func parseStrictUniqueQuery(rawQuery string) (map[string]string, error) {
	params := make(map[string]string, 8)
	if rawQuery == "" {
		return params, nil
	}
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" {
			continue
		}
		rawK, rawV, _ := strings.Cut(pair, "=")
		k, err := url.QueryUnescape(rawK)
		if err != nil {
			return nil, fmt.Errorf("invalid query key: %w", err)
		}
		v, err := url.QueryUnescape(rawV)
		if err != nil {
			return nil, fmt.Errorf("invalid query value: %w", err)
		}
		if _, dup := params[k]; dup {
			return nil, fmt.Errorf("duplicate query parameter %q in pairing URI", k)
		}
		params[k] = v
	}
	return params, nil
}

func decodeAndValidateEndpoint(encoded string) (string, error) {
	raw, ok := B64URLDecodeNoPad(encoded)
	if !ok || !utf8.Valid(raw) {
		return "", errors.New("invalid base64url endpoint in pairing URI")
	}
	endpoint := strings.TrimSpace(string(raw))
	if endpoint == "" {
		return "", errors.New("empty endpoint in pairing URI")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid endpoint URL in pairing URI")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("endpoint URL must not contain a non-root path")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported endpoint scheme %q", u.Scheme)
	}
	if scheme == "http" && !isAllowedCleartextHost(u.Hostname()) {
		return "", errors.New("public cleartext HTTP endpoint is not allowed")
	}
	return endpoint, nil
}

func isAllowedCleartextHost(host string) bool {
	lower := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if lower == "" {
		return false
	}
	if lower == "localhost" || strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".ts.net") {
		return true
	}
	addr, ok := netguard.NormalizeIP(lower)
	if !ok {
		return false
	}
	return netguard.IsLoopback(addr) || netguard.IsLAN(addr) || netguard.IsTailscale(addr)
}

// NormalizeEndpoint normalizes a configured pairing address or listen
// host/port into a clean endpoint URL without a trailing slash.
func NormalizeEndpoint(pairingAddress, fallbackHost string, fallbackPort int) string {
	raw := strings.TrimRight(strings.TrimSpace(pairingAddress), "/")
	if raw != "" {
		if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") ||
			strings.HasPrefix(raw, "ws://") || strings.HasPrefix(raw, "wss://") {
			return raw
		}
		if addr, err := netip.ParseAddr(raw); err == nil {
			if addr.Is6() {
				return fmt.Sprintf("http://[%s]:%d", raw, fallbackPort)
			}
			return fmt.Sprintf("http://%s:%d", raw, fallbackPort)
		}
		if _, _, err := net.SplitHostPort(raw); err == nil {
			return "http://" + raw
		}
		return fmt.Sprintf("http://%s:%d", raw, fallbackPort)
	}

	host := strings.TrimSpace(fallbackHost)
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is6() {
		return fmt.Sprintf("http://[%s]:%d", host, fallbackPort)
	}
	return fmt.Sprintf("http://%s:%d", host, fallbackPort)
}
