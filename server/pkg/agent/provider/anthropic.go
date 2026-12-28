package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	defaultAnthropicMaxTokens  = 4096
	minAnthropicThinkingBudget = 1024
)

// AnthropicConfig configures the official anthropic-sdk-go/v2 streaming adapter.
type AnthropicConfig struct {
	APIKey          string
	BaseURL         string
	DefaultModel    string
	DefaultMaxToken int
	ExtraHeaders    map[string]string
	HTTPClient      *http.Client
}

// AnthropicProvider adapts github.com/anthropics/anthropic-sdk-go/v2 with
// streaming deltas, Extended Thinking, Tool Use, and Prompt Caching support.
type AnthropicProvider struct {
	client          anthropic.Client
	defaultModel    string
	defaultMaxToken int
	apiKey          string
}

// NewAnthropicProvider constructs an AnthropicProvider without reading ambient
// environment credentials unless explicitly provided via cfg.APIKey.
func NewAnthropicProvider(cfg AnthropicConfig) *AnthropicProvider {
	opts := []option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithMaxRetries(0),
	}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	} else {
		opts = append(opts, option.WithAPIKey("unused"))
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		opts = append(opts, option.WithBaseURL(strings.TrimSpace(cfg.BaseURL)))
	}
	if cfg.HTTPClient != nil {
		opts = append(opts, option.WithHTTPClient(cfg.HTTPClient))
	}
	for _, k := range sortedHeaderKeys(cfg.ExtraHeaders) {
		opts = append(opts, option.WithHeader(k, cfg.ExtraHeaders[k]))
	}
	maxTok := cfg.DefaultMaxToken
	if maxTok <= 0 {
		maxTok = defaultAnthropicMaxTokens
	}
	return &AnthropicProvider{
		client:          anthropic.NewClient(opts...),
		defaultModel:    cfg.DefaultModel,
		defaultMaxToken: maxTok,
		apiKey:          cfg.APIKey,
	}
}

// Stream opens a streaming Anthropic Messages request and emits normalized deltas.
func (p *AnthropicProvider) Stream(ctx context.Context, req agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	model := req.Model
	if model == "" {
		model = p.defaultModel
	}
	if model == "" {
		return nil, agent.NewError(agent.ErrKindConfig, "anthropic model must not be empty")
	}
	params := buildAnthropicParams(model, p.defaultMaxToken, req)
	var reqOpts []option.RequestOption
	if req.Temperature != nil {
		reqOpts = append(reqOpts, option.WithJSONSet("temperature", *req.Temperature))
	}
	if req.TopP != nil {
		reqOpts = append(reqOpts, option.WithJSONSet("top_p", *req.TopP))
	}
	for _, k := range sortedHeaderKeys(req.ExtraHeaders) {
		reqOpts = append(reqOpts, option.WithHeader(k, req.ExtraHeaders[k]))
	}
	stream := p.client.Messages.NewStreaming(ctx, params, reqOpts...)
	ch := make(chan agent.StreamDelta, 32)
	gopool.CtxGo(ctx, func() {
		defer close(ch)
		defer func() { _ = stream.Close() }()
		p.pumpStream(ctx, stream, ch)
	})
	return ch, nil
}

func (p *AnthropicProvider) pumpStream(
	ctx context.Context,
	stream interface {
		Next() bool
		Current() anthropic.MessageStreamEventUnion
		Err() error
	},
	ch chan<- agent.StreamDelta,
) {
	var state anthropicStreamState
	for stream.Next() {
		if !state.handleEvent(ctx, stream.Current(), ch) {
			return
		}
	}
	if err := stream.Err(); err != nil {
		sendDelta(ctx, ch, agent.StreamDelta{Err: ClassifyError(err, p.apiKey)})
		return
	}
	var usagePtr *agent.Usage
	if state.hasUsage {
		u := state.usage
		usagePtr = &u
	}
	sendDelta(ctx, ch, agent.StreamDelta{
		Usage:      usagePtr,
		StopReason: state.stopReason,
		ResponseID: state.respID,
		Model:      state.respModel,
		Done:       true,
	})
}

type anthropicStreamState struct {
	respID     string
	respModel  string
	usage      agent.Usage
	hasUsage   bool
	stopReason agent.StopReason
	toolIdx    int
	blockTool  map[int64]int
}

func (s *anthropicStreamState) handleEvent(
	ctx context.Context,
	ev anthropic.MessageStreamEventUnion,
	ch chan<- agent.StreamDelta,
) bool {
	switch variant := ev.AsAny().(type) {
	case anthropic.MessageStartEvent:
		s.respID = variant.Message.ID
		s.respModel = string(variant.Message.Model)
		s.usage.InputTokens = int(variant.Message.Usage.InputTokens)
		s.usage.CachedTokens = int(variant.Message.Usage.CacheReadInputTokens)
		s.usage.CacheWriteTokens = int(variant.Message.Usage.CacheCreationInputTokens)
		s.hasUsage = true
	case anthropic.ContentBlockStartEvent:
		if variant.ContentBlock.Type == "tool_use" {
			if s.blockTool == nil {
				s.blockTool = make(map[int64]int, 4)
			}
			idx := s.toolIdx
			s.toolIdx++
			s.blockTool[variant.Index] = idx
			return sendDelta(ctx, ch, agent.StreamDelta{
				ToolCallDelta: &agent.ToolCallDelta{
					Index: idx,
					ID:    variant.ContentBlock.ID,
					Name:  variant.ContentBlock.Name,
				},
			})
		}
	case anthropic.ContentBlockDeltaEvent:
		return s.handleBlockDelta(ctx, variant, ch)
	case anthropic.MessageDeltaEvent:
		s.usage.OutputTokens = int(variant.Usage.OutputTokens)
		s.hasUsage = true
		s.stopReason = mapAnthropicStopReason(string(variant.Delta.StopReason))
	}
	return true
}

func (s *anthropicStreamState) handleBlockDelta(
	ctx context.Context,
	ev anthropic.ContentBlockDeltaEvent,
	ch chan<- agent.StreamDelta,
) bool {
	switch delta := ev.Delta.AsAny().(type) {
	case anthropic.TextDelta:
		if delta.Text != "" {
			return sendDelta(ctx, ch, agent.StreamDelta{TextDelta: delta.Text})
		}
	case anthropic.ThinkingDelta:
		if delta.Thinking != "" {
			return sendDelta(ctx, ch, agent.StreamDelta{ThinkingDelta: delta.Thinking})
		}
	case anthropic.InputJSONDelta:
		if delta.PartialJSON != "" {
			idx := s.blockTool[ev.Index]
			return sendDelta(ctx, ch, agent.StreamDelta{
				ToolCallDelta: &agent.ToolCallDelta{
					Index:          idx,
					ArgumentsDelta: delta.PartialJSON,
				},
			})
		}
	}
	return true
}

func buildAnthropicParams(model string, defaultMax int, req agent.StreamRequest) anthropic.MessageNewParams {
	maxTokens := req.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = defaultMax
	}
	sysBlocks, messages := mapAnthropicMessages(req.Messages, req.CacheControl)
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: int64(maxTokens),
		Messages:  messages,
	}
	if len(sysBlocks) > 0 {
		params.System = sysBlocks
	}
	if req.CacheControl != nil {
		params.CacheControl = buildAnthropicCacheControl(req.CacheControl)
	}
	if budget := thinkingBudgetTokens(req.ReasoningEffort, maxTokens); budget > 0 {
		params.Thinking = anthropic.ThinkingConfigParamOfEnabled(int64(budget))
	}
	if len(req.Tools) > 0 {
		params.Tools = mapAnthropicTools(req.Tools, req.CacheControl)
	}
	return params
}

func mapAnthropicMessages(
	msgs []agent.Message,
	cache *agent.CacheControl,
) ([]anthropic.TextBlockParam, []anthropic.MessageParam) {
	var sys []anthropic.TextBlockParam
	out := make([]anthropic.MessageParam, 0, len(msgs))
	var pendingUser []anthropic.ContentBlockParamUnion

	flushUser := func() {
		if len(pendingUser) == 0 {
			return
		}
		out = append(out, anthropic.NewUserMessage(pendingUser...))
		pendingUser = nil
	}

	for _, m := range msgs {
		switch m.Role {
		case agent.RoleSystem:
			if t := m.Text(); t != "" {
				block := anthropic.TextBlockParam{Text: t}
				if cache != nil {
					block.CacheControl = buildAnthropicCacheControl(cache)
				}
				sys = append(sys, block)
			}
		case agent.RoleUser:
			pendingUser = append(pendingUser, mapAnthropicUserBlocks(m)...)
		case agent.RoleTool:
			pendingUser = append(pendingUser, mapAnthropicToolResultBlock(m))
		case agent.RoleAssistant:
			flushUser()
			out = append(out, mapAnthropicAssistantMessage(m))
		}
	}
	flushUser()
	return sys, out
}

func mapAnthropicUserBlocks(m agent.Message) []anthropic.ContentBlockParamUnion {
	blocks := make([]anthropic.ContentBlockParamUnion, 0, 1+len(m.Parts))
	if m.Content != "" && !partsContainText(m.Parts, m.Content) {
		blocks = append(blocks, anthropic.NewTextBlock(m.Content))
	}
	for _, p := range m.Parts {
		switch p.Type {
		case agent.PartTypeText:
			if p.Text != "" {
				blocks = append(blocks, anthropic.NewTextBlock(p.Text))
			}
		case agent.PartTypeImage:
			if img, ok := buildAnthropicImageBlock(p); ok {
				blocks = append(blocks, anthropic.ContentBlockParamUnion{OfImage: &img})
			}
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, anthropic.NewTextBlock(""))
	}
	return blocks
}

func mapAnthropicToolResultBlock(m agent.Message) anthropic.ContentBlockParamUnion {
	isErr := m.Outcome == agent.OutcomeFailed || m.Outcome == agent.OutcomeRetry
	if !messageHasImageParts(m) {
		return anthropic.NewToolResultBlock(m.ToolCallID, m.Text(), isErr)
	}
	content := make([]anthropic.ToolResultBlockParamContentUnion, 0, 1+len(m.Parts))
	if m.Content != "" && !partsContainText(m.Parts, m.Content) {
		content = append(content, anthropic.ToolResultBlockParamContentUnion{
			OfText: &anthropic.TextBlockParam{Text: m.Content},
		})
	}
	for _, p := range m.Parts {
		switch p.Type {
		case agent.PartTypeText:
			if p.Text != "" {
				content = append(content, anthropic.ToolResultBlockParamContentUnion{
					OfText: &anthropic.TextBlockParam{Text: p.Text},
				})
			}
		case agent.PartTypeImage:
			if img, ok := buildAnthropicImageBlock(p); ok {
				content = append(content, anthropic.ToolResultBlockParamContentUnion{OfImage: &img})
			}
		}
	}
	return anthropic.ContentBlockParamUnion{
		OfToolResult: &anthropic.ToolResultBlockParam{
			ToolUseID: m.ToolCallID,
			IsError:   param.NewOpt(isErr),
			Content:   content,
		},
	}
}

func buildAnthropicImageBlock(p agent.ContentPart) (anthropic.ImageBlockParam, bool) {
	if len(p.Data) > 0 {
		mediaType := p.MediaType
		if mediaType == "" {
			mediaType = "image/png"
		}
		encoded := base64.StdEncoding.EncodeToString(p.Data)
		return anthropic.ImageBlockParam{
			Source: anthropic.ImageBlockParamSourceUnion{
				OfBase64: &anthropic.Base64ImageSourceParam{
					Data:      encoded,
					MediaType: anthropic.Base64ImageSourceMediaType(mediaType),
				},
			},
		}, true
	}
	if strings.TrimSpace(p.ImageURL) != "" {
		return anthropic.ImageBlockParam{
			Source: anthropic.ImageBlockParamSourceUnion{
				OfURL: &anthropic.URLImageSourceParam{URL: strings.TrimSpace(p.ImageURL)},
			},
		}, true
	}
	return anthropic.ImageBlockParam{}, false
}

func mapAnthropicAssistantMessage(m agent.Message) anthropic.MessageParam {
	blocks := make([]anthropic.ContentBlockParamUnion, 0, 1+len(m.ToolCalls))
	if t := m.Text(); t != "" {
		blocks = append(blocks, anthropic.NewTextBlock(t))
	}
	for _, tc := range m.ToolCalls {
		var input any = map[string]any{}
		if strings.TrimSpace(tc.Arguments) != "" {
			var parsed any
			if err := json.Unmarshal([]byte(tc.Arguments), &parsed); err == nil {
				input = parsed
			}
		}
		blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, input, tc.Name))
	}
	return anthropic.NewAssistantMessage(blocks...)
}

func mapAnthropicTools(defs []agent.ToolDefinition, cache *agent.CacheControl) []anthropic.ToolUnionParam {
	out := make([]anthropic.ToolUnionParam, 0, len(defs))
	for i, def := range defs {
		tp := &anthropic.ToolParam{
			Name:        def.Name,
			Description: param.NewOpt(def.Description),
			InputSchema: parseAnthropicInputSchema(def.Parameters),
		}
		if cache != nil && i == len(defs)-1 {
			tp.CacheControl = buildAnthropicCacheControl(cache)
		}
		out = append(out, anthropic.ToolUnionParam{OfTool: tp})
	}
	return out
}

func parseAnthropicInputSchema(rawBytes json.RawMessage) anthropic.ToolInputSchemaParam {
	schema := anthropic.ToolInputSchemaParam{}
	if len(rawBytes) == 0 {
		return schema
	}
	var raw map[string]any
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		return schema
	}
	if props, ok := raw["properties"]; ok {
		schema.Properties = props
	}
	if reqFields, ok := raw["required"].([]any); ok {
		schema.Required = extractStringSlice(reqFields)
	}
	extra := make(map[string]any)
	for k, v := range raw {
		if k == "type" || k == "properties" || k == "required" {
			continue
		}
		extra[k] = v
	}
	if len(extra) > 0 {
		schema.ExtraFields = extra
	}
	return schema
}

func sortedHeaderKeys(headers map[string]string) []string {
	if len(headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func extractStringSlice(items []any) []string {
	out := make([]string, 0, len(items))
	for _, rf := range items {
		if s, ok := rf.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func buildAnthropicCacheControl(c *agent.CacheControl) anthropic.CacheControlEphemeralParam {
	cc := anthropic.NewCacheControlEphemeralParam()
	if c != nil && c.TTL != "" {
		cc.TTL = anthropic.CacheControlEphemeralTTL(c.TTL)
	}
	return cc
}

// thinkingBudgetTokens computes an Anthropic Extended Thinking token budget that
// strictly satisfies 1024 <= budget < maxTokens. When maxTokens <= 1024, thinking
// is disabled (returns 0) so the adapter never emits an invalid HTTP 400 request.
func thinkingBudgetTokens(effort string, maxTokens int) int {
	if maxTokens <= minAnthropicThinkingBudget {
		return 0
	}
	var target int
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "none":
		return 0
	case "minimal", "low":
		target = min(2048, max(minAnthropicThinkingBudget, maxTokens/4))
	case "medium":
		target = min(4096, max(minAnthropicThinkingBudget, maxTokens/2))
	default:
		target = min(8192, max(minAnthropicThinkingBudget, maxTokens-minAnthropicThinkingBudget))
	}
	budget := min(target, maxTokens-1)
	if budget < minAnthropicThinkingBudget {
		return 0
	}
	return budget
}

func mapAnthropicStopReason(reason string) agent.StopReason {
	switch reason {
	case "tool_use":
		return agent.StopReasonToolUse
	case "max_tokens":
		return agent.StopReasonMaxOutputTokens
	case "stop_sequence":
		return agent.StopReasonStopSequence
	default:
		return agent.StopReasonEndTurn
	}
}
