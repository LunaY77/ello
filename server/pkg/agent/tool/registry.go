package tool

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// Registry is a concurrency-safe lookup table of Tools exposed to an Agent run.
type Registry struct {
	mu    sync.RWMutex
	order []string
	tools map[string]Tool
}

// NewRegistry constructs a Registry pre-populated with tools. Duplicate names
// return an error rather than silently shadowing.
func NewRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{
		order: make([]string, 0, len(tools)),
		tools: make(map[string]Tool, len(tools)),
	}
	for _, t := range tools {
		if err := r.Register(t); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Register adds t to the registry, rejecting nil tools, empty names, or conflicts.
func (r *Registry) Register(t Tool) error {
	if t == nil {
		return fmt.Errorf("cannot register nil tool")
	}
	name := t.Name()
	if name == "" {
		return fmt.Errorf("tool name must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("tool name conflict: %q", name)
	}
	r.tools[name] = t
	r.order = append(r.order, name)
	return nil
}

// Replace registers or overwrites t by name (useful for dynamic MCP refresh).
func (r *Registry) Replace(t Tool) error {
	if t == nil || t.Name() == "" {
		return fmt.Errorf("tool and tool name must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	name := t.Name()
	if _, exists := r.tools[name]; !exists {
		r.order = append(r.order, name)
	}
	r.tools[name] = t
	return nil
}

// Unregister removes a tool by name if present.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; !exists {
		return
	}
	delete(r.tools, name)
	r.order = slices.DeleteFunc(r.order, func(s string) bool { return s == name })
}

// Get looks up a tool by name.
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Names returns registered tool names in registration order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// Definitions returns agent.ToolDefinitions for every registered tool.
func (r *Registry) Definitions() []agent.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]agent.ToolDefinition, 0, len(r.order))
	for _, name := range r.order {
		if t, ok := r.tools[name]; ok {
			out = append(out, Definition(t))
		}
	}
	return out
}

// Select builds a new Registry containing only the requested tool names.
func (r *Registry) Select(names []string) (*Registry, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	selected := make([]Tool, 0, len(names))
	for _, name := range names {
		t, ok := r.tools[name]
		if !ok {
			return nil, fmt.Errorf("unknown tool: %q", name)
		}
		selected = append(selected, t)
	}
	return NewRegistry(selected...)
}

// DescribeCall produces a UI Display for call using the tool's Displayer if implemented.
func (r *Registry) DescribeCall(call agent.ToolCall) Display {
	t, ok := r.Get(call.Name)
	if !ok {
		return Display{Title: call.Name}
	}
	if d, ok := t.(Displayer); ok {
		return d.Display(json.RawMessage(call.Arguments))
	}
	return Display{Title: t.Name()}
}
