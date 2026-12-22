package api

import (
	"context"
	"encoding/json"
)

// SwarmSpawnItem describes one task entry in a batch fan-out spawn request.
type SwarmSpawnItem struct {
	To         string          `json:"to,omitempty"`
	Title      string          `json:"title"`
	Spec       json.RawMessage `json:"spec,omitempty"`
	WorkItemID string          `json:"work_item_id,omitempty"`
	WorktreeID string          `json:"worktree_id,omitempty"`
}

// SwarmSpawnRequest dispatches one or more Swarm tasks via POST /internal/v1/swarm/spawn.
type SwarmSpawnRequest struct {
	SwarmID     string           `json:"swarm_id,omitempty"`
	To          string           `json:"to,omitempty"`
	Title       string           `json:"title,omitempty"`
	Spec        json.RawMessage  `json:"spec,omitempty"`
	WorkItemID  string           `json:"work_item_id,omitempty"`
	WorktreeID  string           `json:"worktree_id,omitempty"`
	Items       []SwarmSpawnItem `json:"items,omitempty"`
	DispatchRun bool             `json:"dispatch_run"`
}

// SwarmStatusRequest queries Swarm tasks and dispatches via POST /internal/v1/swarm/status.
type SwarmStatusRequest struct {
	SwarmID string `json:"swarm_id,omitempty"`
	Status  string `json:"status,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// SwarmReassignRequest reassigns a Swarm task via POST /internal/v1/swarm/reassign.
type SwarmReassignRequest struct {
	TaskID      string `json:"task_id"`
	To          string `json:"to"`
	SwarmID     string `json:"swarm_id,omitempty"`
	WorktreeID  string `json:"worktree_id,omitempty"`
	Reason      string `json:"reason,omitempty"`
	DispatchRun bool   `json:"dispatch_run"`
}

// SwarmSubmitRequest submits a structured HandoffPayload via POST /internal/v1/swarm/submit.
type SwarmSubmitRequest struct {
	TaskID         string          `json:"task_id"`
	DispatchID     string          `json:"dispatch_id"`
	HandoffPayload json.RawMessage `json:"handoff_payload"`
	SwarmID        string          `json:"swarm_id,omitempty"`
}

// SwarmReviewRequest records an independent reviewer verdict via POST /internal/v1/swarm/review.
type SwarmReviewRequest struct {
	TaskID    string `json:"task_id"`
	ReceiptID string `json:"receipt_id"`
	Verdict   string `json:"verdict"`
	Notes     string `json:"notes,omitempty"`
}

// SwarmCompleteRequest reports task progress or terminal state via POST /internal/v1/swarm/complete.
type SwarmCompleteRequest struct {
	TaskID     string          `json:"task_id"`
	DispatchID string          `json:"dispatch_id"`
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result,omitempty"`
	Summary    string          `json:"summary,omitempty"`
	SwarmID    string          `json:"swarm_id,omitempty"`
}

// SwarmCancelRequest cancels a non-terminal Swarm task and stops its active or
// queued worker run via POST /internal/v1/swarm/cancel.
type SwarmCancelRequest struct {
	TaskID  string `json:"task_id"`
	Reason  string `json:"reason,omitempty"`
	SwarmID string `json:"swarm_id,omitempty"`
}

// SwarmWaitRequest waits synchronously for a Swarm task to reach an actionable,
// awaiting_verification, or terminal state via POST /internal/v1/swarm/wait.
type SwarmWaitRequest struct {
	TaskID         string   `json:"task_id"`
	Until          string   `json:"until,omitempty"`
	TimeoutSeconds *float64 `json:"timeout_seconds,omitempty"`
	SwarmID        string   `json:"swarm_id,omitempty"`
}

// MailSendRequest sends a persistent mailbox message via POST /internal/v1/mail/send.
type MailSendRequest struct {
	To         string          `json:"to"`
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
	To             string          `json:"to"`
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

// SwarmSpawn calls POST /internal/v1/swarm/spawn.
func (c *Client) SwarmSpawn(ctx context.Context, req *SwarmSpawnRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmSpawn", "/internal/v1/swarm/spawn", req)
}

// SwarmStatus calls POST /internal/v1/swarm/status.
func (c *Client) SwarmStatus(ctx context.Context, req *SwarmStatusRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmStatus", "/internal/v1/swarm/status", req)
}

// SwarmReassign calls POST /internal/v1/swarm/reassign.
func (c *Client) SwarmReassign(ctx context.Context, req *SwarmReassignRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmReassign", "/internal/v1/swarm/reassign", req)
}

// SwarmSubmit calls POST /internal/v1/swarm/submit.
func (c *Client) SwarmSubmit(ctx context.Context, req *SwarmSubmitRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmSubmit", "/internal/v1/swarm/submit", req)
}

// SwarmReview calls POST /internal/v1/swarm/review.
func (c *Client) SwarmReview(ctx context.Context, req *SwarmReviewRequest) (map[string]any, error) {
	return c.postMap(ctx, "SwarmReview", "/internal/v1/swarm/review", req)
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
