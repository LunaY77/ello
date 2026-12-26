package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/pairing"
)

const (
	// IDPrefixServer prefixes persistent Ed25519 main-brain server IDs.
	IDPrefixServer = "srv_"
	// IDPrefixPairingSession prefixes one-time pairing session IDs.
	IDPrefixPairingSession = "pair_"
	// DeviceTokenPrefix prefixes revocable device Bearer tokens.
	DeviceTokenPrefix = "ello_dev_"
	// PairingExchangeSignPrefix is the domain separator for Ed25519 challenge signatures.
	PairingExchangeSignPrefix = pairing.ExchangeSignPrefix
	// PairingURIScheme is the custom URI scheme for QR/deep-link pairing.
	PairingURIScheme = pairing.URIScheme
	// PairingURIHost is the authority host in ello://pair?v=1&... URIs.
	PairingURIHost = pairing.URIHost
	// PairingURIVersion is the supported pairing protocol URI version.
	PairingURIVersion = pairing.URIVersion
)

// RevocationNotifier disconnects active realtime channels (WebSocket with 4401
// and active Global SSE subscriptions) when a device is revoked.
type RevocationNotifier interface {
	KickDevice(deviceID string, closeCode int, reason string) int
	HasDeviceConnections(deviceID string) bool
}

// OnlineHostInfo summarizes an online execution node for GET /v1/devices.
type OnlineHostInfo struct {
	HostID       string
	DeviceID     string
	Capabilities []string
}

// OnlineHostProvider exposes live execution host summaries for device listing
// and control-plane health checks.
type OnlineHostProvider interface {
	ListOnlineHosts() []OnlineHostInfo
}

// GUISubscriberCounter reports the number of live Global SSE subscribers
// connected with client=gui so health endpoints can report desktop_online.
type GUISubscriberCounter interface {
	ActiveGUISubscriberCount() int
}

// ObservabilityStatusProvider exposes live tracer/exporter configuration for
// GET /v1/health and GET /v1/bootstrap.
type ObservabilityStatusProvider interface {
	ObservabilitySummary() *authmodel.BootstrapObservabilitySummary
}

// HarnessSummaryProvider exposes discovered harness summaries for
// GET /v1/bootstrap without coupling auth to harness internals.
type HarnessSummaryProvider interface {
	ListBootstrapHarnesses(ctx context.Context) ([]*authmodel.BootstrapHarnessSummary, error)
}

// SecretRegistrar is an optional narrow seam allowing ServerIdentityStore and
// DeviceAuthService to register high-entropy secrets with an external redactor.
type SecretRegistrar interface {
	RegisterSecret(secret string)
}

// ParsedPairingURI holds the validated fields decoded from ello://pair?v=1&....
type ParsedPairingURI = pairing.ParsedURI

// FormatPairingURI builds a canonical ello://pair?v=1&e=...&c=...&fp=...&r=<u|n>&x=<unix>[&m=r] URI.
func FormatPairingURI(endpoint, code, fingerprint, role string, expiresUnix int64, transportHint string) (string, error) {
	return pairing.FormatURI(endpoint, code, fingerprint, role, expiresUnix, transportHint)
}

// ParsePairingURI strictly parses and validates an ello://pair?v=1&... URI,
// rejecting authority smuggling (userinfo/port/fragment), duplicate query keys,
// malleable base64url, endpoint URL smuggling, and public cleartext HTTP.
func ParsePairingURI(rawURI string) (*ParsedPairingURI, error) {
	return pairing.ParseURI(rawURI)
}

// NormalizePairingEndpoint normalizes a configured pairing address or listen
// host/port into a clean endpoint URL without a trailing slash using pkg/netguard.
func NormalizePairingEndpoint(pairingAddress, fallbackHost string, fallbackPort int) string {
	return pairing.NormalizeEndpoint(pairingAddress, fallbackHost, fallbackPort)
}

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
	return pairing.IsValidTransportHint(hint)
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

// GenerateID generates a prefixed Crockford Base32 ULID using oklog/ulid/v2.
func GenerateID(prefix string) string {
	return GenerateIDAt(prefix, time.Now().UTC())
}

// GenerateIDAt generates a prefixed Crockford Base32 ULID using a supplied
// clock and panics only if prefix is invalid or CSPRNG entropy fails.
func GenerateIDAt(prefix string, now time.Time) string {
	id, err := GenerateIDAtChecked(prefix, now)
	if err != nil {
		panic(err)
	}
	return id
}

// GenerateIDAtChecked generates a cryptographically random prefixed ULID
// anchored to now, propagating any prefix validation or CSPRNG failure.
func GenerateIDAtChecked(prefix string, now time.Time) (string, error) {
	return constants.NewPrefixedIDAt(prefix, now)
}

// B64URLEncodeNoPad encodes bytes into canonical unpadded URL-safe Base64.
func B64URLEncodeNoPad(data []byte) string {
	return pairing.B64URLEncodeNoPad(data)
}

// B64URLDecodeNoPad strictly decodes unpadded URL-safe Base64 and rejects
// non-canonical trailing padding bits (anti-malleability).
func B64URLDecodeNoPad(value string) ([]byte, bool) {
	return pairing.B64URLDecodeNoPad(value)
}

func isValidULID(s string) bool {
	if len(s) != ulid.EncodedSize {
		return false
	}
	parsed, err := ulid.ParseStrict(s)
	return err == nil && parsed.String() == s
}

// ComputePublicKeyFingerprint returns the canonical 11-char unpadded base64url
// encoding of SHA-256(rawPublicKey)[:8].
func ComputePublicKeyFingerprint(rawPublicKey []byte) (string, error) {
	return pairing.ComputePublicKeyFingerprint(rawPublicKey)
}

// IsValidChallenge reports whether challenge is a canonical 128-bit (22-char)
// unpadded base64url string.
func IsValidChallenge(challenge string) bool {
	return pairing.IsValidChallenge(challenge)
}

// IsValidPairingCode reports whether code is a canonical 128-bit (22-char)
// unpadded base64url pairing secret.
func IsValidPairingCode(code string) bool {
	return pairing.IsValidCode(code)
}

// ComputeCodeHash returns the lowercase hex SHA-256 digest of a pairing code.
func ComputeCodeHash(code string) string {
	return pairing.ComputeCodeHash(code)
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
	if len(rawSecret) != 43 || !pairing.IsURLSafeBase64Chars(rawSecret) {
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
	if !found || strings.Contains(secretPart, ".") || !isValidULID(ulidPart) {
		return "", "", false
	}
	if len(secretPart) != 43 || !pairing.IsURLSafeBase64Chars(secretPart) {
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
	return pairing.FormatCodePreview(code)
}

// BuildPairingExchangeMessage builds the exact byte payload signed by the
// server's Ed25519 private key during POST /v1/pairing/exchange:
// pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>.
func BuildPairingExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex string) []byte {
	return pairing.BuildExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex)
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

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
