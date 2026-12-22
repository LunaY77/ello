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
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// Option customizes optional dependencies on Service.
type Option func(*Service)

// WithMailboxScheduler attaches a RunSchedulerPort for waking recipients.
func WithMailboxScheduler(sched ports.RunSchedulerPort) Option {
	return func(s *Service) { s.scheduler = sched }
}

// WithMailboxEvents attaches an EventPublisher for bot.message_* broadcasts.
func WithMailboxEvents(pub ports.EventPublisher) Option {
	return func(s *Service) { s.events = pub }
}

// WithMailboxRedactor overrides the default SecretRedactor on Service.
func WithMailboxRedactor(r ports.SecretRedactor) Option {
	return func(s *Service) {
		if r != nil {
			s.redactor = r
		}
	}
}

// WithMailboxRouter shares an existing ScopedBotRouter with SwarmService.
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
// window used before waking a target session via RunSchedulerPort. Passing 0
// disables the wait window while preserving multi-message SQLite batch claims.
func WithMailboxCoalesceWindow(d time.Duration) Option {
	return func(s *Service) {
		if d >= 0 {
			s.coalesceWindow = d
		}
	}
}

// WithMailboxActivityPublisher attaches an optional session.activity publisher
// so outgoing ask/handoff messages and incoming replies emit live structured
// activity notices into the sender session's journal and SSE stream.
func WithMailboxActivityPublisher(pub sessjournal.ActivityPublisher) Option {
	return func(s *Service) {
		s.activity = pub
	}
}

// Service implements persistent Bot-to-Bot messaging, event-driven
// race-free blocking Ask/Reply wakeup, hop/dedupe/deadlock guards, and Outbox
// broadcasting.
type Service struct {
	db                *dal.DBPair
	router            *routing.ScopedBotRouter
	scheduler         ports.RunSchedulerPort
	events            ports.EventPublisher
	redactor          ports.SecretRedactor
	logger            *slog.Logger
	hotWaitDefault    time.Duration
	maxPendingWaiters int
	maxThreadHops     int
	coalesceWindow    time.Duration

	activityMu sync.RWMutex
	activity   sessjournal.ActivityPublisher

	waitMu      mailboxWaitState
	batchMu     sync.Mutex
	batchCycles map[string]*deliveryBatchCycle
}

// SetActivityPublisher attaches or replaces the session.activity publisher
// used to emit caller-session activity events on ask, handoff, and reply.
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

// Send persists a Bot Mailbox message with anti-loop gates (silent status
// messages, thread hop ceiling, and same-turn SHA-256 deduplication).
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
	mergedPayload, err := mergeBodyPayload(in.Payload, "body", in.Body, true)
	if err != nil {
		return nil, err
	}
	boundSwarm, err := routing.FindSwarmIDForSession(ctx, s.db, in.FromSessionID)
	if err != nil {
		return nil, err
	}
	explicitSwarm := ports.CleanOptionalText(in.SwarmID)
	resolvedSwarm, err := routing.ResolveCallerSwarmID(ctx, s.db, in.FromSessionID, explicitSwarm, true)
	if err != nil {
		return nil, err
	}
	swarmCreated := boundSwarm == "" && explicitSwarm == nil
	threadID := ports.CleanOptionalText(in.ThreadID)
	hopCount := int64(0)
	if threadID != nil && kind != BotMessageKindStatus {
		maxHop, hErr := s.maxHopInThread(ctx, *threadID)
		if hErr != nil {
			return nil, hErr
		}
		hopCount = maxHop + 1
		if int(hopCount) > s.maxThreadHops {
			return nil, hopLimitExceededErr(*threadID, hopCount, s.maxThreadHops)
		}
	}

	activeRunID := resolveActiveRunID(in.CallerRunID, in.FromSessionID, s.scheduler)
	// When delegating work via handoff/task without pinning an explicit target
	// session ID, check same-turn SHA-256 deduplication BEFORE allocating a
	// dedicated delegation session using the stable logical target ("bot:<id>").
	// Otherwise every same-turn retry would allocate and leak an orphan
	// delegation session and compute a fresh dedupe key that never matches.
	dedicatedSession := (kind == BotMessageKindHandoff || kind == BotMessageKindTask) &&
		!strings.HasPrefix(strings.TrimSpace(in.To), constants.PrefixSession)
	var preDedupeKey string
	if dedicatedSession {
		targetBot, lErr := s.router.LookupTargetBot(ctx, in.To)
		if lErr != nil {
			return nil, lErr
		}
		preDedupeKey = computeMailDedupeKey(in.FromSessionID, "bot:"+targetBot.ID, string(kind), activeRunID, ports.CleanOptionalText(in.DispatchID), threadID, mergedPayload)
		if dup, found, dErr := s.findByDedupeKey(ctx, preDedupeKey, activeRunID == ""); dErr != nil {
			return nil, dErr
		} else if found {
			disp := "deduplicated"
			return &MailSendResult{
				Message:             rowToBotMessageView(dup, s.redactor),
				DeliveryDisposition: &disp,
				SwarmCreated:        swarmCreated,
				CreatedSession:      false,
				ResolvedToSessionID: dup.ToSessionID,
			}, nil
		}
	}

	target, err := s.router.Resolve(ctx, routing.ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.To,
		CallerSessionID:       in.FromSessionID,
		WorktreeID:            ports.CleanOptionalText(in.WorktreeID),
		DedicatedSession:      dedicatedSession,
		NoCreateSession:       kind == BotMessageKindStatus,
		InheritCallerWorktree: true,
	})
	if err != nil {
		return nil, err
	}
	var resolvedToSIDPtr *string
	if strings.TrimSpace(target.SessionID) != "" {
		sid := target.SessionID
		resolvedToSIDPtr = &sid
	}
	routingNote := buildMailSendRoutingNote(in.FromBotID, in.FromSessionID, resolvedSwarm, swarmCreated, target)

	dedupeKey := preDedupeKey
	if dedupeKey == "" {
		dedupeTarget := target.SessionID
		if dedupeTarget == "" {
			dedupeTarget = "bot:" + target.BotID
		}
		dedupeKey = computeMailDedupeKey(in.FromSessionID, dedupeTarget, string(kind), activeRunID, ports.CleanOptionalText(in.DispatchID), threadID, mergedPayload)
		if dup, found, dErr := s.findByDedupeKey(ctx, dedupeKey, activeRunID == ""); dErr != nil {
			return nil, dErr
		} else if found {
			disp := "deduplicated"
			return &MailSendResult{
				Message:             rowToBotMessageView(dup, s.redactor),
				DeliveryDisposition: &disp,
				SwarmCreated:        swarmCreated,
				CreatedSession:      target.CreatedSession,
				ResolvedToSessionID: resolvedToSIDPtr,
				RoutingNote:         routingNote,
			}, nil
		}
	}

	awaits := int64(0)
	if kindAwaitsAnswer(kind) {
		awaits = 1
	}
	row, err := s.createMessageRow(ctx, createMessageParams{
		swarmID:       resolvedSwarm,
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
		dedupeKey:     &dedupeKey,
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
	if kind == BotMessageKindStatus {
		d := "silent_persisted"
		disp = &d
	} else if in.WakeTarget {
		wokeSID, wokeRID, disp, row = s.deliverViaScheduler(ctx, row)
	}
	if kind == BotMessageKindHandoff {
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
		WokeSessionID:       wokeSID,
		WokeRunID:           wokeRID,
		DeliveryDisposition: disp,
		SwarmCreated:        swarmCreated,
		CreatedSession:      target.CreatedSession,
		ResolvedToSessionID: resolvedToSIDPtr,
		RoutingNote:         routingNote,
	}, nil
}

func buildMailSendRoutingNote(
	fromBotID, fromSessionID, swarmID string,
	swarmCreated bool,
	target routing.ResolvedPeerTarget,
) *string {
	var note string
	switch target.ResolutionScope {
	case routing.PeerScopeBotInboxOnly:
		note = fmt.Sprintf(
			"Silent status message persisted to bot %s inbox in swarm %s without creating a delegation session.",
			target.BotName, swarmID,
		)
		return &note
	case routing.PeerScopeBotExisting:
		note = fmt.Sprintf(
			"Silent status message routed to existing session %s for bot %s in swarm %s without creating a delegation session.",
			target.SessionID, target.BotName, swarmID,
		)
		return &note
	}
	if target.BotID == fromBotID {
		switch {
		case swarmCreated && target.CreatedSession:
			note = fmt.Sprintf(
				"Self-targeted message created new swarm %s and isolated delegation session %s (distinct from caller session %s).",
				swarmID, target.SessionID, fromSessionID,
			)
		case target.CreatedSession:
			note = fmt.Sprintf(
				"Self-targeted message created isolated delegation session %s in swarm %s (distinct from caller session %s).",
				target.SessionID, swarmID, fromSessionID,
			)
		case target.SessionID != fromSessionID:
			note = fmt.Sprintf(
				"Self-targeted message routed to delegation session %s in swarm %s (distinct from caller session %s).",
				target.SessionID, swarmID, fromSessionID,
			)
		default:
			note = fmt.Sprintf("Message routed directly to caller session %s in swarm %s.", target.SessionID, swarmID)
		}
		return &note
	}
	switch {
	case swarmCreated && target.CreatedSession:
		note = fmt.Sprintf("Created new swarm %s and delegation session %s for bot %s.", swarmID, target.SessionID, target.BotName)
	case target.CreatedSession:
		note = fmt.Sprintf("Created delegation session %s for bot %s in swarm %s.", target.SessionID, target.BotName, swarmID)
	case swarmCreated:
		note = fmt.Sprintf("Created new swarm %s and routed to session %s (%s).", swarmID, target.SessionID, target.ResolutionScope)
	}
	if note == "" {
		return nil
	}
	return &note
}

// Ask sends a question message to a peer Bot.
//
// Concurrency invariant: when in.Wait is true, the hot waiter channel is
// registered in waitMu BEFORE persisting the question row or waking the target
// session. That guarantees an ultra-fast concurrent Reply always finds the
// waiter channel (buffered size 1) and never drops its hot wakeup signal.
// Mutual wait cycles (A -> B -> ... -> A) are detected under waitMu and broken
// immediately by downgrading the new Ask to cold_fallback.
func (s *Service) Ask(ctx context.Context, in MailAskInput) (*MailAskResult, error) {
	if strings.TrimSpace(in.Question) == "" {
		return nil, errno.ValidationError.WithMessage("question must not be empty.")
	}
	mergedPayload, err := mergeBodyPayload(in.Payload, "question", in.Question, false)
	if err != nil {
		return nil, err
	}
	resolvedSwarm, err := routing.ResolveCallerSwarmID(ctx, s.db, in.FromSessionID, in.SwarmID, true)
	if err != nil {
		return nil, err
	}
	target, err := s.router.Resolve(ctx, routing.ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.To,
		CallerSessionID:       in.FromSessionID,
		WorktreeID:            ports.CleanOptionalText(in.WorktreeID),
		DedicatedSession:      false,
		InheritCallerWorktree: true,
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
	if in.Wait {
		w, broken, closed, regErr := s.waitMu.register(preMsgID, resolvedSwarm, in.FromSessionID, target.SessionID, ports.CleanOptionalText(in.CallerRunID), s.maxPendingWaiters)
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

	questionRow, err := s.createMessageRow(ctx, createMessageParams{
		messageID:     preMsgID,
		swarmID:       resolvedSwarm,
		fromSessionID: &in.FromSessionID,
		fromBotID:     in.FromBotID,
		toSessionID:   &target.SessionID,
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
	// Only attribute wokeRID as this Ask's woken run when the scheduler started
	// a fresh run or live-steered the active run. When wakeDisp is "queued",
	// wokeRID refers to the pre-existing unrelated busy run; using it for
	// timeout diagnostics would falsely blame the old run once it completes
	// while the queued wakeup run is still executing.
	var attributedWakeRunID *string
	if wakeDisp != nil && (*wakeDisp == "started" || *wakeDisp == "steered") {
		attributedWakeRunID = wokeRID
	}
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
	res, err := s.awaitHotReply(ctx, questionRow, waiter, in.Timeout)
	if err != nil {
		return nil, err
	}
	if res != nil && res.Status != MailAskReplied {
		// Use WithoutCancel so cancelled Ask calls still collect SQLite target diagnostics.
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

	if res.Status == MailAskTimeout {
		if hint := s.buildAskTimeoutUsageHint(ctx, targetSessionID, wokeRunID, questionMsgID, diag.State); hint != "" {
			res.UsageHint = &hint
		}
	}
}

func (s *Service) buildAskTimeoutUsageHint(
	ctx context.Context,
	targetSessionID string,
	wokeRunID *string,
	questionMsgID string,
	targetState string,
) string {
	if wokeRunID != nil && strings.TrimSpace(*wokeRunID) != "" {
		if status, finished := s.lookupTerminalRunStatus(ctx, strings.TrimSpace(*wokeRunID)); finished {
			return fmt.Sprintf(
				"Target session %s finished its woken run %s (status=%s) without calling 'ello mail reply --to-msg %s --body \"...\"'. Check its session or send a follow-up asking it to reply with --to-msg %s.",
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
	return ""
}

// Reply persists a reply to an existing question/handoff/task message, marks
// the original message consumed atomically, and wakes any waiting Ask caller.
func (s *Service) Reply(ctx context.Context, in MailReplyInput) (*MailSendResult, error) {
	if strings.TrimSpace(in.Body) == "" {
		return nil, errno.ValidationError.WithMessage("reply body must not be empty.")
	}
	original, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.ID.Eq(in.ReplyToMsgID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Bot message %q was not found.", in.ReplyToMsgID))
		}
		return nil, err
	}
	if err := verifyReplyScope(original, in.FromBotID, in.FromSessionID, in.ExpectedSwarmID); err != nil {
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
	replyRow, _, err := s.persistReplyAndConsumeOriginal(ctx, original, in, string(mergedPayload), nextHop)
	if err != nil {
		return nil, err
	}
	s.emitMailReplyActivity(ctx, original, in)

	if wokeRunID, hot := s.waitMu.wake(original.ID, replyRow); hot {
		disp := "hot_woken"
		return &MailSendResult{
			Message:             rowToBotMessageView(replyRow, s.redactor),
			WokeSessionID:       original.FromSessionID,
			WokeRunID:           wokeRunID,
			DeliveryDisposition: &disp,
		}, nil
	}

	if original.FromSessionID != nil {
		wokeSID, wokeRID, disp, updatedReply := s.deliverViaScheduler(ctx, replyRow)
		coldDisp := "cold_persisted"
		if disp != nil && *disp != "" {
			coldDisp = "cold_" + *disp
		}
		return &MailSendResult{
			Message:             rowToBotMessageView(updatedReply, s.redactor),
			WokeSessionID:       wokeSID,
			WokeRunID:           wokeRID,
			DeliveryDisposition: &coldDisp,
		}, nil
	}

	disp := "persisted"
	return &MailSendResult{
		Message:             rowToBotMessageView(replyRow, s.redactor),
		DeliveryDisposition: &disp,
	}, nil
}

// Inbox returns unconsumed messages addressed to the caller's session or Bot,
// optionally marking them consumed atomically.
func (s *Service) Inbox(ctx context.Context, in MailInboxInput) ([]BotMessageView, error) {
	boundSwarm, err := routing.FindSwarmIDForSession(ctx, s.db, in.SessionID)
	if err != nil {
		return nil, err
	}
	effSwarm := boundSwarm
	if in.SwarmID != nil && strings.TrimSpace(*in.SwarmID) != "" {
		reqSwarm := strings.TrimSpace(*in.SwarmID)
		if boundSwarm != "" && boundSwarm != reqSwarm {
			return nil, errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Session %q belongs to swarm %q, cannot read inbox for %q.", in.SessionID, boundSwarm, reqSwarm),
			)
		}
		effSwarm = reqSwarm
	}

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
	limit := ports.ClampLimit(in.Limit, 50, 200)

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("status IN ?", statusStrs).
		Where("(to_session_id = ? OR (to_session_id IS NULL AND to_bot_id = ?))", in.SessionID, in.BotID)
	if !includeQueued {
		db = db.Where("queued_at IS NULL")
	}
	if effSwarm != "" {
		db = db.Where("swarm_id = ?", effSwarm)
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
		// Anti-double-wake invariant: cancel any pending wake run_queue_item whose
		// linked messages were just consumed inline during the active turn.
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

// ListMessages returns an offset-paginated, redacted list of messages in a
// Swarm for GET /v1/swarms/:swarm_id/messages.
func (s *Service) ListMessages(ctx context.Context, in ListSwarmMessagesInput) (*SwarmMessageListResponse, error) {
	swarmID := strings.TrimSpace(in.SwarmID)
	if swarmID == "" {
		return nil, errno.InvalidRequest.WithMessage("swarm_id must not be empty.")
	}
	offset, err := ports.ParseOffsetCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	limit := ports.ClampLimit(in.Limit, 50, 200)

	q := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.SwarmID.Eq(swarmID))
	if in.ThreadID != nil && strings.TrimSpace(*in.ThreadID) != "" {
		q = q.Where(s.db.ReaderQuery.BotMessage.ThreadID.Eq(strings.TrimSpace(*in.ThreadID)))
	}
	if in.Kind != nil && *in.Kind != "" {
		if !isValidBotMessageKind(*in.Kind) {
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid message kind %q (allowed: status|broadcast|handoff|task|question|reply).", *in.Kind),
			)
		}
		q = q.Where(s.db.ReaderQuery.BotMessage.Kind.Eq(string(*in.Kind)))
	}
	if in.Status != nil && *in.Status != "" {
		if !isValidBotMessageStatus(*in.Status) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid message status %q.", *in.Status))
		}
		q = q.Where(s.db.ReaderQuery.BotMessage.Status.Eq(string(*in.Status)))
	}
	rows, err := q.Order(
		s.db.ReaderQuery.BotMessage.CreatedAt.Desc(),
		s.db.ReaderQuery.BotMessage.ID.Desc(),
	).Offset(offset).Limit(limit + 1).Find()
	if err != nil {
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

func resolveActiveRunID(callerRunID *string, sessionID string, sched ports.RunSchedulerPort) string {
	if callerRunID != nil && strings.TrimSpace(*callerRunID) != "" {
		return strings.TrimSpace(*callerRunID)
	}
	if sched != nil {
		return sched.ActiveRunID(sessionID)
	}
	return ""
}

// peerWaiter represents an in-flight blocking Ask awaiting a direct Reply.
type peerWaiter struct {
	questionMsgID   string
	swarmID         string
	callerSessionID string
	callerRunID     *string
	ch              chan *model.BotMessage
}

// mailboxWaitState maintains the in-memory hot-waiter map and directed
// wait-for graph (fromSessionID -> targetSessionID) used to detect mutual
// wait cycles before blocking.
type mailboxWaitState struct {
	mu           sync.Mutex
	waiters      map[string]*peerWaiter
	waitingEdges map[string]map[string]int
	closed       bool
	closedCh     chan struct{}
}

func newMailboxWaitState() mailboxWaitState {
	return mailboxWaitState{
		waiters:      make(map[string]*peerWaiter),
		waitingEdges: make(map[string]map[string]int),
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
	close(w.closedCh)
	w.mu.Unlock()
}

func (w *mailboxWaitState) register(
	questionMsgID, swarmID, fromSID, targetSID string,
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
		swarmID:         swarmID,
		callerSessionID: fromSID,
		callerRunID:     callerRunID,
		ch:              make(chan *model.BotMessage, 1),
	}
	w.waiters[questionMsgID] = pw
	edges, ok := w.waitingEdges[fromSID]
	if !ok {
		edges = make(map[string]int)
		w.waitingEdges[fromSID] = edges
	}
	edges[targetSID]++
	return pw, false, false, nil
}

func (w *mailboxWaitState) unregister(questionMsgID, fromSID, targetSID string) {
	w.mu.Lock()
	delete(w.waiters, questionMsgID)
	if edges, ok := w.waitingEdges[fromSID]; ok {
		edges[targetSID]--
		if edges[targetSID] <= 0 {
			delete(edges, targetSID)
		}
		if len(edges) == 0 {
			delete(w.waitingEdges, fromSID)
		}
	}
	w.mu.Unlock()
}

func (w *mailboxWaitState) wake(originalMsgID string, reply *model.BotMessage) (*string, bool) {
	w.mu.Lock()
	pw, ok := w.waiters[originalMsgID]
	if ok {
		delete(w.waiters, originalMsgID)
	}
	w.mu.Unlock()
	if !ok {
		return nil, false
	}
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

func (s *Service) awaitHotReply(
	ctx context.Context,
	questionRow *model.BotMessage,
	waiter *peerWaiter,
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
			// Always invoke ReacquireLLMSlot even if the caller run already exited or ctx cancelled
			// so the slot coordinator cleans up its released-slot entry without blocking on cancellation.
			if err := s.scheduler.ReacquireLLMSlot(ctx, *waiter.callerRunID, questionRow.ID, reacquireCount); err != nil &&
				!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				s.logger.Warn("mailbox: failed to reacquire LLM slot after hot wait", "run_id", *waiter.callerRunID, "err", err)
			}
		}
	}()

	timer := time.NewTimer(effTimeout)
	defer timer.Stop()

	select {
	case reply := <-waiter.ch:
		reacquireCount = 1
		return s.consumeAndReturnHotReply(ctx, questionRow, reply)
	case <-timer.C:
		// The request entered the normal hot-wait path (no mutual deadlock cycle),
		// so report wake_mode="hot" honestly when waiting times out.
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskTimeout,
			WakeMode: MailWakeHot,
		}, nil
	case <-ctx.Done():
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeHot,
		}, nil
	case <-s.waitMu.closedCh:
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeHot,
		}, nil
	}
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
