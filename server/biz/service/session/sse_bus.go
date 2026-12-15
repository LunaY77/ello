package session

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// SSEEventType enumerates all canonical single-session SSE event types
// covering RT-SSE-S-001 through RT-SSE-S-019.
type SSEEventType string

// Canonical single-session SSE event types aligned with legacy session_models.py.
const (
	EventRunState               SSEEventType = "run.state"
	EventTextDelta              SSEEventType = "text.delta"
	EventThinkingDelta          SSEEventType = "thinking.delta"
	EventToolStarted            SSEEventType = "tool.started"
	EventToolDelta              SSEEventType = "tool.delta"
	EventToolFinished           SSEEventType = "tool.finished"
	EventApprovalRequested      SSEEventType = "approval.requested"
	EventApprovalResolved       SSEEventType = "approval.resolved"
	EventContextUpdated         SSEEventType = "context.updated"
	EventSubagentStarted        SSEEventType = "subagent.started"
	EventSubagentProgress       SSEEventType = "subagent.progress"
	EventSubagentCompleted      SSEEventType = "subagent.completed"
	EventQueueUpdated           SSEEventType = "queue.updated"
	EventBrowserAgentCursor     SSEEventType = "browser.agent_cursor"
	EventBrowserHandoffRequired SSEEventType = "browser.handoff_required"
	EventWorkbenchCommand       SSEEventType = "workbench.command"
	EventSuggestionGenerated    SSEEventType = "suggestion.generated"
	EventSystemNotice           SSEEventType = "system.notice"
	EventError                  SSEEventType = "error"
	EventResyncRequired         SSEEventType = "resync_required"
)

// ResyncReason explains why a session SSE stream requires client resync.
type ResyncReason string

// Supported RT-SSE-S-020 resync_required reasons.
const (
	ResyncCursorEvicted ResyncReason = "cursor_evicted"
	ResyncCursorAhead   ResyncReason = "cursor_ahead"
	ResyncInvalidCursor ResyncReason = "invalid_cursor"
)

// Default session SSE bus capacities and heartbeat interval.
const (
	DefaultSessionReplayCapacity = 512
	DefaultMaxTrackedSessions    = 1024
	DefaultSubscriberQueueSize   = 256
	SSEHeartbeatFrame            = ": ping\n\n"
)

// ErrSessionBusClosed indicates an operation against a closed SessionEventBus.
var ErrSessionBusClosed = errors.New("session event bus is closed")

var validHandoffReasons = map[string]struct{}{
	"passkey":    {},
	"captcha":    {},
	"login":      {},
	"payment":    {},
	"permission": {},
	"other":      {},
}

var validSessionEventTypes = map[SSEEventType]struct{}{
	EventRunState:               {},
	EventTextDelta:              {},
	EventThinkingDelta:          {},
	EventToolStarted:            {},
	EventToolDelta:              {},
	EventToolFinished:           {},
	EventApprovalRequested:      {},
	EventApprovalResolved:       {},
	EventContextUpdated:         {},
	EventSubagentStarted:        {},
	EventSubagentProgress:       {},
	EventSubagentCompleted:      {},
	EventQueueUpdated:           {},
	EventBrowserAgentCursor:     {},
	EventBrowserHandoffRequired: {},
	EventWorkbenchCommand:       {},
	EventSuggestionGenerated:    {},
	EventSystemNotice:           {},
	EventError:                  {},
}

// StreamEvent is the strongly-typed envelope emitted on Channel 2 session SSE.
type StreamEvent struct {
	Seq       int64          `json:"seq"`
	Event     SSEEventType   `json:"event"`
	SessionID string         `json:"session_id"`
	Harness   HarnessID      `json:"harness"`
	RunID     *string        `json:"run_id"`
	Payload   map[string]any `json:"payload"`
	At        string         `json:"at"`
}

// ResyncEvent is emitted when a Last-Event-ID cursor is invalid, ahead, or evicted.
type ResyncEvent struct {
	Event              SSEEventType `json:"event"`
	SessionID          string       `json:"session_id"`
	Reason             ResyncReason `json:"reason"`
	RequestedSeq       *int64       `json:"requested_seq"`
	OldestAvailableSeq *int64       `json:"oldest_available_seq"`
	LatestSeq          int64        `json:"latest_seq"`
	At                 string       `json:"at"`
}

// StreamItem holds either a normal StreamEvent or a ResyncEvent.
type StreamItem struct {
	Event  *StreamEvent
	Resync *ResyncEvent
}

// Validate checks StreamEvent invariants, including the browser_tab_id contract.
func (e *StreamEvent) Validate() error {
	if e == nil {
		return errno.ValidationError.WithMessage("session stream event must not be nil")
	}
	if strings.TrimSpace(e.SessionID) == "" {
		return errno.ValidationError.WithMessage("session_id must not be empty")
	}
	if _, ok := validSessionEventTypes[e.Event]; !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("unsupported session event type %q", e.Event))
	}
	if !IsValidHarnessID(string(e.Harness)) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("unsupported harness %q", e.Harness))
	}
	return validateBrowserEventPayload(e.Event, e.Payload)
}

func validateBrowserEventPayload(ev SSEEventType, payload map[string]any) error {
	if ev != EventBrowserAgentCursor && ev != EventBrowserHandoffRequired {
		return nil
	}
	if payload == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("%s payload requires non-empty browser_tab_id", ev))
	}
	if _, forbidden := payload["browser_page_id"]; forbidden {
		return errno.ValidationError.WithMessage("use 'browser_tab_id' instead of forbidden 'browser_page_id'")
	}
	tabID, ok := payload["browser_tab_id"].(string)
	if !ok || strings.TrimSpace(tabID) == "" {
		return errno.ValidationError.WithMessage(fmt.Sprintf("%s payload requires non-empty browser_tab_id", ev))
	}
	if ev == EventBrowserHandoffRequired {
		reason, _ := payload["reason"].(string)
		if _, allowed := validHandoffReasons[reason]; !allowed {
			return errno.ValidationError.WithMessage(fmt.Sprintf("invalid browser handoff reason %q", reason))
		}
	}
	return nil
}

// FormatSSE encodes a StreamItem into wire SSE format (`id:`, `event:`, `data:`)
// with optional SecretRedactor scrubbing and canonical non-HTML-escaped JSON.
func (it StreamItem) FormatSSE(redactor *eventbus.SecretRedactor) (string, error) {
	if it.Resync != nil {
		raw, err := marshalCanonicalJSON(it.Resync)
		if err != nil {
			return "", fmt.Errorf("marshal resync event: %w", err)
		}
		if redactor != nil {
			raw = redactor.RedactText(raw)
		}
		return fmt.Sprintf("event: %s\ndata: %s\n\n", it.Resync.Event, raw), nil
	}
	if it.Event == nil {
		return "", errno.InternalError.WithMessage("empty session stream item")
	}
	evCopy := *it.Event
	if redactor != nil && evCopy.Payload != nil {
		if cleaned, ok := redactor.RedactValue(evCopy.Payload, nil, nil).(map[string]any); ok {
			evCopy.Payload = cleaned
		}
	}
	raw, err := marshalCanonicalJSON(&evCopy)
	if err != nil {
		return "", fmt.Errorf("marshal session stream event: %w", err)
	}
	if redactor != nil {
		raw = redactor.RedactText(raw)
	}
	return fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", evCopy.Seq, evCopy.Event, raw), nil
}

func marshalCanonicalJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// BusOptions configures an EventBus.
type BusOptions struct {
	MaxReplay         int
	MaxSessions       int
	SubscriberBufSize int
	HeartbeatInterval time.Duration
	Redactor          *eventbus.SecretRedactor
	Clock             func() time.Time
}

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
// Its close path NEVER calls back into EventBus while holding bus.mu.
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
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return
	}
	s.closed = true
	s.evicted = evicted
	s.closeReason = reason
	close(s.done)
	s.closeMu.Unlock()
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

// EventBus implements Channel 2 per-session multiplexed SSE with a
// bounded 512-frame ring replay buffer, deterministic slow-consumer eviction
// (unlocking bus.mu before closing evicted subscribers), and 15s heartbeats.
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

// Publish validates and publishes a typed StreamEvent to sessionID, appending
// it to the bounded 512-frame ring buffer and fanning out to subscribers.
// Any saturated slow consumers are removed under lock and closed AFTER
// releasing b.mu to guarantee zero self-deadlock.
func (b *EventBus) Publish(
	sessionID string,
	eventType SSEEventType,
	harness HarnessID,
	runID *string,
	payload map[string]any,
) (StreamEvent, error) {
	copiedPayload := clonePayloadMap(payload)
	probe := StreamEvent{
		Seq:       1,
		Event:     eventType,
		SessionID: sessionID,
		Harness:   harness,
		RunID:     cloneStringPtr(runID),
		Payload:   copiedPayload,
		At:        dal.FormatISO(b.clock()),
	}
	if err := probe.Validate(); err != nil {
		return StreamEvent{}, err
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

// StreamSSE streams formatted SSE frames and periodic `: ping\n\n` heartbeats
// (15s default, RT-SSE-S-021) to writeFrame until ctx cancels, writeFrame fails,
// or the subscription closes.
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
// AFTER releasing b.mu.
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
// AFTER releasing b.mu.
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

func parseLastEventID(raw string) (seq int64, present bool, valid bool) {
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

func clonePayloadMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
