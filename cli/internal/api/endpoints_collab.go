package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ArtifactHandle describes an optional verifiable output pointer reported on completion.
type ArtifactHandle struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Label string `json:"label,omitempty"`
}

// DelegateStatusPayload queries delegation tasks and dispatches via POST /v1/delegate/status.
type DelegateStatusPayload struct {
	TaskID          string `json:"task_id,omitempty"`
	CallerSessionID string `json:"caller_session_id,omitempty"`
	Status          string `json:"status,omitempty"`
	Limit           int    `json:"limit,omitempty"`
}

// DelegationFollowupRequest continues or reassigns a delegation via POST /v1/delegate/followup.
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

// DelegationDoneRequest reports delegation progress or completion via POST /v1/delegate/done.
type DelegationDoneRequest struct {
	TaskID        string           `json:"task_id"`
	DispatchID    string           `json:"dispatch_id,omitempty"`
	FromBotID     string           `json:"from_bot_id,omitempty"`
	FromSessionID string           `json:"from_session_id,omitempty"`
	Status        string           `json:"status"`
	Result        json.RawMessage  `json:"result,omitempty"`
	Summary       string           `json:"summary,omitempty"`
	Artifacts     []ArtifactHandle `json:"artifacts,omitempty"`
}

// DelegationCancelRequest cancels a delegation task via POST /v1/delegate/cancel.
type DelegationCancelRequest struct {
	TaskID        string `json:"task_id"`
	FromBotID     string `json:"from_bot_id,omitempty"`
	FromSessionID string `json:"from_session_id,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// DelegationWaitRequest waits synchronously for a delegation task via POST /v1/delegate/wait.
type DelegationWaitRequest struct {
	TaskID         string   `json:"task_id"`
	FromBotID      string   `json:"from_bot_id,omitempty"`
	FromSessionID  string   `json:"from_session_id,omitempty"`
	Until          string   `json:"until,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
}

// EventWaitCreateRequest registers a persistent SQLite event/deadline wait via POST /v1/waits.
type EventWaitCreateRequest struct {
	BotID          string   `json:"bot_id,omitempty"`
	SessionID      string   `json:"session_id,omitempty"`
	WaitKind       string   `json:"wait_kind"`
	MatchRefID     string   `json:"match_ref_id,omitempty"`
	WorkItemID     string   `json:"work_item_id,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	DeadlineAt     string   `json:"deadline_at,omitempty"`
	PromptNote     string   `json:"prompt_note,omitempty"`
}

// EventWaitListRequest filters persistent event waits via GET /v1/waits.
type EventWaitListRequest struct {
	BotID      string
	WaitKind   string
	MatchRefID string
	WorkItemID string
	State      string
	Limit      int
}

// MailSendRequest sends a point-to-point mailbox message via POST /v1/mail/send.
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

// MailAskRequest asks a peer Bot a question via POST /v1/mail/ask.
type MailAskRequest struct {
	FromBotID      string          `json:"from_bot_id,omitempty"`
	FromSessionID  string          `json:"from_session_id,omitempty"`
	To             string          `json:"to,omitempty"`
	ItemID         string          `json:"item_id,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	NewSession     bool            `json:"new_session,omitempty"`
	Question       string          `json:"question"`
	Wait           bool            `json:"wait"`
	TimeoutSeconds *float64        `json:"timeout_seconds,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	ThreadID       string          `json:"thread_id,omitempty"`
	WorktreeID     string          `json:"worktree_id,omitempty"`
}

// MailInboxRequest reads pending mailbox messages via POST /v1/mail/inbox.
type MailInboxRequest struct {
	BotID         string `json:"bot_id,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	MarkConsumed  bool   `json:"mark_consumed"`
	IncludeQueued *bool  `json:"include_queued,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// MailReplyRequest replies to a mailbox message via POST /v1/mail/reply.
type MailReplyRequest struct {
	FromBotID     string          `json:"from_bot_id,omitempty"`
	FromSessionID string          `json:"from_session_id,omitempty"`
	ReplyToMsgID  string          `json:"reply_to_msg_id"`
	Body          string          `json:"body"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// DelegateStart calls POST /v1/delegate/start.
func (c *Client) DelegateStart(ctx context.Context, body any) (map[string]any, error) {
	return c.postMap(ctx, "DelegateStart", "/v1/delegate/start", body)
}

// DelegateFollowup calls POST /v1/delegate/followup.
func (c *Client) DelegateFollowup(ctx context.Context, req *DelegationFollowupRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateFollowup", "/v1/delegate/followup", req)
}

// DelegateStatus calls POST /v1/delegate/status.
func (c *Client) DelegateStatus(ctx context.Context, req *DelegateStatusPayload) (map[string]any, error) {
	resp, err := c.postMap(ctx, "DelegateStatus", "/v1/delegate/status", req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		resp = map[string]any{}
	}
	if _, ok := resp["tasks"]; !ok || resp["tasks"] == nil {
		resp["tasks"] = []any{}
	}
	if _, ok := resp["dispatches"]; !ok || resp["dispatches"] == nil {
		resp["dispatches"] = []any{}
	}
	return resp, nil
}

// DelegateWait calls POST /v1/delegate/wait.
func (c *Client) DelegateWait(ctx context.Context, req *DelegationWaitRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateWait", "/v1/delegate/wait", req)
}

// DelegateDone calls POST /v1/delegate/done.
func (c *Client) DelegateDone(ctx context.Context, req *DelegationDoneRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateDone", "/v1/delegate/done", req)
}

// DelegateCancel calls POST /v1/delegate/cancel.
func (c *Client) DelegateCancel(ctx context.Context, req *DelegationCancelRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateCancel", "/v1/delegate/cancel", req)
}

// EventWaitCreate calls POST /v1/waits.
func (c *Client) EventWaitCreate(ctx context.Context, req *EventWaitCreateRequest) (map[string]any, error) {
	return c.postMap(ctx, "EventWaitCreate", "/v1/waits", req)
}

// EventWaitList calls GET /v1/waits.
func (c *Client) EventWaitList(ctx context.Context, req *EventWaitListRequest) (map[string]any, error) {
	q := url.Values{}
	if req != nil {
		if s := strings.TrimSpace(req.BotID); s != "" {
			q.Set("bot_id", s)
		}
		if s := strings.TrimSpace(req.WaitKind); s != "" {
			q.Set("wait_kind", s)
		}
		if s := strings.TrimSpace(req.MatchRefID); s != "" {
			q.Set("match_ref_id", s)
		}
		if s := strings.TrimSpace(req.WorkItemID); s != "" {
			q.Set("work_item_id", s)
		}
		if s := strings.TrimSpace(req.State); s != "" {
			q.Set("state", s)
		}
		if req.Limit > 0 {
			q.Set("limit", strconv.Itoa(req.Limit))
		}
	}
	var out map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/waits", q, nil, &out); err != nil {
		return nil, fmt.Errorf("EventWaitList: %w", err)
	}
	if out == nil {
		out = map[string]any{}
	}
	if _, ok := out["items"]; !ok || out["items"] == nil {
		out["items"] = []any{}
	}
	return out, nil
}

// EventWaitCancel calls POST /v1/waits/:wait_id/cancel.
func (c *Client) EventWaitCancel(ctx context.Context, waitID string) (map[string]any, error) {
	encoded, err := encodePathParam("wait_id", strings.TrimSpace(waitID))
	if err != nil {
		return nil, fmt.Errorf("EventWaitCancel: %w", err)
	}
	return c.postMap(ctx, "EventWaitCancel", "/v1/waits/"+encoded+"/cancel", map[string]any{})
}

// MailSend calls POST /v1/mail/send.
func (c *Client) MailSend(ctx context.Context, req *MailSendRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailSend", "/v1/mail/send", req)
}

// MailAsk calls POST /v1/mail/ask.
func (c *Client) MailAsk(ctx context.Context, req *MailAskRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailAsk", "/v1/mail/ask", req)
}

// MailInbox calls POST /v1/mail/inbox.
func (c *Client) MailInbox(ctx context.Context, req *MailInboxRequest) (map[string]any, error) {
	resp, err := c.postMap(ctx, "MailInbox", "/v1/mail/inbox", req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		resp = map[string]any{}
	}
	if _, ok := resp["items"]; !ok || resp["items"] == nil {
		resp["items"] = []any{}
	}
	return resp, nil
}

// MailReply calls POST /v1/mail/reply.
func (c *Client) MailReply(ctx context.Context, req *MailReplyRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailReply", "/v1/mail/reply", req)
}
