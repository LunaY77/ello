package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const lastSeenThrottleWindow = 60 * time.Second

type cachedDevice struct {
	deviceID  string
	role      string
	scopes    []string
	tokenHash string
	hostID    string
}

// DeviceAuthConfig configures DeviceAuthService dependencies via narrow seams.
type DeviceAuthConfig struct {
	APIToken           string
	IdentityStore      *ServerIdentityStore
	Devices            DeviceStore
	Pairings           PairingStore
	Changes            ChangeEventStore
	StreamTickets      *StreamTicketStore
	RateLimiter        *PairingExchangeRateLimiter
	RevocationNotifier RevocationNotifier
	OnlineHosts        OnlineHostProvider
	SecretRegistrar    SecretRegistrar
	EndpointProvider   func() string
	NowFunc            func() time.Time
	// OnChangeEvent is an optional hook fired after device mutations so a
	// realtime GlobalEventBus can broadcast device.created/updated/deleted.
	OnChangeEvent func(rec ChangeEventRecord)
}

// DeviceAuthService coordinates one-time pairing codes, Ed25519 challenge
// exchange, revocable device Bearer token verification with anti-resurrection
// cache protection, stream tickets, and instant 4401 revocation kicks.
type DeviceAuthService struct {
	apiTokenBytes    []byte
	identityStore    *ServerIdentityStore
	devices          DeviceStore
	pairings         PairingStore
	changes          ChangeEventStore
	streamTickets    *StreamTicketStore
	rateLimiter      *PairingExchangeRateLimiter
	revocationNotify RevocationNotifier
	onlineHosts      OnlineHostProvider
	registrar        SecretRegistrar
	endpointProvider func() string
	nowFunc          func() time.Time
	onChangeEvent    func(rec ChangeEventRecord)

	cacheMu        sync.Mutex
	activeCache    map[string]*cachedDevice
	lastSeenAt     map[string]time.Time
	activeSSECount map[string]int
	revocationGen  uint64
	revokedDevices map[string]struct{}
}

// NewDeviceAuthService constructs a DeviceAuthService with safe defaults.
func NewDeviceAuthService(cfg DeviceAuthConfig) *DeviceAuthService {
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	tickets := cfg.StreamTickets
	if tickets == nil {
		tickets = NewStreamTicketStore(DefaultStreamTicketTTL, DefaultMaxStreamTickets, nowFn)
	}
	limiter := cfg.RateLimiter
	if limiter == nil {
		limiter = NewPairingExchangeRateLimiter(DefaultPairingExchangeMaxRequests, DefaultPairingExchangeWindow, DefaultMaxTrackedClients, nowFn)
	}
	ep := cfg.EndpointProvider
	if ep == nil {
		ep = func() string { return "http://127.0.0.1:8765" }
	}
	return &DeviceAuthService{
		apiTokenBytes:    []byte(cfg.APIToken),
		identityStore:    cfg.IdentityStore,
		devices:          cfg.Devices,
		pairings:         cfg.Pairings,
		changes:          cfg.Changes,
		streamTickets:    tickets,
		rateLimiter:      limiter,
		revocationNotify: cfg.RevocationNotifier,
		onlineHosts:      cfg.OnlineHosts,
		registrar:        cfg.SecretRegistrar,
		endpointProvider: ep,
		nowFunc:          nowFn,
		onChangeEvent:    cfg.OnChangeEvent,
		activeCache:      make(map[string]*cachedDevice),
		lastSeenAt:       make(map[string]time.Time),
		activeSSECount:   make(map[string]int),
		revokedDevices:   make(map[string]struct{}),
	}
}

// EnsureIdentity lazily loads or creates the persistent Ed25519 ServerIdentity.
func (s *DeviceAuthService) EnsureIdentity() (*ServerIdentity, error) {
	if s.identityStore == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Server identity store is not configured.")
	}
	id, err := s.identityStore.LoadOrCreate()
	if err != nil {
		return nil, fmt.Errorf("load server identity: %w", err)
	}
	return id, nil
}

// TrackSSEConnection increments/decrements active SSE count for deviceID and
// returns a cleanup function to be deferred on stream exit.
func (s *DeviceAuthService) TrackSSEConnection(deviceID string) func() {
	if deviceID == "" {
		return func() {}
	}
	s.cacheMu.Lock()
	s.activeSSECount[deviceID]++
	s.cacheMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.cacheMu.Lock()
			rem := s.activeSSECount[deviceID] - 1
			if rem <= 0 {
				delete(s.activeSSECount, deviceID)
			} else {
				s.activeSSECount[deviceID] = rem
			}
			s.cacheMu.Unlock()
		})
	}
}

func (s *DeviceAuthService) hasActiveSSE(deviceID string) bool {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return s.activeSSECount[deviceID] > 0
}

// CreatePairingCode generates a 128-bit one-time pairing code, persists its
// SHA-256 digest, and returns an ello://pair?v=1&... URI containing fp.
func (s *DeviceAuthService) CreatePairingCode(ctx context.Context, req *authmodel.CreatePairingCodeRequest) (*authmodel.PairingCodeResponse, error) {
	if req == nil || !IsValidDeviceRole(req.GetRole()) {
		return nil, errno.ValidationError.WithMessage("role must be 'ui_client' or 'execution_node'.")
	}
	ttl := req.GetTtlSeconds()
	if ttl == 0 {
		ttl = 300
	}
	if ttl < 60 || ttl > 900 {
		return nil, errno.ValidationError.WithMessage("ttl_seconds must be between 60 and 900.")
	}
	hint := req.GetTransportHint()
	if hint == "" {
		hint = "direct"
	}
	if !IsValidTransportHint(hint) {
		return nil, errno.ValidationError.WithMessage("transport_hint must be 'direct' or 'relay'.")
	}

	var labelPtr *string
	if req.Label != nil {
		cleaned, err := ValidateDeviceName(*req.Label)
		if err != nil {
			return nil, err
		}
		labelPtr = &cleaned
	}

	identity, err := s.EnsureIdentity()
	if err != nil {
		return nil, err
	}

	var codeBytes [16]byte
	if _, err := rand.Read(codeBytes[:]); err != nil {
		return nil, fmt.Errorf("generate pairing code: %w", err)
	}
	code := B64URLEncodeNoPad(codeBytes[:])
	codeHash := ComputeCodeHash(code)
	now := s.nowFunc()
	pairID := GenerateIDAt(IDPrefixPairingSession, now)
	expiresAt := now.Add(time.Duration(ttl) * time.Second)
	expiresISO := FormatUTCISO(expiresAt)

	rec := &PairingSessionRecord{
		ID:            pairID,
		CodeHash:      codeHash,
		Role:          req.GetRole(),
		Label:         labelPtr,
		Scopes:        DefaultRoleScopes(req.GetRole()),
		TransportHint: hint,
		ExpiresAt:     expiresISO,
		CreatedAt:     FormatUTCISO(now),
	}
	if err := s.pairings.CreatePairingSession(ctx, rec); err != nil {
		return nil, fmt.Errorf("persist pairing session: %w", err)
	}

	uri, err := FormatPairingURI(s.endpointProvider(), code, identity.ServerFingerprint, req.GetRole(), expiresAt.Unix(), hint)
	if err != nil {
		return nil, fmt.Errorf("format pairing URI: %w", err)
	}

	return &authmodel.PairingCodeResponse{
		PairId:        pairID,
		Uri:           uri,
		CodePreview:   FormatCodePreview(code),
		Role:          req.GetRole(),
		Label:         cloneStringPtr(labelPtr),
		TransportHint: hint,
		ExpiresAt:     expiresISO,
	}, nil
}

// RevokePairingCode invalidates an unused pairing code.
func (s *DeviceAuthService) RevokePairingCode(ctx context.Context, pairID string) error {
	trimmed := strings.TrimSpace(pairID)
	if trimmed == "" {
		return errno.ValidationError.WithMessage("pair_id must not be empty.")
	}
	found, err := s.pairings.RevokePairingSession(ctx, trimmed, FormatUTCISO(s.nowFunc()))
	if err != nil {
		return fmt.Errorf("revoke pairing session: %w", err)
	}
	if !found {
		return errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("pairing_session '%s' was not found.", trimmed)).
			WithDetails(map[string]string{"entity": "pairing_session", "entity_id": trimmed})
	}
	return nil
}

// ExchangePairingCode rate-limits by real client IP, atomically consumes a
// one-time pairing code, issues a revocable device token, and signs the
// client's 128-bit challenge using the server's Ed25519 private key.
// Missing, expired, already-consumed, or malformed codes uniformly return
// 401 PAIRING_CODE_INVALID to prevent enumeration.
func (s *DeviceAuthService) ExchangePairingCode(ctx context.Context, req *authmodel.PairingExchangeRequest, clientIP string) (*authmodel.PairingExchangeResponse, error) {
	if err := s.rateLimiter.CheckAndRecord(clientIP); err != nil {
		return nil, err
	}
	code, challenge, deviceName, err := validateExchangeRequest(req)
	if err != nil {
		return nil, err
	}

	identity, err := s.EnsureIdentity()
	if err != nil {
		return nil, err
	}

	codeHash := ComputeCodeHash(code)
	now := s.nowFunc()
	sessionRec, err := s.loadValidPairingSession(ctx, codeHash, now)
	if err != nil {
		return nil, err
	}

	devRec, deviceToken, rawSecret, err := buildPairedDeviceRecord(identity, sessionRec, req, deviceName, clientIP, now)
	if err != nil {
		return nil, err
	}
	consumed, err := s.devices.CreateDeviceAndConsumePairing(ctx, devRec, sessionRec.ID, devRec.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("consume pairing session: %w", err)
	}
	if !consumed {
		return nil, errno.PairingCodeInvalid
	}

	s.cachePut(&cachedDevice{
		deviceID:  devRec.ID,
		role:      devRec.Role,
		scopes:    append([]string(nil), devRec.Scopes...),
		tokenHash: devRec.TokenHash,
		hostID:    derefString(devRec.HostID),
	}, nil)
	s.registerTokenSecrets(deviceToken, rawSecret)
	s.emitDeviceChange(ctx, "created", devRec, devRec.CreatedAt)

	sig := identity.SignPairingExchange(challenge, devRec.ID, codeHash)
	return &authmodel.PairingExchangeResponse{
		DeviceId:           devRec.ID,
		DeviceToken:        deviceToken,
		Role:               devRec.Role,
		Scopes:             append([]string(nil), devRec.Scopes...),
		ServerId:           identity.ServerID,
		ServerName:         identity.ServerName,
		ServerPublicKey:    identity.ServerPublicKey,
		ServerFingerprint:  identity.ServerFingerprint,
		ChallengeSignature: sig,
	}, nil
}

func validateExchangeRequest(req *authmodel.PairingExchangeRequest) (code, challenge, deviceName string, err error) {
	if req == nil {
		return "", "", "", errno.ValidationError.WithMessage("request body is required.")
	}
	if !IsValidDevicePlatform(req.GetPlatform()) {
		return "", "", "", errno.ValidationError.WithMessage("platform must be one of macos, windows, linux, android, web.")
	}
	deviceName, err = ValidateDeviceName(req.GetDeviceName())
	if err != nil {
		return "", "", "", err
	}
	code = strings.TrimSpace(req.GetCode())
	challenge = strings.TrimSpace(req.GetChallenge())
	if !IsValidPairingCode(code) || !IsValidChallenge(challenge) {
		return "", "", "", errno.PairingCodeInvalid
	}
	return code, challenge, deviceName, nil
}

func (s *DeviceAuthService) loadValidPairingSession(ctx context.Context, codeHash string, now time.Time) (*PairingSessionRecord, error) {
	sessionRec, found, err := s.pairings.GetPairingSessionByCodeHash(ctx, codeHash)
	if err != nil {
		return nil, fmt.Errorf("lookup pairing session: %w", err)
	}
	if !found || sessionRec == nil || sessionRec.ConsumedAt != nil {
		return nil, errno.PairingCodeInvalid
	}
	expiresAt, parseErr := ParseUTCISO(sessionRec.ExpiresAt)
	if parseErr != nil || !expiresAt.After(now) {
		return nil, errno.PairingCodeInvalid
	}
	return sessionRec, nil
}

func buildPairedDeviceRecord(
	identity *ServerIdentity,
	sessionRec *PairingSessionRecord,
	req *authmodel.PairingExchangeRequest,
	deviceName string,
	clientIP string,
	now time.Time,
) (*DeviceRecord, string, string, error) {
	deviceID := GenerateIDAt(constants.PrefixDevice, now)
	var secretBytes [32]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return nil, "", "", fmt.Errorf("generate device token secret: %w", err)
	}
	rawSecret := B64URLEncodeNoPad(secretBytes[:])
	deviceToken, err := BuildDeviceToken(deviceID, rawSecret)
	if err != nil {
		return nil, "", "", fmt.Errorf("build device token: %w", err)
	}

	scopes := sessionRec.Scopes
	if len(scopes) == 0 {
		scopes = DefaultRoleScopes(sessionRec.Role)
	}
	nowISO := FormatUTCISO(now)
	devRec := &DeviceRecord{
		ID:          deviceID,
		Name:        deviceName,
		Role:        sessionRec.Role,
		Scopes:      append([]string(nil), scopes...),
		TokenHash:   ComputeTokenHash(identity.ServerPepper, rawSecret),
		TokenPrefix: ExtractTokenPrefix(deviceID),
		Platform:    req.GetPlatform(),
		PublicKey:   trimOptionalString(req.PublicKey),
		HostID:      trimOptionalString(req.HostId),
		CreatedAt:   nowISO,
		LastSeenAt:  &nowISO,
		LastIP:      trimStringPtr(clientIP),
	}
	return devRec, deviceToken, rawSecret, nil
}

func trimOptionalString(p *string) *string {
	if p == nil {
		return nil
	}
	return trimStringPtr(*p)
}

func trimStringPtr(raw string) *string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil
	}
	return &v
}

// VerifyBearerToken implements mw.TokenVerifier: it first checks the local
// daemon api.token in constant time, then verifies revocable ello_dev_ tokens
// with anti-resurrection revocation caching and constant-time digest matching.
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
	entry, err := s.loadActiveDevice(ctx, deviceID)
	if err != nil || entry == nil {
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
func (s *DeviceAuthService) IssueStreamTicket(_ context.Context, principal *mw.Principal, channel string) (*authmodel.StreamTicketResponse, error) {
	if principal == nil {
		return nil, errno.MissingAuth
	}
	ch := strings.TrimSpace(channel)
	if ch != "" && !IsValidStreamChannel(ch) {
		return nil, errno.ValidationError.WithMessage("channel must be one of events, session, terminal, host_bridge.")
	}

	var allowed []string
	switch principal.Role {
	case mw.RoleExecutionNode, mw.RoleRemoteNode:
		if ch != "" && ch != "host_bridge" {
			return nil, errno.Forbidden.
				WithMessage(fmt.Sprintf("Execution nodes can only request stream tickets for 'host_bridge', not '%s'.", ch)).
				WithDetails(map[string]string{"role": string(principal.Role), "channel": ch})
		}
		allowed = []string{"host_bridge"}
	case mw.RoleUIClient, mw.RoleRemoteMobile:
		if ch == "host_bridge" {
			return nil, errno.Forbidden.
				WithMessage("UI clients are not permitted to request stream tickets for 'host_bridge'.").
				WithDetails(map[string]string{"role": string(principal.Role), "channel": ch})
		}
		if ch != "" {
			allowed = []string{ch}
		} else {
			allowed = []string{"events", "session", "terminal"}
		}
	default:
		if ch != "" {
			allowed = []string{ch}
		}
	}

	ticket, expiresAt := s.streamTickets.Issue(allowed, principal.DeviceID, string(principal.Role))
	return &authmodel.StreamTicketResponse{
		Ticket:     ticket,
		ExpiresAt:  expiresAt,
		TtlSeconds: s.streamTickets.TTLSeconds(),
	}, nil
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
	entry, err := s.loadActiveDevice(ctx, deviceID)
	return entry != nil, err
}

// ListDevices lists paired devices without leaking token hashes or secrets.
func (s *DeviceAuthService) ListDevices(ctx context.Context, includeRevoked bool) (*authmodel.DeviceListResponse, error) {
	rows, err := s.devices.ListDevices(ctx, includeRevoked)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	byDevice, byHost := s.collectOnlineHosts()
	items := make([]*authmodel.DeviceView, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.toDeviceView(row, byDevice, byHost))
	}
	return &authmodel.DeviceListResponse{Items: items}, nil
}

// RenameDevice updates a paired device's display name after rejecting blank or
// control-character names (returning 422 VALIDATION_ERROR, never 500).
func (s *DeviceAuthService) RenameDevice(ctx context.Context, deviceID, rawName string) (*authmodel.DeviceView, error) {
	trimmedID := strings.TrimSpace(deviceID)
	if trimmedID == "" {
		return nil, errno.ValidationError.WithMessage("device_id must not be empty.")
	}
	newName, err := ValidateDeviceName(rawName)
	if err != nil {
		return nil, err
	}
	updated, found, err := s.devices.UpdateDeviceName(ctx, trimmedID, newName)
	if err != nil {
		return nil, fmt.Errorf("rename device: %w", err)
	}
	if !found || updated == nil {
		return nil, errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("device '%s' was not found.", trimmedID)).
			WithDetails(map[string]string{"entity": "device", "entity_id": trimmedID})
	}
	s.emitDeviceChange(ctx, "updated", updated, FormatUTCISO(s.nowFunc()))
	byDevice, byHost := s.collectOnlineHosts()
	return s.toDeviceView(updated, byDevice, byHost), nil
}

// RevokeDevice marks deviceID revoked, advances the anti-resurrection
// revocation generation & tombstone, invalidates pending stream tickets, emits
// a device.deleted change event, and synchronously kicks all active WS (4401)
// and SSE connections for deviceID.
func (s *DeviceAuthService) RevokeDevice(ctx context.Context, deviceID string) (*authmodel.DeviceView, error) {
	trimmedID := strings.TrimSpace(deviceID)
	if trimmedID == "" {
		return nil, errno.ValidationError.WithMessage("device_id must not be empty.")
	}
	nowISO := FormatUTCISO(s.nowFunc())
	revoked, found, err := s.devices.RevokeDevice(ctx, trimmedID, nowISO)
	if err != nil {
		return nil, fmt.Errorf("revoke device: %w", err)
	}
	if !found || revoked == nil {
		return nil, errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("device '%s' was not found.", trimmedID)).
			WithDetails(map[string]string{"entity": "device", "entity_id": trimmedID})
	}

	s.cacheEvictRevoked(trimmedID)
	s.streamTickets.RevokeDevice(trimmedID)
	if s.revocationNotify != nil {
		s.revocationNotify.KickDevice(trimmedID, constants.WSCloseDeviceRevoked, "Device revoked")
	}
	s.emitDeviceChange(ctx, "deleted", revoked, nowISO)
	return s.toDeviceView(revoked, nil, nil), nil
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

// loadActiveDevice resolves an active device while preventing the PR #158
// Round-1 cache resurrection race: if RevokeDevice runs concurrently while a
// cold DB read is in flight, cachePut refuses stale backfill and re-verifies
// tombstone/store state before returning.
func (s *DeviceAuthService) loadActiveDevice(ctx context.Context, deviceID string) (*cachedDevice, error) {
	cached, loadGen, isRevoked := s.cacheGetWithGeneration(deviceID)
	if isRevoked {
		return nil, nil
	}
	if cached != nil {
		return cached, nil
	}

	row, found, err := s.devices.GetDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !found || row == nil || row.RevokedAt != nil {
		return nil, nil
	}
	entry := &cachedDevice{
		deviceID:  row.ID,
		role:      row.Role,
		scopes:    append([]string(nil), row.Scopes...),
		tokenHash: row.TokenHash,
		hostID:    derefString(row.HostID),
	}
	if !s.cachePut(entry, &loadGen) {
		s.cacheMu.Lock()
		_, tombstoned := s.revokedDevices[deviceID]
		s.cacheMu.Unlock()
		if tombstoned {
			return nil, nil
		}
		fresh, freshFound, freshErr := s.devices.GetDevice(ctx, deviceID)
		if freshErr != nil || !freshFound || fresh == nil || fresh.RevokedAt != nil {
			return nil, freshErr
		}
		return entry, nil
	}
	return entry, nil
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
	bgCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(bgCtx, func() {
		_ = s.devices.TouchDeviceLastSeen(bgCtx, deviceID, ts, clientIP)
	})
}

func (s *DeviceAuthService) collectOnlineHosts() (map[string]OnlineHostInfo, map[string]OnlineHostInfo) {
	byDevice := make(map[string]OnlineHostInfo)
	byHost := make(map[string]OnlineHostInfo)
	if s.onlineHosts == nil {
		return byDevice, byHost
	}
	for _, info := range s.onlineHosts.ListOnlineHosts() {
		byHost[info.HostID] = info
		if info.DeviceID != "" {
			byDevice[info.DeviceID] = info
		}
	}
	return byDevice, byHost
}

func (s *DeviceAuthService) toDeviceView(row *DeviceRecord, byDevice, byHost map[string]OnlineHostInfo) *authmodel.DeviceView {
	hostID := cloneStringPtr(row.HostID)
	capabilities := []string{}
	online := false

	if row.RevokedAt == nil {
		if info, ok := byDevice[row.ID]; ok {
			hid := info.HostID
			hostID = &hid
			capabilities = append([]string{}, info.Capabilities...)
			online = true
		} else if hostID != nil {
			if info, ok := byHost[*hostID]; ok {
				capabilities = append([]string{}, info.Capabilities...)
				online = true
			}
		}
		if !online && s.revocationNotify != nil && s.revocationNotify.HasDeviceConnections(row.ID) {
			online = true
		}
		if !online && s.hasActiveSSE(row.ID) {
			online = true
		}
	}

	scopes := make([]string, len(row.Scopes))
	copy(scopes, row.Scopes)

	return &authmodel.DeviceView{
		Id:           row.ID,
		Name:         row.Name,
		Role:         row.Role,
		Scopes:       scopes,
		TokenPrefix:  row.TokenPrefix,
		Platform:     row.Platform,
		PublicKey:    cloneStringPtr(row.PublicKey),
		HostId:       hostID,
		Online:       online,
		Capabilities: capabilities,
		CreatedAt:    row.CreatedAt,
		LastSeenAt:   cloneStringPtr(row.LastSeenAt),
		RevokedAt:    cloneStringPtr(row.RevokedAt),
		LastIp:       cloneStringPtr(row.LastIP),
	}
}

func (s *DeviceAuthService) emitDeviceChange(ctx context.Context, action string, rec *DeviceRecord, at string) {
	if s.changes == nil || rec == nil {
		return
	}
	patch := map[string]string{
		"device_id": rec.ID,
		"name":      rec.Name,
		"role":      rec.Role,
		"platform":  rec.Platform,
	}
	if rec.HostID != nil {
		patch["host_id"] = *rec.HostID
	}
	if rec.RevokedAt != nil {
		patch["revoked_at"] = *rec.RevokedAt
	}
	ev, err := s.changes.AppendChangeEvent(ctx, "device", action, rec.ID, nil, map[string]string{}, patch, at)
	if err == nil && s.onChangeEvent != nil {
		s.onChangeEvent(ev)
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
