package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	dalmodel "github.com/LunaY77/ello/server/biz/dal/model"
	autohandler "github.com/LunaY77/ello/server/biz/handler/automation"
	connhandler "github.com/LunaY77/ello/server/biz/handler/connector"
	hbhandler "github.com/LunaY77/ello/server/biz/handler/hostbridge"
	orchhandler "github.com/LunaY77/ello/server/biz/handler/orchestrate"
	peerhandler "github.com/LunaY77/ello/server/biz/handler/peer"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	autorouter "github.com/LunaY77/ello/server/biz/router/automation"
	connrouter "github.com/LunaY77/ello/server/biz/router/connector"
	hbrouter "github.com/LunaY77/ello/server/biz/router/hostbridge"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	peerrouter "github.com/LunaY77/ello/server/biz/router/peer"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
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
	peersvc "github.com/LunaY77/ello/server/biz/service/peer"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

func initExtendedDomains(
	ctx context.Context,
	opts Options,
	dataDir string,
	apiToken string,
	pairingEndpoint string,
	listenPort int,
	idStore *authsvc.ServerIdentityStore,
	pair *dal.DBPair,
	hub *realtime.Hub,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	artifactsRoot := filepath.Join(dataDir, "artifacts", "remote")
	hbPub := &hostBridgeEventPublisher{
		hub: hub,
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
	if err := initOrchestrateDomain(dataDir, pair, hub, drain, redactor, b); err != nil {
		return err
	}
	return initPeerDomain(opts, apiToken, pairingEndpoint, listenPort, idStore, pair, redactor, b)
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
		Waiters:              b.askWaiters,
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
	b.headlessPool = pool
	b.browserSvc = browserSvc
	if b.workbenchSvc != nil {
		b.workbenchSvc.SetBrowserOpener(&workbenchBrowserOpenerAdapter{
			db:      pair,
			browser: browserSvc,
		})
	}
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
	b.masterKey = masterKey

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

func initPeerDomain(
	opts Options,
	apiToken string,
	pairingEndpoint string,
	listenPort int,
	idStore *authsvc.ServerIdentityStore,
	pair *dal.DBPair,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	var tsClient *netguard.TailscaleClient
	tsEnabled := opts.TailscaleWhoIs || (opts.Config != nil && opts.Config.Server.TailscaleWhoIs)
	if tsEnabled {
		tsSock := strings.TrimSpace(opts.TailscaleSocket)
		if tsSock == "" && opts.Config != nil {
			tsSock = strings.TrimSpace(opts.Config.Server.TailscaleSocket)
		}
		tsClient = netguard.NewTailscaleClient(netguard.TailscaleConfig{SocketPath: tsSock})
	}

	peerSvc, err := peersvc.NewService(peersvc.Config{
		DB:                        pair,
		IdentityStore:             idStore,
		MasterKey:                 b.masterKey,
		Mailbox:                   b.mailboxSvc,
		Swarm:                     b.swarmSvc,
		EventWaits:                b.eventWaitSvc,
		Inbox:                     b.inboxSvc,
		WorkItems:                 b.workItemSvc,
		Tailscale:                 tsClient,
		Redactor:                  redactor.Redactor(),
		SecretRegistrar:           redactor,
		AdvertiseEndpointProvider: func() string { return pairingEndpoint },
		ListenPortProvider:        func() int { return listenPort },
		LocalProxy:                makeLocalPeerProxyDispatcher(b, apiToken),
		HeartbeatInterval:         opts.PeerHeartbeatInterval,
		ReadTimeout:               opts.PeerReadTimeout,
		ReconnectGracePeriod:      opts.PeerReconnectGracePeriod,
		StaleThreshold:            opts.PeerStaleThreshold,
	})
	if err != nil {
		return fmt.Errorf("init peer federation service: %w", err)
	}
	if b.swarmSvc != nil {
		b.swarmSvc.SetPeerSyncHook(peerSvc)
	}
	if b.mailboxSvc != nil {
		b.mailboxSvc.SetPeerSyncHook(peerSvc)
	}
	b.peerSvc = peerSvc
	return nil
}

func makeLocalPeerProxyDispatcher(b *domainBundle, apiToken string) peersvc.LocalProxyDispatcher {
	tr := netguard.NewSafeHTTPTransport(5*time.Second, netguard.DialPolicy{AllowLoopback: true})
	cli := &http.Client{
		Transport: tr,
		Timeout:   25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(ctx context.Context, method, pathAndQuery string, headers map[string]string, body []byte) (int, map[string]string, []byte, error) {
		baseURL := b.getPublicURL()
		if baseURL == "" {
			return 0, nil, nil, errno.ServiceUnavailable.WithMessage("Local control-plane URL is unavailable.")
		}
		baseParsed, parseErr := url.Parse(strings.TrimRight(baseURL, "/"))
		if parseErr != nil {
			return 0, nil, nil, errno.ServiceUnavailable.WithCause(parseErr).WithMessage("Local control-plane URL is invalid.")
		}
		cleanPathAndQuery, pathErr := peersvc.ValidateProxyPathAndQuery(pathAndQuery)
		if pathErr != nil {
			return 0, nil, nil, pathErr
		}
		cleanPath := cleanPathAndQuery
		cleanQuery := ""
		if qIdx := strings.IndexByte(cleanPathAndQuery, '?'); qIdx >= 0 {
			cleanPath = cleanPathAndQuery[:qIdx]
			cleanQuery = cleanPathAndQuery[qIdx+1:]
		}
		targetParsed := *baseParsed
		targetParsed.Path = cleanPath
		targetParsed.RawPath = ""
		targetParsed.RawQuery = cleanQuery
		targetURL := targetParsed.String()
		var bodyReader io.Reader
		if len(body) > 0 {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
		if err != nil {
			return 0, nil, nil, errno.InvalidRequest.WithCause(err)
		}
		req.Header.Set("Authorization", "Bearer "+apiToken)
		for k, v := range headers {
			lower := strings.ToLower(strings.TrimSpace(k))
			if lower == "" ||
				lower == "authorization" ||
				lower == strings.ToLower(peersvc.TargetPeerHeader) ||
				lower == "cookie" ||
				lower == "host" ||
				lower == "x-real-ip" ||
				strings.HasPrefix(lower, "x-forwarded-") ||
				strings.HasPrefix(lower, "x-ello-") {
				continue
			}
			req.Header.Set(k, v)
		}
		resp, err := cli.Do(req)
		if err != nil {
			return 0, nil, nil, errno.UpstreamError.WithCause(err).WithMessage("Local peer proxy dispatch failed.")
		}
		defer func() { _ = resp.Body.Close() }()
		respBody, err := io.ReadAll(io.LimitReader(resp.Body, peersvc.TunnelMaxFrameBytes))
		if err != nil {
			return 0, nil, nil, errno.UpstreamError.WithCause(err)
		}
		outHeaders := make(map[string]string, 4)
		for _, hk := range []string{"Content-Type", "X-Request-ID", "X-Trace-ID", "Retry-After"} {
			if hv := strings.TrimSpace(resp.Header.Get(hk)); hv != "" {
				outHeaders[hk] = hv
			}
		}
		return resp.StatusCode, outHeaders, respBody, nil
	}
}

func mountExtendedPublicRouters(
	h *server.Hertz,
	pair *dal.DBPair,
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
		Peer:         domains.peerSvc,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	orchrouter.RegisterProtected(h, orchHandler, mwCfg)

	if domains.peerSvc != nil {
		pHandler := peerhandler.NewHandler(peerhandler.Config{
			Service:      domains.peerSvc,
			Verifier:     verifier,
			DrainChecker: drain,
		})
		peerrouter.RegisterPeerProtected(h, pHandler, mwCfg)
	}

	autoHandler := autohandler.NewHandler(autohandler.Config{
		Browser:                    domains.browserSvc,
		ResolveInternalExecContext: makeAgentAutomationExecContextResolver(pair, domains.dataDir),
		ApprovalWaitTimeout:        resolveBrowserApprovalWaitTimeout(),
	})
	autorouter.RegisterProtected(h, autoHandler, mwCfg, autorouter.RejectForbiddenBrowserPageIDMiddleware())

	connHandler := connhandler.NewHandler(connhandler.Config{
		Manager:      domains.connectorMgr,
		GitHub:       domains.githubSvc,
		DrainChecker: drain,
		Redactor:     redactor.Redactor(),
	})
	connrouter.RegisterProtected(h, connHandler, mwCfg)
}

// makeAgentAutomationExecContextResolver resolves live Session > Bot > Global
// permission tiers and computer_target defaults for scoped RoleAgentRun browser
// actions, enabling full_access and smart_auto policies without leaking DAL
// dependencies into biz/handler/automation.
func makeAgentAutomationExecContextResolver(
	pair *dal.DBPair,
	dataDir string,
) autohandler.InternalExecContextResolver {
	return func(ctx context.Context, scope *workitem.InternalCallerScope) autohandler.InternalExecContextResolved {
		globalPerm := scheduler.ReadGlobalDefaultPermissionMode(ctx, pair)
		var (
			sessRow *dalmodel.Session
			botRow  *dalmodel.Bot
		)
		if pair != nil && scope != nil {
			if sid := strings.TrimSpace(scope.SessionID); sid != "" {
				row, err := pair.ReaderQuery.Session.WithContext(ctx).
					Where(pair.ReaderQuery.Session.ID.Eq(sid)).First()
				if err == nil {
					sessRow = row
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					slog.WarnContext(ctx, "internal automation permission resolver failed to load session",
						"session_id", sid, "bot_id", scope.BotID, "error", err)
				}
			}
			if bid := strings.TrimSpace(scope.BotID); bid != "" {
				row, err := pair.ReaderQuery.Bot.WithContext(ctx).
					Where(pair.ReaderQuery.Bot.ID.Eq(bid)).First()
				if err == nil {
					botRow = row
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					slog.WarnContext(ctx, "internal automation permission resolver failed to load bot",
						"session_id", scope.SessionID, "bot_id", bid, "error", err)
				}
			}
		}

		safeSess := sessRow
		if safeSess == nil {
			safeSess = &dalmodel.Session{}
		}
		eff := scheduler.ResolveEffectiveConfig(safeSess, botRow, globalPerm)

		sessionMode := permission.ModeInherit
		if sessRow != nil && sessRow.PermissionModeOverride != nil {
			if m := parseConcretePermissionMode(*sessRow.PermissionModeOverride); m != "" {
				sessionMode = m
			}
		}
		botMode := permission.ModeInherit
		if botRow != nil {
			if m := parseConcretePermissionMode(botRow.DefaultPermissionMode); m != "" {
				botMode = m
			}
		}

		var compTarget *string
		if ct := strings.TrimSpace(eff.ComputerTarget); ct != "" {
			compTarget = &ct
		}
		return autohandler.InternalExecContextResolved{
			SessionPermissionMode: sessionMode,
			BotPermissionMode:     botMode,
			PermissionPolicy: permission.Policy{
				ElloHome:        dataDir,
				DefaultMode:     permission.Mode(globalPerm),
				AllowFullAccess: true,
			},
			ComputerTarget: compTarget,
		}
	}
}

func parseConcretePermissionMode(raw string) permission.Mode {
	switch permission.Mode(strings.TrimSpace(raw)) {
	case permission.ModeAsk, permission.ModeAcceptEdits, permission.ModeSmartAuto, permission.ModeFullAccess:
		return permission.Mode(strings.TrimSpace(raw))
	default:
		return ""
	}
}

// resolveBrowserApprovalWaitTimeout parses an optional bounded millisecond
// override (ELLO_BROWSER_APPROVAL_WAIT_TIMEOUT_MS) for internal browser
// approval waits; unset or invalid values return 0 so autohandler applies its
// 5-minute default.
func resolveBrowserApprovalWaitTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("ELLO_BROWSER_APPROVAL_WAIT_TIMEOUT_MS"))
	if raw == "" {
		return 0
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 100 {
		return 0
	}
	const maxWaitMS = 30 * 60 * 1000
	if ms > maxWaitMS {
		ms = maxWaitMS
	}
	return time.Duration(ms) * time.Millisecond
}
