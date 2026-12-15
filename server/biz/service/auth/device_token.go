package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// VerifyBearerToken implements mw.TokenVerifier: it checks the local daemon
// api.token in constant time, then verifies revocable ello_dev_ tokens with
// anti-resurrection revocation caching and constant-time HMAC matching.
func (s *DeviceAuthService) VerifyBearerToken(ctx context.Context, rawToken, clientIP string) (*mw.Principal, error) {
	if rawToken == "" {
		return nil, errno.MissingAuth
	}
	if len(s.apiTokenBytes) > 0 && subtle.ConstantTimeCompare([]byte(rawToken), s.apiTokenBytes) == 1 {
		return mw.LocalAdminPrincipal(), nil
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

	return &mw.Principal{
		Kind:     "device",
		DeviceID: entry.deviceID,
		Role:     mw.Role(entry.role),
		Scopes:   append([]string(nil), entry.scopes...),
		HostID:   entry.hostID,
	}, nil
}

// IssueStreamTicket issues a 30s single-use SSE/WS ticket scoped by caller role.
func (s *DeviceAuthService) IssueStreamTicket(
	_ context.Context,
	principal *mw.Principal,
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
	ticket, expiresAt := s.streamTickets.Issue(allowed, principal.DeviceID, string(principal.Role))
	return &authmodel.StreamTicketResponse{
		Ticket:     ticket,
		ExpiresAt:  expiresAt,
		TtlSeconds: s.streamTickets.TTLSeconds(),
	}, nil
}

func resolveAllowedStreamChannels(role mw.Role, ch string) ([]string, error) {
	switch role {
	case mw.RoleExecutionNode, mw.RoleRemoteNode:
		if ch != "" && ch != "host_bridge" {
			return nil, errno.Forbidden.
				WithMessage(fmt.Sprintf("Execution nodes can only request stream tickets for 'host_bridge', not '%s'.", ch)).
				WithDetails(map[string]string{"role": string(role), "channel": ch})
		}
		return []string{"host_bridge"}, nil
	case mw.RoleUIClient, mw.RoleRemoteMobile:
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

// VerifyStreamTicket implements mw.TokenVerifier for one-time SSE/WS tickets.
func (s *DeviceAuthService) VerifyStreamTicket(ctx context.Context, ticket, channel string) (*mw.Principal, error) {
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
		active, err := s.IsDeviceActive(ctx, rec.DeviceID)
		if err != nil || !active {
			return nil, errno.Unauthorized.WithMessage("Device has been revoked.")
		}
		role := rec.Role
		if role == "" {
			role = string(mw.RoleUIClient)
		}
		return &mw.Principal{
			Kind:     "device",
			DeviceID: rec.DeviceID,
			Role:     mw.Role(role),
			Scopes:   DefaultRoleScopes(role),
		}, nil
	}
	return mw.LocalAdminPrincipal(), nil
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
	clear(s.lastSeenAt)
	clear(s.revokedDevices)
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
	s.activeCache[entry.deviceID] = entry
	return true
}

func (s *DeviceAuthService) cacheEvictRevoked(deviceID string) {
	s.cacheMu.Lock()
	s.revocationGen++
	s.revokedDevices[deviceID] = struct{}{}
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
		_ = s.devices.TouchLastSeen(bgCtx, deviceID, ts, ipPtr)
	})
}
