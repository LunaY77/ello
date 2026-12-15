// Package auth implements Ello's Ed25519 server identity, one-time pairing
// protocol (ello://pair?v=1), revocable device tokens with anti-resurrection
// cache invalidation, one-time stream tickets, and the M1-A control-plane
// services (devices, pairing, settings, events, health, bootstrap).
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// IDPrefixServer prefixes persistent Ed25519 main-brain server IDs.
	IDPrefixServer = "srv_"
	// IDPrefixPairingSession prefixes one-time pairing session IDs.
	IDPrefixPairingSession = "pair_"
	// DeviceTokenPrefix prefixes revocable device Bearer tokens.
	DeviceTokenPrefix = "ello_dev_"
	// PairingExchangeSignPrefix is the domain separator for Ed25519 challenge signatures.
	PairingExchangeSignPrefix = "pairing_exchange_v1"
	// PairingURIScheme is the custom URI scheme for QR/deep-link pairing.
	PairingURIScheme = "ello"
	// PairingURIHost is the authority host in ello://pair?v=1&... URIs.
	PairingURIHost = "pair"
	// PairingURIVersion is the supported pairing protocol URI version.
	PairingURIVersion = "1"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// DefaultRoleScopes maps canonical roles to their immutable default scope lists.
func DefaultRoleScopes(role string) []string {
	switch role {
	case "local_admin":
		return []string{"*"}
	case "ui_client":
		return []string{"api:read", "api:write"}
	case "execution_node":
		return []string{"host:bridge", "host:artifact_upload"}
	default:
		return nil
	}
}

// IsValidDeviceRole reports whether role is a valid pairable device role.
func IsValidDeviceRole(role string) bool {
	return role == "ui_client" || role == "execution_node"
}

// IsValidDevicePlatform reports whether platform matches the OpenAPI DevicePlatform enum.
func IsValidDevicePlatform(platform string) bool {
	switch platform {
	case "macos", "windows", "linux", "android", "web":
		return true
	default:
		return false
	}
}

// IsValidTransportHint reports whether hint is "direct" or "relay".
func IsValidTransportHint(hint string) bool {
	return hint == "direct" || hint == "relay"
}

// IsValidStreamChannel reports whether channel is a supported SSE/WS stream channel.
func IsValidStreamChannel(channel string) bool {
	switch channel {
	case "events", "session", "terminal", "host_bridge":
		return true
	default:
		return false
	}
}

// GenerateID generates a prefixed Crockford Base32 ULID matching legacy models/enums.py.
func GenerateID(prefix string) string {
	return GenerateIDAt(prefix, time.Now().UTC())
}

// GenerateIDAt generates a prefixed Crockford Base32 ULID using a supplied clock.
func GenerateIDAt(prefix string, now time.Time) string {
	tsMS := uint64(now.UnixMilli()) & ((1 << 48) - 1)
	var randBytes [10]byte
	_, _ = rand.Read(randBytes[:])
	randInt := new(big.Int).SetBytes(randBytes[:])

	var b strings.Builder
	b.Grow(len(prefix) + 26)
	b.WriteString(prefix)
	b.WriteString(encodeCrockfordUint64(tsMS, 10))
	b.WriteString(encodeCrockfordBigInt(randInt, 16))
	return b.String()
}

func encodeCrockfordUint64(val uint64, length int) string {
	buf := make([]byte, length)
	for i := length - 1; i >= 0; i-- {
		buf[i] = crockfordAlphabet[val&0x1f]
		val >>= 5
	}
	return string(buf)
}

func encodeCrockfordBigInt(val *big.Int, length int) string {
	buf := make([]byte, length)
	mask := big.NewInt(0x1f)
	tmp := new(big.Int).Set(val)
	rem := new(big.Int)
	for i := length - 1; i >= 0; i-- {
		rem.And(tmp, mask)
		buf[i] = crockfordAlphabet[rem.Int64()]
		tmp.Rsh(tmp, 5)
	}
	return string(buf)
}

// B64URLEncodeNoPad encodes bytes into canonical unpadded URL-safe Base64.
func B64URLEncodeNoPad(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

// B64URLDecodeNoPad strictly decodes unpadded URL-safe Base64 and rejects
// non-canonical trailing padding bits (anti-malleability).
func B64URLDecodeNoPad(value string) ([]byte, bool) {
	if value == "" || !isURLSafeBase64Chars(value) {
		return nil, false
	}
	if len(value)%4 == 1 {
		return nil, false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, false
	}
	if B64URLEncodeNoPad(decoded) != value {
		return nil, false
	}
	return decoded, true
}

func isURLSafeBase64Chars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func isValidULID(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		valid := (c >= '0' && c <= '9') ||
			(c >= 'A' && c <= 'H') ||
			(c >= 'J' && c <= 'K') ||
			(c >= 'M' && c <= 'N') ||
			(c >= 'P' && c <= 'T') ||
			(c >= 'V' && c <= 'Z')
		if !valid {
			return false
		}
	}
	return true
}

// ComputePublicKeyFingerprint returns the canonical 11-char unpadded base64url
// encoding of SHA-256(rawPublicKey)[:8], matching legacy Python and Android PR #164.
func ComputePublicKeyFingerprint(rawPublicKey []byte) (string, error) {
	if len(rawPublicKey) != 32 {
		return "", errors.New("ed25519 raw public key must be exactly 32 bytes")
	}
	sum := sha256.Sum256(rawPublicKey)
	return B64URLEncodeNoPad(sum[:8]), nil
}

// IsValidChallenge reports whether challenge is a canonical 128-bit (22-char)
// unpadded base64url string.
func IsValidChallenge(challenge string) bool {
	if len(challenge) != 22 {
		return false
	}
	raw, ok := B64URLDecodeNoPad(challenge)
	return ok && len(raw) == 16
}

// IsValidPairingCode reports whether code is a canonical 128-bit (22-char)
// unpadded base64url pairing secret.
func IsValidPairingCode(code string) bool {
	if len(code) != 22 {
		return false
	}
	raw, ok := B64URLDecodeNoPad(code)
	return ok && len(raw) == 16
}

// ComputeCodeHash returns the lowercase hex SHA-256 digest of a pairing code.
func ComputeCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// ComputeTokenHash computes the HMAC-SHA256 hex digest of rawSecret keyed by
// the server's persistent 32-byte serverPepper.
func ComputeTokenHash(serverPepper []byte, rawSecret string) string {
	mac := hmac.New(sha256.New, serverPepper)
	_, _ = mac.Write([]byte(rawSecret))
	return hex.EncodeToString(mac.Sum(nil))
}

// BuildDeviceToken formats a revocable device token:
// ello_dev_<26-char-ULID>.<43-char-urlsafe-secret>.
func BuildDeviceToken(deviceID, rawSecret string) (string, error) {
	if !strings.HasPrefix(deviceID, constants.PrefixDevice) {
		return "", fmt.Errorf("device_id must start with %q", constants.PrefixDevice)
	}
	ulidPart := strings.TrimPrefix(deviceID, constants.PrefixDevice)
	if !isValidULID(ulidPart) {
		return "", errors.New("device_id must contain a valid 26-char ULID suffix")
	}
	if len(rawSecret) != 43 || !isURLSafeBase64Chars(rawSecret) {
		return "", errors.New("raw_secret must be a 43-char urlsafe secret")
	}
	return DeviceTokenPrefix + ulidPart + "." + rawSecret, nil
}

// ParseDeviceToken parses ello_dev_<ulid>.<43char_secret> into (deviceID, rawSecret).
func ParseDeviceToken(rawToken string) (deviceID string, rawSecret string, ok bool) {
	if !strings.HasPrefix(rawToken, DeviceTokenPrefix) {
		return "", "", false
	}
	body := strings.TrimPrefix(rawToken, DeviceTokenPrefix)
	ulidPart, secretPart, found := strings.Cut(body, ".")
	if !found || strings.Contains(secretPart, ".") {
		return "", "", false
	}
	if !isValidULID(ulidPart) {
		return "", "", false
	}
	if len(secretPart) != 43 || !isURLSafeBase64Chars(secretPart) {
		return "", "", false
	}
	return constants.PrefixDevice + ulidPart, secretPart, true
}

// ExtractTokenPrefix extracts the non-sensitive 8-char diagnostic prefix from deviceID.
func ExtractTokenPrefix(deviceID string) string {
	ulidPart := strings.TrimPrefix(deviceID, constants.PrefixDevice)
	if len(ulidPart) <= 8 {
		return ulidPart
	}
	return ulidPart[:8]
}

// FormatCodePreview generates a masked display preview without revealing the full code.
func FormatCodePreview(code string) string {
	if len(code) <= 8 {
		if len(code) <= 2 {
			return code + "..."
		}
		return code[:2] + "..."
	}
	return code[:4] + "..." + code[len(code)-4:]
}

// BuildPairingExchangeMessage builds the exact byte payload signed by the
// server's Ed25519 private key during POST /v1/pairing/exchange:
// pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>.
func BuildPairingExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex string) []byte {
	return []byte(PairingExchangeSignPrefix + "|" + challenge + "|" + serverID + "|" + deviceID + "|" + codeSHA256Hex)
}

// ParsedPairingURI holds the validated fields decoded from ello://pair?v=1&....
type ParsedPairingURI struct {
	Version       string
	Endpoint      string
	Code          string
	Fingerprint   string
	Role          string
	ExpiresUnix   int64
	TransportHint string
}

// FormatPairingURI builds a canonical ello://pair?v=1&e=...&c=...&fp=...&r=<u|n>&x=<unix>[&m=r] URI.
func FormatPairingURI(endpoint, code, fingerprint, role string, expiresUnix int64, transportHint string) (string, error) {
	trimmedEndpoint := strings.TrimSpace(endpoint)
	if trimmedEndpoint == "" {
		return "", errors.New("endpoint must not be empty")
	}
	if !IsValidPairingCode(code) {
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
	default:
		return "", fmt.Errorf("unsupported pairing role %q", role)
	}
	if transportHint == "" {
		transportHint = "direct"
	}
	if !IsValidTransportHint(transportHint) {
		return "", fmt.Errorf("unsupported transport hint %q", transportHint)
	}

	encodedEndpoint := B64URLEncodeNoPad([]byte(trimmedEndpoint))
	var b strings.Builder
	b.WriteString(PairingURIScheme)
	b.WriteString("://")
	b.WriteString(PairingURIHost)
	b.WriteString("?v=")
	b.WriteString(PairingURIVersion)
	b.WriteString("&e=")
	b.WriteString(encodedEndpoint)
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

// ParsePairingURI strictly parses and validates an ello://pair?v=1&... URI,
// rejecting authority smuggling (userinfo/port/fragment), duplicate query keys,
// malleable base64url, endpoint URL smuggling, and public cleartext HTTP.
func ParsePairingURI(rawURI string) (*ParsedPairingURI, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil {
		return nil, fmt.Errorf("invalid pairing URI: %w", err)
	}
	if parsed.Scheme != PairingURIScheme || parsed.Host != PairingURIHost || parsed.User != nil || parsed.Fragment != "" {
		return nil, errors.New("invalid pairing URI scheme or host")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, errors.New("invalid pairing URI path")
	}
	params, err := parseStrictUniqueQuery(parsed.RawQuery)
	if err != nil {
		return nil, err
	}
	if params["v"] != PairingURIVersion {
		return nil, fmt.Errorf("unsupported pairing URI version: %q", params["v"])
	}
	endpoint, err := decodeAndValidatePairingEndpoint(params["e"])
	if err != nil {
		return nil, err
	}
	code := params["c"]
	if !IsValidPairingCode(code) {
		return nil, errors.New("invalid pairing code in pairing URI")
	}
	fp := params["fp"]
	if len(fp) != 11 {
		return nil, errors.New("invalid server fingerprint in pairing URI")
	}
	if rawFP, ok := B64URLDecodeNoPad(fp); !ok || len(rawFP) != 8 {
		return nil, errors.New("invalid server fingerprint in pairing URI")
	}
	var role string
	switch params["r"] {
	case "u":
		role = "ui_client"
	case "n":
		role = "execution_node"
	default:
		return nil, fmt.Errorf("invalid role code in pairing URI: %q", params["r"])
	}
	rawExp := params["x"]
	if rawExp == "" {
		return nil, errors.New("missing expiration timestamp in pairing URI")
	}
	expiresUnix, err := strconv.ParseInt(rawExp, 10, 64)
	if err != nil || expiresUnix < 0 {
		return nil, errors.New("invalid expiration timestamp in pairing URI")
	}
	hint := "direct"
	if rawMode, exists := params["m"]; exists {
		switch rawMode {
		case "d":
			hint = "direct"
		case "r":
			hint = "relay"
		default:
			return nil, fmt.Errorf("invalid transport mode in pairing URI: %q", rawMode)
		}
	}
	return &ParsedPairingURI{
		Version:       PairingURIVersion,
		Endpoint:      endpoint,
		Code:          code,
		Fingerprint:   fp,
		Role:          role,
		ExpiresUnix:   expiresUnix,
		TransportHint: hint,
	}, nil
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

func decodeAndValidatePairingEndpoint(encoded string) (string, error) {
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

var (
	pairingTSv4 = netip.MustParsePrefix("100.64.0.0/10")
	pairingTSv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

func isAllowedCleartextHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "" {
		return false
	}
	if lower == "localhost" || strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".ts.net") {
		// Reject deceptive suffixes like evil.ts.net.attacker.com automatically via HasSuffix.
		return true
	}
	if addr, err := netip.ParseAddr(lower); err == nil {
		u := addr.Unmap()
		if u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() {
			return true
		}
		if u.Is4() && pairingTSv4.Contains(u) {
			return true
		}
		if u.Is6() && pairingTSv6.Contains(u) {
			return true
		}
		return false
	}
	return false
}

// ValidateDeviceName trims and validates a device display name, rejecting
// blank strings, overly long names (>128 runes), and any control characters.
func ValidateDeviceName(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", errno.ValidationError.WithMessage("Device name must not be blank.")
	}
	if utf8.RuneCountInString(cleaned) > 128 {
		return "", errno.ValidationError.WithMessage("Device name must be at most 128 characters.")
	}
	for _, r := range cleaned {
		if unicode.IsControl(r) {
			return "", errno.ValidationError.WithMessage("Device name must not contain control characters.")
		}
	}
	return cleaned, nil
}

// NormalizePairingEndpoint normalizes a configured pairing address or listen
// host/port into a clean endpoint URL without a trailing slash.
func NormalizePairingEndpoint(pairingAddress, fallbackHost string, fallbackPort int) string {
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

// FormatUTCISO formats t as millisecond-precision UTC RFC3339 ("2026-12-15T00:00:00.000Z").
func FormatUTCISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ParseUTCISO parses an RFC3339 / RFC3339Nano timestamp into UTC time.
func ParseUTCISO(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}
