package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// OpenAIConfig configures the official openai-go/v3 streaming adapter.
type OpenAIConfig struct {
	APIKey          string
	BaseURL         string
	DefaultModel    string
	ExtraHeaders    map[string]string
	UseResponsesAPI bool
	HTTPClient      *http.Client
}

// OpenAIProvider adapts github.com/openai/openai-go/v3 for both OpenAI
// Chat Completions (including OpenAI-compatible BaseURLs such as Kimi,
// DeepSeek, and ZAI) and OpenAI Responses API streaming.
type OpenAIProvider struct {
	client          openai.Client
	defaultModel    string
	apiKey          string
	extraHeaders    map[string]string
	useResponsesAPI bool
}

// NewOpenAIProvider constructs an OpenAIProvider with retries disabled in the
// SDK so RetryPolicy remains the single retry authority.
func NewOpenAIProvider(cfg OpenAIConfig) *OpenAIProvider {
	opts := []option.RequestOption{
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
	for k, v := range cfg.ExtraHeaders {
		opts = append(opts, option.WithHeader(k, v))
	}
	return &OpenAIProvider{
		client:          openai.NewClient(opts...),
		defaultModel:    cfg.DefaultModel,
		apiKey:          cfg.APIKey,
		extraHeaders:    cloneStringMap(cfg.ExtraHeaders),
		useResponsesAPI: cfg.UseResponsesAPI,
	}
}

// Stream opens a streaming completion or responses request and returns a channel
// of normalized agent.StreamDelta chunks.
func (p *OpenAIProvider) Stream(ctx context.Context, req agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	model := req.Model
	if model == "" {
		model = p.defaultModel
	}
	if model == "" {
		return nil, agent.NewError(agent.ErrKindConfig, "openai model must not be empty")
	}
	reqOpts := p.requestOptions(req)
	if p.useResponsesAPI {
		return p.streamResponses(ctx, model, req, reqOpts)
	}
	return p.streamChat(ctx, model, req, reqOpts)
}

func (p *OpenAIProvider) requestOptions(req agent.StreamRequest) []option.RequestOption {
	var opts []option.RequestOption
	for k, v := range req.ExtraHeaders {
		opts = append(opts, option.WithHeader(k, v))
	}
	return opts
}

func (p *OpenAIProvider) streamChat(
	ctx context.Context,
	model string,
	req agent.StreamRequest,
	reqOpts []option.RequestOption,
) (<-chan agent.StreamDelta, error) {
	params := buildOpenAIChatParams(model, req)
	stream := p.client.Chat.Completions.NewStreaming(ctx, params, reqOpts...)
	ch := make(chan agent.StreamDelta, 32)
	gopool.CtxGo(ctx, func() {
		defer close(ch)
		defer func() { _ = stream.Close() }()
		p.pumpChatStream(ctx, stream, ch)
	})
	return ch, nil
}

func (p *OpenAIProvider) pumpChatStream(
	ctx context.Context,
	stream interface {
		Next() bool
		Current() openai.ChatCompletionChunk
		Err() error
	},
	ch chan<- agent.StreamDelta,
) {
	var lastUsage *agent.Usage
	var stopReason agent.StopReason
	var respID, respModel string

	for stream.Next() {
		chunk := stream.Current()
		if chunk.ID != "" {
			respID = chunk.ID
		}
		if chunk.Model != "" {
			respModel = chunk.Model
		}
		if chunk.Usage.TotalTokens > 0 || chunk.Usage.PromptTokens > 0 || chunk.Usage.CompletionTokens > 0 {
			u := mapOpenAIChatUsage(chunk.Usage)
			lastUsage = &u
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				stopReason = mapOpenAIFinishReason(choice.FinishReason)
			}
			if !emitOpenAIChoiceDelta(ctx, choice.Delta, ch) {
				return
			}
		}
	}
	if err := stream.Err(); err != nil {
		sendDelta(ctx, ch, agent.StreamDelta{Err: ClassifyError(err, p.apiKey)})
		return
	}
	sendDelta(ctx, ch, agent.StreamDelta{
		Usage:      lastUsage,
		StopReason: stopReason,
		ResponseID: respID,
		Model:      respModel,
		Done:       true,
	})
}

func emitOpenAIChoiceDelta(ctx context.Context, delta openai.ChatCompletionChunkChoiceDelta, ch chan<- agent.StreamDelta) bool {
	if thinking := extractOpenAIReasoningDelta(delta); thinking != "" {
		if !sendDelta(ctx, ch, agent.StreamDelta{ThinkingDelta: thinking}) {
			return false
		}
	}
	if delta.Content != "" {
		if !sendDelta(ctx, ch, agent.StreamDelta{TextDelta: delta.Content}) {
			return false
		}
	}
	for _, tc := range delta.ToolCalls {
		if !sendDelta(ctx, ch, agent.StreamDelta{
			ToolCallDelta: &agent.ToolCallDelta{
				Index:          int(tc.Index),
				ID:             tc.ID,
				Name:           tc.Function.Name,
				ArgumentsDelta: tc.Function.Arguments,
			},
		}) {
			return false
		}
	}
	return true
}

func extractOpenAIReasoningDelta(delta openai.ChatCompletionChunkChoiceDelta) string {
	for _, key := range []string{"reasoning_content", "reasoning"} {
		field, ok := delta.JSON.ExtraFields[key]
		if !ok || !field.Valid() {
			continue
		}
		var text string
		if err := json.Unmarshal([]byte(field.Raw()), &text); err == nil && text != "" {
			return text
		}
	}
	raw := delta.RawJSON()
	if raw == "" || (!strings.Contains(raw, "reasoning_content") && !strings.Contains(raw, `"reasoning"`)) {
		return ""
	}
	var extra struct {
		ReasoningContent string `json:"reasoning_content"`
		Reasoning        string `json:"reasoning"`
	}
	if err := json.Unmarshal([]byte(raw), &extra); err == nil {
		if extra.ReasoningContent != "" {
			return extra.ReasoningContent
		}
		return extra.Reasoning
	}
	return ""
}

func buildOpenAIChatParams(model string, req agent.StreamRequest) openai.ChatCompletionNewParams {
	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(model),
		Messages: mapOpenAIChatMessages(req.Messages),
		StreamOptions: openai.ChatCompletionStreamOptionsParam{
			IncludeUsage: param.NewOpt(true),
		},
	}
	if req.MaxOutputTokens > 0 {
		params.MaxCompletionTokens = param.NewOpt(int64(req.MaxOutputTokens))
	}
	if req.Temperature != nil {
		params.Temperature = param.NewOpt(*req.Temperature)
	}
	if req.TopP != nil {
		params.TopP = param.NewOpt(*req.TopP)
	}
	if req.PromptCacheKey != "" {
		params.PromptCacheKey = param.NewOpt(req.PromptCacheKey)
	}
	if req.ReasoningEffort != "" && req.ReasoningEffort != "none" {
		params.ReasoningEffort = shared.ReasoningEffort(req.ReasoningEffort)
	}
	if len(req.Tools) > 0 {
		params.Tools = mapOpenAIChatTools(req.Tools)
	}
	if req.ToolChoice != "" && (len(req.Tools) > 0 || req.ToolChoice == "none") {
		params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{
			OfAuto: param.NewOpt(req.ToolChoice),
		}
	}
	return params
}

func mapOpenAIChatMessages(msgs []agent.Message) []openai.ChatCompletionMessageParamUnion {
	out := make([]openai.ChatCompletionMessageParamUnion, 0, len(msgs))
	var pendingToolImages []openai.ChatCompletionContentPartUnionParam

	flushToolImages := func() {
		if len(pendingToolImages) == 0 {
			return
		}
		out = append(out, openai.UserMessage(pendingToolImages))
		pendingToolImages = nil
	}

	for _, m := range msgs {
		if m.Role != agent.RoleTool {
			flushToolImages()
		}
		switch m.Role {
		case agent.RoleSystem:
			out = append(out, openai.SystemMessage(m.Text()))
		case agent.RoleUser:
			out = append(out, mapOpenAIChatUserMessage(m))
		case agent.RoleAssistant:
			out = append(out, mapOpenAIAssistantMessage(m))
		case agent.RoleTool:
			out = append(out, openai.ToolMessage(m.Text(), m.ToolCallID))
			if messageHasImageParts(m) {
				pendingToolImages = append(pendingToolImages, extractOpenAIChatImageParts(m)...)
			}
		}
	}
	flushToolImages()
	return out
}

func mapOpenAIChatUserMessage(m agent.Message) openai.ChatCompletionMessageParamUnion {
	if !messageHasImageParts(m) {
		return openai.UserMessage(m.Text())
	}
	parts := make([]openai.ChatCompletionContentPartUnionParam, 0, 1+len(m.Parts))
	if m.Content != "" && !partsContainText(m.Parts, m.Content) {
		parts = append(parts, openai.TextContentPart(m.Content))
	}
	for _, p := range m.Parts {
		switch p.Type {
		case agent.PartTypeText:
			if p.Text != "" {
				parts = append(parts, openai.TextContentPart(p.Text))
			}
		case agent.PartTypeImage:
			if imgURL := partImageDataURL(p); imgURL != "" {
				parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
					URL: imgURL,
				}))
			}
		}
	}
	if len(parts) == 0 {
		return openai.UserMessage("")
	}
	return openai.UserMessage(parts)
}

func extractOpenAIChatImageParts(m agent.Message) []openai.ChatCompletionContentPartUnionParam {
	var parts []openai.ChatCompletionContentPartUnionParam
	for _, p := range m.Parts {
		if p.Type != agent.PartTypeImage {
			continue
		}
		if imgURL := partImageDataURL(p); imgURL != "" {
			parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
				URL: imgURL,
			}))
		}
	}
	return parts
}

func messageHasImageParts(m agent.Message) bool {
	for _, p := range m.Parts {
		if p.Type == agent.PartTypeImage && (len(p.Data) > 0 || strings.TrimSpace(p.ImageURL) != "") {
			return true
		}
	}
	return false
}

func partsContainText(parts []agent.ContentPart, text string) bool {
	for _, p := range parts {
		if p.Type == agent.PartTypeText && p.Text == text {
			return true
		}
	}
	return false
}

func partImageDataURL(p agent.ContentPart) string {
	if len(p.Data) > 0 {
		mediaType := p.MediaType
		if mediaType == "" {
			mediaType = "image/png"
		}
		return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
	}
	return strings.TrimSpace(p.ImageURL)
}

func mapOpenAIAssistantMessage(m agent.Message) openai.ChatCompletionMessageParamUnion {
	msg := &openai.ChatCompletionAssistantMessageParam{}
	if text := m.Text(); text != "" {
		msg.Content.OfString = param.NewOpt(text)
	}
	if len(m.ToolCalls) > 0 {
		calls := make([]openai.ChatCompletionMessageToolCallUnionParam, 0, len(m.ToolCalls))
		for _, tc := range m.ToolCalls {
			args := tc.Arguments
			if args == "" {
				args = "{}"
			}
			calls = append(calls, openai.ChatCompletionMessageToolCallUnionParam{
				OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
					ID: tc.ID,
					Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
						Name:      tc.Name,
						Arguments: args,
					},
				},
			})
		}
		msg.ToolCalls = calls
	}
	return openai.ChatCompletionMessageParamUnion{OfAssistant: msg}
}

func mapOpenAIChatTools(defs []agent.ToolDefinition) []openai.ChatCompletionToolUnionParam {
	out := make([]openai.ChatCompletionToolUnionParam, 0, len(defs))
	for _, def := range defs {
		var schemaMap shared.FunctionParameters
		if len(def.Parameters) > 0 {
			_ = json.Unmarshal(def.Parameters, &schemaMap)
		}
		if schemaMap == nil {
			schemaMap = shared.FunctionParameters{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        def.Name,
			Description: param.NewOpt(def.Description),
			Parameters:  schemaMap,
		}))
	}
	return out
}

func mapOpenAIChatUsage(u openai.CompletionUsage) agent.Usage {
	return agent.Usage{
		InputTokens:     int(u.PromptTokens),
		OutputTokens:    int(u.CompletionTokens),
		CachedTokens:    int(u.PromptTokensDetails.CachedTokens),
		ReasoningTokens: int(u.CompletionTokensDetails.ReasoningTokens),
	}
}

func mapOpenAIFinishReason(reason string) agent.StopReason {
	switch reason {
	case "tool_calls", "function_call":
		return agent.StopReasonToolUse
	case "length":
		return agent.StopReasonMaxOutputTokens
	case "content_filter":
		return agent.StopReasonContentFilter
	default:
		return agent.StopReasonEndTurn
	}
}

func (p *OpenAIProvider) streamResponses(
	ctx context.Context,
	model string,
	req agent.StreamRequest,
	reqOpts []option.RequestOption,
) (<-chan agent.StreamDelta, error) {
	params := buildOpenAIResponsesParams(model, req)
	stream := p.client.Responses.NewStreaming(ctx, params, reqOpts...)
	ch := make(chan agent.StreamDelta, 32)
	gopool.CtxGo(ctx, func() {
		defer close(ch)
		defer func() { _ = stream.Close() }()
		p.pumpResponsesStream(ctx, stream, ch)
	})
	return ch, nil
}

func (p *OpenAIProvider) pumpResponsesStream(
	ctx context.Context,
	stream interface {
		Next() bool
		Current() responses.ResponseStreamEventUnion
		Err() error
	},
	ch chan<- agent.StreamDelta,
) {
	var respID, respModel string
	var lastUsage *agent.Usage
	var stopReason agent.StopReason

	for stream.Next() {
		ev := stream.Current()
		if !handleOpenAIResponseEvent(ctx, ev, p.apiKey, ch, &respID, &respModel, &lastUsage, &stopReason) {
			return
		}
	}
	if err := stream.Err(); err != nil {
		sendDelta(ctx, ch, agent.StreamDelta{Err: ClassifyError(err, p.apiKey)})
		return
	}
	sendDelta(ctx, ch, agent.StreamDelta{
		Usage:      lastUsage,
		StopReason: stopReason,
		ResponseID: respID,
		Model:      respModel,
		Done:       true,
	})
}

func handleOpenAIResponseEvent(
	ctx context.Context,
	ev responses.ResponseStreamEventUnion,
	apiKey string,
	ch chan<- agent.StreamDelta,
	respID, respModel *string,
	lastUsage **agent.Usage,
	stopReason *agent.StopReason,
) bool {
	switch ev.Type {
	case "response.output_text.delta":
		if ev.Delta != "" {
			return sendDelta(ctx, ch, agent.StreamDelta{TextDelta: ev.Delta})
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if ev.Delta != "" {
			return sendDelta(ctx, ch, agent.StreamDelta{ThinkingDelta: ev.Delta})
		}
	case "response.output_item.added":
		if ev.Item.Type == "function_call" {
			return sendDelta(ctx, ch, agent.StreamDelta{
				ToolCallDelta: &agent.ToolCallDelta{
					Index: int(ev.OutputIndex),
					ID:    ev.Item.CallID,
					Name:  ev.Item.Name,
				},
			})
		}
	case "response.function_call_arguments.delta":
		if ev.Delta != "" {
			return sendDelta(ctx, ch, agent.StreamDelta{
				ToolCallDelta: &agent.ToolCallDelta{
					Index:          int(ev.OutputIndex),
					ArgumentsDelta: ev.Delta,
				},
			})
		}
	case "response.failed":
		code := string(ev.Response.Error.Code)
		msg := strings.TrimSpace(ev.Response.Error.Message)
		if msg == "" {
			msg = "response failed"
		}
		sendDelta(ctx, ch, agent.StreamDelta{Err: classifyResponsesStreamError(code, msg, apiKey)})
		return false
	case "error":
		msg := strings.TrimSpace(ev.Message)
		if msg == "" {
			msg = "responses stream error"
		}
		sendDelta(ctx, ch, agent.StreamDelta{Err: classifyResponsesStreamError(ev.Code, msg, apiKey)})
		return false
	case "response.completed", "response.incomplete":
		*respID = ev.Response.ID
		*respModel = string(ev.Response.Model)
		u := agent.Usage{
			InputTokens:     int(ev.Response.Usage.InputTokens),
			OutputTokens:    int(ev.Response.Usage.OutputTokens),
			CachedTokens:    int(ev.Response.Usage.InputTokensDetails.CachedTokens),
			ReasoningTokens: int(ev.Response.Usage.OutputTokensDetails.ReasoningTokens),
		}
		*lastUsage = &u
		if ev.Type == "response.incomplete" && ev.Response.IncompleteDetails.Reason == "max_output_tokens" {
			*stopReason = agent.StopReasonMaxOutputTokens
		}
	}
	return true
}

func classifyResponsesStreamError(code, rawMsg, apiKey string) *agent.RuntimeError {
	full := rawMsg
	if code != "" && !strings.Contains(rawMsg, code) {
		full = fmt.Sprintf("%s: %s", code, rawMsg)
	}
	safeMsg := SanitizeMessage(full, apiKey)
	if IsContextOverflow(0, rawMsg) {
		return &agent.RuntimeError{
			Kind:      agent.ErrKindContextOverflow,
			Message:   safeMsg,
			Retryable: false,
		}
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "rate_limit_exceeded":
		return &agent.RuntimeError{
			Kind:       agent.ErrKindRateLimited,
			StatusCode: http.StatusTooManyRequests,
			Message:    safeMsg,
			Retryable:  true,
		}
	case "server_error", "vector_store_timeout":
		return &agent.RuntimeError{
			Kind:       agent.ErrKindProvider,
			StatusCode: http.StatusInternalServerError,
			Message:    safeMsg,
			Retryable:  true,
		}
	case "invalid_api_key", "authentication_error":
		return &agent.RuntimeError{
			Kind:       agent.ErrKindAuth,
			StatusCode: http.StatusUnauthorized,
			Message:    safeMsg,
			Retryable:  false,
		}
	default:
		return &agent.RuntimeError{
			Kind:      agent.ErrKindProvider,
			Message:   safeMsg,
			Retryable: false,
		}
	}
}

func buildOpenAIResponsesParams(model string, req agent.StreamRequest) responses.ResponseNewParams {
	sysParts, items := mapOpenAIResponsesMessages(req.Messages)
	params := responses.ResponseNewParams{
		Model: shared.ResponsesModel(model),
		Input: responses.ResponseNewParamsInputUnion{OfInputItemList: items},
		Store: param.NewOpt(false),
	}
	if len(sysParts) > 0 {
		params.Instructions = param.NewOpt(strings.Join(sysParts, "\n\n"))
	}
	if req.MaxOutputTokens > 0 {
		params.MaxOutputTokens = param.NewOpt(int64(req.MaxOutputTokens))
	}
	if req.Temperature != nil {
		params.Temperature = param.NewOpt(*req.Temperature)
	}
	if req.TopP != nil {
		params.TopP = param.NewOpt(*req.TopP)
	}
	if req.ReasoningEffort != "" && req.ReasoningEffort != "none" {
		params.Reasoning = shared.ReasoningParam{
			Effort: shared.ReasoningEffort(req.ReasoningEffort),
		}
	}
	if req.PromptCacheKey != "" {
		params.PromptCacheKey = param.NewOpt(req.PromptCacheKey)
	}
	if len(req.Tools) > 0 {
		params.Tools = mapOpenAIResponseTools(req.Tools)
	}
	if req.ToolChoice != "" && (len(req.Tools) > 0 || req.ToolChoice == "none") {
		params.ToolChoice = mapOpenAIResponsesToolChoice(req.ToolChoice)
	}
	return params
}

func mapOpenAIResponsesMessages(msgs []agent.Message) ([]string, responses.ResponseInputParam) {
	var sysParts []string
	items := make(responses.ResponseInputParam, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case agent.RoleSystem:
			if t := m.Text(); t != "" {
				sysParts = append(sysParts, t)
			}
		case agent.RoleUser:
			items = append(items, mapOpenAIResponsesUserItem(m))
		case agent.RoleAssistant:
			if t := m.Text(); t != "" {
				items = append(items, responses.ResponseInputItemParamOfMessage(t, responses.EasyInputMessageRoleAssistant))
			}
			for _, tc := range m.ToolCalls {
				items = append(items, responses.ResponseInputItemParamOfFunctionCall(tc.Arguments, tc.ID, tc.Name))
			}
		case agent.RoleTool:
			items = append(items, mapOpenAIResponsesToolOutputItem(m))
		}
	}
	return sysParts, items
}

func mapOpenAIResponsesUserItem(m agent.Message) responses.ResponseInputItemUnionParam {
	if !messageHasImageParts(m) {
		return responses.ResponseInputItemParamOfMessage(m.Text(), responses.EasyInputMessageRoleUser)
	}
	parts := make(responses.ResponseInputMessageContentListParam, 0, 1+len(m.Parts))
	if m.Content != "" && !partsContainText(m.Parts, m.Content) {
		parts = append(parts, responses.ResponseInputContentParamOfInputText(m.Content))
	}
	for _, p := range m.Parts {
		switch p.Type {
		case agent.PartTypeText:
			if p.Text != "" {
				parts = append(parts, responses.ResponseInputContentParamOfInputText(p.Text))
			}
		case agent.PartTypeImage:
			if imgURL := partImageDataURL(p); imgURL != "" {
				parts = append(parts, responses.ResponseInputContentUnionParam{
					OfInputImage: &responses.ResponseInputImageParam{
						Detail:   responses.ResponseInputImageDetailAuto,
						ImageURL: param.NewOpt(imgURL),
					},
				})
			}
		}
	}
	if len(parts) == 0 {
		return responses.ResponseInputItemParamOfMessage("", responses.EasyInputMessageRoleUser)
	}
	return responses.ResponseInputItemParamOfMessage(parts, responses.EasyInputMessageRoleUser)
}

func mapOpenAIResponsesToolOutputItem(m agent.Message) responses.ResponseInputItemUnionParam {
	if !messageHasImageParts(m) {
		outItem := responses.ResponseInputItemParamOfFunctionCallOutput(m.Text())
		if outItem.OfFunctionCallOutput != nil {
			outItem.OfFunctionCallOutput.CallID = param.NewOpt(m.ToolCallID)
		}
		return outItem
	}
	items := make(responses.ResponseFunctionCallOutputItemListParam, 0, 1+len(m.Parts))
	if m.Content != "" && !partsContainText(m.Parts, m.Content) {
		items = append(items, responses.ResponseFunctionCallOutputItemParamOfInputText(m.Content))
	}
	for _, p := range m.Parts {
		switch p.Type {
		case agent.PartTypeText:
			if p.Text != "" {
				items = append(items, responses.ResponseFunctionCallOutputItemParamOfInputText(p.Text))
			}
		case agent.PartTypeImage:
			if imgURL := partImageDataURL(p); imgURL != "" {
				items = append(items, responses.ResponseFunctionCallOutputItemUnionParam{
					OfInputImage: &responses.ResponseInputImageContentParam{
						Detail:   responses.ResponseInputImageContentDetailAuto,
						ImageURL: param.NewOpt(imgURL),
					},
				})
			}
		}
	}
	return responses.ResponseInputItemUnionParam{
		OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
			CallID: param.NewOpt(m.ToolCallID),
			Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
				OfResponseFunctionCallOutputItemArray: items,
			},
		},
	}
}

func mapOpenAIResponsesToolChoice(choice string) responses.ResponseNewParamsToolChoiceUnion {
	switch choice {
	case "none", "auto", "required":
		return responses.ResponseNewParamsToolChoiceUnion{
			OfToolChoiceMode: param.NewOpt(responses.ToolChoiceOptions(choice)),
		}
	default:
		return responses.ResponseNewParamsToolChoiceUnion{
			OfFunctionTool: &responses.ToolChoiceFunctionParam{Name: choice},
		}
	}
}

func mapOpenAIResponseTools(defs []agent.ToolDefinition) []responses.ToolUnionParam {
	out := make([]responses.ToolUnionParam, 0, len(defs))
	for _, def := range defs {
		var schemaMap map[string]any
		if len(def.Parameters) > 0 {
			_ = json.Unmarshal(def.Parameters, &schemaMap)
		}
		if schemaMap == nil {
			schemaMap = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		fnTool := responses.ToolParamOfFunction(def.Name, schemaMap, false)
		if def.Description != "" && fnTool.OfFunction != nil {
			fnTool.OfFunction.Description = param.NewOpt(def.Description)
		}
		out = append(out, fnTool)
	}
	return out
}

func sendDelta(ctx context.Context, ch chan<- agent.StreamDelta, d agent.StreamDelta) bool {
	select {
	case <-ctx.Done():
		return false
	case ch <- d:
		return true
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
