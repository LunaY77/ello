package bot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ValidateAndNormalizeResolution validates decision against kind and the stored
// payload, returning the resulting terminal InboxState, semantic Outcome, and
// normalized canonical resolution JSON.
func ValidateAndNormalizeResolution(
	kind InboxKind,
	storedPayload json.RawMessage,
	decision any,
	note *string,
) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	resRaw, err := coerceResolutionRaw(kind, decision, note)
	if err != nil {
		return "", "", nil, err
	}
	switch kind {
	case InboxKindCmd:
		return validateCmdResolution(resRaw)
	case InboxKindBrowserWrite, InboxKindComputerForeground:
		return validateAllowDenyResolution(kind, resRaw)
	case InboxKindChoice:
		return validateChoiceResolution(resRaw, storedPayload)
	case InboxKindFail:
		return validateFailResolution(resRaw)
	case InboxKindMemoryCandidate:
		return validateMemoryCandidateResolution(resRaw)
	case InboxKindBrowserHandoff:
		return validateBrowserHandoffResolution(resRaw)
	default:
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Unsupported inbox kind %q.", kind))
	}
}

func coerceResolutionRaw(kind InboxKind, decision any, note *string) (json.RawMessage, error) {
	if decision == nil {
		return nil, errno.InboxInvalidResolution.WithMessage("Resolution decision is required.")
	}
	if text, ok := decision.(string); ok {
		return shorthandToRaw(kind, text, note)
	}
	rawBytes, err := marshalResolutionInput(decision)
	if err != nil {
		return nil, err
	}
	fields, err := parseResolutionObjectFields(rawBytes)
	if err != nil {
		return nil, err
	}
	if err := validateAndStampResolutionKind(fields, kind); err != nil {
		return nil, err
	}
	if err := stampResolutionNote(fields, note); err != nil {
		return nil, err
	}
	out, err := encodeJSONNoEscape(fields)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

func marshalResolutionInput(decision any) ([]byte, error) {
	switch d := decision.(type) {
	case json.RawMessage:
		return d, nil
	case []byte:
		return d, nil
	default:
		rawBytes, err := encodeJSONNoEscape(d)
		if err != nil {
			return nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid resolution format: %v", err))
		}
		return rawBytes, nil
	}
}

func parseResolutionObjectFields(rawBytes []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errno.InboxInvalidResolution.WithMessage("Resolution decision must be a JSON object or shorthand string.")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid resolution format: %v", err))
	}
	return fields, nil
}

func validateAndStampResolutionKind(fields map[string]json.RawMessage, kind InboxKind) error {
	for k := range fields {
		if k != "kind" && strings.EqualFold(k, "kind") {
			return errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("json: unknown field %q", k))
		}
	}
	if rawKind, hasKind := fields["kind"]; hasKind {
		kt := bytes.TrimSpace(rawKind)
		if len(kt) == 0 || kt[0] != '"' {
			return errno.InboxInvalidResolution.WithMessage("Resolution kind must be a non-null string.")
		}
		var providedKind string
		if err := json.Unmarshal(kt, &providedKind); err != nil {
			return errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid resolution kind: %v", err))
		}
		if providedKind != "" && InboxKind(providedKind) != kind {
			return errno.InboxInvalidResolution.WithMessage(
				fmt.Sprintf("Resolution kind %q does not match inbox item kind %q.", providedKind, kind),
			)
		}
	}
	kindJSON, err := encodeJSONNoEscape(string(kind))
	if err != nil {
		return err
	}
	fields["kind"] = json.RawMessage(kindJSON)
	return nil
}

func stampResolutionNote(fields map[string]json.RawMessage, note *string) error {
	if note == nil {
		return nil
	}
	if existing, hasNote := fields["note"]; !hasNote || isJSONNull(existing) {
		noteJSON, err := encodeJSONNoEscape(*note)
		if err != nil {
			return err
		}
		fields["note"] = json.RawMessage(noteJSON)
	}
	return nil
}

func shorthandToRaw(kind InboxKind, text string, note *string) (json.RawMessage, error) {
	lower := strings.ToLower(strings.TrimSpace(text))
	switch kind {
	case InboxKindCmd, InboxKindBrowserWrite, InboxKindComputerForeground:
		switch lower {
		case "allow", "approved", "approve":
			return encodeResolutionObj(struct {
				Kind     string  `json:"kind"`
				Decision string  `json:"decision"`
				Note     *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "allow", Note: note})
		case "deny", "denied", "reject", "rejected":
			return encodeResolutionObj(struct {
				Kind     string  `json:"kind"`
				Decision string  `json:"decision"`
				Note     *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "deny", Note: note})
		}
	case InboxKindBrowserHandoff:
		switch lower {
		case "completed", "approved", "approve", "allow":
			return encodeResolutionObj(struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "completed", Note: note})
		case "cancel", "denied", "deny", "dismissed":
			return encodeResolutionObj(struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "cancel", Note: note})
		}
	case InboxKindFail:
		if action, ok := mapFailShorthand(lower); ok {
			return encodeResolutionObj(struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: action, Note: note})
		}
	case InboxKindMemoryCandidate:
		if action, ok := mapMemoryCandidateShorthand(lower); ok {
			return encodeResolutionObj(struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: action, Note: note})
		}
	case InboxKindChoice:
		switch lower {
		case "dismissed", "dismiss", "cancel":
			return encodeResolutionObj(struct {
				Kind              string   `json:"kind"`
				Decision          string   `json:"decision"`
				SelectedOptionIDs []string `json:"selected_option_ids"`
				Note              *string  `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "dismissed", SelectedOptionIDs: []string{}, Note: note})
		}
	}
	return nil, errno.InboxInvalidResolution.WithMessage(
		fmt.Sprintf("Unsupported shorthand decision %q for inbox kind %q.", text, kind),
	)
}

func mapFailShorthand(lower string) (string, bool) {
	switch lower {
	case "retry":
		return "retry", true
	case "mark_handled", "approved", "resolved":
		return "mark_handled", true
	case "ignore", "dismissed", "dismiss":
		return "ignore", true
	default:
		return "", false
	}
}

func mapMemoryCandidateShorthand(lower string) (string, bool) {
	switch lower {
	case "accept", "approved", "approve":
		return "accept", true
	case "reject", "denied", "deny":
		return "reject", true
	default:
		return "", false
	}
}

func encodeResolutionObj(v any) (json.RawMessage, error) {
	b, err := encodeJSONNoEscape(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func validateCmdResolution(raw json.RawMessage) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind          string  `json:"kind"`
		Decision      string  `json:"decision"`
		RememberScope string  `json:"remember_scope,omitempty"`
		Note          *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid cmd resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "remember_scope"); err != nil {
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
	out, err := marshalCanonicalJSON(cmdResolutionNormalized{
		Kind:          r.Kind,
		Decision:      r.Decision,
		RememberScope: r.RememberScope,
		Note:          r.Note,
		Outcome:       outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

func validateAllowDenyResolution(kind InboxKind, raw json.RawMessage) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind     string  `json:"kind"`
		Decision string  `json:"decision"`
		Note     *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid %s resolution: %v", kind, err))
	}
	if err := rejectNullFields(fields, "kind", "decision"); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid %s resolution: %v", kind, err))
	}
	if r.Decision != "allow" && r.Decision != "deny" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("%s resolution decision must be 'allow' or 'deny'.", kind))
	}
	state, outcome := InboxStateRejected, InboxOutcomeDenied
	if r.Decision == "allow" {
		state, outcome = InboxStateResolved, InboxOutcomeApproved
	}
	out, err := marshalCanonicalJSON(allowDenyResolutionNormalized{
		Kind:     r.Kind,
		Decision: r.Decision,
		Note:     r.Note,
		Outcome:  outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

func validateChoiceResolution(raw, storedPayload json.RawMessage) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind              string   `json:"kind"`
		Decision          string   `json:"decision,omitempty"`
		SelectedOptionIDs []string `json:"selected_option_ids,omitempty"`
		Note              *string  `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "selected_option_ids"); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if err := rejectNonStringArrayElements(fields, "selected_option_ids"); err != nil {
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
	out, err := marshalCanonicalJSON(choiceResolutionNormalized{
		Kind:              r.Kind,
		Decision:          r.Decision,
		SelectedOptionIDs: r.SelectedOptionIDs,
		Note:              r.Note,
		Outcome:           outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

func validateSelectedChoiceOptions(selected []string, note *string, storedPayload json.RawMessage) error {
	if len(selected) == 0 {
		return errno.InboxInvalidResolution.WithMessage("At least one option must be selected when resolving a 'choice' item.")
	}
	var payload choiceInboxPayload
	if err := json.Unmarshal(storedPayload, &payload); err != nil {
		return errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Corrupted stored choice payload: %v", err))
	}
	if !payload.MultiSelect && len(selected) > 1 {
		return errno.InboxInvalidResolution.WithMessage("Multiple options selected for a single-select 'choice' item.")
	}
	validIDs := make(map[string]struct{}, len(payload.Options))
	for _, opt := range payload.Options {
		validIDs[opt.ID] = struct{}{}
	}
	for _, optID := range selected {
		if _, ok := validIDs[optID]; !ok {
			return errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Selected option id %q is not present in choice options.", optID))
		}
	}
	allowNote := true
	if payload.AllowNote != nil {
		allowNote = *payload.AllowNote
	}
	if note != nil && strings.TrimSpace(*note) != "" && !allowNote {
		return errno.InboxInvalidResolution.WithMessage("Notes are not permitted for this 'choice' item.")
	}
	return nil
}

func validateFailResolution(raw json.RawMessage) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind   string  `json:"kind"`
		Action string  `json:"action"`
		Note   *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid fail resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "action"); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid fail resolution: %v", err))
	}
	if r.Action != "retry" && r.Action != "mark_handled" && r.Action != "ignore" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("fail resolution action must be 'retry', 'mark_handled', or 'ignore'.")
	}
	state, outcome := InboxStateResolved, InboxOutcomeApproved
	if r.Action == "ignore" {
		state, outcome = InboxStateIgnored, InboxOutcomeDismissed
	}
	out, err := marshalCanonicalJSON(failResolutionNormalized{
		Kind:    r.Kind,
		Action:  r.Action,
		Note:    r.Note,
		Outcome: outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

func validateMemoryCandidateResolution(raw json.RawMessage) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind       string  `json:"kind"`
		Action     string  `json:"action"`
		EditedBody *string `json:"edited_body,omitempty"`
		Note       *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid memory_candidate resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "action"); err != nil {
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
	out, err := marshalCanonicalJSON(memoryCandidateResolutionNormalized{
		Kind:       r.Kind,
		Action:     r.Action,
		EditedBody: r.EditedBody,
		Note:       r.Note,
		Outcome:    outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

func validateBrowserHandoffResolution(raw json.RawMessage) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind   string  `json:"kind"`
		Action string  `json:"action"`
		Note   *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid browser_handoff resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "action"); err != nil {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage(fmt.Sprintf("Invalid browser_handoff resolution: %v", err))
	}
	if r.Action != "completed" && r.Action != "cancel" {
		return "", "", nil, errno.InboxInvalidResolution.WithMessage("browser_handoff action must be 'completed' or 'cancel'.")
	}
	state, outcome := InboxStateRejected, InboxOutcomeDenied
	if r.Action == "completed" {
		state, outcome = InboxStateResolved, InboxOutcomeApproved
	}
	out, err := marshalCanonicalJSON(browserHandoffResolutionNormalized{
		Kind:    r.Kind,
		Action:  r.Action,
		Note:    r.Note,
		Outcome: outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}
