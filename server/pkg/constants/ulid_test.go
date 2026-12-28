package constants_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestPrefixedULIDGenerateAndValidateAllCanonicalPrefixes(t *testing.T) {
	prefixes := constants.AllIDPrefixes()
	if len(prefixes) != 36 {
		t.Fatalf("expected 36 canonical ID prefixes, got %d", len(prefixes))
	}
	if !constants.IsKnownIDPrefix(constants.PrefixConnectorAudit) {
		t.Fatalf("expected IsKnownIDPrefix(%q) == true", constants.PrefixConnectorAudit)
	}

	seen := make(map[string]struct{}, len(prefixes))
	for _, prefix := range prefixes {
		if !constants.IsKnownIDPrefix(prefix) {
			t.Fatalf("expected IsKnownIDPrefix(%q) == true", prefix)
		}
		if _, dup := seen[prefix]; dup {
			t.Fatalf("duplicate prefix %q in AllIDPrefixes", prefix)
		}
		seen[prefix] = struct{}{}

		id, err := constants.NewPrefixedID(prefix)
		if err != nil {
			t.Fatalf("NewPrefixedID(%q) failed: %v", prefix, err)
		}
		if err := constants.ValidatePrefixedID(id, prefix); err != nil {
			t.Fatalf("ValidatePrefixedID(%q, %q) failed: %v", id, prefix, err)
		}
		if !constants.IsValidPrefixedID(id, prefix) {
			t.Fatalf("expected IsValidPrefixedID(%q, %q) == true", id, prefix)
		}
	}
}

func TestPrefixedULIDMonotonicOrderingAndConcurrency(t *testing.T) {
	fixedTime := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	prev := ""
	for i := 0; i < 64; i++ {
		id, err := constants.NewPrefixedIDAt(constants.PrefixSessionNode, fixedTime)
		if err != nil {
			t.Fatalf("NewPrefixedIDAt iteration %d failed: %v", i, err)
		}
		if prev != "" && id <= prev {
			t.Fatalf("expected strictly monotonic ULIDs at same timestamp: prev=%q cur=%q", prev, id)
		}
		prev = id
	}

	const (
		goroutines = 16
		perWorker  = 32
	)
	ids := make(chan string, goroutines*perWorker)
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				ids <- constants.MustNewPrefixedID(constants.PrefixBot)
			}
		}()
	}
	wg.Wait()
	close(ids)

	uniq := make(map[string]struct{}, goroutines*perWorker)
	for id := range ids {
		if err := constants.ValidatePrefixedID(id, constants.PrefixBot); err != nil {
			t.Fatalf("invalid concurrent ID %q: %v", id, err)
		}
		if _, exists := uniq[id]; exists {
			t.Fatalf("duplicate concurrent ID generated: %q", id)
		}
		uniq[id] = struct{}{}
	}
}

func TestPrefixedULIDValidationRejectsMalformedInputs(t *testing.T) {
	validID := constants.MustNewPrefixedID(constants.PrefixDevice)
	lowerID := constants.PrefixDevice + strings.ToLower(strings.TrimPrefix(validID, constants.PrefixDevice))

	cases := []struct {
		name    string
		id      string
		prefix  string
		wantErr error
	}{
		{name: "wrong prefix", id: validID, prefix: constants.PrefixBot, wantErr: constants.ErrInvalidPrefixedID},
		{name: "lowercase ulid rejected", id: lowerID, prefix: constants.PrefixDevice, wantErr: constants.ErrInvalidPrefixedID},
		{name: "too short", id: constants.PrefixDevice + "01ARZ3NDEK", prefix: constants.PrefixDevice, wantErr: constants.ErrInvalidPrefixedID},
		{name: "ambiguous crockford char I", id: constants.PrefixDevice + "01ARZ3NDEKTSV4RRFFQ69G5FAI", prefix: constants.PrefixDevice, wantErr: constants.ErrInvalidPrefixedID},
		{name: "ambiguous crockford char L", id: constants.PrefixDevice + "01ARZ3NDEKTSV4RRFFQ69G5FAL", prefix: constants.PrefixDevice, wantErr: constants.ErrInvalidPrefixedID},
		{name: "ambiguous crockford char O", id: constants.PrefixDevice + "01ARZ3NDEKTSV4RRFFQ69G5FAO", prefix: constants.PrefixDevice, wantErr: constants.ErrInvalidPrefixedID},
		{name: "ambiguous crockford char U", id: constants.PrefixDevice + "01ARZ3NDEKTSV4RRFFQ69G5FAU", prefix: constants.PrefixDevice, wantErr: constants.ErrInvalidPrefixedID},
		{name: "empty prefix", id: validID, prefix: "", wantErr: constants.ErrInvalidIDPrefix},
		{name: "prefix missing underscore", id: "bot01ARZ3NDEKTSV4RRFFQ69G5FAV", prefix: "bot", wantErr: constants.ErrInvalidIDPrefix},
		{name: "uppercase prefix rejected", id: "BOT_01ARZ3NDEKTSV4RRFFQ69G5FAV", prefix: "BOT_", wantErr: constants.ErrInvalidIDPrefix},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := constants.ValidatePrefixedID(tc.id, tc.prefix)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidatePrefixedID(%q, %q) err = %v, want %v", tc.id, tc.prefix, err, tc.wantErr)
			}
		})
	}
}
