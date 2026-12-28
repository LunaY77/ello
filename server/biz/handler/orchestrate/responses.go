package orchestrate

import (
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
)

// DelegateStartResponse is the response envelope for delegate start.
type DelegateStartResponse struct {
	OK               bool                   `json:"ok"`
	SwarmID          string                 `json:"swarm_id"`
	Items            []swarm.SpawnResult    `json:"items"`
	Task             *swarm.TaskView        `json:"task,omitempty"`
	Dispatch         *swarm.DispatchView    `json:"dispatch,omitempty"`
	SessionReuseMode swarm.SessionReuseMode `json:"session_reuse_mode,omitempty"`
	EventWaitID      *string                `json:"event_wait_id,omitempty"`
	PeerLinkID       *string                `json:"peer_link_id,omitempty"`
	PeerID           *string                `json:"peer_id,omitempty"`
	PeerStatus       *string                `json:"peer_status,omitempty"`
	Freshness        *string                `json:"freshness,omitempty"`
}

// DelegateStatusResponse is the response envelope for delegate status.
type DelegateStatusResponse struct {
	OK             bool                 `json:"ok"`
	SwarmID        string               `json:"swarm_id"`
	Tasks          []swarm.TaskView     `json:"tasks"`
	Dispatches     []swarm.DispatchView `json:"dispatches"`
	CountsByStatus map[string]int       `json:"counts_by_status"`
}

// DelegateFollowupResponse is the response envelope for delegate followup.
type DelegateFollowupResponse struct {
	OK                  bool                   `json:"ok"`
	Task                swarm.TaskView         `json:"task"`
	Dispatch            swarm.DispatchView     `json:"dispatch"`
	WokeRunID           *string                `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                `json:"delivery_disposition,omitempty"`
	SessionReuseMode    swarm.SessionReuseMode `json:"session_reuse_mode,omitempty"`
	EventWaitID         *string                `json:"event_wait_id,omitempty"`
	PeerLinkID          *string                `json:"peer_link_id,omitempty"`
	PeerID              *string                `json:"peer_id,omitempty"`
	PeerStatus          *string                `json:"peer_status,omitempty"`
	Freshness           *string                `json:"freshness,omitempty"`
}

// DelegateCompleteResponse is the response envelope for delegate done.
type DelegateCompleteResponse struct {
	OK       bool               `json:"ok"`
	Task     swarm.TaskView     `json:"task"`
	Dispatch swarm.DispatchView `json:"dispatch"`
}

// DelegateCancelResponse is the response envelope for delegate cancel.
type DelegateCancelResponse struct {
	OK           bool                `json:"ok"`
	TaskID       string              `json:"task_id"`
	DispatchID   *string             `json:"dispatch_id,omitempty"`
	Status       swarm.TaskStatus    `json:"status"`
	RunCancelled bool                `json:"run_cancelled"`
	Reason       *string             `json:"reason,omitempty"`
	Task         swarm.TaskView      `json:"task"`
	Dispatch     *swarm.DispatchView `json:"dispatch,omitempty"`
	StopOwed     bool                `json:"stop_owed,omitempty"`
	PeerLinkID   *string             `json:"peer_link_id,omitempty"`
	Freshness    *string             `json:"freshness,omitempty"`
}

// DelegateWaitResponse is the response envelope for delegate wait.
type DelegateWaitResponse struct {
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

// EventWaitResponse wraps a single persistent event_wait mutation.
type EventWaitResponse struct {
	OK   bool           `json:"ok"`
	Wait eventwait.View `json:"wait"`
}

// EventWaitListResponse wraps listed persistent event waits.
type EventWaitListResponse struct {
	OK    bool             `json:"ok"`
	Items []eventwait.View `json:"items"`
}

// MailSendResponse is the response envelope for POST /v1/mail/send.
type MailSendResponse struct {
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
	PeerLinkID          *string                 `json:"peer_link_id,omitempty"`
	PeerID              *string                 `json:"peer_id,omitempty"`
	PeerStatus          *string                 `json:"peer_status,omitempty"`
	Freshness           *string                 `json:"freshness,omitempty"`
}

// MailAskResponse is the response envelope for POST /v1/mail/ask.
type MailAskResponse struct {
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
	PeerLinkID                 *string                          `json:"peer_link_id,omitempty"`
	PeerID                     *string                          `json:"peer_id,omitempty"`
	PeerStatus                 *string                          `json:"peer_status,omitempty"`
	Freshness                  *string                          `json:"freshness,omitempty"`
}

// MailInboxResponse is the response envelope for POST /v1/mail/inbox.
type MailInboxResponse struct {
	OK              bool                     `json:"ok"`
	Items           []mailbox.BotMessageView `json:"items"`
	MailUnreadCount int64                    `json:"mail_unread_count"`
}

// MailReplyResponse is the response envelope for POST /v1/mail/reply.
type MailReplyResponse struct {
	OK                  bool                   `json:"ok"`
	Message             mailbox.BotMessageView `json:"message"`
	WokeSessionID       *string                `json:"woke_session_id,omitempty"`
	WokeRunID           *string                `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                `json:"delivery_disposition,omitempty"`
}
