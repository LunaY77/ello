package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/internal/netpolicy"
	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	// MaxSubagentDepth limits nested subagent spawning to 1 level.
	MaxSubagentDepth = 1
	// MaxSubagentConcurrency limits concurrent subagents per parent run to 3.
	MaxSubagentConcurrency = 3
)

// MemoryEntry describes one persistent memory topic exposed through callbacks.
type MemoryEntry struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Revision    string `json:"revision"`
	Scope       string `json:"scope"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Body        string `json:"body,omitempty"`
}

// MemoryWriteInput carries arguments for creating or updating a memory entry.
type MemoryWriteInput struct {
	Name             string `json:"name"`
	Description      string `json:"description"`
	Type             string `json:"type"`
	Body             string `json:"body"`
	Scope            string `json:"scope"`
	ExpectedRevision string `json:"expected_revision,omitempty"`
}

// MemoryWriteResult captures the outcome of a memory write or delete operation.
type MemoryWriteResult struct {
	Name      string `json:"name"`
	Operation string `json:"operation"`
	Revision  string `json:"revision"`
	Unchanged bool   `json:"unchanged,omitempty"`
}

// MemoryStore is the domain-agnostic persistence interface injected by upper layers.
type MemoryStore interface {
	List(ctx context.Context) ([]MemoryEntry, error)
	Read(ctx context.Context, name string) (MemoryEntry, error)
	Write(ctx context.Context, input MemoryWriteInput) (MemoryWriteResult, error)
	Delete(ctx context.Context, name, expectedRevision string) (MemoryWriteResult, error)
}

// PlanStore stores the structured step-by-step plan (satisfied by *compaction.WorkingLedger).
type PlanStore interface {
	UpdatePlan(steps []compaction.PlanStep)
}

// SkillProvider lists and loads SKILL.md entries (satisfied by *skill.Loader).
type SkillProvider interface {
	List(ctx context.Context) (skill.ListResult, error)
	Load(ctx context.Context, name string) (*skill.LoadedSkill, *skill.Problem, error)
}

// SubagentRequest captures a parent agent's request to spawn an isolated subagent.
type SubagentRequest struct {
	Role         string   `json:"role"`
	Prompt       string   `json:"prompt"`
	MaxTurns     int      `json:"max_turns"`
	ModelTier    string   `json:"model_tier"`
	Background   bool     `json:"background"`
	AllowedTools []string `json:"allowed_tools"`
}

// SubagentResponse summarizes the completed or queued subagent execution.
type SubagentResponse struct {
	SubagentID string            `json:"subagent_id"`
	Role       string            `json:"role"`
	Status     string            `json:"status"`
	Turns      int               `json:"turns"`
	Summary    string            `json:"summary"`
	Usage      agent.UsageTotals `json:"usage"`
}

// SubagentRunner executes an isolated subagent on behalf of SpawnSubagentTool.
type SubagentRunner interface {
	RunSubagent(ctx context.Context, req SubagentRequest) (SubagentResponse, error)
}

// TaskInfo reports background task status and optional completion output.
type TaskInfo struct {
	TaskID  string `json:"task_id"`
	Status  string `json:"status"`
	Content string `json:"content,omitempty"`
}

// TaskManager controls background tasks exposed via task_status/task_wait/task_cancel.
type TaskManager interface {
	Status(ctx context.Context, taskID string) (TaskInfo, error)
	Wait(ctx context.Context, taskID string) (TaskInfo, error)
	Cancel(ctx context.Context, taskID string) (TaskInfo, error)
}

// WebSearchRequest carries parameters for a live web search invocation.
type WebSearchRequest struct {
	Query      string   `json:"query"`
	Domains    []string `json:"domains,omitempty"`
	Recency    string   `json:"recency,omitempty"`
	MaxResults int      `json:"max_results,omitempty"`
	Endpoint   string   `json:"endpoint,omitempty"`
}

// WebSearchSource represents one cited URL returned by a WebSearcher.
type WebSearchSource struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

// WebSearchResponse bundles synthesized search summary and verified sources.
type WebSearchResponse struct {
	Summary  string            `json:"summary"`
	Sources  []WebSearchSource `json:"sources"`
	Provider string            `json:"provider"`
	Queries  []string          `json:"queries,omitempty"`
}

// WebSearcher performs outbound web searches on behalf of WebSearchTool.
type WebSearcher interface {
	Search(ctx context.Context, req WebSearchRequest) (WebSearchResponse, error)
}

// --- memory_read ---

var memoryReadSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "description": "Optional memory topic name; omit to list all"}
  },
  "additionalProperties": false
}`)

// MemoryReadTool reads or lists persistent memories via an injected MemoryStore.
type MemoryReadTool struct{ store MemoryStore }

// NewMemoryReadTool creates a MemoryReadTool backed by store.
func NewMemoryReadTool(store MemoryStore) *MemoryReadTool { return &MemoryReadTool{store: store} }

// Name returns "memory_read".
func (t *MemoryReadTool) Name() string { return "memory_read" }

// Description describes memory_read.
func (t *MemoryReadTool) Description() string {
	return "Read persistent memory. Omit name to list all visible memories; provide name to read its full body and revision."
}

// Schema returns memory_read JSON Schema.
func (t *MemoryReadTool) Schema() json.RawMessage { return memoryReadSchema }

// ReadOnly returns true.
func (t *MemoryReadTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *MemoryReadTool) ConcurrentSafe() bool { return true }

// Timeout returns 0.
func (t *MemoryReadTool) Timeout() time.Duration { return 0 }

// Execute lists or loads one memory entry via the injected MemoryStore.
func (t *MemoryReadTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.store == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "memory store is not configured")
	}
	var args struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid memory_read arguments", err)
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		entries, err := t.store.List(ctx)
		if err != nil {
			return tool.Result{}, err
		}
		if len(entries) == 0 {
			return tool.Result{Content: "No memories yet.", Metadata: map[string]any{"kind": "list", "topics": entries}, Summary: "0 memories"}, nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%d memories:", len(entries))
		for _, e := range entries {
			fmt.Fprintf(&sb, "\n- %s (%s) rev %s: %s", e.Name, e.Type, e.Revision, e.Description)
		}
		return tool.Result{Content: sb.String(), Metadata: map[string]any{"kind": "list", "topics": entries}, Summary: fmt.Sprintf("%d memories", len(entries))}, nil
	}
	entry, err := t.store.Read(ctx, name)
	if err != nil {
		return tool.Result{}, err
	}
	content := fmt.Sprintf("Memory %s (%s), rev %s\nDescription: %s\n\n%s", entry.Name, entry.Type, entry.Revision, entry.Description, entry.Body)
	return tool.Result{Content: content, Metadata: map[string]any{"kind": "topic", "topic": entry}, Summary: "Read " + entry.Name}, nil
}

// --- memory_write ---

var memoryWriteSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "minLength": 1},
    "description": {"type": "string", "minLength": 1},
    "type": {"type": "string", "enum": ["user", "feedback", "project", "reference"]},
    "body": {"type": "string", "minLength": 1},
    "scope": {"type": "string", "enum": ["global", "project"]},
    "expected_revision": {"type": "string"}
  },
  "required": ["name", "description", "type", "body"],
  "additionalProperties": false
}`)

// MemoryWriteTool creates or updates a memory entry via an injected MemoryStore.
type MemoryWriteTool struct{ store MemoryStore }

// NewMemoryWriteTool creates a MemoryWriteTool backed by store.
func NewMemoryWriteTool(store MemoryStore) *MemoryWriteTool { return &MemoryWriteTool{store: store} }

// Name returns "memory_write".
func (t *MemoryWriteTool) Name() string { return "memory_write" }

// Description describes memory_write.
func (t *MemoryWriteTool) Description() string {
	return "Create or update a persistent memory topic with optimistic revision checking."
}

// Schema returns memory_write JSON Schema.
func (t *MemoryWriteTool) Schema() json.RawMessage { return memoryWriteSchema }

// ReadOnly returns false.
func (t *MemoryWriteTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *MemoryWriteTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *MemoryWriteTool) Timeout() time.Duration { return 0 }

// Execute writes a memory entry via MemoryStore.
func (t *MemoryWriteTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.store == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "memory store is not configured")
	}
	var input MemoryWriteInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid memory_write arguments", err)
	}
	if input.Scope == "" {
		input.Scope = "global"
	}
	res, err := t.store.Write(ctx, input)
	if err != nil {
		return tool.Result{}, err
	}
	var msg, summary string
	if res.Unchanged {
		msg = fmt.Sprintf("Memory %s is unchanged (rev %s).", res.Name, res.Revision)
		summary = "unchanged " + res.Name
	} else {
		op := strings.TrimSpace(res.Operation)
		if op == "" {
			op = "updated"
		}
		msg = fmt.Sprintf("%s memory %s (rev %s).", strings.ToUpper(op[:1])+op[1:], res.Name, res.Revision)
		summary = op + " " + res.Name
	}
	return tool.Result{Content: msg, Metadata: map[string]any{"result": res}, Summary: summary}, nil
}

// --- memory_delete ---

var memoryDeleteSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "minLength": 1},
    "expected_revision": {"type": "string", "minLength": 1}
  },
  "required": ["name", "expected_revision"],
  "additionalProperties": false
}`)

// MemoryDeleteTool deletes a memory entry via an injected MemoryStore.
type MemoryDeleteTool struct{ store MemoryStore }

// NewMemoryDeleteTool creates a MemoryDeleteTool backed by store.
func NewMemoryDeleteTool(store MemoryStore) *MemoryDeleteTool {
	return &MemoryDeleteTool{store: store}
}

// Name returns "memory_delete".
func (t *MemoryDeleteTool) Name() string { return "memory_delete" }

// Description describes memory_delete.
func (t *MemoryDeleteTool) Description() string {
	return "Delete an outdated persistent memory using its current expected_revision."
}

// Schema returns memory_delete JSON Schema.
func (t *MemoryDeleteTool) Schema() json.RawMessage { return memoryDeleteSchema }

// ReadOnly returns false.
func (t *MemoryDeleteTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *MemoryDeleteTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *MemoryDeleteTool) Timeout() time.Duration { return 0 }

// Execute deletes the named memory topic via MemoryStore.
func (t *MemoryDeleteTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.store == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "memory store is not configured")
	}
	var args struct {
		Name             string `json:"name"`
		ExpectedRevision string `json:"expected_revision"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid memory_delete arguments", err)
	}
	res, err := t.store.Delete(ctx, strings.TrimSpace(args.Name), args.ExpectedRevision)
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{
		Content:  fmt.Sprintf("Deleted memory %s.", res.Name),
		Metadata: map[string]any{"result": res},
		Summary:  "deleted " + res.Name,
	}, nil
}

// --- plan_update ---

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

// --- skill ---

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

// --- spawn_subagent ---

var subagentRoleTools = map[string][]string{
	"explore": {"read", "grep", "glob"},
	"verify":  {"read", "grep", "glob", "bash"},
	"review":  {"read", "grep", "glob"},
}

var spawnSubagentSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "role": {"type": "string", "enum": ["explore", "verify", "review"]},
    "prompt": {"type": "string", "minLength": 1},
    "max_turns": {"type": "integer", "minimum": 1, "maximum": 40},
    "model_tier": {"type": "string", "enum": ["same", "fast"]},
    "background": {"type": "boolean"}
  },
  "required": ["prompt"],
  "additionalProperties": false
}`)

// SpawnSubagentTool delegates isolated subagent tasks to an injected SubagentRunner
// while enforcing max nesting depth (1) and bounded concurrency (3).
type SpawnSubagentTool struct {
	runner SubagentRunner
	depth  int
	sem    chan struct{}
}

// NewSpawnSubagentTool constructs a SpawnSubagentTool at nesting depth.
func NewSpawnSubagentTool(runner SubagentRunner, depth int) *SpawnSubagentTool {
	return &SpawnSubagentTool{
		runner: runner,
		depth:  depth,
		sem:    make(chan struct{}, MaxSubagentConcurrency),
	}
}

// Name returns "spawn_subagent".
func (t *SpawnSubagentTool) Name() string { return "spawn_subagent" }

// Description describes spawn_subagent.
func (t *SpawnSubagentTool) Description() string {
	return "Spawn a lightweight subagent with an isolated context window (explore/verify/review) under depth=1 and concurrency=3 limits."
}

// Schema returns spawn_subagent JSON Schema.
func (t *SpawnSubagentTool) Schema() json.RawMessage { return spawnSubagentSchema }

// ReadOnly returns true.
func (t *SpawnSubagentTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *SpawnSubagentTool) ConcurrentSafe() bool { return true }

// Timeout returns 0.
func (t *SpawnSubagentTool) Timeout() time.Duration { return 0 }

// Execute validates nesting depth, acquires a concurrency slot, and invokes SubagentRunner.
func (t *SpawnSubagentTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.depth >= MaxSubagentDepth {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Subagent nesting depth limit (%d) reached; nested subagents are forbidden.", MaxSubagentDepth))
	}
	if t.runner == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "subagent runner is not available in this context")
	}
	var req SubagentRequest
	if err := json.Unmarshal(rawArgs, &req); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid spawn_subagent arguments", err)
	}
	if req.Role == "" {
		req.Role = "explore"
	}
	if req.MaxTurns <= 0 {
		req.MaxTurns = 15
	}
	if req.ModelTier == "" {
		req.ModelTier = "fast"
	}
	req.AllowedTools = subagentRoleTools[req.Role]

	select {
	case t.sem <- struct{}{}:
		defer func() { <-t.sem }()
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}

	resp, err := t.runner.RunSubagent(ctx, req)
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{
		Content:  fmt.Sprintf("[Subagent %s (%s) %s in %d turn(s)]\n%s", resp.SubagentID, resp.Role, resp.Status, resp.Turns, resp.Summary),
		Metadata: map[string]any{"subagent": resp},
		Summary:  fmt.Sprintf("%s %s (%d turns)", resp.Role, resp.Status, resp.Turns),
	}, nil
}

// --- task_status / task_wait / task_cancel ---

var taskIDSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "task_id": {"type": "string", "minLength": 1}
  },
  "required": ["task_id"],
  "additionalProperties": false
}`)

type taskTool struct {
	name     string
	desc     string
	readOnly bool
	mgr      TaskManager
	action   func(ctx context.Context, mgr TaskManager, id string) (TaskInfo, error)
}

// NewTaskStatusTool creates the task_status builtin tool.
func NewTaskStatusTool(mgr TaskManager) tool.Tool {
	return &taskTool{
		name:     "task_status",
		desc:     "Read the current status of a background task.",
		readOnly: true,
		mgr:      mgr,
		action:   func(ctx context.Context, m TaskManager, id string) (TaskInfo, error) { return m.Status(ctx, id) },
	}
}

// NewTaskWaitTool creates the task_wait builtin tool.
func NewTaskWaitTool(mgr TaskManager) tool.Tool {
	return &taskTool{
		name:     "task_wait",
		desc:     "Wait until a background task finishes and return its result.",
		readOnly: true,
		mgr:      mgr,
		action:   func(ctx context.Context, m TaskManager, id string) (TaskInfo, error) { return m.Wait(ctx, id) },
	}
}

// NewTaskCancelTool creates the task_cancel builtin tool.
func NewTaskCancelTool(mgr TaskManager) tool.Tool {
	return &taskTool{
		name:     "task_cancel",
		desc:     "Request cancellation of a background task.",
		readOnly: false,
		mgr:      mgr,
		action:   func(ctx context.Context, m TaskManager, id string) (TaskInfo, error) { return m.Cancel(ctx, id) },
	}
}

// Name returns the task tool name.
func (t *taskTool) Name() string { return t.name }

// Description returns the task tool description.
func (t *taskTool) Description() string { return t.desc }

// Schema returns the task tool JSON Schema.
func (t *taskTool) Schema() json.RawMessage { return taskIDSchema }

// ReadOnly reports whether the task operation is read-only.
func (t *taskTool) ReadOnly() bool { return t.readOnly }

// ConcurrentSafe reports whether the task operation is safe to run concurrently.
func (t *taskTool) ConcurrentSafe() bool { return t.readOnly }

// Timeout returns 0.
func (t *taskTool) Timeout() time.Duration { return 0 }

// Execute validates task_id and dispatches to TaskManager.
func (t *taskTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.mgr == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "task manager is not configured")
	}
	var args struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid task arguments", err)
	}
	info, err := t.action(ctx, t.mgr, strings.TrimSpace(args.TaskID))
	if err != nil {
		return tool.Result{}, err
	}
	payload, _ := json.Marshal(info)
	return tool.Result{
		Content:  string(payload),
		Metadata: map[string]any{"task": info},
		Summary:  info.Status,
	}, nil
}

// --- web_search ---

var webSearchSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "minLength": 1},
    "domains": {"type": "array", "items": {"type": "string"}},
    "recency": {"type": "string", "enum": ["day", "week", "month", "year"]},
    "max_results": {"type": "integer", "minimum": 1, "maximum": 20},
    "endpoint": {"type": "string", "description": "Optional search endpoint URL validated against SSRF"}
  },
  "required": ["query"],
  "additionalProperties": false
}`)

// WebSearchTool delegates live search queries to an injected WebSearcher while
// enforcing netguard.ValidateOutboundURL against SSRF on endpoints and sources.
type WebSearchTool struct {
	searcher WebSearcher
	policy   netguard.OutboundPolicy
}

// NewWebSearchTool constructs a WebSearchTool with strict outbound URL validation.
func NewWebSearchTool(searcher WebSearcher, policy *netguard.OutboundPolicy) *WebSearchTool {
	p := netguard.OutboundPolicy{
		HasCredentials:     true,
		AllowCleartextMode: netguard.BindModeLoopback,
		AllowQuery:         true,
	}
	if policy != nil {
		p = *policy
	}
	return &WebSearchTool{searcher: searcher, policy: p}
}

// Name returns "web_search".
func (t *WebSearchTool) Name() string { return "web_search" }

// Description describes web_search.
func (t *WebSearchTool) Description() string {
	return "Search the live web for up-to-date facts, documentation, and cited sources (SSRF-guarded)."
}

// Schema returns web_search JSON Schema.
func (t *WebSearchTool) Schema() json.RawMessage { return webSearchSchema }

// ReadOnly returns true.
func (t *WebSearchTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *WebSearchTool) ConcurrentSafe() bool { return true }

// Timeout returns 25s.
func (t *WebSearchTool) Timeout() time.Duration { return 25 * time.Second }

// NewSafeWebSearchHTTPClient returns an *http.Client hardened against SSRF and
// DNS rebinding with DialContext public-IP validation and CheckRedirect
// re-validation plus cross-origin credential stripping.
func NewSafeWebSearchHTTPClient(timeout time.Duration, requireHTTPS bool) *http.Client {
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	return netpolicy.NewPublicSSRFHTTPClient(timeout, requireHTTPS)
}

// Execute validates any explicit endpoint URL against public-IP SSRF rules
// (blocking loopback, localhost, RFC1918, link-local/cloud metadata, CGNAT,
// ULA, unspecified, and multicast targets on both http and https), invokes
// searcher, and filters unsafe source URLs.
func (t *WebSearchTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.searcher == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "web search provider is not configured")
	}
	var req WebSearchRequest
	if err := json.Unmarshal(rawArgs, &req); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid web_search arguments", err)
	}
	if strings.TrimSpace(req.Endpoint) != "" {
		if _, err := netpolicy.ValidatePublicHTTPURL(req.Endpoint, t.policy.HasCredentials); err != nil {
			return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, "web_search endpoint URL blocked by SSRF policy", err)
		}
	}
	resp, err := t.searcher.Search(ctx, req)
	if err != nil {
		return tool.Result{}, err
	}

	safeSources := make([]WebSearchSource, 0, len(resp.Sources))
	for _, src := range resp.Sources {
		if _, vErr := netpolicy.ValidatePublicHTTPURL(src.URL, false); vErr == nil {
			safeSources = append(safeSources, src)
		}
	}
	resp.Sources = safeSources

	var blocks []string
	if s := strings.TrimSpace(resp.Summary); s != "" {
		blocks = append(blocks, s)
	}
	if len(resp.Sources) > 0 {
		lines := make([]string, 0, len(resp.Sources)+1)
		lines = append(lines, "Sources:")
		for i, src := range resp.Sources {
			line := fmt.Sprintf("[%d] %s - %s", i+1, src.Title, src.URL)
			if src.Snippet != "" {
				line += "\n    " + src.Snippet
			}
			lines = append(lines, line)
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	} else {
		blocks = append(blocks, "Sources: (none)")
	}
	footer := "Provider: " + resp.Provider
	if len(resp.Queries) > 0 {
		footer += " | Queries: " + strings.Join(resp.Queries, ", ")
	}
	blocks = append(blocks, footer)
	return tool.Result{
		Content:  strings.Join(blocks, "\n\n"),
		Metadata: map[string]any{"provider": resp.Provider, "sources": resp.Sources},
		Summary:  fmt.Sprintf("%d sources via %s", len(resp.Sources), resp.Provider),
	}, nil
}
