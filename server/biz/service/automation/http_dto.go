package automation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListProfilesRequest binds GET /v1/browser/profiles query parameters.
type ListProfilesRequest struct {
	ScopeKind *string `query:"scope_kind"`
}

// BrowserProfileListResponse is the JSON envelope for GET /v1/browser/profiles.
type BrowserProfileListResponse struct {
	Items []BrowserProfileView `json:"items"`
}

// CreateProfileRequest binds POST /v1/browser/profiles JSON body.
type CreateProfileRequest struct {
	Name         string              `json:"name"`
	ScopeKind    BrowserProfileScope `json:"scope_kind"`
	OwnerID      *string             `json:"owner_id"`
	PartitionKey *string             `json:"partition_key"`
	ProfileID    *string             `json:"profile_id"`
}

// ProfilePathRequest binds :profile_id path parameters.
type ProfilePathRequest struct {
	ProfileID string `path:"profile_id"`
}

// ListTabsRequest binds GET /v1/browser/tabs query parameters.
type ListTabsRequest struct {
	SessionID *string `query:"session_id"`
	ProjectID *string `query:"project_id"`
}

// BrowserTabListResponse is the JSON envelope for GET /v1/browser/tabs.
type BrowserTabListResponse struct {
	Items []BrowserTabView `json:"items"`
}

// CreateTabRequest binds POST /v1/browser/tabs JSON body.
type CreateTabRequest struct {
	ProfileID            string  `json:"profile_id"`
	SessionID            *string `json:"session_id"`
	ProjectID            *string `json:"project_id"`
	URL                  string  `json:"url"`
	Title                string  `json:"title"`
	IsPinned             bool    `json:"is_pinned"`
	OpenedBy             string  `json:"opened_by"`
	ComputerTarget       *string `json:"computer_target"`
	IsBackgroundWorkflow bool    `json:"is_background_workflow"`
	PreferredHostID      *string `json:"preferred_host_id"`
}

// TabPathRequest binds :browser_tab_id path parameters.
type TabPathRequest struct {
	BrowserTabID string `path:"browser_tab_id"`
}

// PatchTabRequest binds PATCH /v1/browser/tabs/:browser_tab_id.
type PatchTabRequest struct {
	BrowserTabID string           `path:"browser_tab_id"`
	URL          *string          `json:"url"`
	Title        *string          `json:"title"`
	HostKind     *BrowserHostKind `json:"host_kind"`
	IsPinned     *bool            `json:"is_pinned"`
	SessionID    *string          `json:"session_id"`
	ProjectID    *string          `json:"project_id"`
}

// DeleteTabRequest binds DELETE /v1/browser/tabs/:browser_tab_id.
type DeleteTabRequest struct {
	BrowserTabID string `path:"browser_tab_id"`
	Actor        string `query:"actor"`
	Force        bool   `query:"force"`
}

// TabActionHTTPRequest binds POST /v1/browser/tabs/:browser_tab_id/action.
type TabActionHTTPRequest struct {
	BrowserTabID          string                  `path:"browser_tab_id"`
	Action                BrowserActionKind       `json:"action"`
	URL                   *string                 `json:"url"`
	Selector              *string                 `json:"selector"`
	Ref                   *string                 `json:"ref"`
	Value                 *string                 `json:"value"`
	SecretRef             *SecretRef              `json:"secret_ref"`
	Key                   *string                 `json:"key"`
	ExpectURL             *string                 `json:"expect_url"`
	Delta                 *bool                   `json:"delta"`
	InteractiveOnly       *bool                   `json:"interactive_only"`
	Compact               *bool                   `json:"compact"`
	TimeoutMS             int                     `json:"timeout_ms"`
	Cursor                *CursorPosition         `json:"cursor"`
	ExtraArgs             *BrowserActionExtraArgs `json:"extra_args"`
	BotID                 string                  `json:"bot_id"`
	SessionID             *string                 `json:"session_id"`
	RunID                 *string                 `json:"run_id"`
	SessionPermissionMode permission.Mode         `json:"session_permission_mode"`
	BotPermissionMode     permission.Mode         `json:"bot_permission_mode"`
	AllowFullAccess       bool                    `json:"allow_full_access"`
	ComputerTarget        *string                 `json:"computer_target"`
	IsBackgroundWorkflow  bool                    `json:"is_background_workflow"`
	PreferredHostID       *string                 `json:"preferred_host_id"`
	Harness               session.HarnessID       `json:"harness"`
	Actor                 string                  `json:"actor"`
}

// ToDomain converts TabActionHTTPRequest into domain action and context structs.
func (r TabActionHTTPRequest) ToDomain() (BrowserActionRequest, BrowserExecutionContext) {
	return BrowserActionRequest{
		Action:          r.Action,
		URL:             r.URL,
		Selector:        r.Selector,
		Ref:             r.Ref,
		Value:           r.Value,
		SecretRef:       r.SecretRef,
		Key:             r.Key,
		ExpectURL:       r.ExpectURL,
		Delta:           r.Delta,
		InteractiveOnly: r.InteractiveOnly,
		Compact:         r.Compact,
		TimeoutMS:       r.TimeoutMS,
		Cursor:          r.Cursor,
		ExtraArgs:       r.ExtraArgs,
	}, BrowserExecutionContext{
		BotID:                 r.BotID,
		SessionID:             r.SessionID,
		RunID:                 r.RunID,
		SessionPermissionMode: r.SessionPermissionMode,
		BotPermissionMode:     r.BotPermissionMode,
		PermissionPolicy:      permission.Policy{AllowFullAccess: r.AllowFullAccess},
		ComputerTarget:        r.ComputerTarget,
		IsBackgroundWorkflow:  r.IsBackgroundWorkflow,
		PreferredHostID:       r.PreferredHostID,
		Harness:               r.Harness,
		Actor:                 r.Actor,
	}
}

// TabBatchHTTPRequest binds POST /v1/browser/tabs/:browser_tab_id/batch.
type TabBatchHTTPRequest struct {
	BrowserTabID          string                 `path:"browser_tab_id"`
	Steps                 []BrowserActionRequest `json:"steps"`
	Bail                  *bool                  `json:"bail"`
	ExpectURL             *string                `json:"expect_url"`
	BotID                 string                 `json:"bot_id"`
	SessionID             *string                `json:"session_id"`
	RunID                 *string                `json:"run_id"`
	SessionPermissionMode permission.Mode        `json:"session_permission_mode"`
	BotPermissionMode     permission.Mode        `json:"bot_permission_mode"`
	AllowFullAccess       bool                   `json:"allow_full_access"`
	ComputerTarget        *string                `json:"computer_target"`
	IsBackgroundWorkflow  bool                   `json:"is_background_workflow"`
	PreferredHostID       *string                `json:"preferred_host_id"`
	Harness               session.HarnessID      `json:"harness"`
	Actor                 string                 `json:"actor"`
}

// ToDomain converts TabBatchHTTPRequest into domain batch and context structs.
func (r TabBatchHTTPRequest) ToDomain() (BrowserBatchRequest, BrowserExecutionContext) {
	return BrowserBatchRequest{
		Steps:     r.Steps,
		Bail:      r.Bail,
		ExpectURL: r.ExpectURL,
	}, BrowserExecutionContext{
		BotID:                 r.BotID,
		SessionID:             r.SessionID,
		RunID:                 r.RunID,
		SessionPermissionMode: r.SessionPermissionMode,
		BotPermissionMode:     r.BotPermissionMode,
		PermissionPolicy:      permission.Policy{AllowFullAccess: r.AllowFullAccess},
		ComputerTarget:        r.ComputerTarget,
		IsBackgroundWorkflow:  r.IsBackgroundWorkflow,
		PreferredHostID:       r.PreferredHostID,
		Harness:               r.Harness,
		Actor:                 r.Actor,
	}
}

// TabSnapshotQueryRequest binds GET /v1/browser/tabs/:browser_tab_id/snapshot.
type TabSnapshotQueryRequest struct {
	BrowserTabID          string  `path:"browser_tab_id"`
	Delta                 *bool   `query:"delta"`
	InteractiveOnly       *bool   `query:"interactive_only"`
	Compact               *bool   `query:"compact"`
	Selector              *string `query:"selector"`
	BotID                 string  `query:"bot_id"`
	SessionID             *string `query:"session_id"`
	SessionPermissionMode string  `query:"session_permission_mode"`
	ComputerTarget        *string `query:"computer_target"`
}

// HandoffTakeoverRequest binds POST /v1/browser/tabs/:browser_tab_id/handoff/takeover.
type HandoffTakeoverRequest struct {
	BrowserTabID string  `path:"browser_tab_id"`
	Reason       *string `json:"reason"`
	Note         *string `json:"note"`
}

// HandoffTakeoverResponse is returned by POST /v1/browser/tabs/:browser_tab_id/handoff/takeover.
type HandoffTakeoverResponse struct {
	Tab BrowserTabView `json:"tab"`
}

// HandoffResumeRequest binds POST /v1/browser/tabs/:browser_tab_id/handoff/resume.
type HandoffResumeRequest struct {
	BrowserTabID     string  `path:"browser_tab_id"`
	Action           string  `json:"action"`
	Note             *string `json:"note"`
	ExpectedArgsHash *string `json:"expected_args_hash"`
	DecidedVia       string  `json:"decided_via"`
}

// HandoffResumeResponse is returned by POST /v1/browser/tabs/:browser_tab_id/handoff/resume.
type HandoffResumeResponse struct {
	Tab                 BrowserTabView `json:"tab"`
	ResolvedInboxItemID *string        `json:"resolved_inbox_item_id"`
}

// InternalBrowserPathRequest binds :action for POST /internal/v1/browser/:action.
type InternalBrowserPathRequest struct {
	Action string `path:"action"`
}

// InternalBrowserTabsRequest binds POST /internal/v1/browser/tabs.
type InternalBrowserTabsRequest struct {
	SessionID *string `json:"session_id"`
	ProjectID *string `json:"project_id"`
}

// InternalBrowserOpenRequest binds POST /internal/v1/browser/open.
type InternalBrowserOpenRequest struct {
	ProfileID            string  `json:"profile_id"`
	URL                  string  `json:"url"`
	Title                string  `json:"title"`
	IsPinned             bool    `json:"is_pinned"`
	ComputerTarget       *string `json:"computer_target"`
	IsBackgroundWorkflow bool    `json:"is_background_workflow"`
	PreferredHostID      *string `json:"preferred_host_id"`
}

// InternalBrowserSnapshotRequest binds POST /internal/v1/browser/snapshot.
type InternalBrowserSnapshotRequest struct {
	BrowserTabID         string  `json:"browser_tab_id"`
	Delta                *bool   `json:"delta"`
	InteractiveOnly      *bool   `json:"interactive_only"`
	Compact              *bool   `json:"compact"`
	Selector             *string `json:"selector"`
	ComputerTarget       *string `json:"computer_target"`
	IsBackgroundWorkflow bool    `json:"is_background_workflow"`
	PreferredHostID      *string `json:"preferred_host_id"`
}

// InternalBrowserActionRequest binds POST /internal/v1/browser/action.
type InternalBrowserActionRequest struct {
	BrowserTabID         string                  `json:"browser_tab_id"`
	Action               BrowserActionKind       `json:"action"`
	URL                  *string                 `json:"url"`
	Selector             *string                 `json:"selector"`
	Ref                  *string                 `json:"ref"`
	Value                *string                 `json:"value"`
	SecretRef            *SecretRef              `json:"secret_ref"`
	Key                  *string                 `json:"key"`
	ExpectURL            *string                 `json:"expect_url"`
	Delta                *bool                   `json:"delta"`
	InteractiveOnly      *bool                   `json:"interactive_only"`
	Compact              *bool                   `json:"compact"`
	TimeoutMS            int                     `json:"timeout_ms"`
	Cursor               *CursorPosition         `json:"cursor"`
	ExtraArgs            *BrowserActionExtraArgs `json:"extra_args"`
	ComputerTarget       *string                 `json:"computer_target"`
	IsBackgroundWorkflow bool                    `json:"is_background_workflow"`
	PreferredHostID      *string                 `json:"preferred_host_id"`
}

// InternalBrowserBatchRequest binds POST /internal/v1/browser/batch.
type InternalBrowserBatchRequest struct {
	BrowserTabID         string                 `json:"browser_tab_id"`
	Steps                []BrowserActionRequest `json:"steps"`
	Bail                 *bool                  `json:"bail"`
	ExpectURL            *string                `json:"expect_url"`
	ComputerTarget       *string                `json:"computer_target"`
	IsBackgroundWorkflow bool                   `json:"is_background_workflow"`
	PreferredHostID      *string                `json:"preferred_host_id"`
}

// InternalBrowserCloseRequest binds POST /internal/v1/browser/close.
type InternalBrowserCloseRequest struct {
	BrowserTabID string `json:"browser_tab_id"`
	Force        bool   `json:"force"`
}

// InternalBrowserCloseData is returned inside data for POST /internal/v1/browser/close.
type InternalBrowserCloseData struct {
	BrowserTabID string `json:"browser_tab_id"`
	Closed       bool   `json:"closed"`
}

// InternalBrowserHandoffResumeRequest binds POST /internal/v1/browser/handoff_resume.
type InternalBrowserHandoffResumeRequest struct {
	BrowserTabID     string  `json:"browser_tab_id"`
	Action           string  `json:"action"`
	Note             *string `json:"note"`
	ExpectedArgsHash *string `json:"expected_args_hash"`
	DecidedVia       string  `json:"decided_via"`
}

// InternalBrowserResponse is the canonical envelope for POST /internal/v1/browser/:action.
type InternalBrowserResponse struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	Data   any    `json:"data"`
}

var (
	allowedSecretRefKeys = map[string]struct{}{"secret_ref": {}}
	nonNullSecretRefKeys = map[string]struct{}{"secret_ref": {}}
	allowedCursorKeys    = map[string]struct{}{"x": {}, "y": {}, "label": {}}
	nonNullCursorKeys    = map[string]struct{}{"x": {}, "y": {}}
	allowedExtraArgsKeys = map[string]struct{}{"annotate": {}, "direction": {}, "amount": {}, "ms": {}}
	nonNullExtraArgsKeys = map[string]struct{}{"annotate": {}, "direction": {}, "amount": {}, "ms": {}}
	allowedBatchStepKeys = map[string]struct{}{
		"action": {}, "url": {}, "selector": {}, "ref": {}, "value": {},
		"secret_ref": {}, "key": {}, "expect_url": {}, "delta": {},
		"interactive_only": {}, "compact": {}, "timeout_ms": {},
		"cursor": {}, "extra_args": {},
	}
)

// ValidateStrictActionPayloadJSON verifies that nested secret_ref, cursor, and
// extra_args objects in an action request use exact case-sensitive keys and
// never assign explicit JSON null to non-pointer fields.
func ValidateStrictActionPayloadJSON(rawBody []byte) error {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil
	}
	return validateNestedActionObjects(root, "")
}

// ValidateStrictNestedStepKeys ensures nested step objects (and their nested
// secret_ref, cursor, and extra_args objects) in a batch request reject
// case-variant keys and explicit JSON null on non-nullable fields.
func ValidateStrictNestedStepKeys(rawBody []byte) error {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil
	}
	rawSteps, ok := root["steps"]
	if !ok {
		return nil
	}
	if bytes.Equal(bytes.TrimSpace(rawSteps), []byte("null")) {
		return errno.ValidationError.WithMessage("field \"steps\" must not be null")
	}
	var steps []json.RawMessage
	if err := json.Unmarshal(rawSteps, &steps); err != nil {
		return errno.ValidationError.WithMessage("field \"steps\" must be a JSON array")
	}
	for i, stepRaw := range steps {
		if err := validateSingleBatchStepJSON(i, stepRaw); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleBatchStepJSON(idx int, stepRaw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(stepRaw), &fields); err != nil || fields == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("steps[%d] must be a JSON object", idx))
	}
	for k, v := range fields {
		if strings.EqualFold(k, "browser_page_id") {
			return errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
		}
		if _, ok := allowedBatchStepKeys[k]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q in steps[%d]", k, idx))
		}
		if isNonNullableBatchStepKey(k) && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("field %q in steps[%d] must not be null", k, idx))
		}
	}
	return validateNestedActionObjects(fields, fmt.Sprintf("steps[%d].", idx))
}

func validateNestedActionObjects(fields map[string]json.RawMessage, prefix string) error {
	nestedSpecs := []struct {
		key     string
		allowed map[string]struct{}
		nonNull map[string]struct{}
	}{
		{"secret_ref", allowedSecretRefKeys, nonNullSecretRefKeys},
		{"cursor", allowedCursorKeys, nonNullCursorKeys},
		{"extra_args", allowedExtraArgsKeys, nonNullExtraArgsKeys},
	}
	for _, spec := range nestedSpecs {
		raw, ok := fields[spec.key]
		if !ok {
			continue
		}
		if err := validateStrictJSONObject(raw, prefix+spec.key, spec.allowed, spec.nonNull); err != nil {
			return err
		}
	}
	return nil
}

func validateStrictJSONObject(
	raw json.RawMessage,
	path string,
	allowed map[string]struct{},
	nonNull map[string]struct{},
) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("field %q must be a JSON object", path))
	}
	for k, v := range obj {
		if strings.EqualFold(k, "browser_page_id") {
			return errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
		}
		if _, ok := allowed[k]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q in %s", k, path))
		}
		if _, mustNonNull := nonNull[k]; mustNonNull && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("field %q in %s must not be null", k, path))
		}
	}
	return nil
}

func isNonNullableBatchStepKey(k string) bool {
	return k == "action" || k == "timeout_ms" || k == "delta" || k == "interactive_only" || k == "compact"
}
