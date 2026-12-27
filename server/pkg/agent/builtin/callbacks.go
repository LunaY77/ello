package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

// Canonical persistent memory scope identifiers exposed to tools.
const (
	MemoryScopeBot     = "bot"
	MemoryScopeProject = "project"
)

// NormalizeMemoryScope normalizes a memory tool scope parameter to "bot" or
// "project", accepting "" and "global" as backward-compatible aliases for "bot".
func NormalizeMemoryScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", MemoryScopeBot, "global":
		return MemoryScopeBot, nil
	case MemoryScopeProject:
		return MemoryScopeProject, nil
	default:
		return "", agent.NewError(agent.ErrKindTool, fmt.Sprintf("invalid memory scope %q: must be \"bot\" or \"project\"", raw))
	}
}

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

// MemorySearchInput carries parameters for searching persistent memory topics.
type MemorySearchInput struct {
	Query           string `json:"query"`
	Scope           string `json:"scope,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	IncludeArchive  bool   `json:"include_archive,omitempty"`
	IncludeSessions bool   `json:"include_sessions,omitempty"`
}

// MemorySearchHit describes a single matched memory entry and snippet excerpt.
type MemorySearchHit struct {
	Topic       string  `json:"topic,omitempty"`
	Description string  `json:"description,omitempty"`
	Type        string  `json:"type,omitempty"`
	Revision    string  `json:"revision,omitempty"`
	Path        string  `json:"path"`
	Scope       string  `json:"scope"`
	Snippet     string  `json:"snippet,omitempty"`
	Score       float64 `json:"score,omitempty"`
}

// MemorySearchResult captures matched entries returned by MemoryStore.Search.
type MemorySearchResult struct {
	Scope string            `json:"scope"`
	Hits  []MemorySearchHit `json:"hits"`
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
	Search(ctx context.Context, input MemorySearchInput) (MemorySearchResult, error)
	List(ctx context.Context) ([]MemoryEntry, error)
	Read(ctx context.Context, name string) (MemoryEntry, error)
	Write(ctx context.Context, input MemoryWriteInput) (MemoryWriteResult, error)
	Delete(ctx context.Context, name, expectedRevision string) (MemoryWriteResult, error)
}

var memorySearchSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "minLength": 1, "description": "Keyword or phrase to search across persistent memories"},
    "scope": {"type": "string", "enum": ["bot", "project"], "description": "Memory scope to search (\"bot\" or \"project\", defaults to \"bot\")"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 50, "description": "Maximum number of matching memory hits to return"},
    "include_archive": {"type": "boolean", "description": "Include archived memory entries when available"},
    "include_sessions": {"type": "boolean", "description": "Include past session transcripts when available"}
  },
  "required": ["query"],
  "additionalProperties": false
}`)

// MemorySearchTool searches persistent memories via an injected MemoryStore.
type MemorySearchTool struct{ store MemoryStore }

// NewMemorySearchTool creates a MemorySearchTool backed by store.
func NewMemorySearchTool(store MemoryStore) *MemorySearchTool { return &MemorySearchTool{store: store} }

// Name returns "memory_search".
func (t *MemorySearchTool) Name() string { return "memory_search" }

// Description describes memory_search.
func (t *MemorySearchTool) Description() string {
	return "Search persistent bot or project memory topics by keyword or phrase."
}

// Schema returns memory_search JSON Schema.
func (t *MemorySearchTool) Schema() json.RawMessage { return memorySearchSchema }

// ReadOnly returns true.
func (t *MemorySearchTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *MemorySearchTool) ConcurrentSafe() bool { return true }

// Timeout returns 0.
func (t *MemorySearchTool) Timeout() time.Duration { return 0 }

// Execute runs a scoped memory search via the injected MemoryStore.
func (t *MemorySearchTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	if t.store == nil {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "memory store is not configured")
	}
	var input MemorySearchInput
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid memory_search arguments", err)
	}
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "memory_search query must not be empty")
	}
	scope, err := NormalizeMemoryScope(input.Scope)
	if err != nil {
		return tool.Result{}, err
	}
	input.Scope = scope
	if input.Limit <= 0 {
		input.Limit = 10
	} else if input.Limit > 50 {
		input.Limit = 50
	}
	res, err := t.store.Search(ctx, input)
	if err != nil {
		return tool.Result{}, err
	}
	if len(res.Hits) == 0 {
		return tool.Result{
			Content:  fmt.Sprintf("No matching memories in %s scope for %q.", scope, input.Query),
			Metadata: map[string]any{"scope": scope, "hits": res.Hits},
			Summary:  "0 memory hits",
		}, nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d memory matches (%s):", len(res.Hits), scope)
	for _, h := range res.Hits {
		label := strings.TrimSpace(h.Topic)
		if label == "" {
			label = h.Path
		}
		if h.Snippet != "" {
			fmt.Fprintf(&sb, "\n- %s [%s]: %s", label, h.Path, h.Snippet)
		} else if h.Description != "" {
			fmt.Fprintf(&sb, "\n- %s [%s]: %s", label, h.Path, h.Description)
		} else {
			fmt.Fprintf(&sb, "\n- %s [%s]", label, h.Path)
		}
	}
	return tool.Result{
		Content:  sb.String(),
		Metadata: map[string]any{"scope": scope, "hits": res.Hits},
		Summary:  fmt.Sprintf("%d memory hits", len(res.Hits)),
	}, nil
}

var memoryReadSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "description": "Optional memory topic name; omit to list all"},
    "scope": {"type": "string", "enum": ["bot", "project"], "description": "Optional memory scope (\"bot\" or \"project\")"}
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
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid memory_read arguments", err)
	}
	hasExplicitScope := strings.TrimSpace(args.Scope) != ""
	var scope string
	if hasExplicitScope {
		var sErr error
		scope, sErr = NormalizeMemoryScope(args.Scope)
		if sErr != nil {
			return tool.Result{}, sErr
		}
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		entries, err := t.store.List(ctx)
		if err != nil {
			return tool.Result{}, err
		}
		filtered := make([]MemoryEntry, 0, len(entries))
		for _, e := range entries {
			entryScope, nErr := NormalizeMemoryScope(e.Scope)
			if nErr == nil {
				e.Scope = entryScope
			}
			if hasExplicitScope && e.Scope != scope {
				continue
			}
			filtered = append(filtered, e)
		}
		if len(filtered) == 0 {
			return tool.Result{Content: "No memories yet.", Metadata: map[string]any{"kind": "list", "topics": filtered}, Summary: "0 memories"}, nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%d memories:", len(filtered))
		for _, e := range filtered {
			fmt.Fprintf(&sb, "\n- %s (%s) rev %s: %s", e.Name, e.Type, e.Revision, e.Description)
		}
		return tool.Result{Content: sb.String(), Metadata: map[string]any{"kind": "list", "topics": filtered}, Summary: fmt.Sprintf("%d memories", len(filtered))}, nil
	}
	lookupName := name
	if scope == MemoryScopeProject && !strings.HasPrefix(lookupName, "project:") {
		lookupName = "project:" + lookupName
	}
	entry, err := t.store.Read(ctx, lookupName)
	if err != nil {
		return tool.Result{}, err
	}
	if normScope, nErr := NormalizeMemoryScope(entry.Scope); nErr == nil {
		entry.Scope = normScope
	}
	content := fmt.Sprintf("Memory %s (%s), rev %s\nDescription: %s\n\n%s", entry.Name, entry.Type, entry.Revision, entry.Description, entry.Body)
	return tool.Result{Content: content, Metadata: map[string]any{"kind": "topic", "topic": entry}, Summary: "Read " + entry.Name}, nil
}

var memoryWriteSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "minLength": 1},
    "description": {"type": "string", "minLength": 1},
    "type": {"type": "string", "enum": ["user", "feedback", "project", "reference"]},
    "body": {"type": "string", "minLength": 1},
    "scope": {"type": "string", "enum": ["bot", "project"]},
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
	scope, err := NormalizeMemoryScope(input.Scope)
	if err != nil {
		return tool.Result{}, err
	}
	input.Scope = scope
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

var memoryDeleteSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {"type": "string", "minLength": 1},
    "expected_revision": {"type": "string", "minLength": 1},
    "scope": {"type": "string", "enum": ["bot", "project"]}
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
		Scope            string `json:"scope"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid memory_delete arguments", err)
	}
	targetName := strings.TrimSpace(args.Name)
	if strings.TrimSpace(args.Scope) != "" {
		scope, sErr := NormalizeMemoryScope(args.Scope)
		if sErr != nil {
			return tool.Result{}, sErr
		}
		if scope == MemoryScopeProject && !strings.HasPrefix(targetName, "project:") {
			targetName = "project:" + targetName
		}
	}
	res, err := t.store.Delete(ctx, targetName, args.ExpectedRevision)
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{
		Content:  fmt.Sprintf("Deleted memory %s.", res.Name),
		Metadata: map[string]any{"result": res},
		Summary:  "deleted " + res.Name,
	}, nil
}
