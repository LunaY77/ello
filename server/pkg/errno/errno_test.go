package errno

import (
	"errors"
	"net/http"
	"testing"
)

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

// TestRegistryInvariantsAll97ErrorCodes asserts that the errno registry
// contains all 97 canonical error codes with unique string keys, unique
// numeric codes, valid HTTP statuses, non-empty messages, and Lookup round-trips.
func TestRegistryInvariantsAll97ErrorCodes(t *testing.T) {
	registered := All()
	if len(registered) != 97 {
		t.Fatalf("errno.All() count = %d, want 97", len(registered))
	}

	seenKeys := make(map[string]struct{}, len(registered))
	seenNumericCodes := make(map[int]string, len(registered))
	for _, e := range registered {
		if e.Key == "" {
			t.Fatal("registered ErrNo has empty Key")
		}
		if _, dup := seenKeys[e.Key]; dup {
			t.Fatalf("duplicate ErrNo Key in registry: %s", e.Key)
		}
		seenKeys[e.Key] = struct{}{}
		if prev, dup := seenNumericCodes[e.Code]; dup {
			t.Fatalf("duplicate numeric ErrNo Code %d shared by %s and %s", e.Code, prev, e.Key)
		}
		seenNumericCodes[e.Code] = e.Key
		if e.HTTPStatus < http.StatusBadRequest || e.HTTPStatus > 599 {
			t.Fatalf("ErrNo %s has invalid HTTPStatus %d", e.Key, e.HTTPStatus)
		}
		if e.Message == "" {
			t.Fatalf("ErrNo %s has empty default message", e.Key)
		}
		got, ok := Lookup(e.Key)
		if !ok || got.Code != e.Code || got.HTTPStatus != e.HTTPStatus || got.Retryable != e.Retryable {
			t.Fatalf("Lookup(%q) = (%+v, %v), want %+v", e.Key, got, ok, e)
		}
	}
}
