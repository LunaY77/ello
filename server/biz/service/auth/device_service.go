package auth

import (
	"container/list"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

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
// optional non-persistence seams (identity, revocation notifier, online hosts).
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
// exchange, revocable device Bearer token verification with anti-resurrection
// cache protection, stream tickets, and instant 4401 revocation kicks.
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

	// onAfterColdRead is an optional hook used by whitebox concurrency tests to
	// pause a cold-cache device read right before cachePut.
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

// TrackSSEConnection increments/decrements active SSE count for deviceID and
// returns an idempotent cleanup function to be deferred on stream exit.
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
// SHA-256 digest, and returns an ello://pair?v=1&... URI containing fp.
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
// Missing, expired, already-consumed, or malformed codes uniformly return
// 401 PAIRING_CODE_INVALID to prevent enumeration.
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
	if parseErr != nil || !expiresAt.After(now) {
		return nil, errno.PairingCodeInvalid
	}
	return row, nil
}
