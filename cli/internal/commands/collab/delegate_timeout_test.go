package collab

import (
	"testing"
	"time"

	"github.com/LunaY77/ello/cli/internal/transport"
)

func TestDelegateStartAndControlTimeoutExemptions(t *testing.T) {
	t.Parallel()

	if delegateStartHTTPTimeout != 60*time.Second {
		t.Fatalf("delegateStartHTTPTimeout = %v, want 60s", delegateStartHTTPTimeout)
	}
	if delegateStartHTTPTimeout <= transport.DefaultTimeout {
		t.Fatalf("delegateStartHTTPTimeout (%v) must exceed DefaultTimeout (%v)", delegateStartHTTPTimeout, transport.DefaultTimeout)
	}
	if delegateControlHTTPTimeout != 30*time.Second {
		t.Fatalf("delegateControlHTTPTimeout = %v, want 30s", delegateControlHTTPTimeout)
	}
}
