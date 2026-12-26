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

// SwarmStatusRequest queries delegation tasks and dispatches.
type SwarmStatusRequest struct {
	SwarmID string `json:"swarm_id,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
	Status  string `json:"status,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// SwarmReassignRequest continues or reassigns a delegation task.
type SwarmReassignRequest struct {
	TaskID             string   `json:"task_id"`
	To                 string   `json:"to,omitempty"`
	SwarmID            string   `json:"swarm_id,omitempty"`
	WorktreeID         string   `json:"worktree_id,omitempty"`
	Reason             string   `json:"reason,omitempty"`
	Instruction        string   `json:"instruction,omitempty"`
	Fresh              bool     `json:"fresh,omitempty"`
	HarnessID          string   `json:"harness_id,omitempty"`
	Model              string   `json:"model,omitempty"`
	ThinkingEffort     string   `json:"thinking_effort,omitempty"`
	WaitTimeoutSeconds *float64 `json:"wait_timeout_seconds,omitempty"`
	WaitNote           string   `json:"wait_note,omitempty"`
	DispatchRun        bool     `json:"dispatch_run"`
}

// SwarmCompleteRequest reports task progress or terminal completion.
type SwarmCompleteRequest struct {
	TaskID     string           `json:"task_id"`
	DispatchID string           `json:"dispatch_id,omitempty"`
	Status     string           `json:"status"`
	Result     json.RawMessage  `json:"result,omitempty"`
	Summary    string           `json:"summary,omitempty"`
	Artifacts  []ArtifactHandle `json:"artifacts,omitempty"`
	SwarmID    string           `json:"swarm_id,omitempty"`
}

// SwarmCancelRequest cancels a delegation task and stops its active or queued run.
type SwarmCancelRequest struct {
	TaskID  string `json:"task_id"`
	Reason  string `json:"reason,omitempty"`
	SwarmID string `json:"swarm_id,omitempty"`
}

// SwarmWaitRequest waits synchronously for a delegation task to settle.
type SwarmWaitRequest struct {
	TaskID         string   `json:"task_id"`
	Until          string   `json:"until,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	SwarmID        string   `json:"swarm_id,omitempty"`
}

// EventWaitCreateRequest registers a persistent SQLite event/deadline wait.
type EventWaitCreateRequest struct {
	WaitKind       string   `json:"wait_kind"`
	MatchRefID     string   `json:"match_ref_id,omitempty"`
	WorkItemID     string   `json:"work_item_id,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	DeadlineAt     string   `json:"deadline_at,omitempty"`
	PromptNote     string   `json:"prompt_note,omitempty"`
}

// EventWaitListRequest filters persistent event waits.
type EventWaitListRequest struct {
	WaitKind   string
	MatchRefID string
	WorkItemID string
	State      string
	Limit      int
}

// MailSendRequest sends a point-to-point mailbox message via POST /internal/v1/mail/send.
type MailSendRequest struct {
	To         string          `json:"to,omitempty"`
	ItemID     string          `json:"item_id,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	NewSession bool            `json:"new_session,omitempty"`
	Body       string          `json:"body"`
	Kind       string          `json:"kind"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	SwarmID    string          `json:"swarm_id,omitempty"`
	ThreadID   string          `json:"thread_id,omitempty"`
	WorktreeID string          `json:"worktree_id,omitempty"`
	WakeTarget bool            `json:"wake_target"`
}

// MailAskRequest asks a peer Bot a question via POST /internal/v1/mail/ask.
type MailAskRequest struct {
	To             string          `json:"to,omitempty"`
	ItemID         string          `json:"item_id,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	NewSession     bool            `json:"new_session,omitempty"`
	Question       string          `json:"question"`
	Wait           bool            `json:"wait"`
	TimeoutSeconds *float64        `json:"timeout_seconds,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	SwarmID        string          `json:"swarm_id,omitempty"`
	ThreadID       string          `json:"thread_id,omitempty"`
	WorktreeID     string          `json:"worktree_id,omitempty"`
}

// MailInboxRequest reads pending mailbox messages via POST /internal/v1/mail/inbox.
type MailInboxRequest struct {
	SwarmID       string `json:"swarm_id,omitempty"`
	MarkConsumed  bool   `json:"mark_consumed"`
	IncludeQueued *bool  `json:"include_queued,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// MailReplyRequest replies to a mailbox message via POST /internal/v1/mail/reply.
type MailReplyRequest struct {
	ReplyToMsgID string          `json:"reply_to_msg_id"`
	Body         string          `json:"body"`
	Payload      json.RawMessage `json:"payload,omitempty"`
	SwarmID      string          `json:"swarm_id,omitempty"`
}

// DelegateStart calls POST /internal/v1/delegate/start.
func (c *Client) DelegateStart(ctx context.Context, body any) (map[string]any, error) {
	return c.postMap(ctx, "DelegateStart", "/internal/v1/delegate/start", body)
}

// DelegateFollowup calls POST /internal/v1/delegate/followup.
func (c *Client) DelegateFollowup(ctx context.Context, req *SwarmReassignRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateFollowup", "/internal/v1/delegate/followup", req)
}

// DelegateStatus calls POST /internal/v1/delegate/status.
func (c *Client) DelegateStatus(ctx context.Context, req *SwarmStatusRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateStatus", "/internal/v1/delegate/status", req)
}

// DelegateWait calls POST /internal/v1/delegate/wait.
func (c *Client) DelegateWait(ctx context.Context, req *SwarmWaitRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateWait", "/internal/v1/delegate/wait", req)
}

// DelegateDone calls POST /internal/v1/delegate/done.
func (c *Client) DelegateDone(ctx context.Context, req *SwarmCompleteRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateDone", "/internal/v1/delegate/done", req)
}

// DelegateCancel calls POST /internal/v1/delegate/cancel.
func (c *Client) DelegateCancel(ctx context.Context, req *SwarmCancelRequest) (map[string]any, error) {
	return c.postMap(ctx, "DelegateCancel", "/internal/v1/delegate/cancel", req)
}

// EventWaitCreate calls POST /internal/v1/waits.
func (c *Client) EventWaitCreate(ctx context.Context, req *EventWaitCreateRequest) (map[string]any, error) {
	return c.postMap(ctx, "EventWaitCreate", "/internal/v1/waits", req)
}

// EventWaitList calls GET /internal/v1/waits.
func (c *Client) EventWaitList(ctx context.Context, req *EventWaitListRequest) (map[string]any, error) {
	q := url.Values{}
	if req != nil {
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
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/internal/v1/waits", q, nil, &out); err != nil {
		return nil, fmt.Errorf("EventWaitList: %w", err)
	}
	return out, nil
}

// EventWaitCancel calls POST /internal/v1/waits/:wait_id/cancel.
func (c *Client) EventWaitCancel(ctx context.Context, waitID string) (map[string]any, error) {
	path := "/internal/v1/waits/" + url.PathEscape(strings.TrimSpace(waitID)) + "/cancel"
	return c.postMap(ctx, "EventWaitCancel", path, map[string]any{})
}

// SwarmStatus calls POST /internal/v1/swarm/status.
func (c *Client) SwarmStatus(ctx context.Context, req *SwarmStatusRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmStatus", "/internal/v1/swarm/status", req)
}

// SwarmReassign calls POST /internal/v1/swarm/reassign.
func (c *Client) SwarmReassign(ctx context.Context, req *SwarmReassignRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmReassign", "/internal/v1/swarm/reassign", req)
}

// SwarmComplete calls POST /internal/v1/swarm/complete.
func (c *Client) SwarmComplete(ctx context.Context, req *SwarmCompleteRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmComplete", "/internal/v1/swarm/complete", req)
}

// SwarmCancel calls POST /internal/v1/swarm/cancel.
func (c *Client) SwarmCancel(ctx context.Context, req *SwarmCancelRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmCancel", "/internal/v1/swarm/cancel", req)
}

// SwarmWait calls POST /internal/v1/swarm/wait.
func (c *Client) SwarmWait(ctx context.Context, req *SwarmWaitRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmWait", "/internal/v1/swarm/wait", req)
}

// MailSend calls POST /internal/v1/mail/send.
func (c *Client) MailSend(ctx context.Context, req *MailSendRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailSend", "/internal/v1/mail/send", req)
}

// MailAsk calls POST /internal/v1/mail/ask.
func (c *Client) MailAsk(ctx context.Context, req *MailAskRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailAsk", "/internal/v1/mail/ask", req)
}

// MailInbox calls POST /internal/v1/mail/inbox.
func (c *Client) MailInbox(ctx context.Context, req *MailInboxRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailInbox", "/internal/v1/mail/inbox", req)
}

// MailReply calls POST /internal/v1/mail/reply.
func (c *Client) MailReply(ctx context.Context, req *MailReplyRequest) (map[string]any, error) {
	return c.postMap(ctx, "MailReply", "/internal/v1/mail/reply", req)
}
