package orchestrate

import (
	"encoding/json"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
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

// MailAskStatus reports the outcome of a MailboxService.Ask call.
type MailAskStatus string

// Canonical mail ask outcomes.
const (
	MailAskPending   MailAskStatus = "pending"
	MailAskReplied   MailAskStatus = "replied"
	MailAskTimeout   MailAskStatus = "timeout"
	MailAskCancelled MailAskStatus = "cancelled"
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
	DefaultHotWaitTimeout    = 120 * time.Second
	DefaultMaxPendingWaiters = 1024
	DefaultMaxThreadHops     = 6
)

// BotMessageView is the redacted read-only projection of a bot_messages record.
type BotMessageView struct {
	ID            string           `json:"id"`
	SwarmID       string           `json:"swarm_id"`
	FromSessionID *string          `json:"from_session_id,omitempty"`
	FromBotID     string           `json:"from_bot_id"`
	ToSessionID   *string          `json:"to_session_id,omitempty"`
	ToBotID       string           `json:"to_bot_id"`
	ThreadID      *string          `json:"thread_id,omitempty"`
	ReplyToMsgID  *string          `json:"reply_to_msg_id,omitempty"`
	Kind          BotMessageKind   `json:"kind"`
	Payload       json.RawMessage  `json:"payload"`
	Status        BotMessageStatus `json:"status"`
	DispatchID    *string          `json:"dispatch_id,omitempty"`
	Traceparent   *string          `json:"traceparent,omitempty"`
	Tracestate    *string          `json:"tracestate,omitempty"`
	CreatedAt     string           `json:"created_at"`
	DeliveredAt   *string          `json:"delivered_at,omitempty"`
	ConsumedAt    *string          `json:"consumed_at,omitempty"`
}

// SwarmMessageListResponse is the paginated response for GET /v1/swarms/:swarm_id/messages.
type SwarmMessageListResponse struct {
	Items      []BotMessageView `json:"items"`
	NextCursor *string          `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more"`
}

// MailSendInput captures parameters for MailboxService.Send.
type MailSendInput struct {
	FromBotID     string
	FromSessionID string
	To            string
	Kind          BotMessageKind
	Body          string
	Payload       json.RawMessage
	SwarmID       *string
	ThreadID      *string
	DispatchID    *string
	WorktreeID    *string
	CallerRunID   *string
	Traceparent   *string
	Tracestate    *string
	WakeTarget    bool
}

// MailSendResult summarizes a sent or replied Bot Mailbox message.
type MailSendResult struct {
	Message             BotMessageView `json:"message"`
	WokeSessionID       *string        `json:"woke_session_id,omitempty"`
	WokeRunID           *string        `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string        `json:"delivery_disposition,omitempty"`
}

// MailAskInput captures parameters for MailboxService.Ask.
type MailAskInput struct {
	FromBotID     string
	FromSessionID string
	To            string
	Question      string
	Payload       json.RawMessage
	SwarmID       *string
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
	Message  BotMessageView  `json:"message"`
	Status   MailAskStatus   `json:"status"`
	Reply    *BotMessageView `json:"reply,omitempty"`
	WakeMode MailWakeMode    `json:"wake_mode"`
}

// MailReplyInput captures parameters for MailboxService.Reply.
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

// MailInboxInput captures parameters for MailboxService.Inbox.
type MailInboxInput struct {
	SessionID    string
	BotID        string
	SwarmID      *string
	Statuses     []BotMessageStatus
	MarkConsumed bool
	Limit        int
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

func isValidBotMessageKind(k BotMessageKind) bool {
	switch k {
	case BotMessageKindTask, BotMessageKindQuestion, BotMessageKindReply,
		BotMessageKindBroadcast, BotMessageKindHandoff, BotMessageKindStatus:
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

func rowToBotMessageView(row *model.BotMessage, redactor SecretRedactor) BotMessageView {
	payload := redactJSONObject(parseStoredJSONObject(row.PayloadJSON), redactor)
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
		DispatchID:    row.DispatchID,
		Traceparent:   row.Traceparent,
		Tracestate:    row.Tracestate,
		CreatedAt:     row.CreatedAt,
		DeliveredAt:   row.DeliveredAt,
		ConsumedAt:    row.ConsumedAt,
	}
}
