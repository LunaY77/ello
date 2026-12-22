package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

// PlanStore stores the structured step-by-step plan (satisfied by *compaction.WorkingLedger).
type PlanStore interface {
	UpdatePlan(steps []compaction.PlanStep)
}

// SkillProvider lists and loads SKILL.md entries (satisfied by *skill.Loader).
type SkillProvider interface {
	List(ctx context.Context) (skill.ListResult, error)
	Load(ctx context.Context, name string) (*skill.LoadedSkill, *skill.Problem, error)
}

var planUpdateSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "steps": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "title": {"type": "string", "minLength": 1},
          "status": {"type": "string", "enum": ["pending", "in_progress", "done", "blocked"]}
        },
        "required": ["title"],
        "additionalProperties": false
      }
    }
  },
  "required": ["steps"],
  "additionalProperties": false
}`)

// PlanUpdateTool updates the deterministic working checklist via PlanStore.
type PlanUpdateTool struct{ store PlanStore }

// NewPlanUpdateTool constructs a PlanUpdateTool backed by store.
func NewPlanUpdateTool(store PlanStore) *PlanUpdateTool { return &PlanUpdateTool{store: store} }

// Name returns "plan_update".
func (t *PlanUpdateTool) Name() string { return "plan_update" }

// Description describes plan_update.
func (t *PlanUpdateTool) Description() string {
	return "Update the structured step-by-step plan in WorkingLedger so it survives context compaction."
}

// Schema returns plan_update JSON Schema.
func (t *PlanUpdateTool) Schema() json.RawMessage { return planUpdateSchema }

// ReadOnly returns false.
func (t *PlanUpdateTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *PlanUpdateTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *PlanUpdateTool) Timeout() time.Duration { return 0 }

// Execute writes steps to PlanStore and renders a compact progress summary.
func (t *PlanUpdateTool) Execute(_ context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args struct {
		Steps []compaction.PlanStep `json:"steps"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid plan_update arguments", err)
	}
	done := 0
	inProgress := 0
	lines := make([]string, len(args.Steps))
	for i := range args.Steps {
		if args.Steps[i].Status == "" {
			args.Steps[i].Status = compaction.PlanPending
		}
		switch args.Steps[i].Status {
		case compaction.PlanDone:
			done++
		case compaction.PlanInProgress:
			inProgress++
		}
		lines[i] = fmt.Sprintf("- [%s] %s", args.Steps[i].Status, args.Steps[i].Title)
	}
	if t.store != nil {
		t.store.UpdatePlan(args.Steps)
	}
	body := "(empty plan)"
	if len(lines) > 0 {
		body = strings.Join(lines, "\n")
	}
	return tool.Result{
		Content:  fmt.Sprintf("Plan updated (%d/%d done):\n%s", done, len(args.Steps), body),
		Metadata: map[string]any{"total": len(args.Steps), "done": done, "in_progress": inProgress},
		Summary:  fmt.Sprintf("%d/%d done", done, len(args.Steps)),
	}, nil
}

var skillSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "skill": {"type": "string", "minLength": 1, "description": "Skill name to load"}
  },
  "required": ["skill"],
  "additionalProperties": false
}`)

// SkillTool loads a named SKILL.md via an injected SkillProvider.
type SkillTool struct{ provider SkillProvider }

// NewSkillTool constructs a SkillTool backed by provider.
func NewSkillTool(provider SkillProvider) *SkillTool { return &SkillTool{provider: provider} }

// Name returns "skill".
func (t *SkillTool) Name() string { return "skill" }

// Description describes skill.
func (t *SkillTool) Description() string {
	return "Load task-specific instructions from a SKILL.md file by name."
}

// Schema returns skill JSON Schema.
func (t *SkillTool) Schema() json.RawMessage { return skillSchema }

// ReadOnly returns true.
func (t *SkillTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *SkillTool) ConcurrentSafe() bool { return true }

// Timeout returns 0.
func (t *SkillTool) Timeout() time.Duration { return 0 }

// Execute loads the requested skill body and base directory.
func (t *SkillTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.provider == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "skill provider is not configured")
	}
	var args struct {
		Skill string `json:"skill"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid skill arguments", err)
	}
	loaded, prob, err := t.provider.Load(ctx, args.Skill)
	if err != nil {
		return tool.Result{}, err
	}
	if loaded != nil {
		return tool.Result{
			Content:  fmt.Sprintf("Base directory for this skill: %s\n\n%s", loaded.Skill.Dir, loaded.Body),
			Metadata: map[string]any{"level": loaded.Skill.Level, "name": loaded.Skill.Name},
			Summary:  fmt.Sprintf("Loaded %s skill", loaded.Skill.Level),
		}, nil
	}
	if prob != nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Skill %s is invalid: %s: %s", args.Skill, prob.Path, prob.Message))
	}
	listed, _ := t.provider.List(ctx)
	names := make([]string, 0, len(listed.Skills))
	for _, s := range listed.Skills {
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Unknown skill: %s. No skills are available.", args.Skill))
	}
	return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Unknown skill: %s. Available skills: %s", args.Skill, strings.Join(names, ", ")))
}
