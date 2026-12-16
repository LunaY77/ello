package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/mw"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// App owns all live subsystems of a wired ello-server daemon instance.
type App struct {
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
	Redactor         *SecretRedactorAdapter
	RunTokens        *RunTokenStore
	Devices          *authsvc.DeviceAuthService
	Settings         *authsvc.SettingsService
	Events           *authsvc.EventsService
	Bootstrap        *authsvc.BootstrapService
	Workspace        *wssvc.Service
	Terminals        *wsrt.TerminalService
	Workbench        *wsrt.WorkbenchService
	Sessions         *sessionsvc.Service
	Harnesses        *harnesssvc.Registry
	Skills           *harnesssvc.SkillService
	Observability    *harnesssvc.ObservabilityService
	RecoveryReport   sessionsvc.StartupRecoveryReport
	Drain            *DrainState

	version        string
	domains        *domainBundle
	databasePath   string
	readyFile      string
	readyWriter    io.Writer
	wsTracker      *wsShutdownTracker
	shutdownTracer func(context.Context) error
	started        atomic.Bool
	shutdownOnce   sync.Once
}

type multiRevocationNotifier struct {
	hub   *realtime.Hub
	ptyWS *realtime.PTYWSGateway
}

// KickDevice closes all active WS connections for deviceID across Hub and PTY WS.
func (n *multiRevocationNotifier) KickDevice(deviceID string, closeCode int, reason string) int {
	total := 0
	if n.hub != nil {
		total += n.hub.KickDevice(deviceID, closeCode, reason)
	}
	if n.ptyWS != nil {
		total += n.ptyWS.KickDevice(deviceID, closeCode, reason)
	}
	return total
}

// HasDeviceConnections reports whether deviceID has any live WS connection.
func (n *multiRevocationNotifier) HasDeviceConnections(deviceID string) bool {
	if n.hub != nil && n.hub.HasDeviceConnections(deviceID) {
		return true
	}
	return n.ptyWS != nil && n.ptyWS.HasDeviceConnections(deviceID)
}

type globalEventBusAdapter struct {
	bus *realtime.GlobalEventBus
}

// PublishNamed forwards a domain event onto the global SSE event bus.
func (a globalEventBusAdapter) PublishNamed(
	eventName, entity, entityID, op string,
	revision *int64,
	payload any,
	scope map[string]string,
	explicitSeq int64,
) {
	if a.bus != nil {
		_ = a.bus.PublishNamed(eventName, entity, entityID, op, revision, payload, scope, explicitSeq)
	}
}

// New assembles a real SQLite-backed ello-server App with Hertz
// standard.NewTransporter, strict JSON binder, security middleware, Ed25519
// ServerIdentity, all public and internal routes, Global SSE, and Device WS.
func New(ctx context.Context, opts Options) (*App, error) {
	if opts.Config == nil {
		return nil, errors.New("server config is required")
	}
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}
	if err := ValidateListenAddress(opts.Config.Server.Addr, opts.AllowPublic, opts.RefusePublic); err != nil {
		return nil, err
	}

	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = "0.1.0"
	}
	errWriter := opts.ErrorWriter
	if errWriter == nil {
		errWriter = os.Stderr
	}

	dataDir, identityPath, tokenPath := ResolvePaths(opts)
	apiToken, err := EnsureAPIToken(tokenPath, opts.TokenOverride)
	if err != nil {
		return nil, err
	}

	redactor := NewSecretRedactorAdapter(apiToken)
	mw.RegisterGoPoolPanicHandler(func(_ context.Context, r any, stack []byte) {
		msg := redactor.RedactText(fmt.Sprintf("gopool panic recovered: %v\n%s\n", r, string(stack)))
		_, _ = io.WriteString(errWriter, msg)
	})

	shutdownTracer, err := tracer.Init(tracer.Config{
		ServiceName:  opts.Config.Telemetry.ServiceName,
		OTLPEndpoint: opts.Config.Telemetry.OTLPEndpoint,
		Health:       tracer.ProcessExportHealth(),
		Redactor:     redactor.Redactor(),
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

	a, err := wireSubsystems(ctx, opts, version, dataDir, identityPath, tokenPath, apiToken, redactor, pair, shutdownTracer, errWriter)
	if err != nil {
		_ = pair.Close()
		_ = shutdownTracer(context.WithoutCancel(ctx))
		return nil, err
	}
	return a, nil
}

func wireSubsystems(
	ctx context.Context,
	opts Options,
	version, dataDir, identityPath, tokenPath, apiToken string,
	redactor *SecretRedactorAdapter,
	pair *dal.DBPair,
	shutdownTracer func(context.Context) error,
	errWriter io.Writer,
) (*App, error) {
	idStore := authsvc.NewServerIdentityStore(identityPath, opts.ServerName, redactor)
	if _, err := idStore.LoadOrCreate(); err != nil {
		return nil, fmt.Errorf("initialize server Ed25519 identity: %w", err)
	}

	ln, boundAddr, baseURL, pairingEndpoint, hub, err := initPublicListenerAndHub(ctx, opts, pair)
	if err != nil {
		return nil, err
	}

	idemStore := NewIdempotencyStoreAdapter(pair, dal.DefaultIdempotencyTTL)
	drain := &DrainState{}
	wsTracker := newWSShutdownTracker()
	changePub := makeHubPublisher(hub, redactor)
	pair.SetOnCommittedChange(changePub)

	domains, err := assembleDomains(ctx, opts, dataDir, pair, hub, redactor, idemStore, errWriter)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}

	revNotifier := &multiRevocationNotifier{hub: hub}
	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:           apiToken,
		DB:                 pair,
		IdentityStore:      idStore,
		RevocationNotifier: revNotifier,
		SecretRegistrar:    redactor,
		EndpointProvider:   func() string { return pairingEndpoint },
	})
	settingsSvc := authsvc.NewSettingsService(pair, nil)
	eventsSvc := authsvc.NewEventsService(pair)
	bootstrapSvc := authsvc.NewBootstrapService(version, pair, settingsSvc, nil, drain, nil)

	h := buildPublicServer(opts, version, ln, redactor, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, domains, hub, wsTracker, drain, idemStore, errWriter)
	revNotifier.ptyWS = domains.ptyWSGateway

	a := &App{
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
		Skills:           domains.skillSvc,
		Observability:    domains.observabilitySvc,
		RecoveryReport:   domains.recoveryReport,
		Drain:            drain,
		version:          version,
		domains:          domains,
		databasePath:     opts.Config.Database.Path,
		readyFile:        opts.ReadyFile,
		readyWriter:      opts.ReadyWriter,
		wsTracker:        wsTracker,
		shutdownTracer:   shutdownTracer,
	}
	h.OnShutdown = append(h.OnShutdown, func(shutdownCtx context.Context) {
		a.closeRealtime(shutdownCtx)
	})
	return a, nil
}

func initPublicListenerAndHub(
	ctx context.Context,
	opts Options,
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
