package connector

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// KindFeishu is the canonical adapter kind for Feishu connectors.
const KindFeishu = "feishu"

const (
	defaultFeishuChunkChars    = 4000
	defaultFeishuDedupeMinutes = 60
	defaultFeishuDedupeCap     = 4096
)

// FeishuAdapterConfig captures typed non-sensitive Feishu settings stored in config_json.
type FeishuAdapterConfig struct {
	ChunkChars          int     `json:"chunk_chars"`
	DedupeWindowMinutes int     `json:"dedupe_window_minutes"`
	ReactionEmoji       *string `json:"reaction_emoji"`
	BaseURL             string  `json:"base_url"`
	VerificationToken   string  `json:"verification_token"`
}

// FeishuInboundFrame is the normalized event payload delivered by a Feishu WS client.
type FeishuInboundFrame struct {
	SenderOpenID string
	MessageID    string
	MessageType  string
	ChatType     string
	ChatID       string
	ParentID     string
	Content      string
	Mentions     map[string]string
}

// FeishuSocketParams carries runtime credentials and callbacks to a FeishuSocketRunner.
type FeishuSocketParams struct {
	AppID             string
	AppSecret         string
	EncryptKey        string
	VerificationToken string
	Domain            string
	OnReady           func()
	OnDisconnected    func()
	OnError           func(err error)
	OnFrame           func(ctx context.Context, frame FeishuInboundFrame) error
}

// FeishuSocketRunner owns the Feishu WebSocket long-connection loop.
type FeishuSocketRunner interface {
	Run(ctx context.Context, params FeishuSocketParams) error
}

// FeishuAPIFactory constructs a FeishuAPI instance for given credentials and base URL.
type FeishuAPIFactory func(appID, appSecret, baseURL string) FeishuAPI

// FeishuAdapter implements Adapter for Feishu using the official Lark Go SDK WS client.
type FeishuAdapter struct {
	cfg        RuntimeConfig
	adapterCfg FeishuAdapterConfig
	secrets    SecretStore
	apiFactory FeishuAPIFactory
	runner     FeishuSocketRunner
	clock      func() time.Time

	mu        sync.Mutex
	api       FeishuAPI
	state     ConnectionState
	lastError *string
	cancel    context.CancelFunc
	doneCh    chan struct{}

	dedupe *boundedStringLRU
}

// NewFeishuAdapter constructs a FeishuAdapter from cfg and secrets.
func NewFeishuAdapter(
	cfg RuntimeConfig,
	secrets SecretStore,
	apiFactory FeishuAPIFactory,
	runner FeishuSocketRunner,
	clock func() time.Time,
) (*FeishuAdapter, error) {
	acfg, err := parseFeishuAdapterConfig(cfg.ConfigJSON)
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	if apiFactory == nil {
		apiFactory = func(appID, appSecret, baseURL string) FeishuAPI {
			return NewSDKFeishuClient(appID, appSecret, WithFeishuBaseURL(baseURL), WithFeishuClock(clock))
		}
	}
	if runner == nil {
		runner = &SDKFeishuSocketRunner{}
	}
	return &FeishuAdapter{
		cfg:        cfg,
		adapterCfg: acfg,
		secrets:    secrets,
		apiFactory: apiFactory,
		runner:     runner,
		clock:      clock,
		state:      StateDisconnected,
		dedupe:     newBoundedStringLRU(defaultFeishuDedupeCap),
	}, nil
}

// Kind returns KindFeishu.
func (a *FeishuAdapter) Kind() string { return KindFeishu }

// ChunkLimit returns the configured outbound chunk character limit.
func (a *FeishuAdapter) ChunkLimit() int { return a.adapterCfg.ChunkChars }

// DedupeWindow returns the configured outbox deduplication window.
func (a *FeishuAdapter) DedupeWindow() time.Duration {
	return time.Duration(a.adapterCfg.DedupeWindowMinutes) * time.Minute
}

func (a *FeishuAdapter) resolveCredentials(ctx context.Context) (appID, appSecret, encryptKey string, err error) {
	if a.cfg.AppID != nil {
		appID = strings.TrimSpace(*a.cfg.AppID)
	}
	secretVal, _, err := a.secrets.Resolve(ctx, a.cfg.SecretRef)
	if err != nil {
		return "", "", "", err
	}
	appSecret = strings.TrimSpace(secretVal)
	encRef := extractEncryptKeyRef(string(a.cfg.ConfigJSON))
	if encRef != nil {
		encVal, _, encErr := a.secrets.Resolve(ctx, encRef)
		if encErr != nil {
			return "", "", "", encErr
		}
		encryptKey = strings.TrimSpace(encVal)
	}
	return appID, appSecret, encryptKey, nil
}

func (a *FeishuAdapter) effectiveBaseURL() string {
	if a.cfg.Endpoint != nil && strings.TrimSpace(*a.cfg.Endpoint) != "" {
		return strings.TrimSpace(*a.cfg.Endpoint)
	}
	return a.adapterCfg.BaseURL
}

// Connect resolves encrypted credentials, initializes the Feishu API client,
// and launches the WS long-connection loop under gopool.CtxGo.
func (a *FeishuAdapter) Connect(ctx context.Context, rt RuntimeContext) error {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	appID, appSecret, encryptKey, err := a.resolveCredentials(ctx)
	if err != nil {
		return err
	}
	if appID == "" || appSecret == "" {
		errMsg := "missing_credentials: app_id and app_secret are required"
		a.setState(StateError, &errMsg)
		return errno.ConnectorSecretError.
			WithMessage("Feishu connector requires both app_id and resolved app_secret.").
			WithDetails(map[string]string{"connector_id": rt.ConnectorID})
	}

	api := a.apiFactory(appID, appSecret, a.effectiveBaseURL())
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	doneCh := make(chan struct{})
	readyCh := make(chan struct{})
	var readyOnce sync.Once
	signalReady := func() { readyOnce.Do(func() { close(readyCh) }) }

	a.mu.Lock()
	a.api = api
	a.state = StateConnecting
	a.lastError = nil
	a.cancel = cancel
	a.doneCh = doneCh
	a.mu.Unlock()

	params := a.buildSocketParams(runCtx, rt, appID, appSecret, encryptKey, signalReady)
	gopool.CtxGo(runCtx, func() {
		defer close(doneCh)
		defer signalReady()
		if runErr := a.runner.Run(runCtx, params); runErr != nil && runCtx.Err() == nil {
			safe := scrubWithExtra(rt.Redactor, runErr.Error(), appSecret, encryptKey)
			a.setState(StateError, &safe)
			if rt.OnStateChange != nil {
				_ = rt.OnStateChange(context.WithoutCancel(runCtx), StateError, &safe)
			}
		}
	})

	select {
	case <-readyCh:
	case <-ctx.Done():
	}
	return nil
}

func (a *FeishuAdapter) buildSocketParams(
	runCtx context.Context,
	rt RuntimeContext,
	appID, appSecret, encryptKey string,
	signalReady func(),
) FeishuSocketParams {
	return FeishuSocketParams{
		AppID:             appID,
		AppSecret:         appSecret,
		EncryptKey:        encryptKey,
		VerificationToken: a.adapterCfg.VerificationToken,
		Domain:            a.effectiveBaseURL(),
		OnReady: func() {
			a.setState(StateConnected, nil)
			if rt.OnStateChange != nil {
				_ = rt.OnStateChange(runCtx, StateConnected, nil)
			}
			signalReady()
		},
		OnDisconnected: func() {
			if runCtx.Err() == nil {
				a.setState(StateConnecting, nil)
				if rt.OnStateChange != nil {
					_ = rt.OnStateChange(runCtx, StateConnecting, nil)
				}
			}
		},
		OnError: func(sockErr error) {
			if sockErr == nil || runCtx.Err() != nil {
				return
			}
			safe := scrubWithExtra(rt.Redactor, sockErr.Error(), appSecret, encryptKey)
			a.setState(StateError, &safe)
			if rt.OnStateChange != nil {
				_ = rt.OnStateChange(runCtx, StateError, &safe)
			}
			signalReady()
		},
		OnFrame: func(frameCtx context.Context, frame FeishuInboundFrame) error {
			return a.handleFrame(frameCtx, rt, frame)
		},
	}
}

// Disconnect cancels the WS long-connection loop, waits for clean goroutine exit,
// and closes the underlying API client.
func (a *FeishuAdapter) Disconnect(ctx context.Context) error {
	a.mu.Lock()
	cancel := a.cancel
	doneCh := a.doneCh
	api := a.api
	a.cancel = nil
	a.doneCh = nil
	a.api = nil
	a.state = StateDisconnected
	a.lastError = nil
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
		}
	}
	if api != nil {
		return api.Close()
	}
	return nil
}

// Health returns the current live Feishu adapter health snapshot.
func (a *FeishuAdapter) Health(_ context.Context) AdapterHealth {
	a.mu.Lock()
	st := a.state
	lastErr := a.lastError
	ready := st == StateConnected && a.api != nil && a.api.IsConfigured()
	a.mu.Unlock()
	detail := string(st)
	return AdapterHealth{
		State:     st,
		Ready:     ready,
		Detail:    &detail,
		LastError: lastErr,
		CheckedAt: dal.FormatISO(a.clock()),
	}
}

// Send delivers an outbound message chunk through the active FeishuAPI.
func (a *FeishuAdapter) Send(ctx context.Context, peerID string, payload OutboundPayload) (DeliveryReceipt, error) {
	a.mu.Lock()
	api := a.api
	a.mu.Unlock()
	if api == nil {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: true,
			ErrorCode: "FEISHU_NOT_CONNECTED",
			Message:   "Feishu adapter is not connected.",
		}
	}
	return api.SendMessage(ctx, peerID, payload)
}

// Probe performs a non-destructive Feishu credential verification.
func (a *FeishuAdapter) Probe(ctx context.Context) AdapterProbeResult {
	a.mu.Lock()
	active := a.api
	a.mu.Unlock()
	if active != nil {
		return active.Probe(ctx)
	}
	appID, appSecret, _, err := a.resolveCredentials(ctx)
	if err != nil {
		errMsg := err.Error()
		return AdapterProbeResult{
			OK:           false,
			Kind:         KindFeishu,
			Error:        &errMsg,
			Capabilities: append([]string(nil), feishuCapabilities...),
		}
	}
	temp := a.apiFactory(appID, appSecret, a.effectiveBaseURL())
	defer func() { _ = temp.Close() }()
	return temp.Probe(ctx)
}

func (a *FeishuAdapter) handleFrame(ctx context.Context, rt RuntimeContext, frame FeishuInboundFrame) error {
	inbound, ok := ParseFeishuInboundFrame(rt.ConnectorID, frame, a.clock())
	if !ok {
		return nil
	}
	if !a.dedupe.addIfNew(inbound.MessageID) {
		return nil
	}
	if rt.IsPeerAllowed != nil {
		allowed, err := rt.IsPeerAllowed(ctx, inbound.PeerID)
		if err != nil || !allowed {
			return nil
		}
	}
	if rt.Config.DefaultBotID != nil && *rt.Config.DefaultBotID != "" && rt.IsBotAllowed != nil {
		botAllowed, err := rt.IsBotAllowed(ctx, *rt.Config.DefaultBotID)
		if err != nil || !botAllowed {
			return nil
		}
	}
	if a.adapterCfg.ReactionEmoji != nil && strings.TrimSpace(*a.adapterCfg.ReactionEmoji) != "" {
		a.mu.Lock()
		api := a.api
		a.mu.Unlock()
		if api != nil {
			_ = api.AddReaction(ctx, inbound.MessageID, *a.adapterCfg.ReactionEmoji)
		}
	}
	if rt.OnInbound != nil {
		return rt.OnInbound(ctx, inbound)
	}
	return nil
}

func (a *FeishuAdapter) setState(state ConnectionState, lastError *string) {
	a.mu.Lock()
	a.state = state
	a.lastError = lastError
	a.mu.Unlock()
}

// FeishuAdapterFactory registers KindFeishu with AdapterRegistry.
type FeishuAdapterFactory struct {
	APIFactory FeishuAPIFactory
	Runner     FeishuSocketRunner
	Clock      func() time.Time
}

// Kind returns KindFeishu.
func (f *FeishuAdapterFactory) Kind() string { return KindFeishu }

// Create instantiates a FeishuAdapter for cfg.
func (f *FeishuAdapterFactory) Create(cfg RuntimeConfig, secrets SecretStore) (Adapter, error) {
	return NewFeishuAdapter(cfg, secrets, f.APIFactory, f.Runner, f.Clock)
}

// RegisterFeishuAdapter registers a FeishuAdapterFactory on registry.
func RegisterFeishuAdapter(registry *AdapterRegistry, factory *FeishuAdapterFactory, replace bool) error {
	if factory == nil {
		factory = &FeishuAdapterFactory{}
	}
	return registry.Register(factory, replace)
}
