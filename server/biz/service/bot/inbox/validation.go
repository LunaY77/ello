package inbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	// MaxChoiceResolutionAttachments bounds attachments per choice resolution.
	MaxChoiceResolutionAttachments = 32
	// MaxAttachmentRefBytes bounds each serialized attachment reference length.
	MaxAttachmentRefBytes = 512
)

var safeAttachmentSegmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidateAttachmentRefs strictly validates attachment references submitted
// with a choice resolution (either canonical work item attachment URIs
// `/v1/items/<item_id>/attachments/<filename>` or bare safe filenames/IDs).
// It rejects empty strings, whitespace padding, control bytes, path traversal,
// URL schemes/queries/fragments, Windows extended prefixes, drive-relative
// paths, NTFS alternate data streams, trailing dots/spaces, and Windows
// reserved device names. When expectedItemID is non-empty, `/v1/items/...` URIs
// must match expectedItemID to prevent cross-item attachment smuggling.
func ValidateAttachmentRefs(raw []string, expectedItemID string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	if len(raw) > MaxChoiceResolutionAttachments {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments exceeds maximum count of %d.", MaxChoiceResolutionAttachments),
		)
	}
	cleanExpected := strings.TrimSpace(expectedItemID)
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for i, entry := range raw {
		if err := validateSingleAttachmentRef(entry, cleanExpected, i); err != nil {
			return nil, err
		}
		if _, dup := seen[entry]; dup {
			continue
		}
		seen[entry] = struct{}{}
		out = append(out, entry)
	}
	return out, nil
}

func validateSingleAttachmentRef(entry, expectedItemID string, idx int) error {
	if entry == "" || strings.TrimSpace(entry) != entry {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] must be a non-empty attachment reference without leading or trailing whitespace.", idx),
		)
	}
	if len(entry) > MaxAttachmentRefBytes {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] exceeds maximum length of %d bytes.", idx, MaxAttachmentRefBytes),
		)
	}
	for j := 0; j < len(entry); j++ {
		if entry[j] < 0x20 || entry[j] == 0x7f {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("attachments[%d] contains forbidden control characters.", idx),
			)
		}
	}
	if strings.ContainsAny(entry, `\?#:`) ||
		safefs.HasExtendedOrNTPrefix(entry) ||
		safefs.IsWindowsDriveRelative(entry) ||
		safefs.HasNTFSADS(entry) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] contains forbidden path or URI characters.", idx),
		)
	}
	if strings.HasPrefix(entry, "/") {
		parts := strings.Split(entry, "/")
		if len(parts) != 6 || parts[0] != "" || parts[1] != "v1" || parts[2] != "items" || parts[4] != "attachments" {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("attachments[%d] must match /v1/items/<item_id>/attachments/<filename> or a safe attachment filename.", idx),
			)
		}
		if err := validateSafeAttachmentSegment(parts[3], "item_id", idx); err != nil {
			return err
		}
		if err := validateSafeAttachmentSegment(parts[5], "filename", idx); err != nil {
			return err
		}
		if expectedItemID != "" && parts[3] != expectedItemID {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("attachments[%d] references work item %q instead of target work item %q.", idx, parts[3], expectedItemID),
			)
		}
		return nil
	}
	if strings.ContainsRune(entry, '/') {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] must be a safe attachment filename or /v1/items/<item_id>/attachments/<filename> URI.", idx),
		)
	}
	return validateSafeAttachmentSegment(entry, "filename", idx)
}

func validateSafeAttachmentSegment(seg, label string, idx int) error {
	if seg == "" || seg == "." || seg == ".." || !safeAttachmentSegmentRe.MatchString(seg) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] has invalid %s %q.", idx, label, seg),
		)
	}
	if safefs.HasTrailingDotOrSpace(seg) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] has forbidden trailing dot or space in %s %q.", idx, label, seg),
		)
	}
	if safefs.IsWindowsReservedDeviceName(seg) {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("attachments[%d] uses forbidden Windows reserved device name %q.", idx, seg),
		)
	}
	return nil
}

type cmdPayload struct {
	Tool          string          `json:"tool"`
	CommandOrArgs json.RawMessage `json:"command_or_args"`
	CWD           *string         `json:"cwd,omitempty"`
	RiskLevel     string          `json:"risk_level,omitempty"`
	ReadVersion   *string         `json:"read_version,omitempty"`
	TargetPaths   []string        `json:"target_paths"`
	Reason        *string         `json:"reason,omitempty"`
}

type choicePayload struct {
	ItemID      *string        `json:"item_id,omitempty"`
	WorkItemID  *string        `json:"work_item_id,omitempty"`
	CommentID   *string        `json:"comment_id,omitempty"`
	Question    string         `json:"question"`
	Context     *string        `json:"context,omitempty"`
	Recommended *string        `json:"recommended,omitempty"`
	MultiSelect bool           `json:"multi_select"`
	Options     []ChoiceOption `json:"options"`
	AllowNote   *bool          `json:"allow_note,omitempty"`
}

type failPayload struct {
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

type memoryCandidatePayload struct {
	BotID           string   `json:"bot_id"`
	TopicName       string   `json:"topic_name"`
	ProposedDiff    string   `json:"proposed_diff"`
	SourceSessionID *string  `json:"source_session_id,omitempty"`
	Confidence      *float64 `json:"confidence"`
}

type browserHandoffPayload struct {
	Reason             string  `json:"reason"`
	BrowserTabID       string  `json:"browser_tab_id"`
	Origin             string  `json:"origin"`
	Instruction        string  `json:"instruction"`
	Category           *string `json:"category,omitempty"`
	ReasonLabel        *string `json:"reason_label,omitempty"`
	TriggerAction      *string `json:"trigger_action,omitempty"`
	TriggerSelector    *string `json:"trigger_selector,omitempty"`
	MatchedRule        *string `json:"matched_rule,omitempty"`
	InitiatedByBotID   *string `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName *string `json:"initiated_by_bot_name,omitempty"`
	Domain             *string `json:"domain,omitempty"`
}

type browserWritePayload struct {
	BrowserTabID   string          `json:"browser_tab_id"`
	Origin         string          `json:"origin"`
	ActionSummary  string          `json:"action_summary"`
	TargetSelector *string         `json:"target_selector,omitempty"`
	ActionArgs     json.RawMessage `json:"action_args"`
}

type computerForegroundPayload struct {
	AppName            string          `json:"app_name"`
	BundleID           string          `json:"bundle_id"`
	ActionSummary      string          `json:"action_summary"`
	RequiresForeground *bool           `json:"requires_foreground,omitempty"`
	ActionArgs         json.RawMessage `json:"action_args"`
}

var (
	validRiskLevels            = map[string]struct{}{"L0": {}, "L1": {}, "L2": {}, "L3": {}}
	validFailureSources        = map[string]struct{}{"outbox": {}, "automation": {}, "run": {}, "harness": {}, "tos_violation": {}}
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
		return errors.New(`field "options" must be a JSON array of objects`)
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return fmt.Errorf(`field "options": %w`, err)
	}
	choiceOptAllowed := exactStructJSONTags(ChoiceOption{})
	for i, elem := range elems {
		et := bytes.TrimSpace(elem)
		if len(et) == 0 || et[0] != '{' {
			return fmt.Errorf(`field "options"[%d] must be a JSON object`, i)
		}
		var optFields map[string]json.RawMessage
		if err := json.Unmarshal(et, &optFields); err != nil {
			return fmt.Errorf(`field "options"[%d]: %w`, i, err)
		}
		if err := assertExactObjectKeys(optFields, choiceOptAllowed); err != nil {
			return fmt.Errorf(`field "options"[%d]: %w`, i, err)
		}
		if err := rejectNullFields(optFields, "id", "label", "recommended"); err != nil {
			return fmt.Errorf(`field "options"[%d]: %w`, i, err)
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
		return nil, errors.New(`field "action_args" must be a JSON object`)
	}
	canonical, err := canonicalizeJSON(current)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(canonical), nil
}

// ValidatePayload strictly validates raw JSON object payload fields for one of
// the 9 canonical Kind values (rejecting unknown fields, wrong-case keys, JSON
// null smuggling, and forbidden browser_page_id) and returns canonical sorted JSON.
func ValidatePayload(kind Kind, raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Payload JSON object is required for inbox kind %q.", kind))
	}
	if kind == KindBrowserHandoff || kind == KindBrowserWrite {
		var topFields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &topFields); err != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid %s payload: %v", kind, err))
		}
		for k := range topFields {
			if strings.EqualFold(k, "browser_page_id") {
				return nil, errno.ValidationError.WithMessage(
					"Use 'browser_tab_id' instead of forbidden 'browser_page_id'.",
				)
			}
		}
	}
	switch kind {
	case KindCmd:
		return validateCmdPayload(trimmed)
	case KindChoice:
		return validateChoicePayload(trimmed)
	case KindFail:
		return validateFailPayload(trimmed)
	case KindMemoryCandidate:
		return validateMemoryCandidatePayload(trimmed)
	case KindBrowserHandoff:
		return validateBrowserHandoffPayload(trimmed)
	case KindBrowserWrite:
		return validateBrowserWritePayload(trimmed)
	case KindComputerForeground:
		return validateComputerForegroundPayload(trimmed)
	case KindSoulEdit:
		return validateSoulEditPayload(trimmed)
	case KindBotOffer:
		return validateBotOfferPayload(trimmed)
	case KindPeerAsk:
		return validatePeerAskPayload(trimmed)
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported inbox kind %q.", kind))
	}
}

func validateCmdPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p cmdPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if err := rejectNullFields(fields, "tool", "command_or_args", "risk_level", "target_paths"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if err := rejectNonStringArrayElements(fields, "target_paths"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd payload: %v", err))
	}
	if strings.TrimSpace(p.Tool) == "" || len(bytes.TrimSpace(p.CommandOrArgs)) == 0 {
		return nil, errno.ValidationError.WithMessage("cmd payload requires tool and command_or_args.")
	}
	cmdTrimmed := bytes.TrimSpace(p.CommandOrArgs)
	switch cmdTrimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(cmdTrimmed, &s); err != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd command_or_args: %v", err))
		}
		if strings.TrimSpace(s) == "" {
			return nil, errno.ValidationError.WithMessage("cmd payload command_or_args string must not be blank.")
		}
		canon, err := EncodeJSONNoEscape(s)
		if err != nil {
			return nil, err
		}
		p.CommandOrArgs = json.RawMessage(canon)
	case '{':
		canon, err := canonicalizeJSON(cmdTrimmed)
		if err != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd command_or_args object: %v", err))
		}
		p.CommandOrArgs = json.RawMessage(canon)
	default:
		return nil, errno.ValidationError.WithMessage("cmd payload command_or_args must be a non-empty string or JSON object.")
	}
	if p.RiskLevel == "" {
		p.RiskLevel = "L2"
	}
	if _, ok := validRiskLevels[p.RiskLevel]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid risk_level %q.", p.RiskLevel))
	}
	if p.TargetPaths == nil {
		p.TargetPaths = []string{}
	}
	return MarshalCanonicalJSON(p)
}

func normalizeOptionalChoiceID(raw *string) *string {
	if raw == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func validateChoicePayload(raw json.RawMessage) (json.RawMessage, error) {
	var p choicePayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice payload: %v", err))
	}
	if err := rejectNullFields(fields, "question", "multi_select", "options", "allow_note"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice payload: %v", err))
	}
	if err := validateChoiceOptionRawEntries(fields); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice payload: %v", err))
	}
	if strings.TrimSpace(p.Question) == "" {
		return nil, errno.ValidationError.WithMessage("choice payload requires a non-empty question.")
	}
	if p.Options == nil {
		p.Options = []ChoiceOption{}
	}
	if p.MultiSelect && len(p.Options) < 2 {
		return nil, errno.ValidationError.WithMessage("multi_select choice payload requires at least 2 options.")
	}
	seen := make(map[string]struct{}, len(p.Options))
	for _, opt := range p.Options {
		if strings.TrimSpace(opt.ID) == "" || strings.TrimSpace(opt.Label) == "" {
			return nil, errno.ValidationError.WithMessage("Each choice option requires non-empty id and label.")
		}
		if _, dup := seen[opt.ID]; dup {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Duplicate choice option id %q.", opt.ID))
		}
		seen[opt.ID] = struct{}{}
	}
	p.ItemID = normalizeOptionalChoiceID(p.ItemID)
	p.WorkItemID = normalizeOptionalChoiceID(p.WorkItemID)
	p.CommentID = normalizeOptionalChoiceID(p.CommentID)
	if p.WorkItemID != nil && p.ItemID == nil {
		p.ItemID = p.WorkItemID
	} else if p.ItemID != nil && p.WorkItemID == nil {
		p.WorkItemID = p.ItemID
	}
	if p.AllowNote == nil {
		t := true
		p.AllowNote = &t
	}
	return MarshalCanonicalJSON(p)
}

func validateFailPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p failPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid fail payload: %v", err))
	}
	if err := rejectNullFields(fields, "failure_source", "ref_id", "error_code", "error_message", "retryable", "priority", "alert_type"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid fail payload: %v", err))
	}
	if _, ok := validFailureSources[p.FailureSource]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid failure_source %q.", p.FailureSource))
	}
	if strings.TrimSpace(p.RefID) == "" || strings.TrimSpace(p.ErrorCode) == "" || strings.TrimSpace(p.ErrorMessage) == "" {
		return nil, errno.ValidationError.WithMessage("fail payload requires ref_id, error_code, and error_message.")
	}
	if p.Priority == "" {
		p.Priority = "normal"
	}
	if _, ok := validFailPriorities[p.Priority]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid fail priority %q.", p.Priority))
	}
	if p.AlertType == "" {
		p.AlertType = "generic"
	}
	if _, ok := validFailAlertTypes[p.AlertType]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid fail alert_type %q.", p.AlertType))
	}
	return MarshalCanonicalJSON(p)
}

func validateMemoryCandidatePayload(raw json.RawMessage) (json.RawMessage, error) {
	var p memoryCandidatePayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory_candidate payload: %v", err))
	}
	if err := rejectNullFields(fields, "bot_id", "topic_name", "proposed_diff", "confidence"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory_candidate payload: %v", err))
	}
	if strings.TrimSpace(p.BotID) == "" || strings.TrimSpace(p.TopicName) == "" || strings.TrimSpace(p.ProposedDiff) == "" {
		return nil, errno.ValidationError.WithMessage("memory_candidate payload requires bot_id, topic_name, and proposed_diff.")
	}
	if p.Confidence == nil || math.IsNaN(*p.Confidence) || math.IsInf(*p.Confidence, 0) || *p.Confidence < 0.0 || *p.Confidence > 1.0 {
		return nil, errno.ValidationError.WithMessage("memory_candidate payload requires confidence in [0.0, 1.0].")
	}
	return MarshalCanonicalJSON(p)
}

func validateBrowserHandoffPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p browserHandoffPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_handoff payload: %v", err))
	}
	if err := rejectNullFields(fields,
		"reason", "browser_tab_id", "origin", "instruction",
		"category", "reason_label", "trigger_action", "trigger_selector",
		"matched_rule", "initiated_by_bot_id", "initiated_by_bot_name", "domain",
	); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_handoff payload: %v", err))
	}
	if _, ok := validBrowserHandoffReasons[p.Reason]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_handoff reason %q.", p.Reason))
	}
	if strings.TrimSpace(p.BrowserTabID) == "" || strings.TrimSpace(p.Origin) == "" || strings.TrimSpace(p.Instruction) == "" {
		return nil, errno.ValidationError.WithMessage("browser_handoff payload requires browser_tab_id, origin, and instruction.")
	}
	return MarshalCanonicalJSON(p)
}

func validateBrowserWritePayload(raw json.RawMessage) (json.RawMessage, error) {
	var p browserWritePayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	if err := rejectNullFields(fields, "browser_tab_id", "origin", "action_summary", "action_args"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	if strings.TrimSpace(p.BrowserTabID) == "" || strings.TrimSpace(p.Origin) == "" || strings.TrimSpace(p.ActionSummary) == "" {
		return nil, errno.ValidationError.WithMessage("browser_write payload requires browser_tab_id, origin, and action_summary.")
	}
	args, err := normalizeActionArgsField(fields, p.ActionArgs)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_write payload: %v", err))
	}
	p.ActionArgs = args
	return MarshalCanonicalJSON(p)
}

func validateComputerForegroundPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p computerForegroundPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	if err := rejectNullFields(fields, "app_name", "bundle_id", "action_summary", "requires_foreground", "action_args"); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	if strings.TrimSpace(p.AppName) == "" || strings.TrimSpace(p.BundleID) == "" || strings.TrimSpace(p.ActionSummary) == "" {
		return nil, errno.ValidationError.WithMessage("computer_foreground payload requires app_name, bundle_id, and action_summary.")
	}
	if p.RequiresForeground == nil {
		t := true
		p.RequiresForeground = &t
	}
	args, err := normalizeActionArgsField(fields, p.ActionArgs)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer_foreground payload: %v", err))
	}
	p.ActionArgs = args
	return MarshalCanonicalJSON(p)
}

func validateSoulEditPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p SoulEditPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid soul_edit payload: %v", err))
	}
	if err := rejectNullFields(fields,
		"bot_id", "bot_name", "base_revision", "base_sha256", "proposed_sha256",
		"old_content", "proposed_content", "unified_diff",
		"added_lines", "removed_lines",
	); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid soul_edit payload: %v", err))
	}
	if strings.TrimSpace(p.BotID) == "" || strings.TrimSpace(p.BaseSHA256) == "" ||
		strings.TrimSpace(p.ProposedSHA256) == "" || strings.TrimSpace(p.ProposedContent) == "" {
		return nil, errno.ValidationError.WithMessage("soul_edit payload requires bot_id, base_sha256, proposed_sha256, and proposed_content.")
	}
	if p.AddedLines < 0 || p.RemovedLines < 0 {
		return nil, errno.ValidationError.WithMessage("soul_edit payload added_lines and removed_lines must be >= 0.")
	}
	return MarshalCanonicalJSON(p)
}

func validateBotOfferPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p BotOfferPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid bot_offer payload: %v", err))
	}
	if err := rejectNullFields(fields,
		"offer_id", "proposer_bot_id", "proposer_bot_name", "proposal", "offered_at",
	); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid bot_offer payload: %v", err))
	}
	if strings.TrimSpace(p.OfferID) == "" || strings.TrimSpace(p.ProposerBotID) == "" ||
		strings.TrimSpace(p.Proposal.Name) == "" {
		return nil, errno.ValidationError.WithMessage("bot_offer payload requires offer_id, proposer_bot_id, and proposal.name.")
	}
	if p.Proposal.ProjectIDs == nil {
		p.Proposal.ProjectIDs = []string{}
	}
	if p.Proposal.ConnectorIDs == nil {
		p.Proposal.ConnectorIDs = []string{}
	}
	return MarshalCanonicalJSON(p)
}

func validatePeerAskPayload(raw json.RawMessage) (json.RawMessage, error) {
	var p PeerAskPayload
	fields, err := decodeStrictJSONObject(raw, &p)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer_ask payload: %v", err))
	}
	if err := rejectNullFields(fields,
		"peer_link_id", "peer_id", "peer_server_id", "peer_name", "peer_fingerprint",
		"remote_bot_name", "request_kind", "target_bot_id", "target_bot_name", "subject", "preview",
	); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer_ask payload: %v", err))
	}
	if strings.TrimSpace(p.PeerLinkID) == "" || strings.TrimSpace(p.PeerID) == "" ||
		strings.TrimSpace(p.PeerServerID) == "" || strings.TrimSpace(p.PeerFingerprint) == "" ||
		strings.TrimSpace(p.RequestKind) == "" || strings.TrimSpace(p.TargetBotID) == "" {
		return nil, errno.ValidationError.WithMessage(
			"peer_ask payload requires peer_link_id, peer_id, peer_server_id, peer_fingerprint, request_kind, and target_bot_id.",
		)
	}
	return MarshalCanonicalJSON(p)
}

// ValidateAndNormalizeResolution validates decision against kind and the stored
// payload, returning the resulting terminal State, semantic ResolutionOutcome,
// and normalized canonical resolution JSON.
func ValidateAndNormalizeResolution(
	kind Kind,
	storedPayload json.RawMessage,
	decision any,
	note *string,
) (State, ResolutionOutcome, json.RawMessage, error) {
	resRaw, err := coerceResolutionRaw(kind, decision, note)
	if err != nil {
		return "", "", nil, err
	}
	switch kind {
	case KindCmd:
		return validateCmdResolution(resRaw)
	case KindBrowserWrite, KindComputerForeground:
		return validateAllowDenyResolution(kind, resRaw)
	case KindChoice:
		return validateChoiceResolution(resRaw, storedPayload)
	case KindFail:
		return validateFailResolution(resRaw)
	case KindMemoryCandidate:
		return validateMemoryCandidateResolution(resRaw)
	case KindBrowserHandoff:
		return validateBrowserHandoffResolution(resRaw)
	case KindSoulEdit:
		return validateSoulEditResolution(resRaw)
	case KindBotOffer:
		return validateBotOfferResolution(resRaw)
	case KindPeerAsk:
		return validatePeerAskResolution(resRaw)
	default:
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported inbox kind %q.", kind))
	}
}

func coerceResolutionRaw(kind Kind, decision any, note *string) (json.RawMessage, error) {
	if decision == nil {
		return nil, errno.ValidationError.WithMessage("Resolution decision is required.")
	}
	if text, ok := decision.(string); ok {
		return shorthandToRaw(kind, text, note)
	}
	var rawBytes []byte
	switch d := decision.(type) {
	case json.RawMessage:
		rawBytes = d
	case []byte:
		rawBytes = d
	default:
		var err error
		rawBytes, err = EncodeJSONNoEscape(d)
		if err != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid resolution format: %v", err))
		}
	}

	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errno.ValidationError.WithMessage("Resolution decision must be a JSON object or shorthand string.")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid resolution format: %v", err))
	}

	// Reject case-variant "kind" smuggling before stamping canonical kind.
	for k := range fields {
		if k != "kind" && strings.EqualFold(k, "kind") {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q", k))
		}
	}
	if rawKind, hasKind := fields["kind"]; hasKind {
		kt := bytes.TrimSpace(rawKind)
		if len(kt) == 0 || kt[0] != '"' {
			return nil, errno.ValidationError.WithMessage("Resolution kind must be a non-null string.")
		}
		var providedKind string
		if err := json.Unmarshal(kt, &providedKind); err != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid resolution kind: %v", err))
		}
		if providedKind != "" && Kind(providedKind) != kind {
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("Resolution kind %q does not match inbox item kind %q.", providedKind, kind),
			)
		}
	}
	kindJSON, err := EncodeJSONNoEscape(string(kind))
	if err != nil {
		return nil, err
	}
	fields["kind"] = json.RawMessage(kindJSON)

	if note != nil {
		if existing, hasNote := fields["note"]; !hasNote || isJSONNull(existing) {
			noteJSON, err := EncodeJSONNoEscape(*note)
			if err != nil {
				return nil, err
			}
			fields["note"] = json.RawMessage(noteJSON)
		}
	}
	out, err := EncodeJSONNoEscape(fields)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

func shorthandToRaw(kind Kind, text string, note *string) (json.RawMessage, error) {
	lower := strings.ToLower(strings.TrimSpace(text))
	var obj any
	switch kind {
	case KindCmd, KindBrowserWrite, KindComputerForeground, KindSoulEdit, KindBotOffer:
		switch lower {
		case "allow", "approved", "approve", "accept", "accepted":
			obj = struct {
				Kind     string  `json:"kind"`
				Decision string  `json:"decision"`
				Note     *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "allow", Note: note}
		case "deny", "denied", "reject", "rejected", "dismiss", "dismissed":
			obj = struct {
				Kind     string  `json:"kind"`
				Decision string  `json:"decision"`
				Note     *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "deny", Note: note}
		}
	case KindBrowserHandoff:
		switch lower {
		case "completed", "approved", "approve", "allow":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "completed", Note: note}
		case "cancel", "denied", "deny", "dismissed":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "cancel", Note: note}
		}
	case KindFail:
		switch lower {
		case "retry":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "retry", Note: note}
		case "mark_handled", "approved", "resolved":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "mark_handled", Note: note}
		case "ignore", "dismissed", "dismiss":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "ignore", Note: note}
		}
	case KindMemoryCandidate:
		switch lower {
		case "accept", "approved", "approve":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "accept", Note: note}
		case "reject", "denied", "deny":
			obj = struct {
				Kind   string  `json:"kind"`
				Action string  `json:"action"`
				Note   *string `json:"note,omitempty"`
			}{Kind: string(kind), Action: "reject", Note: note}
		}
	case KindChoice:
		switch lower {
		case "dismissed", "dismiss", "cancel":
			obj = struct {
				Kind              string   `json:"kind"`
				Decision          string   `json:"decision"`
				SelectedOptionIDs []string `json:"selected_option_ids"`
				Note              *string  `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "dismissed", SelectedOptionIDs: []string{}, Note: note}
		}
	case KindPeerAsk:
		switch lower {
		case "allow", "allow_once", "approved", "approve", "accept", "accepted":
			obj = struct {
				Kind     string  `json:"kind"`
				Decision string  `json:"decision"`
				Note     *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "allow_once", Note: note}
		case "always_allow", "always":
			obj = struct {
				Kind          string  `json:"kind"`
				Decision      string  `json:"decision"`
				RememberScope string  `json:"remember_scope"`
				Note          *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "always_allow", RememberScope: "always", Note: note}
		case "deny", "denied", "reject", "rejected", "dismiss", "dismissed":
			obj = struct {
				Kind     string  `json:"kind"`
				Decision string  `json:"decision"`
				Note     *string `json:"note,omitempty"`
			}{Kind: string(kind), Decision: "deny", Note: note}
		}
	}
	if obj == nil {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported shorthand decision %q for inbox kind %q.", text, kind),
		)
	}
	b, err := EncodeJSONNoEscape(obj)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func validateCmdResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind          string  `json:"kind"`
		Decision      string  `json:"decision"`
		RememberScope string  `json:"remember_scope,omitempty"`
		Note          *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "remember_scope"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid cmd resolution: %v", err))
	}
	if r.Decision != "allow" && r.Decision != "deny" {
		return "", "", nil, errno.ValidationError.WithMessage("cmd resolution decision must be 'allow' or 'deny'.")
	}
	if r.RememberScope == "" {
		r.RememberScope = "once"
	}
	if _, ok := validRememberScopes[r.RememberScope]; !ok {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid remember_scope %q.", r.RememberScope))
	}
	state, outcome := StateRejected, OutcomeDenied
	if r.Decision == "allow" {
		state, outcome = StateResolved, OutcomeApproved
	}
	out, err := MarshalCanonicalJSON(cmdResolutionNormalized{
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

func validateAllowDenyResolution(kind Kind, raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind          string  `json:"kind"`
		Decision      string  `json:"decision"`
		RememberScope string  `json:"remember_scope,omitempty"`
		Note          *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid %s resolution: %v", kind, err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "remember_scope"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid %s resolution: %v", kind, err))
	}
	if r.RememberScope != "" && r.RememberScope != "once" {
		return "", "", nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("High-risk %s approval does not allow persistent remember_scope %q; only \"once\" or omitted is permitted.", kind, r.RememberScope),
		)
	}
	if r.Decision != "allow" && r.Decision != "deny" {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("%s resolution decision must be 'allow' or 'deny'.", kind))
	}
	state, outcome := StateRejected, OutcomeDenied
	if r.Decision == "allow" {
		state, outcome = StateResolved, OutcomeApproved
	}
	out, err := MarshalCanonicalJSON(allowDenyResolutionNormalized{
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

// ExtractChoiceWorkItemID returns the bound work_item_id (or alternate alias
// item_id) recorded inside a stored choice Inbox payload, or "" when unbound.
func ExtractChoiceWorkItemID(storedPayload json.RawMessage) string {
	if len(bytes.TrimSpace(storedPayload)) == 0 {
		return ""
	}
	var cp struct {
		WorkItemID *string `json:"work_item_id"`
		ItemID     *string `json:"item_id"`
	}
	if err := json.Unmarshal(storedPayload, &cp); err != nil {
		return ""
	}
	if cp.WorkItemID != nil && strings.TrimSpace(*cp.WorkItemID) != "" {
		return strings.TrimSpace(*cp.WorkItemID)
	}
	if cp.ItemID != nil && strings.TrimSpace(*cp.ItemID) != "" {
		return strings.TrimSpace(*cp.ItemID)
	}
	return ""
}

func validateChoiceResolution(raw, storedPayload json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind              string   `json:"kind"`
		Decision          string   `json:"decision,omitempty"`
		SelectedOptionIDs []string `json:"selected_option_ids,omitempty"`
		Attachments       []string `json:"attachments,omitempty"`
		Note              *string  `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "selected_option_ids", "attachments"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if err := rejectNonStringArrayElements(fields, "selected_option_ids"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if err := rejectNonStringArrayElements(fields, "attachments"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid choice resolution: %v", err))
	}
	if len(r.Attachments) > 0 {
		expectedItemID := ExtractChoiceWorkItemID(storedPayload)
		cleanAttachments, aErr := ValidateAttachmentRefs(r.Attachments, expectedItemID)
		if aErr != nil {
			return "", "", nil, aErr
		}
		r.Attachments = cleanAttachments
	}
	if r.Decision == "" {
		r.Decision = "selected"
	}
	if r.Decision != "selected" && r.Decision != "dismissed" {
		return "", "", nil, errno.ValidationError.WithMessage("choice resolution decision must be 'selected' or 'dismissed'.")
	}
	if r.Decision == "selected" {
		normSelected, vErr := validateAndNormalizeSelectedChoiceOptions(r.SelectedOptionIDs, r.Note, r.Attachments, storedPayload)
		if vErr != nil {
			return "", "", nil, vErr
		}
		r.SelectedOptionIDs = normSelected
	}
	if r.SelectedOptionIDs == nil {
		r.SelectedOptionIDs = []string{}
	}
	state, outcome := StateIgnored, OutcomeDismissed
	if r.Decision == "selected" {
		state, outcome = StateResolved, OutcomeSelected
	}
	out, err := MarshalCanonicalJSON(choiceResolutionNormalized{
		Kind:              r.Kind,
		Decision:          r.Decision,
		SelectedOptionIDs: r.SelectedOptionIDs,
		Attachments:       r.Attachments,
		Note:              r.Note,
		Outcome:           outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

// validateAndNormalizeSelectedChoiceOptions validates selected option IDs
// against the stored choice payload, deduplicating multi-select submissions and
// sorting them into the canonical option-definition order.
func validateAndNormalizeSelectedChoiceOptions(
	selected []string,
	note *string,
	attachments []string,
	storedPayload json.RawMessage,
) ([]string, error) {
	var payload choicePayload
	if err := json.Unmarshal(storedPayload, &payload); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Corrupted stored choice payload: %v", err))
	}
	allowNote := true
	if payload.AllowNote != nil {
		allowNote = *payload.AllowNote
	}
	hasNote := note != nil && strings.TrimSpace(*note) != ""
	if hasNote && !allowNote {
		return nil, errno.ValidationError.WithMessage("Notes are not permitted for this 'choice' item.")
	}
	if len(selected) == 0 {
		if !hasNote && len(attachments) == 0 {
			return nil, errno.ValidationError.WithMessage("At least one selected option, free-form reply note, or attachment is required when resolving a 'choice' item.")
		}
		return []string{}, nil
	}
	if !payload.MultiSelect && len(selected) > 1 {
		return nil, errno.ValidationError.WithMessage("Multiple options selected for a single-select 'choice' item.")
	}
	validIDs := make(map[string]struct{}, len(payload.Options))
	for _, opt := range payload.Options {
		validIDs[opt.ID] = struct{}{}
	}
	picked := make(map[string]struct{}, len(selected))
	for _, rawOptID := range selected {
		optID := strings.TrimSpace(rawOptID)
		if _, ok := validIDs[optID]; !ok {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Selected option id %q is not present in choice options.", rawOptID))
		}
		picked[optID] = struct{}{}
	}
	// Preserve canonical option-definition order after deduplication so
	// downstream resolution digests, labels, and wake prompts are deterministic.
	normalized := make([]string, 0, len(picked))
	for _, opt := range payload.Options {
		if _, ok := picked[opt.ID]; ok {
			normalized = append(normalized, opt.ID)
		}
	}
	return normalized, nil
}

func validateFailResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind   string  `json:"kind"`
		Action string  `json:"action"`
		Note   *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid fail resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "action"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid fail resolution: %v", err))
	}
	if r.Action != "retry" && r.Action != "mark_handled" && r.Action != "ignore" {
		return "", "", nil, errno.ValidationError.WithMessage("fail resolution action must be 'retry', 'mark_handled', or 'ignore'.")
	}
	state, outcome := StateResolved, OutcomeApproved
	if r.Action == "ignore" {
		state, outcome = StateIgnored, OutcomeDismissed
	}
	out, err := MarshalCanonicalJSON(failResolutionNormalized{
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

func validateMemoryCandidateResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind       string  `json:"kind"`
		Action     string  `json:"action"`
		EditedBody *string `json:"edited_body,omitempty"`
		Note       *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory_candidate resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "action"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory_candidate resolution: %v", err))
	}
	if r.Action != "accept" && r.Action != "edit_accept" && r.Action != "reject" {
		return "", "", nil, errno.ValidationError.WithMessage("memory_candidate action must be 'accept', 'edit_accept', or 'reject'.")
	}
	if r.Action == "edit_accept" && (r.EditedBody == nil || strings.TrimSpace(*r.EditedBody) == "") {
		return "", "", nil, errno.ValidationError.WithMessage("'edited_body' is required when action is 'edit_accept'.")
	}
	state, outcome := StateResolved, OutcomeApproved
	if r.Action == "reject" {
		state, outcome = StateRejected, OutcomeDenied
	}
	out, err := MarshalCanonicalJSON(memoryCandidateResolutionNormalized{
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

func validateBrowserHandoffResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind   string  `json:"kind"`
		Action string  `json:"action"`
		Note   *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_handoff resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "action"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser_handoff resolution: %v", err))
	}
	if r.Action != "completed" && r.Action != "cancel" {
		return "", "", nil, errno.ValidationError.WithMessage("browser_handoff action must be 'completed' or 'cancel'.")
	}
	state, outcome := StateRejected, OutcomeDenied
	if r.Action == "completed" {
		state, outcome = StateResolved, OutcomeApproved
	}
	out, err := MarshalCanonicalJSON(browserHandoffResolutionNormalized{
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

func validateSoulEditResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind     string  `json:"kind"`
		Decision string  `json:"decision,omitempty"`
		Action   string  `json:"action,omitempty"`
		Force    bool    `json:"force,omitempty"`
		Note     *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid soul_edit resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "action", "force"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid soul_edit resolution: %v", err))
	}
	rawChoice := strings.ToLower(strings.TrimSpace(r.Decision))
	if rawChoice == "" {
		rawChoice = strings.ToLower(strings.TrimSpace(r.Action))
	} else if act := strings.ToLower(strings.TrimSpace(r.Action)); act != "" && normalizeSoulDecisionToken(act) != normalizeSoulDecisionToken(rawChoice) {
		return "", "", nil, errno.ValidationError.WithMessage("Conflicting decision and action for soul_edit resolution.")
	}
	normalized := normalizeSoulDecisionToken(rawChoice)
	if normalized == "" {
		return "", "", nil, errno.ValidationError.WithMessage("soul_edit resolution requires decision/action in 'allow', 'approve', 'deny', or 'reject'.")
	}
	state, outcome := StateRejected, OutcomeDenied
	if normalized == "allow" {
		state, outcome = StateResolved, OutcomeApproved
	}
	out, err := MarshalCanonicalJSON(soulEditResolutionNormalized{
		Kind:     r.Kind,
		Decision: normalized,
		Force:    r.Force,
		Note:     r.Note,
		Outcome:  outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

func normalizeSoulDecisionToken(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow", "approve", "approved":
		return "allow"
	case "deny", "reject", "rejected":
		return "deny"
	default:
		return ""
	}
}

func validateBotOfferResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind     string  `json:"kind"`
		Decision string  `json:"decision,omitempty"`
		Action   string  `json:"action,omitempty"`
		Note     *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid bot_offer resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "action"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid bot_offer resolution: %v", err))
	}
	rawChoice := strings.ToLower(strings.TrimSpace(r.Decision))
	if rawChoice == "" {
		rawChoice = strings.ToLower(strings.TrimSpace(r.Action))
	} else if act := strings.ToLower(strings.TrimSpace(r.Action)); act != "" && normalizeBotOfferDecisionToken(act) != normalizeBotOfferDecisionToken(rawChoice) {
		return "", "", nil, errno.ValidationError.WithMessage("Conflicting decision and action for bot_offer resolution.")
	}
	normalized := normalizeBotOfferDecisionToken(rawChoice)
	if normalized == "" {
		return "", "", nil, errno.ValidationError.WithMessage("bot_offer resolution requires decision/action in 'allow', 'approve', 'accept', 'deny', 'reject', or 'dismiss'.")
	}
	state, outcome, statusStr := StateRejected, OutcomeDenied, "rejected"
	actLower := strings.ToLower(strings.TrimSpace(r.Action))
	decLower := strings.ToLower(strings.TrimSpace(r.Decision))
	if normalized == "allow" {
		state, outcome, statusStr = StateApproved, OutcomeApproved, "accepted"
	} else if actLower == "dismiss" || actLower == "dismissed" || decLower == "dismiss" || decLower == "dismissed" {
		statusStr = "dismissed"
		outcome = OutcomeDismissed
	}
	out, err := MarshalCanonicalJSON(botOfferResolutionNormalized{
		Kind:     r.Kind,
		Decision: normalized,
		Status:   statusStr,
		Note:     r.Note,
		Outcome:  outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}

// ParseBotOfferResolutionIntent validates a kind="bot_offer" Inbox resolution
// decision using the canonical alias and conflict rules, returning the
// normalized action ("accept", "reject", or "dismiss") and optional trimmed note.
func ParseBotOfferResolutionIntent(decision any, fallbackNote *string) (string, *string, error) {
	_, _, normRaw, err := ValidateAndNormalizeResolution(KindBotOffer, nil, decision, fallbackNote)
	if err != nil {
		return "", nil, err
	}
	var parsed botOfferResolutionNormalized
	if uErr := json.Unmarshal(normRaw, &parsed); uErr != nil {
		return "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid bot_offer resolution: %v", uErr))
	}
	switch parsed.Status {
	case "accepted":
		return "accept", parsed.Note, nil
	case "dismissed":
		return "dismiss", parsed.Note, nil
	default:
		return "reject", parsed.Note, nil
	}
}

func normalizeBotOfferDecisionToken(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow", "approve", "approved", "accept", "accepted":
		return "allow"
	case "deny", "reject", "rejected", "dismiss", "dismissed":
		return "deny"
	default:
		return ""
	}
}

func validatePeerAskResolution(raw json.RawMessage) (State, ResolutionOutcome, json.RawMessage, error) {
	var r struct {
		Kind          string  `json:"kind"`
		Decision      string  `json:"decision"`
		RememberScope string  `json:"remember_scope,omitempty"`
		Note          *string `json:"note,omitempty"`
	}
	fields, err := decodeStrictJSONObject(raw, &r)
	if err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer_ask resolution: %v", err))
	}
	if err := rejectNullFields(fields, "kind", "decision", "remember_scope"); err != nil {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer_ask resolution: %v", err))
	}
	scope := strings.ToLower(strings.TrimSpace(r.RememberScope))
	if scope != "" && scope != "once" && scope != "always" {
		return "", "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer_ask remember_scope %q (allowed: once|always).", r.RememberScope))
	}
	dec := strings.ToLower(strings.TrimSpace(r.Decision))
	switch dec {
	case "allow", "allow_once":
		if scope == "always" {
			dec = "always_allow"
		} else {
			dec = "allow_once"
			scope = "once"
		}
	case "always_allow":
		scope = "always"
	case "deny":
		scope = ""
	default:
		return "", "", nil, errno.ValidationError.WithMessage(
			"peer_ask resolution decision must be 'allow', 'allow_once', 'always_allow', or 'deny'.",
		)
	}
	state, outcome := StateRejected, OutcomeDenied
	if dec != "deny" {
		state, outcome = StateResolved, OutcomeApproved
	}
	out, err := MarshalCanonicalJSON(peerAskResolutionNormalized{
		Kind:          r.Kind,
		Decision:      dec,
		RememberScope: scope,
		Note:          r.Note,
		Outcome:       outcome,
	})
	if err != nil {
		return "", "", nil, err
	}
	return state, outcome, json.RawMessage(out), nil
}
