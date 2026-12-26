package orchestrate

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalMailSend handles POST /internal/v1/mail/send.
func (h *Handler) InternalMailSend(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMailSendRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "to", "body", "kind", "payload", "wake_target", "new_session"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTo()) == "" && req.SessionId == nil {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("to or session_id is required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	wakeTarget := true
	if req.WakeTarget != nil {
		wakeTarget = *req.WakeTarget
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	runID := scope.RunID
	res, err := h.mailbox.Send(ctx, mailbox.MailSendInput{
		FromBotID:     scope.BotID,
		FromSessionID: scope.SessionID,
		To:            req.GetTo(),
		ItemID:        req.ItemId,
		SessionID:     req.SessionId,
		NewSession:    req.GetNewSession(),
		Kind:          mailbox.BotMessageKind(strings.TrimSpace(req.GetKind())),
		Body:          req.GetBody(),
		Payload:       payloadRaw,
		SwarmID:       optionalStringPtr(scopedSwarm),
		ThreadID:      req.ThreadId,
		DispatchID:    scope.DispatchID,
		WorktreeID:    req.WorktreeId,
		CallerRunID:   &runID,
		Traceparent:   tp,
		Tracestate:    ts,
		WakeTarget:    wakeTarget,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var msgPtr *mailbox.BotMessageView
	if strings.TrimSpace(res.Message.ID) != "" {
		mCopy := res.Message
		msgPtr = &mCopy
	}
	pack.OK(c, InternalMailSendResponse{
		OK:                  true,
		Message:             msgPtr,
		Recorded:            res.Recorded,
		Delivered:           res.Delivered,
		WorkItemID:          res.WorkItemID,
		CommentID:           res.CommentID,
		UsageHint:           res.UsageHint,
		WokeSessionID:       res.WokeSessionID,
		WokeRunID:           res.WokeRunID,
		DeliveryDisposition: res.DeliveryDisposition,
		SwarmCreated:        res.SwarmCreated,
		CreatedSession:      res.CreatedSession,
		ResolvedToSessionID: res.ResolvedToSessionID,
		RoutingNote:         res.RoutingNote,
	})
}

// InternalMailAsk handles POST /internal/v1/mail/ask.
func (h *Handler) InternalMailAsk(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMailAskRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "to", "question", "payload", "wait", "new_session"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if (strings.TrimSpace(req.GetTo()) == "" && req.SessionId == nil) || strings.TrimSpace(req.GetQuestion()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("to (or session_id) and question are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var timeout time.Duration
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600 {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	runID := scope.RunID
	res, err := h.mailbox.Ask(ctx, mailbox.MailAskInput{
		FromBotID:     scope.BotID,
		FromSessionID: scope.SessionID,
		To:            req.GetTo(),
		ItemID:        req.ItemId,
		SessionID:     req.SessionId,
		NewSession:    req.GetNewSession(),
		Question:      req.GetQuestion(),
		Payload:       payloadRaw,
		SwarmID:       optionalStringPtr(scopedSwarm),
		ThreadID:      req.ThreadId,
		DispatchID:    scope.DispatchID,
		WorktreeID:    req.WorktreeId,
		Wait:          req.GetWait(),
		Timeout:       timeout,
		CallerRunID:   &runID,
		Traceparent:   tp,
		Tracestate:    ts,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalMailAskResponse{
		OK:                         true,
		Status:                     res.Status,
		WakeMode:                   res.WakeMode,
		UsageHint:                  res.UsageHint,
		Message:                    res.Message,
		Reply:                      res.Reply,
		TargetState:                res.TargetState,
		TargetActiveRunID:          res.TargetActiveRunID,
		TargetRunStatus:            res.TargetRunStatus,
		TargetLastSummary:          res.TargetLastSummary,
		TargetPendingApprovalCount: res.TargetPendingApprovalCount,
		TargetPendingApprovals:     res.TargetPendingApprovals,
		TargetLastActivityAt:       res.TargetLastActivityAt,
	})
}

// InternalMailInbox handles POST /internal/v1/mail/inbox.
func (h *Handler) InternalMailInbox(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMailInboxRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "mark_consumed", "include_queued", "limit"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	items, err := h.mailbox.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:     scope.SessionID,
		BotID:         scope.BotID,
		SwarmID:       optionalStringPtr(scopedSwarm),
		MarkConsumed:  req.GetMarkConsumed(),
		IncludeQueued: req.IncludeQueued,
		Limit:         limit,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	unreadCnt, _ := h.mailbox.CountUnreadMail(ctx, scope.SessionID, scope.BotID)
	pack.OK(c, InternalMailInboxResponse{
		OK:              true,
		Items:           items,
		MailUnreadCount: unreadCnt,
	})
}

// InternalMailReply handles POST /internal/v1/mail/reply.
func (h *Handler) InternalMailReply(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMailReplyRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "reply_to_msg_id", "body", "payload"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetReplyToMsgId()) == "" || strings.TrimSpace(req.GetBody()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("reply_to_msg_id and body are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	res, err := h.mailbox.Reply(ctx, mailbox.MailReplyInput{
		FromBotID:       scope.BotID,
		FromSessionID:   scope.SessionID,
		ReplyToMsgID:    req.GetReplyToMsgId(),
		Body:            req.GetBody(),
		Payload:         payloadRaw,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
		DispatchID:      scope.DispatchID,
		Traceparent:     tp,
		Tracestate:      ts,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalMailReplyResponse{
		OK:                  true,
		Message:             res.Message,
		WokeSessionID:       res.WokeSessionID,
		WokeRunID:           res.WokeRunID,
		DeliveryDisposition: res.DeliveryDisposition,
	})
}
