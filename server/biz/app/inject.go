// Package app is the composition root for the Ello control-plane daemon.
// It assembles real SQLite WAL persistence (explicit WriterDB/ReaderDB +
// single-point post-commit ChangeEvent outbox), the unified /v1/ control-plane
// Hertz engine (serving operators, UI clients, execution nodes, and loopback-
// bound RoleAgentRun callers over one listener), Ed25519 server identity and
// secret-file storage (via pkg/safefs), cross-domain narrow port adapters, and
// graceful drain/shutdown lifecycle orchestration.
//
// Security and concurrency invariants:
//   - All HTTP handlers and services are constructed and wired explicitly via
//     constructor injection with zero global mutable handler singletons.
//   - Single-run ert_ tokens authenticate as RoleAgentRun strictly over
//     loopback TCP or Unix domain socket peers and enforce least-privilege
//     per-route RBAC and scope policies declared in idl/public/*.proto.
//   - Secret files (api.token, connector.key) use pkg/safefs ancestor
//     reparse/symlink checks, os.OpenRoot confinement, and fail-closed owner-only
//     permissions (0600 / Windows protected user-SID DACL).
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/skills"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	peersvc "github.com/LunaY77/ello/server/biz/service/peer"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// App owns all live subsystems of a wired ello-server daemon instance.
type App struct {
	Hertz          *server.Hertz
	Listener       net.Listener
	Addr           string
	BaseURL        string
	APIToken       string
	TokenPath      string
	DB             *dal.DBPair
	Hub            *realtime.Hub
	PTYWS          *realtime.PTYWSGateway
	Redactor       *SecretRedactorAdapter
	RunTokens      *RunTokenStore
	Devices        *authsvc.DeviceAuthService
	Settings       *authsvc.SettingsService
	Events         *authsvc.EventsService
	Bootstrap      *authsvc.BootstrapService
	Workspace      *wssvc.Service
	Terminals      *terminal.Service
	Workbench      *workbench.Service
	Sessions       *sessionsvc.Service
	Harnesses      *harnesssvc.Registry
	Skills         *skills.SkillService
	Observability  *harnesssvc.ObservabilityService
	HostBridge     *hbhub.Bridge
	Swarm          *swarm.Service
	Mailbox        *mailbox.Service
	Automations    *automation.Engine
	Peers          *peersvc.Service
	Browser        *browser.Service
	Connectors     *core.Manager
	GitHub         *github.Service
	RecoveryReport scheduler.StartupRecoveryReport
	Drain          *DrainState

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
	hub        *realtime.Hub
	ptyWS      *realtime.PTYWSGateway
	hostBridge *hbhub.Bridge
}

// KickDevice closes all active WS connections for deviceID across Hub, PTY WS,
// and HostBridge.
func (n *multiRevocationNotifier) KickDevice(deviceID string, closeCode int, reason string) int {
	total := 0
	if n.hub != nil {
		total += n.hub.KickDevice(deviceID, closeCode, reason)
	}
	if n.ptyWS != nil {
		total += n.ptyWS.KickDevice(deviceID, closeCode, reason)
	}
	if n.hostBridge != nil {
		total += n.hostBridge.KickDevice(deviceID, closeCode, reason)
	}
	return total
}

// HasDeviceConnections reports whether deviceID has any live WS connection.
func (n *multiRevocationNotifier) HasDeviceConnections(deviceID string) bool {
	if n.hub != nil && n.hub.HasDeviceConnections(deviceID) {
		return true
	}
	if n.ptyWS != nil && n.ptyWS.HasDeviceConnections(deviceID) {
		return true
	}
	return n.hostBridge != nil && n.hostBridge.HasDeviceConnections(deviceID)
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

// PublishRunActivity forwards a throttled in-memory run activity summary onto
// the Global SSE bus without persisting to SQLite change_events.
func (a globalEventBusAdapter) PublishRunActivity(ev scheduler.RunActivityEvent) {
	if a.bus == nil {
		return
	}
	_, _ = a.bus.PublishRunActivity(realtime.RunActivityPayload{
		BotID:           ev.BotID,
		SessionID:       ev.SessionID,
		ParentSessionID: ev.ParentSessionID,
		RunID:           ev.RunID,
		Status:          ev.Status,
		CurrentActivity: ev.CurrentActivity,
	})
}

// ClearRunActivity evicts any cached per-run throttle entry from the Global SSE bus.
func (a globalEventBusAdapter) ClearRunActivity(runID string) {
	if a.bus != nil {
		a.bus.ClearRunActivity(runID)
	}
}

// ActiveGUISubscriberCount reports the number of live Global SSE subscribers
// connected with client=gui.
func (a globalEventBusAdapter) ActiveGUISubscriberCount() int {
	if a.bus == nil {
		return 0
	}
	return a.bus.ActiveGUISubscriberCount()
}

// New assembles a real SQLite-backed ello-server App with Hertz
// standard.NewTransporter, strict JSON binder, security middleware, Ed25519
// ServerIdentity, all unified /v1/ routes, Global SSE, and Device WS.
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
	for _, envKey := range []string{"LANGFUSE_PUBLIC_KEY", "LANGFUSE_SECRET_KEY"} {
		if secret := strings.TrimSpace(os.Getenv(envKey)); secret != "" {
			redactor.RegisterSecret(secret)
		}
	}
	middleware.RegisterGoPoolPanicHandler(func(_ context.Context, r any, stack []byte) {
		msg := redactor.RedactText(fmt.Sprintf("gopool panic recovered: %v\n%s\n", r, string(stack)))
		_, _ = io.WriteString(errWriter, msg)
	})

	shutdownTracer, err := tracer.Init(tracer.Config{
		ServiceName:    opts.Config.Telemetry.ServiceName,
		Exporter:       tracer.ExporterKind(firstNonEmptyStr(strings.TrimSpace(os.Getenv("ELLO_TELEMETRY_EXPORTER")), strings.TrimSpace(opts.Config.Telemetry.Exporter))),
		ContentPolicy:  tracer.ContentPolicy(firstNonEmptyStr(strings.TrimSpace(os.Getenv("ELLO_TELEMETRY_CONTENT_POLICY")), strings.TrimSpace(opts.Config.Telemetry.ContentPolicy))),
		OTLPEndpoint:   opts.Config.Telemetry.OTLPEndpoint,
		FileDir:        firstNonEmptyStr(strings.TrimSpace(os.Getenv("ELLO_TELEMETRY_FILE_DIR")), strings.TrimSpace(opts.Config.Telemetry.FileDir)),
		DefaultFileDir: filepath.Join(dataDir, "traces"),
		Health:         tracer.ProcessExportHealth(),
		Redactor:       redactor.Redactor(),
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
	revNotifier := &multiRevocationNotifier{hub: hub}
	changePub := makeHubPublisher(hub, revNotifier, redactor)
	var liveDomains atomic.Pointer[domainBundle]
	reclaimCtx := context.WithoutCancel(ctx)
	pair.SetOnCommittedChange(func(row *model.ChangeEvent) {
		changePub(row)
		if !drain.IsDraining() {
			dispatchLifecycleLeaseReclaim(reclaimCtx, pair, liveDomains.Load(), row)
		}
	})

	listenPort := 0
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr != nil {
		listenPort = tcpAddr.Port
	}
	domains, err := assembleDomains(ctx, opts, dataDir, apiToken, pairingEndpoint, listenPort, idStore, pair, hub, drain, redactor)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	liveDomains.Store(domains)
	revNotifier.hostBridge = domains.hostBridge
	onlineHosts := &onlineHostBridgeAdapter{bridge: domains.hostBridge}

	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:           apiToken,
		DB:                 pair,
		IdentityStore:      idStore,
		RevocationNotifier: revNotifier,
		OnlineHosts:        onlineHosts,
		SecretRegistrar:    redactor,
		EndpointProvider:   func() string { return pairingEndpoint },
	})
	settingsSvc := authsvc.NewSettingsService(pair, nil, authsvc.WithElloHome(dataDir))
	eventsSvc := authsvc.NewEventsService(pair)
	bootstrapSvc := authsvc.NewBootstrapService(
		version,
		pair,
		settingsSvc,
		onlineHosts,
		drain,
		nil,
		authsvc.WithObservabilityProvider(&BootstrapObservabilityAdapter{Observability: domains.observabilitySvc}),
		authsvc.WithHarnessProvider(&BootstrapHarnessAdapter{Registry: domains.harnessRegistry}),
		authsvc.WithGUISubscriberCounter(globalEventBusAdapter{bus: hub.Bus()}),
	)

	h := buildPublicServer(opts, version, ln, pair, redactor, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, domains, hub, wsTracker, drain, idemStore, errWriter)
	revNotifier.ptyWS = domains.ptyWSGateway

	a := buildAppInstance(opts, version, ln, boundAddr, baseURL, tokenPath, apiToken, pair, hub, redactor, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, domains, h, drain, wsTracker, shutdownTracer)
	h.OnShutdown = append(h.OnShutdown, func(shutdownCtx context.Context) {
		a.closeRealtime(shutdownCtx)
	})
	return a, nil
}

func buildAppInstance(
	opts Options,
	version string,
	ln net.Listener,
	boundAddr, baseURL, tokenPath, apiToken string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *SecretRedactorAdapter,
	deviceSvc *authsvc.DeviceAuthService,
	settingsSvc *authsvc.SettingsService,
	eventsSvc *authsvc.EventsService,
	bootstrapSvc *authsvc.BootstrapService,
	domains *domainBundle,
	h *server.Hertz,
	drain *DrainState,
	wsTracker *wsShutdownTracker,
	shutdownTracer func(context.Context) error,
) *App {
	return &App{
		Hertz:          h,
		Listener:       ln,
		Addr:           boundAddr,
		BaseURL:        baseURL,
		APIToken:       apiToken,
		TokenPath:      tokenPath,
		DB:             pair,
		Hub:            hub,
		PTYWS:          domains.ptyWSGateway,
		Redactor:       redactor,
		RunTokens:      domains.runTokens,
		Devices:        deviceSvc,
		Settings:       settingsSvc,
		Events:         eventsSvc,
		Bootstrap:      bootstrapSvc,
		Workspace:      domains.workspaceSvc,
		Terminals:      domains.terminalSvc,
		Workbench:      domains.workbenchSvc,
		Sessions:       domains.sessionSvc,
		Harnesses:      domains.harnessRegistry,
		Skills:         domains.skillSvc,
		Observability:  domains.observabilitySvc,
		HostBridge:     domains.hostBridge,
		Swarm:          domains.swarmSvc,
		Mailbox:        domains.mailboxSvc,
		Automations:    domains.automationEngine,
		Peers:          domains.peerSvc,
		Browser:        domains.browserSvc,
		Connectors:     domains.connectorMgr,
		GitHub:         domains.githubSvc,
		RecoveryReport: domains.recoveryReport,
		Drain:          drain,
		version:        version,
		domains:        domains,
		databasePath:   opts.Config.Database.Path,
		readyFile:      opts.ReadyFile,
		readyWriter:    opts.ReadyWriter,
		wsTracker:      wsTracker,
		shutdownTracer: shutdownTracer,
	}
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

// dispatchLifecycleLeaseReclaim triggers asynchronous 4-tier workbench process
// lease reclamation and exited-lease reconciliation whenever a run reaches a
// terminal status, a session is archived or deleted, or a work item closes.
// On session archive/delete, it also releases any SQLite worktree_leases rows
// still held by that session so zombie leases never linger.
//
// Concurrency and shutdown invariants:
//   - Only matching lifecycle entities inspect Workbench.ActiveLeaseCount()
//     (O(1) with zero slice allocation) before scheduling asynchronous work.
//   - Every spawned gopool task is tracked by b.reclaimWG and drained during
//     domainBundle.closeAll BEFORE a.DB.Close(), preventing post-close DB races.
func dispatchLifecycleLeaseReclaim(ctx context.Context, pair *dal.DBPair, b *domainBundle, row *model.ChangeEvent) {
	if row == nil || b == nil {
		return
	}
	entityID := strings.TrimSpace(row.EntityID)
	if entityID == "" {
		return
	}
	patchRaw := ""
	if row.PatchJSON != nil {
		patchRaw = strings.TrimSpace(*row.PatchJSON)
	}
	hasActiveLeases := func() bool {
		return b.workbenchSvc != nil && b.workbenchSvc.ActiveLeaseCount() > 0
	}
	spawnTracked := func(fn func()) {
		b.reclaimWG.Add(1)
		gopool.CtxGo(ctx, func() {
			defer b.reclaimWG.Done()
			fn()
		})
	}

	switch row.Entity {
	case "run":
		if patchRaw == "" {
			return
		}
		var patch struct {
			Status string `json:"status"`
		}
		if json.Unmarshal([]byte(patchRaw), &patch) != nil {
			return
		}
		switch patch.Status {
		case string(scheduler.RunStatusCompleted),
			string(scheduler.RunStatusFailed),
			string(scheduler.RunStatusCancelled),
			string(scheduler.RunStatusInterrupted):
			// Revoke single-run credentials immediately when a Run enters a
			// terminal state (preserving AGY's ACPSessionAuthManager bridge
			// token only on normal completed idle turns).
			if b.runTokens != nil && b.runTokens.HasRun(entityID) {
				if patch.Status != string(scheduler.RunStatusCompleted) {
					b.runTokens.RevokeByRun(entityID)
				} else if pair != nil {
					tokens := b.runTokens
					spawnTracked(func() {
						rRow, rErr := pair.ReaderQuery.Run.WithContext(ctx).
							Select(pair.ReaderQuery.Run.HarnessID).
							Where(pair.ReaderQuery.Run.ID.Eq(entityID)).First()
						if rErr != nil || rRow == nil || !strings.EqualFold(strings.TrimSpace(rRow.HarnessID), "agy") {
							tokens.RevokeByRun(entityID)
						}
					})
				} else {
					b.runTokens.RevokeByRun(entityID)
				}
			}
			if hasActiveLeases() {
				wb := b.workbenchSvc
				spawnTracked(func() {
					wb.ReclaimRun(ctx, entityID)
					wb.ReconcileExitedLeases(ctx, "")
				})
			}
		}
	case "session":
		reclaim := row.Action == dal.ChangeActionDeleted
		if !reclaim && patchRaw != "" {
			var patch struct {
				ArchivedAt *string `json:"archived_at"`
			}
			if json.Unmarshal([]byte(patchRaw), &patch) == nil && patch.ArchivedAt != nil && strings.TrimSpace(*patch.ArchivedAt) != "" {
				reclaim = true
			}
		}
		if reclaim {
			if hasActiveLeases() {
				wb := b.workbenchSvc
				spawnTracked(func() {
					wb.ReclaimSession(ctx, entityID, "session_closed")
					wb.ReconcileExitedLeases(ctx, "")
				})
			}
			if pair != nil {
				spawnTracked(func() {
					releaseSessionWorktreeLeases(ctx, pair, entityID)
				})
			}
		}
	case "work_item":
		if !hasActiveLeases() {
			return
		}
		reclaim := row.Action == dal.ChangeActionDeleted
		if !reclaim && patchRaw != "" {
			var patch struct {
				Status string `json:"status"`
			}
			if json.Unmarshal([]byte(patchRaw), &patch) == nil && (patch.Status == "done" || patch.Status == "cancelled") {
				reclaim = true
			}
		}
		if reclaim {
			wb := b.workbenchSvc
			spawnTracked(func() {
				wb.ReclaimItem(ctx, entityID, "item_closed")
			})
		}
	}
}

func releaseSessionWorktreeLeases(ctx context.Context, pair *dal.DBPair, sessionID string) {
	if pair == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	l := pair.ReaderQuery.WorktreeLease
	cnt, err := l.WithContext(ctx).Where(l.HolderSessionID.Eq(sessionID)).Count()
	if err != nil || cnt == 0 {
		return
	}
	_ = pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, dErr := tx.WorktreeLease.WithContext(ctx).
			Where(tx.WorktreeLease.HolderSessionID.Eq(sessionID)).
			Delete()
		return nil, dErr
	})
}
