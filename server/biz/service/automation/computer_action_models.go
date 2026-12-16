package automation

import (
	"fmt"
	"math"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ComputerActionRequest matches the cua-driver computer.action JSON-RPC schema.
type ComputerActionRequest struct {
	Action         ComputerActionKind      `json:"action"`
	App            *string                 `json:"app,omitempty"`
	BundleID       *string                 `json:"bundle_id,omitempty"`
	PID            *int                    `json:"pid,omitempty"`
	WindowID       *string                 `json:"window_id,omitempty"`
	Scope          ComputerScope           `json:"scope,omitempty"`
	DeliveryMode   ComputerDeliveryMode    `json:"delivery_mode,omitempty"`
	Ref            *string                 `json:"ref,omitempty"`
	X              *float64                `json:"x,omitempty"`
	Y              *float64                `json:"y,omitempty"`
	ToX            *float64                `json:"to_x,omitempty"`
	ToY            *float64                `json:"to_y,omitempty"`
	Text           *string                 `json:"text,omitempty"`
	Value          *string                 `json:"value,omitempty"`
	SecretRef      *SecretRef              `json:"secret_ref,omitempty"`
	SensitiveInput bool                    `json:"sensitive_input,omitempty"`
	Key            *string                 `json:"key,omitempty"`
	Modifiers      []string                `json:"modifiers,omitempty"`
	Keys           []string                `json:"keys,omitempty"`
	Direction      ComputerScrollDirection `json:"direction,omitempty"`
	Amount         int                     `json:"amount,omitempty"`
	ExpectedValue  *string                 `json:"expected_value,omitempty"`
}

// EffectiveScope returns ScopeWindow when Scope is unset.
func (r ComputerActionRequest) EffectiveScope() ComputerScope {
	if r.Scope == "" {
		return ScopeWindow
	}
	return r.Scope
}

// EffectiveDeliveryMode returns DeliveryBackground when DeliveryMode is unset.
func (r ComputerActionRequest) EffectiveDeliveryMode() ComputerDeliveryMode {
	if r.DeliveryMode == "" {
		return DeliveryBackground
	}
	return r.DeliveryMode
}

// EffectiveDirection returns ScrollDown when Direction is unset.
func (r ComputerActionRequest) EffectiveDirection() ComputerScrollDirection {
	if r.Direction == "" {
		return ScrollDown
	}
	return r.Direction
}

// EffectiveAmount returns 3 when Amount is unset.
func (r ComputerActionRequest) EffectiveAmount() int {
	if r.Amount <= 0 {
		return 3
	}
	return r.Amount
}

// Validate checks action schema, coordinate finiteness, and secret_ref rules.
func (r ComputerActionRequest) Validate() error {
	if !isValidComputerActionKind(r.Action) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported computer action %q.", r.Action))
	}
	scope := r.EffectiveScope()
	if scope != ScopeWindow && scope != ScopeDesktop {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer scope %q.", scope))
	}
	delivery := r.EffectiveDeliveryMode()
	if delivery != DeliveryBackground && delivery != DeliveryForeground {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer delivery_mode %q.", delivery))
	}
	if err := r.validateSecretAndTarget(scope); err != nil {
		return err
	}
	if err := r.validateKeyAndDragFields(); err != nil {
		return err
	}
	return r.validateCoordsAndAmount()
}

func (r ComputerActionRequest) validateSecretAndTarget(scope ComputerScope) error {
	if r.SecretRef != nil && (r.Text != nil || r.Value != nil) {
		return errno.ValidationError.WithMessage("Cannot specify both plaintext 'text'/'value' and 'secret_ref' in the same action.")
	}
	if r.SecretRef != nil && r.Action != ComputerActionType && r.Action != ComputerActionSetValue {
		return errno.ValidationError.WithMessage("'secret_ref' is only permitted for 'type' or 'set_value' actions.")
	}
	if scope == ScopeWindow && !hasComputerTarget(r.App, r.BundleID, r.PID, r.WindowID) {
		return errno.ValidationError.WithMessage("Window-scoped computer action requires at least one of 'app', 'bundle_id', 'pid', or 'window_id'.")
	}
	return nil
}

func (r ComputerActionRequest) validateKeyAndDragFields() error {
	switch r.Action {
	case ComputerActionPress:
		if r.Key == nil || strings.TrimSpace(*r.Key) == "" {
			return errno.ValidationError.WithMessage("'press' action requires non-empty 'key'.")
		}
		if len(r.Keys) > 0 {
			return errno.ValidationError.WithMessage("'press' action cannot combine 'keys' with 'key'; use 'hotkey'.")
		}
	case ComputerActionHotkey:
		if len(r.Keys) == 0 {
			return errno.ValidationError.WithMessage("'hotkey' action requires non-empty 'keys'.")
		}
		if r.Key != nil || len(r.Modifiers) > 0 {
			return errno.ValidationError.WithMessage("'hotkey' action cannot combine 'key'/'modifiers' with 'keys'.")
		}
	case ComputerActionSetValue:
		if r.Ref == nil || strings.TrimSpace(*r.Ref) == "" {
			return errno.ValidationError.WithMessage("'set_value' action requires 'ref'.")
		}
	case ComputerActionDrag:
		if r.X == nil || r.Y == nil || r.ToX == nil || r.ToY == nil {
			return errno.ValidationError.WithMessage("'drag' action requires 'x', 'y', 'to_x', and 'to_y'.")
		}
	}
	return nil
}

func (r ComputerActionRequest) validateCoordsAndAmount() error {
	if r.Amount != 0 && (r.Amount < 1 || r.Amount > 50) {
		return errno.ValidationError.WithMessage("amount must be between 1 and 50.")
	}
	for _, coord := range []*float64{r.X, r.Y, r.ToX, r.ToY} {
		if coord != nil && (math.IsNaN(*coord) || math.IsInf(*coord, 0) || *coord < 0) {
			return errno.ValidationError.WithMessage("Coordinates must be finite non-negative numbers.")
		}
	}
	return nil
}

// SafeComputerAudit holds redacted action parameters for Inbox cards and audits.
type SafeComputerAudit struct {
	Action         ComputerActionKind   `json:"action"`
	Scope          ComputerScope        `json:"scope"`
	DeliveryMode   ComputerDeliveryMode `json:"delivery_mode"`
	App            *string              `json:"app,omitempty"`
	BundleID       *string              `json:"bundle_id,omitempty"`
	PID            *int                 `json:"pid,omitempty"`
	WindowID       *string              `json:"window_id,omitempty"`
	Ref            *string              `json:"ref,omitempty"`
	Key            *string              `json:"key,omitempty"`
	X              *float64             `json:"x,omitempty"`
	Y              *float64             `json:"y,omitempty"`
	SecretRef      *string              `json:"secret_ref,omitempty"`
	SensitiveInput bool                 `json:"sensitive_input,omitempty"`
	TextLength     *int                 `json:"text_length,omitempty"`
	ValueLength    *int                 `json:"value_length,omitempty"`
	Modifiers      []string             `json:"modifiers,omitempty"`
	Keys           []string             `json:"keys,omitempty"`
}

// BuildSafeAudit returns a secret-free audit representation of r.
func (r ComputerActionRequest) BuildSafeAudit() SafeComputerAudit {
	a := SafeComputerAudit{
		Action:       r.Action,
		Scope:        r.EffectiveScope(),
		DeliveryMode: r.EffectiveDeliveryMode(),
		App:          r.App,
		BundleID:     r.BundleID,
		PID:          r.PID,
		WindowID:     r.WindowID,
		Ref:          r.Ref,
		Key:          r.Key,
		Modifiers:    r.Modifiers,
		Keys:         r.Keys,
	}
	if r.X != nil && r.Y != nil {
		a.X = r.X
		a.Y = r.Y
	}
	if r.SecretRef != nil {
		ref := r.SecretRef.SecretRef
		a.SecretRef = &ref
		a.SensitiveInput = true
	} else if r.Text != nil {
		n := len(*r.Text)
		a.TextLength = &n
		a.SensitiveInput = r.SensitiveInput
	} else if r.Value != nil {
		n := len(*r.Value)
		a.ValueLength = &n
		a.SensitiveInput = r.SensitiveInput
	}
	return a
}

// ComputerActionResult is the redacted final result of a computer.action call.
type ComputerActionResult struct {
	OK                  bool               `json:"ok"`
	Driver              string             `json:"driver"`
	HostID              *string            `json:"host_id"`
	Action              ComputerActionKind `json:"action"`
	AppName             *string            `json:"app_name"`
	BundleID            *string            `json:"bundle_id"`
	WindowID            *string            `json:"window_id"`
	Summary             string             `json:"summary"`
	Verification        ActionVerification `json:"verification"`
	ApprovalRequired    bool               `json:"approval_required"`
	ApprovalInboxItemID *string            `json:"approval_inbox_item_id"`
	ErrorCode           *string            `json:"error_code"`
	ErrorMessage        *string            `json:"error_message"`
}
