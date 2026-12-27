package peer

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"
)

const (
	peerTokenPrefix  = "ept_"
	peerCipherPrefix = "enc1:"
)

var (
	markdownImageRe = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	markdownLinkRe  = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	markdownRefRe   = regexp.MustCompile(`\[([^\]]+)\]\[[^\]]*\]`)
	htmlTagRe       = regexp.MustCompile(`<[^>]*>`)
	rawURLRe        = regexp.MustCompile(`(?i)\b(?:https?|ftp|file)://[^\s<>'"()]+`)
	dangerSchemeRe  = regexp.MustCompile(`(?i)\b(?:javascript|vbscript|data)\s*:`)
	htmlNumEntityRe = regexp.MustCompile(`(?i)&#(?:x[0-9a-f]+|[0-9]+);?`)
)

// TokenCipher encrypts and decrypts outbound peer tunnel credentials using
// AES-256-GCM keyed by the 32-byte server master key.
type TokenCipher struct {
	aead cipher.AEAD
}

// NewTokenCipher constructs an AES-256-GCM cipher from a 32-byte master key.
// If key is empty in isolated unit tests, an ephemeral random 32-byte key is generated.
func NewTokenCipher(key []byte) (*TokenCipher, error) {
	effective := key
	if len(effective) == 0 {
		effective = make([]byte, 32)
		if _, err := rand.Read(effective); err != nil {
			return nil, fmt.Errorf("generate ephemeral peer master key: %w", err)
		}
	}
	if len(effective) != 32 {
		return nil, fmt.Errorf("peer master key must be 32 bytes, got %d", len(effective))
	}
	block, err := aes.NewCipher(effective)
	if err != nil {
		return nil, fmt.Errorf("init peer aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init peer gcm cipher: %w", err)
	}
	return &TokenCipher{aead: aead}, nil
}

// Encrypt seals plaintext using a fresh random GCM nonce and returns an
// encoded ciphertext string safe for SQLite TEXT persistence.
func (c *TokenCipher) Encrypt(plaintext string) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("peer token cipher is not initialized")
	}
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate gcm nonce: %w", err)
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), []byte("ello_peer_outbound_token"))
	return peerCipherPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Decrypt opens an encoded ciphertext produced by Encrypt.
func (c *TokenCipher) Decrypt(encoded string) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("peer token cipher is not initialized")
	}
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return "", errors.New("empty outbound peer token ciphertext")
	}
	if !strings.HasPrefix(trimmed, peerCipherPrefix) {
		return "", errors.New("unrecognized peer token ciphertext prefix")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(trimmed, peerCipherPrefix))
	if err != nil {
		return "", fmt.Errorf("decode peer token ciphertext: %w", err)
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("truncated peer token ciphertext")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], []byte("ello_peer_outbound_token"))
	if err != nil {
		return "", fmt.Errorf("decrypt peer token: %w", err)
	}
	return string(plain), nil
}

// GeneratePeerToken generates a cryptographically random 256-bit directional
// peer tunnel credential prefixed with "ept_".
func GeneratePeerToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate peer token: %w", err)
	}
	return peerTokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// GenerateChallenge128 generates a canonical 128-bit (22-char) unpadded
// base64url challenge nonce compatible with pkg/pairing.IsValidChallenge.
func GenerateChallenge128() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate challenge: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// ComputePeerTokenHash returns the lowercase SHA-256 hex digest of token.
func ComputePeerTokenHash(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

// VerifyPeerTokenHash compares a candidate token's SHA-256 digest against
// expectedHex in constant time.
func VerifyPeerTokenHash(candidateToken, expectedHex string) bool {
	trimmedExpected := strings.TrimSpace(expectedHex)
	if strings.TrimSpace(candidateToken) == "" || trimmedExpected == "" {
		return false
	}
	got := ComputePeerTokenHash(candidateToken)
	if len(got) != len(trimmedExpected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(trimmedExpected)) == 1
}

// ComputePayloadHash returns the lowercase SHA-256 hex digest of raw bytes.
func ComputePayloadHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// SanitizePeerPlainText neutralizes untrusted remote text before rendering in
// local inbox_items ("peer_ask") titles or summaries by iteratively stripping
// HTML entities/tags, Markdown links/images, dangerous URI schemes, and
// invisible/control characters to a bounded fixed point so nested payloads
// (such as <scr<script>ipt> or javas&#x09;cript:) can never reassemble after
// a single pass.
func SanitizePeerPlainText(raw string, maxRunes int, singleLine bool) string {
	if raw == "" {
		return ""
	}
	s := raw
	for range 8 {
		next := stripControlAndFormatRunes(s, singleLine)
		next = html.UnescapeString(next)
		next = htmlNumEntityRe.ReplaceAllString(next, "")
		next = stripControlAndFormatRunes(next, singleLine)
		next = markdownImageRe.ReplaceAllString(next, "$1")
		next = markdownLinkRe.ReplaceAllString(next, "$1")
		next = markdownRefRe.ReplaceAllString(next, "$1")
		next = htmlTagRe.ReplaceAllString(next, "")
		next = rawURLRe.ReplaceAllString(next, "[link stripped]")
		next = dangerSchemeRe.ReplaceAllString(next, "")
		if next == s {
			break
		}
		s = next
	}

	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if r == '\n' || r == '\r' {
			if singleLine {
				if !lastSpace && b.Len() > 0 {
					b.WriteByte(' ')
					lastSpace = true
				}
				continue
			}
			if r == '\n' {
				b.WriteByte('\n')
				lastSpace = false
			}
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	cleaned := strings.TrimSpace(b.String())
	if maxRunes > 0 {
		runes := []rune(cleaned)
		if len(runes) > maxRunes {
			cleaned = strings.TrimSpace(string(runes[:maxRunes])) + "..."
		}
	}
	return cleaned
}

func stripControlAndFormatRunes(s string, singleLine bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' {
			if !singleLine {
				b.WriteByte('\n')
			} else {
				b.WriteByte(' ')
			}
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
