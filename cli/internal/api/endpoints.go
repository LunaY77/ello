package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// HealthzResponse represents the payload returned by GET /healthz.
type HealthzResponse struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
}

// Healthz probes the control-plane liveness endpoint.
func (c *Client) Healthz(ctx context.Context) (*HealthzResponse, error) {
	var resp HealthzResponse
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/healthz", nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("Healthz: %w", err)
	}
	return &resp, nil
}

// WithTimeout returns a shallow Client clone whose underlying transport uses
// the specified request timeout (used by blocking wait operations).
func (c *Client) WithTimeout(timeout time.Duration) *Client {
	if c == nil || timeout <= 0 {
		return c
	}
	return &Client{tr: c.tr.WithTimeout(timeout)}
}

// BrowserTabsRequest lists controlled browser tabs via POST /internal/v1/browser/tabs.
type BrowserTabsRequest struct {
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

// BrowserOpenRequest opens a browser tab via POST /internal/v1/browser/open.
type BrowserOpenRequest struct {
	ProfileID      string `json:"profile_id"`
	URL            string `json:"url"`
	Title          string `json:"title,omitempty"`
	IsPinned       bool   `json:"is_pinned"`
	ComputerTarget string `json:"computer_target,omitempty"`
}

// BrowserSnapshotRequest captures an incremental DOM/accessibility snapshot via
// POST /internal/v1/browser/snapshot using browser_tab_id exclusively.
type BrowserSnapshotRequest struct {
	BrowserTabID    string `json:"browser_tab_id"`
	Delta           bool   `json:"delta"`
	InteractiveOnly bool   `json:"interactive_only"`
	Compact         bool   `json:"compact"`
	Selector        string `json:"selector,omitempty"`
}

// BrowserSecretRef wraps an opaque credential handle for fill/type actions.
type BrowserSecretRef struct {
	SecretRef string `json:"secret_ref"`
}

// BrowserActionRequest runs a single browser action via POST /internal/v1/browser/action.
type BrowserActionRequest struct {
	BrowserTabID string            `json:"browser_tab_id"`
	Action       string            `json:"action"`
	URL          string            `json:"url,omitempty"`
	Ref          string            `json:"ref,omitempty"`
	Selector     string            `json:"selector,omitempty"`
	Value        *string           `json:"value,omitempty"`
	SecretRef    *BrowserSecretRef `json:"secret_ref,omitempty"`
	Key          string            `json:"key,omitempty"`
	ExpectURL    string            `json:"expect_url,omitempty"`
	TimeoutMS    int               `json:"timeout_ms,omitempty"`
}

// BrowserBatchRequest executes a sequence of actions via POST /internal/v1/browser/batch.
type BrowserBatchRequest struct {
	BrowserTabID string          `json:"browser_tab_id"`
	Steps        json.RawMessage `json:"steps"`
	Bail         bool            `json:"bail"`
	ExpectURL    string          `json:"expect_url,omitempty"`
}

// BrowserCloseRequest closes a managed browser tab via POST /internal/v1/browser/close.
type BrowserCloseRequest struct {
	BrowserTabID string `json:"browser_tab_id"`
	Force        bool   `json:"force"`
}

// BrowserHandoffResumeRequest resumes a tab after human intervention via
// POST /internal/v1/browser/handoff_resume.
type BrowserHandoffResumeRequest struct {
	BrowserTabID string `json:"browser_tab_id"`
	Action       string `json:"action"`
	Note         string `json:"note,omitempty"`
}

// BrowserTabs calls POST /internal/v1/browser/tabs.
func (c *Client) BrowserTabs(ctx context.Context, req *BrowserTabsRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserTabs", "/internal/v1/browser/tabs", req)
}

// BrowserOpen calls POST /internal/v1/browser/open.
func (c *Client) BrowserOpen(ctx context.Context, req *BrowserOpenRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserOpen", "/internal/v1/browser/open", req)
}

// BrowserSnapshot calls POST /internal/v1/browser/snapshot.
func (c *Client) BrowserSnapshot(ctx context.Context, req *BrowserSnapshotRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserSnapshot", "/internal/v1/browser/snapshot", req)
}

// BrowserAction calls POST /internal/v1/browser/action.
func (c *Client) BrowserAction(ctx context.Context, req *BrowserActionRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserAction", "/internal/v1/browser/action", req)
}

// BrowserBatch calls POST /internal/v1/browser/batch.
func (c *Client) BrowserBatch(ctx context.Context, req *BrowserBatchRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserBatch", "/internal/v1/browser/batch", req)
}

// BrowserClose calls POST /internal/v1/browser/close.
func (c *Client) BrowserClose(ctx context.Context, req *BrowserCloseRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserClose", "/internal/v1/browser/close", req)
}

// BrowserHandoffResume calls POST /internal/v1/browser/handoff_resume.
func (c *Client) BrowserHandoffResume(ctx context.Context, req *BrowserHandoffResumeRequest) (map[string]any, error) {
	return c.postMap(ctx, "BrowserHandoffResume", "/internal/v1/browser/handoff_resume", req)
}

// GitHubStatusRequest queries local gh auth and quota status via GET /internal/v1/github/status.
type GitHubStatusRequest struct {
	RequireWorkflowScope bool
}

// GitHubPRViewRequest queries a pull request snapshot via GET /internal/v1/github/pr.
type GitHubPRViewRequest struct {
	Ref     string
	Host    string
	Refresh bool
}

// GitHubWatchPRRequest registers a one-shot PR watch via POST /internal/v1/github/watch-pr.
type GitHubWatchPRRequest struct {
	Subject        string `json:"subject"`
	Bot            string `json:"bot,omitempty"`
	ItemID         string `json:"item_id,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	MaxFix         int    `json:"max_fix"`
	FixAttempt     int    `json:"fix_attempt"`
	Host           string `json:"host,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
}

// GitHubStatus calls GET /internal/v1/github/status.
func (c *Client) GitHubStatus(ctx context.Context, req *GitHubStatusRequest) (map[string]any, error) {
	q := make(url.Values)
	if req != nil {
		q.Set("require_workflow_scope", strconv.FormatBool(req.RequireWorkflowScope))
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/github/status", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GitHubStatus: %w", err)
	}
	return resp, nil
}

// GitHubPRView calls GET /internal/v1/github/pr.
func (c *Client) GitHubPRView(ctx context.Context, req *GitHubPRViewRequest) (map[string]any, error) {
	if req == nil || req.Ref == "" {
		return nil, fmt.Errorf("GitHubPRView: pr reference is required")
	}
	q := make(url.Values)
	q.Set("ref", req.Ref)
	if req.Host != "" {
		q.Set("host", req.Host)
	}
	q.Set("refresh", strconv.FormatBool(req.Refresh))
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/github/pr", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GitHubPRView: %w", err)
	}
	return resp, nil
}

// GitHubWatchPR calls POST /internal/v1/github/watch-pr.
func (c *Client) GitHubWatchPR(ctx context.Context, req *GitHubWatchPRRequest) (map[string]any, error) {
	return c.postMap(ctx, "GitHubWatchPR", "/internal/v1/github/watch-pr", req)
}

// GitHubUnwatch calls DELETE /internal/v1/github/watch-pr/{wait_id}.
func (c *Client) GitHubUnwatch(ctx context.Context, waitID string) (map[string]any, error) {
	encoded, err := encodePathParam("wait_id", waitID)
	if err != nil {
		return nil, fmt.Errorf("GitHubUnwatch: %w", err)
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodDelete, "/internal/v1/github/watch-pr/"+encoded, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("GitHubUnwatch: %w", err)
	}
	return resp, nil
}

// GetGitHubPolicyRaw calls GET /v1/connectors/github/policy.
func (c *Client) GetGitHubPolicyRaw(ctx context.Context) (map[string]any, error) {
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/connectors/github/policy", nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetGitHubPolicyRaw: %w", err)
	}
	return resp, nil
}

// UpdateGitHubPolicyPayload updates the per-Bot GitHub credential access policy.
type UpdateGitHubPolicyPayload struct {
	Mode          string   `json:"mode"`
	AllowedBotIDs []string `json:"allowed_bot_ids"`
}

// UpdateGitHubPolicyRaw calls PUT /v1/connectors/github/policy.
func (c *Client) UpdateGitHubPolicyRaw(ctx context.Context, req *UpdateGitHubPolicyPayload) (map[string]any, error) {
	if req == nil {
		req = &UpdateGitHubPolicyPayload{}
	}
	if req.AllowedBotIDs == nil {
		req.AllowedBotIDs = []string{}
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodPut, "/v1/connectors/github/policy", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("UpdateGitHubPolicyRaw: %w", err)
	}
	return resp, nil
}

// ListConnectorAuditLogsRaw calls GET /v1/connectors/audit-logs.
func (c *Client) ListConnectorAuditLogsRaw(ctx context.Context, kind, cid, botID, outcome, cursor string, limit int32) (map[string]any, error) {
	q := make(url.Values)
	if kind != "" {
		q.Set("kind", kind)
	}
	if cid != "" {
		q.Set("cid", cid)
	}
	if botID != "" {
		q.Set("bot_id", botID)
	}
	if outcome != "" {
		q.Set("outcome", outcome)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.FormatInt(int64(limit), 10))
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/connectors/audit-logs", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("ListConnectorAuditLogsRaw: %w", err)
	}
	return resp, nil
}

// InternalListGitHubAuditRaw calls GET /internal/v1/github/audit.
func (c *Client) InternalListGitHubAuditRaw(ctx context.Context, outcome, cursor string, limit int32) (map[string]any, error) {
	q := make(url.Values)
	if outcome != "" {
		q.Set("outcome", outcome)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.FormatInt(int64(limit), 10))
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/github/audit", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("InternalListGitHubAuditRaw: %w", err)
	}
	return resp, nil
}

// BotOfferToolsPayload encodes explicit boolean tool toggles without dropping false values.
type BotOfferToolsPayload struct {
	Web      bool `json:"web"`
	Browser  bool `json:"browser"`
	Terminal bool `json:"terminal"`
}

// BotOfferProposalExact mirrors InternalBotCreateOfferProposal while preserving
// explicit false booleans inside tools_config when marshaling CLI JSON output.
type BotOfferProposalExact struct {
	Name                  string               `json:"name"`
	Role                  string               `json:"role"`
	AvatarRef             string               `json:"avatar_ref,omitempty"`
	InitialSoul           string               `json:"initial_soul"`
	DefaultHarnessId      string               `json:"default_harness_id"`
	DefaultModel          string               `json:"default_model,omitempty"`
	DefaultEffort         string               `json:"default_effort"`
	DefaultFast           bool                 `json:"default_fast"`
	DefaultPermissionMode string               `json:"default_permission_mode"`
	ProjectIds            []string             `json:"project_ids"`
	ToolsConfig           BotOfferToolsPayload `json:"tools_config"`
	ConnectorIds          []string             `json:"connector_ids"`
}

// BotOfferExactResponse preserves explicit tools_config booleans from POST /internal/v1/bots/offer.
type BotOfferExactResponse struct {
	OfferId         string                 `json:"offer_id"`
	SessionId       string                 `json:"session_id"`
	NodeId          string                 `json:"node_id"`
	Seq             int64                  `json:"seq"`
	ProposerBotId   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Proposal        *BotOfferProposalExact `json:"proposal"`
	Status          string                 `json:"status"`
	CreatedBotId    string                 `json:"created_bot_id,omitempty"`
	OfferedAt       string                 `json:"offered_at"`
}

// BotOfferStatusExactResponse preserves explicit tools_config booleans from GET/POST /internal/v1/bots/offers*.
type BotOfferStatusExactResponse struct {
	OfferId         string                 `json:"offer_id"`
	SessionId       string                 `json:"session_id"`
	ProposerBotId   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Status          string                 `json:"status"`
	Proposal        *BotOfferProposalExact `json:"proposal,omitempty"`
	CreatedBotId    string                 `json:"created_bot_id,omitempty"`
	CreatedBotName  string                 `json:"created_bot_name,omitempty"`
	OfferedAt       string                 `json:"offered_at,omitempty"`
	ResolvedAt      string                 `json:"resolved_at,omitempty"`
	RawStatus       string                 `json:"raw_status,omitempty"`
}

// BotOfferListExactResponse wraps GET /internal/v1/bots/offers preserving explicit tools_config booleans.
type BotOfferListExactResponse struct {
	Ok    bool                           `json:"ok"`
	Items []*BotOfferStatusExactResponse `json:"items"`
}

// BotOfferPayload submits a Bot creation proposal card via POST /internal/v1/bots/offer.
type BotOfferPayload struct {
	Name                  string                `json:"name"`
	Role                  string                `json:"role"`
	AvatarRef             string                `json:"avatar_ref,omitempty"`
	InitialSoul           string                `json:"initial_soul"`
	DefaultHarnessID      string                `json:"default_harness_id,omitempty"`
	DefaultModel          string                `json:"default_model,omitempty"`
	DefaultEffort         string                `json:"default_effort"`
	DefaultFast           bool                  `json:"default_fast"`
	DefaultPermissionMode string                `json:"default_permission_mode"`
	ProjectIDs            []string              `json:"project_ids,omitempty"`
	ToolsConfig           *BotOfferToolsPayload `json:"tools_config,omitempty"`
	ConnectorIDs          []string              `json:"connector_ids,omitempty"`
}

// SubmitBotOffer calls POST /internal/v1/bots/offer preserving explicit false tool toggles.
func (c *Client) SubmitBotOffer(ctx context.Context, req *BotOfferPayload) (*BotOfferExactResponse, error) {
	var resp BotOfferExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/bots/offer", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SubmitBotOffer: %w", err)
	}
	return &resp, nil
}

// GetBotOfferExact calls GET /internal/v1/bots/offers/{offer_id} preserving explicit tools_config booleans.
func (c *Client) GetBotOfferExact(ctx context.Context, offerID string) (*BotOfferStatusExactResponse, error) {
	encoded, err := encodePathParam("offer_id", offerID)
	if err != nil {
		return nil, fmt.Errorf("GetBotOfferExact: %w", err)
	}
	var resp BotOfferStatusExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/bots/offers/"+encoded, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetBotOfferExact: %w", err)
	}
	return &resp, nil
}

// ListBotOffersExact calls GET /internal/v1/bots/offers preserving explicit tools_config booleans.
func (c *Client) ListBotOffersExact(ctx context.Context, status string, limit int32) (*BotOfferListExactResponse, error) {
	q := make(url.Values)
	if status != "" {
		q.Set("status", status)
	}
	if limit > 0 {
		q.Set("limit", strconv.FormatInt(int64(limit), 10))
	}
	var resp BotOfferListExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/bots/offers", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("ListBotOffersExact: %w", err)
	}
	if resp.Items == nil {
		resp.Items = []*BotOfferStatusExactResponse{}
	}
	return &resp, nil
}

// CancelBotOfferExact calls POST /internal/v1/bots/offers/{offer_id}/cancel.
func (c *Client) CancelBotOfferExact(ctx context.Context, offerID, reason string) (*BotOfferStatusExactResponse, error) {
	encoded, err := encodePathParam("offer_id", offerID)
	if err != nil {
		return nil, fmt.Errorf("CancelBotOfferExact: %w", err)
	}
	var body any
	if reason != "" {
		body = map[string]string{"reason": reason}
	}
	var resp BotOfferStatusExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/bots/offers/"+encoded+"/cancel", nil, body, &resp); err != nil {
		return nil, fmt.Errorf("CancelBotOfferExact: %w", err)
	}
	return &resp, nil
}

// InternalProposeSoulPayload carries a SOUL.md edit proposal for POST /internal/v1/bots/soul/propose.
type InternalProposeSoulPayload struct {
	ProposedContent string   `json:"proposed_content"`
	Reason          string   `json:"reason,omitempty"`
	Wait            bool     `json:"wait"`
	TimeoutSeconds  *float64 `json:"timeout_seconds,omitempty"`
}

// InternalGetBotSoulRaw calls GET /internal/v1/bots/soul.
func (c *Client) InternalGetBotSoulRaw(ctx context.Context) (map[string]any, error) {
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/bots/soul", nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("InternalGetBotSoulRaw: %w", err)
	}
	return resp, nil
}

// InternalProposeBotSoulEditRaw calls POST /internal/v1/bots/soul/propose.
func (c *Client) InternalProposeBotSoulEditRaw(ctx context.Context, req *InternalProposeSoulPayload) (map[string]any, error) {
	return c.postMap(ctx, "InternalProposeBotSoulEditRaw", "/internal/v1/bots/soul/propose", req)
}

// AskUserRaw calls POST /internal/v1/ask and returns the raw decoded JSON map
// so optional server fields (like omitting approved/choice/note on free-text
// replies) are preserved verbatim without Go zero-value re-serialization.
func (c *Client) AskUserRaw(ctx context.Context, req *AskUserRequest) (map[string]any, error) {
	return c.postMap(ctx, "AskUserRaw", "/internal/v1/ask", req)
}

// GetWorkItemAttachmentBase64 fetches a work item attachment encoded as base64
// JSON from either the internal Agent Bridge or public control-plane endpoint.
func (c *Client) GetWorkItemAttachmentBase64(ctx context.Context, internal bool, itemID, attachmentID string) (map[string]any, error) {
	encItem, err := encodePathParam("item_id", itemID)
	if err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	encAtt, err := encodePathParam("attachment_id", attachmentID)
	if err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	prefix := "/v1/items/"
	if internal {
		prefix = "/internal/v1/items/"
	}
	q := url.Values{"encoding": []string{"base64"}}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, prefix+encItem+"/attachments/"+encAtt, q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	return resp, nil
}

// InternalUpdateWorkItemAuto calls PATCH /internal/v1/items/{item_id} with an
// explicit JSON body map (allowing omitted expected_revision for server-side
// atomic retry).
func (c *Client) InternalUpdateWorkItemAuto(ctx context.Context, itemID string, body map[string]any) (*InternalWorkItemView, error) {
	encItem, err := encodePathParam("item_id", itemID)
	if err != nil {
		return nil, fmt.Errorf("InternalUpdateWorkItemAuto: %w", err)
	}
	var resp InternalWorkItemView
	if err := c.tr.DoJSON(ctx, http.MethodPatch, "/internal/v1/items/"+encItem, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("InternalUpdateWorkItemAuto: %w", err)
	}
	return &resp, nil
}

// SpaceTerminalRunPayload encodes explicit options for POST /internal/v1/workbench/terminal/run.
type SpaceTerminalRunPayload struct {
	Cmd            string   `json:"cmd"`
	Name           string   `json:"name,omitempty"`
	Reuse          *bool    `json:"reuse,omitempty"`
	WaitPort       *int32   `json:"wait_port,omitempty"`
	WaitHTTP       string   `json:"wait_http,omitempty"`
	WaitPattern    string   `json:"wait_pattern,omitempty"`
	WaitExit       *bool    `json:"wait_exit,omitempty"`
	TailLines      *int32   `json:"tail_lines,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	Lease          string   `json:"lease,omitempty"`
	LeaseID        string   `json:"lease_id,omitempty"`
	ItemID         string   `json:"item_id,omitempty"`
	Focus          *bool    `json:"focus,omitempty"`
	Split          string   `json:"split,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
}

// SpaceTerminalRunResult preserves exact JSON fields (including exit_code: 0
// and boolean states) returned by POST /internal/v1/workbench/terminal/run.
type SpaceTerminalRunResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	PGID           int32   `json:"pgid"`
	Name           string  `json:"name"`
	Reused         bool    `json:"reused"`
	LeaseID        string  `json:"lease_id"`
	LeaseLevel     string  `json:"lease_level"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	Exited         bool    `json:"exited,omitempty"`
	ExitCode       *int32  `json:"exit_code,omitempty"`
	TailOutput     string  `json:"tail_output,omitempty"`
	LeaseReleased  bool    `json:"lease_released,omitempty"`
	CommandID      *string `json:"command_id,omitempty"`
	AckStatus      string  `json:"ack_status"`
}

// SpaceTerminalReadPayload encodes query options for GET /internal/v1/workbench/terminal/read.
type SpaceTerminalReadPayload struct {
	TerminalID string
	Lines      int32
}

// SpaceTerminalReadResult preserves exact JSON fields returned by GET /internal/v1/workbench/terminal/read.
type SpaceTerminalReadResult struct {
	OK         bool    `json:"ok"`
	TerminalID string  `json:"terminal_id"`
	Name       string  `json:"name"`
	Cmd        string  `json:"cmd"`
	Alive      bool    `json:"alive"`
	PGID       int32   `json:"pgid"`
	ExitCode   *int32  `json:"exit_code"`
	Ports      []int32 `json:"ports"`
	TailOutput string  `json:"tail_output"`
	Output     string  `json:"output"`
	Truncated  bool    `json:"truncated"`
	LeaseID    string  `json:"lease_id,omitempty"`
	StartedAt  string  `json:"started_at"`
}

// SpaceTerminalWaitPayload encodes explicit options for POST /internal/v1/workbench/terminal/wait.
type SpaceTerminalWaitPayload struct {
	TerminalID  string   `json:"terminal_id"`
	WaitPattern string   `json:"wait_pattern,omitempty"`
	WaitPort    *int32   `json:"wait_port,omitempty"`
	WaitHTTP    string   `json:"wait_http,omitempty"`
	WaitExit    *bool    `json:"wait_exit,omitempty"`
	TimeoutSec  *float64 `json:"timeout_sec,omitempty"`
	TailLines   *int32   `json:"tail_lines,omitempty"`
}

// SpaceTerminalWaitResult preserves exact JSON fields returned by POST /internal/v1/workbench/terminal/wait.
type SpaceTerminalWaitResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	Name           string  `json:"name"`
	Matched        bool    `json:"matched"`
	Alive          bool    `json:"alive"`
	Exited         bool    `json:"exited"`
	ExitCode       *int32  `json:"exit_code"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	TailOutput     string  `json:"tail_output"`
	Output         string  `json:"output"`
	LeaseID        string  `json:"lease_id,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
}

// SpaceTerminalKillPayload encodes explicit options for POST /internal/v1/workbench/terminal/kill.
type SpaceTerminalKillPayload struct {
	TerminalID   string   `json:"terminal_id"`
	GraceSeconds *float64 `json:"grace_seconds,omitempty"`
}

// SpaceTerminalKillResult preserves exact JSON fields returned by POST /internal/v1/workbench/terminal/kill.
type SpaceTerminalKillResult struct {
	OK               bool     `json:"ok"`
	TerminalID       string   `json:"terminal_id"`
	Name             string   `json:"name"`
	Killed           bool     `json:"killed"`
	PGID             int32    `json:"pgid"`
	ExitCode         *int32   `json:"exit_code"`
	LeaseID          string   `json:"lease_id,omitempty"`
	LeaseReleased    bool     `json:"lease_released"`
	ReleasedLeaseIDs []string `json:"released_lease_ids"`
	ReleasedPorts    []int32  `json:"released_ports"`
}

// SpaceBrowserOpenPayload encodes explicit options for POST /internal/v1/workbench/browser/open.
type SpaceBrowserOpenPayload struct {
	URL         string `json:"url"`
	Split       string `json:"split,omitempty"`
	ReuseOrigin *bool  `json:"reuse_origin,omitempty"`
	Focus       *bool  `json:"focus,omitempty"`
	NoOpen      *bool  `json:"no_open,omitempty"`
	Title       string `json:"title,omitempty"`
	LeaseID     string `json:"lease_id,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

// SpaceBrowserOpenResult preserves exact JSON fields returned by POST /internal/v1/workbench/browser/open.
type SpaceBrowserOpenResult struct {
	OK           bool    `json:"ok"`
	CommandID    string  `json:"command_id"`
	URL          string  `json:"url"`
	Pane         string  `json:"pane"`
	TabKind      string  `json:"tab_kind"`
	ReuseOrigin  bool    `json:"reuse_origin"`
	Reused       bool    `json:"reused"`
	NoOpen       bool    `json:"no_open,omitempty"`
	BrowserTabID *string `json:"browser_tab_id,omitempty"`
	LeaseID      *string `json:"lease_id,omitempty"`
	AckStatus    string  `json:"ack_status"`
}

// SpaceFileOpenPayload encodes explicit options for POST /internal/v1/workbench/file/open.
type SpaceFileOpenPayload struct {
	Path  string `json:"path"`
	Line  *int32 `json:"line,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Split string `json:"split,omitempty"`
	Focus *bool  `json:"focus,omitempty"`
	Title string `json:"title,omitempty"`
}

// SpaceStagePayload encodes explicit options for POST /internal/v1/workbench/stage.
type SpaceStagePayload struct {
	Cmd            string   `json:"cmd"`
	Name           string   `json:"name,omitempty"`
	Reuse          *bool    `json:"reuse,omitempty"`
	WaitPort       *int32   `json:"wait_port,omitempty"`
	WaitHTTP       string   `json:"wait_http,omitempty"`
	WaitPattern    string   `json:"wait_pattern,omitempty"`
	URL            string   `json:"url,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	Lease          string   `json:"lease,omitempty"`
	ItemID         string   `json:"item_id,omitempty"`
	Split          string   `json:"split,omitempty"`
	ReuseOrigin    *bool    `json:"reuse_origin,omitempty"`
	Focus          *bool    `json:"focus,omitempty"`
	NoOpen         *bool    `json:"no_open,omitempty"`
	Title          string   `json:"title,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
}

// SpaceStageResult preserves exact JSON fields returned by POST /internal/v1/workbench/stage.
type SpaceStageResult struct {
	OK                bool    `json:"ok"`
	TerminalID        string  `json:"terminal_id"`
	PGID              int32   `json:"pgid"`
	LeaseID           string  `json:"lease_id"`
	LeaseLevel        string  `json:"lease_level"`
	URL               string  `json:"url"`
	Pane              string  `json:"pane"`
	ReadyMS           int64   `json:"ready_ms"`
	ReusedTerminal    bool    `json:"reused_terminal"`
	Reused            bool    `json:"reused"`
	NoOpen            bool    `json:"no_open,omitempty"`
	BrowserTabID      *string `json:"browser_tab_id,omitempty"`
	TerminalCommandID *string `json:"terminal_command_id,omitempty"`
	BrowserCommandID  string  `json:"browser_command_id"`
	AckStatus         string  `json:"ack_status"`
}

// SpaceTerminalView represents one managed terminal entry returned by GET /internal/v1/workbench/list.
type SpaceTerminalView struct {
	TerminalID string  `json:"terminal_id"`
	Name       string  `json:"name"`
	Cmd        string  `json:"cmd"`
	Alive      bool    `json:"alive"`
	PGID       int32   `json:"pgid"`
	ExitCode   *int32  `json:"exit_code"`
	Ports      []int32 `json:"ports"`
	LeaseID    string  `json:"lease_id,omitempty"`
	StartedAt  string  `json:"started_at"`
}

// SpaceLeaseView represents one active lease entry returned by GET /internal/v1/workbench/list.
type SpaceLeaseView struct {
	LeaseID     string              `json:"lease_id"`
	Level       string              `json:"level"`
	BotID       string              `json:"bot_id"`
	SessionID   string              `json:"session_id"`
	RunID       string              `json:"run_id"`
	ItemID      string              `json:"item_id,omitempty"`
	TerminalIDs []string            `json:"terminal_ids"`
	Terminals   []SpaceTerminalView `json:"terminals"`
	BrowserTabs int32               `json:"browser_tabs"`
	Released    bool                `json:"released"`
}

// SpaceListResult preserves exact JSON fields (including empty leases/terminals
// slices) returned by GET /internal/v1/workbench/list.
type SpaceListResult struct {
	OK         bool                `json:"ok"`
	BotID      string              `json:"bot_id"`
	SessionID  string              `json:"session_id"`
	WorktreeID *string             `json:"worktree_id,omitempty"`
	Leases     []SpaceLeaseView    `json:"leases"`
	Terminals  []SpaceTerminalView `json:"terminals"`
}

// WorktreeCreatePayload encodes explicit options for POST /internal/v1/worktree/create.
type WorktreeCreatePayload struct {
	ProjectID        string `json:"project_id,omitempty"`
	Branch           string `json:"branch"`
	BaseBranch       string `json:"base_branch,omitempty"`
	DisplayName      string `json:"display_name,omitempty"`
	ParentWorktreeID string `json:"parent_worktree_id,omitempty"`
	AcquireLease     *bool  `json:"acquire_lease,omitempty"`
	LeaseMode        string `json:"lease_mode,omitempty"`
}

// SpaceTerminalRun calls POST /internal/v1/workbench/terminal/run.
func (c *Client) SpaceTerminalRun(ctx context.Context, req *SpaceTerminalRunPayload) (*SpaceTerminalRunResult, error) {
	var resp SpaceTerminalRunResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/terminal/run", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceTerminalRun: %w", err)
	}
	return &resp, nil
}

// SpaceTerminalRead calls GET /internal/v1/workbench/terminal/read.
func (c *Client) SpaceTerminalRead(ctx context.Context, req *SpaceTerminalReadPayload) (*SpaceTerminalReadResult, error) {
	q := url.Values{}
	if req != nil {
		if req.TerminalID != "" {
			q.Set("terminal_id", req.TerminalID)
		}
		if req.Lines > 0 {
			q.Set("lines", fmt.Sprintf("%d", req.Lines))
		}
	}
	var resp SpaceTerminalReadResult
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/workbench/terminal/read", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("SpaceTerminalRead: %w", err)
	}
	if resp.Ports == nil {
		resp.Ports = []int32{}
	}
	return &resp, nil
}

// SpaceTerminalWait calls POST /internal/v1/workbench/terminal/wait.
func (c *Client) SpaceTerminalWait(ctx context.Context, req *SpaceTerminalWaitPayload) (*SpaceTerminalWaitResult, error) {
	var resp SpaceTerminalWaitResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/terminal/wait", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceTerminalWait: %w", err)
	}
	return &resp, nil
}

// SpaceTerminalKill calls POST /internal/v1/workbench/terminal/kill.
func (c *Client) SpaceTerminalKill(ctx context.Context, req *SpaceTerminalKillPayload) (*SpaceTerminalKillResult, error) {
	var resp SpaceTerminalKillResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/terminal/kill", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceTerminalKill: %w", err)
	}
	if resp.ReleasedLeaseIDs == nil {
		resp.ReleasedLeaseIDs = []string{}
	}
	if resp.ReleasedPorts == nil {
		resp.ReleasedPorts = []int32{}
	}
	return &resp, nil
}

// SpaceBrowserOpen calls POST /internal/v1/workbench/browser/open.
func (c *Client) SpaceBrowserOpen(ctx context.Context, req *SpaceBrowserOpenPayload) (*SpaceBrowserOpenResult, error) {
	var resp SpaceBrowserOpenResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/browser/open", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceBrowserOpen: %w", err)
	}
	return &resp, nil
}

// SpaceFileOpen calls POST /internal/v1/workbench/file/open.
func (c *Client) SpaceFileOpen(ctx context.Context, req *SpaceFileOpenPayload) (*InternalWorkbenchFileOpenResponse, error) {
	var resp InternalWorkbenchFileOpenResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/file/open", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceFileOpen: %w", err)
	}
	return &resp, nil
}

// SpaceStage calls POST /internal/v1/workbench/stage.
func (c *Client) SpaceStage(ctx context.Context, req *SpaceStagePayload) (*SpaceStageResult, error) {
	var resp SpaceStageResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/stage", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceStage: %w", err)
	}
	return &resp, nil
}

// SpaceList calls GET /internal/v1/workbench/list.
func (c *Client) SpaceList(ctx context.Context) (*SpaceListResult, error) {
	var resp SpaceListResult
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/workbench/list", nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("SpaceList: %w", err)
	}
	if resp.Leases == nil {
		resp.Leases = []SpaceLeaseView{}
	}
	if resp.Terminals == nil {
		resp.Terminals = []SpaceTerminalView{}
	}
	return &resp, nil
}

// CreateWorktreeWithOptions calls POST /internal/v1/worktree/create preserving explicit false acquire_lease.
func (c *Client) CreateWorktreeWithOptions(ctx context.Context, req *WorktreeCreatePayload) (*InternalWorktreeResponse, error) {
	var resp InternalWorktreeResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/worktree/create", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("CreateWorktreeWithOptions: %w", err)
	}
	return &resp, nil
}

// SearchMemoryRaw calls POST /internal/v1/memory/search and returns the raw
// decoded JSON map so optional server fields (such as match snippets or
// excerpts) are preserved verbatim alongside the standard schema fields.
func (c *Client) SearchMemoryRaw(ctx context.Context, req *MemorySearchRequest) (map[string]any, error) {
	return c.postMap(ctx, "SearchMemoryRaw", "/internal/v1/memory/search", req)
}

func (c *Client) postMap(ctx context.Context, op, routePath string, body any) (map[string]any, error) {
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodPost, routePath, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return resp, nil
}
