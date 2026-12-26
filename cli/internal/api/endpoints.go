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

// CreateWorkflowMap calls POST /v1/workflows preserving explicit boolean
// false fields (such as enabled: false) and returning the generated WorkflowView.
func (c *Client) CreateWorkflowMap(ctx context.Context, body map[string]any) (*WorkflowView, error) {
	var resp WorkflowView
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workflows", nil, body, &resp); err != nil {
		return nil, fmt.Errorf("CreateWorkflow: %w", err)
	}
	return &resp, nil
}

// UpdateWorkflowPatch calls PATCH /v1/workflows/:wf_id with exact JSON keys
// so explicit false booleans and SQL NULL resets are transmitted verbatim.
func (c *Client) UpdateWorkflowPatch(ctx context.Context, wfID string, body map[string]any) (*WorkflowView, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("UpdateWorkflow: %w", err)
	}
	var resp WorkflowView
	if err := c.tr.DoJSON(ctx, http.MethodPatch, "/v1/workflows/"+encodedID, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("UpdateWorkflow: %w", err)
	}
	return &resp, nil
}

// RunWorkflowMap calls POST /v1/workflows/:wf_id/run preserving explicit empty
// JSON objects such as event_payload: {}.
func (c *Client) RunWorkflowMap(ctx context.Context, wfID string, body map[string]any) (*TriggerWorkflowResponse, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("RunWorkflow: %w", err)
	}
	var resp TriggerWorkflowResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workflows/"+encodedID+"/run", nil, body, &resp); err != nil {
		return nil, fmt.Errorf("RunWorkflow: %w", err)
	}
	return &resp, nil
}

// ListWorkflowRunsMap calls GET /v1/workflows/:wf_id/runs and returns raw JSON
// objects so zero-valued integer fields (precheck_exit: 0, duration_ms: 0) and
// empty items slices are preserved verbatim.
func (c *Client) ListWorkflowRunsMap(ctx context.Context, wfID, cursor string, limit int32) (map[string]any, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("ListWorkflowRuns: %w", err)
	}
	q := url.Values{}
	if strings.TrimSpace(cursor) != "" {
		q.Set("cursor", strings.TrimSpace(cursor))
	}
	if limit > 0 {
		q.Set("limit", strconv.FormatInt(int64(limit), 10))
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/workflows/"+encodedID+"/runs", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("ListWorkflowRuns: %w", err)
	}
	return ensureMapSlices(resp, "items"), nil
}

// GetWorkflowRunMap calls GET /v1/workflows/:wf_id/runs/:wfr_id and returns the
// decoded JSON map so zero-valued integer fields (precheck_exit: 0, duration_ms: 0)
// are preserved verbatim.
func (c *Client) GetWorkflowRunMap(ctx context.Context, wfID, wfrID string) (map[string]any, error) {
	encWF, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("GetWorkflowRun: %w", err)
	}
	encRun, err := encodePathParam("wfr_id", strings.TrimSpace(wfrID))
	if err != nil {
		return nil, fmt.Errorf("GetWorkflowRun: %w", err)
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/workflows/"+encWF+"/runs/"+encRun, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkflowRun: %w", err)
	}
	return resp, nil
}

// DelegationFollowupRequest continues or reassigns a delegation via POST
// /v1/delegate/followup while preserving explicit dispatch_run=false.
type DelegationFollowupRequest struct {
	TaskID             string   `json:"task_id"`
	To                 string   `json:"to,omitempty"`
	FromBotID          string   `json:"from_bot_id,omitempty"`
	FromSessionID      string   `json:"from_session_id,omitempty"`
	WorktreeID         string   `json:"worktree_id,omitempty"`
	Instruction        string   `json:"instruction,omitempty"`
	Fresh              bool     `json:"fresh,omitempty"`
	HarnessID          string   `json:"harness_id,omitempty"`
	Model              string   `json:"model,omitempty"`
	ThinkingEffort     string   `json:"thinking_effort,omitempty"`
	WaitTimeoutSeconds *float64 `json:"wait_timeout_seconds,omitempty"`
	WaitNote           string   `json:"wait_note,omitempty"`
	DispatchRun        bool     `json:"dispatch_run"`
}

// DelegationDoneRequest reports delegation completion via POST /v1/delegate/done
// while preserving explicit empty JSON objects (`{}`) in result via json.RawMessage.
type DelegationDoneRequest struct {
	TaskID        string                     `json:"task_id"`
	DispatchID    string                     `json:"dispatch_id"`
	FromBotID     string                     `json:"from_bot_id,omitempty"`
	FromSessionID string                     `json:"from_session_id,omitempty"`
	Status        string                     `json:"status"`
	Result        json.RawMessage            `json:"result,omitempty"`
	Summary       string                     `json:"summary,omitempty"`
	Artifacts     []DelegationArtifactHandle `json:"artifacts,omitempty"`
}

// MailSendRequest sends a point-to-point mailbox message via POST /v1/mail/send
// while preserving explicit wake_target=false.
type MailSendRequest struct {
	FromBotID     string          `json:"from_bot_id,omitempty"`
	FromSessionID string          `json:"from_session_id,omitempty"`
	To            string          `json:"to,omitempty"`
	ItemID        string          `json:"item_id,omitempty"`
	SessionID     string          `json:"session_id,omitempty"`
	NewSession    bool            `json:"new_session,omitempty"`
	Body          string          `json:"body"`
	Kind          string          `json:"kind"`
	Payload       json.RawMessage `json:"payload,omitempty"`
	ThreadID      string          `json:"thread_id,omitempty"`
	WorktreeID    string          `json:"worktree_id,omitempty"`
	WakeTarget    bool            `json:"wake_target"`
}

// MailAskRequest sends a peer Bot question via POST /v1/mail/ask while
// preserving explicit empty JSON objects (`{}`) in payload via json.RawMessage.
type MailAskRequest struct {
	FromBotID      string          `json:"from_bot_id,omitempty"`
	FromSessionID  string          `json:"from_session_id,omitempty"`
	To             string          `json:"to,omitempty"`
	ItemID         string          `json:"item_id,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	NewSession     bool            `json:"new_session,omitempty"`
	Question       string          `json:"question"`
	Wait           bool            `json:"wait,omitempty"`
	TimeoutSeconds float64         `json:"timeout_seconds,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	ThreadID       string          `json:"thread_id,omitempty"`
	WorktreeID     string          `json:"worktree_id,omitempty"`
}

// MailReplyRequest replies to a mailbox message via POST /v1/mail/reply while
// preserving explicit empty JSON objects (`{}`) in payload via json.RawMessage.
type MailReplyRequest struct {
	FromBotID     string          `json:"from_bot_id,omitempty"`
	FromSessionID string          `json:"from_session_id,omitempty"`
	ReplyToMsgID  string          `json:"reply_to_msg_id"`
	Body          string          `json:"body"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// MailInboxRequest reads pending mailbox messages via POST /v1/mail/inbox
// while preserving explicit include_queued=false.
type MailInboxRequest struct {
	BotID         string `json:"bot_id,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	MarkConsumed  bool   `json:"mark_consumed"`
	IncludeQueued *bool  `json:"include_queued,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// DelegateStart calls POST /v1/delegate/start preserving explicit dispatch_run=false
// and top-level task_id/items fields in the raw response.
func (c *Client) DelegateStart(ctx context.Context, body any) (map[string]any, error) {
	return c.postMap(ctx, "DelegateStart", "/v1/delegate/start", body)
}

// DelegateFollowup calls POST /v1/delegate/followup preserving explicit
// dispatch_run=false and full task/dispatch fields (progress_summary, progress_note, result: {}).
func (c *Client) DelegateFollowup(ctx context.Context, req *DelegationFollowupRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateFollowup", "/v1/delegate/followup", req)
}

// DelegateStatus calls POST /v1/delegate/status preserving full task/dispatch
// fields (progress_summary, progress_note, result: {}) and non-nil tasks/dispatches slices.
func (c *Client) DelegateStatus(ctx context.Context, req *DelegationStatusRequest) (map[string]any, error) {
	resp, err := c.postMap(ctx, "DelegateStatus", "/v1/delegate/status", req)
	if err != nil {
		return nil, err
	}
	return ensureMapSlices(resp, "tasks", "dispatches"), nil
}

// DelegateWait calls POST /v1/delegate/wait preserving all response fields verbatim.
func (c *Client) DelegateWait(ctx context.Context, req *WaitDelegationRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateWait", "/v1/delegate/wait", req)
}

// DelegateDone calls POST /v1/delegate/done preserving explicit result: {} on
// both request and response payloads plus full task/dispatch fields.
func (c *Client) DelegateDone(ctx context.Context, req *DelegationDoneRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateDone", "/v1/delegate/done", req)
}

// DelegateCancel calls POST /v1/delegate/cancel preserving all response fields verbatim.
func (c *Client) DelegateCancel(ctx context.Context, req *CancelDelegationRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateCancel", "/v1/delegate/cancel", req)
}

// MailSend calls POST /v1/mail/send preserving explicit wake_target=false.
func (c *Client) MailSend(ctx context.Context, req *MailSendRequest) (*SendBotMailResponse, error) {
	var resp SendBotMailResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/mail/send", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("MailSend: %w", err)
	}
	return &resp, nil
}

// MailAsk calls POST /v1/mail/ask preserving explicit empty payload objects (`{}`).
func (c *Client) MailAsk(ctx context.Context, req *MailAskRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailAsk", "/v1/mail/ask", req)
}

// MailReply calls POST /v1/mail/reply preserving explicit empty payload objects (`{}`).
func (c *Client) MailReply(ctx context.Context, req *MailReplyRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailReply", "/v1/mail/reply", req)
}

// MailInbox calls POST /v1/mail/inbox preserving explicit include_queued=false.
func (c *Client) MailInbox(ctx context.Context, req *MailInboxRequest) (*ListBotMailInboxResponse, error) {
	var resp ListBotMailInboxResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/mail/inbox", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("MailInbox: %w", err)
	}
	resp.ensureNonNilSlices()
	return &resp, nil
}

// GitHubPolicyUpdateRequest encodes PUT /v1/connectors/github/policy while
// preserving explicit empty allowed_bot_ids slices (`[]`).
type GitHubPolicyUpdateRequest struct {
	Mode          string   `json:"mode"`
	AllowedBotIDs []string `json:"allowed_bot_ids"`
}

// UpdateGitHubPolicyExact calls PUT /v1/connectors/github/policy preserving
// explicit empty allowed_bot_ids slices (`[]`).
func (c *Client) UpdateGitHubPolicyExact(ctx context.Context, req *GitHubPolicyUpdateRequest) (*GitHubAccessPolicyView, error) {
	var resp GitHubAccessPolicyView
	if err := c.tr.DoJSON(ctx, http.MethodPut, "/v1/connectors/github/policy", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("UpdateGitHubPolicy: %w", err)
	}
	resp.ensureNonNilSlices()
	return &resp, nil
}

// GitHubWatchPRRequest registers a one-shot PR watch via POST /v1/github/watch-pr
// while preserving explicit max_fix=0.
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

// GitHubWatchPR calls POST /v1/github/watch-pr preserving explicit max_fix=0.
func (c *Client) GitHubWatchPR(ctx context.Context, req *GitHubWatchPRRequest) (*PublicGitHubWatchPRView, error) {
	var resp PublicGitHubWatchPRView
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/github/watch-pr", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("GitHubWatchPR: %w", err)
	}
	resp.ensureNonNilSlices()
	return &resp, nil
}

// ProjectWorktreeCreatePayload encodes explicit options for POST /v1/projects/{pid}/worktrees
// while preserving explicit acquire_lease=false and create_branch=false.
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

// GetWorkItemAttachmentBase64 fetches a work item attachment encoded as base64
// JSON from GET /v1/items/{item_id}/attachments/{attachment_id}?encoding=base64.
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

// TerminalRunResult preserves exact exit_code=0 and command_ok=false fields
// returned by POST /v1/workbench/terminals/run.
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

// TerminalReadResult preserves exact exit_code=0 and ports fields returned by
// GET /v1/workbench/terminals/read.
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

// TerminalWaitResult preserves exact boolean matched, exit_code=0, and
// command_ok=false fields returned by POST /v1/workbench/terminals/wait.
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

// TerminalCleanupPayload encodes POST /v1/workbench/cleanup requests.
type TerminalCleanupPayload struct {
	LeaseID   string `json:"lease_id,omitempty"`
	AllOwned  bool   `json:"all_owned,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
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

// TerminalKill calls POST /v1/workbench/terminals/kill preserving exact JSON fields.
func (c *Client) TerminalKill(ctx context.Context, req *TerminalKillPayload) (map[string]any, error) {
	resp, err := c.postMap(ctx, "TerminalKill", "/v1/workbench/terminals/kill", req)
	if err != nil {
		return nil, err
	}
	return ensureMapSlices(resp, "released_lease_ids", "released_ports"), nil
}

// TerminalStage calls POST /v1/workbench/stage preserving exact JSON fields.
func (c *Client) TerminalStage(ctx context.Context, req *TerminalStagePayload) (map[string]any, error) {
	return c.postMap(ctx, "TerminalStage", "/v1/workbench/stage", req)
}

// TerminalList calls GET /v1/workbench/list preserving exited_hidden_count and non-nil slices.
func (c *Client) TerminalList(ctx context.Context, includeExited bool, botID, sessionID string) (map[string]any, error) {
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
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/workbench/list", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("TerminalList: %w", err)
	}
	return ensureMapSlices(resp, "leases", "terminals"), nil
}

// TerminalCleanup calls POST /v1/workbench/cleanup preserving the nested report object.
func (c *Client) TerminalCleanup(ctx context.Context, req *TerminalCleanupPayload) (map[string]any, error) {
	resp, err := c.postMap(ctx, "TerminalCleanup", "/v1/workbench/cleanup", req)
	if err != nil {
		return nil, err
	}
	if report, ok := resp["report"].(map[string]any); ok {
		ensureMapSlices(report, "cleaned_leases", "terminated_terminals", "released_ports", "errors")
	}
	return resp, nil
}

// AskUserRaw calls POST /internal/v1/ask and returns the decoded JSON map so
// timeout cancellation metadata (cancelled=true) is preserved verbatim.
func (c *Client) AskUserRaw(ctx context.Context, req *AskUserRequest) (map[string]any, error) {
	return c.postMap(ctx, "AskUserRaw", "/internal/v1/ask", req)
}

// ProposeBotSoulEdit calls POST /internal/v1/bots/soul/propose and returns the
// decoded JSON map so explicit false booleans (such as approved: false on
// rejection) and zero line counts are preserved verbatim.
func (c *Client) ProposeBotSoulEdit(ctx context.Context, req *InternalProposeBotSoulEditRequest) (map[string]any, error) {
	return c.postMap(ctx, "ProposeBotSoulEdit", "/internal/v1/bots/soul/propose", req)
}

// BrowserOpenRequest opens a browser tab via POST /internal/v1/browser/open
// while preserving explicit empty profile_id for bridge-side default selection.
type BrowserOpenRequest struct {
	ProfileID      string `json:"profile_id"`
	URL            string `json:"url"`
	Title          string `json:"title,omitempty"`
	IsPinned       bool   `json:"is_pinned"`
	ComputerTarget string `json:"computer_target,omitempty"`
}

// BrowserSnapshotRequest captures an incremental DOM/accessibility snapshot via
// POST /internal/v1/browser/snapshot while preserving explicit false booleans.
type BrowserSnapshotRequest struct {
	BrowserTabID    string `json:"browser_tab_id"`
	Delta           bool   `json:"delta"`
	InteractiveOnly bool   `json:"interactive_only"`
	Compact         bool   `json:"compact"`
	Selector        string `json:"selector,omitempty"`
}

// BrowserActionRequest runs a single browser action via POST /internal/v1/browser/action
// preserving explicit empty --value="" inputs via *string and typed extra_args.
type BrowserActionRequest struct {
	BrowserTabID    string                          `json:"browser_tab_id"`
	Action          string                          `json:"action"`
	URL             string                          `json:"url,omitempty"`
	Ref             string                          `json:"ref,omitempty"`
	Selector        string                          `json:"selector,omitempty"`
	Value           *string                         `json:"value,omitempty"`
	SecretRef       *InternalBrowserSecretRef       `json:"secret_ref,omitempty"`
	Key             string                          `json:"key,omitempty"`
	ExpectURL       string                          `json:"expect_url,omitempty"`
	Delta           *bool                           `json:"delta,omitempty"`
	InteractiveOnly *bool                           `json:"interactive_only,omitempty"`
	Compact         *bool                           `json:"compact,omitempty"`
	TimeoutMS       int                             `json:"timeout_ms,omitempty"`
	ExtraArgs       *InternalBrowserActionExtraArgs `json:"extra_args,omitempty"`
}

// BrowserHandoffResumeRequest resumes a tab after human intervention via
// POST /internal/v1/browser/handoff_resume while preserving explicit
// zero-valued expected_control_epoch guards via *int64.
type BrowserHandoffResumeRequest struct {
	BrowserTabID         string `json:"browser_tab_id"`
	Action               string `json:"action"`
	Note                 string `json:"note,omitempty"`
	ExpectedControlEpoch *int64 `json:"expected_control_epoch,omitempty"`
}

// BrowserBatchRequest executes a sequence of actions via POST /internal/v1/browser/batch
// preserving explicit bail=false and verbatim JSON step objects.
type BrowserBatchRequest struct {
	BrowserTabID string          `json:"browser_tab_id"`
	Steps        json.RawMessage `json:"steps"`
	Bail         bool            `json:"bail"`
	ExpectURL    string          `json:"expect_url,omitempty"`
}

// InternalBrowserPost posts a browser bridge action to /internal/v1/browser/<action>.
func (c *Client) InternalBrowserPost(ctx context.Context, action string, body any) (map[string]any, error) {
	return c.postMap(ctx, "InternalBrowserPost("+action+")", "/internal/v1/browser/"+action, body)
}

func (c *Client) postMap(ctx context.Context, op, routePath string, body any) (map[string]any, error) {
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodPost, routePath, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return resp, nil
}

func ensureMapSlices(m map[string]any, keys ...string) map[string]any {
	if m == nil {
		m = map[string]any{}
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok || m[k] == nil {
			m[k] = []any{}
		}
	}
	return m
}
