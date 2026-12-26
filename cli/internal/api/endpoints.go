package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// HealthzResponse represents the payload returned by GET /healthz.
type HealthzResponse struct {
	OK            bool   `json:"ok"`
	Version       string `json:"version"`
	DesktopOnline bool   `json:"desktop_online"`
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

// WithHeader returns a shallow Client clone with an extra HTTP request header
// attached (such as Idempotency-Key).
func (c *Client) WithHeader(key, value string) *Client {
	if c == nil {
		return nil
	}
	return &Client{tr: c.tr.WithHeader(key, value)}
}

// WithIdempotencyKey attaches the Idempotency-Key HTTP header when key is non-empty.
func (c *Client) WithIdempotencyKey(key string) *Client {
	if c == nil || strings.TrimSpace(key) == "" {
		return c
	}
	return c.WithHeader("Idempotency-Key", strings.TrimSpace(key))
}

// DoRawJSON executes an arbitrary authenticated JSON HTTP request against the
// control plane and returns the raw JSON response bytes (nil/empty on 204/HEAD).
func (c *Client) DoRawJSON(ctx context.Context, method, reqPath string, query url.Values, body any) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.tr.DoJSON(ctx, method, reqPath, query, body, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// StreamSSE subscribes to a control-plane Server-Sent Events stream using the
// client's authenticated transport with Timeout: 0 and read-idle watchdog.
func (c *Client) StreamSSE(
	ctx context.Context,
	reqPath string,
	query url.Values,
	opts transport.SSEOptions,
	onEvent func(transport.SSEEvent) error,
) error {
	return c.tr.StreamSSE(ctx, reqPath, query, opts, onEvent)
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

// BrowserProfilesBridge calls POST /internal/v1/browser/profiles.
func (c *Client) BrowserProfilesBridge(ctx context.Context, scopeKind string) (map[string]any, error) {
	return c.postMap(ctx, "BrowserProfilesBridge", "/internal/v1/browser/profiles", &InternalBrowserProfilesPayload{ScopeKind: scopeKind})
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

// GitHubStatusRequest queries local gh auth and quota status via GET /v1/github/status.
type GitHubStatusRequest struct {
	RequireWorkflowScope bool
}

// GitHubPRViewRequest queries a pull request snapshot via GET /v1/github/pr.
type GitHubPRViewRequest struct {
	Ref     string
	Host    string
	Refresh bool
}

// GitHubWatchPRRequest registers a one-shot PR watch via POST /v1/github/watch-pr.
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

// GitHubStatus calls GET /v1/github/status.
func (c *Client) GitHubStatus(ctx context.Context, req *GitHubStatusRequest) (map[string]any, error) {
	q := make(url.Values)
	if req != nil {
		q.Set("require_workflow_scope", strconv.FormatBool(req.RequireWorkflowScope))
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/github/status", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GitHubStatus: %w", err)
	}
	return resp, nil
}

// GitHubPRView calls GET /v1/github/pr.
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
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/github/pr", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GitHubPRView: %w", err)
	}
	return resp, nil
}

// GitHubWatchPR calls POST /v1/github/watch-pr.
func (c *Client) GitHubWatchPR(ctx context.Context, req *GitHubWatchPRRequest) (map[string]any, error) {
	return c.postMap(ctx, "GitHubWatchPR", "/v1/github/watch-pr", req)
}

// GitHubUnwatch calls DELETE /v1/github/watch-pr/{wait_id}.
func (c *Client) GitHubUnwatch(ctx context.Context, waitID string) (map[string]any, error) {
	encoded, err := encodePathParam("wait_id", waitID)
	if err != nil {
		return nil, fmt.Errorf("GitHubUnwatch: %w", err)
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodDelete, "/v1/github/watch-pr/"+encoded, nil, nil, &resp); err != nil {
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
	if resp == nil {
		resp = map[string]any{}
	}
	if _, ok := resp["items"]; !ok || resp["items"] == nil {
		resp["items"] = []any{}
	}
	return resp, nil
}

// BotOfferProposalExact mirrors InternalBotCreateOfferProposal for CLI JSON output.
type BotOfferProposalExact struct {
	Name                  string   `json:"name"`
	Role                  string   `json:"role"`
	AvatarRef             string   `json:"avatar_ref,omitempty"`
	InitialSoul           string   `json:"initial_soul"`
	DefaultHarnessId      string   `json:"default_harness_id"`
	DefaultModel          string   `json:"default_model,omitempty"`
	DefaultEffort         string   `json:"default_effort"`
	DefaultFast           bool     `json:"default_fast"`
	DefaultPermissionMode string   `json:"default_permission_mode"`
	ProjectIds            []string `json:"project_ids"`
	ConnectorIds          []string `json:"connector_ids"`
}

// BotOfferExactResponse decodes POST /internal/v1/bots/offer responses.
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

// BotOfferStatusExactResponse decodes GET/POST /internal/v1/bots/offers* responses.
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

// BotOfferListExactResponse wraps GET /internal/v1/bots/offers responses.
type BotOfferListExactResponse struct {
	Ok    bool                           `json:"ok"`
	Items []*BotOfferStatusExactResponse `json:"items"`
}

// BotOfferPayload submits a Bot creation proposal card via POST /internal/v1/bots/offer.
type BotOfferPayload struct {
	Name                  string   `json:"name"`
	Role                  string   `json:"role"`
	AvatarRef             string   `json:"avatar_ref,omitempty"`
	InitialSoul           string   `json:"initial_soul"`
	DefaultHarnessID      string   `json:"default_harness_id,omitempty"`
	DefaultModel          string   `json:"default_model,omitempty"`
	DefaultEffort         string   `json:"default_effort"`
	DefaultFast           bool     `json:"default_fast"`
	DefaultPermissionMode string   `json:"default_permission_mode"`
	ProjectIDs            []string `json:"project_ids,omitempty"`
	ConnectorIDs          []string `json:"connector_ids,omitempty"`
}

// SubmitBotOffer calls POST /internal/v1/bots/offer.
func (c *Client) SubmitBotOffer(ctx context.Context, req *BotOfferPayload) (*BotOfferExactResponse, error) {
	var resp BotOfferExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/bots/offer", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SubmitBotOffer: %w", err)
	}
	return &resp, nil
}

// GetBotOfferExact calls GET /internal/v1/bots/offers/{offer_id}.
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

// ListBotOffersExact calls GET /internal/v1/bots/offers.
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

// ResolveInboxItemRaw calls POST /v1/inbox/{item_id}/resolve with an exact
// JSON decision payload (preserving high-risk Idempotency-Key headers via client).
func (c *Client) ResolveInboxItemRaw(ctx context.Context, itemID string, body map[string]any) (map[string]any, error) {
	encoded, err := encodePathParam("item_id", itemID)
	if err != nil {
		return nil, fmt.Errorf("ResolveInboxItemRaw: %w", err)
	}
	return c.postMap(ctx, "ResolveInboxItemRaw", "/v1/inbox/"+encoded+"/resolve", body)
}

// ResolveBotOfferRaw calls POST /v1/sessions/{sid}/bot-offers/{offer_id}.
func (c *Client) ResolveBotOfferRaw(ctx context.Context, sessionID, offerID string, body map[string]any) (map[string]any, error) {
	encSID, err := encodePathParam("sid", sessionID)
	if err != nil {
		return nil, fmt.Errorf("ResolveBotOfferRaw: %w", err)
	}
	encOffer, err := encodePathParam("offer_id", offerID)
	if err != nil {
		return nil, fmt.Errorf("ResolveBotOfferRaw: %w", err)
	}
	return c.postMap(ctx, "ResolveBotOfferRaw", "/v1/sessions/"+encSID+"/bot-offers/"+encOffer, body)
}

// InternalProposeSoulPayload carries a SOUL.md edit proposal for POST /internal/v1/bots/soul/propose.
type InternalProposeSoulPayload struct {
	ProposedContent string   `json:"proposed_content"`
	Reason          string   `json:"reason,omitempty"`
	Wait            bool     `json:"wait"`
	TimeoutSeconds  *float64 `json:"timeout_seconds,omitempty"`
}

// InternalProposeBotSoulEditRaw calls POST /internal/v1/bots/soul/propose.
func (c *Client) InternalProposeBotSoulEditRaw(ctx context.Context, req *InternalProposeSoulPayload) (map[string]any, error) {
	return c.postMap(ctx, "InternalProposeBotSoulEditRaw", "/internal/v1/bots/soul/propose", req)
}

// AskUserRaw calls POST /internal/v1/ask and returns the raw decoded JSON map.
func (c *Client) AskUserRaw(ctx context.Context, req *AskUserRequest) (map[string]any, error) {
	return c.postMap(ctx, "AskUserRaw", "/internal/v1/ask", req)
}

// GetWorkItemAttachmentBase64 fetches a work item attachment encoded as base64
// JSON from the unified /v1/items/{item_id}/attachments/{attachment_id} endpoint.
func (c *Client) GetWorkItemAttachmentBase64(ctx context.Context, itemID, attachmentID string) (map[string]any, error) {
	encItem, err := encodePathParam("item_id", itemID)
	if err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	encAtt, err := encodePathParam("attachment_id", attachmentID)
	if err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	q := url.Values{"encoding": []string{"base64"}}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/items/"+encItem+"/attachments/"+encAtt, q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	return resp, nil
}

// UpdateWorkItemPatch calls PATCH /v1/items/{item_id} with an exact JSON body map
// (allowing omitted expected_revision for server-side atomic retry in Agent runs).
func (c *Client) UpdateWorkItemPatch(ctx context.Context, itemID string, body map[string]any) (*WorkItemView, error) {
	encItem, err := encodePathParam("item_id", itemID)
	if err != nil {
		return nil, fmt.Errorf("UpdateWorkItemPatch: %w", err)
	}
	var resp WorkItemView
	if err := c.tr.DoJSON(ctx, http.MethodPatch, "/v1/items/"+encItem, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("UpdateWorkItemPatch: %w", err)
	}
	resp.ensureNonNilSlices()
	return &resp, nil
}

// TerminalRunPayload encodes explicit options for POST /v1/workbench/terminals/run.
type TerminalRunPayload struct {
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
	BotID          string   `json:"bot_id,omitempty"`
	SessionID      string   `json:"session_id,omitempty"`
	WorktreeID     string   `json:"worktree_id,omitempty"`
}

// TerminalRunResult preserves exact JSON fields returned by POST /v1/workbench/terminals/run.
type TerminalRunResult struct {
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
	Exited         bool    `json:"exited"`
	ExitCode       *int32  `json:"exit_code,omitempty"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	TailOutput     string  `json:"tail_output,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
	CommandID      *string `json:"command_id,omitempty"`
	AckStatus      string  `json:"ack_status"`
}

// TerminalReadPayload encodes query options for GET /v1/workbench/terminals/read.
type TerminalReadPayload struct {
	TerminalID string
	Lines      int32
	BotID      string
	SessionID  string
	WorktreeID string
}

// TerminalReadResult preserves exact JSON fields returned by GET /v1/workbench/terminals/read.
type TerminalReadResult struct {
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

// TerminalWaitPayload encodes explicit options for POST /v1/workbench/terminals/wait.
type TerminalWaitPayload struct {
	TerminalID  string   `json:"terminal_id"`
	WaitPattern string   `json:"wait_pattern,omitempty"`
	WaitPort    *int32   `json:"wait_port,omitempty"`
	WaitHTTP    string   `json:"wait_http,omitempty"`
	WaitExit    *bool    `json:"wait_exit,omitempty"`
	TimeoutSec  *float64 `json:"timeout_sec,omitempty"`
	TailLines   *int32   `json:"tail_lines,omitempty"`
	BotID       string   `json:"bot_id,omitempty"`
	SessionID   string   `json:"session_id,omitempty"`
	WorktreeID  string   `json:"worktree_id,omitempty"`
}

// TerminalWaitResult preserves exact JSON fields returned by POST /v1/workbench/terminals/wait.
type TerminalWaitResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	Name           string  `json:"name"`
	Matched        bool    `json:"matched"`
	Alive          bool    `json:"alive"`
	Exited         bool    `json:"exited"`
	ExitCode       *int32  `json:"exit_code"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	TailOutput     string  `json:"tail_output"`
	Output         string  `json:"output"`
	LeaseID        string  `json:"lease_id,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
}

// TerminalKillPayload encodes explicit options for POST /v1/workbench/terminals/kill.
type TerminalKillPayload struct {
	TerminalID   string   `json:"terminal_id"`
	GraceSeconds *float64 `json:"grace_seconds,omitempty"`
	BotID        string   `json:"bot_id,omitempty"`
	SessionID    string   `json:"session_id,omitempty"`
	WorktreeID   string   `json:"worktree_id,omitempty"`
}

// TerminalKillResult preserves exact JSON fields returned by POST /v1/workbench/terminals/kill.
type TerminalKillResult struct {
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

// TerminalStagePayload encodes explicit options for POST /v1/workbench/stage.
type TerminalStagePayload struct {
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
	BotID          string   `json:"bot_id,omitempty"`
	SessionID      string   `json:"session_id,omitempty"`
	WorktreeID     string   `json:"worktree_id,omitempty"`
}

// TerminalStageResult preserves exact JSON fields returned by POST /v1/workbench/stage.
type TerminalStageResult struct {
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
	NoOpen            bool    `json:"no_open"`
	BrowserTabID      *string `json:"browser_tab_id,omitempty"`
	TerminalCommandID *string `json:"terminal_command_id,omitempty"`
	BrowserCommandID  string  `json:"browser_command_id"`
	AckStatus         string  `json:"ack_status"`
}

// TerminalItemView represents one managed terminal entry returned by GET /v1/workbench/list.
type TerminalItemView struct {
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

// TerminalLeaseView represents one active lease entry returned by GET /v1/workbench/list.
type TerminalLeaseView struct {
	LeaseID     string             `json:"lease_id"`
	Level       string             `json:"level"`
	BotID       string             `json:"bot_id"`
	SessionID   string             `json:"session_id"`
	RunID       string             `json:"run_id"`
	ItemID      string             `json:"item_id,omitempty"`
	TerminalIDs []string           `json:"terminal_ids"`
	Terminals   []TerminalItemView `json:"terminals"`
	BrowserTabs int32              `json:"browser_tabs"`
	Released    bool               `json:"released"`
}

// TerminalListResult preserves exact JSON fields returned by GET /v1/workbench/list.
type TerminalListResult struct {
	OK                bool                `json:"ok"`
	BotID             string              `json:"bot_id"`
	SessionID         string              `json:"session_id"`
	WorktreeID        *string             `json:"worktree_id,omitempty"`
	Leases            []TerminalLeaseView `json:"leases"`
	Terminals         []TerminalItemView  `json:"terminals"`
	ExitedHiddenCount int                 `json:"exited_hidden_count"`
}

// TerminalCleanupPayload encodes POST /v1/workbench/cleanup requests.
type TerminalCleanupPayload struct {
	LeaseID   string `json:"lease_id,omitempty"`
	AllOwned  bool   `json:"all_owned,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// TerminalCleanupReport summarizes cleaned process leases and terminals.
type TerminalCleanupReport struct {
	CleanedLeases         []string `json:"cleaned_leases"`
	TerminatedTerminals   []string `json:"terminated_terminals"`
	PrunedExitedTerminals int      `json:"pruned_exited_terminals"`
	ClosedTabs            int      `json:"closed_tabs"`
	ReleasedPorts         []int    `json:"released_ports"`
	Errors                []string `json:"errors"`
	Reason                string   `json:"reason,omitempty"`
	StoppedCount          int      `json:"stopped_count"`
	FailedCount           int      `json:"failed_count"`
}

// TerminalCleanupResponse wraps POST /v1/workbench/cleanup responses.
type TerminalCleanupResponse struct {
	OK     bool                  `json:"ok"`
	Report TerminalCleanupReport `json:"report"`
}

// TerminalRun calls POST /v1/workbench/terminals/run.
func (c *Client) TerminalRun(ctx context.Context, req *TerminalRunPayload) (*TerminalRunResult, error) {
	var resp TerminalRunResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/terminals/run", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalRun: %w", err)
	}
	return &resp, nil
}

// TerminalRead calls GET /v1/workbench/terminals/read.
func (c *Client) TerminalRead(ctx context.Context, req *TerminalReadPayload) (*TerminalReadResult, error) {
	q := url.Values{}
	if req != nil {
		if req.TerminalID != "" {
			q.Set("terminal_id", req.TerminalID)
		}
		if req.Lines > 0 {
			q.Set("lines", strconv.FormatInt(int64(req.Lines), 10))
		}
		if req.BotID != "" {
			q.Set("bot_id", req.BotID)
		}
		if req.SessionID != "" {
			q.Set("session_id", req.SessionID)
		}
		if req.WorktreeID != "" {
			q.Set("worktree_id", req.WorktreeID)
		}
	}
	var resp TerminalReadResult
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/workbench/terminals/read", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("TerminalRead: %w", err)
	}
	if resp.Ports == nil {
		resp.Ports = []int32{}
	}
	return &resp, nil
}

// TerminalWait calls POST /v1/workbench/terminals/wait.
func (c *Client) TerminalWait(ctx context.Context, req *TerminalWaitPayload) (*TerminalWaitResult, error) {
	var resp TerminalWaitResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/terminals/wait", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalWait: %w", err)
	}
	return &resp, nil
}

// TerminalKill calls POST /v1/workbench/terminals/kill.
func (c *Client) TerminalKill(ctx context.Context, req *TerminalKillPayload) (*TerminalKillResult, error) {
	var resp TerminalKillResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/terminals/kill", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalKill: %w", err)
	}
	if resp.ReleasedLeaseIDs == nil {
		resp.ReleasedLeaseIDs = []string{}
	}
	if resp.ReleasedPorts == nil {
		resp.ReleasedPorts = []int32{}
	}
	return &resp, nil
}

// TerminalStage calls POST /v1/workbench/stage.
func (c *Client) TerminalStage(ctx context.Context, req *TerminalStagePayload) (*TerminalStageResult, error) {
	var resp TerminalStageResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/stage", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalStage: %w", err)
	}
	return &resp, nil
}

// TerminalList calls GET /v1/workbench/list.
func (c *Client) TerminalList(ctx context.Context, includeExited bool, botID, sessionID string) (*TerminalListResult, error) {
	q := url.Values{}
	if includeExited {
		q.Set("include_exited", "true")
	}
	if strings.TrimSpace(botID) != "" {
		q.Set("bot_id", strings.TrimSpace(botID))
	}
	if strings.TrimSpace(sessionID) != "" {
		q.Set("session_id", strings.TrimSpace(sessionID))
	}
	var resp TerminalListResult
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/workbench/list", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("TerminalList: %w", err)
	}
	if resp.Leases == nil {
		resp.Leases = []TerminalLeaseView{}
	}
	if resp.Terminals == nil {
		resp.Terminals = []TerminalItemView{}
	}
	return &resp, nil
}

// TerminalCleanup calls POST /v1/workbench/cleanup.
func (c *Client) TerminalCleanup(ctx context.Context, req *TerminalCleanupPayload) (*TerminalCleanupResponse, error) {
	var resp TerminalCleanupResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/cleanup", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalCleanup: %w", err)
	}
	if resp.Report.CleanedLeases == nil {
		resp.Report.CleanedLeases = []string{}
	}
	if resp.Report.TerminatedTerminals == nil {
		resp.Report.TerminatedTerminals = []string{}
	}
	if resp.Report.ReleasedPorts == nil {
		resp.Report.ReleasedPorts = []int{}
	}
	if resp.Report.Errors == nil {
		resp.Report.Errors = []string{}
	}
	return &resp, nil
}

// ProjectWorktreeCreatePayload encodes explicit options for POST /v1/projects/{pid}/worktrees.
type ProjectWorktreeCreatePayload struct {
	Branch           string `json:"branch"`
	BaseBranch       string `json:"base_branch,omitempty"`
	CreateBranch     *bool  `json:"create_branch,omitempty"`
	DisplayName      string `json:"display_name,omitempty"`
	ParentWorktreeID string `json:"parent_worktree_id,omitempty"`
	AcquireLease     *bool  `json:"acquire_lease,omitempty"`
	LeaseMode        string `json:"lease_mode,omitempty"`
}

// CreateProjectWorktreeWithOptions calls POST /v1/projects/{pid}/worktrees preserving
// explicit boolean flags such as acquire_lease and create_branch.
func (c *Client) CreateProjectWorktreeWithOptions(ctx context.Context, projectID string, req *ProjectWorktreeCreatePayload) (*WorktreeCreateResponse, error) {
	encPID, err := encodePathParam("pid", projectID)
	if err != nil {
		return nil, fmt.Errorf("CreateProjectWorktreeWithOptions: %w", err)
	}
	var resp WorktreeCreateResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/projects/"+encPID+"/worktrees", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("CreateProjectWorktreeWithOptions: %w", err)
	}
	resp.ensureNonNilSlices()
	return &resp, nil
}

// SearchPublicMemoryRaw calls POST /v1/memory/search and preserves all returned
// fields while guaranteeing non-nil items and hits slices.
func (c *Client) SearchPublicMemoryRaw(ctx context.Context, req *PublicMemorySearchRequest) (map[string]any, error) {
	resp, err := c.postMap(ctx, "SearchPublicMemoryRaw", "/v1/memory/search", req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		resp = map[string]any{}
	}
	if _, ok := resp["items"]; !ok || resp["items"] == nil {
		resp["items"] = []any{}
	}
	if _, ok := resp["hits"]; !ok || resp["hits"] == nil {
		resp["hits"] = []any{}
	}
	return resp, nil
}

func (c *Client) postMap(ctx context.Context, op, routePath string, body any) (map[string]any, error) {
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodPost, routePath, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return resp, nil
}
