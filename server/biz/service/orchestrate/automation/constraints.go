package automation

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Enum validation pipe strings embedded in 422 responses so operators and Agents
// always see the exact legal value sets without guessing.
const (
	AllowedTriggerKindsPipe    = "cron|interval|event|manual"
	AllowedOverlapPoliciesPipe = "skip|queue|parallel"
	AllowedDeliveryPolicyPipe  = "always|on_non_empty|on_alert|never"
	AllowedHarnessesPipe       = "native|claude|codex|agy"
)

// CanonicalHarnessOrder lists the four built-in Ello execution harnesses in
// deterministic order for GET /v1/automations/constraints.
var CanonicalHarnessOrder = []string{"native", "claude", "codex", "agy"}

// AllowedTriggerKinds returns a defensive copy of all legal trigger_kind values.
func AllowedTriggerKinds() []string {
	return []string{
		string(TriggerCron),
		string(TriggerInterval),
		string(TriggerEvent),
		string(TriggerManual),
	}
}

// AllowedOverlapPolicies returns a defensive copy of all legal overlap_policy values.
func AllowedOverlapPolicies() []string {
	return []string{
		string(OverlapSkip),
		string(OverlapQueue),
		string(OverlapParallel),
	}
}

// AllowedDeliveryPolicies returns a defensive copy of all legal delivery_policy values.
func AllowedDeliveryPolicies() []string {
	return []string{
		string(DeliveryAlways),
		string(DeliveryOnNonEmpty),
		string(DeliveryOnAlert),
		string(DeliveryNever),
	}
}

// GetConstraintsOptions filters GET /v1/automations/constraints by harness or bot.
type GetConstraintsOptions struct {
	HarnessID *string
	BotID     *string
}

// HarnessConstraintView describes the resolved auth mode and active Ello
// automation safety guardrails for a single execution harness.
type HarnessConstraintView struct {
	HarnessID                   string   `json:"harness_id"`
	AuthMode                    string   `json:"auth_mode"`
	SubscriptionGuardrailActive bool     `json:"subscription_guardrail_active"`
	MinIntervalSeconds          int64    `json:"min_interval_seconds"`
	AllowedOverlapPolicies      []string `json:"allowed_overlap_policies"`
	GuardrailNote               *string  `json:"guardrail_note,omitempty"`
}

// ConstraintsView is the response payload for GET /v1/automations/constraints.
type ConstraintsView struct {
	BotID                   *string                 `json:"bot_id,omitempty"`
	ResolvedHarnessID       *string                 `json:"resolved_harness_id,omitempty"`
	CLIMinCadenceSeconds    int64                   `json:"cli_min_cadence_seconds"`
	AllowedTriggerKinds     []string                `json:"allowed_trigger_kinds"`
	AllowedDeliveryPolicies []string                `json:"allowed_delivery_policies"`
	AllowedOverlapPolicies  []string                `json:"allowed_overlap_policies"`
	Harnesses               []HarnessConstraintView `json:"harnesses"`
	MinIntervalSeconds      *int64                  `json:"min_interval_seconds,omitempty"`
	ConcurrencyPolicy       *string                 `json:"concurrency_policy,omitempty"`
}

func invalidTriggerKindError(val TriggerKind) error {
	hint := "Use one of: " + AllowedTriggerKindsPipe
	return errno.ValidationError.WithMessage(
		fmt.Sprintf("Invalid trigger_kind %q. Allowed values: %s.", val, AllowedTriggerKindsPipe),
	).WithHint(hint).WithDetails(map[string]string{
		"field":      "trigger_kind",
		"allowed":    AllowedTriggerKindsPipe,
		"usage_hint": hint,
	})
}

func invalidOverlapPolicyError(val OverlapPolicy) error {
	hint := "Use one of: " + AllowedOverlapPoliciesPipe
	return errno.ValidationError.WithMessage(
		fmt.Sprintf("Invalid overlap_policy %q. Allowed values: %s.", val, AllowedOverlapPoliciesPipe),
	).WithHint(hint).WithDetails(map[string]string{
		"field":      "overlap_policy",
		"allowed":    AllowedOverlapPoliciesPipe,
		"usage_hint": hint,
	})
}

func invalidDeliveryPolicyError(val DeliveryPolicy) error {
	hint := "Use one of: " + AllowedDeliveryPolicyPipe
	return errno.ValidationError.WithMessage(
		fmt.Sprintf("Invalid delivery_policy %q. Allowed values: %s.", val, AllowedDeliveryPolicyPipe),
	).WithHint(hint).WithDetails(map[string]string{
		"field":      "delivery_policy",
		"allowed":    AllowedDeliveryPolicyPipe,
		"usage_hint": hint,
	})
}

func canonicalAuthModeString(mode ports.AuthMode) string {
	switch mode {
	case ports.AuthModeAPIKey:
		return "api_key"
	case ports.AuthModeEnterpriseADC:
		return "enterprise_adc"
	case ports.AuthModeSubscription, ports.AuthMode("personal_subscription"):
		return "personal_subscription"
	default:
		return "unknown"
	}
}

func normalizeCanonicalHarnessID(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "native":
		return "native", true
	case "claude":
		return "claude", true
	case "codex":
		return "codex", true
	case "agy", "antigravity":
		return "agy", true
	default:
		return "", false
	}
}

// IsPersonalSubscriptionCLI reports whether harnessID under authMode falls
// under Ello's personal-subscription CLI safety guardrail (fail-closed when
// authMode is personal_subscription or unknown; exempt when api_key or
// enterprise_adc is explicitly verified).
func IsPersonalSubscriptionCLI(harnessID string, authMode ports.AuthMode) bool {
	base := normalizeExecutableBasename(extractFirstCommandToken(harnessID))
	if _, ok := cliSubscriptionHarnesses[base]; !ok {
		return false
	}
	return authMode != ports.AuthModeAPIKey && authMode != ports.AuthModeEnterpriseADC
}

// EnforceAutomationCLICompliance enforces Ello's 900s (15m) cadence floor and
// no-parallel overlap guardrail for subscription-authenticated CLI harnesses,
// returning 422 compliance violation with honest ownership and concrete
// remediation options.
func EnforceAutomationCLICompliance(
	harnessID string,
	authMode ports.AuthMode,
	triggerKind TriggerKind,
	scheduleExpr *string,
	overlapPolicy OverlapPolicy,
) error {
	if !IsPersonalSubscriptionCLI(harnessID, authMode) {
		return nil
	}
	authLabel := canonicalAuthModeString(authMode)
	const remediationHint = "Use a >=15m schedule (e.g. '*/15 * * * *' or '15m') with overlap_policy 'skip'|'queue', switch to API key auth or the 'native' engine, or trigger on-demand runs with 'ello automation run <id>'."

	if overlapPolicy == OverlapParallel {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf(
				"Ello automation safety guardrail: harness %q (auth_mode=%s) forbids overlap_policy='parallel' to protect subscription quotas and avoid upstream automation throttling. Use overlap_policy 'skip' or 'queue', switch to API key auth or the 'native' engine, or trigger on-demand runs with 'ello automation run <id>'.",
				harnessID, authLabel,
			),
		).WithHint(remediationHint).WithDetails(map[string]string{
			"harness_id": harnessID,
			"auth_mode":  authLabel,
			"violation":  "parallel_overlap_forbidden",
			"usage_hint": remediationHint,
		})
	}
	expr := ""
	if scheduleExpr != nil {
		expr = strings.TrimSpace(*scheduleExpr)
	}
	if triggerKind == TriggerInterval && expr != "" {
		sec, err := ParseIntervalSeconds(expr)
		if err != nil {
			return err
		}
		if sec < CLIMinCadenceSeconds {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf(
					"Ello automation safety guardrail: harness %q (auth_mode=%s) requires scheduled intervals >= %ds (15m) to protect subscription quotas and avoid upstream automation throttling (got %ds). Use a >=15m interval, switch to API key auth or the 'native' engine, or trigger on-demand runs with 'ello automation run <id>'.",
					harnessID, authLabel, CLIMinCadenceSeconds, sec,
				),
			).WithHint(remediationHint).WithDetails(map[string]string{
				"harness_id":                harnessID,
				"auth_mode":                 authLabel,
				"violation":                 "cadence_too_frequent",
				"min_interval_seconds":      strconv.Itoa(CLIMinCadenceSeconds),
				"observed_interval_seconds": strconv.Itoa(sec),
				"usage_hint":                remediationHint,
			})
		}
	}
	if triggerKind == TriggerCron && expr != "" {
		minGap, ok, err := MinCronIntervalSeconds(expr, CLIMinCadenceSeconds)
		if err != nil {
			return err
		}
		if ok && minGap < CLIMinCadenceSeconds {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf(
					"Ello automation safety guardrail: harness %q (auth_mode=%s) requires cron cadence >= %ds (15m) to protect subscription quotas and avoid upstream automation throttling (cron %q fires every %ds). Use a >=15m schedule (e.g. '*/15 * * * *'), switch to API key auth or the 'native' engine, or trigger on-demand runs with 'ello automation run <id>'.",
					harnessID, authLabel, CLIMinCadenceSeconds, expr, minGap,
				),
			).WithHint(remediationHint).WithDetails(map[string]string{
				"harness_id":                harnessID,
				"auth_mode":                 authLabel,
				"violation":                 "cadence_too_frequent",
				"min_interval_seconds":      strconv.Itoa(CLIMinCadenceSeconds),
				"observed_interval_seconds": strconv.Itoa(minGap),
				"usage_hint":                remediationHint,
			})
		}
	}
	return nil
}

// GetAutomationConstraints inspects the live auth mode of all canonical harnesses
// (or a specific harness / bot's default harness) and returns the active Ello
// automation guardrails alongside all legal validation enums.
func (e *Engine) GetAutomationConstraints(ctx context.Context, opts GetConstraintsOptions) (*ConstraintsView, error) {
	var (
		botIDOut       *string
		resolvedHarnID *string
		targets        []string
	)
	if opts.BotID != nil && strings.TrimSpace(*opts.BotID) != "" {
		botRow, err := e.requireBot(ctx, strings.TrimSpace(*opts.BotID))
		if err != nil {
			return nil, err
		}
		idCopy := botRow.ID
		botIDOut = &idCopy
		hNorm, ok := normalizeCanonicalHarnessID(botRow.DefaultHarnessID)
		if !ok {
			hNorm = strings.TrimSpace(botRow.DefaultHarnessID)
		}
		resolvedHarnID = &hNorm
		targets = []string{hNorm}
	}
	if opts.HarnessID != nil && strings.TrimSpace(*opts.HarnessID) != "" {
		hNorm, ok := normalizeCanonicalHarnessID(*opts.HarnessID)
		if !ok {
			hint := "Use one of: " + AllowedHarnessesPipe
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid harness_id %q. Allowed values: %s.", strings.TrimSpace(*opts.HarnessID), AllowedHarnessesPipe),
			).WithHint(hint).WithDetails(map[string]string{
				"field":      "harness_id",
				"allowed":    AllowedHarnessesPipe,
				"usage_hint": hint,
			})
		}
		if resolvedHarnID != nil && *resolvedHarnID != hNorm {
			hint := "Pass either --bot-id or --harness-id (or ensure they refer to the same harness)."
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf(
					"Conflicting filters: bot %q uses default harness %q, which does not match harness_id %q. Pass either bot_id or a matching harness_id.",
					*botIDOut, *resolvedHarnID, hNorm,
				),
			).WithHint(hint).WithDetails(map[string]string{
				"field":          "harness_id",
				"bot_id":         *botIDOut,
				"bot_harness_id": *resolvedHarnID,
				"harness_id":     hNorm,
				"usage_hint":     hint,
			})
		}
		hCopy := hNorm
		resolvedHarnID = &hCopy
		targets = []string{hNorm}
	}
	if len(targets) == 0 {
		targets = CanonicalHarnessOrder
	}

	harnesses := make([]HarnessConstraintView, 0, len(targets))
	for _, hid := range targets {
		mode := e.resolveAuthMode(ctx, hid)
		active := IsPersonalSubscriptionCLI(hid, mode)
		minInterval := int64(1)
		allowedOverlap := AllowedOverlapPolicies()
		note := "No subscription cadence guardrail active for this harness auth mode."
		if active {
			minInterval = CLIMinCadenceSeconds
			allowedOverlap = []string{string(OverlapSkip), string(OverlapQueue)}
			note = "Ello automation safety guardrail active: scheduled cron/interval cadence >= 900s (15m) and overlap_policy 'parallel' disabled to protect subscription quotas; use 'ello automation run <id>' for on-demand manual runs."
		}
		noteCopy := note
		harnesses = append(harnesses, HarnessConstraintView{
			HarnessID:                   hid,
			AuthMode:                    canonicalAuthModeString(mode),
			SubscriptionGuardrailActive: active,
			MinIntervalSeconds:          minInterval,
			AllowedOverlapPolicies:      allowedOverlap,
			GuardrailNote:               &noteCopy,
		})
	}

	topCadence := int64(CLIMinCadenceSeconds)
	topOverlap := AllowedOverlapPolicies()
	var (
		topMinInterval       *int64
		topConcurrencyPolicy *string
	)
	if resolvedHarnID != nil && len(harnesses) == 1 {
		h0 := harnesses[0]
		topCadence = h0.MinIntervalSeconds
		topOverlap = slices.Clone(h0.AllowedOverlapPolicies)
		minCopy := h0.MinIntervalSeconds
		topMinInterval = &minCopy
		cp := strings.Join(h0.AllowedOverlapPolicies, "|")
		topConcurrencyPolicy = &cp
	}

	return &ConstraintsView{
		BotID:                   botIDOut,
		ResolvedHarnessID:       resolvedHarnID,
		CLIMinCadenceSeconds:    topCadence,
		AllowedTriggerKinds:     AllowedTriggerKinds(),
		AllowedDeliveryPolicies: AllowedDeliveryPolicies(),
		AllowedOverlapPolicies:  topOverlap,
		Harnesses:               harnesses,
		MinIntervalSeconds:      topMinInterval,
		ConcurrencyPolicy:       topConcurrencyPolicy,
	}, nil
}
