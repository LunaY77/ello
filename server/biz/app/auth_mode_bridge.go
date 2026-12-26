package app

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/connector/core"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	harnesscore "github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
)

// harnessAuthModeAdapter resolves live harness authentication modes for automation
// safety guardrails and GET /v1/automations/constraints by querying harness.Registry's
// real probe snapshots rather than hardcoding CLI harnesses as personal subscriptions.
//
// Fail-closed invariant:
//   - "native" always resolves to api_key.
//   - Only explicit api_key or enterprise_adc probe results lift personal-subscription
//     cadence guardrails; personal_subscription, unknown, unregistered harnesses, or
//     probe failures remain fail-closed protected.
type harnessAuthModeAdapter struct {
	registry *harnesssvc.Registry
}

var _ ports.AuthModeResolver = (*harnessAuthModeAdapter)(nil)

// ResolveAuthMode returns the live probed authentication mode for harnessID.
func (a *harnessAuthModeAdapter) ResolveAuthMode(ctx context.Context, harnessID string) (ports.AuthMode, error) {
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if norm == "native" {
		return ports.AuthModeAPIKey, nil
	}
	if a == nil || a.registry == nil {
		return ports.AuthModeUnknown, nil
	}
	mode, err := a.registry.ResolveAuthMode(ctx, norm)
	if err != nil {
		return ports.AuthModeUnknown, nil
	}
	return mapHarnessToAutomationAuthMode(mode), nil
}

func mapHarnessToAutomationAuthMode(mode harnesscore.AuthMode) ports.AuthMode {
	switch mode {
	case harnesscore.AuthModeAPIKey:
		return ports.AuthModeAPIKey
	case harnesscore.AuthModeEnterpriseADC:
		return ports.AuthModeEnterpriseADC
	case harnesscore.AuthModePersonalSubscription:
		return ports.AuthModeSubscription
	default:
		return ports.AuthModeUnknown
	}
}

// connectorAuthModeAdapter bridges connector/core.AuthModeResolver to harness.Registry
// so connector whitelist/ACL compliance uses the same real probe auth mode as automations.
type connectorAuthModeAdapter struct {
	registry *harnesssvc.Registry
}

var _ core.AuthModeResolver = (*connectorAuthModeAdapter)(nil)

// ResolveAuthMode returns the live probed authentication mode for harnessID.
func (a *connectorAuthModeAdapter) ResolveAuthMode(ctx context.Context, harnessID string) (core.AuthMode, error) {
	norm := strings.ToLower(strings.TrimSpace(harnessID))
	if norm == "native" {
		return core.AuthModeAPIKey, nil
	}
	if a == nil || a.registry == nil {
		return core.AuthModeUnknown, nil
	}
	mode, err := a.registry.ResolveAuthMode(ctx, norm)
	if err != nil {
		return core.AuthModeUnknown, nil
	}
	switch mode {
	case harnesscore.AuthModeAPIKey:
		return core.AuthModeAPIKey, nil
	case harnesscore.AuthModeEnterpriseADC:
		return core.AuthModeEnterpriseADC, nil
	case harnesscore.AuthModePersonalSubscription:
		return core.AuthModePersonalSubscription, nil
	default:
		return core.AuthModeUnknown, nil
	}
}
