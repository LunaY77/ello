package harness

import (
	"context"
	"fmt"
	"os"
	"slices"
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
	Resolver           provider.Resolver
	Catalog            *NativeModelCatalog
	DB                 *dal.DBPair
	Journal            *journal.Store
	JournalCoordinator *session.JournalCoordinator
	Skills             *SkillService
	Domain             NativeDomainServices
	MCPManager         *mcp.Manager
	ExtraTools         []tool.Tool
	WebSearcher        builtin.WebSearcher
	Compaction         *compaction.Policy
	MaxTurns           int
	DefaultWorkDir     string
	Redactor           *eventbus.SecretRedactor
	Clock              func() time.Time
	EnvLookup          func(string) string
	AllowFullAccess    bool
}

// NativeAdapter bridges Ello's Session runtime directly to the domain-agnostic
// pkg/agent ReAct loop, multi-vendor LLM providers, builtin + domain tools,
// MCP servers, compaction, skills, permission engine, and OTel tracing.
type NativeAdapter struct {
	mu              sync.RWMutex
	resolver        provider.Resolver
	catalog         NativeModelCatalog
	db              *dal.DBPair
	journal         *journal.Store
	journalCoord    *session.JournalCoordinator
	skills          *SkillService
	domain          NativeDomainServices
	mcpManager      *mcp.Manager
	extraTools      []tool.Tool
	webSearcher     builtin.WebSearcher
	compaction      compaction.Policy
	maxTurns        int
	defaultWorkDir  string
	redactor        *eventbus.SecretRedactor
	clock           func() time.Time
	envLookup       func(string) string
	allowFullAccess bool
}

// NewNativeAdapter constructs a production NativeAdapter with explicit dependency injection.
func NewNativeAdapter(opts NativeOptions) *NativeAdapter {
	envLookup := opts.EnvLookup
	if envLookup == nil {
		envLookup = os.Getenv
	}
	var catalog NativeModelCatalog
	if opts.Catalog != nil {
		catalog = *opts.Catalog
	} else {
		catalog = DefaultNativeModelCatalog(envLookup)
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = catalog.BuildResolver()
	}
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
	return &NativeAdapter{
		resolver:        resolver,
		catalog:         catalog,
		db:              opts.DB,
		journal:         jStore,
		journalCoord:    jCoord,
		skills:          opts.Skills,
		domain:          opts.Domain,
		mcpManager:      opts.MCPManager,
		extraTools:      slices.Clone(opts.ExtraTools),
		webSearcher:     opts.WebSearcher,
		compaction:      compPolicy,
		maxTurns:        maxTurns,
		defaultWorkDir:  opts.DefaultWorkDir,
		redactor:        defaultRedactor(opts.Redactor),
		clock:           opts.Clock,
		envLookup:       envLookup,
		allowFullAccess: opts.AllowFullAccess,
	}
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

// Probe returns local in-process health, model catalog schemas, slash commands,
// and discovered skill roots without leaking any API keys.
func (a *NativeAdapter) Probe(_ context.Context) (ProbeResult, error) {
	a.mu.RLock()
	catalog := a.catalog
	skills := a.skills
	clock := a.clock
	envLookup := a.envLookup
	a.mu.RUnlock()

	auth := catalog.HasAnyAuthenticated(envLookup)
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
		Models:           catalog.DiscoverSchemas(envLookup),
		ProviderCommands: slices.Clone(defaultNativeProviderCommands),
		SkillRoots:       skillRoots,
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         nowISO(clock),
	}, nil
}

// Start validates execution boundaries and model availability, then launches an
// asynchronous in-process ReAct execution handle via gopool.CtxGo.
func (a *NativeAdapter) Start(ctx context.Context, req RunRequest) (RunHandle, error) {
	if req.PermissionMode == permission.ModeFullAccess && !req.Boundary.AllowFullAccess && !a.allowFullAccess {
		return nil, errno.Forbidden.WithMessage("full_access permission mode is disabled for this native execution boundary.")
	}
	a.mu.RLock()
	resolver := a.resolver
	a.mu.RUnlock()

	effectiveModel, resolved, err := resolveModelWithFallback(ctx, resolver, req.Model, req.FallbackModel)
	if err != nil {
		return nil, errno.ModelUnavailable.WithMessage(fmt.Sprintf("Native model %q is unavailable: %v", effectiveModel, err))
	}
	return a.launchHandle(ctx, req, effectiveModel, resolved)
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
