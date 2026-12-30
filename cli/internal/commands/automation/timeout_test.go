package automation

import (
	"testing"
	"time"

	"github.com/LunaY77/ello/cli/internal/transport"
)

func TestAutomationConfigTimeoutExemption(t *testing.T) {
	t.Parallel()

	if automationConfigHTTPTimeout != 30*time.Second {
		t.Fatalf("automationConfigHTTPTimeout = %v, want 30s", automationConfigHTTPTimeout)
	}
	if automationConfigHTTPTimeout <= transport.DefaultTimeout {
		t.Fatalf("automationConfigHTTPTimeout (%v) must exceed DefaultTimeout (%v)", automationConfigHTTPTimeout, transport.DefaultTimeout)
	}
}
