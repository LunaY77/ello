// Package page centralizes pagination limit clamping, keyset cursor
// encoding/decoding, and offset cursor parsing shared across Ello service
// domains.
package page

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ClampLimit bounds raw into [1, maxVal], falling back to defaultVal when
// raw <= 0.
func ClampLimit(raw, defaultVal, maxVal int) int {
	if raw <= 0 {
		return defaultVal
	}
	if raw > maxVal {
		return maxVal
	}
	return raw
}

// EncodeCursor encodes one or more non-empty cursor segments joined by '|'
// using standard URL-safe base64.
func EncodeCursor(parts ...string) string {
	return base64.URLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

// DecodeCursor decodes a URL-safe base64 cursor expecting exactly expectedParts
// non-empty '|'-delimited segments. An empty cursor returns (nil, nil).
func DecodeCursor(cursor string, expectedParts int) ([]string, error) {
	if cursor == "" {
		return nil, nil
	}
	raw, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errno.InvalidRequest.WithMessage("Invalid pagination cursor.")
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != expectedParts {
		return nil, errno.InvalidRequest.WithMessage("Invalid pagination cursor.")
	}
	for _, p := range parts {
		if p == "" {
			return nil, errno.InvalidRequest.WithMessage("Invalid pagination cursor.")
		}
	}
	return parts, nil
}

// EncodePairCursor encodes a 2-part (timestamp, id) keyset cursor using
// URL-safe base64.
func EncodePairCursor(first, second string) string {
	return EncodeCursor(first, second)
}

// DecodePairCursor decodes a 2-part (timestamp, id) keyset cursor. When cursor
// is empty, present is false and err is nil.
func DecodePairCursor(cursor string) (first, second string, present bool, err error) {
	if cursor == "" {
		return "", "", false, nil
	}
	parts, err := DecodeCursor(cursor, 2)
	if err != nil {
		return "", "", false, err
	}
	return parts[0], parts[1], true, nil
}

// ParseOffsetCursor parses a non-negative integer offset cursor, returning 0
// when cursor is empty or whitespace-only.
func ParseOffsetCursor(cursor string) (int, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(trimmed)
	if err != nil || offset < 0 {
		return 0, errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid pagination cursor: %q.", cursor))
	}
	return offset, nil
}
