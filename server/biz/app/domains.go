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
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/proc"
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

func assembleDomains(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *adapters.SecretRedactorAdapter,
	onChange func(*model.ChangeEvent),
	idemStore mw.IdempotencyStore,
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
	b.runTokens = adapters.NewRunTokenStore(adapters.WithRunTokenSecretRegistrar(redactor.RegisterSecret))

	if err := initWorkspaceAndRuntime(dataDir, pair, hub, redactor, onChange, b); err != nil {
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

func initWorkspaceAndRuntime(
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *adapters.SecretRedactorAdapter,
	onChange func(*model.ChangeEvent),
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
	b.workspaceSvc = wssvc.NewService(wssvc.ServiceConfig{
		DB:               pair,
		Browser:          dirBrowser,
		GitRunner:        wssvc.NewGitRunner(nil),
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
		DB: pair, OnChangeEvent: onChange, GlobalBus: globalPub,
	})
	b.fileSvc = wsrt.NewFileService(pair, wsrt.FileServiceConfig{})
	b.searchSvc = wsrt.NewSearchService(pair, wsrt.SearchServiceConfig{})
	b.internalWorktree = wsrt.NewInternalWorktreeService(pair, b.workspaceSvc)
	b.workbenchSvc = wsrt.NewWorkbenchService(wsrt.WorkbenchServiceConfig{
		DB: pair, ElloHome: dataDir, Terminals: b.terminalSvc, Leases: proc.NewLeaseManager(), Redactor: redactor.Redactor(),
	})
	return nil
}

func initBotAndSessionAndHarness(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	redactor *adapters.SecretRedactorAdapter,
	b *domainBundle,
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
			return MintRunSubprocessEnv(runCtx, pair, b.runTokens, b.internalURL, req)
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

	baseCtx := context.WithoutCancel(ctx)
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:            pair,
		JournalStore:  journalStore,
		Runner:        runnerBridge,
		Bus:           sessBus,
		Gate:          sessionsvc.NewConcurrencyGate(nil, nil),
		GitCheckpoint: &adapters.GitCheckpointAdapter{DB: pair, Workspace: b.workspaceSvc},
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
