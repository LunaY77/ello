package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// VerifyBearerToken implements middleware.TokenVerifier: it checks the local daemon
// api.token in constant time, then verifies revocable ello_dev_ tokens with
// anti-resurrection revocation caching and constant-time HMAC matching.
func (s *DeviceAuthService) VerifyBearerToken(ctx context.Context, rawToken, clientIP string) (*middleware.Principal, error) {
	if rawToken == "" {
		return nil, errno.MissingAuth
	}
	if len(s.apiTokenBytes) > 0 && subtle.ConstantTimeCompare([]byte(rawToken), s.apiTokenBytes) == 1 {
		return middleware.LocalAdminPrincipal(), nil
	}
	if !strings.HasPrefix(rawToken, DeviceTokenPrefix) {
		return nil, errno.Unauthorized
	}

	deviceID, rawSecret, ok := ParseDeviceToken(rawToken)
	if !ok {
		return nil, errno.Unauthorized
	}
	entry, active, err := s.loadActiveDevice(ctx, deviceID)
	if err != nil || !active || entry == nil {
		return nil, errno.Unauthorized
	}
	identity, err := s.EnsureIdentity()
	if err != nil {
		return nil, err
	}
	computedHash := ComputeTokenHash(identity.ServerPepper, rawSecret)
	if subtle.ConstantTimeCompare([]byte(computedHash), []byte(entry.tokenHash)) != 1 {
		return nil, errno.Unauthorized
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
		return nil, errno.MissingAuth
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
	case middleware.RoleExecutionNode, middleware.RoleRemoteNode:
		if ch != "" && ch != "host_bridge" {
			return nil, errno.Forbidden.
				WithMessage(fmt.Sprintf("Execution nodes can only request stream tickets for 'host_bridge', not '%s'.", ch)).
				WithDetails(map[string]string{"role": string(role), "channel": ch})
		}
		return []string{"host_bridge"}, nil
	case middleware.RoleUIClient, middleware.RoleRemoteMobile:
		if ch == "host_bridge" {
			return nil, errno.Forbidden.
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

// VerifyStreamTicket implements middleware.TokenVerifier for one-time SSE/WS tickets.
func (s *DeviceAuthService) VerifyStreamTicket(ctx context.Context, ticket, channel string) (*middleware.Principal, error) {
	rec, allowed := s.streamTickets.ConsumeRecord(ticket, channel)
	if rec == nil {
		return nil, errno.Unauthorized
	}
	if !allowed {
		return nil, errno.Forbidden.
			WithMessage(fmt.Sprintf("Stream ticket is not permitted for channel '%s'.", channel)).
			WithDetails(map[string]string{"channel": channel, "role": rec.Role})
	}
	if rec.DeviceID != "" {
		entry, active, err := s.loadActiveDevice(ctx, rec.DeviceID)
		if err != nil || !active || entry == nil {
			return nil, errno.Unauthorized.WithMessage("Device has been revoked.")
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
// refuses stale backfill and re-verifies tombstone/store state before returning.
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
		if errors.Is(err, errno.ResourceNotFound) {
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
		scopes:    unmarshalScopesJSON(row.ScopesJSON),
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
			if errors.Is(freshErr, errno.ResourceNotFound) {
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
