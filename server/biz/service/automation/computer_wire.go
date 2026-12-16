package automation

import (
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type wireComputerPermissions struct {
	Accessibility   bool                         `json:"accessibility"`
	ScreenRecording bool                         `json:"screen_recording"`
	Granted         *bool                        `json:"granted"`
	Guidance        *ComputerPermissionsGuidance `json:"guidance"`
}

type wireComputerStatus struct {
	DriverVersion string                   `json:"driver_version"`
	Embedded      *bool                    `json:"embedded"`
	Platform      string                   `json:"platform"`
	Available     bool                     `json:"available"`
	Permissions   *wireComputerPermissions `json:"permissions"`
	Error         string                   `json:"error"`
}

type wireComputerApps struct {
	OK           *bool                    `json:"ok"`
	Permissions  *wireComputerPermissions `json:"permissions"`
	Apps         []ComputerAppInfo        `json:"apps"`
	ErrorCode    string                   `json:"error_code"`
	ErrorMessage string                   `json:"error_message"`
}

type wireComputerSnapshot struct {
	OK                *bool                     `json:"ok"`
	SnapshotID        string                    `json:"snapshot_id"`
	PID               *int                      `json:"pid"`
	WindowID          string                    `json:"window_id"`
	AppName           string                    `json:"app_name"`
	BundleID          string                    `json:"bundle_id"`
	WindowTitle       string                    `json:"window_title"`
	TreeMarkdown      string                    `json:"tree_markdown"`
	Elements          []ComputerSnapshotElement `json:"elements"`
	ElementCount      int                       `json:"element_count"`
	TotalElementCount int                       `json:"total_element_count"`
	Degraded          bool                      `json:"degraded"`
	DegradedReason    string                    `json:"degraded_reason"`
	Truncated         bool                      `json:"truncated"`
	TruncationHint    string                    `json:"truncation_hint"`
	ErrorCode         string                    `json:"error_code"`
	ErrorMessage      string                    `json:"error_message"`
}

type wireComputerActionParams struct {
	Action       ComputerActionKind      `json:"action"`
	App          *string                 `json:"app"`
	BundleID     *string                 `json:"bundle_id"`
	PID          *int                    `json:"pid"`
	WindowID     *string                 `json:"window_id"`
	Scope        ComputerScope           `json:"scope"`
	DeliveryMode ComputerDeliveryMode    `json:"delivery_mode"`
	Ref          *string                 `json:"ref"`
	X            *float64                `json:"x"`
	Y            *float64                `json:"y"`
	ToX          *float64                `json:"to_x"`
	ToY          *float64                `json:"to_y"`
	Text         *string                 `json:"text"`
	Value        *string                 `json:"value"`
	Key          *string                 `json:"key"`
	Modifiers    []string                `json:"modifiers"`
	Keys         []string                `json:"keys"`
	Direction    ComputerScrollDirection `json:"direction"`
	Amount       int                     `json:"amount"`
}

type wireComputerActionResp struct {
	OK            *bool                  `json:"ok"`
	Effect        string                 `json:"effect"`
	Route         string                 `json:"route"`
	DeliveryMode  string                 `json:"delivery_mode"`
	Committed     string                 `json:"committed"`
	Evidence      []VerificationEvidence `json:"evidence"`
	ObservedValue *string                `json:"observed_value"`
	Summary       string                 `json:"summary"`
	AppName       string                 `json:"app_name"`
	BundleID      string                 `json:"bundle_id"`
	WindowID      string                 `json:"window_id"`
	ErrorCode     string                 `json:"error_code"`
	ErrorMessage  string                 `json:"error_message"`
}

func buildWireComputerActionParams(req ComputerActionRequest, text, value *string) wireComputerActionParams {
	return wireComputerActionParams{
		Action:       req.Action,
		App:          req.App,
		BundleID:     req.BundleID,
		PID:          req.PID,
		WindowID:     req.WindowID,
		Scope:        req.EffectiveScope(),
		DeliveryMode: req.EffectiveDeliveryMode(),
		Ref:          req.Ref,
		X:            req.X,
		Y:            req.Y,
		ToX:          req.ToX,
		ToY:          req.ToY,
		Text:         text,
		Value:        value,
		Key:          req.Key,
		Modifiers:    nonNilSlice(req.Modifiers),
		Keys:         nonNilSlice(req.Keys),
		Direction:    req.EffectiveDirection(),
		Amount:       req.EffectiveAmount(),
	}
}

func buildComputerStatusResult(
	redactor *eventbus.SecretRedactor,
	toggle ComputerConfigState,
	hostID, fallbackPlatform string,
	raw json.RawMessage,
) ComputerStatusResult {
	var resp wireComputerStatus
	_ = json.Unmarshal(raw, &resp)
	platform := firstNonEmpty(resp.Platform, fallbackPlatform)
	embedded := resp.Embedded == nil || *resp.Embedded
	return ComputerStatusResult{
		Enabled:           toggle.Enabled,
		ToggleSource:      toggle.Source,
		ConfigPath:        toggle.ConfigPath,
		DesktopHostOnline: true,
		HostID:            &hostID,
		Driver:            "cua-driver",
		DriverVersion:     nonEmptyStrPtr(resp.DriverVersion),
		License:           "MIT",
		Embedded:          embedded,
		Platform:          nonEmptyStrPtr(platform),
		Available:         resp.Available && toggle.Enabled,
		Permissions:       parseComputerPermissions(resp.Permissions),
		Error:             redactedStrPtr(redactor, resp.Error, nil),
	}
}

func parseComputerPermissions(raw *wireComputerPermissions) ComputerPermissionsStatus {
	guidance := DefaultPermissionsGuidance()
	if raw == nil {
		return ComputerPermissionsStatus{Guidance: guidance}
	}
	if raw.Guidance != nil {
		if raw.Guidance.AccessibilitySettingsURL != "" {
			guidance.AccessibilitySettingsURL = raw.Guidance.AccessibilitySettingsURL
		}
		if raw.Guidance.ScreenRecordingSettingsURL != "" {
			guidance.ScreenRecordingSettingsURL = raw.Guidance.ScreenRecordingSettingsURL
		}
		guidance.Message = cloneStrPtr(raw.Guidance.Message)
	}
	granted := raw.Accessibility && raw.ScreenRecording
	if raw.Granted != nil {
		granted = *raw.Granted
	}
	return ComputerPermissionsStatus{
		Accessibility:   raw.Accessibility,
		ScreenRecording: raw.ScreenRecording,
		Granted:         granted,
		Guidance:        guidance,
	}
}

func filterSafeApps(raw []ComputerAppInfo) []ComputerAppInfo {
	out := make([]ComputerAppInfo, 0, len(raw))
	for _, app := range raw {
		if strings.TrimSpace(app.Name) == "" {
			continue
		}
		if _, _, blocked := IsL3BlockedTarget(app.Name, derefStr(app.BundleID), ""); blocked {
			continue
		}
		safeWindows := make([]ComputerWindowInfo, 0, len(app.Windows))
		for _, w := range app.Windows {
			wApp := firstNonEmpty(w.AppName, app.Name)
			if _, _, blocked := IsL3BlockedTarget(wApp, derefStr(app.BundleID), w.Title); blocked {
				continue
			}
			w.AppName = wApp
			safeWindows = append(safeWindows, w)
		}
		app.Windows = safeWindows
		out = append(out, app)
	}
	return out
}

func sanitizeSnapshotElements(redactor *eventbus.SecretRedactor, raw []ComputerSnapshotElement) []ComputerSnapshotElement {
	out := make([]ComputerSnapshotElement, 0, len(raw))
	for _, el := range raw {
		if el.IsPassword {
			mask := FixedPasswordMask
			el.Value = &mask
		} else if el.Value != nil {
			clean := sanitizeText(redactor, *el.Value, nil)
			el.Value = &clean
		}
		if el.Label != nil {
			clean := sanitizeText(redactor, *el.Label, nil)
			el.Label = &clean
		}
		if el.Actions == nil {
			el.Actions = []string{}
		}
		out = append(out, el)
	}
	return out
}

func approvalBlockedComputerResult(req ComputerActionRequest, approvalID *string, denyReason string) ComputerActionResult {
	code := "PERMISSION_DENIED"
	if approvalID != nil {
		code = "APPROVAL_REQUIRED"
	}
	msg := firstNonEmpty(denyReason, "Computer action requires approval or was denied.")
	hint := "Wait for user approval in Inbox before retrying."
	return ComputerActionResult{
		OK:       false,
		Driver:   "cua-driver",
		Action:   req.Action,
		AppName:  req.App,
		BundleID: req.BundleID,
		WindowID: req.WindowID,
		Verification: ActionVerification{
			State:        VerificationUnverified,
			Reason:       msg,
			Effect:       "refused",
			Route:        "policy_gate",
			DeliveryMode: string(req.EffectiveDeliveryMode()),
			FollowUpHint: &hint,
		},
		ApprovalRequired:    approvalID != nil,
		ApprovalInboxItemID: approvalID,
		ErrorCode:           &code,
		ErrorMessage:        &msg,
	}
}

func collectSensitiveInputs(secret string, hasSecret, isSensitive bool, text, value *string) []string {
	out := make([]string, 0, 3)
	if hasSecret && secret != "" {
		out = append(out, secret)
	}
	if isSensitive {
		if text != nil && *text != "" {
			out = append(out, *text)
		}
		if value != nil && *value != "" {
			out = append(out, *value)
		}
	}
	return out
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonEmptyStrPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := s
	return &v
}

func redactedStrPtr(redactor *eventbus.SecretRedactor, s string, extra []string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := sanitizeText(redactor, s, extra)
	return &v
}
