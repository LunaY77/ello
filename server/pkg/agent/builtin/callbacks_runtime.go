package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/netpolicy"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	// MaxSubagentDepth limits nested subagent spawning to 1 level.
	MaxSubagentDepth = 1
	// MaxSubagentConcurrency limits concurrent subagents per parent run to 3.
	MaxSubagentConcurrency = 3
)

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
