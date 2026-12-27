package constants

import (
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

var (
	// ErrInvalidIDPrefix indicates an empty or malformed entity ID prefix.
	ErrInvalidIDPrefix = errors.New("invalid entity id prefix")
	// ErrInvalidPrefixedID indicates an ID that does not match the expected
	// prefix or does not end with a strict canonical 26-character ULID.
	ErrInvalidPrefixedID = errors.New("invalid prefixed ulid")
)

var (
	ulidMu      sync.Mutex
	ulidEntropy = ulid.Monotonic(cryptorand.Reader, 0)
)

var knownIDPrefixes = []string{
	PrefixBot,
	PrefixBotFolder,
	PrefixProject,
	PrefixWorktree,
	PrefixSession,
	PrefixSessionNode,
	PrefixSessionRewind,
	PrefixRun,
	PrefixRunQueue,
	PrefixInboxItem,
	PrefixAutomation,
	PrefixAutomationRun,
	PrefixConnector,
	PrefixConnectorAudit,
	PrefixOutboxItem,
	PrefixCodeComment,
	PrefixMemoryTidyRun,
	PrefixBrowserProfile,
	PrefixBrowserTab,
	PrefixSwarm,
	PrefixSwarmTask,
	PrefixSwarmDispatch,
	PrefixOnceWait,
	PrefixEventWait,
	PrefixBotMessage,
	PrefixMailThread,
	PrefixWorkItem,
	PrefixWorkItemComment,
	PrefixWorkItemLink,
	PrefixGitHubSnapshot,
	PrefixDevice,
	PrefixPairingSession,
	PrefixPairedServer,
	PrefixPeerOutbox,
	PrefixPeerLink,
	PrefixPeerAllowance,
}

var knownIDPrefixSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(knownIDPrefixes))
	for _, p := range knownIDPrefixes {
		set[p] = struct{}{}
	}
	return set
}()

// AllIDPrefixes returns a copy of all canonical Ello entity ID prefixes.
func AllIDPrefixes() []string {
	out := make([]string, len(knownIDPrefixes))
	copy(out, knownIDPrefixes)
	return out
}

// IsKnownIDPrefix reports whether prefix is one of the canonical Ello entity
// ID prefixes.
func IsKnownIDPrefix(prefix string) bool {
	_, ok := knownIDPrefixSet[prefix]
	return ok
}

// NewPrefixedID generates a cryptographically random, lexicographically
// sortable prefixed ULID using the current UTC time.
func NewPrefixedID(prefix string) (string, error) {
	return NewPrefixedIDAt(prefix, time.Now().UTC())
}

// NewPrefixedIDAt generates a cryptographically random, monotonic prefixed
// ULID anchored to ts.
func NewPrefixedIDAt(prefix string, ts time.Time) (string, error) {
	if err := validatePrefix(prefix); err != nil {
		return "", err
	}
	ulidMu.Lock()
	id, err := ulid.New(ulid.Timestamp(ts.UTC()), ulidEntropy)
	ulidMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("generate ulid for prefix %q: %w", prefix, err)
	}
	return prefix + id.String(), nil
}

// MustNewPrefixedID generates a prefixed ULID and panics only if prefix is
// invalid or crypto/rand entropy generation fails.
func MustNewPrefixedID(prefix string) string {
	id, err := NewPrefixedID(prefix)
	if err != nil {
		panic(err)
	}
	return id
}

// ParsePrefixedID validates that id starts with prefix and ends with a strict,
// canonical uppercase Crockford Base32 ULID, returning the parsed ULID.
func ParsePrefixedID(id, prefix string) (ulid.ULID, error) {
	if err := validatePrefix(prefix); err != nil {
		return ulid.ULID{}, err
	}
	if !strings.HasPrefix(id, prefix) {
		return ulid.ULID{}, fmt.Errorf("%w: expected prefix %q", ErrInvalidPrefixedID, prefix)
	}
	raw := strings.TrimPrefix(id, prefix)
	if len(raw) != ulid.EncodedSize {
		return ulid.ULID{}, fmt.Errorf("%w: unexpected ulid length %d", ErrInvalidPrefixedID, len(raw))
	}
	parsed, err := ulid.ParseStrict(raw)
	if err != nil {
		return ulid.ULID{}, fmt.Errorf("%w: %w", ErrInvalidPrefixedID, err)
	}
	// Reject non-canonical encodings (for example lowercase characters accepted
	// by case-insensitive Crockford tables).
	if parsed.String() != raw {
		return ulid.ULID{}, fmt.Errorf("%w: ulid must use canonical uppercase encoding", ErrInvalidPrefixedID)
	}
	return parsed, nil
}

// ValidatePrefixedID verifies that id carries prefix and a canonical ULID suffix.
func ValidatePrefixedID(id, prefix string) error {
	_, err := ParsePrefixedID(id, prefix)
	return err
}

// IsValidPrefixedID reports whether id carries prefix and a canonical ULID suffix.
func IsValidPrefixedID(id, prefix string) bool {
	return ValidatePrefixedID(id, prefix) == nil
}

func validatePrefix(prefix string) error {
	if len(prefix) < 2 || !strings.HasSuffix(prefix, "_") {
		return fmt.Errorf("%w: %q must be non-empty and end with '_'", ErrInvalidIDPrefix, prefix)
	}
	for i := 0; i < len(prefix)-1; i++ {
		ch := prefix[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		if !isLower && !isDigit {
			return fmt.Errorf("%w: %q must use lowercase ascii letters or digits before '_'", ErrInvalidIDPrefix, prefix)
		}
	}
	return nil
}
