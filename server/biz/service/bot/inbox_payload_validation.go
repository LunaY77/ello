package bot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

type cmdInboxPayload struct {
	Tool          string          `json:"tool"`
	CommandOrArgs json.RawMessage `json:"command_or_args"`
	CWD           *string         `json:"cwd,omitempty"`
	RiskLevel     string          `json:"risk_level,omitempty"`
	ReadVersion   *string         `json:"read_version,omitempty"`
	TargetPaths   []string        `json:"target_paths"`
	Reason        *string         `json:"reason,omitempty"`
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
	BrowserTabID   string          `json:"browser_tab_id"`
	Origin         string          `json:"origin"`
	ActionSummary  string          `json:"action_summary"`
	TargetSelector *string         `json:"target_selector,omitempty"`
	ActionArgs     json.RawMessage `json:"action_args"`
}

type computerForegroundInboxPayload struct {
	AppName            string          `json:"app_name"`
	BundleID           string          `json:"bundle_id"`
	ActionSummary      string          `json:"action_summary"`
	RequiresForeground *bool           `json:"requires_foreground,omitempty"`
	ActionArgs         json.RawMessage `json:"action_args"`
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

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func exactStructJSONTags(dst any) map[string]struct{} {
	t := reflect.TypeOf(dst)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	allowed := make(map[string]struct{}, t.NumField())
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		allowed[name] = struct{}{}
	}
	return allowed
}

func assertExactObjectKeys(fields map[string]json.RawMessage, allowed map[string]struct{}) error {
	for k := range fields {
		if _, ok := allowed[k]; !ok {
			return fmt.Errorf("json: unknown field %q", k)
		}
	}
	return nil
}

// decodeStrictJSONObject parses raw as a single JSON object (rejecting null,
// non-objects, unknown or wrong-case fields, and trailing data) and returns the
// raw top-level field map so callers can reject explicit JSON null smuggling.
func decodeStrictJSONObject(raw json.RawMessage, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("expected a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, err
	}
	if allowed := exactStructJSONTags(dst); len(allowed) > 0 {
		if err := assertExactObjectKeys(fields, allowed); err != nil {
			return nil, err
		}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing JSON data after object")
	}
	return fields, nil
}

func rejectNullFields(fields map[string]json.RawMessage, keys ...string) error {
	for _, k := range keys {
		if val, ok := fields[k]; ok && isJSONNull(val) {
			return fmt.Errorf("field %q must not be null", k)
		}
	}
	return nil
}

func rejectNonStringArrayElements(fields map[string]json.RawMessage, key string) error {
	val, ok := fields[key]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(val)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return fmt.Errorf("field %q must be a JSON array of strings", key)
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return fmt.Errorf("field %q must be a JSON array of strings: %w", key, err)
	}
	for i, elem := range elems {
		et := bytes.TrimSpace(elem)
		if len(et) == 0 || et[0] != '"' {
			return fmt.Errorf("field %q[%d] must be a string", key, i)
		}
	}
	return nil
}

func validateChoiceOptionRawEntries(fields map[string]json.RawMessage) error {
	val, ok := fields["options"]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(val)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return errors.New("field \"options\" must be a JSON array of objects")
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return fmt.Errorf("field \"options\": %w", err)
	}
	choiceOptAllowed := exactStructJSONTags(ChoiceOption{})
	for i, elem := range elems {
		et := bytes.TrimSpace(elem)
		if len(et) == 0 || et[0] != '{' {
			return fmt.Errorf("field \"options\"[%d] must be a JSON object", i)
		}
		var optFields map[string]json.RawMessage
		if err := json.Unmarshal(et, &optFields); err != nil {
			return fmt.Errorf("field \"options\"[%d]: %w", i, err)
		}
		if err := assertExactObjectKeys(optFields, choiceOptAllowed); err != nil {
			return fmt.Errorf("field \"options\"[%d]: %w", i, err)
		}
		if err := rejectNullFields(optFields, "id", "label", "recommended"); err != nil {
			return fmt.Errorf("field \"options\"[%d]: %w", i, err)
		}
	}
	return nil
}

func normalizeActionArgsField(fields map[string]json.RawMessage, current json.RawMessage) (json.RawMessage, error) {
	val, ok := fields["action_args"]
	if !ok {
		return json.RawMessage("{}"), nil
	}
	trimmed := bytes.TrimSpace(val)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("field \"action_args\" must be a JSON object")
	}
	canonical, err := canonicalizeJSON(current)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(canonical), nil
}

// ValidateInboxPayload strictly validates raw JSON object payload fields for one
// of the 7 canonical InboxKind values (rejecting unknown fields, JSON null
// smuggling, and forbidden browser_page_id) and returns canonical sorted JSON.
func ValidateInboxPayload(kind InboxKind, raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Payload JSON object is required for inbox kind %q.", kind))
	}
	if kind == InboxKindBrowserHandoff || kind == InboxKindBrowserWrite {
		var topFields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &topFields); err != nil {
			return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid %s payload: %v", kind, err))
		}
		for k := range topFields {
			if strings.EqualFold(k, "browser_page_id") {
				return nil, errno.InboxInvalidPayload.WithMessage(
					"Use 'browser_tab_id' instead of forbidden 'browser_page_id'.",
				)
			}
		}
	}
	switch kind {
	case InboxKindCmd:
		return validateCmdPayload(trimmed)
	case InboxKindChoice:
		return validateChoicePayload(trimmed)
	case InboxKindFail:
		return validateFailPayload(trimmed)
	case InboxKindMemoryCandidate:
		return validateMemoryCandidatePayload(trimmed)
	case InboxKindBrowserHandoff:
		return validateBrowserHandoffPayload(trimmed)
	case InboxKindBrowserWrite:
		return validateBrowserWritePayload(trimmed)
	case InboxKindComputerForeground:
		return validateComputerForegroundPayload(trimmed)
	default:
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Unsupported inbox kind %q.", kind))
	}
}

func validateCmdPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p cmdInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if err := rejectNullFields(fields, "tool", "command_or_args", "risk_level", "target_paths"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if err := rejectNonStringArrayElements(fields, "target_paths"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if strings.TrimSpace(p.Tool) == "" || len(bytes.TrimSpace(p.CommandOrArgs)) == 0 {
		return nil, errno.InboxInvalidPayload.WithMessage("cmd payload requires tool and command_or_args.")
	}
	cmdRaw, err := validateCmdCommandOrArgs(p.CommandOrArgs)
	if err != nil {
		return nil, err
	}
	p.CommandOrArgs = cmdRaw
	if p.RiskLevel == "" {
		p.RiskLevel = "L2"
	}
	if _, ok := validRiskLevels[p.RiskLevel]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid risk_level %q.", p.RiskLevel))
	}
	if p.TargetPaths == nil {
		p.TargetPaths = []string{}
	}
	return marshalCanonicalJSON(p)
}

func validateCmdCommandOrArgs(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errno.InboxInvalidPayload.WithMessage("cmd payload requires tool and command_or_args.")
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid cmd command_or_args: %v", err))
		}
		if strings.TrimSpace(s) == "" {
			return nil, errno.InboxInvalidPayload.WithMessage("cmd payload command_or_args string must not be blank.")
		}
		canon, err := encodeJSONNoEscape(s)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(canon), nil
	case '{':
		canon, err := canonicalizeJSON(trimmed)
		if err != nil {
			return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid cmd command_or_args object: %v", err))
		}
		return json.RawMessage(canon), nil
	default:
		return nil, errno.InboxInvalidPayload.WithMessage("cmd payload command_or_args must be a non-empty string or JSON object.")
	}
}

func validateChoicePayload(raw json.RawMessage) (json.RawMessage, error) {
	var p choiceInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid choice payload: %v", err))
	}
	if err := rejectNullFields(fields, "question", "multi_select", "options", "allow_note"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid choice payload: %v", err))
	}
	if err := validateChoiceOptionRawEntries(fields); err != nil {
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
	return marshalCanonicalJSON(p)
}

func validateFailPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p failInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid fail payload: %v", err))
	}
	if err := rejectNullFields(fields, "failure_source", "ref_id", "error_code", "error_message", "retryable", "priority", "alert_type"); err != nil {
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
	return marshalCanonicalJSON(p)
}

func validateMemoryCandidatePayload(raw json.RawMessage) (json.RawMessage, error) {
	var p memoryCandidateInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid memory_candidate payload: %v", err))
	}
	if err := rejectNullFields(fields, "bot_id", "topic_name", "proposed_diff", "confidence"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid memory_candidate payload: %v", err))
	}
	if strings.TrimSpace(p.BotID) == "" || strings.TrimSpace(p.TopicName) == "" || strings.TrimSpace(p.ProposedDiff) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("memory_candidate payload requires bot_id, topic_name, and proposed_diff.")
	}
	if p.Confidence == nil || math.IsNaN(*p.Confidence) || math.IsInf(*p.Confidence, 0) || *p.Confidence < 0.0 || *p.Confidence > 1.0 {
		return nil, errno.InboxInvalidPayload.WithMessage("memory_candidate payload requires confidence in [0.0, 1.0].")
	}
	return marshalCanonicalJSON(p)
}

func validateBrowserHandoffPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p browserHandoffInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_handoff payload: %v", err))
	}
	if err := rejectNullFields(fields, "reason", "browser_tab_id", "origin", "instruction"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_handoff payload: %v", err))
	}
	if _, ok := validBrowserHandoffReasons[p.Reason]; !ok {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_handoff reason %q.", p.Reason))
	}
	if strings.TrimSpace(p.BrowserTabID) == "" || strings.TrimSpace(p.Origin) == "" || strings.TrimSpace(p.Instruction) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("browser_handoff payload requires browser_tab_id, origin, and instruction.")
	}
	return marshalCanonicalJSON(p)
}

func validateBrowserWritePayload(raw json.RawMessage) (json.RawMessage, error) {
	var p browserWriteInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	if err := rejectNullFields(fields, "browser_tab_id", "origin", "action_summary", "action_args"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	if strings.TrimSpace(p.BrowserTabID) == "" || strings.TrimSpace(p.Origin) == "" || strings.TrimSpace(p.ActionSummary) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("browser_write payload requires browser_tab_id, origin, and action_summary.")
	}
	args, err := normalizeActionArgsField(fields, p.ActionArgs)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	p.ActionArgs = args
	return marshalCanonicalJSON(p)
}

func validateComputerForegroundPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p computerForegroundInboxPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	if err := rejectNullFields(fields, "app_name", "bundle_id", "action_summary", "requires_foreground", "action_args"); err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	if strings.TrimSpace(p.AppName) == "" || strings.TrimSpace(p.BundleID) == "" || strings.TrimSpace(p.ActionSummary) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("computer_foreground payload requires app_name, bundle_id, and action_summary.")
	}
	if p.RequiresForeground == nil {
		t := true
		p.RequiresForeground = &t
	}
	args, err := normalizeActionArgsField(fields, p.ActionArgs)
	if err != nil {
		return nil, errno.InboxInvalidPayload.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	p.ActionArgs = args
	return marshalCanonicalJSON(p)
}
