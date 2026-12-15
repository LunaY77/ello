package eventbus

import (
	"strings"
	"testing"
)

func TestBusPublishSubscribeAndRedactor(t *testing.T) {
	bus := NewBus[string](4)
	ch, unsub := bus.Subscribe()
	defer unsub()

	if n := bus.Publish("hello"); n != 1 {
		t.Fatalf("expected 1 delivered subscriber, got %d", n)
	}
	if got := <-ch; got != "hello" {
		t.Fatalf("unexpected message: %q", got)
	}
	unsub()
	if n := bus.Publish("after-unsub"); n != 0 {
		t.Fatalf("expected 0 delivered after unsub, got %d", n)
	}

	redactor := NewSecretRedactor()
	out := redactor.Redact("Authorization: Bearer super_secret_token_1234567890 key=sk-abcdefghijklmnopqrst")
	if strings.Contains(out, "super_secret_token") || strings.Contains(out, "sk-abcdefghijklmnopqrst") {
		t.Fatalf("secret leaked after redaction: %q", out)
	}
}
