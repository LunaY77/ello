// Package auth implements Ello's control-plane authentication, pairing, and
// bootstrap services:
//   - Persistent Ed25519 server identity storage (ServerIdentityStore) with
//     symlink/junction defense and exclusive first-boot publication via pkg/safefs.
//   - One-time pairing codes (ello://pair?v=1 via pkg/pairing and pkg/netguard)
//     and Ed25519 challenge-response exchange with per-IP sliding-window rate
//     limiting.
//   - Revocable device Bearer tokens (ello_dev_) and single-use SSE/WS stream
//     tickets (stk_) with bounded anti-resurrection revocation caching and
//     synchronous 4401 disconnect kicks.
//   - Optimistic-locked global app settings, incremental change_events polling,
//     and first-screen health/bootstrap snapshots over SQLite WAL.
package auth

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	lastSeenThrottleWindow    = 60 * time.Second
	defaultMaxDeviceCacheSize = 4096
)

type cachedDevice struct {
	deviceID  string
	role      string
	scopes    []string
	tokenHash string
	hostID    string
}

// DeviceAuthConfig configures DeviceAuthService over a real SQLite DBPair plus
// optional runtime seams (identity, revocation notifier, online host registry).
type DeviceAuthConfig struct {
	APIToken           string
	DB                 *dal.DBPair
	IdentityStore      *ServerIdentityStore
	StreamTickets      *StreamTicketStore
	RateLimiter        *PairingExchangeRateLimiter
	RevocationNotifier RevocationNotifier
	OnlineHosts        OnlineHostProvider
	SecretRegistrar    SecretRegistrar
	EndpointProvider   func() string
	NowFunc            func() time.Time
	MaxCacheEntries    int
}

// DeviceAuthService coordinates one-time pairing codes, Ed25519 challenge
// exchange, device lifecycle management, revocable device Bearer token
// verification with anti-resurrection cache protection, stream tickets, and
// instant 4401 revocation kicks.
//
// Concurrency invariant: all in-memory caches (activeCache/activeOrder,
// revokedDevices/revokedOrder, revocationGen, lastSeenAt, activeSSECount) are
// guarded by cacheMu. Every RevokeDevice call increments revocationGen and
// inserts a bounded tombstone before evicting activeCache so a concurrent cold
// DB read captured before revocation can never resurrect a revoked device.
type DeviceAuthService struct {
	apiTokenBytes    []byte
	db               *dal.DBPair
	devices          *dal.PairedDeviceRepo
	pairings         *dal.PairingSessionRepo
	identityStore    *ServerIdentityStore
	streamTickets    *StreamTicketStore
	rateLimiter      *PairingExchangeRateLimiter
	revocationNotify RevocationNotifier
	onlineHosts      OnlineHostProvider
	registrar        SecretRegistrar
	endpointProvider func() string
	nowFunc          func() time.Time

	// onAfterColdRead is an optional whitebox hook used by concurrency tests to
	// pause a cold-cache DB read immediately before cachePut.
	onAfterColdRead func(deviceID string)

	cacheMu         sync.Mutex
	maxCacheEntries int
	activeCache     map[string]*cachedDevice
	activeOrder     *list.List
	activeElems     map[string]*list.Element
	lastSeenAt      map[string]time.Time
	activeSSECount  map[string]int
	revocationGen   uint64
	revokedDevices  map[string]*list.Element
	revokedOrder    *list.List
}

// NewDeviceAuthService constructs a DeviceAuthService backed by cfg.DB.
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
		limiter = NewPairingExchangeRateLimiter(
			DefaultPairingExchangeMaxRequests,
			DefaultPairingExchangeWindow,
			DefaultMaxTrackedClients,
			nowFn,
		)
	}
	ep := cfg.EndpointProvider
	if ep == nil {
		ep = func() string { return constants.DefaultLoopbackEndpoint }
	}
	maxCache := cfg.MaxCacheEntries
	if maxCache <= 0 {
		maxCache = defaultMaxDeviceCacheSize
	}
	var devRepo *dal.PairedDeviceRepo
	var pairRepo *dal.PairingSessionRepo
	if cfg.DB != nil {
		devRepo = cfg.DB.Devices()
		pairRepo = cfg.DB.PairingSessions()
	}
	return &DeviceAuthService{
		apiTokenBytes:    []byte(cfg.APIToken),
		db:               cfg.DB,
		devices:          devRepo,
		pairings:         pairRepo,
		identityStore:    cfg.IdentityStore,
		streamTickets:    tickets,
		rateLimiter:      limiter,
		revocationNotify: cfg.RevocationNotifier,
		onlineHosts:      cfg.OnlineHosts,
		registrar:        cfg.SecretRegistrar,
		endpointProvider: ep,
		nowFunc:          nowFn,
		maxCacheEntries:  maxCache,
		activeCache:      make(map[string]*cachedDevice),
		activeOrder:      list.New(),
		activeElems:      make(map[string]*list.Element),
		lastSeenAt:       make(map[string]time.Time),
		activeSSECount:   make(map[string]int),
		revokedDevices:   make(map[string]*list.Element),
		revokedOrder:     list.New(),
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

// TrackSSEConnection increments active SSE connection count for deviceID and
// returns an idempotent cleanup function to defer on stream exit.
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
			if rem := s.activeSSECount[deviceID] - 1; rem <= 0 {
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
// SHA-256 digest, and returns an ello://pair?v=1&... URI containing the
// server's Ed25519 public key fingerprint.
func (s *DeviceAuthService) CreatePairingCode(
	ctx context.Context,
	req *authmodel.CreatePairingCodeRequest,
) (*authmodel.PairingCodeResponse, error) {
	ttl, hint, labelPtr, err := validateCreatePairingRequest(req)
	if err != nil {
		return nil, err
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
	now := s.nowFunc()
	pairID, err := GenerateIDAtChecked(IDPrefixPairingSession, now)
	if err != nil {
		return nil, fmt.Errorf("generate pairing session id: %w", err)
	}
	expiresAt := now.Add(time.Duration(ttl) * time.Second)
	expiresISO := FormatUTCISO(expiresAt)

	scopesJSON, err := marshalScopesJSON(DefaultRoleScopes(req.GetRole()))
	if err != nil {
		return nil, err
	}
	row := &model.PairingSession{
		ID:            pairID,
		CodeHash:      ComputeCodeHash(code),
		Role:          req.GetRole(),
		Label:         labelPtr,
		ScopesJSON:    scopesJSON,
		TransportHint: hint,
		ExpiresAt:     expiresISO,
		CreatedAt:     FormatUTCISO(now),
	}
	if err := s.pairings.Create(ctx, row); err != nil {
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
	err := s.pairings.Revoke(ctx, trimmed)
	if errors.Is(err, errno.ResourceNotFound) {
		return errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("pairing_session '%s' was not found.", trimmed)).
			WithDetails(map[string]string{"entity": "pairing_session", "entity_id": trimmed})
	}
	if err != nil {
		return fmt.Errorf("revoke pairing session: %w", err)
	}
	return nil
}

// ExchangePairingCode rate-limits by real client IP, atomically consumes a
// one-time pairing code, issues a revocable device token, and signs the
// client's 128-bit challenge using the server's Ed25519 private key.
//
// Security invariant: missing, expired, already-consumed, or malformed codes
// uniformly return 401 PAIRING_CODE_INVALID to prevent pairing-code enumeration.
func (s *DeviceAuthService) ExchangePairingCode(
	ctx context.Context,
	req *authmodel.PairingExchangeRequest,
	clientIP string,
) (*authmodel.PairingExchangeResponse, error) {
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
	sessionRow, err := s.loadValidPairingSession(ctx, codeHash, now)
	if err != nil {
		return nil, err
	}

	devRow, scopes, deviceToken, rawSecret, err := buildPairedDeviceRow(identity, sessionRow, req, deviceName, clientIP, now)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.pairings.ConsumeByIDAndCreateDevice(ctx, sessionRow.ID, now, devRow); err != nil {
		if errors.Is(err, errno.PairingCodeInvalid) {
			return nil, errno.PairingCodeInvalid
		}
		return nil, fmt.Errorf("consume pairing session: %w", err)
	}

	s.cachePut(&cachedDevice{
		deviceID:  devRow.ID,
		role:      devRow.Role,
		scopes:    append([]string(nil), scopes...),
		tokenHash: devRow.TokenHash,
		hostID:    derefString(devRow.HostID),
	}, nil)
	s.registerTokenSecrets(deviceToken, rawSecret)

	return &authmodel.PairingExchangeResponse{
		DeviceId:           devRow.ID,
		DeviceToken:        deviceToken,
		Role:               devRow.Role,
		Scopes:             append([]string(nil), scopes...),
		ServerId:           identity.ServerID,
		ServerName:         identity.ServerName,
		ServerPublicKey:    identity.ServerPublicKey,
		ServerFingerprint:  identity.ServerFingerprint,
		ChallengeSignature: identity.SignPairingExchange(challenge, devRow.ID, codeHash),
	}, nil
}

// ListDevices lists paired devices without leaking token hashes or secrets.
func (s *DeviceAuthService) ListDevices(ctx context.Context, includeRevoked bool) (*authmodel.DeviceListResponse, error) {
	rows, err := s.devices.List(ctx, dal.DeviceFilter{IncludeRevoked: includeRevoked})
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
// control-character names (returning 422 VALIDATION_ERROR).
func (s *DeviceAuthService) RenameDevice(ctx context.Context, deviceID, rawName string) (*authmodel.DeviceView, error) {
	trimmedID := strings.TrimSpace(deviceID)
	if trimmedID == "" {
		return nil, errno.ValidationError.WithMessage("device_id must not be empty.")
	}
	newName, err := ValidateDeviceName(rawName)
	if err != nil {
		return nil, err
	}
	updated, err := s.devices.Rename(ctx, trimmedID, newName)
	if errors.Is(err, errno.ResourceNotFound) {
		return nil, errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("device '%s' was not found.", trimmedID)).
			WithDetails(map[string]string{"entity": "device", "entity_id": trimmedID})
	}
	if err != nil {
		return nil, fmt.Errorf("rename device: %w", err)
	}
	byDevice, byHost := s.collectOnlineHosts()
	return s.toDeviceView(updated, byDevice, byHost), nil
}

// RevokeDevice marks deviceID revoked, advances the anti-resurrection
// revocation generation & tombstone, invalidates pending stream tickets, and
// synchronously kicks all active WS (4401) and SSE connections for deviceID.
func (s *DeviceAuthService) RevokeDevice(ctx context.Context, deviceID string) (*authmodel.DeviceView, error) {
	trimmedID := strings.TrimSpace(deviceID)
	if trimmedID == "" {
		return nil, errno.ValidationError.WithMessage("device_id must not be empty.")
	}
	revoked, err := s.devices.Revoke(ctx, trimmedID)
	if errors.Is(err, errno.ResourceNotFound) {
		return nil, errno.ResourceNotFound.
			WithMessage(fmt.Sprintf("device '%s' was not found.", trimmedID)).
			WithDetails(map[string]string{"entity": "device", "entity_id": trimmedID})
	}
	if err != nil {
		return nil, fmt.Errorf("revoke device: %w", err)
	}

	s.cacheEvictRevoked(trimmedID)
	s.streamTickets.RevokeDevice(trimmedID)
	if s.revocationNotify != nil {
		s.revocationNotify.KickDevice(trimmedID, constants.WSCloseDeviceRevoked, "Device revoked")
	}
	return s.toDeviceView(revoked, nil, nil), nil
}

func (s *DeviceAuthService) loadValidPairingSession(ctx context.Context, codeHash string, now time.Time) (*model.PairingSession, error) {
	row, err := s.pairings.GetByCodeHash(ctx, codeHash)
	if err != nil {
		if errors.Is(err, errno.PairingCodeInvalid) {
			return nil, errno.PairingCodeInvalid
		}
		return nil, fmt.Errorf("lookup pairing session: %w", err)
	}
	if row == nil || row.ConsumedAt != nil {
		return nil, errno.PairingCodeInvalid
	}
	expiresAt, parseErr := ParseUTCISO(row.ExpiresAt)
	if parseErr != nil {
		slog.Warn("malformed pairing session expires_at; treating code as invalid",
			"pair_id", row.ID, "expires_at", row.ExpiresAt, "error", parseErr)
		return nil, errno.PairingCodeInvalid
	}
	if !expiresAt.After(now) {
		return nil, errno.PairingCodeInvalid
	}
	return row, nil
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

func (s *DeviceAuthService) toDeviceView(
	row *model.PairedDevice,
	byDevice, byHost map[string]OnlineHostInfo,
) *authmodel.DeviceView {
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

	return &authmodel.DeviceView{
		Id:           row.ID,
		Name:         row.Name,
		Role:         row.Role,
		Scopes:       unmarshalScopesJSON(row.ID, row.ScopesJSON),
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

func validateCreatePairingRequest(req *authmodel.CreatePairingCodeRequest) (int32, string, *string, error) {
	if req == nil || !IsValidDeviceRole(req.GetRole()) {
		return 0, "", nil, errno.ValidationError.WithMessage("role must be 'ui_client' or 'execution_node'.")
	}
	var ttl int32 = 300
	if req.TtlSeconds != nil {
		ttl = *req.TtlSeconds
		if ttl < 60 || ttl > 900 {
			return 0, "", nil, errno.ValidationError.WithMessage("ttl_seconds must be between 60 and 900.")
		}
	}
	hint := "direct"
	if req.TransportHint != nil {
		hint = *req.TransportHint
		if !IsValidTransportHint(hint) {
			return 0, "", nil, errno.ValidationError.WithMessage("transport_hint must be 'direct' or 'relay'.")
		}
	}
	var labelPtr *string
	if req.Label != nil {
		cleaned, err := ValidateDeviceName(*req.Label)
		if err != nil {
			return 0, "", nil, err
		}
		labelPtr = &cleaned
	}
	return ttl, hint, labelPtr, nil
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

func buildPairedDeviceRow(
	identity *ServerIdentity,
	sessionRow *model.PairingSession,
	req *authmodel.PairingExchangeRequest,
	deviceName, clientIP string,
	now time.Time,
) (*model.PairedDevice, []string, string, string, error) {
	deviceID, err := GenerateIDAtChecked(constants.PrefixDevice, now)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("generate device id: %w", err)
	}
	var secretBytes [32]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return nil, nil, "", "", fmt.Errorf("generate device token secret: %w", err)
	}
	rawSecret := B64URLEncodeNoPad(secretBytes[:])
	deviceToken, err := BuildDeviceToken(deviceID, rawSecret)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("build device token: %w", err)
	}

	scopes := unmarshalScopesJSON(sessionRow.ID, sessionRow.ScopesJSON)
	if len(scopes) == 0 {
		scopes = DefaultRoleScopes(sessionRow.Role)
	}
	scopesJSON, err := marshalScopesJSON(scopes)
	if err != nil {
		return nil, nil, "", "", err
	}
	nowISO := FormatUTCISO(now)
	row := &model.PairedDevice{
		ID:          deviceID,
		Name:        deviceName,
		Role:        sessionRow.Role,
		ScopesJSON:  scopesJSON,
		TokenHash:   ComputeTokenHash(identity.ServerPepper, rawSecret),
		TokenPrefix: ExtractTokenPrefix(deviceID),
		Platform:    req.GetPlatform(),
		PublicKey:   trimOptionalString(req.PublicKey),
		HostID:      trimOptionalString(req.HostId),
		CreatedAt:   nowISO,
		LastSeenAt:  &nowISO,
		LastIP:      trimStringPtr(clientIP),
	}
	return row, scopes, deviceToken, rawSecret, nil
}

func marshalScopesJSON(scopes []string) (string, error) {
	if len(scopes) == 0 {
		return "[]", nil
	}
	raw, err := sonic.MarshalString(scopes)
	if err != nil {
		return "", fmt.Errorf("marshal scopes json: %w", err)
	}
	return raw, nil
}

// unmarshalScopesJSON decodes a persisted JSON scope array, failing closed to
// an empty slice with a structured warning if the column is corrupted.
func unmarshalScopesJSON(entityID, raw string) []string {
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("malformed scopes_json; failing closed to empty scopes",
			"entity_id", entityID, "error", err)
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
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
