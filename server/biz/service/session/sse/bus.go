package sse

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

// BusOptions configures an EventBus.
type BusOptions struct {
	MaxReplay         int
	MaxSessions       int
	SubscriberBufSize int
	HeartbeatInterval time.Duration
	Redactor          *eventbus.SecretRedactor
	Clock             func() time.Time
	OnPublish         func(StreamEvent)
}

// EventBus implements per-session multiplexed SSE with a bounded 512-frame
// ring replay buffer, deterministic slow-consumer eviction, and periodic
// keep-alive heartbeats.
//
// Concurrency invariant: EventBus.mu is ALWAYS released before invoking
// Subscription.markClosed on evicted or closed subscribers and before invoking
// the optional OnPublish observer callback so callbacks never form a lock cycle.
type EventBus struct {
	mu                sync.Mutex
	maxReplay         int
	maxSessions       int
	subscriberBufSize int
	heartbeatInterval time.Duration
	redactor          *eventbus.SecretRedactor
	clock             func() time.Time

	onPublishMu sync.RWMutex
	onPublish   func(StreamEvent)

	nextSubID uint64
	channels  map[string]*sessionChannel
	lru       *list.List
	closed    bool
	done      chan struct{}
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
		onPublish:         opts.OnPublish,
		channels:          make(map[string]*sessionChannel),
		lru:               list.New(),
		done:              make(chan struct{}),
	}
}

// SetOnPublish attaches or replaces an optional observer invoked strictly after
// EventBus.mu is released for each published StreamEvent.
func (b *EventBus) SetOnPublish(fn func(StreamEvent)) {
	if b == nil {
		return
	}
	b.onPublishMu.Lock()
	b.onPublish = fn
	b.onPublishMu.Unlock()
}

func (b *EventBus) getOnPublish() func(StreamEvent) {
	if b == nil {
		return nil
	}
	b.onPublishMu.RLock()
	fn := b.onPublish
	b.onPublishMu.RUnlock()
	return fn
}

// Done returns a lifecycle channel closed when EventBus.Close is invoked.
func (b *EventBus) Done() <-chan struct{} {
	if b == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return b.done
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

// HasRedactor reports whether the bus is configured with a SecretRedactor so
// upstream sinks can rely on EventBus.Publish as the single redaction point.
func (b *EventBus) HasRedactor() bool {
	return b != nil && b.redactor != nil
}

// Publish is the single redaction and canonical JSON encoding point for
// session SSE events. It validates the event, scrubs Payload once when a
// redactor is configured, pre-encodes the immutable wire JSON envelope once,
// appends to the bounded 512-frame ring buffer, and fans out to subscribers.
// Saturated slow consumers are removed under lock and closed after releasing
// b.mu with a best-effort resync_required notice so clients know to resync.
func (b *EventBus) Publish(
	sessionID string,
	eventType EventType,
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
		RunID:     CloneStringPtr(runID),
		Payload:   encodedPayload,
		At:        dal.FormatISO(b.clock()),
	}
	if err := probe.Validate(); err != nil {
		return StreamEvent{}, err
	}
	if b.redactor != nil {
		probe.Payload = RedactEventPayload(b.redactor, probe.Payload)
		probe.redacted = true
	}

	type evictedSub struct {
		sub    *Subscription
		resync *ResyncEvent
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return StreamEvent{}, ErrSessionBusClosed
	}
	ch := b.getOrCreateChannelLocked(sessionID)
	ch.latestSeq++
	probe.Seq = ch.latestSeq
	if wireData, mErr := MarshalCanonicalJSONBytes(&probe); mErr == nil {
		probe.wireData = wireData
	}
	ch.appendRing(probe)

	var evicted []evictedSub
	for id, sub := range ch.subs {
		if !sub.tryEnqueue(probe) {
			delete(ch.subs, id)
			evicted = append(evicted, evictedSub{
				sub:    sub,
				resync: b.buildResyncEvent(sessionID, ch, ResyncSlowConsumer, nil),
			})
		}
	}
	b.mu.Unlock()

	for _, ev := range evicted {
		ev.sub.markClosedWithResync("slow_consumer", true, ev.resync)
	}
	if fn := b.getOnPublish(); fn != nil {
		fn(probe)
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

// StreamSSE streams an initial `: connected\n\n` handshake comment immediately
// after subscribing (ensuring 0ms HTTP 200 header flush), followed by any
// replayed frames, live events, and periodic `: ping\n\n` heartbeats until
// ctx cancels, writeFrame fails, or the subscription closes.
func (b *EventBus) StreamSSE(
	ctx context.Context,
	sessionID string,
	lastEventID string,
	writeFrame func(frame string) error,
) error {
	return b.StreamSSEFrames(ctx, sessionID, lastEventID, func(frame WireFrame) error {
		return writeFrame(frame.FormatWire())
	})
}

// StreamSSEFrames streams structured WireFrames directly to writeFrame without
// intermediate SSE string assembly or line splitting, emitting a best-effort
// resync_required frame when a slow consumer is evicted.
func (b *EventBus) StreamSSEFrames(
	ctx context.Context,
	sessionID string,
	lastEventID string,
	writeFrame func(frame WireFrame) error,
) error {
	sub, err := b.Subscribe(sessionID, lastEventID)
	if err != nil {
		return err
	}
	defer sub.Close()

	// Emit the connected comment strictly after Subscribe so clients receive
	// HTTP 200 headers immediately without missing events published after onOpen.
	if err := writeFrame(WireFrame{Comment: "connected"}); err != nil {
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
	writeFrame func(frame WireFrame) error,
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
		frame, err := item.EncodeWireFrame(b.redactor)
		if err != nil {
			return err
		}
		if err := writeFrame(frame); err != nil {
			return err
		}
	}
	return nil
}

func (b *EventBus) streamLiveSSE(
	ctx context.Context,
	sub *Subscription,
	writeFrame func(frame WireFrame) error,
) error {
	ticker := time.NewTicker(b.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-sub.done:
			if resync := sub.takeEvictResync(); resync != nil {
				if frame, err := (StreamItem{Resync: resync}).EncodeWireFrame(b.redactor); err == nil {
					_ = writeFrame(frame)
				}
			}
			return nil
		case <-ticker.C:
			if err := writeFrame(WireFrame{Comment: "ping"}); err != nil {
				return err
			}
		case ev := <-sub.ch:
			if ev.Seq <= sub.lastSeq {
				continue
			}
			sub.lastSeq = ev.Seq
			evCopy := ev
			frame, err := (StreamItem{Event: &evCopy}).EncodeWireFrame(b.redactor)
			if err != nil {
				return err
			}
			if err := writeFrame(frame); err != nil {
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
	if b.done != nil {
		close(b.done)
	}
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

// sessionChannel stores one session's circular replay buffer and live subscribers.
type sessionChannel struct {
	sessionID string
	lruElem   *list.Element
	latestSeq int64
	ring      []StreamEvent
	ringStart int
	ringLen   int
	subs      map[uint64]*Subscription
}

func newSessionChannel(sessionID string, maxReplay int) *sessionChannel {
	return &sessionChannel{
		sessionID: sessionID,
		ring:      make([]StreamEvent, maxReplay),
		subs:      make(map[uint64]*Subscription),
	}
}

func (c *sessionChannel) appendRing(ev StreamEvent) {
	capLen := len(c.ring)
	if c.ringLen < capLen {
		idx := (c.ringStart + c.ringLen) % capLen
		c.ring[idx] = ev
		c.ringLen++
		return
	}
	c.ring[c.ringStart] = ev
	c.ringStart = (c.ringStart + 1) % capLen
}

func (c *sessionChannel) oldestSeq() (int64, bool) {
	if c.ringLen == 0 {
		return 0, false
	}
	return c.ring[c.ringStart].Seq, true
}

func (c *sessionChannel) replayAfter(cursor int64) []StreamItem {
	out := make([]StreamItem, 0, c.ringLen)
	capLen := len(c.ring)
	for i := 0; i < c.ringLen; i++ {
		ev := c.ring[(c.ringStart+i)%capLen]
		if ev.Seq > cursor {
			evCopy := ev
			out = append(out, StreamItem{Event: &evCopy})
		}
	}
	return out
}

// Subscription represents one live subscriber on an EventBus.
// Its close path never calls back into EventBus while holding bus.mu.
type Subscription struct {
	bus       *EventBus
	sessionID string
	id        uint64
	ch        chan StreamEvent
	backlog   []StreamItem
	lastSeq   int64

	closeMu     sync.Mutex
	closed      bool
	evicted     bool
	closeReason string
	evictResync *ResyncEvent
	done        chan struct{}
}

// ID returns the unique subscriber identifier.
func (s *Subscription) ID() uint64 {
	return s.id
}

// CloseReason returns the reason the subscription closed or was evicted.
func (s *Subscription) CloseReason() string {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.closeReason
}

// Evicted reports whether this subscription was evicted as a slow consumer.
func (s *Subscription) Evicted() bool {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.evicted
}

// Done returns a channel closed when the subscription is closed or evicted.
func (s *Subscription) Done() <-chan struct{} {
	return s.done
}

// Next blocks until the next StreamItem is available, ctx cancels, or the
// subscription closes. It drains initial replay/resync backlog first and
// deduplicates any live frame already covered by replay.
func (s *Subscription) Next(ctx context.Context) (StreamItem, bool) {
	if len(s.backlog) > 0 {
		item := s.backlog[0]
		s.backlog = s.backlog[1:]
		if item.Event != nil && item.Event.Seq > s.lastSeq {
			s.lastSeq = item.Event.Seq
		}
		return item, true
	}
	for {
		select {
		case <-ctx.Done():
			return StreamItem{}, false
		case <-s.done:
			select {
			case ev := <-s.ch:
				if ev.Seq <= s.lastSeq {
					continue
				}
				s.lastSeq = ev.Seq
				evCopy := ev
				return StreamItem{Event: &evCopy}, true
			default:
				if resync := s.takeEvictResync(); resync != nil {
					return StreamItem{Resync: resync}, true
				}
				return StreamItem{}, false
			}
		case ev := <-s.ch:
			if ev.Seq <= s.lastSeq {
				continue
			}
			s.lastSeq = ev.Seq
			evCopy := ev
			return StreamItem{Event: &evCopy}, true
		}
	}
}

// Close detaches the subscription from the bus and signals Done idempotently.
func (s *Subscription) Close() {
	s.markClosed("client_closed", false)
	s.bus.removeSubscriber(s.sessionID, s.id)
}

func (s *Subscription) markClosed(reason string, evicted bool) {
	s.markClosedWithResync(reason, evicted, nil)
}

func (s *Subscription) markClosedWithResync(reason string, evicted bool, resync *ResyncEvent) {
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return
	}
	s.closed = true
	s.evicted = evicted
	s.closeReason = reason
	s.evictResync = resync
	close(s.done)
	s.closeMu.Unlock()
}

func (s *Subscription) takeEvictResync() *ResyncEvent {
	s.closeMu.Lock()
	resync := s.evictResync
	s.evictResync = nil
	s.closeMu.Unlock()
	return resync
}

func (s *Subscription) tryEnqueue(ev StreamEvent) bool {
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return true
	}
	s.closeMu.Unlock()

	select {
	case s.ch <- ev:
		return true
	default:
		return false
	}
}
