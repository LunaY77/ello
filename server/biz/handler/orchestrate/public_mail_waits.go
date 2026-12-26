package orchestrate

import (
	"context"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func resolvePublicAgentScope(ctx context.Context, c *app.RequestContext) (*orchports.CallerScope, bool) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" || strings.TrimSpace(scope.SessionID) == "" {
		return nil, true
	}
	return &orchports.CallerScope{
		RunID:      scope.RunID,
		SessionID:  scope.SessionID,
		BotID:      scope.BotID,
		ProjectID:  scope.ProjectID,
		SwarmID:    scope.SwarmID,
		DispatchID: scope.DispatchID,
	}, true
}

// resolvePublicCollabCaller binds caller identity for unified /v1/mail/*,
// /v1/delegate/*, and /v1/waits* endpoints. RoleAgentRun callers are strictly
// locked to their verified AgentScope and any forged bot/session identity
// triggers 403; control-plane operators supply explicit bot/session parameters.
func resolvePublicCollabCaller(
	ctx context.Context,
	c *app.RequestContext,
	explicitBotID, explicitSessionID *string,
	requireBot, requireSession bool,
) (*orchports.CallerScope, bool, error) {
	if scope, isAgent := resolvePublicAgentScope(ctx, c); isAgent {
		if scope == nil {
			return nil, true, errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
		}
		if explicitBotID != nil && strings.TrimSpace(*explicitBotID) != "" && strings.TrimSpace(*explicitBotID) != scope.BotID {
			return nil, true, errno.SwarmScopeForbidden.WithMessage("Cannot impersonate another bot_id from an agent run scope.")
		}
		if explicitSessionID != nil && strings.TrimSpace(*explicitSessionID) != "" && strings.TrimSpace(*explicitSessionID) != scope.SessionID {
			return nil, true, errno.SwarmScopeForbidden.WithMessage("Cannot impersonate another session_id from an agent run scope.")
		}
		return scope, true, nil
	}
	botID := derefTrimmed(explicitBotID)
	sessionID := derefTrimmed(explicitSessionID)
	if requireBot && botID == "" {
		return nil, false, errno.ValidationError.WithMessage("from_bot_id (or bot_id) is required for operator requests.")
	}
	if requireSession && sessionID == "" {
		return nil, false, errno.ValidationError.WithMessage("from_session_id (or session_id) is required for operator requests.")
	}
	return &orchports.CallerScope{
		BotID:     botID,
		SessionID: sessionID,
	}, false, nil
}

// SendBotMail handles POST /v1/mail/send.
func (h *Handler) SendBotMail(ctx context.Context, c *app.RequestContext) {
	if h.mailbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Mailbox service is not configured."))
		return
	}
	var req orchmodel.SendBotMailRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "to", "body", "kind", "payload", "wake_target", "new_session"); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetTo()) == "" && req.SessionId == nil {
		pack.Error(c, errno.ValidationError.WithMessage("to or session_id is required."))
		return
	}
	scope, isAgent, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		pack.Error(c, err)
		return
	}
	wakeTarget := true
	if req.WakeTarget != nil {
		wakeTarget = *req.WakeTarget
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	var callerRunPtr *string
	if isAgent && strings.TrimSpace(scope.RunID) != "" {
		r := scope.RunID
		callerRunPtr = &r
	}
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
		CallerRunID:   callerRunPtr,
		Traceparent:   tp,
		Tracestate:    ts,
		WakeTarget:    wakeTarget,
	})
	if err != nil {
		pack.Error(c, err)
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

// AskBotMail handles POST /v1/mail/ask.
func (h *Handler) AskBotMail(ctx context.Context, c *app.RequestContext) {
	if h.mailbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Mailbox service is not configured."))
		return
	}
	var req orchmodel.AskBotMailRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "to", "question", "payload", "wait", "new_session"); err != nil {
		pack.Error(c, err)
		return
	}
	if (strings.TrimSpace(req.GetTo()) == "" && req.SessionId == nil) || strings.TrimSpace(req.GetQuestion()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("to (or session_id) and question are required."))
		return
	}
	scope, isAgent, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var timeout time.Duration
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600 {
			pack.Error(c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		pack.Error(c, err)
		return
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	var callerRunPtr *string
	if isAgent && strings.TrimSpace(scope.RunID) != "" {
		r := scope.RunID
		callerRunPtr = &r
	}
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
		CallerRunID:   callerRunPtr,
		Traceparent:   tp,
		Tracestate:    ts,
	})
	if err != nil {
		pack.Error(c, err)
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

// ListBotMailInbox handles POST /v1/mail/inbox.
func (h *Handler) ListBotMailInbox(ctx context.Context, c *app.RequestContext) {
	if h.mailbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Mailbox service is not configured."))
		return
	}
	var req orchmodel.ListBotMailInboxRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "mark_consumed", "include_queued", "limit"); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.BotId, req.SessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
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
		pack.Error(c, err)
		return
	}
	unreadCnt, _ := h.mailbox.CountUnreadMail(ctx, scope.SessionID, scope.BotID)
	pack.OK(c, InternalMailInboxResponse{
		OK:              true,
		Items:           items,
		MailUnreadCount: unreadCnt,
	})
}

// ReplyBotMail handles POST /v1/mail/reply.
func (h *Handler) ReplyBotMail(ctx context.Context, c *app.RequestContext) {
	if h.mailbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Mailbox service is not configured."))
		return
	}
	var req orchmodel.ReplyBotMailRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "reply_to_msg_id", "body", "payload"); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetReplyToMsgId()) == "" || strings.TrimSpace(req.GetBody()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("reply_to_msg_id and body are required."))
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	payloadRaw, err := structToRawJSON(req.GetPayload())
	if err != nil {
		pack.Error(c, err)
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
		pack.Error(c, err)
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

// CreateEventWait handles POST /v1/waits.
func (h *Handler) CreateEventWait(ctx context.Context, c *app.RequestContext) {
	if h.eventWaits == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Event wait service is not configured."))
		return
	}
	var req orchmodel.CreateEventWaitRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.BotId, req.SessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var (
		timeout  time.Duration
		deadline *time.Time
	)
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 7*86400 {
			pack.Error(c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 604800."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	if req.DeadlineAt != nil && strings.TrimSpace(*req.DeadlineAt) != "" {
		raw := strings.TrimSpace(*req.DeadlineAt)
		parsed, pErr := time.Parse(time.RFC3339Nano, raw)
		if pErr != nil {
			parsed, pErr = time.Parse(time.RFC3339, raw)
		}
		if pErr != nil {
			pack.Error(c, errno.ValidationError.WithMessage("deadline_at must be a valid ISO-8601 timestamp."))
			return
		}
		utc := parsed.UTC()
		deadline = &utc
	}
	view, err := h.eventWaits.Create(ctx, eventwait.CreateInput{
		TargetBotID:     scope.BotID,
		TargetSessionID: scope.SessionID,
		WorkItemID:      req.WorkItemId,
		WaitKind:        eventwait.WaitKind(strings.TrimSpace(req.GetWaitKind())),
		MatchRefID:      strings.TrimSpace(req.GetMatchRefId()),
		Timeout:         timeout,
		DeadlineAt:      deadline,
		PromptNote:      strings.TrimSpace(req.GetPromptNote()),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, InternalEventWaitResponse{OK: true, Wait: *view})
}

// ListEventWaits handles GET /v1/waits.
func (h *Handler) ListEventWaits(ctx context.Context, c *app.RequestContext) {
	if h.eventWaits == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Event wait service is not configured."))
		return
	}
	var req orchmodel.ListEventWaitsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scope, isAgent, err := resolvePublicCollabCaller(ctx, c, req.BotId, nil, false, false)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var kindPtr *eventwait.WaitKind
	if req.WaitKind != nil && strings.TrimSpace(*req.WaitKind) != "" {
		k := eventwait.WaitKind(strings.TrimSpace(*req.WaitKind))
		kindPtr = &k
	}
	var statePtr *eventwait.WaitState
	if req.State != nil && strings.TrimSpace(*req.State) != "" {
		st := eventwait.WaitState(strings.TrimSpace(*req.State))
		statePtr = &st
	}
	var botFilter *string
	if isAgent || strings.TrimSpace(scope.BotID) != "" {
		b := scope.BotID
		botFilter = &b
	}
	items, err := h.eventWaits.List(ctx, eventwait.ListInput{
		TargetBotID: botFilter,
		WorkItemID:  req.WorkItemId,
		WaitKind:    kindPtr,
		MatchRefID:  req.MatchRefId,
		State:       statePtr,
		Limit:       limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, InternalEventWaitListResponse{OK: true, Items: items})
}

// CancelEventWait handles POST /v1/waits/:wait_id/cancel.
func (h *Handler) CancelEventWait(ctx context.Context, c *app.RequestContext) {
	if h.eventWaits == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Event wait service is not configured."))
		return
	}
	var req orchmodel.CancelEventWaitRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	callerBotID := ""
	if scope, isAgent := resolvePublicAgentScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		callerBotID = scope.BotID
	}
	view, err := h.eventWaits.Cancel(ctx, req.GetWaitId(), callerBotID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, InternalEventWaitResponse{OK: true, Wait: *view})
}
