package session

import (
	"container/list"
	"context"
	"sync"
)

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
