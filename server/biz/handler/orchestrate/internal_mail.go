package orchestrate

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MailSend handles POST /internal/v1/mail/send.
func (h *Handler) MailSend(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req InternalMailSendRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "to", "body", "kind", "payload", "wake_target"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.To) == "" {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("to is required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	wakeTarget := true
	if req.WakeTarget != nil {
		wakeTarget = *req.WakeTarget
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	runID := scope.RunID
	res, err := h.mailbox.Send(ctx, svc.MailSendInput{
		FromBotID:     scope.BotID,
		FromSessionID: scope.SessionID,
		To:            req.To,
		Kind:          svc.BotMessageKind(strings.TrimSpace(req.Kind)),
		Body:          req.Body,
		Payload:       req.Payload,
		SwarmID:       optionalStringPtr(scopedSwarm),
		ThreadID:      req.ThreadID,
		DispatchID:    scope.DispatchID,
		WorktreeID:    req.WorktreeID,
		CallerRunID:   &runID,
		Traceparent:   tp,
		Tracestate:    ts,
		WakeTarget:    wakeTarget,
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, InternalMailSendResponse{
		OK:                  true,
		Message:             res.Message,
		WokeSessionID:       res.WokeSessionID,
		WokeRunID:           res.WokeRunID,
		DeliveryDisposition: res.DeliveryDisposition,
	})
}

// MailAsk handles POST /internal/v1/mail/ask.
func (h *Handler) MailAsk(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req InternalMailAskRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "to", "question", "payload", "wait"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.To) == "" || strings.TrimSpace(req.Question) == "" {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("to and question are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	var timeout time.Duration
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600 {
			writeInternalDomainError(c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	runID := scope.RunID
	res, err := h.mailbox.Ask(ctx, svc.MailAskInput{
		FromBotID:     scope.BotID,
		FromSessionID: scope.SessionID,
		To:            req.To,
		Question:      req.Question,
		Payload:       req.Payload,
		SwarmID:       optionalStringPtr(scopedSwarm),
		ThreadID:      req.ThreadID,
		DispatchID:    scope.DispatchID,
		WorktreeID:    req.WorktreeID,
		Wait:          req.Wait,
		Timeout:       timeout,
		CallerRunID:   &runID,
		Traceparent:   tp,
		Tracestate:    ts,
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, InternalMailAskResponse{
		OK:       true,
		Status:   res.Status,
		WakeMode: res.WakeMode,
		Message:  res.Message,
		Reply:    res.Reply,
	})
}

// MailInbox handles POST /internal/v1/mail/inbox.
func (h *Handler) MailInbox(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req InternalMailInboxRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "mark_consumed", "limit"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit, 50, 200)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	items, err := h.mailbox.Inbox(ctx, svc.MailInboxInput{
		SessionID:    scope.SessionID,
		BotID:        scope.BotID,
		SwarmID:      optionalStringPtr(scopedSwarm),
		MarkConsumed: req.MarkConsumed,
		Limit:        limit,
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, InternalMailInboxResponse{
		OK:    true,
		Items: items,
	})
}

// MailReply handles POST /internal/v1/mail/reply.
func (h *Handler) MailReply(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.mailbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MAILBOX_PORT_UNAVAILABLE", "Mailbox service port is not configured.", false, nil)
		return
	}
	var req InternalMailReplyRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "reply_to_msg_id", "body", "payload"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.ReplyToMsgID) == "" || strings.TrimSpace(req.Body) == "" {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("reply_to_msg_id and body are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	res, err := h.mailbox.Reply(ctx, svc.MailReplyInput{
		FromBotID:       scope.BotID,
		FromSessionID:   scope.SessionID,
		ReplyToMsgID:    req.ReplyToMsgID,
		Body:            req.Body,
		Payload:         req.Payload,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
		DispatchID:      scope.DispatchID,
		Traceparent:     tp,
		Tracestate:      ts,
	})
	if err != nil {
		writeInternalDomainError(c, err)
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
