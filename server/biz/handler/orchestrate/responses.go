package orchestrate

import (
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
)

// InternalSwarmSpawnResponse is the response envelope for POST /internal/v1/swarm/spawn.
type InternalSwarmSpawnResponse struct {
	OK       bool                `json:"ok"`
	SwarmID  string              `json:"swarm_id"`
	Items    []swarm.SpawnResult `json:"items"`
	Task     *swarm.TaskView     `json:"task,omitempty"`
	Dispatch *swarm.DispatchView `json:"dispatch,omitempty"`
}

// InternalSwarmStatusResponse is the response envelope for POST /internal/v1/swarm/status.
type InternalSwarmStatusResponse struct {
	OK             bool                 `json:"ok"`
	SwarmID        string               `json:"swarm_id"`
	Tasks          []swarm.TaskView     `json:"tasks"`
	Dispatches     []swarm.DispatchView `json:"dispatches"`
	CountsByStatus map[string]int       `json:"counts_by_status"`
}

// InternalSwarmReassignResponse is the response envelope for POST /internal/v1/swarm/reassign.
type InternalSwarmReassignResponse struct {
	OK                  bool               `json:"ok"`
	Task                swarm.TaskView     `json:"task"`
	Dispatch            swarm.DispatchView `json:"dispatch"`
	WokeRunID           *string            `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string            `json:"delivery_disposition,omitempty"`
}

// InternalSwarmCompleteResponse is the response envelope for POST /internal/v1/swarm/complete.
type InternalSwarmCompleteResponse struct {
	OK       bool               `json:"ok"`
	Task     swarm.TaskView     `json:"task"`
	Dispatch swarm.DispatchView `json:"dispatch"`
}

// InternalSwarmSubmitResponse is the response envelope for POST /internal/v1/swarm/submit.
type InternalSwarmSubmitResponse struct {
	OK   bool                      `json:"ok"`
	Data swarm.VerificationOutcome `json:"data"`
}

// InternalSwarmReviewResponse is the response envelope for POST /internal/v1/swarm/review.
type InternalSwarmReviewResponse struct {
	OK   bool                      `json:"ok"`
	Data swarm.VerificationOutcome `json:"data"`
}

// InternalSwarmCancelResponse is the response envelope for POST /internal/v1/swarm/cancel.
type InternalSwarmCancelResponse struct {
	OK           bool                `json:"ok"`
	TaskID       string              `json:"task_id"`
	DispatchID   *string             `json:"dispatch_id,omitempty"`
	Status       swarm.TaskStatus    `json:"status"`
	RunCancelled bool                `json:"run_cancelled"`
	Reason       *string             `json:"reason,omitempty"`
	Task         swarm.TaskView      `json:"task"`
	Dispatch     *swarm.DispatchView `json:"dispatch,omitempty"`
}

// InternalSwarmWaitResponse is the response envelope for POST /internal/v1/swarm/wait.
type InternalSwarmWaitResponse struct {
	OK                      bool             `json:"ok"`
	TaskID                  string           `json:"task_id"`
	Status                  swarm.TaskStatus `json:"status"`
	WaitStatus              string           `json:"wait_status"`
	Until                   string           `json:"until"`
	MatchedUntil            bool             `json:"matched_until"`
	TimedOut                bool             `json:"timed_out"`
	Task                    swarm.TaskView   `json:"task"`
	ActiveReceiptID         *string          `json:"active_receipt_id,omitempty"`
	ReviewCommand           *string          `json:"review_command,omitempty"`
	InlineConsumedMessageID *string          `json:"inline_consumed_message_id,omitempty"`
}

// InternalMailSendResponse is the response envelope for POST /internal/v1/mail/send.
type InternalMailSendResponse struct {
	OK                  bool                   `json:"ok"`
	Message             mailbox.BotMessageView `json:"message"`
	WokeSessionID       *string                `json:"woke_session_id,omitempty"`
	WokeRunID           *string                `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                `json:"delivery_disposition,omitempty"`
	SwarmCreated        bool                   `json:"swarm_created"`
	CreatedSession      bool                   `json:"created_session"`
	ResolvedToSessionID *string                `json:"resolved_to_session_id,omitempty"`
	RoutingNote         *string                `json:"routing_note,omitempty"`
}

// InternalMailAskResponse is the response envelope for POST /internal/v1/mail/ask.
type InternalMailAskResponse struct {
	OK                         bool                             `json:"ok"`
	Status                     mailbox.MailAskStatus            `json:"status"`
	WakeMode                   mailbox.MailWakeMode             `json:"wake_mode"`
	UsageHint                  *string                          `json:"usage_hint,omitempty"`
	Message                    mailbox.BotMessageView           `json:"message"`
	Reply                      *mailbox.BotMessageView          `json:"reply,omitempty"`
	TargetState                *string                          `json:"target_state,omitempty"`
	TargetActiveRunID          *string                          `json:"target_active_run_id,omitempty"`
	TargetPendingApprovalCount int                              `json:"target_pending_approval_count,omitempty"`
	TargetPendingApprovals     []mailbox.PendingApprovalSummary `json:"target_pending_approvals,omitempty"`
	TargetLastActivityAt       *string                          `json:"target_last_activity_at,omitempty"`
}

// InternalMailInboxResponse is the response envelope for POST /internal/v1/mail/inbox.
type InternalMailInboxResponse struct {
	OK    bool                     `json:"ok"`
	Items []mailbox.BotMessageView `json:"items"`
}

// InternalMailReplyResponse is the response envelope for POST /internal/v1/mail/reply.
type InternalMailReplyResponse struct {
	OK                  bool                   `json:"ok"`
	Message             mailbox.BotMessageView `json:"message"`
	WokeSessionID       *string                `json:"woke_session_id,omitempty"`
	WokeRunID           *string                `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                `json:"delivery_disposition,omitempty"`
}
