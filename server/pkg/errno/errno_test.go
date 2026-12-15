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
}
