package harness

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent/builtin"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/mcp"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const defaultNativeMaxTurns = 40

// NativeOptions configures the in-process NativeAdapter backed by pkg/agent.
type NativeOptions struct {
	Resolver                provider.Resolver
	Catalog                 *NativeModelCatalog
	ElloHome                string
	GatewayHTTPClient       *http.Client
	DisableGatewayDiscovery bool
	DB                      *dal.DBPair
	Journal                 *journal.Store
	JournalCoordinator      *session.JournalCoordinator
	Skills                  *SkillService
	Domain                  NativeDomainServices
	MCPManager              *mcp.Manager
	ExtraTools              []tool.Tool
	WebSearcher             builtin.WebSearcher
	Compaction              *compaction.Policy
	MaxTurns                int
	DefaultWorkDir          string
	Redactor                *eventbus.SecretRedactor
	Clock                   func() time.Time
	EnvLookup               func(string) string
	AllowFullAccess         bool
}

// NativeAdapter bridges Ello's Session runtime directly to the domain-agnostic
// pkg/agent ReAct loop, multi-vendor LLM providers, builtin + domain tools,
// MCP servers, compaction, skills, permission engine, and OTel tracing.
type NativeAdapter struct {
	mu                      sync.RWMutex
	resolver                provider.Resolver
	customResolver          provider.Resolver
	baseCatalog             NativeModelCatalog
	catalog                 NativeModelCatalog
	staticCatalogOnly       bool
	modelsCache             *nativeModelsFileCache
	gatewayDiscoveryClient  *http.Client
	gatewayRuntimeClient    *http.Client
	disableGatewayDiscovery bool
	lastGatewayModels       []nativeGatewayModel
	gatewayProbed           bool
	db                      *dal.DBPair
	journal                 *journal.Store
	journalCoord            *session.JournalCoordinator
	skills                  *SkillService
	domain                  NativeDomainServices
	mcpManager              *mcp.Manager
	extraTools              []tool.Tool
	webSearcher             builtin.WebSearcher
	compaction              compaction.Policy
	maxTurns                int
	defaultWorkDir          string
	redactor                *eventbus.SecretRedactor
	clock                   func() time.Time
	envLookup               func(string) string
	allowFullAccess         bool
}

// NewNativeAdapter constructs a production NativeAdapter with explicit dependency injection.
func NewNativeAdapter(opts NativeOptions) *NativeAdapter {
	envLookup := opts.EnvLookup
	if envLookup == nil {
		envLookup = os.Getenv
	}
	staticCatalogOnly := opts.Catalog != nil && strings.TrimSpace(opts.ElloHome) == ""
	var baseCatalog NativeModelCatalog
	if opts.Catalog != nil {
		baseCatalog = *opts.Catalog
	} else {
		baseCatalog = DefaultNativeModelCatalog(envLookup)
	}
	elloHome := strings.TrimSpace(opts.ElloHome)
	if elloHome == "" && !staticCatalogOnly {
		elloHome = strings.TrimSpace(envLookup("ELLO_HOME"))
	}
	var modelsCache *nativeModelsFileCache
	if !staticCatalogOnly {
		modelsCache = newNativeModelsFileCache(elloHome)
	}
	discoveryClient := buildGatewayDiscoveryClient(opts.GatewayHTTPClient)
	runtimeClient := buildGatewayRuntimeClient(opts.GatewayHTTPClient)

	compPolicy := compaction.DefaultPolicy()
	if opts.Compaction != nil {
		compPolicy = *opts.Compaction
	}
	maxTurns := opts.MaxTurns
	if maxTurns <= 0 {
		maxTurns = defaultNativeMaxTurns
	}
	jStore := opts.Journal
	jCoord := opts.JournalCoordinator
	if jCoord == nil && opts.DB != nil && jStore != nil {
		jCoord = session.NewJournalCoordinator(opts.DB, jStore)
	}
	if jStore == nil && jCoord != nil {
		jStore = jCoord.Store()
	}
	adapter := &NativeAdapter{
		customResolver:          opts.Resolver,
		baseCatalog:             baseCatalog,
		catalog:                 baseCatalog,
		staticCatalogOnly:       staticCatalogOnly,
		modelsCache:             modelsCache,
		gatewayDiscoveryClient:  discoveryClient,
		gatewayRuntimeClient:    runtimeClient,
		disableGatewayDiscovery: opts.DisableGatewayDiscovery,
		db:                      opts.DB,
		journal:                 jStore,
		journalCoord:            jCoord,
		skills:                  opts.Skills,
		domain:                  opts.Domain,
		mcpManager:              opts.MCPManager,
		extraTools:              slices.Clone(opts.ExtraTools),
		webSearcher:             opts.WebSearcher,
		compaction:              compPolicy,
		maxTurns:                maxTurns,
		defaultWorkDir:          opts.DefaultWorkDir,
		redactor:                defaultRedactor(opts.Redactor),
		clock:                   opts.Clock,
		envLookup:               envLookup,
		allowFullAccess:         opts.AllowFullAccess,
	}
	if opts.Resolver != nil {
		adapter.resolver = opts.Resolver
	} else {
		adapter.resolver = baseCatalog.BuildResolver(adapter.resolverClientOpts()...)
	}
	if !staticCatalogOnly {
		adapter.syncModelsFileOnDisk()
	}
	return adapter
}

// ID returns session.HarnessNative.
func (a *NativeAdapter) ID() session.HarnessID {
	return session.HarnessNative
}

// Capabilities declares Ello Native harness runtime features.
func (a *NativeAdapter) Capabilities() Capabilities {
	return Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             true,
		MidRunModelSwitch:     true,
		NativeForkAtHead:      true,
		NativeForkAnyNode:     true,
		NativeRewindAnyNode:   true,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: true,
		PromptSuggestions:     false,
		SupportsSmartAuto:     true,
	}
}

// Probe returns local in-process health, hot-reloaded `$ELLO_HOME/models.json`
// and OpenAI-compatible gateway `/v1/models` capability schemas, slash commands,
// and discovered skill roots without leaking any API keys.
func (a *NativeAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	a.mu.RLock()
	staticOnly := a.staticCatalogOnly
	baseCatalog := a.baseCatalog
	skills := a.skills
	clock := a.clock
	envLookup := a.envLookup
	a.mu.RUnlock()

	var auth bool
	var models []ModelCapabilitySchema
	if staticOnly {
		auth = baseCatalog.HasAnyAuthenticated(envLookup)
		models = baseCatalog.DiscoverSchemas(envLookup)
	} else {
		res := a.refreshDynamicDiscovery(ctx)
		auth = res.authenticated
		models = res.schemas
	}

	cliVer := "in-process"
	skillRoots := []string{}
	if skills != nil {
		skillRoots = skills.RootPaths()
	}
	return ProbeResult{
		HarnessID:        session.HarnessNative,
		Installed:        true,
		Healthy:          true,
		Authenticated:    &auth,
		AuthMode:         AuthModeAPIKey,
		CLIVersion:       &cliVer,
		Capabilities:     a.Capabilities(),
		Models:           models,
		ProviderCommands: slices.Clone(defaultNativeProviderCommands),
		SkillRoots:       skillRoots,
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         nowISO(clock),
	}, nil
}

// ProbeFresh forces a fresh discovery pass of `$ELLO_HOME/models.json` and
// configured OpenAI-compatible gateways.
func (a *NativeAdapter) ProbeFresh(ctx context.Context) (ProbeResult, error) {
	return a.Probe(ctx)
}

// Start validates execution boundaries and model availability, then launches an
// asynchronous in-process ReAct execution handle via gopool.CtxGo.
func (a *NativeAdapter) Start(ctx context.Context, req RunRequest) (RunHandle, error) {
	if req.PermissionMode == permission.ModeFullAccess && !req.Boundary.AllowFullAccess && !a.allowFullAccess {
		return nil, errno.Forbidden.WithMessage("full_access permission mode is disabled for this native execution boundary.")
	}
	if a.customResolver == nil && !a.staticCatalogOnly {
		a.syncModelsFileOnDisk()
	}

	a.mu.RLock()
	resolver := a.resolver
	gatewayProbed := a.gatewayProbed
	a.mu.RUnlock()

	effectiveModel, resolved, err := resolveModelWithFallback(ctx, resolver, req.Model, req.FallbackModel)
	if err != nil && a.customResolver == nil && !a.staticCatalogOnly && !a.disableGatewayDiscovery && !gatewayProbed {
		a.refreshDynamicDiscovery(ctx)
		a.mu.RLock()
		resolver = a.resolver
		a.mu.RUnlock()
		effectiveModel, resolved, err = resolveModelWithFallback(ctx, resolver, req.Model, req.FallbackModel)
	}
	if err != nil {
		safeMsg := a.redactor.RedactText(fmt.Sprintf("Native model %q is unavailable: %v", effectiveModel, err))
		return nil, errno.ModelUnavailable.WithMessage(safeMsg)
	}
	return a.launchHandle(ctx, req, effectiveModel, resolved)
}

func (a *NativeAdapter) resolverClientOpts() []provider.ClientOption {
	if a.gatewayRuntimeClient == nil {
		return nil
	}
	return []provider.ClientOption{provider.WithHTTPClient(a.gatewayRuntimeClient)}
}

func (a *NativeAdapter) syncModelsFileOnDisk() {
	if a.modelsCache == nil {
		return
	}
	mf, changed := a.modelsCache.load()
	if !changed {
		return
	}
	activeTargets := collectGatewayTargets(mf, a.envLookup)
	activeBaseSet := make(map[string]struct{}, len(activeTargets))
	for _, t := range activeTargets {
		activeBaseSet[t.baseURL] = struct{}{}
	}
	a.mu.Lock()
	filteredGW := make([]nativeGatewayModel, 0, len(a.lastGatewayModels))
	for _, gm := range a.lastGatewayModels {
		if _, ok := activeBaseSet[gm.target.baseURL]; ok {
			filteredGW = append(filteredGW, gm)
		}
	}
	a.lastGatewayModels = filteredGW
	a.gatewayProbed = false
	res := mergeNativeDiscovery(a.baseCatalog, mf, filteredGW, a.envLookup)
	a.catalog = res.catalog
	if a.customResolver == nil {
		a.resolver = res.catalog.BuildResolver(a.resolverClientOpts()...)
	}
	a.mu.Unlock()
}

func (a *NativeAdapter) refreshDynamicDiscovery(ctx context.Context) nativeDiscoveryResult {
	var mf *NativeModelsFile
	if a.modelsCache != nil {
		mf, _ = a.modelsCache.load()
	}
	var gatewayModels []nativeGatewayModel
	if !a.disableGatewayDiscovery {
		targets := collectGatewayTargets(mf, a.envLookup)
		for _, target := range targets {
			discovered := fetchGatewayModels(ctx, a.gatewayDiscoveryClient, target)
			gatewayModels = append(gatewayModels, discovered...)
		}
	}

	res := mergeNativeDiscovery(a.baseCatalog, mf, gatewayModels, a.envLookup)
	a.mu.Lock()
	a.catalog = res.catalog
	a.lastGatewayModels = gatewayModels
	a.gatewayProbed = true
	if a.customResolver == nil {
		a.resolver = res.catalog.BuildResolver(a.resolverClientOpts()...)
	}
	a.mu.Unlock()
	return res
}

// Close releases any attached MCP server connections cleanly.
func (a *NativeAdapter) Close() error {
	a.mu.RLock()
	mgr := a.mcpManager
	a.mu.RUnlock()
	if mgr != nil {
		return mgr.Close(context.Background())
	}
	return nil
}
