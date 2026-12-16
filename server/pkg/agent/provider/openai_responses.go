package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"

	"github.com/LunaY77/ello/server/pkg/agent"
)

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
