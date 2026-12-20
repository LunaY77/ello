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
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/automation/computer"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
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
	b.hostBridge = hbhub.NewBridge(protocol.Config{}, hbhub.WithEventPublisher(hbPub), hbhub.WithSecretRedactor(redactor.Redactor()), hbhub.WithArtifactsRoot(artifactsRoot), hbhub.WithHostEventHook(func(evCtx context.Context, eventName string, payload json.RawMessage) error {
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
	driver := browser.NewHeadlessDriver("", nil, redactor.Redactor())
	pool := browser.NewHeadlessBrowserPool(dataDir, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	ledger := browser.NewPageLedger(filepath.Join(dataDir, "browser", "ledger.json"))
	_, _ = ledger.Load()
	rtBridge := &browserRealtimeBridge{
		hub:     hub,
		sessBus: b.sessionSvc.Bus(),
	}
	worktreesRoot := filepath.Join(dataDir, "worktrees")
	browserSvc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:                   pair,
		Dispatcher:           b.hostBridge,
		Driver:               driver,
		HeadlessPool:         pool,
		Permissions:          b.permissionEng,
		Inbox:                b.inboxSvc,
		SessionBus:           b.sessionSvc.Bus(),
		Realtime:             rtBridge,
		SessionWaker:         &browserHandoffSessionWaker{db: pair, sessions: b.sessionSvc},
		SecretResolver:       &browserConnectorSecretAdapter{bundle: b},
		Redactor:             redactor.Redactor(),
		Ledger:               ledger,
		AllowedFileRoots:     []string{worktreesRoot},
		AllowedRootsProvider: makeDynamicBrowserRootsProvider(pair, worktreesRoot),
	})
	if err != nil {
		_ = pool.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("init browser service: %w", err)
	}
	if err := browserSvc.EnsureDefaultProfile(ctx); err != nil {
		_ = pool.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("ensure default browser profile: %w", err)
	}
	computerSvc := computer.NewComputerService(computer.ServiceConfig{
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

	ghSvc := github.NewGitHubService(pair, nil, nil, redactor.Redactor())
	onGitHubEvent := func(evCtx context.Context, ev github.NormalizedEvent) error {
		if b.workflowEngine == nil || strings.TrimSpace(ev.EventType) == "" {
			return nil
		}
		raw, mErr := json.Marshal(ev)
		if mErr != nil {
			return mErr
		}
		actorID := firstNonEmptyStr(derefOptionalString(ev.ActorLogin), derefOptionalString(ev.ActorID))
		repoFull := strings.Trim(strings.TrimSpace(ev.Owner)+"/"+strings.TrimSpace(ev.Repo), "/")
		trustCtx := &workflow.EventTrustContext{
			ActorLevel: string(ev.ActorLevel),
			ActorID:    actorID,
			Source:     firstNonEmptyStr(strings.TrimSpace(ev.Source), "github"),
			OccurredAt: ev.OccurredAt,
			Repo:       repoFull,
			Subject:    ev.Subject,
		}
		_, trigErr := b.workflowEngine.TriggerEvent(evCtx, ev.EventType, raw, trustCtx)
		return trigErr
	}
	adapters := core.NewAdapterRegistry()
	if err := feishu.RegisterFeishuAdapter(adapters, &feishu.AdapterFactory{}, true); err != nil {
		return fmt.Errorf("register feishu connector adapter: %w", err)
	}
	if err := github.RegisterGitHubAdapter(adapters, &github.AdapterFactory{
		GitHubService: ghSvc,
		OnEvent:       onGitHubEvent,
	}, true); err != nil {
		return fmt.Errorf("register github connector adapter: %w", err)
	}

	connMgr, err := core.NewManager(
		pair,
		adapters,
		core.WithMasterKey(masterKey),
		core.WithRedactor(redactor.Redactor()),
		core.WithSecretRegistrar(redactor),
		core.WithDrainChecker(drain),
		core.WithAuthModeResolver(&connectorAuthModeAdapter{registry: b.harnessRegistry}),
	)
	if err != nil {
		return fmt.Errorf("init connector manager: %w", err)
	}

	b.connectorMgr = connMgr
	b.connectorOutbox = core.NewOutbox(pair, connMgr, core.OutboxConfig{}, redactor.Redactor())
	b.githubSvc = ghSvc
	b.localGHPoller = github.NewWatchPoller(ghSvc, github.WatchPollerConfig{
		AuthMode:        github.GitHubAuthCLI,
		IsLocalFallback: true,
		OnEvent:         onGitHubEvent,
	})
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
	botRouter := routing.NewScopedBotRouter(pair)
	schedAdapter := &orchestrateSchedulerAdapter{db: pair, sessions: b.sessionSvc, slots: b.slotCoord}
	wtAdapter := &swarmWorktreeAdapter{db: pair, workspace: b.workspaceSvc}
	globalPub := globalEventBusAdapter{bus: hub.Bus()}

	swarmSvc, err := swarm.NewSwarmService(
		pair, swarm.WithSwarmRouter(botRouter), swarm.WithSwarmScheduler(schedAdapter), swarm.WithSwarmWorktreePort(wtAdapter), swarm.WithSwarmEvents(globalPub), swarm.WithSwarmRedactor(redactor.Redactor()),
	)
	if err != nil {
		return fmt.Errorf("init swarm service: %w", err)
	}
	mailboxSvc, err := mailbox.NewMailboxService(
		pair, mailbox.WithMailboxRouter(botRouter), mailbox.WithMailboxScheduler(schedAdapter), mailbox.WithMailboxRedactor(redactor.Redactor()),
	)
	if err != nil {
		return fmt.Errorf("init mailbox service: %w", err)
	}
	wfEngine, err := workflow.NewWorkflowEngine(
		pair, workflow.WithWorkflowExecutor(&workflowExecutorAdapter{db: pair, sessions: b.sessionSvc}), workflow.WithWorkflowDelivery(&workflowDeliveryAdapter{outbox: b.connectorOutbox}), workflow.WithWorkflowAuthResolver(&harnessAuthModeAdapter{registry: b.harnessRegistry}), workflow.WithWorkflowInboxRecorder(&workflowInboxAdapter{inbox: b.inboxSvc}), workflow.WithWorkflowRedactor(redactor.Redactor()), workflow.WithWorkflowDrainChecker(drain), workflow.WithWorkflowWorkspaceRoot(dataDir),
	)
	if err != nil {
		return fmt.Errorf("init workflow engine: %w", err)
	}

	b.inboundBridge = newConnectorInboundWorkflowBridge(
		pair,
		wfEngine,
		b.connectorMgr,
		b.connectorOutbox,
		b.sessionSvc,
		&connectorAuthModeAdapter{registry: b.harnessRegistry},
		drain,
	)
	b.connectorMgr.SetInboundSink(b.inboundBridge)
	if b.connectorOutbox != nil {
		b.connectorOutbox.SetOnExternalMessageSent(b.inboundBridge.RecordExternalMessageSession)
	}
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
