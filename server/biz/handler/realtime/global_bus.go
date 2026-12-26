package realtime

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultMaxReplay              = 1024
	defaultSubscriberQueueSize    = 256
	defaultRunActivityMinInterval = 1500 * time.Millisecond
	maxTrackedRunActivityStates   = 4096
)

// RunActivityPayload is the throttled, secret-redacted Global SSE payload
// emitted for event="run.activity" purely in memory without writing to
// SQLite change_events.
type RunActivityPayload struct {
	BotID           string  `json:"bot_id"`
	SessionID       string  `json:"session_id"`
	ParentSessionID *string `json:"parent_session_id"`
	RunID           string  `json:"run_id"`
	Status          string  `json:"status"`
	CurrentActivity string  `json:"current_activity"`
}

type runActivityThrottleState struct {
	lastSentAt time.Time
	status     string
	activity   string
}

// GlobalDeltaEvent represents a monotonic control-plane delta emitted on
// GET /v1/events/stream (e.g. entity="device"|"host_bridge"|"settings").
type GlobalDeltaEvent struct {
	Seq      int64             `json:"seq"`
	Event    string            `json:"event"`
	Entity   string            `json:"entity"`
	EntityID string            `json:"entity_id"`
	Op       string            `json:"op"`
	Revision *int64            `json:"revision,omitempty"`
	Payload  json.RawMessage   `json:"payload"`
	Scope    map[string]string `json:"scope"`
	At       string            `json:"at"`
}

// ResyncRequiredEvent instructs a Global SSE client to perform a full state
// refresh when its Last-Event-ID cursor is evicted, ahead, invalid, or when
// the subscriber is evicted for backpressure. It is emitted without an SSE id:.
type ResyncRequiredEvent struct {
	Event              string `json:"event"`
	Reason             string `json:"reason"`
	RequestedSeq       *int64 `json:"requested_seq,omitempty"`
	OldestAvailableSeq *int64 `json:"oldest_available_seq,omitempty"`
	LatestSeq          int64  `json:"latest_seq"`
	At                 string `json:"at"`
}

// GlobalStreamFrame is either a delta event or a resync_required directive.
type GlobalStreamFrame struct {
	Delta  *GlobalDeltaEvent
	Resync *ResyncRequiredEvent
}

// SSEEventWriter is the minimal SSE writer interface satisfied by Hertz *sse.Writer.
type SSEEventWriter interface {
	SSECommentWriter
	WriteEvent(id, event string, data []byte) error
}

// GlobalSubscription is a live handle subscribed to GlobalEventBus.
type GlobalSubscription struct {
	id         string
	deviceID   string
	clientKind string
	bus        *GlobalEventBus
	backlog    []GlobalStreamFrame
	ch         chan GlobalStreamFrame
	done       chan struct{}
	closeOnce  sync.Once
	lastSeq    int64
	disconnect atomic.Value
}

// ID returns the unique subscriber identifier.
func (s *GlobalSubscription) ID() string { return s.id }

// DeviceID returns the associated device ID, if any.
func (s *GlobalSubscription) DeviceID() string { return s.deviceID }

// ClientKind returns the normalized client category (e.g. "gui" for desktop/UI clients).
func (s *GlobalSubscription) ClientKind() string { return s.clientKind }

// Close unsubscribes s from the bus and unblocks any waiting consumer.
func (s *GlobalSubscription) Close(reason string) {
	s.closeOnce.Do(func() {
		if reason != "" {
			s.disconnect.Store(reason)
		}
		if s.bus != nil {
			s.bus.removeSubscriber(s.id)
		}
		close(s.done)
	})
}

// Done returns a channel closed when the subscription is terminated.
func (s *GlobalSubscription) Done() <-chan struct{} { return s.done }

// NextBacklog pops the next queued backlog frame, if any.
func (s *GlobalSubscription) NextBacklog() (GlobalStreamFrame, bool) {
	if len(s.backlog) == 0 {
		return GlobalStreamFrame{}, false
	}
	f := s.backlog[0]
	s.backlog = s.backlog[1:]
	if f.Delta != nil && f.Delta.Seq > s.lastSeq {
		s.lastSeq = f.Delta.Seq
	}
	return f, true
}

// Events returns the live event delivery channel.
func (s *GlobalSubscription) Events() <-chan GlobalStreamFrame { return s.ch }

// GlobalEventBus provides monotonic sequencing, a bounded replay ring,
// Last-Event-ID resume with resync_required gap detection, slow-consumer
// eviction, and per-device revocation disconnection.
type GlobalEventBus struct {
	maxReplay int
	queueSize int
	nowFunc   func() time.Time
	subIDSeq  atomic.Uint64

	mu                     sync.Mutex
	latestSeq              int64
	ring                   []GlobalDeltaEvent
	ringHead               int // index of oldest retained event in ring (valid when ringCount > 0)
	ringCount              int // number of retained events in ring (0 <= ringCount <= maxReplay)
	subscribers            map[string]*GlobalSubscription
	runActivityMinInterval time.Duration
	runActivityState       map[string]runActivityThrottleState
	closed                 bool
}

// NewGlobalEventBus creates a GlobalEventBus with safe defaults.
func NewGlobalEventBus(maxReplay, queueSize int, nowFunc func() time.Time) *GlobalEventBus {
	if maxReplay <= 0 {
		maxReplay = defaultMaxReplay
	}
	if queueSize <= 0 {
		queueSize = defaultSubscriberQueueSize
	}
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	return &GlobalEventBus{
		maxReplay:              maxReplay,
		queueSize:              queueSize,
		nowFunc:                nowFunc,
		ring:                   make([]GlobalDeltaEvent, 0, min(maxReplay, 64)),
		subscribers:            make(map[string]*GlobalSubscription),
		runActivityMinInterval: defaultRunActivityMinInterval,
		runActivityState:       make(map[string]runActivityThrottleState),
	}
}

// SetRunActivityMinInterval overrides the minimum per-run throttle interval for
// non-terminal, same-status run.activity events. Non-positive values restore
// the default 1.5s interval.
func (b *GlobalEventBus) SetRunActivityMinInterval(d time.Duration) {
	if b == nil {
		return
	}
	if d <= 0 {
		d = defaultRunActivityMinInterval
	}
	b.mu.Lock()
	b.runActivityMinInterval = d
	b.mu.Unlock()
}

// PublishRunActivity emits a pure-memory, per-run throttled "run.activity"
// Global SSE event without writing to SQLite change_events. Status transitions
// and terminal statuses ("completed", "failed", "cancelled", "interrupted")
// bypass throttling immediately, and terminal statuses evict the run's throttle
// entry to guarantee bounded memory.
func (b *GlobalEventBus) PublishRunActivity(payload RunActivityPayload) (GlobalDeltaEvent, bool) {
	if b == nil {
		return GlobalDeltaEvent{}, false
	}
	runID := strings.TrimSpace(payload.RunID)
	sessionID := strings.TrimSpace(payload.SessionID)
	if runID == "" || sessionID == "" {
		return GlobalDeltaEvent{}, false
	}
	payload.RunID = runID
	payload.SessionID = sessionID
	isTerminal := isTerminalRunActivityStatus(payload.Status)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return GlobalDeltaEvent{}, false
	}
	now := b.nowFunc().UTC()
	prev, exists := b.runActivityState[runID]
	statusChanged := !exists || prev.status != payload.Status
	if !isTerminal && !statusChanged {
		if prev.activity == payload.CurrentActivity || now.Sub(prev.lastSentAt) < b.runActivityMinInterval {
			b.mu.Unlock()
			return GlobalDeltaEvent{}, false
		}
	}
	if isTerminal {
		delete(b.runActivityState, runID)
	} else {
		if !exists && len(b.runActivityState) >= maxTrackedRunActivityStates {
			b.evictOldestRunActivityLocked()
		}
		b.runActivityState[runID] = runActivityThrottleState{
			lastSentAt: now,
			status:     payload.Status,
			activity:   payload.CurrentActivity,
		}
	}
	b.mu.Unlock()

	scope := map[string]string{
		"bot_id":     payload.BotID,
		"session_id": payload.SessionID,
		"run_id":     payload.RunID,
	}
	if payload.ParentSessionID != nil && strings.TrimSpace(*payload.ParentSessionID) != "" {
		scope["parent_session_id"] = strings.TrimSpace(*payload.ParentSessionID)
	}
	ev := b.PublishNamed("run.activity", "run", payload.RunID, "activity", nil, payload, scope, 0)
	if ev.Seq == 0 {
		return GlobalDeltaEvent{}, false
	}
	return ev, true
}

// ClearRunActivity removes any cached per-run throttle state for runID.
func (b *GlobalEventBus) ClearRunActivity(runID string) {
	if b == nil || strings.TrimSpace(runID) == "" {
		return
	}
	b.mu.Lock()
	delete(b.runActivityState, strings.TrimSpace(runID))
	b.mu.Unlock()
}

func (b *GlobalEventBus) evictOldestRunActivityLocked() {
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, v := range b.runActivityState {
		if first || v.lastSentAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastSentAt
			first = false
		}
	}
	if oldestKey != "" {
		delete(b.runActivityState, oldestKey)
	}
}

func isTerminalRunActivityStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

// SeedSeq advances the bus baseline sequence without emitting events.
func (b *GlobalEventBus) SeedSeq(seq int64) {
	if seq <= 0 {
		return
	}
	b.mu.Lock()
	if seq > b.latestSeq {
		b.latestSeq = seq
	}
	b.mu.Unlock()
}

// LatestSeq returns the latest published monotonic sequence number.
func (b *GlobalEventBus) LatestSeq() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.latestSeq
}

// EarliestSeq returns the oldest sequence number currently retained in the
// bounded replay ring, or (0, false) when the ring is empty.
func (b *GlobalEventBus) EarliestSeq() (int64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ringCount == 0 {
		return 0, false
	}
	return b.ring[b.ringHead].Seq, true
}

// Publish appends a GlobalDeltaEvent to the bounded replay ring and fans it out
// to all live subscribers. Slow subscribers with full queues are deterministically
// evicted with a resync_required notification.
func (b *GlobalEventBus) Publish(
	entity string,
	entityID string,
	op string,
	revision *int64,
	payload any,
	scope map[string]string,
) GlobalDeltaEvent {
	return b.PublishNamed("entity.changed", entity, entityID, op, revision, payload, scope, 0)
}

// PublishNamed publishes a GlobalDeltaEvent with an explicit event name and
// optional externally assigned sequence number (when explicitSeq > 0).
func (b *GlobalEventBus) PublishNamed(
	eventName string,
	entity string,
	entityID string,
	op string,
	revision *int64,
	payload any,
	scope map[string]string,
	explicitSeq int64,
) GlobalDeltaEvent {
	if eventName == "" {
		eventName = "entity.changed"
	}
	encodedPayload := encodeGlobalEventPayload(payload)
	if scope == nil {
		scope = map[string]string{}
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return GlobalDeltaEvent{}
	}
	nextSeq := b.latestSeq + 1
	if explicitSeq > b.latestSeq {
		nextSeq = explicitSeq
	}
	b.latestSeq = nextSeq

	ev := GlobalDeltaEvent{
		Seq:      nextSeq,
		Event:    eventName,
		Entity:   entity,
		EntityID: entityID,
		Op:       op,
		Revision: revision,
		Payload:  encodedPayload,
		Scope:    scope,
		At:       b.nowFunc().UTC().Format("2006-01-02T15:04:05.000Z"),
	}

	b.pushRingLocked(ev)

	frame := GlobalStreamFrame{Delta: &ev}
	var evicted []*GlobalSubscription
	for id, sub := range b.subscribers {
		select {
		case sub.ch <- frame:
		default:
			delete(b.subscribers, id)
			evicted = append(evicted, sub)
		}
	}

	var resync ResyncRequiredEvent
	if len(evicted) > 0 {
		resync = b.buildResyncLocked("slow_consumer", nil)
	}
	// Release b.mu BEFORE calling sub.Close("slow_consumer"), which calls
	// removeSubscriber and acquires b.mu (Go sync.Mutex is non-reentrant).
	b.mu.Unlock()

	for _, sub := range evicted {
		evictResync := resync
		// Drain one slot if needed so the slow subscriber receives resync_required before closing.
		select {
		case <-sub.ch:
		default:
		}
		select {
		case sub.ch <- GlobalStreamFrame{Resync: &evictResync}:
		default:
		}
		sub.Close("slow_consumer")
	}
	return ev
}

// Subscribe attaches a new Global SSE subscriber with Last-Event-ID resume and
// gap/ahead/invalid cursor resync_required detection.
func (b *GlobalEventBus) Subscribe(lastEventID string, deviceID string) *GlobalSubscription {
	return b.SubscribeWithClient(lastEventID, deviceID, "")
}

// SubscribeWithClient attaches a new Global SSE subscriber tagged with an
// optional client category (e.g. "gui" for interactive desktop/UI clients).
// Non-GUI watchers such as `ello events watch` pass an empty clientKind and
// are excluded from ActiveGUISubscriberCount.
func (b *GlobalEventBus) SubscribeWithClient(lastEventID, deviceID, clientKind string) *GlobalSubscription {
	subID := "gsub_" + strconv.FormatUint(b.subIDSeq.Add(1), 10)
	sub := &GlobalSubscription{
		id:         subID,
		deviceID:   deviceID,
		clientKind: strings.ToLower(strings.TrimSpace(clientKind)),
		bus:        b,
		ch:         make(chan GlobalStreamFrame, b.queueSize),
		done:       make(chan struct{}),
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		close(sub.done)
		return sub
	}

	backlog, baseline := b.buildInitialBacklogLocked(lastEventID)
	sub.backlog = backlog
	sub.lastSeq = baseline
	b.subscribers[subID] = sub
	return sub
}

// ActiveGUISubscriberCount returns the number of currently connected Global SSE
// subscribers that explicitly registered with client=gui.
func (b *GlobalEventBus) ActiveGUISubscriberCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	count := 0
	for _, sub := range b.subscribers {
		if sub.clientKind == "gui" {
			count++
		}
	}
	return count
}

// DisconnectDevice terminates all active Global SSE subscriptions belonging to deviceID.
func (b *GlobalEventBus) DisconnectDevice(deviceID string) int {
	if deviceID == "" {
		return 0
	}
	b.mu.Lock()
	var targets []*GlobalSubscription
	for id, sub := range b.subscribers {
		if sub.deviceID == deviceID {
			delete(b.subscribers, id)
			targets = append(targets, sub)
		}
	}
	b.mu.Unlock()

	for _, sub := range targets {
		sub.Close("device_revoked")
	}
	return len(targets)
}

// HasDeviceSubscribers reports whether deviceID currently holds any live SSE subscription.
func (b *GlobalEventBus) HasDeviceSubscribers(deviceID string) bool {
	if deviceID == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sub := range b.subscribers {
		if sub.deviceID == deviceID {
			return true
		}
	}
	return false
}

// Close disconnects every active subscriber and prevents further publishes.
func (b *GlobalEventBus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := make([]*GlobalSubscription, 0, len(b.subscribers))
	for _, s := range b.subscribers {
		subs = append(subs, s)
	}
	clear(b.subscribers)
	b.mu.Unlock()

	for _, s := range subs {
		s.Close("hub_closed")
	}
}

func (b *GlobalEventBus) removeSubscriber(id string) {
	b.mu.Lock()
	delete(b.subscribers, id)
	b.mu.Unlock()
}

// pushRingLocked appends ev to the bounded replay ring in O(1) time.
// During the initial growth phase (len(ring) < maxReplay), ringHead remains 0
// and ring grows lazily; once full, writes overwrite ring[ringHead] and advance
// ringHead modulo maxReplay without shifting elements.
func (b *GlobalEventBus) pushRingLocked(ev GlobalDeltaEvent) {
	if len(b.ring) < b.maxReplay {
		b.ring = append(b.ring, ev)
		b.ringCount = len(b.ring)
		return
	}
	b.ring[b.ringHead] = ev
	b.ringHead++
	if b.ringHead == b.maxReplay {
		b.ringHead = 0
	}
}

func (b *GlobalEventBus) oldestAvailableLocked() *int64 {
	if b.ringCount == 0 {
		return nil
	}
	v := b.ring[b.ringHead].Seq
	return &v
}

func (b *GlobalEventBus) buildResyncLocked(reason string, requested *int64) ResyncRequiredEvent {
	return ResyncRequiredEvent{
		Event:              "resync_required",
		Reason:             reason,
		RequestedSeq:       requested,
		OldestAvailableSeq: b.oldestAvailableLocked(),
		LatestSeq:          b.latestSeq,
		At:                 b.nowFunc().UTC().Format("2006-01-02T15:04:05.000Z"),
	}
}

func (b *GlobalEventBus) buildInitialBacklogLocked(rawCursor string) ([]GlobalStreamFrame, int64) {
	trimmed := strings.TrimSpace(rawCursor)
	if trimmed == "" {
		return nil, b.latestSeq
	}
	cursor, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || cursor < 0 {
		resync := b.buildResyncLocked("invalid_cursor", nil)
		return []GlobalStreamFrame{{Resync: &resync}}, b.latestSeq
	}
	if cursor > b.latestSeq {
		resync := b.buildResyncLocked("cursor_ahead", &cursor)
		return []GlobalStreamFrame{{Resync: &resync}}, b.latestSeq
	}
	if cursor == b.latestSeq {
		return nil, cursor
	}
	if b.ringCount == 0 || b.ring[b.ringHead].Seq > cursor+1 {
		resync := b.buildResyncLocked("cursor_evicted", &cursor)
		return []GlobalStreamFrame{{Resync: &resync}}, b.latestSeq
	}

	backlog := make([]GlobalStreamFrame, 0, b.ringCount)
	ringLen := len(b.ring)
	for offset := range b.ringCount {
		idx := b.ringHead + offset
		if idx >= ringLen {
			idx -= ringLen
		}
		if b.ring[idx].Seq > cursor {
			ev := b.ring[idx]
			backlog = append(backlog, GlobalStreamFrame{Delta: &ev})
		}
	}
	return backlog, cursor
}

func writeGlobalStreamFrame(writer SSEEventWriter, frame GlobalStreamFrame) error {
	if frame.Resync != nil {
		raw, err := json.Marshal(frame.Resync)
		if err != nil {
			return err
		}
		// Never emit an SSE id: for resync_required so the client does not advance Last-Event-ID.
		return writer.WriteEvent("", "resync_required", raw)
	}
	if frame.Delta != nil {
		raw, err := json.Marshal(frame.Delta)
		if err != nil {
			return err
		}
		return writer.WriteEvent(strconv.FormatInt(frame.Delta.Seq, 10), frame.Delta.Event, raw)
	}
	return nil
}
