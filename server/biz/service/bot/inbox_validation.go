package bot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

type cmdInboxPayload struct {
	Tool          string   `json:"tool"`
	CommandOrArgs any      `json:"command_or_args"`
	CWD           *string  `json:"cwd,omitempty"`
	RiskLevel     string   `json:"risk_level,omitempty"`
	ReadVersion   *string  `json:"read_version,omitempty"`
	TargetPaths   []string `json:"target_paths"`
	Reason        *string  `json:"reason,omitempty"`
}

type choiceInboxPayload struct {
	Question    string         `json:"question"`
	MultiSelect bool           `json:"multi_select"`
	Options     []ChoiceOption `json:"options"`
	AllowNote   *bool          `json:"allow_note,omitempty"`
}

type failInboxPayload struct {
	FailureSource string  `json:"failure_source"`
	RefID         string  `json:"ref_id"`
	ConnectorID   *string `json:"connector_id,omitempty"`
	HarnessID     *string `json:"harness_id,omitempty"`
	ErrorCode     string  `json:"error_code"`
	ErrorMessage  string  `json:"error_message"`
	Retryable     bool    `json:"retryable"`
	Priority      string  `json:"priority,omitempty"`
	AlertType     string  `json:"alert_type,omitempty"`
}

type memoryCandidateInboxPayload struct {
	BotID           string   `json:"bot_id"`
	TopicName       string   `json:"topic_name"`
	ProposedDiff    string   `json:"proposed_diff"`
	SourceSessionID *string  `json:"source_session_id,omitempty"`
	Confidence      *float64 `json:"confidence"`
}

type browserHandoffInboxPayload struct {
	Reason       string `json:"reason"`
	BrowserTabID string `json:"browser_tab_id"`
	Origin       string `json:"origin"`
	Instruction  string `json:"instruction"`
}

type browserWriteInboxPayload struct {
	BrowserTabID   string         `json:"browser_tab_id"`
	Origin         string         `json:"origin"`
	ActionSummary  string         `json:"action_summary"`
	TargetSelector *string        `json:"target_selector,omitempty"`
	ActionArgs     map[string]any `json:"action_args"`
}

type computerForegroundInboxPayload struct {
	AppName            string         `json:"app_name"`
	BundleID           string         `json:"bundle_id"`
	ActionSummary      string         `json:"action_summary"`
	RequiresForeground *bool          `json:"requires_foreground,omitempty"`
	ActionArgs         map[string]any `json:"action_args"`
}

var (
	validRiskLevels            = map[string]struct{}{"L0": {}, "L1": {}, "L2": {}, "L3": {}}
	validFailureSources        = map[string]struct{}{"outbox": {}, "workflow": {}, "run": {}, "harness": {}, "tos_violation": {}}
	validFailPriorities        = map[string]struct{}{"normal": {}, "high": {}, "critical": {}}
	validFailAlertTypes        = map[string]struct{}{"generic": {}, "tos_violation": {}}
	validBrowserHandoffReasons = map[string]struct{}{
		"passkey": {}, "2fa": {}, "captcha": {}, "login": {}, "payment": {}, "permission": {}, "other": {},
	}
	validRememberScopes = map[string]struct{}{"once": {}, "session": {}, "project": {}}
)

func decodeStrictMap(raw map[string]any, dst any) error {
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func structToCanonicalMap(v any) (map[string]any, error) {
	b, err := marshalCanonicalJSON(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidateInboxPayload strictly validates raw payload fields for one of the 7
// canonical InboxKind values (rejecting unknown fields and forbidden
// browser_page_id) and returns its normalized JSON map.
func ValidateInboxPayload(kind InboxKind, raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Payload is required for inbox kind %q.", kind))
	}
	if (kind == InboxKindBrowserHandoff || kind == InboxKindBrowserWrite) && hasKey(raw, "browser_page_id") {
		return nil, errno.InboxInvalidPayload.WithMessage(
			"Use 'browser_tab_id' instead of forbidden 'browser_page_id'.",
		)
	}
	switch kind {
	case InboxKindCmd:
		return validateCmdPayload(raw)
	case InboxKindChoice:
		return validateChoicePayload(raw)
	case InboxKindFail:
		return validateFailPayload(raw)
	case InboxKindMemoryCandidate:
		return validateMemoryCandidatePayload(raw)
	case InboxKindBrowserHandoff:
		return validateBrowserHandoffPayload(raw)
	case InboxKindBrowserWrite:
		return validateBrowserWritePayload(raw)
	case InboxKindComputerForeground:
		return validateComputerForegroundPayload(raw)
	default:
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Unsupported inbox kind %q.", kind))
	}
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

func validateCmdPayload(raw map[string]any) (map[string]any, error) {
	var p cmdInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if strings.TrimSpace(p.Tool) == "" || p.CommandOrArgs == nil {
		return nil, errno.InboxInvalidPayload.WithMessage("cmd payload requires tool and command_or_args.")
	}
	switch v := p.CommandOrArgs.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, errno.InboxInvalidPayload.WithMessage("cmd payload command_or_args string must not be blank.")
		}
	case map[string]any:
		// Structured tool argument map (matches CmdInboxPayload: dict[str, JsonValue] | str).
	default:
		return nil, errno.InboxInvalidPayload.WithMessage("cmd payload command_or_args must be a non-empty string or JSON object.")
	}
	if p.RiskLevel == "" {
		p.RiskLevel = "L2"
	}
	if _, ok := validRiskLevels[p.RiskLevel]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid risk_level %q.", p.RiskLevel))
	}
	if p.TargetPaths == nil {
		p.TargetPaths = []string{}
	}
	return structToCanonicalMap(p)
}

func validateChoicePayload(raw map[string]any) (map[string]any, error) {
	var p choiceInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid choice payload: %v", err))
	}
	if strings.TrimSpace(p.Question) == "" || len(p.Options) == 0 {
		return nil, errno.InboxInvalidPayload.WithMessage("choice payload requires question and at least one option.")
	}
	seen := make(map[string]struct{}, len(p.Options))
	for _, opt := range p.Options {
		if strings.TrimSpace(opt.ID) == "" || strings.TrimSpace(opt.Label) == "" {
			return nil, errno.InboxInvalidPayload.WithMessage("Each choice option requires non-empty id and label.")
		}
		if _, dup := seen[opt.ID]; dup {
			return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Duplicate choice option id %q.", opt.ID))
		}
		seen[opt.ID] = struct{}{}
	}
	if p.AllowNote == nil {
		t := true
		p.AllowNote = &t
	}
	return structToCanonicalMap(p)
}

func validateFailPayload(raw map[string]any) (map[string]any, error) {
	var p failInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid fail payload: %v", err))
	}
	if _, ok := validFailureSources[p.FailureSource]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid failure_source %q.", p.FailureSource))
	}
	if strings.TrimSpace(p.RefID) == "" || strings.TrimSpace(p.ErrorCode) == "" || strings.TrimSpace(p.ErrorMessage) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("fail payload requires ref_id, error_code, and error_message.")
	}
	if p.Priority == "" {
		p.Priority = "normal"
	}
	if _, ok := validFailPriorities[p.Priority]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid fail priority %q.", p.Priority))
	}
	if p.AlertType == "" {
		p.AlertType = "generic"
	}
	if _, ok := validFailAlertTypes[p.AlertType]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid fail alert_type %q.", p.AlertType))
	}
	return structToCanonicalMap(p)
}

func validateMemoryCandidatePayload(raw map[string]any) (map[string]any, error) {
	var p memoryCandidateInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid memory_candidate payload: %v", err))
	}
	if strings.TrimSpace(p.BotID) == "" || strings.TrimSpace(p.TopicName) == "" || strings.TrimSpace(p.ProposedDiff) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("memory_candidate payload requires bot_id, topic_name, and proposed_diff.")
	}
	if p.Confidence == nil || math.IsNaN(*p.Confidence) || math.IsInf(*p.Confidence, 0) || *p.Confidence < 0.0 || *p.Confidence > 1.0 {
		return nil, errno.InboxInvalidPayload.WithMessage("memory_candidate payload requires confidence in [0.0, 1.0].")
	}
	return structToCanonicalMap(p)
}

func validateBrowserHandoffPayload(raw map[string]any) (map[string]any, error) {
	var p browserHandoffInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_handoff payload: %v", err))
	}
	if _, ok := validBrowserHandoffReasons[p.Reason]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_handoff reason %q.", p.Reason))
	}
	if strings.TrimSpace(p.BrowserTabID) == "" || strings.TrimSpace(p.Origin) == "" || strings.TrimSpace(p.Instruction) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("browser_handoff payload requires browser_tab_id, origin, and instruction.")
	}
	return structToCanonicalMap(p)
}

func validateBrowserWritePayload(raw map[string]any) (map[string]any, error) {
	var p browserWriteInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	if strings.TrimSpace(p.BrowserTabID) == "" || strings.TrimSpace(p.Origin) == "" || strings.TrimSpace(p.ActionSummary) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("browser_write payload requires browser_tab_id, origin, and action_summary.")
	}
	if p.ActionArgs == nil {
		p.ActionArgs = map[string]any{}
	}
	return structToCanonicalMap(p)
}

func validateComputerForegroundPayload(raw map[string]any) (map[string]any, error) {
	var p computerForegroundInboxPayload
	if err := decodeStrictMap(raw, &p); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	if strings.TrimSpace(p.AppName) == "" || strings.TrimSpace(p.BundleID) == "" || strings.TrimSpace(p.ActionSummary) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("computer_foreground payload requires app_name, bundle_id, and action_summary.")
	}
	if p.RequiresForeground == nil {
		t := true
		p.RequiresForeground = &t
	}
	if p.ActionArgs == nil {
		p.ActionArgs = map[string]any{}
	}
	return structToCanonicalMap(p)
}

// ---- Resolution Validation & Normalization ----

// ValidateAndNormalizeResolution validates decision against kind and the stored
// payload, returning the resulting terminal InboxState, semantic Outcome, and
// normalized resolution JSON map.
func ValidateAndNormalizeResolution(
	kind InboxKind,
	storedPayload map[string]any,
	decision any,
	note *string,
) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	resMap, err := coerceResolutionMap(kind, decision, note)
	if err != nil {
		return "", "", nil, err
	}
	switch kind {
	case InboxKindCmd:
		return validateCmdResolution(resMap)
	case InboxKindBrowserWrite, InboxKindComputerForeground:
		return validateAllowDenyResolution(kind, resMap)
	case InboxKindChoice:
		return validateChoiceResolution(resMap, storedPayload)
	case InboxKindFail:
		return validateFailResolution(resMap)
	case InboxKindMemoryCandidate:
		return validateMemoryCandidateResolution(resMap)
	case InboxKindBrowserHandoff:
		return validateBrowserHandoffResolution(resMap)
	default:
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Unsupported inbox kind %q.", kind))
	}
}

func coerceResolutionMap(kind InboxKind, decision any, note *string) (map[string]any, error) {
	if decision == nil {
		return nil, errno.InboxInvalidResolution.WithMessage("Resolution decision is required.")
	}
	if text, ok := decision.(string); ok {
		return shorthandToMap(kind, text, note)
	}
	var m map[string]any
	if typed, ok := decision.(map[string]any); ok {
		m = make(map[string]any, len(typed)+2)
		for k, v := range typed {
			m[k] = v
		}
	} else {
		var err error
		m, err = structToCanonicalMap(decision)
		if err != nil {
			return nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid resolution format: %v", err))
		}
	}
	if providedKind, ok := m["kind"].(string); ok && providedKind != "" && InboxKind(providedKind) != kind {
		return nil, errno.InboxInvalidResolution.WithMessage(
			fmt.Sprintf("Resolution kind %q does not match inbox item kind %q.", providedKind, kind),
		)
	}
	m["kind"] = string(kind)
	if note != nil && m["note"] == nil {
		m["note"] = *note
	}
	return m, nil
}

func shorthandToMap(kind InboxKind, text string, note *string) (map[string]any, error) {
	lower := strings.ToLower(strings.TrimSpace(text))
	out := map[string]any{"kind": string(kind)}
	if note != nil {
		out["note"] = *note
	}
	switch kind {
	case InboxKindCmd, InboxKindBrowserWrite, InboxKindComputerForeground:
		switch lower {
		case "allow", "approved", "approve":
			out["decision"] = "allow"
			return out, nil
		case "deny", "denied", "reject", "rejected":
			out["decision"] = "deny"
			return out, nil
		}
	case InboxKindBrowserHandoff:
		switch lower {
		case "completed", "approved", "approve", "allow":
			out["action"] = "completed"
			return out, nil
		case "cancel", "denied", "deny", "dismissed":
			out["action"] = "cancel"
			return out, nil
		}
	case InboxKindFail:
		switch lower {
		case "retry":
			out["action"] = "retry"
			return out, nil
		case "mark_handled", "approved", "resolved":
			out["action"] = "mark_handled"
			return out, nil
		case "ignore", "dismissed", "dismiss":
			out["action"] = "ignore"
			return out, nil
		}
	case InboxKindMemoryCandidate:
		switch lower {
		case "accept", "approved", "approve":
			out["action"] = "accept"
			return out, nil
		case "reject", "denied", "deny":
			out["action"] = "reject"
			return out, nil
		}
	case InboxKindChoice:
		switch lower {
		case "dismissed", "dismiss", "cancel":
			out["decision"] = "dismissed"
			out["selected_option_ids"] = []string{}
			return out, nil
		}
	}
	return nil, errno.InboxInvalidResolution.WithMessage(
		fmt.Sprintf("Unsupported shorthand decision %q for inbox kind %q.", text, kind),
	)
}

func validateCmdResolution(raw map[string]any) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	var r struct {
		Kind          string  `json:"kind"`
		Decision      string  `json:"decision"`
		RememberScope string  `json:"remember_scope,omitempty"`
		Note          *string `json:"note,omitempty"`
	}
	if err := decodeStrictMap(raw, &r); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid cmd resolution: %v", err))
	}
	if r.Decision != "allow" && r.Decision != "deny" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("cmd resolution decision must be 'allow' or 'deny'.")
	}
	if r.RememberScope == "" {
		r.RememberScope = "once"
	}
	if _, ok := validRememberScopes[r.RememberScope]; !ok {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid remember_scope %q.", r.RememberScope))
	}
	state, outcome := InboxStateRejected, InboxOutcomeDenied
	if r.Decision == "allow" {
		state, outcome = InboxStateResolved, InboxOutcomeApproved
	}
	out, err := structToCanonicalMap(r)
	if err != nil {
		return "", "", nil, err
	}
	out["outcome"] = string(outcome)
	return state, outcome, out, nil
}

func validateAllowDenyResolution(kind InboxKind, raw map[string]any) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	var r struct {
		Kind     string  `json:"kind"`
		Decision string  `json:"decision"`
		Note     *string `json:"note,omitempty"`
	}
	if err := decodeStrictMap(raw, &r); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid %s resolution: %v", kind, err))
	}
	if r.Decision != "allow" && r.Decision != "deny" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("%s resolution decision must be 'allow' or 'deny'.", kind))
	}
	state, outcome := InboxStateRejected, InboxOutcomeDenied
	if r.Decision == "allow" {
		state, outcome = InboxStateResolved, InboxOutcomeApproved
	}
	out, err := structToCanonicalMap(r)
	if err != nil {
		return "", "", nil, err
	}
	out["outcome"] = string(outcome)
	return state, outcome, out, nil
}

func validateChoiceResolution(raw, storedPayload map[string]any) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	var r struct {
		Kind              string   `json:"kind"`
		Decision          string   `json:"decision,omitempty"`
		SelectedOptionIDs []string `json:"selected_option_ids,omitempty"`
		Note              *string  `json:"note,omitempty"`
	}
	if err := decodeStrictMap(raw, &r); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if r.Decision == "" {
		r.Decision = "selected"
	}
	if r.Decision != "selected" && r.Decision != "dismissed" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("choice resolution decision must be 'selected' or 'dismissed'.")
	}
	if r.Decision == "selected" {
		if err := validateSelectedChoiceOptions(r.SelectedOptionIDs, r.Note, storedPayload); err != nil {
			return "", "", nil, err
		}
	}
	if r.SelectedOptionIDs == nil {
		r.SelectedOptionIDs = []string{}
	}
	state, outcome := InboxStateIgnored, InboxOutcomeDismissed
	if r.Decision == "selected" {
		state, outcome = InboxStateResolved, InboxOutcomeSelected
	}
	out, err := structToCanonicalMap(r)
	if err != nil {
		return "", "", nil, err
	}
	out["outcome"] = string(outcome)
	return state, outcome, out, nil
}

func validateSelectedChoiceOptions(selected []string, note *string, storedPayload map[string]any) error {
	if len(selected) == 0 {
		return errno.InboxInvalidResolution.WithMessage("At least one option must be selected when resolving a 'choice' item.")
	}
	multiSelect, _ := storedPayload["multi_select"].(bool)
	if !multiSelect && len(selected) > 1 {
		return errno.InboxInvalidResolution.WithMessage("Multiple options selected for a single-select 'choice' item.")
	}
	validIDs := extractChoiceOptionIDs(storedPayload)
	for _, optID := range selected {
		if _, ok := validIDs[optID]; !ok {
			return errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Selected option id %q is not present in choice options.", optID))
		}
	}
	allowNote := true
	if rawAllow, ok := storedPayload["allow_note"].(bool); ok {
		allowNote = rawAllow
	}
	if note != nil && strings.TrimSpace(*note) != "" && !allowNote {
		return errno.InboxInvalidResolution.WithMessage("Notes are not permitted for this 'choice' item.")
	}
	return nil
}

func extractChoiceOptionIDs(storedPayload map[string]any) map[string]struct{} {
	ids := make(map[string]struct{})
	rawOpts, ok := storedPayload["options"].([]any)
	if !ok {
		return ids
	}
	for _, entry := range rawOpts {
		if m, ok := entry.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				ids[id] = struct{}{}
			}
		}
	}
	return ids
}

func validateFailResolution(raw map[string]any) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	var r struct {
		Kind   string  `json:"kind"`
		Action string  `json:"action"`
		Note   *string `json:"note,omitempty"`
	}
	if err := decodeStrictMap(raw, &r); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid fail resolution: %v", err))
	}
	if r.Action != "retry" && r.Action != "mark_handled" && r.Action != "ignore" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("fail resolution action must be 'retry', 'mark_handled', or 'ignore'.")
	}
	state, outcome := InboxStateResolved, InboxOutcomeApproved
	if r.Action == "ignore" {
		state, outcome = InboxStateIgnored, InboxOutcomeDismissed
	}
	out, err := structToCanonicalMap(r)
	if err != nil {
		return "", "", nil, err
	}
	out["outcome"] = string(outcome)
	return state, outcome, out, nil
}

func validateMemoryCandidateResolution(raw map[string]any) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	var r struct {
		Kind       string  `json:"kind"`
		Action     string  `json:"action"`
		EditedBody *string `json:"edited_body,omitempty"`
		Note       *string `json:"note,omitempty"`
	}
	if err := decodeStrictMap(raw, &r); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid memory_candidate resolution: %v", err))
	}
	if r.Action != "accept" && r.Action != "edit_accept" && r.Action != "reject" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("memory_candidate action must be 'accept', 'edit_accept', or 'reject'.")
	}
	if r.Action == "edit_accept" && (r.EditedBody == nil || strings.TrimSpace(*r.EditedBody) == "") {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("'edited_body' is required when action is 'edit_accept'.")
	}
	state, outcome := InboxStateResolved, InboxOutcomeApproved
	if r.Action == "reject" {
		state, outcome = InboxStateRejected, InboxOutcomeDenied
	}
	out, err := structToCanonicalMap(r)
	if err != nil {
		return "", "", nil, err
	}
	out["outcome"] = string(outcome)
	return state, outcome, out, nil
}

func validateBrowserHandoffResolution(raw map[string]any) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	var r struct {
		Kind   string  `json:"kind"`
		Action string  `json:"action"`
		Note   *string `json:"note,omitempty"`
	}
	if err := decodeStrictMap(raw, &r); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid browser_handoff resolution: %v", err))
	}
	if r.Action != "completed" && r.Action != "cancel" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("browser_handoff action must be 'completed' or 'cancel'.")
	}
	state, outcome := InboxStateRejected, InboxOutcomeDenied
	if r.Action == "completed" {
		state, outcome = InboxStateResolved, InboxOutcomeApproved
	}
	out, err := structToCanonicalMap(r)
	if err != nil {
		return "", "", nil, err
	}
	out["outcome"] = string(outcome)
	return state, outcome, out, nil
}
