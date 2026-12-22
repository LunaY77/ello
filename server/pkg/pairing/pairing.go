package pairing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
)

const (
	// ExchangeSignPrefix is the domain separator for Ed25519 challenge signatures.
	ExchangeSignPrefix = "pairing_exchange_v1"
	// URIScheme is the custom URI scheme for QR/deep-link pairing.
	URIScheme = "ello"
	// URIHost is the authority host in ello://pair?v=1&... URIs.
	URIHost = "pair"
	// URIVersion is the supported pairing protocol URI version.
	URIVersion = "1"
)

// B64URLEncodeNoPad encodes bytes into canonical unpadded URL-safe Base64.
func B64URLEncodeNoPad(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

// B64URLDecodeNoPad strictly decodes unpadded URL-safe Base64 and rejects
// non-canonical trailing padding bits (anti-malleability).
func B64URLDecodeNoPad(value string) ([]byte, bool) {
	if value == "" || !IsURLSafeBase64Chars(value) || len(value)%4 == 1 {
		return nil, false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || B64URLEncodeNoPad(decoded) != value {
		return nil, false
	}
	return decoded, true
}

// IsURLSafeBase64Chars reports whether s contains only RFC 4648 URL-safe
// Base64 characters ('A'-'Z', 'a'-'z', '0'-'9', '-', '_').
func IsURLSafeBase64Chars(s string) bool {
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

// ComputePublicKeyFingerprint returns the canonical 11-char unpadded base64url
// encoding of SHA-256(rawPublicKey)[:8].
func ComputePublicKeyFingerprint(rawPublicKey []byte) (string, error) {
	if len(rawPublicKey) != ed25519.PublicKeySize {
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

// IsValidCode reports whether code is a canonical 128-bit (22-char) unpadded
// base64url pairing secret.
func IsValidCode(code string) bool {
	if len(code) != 22 {
		return false
	}
	raw, ok := B64URLDecodeNoPad(code)
	return ok && len(raw) == 16
}

// IsValidTransportHint reports whether hint is "direct" or "relay".
func IsValidTransportHint(hint string) bool {
	return hint == "direct" || hint == "relay"
}

// ComputeCodeHash returns the lowercase hex SHA-256 digest of a pairing code.
func ComputeCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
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

// BuildExchangeMessage builds the exact byte payload signed by the server's
// Ed25519 private key during pairing exchange:
// pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>.
func BuildExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex string) []byte {
	return []byte(ExchangeSignPrefix + "|" + challenge + "|" + serverID + "|" + deviceID + "|" + codeSHA256Hex)
}

// SignExchange signs the canonical pairing exchange payload with privateKey
// and returns an unpadded base64url Ed25519 signature.
func SignExchange(privateKey ed25519.PrivateKey, challenge, serverID, deviceID, codeSHA256Hex string) string {
	msg := BuildExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex)
	sig := ed25519.Sign(privateKey, msg)
	return B64URLEncodeNoPad(sig)
}

// VerifyExchangeSignature verifies both that SHA-256(serverPublicKey)[:8]
// equals expectedFingerprint and that challengeSignature is a valid Ed25519
// signature over pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>.
func VerifyExchangeSignature(
	serverPublicKey string,
	expectedFingerprint string,
	challenge string,
	serverID string,
	deviceID string,
	codeSHA256Hex string,
	challengeSignature string,
) bool {
	rawPub, okPub := B64URLDecodeNoPad(serverPublicKey)
	rawSig, okSig := B64URLDecodeNoPad(challengeSignature)
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return false
	}
	actualFP, err := ComputePublicKeyFingerprint(rawPub)
	if err != nil || actualFP != expectedFingerprint {
		return false
	}
	msg := BuildExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex)
	return ed25519.Verify(ed25519.PublicKey(rawPub), msg, rawSig)
}
