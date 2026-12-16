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
