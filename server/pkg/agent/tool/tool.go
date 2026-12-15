// Package tool provides the domain-agnostic Tool contract, JSON Schema
// argument validation, concurrency-safe Registry, FileState stale-write
// protection, and bounded-concurrency/serial-write Scheduler with HITL
// ApprovalHook integration.
package tool

import (
	"context"
	"encoding/json"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// Result carries the structured execution output of a Tool invocation.
type Result struct {
	Content  string
	Parts    []agent.ContentPart
	Metadata map[string]any
	Outcome  agent.ToolOutcome
	Summary  string
}

// Display describes a compact human-readable title and summary for a tool call.
type Display struct {
	Title   string
	Summary string
}

// Tool is a domain-agnostic callable capability exposed to the Agent loop.
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
	ReadOnly() bool
	ConcurrentSafe() bool
	Timeout() time.Duration
	Execute(ctx context.Context, rawArgs json.RawMessage) (Result, error)
}

// PathTargeter may optionally be implemented by write/mutating tools so the
// Scheduler can acquire deterministic per-path locks when coordinating calls.
type PathTargeter interface {
	TargetPath(rawArgs json.RawMessage) string
}

// Displayer may optionally be implemented by tools to format compact UI labels.
type Displayer interface {
	Display(rawArgs json.RawMessage) Display
}

// Definition converts a Tool into an agent.ToolDefinition suitable for Providers.
func Definition(t Tool) agent.ToolDefinition {
	schema := t.Schema()
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return agent.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters:  schema,
	}
}

// IsParallelSafe reports whether t can safely execute concurrently with adjacent
// read-only calls inside a Scheduler batch.
func IsParallelSafe(t Tool) bool {
	return t != nil && t.ReadOnly() && t.ConcurrentSafe()
}
