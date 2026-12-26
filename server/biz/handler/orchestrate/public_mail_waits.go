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

// callerPublicAgentScope returns (scope, true, nil) when authenticated as
// RoleAgentRun, (nil, false, nil) for operator callers, or (nil, true, 403)
// if a RoleAgentRun principal lacks a valid bound scope.
func callerPublicAgentScope(ctx context.Context, c *app.RequestContext) (*orchports.CallerScope, bool, error) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false, nil
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" || strings.TrimSpace(scope.SessionID) == "" {
		return nil, true, errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
	}
	return orchScopeFromAgentScope(scope), true, nil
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
	scope, isAgent, err := callerPublicAgentScope(ctx, c)
	if err != nil {
		return nil, true, err
	}
	if isAgent {
		if reqBot := derefTrimmed(explicitBotID); reqBot != "" && reqBot != scope.BotID {
			return nil, true, errno.SwarmScopeForbidden.WithMessage("Cannot impersonate another bot_id from an agent run scope.")
		}
		if reqSess := derefTrimmed(explicitSessionID); reqSess != "" && reqSess != scope.SessionID {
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
	return &orchports.CallerScope{BotID: botID, SessionID: sessionID}, false, nil
}

// resolvePublicCollabRequest combines caller identity binding, swarm scope
// enforcement, and optional agent caller run-ID extraction in one step.
func resolvePublicCollabRequest(
	ctx context.Context,
	c *app.RequestContext,
	explicitBotID, explicitSessionID, reqSwarmID *string,
	requireBot, requireSession bool,
) (scope *orchports.CallerScope, scopedSwarm, callerRunID *string, err error) {
	scope, isAgent, err := resolvePublicCollabCaller(ctx, c, explicitBotID, explicitSessionID, requireBot, requireSession)
	if err != nil {
		return nil, nil, nil, err
	}
	swarmID, err := resolveScopedSwarmID(scope, reqSwarmID)
	if err != nil {
		return nil, nil, nil, err
	}
	if isAgent {
		callerRunID = optionalStringPtr(strings.TrimSpace(scope.RunID))
	}
	return scope, optionalStringPtr(swarmID), callerRunID, nil
}

// SendBotMail handles POST /v1/mail/send.
func (h *Handler) SendBotMail(ctx context.Context, c *app.RequestContext) {
	if err := h.requireMailbox(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.SendBotMailRequest, fields pack.FieldSet) (InternalMailSendResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError, "to", "body", "kind", "payload", "wake_target", "new_session"); err != nil {
			return InternalMailSendResponse{}, err
		}
		if strings.TrimSpace(req.GetTo()) == "" && req.SessionId == nil {
			return InternalMailSendResponse{}, errno.ValidationError.WithMessage("to or session_id is required.")
		}
		scope, scopedSwarm, callerRunPtr, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalMailSendResponse{}, err
		}
		payloadRaw, err := structToRawJSON(req.GetPayload())
		if err != nil {
			return InternalMailSendResponse{}, err
		}
		tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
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
			SwarmID:       scopedSwarm,
			ThreadID:      req.ThreadId,
			DispatchID:    scope.DispatchID,
			WorktreeID:    req.WorktreeId,
			CallerRunID:   callerRunPtr,
			Traceparent:   tp,
			Tracestate:    ts,
			WakeTarget:    boolOrDefault(req.WakeTarget, true),
		})
		if err != nil {
			return InternalMailSendResponse{}, err
		}
		var msgPtr *mailbox.BotMessageView
		if strings.TrimSpace(res.Message.ID) != "" {
			mCopy := res.Message
			msgPtr = &mCopy
		}
		return InternalMailSendResponse{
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
		}, nil
	})
}

// AskBotMail handles POST /v1/mail/ask.
func (h *Handler) AskBotMail(ctx context.Context, c *app.RequestContext) {
	if err := h.requireMailbox(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.AskBotMailRequest, fields pack.FieldSet) (InternalMailAskResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError, "to", "payload", "wait", "new_session"); err != nil {
			return InternalMailAskResponse{}, err
		}
		if strings.TrimSpace(req.GetTo()) == "" && req.SessionId == nil {
			return InternalMailAskResponse{}, errno.ValidationError.WithMessage("to (or session_id) and question are required.")
		}
		scope, scopedSwarm, callerRunPtr, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalMailAskResponse{}, err
		}
		payloadRaw, err := structToRawJSON(req.GetPayload())
		if err != nil {
			return InternalMailAskResponse{}, err
		}
		tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
		res, err := h.mailbox.Ask(ctx, mailbox.MailAskInput{
			FromBotID:     scope.BotID,
			FromSessionID: scope.SessionID,
			To:            req.GetTo(),
			ItemID:        req.ItemId,
			SessionID:     req.SessionId,
			NewSession:    req.GetNewSession(),
			Question:      req.GetQuestion(),
			Payload:       payloadRaw,
			SwarmID:       scopedSwarm,
			ThreadID:      req.ThreadId,
			DispatchID:    scope.DispatchID,
			WorktreeID:    req.WorktreeId,
			Wait:          req.GetWait(),
			Timeout:       timeoutFromSeconds(req.TimeoutSeconds),
			CallerRunID:   callerRunPtr,
			Traceparent:   tp,
			Tracestate:    ts,
		})
		if err != nil {
			return InternalMailAskResponse{}, err
		}
		return InternalMailAskResponse{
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
		}, nil
	})
}

// ListBotMailInbox handles POST /v1/mail/inbox.
func (h *Handler) ListBotMailInbox(ctx context.Context, c *app.RequestContext) {
	if err := h.requireMailbox(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ListBotMailInboxRequest, fields pack.FieldSet) (InternalMailInboxResponse, error) {
		if err := rejectLiteralNullBody(c); err != nil {
			return InternalMailInboxResponse{}, err
		}
		if err := rejectNullFields(fields, errno.ValidationError, "mark_consumed", "include_queued", "limit"); err != nil {
			return InternalMailInboxResponse{}, err
		}
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, req.BotId, req.SessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalMailInboxResponse{}, err
		}
		items, err := h.mailbox.Inbox(ctx, mailbox.MailInboxInput{
			SessionID:     scope.SessionID,
			BotID:         scope.BotID,
			SwarmID:       scopedSwarm,
			MarkConsumed:  req.GetMarkConsumed(),
			IncludeQueued: req.IncludeQueued,
			Limit:         intOrDefault(req.Limit, 50),
		})
		if err != nil {
			return InternalMailInboxResponse{}, err
		}
		unreadCnt, _ := h.mailbox.CountUnreadMail(ctx, scope.SessionID, scope.BotID)
		return InternalMailInboxResponse{
			OK:              true,
			Items:           items,
			MailUnreadCount: unreadCnt,
		}, nil
	})
}

// ReplyBotMail handles POST /v1/mail/reply.
func (h *Handler) ReplyBotMail(ctx context.Context, c *app.RequestContext) {
	if err := h.requireMailbox(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ReplyBotMailRequest, fields pack.FieldSet) (InternalMailReplyResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError, "payload"); err != nil {
			return InternalMailReplyResponse{}, err
		}
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalMailReplyResponse{}, err
		}
		payloadRaw, err := structToRawJSON(req.GetPayload())
		if err != nil {
			return InternalMailReplyResponse{}, err
		}
		tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
		res, err := h.mailbox.Reply(ctx, mailbox.MailReplyInput{
			FromBotID:       scope.BotID,
			FromSessionID:   scope.SessionID,
			ReplyToMsgID:    req.GetReplyToMsgId(),
			Body:            req.GetBody(),
			Payload:         payloadRaw,
			ExpectedSwarmID: scopedSwarm,
			DispatchID:      scope.DispatchID,
			Traceparent:     tp,
			Tracestate:      ts,
		})
		if err != nil {
			return InternalMailReplyResponse{}, err
		}
		return InternalMailReplyResponse{
			OK:                  true,
			Message:             res.Message,
			WokeSessionID:       res.WokeSessionID,
			WokeRunID:           res.WokeRunID,
			DeliveryDisposition: res.DeliveryDisposition,
		}, nil
	})
}

// CreateEventWait handles POST /v1/waits, propagating W3C traceparent/tracestate
// headers so deferred event wakeups preserve cross-Bot OTel parent-child spans.
func (h *Handler) CreateEventWait(ctx context.Context, c *app.RequestContext) {
	if err := h.requireEventWaits(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.CreateEventWaitRequest) (InternalEventWaitResponse, error) {
		scope, _, err := resolvePublicCollabCaller(ctx, c, req.BotId, req.SessionId, true, true)
		if err != nil {
			return InternalEventWaitResponse{}, err
		}
		if req.TimeoutSeconds != nil && (*req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 7*86400) {
			return InternalEventWaitResponse{}, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 604800.")
		}
		var deadline *time.Time
		if parsed, ok, err := parseOptionalRFC3339(req.DeadlineAt); err != nil {
			return InternalEventWaitResponse{}, err
		} else if ok {
			deadline = &parsed
		}
		tp, ts := extractTraceHeaders(c, nil, nil)
		view, err := h.eventWaits.Create(ctx, eventwait.CreateInput{
			TargetBotID:     scope.BotID,
			TargetSessionID: scope.SessionID,
			WorkItemID:      req.WorkItemId,
			WaitKind:        eventwait.WaitKind(strings.TrimSpace(req.GetWaitKind())),
			MatchRefID:      strings.TrimSpace(req.GetMatchRefId()),
			Timeout:         timeoutFromSeconds(req.TimeoutSeconds),
			DeadlineAt:      deadline,
			PromptNote:      strings.TrimSpace(req.GetPromptNote()),
			Traceparent:     derefTrimmed(tp),
			Tracestate:      derefTrimmed(ts),
		})
		if err != nil {
			return InternalEventWaitResponse{}, err
		}
		return InternalEventWaitResponse{OK: true, Wait: *view}, nil
	})
}

func parseOptionalRFC3339(raw *string) (time.Time, bool, error) {
	trimmed := derefTrimmed(raw)
	if trimmed == "" {
		return time.Time{}, false, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, trimmed)
	}
	if err != nil {
		return time.Time{}, false, errno.ValidationError.WithMessage("deadline_at must be a valid ISO-8601 timestamp.")
	}
	return parsed.UTC(), true, nil
}

// ListEventWaits handles GET /v1/waits.
func (h *Handler) ListEventWaits(ctx context.Context, c *app.RequestContext) {
	if err := h.requireEventWaits(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.ListEventWaitsRequest) (InternalEventWaitListResponse, error) {
		scope, isAgent, err := resolvePublicCollabCaller(ctx, c, req.BotId, nil, false, false)
		if err != nil {
			return InternalEventWaitListResponse{}, err
		}
		var kindPtr *eventwait.WaitKind
		if k := strings.TrimSpace(req.GetWaitKind()); k != "" {
			val := eventwait.WaitKind(k)
			kindPtr = &val
		}
		var statePtr *eventwait.WaitState
		if s := strings.TrimSpace(req.GetState()); s != "" {
			val := eventwait.WaitState(s)
			statePtr = &val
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
			Limit:       intOrDefault(req.Limit, 50),
		})
		if err != nil {
			return InternalEventWaitListResponse{}, err
		}
		return InternalEventWaitListResponse{OK: true, Items: items}, nil
	})
}

// CancelEventWait handles POST /v1/waits/:wait_id/cancel.
func (h *Handler) CancelEventWait(ctx context.Context, c *app.RequestContext) {
	if err := h.requireEventWaits(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.CancelEventWaitRequest) (InternalEventWaitResponse, error) {
		scope, _, err := callerPublicAgentScope(ctx, c)
		if err != nil {
			return InternalEventWaitResponse{}, err
		}
		callerBotID := ""
		if scope != nil {
			callerBotID = scope.BotID
		}
		view, err := h.eventWaits.Cancel(ctx, req.GetWaitId(), callerBotID)
		if err != nil {
			return InternalEventWaitResponse{}, err
		}
		return InternalEventWaitResponse{OK: true, Wait: *view}, nil
	})
}
