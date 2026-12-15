package errno

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

type parityManifest struct {
	Items []parityManifestItem `json:"items"`
}

type parityManifestItem struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Code       string `json:"code"`
	HTTPStatus int    `json:"http_status"`
	Retryable  bool   `json:"retryable"`
}

func TestErrNoMatchingAndEnvelope(t *testing.T) {
	wrapped := ResourceNotFound.
		WithMessage("bot not found").
		WithDetails(map[string]string{"entity": "bot", "entity_id": "bot_01"}).
		WithCause(errors.New("record missing"))

	if !errors.Is(wrapped, ResourceNotFound) {
		t.Fatal("expected errors.Is(wrapped, ResourceNotFound) to be true")
	}
	if errors.Is(wrapped, Conflict) {
		t.Fatal("expected errors.Is(wrapped, Conflict) to be false")
	}

	env := wrapped.ToEnvelope()
	if env.Error.Key != "RESOURCE_NOT_FOUND" || env.Error.HTTPStatus != http.StatusNotFound {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	if env.Error.Details["entity_id"] != "bot_01" {
		t.Fatalf("missing details: %+v", env.Error.Details)
	}
	if got := FromError(wrapped); !errors.Is(got, ResourceNotFound) {
		t.Fatalf("FromError(wrapped) = %+v, want RESOURCE_NOT_FOUND", got)
	}
	if got := FromError(errors.New("secret stack detail")); !errors.Is(got, InternalError) || got.Message != InternalError.Message {
		t.Fatalf("FromError(unknown) must return sanitized InternalError, got: %+v", got)
	}
}

func TestRateLimitedRetryAfterHeader(t *testing.T) {
	cases := []struct {
		name    string
		err     ErrNo
		want    string
		wantSet bool
	}{
		{
			name:    "retry_after_ms rounds up to whole seconds",
			err:     RateLimited.WithDetails(map[string]string{"retry_after_ms": "1501"}),
			want:    "2",
			wantSet: true,
		},
		{
			name:    "retry_after_ms clamps minimum to 1s",
			err:     RateLimited.WithDetails(map[string]string{"retry_after_ms": "1"}),
			want:    "1",
			wantSet: true,
		},
		{
			name:    "retry_after_seconds",
			err:     RateLimited.WithDetails(map[string]string{"retry_after_seconds": "12"}),
			want:    "12",
			wantSet: true,
		},
		{
			name:    "non rate-limited error ignored",
			err:     Conflict.WithDetails(map[string]string{"retry_after_ms": "5000"}),
			want:    "",
			wantSet: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.err.RetryAfterHeader()
			if ok != tc.wantSet || got != tc.want {
				t.Fatalf("RetryAfterHeader() = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantSet)
			}
		})
	}
}

// TestRegistryMatchesAll96ParityManifestErrorCodes reads
// server/docs/parity-manifest.json and asserts 100% 1:1 parity across all 96
// AST-verified error codes (code, http_status, retryable) with zero omissions
// or duplicates.
func TestRegistryMatchesAll96ParityManifestErrorCodes(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "docs", "parity-manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read parity-manifest.json: %v", err)
	}
	var manifest parityManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse parity-manifest.json: %v", err)
	}

	var manifestErrors []parityManifestItem
	for _, item := range manifest.Items {
		if item.Category == "error_code" {
			manifestErrors = append(manifestErrors, item)
		}
	}
	if len(manifestErrors) != 96 {
		t.Fatalf("expected 96 error_code items in parity-manifest.json, got %d", len(manifestErrors))
	}

	registered := All()
	if len(registered) != len(manifestErrors) {
		t.Fatalf("errno.All() count = %d, want %d", len(registered), len(manifestErrors))
	}

	seenKeys := make(map[string]struct{}, len(registered))
	seenNumericCodes := make(map[int]string, len(registered))
	for _, e := range registered {
		if _, dup := seenKeys[e.Key]; dup {
			t.Fatalf("duplicate ErrNo Key in registry: %s", e.Key)
		}
		seenKeys[e.Key] = struct{}{}
		if prev, dup := seenNumericCodes[e.Code]; dup {
			t.Fatalf("duplicate numeric ErrNo Code %d shared by %s and %s", e.Code, prev, e.Key)
		}
		seenNumericCodes[e.Code] = e.Key
		if e.Message == "" {
			t.Fatalf("ErrNo %s has empty default message", e.Key)
		}
	}

	for _, item := range manifestErrors {
		t.Run(item.ID+"_"+item.Code, func(t *testing.T) {
			got, ok := Lookup(item.Code)
			if !ok {
				t.Fatalf("manifest error code %s (%s) is missing from pkg/errno registry", item.ID, item.Code)
			}
			if got.HTTPStatus != item.HTTPStatus {
				t.Fatalf("%s HTTPStatus = %d, manifest wants %d", item.Code, got.HTTPStatus, item.HTTPStatus)
			}
			if got.Retryable != item.Retryable {
				t.Fatalf("%s Retryable = %v, manifest wants %v", item.Code, got.Retryable, item.Retryable)
			}
		})
	}
}
