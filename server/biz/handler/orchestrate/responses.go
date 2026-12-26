package orchestrate

import (
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
)

// InternalSwarmSpawnResponse is the response envelope for delegate start and swarm spawn.
type InternalSwarmSpawnResponse struct {
	OK               bool                   `json:"ok"`
	SwarmID          string                 `json:"swarm_id"`
	Items            []swarm.SpawnResult    `json:"items"`
	Task             *swarm.TaskView        `json:"task,omitempty"`
	Dispatch         *swarm.DispatchView    `json:"dispatch,omitempty"`
	SessionReuseMode swarm.SessionReuseMode `json:"session_reuse_mode,omitempty"`
	EventWaitID      *string                `json:"event_wait_id,omitempty"`
}

// InternalSwarmStatusResponse is the response envelope for delegate/swarm status.
type InternalSwarmStatusResponse struct {
	OK             bool                 `json:"ok"`
	SwarmID        string               `json:"swarm_id"`
	Tasks          []swarm.TaskView     `json:"tasks"`
	Dispatches     []swarm.DispatchView `json:"dispatches"`
	CountsByStatus map[string]int       `json:"counts_by_status"`
}

// InternalSwarmReassignResponse is the response envelope for delegate followup and swarm reassign.
type InternalSwarmReassignResponse struct {
	OK                  bool                   `json:"ok"`
	Task                swarm.TaskView         `json:"task"`
	Dispatch            swarm.DispatchView     `json:"dispatch"`
	WokeRunID           *string                `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                `json:"delivery_disposition,omitempty"`
	SessionReuseMode    swarm.SessionReuseMode `json:"session_reuse_mode,omitempty"`
	EventWaitID         *string                `json:"event_wait_id,omitempty"`
}

// InternalSwarmCompleteResponse is the response envelope for delegate done and swarm complete.
type InternalSwarmCompleteResponse struct {
	OK       bool               `json:"ok"`
	Task     swarm.TaskView     `json:"task"`
	Dispatch swarm.DispatchView `json:"dispatch"`
}

// InternalSwarmCancelResponse is the response envelope for delegate/swarm cancel.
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

// InternalSwarmWaitResponse is the response envelope for delegate/swarm wait.
type InternalSwarmWaitResponse struct {
	OK                      bool             `json:"ok"`
	TaskID                  string           `json:"task_id"`
	Status                  swarm.TaskStatus `json:"status"`
	WaitStatus              string           `json:"wait_status"`
	Until                   string           `json:"until"`
	MatchedUntil            bool             `json:"matched_until"`
	TimedOut                bool             `json:"timed_out"`
	Task                    swarm.TaskView   `json:"task"`
	InlineConsumedMessageID *string          `json:"inline_consumed_message_id,omitempty"`
}

// InternalEventWaitResponse wraps a single persistent event_wait mutation.
type InternalEventWaitResponse struct {
	OK   bool           `json:"ok"`
	Wait eventwait.View `json:"wait"`
}

// InternalEventWaitListResponse wraps listed persistent event waits.
type InternalEventWaitListResponse struct {
	OK    bool             `json:"ok"`
	Items []eventwait.View `json:"items"`
}

// InternalMailSendResponse is the response envelope for POST /internal/v1/mail/send.
type InternalMailSendResponse struct {
	OK                  bool                    `json:"ok"`
	Message             *mailbox.BotMessageView `json:"message,omitempty"`
	Recorded            bool                    `json:"recorded"`
	Delivered           bool                    `json:"delivered"`
	WorkItemID          *string                 `json:"work_item_id,omitempty"`
	CommentID           *string                 `json:"comment_id,omitempty"`
	UsageHint           *string                 `json:"usage_hint,omitempty"`
	WokeSessionID       *string                 `json:"woke_session_id,omitempty"`
	WokeRunID           *string                 `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                 `json:"delivery_disposition,omitempty"`
	SwarmCreated        bool                    `json:"swarm_created"`
	CreatedSession      bool                    `json:"created_session"`
	ResolvedToSessionID *string                 `json:"resolved_to_session_id,omitempty"`
	RoutingNote         *string                 `json:"routing_note,omitempty"`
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
	TargetRunStatus            *string                          `json:"target_run_status,omitempty"`
	TargetLastSummary          *string                          `json:"target_last_summary,omitempty"`
	TargetPendingApprovalCount int                              `json:"target_pending_approval_count,omitempty"`
	TargetPendingApprovals     []mailbox.PendingApprovalSummary `json:"target_pending_approvals,omitempty"`
	TargetLastActivityAt       *string                          `json:"target_last_activity_at,omitempty"`
}

// InternalMailInboxResponse is the response envelope for POST /internal/v1/mail/inbox.
type InternalMailInboxResponse struct {
	OK              bool                     `json:"ok"`
	Items           []mailbox.BotMessageView `json:"items"`
	MailUnreadCount int64                    `json:"mail_unread_count"`
}

// InternalMailReplyResponse is the response envelope for POST /internal/v1/mail/reply.
type InternalMailReplyResponse struct {
	OK                  bool                   `json:"ok"`
	Message             mailbox.BotMessageView `json:"message"`
	WokeSessionID       *string                `json:"woke_session_id,omitempty"`
	WokeRunID           *string                `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                `json:"delivery_disposition,omitempty"`
}
