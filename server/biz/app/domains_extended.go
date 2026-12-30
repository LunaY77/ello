package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal"
	connhandler "github.com/LunaY77/ello/server/biz/handler/connector"
	hbhandler "github.com/LunaY77/ello/server/biz/handler/hostbridge"
	orchhandler "github.com/LunaY77/ello/server/biz/handler/orchestrate"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	connrouter "github.com/LunaY77/ello/server/biz/router/connector"
	hbrouter "github.com/LunaY77/ello/server/biz/router/hostbridge"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/feishu"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
)

func initExtendedDomains(
	_ context.Context,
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
	b.hostBridge = hbhub.NewBridge(
		protocol.Config{},
		hbhub.WithEventPublisher(hbPub),
		hbhub.WithSecretRedactor(redactor.Redactor()),
		hbhub.WithArtifactsRoot(artifactsRoot),
	)

	if err := initConnectorDomain(opts, dataDir, pair, drain, redactor, b); err != nil {
		return err
	}
	return initOrchestrateDomain(dataDir, pair, hub, drain, redactor, b)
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
	ghSvc.SetActivityPublisher(b.activityPub)
	onGitHubEvent := func(evCtx context.Context, ev github.NormalizedEvent) error {
		if b.automationEngine == nil || strings.TrimSpace(ev.EventType) == "" {
			return nil
		}
		raw, mErr := json.Marshal(ev)
		if mErr != nil {
			return mErr
		}
		actorID := firstNonEmptyStr(derefOptionalString(ev.ActorLogin), derefOptionalString(ev.ActorID))
		repoFull := strings.Trim(strings.TrimSpace(ev.Owner)+"/"+strings.TrimSpace(ev.Repo), "/")
		trustCtx := &automation.EventTrustContext{
			ActorLevel: string(ev.ActorLevel),
			ActorID:    actorID,
			Source:     firstNonEmptyStr(strings.TrimSpace(ev.Source), "github"),
			OccurredAt: ev.OccurredAt,
			Repo:       repoFull,
			Subject:    ev.Subject,
		}
		_, trigErr := b.automationEngine.TriggerEvent(evCtx, ev.EventType, raw, trustCtx)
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
	schedAdapter := &orchestrateSchedulerAdapter{
		db:       pair,
		sessions: b.sessionSvc,
		slots:    b.slotCoord,
		onSessionCancelled: func(sessionID string) {
			if b.harnessRegistry != nil {
				b.harnessRegistry.RevokeSession(sessionID, true)
			}
		},
	}
	wtAdapter := &swarmWorktreeAdapter{db: pair, workspace: b.workspaceSvc}
	globalPub := globalEventBusAdapter{bus: hub.Bus()}

	eventWaitSvc, err := eventwait.NewService(pair, eventwait.WithScheduler(schedAdapter))
	if err != nil {
		return fmt.Errorf("init event wait service: %w", err)
	}
	modelValidator := &harnessModelPoolValidator{registry: b.harnessRegistry}

	swarmSvc, err := swarm.NewSwarmService(
		pair,
		swarm.WithSwarmRouter(botRouter),
		swarm.WithSwarmScheduler(schedAdapter),
		swarm.WithSwarmWorktreePort(wtAdapter),
		swarm.WithSwarmEvents(globalPub),
		swarm.WithSwarmRedactor(redactor.Redactor()),
		swarm.WithSwarmModelValidator(modelValidator),
		swarm.WithSwarmEventWaits(eventWaitSvc),
	)
	if err != nil {
		return fmt.Errorf("init swarm service: %w", err)
	}
	swarmSvc.SetActivityPublisher(b.activityPub)
	mailboxSvc, err := mailbox.NewMailboxService(
		pair,
		mailbox.WithMailboxRouter(botRouter),
		mailbox.WithMailboxScheduler(schedAdapter),
		mailbox.WithMailboxRedactor(redactor.Redactor()),
		mailbox.WithMailboxWorkItemRecorder(b.workItemSvc),
		mailbox.WithMailboxEventWaits(eventWaitSvc),
	)
	if err != nil {
		return fmt.Errorf("init mailbox service: %w", err)
	}
	mailboxSvc.SetActivityPublisher(b.activityPub)
	autoEngine, err := automation.NewAutomationEngine(
		pair,
		automation.WithAutomationExecutor(&automationExecutorAdapter{db: pair, sessions: b.sessionSvc, activity: b.activityPub, workItems: b.workItemSvc}),
		automation.WithAutomationDelivery(&automationDeliveryAdapter{outbox: b.connectorOutbox}),
		automation.WithAutomationAuthResolver(&harnessAuthModeAdapter{registry: b.harnessRegistry}),
		automation.WithAutomationInboxRecorder(&automationInboxAdapter{inbox: b.inboxSvc}),
		automation.WithAutomationRedactor(redactor.Redactor()),
		automation.WithAutomationDrainChecker(drain),
		automation.WithAutomationWorkspaceRoot(dataDir),
		automation.WithEventWaitSweeper(eventWaitSvc),
	)
	if err != nil {
		return fmt.Errorf("init automation engine: %w", err)
	}
	eventWaitSvc.SetOnScheduled(autoEngine.WakeScheduler)

	b.inboundBridge = newConnectorInboundAutomationBridge(
		pair,
		autoEngine,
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
	b.eventWaitSvc = eventWaitSvc
	b.automationEngine = autoEngine
	return nil
}

func mountExtendedPublicRouters(
	h *server.Hertz,
	_ *dal.DBPair,
	verifier middleware.TokenVerifier,
	domains *domainBundle,
	drain *DrainState,
	mwCfg middleware.RouteMiddlewareConfig,
	redactor *SecretRedactorAdapter,
) {
	hbHandler := hbhandler.NewHandler(hbhandler.Config{
		Bridge:       domains.hostBridge,
		Verifier:     verifier,
		DrainChecker: drain,
	})
	hbrouter.RegisterBridgeProtected(h, hbHandler, mwCfg)

	orchHandler := orchhandler.NewHandler(orchhandler.Config{
		Swarm:        domains.swarmSvc,
		Mailbox:      domains.mailboxSvc,
		Automation:   domains.automationEngine,
		EventWaits:   domains.eventWaitSvc,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	orchrouter.RegisterProtected(h, orchHandler, mwCfg)

	connHandler := connhandler.NewHandler(connhandler.Config{
		Manager:      domains.connectorMgr,
		GitHub:       domains.githubSvc,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	connrouter.RegisterProtected(h, connHandler, mwCfg)
}
