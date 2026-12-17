package auth

import (
	"container/list"
	"crypto/rand"
	"fmt"
	"sync"
	"time"
)

const (
	// DefaultStreamTicketTTL is the default validity window (30s) for one-time stream tickets.
	DefaultStreamTicketTTL = 30 * time.Second
	// DefaultMaxStreamTickets bounds memory usage for unconsumed tickets.
	DefaultMaxStreamTickets = 1024
	// StreamTicketPrefix prefixes issued one-time stream tickets.
	StreamTicketPrefix = "stk_"
)

// StreamTicketRecord stores metadata for an issued one-time SSE/WS stream ticket.
type StreamTicketRecord struct {
	Ticket          string
	ExpiresAt       time.Time
	AllowedChannels map[string]struct{}
	DeviceID        string
	Role            string
}

// AllowsChannel reports whether the ticket permits access to channel.
// An empty AllowedChannels map permits any channel (used by local_admin).
func (r *StreamTicketRecord) AllowsChannel(channel string) bool {
	if r == nil {
		return false
	}
	if channel == "" || len(r.AllowedChannels) == 0 {
		return true
	}
	_, ok := r.AllowedChannels[channel]
	return ok
}

// StreamTicketStore manages short-lived, single-use SSE/WebSocket authentication
// tickets with bounded FIFO capacity and instant device revocation cleanup.
type StreamTicketStore struct {
	ttl        time.Duration
	maxTickets int
	nowFunc    func() time.Time

	mu      sync.Mutex
	order   *list.List
	tickets map[string]*list.Element
}

// NewStreamTicketStore constructs a StreamTicketStore.
func NewStreamTicketStore(ttl time.Duration, maxTickets int, nowFunc func() time.Time) *StreamTicketStore {
	if ttl <= 0 {
		ttl = DefaultStreamTicketTTL
	}
	if maxTickets <= 0 {
		maxTickets = DefaultMaxStreamTickets
	}
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	return &StreamTicketStore{
		ttl:        ttl,
		maxTickets: maxTickets,
		nowFunc:    nowFunc,
		order:      list.New(),
		tickets:    make(map[string]*list.Element),
	}
}

// TTLSeconds returns the configured ticket TTL in seconds.
func (s *StreamTicketStore) TTLSeconds() float64 {
	return s.ttl.Seconds()
}

// Issue creates and stores a one-time stream ticket and returns (ticket,
// expiresAtISO, error), propagating any CSPRNG read failure.
func (s *StreamTicketStore) Issue(allowedChannels []string, deviceID, role string) (string, string, error) {
	now := s.nowFunc()
	expiresAt := now.Add(s.ttl)

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", fmt.Errorf("generate stream ticket entropy: %w", err)
	}
	ticket := StreamTicketPrefix + B64URLEncodeNoPad(raw[:])

	var channelSet map[string]struct{}
	if len(allowedChannels) > 0 {
		channelSet = make(map[string]struct{}, len(allowedChannels))
		for _, ch := range allowedChannels {
			channelSet[ch] = struct{}{}
		}
	}

	rec := &StreamTicketRecord{
		Ticket:          ticket,
		ExpiresAt:       expiresAt,
		AllowedChannels: channelSet,
		DeviceID:        deviceID,
		Role:            role,
	}

	s.mu.Lock()
	s.evictExpiredLocked(now)
	for len(s.tickets) >= s.maxTickets {
		front := s.order.Front()
		if front == nil {
			break
		}
		old := front.Value.(*StreamTicketRecord)
		delete(s.tickets, old.Ticket)
		s.order.Remove(front)
	}
	elem := s.order.PushBack(rec)
	s.tickets[ticket] = elem
	s.mu.Unlock()

	return ticket, FormatUTCISO(expiresAt), nil
}

// ConsumeRecord atomically validates and consumes ticket for channel.
// When ticket is missing or expired, it returns (nil, false).
// When ticket is valid but does not allow channel, it returns (record, false)
// without consuming access so callers can return 403 Forbidden instead of 401.
func (s *StreamTicketStore) ConsumeRecord(ticket, channel string) (*StreamTicketRecord, bool) {
	if ticket == "" {
		return nil, false
	}
	now := s.nowFunc()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.evictExpiredLocked(now)
	elem, ok := s.tickets[ticket]
	if !ok {
		return nil, false
	}
	rec := elem.Value.(*StreamTicketRecord)
	if !rec.ExpiresAt.After(now) {
		delete(s.tickets, ticket)
		s.order.Remove(elem)
		return nil, false
	}
	if !rec.AllowsChannel(channel) {
		return rec, false
	}
	delete(s.tickets, ticket)
	s.order.Remove(elem)
	return rec, true
}

// RevokeDevice removes all unconsumed tickets issued for deviceID and returns
// the number of invalidated tickets.
func (s *StreamTicketStore) RevokeDevice(deviceID string) int {
	if deviceID == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	for elem := s.order.Front(); elem != nil; {
		next := elem.Next()
		rec := elem.Value.(*StreamTicketRecord)
		if rec.DeviceID == deviceID {
			delete(s.tickets, rec.Ticket)
			s.order.Remove(elem)
			removed++
		}
		elem = next
	}
	return removed
}

func (s *StreamTicketStore) evictExpiredLocked(now time.Time) {
	for elem := s.order.Front(); elem != nil; {
		next := elem.Next()
		rec := elem.Value.(*StreamTicketRecord)
		if !rec.ExpiresAt.After(now) {
			delete(s.tickets, rec.Ticket)
			s.order.Remove(elem)
		}
		elem = next
	}
}
