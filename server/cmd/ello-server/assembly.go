package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	harnesshandler "github.com/LunaY77/ello/server/biz/handler/harness"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	workspacehandler "github.com/LunaY77/ello/server/biz/handler/workspace"
	wsrthandler "github.com/LunaY77/ello/server/biz/handler/workspacert"
	"github.com/LunaY77/ello/server/biz/mw"
	agentbridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	harnessrouter "github.com/LunaY77/ello/server/biz/router/harness"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	workspacerouter "github.com/LunaY77/ello/server/biz/router/workspace"
	wsrtrouter "github.com/LunaY77/ello/server/biz/router/workspacert"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// m1DomainBundle holds all M1-B domain services, HTTP/WS handlers, and the
// isolated local-only Internal Agent Bridge runtime assembled into ello-server.
type m1DomainBundle struct {
	workspaceSvc     *wssvc.Service
	dirBrowser       *wssvc.DirectoryBrowser
	prSvc            *wssvc.PrService
	codeComments     *wsrt.CodeCommentService
	fileSvc          *wsrt.FileService
	searchSvc        *wsrt.SearchService
	terminalSvc      *wsrt.TerminalService
	portScanner      *wsrt.PortScanner
	watcherBridge    *wsrt.WatcherBridge
	workbenchSvc     *wsrt.WorkbenchService
	internalWorktree *wsrt.InternalWorktreeService
	botSvc           *botsvc.Service
	folderSvc        *botsvc.FolderService
	memorySvc        *botsvc.MemoryService
	workItemSvc      *botsvc.WorkItemService
	inboxSvc         *botsvc.InboxService
	askWaiters       *botsvc.AskWaiterRegistry
	permissionEng    *permission.Engine
	harnessRegistry  *harnesssvc.Registry
	sessionSvc       *sessionsvc.Service
	sessionHandler   *sessionhandler.Handler
	ptyWSGateway     *realtime.PTYWSGateway
	runTokens        *adapters.RunTokenStore
	internalHertz    *server.Hertz
	internalListener net.Listener
	internalAddr     string
	internalURL      string
	internalUnixPath string
	recoveryReport   sessionsvc.StartupRecoveryReport
}

type multiRevocationNotifier struct {
	hub   *realtime.Hub
	ptyWS *realtime.PTYWSGateway
}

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

func (n *multiRevocationNotifier) HasDeviceConnections(deviceID string) bool {
	if n.hub != nil && n.hub.HasDeviceConnections(deviceID) {
		return true
	}
	return n.ptyWS != nil && n.ptyWS.HasDeviceConnections(deviceID)
}

func assembleM1Domains(
	ctx context.Context,
	opts RuntimeOptions,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *adapters.SecretRedactorAdapter,
	idemStore mw.IdempotencyStore,
	errWriter io.Writer,
) (*m1DomainBundle, error) {
	b := &m1DomainBundle{}
	if err := initInternalBridgeListener(opts.InternalAddr, b); err != nil {
		return nil, err
	}
	b.runTokens = adapters.NewRunTokenStore(adapters.WithRunTokenSecretRegistrar(redactor.RegisterSecret))

	hubPub := makeHubPublisher(hub, redactor)
	modelChangeHook := func(ev *model.ChangeEvent) {
		if ev != nil {
			hubPub(adapters.ConvertModelChangeEvent(ev))
		}
	}

	if err := initWorkspaceAndRuntime(dataDir, pair, hub, redactor, modelChangeHook, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	if err := initBotAndSessionAndHarness(ctx, opts, dataDir, pair, redactor, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	b.internalHertz = buildInternalBridgeServer(opts, b, redactor, idemStore, errWriter)
	return b, nil
}

type globalEventBusAdapter struct {
	bus *realtime.GlobalEventBus
}

func (a globalEventBusAdapter) PublishNamed(
	eventName, entity, entityID, op string,
	revision *int64,
	payload map[string]any,
	scope map[string]string,
	explicitSeq int64,
) {
	if a.bus != nil {
		_ = a.bus.PublishNamed(eventName, entity, entityID, op, revision, payload, scope, explicitSeq)
	}
}

func initWorkspaceAndRuntime(
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *adapters.SecretRedactorAdapter,
	onChange func(*model.ChangeEvent),
	b *m1DomainBundle,
) error {
	dirBrowser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{})
	if err != nil {
		return fmt.Errorf("init directory browser: %w", err)
	}
	gitRunner := wssvc.NewGitRunner(nil)
	worktreesBaseDir := filepath.Join(dataDir, "worktrees")
	if mkErr := os.MkdirAll(worktreesBaseDir, 0o755); mkErr != nil {
		return fmt.Errorf("create worktrees dir: %w", mkErr)
	}

	globalPub := globalEventBusAdapter{bus: hub.Bus()}
	b.watcherBridge = wsrt.NewWatcherBridge(wsrt.WatcherBridgeConfig{GlobalBus: globalPub})
	b.portScanner = wsrt.NewPortScanner(wsrt.PortScanConfig{DB: pair})
	b.terminalSvc = wsrt.NewTerminalService(wsrt.TerminalServiceConfig{
		DB:              pair,
		GlobalBus:       globalPub,
		PortInvalidator: b.portScanner.Invalidate,
	})
	b.portScanner.AddPIDProvider(b.terminalSvc)

	b.dirBrowser = dirBrowser
	b.workspaceSvc = wssvc.NewService(wssvc.ServiceConfig{
		DB:               pair,
		Browser:          dirBrowser,
		GitRunner:        gitRunner,
		WorktreesBaseDir: worktreesBaseDir,
		OnChangeEvent:    onChange,
		OnWorktreeSleep: func(sleepCtx context.Context, worktreeID string) error {
			b.terminalSvc.SleepWorktree(sleepCtx, worktreeID)
			b.watcherBridge.UnwatchWorktree(worktreeID)
			b.portScanner.Invalidate(worktreeID)
			return nil
		},
	})
	b.prSvc = wssvc.NewPrService(wssvc.PrServiceConfig{Workspace: b.workspaceSvc})
	b.codeComments = wsrt.NewCodeCommentService(wsrt.CodeCommentServiceConfig{
		DB:            pair,
		OnChangeEvent: onChange,
		GlobalBus:     globalPub,
	})
	b.fileSvc = wsrt.NewFileService(pair, wsrt.FileServiceConfig{})
	b.searchSvc = wsrt.NewSearchService(pair, wsrt.SearchServiceConfig{})
	b.internalWorktree = wsrt.NewInternalWorktreeService(pair, b.workspaceSvc)
	b.workbenchSvc = wsrt.NewWorkbenchService(wsrt.WorkbenchServiceConfig{
		DB:        pair,
		ElloHome:  dataDir,
		Terminals: b.terminalSvc,
		Leases:    proc.NewLeaseManager(),
		Redactor:  redactor.Redactor(),
	})
	return nil
}

func initBotAndSessionAndHarness(
	ctx context.Context,
	opts RuntimeOptions,
	dataDir string,
	pair *dal.DBPair,
	redactor *adapters.SecretRedactorAdapter,
	b *m1DomainBundle,
) error {
	if err := initBotServices(dataDir, pair, b); err != nil {
		return err
	}
	b.permissionEng = permission.NewEngine(nil, nil)
	b.harnessRegistry = harnesssvc.NewRegistry(harnesssvc.RegistryOptions{})
	runnerBridge := &harnesssvc.SessionRunnerBridge{
		Registry: b.harnessRegistry,
		Approval: &harnesssvc.PermissionApprovalBridge{Engine: b.permissionEng},
		Redactor: redactor.Redactor(),
		EnvBuilder: func(runCtx context.Context, req sessionsvc.RunExecRequest) (map[string]string, map[string]struct{}, func()) {
			return mintRunSubprocessEnv(runCtx, pair, b.runTokens, b.internalURL, req)
		},
	}

	journalStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(dataDir, "sessions")})
	if err != nil {
		return fmt.Errorf("init session journal store: %w", err)
	}
	sessBus := sessionsvc.NewEventBus(sessionsvc.BusOptions{
		HeartbeatInterval: opts.Config.Server.SSEHeartbeatInterval(),
		Redactor:          redactor.Redactor(),
	})
	b.workbenchSvc = wsrt.NewWorkbenchService(wsrt.WorkbenchServiceConfig{
		DB:               pair,
		ElloHome:         dataDir,
		Terminals:        b.terminalSvc,
		Leases:           b.workbenchSvc.LeaseManager(),
		SessionPublisher: &adapters.SessionEventBusBridge{Bus: sessBus},
		Redactor:         redactor.Redactor(),
	})

	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:               pair,
		JournalStore:     journalStore,
		Runner:           runnerBridge,
		Bus:              sessBus,
		Gate:             sessionsvc.NewConcurrencyGate(nil, nil),
		GitCheckpoint:    &adapters.GitCheckpointAdapter{DB: pair, Workspace: b.workspaceSvc},
		ElloHome:         dataDir,
		AgyQuotaProvider: makeAgyQuotaProvider(ctx, b.harnessRegistry),
	})
	if err != nil {
		return fmt.Errorf("init session service: %w", err)
	}
	b.sessionSvc = sessSvc
	b.sessionHandler = sessionhandler.NewHandler(sessSvc)

	report, err := sessSvc.Scheduler().RecoverOnStartup(ctx)
	if err != nil {
		return fmt.Errorf("recover interrupted runs on startup: %w", err)
	}
	b.recoveryReport = report
	return nil
}

func makeAgyQuotaProvider(parentCtx context.Context, reg *harnesssvc.Registry) func() *sessionsvc.QuotaSnapshotForUsage {
	baseCtx := context.WithoutCancel(parentCtx)
	return func() *sessionsvc.QuotaSnapshotForUsage {
		if reg == nil {
			return nil
		}
		return reg.QuotaForUsage(baseCtx)
	}
}

func initBotServices(dataDir string, pair *dal.DBPair, b *m1DomainBundle) error {
	botsRoot := filepath.Join(dataDir, "bots")
	if err := os.MkdirAll(botsRoot, 0o755); err != nil {
		return fmt.Errorf("create bots home dir: %w", err)
	}
	attachRoot := filepath.Join(dataDir, "attachments")
	if err := os.MkdirAll(attachRoot, 0o755); err != nil {
		return fmt.Errorf("create attachments dir: %w", err)
	}
	memSvc, err := botsvc.NewMemoryService(pair, botsRoot, nil)
	if err != nil {
		return fmt.Errorf("init memory service: %w", err)
	}
	botSvc, err := botsvc.NewService(pair, botsRoot, memSvc, nil)
	if err != nil {
		return fmt.Errorf("init bot service: %w", err)
	}
	folderSvc, err := botsvc.NewFolderService(pair)
	if err != nil {
		return fmt.Errorf("init folder service: %w", err)
	}
	itemSvc, err := botsvc.NewWorkItemService(pair, attachRoot, nil)
	if err != nil {
		return fmt.Errorf("init work item service: %w", err)
	}
	inboxSvc, err := botsvc.NewInboxService(pair, nil)
	if err != nil {
		return fmt.Errorf("init inbox service: %w", err)
	}
	b.memorySvc = memSvc
	b.botSvc = botSvc
	b.folderSvc = folderSvc
	b.workItemSvc = itemSvc
	b.inboxSvc = inboxSvc
	b.askWaiters = botsvc.NewAskWaiterRegistry()
	return nil
}

func mintRunSubprocessEnv(
	ctx context.Context,
	pair *dal.DBPair,
	tokens *adapters.RunTokenStore,
	internalURL string,
	req sessionsvc.RunExecRequest,
) (map[string]string, map[string]struct{}, func()) {
	if tokens == nil || req.RunID == "" || req.SessionID == "" || req.BotID == "" {
		return nil, nil, nil
	}
	scope := botsvc.InternalCallerScope{
		RunID:     req.RunID,
		SessionID: req.SessionID,
		BotID:     req.BotID,
	}
	if pair != nil {
		if sRow, err := pair.ReaderQuery.Session.WithContext(ctx).
			Where(pair.ReaderQuery.Session.ID.Eq(req.SessionID)).First(); err == nil && sRow != nil {
			scope.ProjectID = sRow.ProjectID
		}
	}
	tok, err := tokens.Issue(scope, adapters.DefaultRunTokenTTL)
	if err != nil {
		return nil, nil, nil
	}
	env := map[string]string{
		"ELLO_RUN_TOKEN":    tok,
		"ELLO_RUN_ID":       req.RunID,
		"ELLO_SESSION_ID":   req.SessionID,
		"ELLO_BOT_ID":       req.BotID,
		"ELLO_INTERNAL_URL": internalURL,
	}
	if scope.ProjectID != nil && *scope.ProjectID != "" {
		env["ELLO_PROJECT_ID"] = *scope.ProjectID
	}
	// Explicitly allowlist ELLO_RUN_TOKEN through FilterSubprocessEnv while
	// keeping all host master credentials (NeverOverrideEnvNames) hard-blocked.
	extraPass := map[string]struct{}{
		"ELLO_RUN_TOKEN": {},
	}
	cleanup := func() {
		tokens.Revoke(tok)
	}
	return env, extraPass, cleanup
}

func registerPublicM1Routes(
	h *server.Hertz,
	b *m1DomainBundle,
	deviceSvc *authsvc.DeviceAuthService,
	drain *DrainState,
	idemStore mw.IdempotencyStore,
	hub *realtime.Hub,
) {
	wsHandler := workspacehandler.NewHandler(b.dirBrowser, b.workspaceSvc, b.prSvc)
	workspacehandler.ConfigureDefault(wsHandler)
	workspacerouter.ConfigureMiddleware(workspacerouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})
	workspacerouter.Register(h)

	wsrtHandler := wsrthandler.NewHandler(
		b.codeComments,
		b.fileSvc,
		b.searchSvc,
		b.terminalSvc,
		b.portScanner,
		b.workbenchSvc,
	)
	wsrthandler.ConfigureDefault(wsrtHandler)
	wsrtrouter.ConfigureMiddleware(wsrtrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})
	wsrtrouter.Register(h)

	botHandler := bothandler.NewHandler(b.botSvc, b.folderSvc, b.memorySvc, b.workItemSvc, b.inboxSvc, b.askWaiters)
	bothandler.ConfigureDefault(botHandler)
	botrouter.ConfigureMiddleware(botrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})
	botrouter.Register(h)

	sessionhandler.ConfigureDefault(b.sessionHandler)
	sessionrouter.ConfigureMiddleware(sessionrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})
	sessionrouter.Register(h)

	hHandler := harnesshandler.NewHandler(b.harnessRegistry)
	harnesshandler.ConfigureDefault(hHandler)
	harnessrouter.ConfigureMiddleware(harnessrouter.MiddlewareConfig{
		Verifier:    deviceSvc,
		DrainCheck:  drain,
		Idempotency: idemStore,
	})
	harnessrouter.Register(h)

	b.ptyWSGateway = realtime.NewPTYWSGateway(realtime.PTYWSGatewayConfig{
		Hub: hub,
		LookupSession: func(terminalID string) (realtime.PTYSessionHandle, error) {
			return b.terminalSvc.GetManagedTerminal(terminalID)
		},
		Authenticator: makePTYWSAuthenticator(deviceSvc),
	})
	h.GET("/v1/terminals/:tid/ws", b.ptyWSGateway.HertzHandler())
}

func makePTYWSAuthenticator(deviceSvc *authsvc.DeviceAuthService) realtime.PTYWSAuthenticator {
	return func(r *http.Request) realtime.PTYWSAuthResult {
		principal, err := authenticateWSRequest(r, deviceSvc, "terminal")
		if err != nil {
			if errors.Is(err, errno.Forbidden) {
				return realtime.PTYWSAuthResult{CloseCode: wsCloseForbidden, Reason: "Forbidden"}
			}
			return realtime.PTYWSAuthResult{CloseCode: constants.WSCloseDeviceRevoked, Reason: "Unauthorized"}
		}
		if principal == nil {
			return realtime.PTYWSAuthResult{CloseCode: constants.WSCloseDeviceRevoked, Reason: "Unauthorized"}
		}
		if !principal.CanManageControlPlane() {
			return realtime.PTYWSAuthResult{CloseCode: wsCloseForbidden, Reason: "Forbidden"}
		}
		return realtime.PTYWSAuthResult{
			DeviceID:  principal.DeviceID,
			Role:      string(principal.Role),
			CloseCode: constants.WSCloseNormal,
		}
	}
}

func initInternalBridgeListener(rawAddr string, b *m1DomainBundle) error {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if strings.TrimSpace(sockPath) == "" {
			return errors.New("internal unix socket path must not be empty")
		}
		if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
			return fmt.Errorf("create internal bridge unix socket dir: %w", err)
		}
		_ = os.Remove(sockPath)
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			return fmt.Errorf("listen internal bridge unix %q: %w", sockPath, err)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(sockPath, 0o600)
		}
		b.internalListener = ln
		b.internalUnixPath = sockPath
		b.internalAddr = sockPath
		b.internalURL = "unix://" + sockPath
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid internal bridge address %q: %w", addr, err)
	}
	if !isLoopbackBindHost(host) {
		return fmt.Errorf("refusing non-loopback internal bridge listen host %q", host)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen internal bridge %q: %w", addr, err)
	}
	b.internalListener = ln
	b.internalAddr = ln.Addr().String()
	b.internalURL = "http://" + b.internalAddr
	return nil
}

func isLoopbackBindHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func buildInternalBridgeServer(
	opts RuntimeOptions,
	b *m1DomainBundle,
	redactor *adapters.SecretRedactorAdapter,
	idemStore mw.IdempotencyStore,
	errWriter io.Writer,
) *server.Hertz {
	bh := bridgehandler.NewHandler(
		b.botSvc,
		b.memorySvc,
		b.workItemSvc,
		b.inboxSvc,
		b.askWaiters,
		bridgehandler.WithRedactor(redactor),
		bridgehandler.WithWorkbench(b.workbenchSvc),
		bridgehandler.WithWorktree(b.internalWorktree),
	)
	bridgehandler.ConfigureDefault(bh)
	agentbridgerouter.ConfigureMiddleware(agentbridgerouter.MiddlewareConfig{
		RunTokens:   b.runTokens,
		Idempotency: idemStore,
	})

	maxBody := opts.Config.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = mw.DefaultMaxBodyBytes
	}
	loopbackOnly := adapters.NewNetGuardPeerClassifier(adapters.PeerClassifierConfig{
		Policy: netguard.SourcePolicy{
			AllowPublic:  false,
			RefusePublic: true,
		},
	})

	ih := server.New(
		server.WithListener(b.internalListener),
		server.WithTransport(standard.NewTransporter),
		server.WithExitWaitTime(2*time.Second),
	)
	ih.Use(
		mw.RecoveryWithHook(func(_ context.Context, _ *app.RequestContext, r any, stack []byte) {
			msg := redactor.RedactText(fmt.Sprintf("internal bridge panic recovered: %v\n%s\n", r, string(stack)))
			_, _ = io.WriteString(errWriter, msg)
		}),
		mw.RequestID(),
		mw.NetworkBoundary(loopbackOnly),
		mw.BodyLimit(mw.BodyLimitConfig{DefaultMaxBytes: maxBody}),
	)
	agentbridgerouter.Register(ih)
	return ih
}

func (b *m1DomainBundle) closeRealtime(ctx context.Context) {
	if b == nil {
		return
	}
	if b.sessionHandler != nil {
		b.sessionHandler.CancelAllStreams(ctx)
	}
	if b.sessionSvc != nil && b.sessionSvc.Bus() != nil {
		b.sessionSvc.Bus().Close()
	}
	if b.ptyWSGateway != nil {
		_ = b.ptyWSGateway.Shutdown(ctx)
	}
}

func (b *m1DomainBundle) closeAll(ctx context.Context) {
	if b == nil {
		return
	}
	b.closeRealtime(ctx)
	if b.workbenchSvc != nil && b.workbenchSvc.LeaseManager() != nil {
		_ = b.workbenchSvc.LeaseManager().ReclaimAll(ctx, "server_shutdown")
	}
	if b.terminalSvc != nil {
		_ = b.terminalSvc.Close()
	}
	if b.watcherBridge != nil {
		_ = b.watcherBridge.Close()
	}
	if b.harnessRegistry != nil {
		_ = b.harnessRegistry.Close()
	}
	if b.runTokens != nil {
		b.runTokens.Clear()
	}
	if b.internalUnixPath != "" {
		_ = os.Remove(b.internalUnixPath)
	}
}
