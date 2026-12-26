package auth

import (
	"container/list"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// DefaultStreamTicketTTL is the default validity window (30s) for one-time stream tickets.
	DefaultStreamTicketTTL = 30 * time.Second
	// DefaultMaxStreamTickets bounds memory usage for unconsumed stream tickets.
	DefaultMaxStreamTickets = 1024
	// StreamTicketPrefix prefixes issued one-time stream tickets.
	StreamTicketPrefix = "stk_"

	// DefaultPairingExchangeMaxRequests is the per-IP request cap per sliding window.
	DefaultPairingExchangeMaxRequests = 5
	// DefaultPairingExchangeWindow is the sliding window duration for pairing exchange rate limiting.
	DefaultPairingExchangeWindow = 60 * time.Second
	// DefaultMaxTrackedClients bounds memory used by the per-IP rate-limiter LRU table.
	DefaultMaxTrackedClients = 4096
)

// VerifyBearerToken implements middleware.TokenVerifier: it checks the local
// daemon api.token in constant time, then verifies revocable ello_dev_ tokens
// using anti-resurrection revocation caching and constant-time HMAC matching.
func (s *DeviceAuthService) VerifyBearerToken(ctx context.Context, rawToken, clientIP string) (*middleware.Principal, error) {
	if rawToken == "" {
		return nil, errno.AuthUnauthenticated
	}
	if len(s.apiTokenBytes) > 0 && subtle.ConstantTimeCompare([]byte(rawToken), s.apiTokenBytes) == 1 {
		return middleware.LocalAdminPrincipal(), nil
	}
	if !strings.HasPrefix(rawToken, DeviceTokenPrefix) {
		return nil, errno.AuthUnauthenticated
	}

	deviceID, rawSecret, ok := ParseDeviceToken(rawToken)
	if !ok {
		return nil, errno.AuthUnauthenticated
	}
	entry, active, err := s.loadActiveDevice(ctx, deviceID)
	if err != nil {
		slog.Error("load active paired device failed during bearer verification",
			"device_id", deviceID, "error", err)
		return nil, errno.AuthUnauthenticated
	}
	if !active || entry == nil {
		return nil, errno.AuthUnauthenticated
	}
	identity, err := s.EnsureIdentity()
	if err != nil {
		return nil, err
	}
	computedHash := ComputeTokenHash(identity.ServerPepper, rawSecret)
	if subtle.ConstantTimeCompare([]byte(computedHash), []byte(entry.tokenHash)) != 1 {
		return nil, errno.AuthUnauthenticated
	}

	s.registerTokenSecrets(rawToken, rawSecret)
	s.scheduleLastSeenTouch(ctx, deviceID, clientIP)

	return &middleware.Principal{
		Kind:     "device",
		DeviceID: entry.deviceID,
		Role:     middleware.Role(entry.role),
		Scopes:   append([]string(nil), entry.scopes...),
		HostID:   entry.hostID,
	}, nil
}

// IssueStreamTicket issues a 30s single-use SSE/WS ticket scoped by caller role.
func (s *DeviceAuthService) IssueStreamTicket(
	_ context.Context,
	principal *middleware.Principal,
	channel string,
) (*authmodel.StreamTicketResponse, error) {
	if principal == nil {
		return nil, errno.AuthUnauthenticated
	}
	ch := strings.TrimSpace(channel)
	if ch != "" && !IsValidStreamChannel(ch) {
		return nil, errno.ValidationError.WithMessage("channel must be one of events, session, terminal, host_bridge.")
	}

	allowed, err := resolveAllowedStreamChannels(principal.Role, ch)
	if err != nil {
		return nil, err
	}
	ticket, expiresAt, err := s.streamTickets.Issue(allowed, principal.DeviceID, string(principal.Role))
	if err != nil {
		return nil, fmt.Errorf("issue stream ticket: %w", err)
	}
	return &authmodel.StreamTicketResponse{
		Ticket:     ticket,
		ExpiresAt:  expiresAt,
		TtlSeconds: s.streamTickets.TTLSeconds(),
	}, nil
}

func resolveAllowedStreamChannels(role middleware.Role, ch string) ([]string, error) {
	switch role {
	case middleware.RoleAgentRun:
		return nil, errno.AuthForbidden.
			WithMessage("Agent runs are not permitted to request stream tickets.").
			WithDetails(map[string]string{"role": string(role)})
	case middleware.RoleExecutionNode, middleware.RoleRemoteNode:
		if ch != "" && ch != "host_bridge" {
			return nil, errno.AuthForbidden.
				WithMessage(fmt.Sprintf("Execution nodes can only request stream tickets for 'host_bridge', not '%s'.", ch)).
				WithDetails(map[string]string{"role": string(role), "channel": ch})
		}
		return []string{"host_bridge"}, nil
	case middleware.RoleUIClient, middleware.RoleRemoteMobile:
		if ch == "host_bridge" {
			return nil, errno.AuthForbidden.
				WithMessage("UI clients are not permitted to request stream tickets for 'host_bridge'.").
				WithDetails(map[string]string{"role": string(role), "channel": ch})
		}
		if ch != "" {
			return []string{ch}, nil
		}
		return []string{"events", "session", "terminal"}, nil
	default:
		if ch != "" {
			return []string{ch}, nil
		}
		return nil, nil
	}
}

// VerifyStreamTicket implements middleware.TokenVerifier for one-time SSE/WS
// tickets, re-loading the live paired device entry so stored scopes and
// BoundHostID are always enforced on stream upgrades.
func (s *DeviceAuthService) VerifyStreamTicket(ctx context.Context, ticket, channel string) (*middleware.Principal, error) {
	rec, allowed := s.streamTickets.ConsumeRecord(ticket, channel)
	if rec == nil {
		return nil, errno.AuthUnauthenticated
	}
	if !allowed {
		return nil, errno.AuthForbidden.
			WithMessage(fmt.Sprintf("Stream ticket is not permitted for channel '%s'.", channel)).
			WithDetails(map[string]string{"channel": channel, "role": rec.Role})
	}
	if rec.DeviceID != "" {
		entry, active, err := s.loadActiveDevice(ctx, rec.DeviceID)
		if err != nil {
			slog.Error("load active paired device failed during stream ticket verification",
				"device_id", rec.DeviceID, "channel", channel, "error", err)
			return nil, errno.AuthUnauthenticated.WithMessage("Device has been revoked.")
		}
		if !active || entry == nil {
			return nil, errno.AuthUnauthenticated.WithMessage("Device has been revoked.")
		}
		role := entry.role
		if role == "" {
			role = rec.Role
		}
		if role == "" {
			role = string(middleware.RoleUIClient)
		}
		return &middleware.Principal{
			Kind:     "device",
			DeviceID: entry.deviceID,
			Role:     middleware.Role(role),
			Scopes:   append([]string(nil), entry.scopes...),
			HostID:   entry.hostID,
		}, nil
	}
	return middleware.LocalAdminPrincipal(), nil
}

// IsDeviceActive reports whether deviceID currently exists and is not revoked.
func (s *DeviceAuthService) IsDeviceActive(ctx context.Context, deviceID string) (bool, error) {
	_, active, err := s.loadActiveDevice(ctx, deviceID)
	return active, err
}

// ClearCache clears the in-memory active device cache while advancing the
// revocation generation counter (used by tests to simulate cold cache reads).
func (s *DeviceAuthService) ClearCache() {
	s.cacheMu.Lock()
	s.revocationGen++
	clear(s.activeCache)
	clear(s.activeElems)
	s.activeOrder.Init()
	clear(s.lastSeenAt)
	clear(s.revokedDevices)
	s.revokedOrder.Init()
	s.cacheMu.Unlock()
}

// loadActiveDevice resolves an active device while preventing cache resurrection:
// if RevokeDevice runs concurrently while a cold DB read is in flight, cachePut
// rejects stale backfill (via revocationGen or tombstone) and re-verifies DB
// state before trusting the entry.
func (s *DeviceAuthService) loadActiveDevice(ctx context.Context, deviceID string) (*cachedDevice, bool, error) {
	cached, loadGen, isRevoked := s.cacheGetWithGeneration(deviceID)
	if isRevoked {
		return nil, false, nil
	}
	if cached != nil {
		return cached, true, nil
	}

	row, err := s.devices.GetByID(ctx, deviceID)
	if err != nil {
		if errors.Is(err, errno.NotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if s.onAfterColdRead != nil {
		s.onAfterColdRead(deviceID)
	}
	if row == nil || row.RevokedAt != nil {
		return nil, false, nil
	}
	entry := &cachedDevice{
		deviceID:  row.ID,
		role:      row.Role,
		scopes:    unmarshalScopesJSON(row.ID, row.ScopesJSON),
		tokenHash: row.TokenHash,
		hostID:    derefString(row.HostID),
	}
	if !s.cachePut(entry, &loadGen) {
		s.cacheMu.Lock()
		_, tombstoned := s.revokedDevices[deviceID]
		s.cacheMu.Unlock()
		if tombstoned {
			return nil, false, nil
		}
		fresh, freshErr := s.devices.GetByID(ctx, deviceID)
		if freshErr != nil {
			if errors.Is(freshErr, errno.NotFound) {
				return nil, false, nil
			}
			return nil, false, freshErr
		}
		if fresh == nil || fresh.RevokedAt != nil {
			return nil, false, nil
		}
		return entry, true, nil
	}
	return entry, true, nil
}

func (s *DeviceAuthService) cacheGetWithGeneration(deviceID string) (*cachedDevice, uint64, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if _, revoked := s.revokedDevices[deviceID]; revoked {
		return nil, s.revocationGen, true
	}
	return s.activeCache[deviceID], s.revocationGen, false
}

func (s *DeviceAuthService) cachePut(entry *cachedDevice, expectedGen *uint64) bool {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if _, revoked := s.revokedDevices[entry.deviceID]; revoked {
		return false
	}
	if expectedGen != nil && s.revocationGen != *expectedGen {
		return false
	}
	if elem, exists := s.activeElems[entry.deviceID]; exists {
		s.activeCache[entry.deviceID] = entry
		s.activeOrder.MoveToBack(elem)
		return true
	}
	for len(s.activeCache) >= s.maxCacheEntries {
		front := s.activeOrder.Front()
		if front == nil {
			break
		}
		evictedID := front.Value.(string)
		s.activeOrder.Remove(front)
		delete(s.activeElems, evictedID)
		delete(s.activeCache, evictedID)
	}
	s.activeCache[entry.deviceID] = entry
	s.activeElems[entry.deviceID] = s.activeOrder.PushBack(entry.deviceID)
	return true
}

func (s *DeviceAuthService) cacheEvictRevoked(deviceID string) {
	s.cacheMu.Lock()
	s.revocationGen++
	if elem, exists := s.revokedDevices[deviceID]; exists {
		s.revokedOrder.MoveToBack(elem)
	} else {
		for len(s.revokedDevices) >= s.maxCacheEntries {
			front := s.revokedOrder.Front()
			if front == nil {
				break
			}
			oldID := front.Value.(string)
			s.revokedOrder.Remove(front)
			delete(s.revokedDevices, oldID)
		}
		s.revokedDevices[deviceID] = s.revokedOrder.PushBack(deviceID)
	}
	if elem, ok := s.activeElems[deviceID]; ok {
		s.activeOrder.Remove(elem)
		delete(s.activeElems, deviceID)
	}
	delete(s.activeCache, deviceID)
	delete(s.lastSeenAt, deviceID)
	s.cacheMu.Unlock()
}

func (s *DeviceAuthService) registerTokenSecrets(deviceToken, rawSecret string) {
	if s.registrar == nil {
		return
	}
	s.registrar.RegisterSecret(deviceToken)
	s.registrar.RegisterSecret(rawSecret)
}

func (s *DeviceAuthService) scheduleLastSeenTouch(ctx context.Context, deviceID, clientIP string) {
	now := s.nowFunc()
	s.cacheMu.Lock()
	prev, exists := s.lastSeenAt[deviceID]
	if exists && now.Sub(prev) < lastSeenThrottleWindow {
		s.cacheMu.Unlock()
		return
	}
	if !exists && len(s.lastSeenAt) >= s.maxCacheEntries {
		s.pruneLastSeenLocked(now)
	}
	s.lastSeenAt[deviceID] = now
	s.cacheMu.Unlock()

	ts := FormatUTCISO(now)
	var ipPtr *string
	if clientIP != "" && clientIP != "unknown" {
		ip := clientIP
		ipPtr = &ip
	}
	bgCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(bgCtx, func() {
		if err := s.devices.TouchLastSeen(bgCtx, deviceID, ts, ipPtr); err != nil {
			slog.Warn("touch paired device last_seen failed", "device_id", deviceID, "error", err)
		}
	})
}

func (s *DeviceAuthService) pruneLastSeenLocked(now time.Time) {
	for id, ts := range s.lastSeenAt {
		if now.Sub(ts) >= lastSeenThrottleWindow {
			delete(s.lastSeenAt, id)
		}
	}
	if len(s.lastSeenAt) < s.maxCacheEntries {
		return
	}
	var oldestID string
	var oldestTS time.Time
	for id, ts := range s.lastSeenAt {
		if oldestID == "" || ts.Before(oldestTS) {
			oldestID = id
			oldestTS = ts
		}
	}
	if oldestID != "" {
		delete(s.lastSeenAt, oldestID)
	}
}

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

// NewStreamTicketStore constructs a StreamTicketStore with default TTL and
// capacity bounds when zero values are passed.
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
// without consuming the ticket so callers can return 403 Forbidden instead of 401.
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

type rateLimitEntry struct {
	key        string
	timestamps []time.Time
}

// PairingExchangeRateLimiter enforces a concurrency-safe, bounded-LRU sliding
// window rate limit per real client IP to prevent pairing-code brute forcing.
type PairingExchangeRateLimiter struct {
	maxRequests int
	window      time.Duration
	maxClients  int
	nowFunc     func() time.Time

	mu      sync.Mutex
	order   *list.List
	buckets map[string]*list.Element
}

// NewPairingExchangeRateLimiter creates a rate limiter with sensible defaults
// when zero values are supplied.
func NewPairingExchangeRateLimiter(maxRequests int, window time.Duration, maxClients int, nowFunc func() time.Time) *PairingExchangeRateLimiter {
	if maxRequests <= 0 {
		maxRequests = DefaultPairingExchangeMaxRequests
	}
	if window <= 0 {
		window = DefaultPairingExchangeWindow
	}
	if maxClients <= 0 {
		maxClients = DefaultMaxTrackedClients
	}
	if nowFunc == nil {
		nowFunc = time.Now
	}
	return &PairingExchangeRateLimiter{
		maxRequests: maxRequests,
		window:      window,
		maxClients:  maxClients,
		nowFunc:     nowFunc,
		order:       list.New(),
		buckets:     make(map[string]*list.Element),
	}
}

// CheckAndRecord records a pairing exchange attempt for clientIP and returns
// errno.RateLimited (HTTP 429) with retry_after_ms when the window is exhausted.
func (l *PairingExchangeRateLimiter) CheckAndRecord(clientIP string) error {
	key := strings.TrimSpace(clientIP)
	if key == "" {
		key = "unknown"
	}
	now := l.nowFunc()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	elem, exists := l.buckets[key]
	var entry *rateLimitEntry
	if !exists {
		for len(l.buckets) >= l.maxClients {
			oldest := l.order.Front()
			if oldest == nil {
				break
			}
			oldEntry := oldest.Value.(*rateLimitEntry)
			delete(l.buckets, oldEntry.key)
			l.order.Remove(oldest)
		}
		entry = &rateLimitEntry{key: key}
		elem = l.order.PushBack(entry)
		l.buckets[key] = elem
	} else {
		l.order.MoveToBack(elem)
		entry = elem.Value.(*rateLimitEntry)
		entry.timestamps = pruneTimestamps(entry.timestamps, cutoff)
	}

	if len(entry.timestamps) >= l.maxRequests {
		retryAfter := l.window - now.Sub(entry.timestamps[0])
		if retryAfter < 0 {
			retryAfter = 0
		}
		retryMS := retryAfter.Milliseconds() + 1
		return errno.RateLimited.
			WithMessage("Too many pairing exchange attempts from this IP; retry later.").
			WithRetryAfterDuration(retryAfter).
			WithDetails(map[string]string{"retry_after_ms": strconv.FormatInt(retryMS, 10)}).
			WithDiagnosis(errno.CategoryPolicy, errno.StageAuthGate, "pairing_rate_limited")
	}
	entry.timestamps = append(entry.timestamps, now)
	return nil
}

// Clear resets all tracked client rate-limit buckets.
func (l *PairingExchangeRateLimiter) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.order.Init()
	clear(l.buckets)
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && !ts[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	remaining := make([]time.Time, len(ts)-idx)
	copy(remaining, ts[idx:])
	return remaining
}
