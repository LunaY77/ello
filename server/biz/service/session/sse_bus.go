package session

import (
	"container/list"
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// SSEConnectedFrame is emitted immediately after subscribing to flush HTTP
// response headers before waiting for backlog or periodic keep-alive heartbeats.
const SSEConnectedFrame = ": connected\n\n"

// BusOptions configures an EventBus.
type BusOptions struct {
	MaxReplay         int
	MaxSessions       int
	SubscriberBufSize int
	HeartbeatInterval time.Duration
	Redactor          *eventbus.SecretRedactor
	Clock             func() time.Time
}

// EventBus implements per-session multiplexed SSE with a bounded 512-frame
// ring replay buffer, deterministic slow-consumer eviction (unlocking bus.mu
// before closing evicted subscribers), and periodic keep-alive heartbeats.
type EventBus struct {
	mu                sync.Mutex
	maxReplay         int
	maxSessions       int
	subscriberBufSize int
	heartbeatInterval time.Duration
	redactor          *eventbus.SecretRedactor
	clock             func() time.Time

	nextSubID uint64
	channels  map[string]*sessionChannel
	lru       *list.List
	closed    bool
}

// NewEventBus constructs an EventBus with sensible defaults.
func NewEventBus(opts BusOptions) *EventBus {
	if opts.MaxReplay < 1 {
		opts.MaxReplay = DefaultSessionReplayCapacity
	}
	if opts.MaxSessions < 1 {
		opts.MaxSessions = DefaultMaxTrackedSessions
	}
	if opts.SubscriberBufSize < 1 {
		opts.SubscriberBufSize = DefaultSubscriberQueueSize
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = constants.DefaultSSEHeartbeatInterval
	}
	if opts.Clock == nil {
		opts.Clock = func() time.Time { return time.Now().UTC() }
	}
	return &EventBus{
		maxReplay:         opts.MaxReplay,
		maxSessions:       opts.MaxSessions,
		subscriberBufSize: opts.SubscriberBufSize,
		heartbeatInterval: opts.HeartbeatInterval,
		redactor:          opts.Redactor,
		clock:             opts.Clock,
		channels:          make(map[string]*sessionChannel),
		lru:               list.New(),
	}
}

// IsClosed reports whether the bus has been closed.
func (b *EventBus) IsClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// LatestSeq returns the highest sequence number published for sessionID (0 if none).
func (b *EventBus) LatestSeq(sessionID string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.channels[sessionID]; ok {
		return ch.latestSeq
	}
	return 0
}

// SubscriberCount returns the active subscriber count for sessionID.
func (b *EventBus) SubscriberCount(sessionID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.channels[sessionID]; ok {
		return len(ch.subs)
	}
	return 0
}

// Publish validates and publishes a typed StreamEvent to sessionID, encoding
// payload once into canonical JSON, appending to the bounded 512-frame ring
// buffer, and fanning out to subscribers. Any saturated slow consumers are
// removed under lock and closed after releasing b.mu to guarantee zero deadlock.
func (b *EventBus) Publish(
	sessionID string,
	eventType SSEEventType,
	harness HarnessID,
	runID *string,
	payload any,
) (StreamEvent, error) {
	encodedPayload, err := NormalizeEventPayload(payload)
	if err != nil {
		return StreamEvent{}, err
	}
	probe := StreamEvent{
		Seq:       1,
		Event:     eventType,
		SessionID: sessionID,
		Harness:   harness,
		RunID:     cloneStringPtr(runID),
		Payload:   encodedPayload,
		At:        dal.FormatISO(b.clock()),
	}
	if err := probe.Validate(); err != nil {
		return StreamEvent{}, err
	}
	if b.redactor != nil {
		probe.Payload = RedactEventPayload(b.redactor, probe.Payload)
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return StreamEvent{}, ErrSessionBusClosed
	}
	ch := b.getOrCreateChannelLocked(sessionID)
	ch.latestSeq++
	probe.Seq = ch.latestSeq
	ch.appendRing(probe)

	var evicted []*Subscription
	for id, sub := range ch.subs {
		if !sub.tryEnqueue(probe) {
			delete(ch.subs, id)
			evicted = append(evicted, sub)
		}
	}
	b.mu.Unlock()

	for _, sub := range evicted {
		sub.markClosed("slow_consumer", true)
	}
	return probe, nil
}

// Subscribe attaches a live subscriber to sessionID with optional Last-Event-ID
// replay or resync_required notification.
func (b *EventBus) Subscribe(sessionID, lastEventID string) (*Subscription, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errno.ValidationError.WithMessage("session_id must not be empty")
	}

	b.mu.Lock()
	b.nextSubID++
	subID := b.nextSubID
	sub := &Subscription{
		bus:       b,
		sessionID: sessionID,
		id:        subID,
		ch:        make(chan StreamEvent, b.subscriberBufSize),
		done:      make(chan struct{}),
	}
	if b.closed {
		b.mu.Unlock()
		sub.markClosed("hub_closed", false)
		return sub, nil
	}
	ch := b.getOrCreateChannelLocked(sessionID)
	backlog, baselineSeq := b.buildInitialBacklogLocked(sessionID, ch, lastEventID)
	sub.backlog = backlog
	sub.lastSeq = baselineSeq
	ch.subs[subID] = sub
	b.mu.Unlock()
	return sub, nil
}

// StreamSSE streams an initial `: connected\n\n` handshake comment, formatted
// SSE frames, and periodic `: ping\n\n` heartbeats (15s default) to writeFrame
// until ctx cancels, writeFrame fails, or the subscription closes.
func (b *EventBus) StreamSSE(
	ctx context.Context,
	sessionID string,
	lastEventID string,
	writeFrame func(frame string) error,
) error {
	sub, err := b.Subscribe(sessionID, lastEventID)
	if err != nil {
		return err
	}
	defer sub.Close()

	// Emit the connected comment strictly after Subscribe so clients receive
	// HTTP 200 headers immediately without missing events published after onOpen.
	if err := writeFrame(SSEConnectedFrame); err != nil {
		return err
	}

	if err := b.drainBacklogSSE(ctx, sub, writeFrame); err != nil {
		return err
	}
	return b.streamLiveSSE(ctx, sub, writeFrame)
}

func (b *EventBus) drainBacklogSSE(
	ctx context.Context,
	sub *Subscription,
	writeFrame func(frame string) error,
) error {
	for len(sub.backlog) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := sub.backlog[0]
		sub.backlog = sub.backlog[1:]
		if item.Event != nil && item.Event.Seq > sub.lastSeq {
			sub.lastSeq = item.Event.Seq
		}
		wire, err := item.FormatSSE(b.redactor)
		if err != nil {
			return err
		}
		if err := writeFrame(wire); err != nil {
			return err
		}
	}
	return nil
}

func (b *EventBus) streamLiveSSE(
	ctx context.Context,
	sub *Subscription,
	writeFrame func(frame string) error,
) error {
	ticker := time.NewTicker(b.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-sub.done:
			return nil
		case <-ticker.C:
			if err := writeFrame(SSEHeartbeatFrame); err != nil {
				return err
			}
		case ev := <-sub.ch:
			if ev.Seq <= sub.lastSeq {
				continue
			}
			sub.lastSeq = ev.Seq
			evCopy := ev
			wire, err := (StreamItem{Event: &evCopy}).FormatSSE(b.redactor)
			if err != nil {
				return err
			}
			if err := writeFrame(wire); err != nil {
				return err
			}
		}
	}
}

// ClearSession removes sessionID's channel and closes its active subscribers
// after releasing b.mu.
func (b *EventBus) ClearSession(sessionID string) {
	b.mu.Lock()
	ch, ok := b.channels[sessionID]
	if !ok {
		b.mu.Unlock()
		return
	}
	delete(b.channels, sessionID)
	if ch.lruElem != nil {
		b.lru.Remove(ch.lruElem)
	}
	subs := make([]*Subscription, 0, len(ch.subs))
	for _, sub := range ch.subs {
		subs = append(subs, sub)
	}
	clear(ch.subs)
	b.mu.Unlock()

	for _, sub := range subs {
		sub.markClosed("session_cleared", false)
	}
}

// Close closes the bus idempotently and terminates all active subscriptions
// after releasing b.mu.
func (b *EventBus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	var subs []*Subscription
	for _, ch := range b.channels {
		for _, sub := range ch.subs {
			subs = append(subs, sub)
		}
		clear(ch.subs)
	}
	clear(b.channels)
	b.lru.Init()
	b.mu.Unlock()

	for _, sub := range subs {
		sub.markClosed("hub_closed", false)
	}
}

func (b *EventBus) removeSubscriber(sessionID string, subID uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch, ok := b.channels[sessionID]
	if !ok {
		return
	}
	delete(ch.subs, subID)
	if len(ch.subs) == 0 && ch.ringLen == 0 {
		delete(b.channels, sessionID)
		if ch.lruElem != nil {
			b.lru.Remove(ch.lruElem)
		}
		return
	}
	b.evictIdleSessionsLocked()
}

func (b *EventBus) getOrCreateChannelLocked(sessionID string) *sessionChannel {
	if ch, ok := b.channels[sessionID]; ok {
		b.lru.MoveToBack(ch.lruElem)
		return ch
	}
	ch := newSessionChannel(sessionID, b.maxReplay)
	ch.lruElem = b.lru.PushBack(ch)
	b.channels[sessionID] = ch
	b.evictIdleSessionsLocked()
	return ch
}

func (b *EventBus) evictIdleSessionsLocked() {
	if len(b.channels) <= b.maxSessions {
		return
	}
	for elem := b.lru.Front(); elem != nil && len(b.channels) > b.maxSessions; {
		next := elem.Next()
		ch, _ := elem.Value.(*sessionChannel)
		if ch != nil && len(ch.subs) == 0 {
			b.lru.Remove(elem)
			delete(b.channels, ch.sessionID)
		}
		elem = next
	}
}

func (b *EventBus) buildInitialBacklogLocked(
	sessionID string,
	ch *sessionChannel,
	lastEventID string,
) ([]StreamItem, int64) {
	cursor, present, valid := parseLastEventID(lastEventID)
	if !valid {
		return []StreamItem{{Resync: b.buildResyncEvent(sessionID, ch, ResyncInvalidCursor, nil)}}, ch.latestSeq
	}
	if !present {
		return nil, ch.latestSeq
	}
	if cursor > ch.latestSeq {
		return []StreamItem{{Resync: b.buildResyncEvent(sessionID, ch, ResyncCursorAhead, &cursor)}}, ch.latestSeq
	}
	if cursor == ch.latestSeq {
		return nil, cursor
	}
	oldest, hasRing := ch.oldestSeq()
	if !hasRing || oldest > cursor+1 {
		return []StreamItem{{Resync: b.buildResyncEvent(sessionID, ch, ResyncCursorEvicted, &cursor)}}, ch.latestSeq
	}
	return ch.replayAfter(cursor), cursor
}

func (b *EventBus) buildResyncEvent(
	sessionID string,
	ch *sessionChannel,
	reason ResyncReason,
	requestedSeq *int64,
) *ResyncEvent {
	var oldestPtr *int64
	if oldest, ok := ch.oldestSeq(); ok {
		oldestPtr = &oldest
	}
	var reqCopy *int64
	if requestedSeq != nil {
		v := *requestedSeq
		reqCopy = &v
	}
	return &ResyncEvent{
		Event:              EventResyncRequired,
		SessionID:          sessionID,
		Reason:             reason,
		RequestedSeq:       reqCopy,
		OldestAvailableSeq: oldestPtr,
		LatestSeq:          ch.latestSeq,
		At:                 dal.FormatISO(b.clock()),
	}
}

func parseLastEventID(raw string) (seq int64, present, valid bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, true
	}
	val, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || val < 0 {
		return 0, true, false
	}
	return val, true, true
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
