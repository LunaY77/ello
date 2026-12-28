package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/logger"
)

// Control-plane RPC method names multiplexed on TunnelChannelPeer ("peer").
const (
	rpcMethodMailDeliver      = "peer.mail.deliver"
	rpcMethodMailReply        = "peer.mail.reply"
	rpcMethodDelegateStart    = "peer.delegate.start"
	rpcMethodDelegateFollowup = "peer.delegate.followup"
	rpcMethodDelegateCancel   = "peer.delegate.cancel"
	rpcMethodDelegateEvent    = "peer.delegate.event"
	rpcMethodBotsSync         = "peer.bots.sync"
)

// ExecChannelHandler processes multiplexed requests arriving on the reserved
// TunnelChannelExec ("exec") channel so future cloud/remote execution runtimes
// plug directly into the existing full-duplex WebSocket tunnel.
type ExecChannelHandler func(
	ctx context.Context,
	peerID string,
	peerServerID string,
	method string,
	payload json.RawMessage,
) (json.RawMessage, error)

// SetExecChannelHandler registers an optional handler for TunnelChannelExec.
func (s *Service) SetExecChannelHandler(fn ExecChannelHandler) {
	if s == nil {
		return
	}
	s.execMu.Lock()
	s.execHandler = fn
	s.execMu.Unlock()
}

func (s *Service) execChannelHandler() ExecChannelHandler {
	if s == nil {
		return nil
	}
	s.execMu.RLock()
	h := s.execHandler
	s.execMu.RUnlock()
	return h
}

// Wire payloads exchanged over TunnelChannelPeer.

type peerMailDeliverWire struct {
	RequestID       string          `json:"request_id"`
	InitiatorLinkID string          `json:"initiator_link_id"`
	InitiatorMsgID  string          `json:"initiator_msg_id"`
	OriginHop       int64           `json:"origin_hop"`
	FromBotName     string          `json:"from_bot_name"`
	To              string          `json:"to"`
	Kind            string          `json:"kind"`
	Body            string          `json:"body"`
	Payload         json.RawMessage `json:"payload,omitempty"`
	AwaitsReply     bool            `json:"awaits_reply"`
	NewSession      bool            `json:"new_session,omitempty"`
	Traceparent     *string         `json:"traceparent,omitempty"`
	Tracestate      *string         `json:"tracestate,omitempty"`
}

type peerMailDeliverAck struct {
	OK              bool    `json:"ok"`
	Status          string  `json:"status"`
	RemoteLinkID    string  `json:"remote_link_id"`
	RemoteMessageID string  `json:"remote_message_id,omitempty"`
	InboxItemID     *string `json:"inbox_item_id,omitempty"`
	PendingApproval bool    `json:"pending_approval,omitempty"`
}

type peerMailReplyWire struct {
	RequestID       string          `json:"request_id"`
	InitiatorLinkID string          `json:"initiator_link_id"`
	InitiatorMsgID  string          `json:"initiator_msg_id"`
	RemoteLinkID    string          `json:"remote_link_id"`
	RemoteReplyID   string          `json:"remote_reply_id,omitempty"`
	FromBotName     string          `json:"from_bot_name"`
	Body            string          `json:"body"`
	Payload         json.RawMessage `json:"payload,omitempty"`
	Rejected        bool            `json:"rejected,omitempty"`
}

type peerDelegateStartWire struct {
	RequestID       string          `json:"request_id"`
	InitiatorLinkID string          `json:"initiator_link_id"`
	InitiatorTaskID string          `json:"initiator_task_id"`
	OriginHop       int64           `json:"origin_hop"`
	FromBotName     string          `json:"from_bot_name"`
	To              string          `json:"to"`
	Title           string          `json:"title"`
	Spec            json.RawMessage `json:"spec,omitempty"`
	HarnessID       *string         `json:"harness_id,omitempty"`
	Model           *string         `json:"model,omitempty"`
	ThinkingEffort  *string         `json:"thinking_effort,omitempty"`
	MaxAttempts     int64           `json:"max_attempts,omitempty"`
	DispatchRun     bool            `json:"dispatch_run"`
	Traceparent     *string         `json:"traceparent,omitempty"`
	Tracestate      *string         `json:"tracestate,omitempty"`
}

type peerDelegateStartAck struct {
	OK               bool    `json:"ok"`
	Status           string  `json:"status"`
	RemoteLinkID     string  `json:"remote_link_id"`
	RemoteTaskID     string  `json:"remote_task_id,omitempty"`
	RemoteDispatchID string  `json:"remote_dispatch_id,omitempty"`
	InboxItemID      *string `json:"inbox_item_id,omitempty"`
	PendingApproval  bool    `json:"pending_approval,omitempty"`
}

type peerDelegateFollowupWire struct {
	RequestID       string  `json:"request_id"`
	InitiatorLinkID string  `json:"initiator_link_id"`
	InitiatorTaskID string  `json:"initiator_task_id"`
	RemoteLinkID    string  `json:"remote_link_id,omitempty"`
	To              string  `json:"to,omitempty"`
	Instruction     *string `json:"instruction,omitempty"`
	Fresh           bool    `json:"fresh,omitempty"`
	HarnessID       *string `json:"harness_id,omitempty"`
	Model           *string `json:"model,omitempty"`
	ThinkingEffort  *string `json:"thinking_effort,omitempty"`
	DispatchRun     bool    `json:"dispatch_run"`
	Traceparent     *string `json:"traceparent,omitempty"`
	Tracestate      *string `json:"tracestate,omitempty"`
}

type peerDelegateCancelWire struct {
	RequestID       string  `json:"request_id"`
	InitiatorLinkID string  `json:"initiator_link_id"`
	InitiatorTaskID string  `json:"initiator_task_id"`
	RemoteLinkID    string  `json:"remote_link_id,omitempty"`
	Reason          *string `json:"reason,omitempty"`
}

type peerDelegateCancelAck struct {
	OK           bool            `json:"ok"`
	RunCancelled bool            `json:"run_cancelled"`
	Status       string          `json:"status"`
	Result       json.RawMessage `json:"result,omitempty"`
}

type peerDelegateEventWire struct {
	RequestID       string          `json:"request_id"`
	InitiatorLinkID string          `json:"initiator_link_id"`
	InitiatorTaskID string          `json:"initiator_task_id"`
	RemoteLinkID    string          `json:"remote_link_id"`
	RemoteTaskID    string          `json:"remote_task_id,omitempty"`
	RemoteBotName   string          `json:"remote_bot_name,omitempty"`
	Status          string          `json:"status"`
	Summary         string          `json:"summary,omitempty"`
	Result          json.RawMessage `json:"result,omitempty"`
	ErrorCode       string          `json:"error_code,omitempty"`
	ErrorMessage    string          `json:"error_message,omitempty"`
	Restarted       bool            `json:"restarted,omitempty"`
}

// Outbound handler inputs & outputs.

// MailSendInput carries validated POST /v1/mail/send --on <peer> parameters.
type MailSendInput struct {
	OnPeer         string
	QueueIfOffline bool
	FromBotID      string
	FromSessionID  string
	DispatchID     *string
	To             string
	Kind           string
	Body           string
	Payload        json.RawMessage
	NewSession     bool
	WorkItemID     *string
	Traceparent    *string
	Tracestate     *string
}

// MailSendResult summarizes a cross-peer mail send or offline queue result.
type MailSendResult struct {
	Message             mailbox.BotMessageView
	Recorded            bool
	Delivered           bool
	DeliveryDisposition string
	PeerLinkID          string
	PeerID              string
	PeerStatus          string
	Freshness           string
}

// MailAskInput carries validated POST /v1/mail/ask --on <peer> parameters.
type MailAskInput struct {
	OnPeer         string
	QueueIfOffline bool
	FromBotID      string
	FromSessionID  string
	DispatchID     *string
	To             string
	Question       string
	Payload        json.RawMessage
	NewSession     bool
	WorkItemID     *string
	Wait           bool
	Timeout        time.Duration
	Traceparent    *string
	Tracestate     *string
}

// MailAskResult summarizes a cross-peer ask (with optional inline reply).
type MailAskResult struct {
	Status     mailbox.MailAskStatus
	WakeMode   mailbox.MailWakeMode
	Message    mailbox.BotMessageView
	Reply      *mailbox.BotMessageView
	PeerLinkID string
	PeerID     string
	PeerStatus string
	Freshness  string
	UsageHint  *string
}

// DelegateStartInput carries validated POST /v1/delegate/start --on <peer> parameters.
type DelegateStartInput struct {
	OnPeer           string
	QueueIfOffline   bool
	CoordinatorBotID string
	CoordinatorSID   string
	CallerDispatchID *string
	SwarmID          *string
	To               string
	Title            string
	Spec             json.RawMessage
	WorkItemID       *string
	HarnessID        *string
	Model            *string
	ThinkingEffort   *string
	MaxAttempts      int64
	DispatchRun      bool
	WaitTimeout      time.Duration
	WaitNote         *string
	Traceparent      *string
	Tracestate       *string
}

// DelegateStartResult summarizes a started or followed-up cross-peer delegation.
type DelegateStartResult struct {
	SwarmID             string
	Task                swarm.TaskView
	Dispatch            swarm.DispatchView
	DeliveryDisposition string
	EventWaitID         *string
	PeerLinkID          string
	PeerID              string
	PeerStatus          string
	Freshness           string
}

// DelegateFollowupInput carries validated POST /v1/delegate/followup parameters.
type DelegateFollowupInput struct {
	TaskID           string
	OnPeer           string
	QueueIfOffline   bool
	IsAgentCaller    bool
	CallerBotID      string
	CallerSessionID  string
	CallerDispatchID *string
	ExpectedSwarmID  *string
	To               string
	Instruction      *string
	Fresh            bool
	HarnessID        *string
	Model            *string
	ThinkingEffort   *string
	DispatchRun      bool
	WaitTimeout      time.Duration
	WaitNote         *string
	Traceparent      *string
	Tracestate       *string
}

// DelegateCancelInput carries validated POST /v1/delegate/cancel parameters.
type DelegateCancelInput struct {
	TaskID           string
	OnPeer           string
	QueueIfOffline   bool
	IsAgentCaller    bool
	CallerBotID      string
	CallerSessionID  string
	CallerDispatchID *string
	ExpectedSwarmID  *string
	Reason           *string
}

// DelegateCancelResult summarizes a cross-peer cancel (live or stop_owed).
type DelegateCancelResult struct {
	TaskID       string
	DispatchID   *string
	Status       swarm.TaskStatus
	RunCancelled bool
	Reason       *string
	Task         swarm.TaskView
	Dispatch     *swarm.DispatchView
	StopOwed     bool
	PeerLinkID   string
	Freshness    string
}

// DelegateStatusInput carries POST /v1/delegate/status --on <peer> filters.
type DelegateStatusInput struct {
	OnPeer          string
	IsAgentCaller   bool
	SwarmID         *string
	ExpectedSwarmID *string
	TaskID          *string
	CallerBotID     string
	CallerSessionID string
	Status          *swarm.TaskStatus
	Limit           int
}

// IsOutboundPeerTask reports whether taskID corresponds to an outbound
// cross-peer delegation tracked in peer_links.
func (s *Service) IsOutboundPeerTask(ctx context.Context, taskID string) (bool, error) {
	cleanID := strings.TrimSpace(taskID)
	if cleanID == "" {
		return false, nil
	}
	pl := s.db.ReaderQuery.PeerLink
	cnt, err := pl.WithContext(ctx).
		Where(pl.Direction.Eq("outbound"), pl.Kind.Eq("delegate"), pl.LocalRefID.Eq(cleanID)).
		Count()
	if err != nil {
		return false, err
	}
	return cnt > 0, nil
}

// EnsurePeersOnline pre-validates that every unique non-empty peer reference in
// peerRefs resolves to a non-revoked, currently online paired server so mixed
// local+remote batch requests fail atomically before creating partial state.
func (s *Service) EnsurePeersOnline(ctx context.Context, peerRefs []string) error {
	if len(peerRefs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(peerRefs))
	for _, ref := range peerRefs {
		clean := strings.TrimSpace(ref)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		peerRow, err := s.ResolvePeer(ctx, clean, false)
		if err != nil {
			return err
		}
		if !s.IsPeerOnline(peerRow) {
			return errno.HostUnavailable.
				WithMessage(fmt.Sprintf("Paired server %q is offline; pass --queue-if-offline to queue in peer_outbox.", peerRow.Name)).
				WithDetails(map[string]string{"peer_id": peerRow.ID, "peer_name": peerRow.Name})
		}
	}
	return nil
}

// checkOutboundOneHopAllowed enforces the strict 1-hop federation invariant
// (forbidding A -> B -> C forwarding) without permanently locking a Bot's
// persistent Home Session after receiving cross-peer mail:
//   - Any callerDispatchID linked to an inbound peer_links row is blocked.
//   - Persistent Home Sessions (session_kind == "home") remain free to initiate
//     fresh 1-hop outbound mail or delegations even after receiving/replying to
//     prior cross-peer mail.
//   - Any non-home session is traced via a bounded BFS (up to 16 hops / 32
//     visited sessions) across BOTH local delegation ancestry
//     (delegation_tasks.assigned_session_id -> coordinator_session_id) AND
//     local mail trampoline edges (bot_messages.to_session_id -> from_session_id),
//     stopping generalization at home session nodes so an inbound peer
//     delegation can never escape the 1-hop fence via local mail --new-session.
func (s *Service) checkOutboundOneHopAllowed(ctx context.Context, callerSessionID string, callerDispatchID *string) error {
	cleanSID := strings.TrimSpace(callerSessionID)
	cleanDisp := ""
	if callerDispatchID != nil {
		cleanDisp = strings.TrimSpace(*callerDispatchID)
	}
	if cleanSID == "" && cleanDisp == "" {
		return nil
	}
	if cleanDisp != "" {
		var dispCnt int64
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.PeerLink{}).
			Where("direction = ? AND origin_hop >= 1 AND local_dispatch_id = ?", "inbound", cleanDisp).
			Count(&dispCnt).Error; err != nil {
			return err
		}
		if dispCnt > 0 {
			return errno.PolicyBlocked.WithMessage(
				"Cross-peer federation is limited to 1 hop; dispatches originating from a remote peer cannot forward mail or delegations to another peer.",
			)
		}
	}
	if cleanSID == "" {
		return nil
	}

	if isHome, hErr := s.isHomeSession(ctx, cleanSID); hErr != nil {
		return hErr
	} else if isHome {
		return nil
	}

	type hopNode struct {
		sid   string
		depth int
	}
	const (
		maxOneHopDepth   = 16
		maxOneHopVisited = 32
	)
	queue := []hopNode{{sid: cleanSID, depth: 0}}
	visited := map[string]bool{cleanSID: true}

	enqueueAncestor := func(ancestorSID string, nextDepth int) error {
		trimmed := strings.TrimSpace(ancestorSID)
		if trimmed == "" || visited[trimmed] || nextDepth > maxOneHopDepth || len(visited) >= maxOneHopVisited {
			return nil
		}
		// Never generalize upward through a persistent Home Session so
		// historical peer mail delivered to a Home Session does not taint
		// unrelated local sessions spawned later by that Home Session.
		isHome, err := s.isHomeSession(ctx, trimmed)
		if err != nil {
			return err
		}
		if isHome {
			return nil
		}
		visited[trimmed] = true
		queue = append(queue, hopNode{sid: trimmed, depth: nextDepth})
		return nil
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		var linkCnt int64
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.PeerLink{}).
			Where("direction = ? AND origin_hop >= 1 AND local_session_id = ?", "inbound", cur.sid).
			Count(&linkCnt).Error; err != nil {
			return err
		}
		if linkCnt > 0 {
			return errno.PolicyBlocked.WithMessage(
				"Cross-peer federation is limited to 1 hop; sessions originating from a remote peer cannot forward mail or delegations to another peer.",
			)
		}

		// 1) Trace local delegation ancestry (assigned_session_id -> coordinator_session_id).
		parentTasks, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
			Select(s.db.ReaderQuery.DelegationTask.ID, s.db.ReaderQuery.DelegationTask.CoordinatorSessionID).
			Where(s.db.ReaderQuery.DelegationTask.AssignedSessionID.Eq(cur.sid)).
			Order(s.db.ReaderQuery.DelegationTask.CreatedAt.Desc()).
			Limit(16).
			Find()
		if tErr != nil {
			return tErr
		}
		for _, pt := range parentTasks {
			var taskLinkCnt int64
			if err := s.db.ReaderDB.WithContext(ctx).Model(&model.PeerLink{}).
				Where("direction = ? AND kind = ? AND origin_hop >= 1 AND local_ref_id = ?", "inbound", "delegate", pt.ID).
				Count(&taskLinkCnt).Error; err != nil {
				return err
			}
			if taskLinkCnt > 0 {
				return errno.PolicyBlocked.WithMessage(
					"Cross-peer federation is limited to 1 hop; child delegations spawned by a remote peer task cannot forward to another peer.",
				)
			}
			if err := enqueueAncestor(pt.CoordinatorSessionID, cur.depth+1); err != nil {
				return err
			}
		}

		// 2) Trace local mail trampoline edges (bot_messages.to_session_id -> from_session_id)
		// so an inbound delegated session cannot spawn a new local session via
		// `ello mail send --new-session` to bypass the 1-hop federation fence.
		var fromSessions []string
		if mErr := s.db.ReaderDB.WithContext(ctx).
			Model(&model.BotMessage{}).
			Distinct("from_session_id").
			Where("to_session_id = ? AND from_session_id IS NOT NULL AND from_session_id != ''", cur.sid).
			Limit(32).
			Pluck("from_session_id", &fromSessions).Error; mErr != nil {
			return mErr
		}
		for _, fromSID := range fromSessions {
			if err := enqueueAncestor(fromSID, cur.depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) isHomeSession(ctx context.Context, sessionID string) (bool, error) {
	sessRow, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.SessionKind).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return sessRow != nil && strings.EqualFold(strings.TrimSpace(sessRow.SessionKind), "home"), nil
}

// SendMailOnPeer sends a cross-peer Bot mail message via PeerTransport:
//   - Offline peer + !QueueIfOffline -> Fast-Fail 503 host.unavailable (CLI exit 6).
//   - Offline peer + QueueIfOffline -> atomic WriteTx persists local tracking +
//     peer_outbox (default 24h TTL) and drains upon reconnect.
//   - Online peer -> persists local tracking BEFORE SendRPC; mid-flight
//     timeout/disconnect NEVER deletes local tracking (marks freshness=unverifiable).
func (s *Service) SendMailOnPeer(ctx context.Context, in MailSendInput) (*MailSendResult, error) {
	if err := s.checkOutboundOneHopAllowed(ctx, in.FromSessionID, in.DispatchID); err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = string(mailbox.BotMessageKindHandoff)
	}
	switch mailbox.BotMessageKind(kind) {
	case mailbox.BotMessageKindHandoff, mailbox.BotMessageKindQuestion, mailbox.BotMessageKindBroadcast, mailbox.BotMessageKindTask:
	default:
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Cross-peer mail does not support kind %q (allowed: handoff|question|broadcast|task).", kind),
		)
	}
	if strings.TrimSpace(in.To) == "" {
		return nil, errno.ValidationError.WithMessage("to is required for cross-peer mail.")
	}
	if strings.TrimSpace(in.Body) == "" && len(in.Payload) == 0 {
		return nil, errno.ValidationError.WithMessage("Provide non-empty body or payload for cross-peer mail.")
	}

	peerRow, err := s.ResolvePeer(ctx, in.OnPeer, false)
	if err != nil {
		return nil, err
	}
	online := s.IsPeerOnline(peerRow)
	if !online && !in.QueueIfOffline {
		return nil, errno.HostUnavailable.WithMessage(
			fmt.Sprintf("Paired server %q is offline; retry when online or pass --queue-if-offline.", peerRow.Name),
		)
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	linkID, err := constants.NewPrefixedIDAt(constants.PrefixPeerLink, now)
	if err != nil {
		return nil, err
	}
	msgID, err := constants.NewPrefixedIDAt(constants.PrefixBotMessage, now)
	if err != nil {
		return nil, err
	}
	fromBotName := s.lookupLocalBotName(ctx, in.FromBotID)
	awaitsReply := kind == string(mailbox.BotMessageKindQuestion) || kind == string(mailbox.BotMessageKindHandoff)

	wire := peerMailDeliverWire{
		RequestID:       "mail_" + linkID,
		InitiatorLinkID: linkID,
		InitiatorMsgID:  msgID,
		OriginHop:       1,
		FromBotName:     fromBotName,
		To:              strings.TrimSpace(in.To),
		Kind:            kind,
		Body:            in.Body,
		Payload:         in.Payload,
		AwaitsReply:     awaitsReply,
		NewSession:      in.NewSession,
		Traceparent:     in.Traceparent,
		Tracestate:      in.Tracestate,
	}
	wireBytes, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}

	initState := "running"
	initFreshness := freshnessLive
	if !online {
		initState = "queued_offline"
		initFreshness = freshnessUnverifiable
	}
	localMsgPayload := mustMarshalJSONString(map[string]any{
		"body":         in.Body,
		"on_peer":      peerRow.Name,
		"peer_id":      peerRow.ID,
		"peer_link_id": linkID,
		"remote_to":    strings.TrimSpace(in.To),
	})
	fromSID := strings.TrimSpace(in.FromSessionID)
	msgRow := &model.BotMessage{
		ID:            msgID,
		FromSessionID: optionalStrPtr(fromSID),
		FromBotID:     in.FromBotID,
		ToSessionID:   nil,
		ToBotID:       in.FromBotID,
		Kind:          kind,
		PayloadJSON:   localMsgPayload,
		Status:        string(mailbox.BotMessageStatusConsumed),
		DeliveredAt:   &nowISO,
		ConsumedAt:    &nowISO,
		Traceparent:   in.Traceparent,
		Tracestate:    in.Tracestate,
		AwaitsAnswer:  boolToInt64(awaitsReply),
		CreatedAt:     nowISO,
	}
	linkRow := &model.PeerLink{
		ID:              linkID,
		PeerID:          peerRow.ID,
		PeerServerID:    peerRow.ServerID,
		Direction:       "outbound",
		Kind:            "mail",
		OriginHop:       1,
		ConversationKey: linkID,
		LocalRefID:      msgID,
		LocalBotID:      optionalStrPtr(in.FromBotID),
		LocalSessionID:  optionalStrPtr(fromSID),
		RemoteBotRef:    strings.TrimSpace(in.To),
		WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
		State:           initState,
		Freshness:       initFreshness,
		PayloadJSON:     string(wireBytes),
		CreatedAt:       nowISO,
		UpdatedAt:       nowISO,
	}

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}
		if err := tx.PeerLink.WithContext(ctx).Create(linkRow); err != nil {
			return nil, err
		}
		if !online {
			if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
				PeerID:          peerRow.ID,
				ConversationKey: linkID,
				RequestID:       wire.RequestID,
				Method:          rpcMethodMailDeliver,
				Payload:         wire,
			}, now); oErr != nil {
				return nil, oErr
			}
		}
		return nil, nil
	}); err != nil {
		return nil, err
	}

	if !online {
		return &MailSendResult{
			Message:             s.formatMsgView(msgRow),
			Recorded:            true,
			Delivered:           false,
			DeliveryDisposition: "queued_offline",
			PeerLinkID:          linkID,
			PeerID:              peerRow.ID,
			PeerStatus:          statusOffline,
			Freshness:           freshnessUnverifiable,
		}, nil
	}

	rawAck, rpcErr := s.transport.SendRPC(ctx, peerRow.ID, TunnelChannelPeer, rpcMethodMailDeliver, wireBytes, s.cfg.RPCTimeout)
	if rpcErr != nil {
		s.handleOutboundMidFlightError(ctx, linkRow, "", rpcErr)
		return nil, rpcErr
	}
	var ack peerMailDeliverAck
	_ = json.Unmarshal(rawAck, &ack)
	s.applyOutboundMailAck(ctx, linkRow.ID, ack)

	disp := "delivered"
	if ack.PendingApproval {
		disp = "pending_approval"
	}
	return &MailSendResult{
		Message:             s.formatMsgView(msgRow),
		Recorded:            true,
		Delivered:           !ack.PendingApproval,
		DeliveryDisposition: disp,
		PeerLinkID:          linkID,
		PeerID:              peerRow.ID,
		PeerStatus:          statusOnline,
		Freshness:           freshnessLive,
	}, nil
}

// AskMailOnPeer sends a cross-peer question and optionally waits synchronously
// for the remote Bot's reply (registering the waiter BEFORE WriteTx / SendRPC).
func (s *Service) AskMailOnPeer(ctx context.Context, in MailAskInput) (*MailAskResult, error) {
	if strings.TrimSpace(in.Question) == "" {
		return nil, errno.ValidationError.WithMessage("question is required.")
	}
	if err := s.checkOutboundOneHopAllowed(ctx, in.FromSessionID, in.DispatchID); err != nil {
		return nil, err
	}
	peerRow, err := s.ResolvePeer(ctx, in.OnPeer, false)
	if err != nil {
		return nil, err
	}
	online := s.IsPeerOnline(peerRow)
	if !online && !in.QueueIfOffline {
		return nil, errno.HostUnavailable.WithMessage(
			fmt.Sprintf("Paired server %q is offline; retry when online or pass --queue-if-offline.", peerRow.Name),
		)
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	linkID, err := constants.NewPrefixedIDAt(constants.PrefixPeerLink, now)
	if err != nil {
		return nil, err
	}
	msgID, err := constants.NewPrefixedIDAt(constants.PrefixBotMessage, now)
	if err != nil {
		return nil, err
	}

	// Register hot waiter BEFORE persisting or sending over the tunnel so
	// immediate reverse peer.mail.reply frames never race past registration.
	var replyCh chan *peerMailReplyWire
	if in.Wait && online {
		replyCh = make(chan *peerMailReplyWire, 1)
		s.registerAskWaiter(linkID, replyCh)
		defer s.unregisterAskWaiter(linkID, replyCh)
	}

	fromBotName := s.lookupLocalBotName(ctx, in.FromBotID)
	wire := peerMailDeliverWire{
		RequestID:       "ask_" + linkID,
		InitiatorLinkID: linkID,
		InitiatorMsgID:  msgID,
		OriginHop:       1,
		FromBotName:     fromBotName,
		To:              strings.TrimSpace(in.To),
		Kind:            string(mailbox.BotMessageKindQuestion),
		Body:            in.Question,
		Payload:         in.Payload,
		AwaitsReply:     true,
		NewSession:      in.NewSession,
		Traceparent:     in.Traceparent,
		Tracestate:      in.Tracestate,
	}
	wireBytes, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}

	initState := "running"
	initFreshness := freshnessLive
	if !online {
		initState = "queued_offline"
		initFreshness = freshnessUnverifiable
	}
	fromSID := strings.TrimSpace(in.FromSessionID)
	msgRow := &model.BotMessage{
		ID:            msgID,
		FromSessionID: optionalStrPtr(fromSID),
		FromBotID:     in.FromBotID,
		ToSessionID:   nil,
		ToBotID:       in.FromBotID,
		Kind:          string(mailbox.BotMessageKindQuestion),
		PayloadJSON: mustMarshalJSONString(map[string]any{
			"question":     in.Question,
			"on_peer":      peerRow.Name,
			"peer_id":      peerRow.ID,
			"peer_link_id": linkID,
			"remote_to":    strings.TrimSpace(in.To),
		}),
		Status:       string(mailbox.BotMessageStatusConsumed),
		DeliveredAt:  &nowISO,
		ConsumedAt:   &nowISO,
		Traceparent:  in.Traceparent,
		Tracestate:   in.Tracestate,
		AwaitsAnswer: 1,
		CreatedAt:    nowISO,
	}
	linkRow := &model.PeerLink{
		ID:              linkID,
		PeerID:          peerRow.ID,
		PeerServerID:    peerRow.ServerID,
		Direction:       "outbound",
		Kind:            "mail",
		OriginHop:       1,
		ConversationKey: linkID,
		LocalRefID:      msgID,
		LocalBotID:      optionalStrPtr(in.FromBotID),
		LocalSessionID:  optionalStrPtr(fromSID),
		RemoteBotRef:    strings.TrimSpace(in.To),
		WorkItemID:      ports.CleanOptionalText(in.WorkItemID),
		State:           initState,
		Freshness:       initFreshness,
		PayloadJSON:     string(wireBytes),
		CreatedAt:       nowISO,
		UpdatedAt:       nowISO,
	}

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}
		if err := tx.PeerLink.WithContext(ctx).Create(linkRow); err != nil {
			return nil, err
		}
		if !online {
			if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
				PeerID:          peerRow.ID,
				ConversationKey: linkID,
				RequestID:       wire.RequestID,
				Method:          rpcMethodMailDeliver,
				Payload:         wire,
			}, now); oErr != nil {
				return nil, oErr
			}
		}
		return nil, nil
	}); err != nil {
		return nil, err
	}

	if !online {
		hint := fmt.Sprintf("Paired server %q is offline; question queued in peer_outbox (peer_link_id=%s) and will deliver on reconnect.", peerRow.Name, linkID)
		return &MailAskResult{
			Status:     mailbox.MailAskPending,
			WakeMode:   mailbox.MailWakeNone,
			Message:    s.formatMsgView(msgRow),
			PeerLinkID: linkID,
			PeerID:     peerRow.ID,
			PeerStatus: statusOffline,
			Freshness:  freshnessUnverifiable,
			UsageHint:  &hint,
		}, nil
	}

	rawAck, rpcErr := s.transport.SendRPC(ctx, peerRow.ID, TunnelChannelPeer, rpcMethodMailDeliver, wireBytes, s.cfg.RPCTimeout)
	if rpcErr != nil {
		s.handleOutboundMidFlightError(ctx, linkRow, "", rpcErr)
		return nil, rpcErr
	}
	var ack peerMailDeliverAck
	_ = json.Unmarshal(rawAck, &ack)
	s.applyOutboundMailAck(ctx, linkRow.ID, ack)

	if !in.Wait || replyCh == nil {
		var hintPtr *string
		if ack.PendingApproval {
			h := fmt.Sprintf("Remote peer %q requires owner approval (inbox_item_id=%s) before waking %s.",
				peerRow.Name, derefStr(ack.InboxItemID), strings.TrimSpace(in.To))
			hintPtr = &h
		}
		return &MailAskResult{
			Status:     mailbox.MailAskPending,
			WakeMode:   mailbox.MailWakeNone,
			Message:    s.formatMsgView(msgRow),
			PeerLinkID: linkID,
			PeerID:     peerRow.ID,
			PeerStatus: statusOnline,
			Freshness:  freshnessLive,
			UsageHint:  hintPtr,
		}, nil
	}

	waitDur := in.Timeout
	if waitDur <= 0 {
		waitDur = mailbox.DefaultHotWaitTimeout
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()

	select {
	case rep := <-replyCh:
		var replyView *mailbox.BotMessageView
		if rep != nil && rep.RemoteReplyID != "" {
			if row, qErr := s.db.ReaderQuery.BotMessage.WithContext(ctx).
				Where(s.db.ReaderQuery.BotMessage.ReplyToMsgID.Eq(msgID)).
				Order(s.db.ReaderQuery.BotMessage.CreatedAt.Desc()).
				First(); qErr == nil && row != nil {
				v := s.formatMsgView(row)
				replyView = &v
			}
		}
		if replyView == nil && rep != nil {
			v := mailbox.BotMessageView{
				ID:           msgID + "_reply",
				FromBotID:    in.FromBotID,
				ToBotID:      in.FromBotID,
				ReplyToMsgID: &msgID,
				Kind:         mailbox.BotMessageKindReply,
				Payload:      json.RawMessage(mustMarshalJSONString(map[string]any{"body": rep.Body, "from_peer": peerRow.Name, "from_remote_bot": rep.FromBotName})),
				Status:       mailbox.BotMessageStatusConsumed,
				CreatedAt:    dal.FormatISO(s.nowFunc()),
			}
			replyView = &v
		}
		return &MailAskResult{
			Status:     mailbox.MailAskReplied,
			WakeMode:   mailbox.MailWakeHot,
			Message:    s.formatMsgView(msgRow),
			Reply:      replyView,
			PeerLinkID: linkID,
			PeerID:     peerRow.ID,
			PeerStatus: statusOnline,
			Freshness:  freshnessLive,
		}, nil
	case <-timer.C:
		hint := fmt.Sprintf("Timed out waiting for reply from %s on peer %q; reply will still wake your session when delivered.", strings.TrimSpace(in.To), peerRow.Name)
		return &MailAskResult{
			Status:     mailbox.MailAskTimeout,
			WakeMode:   mailbox.MailWakeNone,
			Message:    s.formatMsgView(msgRow),
			PeerLinkID: linkID,
			PeerID:     peerRow.ID,
			PeerStatus: statusOnline,
			Freshness:  freshnessLive,
			UsageHint:  &hint,
		}, nil
	case <-ctx.Done():
		return &MailAskResult{
			Status:     mailbox.MailAskCancelled,
			WakeMode:   mailbox.MailWakeNone,
			Message:    s.formatMsgView(msgRow),
			PeerLinkID: linkID,
			PeerID:     peerRow.ID,
			PeerStatus: statusOnline,
			Freshness:  freshnessLive,
		}, nil
	}
}

// StartDelegateOnPeer starts a cross-peer delegation on a paired server,
// persisting a local shadow delegation_tasks + delegation_dispatches + peer_links
// + optional event_wait before invoking peer.delegate.start over PeerTransport.
func (s *Service) StartDelegateOnPeer(ctx context.Context, in DelegateStartInput) (*DelegateStartResult, error) {
	if strings.TrimSpace(in.To) == "" || strings.TrimSpace(in.Title) == "" {
		return nil, errno.ValidationError.WithMessage("Cross-peer delegation requires non-empty 'to' and 'title'.")
	}
	if err := s.checkOutboundOneHopAllowed(ctx, in.CoordinatorSID, in.CallerDispatchID); err != nil {
		return nil, err
	}
	peerRow, err := s.ResolvePeer(ctx, in.OnPeer, false)
	if err != nil {
		return nil, err
	}
	online := s.IsPeerOnline(peerRow)
	if !online && !in.QueueIfOffline {
		return nil, errno.HostUnavailable.WithMessage(
			fmt.Sprintf("Paired server %q is offline; retry when online or pass --queue-if-offline.", peerRow.Name),
		)
	}

	resolvedSwarm, err := routing.ResolveCallerSwarmID(ctx, s.db, in.CoordinatorSID, in.SwarmID, true)
	if err != nil {
		return nil, err
	}
	specNorm, err := ports.NormalizeJSONObject(in.Spec, false)
	if err != nil {
		return nil, err
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	taskID, err := constants.NewPrefixedIDAt(constants.PrefixSwarmTask, now)
	if err != nil {
		return nil, err
	}
	dispID, err := constants.NewPrefixedIDAt(constants.PrefixSwarmDispatch, now)
	if err != nil {
		return nil, err
	}
	linkID, err := constants.NewPrefixedIDAt(constants.PrefixPeerLink, now)
	if err != nil {
		return nil, err
	}
	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = swarm.DefaultMaxAttempts
	}

	fromBotName := s.lookupLocalBotName(ctx, in.CoordinatorBotID)
	wire := peerDelegateStartWire{
		RequestID:       "deleg_" + linkID,
		InitiatorLinkID: linkID,
		InitiatorTaskID: taskID,
		OriginHop:       1,
		FromBotName:     fromBotName,
		To:              strings.TrimSpace(in.To),
		Title:           strings.TrimSpace(in.Title),
		Spec:            specNorm,
		HarnessID:       in.HarnessID,
		Model:           in.Model,
		ThinkingEffort:  in.ThinkingEffort,
		MaxAttempts:     maxAttempts,
		DispatchRun:     in.DispatchRun,
		Traceparent:     in.Traceparent,
		Tracestate:      in.Tracestate,
	}
	wireBytes, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}

	taskStatus := string(swarm.SwarmTaskRunning)
	linkState := "running"
	freshness := freshnessLive
	if !online {
		taskStatus = string(swarm.SwarmTaskPending)
		linkState = "queued_offline"
		freshness = freshnessUnverifiable
	}
	originBot := in.CoordinatorBotID
	workItemID := ports.CleanOptionalText(in.WorkItemID)

	taskRow := &model.DelegationTask{
		ID:                   taskID,
		SwarmID:              resolvedSwarm,
		CoordinatorSessionID: in.CoordinatorSID,
		OriginBotID:          &originBot,
		Title:                strings.TrimSpace(in.Title),
		SpecJSON:             string(specNorm),
		Status:               taskStatus,
		WorkItemID:           workItemID,
		MaxAttempts:          maxAttempts,
		Depth:                1,
		Revision:             1,
		CreatedAt:            nowISO,
		UpdatedAt:            nowISO,
	}
	dispRow := &model.DelegationDispatch{
		ID:          dispID,
		TaskID:      taskID,
		SessionID:   in.CoordinatorSID,
		BotID:       in.CoordinatorBotID,
		Attempt:     1,
		Status:      string(swarm.SwarmDispatchRunning),
		Traceparent: in.Traceparent,
		Tracestate:  in.Tracestate,
		StartedAt:   nowISO,
	}
	linkRow := &model.PeerLink{
		ID:              linkID,
		PeerID:          peerRow.ID,
		PeerServerID:    peerRow.ServerID,
		Direction:       "outbound",
		Kind:            "delegate",
		OriginHop:       1,
		ConversationKey: linkID,
		LocalRefID:      taskID,
		LocalDispatchID: &dispID,
		LocalBotID:      &originBot,
		LocalSessionID:  optionalStrPtr(in.CoordinatorSID),
		RemoteBotRef:    strings.TrimSpace(in.To),
		WorkItemID:      workItemID,
		State:           linkState,
		Freshness:       freshness,
		PayloadJSON:     string(wireBytes),
		CreatedAt:       nowISO,
		UpdatedAt:       nowISO,
	}

	var eventWaitID *string
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.DelegationTask.WithContext(ctx).Create(taskRow); err != nil {
			return nil, err
		}
		if err := tx.DelegationDispatch.WithContext(ctx).Create(dispRow); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationTask.WithContext(ctx).
			Where(tx.DelegationTask.ID.Eq(taskID)).
			Update(tx.DelegationTask.ActiveDispatchID, dispID); err != nil {
			return nil, err
		}
		taskRow.ActiveDispatchID = &dispID

		if err := tx.PeerLink.WithContext(ctx).Create(linkRow); err != nil {
			return nil, err
		}
		events := make([]dal.OutboxEvent, 0, 4)
		if in.WaitTimeout > 0 && s.cfg.EventWaits != nil && strings.TrimSpace(in.CoordinatorSID) != "" {
			dl := dal.FormatISO(now.Add(in.WaitTimeout))
			note := taskRow.Title
			if in.WaitNote != nil && strings.TrimSpace(*in.WaitNote) != "" {
				note = strings.TrimSpace(*in.WaitNote)
			}
			wid, ewEvs, ewErr := s.cfg.EventWaits.ArmInTx(ctx, tx, ports.ArmEventWaitParams{
				TargetBotID:     in.CoordinatorBotID,
				TargetSessionID: in.CoordinatorSID,
				WorkItemID:      workItemID,
				WaitKind:        "delegate_settled",
				MatchRefID:      taskID,
				DeadlineISO:     &dl,
				PromptNote:      note,
				Traceparent:     in.Traceparent,
				Tracestate:      in.Tracestate,
			}, nowISO)
			if ewErr != nil {
				return nil, ewErr
			}
			eventWaitID = &wid
			events = append(events, ewEvs...)
		}
		if !online {
			if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
				PeerID:          peerRow.ID,
				ConversationKey: linkID,
				RequestID:       wire.RequestID,
				Method:          rpcMethodDelegateStart,
				Payload:         wire,
			}, now); oErr != nil {
				return nil, oErr
			}
		}
		rev := int64(1)
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionCreated,
			EntityID: taskID,
			Scope:    map[string]string{"swarm_id": resolvedSwarm, "bot_id": originBot, "session_id": in.CoordinatorSID},
			Revision: &rev,
			Patch:    map[string]any{"status": taskStatus, "active_dispatch_id": dispID, "title": taskRow.Title, "peer_id": peerRow.ID},
		})
		return events, nil
	}); err != nil {
		return nil, err
	}
	if eventWaitID != nil && s.cfg.EventWaits != nil {
		s.cfg.EventWaits.NotifyDeadlineScheduled()
	}

	if !online {
		tv, _ := s.hydrateShadowTask(ctx, taskRow)
		return &DelegateStartResult{
			SwarmID:             resolvedSwarm,
			Task:                tv,
			Dispatch:            makeShadowDispatchView(dispRow, taskRow.Status),
			DeliveryDisposition: "queued_offline",
			EventWaitID:         eventWaitID,
			PeerLinkID:          linkID,
			PeerID:              peerRow.ID,
			PeerStatus:          statusOffline,
			Freshness:           freshnessUnverifiable,
		}, nil
	}

	rawAck, rpcErr := s.transport.SendRPC(ctx, peerRow.ID, TunnelChannelPeer, rpcMethodDelegateStart, wireBytes, s.cfg.RPCTimeout)
	if rpcErr != nil {
		s.handleOutboundMidFlightError(ctx, linkRow, taskID, rpcErr)
		return nil, rpcErr
	}
	var ack peerDelegateStartAck
	_ = json.Unmarshal(rawAck, &ack)
	s.applyOutboundDelegateAck(ctx, linkID, taskID, ack)

	latestTask, _ := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationTask.ID.Eq(taskID)).First()
	if latestTask != nil {
		taskRow = latestTask
	}
	tv, _ := s.hydrateShadowTask(ctx, taskRow)
	dispStr := "dispatched"
	if ack.PendingApproval {
		dispStr = "pending_approval"
	}
	return &DelegateStartResult{
		SwarmID:             resolvedSwarm,
		Task:                tv,
		Dispatch:            makeShadowDispatchView(dispRow, taskRow.Status),
		DeliveryDisposition: dispStr,
		EventWaitID:         eventWaitID,
		PeerLinkID:          linkID,
		PeerID:              peerRow.ID,
		PeerStatus:          statusOnline,
		Freshness:           freshnessLive,
	}, nil
}

// FollowupDelegateOnPeer sends a follow-up instruction to an existing outbound
// cross-peer delegation tracked in peer_links.
func (s *Service) FollowupDelegateOnPeer(ctx context.Context, in DelegateFollowupInput) (*DelegateStartResult, error) {
	if err := s.checkOutboundOneHopAllowed(ctx, in.CallerSessionID, in.CallerDispatchID); err != nil {
		return nil, err
	}
	link, peerRow, taskRow, err := s.loadOutboundDelegateLink(ctx, in.TaskID, in.OnPeer, outboundDelegateCaller{
		isAgent:         in.IsAgentCaller,
		callerBotID:     in.CallerBotID,
		callerSessionID: in.CallerSessionID,
		expectedSwarmID: in.ExpectedSwarmID,
	})
	if err != nil {
		return nil, err
	}
	if taskRow.Status == string(swarm.SwarmTaskCancelled) {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Task %q is cancelled and cannot be followed up.", taskRow.ID))
	}
	online := s.IsPeerOnline(peerRow)
	if !online && !in.QueueIfOffline {
		return nil, errno.HostUnavailable.WithMessage(
			fmt.Sprintf("Paired server %q is offline; retry when online or pass --queue-if-offline.", peerRow.Name),
		)
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	reqID, err := constants.NewPrefixedIDAt(constants.PrefixPeerOutbox, now)
	if err != nil {
		return nil, err
	}
	wire := peerDelegateFollowupWire{
		RequestID:       "fu_" + reqID,
		InitiatorLinkID: link.ID,
		InitiatorTaskID: taskRow.ID,
		RemoteLinkID:    link.RemoteRefID,
		To:              strings.TrimSpace(in.To),
		Instruction:     in.Instruction,
		Fresh:           in.Fresh,
		HarnessID:       in.HarnessID,
		Model:           in.Model,
		ThinkingEffort:  in.ThinkingEffort,
		DispatchRun:     in.DispatchRun,
		Traceparent:     in.Traceparent,
		Tracestate:      in.Tracestate,
	}
	wireBytes, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}

	var eventWaitID *string
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		nextState := "running"
		nextTaskStatus := string(swarm.SwarmTaskRunning)
		nextFresh := freshnessLive
		if !online {
			nextState = "queued_offline"
			nextTaskStatus = string(swarm.SwarmTaskPending)
			nextFresh = freshnessUnverifiable
		}
		_, _ = tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
			tx.PeerLink.State.Value(nextState),
			tx.PeerLink.Freshness.Value(nextFresh),
			tx.PeerLink.StopOwed.Value(0),
			tx.PeerLink.ReconnectDeadlineAt.Null(),
			tx.PeerLink.UpdatedAt.Value(nowISO),
		)
		_, _ = tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(taskRow.ID)).UpdateSimple(
			tx.DelegationTask.Status.Value(nextTaskStatus),
			tx.DelegationTask.Revision.Value(taskRow.Revision+1),
			tx.DelegationTask.UpdatedAt.Value(nowISO),
		)
		taskRow.Status = nextTaskStatus
		taskRow.Revision++
		taskRow.UpdatedAt = nowISO

		var events []dal.OutboxEvent
		if in.WaitTimeout > 0 && s.cfg.EventWaits != nil && strings.TrimSpace(in.CallerSessionID) != "" {
			dl := dal.FormatISO(now.Add(in.WaitTimeout))
			note := taskRow.Title
			if in.WaitNote != nil && strings.TrimSpace(*in.WaitNote) != "" {
				note = strings.TrimSpace(*in.WaitNote)
			}
			wid, ewEvs, ewErr := s.cfg.EventWaits.ArmInTx(ctx, tx, ports.ArmEventWaitParams{
				TargetBotID:     in.CallerBotID,
				TargetSessionID: in.CallerSessionID,
				WorkItemID:      taskRow.WorkItemID,
				WaitKind:        "delegate_settled",
				MatchRefID:      taskRow.ID,
				DeadlineISO:     &dl,
				PromptNote:      note,
				Traceparent:     in.Traceparent,
				Tracestate:      in.Tracestate,
			}, nowISO)
			if ewErr != nil {
				return nil, ewErr
			}
			eventWaitID = &wid
			events = append(events, ewEvs...)
		}
		if !online {
			if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
				PeerID:          peerRow.ID,
				ConversationKey: link.ConversationKey,
				RequestID:       wire.RequestID,
				Method:          rpcMethodDelegateFollowup,
				Payload:         wire,
			}, now); oErr != nil {
				return nil, oErr
			}
		}
		return events, nil
	}); err != nil {
		return nil, err
	}
	if eventWaitID != nil && s.cfg.EventWaits != nil {
		s.cfg.EventWaits.NotifyDeadlineScheduled()
	}

	dispRow := s.loadActiveDispatch(ctx, taskRow)
	if !online {
		tv, _ := s.hydrateShadowTask(ctx, taskRow)
		return &DelegateStartResult{
			SwarmID:             taskRow.SwarmID,
			Task:                tv,
			Dispatch:            makeShadowDispatchView(dispRow, taskRow.Status),
			DeliveryDisposition: "queued_offline",
			EventWaitID:         eventWaitID,
			PeerLinkID:          link.ID,
			PeerID:              peerRow.ID,
			PeerStatus:          statusOffline,
			Freshness:           freshnessUnverifiable,
		}, nil
	}

	if _, rpcErr := s.transport.SendRPC(ctx, peerRow.ID, TunnelChannelPeer, rpcMethodDelegateFollowup, wireBytes, s.cfg.RPCTimeout); rpcErr != nil {
		s.handleOutboundMidFlightError(ctx, link, taskRow.ID, rpcErr)
		return nil, rpcErr
	}
	tv, _ := s.hydrateShadowTask(ctx, taskRow)
	return &DelegateStartResult{
		SwarmID:             taskRow.SwarmID,
		Task:                tv,
		Dispatch:            makeShadowDispatchView(dispRow, taskRow.Status),
		DeliveryDisposition: "dispatched",
		EventWaitID:         eventWaitID,
		PeerLinkID:          link.ID,
		PeerID:              peerRow.ID,
		PeerStatus:          statusOnline,
		Freshness:           freshnessLive,
	}, nil
}

// CancelDelegateOnPeer cancels an outbound cross-peer delegation:
//   - When the peer is online, sends peer.delegate.cancel and converges locally
//     once the remote peer confirms termination.
//   - When the peer is offline (or disconnects during cancellation), persists
//     stop_owed = 1 AND enqueues peer.delegate.cancel in peer_outbox inside a
//     durable WriteTx so cancellation replays automatically upon reconnect.
//     Returns 200 with stop_owed=true when QueueIfOffline is set, or honestly
//     reports session.stop_unknown otherwise.
func (s *Service) CancelDelegateOnPeer(ctx context.Context, in DelegateCancelInput) (*DelegateCancelResult, error) {
	link, peerRow, taskRow, err := s.loadOutboundDelegateLink(ctx, in.TaskID, in.OnPeer, outboundDelegateCaller{
		isAgent:         in.IsAgentCaller,
		callerBotID:     in.CallerBotID,
		callerSessionID: in.CallerSessionID,
		expectedSwarmID: in.ExpectedSwarmID,
	})
	if err != nil {
		return nil, err
	}
	if taskRow.Status == string(swarm.SwarmTaskCompleted) || taskRow.Status == string(swarm.SwarmTaskFailed) || taskRow.Status == string(swarm.SwarmTaskCancelled) {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Task %q is already in terminal status %q.", taskRow.ID, taskRow.Status))
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	cancelReqID, idErr := constants.NewPrefixedIDAt(constants.PrefixPeerOutbox, now)
	if idErr != nil {
		return nil, idErr
	}
	wire := peerDelegateCancelWire{
		RequestID:       "cancel_" + cancelReqID,
		InitiatorLinkID: link.ID,
		InitiatorTaskID: taskRow.ID,
		RemoteLinkID:    link.RemoteRefID,
		Reason:          ports.CleanOptionalText(in.Reason),
	}
	wireBytes, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}

	if s.IsPeerOnline(peerRow) {
		rawAck, rpcErr := s.transport.SendRPC(ctx, peerRow.ID, TunnelChannelPeer, rpcMethodDelegateCancel, wireBytes, s.cfg.RPCTimeout)
		if rpcErr == nil {
			var ack peerDelegateCancelAck
			_ = json.Unmarshal(rawAck, &ack)
			return s.commitConfirmedPeerCancel(ctx, link, taskRow, ack, in.Reason, nowISO)
		}
		if !errors.Is(rpcErr, errno.HostUnavailable) && !errors.Is(rpcErr, errno.Timeout) && !errors.Is(rpcErr, errno.SessionStopUnknown) {
			return nil, rpcErr
		}
	}

	// Offline or stop-unconfirmed: persist stop_owed = 1 + durable outbox cancel.
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	coalesceKey := "cancel:" + link.ID
	if err := s.db.WriteTx(cleanCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, uErr := tx.PeerLink.WithContext(cleanCtx).
			Where(tx.PeerLink.ID.Eq(link.ID)).
			UpdateSimple(
				tx.PeerLink.StopOwed.Value(1),
				tx.PeerLink.Freshness.Value(freshnessUnverifiable),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			)
		if uErr != nil {
			return nil, uErr
		}
		// Cancel any queued_offline start/followup still sitting in peer_outbox
		// for this conversation that hasn't even reached the peer yet.
		if link.State == "queued_offline" {
			_, _ = tx.PeerOutbox.WithContext(cleanCtx).
				Where(
					tx.PeerOutbox.PeerID.Eq(peerRow.ID),
					tx.PeerOutbox.ConversationKey.Eq(link.ConversationKey),
					tx.PeerOutbox.Status.Eq(OutboxStatusPending),
				).
				UpdateSimple(
					tx.PeerOutbox.Status.Value(OutboxStatusFailed),
					tx.PeerOutbox.LastError.Value("Cancelled before offline delivery."),
					tx.PeerOutbox.UpdatedAt.Value(nowISO),
				)
		}
		_, oErr := s.EnqueueOutboxInTx(cleanCtx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: link.ConversationKey,
			CoalesceKey:     &coalesceKey,
			RequestID:       wire.RequestID,
			Method:          rpcMethodDelegateCancel,
			Payload:         wire,
		}, now)
		return nil, oErr
	}); err != nil {
		return nil, err
	}

	if !in.QueueIfOffline {
		return nil, errno.SessionStopUnknown.WithMessage(
			fmt.Sprintf("Paired server %q is offline; stop_owed=1 persisted and cancellation will replay automatically upon reconnect.", peerRow.Name),
		)
	}

	tv, _ := s.hydrateShadowTask(cleanCtx, taskRow)
	dispRow := s.loadActiveDispatch(cleanCtx, taskRow)
	var dvPtr *swarm.DispatchView
	if dispRow != nil {
		dv := makeShadowDispatchView(dispRow, taskRow.Status)
		dvPtr = &dv
	}
	return &DelegateCancelResult{
		TaskID:       taskRow.ID,
		DispatchID:   taskRow.ActiveDispatchID,
		Status:       swarm.TaskStatus(taskRow.Status),
		RunCancelled: false,
		Reason:       ports.CleanOptionalText(in.Reason),
		Task:         tv,
		Dispatch:     dvPtr,
		StopOwed:     true,
		PeerLinkID:   link.ID,
		Freshness:    freshnessUnverifiable,
	}, nil
}

// StatusDelegateOnPeer lists outbound federated tasks for a specific paired peer.
// When called by RoleAgentRun (in.IsAgentCaller == true):
//   - Single task_id lookups enforce strict owner verification (403 auth.forbidden on IDOR).
//   - List queries push caller ownership filters directly into the SQL WHERE
//     clause BEFORE ORDER BY / LIMIT so busy sibling Bots can never starve the
//     caller's paginated slice.
func (s *Service) StatusDelegateOnPeer(ctx context.Context, in DelegateStatusInput) (*swarm.StatusSnapshot, error) {
	peerRow, err := s.ResolvePeer(ctx, in.OnPeer, true)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	caller := outboundDelegateCaller{
		isAgent:         in.IsAgentCaller,
		callerBotID:     in.CallerBotID,
		callerSessionID: in.CallerSessionID,
		expectedSwarmID: in.ExpectedSwarmID,
	}
	hasExplicitTask := in.TaskID != nil && strings.TrimSpace(*in.TaskID) != ""

	var taskRows []*model.DelegationTask
	if hasExplicitTask {
		taskID := strings.TrimSpace(*in.TaskID)
		pl := s.db.ReaderQuery.PeerLink
		linkCnt, cErr := pl.WithContext(ctx).
			Where(pl.PeerID.Eq(peerRow.ID), pl.Direction.Eq("outbound"), pl.Kind.Eq("delegate"), pl.LocalRefID.Eq(taskID)).
			Count()
		if cErr != nil {
			return nil, cErr
		}
		if linkCnt == 0 {
			return &swarm.StatusSnapshot{
				SwarmID:        derefStr(in.SwarmID),
				Tasks:          []swarm.TaskView{},
				Dispatches:     []swarm.DispatchView{},
				CountsByStatus: map[string]int{},
			}, nil
		}
		dt := s.db.ReaderQuery.DelegationTask
		tq := dt.WithContext(ctx).Where(dt.ID.Eq(taskID))
		if in.SwarmID != nil && strings.TrimSpace(*in.SwarmID) != "" {
			tq = tq.Where(dt.SwarmID.Eq(strings.TrimSpace(*in.SwarmID)))
		}
		if in.Status != nil && *in.Status != "" {
			tq = tq.Where(dt.Status.Eq(string(*in.Status)))
		}
		tr, tErr := tq.First()
		if tErr != nil {
			if errors.Is(tErr, gorm.ErrRecordNotFound) {
				return &swarm.StatusSnapshot{
					SwarmID:        derefStr(in.SwarmID),
					Tasks:          []swarm.TaskView{},
					Dispatches:     []swarm.DispatchView{},
					CountsByStatus: map[string]int{},
				}, nil
			}
			return nil, tErr
		}
		if caller.isAgent {
			if ownerErr := verifyOutboundDelegateOwner(tr, caller); ownerErr != nil {
				return nil, ownerErr
			}
		}
		taskRows = []*model.DelegationTask{tr}
	} else {
		// List query: join peer_links directly with delegation_tasks and push
		// RoleAgentRun ownership predicates into SQL WHERE prior to LIMIT.
		if caller.isAgent && strings.TrimSpace(caller.callerBotID) == "" && strings.TrimSpace(caller.callerSessionID) == "" {
			return &swarm.StatusSnapshot{
				SwarmID:        derefStr(in.SwarmID),
				Tasks:          []swarm.TaskView{},
				Dispatches:     []swarm.DispatchView{},
				CountsByStatus: map[string]int{},
			}, nil
		}
		dbq := s.db.ReaderDB.WithContext(ctx).
			Table("delegation_tasks AS dt").
			Select("dt.*").
			Joins("INNER JOIN peer_links AS pl ON pl.local_ref_id = dt.id AND pl.direction = ? AND pl.kind = ? AND pl.peer_id = ?", "outbound", "delegate", peerRow.ID)
		if in.SwarmID != nil && strings.TrimSpace(*in.SwarmID) != "" {
			dbq = dbq.Where("dt.swarm_id = ?", strings.TrimSpace(*in.SwarmID))
		}
		if in.Status != nil && *in.Status != "" {
			dbq = dbq.Where("dt.status = ?", string(*in.Status))
		}
		if caller.isAgent {
			if caller.expectedSwarmID != nil && strings.TrimSpace(*caller.expectedSwarmID) != "" {
				dbq = dbq.Where("dt.swarm_id = ?", strings.TrimSpace(*caller.expectedSwarmID))
			}
			cleanBot := strings.TrimSpace(caller.callerBotID)
			cleanSID := strings.TrimSpace(caller.callerSessionID)
			if cleanBot != "" {
				dbq = dbq.Where("(dt.origin_bot_id IS NULL OR dt.origin_bot_id = '' OR dt.origin_bot_id = ?)", cleanBot)
			}
			if cleanSID != "" {
				dbq = dbq.Where("(dt.coordinator_session_id = '' OR dt.coordinator_session_id = ?)", cleanSID)
			}
			switch {
			case cleanBot != "" && cleanSID != "":
				dbq = dbq.Where("(dt.coordinator_session_id = ? OR dt.origin_bot_id = ?)", cleanSID, cleanBot)
			case cleanSID != "":
				dbq = dbq.Where("dt.coordinator_session_id = ?", cleanSID)
			default:
				dbq = dbq.Where("dt.origin_bot_id = ?", cleanBot)
			}
		}
		if err := dbq.Order("dt.updated_at DESC, dt.id DESC").Limit(limit).Find(&taskRows).Error; err != nil {
			return nil, err
		}
		if caller.isAgent {
			filtered := make([]*model.DelegationTask, 0, len(taskRows))
			for _, tr := range taskRows {
				if verifyOutboundDelegateOwner(tr, caller) == nil {
					filtered = append(filtered, tr)
				}
			}
			taskRows = filtered
		}
	}

	if len(taskRows) == 0 {
		return &swarm.StatusSnapshot{
			SwarmID:        derefStr(in.SwarmID),
			Tasks:          []swarm.TaskView{},
			Dispatches:     []swarm.DispatchView{},
			CountsByStatus: map[string]int{},
		}, nil
	}

	views := make([]swarm.TaskView, 0, len(taskRows))
	counts := make(map[string]int)
	resolvedSwarm := derefStr(in.SwarmID)
	var dispRows []*model.DelegationDispatch
	for _, tr := range taskRows {
		if resolvedSwarm == "" {
			resolvedSwarm = tr.SwarmID
		}
		tv, hErr := s.hydrateShadowTask(ctx, tr)
		if hErr != nil {
			continue
		}
		views = append(views, tv)
		counts[string(tv.Status)]++
		if dr := s.loadActiveDispatch(ctx, tr); dr != nil {
			dispRows = append(dispRows, dr)
		}
	}
	dispViews := make([]swarm.DispatchView, 0, len(dispRows))
	for _, dr := range dispRows {
		dispViews = append(dispViews, makeShadowDispatchView(dr, dr.Status))
	}
	return &swarm.StatusSnapshot{
		SwarmID:        resolvedSwarm,
		Tasks:          views,
		Dispatches:     dispViews,
		CountsByStatus: counts,
	}, nil
}

// Tunnel lifecycle & durability callbacks.

func (s *Service) onPeerTunnelConnected(callerCtx context.Context, peerID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(callerCtx), 10*time.Second)
	defer cancel()
	now := s.nowFunc()
	nowISO := dal.FormatISO(now)

	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		pl := tx.PeerLink
		_, _ = pl.WithContext(ctx).
			Where(pl.PeerID.Eq(peerID), pl.State.In("running", "blocked", "pending_approval")).
			UpdateSimple(
				pl.Freshness.Value(freshnessLive),
				pl.ReconnectDeadlineAt.Null(),
				pl.LastSyncedAt.Value(nowISO),
				pl.UpdatedAt.Value(nowISO),
			)
		// Reconcile stop_owed links: clear stale stop_owed flags on already
		// terminal links/tasks without dispatching late cancel frames, and
		// ensure every still-active stop_owed link has a pending cancel frame.
		owedLinks, err := pl.WithContext(ctx).
			Where(pl.PeerID.Eq(peerID), pl.Direction.Eq("outbound"), pl.StopOwed.Eq(1)).
			Find()
		if err == nil {
			for _, link := range owedLinks {
				coalesceKey := "cancel:" + link.ID
				alreadyTerminal := isTerminalPeerState(link.State)
				if !alreadyTerminal && link.LocalRefID != "" {
					if tRow, tErr := tx.DelegationTask.WithContext(ctx).
						Where(tx.DelegationTask.ID.Eq(link.LocalRefID)).First(); tErr == nil && tRow != nil && isTerminalPeerState(tRow.Status) {
						alreadyTerminal = true
					}
				}
				if alreadyTerminal {
					_, _ = pl.WithContext(ctx).Where(pl.ID.Eq(link.ID)).UpdateSimple(
						pl.StopOwed.Value(0),
						pl.UpdatedAt.Value(nowISO),
					)
					_, _ = tx.PeerOutbox.WithContext(ctx).
						Where(
							tx.PeerOutbox.PeerID.Eq(peerID),
							tx.PeerOutbox.CoalesceKey.Eq(coalesceKey),
							tx.PeerOutbox.Status.Eq(OutboxStatusPending),
						).
						UpdateSimple(
							tx.PeerOutbox.Status.Value(OutboxStatusAcked),
							tx.PeerOutbox.UpdatedAt.Value(nowISO),
						)
					continue
				}
				cnt, _ := tx.PeerOutbox.WithContext(ctx).
					Where(
						tx.PeerOutbox.PeerID.Eq(peerID),
						tx.PeerOutbox.CoalesceKey.Eq(coalesceKey),
						tx.PeerOutbox.Status.In(OutboxStatusPending, OutboxStatusSending),
					).
					Count()
				if cnt == 0 {
					replayID, idErr := constants.NewPrefixedIDAt(constants.PrefixPeerOutbox, now)
					if idErr != nil {
						replayID = link.ID + "_" + strconv.FormatInt(now.UnixNano(), 36)
					}
					wire := peerDelegateCancelWire{
						RequestID:       "cancel_" + replayID,
						InitiatorLinkID: link.ID,
						InitiatorTaskID: link.LocalRefID,
						RemoteLinkID:    link.RemoteRefID,
					}
					_, _ = s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
						PeerID:          peerID,
						ConversationKey: link.ConversationKey,
						CoalesceKey:     &coalesceKey,
						RequestID:       wire.RequestID,
						Method:          rpcMethodDelegateCancel,
						Payload:         wire,
					}, now)
				}
			}
		}
		return nil, nil
	})
	s.TriggerOutboxDrain(ctx, peerID)
}

func (s *Service) onPeerTunnelDisconnected(callerCtx context.Context, peerID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(callerCtx), 5*time.Second)
	defer cancel()
	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	deadlineISO := dal.FormatISO(now.Add(s.cfg.ReconnectGracePeriod))

	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ps := tx.PairedServer
		_, _ = ps.WithContext(ctx).
			Where(ps.ID.Eq(peerID), ps.DisconnectedAt.IsNull()).
			UpdateSimple(ps.DisconnectedAt.Value(nowISO), ps.UpdatedAt.Value(nowISO))

		pl := tx.PeerLink
		// Mark active outbound links unverifiable with the 3-hour lid-sleep
		// reconnect grace deadline without killing in-flight remote work.
		_, _ = pl.WithContext(ctx).
			Where(
				pl.PeerID.Eq(peerID),
				pl.Direction.Eq("outbound"),
				pl.State.In("running", "blocked", "pending_approval"),
				pl.ReconnectDeadlineAt.IsNull(),
			).
			UpdateSimple(
				pl.Freshness.Value(freshnessUnverifiable),
				pl.ReconnectDeadlineAt.Value(deadlineISO),
				pl.UpdatedAt.Value(nowISO),
			)
		_, _ = pl.WithContext(ctx).
			Where(
				pl.PeerID.Eq(peerID),
				pl.Direction.Eq("outbound"),
				pl.State.In("running", "blocked", "pending_approval"),
			).
			UpdateSimple(
				pl.Freshness.Value(freshnessUnverifiable),
				pl.UpdatedAt.Value(nowISO),
			)
		return nil, nil
	})
}

func (s *Service) markPeerLinksUnverifiableIfStale(ctx context.Context, peerRow *model.PairedServer, now time.Time) error {
	if peerRow == nil || peerRow.RevokedAt != nil || s.IsPeerOnline(peerRow) {
		return nil
	}
	stale := false
	if peerRow.DisconnectedAt != nil {
		if disc, err := dal.ParseISO(*peerRow.DisconnectedAt); err == nil && now.Sub(disc) >= s.cfg.StaleThreshold {
			stale = true
		}
	} else if peerRow.LastSeenAt != nil {
		if seen, err := dal.ParseISO(*peerRow.LastSeenAt); err == nil && now.Sub(seen) >= s.cfg.StaleThreshold {
			stale = true
		}
	}
	if !stale {
		return nil
	}
	nowISO := dal.FormatISO(now)
	deadlineISO := dal.FormatISO(now.Add(s.cfg.ReconnectGracePeriod))
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		pl := tx.PeerLink
		_, err := pl.WithContext(ctx).
			Where(
				pl.PeerID.Eq(peerRow.ID),
				pl.Direction.Eq("outbound"),
				pl.State.In("running", "blocked"),
				pl.ReconnectDeadlineAt.IsNull(),
			).
			UpdateSimple(
				pl.Freshness.Value(freshnessUnverifiable),
				pl.ReconnectDeadlineAt.Value(deadlineISO),
				pl.UpdatedAt.Value(nowISO),
			)
		return nil, err
	})
}

// SweepExpiredLinks fails outbound peer_links whose lid-sleep reconnect grace
// deadline has elapsed without reconnection and wakes any waiting sessions.
func (s *Service) SweepExpiredLinks(ctx context.Context, now time.Time) error {
	nowISO := dal.FormatISO(now)
	pl := s.db.ReaderQuery.PeerLink
	expired, err := pl.WithContext(ctx).
		Where(
			pl.Direction.Eq("outbound"),
			pl.State.In("running", "blocked", "pending_approval"),
			pl.ReconnectDeadlineAt.IsNotNull(),
			pl.ReconnectDeadlineAt.Lte(nowISO),
		).
		Find()
	if err != nil || len(expired) == 0 {
		return err
	}

	var (
		resolvedWaits []ports.ResolvedEventWait
		failedTasks   []*model.DelegationTask
	)
	errCode := errno.HostUnavailable.Code
	errMsg := "Paired server did not reconnect within the reconnect grace window."

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		var (
			events    []dal.OutboxEvent
			matchRefs []string
		)
		for _, link := range expired {
			_, _ = tx.PeerLink.WithContext(ctx).
				Where(tx.PeerLink.ID.Eq(link.ID)).
				UpdateSimple(
					tx.PeerLink.State.Value("failed"),
					tx.PeerLink.Freshness.Value(freshnessUnverifiable),
					tx.PeerLink.ErrorCode.Value(errCode),
					tx.PeerLink.ErrorMessage.Value(errMsg),
					tx.PeerLink.UpdatedAt.Value(nowISO),
				)
			matchRefs = append(matchRefs, link.ID)
			if link.LocalRefID != "" {
				matchRefs = append(matchRefs, link.LocalRefID)
			}
			if link.Kind == "delegate" && link.LocalRefID != "" {
				resJSON := mustMarshalJSONString(map[string]any{
					"error_code":      errCode,
					"failure_summary": errMsg,
				})
				tRow, tErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(link.LocalRefID)).First()
				if tErr == nil && tRow != nil && tRow.Status != string(swarm.SwarmTaskCompleted) && tRow.Status != string(swarm.SwarmTaskFailed) && tRow.Status != string(swarm.SwarmTaskCancelled) {
					nextRev := tRow.Revision + 1
					_, _ = tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(tRow.ID)).UpdateSimple(
						tx.DelegationTask.Status.Value(string(swarm.SwarmTaskFailed)),
						tx.DelegationTask.ResultJSON.Value(resJSON),
						tx.DelegationTask.Revision.Value(nextRev),
						tx.DelegationTask.UpdatedAt.Value(nowISO),
					)
					tRow.Status = string(swarm.SwarmTaskFailed)
					tRow.ResultJSON = &resJSON
					tRow.Revision = nextRev
					failedTasks = append(failedTasks, tRow)
					if link.LocalDispatchID != nil && *link.LocalDispatchID != "" {
						_, _ = tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(*link.LocalDispatchID)).UpdateSimple(
							tx.DelegationDispatch.Status.Value(string(swarm.SwarmDispatchFailed)),
							tx.DelegationDispatch.EndedAt.Value(nowISO),
						)
						matchRefs = append(matchRefs, *link.LocalDispatchID)
					}
				}
			}
		}
		if len(matchRefs) > 0 && s.cfg.EventWaits != nil {
			rw1, ev1, _ := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", matchRefs, nowISO)
			rw2, ev2, _ := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "mail_reply", matchRefs, nowISO)
			resolvedWaits = append(resolvedWaits, rw1...)
			resolvedWaits = append(resolvedWaits, rw2...)
			events = append(events, ev1...)
			events = append(events, ev2...)
		}
		return events, nil
	}); err != nil {
		return err
	}

	if s.cfg.Swarm != nil {
		for _, tRow := range failedTasks {
			s.cfg.Swarm.NotifyExternalTaskState(ctx, tRow, derefStr(tRow.ActiveDispatchID), "remote-peer", swarm.SwarmTaskFailed, tRow.ResultJSON)
		}
	}
	if len(resolvedWaits) > 0 && s.cfg.EventWaits != nil {
		s.cfg.EventWaits.DispatchResolvedWakes(ctx, resolvedWaits, errMsg)
	}
	return nil
}

// RecoverOrphanedLinksOnStartup scans unfinished inbound peer_links on server
// boot, marks them failed immediately if their local worker task did not
// complete before shutdown/crash, and atomically enqueues deterministic
// restart-failure events into peer_outbox so the initiating peer learns
// immediately on reconnect instead of waiting 3 hours.
func (s *Service) RecoverOrphanedLinksOnStartup(ctx context.Context) error {
	pl := s.db.ReaderQuery.PeerLink
	orphans, err := pl.WithContext(ctx).
		Where(
			pl.Direction.Eq("inbound"),
			pl.Kind.Eq("delegate"),
			pl.State.In("running", "blocked", "pending"),
		).
		Find()
	if err != nil || len(orphans) == 0 {
		return err
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	errCode := errno.HostUnavailable.Code
	errMsg := "Remote peer restarted while delegation was running."
	peerIDs := make(map[string]bool)

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, link := range orphans {
			var wire peerDelegateStartWire
			_ = json.Unmarshal([]byte(link.PayloadJSON), &wire)

			// If the local task already reached completed before restart, keep it completed.
			if link.LocalRefID != "" {
				if tRow, tErr := tx.DelegationTask.WithContext(ctx).
					Where(tx.DelegationTask.ID.Eq(link.LocalRefID)).First(); tErr == nil && tRow != nil {
					if tRow.Status == string(swarm.SwarmTaskCompleted) {
						_, _ = tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
							tx.PeerLink.State.Value("completed"),
							tx.PeerLink.UpdatedAt.Value(nowISO),
						)
						continue
					}
					if tRow.Status == string(swarm.SwarmTaskRunning) || tRow.Status == string(swarm.SwarmTaskPending) || tRow.Status == string(swarm.SwarmTaskBlocked) {
						resJSON := mustMarshalJSONString(map[string]any{
							"error_code":      errCode,
							"failure_summary": errMsg,
							"restarted":       true,
						})
						_, _ = tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(tRow.ID)).UpdateSimple(
							tx.DelegationTask.Status.Value(string(swarm.SwarmTaskFailed)),
							tx.DelegationTask.ResultJSON.Value(resJSON),
							tx.DelegationTask.Revision.Value(tRow.Revision+1),
							tx.DelegationTask.UpdatedAt.Value(nowISO),
						)
						if tRow.ActiveDispatchID != nil {
							_, _ = tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(*tRow.ActiveDispatchID)).UpdateSimple(
								tx.DelegationDispatch.Status.Value(string(swarm.SwarmDispatchFailed)),
								tx.DelegationDispatch.EndedAt.Value(nowISO),
							)
						}
					}
				}
			}

			_, _ = tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
				tx.PeerLink.State.Value("failed"),
				tx.PeerLink.ErrorCode.Value(errCode),
				tx.PeerLink.ErrorMessage.Value(errMsg),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			)

			evWire := peerDelegateEventWire{
				InitiatorLinkID: wire.InitiatorLinkID,
				InitiatorTaskID: wire.InitiatorTaskID,
				RemoteLinkID:    link.ID,
				RemoteTaskID:    link.LocalRefID,
				RemoteBotName:   link.RemoteBotRef,
				Status:          string(swarm.SwarmTaskFailed),
				Summary:         errMsg,
				Result:          json.RawMessage(mustMarshalJSONString(map[string]any{"failure_summary": errMsg, "restarted": true})),
				ErrorCode:       errCode,
				ErrorMessage:    errMsg,
				Restarted:       true,
			}
			if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
				PeerID:          link.PeerID,
				ConversationKey: link.ConversationKey,
				RequestID:       "restart_fail_" + link.ID,
				Method:          rpcMethodDelegateEvent,
				Payload:         evWire,
			}, now); oErr != nil {
				return nil, oErr
			}
			peerIDs[link.PeerID] = true
		}
		return nil, nil
	}); err != nil {
		return err
	}

	logger.Info(ctx, "recovered orphaned inbound peer delegations on startup", "count", len(orphans))
	for pid := range peerIDs {
		s.TriggerOutboxDrain(ctx, pid)
	}
	return nil
}

func (s *Service) onOutboxItemAcked(
	ctx context.Context,
	peerRow *model.PairedServer,
	item *model.PeerOutbox,
	respRaw json.RawMessage,
	doneISO string,
) {
	switch item.Method {
	case rpcMethodMailDeliver:
		var ack peerMailDeliverAck
		if json.Unmarshal(respRaw, &ack) == nil && item.ConversationKey != "" {
			s.applyOutboundMailAck(ctx, item.ConversationKey, ack)
		}
	case rpcMethodDelegateStart:
		var ack peerDelegateStartAck
		if json.Unmarshal(respRaw, &ack) == nil && item.ConversationKey != "" {
			var wire peerDelegateStartWire
			_ = json.Unmarshal([]byte(item.PayloadJSON), &wire)
			s.applyOutboundDelegateAck(ctx, item.ConversationKey, wire.InitiatorTaskID, ack)
		}
	case rpcMethodDelegateCancel:
		var wire peerDelegateCancelWire
		if json.Unmarshal([]byte(item.PayloadJSON), &wire) == nil && wire.InitiatorLinkID != "" {
			link, qErr := s.db.ReaderQuery.PeerLink.WithContext(ctx).
				Where(s.db.ReaderQuery.PeerLink.ID.Eq(wire.InitiatorLinkID)).First()
			taskRow, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
				Where(s.db.ReaderQuery.DelegationTask.ID.Eq(wire.InitiatorTaskID)).First()
			if qErr == nil && link != nil && tErr == nil && taskRow != nil {
				var ack peerDelegateCancelAck
				_ = json.Unmarshal(respRaw, &ack)
				_, _ = s.commitConfirmedPeerCancel(ctx, link, taskRow, ack, wire.Reason, doneISO)
			}
		}
	}
	_ = peerRow
}

// Helper methods for outbound tracking & state reconciliation.

func (s *Service) handleOutboundMidFlightError(ctx context.Context, link *model.PeerLink, shadowTaskID string, rpcErr error) {
	if link == nil || rpcErr == nil {
		return
	}
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := s.nowFunc()
	nowISO := dal.FormatISO(now)

	// Permanent 4xx contract/authorization failure: transition tracking cleanly to failed.
	if isPermanentOutboxError(rpcErr) {
		errCode := errno.UpstreamError.Code
		if ae, ok := errno.AsError(rpcErr); ok {
			errCode = ae.Code()
		}
		errMsg := rpcErr.Error()
		_ = s.db.WriteTx(cleanCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, _ = tx.PeerLink.WithContext(cleanCtx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
				tx.PeerLink.State.Value("failed"),
				tx.PeerLink.ErrorCode.Value(errCode),
				tx.PeerLink.ErrorMessage.Value(errMsg),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			)
			if shadowTaskID != "" {
				resJSON := mustMarshalJSONString(map[string]any{"error_code": errCode, "failure_summary": errMsg})
				_, _ = tx.DelegationTask.WithContext(cleanCtx).Where(tx.DelegationTask.ID.Eq(shadowTaskID)).UpdateSimple(
					tx.DelegationTask.Status.Value(string(swarm.SwarmTaskFailed)),
					tx.DelegationTask.ResultJSON.Value(resJSON),
					tx.DelegationTask.UpdatedAt.Value(nowISO),
				)
			}
			return nil, nil
		})
		return
	}

	// Mid-flight timeout or tunnel drop: NEVER delete local tracking! Keep it
	// intact with freshness=unverifiable + reconnect_deadline_at so late remote
	// results still correlate cleanly when the peer reconnects.
	deadlineISO := dal.FormatISO(now.Add(s.cfg.ReconnectGracePeriod))
	_ = s.db.WriteTx(cleanCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, _ = tx.PeerLink.WithContext(cleanCtx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
			tx.PeerLink.Freshness.Value(freshnessUnverifiable),
			tx.PeerLink.ReconnectDeadlineAt.Value(deadlineISO),
			tx.PeerLink.UpdatedAt.Value(nowISO),
		)
		return nil, nil
	})
}

func (s *Service) applyOutboundMailAck(ctx context.Context, linkID string, ack peerMailDeliverAck) {
	nowISO := dal.FormatISO(s.nowFunc())
	nextState := "running"
	if ack.PendingApproval {
		nextState = "pending_approval"
	} else if ack.Status == "delivered" || ack.Status == "completed" {
		nextState = ack.Status
		if nextState == "delivered" {
			nextState = "running"
		}
	}
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(linkID)).UpdateSimple(
			tx.PeerLink.RemoteRefID.Value(ack.RemoteLinkID),
			tx.PeerLink.State.Value(nextState),
			tx.PeerLink.Freshness.Value(freshnessLive),
			tx.PeerLink.LastSyncedAt.Value(nowISO),
			tx.PeerLink.UpdatedAt.Value(nowISO),
		)
		return nil, err
	})
}

func (s *Service) applyOutboundDelegateAck(ctx context.Context, linkID, taskID string, ack peerDelegateStartAck) {
	nowISO := dal.FormatISO(s.nowFunc())
	nextState := "running"
	nextTaskStatus := string(swarm.SwarmTaskRunning)
	if ack.PendingApproval {
		nextState = "pending_approval"
		nextTaskStatus = string(swarm.SwarmTaskPending)
	}
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, _ = tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(linkID)).UpdateSimple(
			tx.PeerLink.RemoteRefID.Value(ack.RemoteLinkID),
			tx.PeerLink.RemoteDispatchID.Value(ack.RemoteDispatchID),
			tx.PeerLink.State.Value(nextState),
			tx.PeerLink.Freshness.Value(freshnessLive),
			tx.PeerLink.ReconnectDeadlineAt.Null(),
			tx.PeerLink.LastSyncedAt.Value(nowISO),
			tx.PeerLink.UpdatedAt.Value(nowISO),
		)
		if taskID != "" {
			_, _ = tx.DelegationTask.WithContext(ctx).
				Where(tx.DelegationTask.ID.Eq(taskID), tx.DelegationTask.Status.In("pending", "running")).
				UpdateSimple(
					tx.DelegationTask.Status.Value(nextTaskStatus),
					tx.DelegationTask.UpdatedAt.Value(nowISO),
				)
		}
		return nil, nil
	})
}

func (s *Service) commitConfirmedPeerCancel(
	ctx context.Context,
	link *model.PeerLink,
	taskRow *model.DelegationTask,
	ack peerDelegateCancelAck,
	reason *string,
	nowISO string,
) (*DelegateCancelResult, error) {
	cleanReason := ports.CleanOptionalText(reason)
	ackStatus := strings.TrimSpace(ack.Status)
	if ackStatus == "" {
		ackStatus = string(swarm.SwarmTaskCancelled)
	}
	var (
		resolvedWaits   []ports.ResolvedEventWait
		didTransition   bool
		effectiveStatus swarm.TaskStatus
		finalTask       = taskRow
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		freshLink, flErr := tx.PeerLink.WithContext(ctx).
			Where(tx.PeerLink.ID.Eq(link.ID)).
			First()
		if flErr != nil {
			return nil, flErr
		}
		freshTask, ftErr := tx.DelegationTask.WithContext(ctx).
			Where(tx.DelegationTask.ID.Eq(taskRow.ID)).
			First()
		if ftErr != nil {
			return nil, ftErr
		}
		finalTask = freshTask

		// Terminal-state monotonicity guard: if local link or shadow task has
		// ALREADY settled (e.g., remote completed event arrived before the
		// late stop_owed cancel ACK), only clear stop_owed=0 and preserve the
		// existing terminal status and ResultJSON verbatim.
		if isTerminalPeerState(freshLink.State) || isTerminalPeerState(freshTask.Status) {
			effectiveStatus = swarm.TaskStatus(freshTask.Status)
			if !isTerminalPeerState(freshTask.Status) {
				effectiveStatus = swarm.TaskStatus(freshLink.State)
			}
			_, _ = tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(freshLink.ID)).UpdateSimple(
				tx.PeerLink.StopOwed.Value(0),
				tx.PeerLink.Freshness.Value(freshnessLive),
				tx.PeerLink.ReconnectDeadlineAt.Null(),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			)
			return nil, nil
		}

		// Local task is still non-terminal: align strictly to the remote peer's
		// authoritative terminal status (never overwrite a remote completed or
		// failed outcome with "cancelled").
		targetStatus := swarm.SwarmTaskCancelled
		resJSON := mustMarshalJSONString(map[string]any{"cancelled": true, "reason": cleanReason})
		if isTerminalPeerState(ackStatus) && ackStatus != string(swarm.SwarmTaskCancelled) {
			targetStatus = swarm.TaskStatus(ackStatus)
			if len(ack.Result) > 0 && string(ack.Result) != "null" {
				resJSON = string(ack.Result)
			} else {
				resJSON = ""
			}
		}

		if resJSON != "" {
			if _, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(freshLink.ID)).UpdateSimple(
				tx.PeerLink.State.Value(string(targetStatus)),
				tx.PeerLink.StopOwed.Value(0),
				tx.PeerLink.Freshness.Value(freshnessLive),
				tx.PeerLink.ReconnectDeadlineAt.Null(),
				tx.PeerLink.ResultJSON.Value(resJSON),
				tx.PeerLink.LastSyncedAt.Value(nowISO),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			); uErr != nil {
				return nil, uErr
			}
		} else {
			if _, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(freshLink.ID)).UpdateSimple(
				tx.PeerLink.State.Value(string(targetStatus)),
				tx.PeerLink.StopOwed.Value(0),
				tx.PeerLink.Freshness.Value(freshnessLive),
				tx.PeerLink.ReconnectDeadlineAt.Null(),
				tx.PeerLink.LastSyncedAt.Value(nowISO),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			); uErr != nil {
				return nil, uErr
			}
		}

		nextRev := freshTask.Revision + 1
		if resJSON != "" {
			if _, uErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(freshTask.ID)).UpdateSimple(
				tx.DelegationTask.Status.Value(string(targetStatus)),
				tx.DelegationTask.ResultJSON.Value(resJSON),
				tx.DelegationTask.Revision.Value(nextRev),
				tx.DelegationTask.UpdatedAt.Value(nowISO),
			); uErr != nil {
				return nil, uErr
			}
			freshTask.ResultJSON = &resJSON
		} else {
			if _, uErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(freshTask.ID)).UpdateSimple(
				tx.DelegationTask.Status.Value(string(targetStatus)),
				tx.DelegationTask.Revision.Value(nextRev),
				tx.DelegationTask.UpdatedAt.Value(nowISO),
			); uErr != nil {
				return nil, uErr
			}
		}
		freshTask.Status = string(targetStatus)
		freshTask.Revision = nextRev
		freshTask.UpdatedAt = nowISO
		finalTask = freshTask
		effectiveStatus = targetStatus
		didTransition = true

		matchRefs := []string{freshTask.ID, freshLink.ID}
		if freshTask.ActiveDispatchID != nil && *freshTask.ActiveDispatchID != "" {
			_, _ = tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(*freshTask.ActiveDispatchID)).UpdateSimple(
				tx.DelegationDispatch.Status.Value(string(targetStatus)),
				tx.DelegationDispatch.EndedAt.Value(nowISO),
			)
			matchRefs = append(matchRefs, *freshTask.ActiveDispatchID)
		}
		var events []dal.OutboxEvent
		if s.cfg.EventWaits != nil {
			rw, ewEvs, _ := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", matchRefs, nowISO)
			resolvedWaits = rw
			events = append(events, ewEvs...)
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	if didTransition {
		if s.cfg.Swarm != nil {
			s.cfg.Swarm.NotifyExternalTaskState(ctx, finalTask, derefStr(finalTask.ActiveDispatchID), link.RemoteBotRef, effectiveStatus, finalTask.ResultJSON)
		}
		if len(resolvedWaits) > 0 && s.cfg.EventWaits != nil {
			s.cfg.EventWaits.DispatchResolvedWakes(ctx, resolvedWaits, fmt.Sprintf("Cross-peer delegation %q settled as %s.", finalTask.Title, effectiveStatus))
		}
	}

	tv, _ := s.hydrateShadowTask(ctx, finalTask)
	dispRow := s.loadActiveDispatch(ctx, finalTask)
	var dvPtr *swarm.DispatchView
	if dispRow != nil {
		dv := makeShadowDispatchView(dispRow, finalTask.Status)
		dvPtr = &dv
	}
	return &DelegateCancelResult{
		TaskID:       finalTask.ID,
		DispatchID:   finalTask.ActiveDispatchID,
		Status:       effectiveStatus,
		RunCancelled: ack.RunCancelled && effectiveStatus == swarm.SwarmTaskCancelled,
		Reason:       cleanReason,
		Task:         tv,
		Dispatch:     dvPtr,
		StopOwed:     false,
		PeerLinkID:   link.ID,
		Freshness:    freshnessLive,
	}, nil
}

type outboundDelegateCaller struct {
	isAgent         bool
	callerBotID     string
	callerSessionID string
	expectedSwarmID *string
}

func verifyOutboundDelegateOwner(taskRow *model.DelegationTask, caller outboundDelegateCaller) error {
	if !caller.isAgent {
		return nil
	}
	if caller.expectedSwarmID != nil && strings.TrimSpace(*caller.expectedSwarmID) != "" &&
		strings.TrimSpace(*caller.expectedSwarmID) != taskRow.SwarmID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Federated delegation task %q belongs to a different swarm.", taskRow.ID),
		)
	}
	cleanBot := strings.TrimSpace(caller.callerBotID)
	cleanSID := strings.TrimSpace(caller.callerSessionID)
	if cleanBot == "" && cleanSID == "" {
		return errno.AuthForbidden.WithMessage("Agent run caller identity is required to access federated delegations.")
	}
	if taskRow.OriginBotID != nil && strings.TrimSpace(*taskRow.OriginBotID) != "" &&
		cleanBot != "" && strings.TrimSpace(*taskRow.OriginBotID) != cleanBot {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Federated delegation task %q belongs to another Bot.", taskRow.ID),
		)
	}
	if strings.TrimSpace(taskRow.CoordinatorSessionID) != "" &&
		cleanSID != "" && strings.TrimSpace(taskRow.CoordinatorSessionID) != cleanSID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Federated delegation task %q belongs to another session.", taskRow.ID),
		)
	}
	if (cleanSID == "" || strings.TrimSpace(taskRow.CoordinatorSessionID) == "") &&
		(cleanBot == "" || taskRow.OriginBotID == nil || strings.TrimSpace(*taskRow.OriginBotID) == "") {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Caller is not authorized to access federated delegation task %q.", taskRow.ID),
		)
	}
	return nil
}

func (s *Service) loadOutboundDelegateLink(
	ctx context.Context,
	taskID, explicitPeer string,
	caller outboundDelegateCaller,
) (*model.PeerLink, *model.PairedServer, *model.DelegationTask, error) {
	cleanTaskID := strings.TrimSpace(taskID)
	if cleanTaskID == "" {
		return nil, nil, nil, errno.ValidationError.WithMessage("task_id is required.")
	}
	pl := s.db.ReaderQuery.PeerLink
	link, err := pl.WithContext(ctx).
		Where(pl.Direction.Eq("outbound"), pl.Kind.Eq("delegate"), pl.LocalRefID.Eq(cleanTaskID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Federated delegation task %q was not found.", cleanTaskID))
		}
		return nil, nil, nil, err
	}
	taskRow, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationTask.ID.Eq(cleanTaskID)).First()
	if err != nil {
		return nil, nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Delegation task %q was not found.", cleanTaskID))
	}
	if err := verifyOutboundDelegateOwner(taskRow, caller); err != nil {
		return nil, nil, nil, err
	}
	peerSelector := link.PeerID
	if strings.TrimSpace(explicitPeer) != "" {
		peerSelector = strings.TrimSpace(explicitPeer)
	}
	peerRow, err := s.ResolvePeer(ctx, peerSelector, false)
	if err != nil {
		return nil, nil, nil, err
	}
	if peerRow.ID != link.PeerID {
		return nil, nil, nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Task %q belongs to peer %q, not %q.", cleanTaskID, link.PeerID, peerRow.Name),
		)
	}
	return link, peerRow, taskRow, nil
}

func (s *Service) registerAskWaiter(linkID string, ch chan *peerMailReplyWire) {
	s.askWaitMu.Lock()
	s.askWaiters[linkID] = ch
	s.askWaitMu.Unlock()
}

func (s *Service) unregisterAskWaiter(linkID string, ch chan *peerMailReplyWire) {
	s.askWaitMu.Lock()
	if cur, ok := s.askWaiters[linkID]; ok && cur == ch {
		delete(s.askWaiters, linkID)
	}
	s.askWaitMu.Unlock()
}

func (s *Service) wakeAskWaiter(linkID string, rep *peerMailReplyWire) bool {
	s.askWaitMu.Lock()
	ch, ok := s.askWaiters[linkID]
	if ok {
		delete(s.askWaiters, linkID)
	}
	s.askWaitMu.Unlock()
	if !ok || ch == nil {
		return false
	}
	select {
	case ch <- rep:
		return true
	default:
		return false
	}
}

func (s *Service) lookupLocalBotName(ctx context.Context, botID string) string {
	cleanID := strings.TrimSpace(botID)
	if cleanID == "" {
		return "bot"
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.Eq(cleanID)).
		First()
	if err == nil && row != nil && strings.TrimSpace(row.Name) != "" {
		return strings.TrimSpace(row.Name)
	}
	return cleanID
}

func (s *Service) formatMsgView(row *model.BotMessage) mailbox.BotMessageView {
	if s.cfg.Mailbox != nil {
		return s.cfg.Mailbox.FormatMessageView(row)
	}
	return mailbox.BotMessageView{
		ID:            row.ID,
		FromSessionID: row.FromSessionID,
		FromBotID:     row.FromBotID,
		ToSessionID:   row.ToSessionID,
		ToBotID:       row.ToBotID,
		Kind:          mailbox.BotMessageKind(row.Kind),
		Payload:       json.RawMessage(row.PayloadJSON),
		Status:        mailbox.BotMessageStatus(row.Status),
		CreatedAt:     row.CreatedAt,
	}
}

func (s *Service) hydrateShadowTask(ctx context.Context, row *model.DelegationTask) (swarm.TaskView, error) {
	if s.cfg.Swarm != nil {
		return s.cfg.Swarm.HydrateSingleTask(ctx, row)
	}
	return swarm.TaskView{
		ID:                   row.ID,
		SwarmID:              row.SwarmID,
		CoordinatorSessionID: row.CoordinatorSessionID,
		Title:                row.Title,
		Status:               swarm.TaskStatus(row.Status),
		ActiveDispatchID:     row.ActiveDispatchID,
		Revision:             row.Revision,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
	}, nil
}

func (s *Service) loadActiveDispatch(ctx context.Context, taskRow *model.DelegationTask) *model.DelegationDispatch {
	if taskRow == nil || taskRow.ActiveDispatchID == nil || *taskRow.ActiveDispatchID == "" {
		return nil
	}
	d, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(*taskRow.ActiveDispatchID)).
		First()
	if err != nil {
		return nil
	}
	return d
}

func makeShadowDispatchView(d *model.DelegationDispatch, taskStatus string) swarm.DispatchView {
	if d == nil {
		return swarm.DispatchView{}
	}
	st := swarm.DispatchStatus(d.Status)
	if taskStatus == string(swarm.SwarmTaskPending) && d.RunID == nil {
		st = swarm.SwarmDispatchPending
	}
	return swarm.DispatchView{
		ID:          d.ID,
		TaskID:      d.TaskID,
		RunID:       d.RunID,
		SessionID:   d.SessionID,
		BotID:       d.BotID,
		Attempt:     d.Attempt,
		Status:      st,
		Traceparent: d.Traceparent,
		Tracestate:  d.Tracestate,
		StartedAt:   d.StartedAt,
		EndedAt:     d.EndedAt,
	}
}

func optionalStrPtr(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
