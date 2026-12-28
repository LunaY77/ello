package mailbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/page"
)

// Option customizes optional dependencies on Service.
type Option func(*Service)

// WithMailboxScheduler attaches a RunSchedulerPort for waking recipients and
// observing target run termination.
func WithMailboxScheduler(sched ports.RunSchedulerPort) Option {
	return func(s *Service) { s.scheduler = sched }
}

// WithMailboxRedactor overrides the default SecretRedactor on Service.
func WithMailboxRedactor(r ports.SecretRedactor) Option {
	return func(s *Service) {
		if r != nil {
			s.redactor = r
		}
	}
}

// WithMailboxRouter shares an existing ScopedBotRouter with Delegate/Swarm.
func WithMailboxRouter(r *routing.ScopedBotRouter) Option {
	return func(s *Service) {
		if r != nil {
			s.router = r
		}
	}
}

// WithMailboxTimeouts overrides the default hot-wait timeout and thread hop cap.
func WithMailboxTimeouts(hotWait time.Duration, maxWaiters, maxHops int) Option {
	return func(s *Service) {
		if hotWait > 0 {
			s.hotWaitDefault = hotWait
		}
		if maxWaiters > 0 {
			s.maxPendingWaiters = maxWaiters
		}
		if maxHops > 0 {
			s.maxThreadHops = maxHops
		}
	}
}

// WithMailboxLogger attaches a structured logger to Service.
func WithMailboxLogger(l *slog.Logger) Option {
	return func(s *Service) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithMailboxCoalesceWindow overrides the short per-session batch coalescing
// window used before waking a target session via RunSchedulerPort.
func WithMailboxCoalesceWindow(d time.Duration) Option {
	return func(s *Service) {
		if d >= 0 {
			s.coalesceWindow = d
		}
	}
}

// WithMailboxActivityPublisher attaches an optional session.activity publisher.
func WithMailboxActivityPublisher(pub sessjournal.ActivityPublisher) Option {
	return func(s *Service) {
		s.activity = pub
	}
}

// WithMailboxWorkItemRecorder attaches the work item status recorder used when
// `--kind status --item <id>` redirects a status update into a WorkItem comment.
func WithMailboxWorkItemRecorder(rec ports.WorkItemStatusRecorder) Option {
	return func(s *Service) {
		s.workItemStatus = rec
	}
}

// WithMailboxEventWaits attaches the persistent event_waits resolver so
// mailbox replies atomically resolve matching `mail_reply` waits in SQLite.
func WithMailboxEventWaits(ew ports.EventWaitResolver) Option {
	return func(s *Service) {
		s.eventWaits = ew
	}
}

// PeerMailSyncHook atomically records reverse peer.mail.reply items in
// peer_outbox inside persistReplyAndConsumeOriginal's WriteTx when a local Bot
// replies to an inbound federated message.
type PeerMailSyncHook interface {
	NotifyReplyPersistedInTx(ctx context.Context, tx *query.Query, origMsg *model.BotMessage, replyMsg *model.BotMessage, nowISO string) (peerID string, err error)
	TriggerOutboxDrain(ctx context.Context, peerID string)
}

// Service implements pure point-to-point Bot-to-Bot messaging, physical
// non-wake status interception, race-free blocking Ask/Reply with early-exit on
// target run termination, pull-only Inbox preview, and event_waits integration.
type Service struct {
	db                *dal.DBPair
	router            *routing.ScopedBotRouter
	scheduler         ports.RunSchedulerPort
	redactor          ports.SecretRedactor
	workItemStatus    ports.WorkItemStatusRecorder
	eventWaits        ports.EventWaitResolver
	logger            *slog.Logger
	hotWaitDefault    time.Duration
	maxPendingWaiters int
	maxThreadHops     int
	coalesceWindow    time.Duration

	activityMu sync.RWMutex
	activity   sessjournal.ActivityPublisher

	peerSyncMu sync.RWMutex
	peerSync   PeerMailSyncHook

	waitMu      mailboxWaitState
	batchMu     sync.Mutex
	batchCycles map[string]*deliveryBatchCycle
}

// SetPeerSyncHook registers the cross-peer reverse mail reply hook.
func (s *Service) SetPeerSyncHook(hook PeerMailSyncHook) {
	if s == nil {
		return
	}
	s.peerSyncMu.Lock()
	s.peerSync = hook
	s.peerSyncMu.Unlock()
}

func (s *Service) peerSyncHook() PeerMailSyncHook {
	if s == nil {
		return nil
	}
	s.peerSyncMu.RLock()
	h := s.peerSync
	s.peerSyncMu.RUnlock()
	return h
}

// DeliverExternalMessage delivers an externally imported BotMessage (such as an
// inbound cross-peer message or cross-peer reply) through the session scheduler.
func (s *Service) DeliverExternalMessage(ctx context.Context, row *model.BotMessage) (*string, *string, *string, *model.BotMessage) {
	return s.deliverViaScheduler(ctx, row)
}

// FormatMessageView converts a BotMessage row into a redacted BotMessageView.
func (s *Service) FormatMessageView(row *model.BotMessage) BotMessageView {
	return rowToBotMessageView(row, s.redactor)
}

// SetActivityPublisher attaches or replaces the session.activity publisher.
func (s *Service) SetActivityPublisher(pub sessjournal.ActivityPublisher) {
	if s == nil {
		return
	}
	s.activityMu.Lock()
	s.activity = pub
	s.activityMu.Unlock()
}

func (s *Service) activityPublisher() sessjournal.ActivityPublisher {
	if s == nil {
		return nil
	}
	s.activityMu.RLock()
	pub := s.activity
	s.activityMu.RUnlock()
	return pub
}

// NewMailboxService constructs a Service backed by db.
func NewMailboxService(db *dal.DBPair, opts ...Option) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	s := &Service{
		db:                db,
		router:            routing.NewScopedBotRouter(db),
		redactor:          eventbus.NewSecretRedactor(),
		logger:            slog.Default(),
		hotWaitDefault:    DefaultHotWaitTimeout,
		maxPendingWaiters: DefaultMaxPendingWaiters,
		maxThreadHops:     DefaultMaxThreadHops,
		coalesceWindow:    DefaultDeliveryCoalesceWindow,
		waitMu:            newMailboxWaitState(),
		batchCycles:       make(map[string]*deliveryBatchCycle),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// PendingWaiterCount returns the number of active blocking Ask waiters.
func (s *Service) PendingWaiterCount() int {
	return s.waitMu.count()
}

// Close idempotently cancels all pending Ask waiters so shutdown leaves zero
// blocked goroutines.
func (s *Service) Close() {
	s.waitMu.close()
}

// Send dispatches a point-to-point Bot Mailbox message without minting any
// virtual swarm_id.
//
// Physical non-wake status invariants:
//   - `--kind status --new-session` is rejected (422 VALIDATION_ERROR).
//   - If the target Bot has an unanswered question/handoff awaiting a reply
//     from the sender, `--kind status` is rejected with a usage_hint pointing
//     to `ello mail reply --to-msg <id>`.
//   - `--kind status` NEVER wakes the target Bot. When `--item <id>` is
//     provided, the update is recorded as a WorkItem timeline comment and
//     returns `{recorded: true, delivered: false}`.
func (s *Service) Send(ctx context.Context, in MailSendInput) (*MailSendResult, error) {
	kind := in.Kind
	if kind == "" {
		kind = BotMessageKindStatus
	}
	if !isValidMailSendKind(kind) {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid message kind %q (allowed: status|broadcast|handoff|task|question).", kind),
		).WithDetails(map[string]string{
			"field":      "kind",
			"kind":       string(kind),
			"usage_hint": MailSendUsageHint,
		})
	}
	if kind == BotMessageKindStatus && in.NewSession {
		return nil, errno.ValidationError.WithMessage(
			"Cannot combine --kind status with --new-session; status updates never open or wake peer sessions.",
		).WithDetails(map[string]string{
			"field":      "new_session",
			"kind":       string(kind),
			"usage_hint": "Pass --item <work_item_id> to log progress on a WorkItem, or use --kind handoff/question with --new-session.",
		})
	}

	mergedPayload, err := mergeBodyPayload(in.Payload, "body", in.Body, true)
	if err != nil {
		return nil, err
	}

	if kind == BotMessageKindStatus {
		return s.handleStatusSend(ctx, in, string(mergedPayload))
	}

	threadID := ports.CleanOptionalText(in.ThreadID)
	hopCount := int64(0)
	if threadID != nil {
		maxHop, hErr := s.maxHopInThread(ctx, *threadID)
		if hErr != nil {
			return nil, hErr
		}
		hopCount = maxHop + 1
		if int(hopCount) > s.maxThreadHops {
			return nil, hopLimitExceededErr(*threadID, hopCount, s.maxThreadHops)
		}
	}

	target, err := s.router.ResolveMailTarget(ctx, routing.ResolveMailTargetOptions{
		Target:          in.To,
		SessionID:       in.SessionID,
		ItemID:          in.ItemID,
		NewSession:      in.NewSession,
		FromBotID:       in.FromBotID,
		CallerSessionID: in.FromSessionID,
		WorktreeID:      ports.CleanOptionalText(in.WorktreeID),
		Title:           s.summarizeMailText(in.Body, ""),
	})
	if err != nil {
		return nil, err
	}

	var resolvedToSIDPtr *string
	if strings.TrimSpace(target.SessionID) != "" {
		sid := target.SessionID
		resolvedToSIDPtr = &sid
	}
	routingNote := buildMailSendRoutingNote(target)

	awaits := int64(0)
	if kindAwaitsAnswer(kind) {
		awaits = 1
	}
	row, err := s.createMessageRow(ctx, createMessageParams{
		fromSessionID: &in.FromSessionID,
		fromBotID:     in.FromBotID,
		toSessionID:   resolvedToSIDPtr,
		toBotID:       target.BotID,
		threadID:      threadID,
		kind:          kind,
		payloadJSON:   string(mergedPayload),
		dispatchID:    ports.CleanOptionalText(in.DispatchID),
		traceparent:   ports.CleanOptionalText(in.Traceparent),
		tracestate:    ports.CleanOptionalText(in.Tracestate),
		hopCount:      hopCount,
		awaitsAnswer:  awaits,
	})
	if err != nil {
		return nil, err
	}

	var (
		wokeSID *string
		wokeRID *string
		disp    *string
	)
	if in.WakeTarget {
		wokeSID, wokeRID, disp, row = s.deliverViaScheduler(ctx, row)
	}
	if kind == BotMessageKindHandoff && target.SessionID != "" {
		state := "sent"
		if wokeSID != nil {
			state = "delivered"
		}
		s.emitMailActivity(ctx, in.FromSessionID, ports.CleanOptionalText(in.CallerRunID), sessjournal.SessionActivityEvent{
			ActivityID:   "mail:" + row.ID,
			Domain:       sessjournal.ActivityDomainMail,
			Verb:         sessjournal.ActivityVerbHanded,
			EntityID:     row.ID,
			State:        state,
			SubjectLabel: target.BotName,
			Summary:      s.summarizeMailText(in.Body, "Handed off work to "+target.BotName),
			TargetKind:   sessjournal.ActivityTargetSession,
			TargetID:     target.SessionID,
		})
	}
	return &MailSendResult{
		Message:             rowToBotMessageView(row, s.redactor),
		Recorded:            true,
		Delivered:           wokeSID != nil,
		WokeSessionID:       wokeSID,
		WokeRunID:           wokeRID,
		DeliveryDisposition: disp,
		SwarmCreated:        false,
		CreatedSession:      target.CreatedSession,
		ResolvedToSessionID: resolvedToSIDPtr,
		RoutingNote:         routingNote,
	}, nil
}

func (s *Service) handleStatusSend(ctx context.Context, in MailSendInput, payloadText string) (*MailSendResult, error) {
	targetRef := strings.TrimSpace(in.To)
	if targetRef == "" && in.SessionID != nil {
		targetRef = strings.TrimSpace(*in.SessionID)
	}
	if targetRef != "" {
		targetBot, err := s.router.LookupTargetBot(ctx, targetRef)
		if err != nil {
			return nil, err
		}
		pendingReq, found, pErr := s.findPendingIncomingRequest(ctx, targetBot.ID, in.FromBotID)
		if pErr != nil {
			return nil, pErr
		}
		if found && pendingReq != nil {
			hint := fmt.Sprintf("ello mail reply --to-msg %s --body \"<your answer>\" --json", pendingReq.ID)
			return nil, errno.Conflict.WithMessage(
				fmt.Sprintf("Bot %q is waiting for your reply to %s message %q; use 'ello mail reply' instead of '--kind status'.",
					targetBot.Name, pendingReq.Kind, pendingReq.ID),
			).WithDetails(map[string]string{
				"reason":         "STATUS_BLOCKED_BY_PENDING_REQUEST",
				"pending_msg_id": pendingReq.ID,
				"usage_hint":     hint,
			})
		}
	}

	itemID := ports.CleanOptionalText(in.ItemID)
	if itemID != nil {
		body := strings.TrimSpace(in.Body)
		if body == "" {
			body = payloadText
		}
		var (
			cmtID string
			err   error
		)
		if s.workItemStatus != nil {
			cmtID, err = s.workItemStatus.RecordBotStatusComment(ctx, *itemID, in.FromBotID, in.FromSessionID, body)
		} else {
			cmtID, err = s.recordStatusCommentFallback(ctx, *itemID, in.FromBotID, in.FromSessionID, body)
		}
		if err != nil {
			return nil, err
		}
		disp := "recorded_on_work_item"
		return &MailSendResult{
			Recorded:            true,
			Delivered:           false,
			WorkItemID:          itemID,
			CommentID:           &cmtID,
			DeliveryDisposition: &disp,
			SwarmCreated:        false,
		}, nil
	}

	disp := "suppressed_no_wake"
	hint := "Status updates never wake peer Bots. Pass --item <work_item_id> to record progress on a WorkItem timeline."
	return &MailSendResult{
		Recorded:            false,
		Delivered:           false,
		UsageHint:           &hint,
		DeliveryDisposition: &disp,
		SwarmCreated:        false,
	}, nil
}

func buildMailSendRoutingNote(target routing.ResolvedPeerTarget) *string {
	var note string
	switch target.ResolutionScope {
	case routing.PeerScopeExplicitSession:
		note = fmt.Sprintf("Routed to explicit session %s for bot %s.", target.SessionID, target.BotName)
	case routing.PeerScopeMailCreated:
		note = fmt.Sprintf("Opened new session %s for bot %s.", target.SessionID, target.BotName)
	case routing.PeerScopeItemSession:
		note = fmt.Sprintf("Routed to work item session %s for bot %s.", target.SessionID, target.BotName)
	case routing.PeerScopeHomeSession:
		note = fmt.Sprintf("Routed to home session %s for bot %s.", target.SessionID, target.BotName)
	case routing.PeerScopeBotInboxOnly:
		note = fmt.Sprintf("Persisted to bot %s inbox without an active session.", target.BotName)
	}
	if note == "" {
		return nil
	}
	return &note
}

// Ask sends a point-to-point question message to a peer Bot without minting a
// virtual swarm_id.
//
// Concurrency invariant: when in.Wait is true, the hot waiter channel is
// registered BEFORE persisting or waking the target, and awaitHotReply listens
// simultaneously on waiter.ch, RunDoneChannel(wokeRunID), and timeout so a
// peer run that ends without calling `ello mail reply` causes immediate early
// exit instead of waiting 180s.
func (s *Service) Ask(ctx context.Context, in MailAskInput) (*MailAskResult, error) {
	if strings.TrimSpace(in.Question) == "" {
		return nil, errno.ValidationError.WithMessage("question must not be empty.")
	}
	mergedPayload, err := mergeBodyPayload(in.Payload, "question", in.Question, false)
	if err != nil {
		return nil, err
	}
	target, err := s.router.ResolveMailTarget(ctx, routing.ResolveMailTargetOptions{
		Target:          in.To,
		SessionID:       in.SessionID,
		ItemID:          in.ItemID,
		NewSession:      in.NewSession,
		FromBotID:       in.FromBotID,
		CallerSessionID: in.FromSessionID,
		WorktreeID:      ports.CleanOptionalText(in.WorktreeID),
		Title:           s.summarizeMailText(in.Question, ""),
	})
	if err != nil {
		return nil, err
	}

	threadID, hopCount, err := s.resolveAskThreadAndHop(ctx, ports.CleanOptionalText(in.ThreadID))
	if err != nil {
		return nil, err
	}
	preMsgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, err
	}

	var (
		waiter         *peerWaiter
		deadlockBroken bool
		waiterClosed   bool
	)
	if in.Wait && target.SessionID != "" {
		w, broken, closed, regErr := s.waitMu.register(preMsgID, in.FromSessionID, target.SessionID, ports.CleanOptionalText(in.CallerRunID), s.maxPendingWaiters)
		if regErr != nil {
			return nil, regErr
		}
		waiter = w
		deadlockBroken = broken
		waiterClosed = closed
		if waiter != nil {
			defer s.waitMu.unregister(preMsgID, in.FromSessionID, target.SessionID)
		}
	}

	var targetSIDPtr *string
	if strings.TrimSpace(target.SessionID) != "" {
		sid := target.SessionID
		targetSIDPtr = &sid
	}
	questionRow, err := s.createMessageRow(ctx, createMessageParams{
		messageID:     preMsgID,
		fromSessionID: &in.FromSessionID,
		fromBotID:     in.FromBotID,
		toSessionID:   targetSIDPtr,
		toBotID:       target.BotID,
		threadID:      threadID,
		kind:          BotMessageKindQuestion,
		payloadJSON:   string(mergedPayload),
		dispatchID:    ports.CleanOptionalText(in.DispatchID),
		traceparent:   ports.CleanOptionalText(in.Traceparent),
		tracestate:    ports.CleanOptionalText(in.Tracestate),
		hopCount:      hopCount,
		awaitsAnswer:  1,
	})
	if err != nil {
		return nil, err
	}
	_, wokeRID, wakeDisp, questionRow := s.deliverViaScheduler(ctx, questionRow)
	var attributedWakeRunID *string
	if wakeDisp != nil && (*wakeDisp == "started" || *wakeDisp == "steered") {
		attributedWakeRunID = wokeRID
	}
	if target.SessionID != "" {
		s.emitMailActivity(ctx, in.FromSessionID, ports.CleanOptionalText(in.CallerRunID), sessjournal.SessionActivityEvent{
			ActivityID:   "mail:" + questionRow.ID,
			Domain:       sessjournal.ActivityDomainMail,
			Verb:         sessjournal.ActivityVerbAsked,
			EntityID:     questionRow.ID,
			State:        "waiting",
			SubjectLabel: target.BotName,
			Summary:      s.summarizeMailText(in.Question, "Asked "+target.BotName),
			TargetKind:   sessjournal.ActivityTargetSession,
			TargetID:     target.SessionID,
		})
	}

	if waiterClosed {
		res := &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeNone,
		}
		s.attachTargetDiagnostics(ctx, res, target.SessionID, attributedWakeRunID, questionRow.ID)
		return res, nil
	}
	if deadlockBroken {
		res := &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskPending,
			WakeMode: MailWakeColdFallback,
		}
		s.attachTargetDiagnostics(ctx, res, target.SessionID, attributedWakeRunID, questionRow.ID)
		return res, nil
	}
	if !in.Wait || waiter == nil {
		res := &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskPending,
			WakeMode: MailWakeNone,
		}
		s.attachTargetDiagnostics(ctx, res, target.SessionID, attributedWakeRunID, questionRow.ID)
		return res, nil
	}
	res, err := s.awaitHotReply(ctx, questionRow, waiter, target.SessionID, attributedWakeRunID, in.Timeout)
	if err != nil {
		return nil, err
	}
	if res != nil && res.Status != MailAskReplied {
		s.attachTargetDiagnostics(context.WithoutCancel(ctx), res, target.SessionID, attributedWakeRunID, questionRow.ID)
	}
	return res, nil
}

func (s *Service) attachTargetDiagnostics(
	ctx context.Context,
	res *MailAskResult,
	targetSessionID string,
	wokeRunID *string,
	questionMsgID string,
) {
	if res == nil || strings.TrimSpace(targetSessionID) == "" {
		return
	}
	diag := s.inspectTargetSessionState(ctx, targetSessionID)
	st := diag.State
	res.TargetState = &st
	res.TargetActiveRunID = diag.ActiveRunID
	res.TargetPendingApprovalCount = diag.PendingApprovalCount
	res.TargetPendingApprovals = diag.PendingApprovals
	res.TargetLastActivityAt = diag.LastActivityAt

	if res.TargetLastSummary == nil {
		if sum := s.lookupTargetLastSummary(ctx, targetSessionID); sum != "" {
			res.TargetLastSummary = &sum
		}
	}
	if res.UsageHint == nil && (res.Status == MailAskTimeout || res.Status == MailAskTargetExitedWithoutReply) {
		if hint := s.buildAskUsageHint(ctx, targetSessionID, wokeRunID, questionMsgID, diag.State); hint != "" {
			res.UsageHint = &hint
		}
	}
}

func (s *Service) buildAskUsageHint(
	ctx context.Context,
	targetSessionID string,
	wokeRunID *string,
	questionMsgID string,
	targetState string,
) string {
	if wokeRunID != nil && strings.TrimSpace(*wokeRunID) != "" {
		if status, finished := s.lookupTerminalRunStatus(ctx, strings.TrimSpace(*wokeRunID)); finished {
			return fmt.Sprintf(
				"Target session %s finished its woken run %s (status=%s) without calling 'ello mail reply --to-msg %s --body \"...\"'. Inspect the session or follow up with --to-msg %s.",
				targetSessionID, strings.TrimSpace(*wokeRunID), status, questionMsgID, questionMsgID,
			)
		}
	}
	if targetState == "idle" {
		return fmt.Sprintf(
			"Target session %s is idle and ended its turn without calling 'ello mail reply --to-msg %s --body \"...\"'. Check its session or ask it to reply with --to-msg %s.",
			targetSessionID, questionMsgID, questionMsgID,
		)
	}
	return fmt.Sprintf(
		"Peer has not replied to %s yet (target_state=%s). Use 'ello mail inbox' or arm 'ello wait --kind mail_reply --ref %s' instead of polling.",
		questionMsgID, targetState, questionMsgID,
	)
}

// Reply persists a reply to an existing question/handoff/task message, marks
// the original message consumed, atomically resolves matching `mail_reply`
// event_waits inside the same WriteTx, and wakes any waiting caller.
func (s *Service) Reply(ctx context.Context, in MailReplyInput) (*MailSendResult, error) {
	if strings.TrimSpace(in.Body) == "" {
		return nil, errno.ValidationError.WithMessage("reply body must not be empty.")
	}
	original, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.ID.Eq(in.ReplyToMsgID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot message %q was not found.", in.ReplyToMsgID))
		}
		return nil, err
	}
	if err := s.verifyReplyScope(ctx, original, in.FromBotID, in.FromSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if isNonReplyableKind(BotMessageKind(original.Kind)) {
		return nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Cannot reply to mailbox message %q of kind %q.", original.ID, original.Kind),
		).WithDetails(map[string]string{
			"reason":     "REPLY_NOT_ALLOWED",
			"message_id": original.ID,
			"kind":       original.Kind,
		})
	}

	nextHop, err := s.computeNextReplyHop(ctx, original)
	if err != nil {
		return nil, err
	}
	if int(nextHop) > s.maxThreadHops {
		return nil, hopLimitExceededErr(original.ID, nextHop, s.maxThreadHops)
	}

	mergedPayload, err := mergeBodyPayload(in.Payload, "body", in.Body, false)
	if err != nil {
		return nil, err
	}
	replyRow, _, resolvedWaits, err := s.persistReplyAndConsumeOriginal(ctx, original, in, string(mergedPayload), nextHop)
	if err != nil {
		return nil, err
	}
	s.emitMailReplyActivity(ctx, original, in)

	if wokeRunID, hot := s.waitMu.wake(original.ID, replyRow); hot {
		// Hot waiter on original.FromSessionID received the reply directly;
		// wake only any other external sessions waiting via event_waits.
		s.dispatchOtherEventWaits(ctx, resolvedWaits, original.FromSessionID, in.Body)
		disp := "hot_woken"
		return &MailSendResult{
			Message:             rowToBotMessageView(replyRow, s.redactor),
			Recorded:            true,
			Delivered:           true,
			WokeSessionID:       original.FromSessionID,
			WokeRunID:           wokeRunID,
			DeliveryDisposition: &disp,
		}, nil
	}

	if original.FromSessionID != nil {
		wokeSID, wokeRID, disp, updatedReply := s.deliverViaScheduler(ctx, replyRow)
		s.dispatchOtherEventWaits(ctx, resolvedWaits, original.FromSessionID, in.Body)
		coldDisp := "cold_persisted"
		if disp != nil && *disp != "" {
			coldDisp = "cold_" + *disp
		}
		return &MailSendResult{
			Message:             rowToBotMessageView(updatedReply, s.redactor),
			Recorded:            true,
			Delivered:           wokeSID != nil,
			WokeSessionID:       wokeSID,
			WokeRunID:           wokeRID,
			DeliveryDisposition: &coldDisp,
		}, nil
	}

	s.dispatchOtherEventWaits(ctx, resolvedWaits, nil, in.Body)
	disp := "persisted"
	return &MailSendResult{
		Message:             rowToBotMessageView(replyRow, s.redactor),
		Recorded:            true,
		Delivered:           false,
		DeliveryDisposition: &disp,
	}, nil
}

func (s *Service) dispatchOtherEventWaits(ctx context.Context, resolved []ports.ResolvedEventWait, alreadyWokenSID *string, body string) {
	if s.eventWaits == nil || len(resolved) == 0 {
		return
	}
	skipSID := ""
	if alreadyWokenSID != nil {
		skipSID = strings.TrimSpace(*alreadyWokenSID)
	}
	remaining := make([]ports.ResolvedEventWait, 0, len(resolved))
	for _, w := range resolved {
		if skipSID != "" && strings.TrimSpace(w.TargetSessionID) == skipSID {
			continue
		}
		remaining = append(remaining, w)
	}
	if len(remaining) > 0 {
		s.eventWaits.DispatchResolvedWakes(ctx, remaining, s.summarizeMailText(body, "Mail reply received"))
	}
}

// Inbox returns unconsumed messages addressed to the caller's session or Bot.
// Pull-only by default (MarkConsumed=false); passing MarkConsumed=true
// consumes messages and cancels superseded queued wakes.
func (s *Service) Inbox(ctx context.Context, in MailInboxInput) ([]BotMessageView, error) {
	statusStrs := make([]string, len(in.Statuses))
	if len(in.Statuses) == 0 {
		statusStrs = []string{string(BotMessageStatusPending), string(BotMessageStatusDelivered)}
	} else {
		for i, st := range in.Statuses {
			statusStrs[i] = string(st)
		}
	}
	includeQueued := true
	if in.IncludeQueued != nil {
		includeQueued = *in.IncludeQueued
	}
	limit := page.ClampLimit(in.Limit, 50, 200)

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("status IN ?", statusStrs).
		Where("(to_session_id = ? OR (to_session_id IS NULL AND to_bot_id = ?))", in.SessionID, in.BotID)
	if !includeQueued {
		db = db.Where("queued_at IS NULL")
	}
	if in.SwarmID != nil && strings.TrimSpace(*in.SwarmID) != "" {
		sessIDs, dispIDs, sErr := s.collectSwarmScopeIDs(ctx, *in.SwarmID)
		if sErr != nil {
			return nil, sErr
		}
		if len(sessIDs) == 0 && len(dispIDs) == 0 {
			return []BotMessageView{}, nil
		}
		db = applySwarmScopeMessageFilter(db, sessIDs, dispIDs)
	}
	var rows []*model.BotMessage
	if err := db.Order("created_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	var queueIDsByMsg map[string]string
	if in.MarkConsumed && len(rows) > 0 {
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		consumed, cErr := s.markMessagesConsumed(ctx, ids)
		if cErr != nil {
			return nil, cErr
		}
		byID := make(map[string]*model.BotMessage, len(consumed))
		consumedIDs := make([]string, 0, len(consumed))
		for _, cr := range consumed {
			byID[cr.ID] = cr
			consumedIDs = append(consumedIDs, cr.ID)
		}
		for i, r := range rows {
			if updated, ok := byID[r.ID]; ok {
				rows[i] = updated
			}
		}
		s.cancelSupersededQueueItemsForConsumedMessages(ctx, in.SessionID, consumedIDs)
	} else {
		queueIDsByMsg = s.lookupQueueItemIDsForMessages(ctx, rows)
	}
	views := make([]BotMessageView, len(rows))
	for i, r := range rows {
		views[i] = rowToBotMessageViewWithQueue(r, s.redactor, queueIDsByMsg[r.ID])
	}
	return views, nil
}

// ListMessages returns an offset-paginated, redacted list of messages belonging
// to delegation sessions or dispatches under swarmID.
func (s *Service) ListMessages(ctx context.Context, in ListSwarmMessagesInput) (*SwarmMessageListResponse, error) {
	swarmID := strings.TrimSpace(in.SwarmID)
	if swarmID == "" {
		return nil, errno.InvalidRequest.WithMessage("swarm_id must not be empty.")
	}
	offset, err := page.ParseOffsetCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	limit := page.ClampLimit(in.Limit, 50, 200)

	sessIDs, dispIDs, sErr := s.collectSwarmScopeIDs(ctx, swarmID)
	if sErr != nil {
		return nil, sErr
	}
	if len(sessIDs) == 0 && len(dispIDs) == 0 {
		return &SwarmMessageListResponse{Items: []BotMessageView{}, HasMore: false}, nil
	}
	db := applySwarmScopeMessageFilter(s.db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}), sessIDs, dispIDs)
	if in.ThreadID != nil && strings.TrimSpace(*in.ThreadID) != "" {
		db = db.Where("thread_id = ?", strings.TrimSpace(*in.ThreadID))
	}
	if in.Kind != nil && *in.Kind != "" {
		if !isValidBotMessageKind(*in.Kind) {
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid message kind %q (allowed: status|broadcast|handoff|task|question|reply).", *in.Kind),
			)
		}
		db = db.Where("kind = ?", string(*in.Kind))
	}
	if in.Status != nil && *in.Status != "" {
		if !isValidBotMessageStatus(*in.Status) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid message status %q.", *in.Status))
		}
		db = db.Where("status = ?", string(*in.Status))
	}
	var rows []*model.BotMessage
	if err := db.Order("created_at DESC, id DESC").Offset(offset).Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	queueIDsByMsg := s.lookupQueueItemIDsForMessages(ctx, rows)
	views := make([]BotMessageView, len(rows))
	for i, r := range rows {
		views[i] = rowToBotMessageViewWithQueue(r, s.redactor, queueIDsByMsg[r.ID])
	}
	var nextCursor *string
	if hasMore {
		nc := strconv.Itoa(offset + limit)
		nextCursor = &nc
	}
	return &SwarmMessageListResponse{
		Items:      views,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func (s *Service) resolveAskThreadAndHop(ctx context.Context, threadID *string) (*string, int64, error) {
	if threadID != nil {
		maxHop, hErr := s.maxHopInThread(ctx, *threadID)
		if hErr != nil {
			return nil, 0, hErr
		}
		hop := maxHop + 1
		if int(hop) > s.maxThreadHops {
			return nil, 0, hopLimitExceededErr(*threadID, hop, s.maxThreadHops)
		}
		return threadID, hop, nil
	}
	tid, err := constants.NewPrefixedID(constants.PrefixMailThread)
	if err != nil {
		return nil, 0, err
	}
	return &tid, 0, nil
}

func hopLimitExceededErr(ref string, hopCount int64, maxHops int) error {
	return errno.InvalidRequest.WithMessage(
		fmt.Sprintf("Thread %q exceeded max cross-bot hop limit (%d).", ref, maxHops),
	).WithDetails(map[string]string{
		"reason":    "MAILBOX_HOP_LIMIT_EXCEEDED",
		"ref":       ref,
		"hop_count": strconv.FormatInt(hopCount, 10),
	})
}

type peerWaiter struct {
	questionMsgID   string
	callerSessionID string
	callerRunID     *string
	ch              chan *model.BotMessage
}

type mailboxWaitState struct {
	mu           sync.Mutex
	waiters      map[string]*peerWaiter
	waitingEdges map[string]map[string]int
	edgesByMsg   map[string][2]string
	closed       bool
	closedCh     chan struct{}
}

func newMailboxWaitState() mailboxWaitState {
	return mailboxWaitState{
		waiters:      make(map[string]*peerWaiter),
		waitingEdges: make(map[string]map[string]int),
		edgesByMsg:   make(map[string][2]string),
		closedCh:     make(chan struct{}),
	}
}

func (w *mailboxWaitState) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.waiters)
}

func (w *mailboxWaitState) close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	clear(w.waiters)
	clear(w.waitingEdges)
	clear(w.edgesByMsg)
	close(w.closedCh)
	w.mu.Unlock()
}

func (w *mailboxWaitState) register(
	questionMsgID, fromSID, targetSID string,
	callerRunID *string,
	maxPending int,
) (pw *peerWaiter, deadlockBroken bool, closed bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, false, true, nil
	}
	if w.wouldCreateCycleLocked(fromSID, targetSID) {
		return nil, true, false, nil
	}
	if len(w.waiters) >= maxPending {
		return nil, false, false, errno.ServiceUnavailable.WithMessage("Mailbox hot waiter capacity reached.")
	}
	pw = &peerWaiter{
		questionMsgID:   questionMsgID,
		callerSessionID: fromSID,
		callerRunID:     callerRunID,
		ch:              make(chan *model.BotMessage, 1),
	}
	w.waiters[questionMsgID] = pw
	w.edgesByMsg[questionMsgID] = [2]string{fromSID, targetSID}
	edges, ok := w.waitingEdges[fromSID]
	if !ok {
		edges = make(map[string]int)
		w.waitingEdges[fromSID] = edges
	}
	edges[targetSID]++
	return pw, false, false, nil
}

func (w *mailboxWaitState) removeEdgeLocked(questionMsgID string) {
	pair, ok := w.edgesByMsg[questionMsgID]
	if !ok {
		return
	}
	delete(w.edgesByMsg, questionMsgID)
	fromSID, targetSID := pair[0], pair[1]
	if edges, exists := w.waitingEdges[fromSID]; exists {
		edges[targetSID]--
		if edges[targetSID] <= 0 {
			delete(edges, targetSID)
		}
		if len(edges) == 0 {
			delete(w.waitingEdges, fromSID)
		}
	}
}

func (w *mailboxWaitState) unregister(questionMsgID, _, _ string) {
	w.mu.Lock()
	delete(w.waiters, questionMsgID)
	w.removeEdgeLocked(questionMsgID)
	w.mu.Unlock()
}

// unregisterAndDrain atomically detaches waiter under w.mu and drains any reply
// already buffered in waiter.ch. Because wake() sends into pw.ch while holding
// w.mu, every concurrent Reply either hands its message to Ask here (hot path)
// or observes the waiter already removed and falls back to cold scheduler wake.
func (w *mailboxWaitState) unregisterAndDrain(waiter *peerWaiter) *model.BotMessage {
	if waiter == nil {
		return nil
	}
	w.mu.Lock()
	delete(w.waiters, waiter.questionMsgID)
	w.removeEdgeLocked(waiter.questionMsgID)
	w.mu.Unlock()
	select {
	case reply := <-waiter.ch:
		return reply
	default:
		return nil
	}
}

func (w *mailboxWaitState) wake(originalMsgID string, reply *model.BotMessage) (*string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	pw, ok := w.waiters[originalMsgID]
	if !ok {
		return nil, false
	}
	delete(w.waiters, originalMsgID)
	w.removeEdgeLocked(originalMsgID)
	select {
	case pw.ch <- reply:
		return pw.callerRunID, true
	default:
		return nil, false
	}
}

func (w *mailboxWaitState) wouldCreateCycleLocked(callerSID, targetSID string) bool {
	if callerSID == targetSID {
		return true
	}
	visited := make(map[string]struct{})
	stack := []string{targetSID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == callerSID {
			return true
		}
		if _, seen := visited[cur]; seen {
			continue
		}
		visited[cur] = struct{}{}
		for next := range w.waitingEdges[cur] {
			if _, seen := visited[next]; !seen {
				stack = append(stack, next)
			}
		}
	}
	return false
}

// awaitHotReply waits for a hot reply while simultaneously monitoring the
// woken target run's RunDoneChannel so if the target run finishes without
// calling `ello mail reply`, the caller returns immediately with diagnostics
// instead of hanging until the 180s timeout expires.
//
// Concurrency & LLM-slot invariants:
//   - Every non-reply exit path MUST call waitMu.unregisterAndDrain(waiter)
//     BEFORE returning so the waiter is detached prior to the deferred
//     ReacquireLLMSlot wait. Otherwise a concurrent Reply arriving while Ask
//     waits for an LLM slot would push into waiter.ch, observe hot=true, skip
//     cold delivery, and be silently discarded.
//   - ReacquireLLMSlot runs under context.WithTimeout(context.WithoutCancel(ctx), 30s)
//     so an HTTP client disconnect never leaves the caller's Agent run executing
//     without its LLM concurrency permit.
func (s *Service) awaitHotReply(
	ctx context.Context,
	questionRow *model.BotMessage,
	waiter *peerWaiter,
	targetSessionID string,
	wokeRunID *string,
	timeout time.Duration,
) (*MailAskResult, error) {
	effTimeout := timeout
	if effTimeout <= 0 {
		effTimeout = s.hotWaitDefault
	}

	slotReleased := false
	if s.scheduler != nil && waiter.callerRunID != nil && *waiter.callerRunID != "" && s.scheduler.IsRunActive(*waiter.callerRunID) {
		select {
		case reply := <-waiter.ch:
			s.waitMu.unregister(questionRow.ID, waiter.callerSessionID, targetSessionID)
			return s.consumeAndReturnHotReply(ctx, questionRow, reply)
		default:
			if err := s.scheduler.ReleaseLLMSlot(ctx, *waiter.callerRunID, "waiting_for_peer", questionRow.ID, questionRow.ToBotID); err == nil {
				slotReleased = true
			}
		}
	}
	reacquireCount := 0
	defer func() {
		if slotReleased && s.scheduler != nil && waiter.callerRunID != nil {
			slotCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if err := s.scheduler.ReacquireLLMSlot(slotCtx, *waiter.callerRunID, questionRow.ID, reacquireCount); err != nil {
				s.logger.Warn("mailbox: failed to reacquire LLM slot after hot wait", "run_id", *waiter.callerRunID, "err", err)
			}
		}
	}()

	var targetDoneCh <-chan struct{}
	wokeRID := ""
	if wokeRunID != nil {
		wokeRID = strings.TrimSpace(*wokeRunID)
	}
	if s.scheduler != nil && wokeRID != "" {
		targetDoneCh = s.scheduler.RunDoneChannel(wokeRID)
		// If the woken run already exited before awaitHotReply obtained its
		// channel, verify terminal status in SQLite to trigger instant early-exit.
		if targetDoneCh == nil {
			if status, finished := s.lookupTerminalRunStatus(ctx, wokeRID); finished {
				res, err := s.buildEarlyExitOrRepliedResult(ctx, questionRow, waiter, targetSessionID, wokeRID, status)
				if res != nil && res.Status == MailAskReplied {
					reacquireCount = 1
				}
				return res, err
			}
		}
	}

	timer := time.NewTimer(effTimeout)
	defer timer.Stop()

	select {
	case reply := <-waiter.ch:
		s.waitMu.unregister(questionRow.ID, waiter.callerSessionID, targetSessionID)
		reacquireCount = 1
		return s.consumeAndReturnHotReply(ctx, questionRow, reply)
	case <-targetDoneCh:
		status, _ := s.lookupTerminalRunStatus(context.WithoutCancel(ctx), wokeRID)
		if status == "" {
			status = "completed"
		}
		res, err := s.buildEarlyExitOrRepliedResult(ctx, questionRow, waiter, targetSessionID, wokeRID, status)
		if res != nil && res.Status == MailAskReplied {
			reacquireCount = 1
		}
		return res, err
	case <-timer.C:
		if lateReply := s.waitMu.unregisterAndDrain(waiter); lateReply != nil {
			reacquireCount = 1
			return s.consumeAndReturnHotReply(context.WithoutCancel(ctx), questionRow, lateReply)
		}
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskTimeout,
			WakeMode: MailWakeHot,
		}, nil
	case <-ctx.Done():
		if lateReply := s.waitMu.unregisterAndDrain(waiter); lateReply != nil {
			reacquireCount = 1
			return s.consumeAndReturnHotReply(context.WithoutCancel(ctx), questionRow, lateReply)
		}
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeHot,
		}, nil
	case <-s.waitMu.closedCh:
		if lateReply := s.waitMu.unregisterAndDrain(waiter); lateReply != nil {
			reacquireCount = 1
			return s.consumeAndReturnHotReply(context.WithoutCancel(ctx), questionRow, lateReply)
		}
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeHot,
		}, nil
	}
}

func (s *Service) buildEarlyExitOrRepliedResult(
	ctx context.Context,
	questionRow *model.BotMessage,
	waiter *peerWaiter,
	targetSessionID, wokeRunID, runStatus string,
) (*MailAskResult, error) {
	// Detach the hot waiter atomically before returning so any Reply racing
	// with RunDoneChannel closure either returns inline here or triggers cold wake.
	if lateReply := s.waitMu.unregisterAndDrain(waiter); lateReply != nil {
		return s.consumeAndReturnHotReply(context.WithoutCancel(ctx), questionRow, lateReply)
	}
	if persistedReply, found, err := s.findExistingReplyForMessage(context.WithoutCancel(ctx), questionRow.ID); err == nil && found && persistedReply != nil {
		return s.consumeAndReturnHotReply(ctx, questionRow, persistedReply)
	}
	summary := s.lookupTargetLastSummary(context.WithoutCancel(ctx), targetSessionID)
	var summaryPtr *string
	if summary != "" {
		summaryPtr = &summary
	}
	statusCopy := runStatus
	hint := fmt.Sprintf(
		"Target session %s finished run %s (status=%s) without calling 'ello mail reply --to-msg %s --body \"...\"'. Follow up or inspect the target session.",
		targetSessionID, wokeRunID, runStatus, questionRow.ID,
	)
	return &MailAskResult{
		Message:           rowToBotMessageView(questionRow, s.redactor),
		Status:            MailAskTargetExitedWithoutReply,
		WakeMode:          MailWakeHot,
		TargetRunStatus:   &statusCopy,
		TargetLastSummary: summaryPtr,
		UsageHint:         &hint,
	}, nil
}

func (s *Service) consumeAndReturnHotReply(ctx context.Context, questionRow, reply *model.BotMessage) (*MailAskResult, error) {
	consumed, err := s.markMessagesConsumed(ctx, []string{reply.ID})
	if err != nil {
		s.logger.Warn("mailbox: failed to mark hot reply consumed", "reply_id", reply.ID, "err", err)
	} else if len(consumed) > 0 {
		reply = consumed[0]
	}
	rv := rowToBotMessageView(reply, s.redactor)
	return &MailAskResult{
		Message:  rowToBotMessageView(questionRow, s.redactor),
		Status:   MailAskReplied,
		Reply:    &rv,
		WakeMode: MailWakeHot,
	}, nil
}

func (s *Service) emitMailActivity(
	ctx context.Context,
	sessionID string,
	runID *string,
	ev sessjournal.SessionActivityEvent,
) {
	pub := s.activityPublisher()
	if pub == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(ev.TargetID) == "" {
		return
	}
	if _, err := pub.PublishActivity(ctx, sessionID, ev, runID); err != nil {
		s.logger.Warn("mailbox: failed to publish session.activity notice",
			"session_id", sessionID, "activity_id", ev.ActivityID, "verb", ev.Verb, "err", err)
	}
}

func (s *Service) emitMailReplyActivity(ctx context.Context, original *model.BotMessage, in MailReplyInput) {
	if original == nil || original.FromSessionID == nil || strings.TrimSpace(*original.FromSessionID) == "" {
		return
	}
	var verb sessjournal.ActivityVerb
	switch BotMessageKind(original.Kind) {
	case BotMessageKindQuestion:
		verb = sessjournal.ActivityVerbAsked
	case BotMessageKindHandoff:
		verb = sessjournal.ActivityVerbHanded
	default:
		return
	}
	replierName := s.lookupBotDisplayName(ctx, in.FromBotID)
	s.emitMailActivity(ctx, *original.FromSessionID, nil, sessjournal.SessionActivityEvent{
		ActivityID:   "mail:" + original.ID,
		Domain:       sessjournal.ActivityDomainMail,
		Verb:         verb,
		EntityID:     original.ID,
		State:        "replied",
		SubjectLabel: replierName,
		Summary:      s.summarizeMailText(in.Body, "Replied"),
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     in.FromSessionID,
	})
}

func (s *Service) lookupBotDisplayName(ctx context.Context, botID string) string {
	if strings.TrimSpace(botID) == "" || s.db == nil {
		return botID
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).
		First()
	if err == nil && row != nil && strings.TrimSpace(row.Name) != "" {
		return strings.TrimLeft(strings.TrimSpace(row.Name), "@")
	}
	return strings.TrimLeft(strings.TrimSpace(botID), "@")
}

func (s *Service) summarizeMailText(raw, fallback string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		text = fallback
	}
	if s.redactor != nil {
		text = s.redactor.RedactText(text)
	}
	return ports.TruncateRunes(strings.Join(strings.Fields(text), " "), 160)
}
