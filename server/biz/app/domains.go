package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"

	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/middleware"
	autosvc "github.com/LunaY77/ello/server/biz/service/automation"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	connsvc "github.com/LunaY77/ello/server/biz/service/connector"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	hbsvc "github.com/LunaY77/ello/server/biz/service/hostbridge"
	orchsvc "github.com/LunaY77/ello/server/biz/service/orchestrate"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type domainBundle struct {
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
	skillSvc         *harnesssvc.SkillService
	observabilitySvc *harnesssvc.ObservabilityService
	harnessRegistry  *harnesssvc.Registry
	sessionSvc       *sessionsvc.Service
	sessionHandler   *sessionhandler.Handler
	hostBridge       *hbsvc.Bridge
	swarmSvc         *orchsvc.SwarmService
	mailboxSvc       *orchsvc.MailboxService
	workflowEngine   *orchsvc.WorkflowEngine
	headlessPool     *autosvc.HeadlessBrowserPool
	browserSvc       *autosvc.BrowserService
	computerSvc      *autosvc.ComputerService
	connectorMgr     *connsvc.Manager
	connectorOutbox  *connsvc.Outbox
	githubSvc        *connsvc.GitHubService
	ptyWSGateway     *realtime.PTYWSGateway
	runTokens        *RunTokenStore
	internalHertz    *server.Hertz
	internalListener net.Listener
	internalAddr     string
	internalURL      string
	internalUnixPath string
	recoveryReport   sessionsvc.StartupRecoveryReport
}

func assembleDomains(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	idemStore middleware.IdempotencyStore,
	errWriter io.Writer,
) (*domainBundle, error) {
	b := &domainBundle{}
	ln, boundAddr, internalURL, unixPath, err := InitInternalBridgeListener(opts.InternalAddr)
	if err != nil {
		return nil, err
	}
	b.internalListener = ln
	b.internalAddr = boundAddr
	b.internalURL = internalURL
	b.internalUnixPath = unixPath
	b.runTokens = NewRunTokenStore(WithRunTokenSecretRegistrar(redactor.RegisterSecret))

	if err := initWorkspaceAndRuntime(dataDir, pair, hub, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	if err := initBotAndSessionAndHarness(ctx, opts, dataDir, pair, redactor, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	if err := initExtendedDomains(ctx, opts, dataDir, pair, hub, drain, redactor, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	b.internalHertz = buildInternalBridgeServer(opts, b, drain, redactor, idemStore, errWriter)
	return b, nil
}

func initWorkspaceAndRuntime(
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	b *domainBundle,
) error {
	dirBrowser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{})
	if err != nil {
		return fmt.Errorf("init directory browser: %w", err)
	}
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
	// Leave OnChangeEvent nil: pair.SetOnCommittedChange is the single ordered
	// outbox publisher so committed change_events are never broadcast twice.
	b.workspaceSvc = wssvc.NewService(wssvc.ServiceConfig{
		DB:               pair,
		Browser:          dirBrowser,
		GitRunner:        wssvc.NewGitRunner(nil),
		WorktreesBaseDir: worktreesBaseDir,
		OnWorktreeSleep: func(sleepCtx context.Context, worktreeID string) error {
			b.terminalSvc.SleepWorktree(sleepCtx, worktreeID)
			b.watcherBridge.UnwatchWorktree(worktreeID)
			b.portScanner.Invalidate(worktreeID)
			return nil
		},
	})
	b.prSvc = wssvc.NewPrService(wssvc.PrServiceConfig{Workspace: b.workspaceSvc})
	// Leave OnChangeEvent and GlobalBus nil: all code_comment mutations write
	// change_events via WriteTxWithEvents and publish once through DBPair's
	// committed-change hook with the exact SQLite seq.
	b.codeComments = wsrt.NewCodeCommentService(wsrt.CodeCommentServiceConfig{
		DB: pair,
	})
	b.fileSvc = wsrt.NewFileService(pair, wsrt.FileServiceConfig{})
	b.searchSvc = wsrt.NewSearchService(pair, wsrt.SearchServiceConfig{})
	b.internalWorktree = wsrt.NewInternalWorktreeService(pair, b.workspaceSvc)
	return nil
}

func initBotAndSessionAndHarness(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	if err := initBotServices(dataDir, pair, b); err != nil {
		return err
	}
	journalStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(dataDir, "sessions")})
	if err != nil {
		return fmt.Errorf("init session journal store: %w", err)
	}
	journalCoord := sessionsvc.NewJournalCoordinator(pair, journalStore)
	b.permissionEng = permission.NewEngine(nil, nil)
	b.skillSvc = harnesssvc.NewSkillService(harnesssvc.SkillServiceOptions{})
	b.observabilitySvc = buildObservabilityService(dataDir, pair, redactor)
	nativeAdapter := buildNativeAdapter(dataDir, pair, journalStore, journalCoord, redactor, b)
	b.harnessRegistry = harnesssvc.NewRegistry(harnesssvc.RegistryOptions{
		Native: nativeAdapter,
	})
	runnerBridge := &harnesssvc.SessionRunnerBridge{
		Registry: b.harnessRegistry,
		Approval: &harnesssvc.PermissionApprovalBridge{
			Engine:              b.permissionEng,
			Policy:              permission.Policy{ElloHome: dataDir},
			InteractiveApprover: harnesssvc.NewInboxInteractiveApprover(b.inboxSvc, b.askWaiters),
		},
		Redactor: redactor.Redactor(),
		EnvBuilder: func(runCtx context.Context, req sessionsvc.RunExecRequest) (map[string]string, map[string]struct{}, func()) {
			return MintRunSubprocessEnv(runCtx, pair, b.runTokens, b.internalURL, req)
		},
	}

	sessBus := sessionsvc.NewEventBus(sessionsvc.BusOptions{
		HeartbeatInterval: opts.Config.Server.SSEHeartbeatInterval(),
		Redactor:          redactor.Redactor(),
	})
	b.workbenchSvc = wsrt.NewWorkbenchService(wsrt.WorkbenchServiceConfig{
		DB:               pair,
		ElloHome:         dataDir,
		Terminals:        b.terminalSvc,
		Leases:           proc.NewLeaseManager(),
		SessionPublisher: &SessionEventBusBridge{Bus: sessBus},
		Redactor:         redactor.Redactor(),
	})

	baseCtx := context.WithoutCancel(ctx)
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:            pair,
		JournalStore:  journalStore,
		Journal:       journalCoord,
		Runner:        runnerBridge,
		Bus:           sessBus,
		Gate:          sessionsvc.NewConcurrencyGate(nil, nil),
		GitCheckpoint: &GitCheckpointAdapter{DB: pair, Workspace: b.workspaceSvc},
		ElloHome:      dataDir,
		AgyQuotaProvider: func() *sessionsvc.QuotaSnapshotForUsage {
			if b.harnessRegistry == nil {
				return nil
			}
			return b.harnessRegistry.QuotaForUsage(baseCtx)
		},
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

func initBotServices(dataDir string, pair *dal.DBPair, b *domainBundle) error {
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

func buildObservabilityService(dataDir string, pair *dal.DBPair, redactor *SecretRedactorAdapter) *harnesssvc.ObservabilityService {
	var scoresClient *tracer.LangfuseScoresClient
	baseURL := os.Getenv("LANGFUSE_BASE_URL")
	pubKey := os.Getenv("LANGFUSE_PUBLIC_KEY")
	secKey := os.Getenv("LANGFUSE_SECRET_KEY")
	if baseURL != "" && pubKey != "" && secKey != "" {
		if c, err := tracer.NewLangfuseScoresClient(tracer.LangfuseScoresConfig{
			BaseURL:   baseURL,
			PublicKey: pubKey,
			SecretKey: secKey,
			Redactor:  redactor.Redactor(),
		}); err == nil {
			scoresClient = c
		}
	}
	var extraSecrets []string
	if pubKey != "" {
		extraSecrets = append(extraSecrets, pubKey)
	}
	if secKey != "" {
		extraSecrets = append(extraSecrets, secKey)
	}
	return harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{
		DB:               pair,
		DataDir:          dataDir,
		Health:           tracer.ProcessExportHealth(),
		ScoresClient:     scoresClient,
		Redactor:         redactor.Redactor(),
		ExtraSecretTerms: extraSecrets,
	})
}

func buildNativeAdapter(
	dataDir string,
	pair *dal.DBPair,
	journalStore *journal.Store,
	journalCoord *sessionsvc.JournalCoordinator,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) *harnesssvc.NativeAdapter {
	return harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
		ElloHome:           dataDir,
		DB:                 pair,
		Journal:            journalStore,
		JournalCoordinator: journalCoord,
		Skills:             b.skillSvc,
		Domain: harnesssvc.NativeDomainServices{
			Memory:     b.memorySvc,
			WorkItems:  b.workItemSvc,
			Inbox:      b.inboxSvc,
			AskWaiters: b.askWaiters,
		},
		Redactor:        redactor.Redactor(),
		SecretRegistrar: redactor.RegisterSecret,
	})
}
