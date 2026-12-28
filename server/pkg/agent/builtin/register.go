package builtin

import (
	"fmt"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// Dependencies groups all domain-agnostic inputs needed to assemble the full
// suite of Ello built-in tools without importing any business package.
type Dependencies struct {
	WorkDir   string
	FileState *tool.FileState
	Shells    *ShellManager
	Redactor  agent.SecretRedactor
	// ExtraEnv injects caller-supplied environment variables into shell tool
	// subprocesses after host credential sanitization. Sensitive keys are
	// dropped unless explicitly allowlisted in ExtraEnvPass.
	ExtraEnv map[string]string
	// ExtraEnvPass explicitly allowlists sensitive ExtraEnv keys (such as
	// single-run scoped credentials) to survive environment sanitization.
	ExtraEnvPass    map[string]struct{}
	Memory          MemoryStore
	Plan            PlanStore
	Skills          SkillProvider
	SubagentRunner  SubagentRunner
	SubagentDepth   int
	Tasks           TaskManager
	WebSearcher     WebSearcher
	WebSearchPolicy *netguard.OutboundPolicy
}

// RegisterAll registers built-in file, search, shell, and configured callback
// tools into reg. Optional capabilities (SubagentRunner, Tasks, WebSearcher)
// are registered ONLY when non-nil so unconfigured tools never pollute model
// tool schemas with unusable entries.
func RegisterAll(reg *tool.Registry, deps Dependencies) error {
	if reg == nil {
		return fmt.Errorf("registry must not be nil")
	}
	fsState := deps.FileState
	if fsState == nil {
		fsState = tool.NewFileState()
	}
	shells := deps.Shells
	if shells == nil {
		shells = NewShellManager(WithShellExtraEnv(deps.ExtraEnv, deps.ExtraEnvPass))
	}
	var bashOpts []BashOption
	if deps.ExtraEnv != nil || deps.ExtraEnvPass != nil {
		bashOpts = append(bashOpts, WithBashExtraEnv(deps.ExtraEnv, deps.ExtraEnvPass))
	}

	all := []tool.Tool{
		NewReadTool(deps.WorkDir, fsState),
		NewWriteTool(deps.WorkDir, fsState),
		NewEditTool(deps.WorkDir, fsState),
		NewGlobTool(deps.WorkDir),
		NewGrepTool(deps.WorkDir),
		NewBashTool(deps.WorkDir, shells, deps.Redactor, bashOpts...),
		NewBashOutputTool(shells, deps.Redactor),
		NewMemorySearchTool(deps.Memory),
		NewMemoryReadTool(deps.Memory),
		NewMemoryWriteTool(deps.Memory),
		NewMemoryDeleteTool(deps.Memory),
		NewPlanUpdateTool(deps.Plan),
		NewSkillTool(deps.Skills),
	}
	if deps.SubagentRunner != nil {
		all = append(all, NewSpawnSubagentTool(deps.SubagentRunner, deps.SubagentDepth))
	}
	if deps.Tasks != nil {
		all = append(all,
			NewTaskStatusTool(deps.Tasks),
			NewTaskWaitTool(deps.Tasks),
			NewTaskCancelTool(deps.Tasks),
		)
	}
	if deps.WebSearcher != nil {
		all = append(all, NewWebSearchTool(deps.WebSearcher, deps.WebSearchPolicy))
	}
	for _, t := range all {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}
