// Package agent defines the domain-agnostic, self-developed Ello Agent runtime
// contracts. By architectural rule (enforced by depguard), server/pkg/agent/**
// MUST NEVER import server/biz/**.
package agent

import "context"

// Role identifies the speaker of a model conversation message.
type Role string

// Canonical conversation message roles.
const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message represents a domain-agnostic conversation turn passed to a Provider.
type Message struct {
	Role    Role
	Content string
}

// StreamDelta represents a single incremental chunk emitted by a model Provider.
type StreamDelta struct {
	TextDelta     string
	ThinkingDelta string
	Done          bool
}

// Provider abstracts streaming LLM inference over first-party SDKs (OpenAI,
// Anthropic, Gemini) without coupling to Ello control-plane business entities.
type Provider interface {
	Stream(ctx context.Context, messages []Message) (<-chan StreamDelta, error)
}

// Tool describes a single domain-agnostic callable capability exposed to the
// Agent loop.
type Tool interface {
	Name() string
	Description() string
	Execute(ctx context.Context, rawArgs []byte) ([]byte, error)
}
