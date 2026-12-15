// Package agent defines the domain-agnostic, self-developed Ello Agent runtime
// contracts shared across provider, tool, loop, compaction, skill, mcp, and
// builtin packages. By architectural rule (enforced by depguard),
// server/pkg/agent/** MUST NEVER import server/biz/**.
package agent

import (
	"context"
	"encoding/json"
	"strings"
)

// Role identifies the speaker of a conversation message.
type Role string

// Canonical conversation message roles.
const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// PartType identifies the kind of structured content part inside a Message.
type PartType string

// Supported structured content part types.
const (
	PartTypeText     PartType = "text"
	PartTypeImage    PartType = "image"
	PartTypeSnapshot PartType = "snapshot"
)

// ContentPart represents a single multimodal or structured content block.
type ContentPart struct {
	Type      PartType       `json:"type"`
	Text      string         `json:"text,omitempty"`
	MediaType string         `json:"media_type,omitempty"`
	Data      []byte         `json:"data,omitempty"`
	ImageURL  string         `json:"image_url,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// ToolCall represents a single model-initiated function/tool invocation.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolOutcome records the execution status of a tool message.
type ToolOutcome string

// Canonical tool execution outcomes.
const (
	OutcomeSuccess ToolOutcome = "success"
	OutcomeFailed  ToolOutcome = "failed"
	OutcomeRetry   ToolOutcome = "retry"
)

// Usage captures token accounting returned by a single model turn.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CachedTokens     int `json:"cached_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int `json:"reasoning_tokens,omitempty"`
}

// Total returns InputTokens + OutputTokens.
func (u Usage) Total() int {
	return u.InputTokens + u.OutputTokens
}

// UsageTotals aggregates cumulative token, request, and tool-call statistics
// across a multi-turn agent run.
type UsageTotals struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CachedTokens     int `json:"cached_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int `json:"reasoning_tokens,omitempty"`
	Requests         int `json:"requests"`
	ToolCalls        int `json:"tool_calls"`
}

// Add merges a single turn's Usage along with incremental request and tool-call counts.
func (t UsageTotals) Add(u *Usage, requests, toolCalls int) UsageTotals {
	next := t
	if u != nil {
		next.InputTokens += u.InputTokens
		next.OutputTokens += u.OutputTokens
		next.CachedTokens += u.CachedTokens
		next.CacheWriteTokens += u.CacheWriteTokens
		next.ReasoningTokens += u.ReasoningTokens
	}
	next.Requests += requests
	next.ToolCalls += toolCalls
	return next
}

// TotalTokens returns cumulative input plus output tokens.
func (t UsageTotals) TotalTokens() int {
	return t.InputTokens + t.OutputTokens
}

// Message represents a domain-agnostic conversation item exchanged with a Provider.
type Message struct {
	ID               string         `json:"id,omitempty"`
	RunID            string         `json:"run_id,omitempty"`
	Role             Role           `json:"role"`
	Content          string         `json:"content,omitempty"`
	Reasoning        string         `json:"reasoning,omitempty"`
	EncryptedReason  string         `json:"encrypted_reasoning,omitempty"`
	Parts            []ContentPart  `json:"parts,omitempty"`
	ToolCalls        []ToolCall     `json:"tool_calls,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
	ToolName         string         `json:"tool_name,omitempty"`
	Outcome          ToolOutcome    `json:"outcome,omitempty"`
	ResponseID       string         `json:"response_id,omitempty"`
	Model            string         `json:"model,omitempty"`
	Usage            *Usage         `json:"usage,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
}

// NewSystemMessage creates a system instruction message.
func NewSystemMessage(content string) Message {
	return Message{Role: RoleSystem, Content: content}
}

// NewUserMessage creates a user turn message.
func NewUserMessage(content string) Message {
	return Message{Role: RoleUser, Content: content}
}

// NewAssistantMessage creates an assistant turn message with optional tool calls.
func NewAssistantMessage(content string, calls ...ToolCall) Message {
	return Message{Role: RoleAssistant, Content: content, ToolCalls: calls}
}

// NewToolMessage creates a tool execution result message paired to callID.
func NewToolMessage(callID, toolName, content string, outcome ToolOutcome, meta map[string]any) Message {
	return Message{
		Role:       RoleTool,
		ToolCallID: callID,
		ToolName:   toolName,
		Content:    content,
		Outcome:    outcome,
		Metadata:   meta,
	}
}

// Text returns the concatenated plain text content of m across Content and Parts.
func (m Message) Text() string {
	if len(m.Parts) == 0 {
		return m.Content
	}
	var sb strings.Builder
	if m.Content != "" {
		sb.WriteString(m.Content)
	}
	for _, p := range m.Parts {
		if p.Type == PartTypeText && p.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// WithContent returns a shallow copy of m with replaced plain text content and cleared parts.
func (m Message) WithContent(content string) Message {
	next := m
	next.Content = content
	next.Parts = nil
	return next
}

// WithParts returns a shallow copy of m with replaced structured content parts.
func (m Message) WithParts(parts []ContentPart) Message {
	next := m
	next.Content = ""
	next.Parts = parts
	return next
}

// ToolDefinition describes a callable tool schema advertised to a model Provider.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// CacheControl configures provider-native prompt caching directives.
type CacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

// StreamRequest encapsulates all inputs for a single streaming model call.
type StreamRequest struct {
	Model           string            `json:"model"`
	Messages        []Message         `json:"messages"`
	Tools           []ToolDefinition  `json:"tools,omitempty"`
	MaxOutputTokens int               `json:"max_output_tokens,omitempty"`
	Temperature     *float64          `json:"temperature,omitempty"`
	TopP            *float64          `json:"top_p,omitempty"`
	ReasoningEffort string            `json:"reasoning_effort,omitempty"`
	PromptCacheKey  string            `json:"prompt_cache_key,omitempty"`
	ToolChoice      string            `json:"tool_choice,omitempty"`
	CacheControl    *CacheControl     `json:"cache_control,omitempty"`
	ExtraHeaders    map[string]string `json:"extra_headers,omitempty"`
}

// ToolCallDelta represents an incremental fragment of a streamed tool call.
type ToolCallDelta struct {
	Index          int    `json:"index"`
	ID             string `json:"id,omitempty"`
	Name           string `json:"name,omitempty"`
	ArgumentsDelta string `json:"arguments_delta,omitempty"`
}

// StopReason normalizes why a model turn stopped generating.
type StopReason string

// Normalized model generation stop reasons.
const (
	StopReasonEndTurn         StopReason = "end_turn"
	StopReasonToolUse         StopReason = "tool_use"
	StopReasonMaxOutputTokens StopReason = "max_output_tokens"
	StopReasonStopSequence    StopReason = "stop_sequence"
	StopReasonContentFilter   StopReason = "content_filter"
)

// StreamDelta represents a single incremental chunk emitted by a model Provider.
type StreamDelta struct {
	TextDelta     string         `json:"text_delta,omitempty"`
	ThinkingDelta string         `json:"thinking_delta,omitempty"`
	ToolCallDelta *ToolCallDelta `json:"tool_call_delta,omitempty"`
	Usage         *Usage         `json:"usage,omitempty"`
	StopReason    StopReason     `json:"stop_reason,omitempty"`
	ResponseID    string         `json:"response_id,omitempty"`
	Model         string         `json:"model,omitempty"`
	Done          bool           `json:"done,omitempty"`
	Err           error          `json:"-"`
}

// Provider abstracts streaming LLM inference over first-party Go SDKs
// (OpenAI, Anthropic, Gemini) without coupling to business entities.
type Provider interface {
	Stream(ctx context.Context, req StreamRequest) (<-chan StreamDelta, error)
}

// ApprovalAction classifies the decision returned by an ApprovalHook.
type ApprovalAction string

// Supported HITL approval outcomes.
const (
	ApprovalAllow  ApprovalAction = "allow"
	ApprovalDeny   ApprovalAction = "deny"
	ApprovalModify ApprovalAction = "modify"
)

// ApprovalRequest describes a pending tool call awaiting human/policy approval.
type ApprovalRequest struct {
	RunID     string          `json:"run_id,omitempty"`
	CallID    string          `json:"call_id"`
	ToolName  string          `json:"tool_name"`
	Arguments json.RawMessage `json:"arguments"`
	ReadOnly  bool            `json:"read_only"`
}

// ApprovalDecision carries the outcome of an ApprovalHook evaluation.
type ApprovalDecision struct {
	Action            ApprovalAction  `json:"action"`
	Reason            string          `json:"reason,omitempty"`
	ModifiedArguments json.RawMessage `json:"modified_arguments,omitempty"`
}

// ApprovalHook allows upper layers (e.g., biz/service/harness) to suspend and
// resume tool execution for human-in-the-loop approval or policy gating without
// coupling pkg/agent to business models.
type ApprovalHook interface {
	Approve(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

// ApprovalHookFunc adapts a plain function to the ApprovalHook interface.
type ApprovalHookFunc func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)

// Approve delegates to f.
func (f ApprovalHookFunc) Approve(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	return f(ctx, req)
}

// SecretRedactor scrubs sensitive values from text outputs (satisfied directly
// by *eventbus.SecretRedactor).
type SecretRedactor interface {
	RedactText(text string, extraSecrets ...string) string
}
