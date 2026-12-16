package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// MailboxOption customizes optional dependencies on MailboxService.
type MailboxOption func(*MailboxService)

// WithMailboxScheduler attaches a RunSchedulerPort for waking recipients.
func WithMailboxScheduler(sched RunSchedulerPort) MailboxOption {
	return func(s *MailboxService) { s.scheduler = sched }
}

// WithMailboxEvents attaches an EventPublisher for bot.message_* broadcasts.
func WithMailboxEvents(pub EventPublisher) MailboxOption {
	return func(s *MailboxService) { s.events = pub }
}

// WithMailboxRedactor overrides the default SecretRedactor on MailboxService.
func WithMailboxRedactor(r SecretRedactor) MailboxOption {
	return func(s *MailboxService) {
		if r != nil {
			s.redactor = r
		}
	}
}

// WithMailboxRouter shares an existing ScopedBotRouter with SwarmService.
func WithMailboxRouter(r *ScopedBotRouter) MailboxOption {
	return func(s *MailboxService) {
		if r != nil {
			s.router = r
		}
	}
}

// WithMailboxTimeouts overrides the default hot-wait timeout and thread hop cap.
func WithMailboxTimeouts(hotWait time.Duration, maxWaiters, maxHops int) MailboxOption {
	return func(s *MailboxService) {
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

type peerWaiter struct {
	questionMsgID   string
	swarmID         string
	callerSessionID string
	callerRunID     *string
	ch              chan *model.BotMessage
}

// MailboxService implements persistent Bot-to-Bot messaging, event-driven
// race-free blocking Ask/Reply wakeup, hop/dedupe/deadlock guards, and Outbox
// broadcasting.
type MailboxService struct {
	db                *dal.DBPair
	router            *ScopedBotRouter
	scheduler         RunSchedulerPort
	events            EventPublisher
	redactor          SecretRedactor
	hotWaitDefault    time.Duration
	maxPendingWaiters int
	maxThreadHops     int

	waitMu mailboxWaitState
}

// NewMailboxService constructs a MailboxService backed by db.
func NewMailboxService(db *dal.DBPair, opts ...MailboxOption) (*MailboxService, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	s := &MailboxService{
		db:                db,
		router:            NewScopedBotRouter(db),
		redactor:          eventbus.NewSecretRedactor(),
		hotWaitDefault:    DefaultHotWaitTimeout,
		maxPendingWaiters: DefaultMaxPendingWaiters,
		maxThreadHops:     DefaultMaxThreadHops,
		waitMu:            newMailboxWaitState(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// PendingWaiterCount returns the number of active blocking Ask waiters.
func (s *MailboxService) PendingWaiterCount() int {
	return s.waitMu.count()
}

// Close idempotently cancels all pending Ask waiters so shutdown leaves zero
// blocked goroutines.
func (s *MailboxService) Close() {
	s.waitMu.close()
}

// Send persists a Bot Mailbox message with anti-loop gates (silent status
// messages, thread hop ceiling, and same-turn SHA-256 deduplication).
func (s *MailboxService) Send(ctx context.Context, in MailSendInput) (*MailSendResult, error) {
	kind := in.Kind
	if kind == "" {
		kind = BotMessageKindStatus
	}
	if !isValidBotMessageKind(kind) {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid message kind %q.", kind))
	}
	mergedPayload, err := mergeBodyPayload(in.Payload, "body", in.Body, true)
	if err != nil {
		return nil, err
	}
	resolvedSwarm, err := ResolveCallerSwarmID(ctx, s.db, in.FromSessionID, in.SwarmID, true)
	if err != nil {
		return nil, err
	}
	target, err := s.router.Resolve(ctx, ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.To,
		CallerSessionID:       in.FromSessionID,
		WorktreeID:            cleanOptionalText(in.WorktreeID),
		DedicatedSession:      false,
		InheritCallerWorktree: true,
	})
	if err != nil {
		return nil, err
	}

	threadID := cleanOptionalText(in.ThreadID)
	hopCount, err := s.computeSendHop(ctx, threadID, kind)
	if err != nil {
		return nil, err
	}
	activeRunID := resolveActiveRunID(in.CallerRunID, in.FromSessionID, s.scheduler)
	dedupeKey := computeMailDedupeKey(in.FromSessionID, target.SessionID, string(kind), activeRunID, cleanOptionalText(in.DispatchID), threadID, mergedPayload)
	if dup, found, dErr := s.findByDedupeKey(ctx, dedupeKey, activeRunID == ""); dErr != nil {
		return nil, dErr
	} else if found {
		disp := "deduplicated"
		return &MailSendResult{Message: rowToBotMessageView(dup, s.redactor), DeliveryDisposition: &disp}, nil
	}

	awaits := int64(0)
	if kindAwaitsAnswer(kind) {
		awaits = 1
	}
	row, err := s.createMessageRow(ctx, createMessageParams{
		swarmID:       resolvedSwarm,
		fromSessionID: &in.FromSessionID,
		fromBotID:     in.FromBotID,
		toSessionID:   &target.SessionID,
		toBotID:       target.BotID,
		threadID:      threadID,
		kind:          kind,
		payloadJSON:   string(mergedPayload),
		dispatchID:    cleanOptionalText(in.DispatchID),
		traceparent:   cleanOptionalText(in.Traceparent),
		tracestate:    cleanOptionalText(in.Tracestate),
		hopCount:      hopCount,
		dedupeKey:     &dedupeKey,
		awaitsAnswer:  awaits,
	})
	if err != nil {
		return nil, err
	}
	publishBotMessageEvent(s.events, s.redactor, row, true)
	return s.deliverSendResult(ctx, kind, in.WakeTarget, row), nil
}

func (s *MailboxService) computeSendHop(ctx context.Context, threadID *string, kind BotMessageKind) (int64, error) {
	if threadID == nil || kind == BotMessageKindStatus {
		return 0, nil
	}
	maxHop, err := s.maxHopInThread(ctx, *threadID)
	if err != nil {
		return 0, err
	}
	hop := maxHop + 1
	if int(hop) > s.maxThreadHops {
		return 0, hopLimitExceededErr(*threadID, hop, s.maxThreadHops)
	}
	return hop, nil
}

func (s *MailboxService) deliverSendResult(ctx context.Context, kind BotMessageKind, wake bool, row *model.BotMessage) *MailSendResult {
	var (
		wokeSID *string
		wokeRID *string
		disp    *string
	)
	if kind == BotMessageKindStatus {
		d := "silent_persisted"
		disp = &d
	} else if wake {
		wokeSID, wokeRID, disp, row = s.deliverViaScheduler(ctx, row)
	}
	return &MailSendResult{
		Message:             rowToBotMessageView(row, s.redactor),
		WokeSessionID:       wokeSID,
		WokeRunID:           wokeRID,
		DeliveryDisposition: disp,
	}
}

// Ask sends a question message to a peer Bot. When Wait is true, it registers
// an event-driven waiter BEFORE persisting or delivering the question so a
// fast concurrent Reply can never lose its wakeup signal.
func (s *MailboxService) Ask(ctx context.Context, in MailAskInput) (*MailAskResult, error) {
	if strings.TrimSpace(in.Question) == "" {
		return nil, errno.ValidationError.WithMessage("question must not be empty.")
	}
	mergedPayload, err := mergeBodyPayload(in.Payload, "question", in.Question, false)
	if err != nil {
		return nil, err
	}
	resolvedSwarm, err := ResolveCallerSwarmID(ctx, s.db, in.FromSessionID, in.SwarmID, true)
	if err != nil {
		return nil, err
	}
	target, err := s.router.Resolve(ctx, ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.To,
		CallerSessionID:       in.FromSessionID,
		WorktreeID:            cleanOptionalText(in.WorktreeID),
		DedicatedSession:      false,
		InheritCallerWorktree: true,
	})
	if err != nil {
		return nil, err
	}

	threadID, hopCount, err := s.resolveAskThreadAndHop(ctx, cleanOptionalText(in.ThreadID))
	if err != nil {
		return nil, err
	}
	preMsgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, err
	}

	// Register the hot waiter BEFORE writing to SQLite or waking the peer so
	// an immediate concurrent Reply always finds the waiter channel.
	var (
		waiter         *peerWaiter
		deadlockBroken bool
	)
	if in.Wait {
		w, broken, regErr := s.waitMu.register(preMsgID, resolvedSwarm, in.FromSessionID, target.SessionID, cleanOptionalText(in.CallerRunID), s.maxPendingWaiters)
		if regErr != nil {
			return nil, regErr
		}
		waiter = w
		deadlockBroken = broken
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
		dispatchID:    cleanOptionalText(in.DispatchID),
		traceparent:   cleanOptionalText(in.Traceparent),
		tracestate:    cleanOptionalText(in.Tracestate),
		hopCount:      hopCount,
		awaitsAnswer:  1,
	})
	if err != nil {
		return nil, err
	}
	publishBotMessageEvent(s.events, s.redactor, questionRow, true)
	_, _, _, questionRow = s.deliverViaScheduler(ctx, questionRow)

	if deadlockBroken {
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskPending,
			WakeMode: MailWakeColdFallback,
		}, nil
	}
	if !in.Wait || waiter == nil {
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskPending,
			WakeMode: MailWakeNone,
		}, nil
	}
	return s.awaitHotReply(ctx, questionRow, waiter, in.Timeout)
}

// Reply persists a reply to an existing question/handoff/task message, marks
// the original message consumed atomically, and wakes any waiting Ask caller.
func (s *MailboxService) Reply(ctx context.Context, in MailReplyInput) (*MailSendResult, error) {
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
	replyRow, consumedOrig, err := s.persistReplyAndConsumeOriginal(ctx, original, in, string(mergedPayload), nextHop)
	if err != nil {
		return nil, err
	}
	publishBotMessageEvent(s.events, s.redactor, consumedOrig, false)
	publishBotMessageEvent(s.events, s.redactor, replyRow, true)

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

func (s *MailboxService) resolveAskThreadAndHop(ctx context.Context, threadID *string) (*string, int64, error) {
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

func resolveActiveRunID(callerRunID *string, sessionID string, sched RunSchedulerPort) string {
	if callerRunID != nil && strings.TrimSpace(*callerRunID) != "" {
		return strings.TrimSpace(*callerRunID)
	}
	if sched != nil {
		return sched.ActiveRunID(sessionID)
	}
	return ""
}
