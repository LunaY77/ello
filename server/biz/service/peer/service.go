package peer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	peermodel "github.com/LunaY77/ello/server/biz/model/public/peer"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/logger"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// Production timing and capacity defaults for peer federation.
const (
	DefaultHeartbeatInterval    = 15 * time.Second
	DefaultReadTimeout          = 45 * time.Second
	DefaultSleepJumpThreshold   = 30 * time.Second
	DefaultReconnectMinBackoff  = 1 * time.Second
	DefaultReconnectMaxBackoff  = 15 * time.Second
	DefaultStaleThreshold       = 150 * time.Second
	DefaultReconnectGracePeriod = 3 * time.Hour
	DefaultOutboxTTL            = 24 * time.Hour
	DefaultMaxOutboxPerPeer     = 1024
	DefaultReceiptRetention     = 30 * 24 * time.Hour
	DefaultMaxReceipts          = 10000
	DefaultRPCTimeout           = 30 * time.Second
)

// LocalProxyDispatcher executes an operator-proxied /v1/* HTTP request against
// the local Hertz control-plane engine when this server receives an inbound
// peer.proxy.http request over the authenticated WebSocket tunnel.
type LocalProxyDispatcher func(
	ctx context.Context,
	method string,
	pathAndQuery string,
	headers map[string]string,
	body []byte,
) (statusCode int, respHeaders map[string]string, respBody []byte, err error)

// Config configures the peer federation Service.
type Config struct {
	DB              *dal.DBPair
	IdentityStore   *authsvc.ServerIdentityStore
	MasterKey       []byte
	Mailbox         *mailbox.Service
	Swarm           *swarm.Service
	EventWaits      *eventwait.Service
	Inbox           *inbox.Service
	WorkItems       *workitem.Service
	Tailscale       *netguard.TailscaleClient
	RateLimiter     *authsvc.PairingExchangeRateLimiter
	Redactor        *eventbus.SecretRedactor
	SecretRegistrar authsvc.SecretRegistrar
	HTTPClient      *http.Client
	Transport       Transport

	// AdvertiseEndpointProvider returns the local server's reachable HTTP(S)
	// base URL for ello://pair?v=1&...&r=p invites when --endpoint is omitted.
	AdvertiseEndpointProvider func() string
	// ListenPortProvider returns the local server's active TCP listen port.
	ListenPortProvider func() int
	// LocalProxy executes inbound operator --target <peer> requests locally.
	LocalProxy LocalProxyDispatcher

	HeartbeatInterval    time.Duration
	ReadTimeout          time.Duration
	SleepJumpThreshold   time.Duration
	ReconnectMinBackoff  time.Duration
	ReconnectMaxBackoff  time.Duration
	StaleThreshold       time.Duration
	ReconnectGracePeriod time.Duration
	OutboxTTL            time.Duration
	MaxOutboxPerPeer     int
	ReceiptRetention     time.Duration
	MaxReceipts          int
	RPCTimeout           time.Duration
	NowFunc              func() time.Time
}

// Service coordinates mutual Ed25519 peer pairing, full-duplex WebSocket
// tunnels, durable peer_outbox delivery, peer_mutation_receipts deduplication,
// 3-hour lid-sleep grace windows, startup crash-orphan recovery, peer_ask
// approval gating, and operator --target proxying.
type Service struct {
	cfg           Config
	db            *dal.DBPair
	identityStore *authsvc.ServerIdentityStore
	cipher        *TokenCipher
	transport     Transport
	wsTransport   *WSPeerTransport
	rateLimiter   *authsvc.PairingExchangeRateLimiter
	httpClient    *http.Client
	redactor      *eventbus.SecretRedactor
	registrar     authsvc.SecretRegistrar
	nowFunc       func() time.Time

	drainMu       sync.Mutex
	drainingPeers map[string]bool
	drainAgain    map[string]bool

	askWaitMu  sync.Mutex
	askWaiters map[string]chan *peerMailReplyWire

	execMu      sync.RWMutex
	execHandler ExecChannelHandler

	lifecycleMu sync.Mutex
	started     bool
	closed      bool
	bgCtx       context.Context
	bgCancel    context.CancelFunc
	bgWg        sync.WaitGroup
}

// NewService validates cfg and constructs a peer federation Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.DB == nil {
		return nil, errors.New("peer service requires DBPair")
	}
	if cfg.IdentityStore == nil {
		return nil, errors.New("peer service requires ServerIdentityStore")
	}
	tokenCipher, err := NewTokenCipher(cfg.MasterKey)
	if err != nil {
		return nil, err
	}
	norm := normalizeConfig(cfg)
	limiter := norm.RateLimiter
	if limiter == nil {
		limiter = authsvc.NewPairingExchangeRateLimiter(
			authsvc.DefaultPairingExchangeMaxRequests,
			authsvc.DefaultPairingExchangeWindow,
			authsvc.DefaultMaxTrackedClients,
			norm.NowFunc,
		)
	}
	httpCli := norm.HTTPClient
	if httpCli == nil {
		tr := netguard.NewSafeHTTPTransport(10*time.Second, netguard.DialPolicy{
			AllowLoopback: true,
			AllowPrivate:  true,
		})
		httpCli = &http.Client{
			Transport: tr,
			Timeout:   15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	red := norm.Redactor
	if red == nil {
		red = eventbus.NewSecretRedactor()
	}

	s := &Service{
		cfg:           norm,
		db:            norm.DB,
		identityStore: norm.IdentityStore,
		cipher:        tokenCipher,
		rateLimiter:   limiter,
		httpClient:    httpCli,
		redactor:      red,
		registrar:     norm.SecretRegistrar,
		nowFunc:       norm.NowFunc,
		drainingPeers: make(map[string]bool),
		drainAgain:    make(map[string]bool),
		askWaiters:    make(map[string]chan *peerMailReplyWire),
	}
	if norm.Transport != nil {
		s.transport = norm.Transport
		if wst, ok := norm.Transport.(*WSPeerTransport); ok {
			s.wsTransport = wst
		}
	} else {
		wst := NewWSPeerTransport(s)
		s.wsTransport = wst
		s.transport = wst
	}
	return s, nil
}

func normalizeConfig(cfg Config) Config {
	out := cfg
	if out.NowFunc == nil {
		out.NowFunc = func() time.Time { return time.Now().UTC() }
	}
	if out.HeartbeatInterval <= 0 {
		out.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if out.ReadTimeout <= 0 {
		out.ReadTimeout = DefaultReadTimeout
	}
	if out.SleepJumpThreshold <= 0 {
		out.SleepJumpThreshold = DefaultSleepJumpThreshold
	}
	if out.ReconnectMinBackoff <= 0 {
		out.ReconnectMinBackoff = DefaultReconnectMinBackoff
	}
	if out.ReconnectMaxBackoff <= 0 {
		out.ReconnectMaxBackoff = DefaultReconnectMaxBackoff
	}
	if out.StaleThreshold <= 0 {
		out.StaleThreshold = DefaultStaleThreshold
	}
	if out.ReconnectGracePeriod <= 0 {
		out.ReconnectGracePeriod = DefaultReconnectGracePeriod
	}
	if out.OutboxTTL <= 0 {
		out.OutboxTTL = DefaultOutboxTTL
	}
	if out.MaxOutboxPerPeer <= 0 {
		out.MaxOutboxPerPeer = DefaultMaxOutboxPerPeer
	}
	if out.ReceiptRetention <= 0 {
		out.ReceiptRetention = DefaultReceiptRetention
	}
	if out.MaxReceipts <= 0 {
		out.MaxReceipts = DefaultMaxReceipts
	}
	if out.RPCTimeout <= 0 {
		out.RPCTimeout = DefaultRPCTimeout
	}
	return out
}

// Start performs startup crash-orphan recovery, registers existing encrypted
// peer tokens with the SecretRedactor, launches outbound tunnel loops for all
// non-revoked paired servers with configured endpoints, and runs periodic
// grace-deadline and outbox/receipt maintenance sweeps.
func (s *Service) Start(ctx context.Context) error {
	s.lifecycleMu.Lock()
	if s.closed {
		s.lifecycleMu.Unlock()
		return errno.ServiceUnavailable.WithMessage("Peer service is closed.")
	}
	if s.started {
		s.lifecycleMu.Unlock()
		return nil
	}
	s.started = true
	bgCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.bgCtx = bgCtx
	s.bgCancel = cancel
	s.lifecycleMu.Unlock()

	if err := s.RecoverOrphanedLinksOnStartup(bgCtx); err != nil {
		logger.WarnErr(bgCtx, "peer startup orphan link recovery failed", err)
	}
	s.registerPersistedSecrets(bgCtx)
	if err := s.transport.Start(bgCtx); err != nil {
		return err
	}

	peers, err := s.db.ReaderQuery.PairedServer.WithContext(bgCtx).
		Where(s.db.ReaderQuery.PairedServer.RevokedAt.IsNull()).
		Find()
	if err == nil {
		for _, p := range peers {
			if p.Endpoint != nil && strings.TrimSpace(*p.Endpoint) != "" && p.OutboundTokenCipher != "" {
				s.transport.EnsurePeerLoop(p.ID)
			}
		}
	}

	sweepInterval := min(max(s.cfg.HeartbeatInterval, 100*time.Millisecond), 10*time.Second)
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				s.runMaintenanceTick(bgCtx)
			}
		}
	}()
	return nil
}

// Close idempotently stops background maintenance loops and drains all active
// WebSocket peer tunnels.
func (s *Service) Close(ctx context.Context) error {
	s.lifecycleMu.Lock()
	if s.closed {
		s.lifecycleMu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.bgCancel
	s.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		s.bgWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	if s.transport != nil {
		return s.transport.Close(ctx)
	}
	return nil
}

// WSTunnelTransport returns the underlying WebSocket transport for mounting
// GET /v1/peers/tunnel when active.
func (s *Service) WSTunnelTransport() *WSPeerTransport {
	return s.wsTransport
}

// Transport returns the configured Transport implementation.
func (s *Service) Transport() Transport {
	return s.transport
}

// SetLocalProxy registers or updates the LocalProxyDispatcher used by
// operator --target <peer> requests arriving over the peer tunnel.
func (s *Service) SetLocalProxy(fn LocalProxyDispatcher) {
	if s != nil {
		s.cfg.LocalProxy = fn
	}
}

func (s *Service) ensureIdentity() (*authsvc.ServerIdentity, error) {
	id, err := s.identityStore.LoadOrCreate()
	if err != nil {
		return nil, errno.ServiceUnavailable.WithCause(err).WithMessage("Failed to load local server Ed25519 identity.")
	}
	return id, nil
}

func (s *Service) registerSecret(secret string) {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return
	}
	if s.registrar != nil {
		s.registrar.RegisterSecret(trimmed)
	}
}

func (s *Service) registerPersistedSecrets(ctx context.Context) {
	rows, err := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Where(s.db.ReaderQuery.PairedServer.RevokedAt.IsNull()).
		Find()
	if err != nil {
		return
	}
	for _, r := range rows {
		if r.OutboundTokenCipher == "" {
			continue
		}
		if plain, dErr := s.cipher.Decrypt(r.OutboundTokenCipher); dErr == nil {
			s.registerSecret(plain)
		}
	}
}

func (s *Service) collectLocalBotSummaries(ctx context.Context) []*peermodel.PeerCachedBotSummary {
	b := s.db.ReaderQuery.Bot
	rows, err := b.WithContext(ctx).
		Where(b.ArchivedAt.IsNull()).
		Order(b.NameKey.Asc()).
		Find()
	if err != nil {
		return []*peermodel.PeerCachedBotSummary{}
	}
	out := make([]*peermodel.PeerCachedBotSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, &peermodel.PeerCachedBotSummary{
			Id:               r.ID,
			Name:             r.Name,
			Role:             r.Role,
			Enabled:          r.Enabled != 0,
			Paused:           r.Paused != 0,
			DefaultHarnessId: r.DefaultHarnessID,
		})
	}
	return out
}

func marshalCachedBotsJSON(bots []*peermodel.PeerCachedBotSummary) string {
	if len(bots) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(bots)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func unmarshalCachedBotsJSON(raw string) []*peermodel.PeerCachedBotSummary {
	if strings.TrimSpace(raw) == "" {
		return []*peermodel.PeerCachedBotSummary{}
	}
	var out []*peermodel.PeerCachedBotSummary
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []*peermodel.PeerCachedBotSummary{}
	}
	return out
}

func (s *Service) runMaintenanceTick(ctx context.Context) {
	now := s.nowFunc()
	_ = s.expireDueOutboxItems(ctx, "", dal.FormatISO(now))
	_ = s.SweepExpiredLinks(ctx, now)
	_ = s.PruneMutationReceipts(ctx, now)

	peers, err := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Where(s.db.ReaderQuery.PairedServer.RevokedAt.IsNull()).
		Find()
	if err != nil {
		return
	}
	for _, p := range peers {
		if s.IsPeerOnline(p) {
			s.TriggerOutboxDrain(ctx, p.ID)
		} else {
			_ = s.markPeerLinksUnverifiableIfStale(ctx, p, now)
		}
	}
}

// NotifyTaskUpdatedInTx is invoked inside swarm.Service's WriteTx whenever a
// local delegation task changes status or progress so inbound federated
// delegations atomically enqueue reverse updates into peer_outbox.
func (s *Service) NotifyTaskUpdatedInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.DelegationTask,
	disp *model.DelegationDispatch,
	nowISO string,
) (string, error) {
	return s.enqueueInboundTaskUpdateInTx(ctx, tx, task, disp, nowISO)
}

// NotifyReplyPersistedInTx is invoked inside mailbox.Service's WriteTx whenever
// a local Bot replies to an inbound federated message so peer.mail.reply is
// atomically persisted into peer_outbox.
func (s *Service) NotifyReplyPersistedInTx(
	ctx context.Context,
	tx *query.Query,
	origMsg *model.BotMessage,
	replyMsg *model.BotMessage,
	nowISO string,
) (string, error) {
	return s.enqueueInboundMailReplyInTx(ctx, tx, origMsg, replyMsg, nowISO)
}
