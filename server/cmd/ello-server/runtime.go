package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	authhandler "github.com/LunaY77/ello/server/biz/handler/auth"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/mw"
	authrouter "github.com/LunaY77/ello/server/biz/router/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

const (
	wsCloseForbidden      = 4403
	defaultReadyWaitTime  = 5 * time.Second
	localAdminWSDeviceKey = "__local_admin__"
)

type wsTrackSlotKey struct{}

type wsTrackSlot struct {
	deviceID string
}

// wsShutdownTracker tracks active WebSocket handlers and their device keys so
// graceful shutdown can immediately send 1001 Going Away to every live WS
// connection (including local-admin sockets) and wait for all read/write loops
// to exit cleanly.
type wsShutdownTracker struct {
	mu      sync.Mutex
	closing bool
	devices map[string]int
	wg      sync.WaitGroup
}

func newWSShutdownTracker() *wsShutdownTracker {
	return &wsShutdownTracker{
		devices: make(map[string]int),
	}
}

func (t *wsShutdownTracker) isClosing() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closing
}

func (t *wsShutdownTracker) register(deviceID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closing {
		return false
	}
	t.devices[deviceID]++
	return true
}

func (t *wsShutdownTracker) release(deviceID string) {
	if deviceID == "" {
		return
	}
	t.mu.Lock()
	if rem := t.devices[deviceID] - 1; rem <= 0 {
		delete(t.devices, deviceID)
	} else {
		t.devices[deviceID] = rem
	}
	t.mu.Unlock()
}

func (t *wsShutdownTracker) snapshotDeviceIDs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]string, 0, len(t.devices))
	for id := range t.devices {
		ids = append(ids, id)
	}
	return ids
}

func (t *wsShutdownTracker) CloseAll(ctx context.Context, hub *realtime.Hub) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closing = true
	ids := make([]string, 0, len(t.devices))
	for id := range t.devices {
		ids = append(ids, id)
	}
	t.mu.Unlock()

	if hub != nil {
		for _, id := range ids {
			hub.KickDevice(id, websocket.CloseGoingAway, "Server shutting down")
		}
	}

	done := make(chan struct{})
	go func() {
		t.wg.Wait()
		close(done)
	}()

	// Re-kick any connection that had passed authenticateWSUpgrade just before
	// entering Hub.registerWS so shutdown finishes promptly without leaking.
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			if hub == nil {
				continue
			}
			for _, id := range t.snapshotDeviceIDs() {
				hub.KickDevice(id, websocket.CloseGoingAway, "Server shutting down")
			}
		}
	}
}

// DrainState tracks whether ello-server is draining write traffic during shutdown.
type DrainState struct {
	draining atomic.Bool
}

// IsDraining reports whether the server is currently draining.
func (d *DrainState) IsDraining() bool {
	return d != nil && d.draining.Load()
}

// SetDraining updates the draining flag.
func (d *DrainState) SetDraining(v bool) {
	if d != nil {
		d.draining.Store(v)
	}
}

// RuntimeOptions configures full assembly of the ello-server control-plane daemon.
type RuntimeOptions struct {
	Config                *configs.Config
	DataDir               string
	IdentityPath          string
	TokenPath             string
	TokenOverride         string
	InternalAddr          string
	ServerName            string
	PairingEndpoint       string
	AllowPublic           bool
	RefusePublic          bool
	RequireTailscaleWhoIs bool
	TailscaleClient       *netguard.TailscaleClient
	ReadyFile             string
	ReadyWriter           io.Writer
	ErrorWriter           io.Writer
}

// ServerRuntime owns all live subsystems of a wired ello-server instance.
type ServerRuntime struct {
	Hertz            *server.Hertz
	Listener         net.Listener
	Addr             string
	BaseURL          string
	InternalHertz    *server.Hertz
	InternalListener net.Listener
	InternalAddr     string
	InternalURL      string
	APIToken         string
	TokenPath        string
	DB               *dal.DBPair
	Hub              *realtime.Hub
	PTYWS            *realtime.PTYWSGateway
	Redactor         *adapters.SecretRedactorAdapter
	Store            *adapters.AuthStoreAdapter
	RunTokens        *adapters.RunTokenStore
	Devices          *authsvc.DeviceAuthService
	Settings         *authsvc.SettingsService
	Events           *authsvc.EventsService
	Bootstrap        *authsvc.BootstrapService
	Workspace        *wssvc.Service
	Terminals        *wsrt.TerminalService
	Workbench        *wsrt.WorkbenchService
	Sessions         *sessionsvc.Service
	Harnesses        *harnesssvc.Registry
	RecoveryReport   sessionsvc.StartupRecoveryReport
	Drain            *DrainState

	domains        *m1DomainBundle
	databasePath   string
	readyFile      string
	readyWriter    io.Writer
	wsTracker      *wsShutdownTracker
	shutdownTracer func(context.Context) error
	started        atomic.Bool
	shutdownOnce   sync.Once
}

// ReadyEvent is emitted to stdout / ready-file once ello-server is accepting requests.
type ReadyEvent struct {
	Event        string `json:"event"`
	Addr         string `json:"addr"`
	URL          string `json:"url"`
	InternalAddr string `json:"internal_addr,omitempty"`
	InternalURL  string `json:"internal_url,omitempty"`
	APITokenPath string `json:"api_token_path,omitempty"`
	DatabasePath string `json:"database_path"`
	Version      string `json:"version"`
}

// NewServerRuntime assembles a real SQLite-backed ello-server daemon with
// Hertz standard.NewTransporter, full security middleware stack, Ed25519
// ServerIdentity, all 13 public M1-A routes, Global SSE, and Device WS.
func NewServerRuntime(ctx context.Context, opts RuntimeOptions) (*ServerRuntime, error) {
	if opts.Config == nil {
		return nil, errors.New("server config is required")
	}
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}
	if err := validateListenAddress(opts.Config.Server.Addr, opts.AllowPublic, opts.RefusePublic); err != nil {
		return nil, err
	}

	errWriter := opts.ErrorWriter
	if errWriter == nil {
		errWriter = os.Stderr
	}

	dataDir, identityPath, tokenPath := resolveRuntimePaths(opts)
	apiToken, err := ensureAPIToken(tokenPath, opts.TokenOverride)
	if err != nil {
		return nil, err
	}

	redactor := adapters.NewSecretRedactorAdapter(apiToken)
	mw.RegisterGoPoolPanicHandler(func(_ context.Context, r any, stack []byte) {
		msg := redactor.RedactText(fmt.Sprintf("gopool panic recovered: %v\n%s\n", r, string(stack)))
		_, _ = io.WriteString(errWriter, msg)
	})

	shutdownTracer, err := tracer.Init(tracer.Config{
		ServiceName:  opts.Config.Telemetry.ServiceName,
		OTLPEndpoint: opts.Config.Telemetry.OTLPEndpoint,
	})
	if err != nil {
		return nil, fmt.Errorf("init otel tracer: %w", err)
	}

	pair, err := dal.Open(ctx, dal.Options{
		Path:               opts.Config.Database.Path,
		ReaderMaxOpenConns: opts.Config.Database.ReaderMaxOpenConns,
		BusyTimeoutMS:      opts.Config.Database.BusyTimeoutMS,
		SlowTxWarn:         opts.Config.Database.SlowTxWarnThreshold(),
	})
	if err != nil {
		_ = shutdownTracer(context.WithoutCancel(ctx))
		return nil, err
	}

	rt, err := wireRuntimeSubsystems(ctx, opts, dataDir, identityPath, tokenPath, apiToken, redactor, pair, shutdownTracer, errWriter)
	if err != nil {
		_ = pair.Close()
		_ = shutdownTracer(context.WithoutCancel(ctx))
		return nil, err
	}
	return rt, nil
}

func wireRuntimeSubsystems(
	ctx context.Context,
	opts RuntimeOptions,
	dataDir string,
	identityPath string,
	tokenPath string,
	apiToken string,
	redactor *adapters.SecretRedactorAdapter,
	pair *dal.DBPair,
	shutdownTracer func(context.Context) error,
	errWriter io.Writer,
) (*ServerRuntime, error) {
	idStore := authsvc.NewServerIdentityStore(identityPath, opts.ServerName, redactor)
	if _, err := idStore.LoadOrCreate(); err != nil {
		return nil, fmt.Errorf("initialize server Ed25519 identity: %w", err)
	}

	ln, boundAddr, baseURL, pairingEndpoint, hub, err := initPublicListenerAndHub(ctx, opts, pair)
	if err != nil {
		return nil, err
	}

	store := adapters.NewAuthStoreAdapter(pair, nil)
	idemStore := adapters.NewIdempotencyStoreAdapter(pair, dal.DefaultIdempotencyTTL)
	drain := &DrainState{}
	wsTracker := newWSShutdownTracker()
	store.SetOnCommittedChange(makeHubPublisher(hub, redactor))

	domains, err := assembleM1Domains(ctx, opts, dataDir, pair, hub, redactor, idemStore, errWriter)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}

	revNotifier, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc := initControlPlaneServices(
		apiToken, pairingEndpoint, idStore, store, hub, redactor, drain,
	)

	h := buildHertzServer(opts, ln, redactor, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, domains, hub, wsTracker, drain, idemStore, errWriter)
	revNotifier.ptyWS = domains.ptyWSGateway

	rt := &ServerRuntime{
		Hertz:            h,
		Listener:         ln,
		Addr:             boundAddr,
		BaseURL:          baseURL,
		InternalHertz:    domains.internalHertz,
		InternalListener: domains.internalListener,
		InternalAddr:     domains.internalAddr,
		InternalURL:      domains.internalURL,
		APIToken:         apiToken,
		TokenPath:        tokenPath,
		DB:               pair,
		Hub:              hub,
		PTYWS:            domains.ptyWSGateway,
		Redactor:         redactor,
		Store:            store,
		RunTokens:        domains.runTokens,
		Devices:          deviceSvc,
		Settings:         settingsSvc,
		Events:           eventsSvc,
		Bootstrap:        bootstrapSvc,
		Workspace:        domains.workspaceSvc,
		Terminals:        domains.terminalSvc,
		Workbench:        domains.workbenchSvc,
		Sessions:         domains.sessionSvc,
		Harnesses:        domains.harnessRegistry,
		RecoveryReport:   domains.recoveryReport,
		Drain:            drain,
		domains:          domains,
		databasePath:     opts.Config.Database.Path,
		readyFile:        opts.ReadyFile,
		readyWriter:      opts.ReadyWriter,
		wsTracker:        wsTracker,
		shutdownTracer:   shutdownTracer,
	}
	h.OnShutdown = append(h.OnShutdown, func(shutdownCtx context.Context) {
		rt.closeRealtime(shutdownCtx)
	})
	return rt, nil
}

func initControlPlaneServices(
	apiToken string,
	pairingEndpoint string,
	idStore *authsvc.ServerIdentityStore,
	store *adapters.AuthStoreAdapter,
	hub *realtime.Hub,
	redactor *adapters.SecretRedactorAdapter,
	drain *DrainState,
) (
	*multiRevocationNotifier,
	*authsvc.DeviceAuthService,
	*authsvc.SettingsService,
	*authsvc.EventsService,
	*authsvc.BootstrapService,
) {
	revNotifier := &multiRevocationNotifier{hub: hub}
	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:           apiToken,
		IdentityStore:      idStore,
		Devices:            store,
		Pairings:           store,
		Changes:            store.CommittedChangeBridge(),
		RevocationNotifier: revNotifier,
		SecretRegistrar:    redactor,
		EndpointProvider:   func() string { return pairingEndpoint },
	})
	settingsSvc := authsvc.NewSettingsService(store, store.CommittedChangeBridge(), nil, nil)
	eventsSvc := authsvc.NewEventsService(store)
	bootstrapSvc := authsvc.NewBootstrapService(Version, store, settingsSvc, drain, nil)
	return revNotifier, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc
}

func initPublicListenerAndHub(
	ctx context.Context,
	opts RuntimeOptions,
	pair *dal.DBPair,
) (net.Listener, string, string, string, *realtime.Hub, error) {
	ln, err := net.Listen("tcp", opts.Config.Server.Addr)
	if err != nil {
		return nil, "", "", "", nil, fmt.Errorf("listen %q: %w", opts.Config.Server.Addr, err)
	}
	boundAddr := ln.Addr().String()
	baseURL := "http://" + boundAddr
	pairingEndpoint := strings.TrimSpace(opts.PairingEndpoint)
	if pairingEndpoint == "" {
		pairingEndpoint = baseURL
	}

	hub := realtime.NewHub(opts.Config.Server.SSEHeartbeatInterval())
	latestDBSeq, err := pair.ChangeEvents().LatestSeq(ctx)
	if err != nil {
		_ = ln.Close()
		return nil, "", "", "", nil, fmt.Errorf("seed global event bus seq: %w", err)
	}
	hub.Bus().SeedSeq(latestDBSeq)
	return ln, boundAddr, baseURL, pairingEndpoint, hub, nil
}

func buildHertzServer(
	opts RuntimeOptions,
	ln net.Listener,
	redactor *adapters.SecretRedactorAdapter,
	deviceSvc *authsvc.DeviceAuthService,
	settingsSvc *authsvc.SettingsService,
	eventsSvc *authsvc.EventsService,
	bootstrapSvc *authsvc.BootstrapService,
	domains *m1DomainBundle,
	hub *realtime.Hub,
	wsTracker *wsShutdownTracker,
	drain *DrainState,
	idemStore mw.IdempotencyStore,
	errWriter io.Writer,
) *server.Hertz {
	handler := authhandler.NewHandler(deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, hub)
	authhandler.ConfigureDefault(handler)
	authrouter.ConfigureMiddleware(authrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})

	peerClassifier := adapters.NewNetGuardPeerClassifier(adapters.PeerClassifierConfig{
		Policy: netguard.SourcePolicy{
			AllowPublic:  opts.AllowPublic,
			RefusePublic: opts.RefusePublic,
		},
		TailscaleClient:       opts.TailscaleClient,
		RequireTailscaleWhoIs: opts.RequireTailscaleWhoIs,
	})

	maxBody := opts.Config.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = mw.DefaultMaxBodyBytes
	}

	otelOpt, otelMw := mw.NewOTelTracing()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
		server.WithExitWaitTime(2*time.Second),
		otelOpt,
	)
	h.Use(
		mw.RecoveryWithHook(func(_ context.Context, _ *app.RequestContext, r any, stack []byte) {
			msg := redactor.RedactText(fmt.Sprintf("http panic recovered: %v\n%s\n", r, string(stack)))
			_, _ = io.WriteString(errWriter, msg)
		}),
		mw.RequestID(),
		otelMw,
		mw.NetworkBoundary(peerClassifier),
		mw.BodyLimit(mw.BodyLimitConfig{DefaultMaxBytes: maxBody}),
	)

	// Explicitly mount ALL 153 public M1 control-plane routes on the public
	// listener; NEVER register agentbridgerouter (/internal/v1/*) here.
	authrouter.Register(h)
	registerPublicM1Routes(h, domains, deviceSvc, drain, idemStore, hub)

	h.GET("/healthz", func(_ context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, map[string]any{"ok": true, "version": Version})
	})
	h.POST(
		"/v1/events/cancel",
		mw.Auth(deviceSvc),
		mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient),
		hub.CancelHandler(),
	)
	h.GET("/v1/ws", wrapTrackedWSHandler(hub, wsTracker, makeWSAuthenticator(deviceSvc, "events", false)))
	h.GET("/v1/hosts/bridge", wrapTrackedWSHandler(hub, wsTracker, makeWSAuthenticator(deviceSvc, "host_bridge", true)))
	return h
}

func wrapTrackedWSHandler(
	hub *realtime.Hub,
	tracker *wsShutdownTracker,
	authFn realtime.WSAuthenticator,
) app.HandlerFunc {
	inner := hub.DeviceWSHandler(makeTrackedWSAuth(tracker, authFn))
	return func(ctx context.Context, c *app.RequestContext) {
		if tracker == nil {
			inner(ctx, c)
			return
		}
		tracker.wg.Add(1)
		defer tracker.wg.Done()
		slot := &wsTrackSlot{}
		defer func() {
			if slot.deviceID != "" {
				tracker.release(slot.deviceID)
			}
		}()
		inner(context.WithValue(ctx, wsTrackSlotKey{}, slot), c)
	}
}

func makeTrackedWSAuth(
	tracker *wsShutdownTracker,
	authFn realtime.WSAuthenticator,
) realtime.WSAuthenticator {
	return func(r *http.Request) (string, int, string) {
		if tracker != nil && tracker.isClosing() {
			return "", websocket.CloseGoingAway, "Server shutting down"
		}
		devID, closeCode, reason := authFn(r)
		if closeCode != 0 && closeCode != constants.WSCloseNormal {
			return devID, closeCode, reason
		}
		trackedID := devID
		if trackedID == "" {
			trackedID = localAdminWSDeviceKey
		}
		if tracker == nil {
			return trackedID, constants.WSCloseNormal, ""
		}
		if !tracker.register(trackedID) {
			return "", websocket.CloseGoingAway, "Server shutting down"
		}
		if slot, ok := r.Context().Value(wsTrackSlotKey{}).(*wsTrackSlot); ok && slot != nil {
			slot.deviceID = trackedID
		}
		return trackedID, constants.WSCloseNormal, ""
	}
}

func makeHubPublisher(hub *realtime.Hub, redactor *adapters.SecretRedactorAdapter) func(authsvc.ChangeEventRecord) {
	return func(rec authsvc.ChangeEventRecord) {
		if rec.Entity == "device" && rec.Action == dal.ChangeActionDeleted && rec.EntityID != "" {
			hub.KickDevice(rec.EntityID, constants.WSCloseDeviceRevoked, "Device revoked")
		}
		var rev *int64
		if rec.Revision != nil {
			v := int64(*rec.Revision)
			rev = &v
		}
		payload := make(map[string]any, len(rec.Patch)+1)
		for k, v := range rec.Patch {
			payload[k] = v
		}
		payload["db_seq"] = int64(rec.Seq)
		scrubbed := redactor.RedactMap(payload)

		eventName := resolveGlobalSSEEventName(rec.Entity, rec.Action)
		hub.Bus().PublishNamed(eventName, rec.Entity, rec.EntityID, rec.Action, rev, scrubbed, rec.Scope, int64(rec.Seq))
	}
}

func resolveGlobalSSEEventName(entity, action string) string {
	if entity == "device" {
		switch action {
		case dal.ChangeActionCreated:
			return "device.created"
		case dal.ChangeActionDeleted:
			return "device.revoked"
		default:
			return "device.updated"
		}
	}
	return "entity.changed"
}

func makeWSAuthenticator(deviceSvc *authsvc.DeviceAuthService, channel string, requireHostBridge bool) realtime.WSAuthenticator {
	return func(r *http.Request) (string, int, string) {
		principal, err := authenticateWSRequest(r, deviceSvc, channel)
		if err != nil {
			if errors.Is(err, errno.Forbidden) {
				return "", wsCloseForbidden, "Forbidden"
			}
			return "", constants.WSCloseDeviceRevoked, "Unauthorized"
		}
		if principal == nil {
			return "", constants.WSCloseDeviceRevoked, "Unauthorized"
		}
		if requireHostBridge {
			if !principal.CanConnectHostBridge() {
				return "", wsCloseForbidden, "Forbidden"
			}
		} else if !principal.CanManageControlPlane() {
			return "", wsCloseForbidden, "Forbidden"
		}
		return principal.DeviceID, constants.WSCloseNormal, ""
	}
}

func authenticateWSRequest(r *http.Request, deviceSvc *authsvc.DeviceAuthService, channel string) (*mw.Principal, error) {
	if rawAuth := strings.TrimSpace(r.Header.Get("Authorization")); rawAuth != "" {
		parts := strings.SplitN(rawAuth, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			return nil, errors.New("invalid authorization header")
		}
		clientIP := extractHTTPPeerIP(r.RemoteAddr)
		return deviceSvc.VerifyBearerToken(r.Context(), strings.TrimSpace(parts[1]), clientIP)
	}
	if ticket := strings.TrimSpace(r.URL.Query().Get("ticket")); ticket != "" {
		return deviceSvc.VerifyStreamTicket(r.Context(), ticket, channel)
	}
	return nil, errors.New("missing credentials")
}

func extractHTTPPeerIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr)); err == nil && host != "" {
		return host
	}
	if trimmed := strings.TrimSpace(remoteAddr); trimmed != "" {
		return trimmed
	}
	return "127.0.0.1"
}

// Serve runs both the public Hertz server and the isolated local-only Internal
// Agent Bridge Hertz server until ctx is cancelled, then performs graceful shutdown.
func (rt *ServerRuntime) Serve(ctx context.Context) error {
	rt.started.Store(true)
	runErrCh := make(chan error, 2)
	go func() {
		runErrCh <- rt.Hertz.Run()
	}()
	if rt.InternalHertz != nil {
		go func() {
			runErrCh <- rt.InternalHertz.Run()
		}()
	}

	if err := rt.waitUntilAccepting(ctx, runErrCh); err != nil {
		_ = rt.Shutdown(context.WithoutCancel(ctx))
		return err
	}
	if err := rt.emitReady(); err != nil {
		_ = rt.Shutdown(context.WithoutCancel(ctx))
		return err
	}

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return rt.Shutdown(shutdownCtx)
	case err := <-runErrCh:
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = rt.Shutdown(shutdownCtx)
		return err
	}
}

// Shutdown drains write traffic, terminates both public and internal Hertz
// listeners, closes all active WS connections (1001 Going Away), Global/Session
// SSE streams, PTY terminals, leases, FSWatcher, AGY ACP Pool, SQLite pools,
// and flushes OTel telemetry.
func (rt *ServerRuntime) Shutdown(ctx context.Context) error {
	rt.Drain.SetDraining(true)
	var err error
	if rt.started.Load() {
		err = rt.Hertz.Shutdown(ctx)
		if rt.InternalHertz != nil {
			if iErr := rt.InternalHertz.Shutdown(ctx); iErr != nil && err == nil {
				err = iErr
			}
		}
	} else {
		if rt.Listener != nil {
			_ = rt.Listener.Close()
		}
		if rt.InternalListener != nil {
			_ = rt.InternalListener.Close()
		}
	}
	rt.closeRealtime(ctx)
	rt.cleanupResources(ctx)
	return err
}

func (rt *ServerRuntime) closeRealtime(ctx context.Context) {
	rt.Drain.SetDraining(true)
	if rt.Hub != nil {
		rt.Hub.CancelAllStreams()
	}
	if rt.wsTracker != nil {
		rt.wsTracker.CloseAll(ctx, rt.Hub)
	}
	if rt.domains != nil {
		rt.domains.closeRealtime(ctx)
	}
}

func (rt *ServerRuntime) cleanupResources(ctx context.Context) {
	rt.shutdownOnce.Do(func() {
		rt.closeRealtime(ctx)
		if rt.domains != nil {
			rt.domains.closeAll(ctx)
		}
		if rt.DB != nil {
			_ = rt.DB.Close()
		}
		if rt.shutdownTracer != nil {
			_ = rt.shutdownTracer(context.WithoutCancel(ctx))
		}
	})
}

func (rt *ServerRuntime) waitUntilAccepting(ctx context.Context, runErrCh <-chan error) error {
	if err := waitListenerAccepting(ctx, "tcp", rt.Addr, runErrCh); err != nil {
		return err
	}
	if rt.InternalListener != nil {
		netKind := "tcp"
		if rt.domains != nil && rt.domains.internalUnixPath != "" {
			netKind = "unix"
		}
		if err := waitListenerAccepting(ctx, netKind, rt.InternalAddr, runErrCh); err != nil {
			return err
		}
	}
	return nil
}

func waitListenerAccepting(ctx context.Context, network, addr string, runErrCh <-chan error) error {
	deadline := time.Now().Add(defaultReadyWaitTime)
	for time.Now().Before(deadline) {
		select {
		case err := <-runErrCh:
			if err != nil {
				return fmt.Errorf("hertz exited before ready: %w", err)
			}
			return errors.New("hertz exited before becoming ready")
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		conn, err := net.DialTimeout(network, addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		runtime.Gosched()
	}
	return fmt.Errorf("timed out waiting for ello-server listener %s (%s)", addr, network)
}

func (rt *ServerRuntime) emitReady() error {
	ev := ReadyEvent{
		Event:        "server_listening",
		Addr:         rt.Addr,
		URL:          rt.BaseURL,
		InternalAddr: rt.InternalAddr,
		InternalURL:  rt.InternalURL,
		APITokenPath: rt.TokenPath,
		DatabasePath: rt.databasePath,
		Version:      Version,
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal ready event: %w", err)
	}
	if rt.readyFile != "" {
		if err := os.MkdirAll(filepath.Dir(rt.readyFile), 0o755); err != nil {
			return fmt.Errorf("create ready-file parent dir: %w", err)
		}
		tmpPath := rt.readyFile + ".tmp"
		if err := os.WriteFile(tmpPath, append(raw, '\n'), 0o600); err != nil {
			return fmt.Errorf("write ready-file: %w", err)
		}
		if err := os.Rename(tmpPath, rt.readyFile); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("publish ready-file: %w", err)
		}
	}
	if rt.readyWriter != nil {
		_, _ = fmt.Fprintf(rt.readyWriter, "%s\n", string(raw))
	}
	return nil
}

func validateListenAddress(addr string, allowPublic, refusePublic bool) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("invalid server.addr %q: %w", addr, err)
	}
	if host == "" {
		host = "0.0.0.0"
	}
	classifier := netguard.NewNetworkClassifier()
	if !classifier.AllowListenHost(host, netguard.ListenPolicy{
		AllowRemote:  false,
		AllowPublic:  allowPublic,
		RefusePublic: refusePublic,
	}) {
		return fmt.Errorf("refusing to bind public listen host %q without --allow-public (or while --refuse-public is active)", host)
	}
	return nil
}

func resolveRuntimePaths(opts RuntimeOptions) (dataDir, identityPath, tokenPath string) {
	dataDir = strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		if dbPath := strings.TrimSpace(opts.Config.Database.Path); dbPath != "" && dbPath != ":memory:" {
			dataDir = filepath.Dir(dbPath)
		} else {
			dataDir = "./data"
		}
	}
	identityPath = strings.TrimSpace(opts.IdentityPath)
	if identityPath == "" {
		identityPath = filepath.Join(dataDir, "server_identity.json")
	}
	tokenPath = strings.TrimSpace(opts.TokenPath)
	if tokenPath == "" {
		tokenPath = filepath.Join(dataDir, "api.token")
	}
	return dataDir, identityPath, tokenPath
}
