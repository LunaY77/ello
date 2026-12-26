// Package mailbox implements pure point-to-point Bot-to-Bot messaging:
// explicit session/item/home routing without virtual swarm_id creation,
// physical non-wake status interception into WorkItem timelines, race-free
// Ask/Reply with instant early-exit on target run termination, pull-only
// Inbox preview, and atomic event_waits resolution.
package mailbox

import (
	"encoding/json"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
)

// BotMessageKind classifies a persistent Bot Mailbox message.
type BotMessageKind string

// Canonical bot_messages kind values.
const (
	BotMessageKindTask      BotMessageKind = "task"
	BotMessageKindQuestion  BotMessageKind = "question"
	BotMessageKindReply     BotMessageKind = "reply"
	BotMessageKindBroadcast BotMessageKind = "broadcast"
	BotMessageKindHandoff   BotMessageKind = "handoff"
	BotMessageKindStatus    BotMessageKind = "status"
)

// BotMessageStatus tracks delivery and consumption state of a bot_messages row.
type BotMessageStatus string

// Canonical bot_messages status values.
const (
	BotMessageStatusPending   BotMessageStatus = "pending"
	BotMessageStatusDelivered BotMessageStatus = "delivered"
	BotMessageStatusConsumed  BotMessageStatus = "consumed"
	BotMessageStatusExpired   BotMessageStatus = "expired"
)

// MailAskStatus reports the outcome of a Service.Ask call.
type MailAskStatus string

// Canonical mail ask outcomes.
const (
	MailAskPending                  MailAskStatus = "pending"
	MailAskReplied                  MailAskStatus = "replied"
	MailAskTargetExitedWithoutReply MailAskStatus = "target_exited_without_reply"
	MailAskTimeout                  MailAskStatus = "timeout"
	MailAskCancelled                MailAskStatus = "cancelled"
)

// MailWakeMode reports how a blocking mail ask was resolved or degraded.
type MailWakeMode string

// Canonical mail wake modes.
const (
	MailWakeNone         MailWakeMode = "none"
	MailWakeHot          MailWakeMode = "hot"
	MailWakeColdFallback MailWakeMode = "cold_fallback"
)

// Mailbox defaults and safety bounds.
const (
	DefaultHotWaitTimeout         = 180 * time.Second
	DefaultMaxPendingWaiters      = 1024
	DefaultMaxThreadHops          = 6
	DefaultDeliveryCoalesceWindow = 80 * time.Millisecond
	DefaultMaxDeliveryBatchSize   = 20

	// MailSendUsageHint documents all message kinds accepted by `ello mail send`.
	MailSendUsageHint = "ello mail send --to '<Bot Name>' --body '<message>' [--kind status|broadcast|handoff|task|question] [--item <item_id>|--session <sid>|--new-session] --json"
)

// PendingApprovalSummary describes a pending user approval blocking a target session.
type PendingApprovalSummary = ports.PendingApprovalSummary

// TargetSessionDiagnostics summarizes real-time execution and approval state for
// a target session when a mailbox Ask call returns pending, timeout, cancelled,
// early-exit, or cold_fallback.
type TargetSessionDiagnostics struct {
	State                string
	ActiveRunID          *string
	PendingApprovalCount int
	PendingApprovals     []PendingApprovalSummary
	LastActivityAt       *string
}

// BotMessageView is the redacted read-only projection of a bot_messages record.
type BotMessageView struct {
	ID            string           `json:"id"`
	SwarmID       *string          `json:"swarm_id,omitempty"`
	FromSessionID *string          `json:"from_session_id,omitempty"`
	FromBotID     string           `json:"from_bot_id"`
	ToSessionID   *string          `json:"to_session_id,omitempty"`
	ToBotID       string           `json:"to_bot_id"`
	ThreadID      *string          `json:"thread_id,omitempty"`
	ReplyToMsgID  *string          `json:"reply_to_msg_id,omitempty"`
	Kind          BotMessageKind   `json:"kind"`
	Payload       json.RawMessage  `json:"payload"`
	Status        BotMessageStatus `json:"status"`
	DeliveryState string           `json:"delivery_state"`
	DispatchID    *string          `json:"dispatch_id,omitempty"`
	Traceparent   *string          `json:"traceparent,omitempty"`
	Tracestate    *string          `json:"tracestate,omitempty"`
	CreatedAt     string           `json:"created_at"`
	QueuedAt      *string          `json:"queued_at,omitempty"`
	QueuedReason  *string          `json:"queued_reason,omitempty"`
	QueueItemID   *string          `json:"queue_item_id,omitempty"`
	DeliveredAt   *string          `json:"delivered_at,omitempty"`
	ConsumedAt    *string          `json:"consumed_at,omitempty"`
}

// SwarmMessageListResponse is the paginated response for message history queries.
type SwarmMessageListResponse struct {
	Items      []BotMessageView `json:"items"`
	NextCursor *string          `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more"`
}

// MailSendInput captures parameters for Service.Send.
type MailSendInput struct {
	FromBotID     string
	FromSessionID string
	To            string
	Kind          BotMessageKind
	Body          string
	Payload       json.RawMessage
	SwarmID       *string
	ItemID        *string
	SessionID     *string
	NewSession    bool
	ThreadID      *string
	DispatchID    *string
	WorktreeID    *string
	CallerRunID   *string
	Traceparent   *string
	Tracestate    *string
	WakeTarget    bool
}

// MailSendResult summarizes a sent, recorded, or replied Bot Mailbox message.
type MailSendResult struct {
	Message             BotMessageView `json:"message"`
	Recorded            bool           `json:"recorded"`
	Delivered           bool           `json:"delivered"`
	WorkItemID          *string        `json:"work_item_id,omitempty"`
	CommentID           *string        `json:"comment_id,omitempty"`
	UsageHint           *string        `json:"usage_hint,omitempty"`
	WokeSessionID       *string        `json:"woke_session_id,omitempty"`
	WokeRunID           *string        `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string        `json:"delivery_disposition,omitempty"`
	SwarmCreated        bool           `json:"swarm_created"`
	CreatedSession      bool           `json:"created_session"`
	ResolvedToSessionID *string        `json:"resolved_to_session_id,omitempty"`
	RoutingNote         *string        `json:"routing_note,omitempty"`
}

// MailAskInput captures parameters for Service.Ask.
type MailAskInput struct {
	FromBotID     string
	FromSessionID string
	To            string
	Question      string
	Payload       json.RawMessage
	SwarmID       *string
	ItemID        *string
	SessionID     *string
	NewSession    bool
	ThreadID      *string
	DispatchID    *string
	WorktreeID    *string
	Wait          bool
	Timeout       time.Duration
	CallerRunID   *string
	Traceparent   *string
	Tracestate    *string
}

// MailAskResult summarizes a peer question and optional blocking reply.
type MailAskResult struct {
	Message                    BotMessageView           `json:"message"`
	Status                     MailAskStatus            `json:"status"`
	Reply                      *BotMessageView          `json:"reply,omitempty"`
	WakeMode                   MailWakeMode             `json:"wake_mode"`
	UsageHint                  *string                  `json:"usage_hint,omitempty"`
	TargetState                *string                  `json:"target_state,omitempty"`
	TargetRunStatus            *string                  `json:"target_run_status,omitempty"`
	TargetLastSummary          *string                  `json:"target_last_summary,omitempty"`
	TargetActiveRunID          *string                  `json:"target_active_run_id,omitempty"`
	TargetPendingApprovalCount int                      `json:"target_pending_approval_count,omitempty"`
	TargetPendingApprovals     []PendingApprovalSummary `json:"target_pending_approvals,omitempty"`
	TargetLastActivityAt       *string                  `json:"target_last_activity_at,omitempty"`
}

// MailReplyInput captures parameters for Service.Reply.
type MailReplyInput struct {
	FromBotID       string
	FromSessionID   string
	ReplyToMsgID    string
	Body            string
	Payload         json.RawMessage
	ExpectedSwarmID *string
	DispatchID      *string
	Traceparent     *string
	Tracestate      *string
}

// MailInboxInput captures parameters for Service.Inbox.
type MailInboxInput struct {
	SessionID     string
	BotID         string
	SwarmID       *string
	Statuses      []BotMessageStatus
	MarkConsumed  bool
	IncludeQueued *bool
	Limit         int
}

// ListSwarmMessagesInput configures paginated read-only message listing.
type ListSwarmMessagesInput struct {
	SwarmID  string
	ThreadID *string
	Kind     *BotMessageKind
	Status   *BotMessageStatus
	Cursor   string
	Limit    int
}

type botMessageOutboxPatch struct {
	Kind         string  `json:"kind,omitempty"`
	Status       string  `json:"status"`
	QueuedAt     *string `json:"queued_at,omitempty"`
	ThreadID     *string `json:"thread_id,omitempty"`
	ReplyToMsgID *string `json:"reply_to_msg_id,omitempty"`
}

func isValidBotMessageKind(k BotMessageKind) bool {
	switch k {
	case BotMessageKindTask, BotMessageKindQuestion, BotMessageKindReply,
		BotMessageKindBroadcast, BotMessageKindHandoff, BotMessageKindStatus:
		return true
	default:
		return false
	}
}

func isValidMailSendKind(k BotMessageKind) bool {
	switch k {
	case BotMessageKindStatus, BotMessageKindBroadcast, BotMessageKindHandoff,
		BotMessageKindTask, BotMessageKindQuestion:
		return true
	default:
		return false
	}
}

func isValidBotMessageStatus(st BotMessageStatus) bool {
	switch st {
	case BotMessageStatusPending, BotMessageStatusDelivered,
		BotMessageStatusConsumed, BotMessageStatusExpired:
		return true
	default:
		return false
	}
}

func isNonReplyableKind(k BotMessageKind) bool {
	return k == BotMessageKindStatus || k == BotMessageKindReply || k == BotMessageKindBroadcast
}

func kindAwaitsAnswer(k BotMessageKind) bool {
	return k == BotMessageKindQuestion || k == BotMessageKindHandoff || k == BotMessageKindTask
}

func deriveBotMessageDeliveryState(row *model.BotMessage, queueItemID string) (state string, queuedReason, qidPtr *string) {
	switch BotMessageStatus(row.Status) {
	case BotMessageStatusConsumed:
		return "consumed", nil, nil
	case BotMessageStatusExpired:
		return "expired", nil, nil
	default:
		if row.QueuedAt != nil && *row.QueuedAt != "" && row.DeliveredAt == nil {
			reason := queuedReasonSessionBusy
			if queueItemID != "" {
				qCopy := queueItemID
				qidPtr = &qCopy
			}
			return "queued", &reason, qidPtr
		}
		return "pending", nil, nil
	}
}

func rowToBotMessageView(row *model.BotMessage, redactor ports.SecretRedactor) BotMessageView {
	return rowToBotMessageViewWithQueue(row, redactor, "")
}

func rowToBotMessageViewWithQueue(row *model.BotMessage, redactor ports.SecretRedactor, queueItemID string) BotMessageView {
	payload := ports.RedactJSONObject(ports.ParseStoredJSONObject(row.PayloadJSON), redactor)
	deliveryState, queuedReason, qidPtr := deriveBotMessageDeliveryState(row, queueItemID)
	return BotMessageView{
		ID:            row.ID,
		SwarmID:       row.SwarmID,
		FromSessionID: row.FromSessionID,
		FromBotID:     row.FromBotID,
		ToSessionID:   row.ToSessionID,
		ToBotID:       row.ToBotID,
		ThreadID:      row.ThreadID,
		ReplyToMsgID:  row.ReplyToMsgID,
		Kind:          BotMessageKind(row.Kind),
		Payload:       payload,
		Status:        BotMessageStatus(row.Status),
		DeliveryState: deliveryState,
		DispatchID:    row.DispatchID,
		Traceparent:   row.Traceparent,
		Tracestate:    row.Tracestate,
		CreatedAt:     row.CreatedAt,
		QueuedAt:      row.QueuedAt,
		QueuedReason:  queuedReason,
		QueueItemID:   qidPtr,
		DeliveredAt:   row.DeliveredAt,
		ConsumedAt:    row.ConsumedAt,
	}
}
