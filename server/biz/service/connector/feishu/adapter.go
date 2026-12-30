// Package feishu implements the Feishu (Lark) connector adapter over the
// official larksuite/oapi-sdk-go/v3 SDK: WebSocket long-connection event
// ingestion, bounded LRU message deduplication, rich-text/card/reply outbound
// delivery, and credential verification probes.
package feishu

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// KindFeishu is the canonical adapter kind for Feishu connectors.
const KindFeishu = "feishu"

const (
	defaultFeishuChunkChars    = 4000
	defaultFeishuDedupeMinutes = 60
	defaultFeishuDedupeCap     = 4096
)

// AdapterConfig captures typed non-sensitive Feishu settings stored in
// config_json. Secret values such as verification tokens must be stored via
// secret references (verification_token_ref), never plaintext config keys.
type AdapterConfig struct {
	ChunkChars           int     `json:"chunk_chars"`
	DedupeWindowMinutes  int     `json:"dedupe_window_minutes"`
	ReactionEmoji        *string `json:"reaction_emoji"`
	BaseURL              string  `json:"base_url"`
	VerificationTokenRef *string `json:"verification_token_ref,omitempty"`
}

// InboundFrame is the normalized event payload delivered by a Feishu WS client.
type InboundFrame struct {
	SenderOpenID string
	MessageID    string
	MessageType  string
	ChatType     string
	ChatID       string
	ParentID     string
	Content      string
	// Mentions maps mentioned user/bot OpenIDs to their display names (used for
	// rich-text post <at> nodes and caller inspection).
	Mentions map[string]string
	// MentionKeys maps Feishu text placeholder keys (such as "@_user_1") from
	// im.message.receive_v1 message.mentions[i].key to display names so
	// msg_type="text" content placeholders resolve cleanly to "@Name".
	MentionKeys map[string]string
}

// SocketParams carries runtime credentials and callbacks to a SocketRunner.
type SocketParams struct {
	AppID             string
	AppSecret         string
	EncryptKey        string
	VerificationToken string
	Domain            string
	OnReady           func()
	OnDisconnected    func()
	OnError           func(err error)
	OnFrame           func(ctx context.Context, frame InboundFrame) error
}

// SocketRunner owns the Feishu WebSocket long-connection loop.
type SocketRunner interface {
	Run(ctx context.Context, params SocketParams) error
}

// APIFactory constructs a API instance for given credentials and base URL.
type APIFactory func(appID, appSecret, baseURL string) API

// Adapter implements core.Adapter for Feishu using the official Lark Go SDK WS client.
//
// Concurrency and lifecycle invariants:
//   - mu protects api, state, lastError, cancel, and doneCh; it is never held
//     across runner.Run, api calls, or channel waits.
//   - Connect waits for OnReady, an initial startup error, or ctx cancellation.
//     If startup fails or ctx cancels before readiness, the background runner is
//     cancelled and joined before Connect returns so zero goroutines leak.
//   - handleFrame rolls back the LRU deduplication entry and returns an error on
//     transient DB whitelist/ACL lookup failures so the Feishu WS SDK retries
//     rather than ACKing and dropping the user message.
type Adapter struct {
	cfg        core.RuntimeConfig
	adapterCfg AdapterConfig
	secrets    core.SecretStore
	apiFactory APIFactory
	runner     SocketRunner
	clock      func() time.Time

	mu        sync.Mutex
	api       API
	state     core.ConnectionState
	lastError *string
	cancel    context.CancelFunc
	doneCh    chan struct{}

	dedupe *lru.Cache[string, struct{}]
}

// NewFeishuAdapter constructs a Adapter from cfg and secrets.
func NewFeishuAdapter(
	cfg core.RuntimeConfig,
	secrets core.SecretStore,
	apiFactory APIFactory,
	runner SocketRunner,
	clock func() time.Time,
) (*Adapter, error) {
	acfg, err := parseFeishuAdapterConfig(cfg.ConfigJSON)
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	if apiFactory == nil {
		apiFactory = func(appID, appSecret, baseURL string) API {
			return NewSDKFeishuClient(appID, appSecret, WithFeishuBaseURL(baseURL), WithFeishuClock(clock))
		}
	}
	if runner == nil {
		runner = &SDKFeishuSocketRunner{}
	}
	dedupeCache, err := lru.New[string, struct{}](defaultFeishuDedupeCap)
	if err != nil {
		return nil, errno.InternalError.WithMessage("Failed to initialize Feishu deduplication cache.").WithCause(err)
	}
	return &Adapter{
		cfg:        cfg,
		adapterCfg: acfg,
		secrets:    secrets,
		apiFactory: apiFactory,
		runner:     runner,
		clock:      clock,
		state:      core.StateDisconnected,
		dedupe:     dedupeCache,
	}, nil
}

// Kind returns KindFeishu.
func (a *Adapter) Kind() string { return KindFeishu }

// ChunkLimit returns the configured outbound chunk character limit.
func (a *Adapter) ChunkLimit() int { return a.adapterCfg.ChunkChars }

// DedupeWindow returns the configured outbox deduplication window.
func (a *Adapter) DedupeWindow() time.Duration {
	return time.Duration(a.adapterCfg.DedupeWindowMinutes) * time.Minute
}

func (a *Adapter) resolveCredentials(ctx context.Context) (appID, appSecret, encryptKey, verificationToken string, err error) {
	if a.cfg.AppID != nil {
		appID = strings.TrimSpace(*a.cfg.AppID)
	}
	secretVal, _, err := a.secrets.Resolve(ctx, a.cfg.SecretRef)
	if err != nil {
		return "", "", "", "", err
	}
	appSecret = strings.TrimSpace(secretVal)
	encRef := core.ExtractEncryptKeyRef(string(a.cfg.ConfigJSON))
	if encRef != nil {
		encVal, _, encErr := a.secrets.Resolve(ctx, encRef)
		if encErr != nil {
			return "", "", "", "", encErr
		}
		encryptKey = strings.TrimSpace(encVal)
	}
	if a.adapterCfg.VerificationTokenRef != nil && strings.TrimSpace(*a.adapterCfg.VerificationTokenRef) != "" {
		vtVal, _, vtErr := a.secrets.Resolve(ctx, a.adapterCfg.VerificationTokenRef)
		if vtErr != nil {
			return "", "", "", "", vtErr
		}
		verificationToken = strings.TrimSpace(vtVal)
	}
	return appID, appSecret, encryptKey, verificationToken, nil
}

func (a *Adapter) effectiveBaseURL() string {
	if a.cfg.Endpoint != nil && strings.TrimSpace(*a.cfg.Endpoint) != "" {
		return strings.TrimSpace(*a.cfg.Endpoint)
	}
	return a.adapterCfg.BaseURL
}

// Connect resolves encrypted credentials, initializes the Feishu API client,
// and launches the WS long-connection loop under gopool.CtxGo.
// Startup failures and premature context cancellations tear down the background
// worker cleanly and propagate the error instead of returning nil.
func (a *Adapter) Connect(ctx context.Context, rt core.RuntimeContext) error {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	appID, appSecret, encryptKey, verificationToken, err := a.resolveCredentials(ctx)
	if err != nil {
		return err
	}
	if appID == "" || appSecret == "" {
		errMsg := "missing_credentials: app_id and app_secret are required"
		a.setState(core.StateError, &errMsg)
		return errno.ConnectorAuthError.
			WithMessage("Feishu connector requires both app_id and resolved app_secret.").
			WithDetails(map[string]string{"connector_id": rt.ConnectorID}).
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "feishu_credentials_missing")
	}

	api := a.apiFactory(appID, appSecret, a.effectiveBaseURL())
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	doneCh := make(chan struct{})
	readyCh := make(chan error, 1)
	var readyOnce sync.Once
	signalStart := func(startErr error) {
		readyOnce.Do(func() {
			readyCh <- startErr
		})
	}

	a.mu.Lock()
	a.api = api
	a.state = core.StateConnecting
	a.lastError = nil
	a.cancel = cancel
	a.doneCh = doneCh
	a.mu.Unlock()

	params := a.buildSocketParams(runCtx, rt, appID, appSecret, encryptKey, verificationToken, signalStart)
	gopool.CtxGo(runCtx, func() {
		defer close(doneCh)
		runErr := a.runner.Run(runCtx, params)
		if runErr != nil && runCtx.Err() == nil {
			safe := core.ScrubWithExtra(rt.Redactor, runErr.Error(), appSecret, encryptKey, verificationToken)
			a.setState(core.StateError, &safe)
			if rt.OnStateChange != nil {
				_ = rt.OnStateChange(context.WithoutCancel(runCtx), core.StateError, &safe)
			}
			signalStart(runErr)
			return
		}
		signalStart(nil)
	})

	select {
	case startErr := <-readyCh:
		if startErr != nil {
			_ = a.Disconnect(context.WithoutCancel(ctx))
			return startErr
		}
		return nil
	case <-ctx.Done():
		// Tear down the background socket runner so ctx cancellation never leaks a goroutine.
		_ = a.Disconnect(context.WithoutCancel(ctx))
		return ctx.Err()
	}
}

func (a *Adapter) buildSocketParams(
	runCtx context.Context,
	rt core.RuntimeContext,
	appID, appSecret, encryptKey, verificationToken string,
	signalStart func(error),
) SocketParams {
	return SocketParams{
		AppID:             appID,
		AppSecret:         appSecret,
		EncryptKey:        encryptKey,
		VerificationToken: verificationToken,
		Domain:            a.effectiveBaseURL(),
		OnReady: func() {
			a.setState(core.StateConnected, nil)
			if rt.OnStateChange != nil {
				_ = rt.OnStateChange(runCtx, core.StateConnected, nil)
			}
			signalStart(nil)
		},
		OnDisconnected: func() {
			if runCtx.Err() == nil {
				a.setState(core.StateConnecting, nil)
				if rt.OnStateChange != nil {
					_ = rt.OnStateChange(runCtx, core.StateConnecting, nil)
				}
			}
		},
		OnError: func(sockErr error) {
			if sockErr == nil || runCtx.Err() != nil {
				return
			}
			safe := core.ScrubWithExtra(rt.Redactor, sockErr.Error(), appSecret, encryptKey, verificationToken)
			a.setState(core.StateError, &safe)
			if rt.OnStateChange != nil {
				_ = rt.OnStateChange(runCtx, core.StateError, &safe)
			}
			signalStart(sockErr)
		},
		OnFrame: func(frameCtx context.Context, frame InboundFrame) error {
			return a.handleFrame(frameCtx, rt, frame)
		},
	}
}

// Disconnect cancels the WS long-connection loop, waits for clean goroutine exit,
// and closes the underlying API client.
func (a *Adapter) Disconnect(ctx context.Context) error {
	a.mu.Lock()
	cancel := a.cancel
	doneCh := a.doneCh
	api := a.api
	a.cancel = nil
	a.doneCh = nil
	a.api = nil
	a.state = core.StateDisconnected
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
func (a *Adapter) Health(_ context.Context) core.AdapterHealth {
	a.mu.Lock()
	st := a.state
	lastErr := a.lastError
	ready := st == core.StateConnected && a.api != nil && a.api.IsConfigured()
	a.mu.Unlock()
	detail := string(st)
	return core.AdapterHealth{
		State:     st,
		Ready:     ready,
		Detail:    &detail,
		LastError: lastErr,
		CheckedAt: dal.FormatISO(a.clock()),
	}
}

// Send delivers an outbound message chunk through the active API.
func (a *Adapter) Send(ctx context.Context, peerID string, payload core.OutboundPayload) (core.DeliveryReceipt, error) {
	a.mu.Lock()
	api := a.api
	a.mu.Unlock()
	if api == nil {
		return core.DeliveryReceipt{}, &core.DeliveryError{
			Outcome:   core.DeliveryOutcomeRejected,
			Retryable: true,
			ErrorCode: "FEISHU_NOT_CONNECTED",
			Message:   "Feishu adapter is not connected.",
		}
	}
	return api.SendMessage(ctx, peerID, payload)
}

// Probe performs a non-destructive Feishu credential verification.
func (a *Adapter) Probe(ctx context.Context) core.AdapterProbeResult {
	a.mu.Lock()
	active := a.api
	a.mu.Unlock()
	if active != nil {
		return active.Probe(ctx)
	}
	appID, appSecret, _, _, err := a.resolveCredentials(ctx)
	if err != nil {
		errMsg := err.Error()
		return core.AdapterProbeResult{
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

func (a *Adapter) handleFrame(ctx context.Context, rt core.RuntimeContext, frame InboundFrame) error {
	inbound, ok := ParseFeishuInboundFrame(rt.ConnectorID, frame, a.clock())
	if !ok {
		return nil
	}
	if existed, _ := a.dedupe.ContainsOrAdd(inbound.MessageID, struct{}{}); existed {
		return nil
	}
	if rt.IsPeerAllowed != nil {
		allowed, err := rt.IsPeerAllowed(ctx, inbound.PeerID)
		if err != nil {
			// Roll back dedupe key and propagate the DB error so Feishu retries
			// rather than silently ACKing and losing the user message.
			a.dedupe.Remove(inbound.MessageID)
			return err
		}
		if !allowed {
			return nil
		}
	}
	hasExplicitRoutingHint := (inbound.ReplyToID != nil && strings.TrimSpace(*inbound.ReplyToID) != "") ||
		strings.Contains(inbound.Text, "@")
	if !hasExplicitRoutingHint && rt.Config.DefaultBotID != nil && *rt.Config.DefaultBotID != "" && rt.IsBotAllowed != nil {
		botAllowed, err := rt.IsBotAllowed(ctx, *rt.Config.DefaultBotID)
		if err != nil {
			a.dedupe.Remove(inbound.MessageID)
			return err
		}
		if !botAllowed {
			return nil
		}
	}
	if a.adapterCfg.ReactionEmoji != nil && strings.TrimSpace(*a.adapterCfg.ReactionEmoji) != "" {
		a.mu.Lock()
		api := a.api
		a.mu.Unlock()
		if api != nil {
			if reactErr := api.AddReaction(ctx, inbound.MessageID, *a.adapterCfg.ReactionEmoji); reactErr != nil {
				slog.Warn("feishu reaction add failed", "message_id", inbound.MessageID, "err", reactErr)
			}
		}
	}
	if rt.OnInbound != nil {
		if err := rt.OnInbound(ctx, inbound); err != nil {
			a.dedupe.Remove(inbound.MessageID)
			return err
		}
	}
	return nil
}

func (a *Adapter) setState(state core.ConnectionState, lastError *string) {
	a.mu.Lock()
	a.state = state
	a.lastError = lastError
	a.mu.Unlock()
}

// AdapterFactory registers KindFeishu with core.AdapterRegistry.
type AdapterFactory struct {
	APIFactory APIFactory
	Runner     SocketRunner
	Clock      func() time.Time
}

// Kind returns KindFeishu.
func (f *AdapterFactory) Kind() string { return KindFeishu }

// Create instantiates a Adapter for cfg.
func (f *AdapterFactory) Create(cfg core.RuntimeConfig, secrets core.SecretStore) (core.Adapter, error) {
	return NewFeishuAdapter(cfg, secrets, f.APIFactory, f.Runner, f.Clock)
}

// RegisterFeishuAdapter registers a AdapterFactory on registry.
func RegisterFeishuAdapter(registry *core.AdapterRegistry, factory *AdapterFactory, replace bool) error {
	if factory == nil {
		factory = &AdapterFactory{}
	}
	return registry.Register(factory, replace)
}
