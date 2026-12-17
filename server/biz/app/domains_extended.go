package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal"
	autohandler "github.com/LunaY77/ello/server/biz/handler/automation"
	connhandler "github.com/LunaY77/ello/server/biz/handler/connector"
	hbhandler "github.com/LunaY77/ello/server/biz/handler/hostbridge"
	orchhandler "github.com/LunaY77/ello/server/biz/handler/orchestrate"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	autorouter "github.com/LunaY77/ello/server/biz/router/automation"
	connrouter "github.com/LunaY77/ello/server/biz/router/connector"
	hbrouter "github.com/LunaY77/ello/server/biz/router/hostbridge"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	autosvc "github.com/LunaY77/ello/server/biz/service/automation"
	connsvc "github.com/LunaY77/ello/server/biz/service/connector"
	hbsvc "github.com/LunaY77/ello/server/biz/service/hostbridge"
	orchsvc "github.com/LunaY77/ello/server/biz/service/orchestrate"
)

func initExtendedDomains(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	artifactsRoot := filepath.Join(dataDir, "artifacts", "remote")
	hbPub := &hostBridgeEventPublisher{
		hub:     hub,
		sessBus: b.sessionSvc.Bus(),
	}
	b.hostBridge = hbsvc.NewBridge(
		hbsvc.Config{},
		hbsvc.WithEventPublisher(hbPub),
		hbsvc.WithSecretRedactor(redactor.Redactor()),
		hbsvc.WithArtifactsRoot(artifactsRoot),
		hbsvc.WithHostEventHook(func(evCtx context.Context, eventName string, payload json.RawMessage) error {
			if b.browserSvc == nil {
				return nil
			}
			return b.browserSvc.HandleHostEvent(evCtx, eventName, payload)
		}),
	)

	if err := initAutomationDomain(ctx, dataDir, pair, hub, redactor, b); err != nil {
		return err
	}
	if err := initConnectorDomain(opts, dataDir, pair, drain, redactor, b); err != nil {
		return err
	}
	return initOrchestrateDomain(dataDir, pair, hub, drain, redactor, b)
}

func initAutomationDomain(
	ctx context.Context,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	driver := autosvc.NewHeadlessDriver("", nil, redactor.Redactor())
	pool := autosvc.NewHeadlessBrowserPool(dataDir, driver, autosvc.HeadlessBrowserPoolConfig{}, nil)
	ledger := autosvc.NewPageLedger(filepath.Join(dataDir, "browser", "ledger.json"))
	rtBridge := &browserRealtimeBridge{
		hub:     hub,
		sessBus: b.sessionSvc.Bus(),
	}
	browserSvc, err := autosvc.NewBrowserService(autosvc.BrowserServiceConfig{
		DB:           pair,
		Dispatcher:   b.hostBridge,
		Driver:       driver,
		HeadlessPool: pool,
		Permissions:  b.permissionEng,
		Inbox:        b.inboxSvc,
		SessionBus:   b.sessionSvc.Bus(),
		Realtime:     rtBridge,
		Redactor:     redactor.Redactor(),
		Ledger:       ledger,
	})
	if err != nil {
		_ = pool.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("init browser service: %w", err)
	}
	computerSvc := autosvc.NewComputerService(autosvc.ComputerServiceConfig{
		ElloHome:    dataDir,
		Dispatcher:  b.hostBridge,
		Permissions: b.permissionEng,
		Inbox:       b.inboxSvc,
		Redactor:    redactor.Redactor(),
	})

	b.headlessPool = pool
	b.browserSvc = browserSvc
	b.computerSvc = computerSvc
	return nil
}

func initConnectorDomain(
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	keyPath := ResolveConnectorKeyPath(opts, dataDir)
	masterKey, err := EnsureConnectorMasterKey(keyPath)
	if err != nil {
		return fmt.Errorf("init connector master key: %w", err)
	}

	ghSvc := connsvc.NewGitHubService(pair, nil, nil, redactor.Redactor())
	adapters := connsvc.NewAdapterRegistry()
	if err := connsvc.RegisterFeishuAdapter(adapters, &connsvc.FeishuAdapterFactory{}, true); err != nil {
		return fmt.Errorf("register feishu connector adapter: %w", err)
	}
	if err := connsvc.RegisterGitHubAdapter(adapters, &connsvc.GitHubAdapterFactory{
		GitHubService: ghSvc,
		OnEvent: func(evCtx context.Context, ev connsvc.GitHubNormalizedEvent) error {
			if b.workflowEngine == nil || strings.TrimSpace(ev.EventType) == "" {
				return nil
			}
			raw, mErr := json.Marshal(ev)
			if mErr != nil {
				return mErr
			}
			_, trigErr := b.workflowEngine.TriggerEvent(evCtx, ev.EventType, raw)
			return trigErr
		},
	}, true); err != nil {
		return fmt.Errorf("register github connector adapter: %w", err)
	}

	connMgr, err := connsvc.NewManager(
		pair,
		adapters,
		connsvc.WithMasterKey(masterKey),
		connsvc.WithRedactor(redactor.Redactor()),
		connsvc.WithSecretRegistrar(redactor),
		connsvc.WithDrainChecker(drain),
	)
	if err != nil {
		return fmt.Errorf("init connector manager: %w", err)
	}

	b.connectorMgr = connMgr
	b.connectorOutbox = connsvc.NewOutbox(pair, connMgr, connsvc.OutboxConfig{}, redactor.Redactor())
	b.githubSvc = ghSvc
	return nil
}

func initOrchestrateDomain(
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	botRouter := orchsvc.NewScopedBotRouter(pair)
	schedAdapter := &orchestrateSchedulerAdapter{db: pair, sessions: b.sessionSvc}
	wtAdapter := &swarmWorktreeAdapter{db: pair, workspace: b.workspaceSvc}
	globalPub := globalEventBusAdapter{bus: hub.Bus()}

	swarmSvc, err := orchsvc.NewSwarmService(
		pair,
		orchsvc.WithSwarmRouter(botRouter),
		orchsvc.WithSwarmScheduler(schedAdapter),
		orchsvc.WithSwarmWorktreePort(wtAdapter),
		orchsvc.WithSwarmEvents(globalPub),
		orchsvc.WithSwarmRedactor(redactor.Redactor()),
	)
	if err != nil {
		return fmt.Errorf("init swarm service: %w", err)
	}
	mailboxSvc, err := orchsvc.NewMailboxService(
		pair,
		orchsvc.WithMailboxRouter(botRouter),
		orchsvc.WithMailboxScheduler(schedAdapter),
		orchsvc.WithMailboxRedactor(redactor.Redactor()),
	)
	if err != nil {
		return fmt.Errorf("init mailbox service: %w", err)
	}
	wfEngine, err := orchsvc.NewWorkflowEngine(
		pair,
		orchsvc.WithWorkflowExecutor(&workflowExecutorAdapter{sessions: b.sessionSvc}),
		orchsvc.WithWorkflowDelivery(&workflowDeliveryAdapter{outbox: b.connectorOutbox}),
		orchsvc.WithWorkflowAuthResolver(&harnessAuthModeAdapter{registry: b.harnessRegistry}),
		orchsvc.WithWorkflowInboxRecorder(&workflowInboxAdapter{inbox: b.inboxSvc}),
		orchsvc.WithWorkflowRedactor(redactor.Redactor()),
		orchsvc.WithWorkflowDrainChecker(drain),
		orchsvc.WithWorkflowWorkspaceRoot(dataDir),
	)
	if err != nil {
		return fmt.Errorf("init workflow engine: %w", err)
	}

	b.connectorMgr.SetInboundSink(&connectorInboundWorkflowBridge{engine: wfEngine})
	b.swarmSvc = swarmSvc
	b.mailboxSvc = mailboxSvc
	b.workflowEngine = wfEngine
	return nil
}

func mountExtendedPublicRouters(
	h *server.Hertz,
	deviceSvc *authsvc.DeviceAuthService,
	domains *domainBundle,
	drain *DrainState,
	idemStore middleware.IdempotencyStore,
	redactor *SecretRedactorAdapter,
) {
	hbHandler := hbhandler.NewHandler(hbhandler.Config{
		Bridge:       domains.hostBridge,
		Verifier:     deviceSvc,
		DrainChecker: drain,
	})
	hbrouter.RegisterProtected(h, hbHandler, hbrouter.MiddlewareConfig{
		Verifier:   deviceSvc,
		DrainCheck: drain,
	})

	orchHandler := orchhandler.NewHandler(orchhandler.Config{
		Swarm:        domains.swarmSvc,
		Mailbox:      domains.mailboxSvc,
		Workflow:     domains.workflowEngine,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	orchrouter.RegisterProtected(h, orchHandler, orchrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})

	autoHandler := autohandler.NewHandler(autohandler.Config{
		Browser:  domains.browserSvc,
		Computer: domains.computerSvc,
	})
	autorouter.RegisterProtected(h, autoHandler, autorouter.MiddlewareConfig{
		Verifier:   deviceSvc,
		DrainCheck: drain,
	})

	connHandler := connhandler.NewHandler(connhandler.Config{
		Manager:      domains.connectorMgr,
		GitHub:       domains.githubSvc,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	connrouter.RegisterProtected(h, connHandler, connrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})
}

func mountExtendedInternalRouters(
	ih *server.Hertz,
	domains *domainBundle,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	internalAuthMW []hertzapp.HandlerFunc,
) {
	orchHandler := orchhandler.NewHandler(orchhandler.Config{
		Swarm:        domains.swarmSvc,
		Mailbox:      domains.mailboxSvc,
		Workflow:     domains.workflowEngine,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	orchrouter.RegisterInternal(ih, orchHandler, internalAuthMW...)

	autoHandler := autohandler.NewHandler(autohandler.Config{
		Browser:  domains.browserSvc,
		Computer: domains.computerSvc,
	})
	autorouter.RegisterInternalProtected(ih, autoHandler, internalAuthMW...)

	connHandler := connhandler.NewHandler(connhandler.Config{
		Manager:      domains.connectorMgr,
		GitHub:       domains.githubSvc,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	connrouter.RegisterInternal(ih, connHandler, internalAuthMW...)
}
