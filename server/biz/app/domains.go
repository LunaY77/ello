package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	hcore "github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/harness/skills"
	hbhub "github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/utilityllm"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/biz/service/workspace/prs"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/biz/service/workspacert/files"
	"github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type domainBundle struct {
	workspaceSvc     *wssvc.Service
	dirBrowser       *wssvc.DirectoryBrowser
	prSvc            *prs.Service
	codeComments     *files.CodeCommentService
	fileSvc          *files.FileService
	searchSvc        *files.SearchService
	terminalSvc      *terminal.Service
	portScanner      *ports.Scanner
	workbenchSvc     *workbench.Service
	internalWorktree *wsrt.InternalWorktreeService
	botSvc           *botsvc.Service
	folderSvc        *botsvc.FolderService
	memorySvc        *memory.Service
	workItemSvc      *workitem.Service
	inboxSvc         *inbox.Service
	askWaiters       *inbox.AskWaiterRegistry
	permissionEng    *permission.Engine
	skillSvc         *skills.SkillService
	observabilitySvc *harnesssvc.ObservabilityService
	harnessRegistry  *harnesssvc.Registry
	sessionSvc       *sessionsvc.Service
	activityPub      *sessjournal.SessionActivityPublisher
	sessionHandler   *sessionhandler.Handler
	hostBridge       *hbhub.Bridge
	swarmSvc         *swarm.Service
	mailboxSvc       *mailbox.Service
	eventWaitSvc     *eventwait.Service
	automationEngine *automation.Engine
	connectorMgr     *core.Manager
	connectorOutbox  *core.Outbox
	githubSvc        *github.Service
	localGHPoller    *github.WatchPoller
	inboundBridge    *connectorInboundAutomationBridge
	slotCoord        *runSlotCoordinator
	ptyWSGateway     *realtime.PTYWSGateway
	runTokens        *RunTokenStore
	reclaimWG        sync.WaitGroup
	dataDir          string
	publicURLMu      sync.RWMutex
	publicURL        string
	recoveryReport   scheduler.StartupRecoveryReport
}

// isAgentProjectVisible checks three-tier project visibility for scoped
// RoleAgentRun requests; shared by both bot handlers and workbench file scope
// validation so the visibility wiring lives in one place.
func (b *domainBundle) isAgentProjectVisible(ctx context.Context, botID, boundProjectID, targetProjectID string) (bool, error) {
	if b == nil || b.internalWorktree == nil {
		return false, nil
	}
	return b.internalWorktree.IsProjectVisible(ctx, wsrt.InternalWorktreeScope{
		BotID:     strings.TrimSpace(botID),
		ProjectID: strings.TrimSpace(boundProjectID),
	}, targetProjectID)
}

func (b *domainBundle) setPublicURL(raw string) {
	if b == nil {
		return
	}
	normalized := normalizeLoopbackPublicURL(raw)
	b.publicURLMu.Lock()
	b.publicURL = normalized
	b.publicURLMu.Unlock()
}

func (b *domainBundle) getPublicURL() string {
	if b == nil {
		return ""
	}
	b.publicURLMu.RLock()
	u := b.publicURL
	b.publicURLMu.RUnlock()
	return u
}

func assembleDomains(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
) (*domainBundle, error) {
	b := &domainBundle{dataDir: strings.TrimSpace(dataDir)}
	b.runTokens = NewRunTokenStore(WithRunTokenSecretRegistrar(redactor.RegisterSecret))

	if err := initWorkspaceAndRuntime(dataDir, pair, hub, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	if err := initBotAndSessionAndHarness(ctx, opts, dataDir, pair, hub, redactor, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	if err := initExtendedDomains(ctx, opts, dataDir, pair, hub, drain, redactor, b); err != nil {
		b.closeAll(context.WithoutCancel(ctx))
		return nil, err
	}
	if b.swarmSvc != nil {
		if _, err := b.swarmSvc.RecoverOrphanRunningTasks(ctx); err != nil {
			b.closeAll(context.WithoutCancel(ctx))
			return nil, fmt.Errorf("recover orphan running swarm tasks on startup: %w", err)
		}
	}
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
	b.portScanner = ports.NewScanner(ports.Config{DB: pair})
	b.terminalSvc = terminal.NewService(terminal.ServiceConfig{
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
		GitRunner:        git.NewRunner(nil),
		WorktreesBaseDir: worktreesBaseDir,
		OnWorktreeSleep: func(sleepCtx context.Context, worktreeID string) error {
			b.terminalSvc.SleepWorktree(sleepCtx, worktreeID)
			b.portScanner.Invalidate(worktreeID)
			return nil
		},
	})
	b.prSvc = prs.NewService(prs.Config{Workspace: b.workspaceSvc})
	// CodeCommentService writes change_events atomically inside WriteTx so
	// DBPair's single post-commit hook broadcasts every mutation with exact seq.
	b.codeComments = files.NewCodeCommentService(files.CodeCommentServiceConfig{
		DB: pair,
	})
	b.fileSvc = files.NewFileService(pair, files.FileServiceConfig{ElloHome: dataDir})
	b.searchSvc = files.NewSearchService(pair, files.SearchServiceConfig{ElloHome: dataDir})
	b.internalWorktree = wsrt.NewInternalWorktreeService(pair, b.workspaceSvc)
	b.internalWorktree.SetPortCacheReader(b.portScanner.CachedPorts)
	return nil
}

func initBotAndSessionAndHarness(
	ctx context.Context,
	opts Options,
	dataDir string,
	pair *dal.DBPair,
	hub *realtime.Hub,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) error {
	if err := initBotServices(ctx, dataDir, pair, redactor, b); err != nil {
		return err
	}
	journalStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(dataDir, "sessions")})
	if err != nil {
		return fmt.Errorf("init session journal store: %w", err)
	}
	journalCoord := sessjournal.NewCoordinator(pair, journalStore)
	b.permissionEng = permission.NewEngine(nil, nil)
	b.skillSvc = skills.NewSkillService(skills.SkillServiceOptions{DataDir: dataDir})
	b.observabilitySvc = buildObservabilityService(dataDir, pair, redactor)
	nativeAdapter := buildNativeAdapter(dataDir, pair, journalStore, journalCoord, redactor, b)
	b.harnessRegistry = harnesssvc.NewRegistry(harnesssvc.RegistryOptions{
		Claude: claude.NewAdapter(claude.Options{
			JournalCoordinator: journalCoord,
			Redactor:           redactor.Redactor(),
		}),
		Codex: codex.NewAdapter(codex.Options{
			JournalCoordinator: journalCoord,
			Redactor:           redactor.Redactor(),
		}),
		AGY: agy.NewAdapter(agy.Options{
			SessionEnvDir:      filepath.Join(dataDir, "run", "acp-sessions"),
			JournalCoordinator: journalCoord,
			Redactor:           redactor.Redactor(),
		}),
		Native: nativeAdapter,
	})
	runnerBridge := &harnesssvc.SessionRunnerBridge{
		Registry: b.harnessRegistry,
		Approval: buildPermissionApprovalBridge(dataDir, b),
		Redactor: redactor.Redactor(),
		EnvBuilder: func(runCtx context.Context, req scheduler.RunExecRequest) (map[string]string, map[string]struct{}, func()) {
			return MintRunSubprocessEnv(runCtx, pair, b.runTokens, b.getPublicURL(), req)
		},
	}

	sessBus := sse.NewEventBus(sse.BusOptions{
		HeartbeatInterval: opts.Config.Server.SSEHeartbeatInterval(),
		Redactor:          redactor.Redactor(),
	})
	var (
		globalPub  workbench.GlobalEventPublisher
		guiCounter workbench.GUISubscriberCounter
	)
	if hub != nil && hub.Bus() != nil {
		adapter := globalEventBusAdapter{bus: hub.Bus()}
		globalPub = adapter
		guiCounter = adapter
	}
	b.workbenchSvc = workbench.NewService(workbench.ServiceConfig{
		DB:               pair,
		ElloHome:         dataDir,
		Terminals:        b.terminalSvc,
		Leases:           proc.NewLeaseManager(),
		SessionPublisher: &SessionEventBusBridge{Bus: sessBus},
		GlobalPublisher:  globalPub,
		GUICounter:       guiCounter,
		WorkItemChecker: func(checkCtx context.Context, botID, sessionID, swarmID, itemID string) error {
			if b.workItemSvc == nil {
				return nil
			}
			var swarmPtr *string
			if trimmed := strings.TrimSpace(swarmID); trimmed != "" {
				swarmPtr = &trimmed
			}
			_, err := b.workItemSvc.InternalGetItem(checkCtx, workitem.InternalCallerScope{
				BotID:     strings.TrimSpace(botID),
				SessionID: strings.TrimSpace(sessionID),
				SwarmID:   swarmPtr,
			}, itemID)
			return err
		},
		ProjectVisible: b.isAgentProjectVisible,
		Redactor:       redactor.Redactor(),
	})

	var globalActivity scheduler.GlobalRunActivityPublisher
	if hub != nil && hub.Bus() != nil {
		globalActivity = globalEventBusAdapter{bus: hub.Bus()}
	}
	utilitySvc := utilityllm.NewService(utilityllm.Options{
		ElloHome:        dataDir,
		Redactor:        redactor.Redactor(),
		SecretRegistrar: redactor.RegisterSecret,
	})
	baseCtx := context.WithoutCancel(ctx)
	sessSvc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:             pair,
		JournalStore:   journalStore,
		Journal:        journalCoord,
		Runner:         runnerBridge,
		Bus:            sessBus,
		Gate:           scheduler.NewConcurrencyGate(nil, nil),
		GitCheckpoint:  &GitCheckpointAdapter{DB: pair, Workspace: b.workspaceSvc},
		Redactor:       redactor.Redactor(),
		GlobalActivity: globalActivity,
		ElloHome:       dataDir,
		UtilityLLM:     utilitySvc,
		AgyQuotaProvider: func() *sessionsvc.QuotaSnapshotForUsage {
			if b.harnessRegistry == nil {
				return nil
			}
			return b.harnessRegistry.QuotaForUsage(baseCtx)
		},
		BotOfferCreator: &botOfferCreatorAdapter{bundle: b, db: pair},
		ModelNormalizer: func(normCtx context.Context, harnessID, modelName, effort string, effortExplicit bool) (sessionsvc.NormalizedModelSelection, error) {
			if b.harnessRegistry == nil {
				return sessionsvc.NormalizedModelSelection{Model: modelName, Effort: effort}, nil
			}
			res, err := b.harnessRegistry.NormalizeAndValidateModel(normCtx, harnessID, modelName, effort, effortExplicit)
			if err != nil {
				return sessionsvc.NormalizedModelSelection{}, err
			}
			return sessionsvc.NormalizedModelSelection{
				Model:  res.Model,
				Effort: res.Effort,
				Folded: res.Folded,
			}, nil
		},
		OnSessionTerminated: func(sessionID string) {
			if b.harnessRegistry != nil {
				b.harnessRegistry.RevokeSession(sessionID, true)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("init session service: %w", err)
	}
	wireSessionPromptAssembler(sessSvc, dataDir, redactor)
	if b.memorySvc != nil && sessSvc.Scheduler() != nil {
		b.memorySvc.SetOnMemoryMutation(sessSvc.Scheduler().RecordMemoryMutation)
	}
	b.sessionSvc = sessSvc
	if b.inboxSvc != nil {
		b.inboxSvc.SetNoticeEmitter(sessSvc.EmitSystemNotice)
	}
	actPub := sessjournal.NewActivityPublisher(b.sessionSvc.Journal(), b.sessionSvc.Bus())
	b.activityPub = actPub
	b.workItemSvc.SetActivityPublisher(actPub)
	b.botSvc.SetRunCanceller(sessSvc.CancelSessionRun)
	b.botSvc.SetModelNormalizer(func(normCtx context.Context, harnessID, modelName, effort string, effortExplicit bool) (botsvc.NormalizedModelSelection, error) {
		if b.harnessRegistry == nil {
			return botsvc.NormalizedModelSelection{Model: modelName, Effort: effort}, nil
		}
		res, err := b.harnessRegistry.NormalizeAndValidateModel(normCtx, harnessID, modelName, effort, effortExplicit)
		if err != nil {
			return botsvc.NormalizedModelSelection{}, err
		}
		return botsvc.NormalizedModelSelection{
			Model:  res.Model,
			Effort: res.Effort,
			Folded: res.Folded,
		}, nil
	})
	b.botSvc.SetSessionInvalidator(func(botID string) {
		if b.harnessRegistry != nil {
			b.harnessRegistry.RevokeBot(botID, true)
		}
	})
	b.slotCoord = newRunSlotCoordinator(pair, sessSvc)
	b.workItemSvc.SetCommentWakePort(&workItemCommentWakeAdapter{sessions: sessSvc})
	sessSvc.Scheduler().SetOnWorkItemWakePersisted(b.workItemSvc.AttachCommentSourceFromWake)
	b.sessionHandler = sessionhandler.NewHandler(sessSvc)

	report, err := sessSvc.Scheduler().RecoverOnStartup(ctx)
	if err != nil {
		return fmt.Errorf("recover interrupted runs on startup: %w", err)
	}
	sessSvc.Scheduler().StartWakeDelayMonitor(baseCtx)
	b.recoveryReport = report
	return nil
}

func initBotServices(ctx context.Context, dataDir string, pair *dal.DBPair, redactor *SecretRedactorAdapter, b *domainBundle) error {
	botsRoot := filepath.Join(dataDir, "bots")
	if err := os.MkdirAll(botsRoot, 0o755); err != nil {
		return fmt.Errorf("create bots home dir: %w", err)
	}
	reconcileNestedBotStorage(ctx, dataDir, nil)
	attachRoot := filepath.Join(dataDir, "attachments")
	if err := os.MkdirAll(attachRoot, 0o755); err != nil {
		return fmt.Errorf("create attachments dir: %w", err)
	}
	inboxSvc, err := inbox.NewService(pair, nil)
	if err != nil {
		return fmt.Errorf("init inbox service: %w", err)
	}
	memOpts := []memory.Option{
		memory.WithCandidatePublisher(botsvc.NewInboxCandidatePublisher(inboxSvc)),
	}
	if redactor != nil {
		memOpts = append(memOpts, memory.WithSecretRedactor(redactor.Redactor()))
	}
	memSvc, err := memory.NewService(pair, dataDir, nil, memOpts...)
	if err != nil {
		return fmt.Errorf("init memory service: %w", err)
	}
	botSvc, err := botsvc.NewService(pair, dataDir, memSvc, nil)
	if err != nil {
		return fmt.Errorf("init bot service: %w", err)
	}
	backfillBotHomeGuidance(ctx, pair, botSvc, nil)
	folderSvc, err := botsvc.NewFolderService(pair)
	if err != nil {
		return fmt.Errorf("init folder service: %w", err)
	}
	itemSvc, err := workitem.NewService(pair, attachRoot, nil,
		workitem.WithTerminalHook(botsvc.NewWorkItemJournalHook(memSvc)),
	)
	if err != nil {
		return fmt.Errorf("init work item service: %w", err)
	}
	b.memorySvc = memSvc
	b.botSvc = botSvc
	b.folderSvc = folderSvc
	b.workItemSvc = itemSvc
	b.inboxSvc = inboxSvc
	b.askWaiters = inbox.NewAskWaiterRegistry()
	b.botSvc.SetAskWaiters(b.askWaiters)
	b.workItemSvc.SetAskWaiters(b.askWaiters)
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
	journalCoord *sessjournal.Coordinator,
	redactor *SecretRedactorAdapter,
	b *domainBundle,
) *native.Adapter {
	return native.NewAdapter(native.Options{
		ElloHome:           dataDir,
		DB:                 pair,
		Journal:            journalStore,
		JournalCoordinator: journalCoord,
		Skills:             b.skillSvc,
		Domain: native.DomainServices{
			Memory:     b.memorySvc,
			WorkItems:  b.workItemSvc,
			Inbox:      b.inboxSvc,
			AskWaiters: b.askWaiters,
		},
		Redactor:        redactor.Redactor(),
		SecretRegistrar: redactor.RegisterSecret,
	})
}

// buildPermissionApprovalBridge constructs the daemon-wide approval bridge
// shared across Claude, Codex, AGY, and Native harnesses. AllowFullAccess is
// enabled so Bots explicitly configured in full_access mode execute L0-L2 tools
// without interactive Inbox prompts while non-bypassable L3 guardrails
// (including ElloHome SQLite protection) remain strictly enforced.
func buildPermissionApprovalBridge(dataDir string, b *domainBundle) *hcore.PermissionApprovalBridge {
	return &hcore.PermissionApprovalBridge{
		Engine: b.permissionEng,
		Policy: permission.Policy{
			ElloHome:        dataDir,
			AllowFullAccess: true,
		},
		InteractiveApprover: native.NewInboxInteractiveApprover(b.inboxSvc, b.askWaiters),
	}
}
