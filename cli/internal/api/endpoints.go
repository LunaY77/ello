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

// BotOfferToolsPayload encodes explicit boolean tool toggles without dropping false values.
type BotOfferToolsPayload struct {
	Web      bool `json:"web"`
	Browser  bool `json:"browser"`
	Terminal bool `json:"terminal"`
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
func (c *Client) SubmitBotOffer(ctx context.Context, req *BotOfferPayload) (*InternalBotOfferResponse, error) {
	var resp InternalBotOfferResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/bots/offer", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SubmitBotOffer: %w", err)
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
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	Lease          string   `json:"lease,omitempty"`
	LeaseID        string   `json:"lease_id,omitempty"`
	ItemID         string   `json:"item_id,omitempty"`
	Focus          *bool    `json:"focus,omitempty"`
	Split          string   `json:"split,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
}

// SpaceBrowserOpenPayload encodes explicit options for POST /internal/v1/workbench/browser/open.
type SpaceBrowserOpenPayload struct {
	URL         string `json:"url"`
	Split       string `json:"split,omitempty"`
	ReuseOrigin *bool  `json:"reuse_origin,omitempty"`
	Focus       *bool  `json:"focus,omitempty"`
	Title       string `json:"title,omitempty"`
	LeaseID     string `json:"lease_id,omitempty"`
	Summary     string `json:"summary,omitempty"`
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
	Title          string   `json:"title,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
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
func (c *Client) SpaceTerminalRun(ctx context.Context, req *SpaceTerminalRunPayload) (*InternalWorkbenchTerminalRunResponse, error) {
	var resp InternalWorkbenchTerminalRunResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/terminal/run", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceTerminalRun: %w", err)
	}
	return &resp, nil
}

// SpaceBrowserOpen calls POST /internal/v1/workbench/browser/open.
func (c *Client) SpaceBrowserOpen(ctx context.Context, req *SpaceBrowserOpenPayload) (*InternalWorkbenchBrowserOpenResponse, error) {
	var resp InternalWorkbenchBrowserOpenResponse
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
func (c *Client) SpaceStage(ctx context.Context, req *SpaceStagePayload) (*InternalWorkbenchStageResponse, error) {
	var resp InternalWorkbenchStageResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/internal/v1/workbench/stage", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("SpaceStage: %w", err)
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
