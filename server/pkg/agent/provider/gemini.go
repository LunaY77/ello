package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	"google.golang.org/genai"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// GeminiConfig configures the official google.golang.org/genai streaming adapter.
type GeminiConfig struct {
	APIKey       string
	BaseURL      string
	DefaultModel string
	HTTPClient   *http.Client
}

// GeminiProvider adapts google.golang.org/genai for streaming text, thinking,
// and function-calling turns.
type GeminiProvider struct {
	client       *genai.Client
	defaultModel string
	apiKey       string
}

// NewGeminiProvider constructs a GeminiProvider configured for BackendGeminiAPI
// with optional injectable HTTPClient and custom BaseURL (for offline testing).
func NewGeminiProvider(ctx context.Context, cfg GeminiConfig) (*GeminiProvider, error) {
	cc := &genai.ClientConfig{
		APIKey:     cfg.APIKey,
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: cfg.HTTPClient,
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		cc.HTTPOptions = genai.HTTPOptions{
			BaseURL: strings.TrimSpace(cfg.BaseURL),
		}
	}
	if cc.APIKey == "" {
		cc.APIKey = "unused"
	}
	client, err := genai.NewClient(ctx, cc)
	if err != nil {
		return nil, ClassifyError(err, cfg.APIKey)
	}
	return &GeminiProvider{
		client:       client,
		defaultModel: cfg.DefaultModel,
		apiKey:       cfg.APIKey,
	}, nil
}

// Stream opens a streaming Gemini GenerateContentStream call and emits normalized deltas.
func (p *GeminiProvider) Stream(ctx context.Context, req agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	model := req.Model
	if model == "" {
		model = p.defaultModel
	}
	if model == "" {
		return nil, agent.NewError(agent.ErrKindConfig, "gemini model must not be empty")
	}
	contents, genCfg := buildGeminiRequest(req)
	ch := make(chan agent.StreamDelta, 32)
	gopool.CtxGo(ctx, func() {
		defer close(ch)
		p.pumpStream(ctx, model, contents, genCfg, ch)
	})
	return ch, nil
}

func (p *GeminiProvider) pumpStream(
	ctx context.Context,
	model string,
	contents []*genai.Content,
	genCfg *genai.GenerateContentConfig,
	ch chan<- agent.StreamDelta,
) {
	var respID, respModel string
	var lastUsage *agent.Usage
	var stopReason agent.StopReason
	toolIdx := 0

	for resp, err := range p.client.Models.GenerateContentStream(ctx, model, contents, genCfg) {
		if err != nil {
			sendDelta(ctx, ch, agent.StreamDelta{Err: ClassifyError(err, p.apiKey)})
			return
		}
		if resp == nil {
			continue
		}
		if resp.ResponseID != "" {
			respID = resp.ResponseID
		}
		if resp.ModelVersion != "" {
			respModel = resp.ModelVersion
		}
		if resp.UsageMetadata != nil {
			u := mapGeminiUsage(resp.UsageMetadata)
			lastUsage = &u
		}
		if !emitGeminiCandidates(ctx, resp.Candidates, &toolIdx, &stopReason, ch) {
			return
		}
	}
	sendDelta(ctx, ch, agent.StreamDelta{
		Usage:      lastUsage,
		StopReason: stopReason,
		ResponseID: respID,
		Model:      respModel,
		Done:       true,
	})
}

func emitGeminiCandidates(
	ctx context.Context,
	candidates []*genai.Candidate,
	toolIdx *int,
	stopReason *agent.StopReason,
	ch chan<- agent.StreamDelta,
) bool {
	for _, cand := range candidates {
		if cand == nil {
			continue
		}
		if cand.FinishReason != "" {
			*stopReason = mapGeminiFinishReason(cand.FinishReason)
		}
		if cand.Content == nil {
			continue
		}
		for _, part := range cand.Content.Parts {
			if part == nil {
				continue
			}
			if !emitGeminiPart(ctx, part, toolIdx, ch) {
				return false
			}
		}
	}
	return true
}

func emitGeminiPart(ctx context.Context, part *genai.Part, toolIdx *int, ch chan<- agent.StreamDelta) bool {
	if part.Text != "" {
		if part.Thought {
			return sendDelta(ctx, ch, agent.StreamDelta{ThinkingDelta: part.Text})
		}
		return sendDelta(ctx, ch, agent.StreamDelta{TextDelta: part.Text})
	}
	if part.FunctionCall != nil {
		argsBytes, _ := json.Marshal(part.FunctionCall.Args)
		if len(argsBytes) == 0 || string(argsBytes) == "null" {
			argsBytes = []byte("{}")
		}
		id := part.FunctionCall.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", *toolIdx)
		}
		idx := *toolIdx
		*toolIdx++
		return sendDelta(ctx, ch, agent.StreamDelta{
			ToolCallDelta: &agent.ToolCallDelta{
				Index:          idx,
				ID:             id,
				Name:           part.FunctionCall.Name,
				ArgumentsDelta: string(argsBytes),
			},
		})
	}
	return true
}

func buildGeminiRequest(req agent.StreamRequest) ([]*genai.Content, *genai.GenerateContentConfig) {
	cfg := &genai.GenerateContentConfig{}
	if req.MaxOutputTokens > 0 {
		cfg.MaxOutputTokens = int32(req.MaxOutputTokens)
	}
	if req.Temperature != nil {
		t := float32(*req.Temperature)
		cfg.Temperature = &t
	}
	if req.TopP != nil {
		tp := float32(*req.TopP)
		cfg.TopP = &tp
	}
	if req.ReasoningEffort != "" && req.ReasoningEffort != "none" {
		cfg.ThinkingConfig = &genai.ThinkingConfig{IncludeThoughts: true}
	}
	if len(req.Tools) > 0 {
		cfg.Tools = mapGeminiTools(req.Tools)
	}
	var sysParts []string
	contents := make([]*genai.Content, 0, len(req.Messages))
	var pendingUser []*genai.Part

	flushUser := func() {
		if len(pendingUser) == 0 {
			return
		}
		contents = append(contents, genai.NewContentFromParts(pendingUser, genai.RoleUser))
		pendingUser = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleSystem:
			if t := m.Text(); t != "" {
				sysParts = append(sysParts, t)
			}
		case agent.RoleUser:
			pendingUser = append(pendingUser, mapGeminiUserParts(m)...)
		case agent.RoleTool:
			pendingUser = append(pendingUser, mapGeminiToolPart(m))
		case agent.RoleAssistant:
			flushUser()
			contents = append(contents, mapGeminiAssistantContent(m))
		}
	}
	flushUser()
	if len(sysParts) > 0 {
		cfg.SystemInstruction = genai.NewContentFromText(strings.Join(sysParts, "\n\n"), genai.RoleUser)
	}
	return contents, cfg
}

func mapGeminiUserParts(m agent.Message) []*genai.Part {
	parts := make([]*genai.Part, 0, 1+len(m.Parts))
	if m.Content != "" && !partsContainText(m.Parts, m.Content) {
		parts = append(parts, genai.NewPartFromText(m.Content))
	}
	for _, p := range m.Parts {
		switch p.Type {
		case agent.PartTypeText:
			if p.Text != "" {
				parts = append(parts, genai.NewPartFromText(p.Text))
			}
		case agent.PartTypeImage:
			if imgPart := buildGeminiImagePart(p); imgPart != nil {
				parts = append(parts, imgPart)
			}
		}
	}
	if len(parts) == 0 {
		parts = append(parts, genai.NewPartFromText(""))
	}
	return parts
}

func buildGeminiImagePart(p agent.ContentPart) *genai.Part {
	mediaType := p.MediaType
	if mediaType == "" {
		mediaType = "image/png"
	}
	if len(p.Data) > 0 {
		return genai.NewPartFromBytes(p.Data, mediaType)
	}
	if strings.TrimSpace(p.ImageURL) != "" {
		return genai.NewPartFromURI(strings.TrimSpace(p.ImageURL), mediaType)
	}
	return nil
}

func mapGeminiAssistantContent(m agent.Message) *genai.Content {
	parts := make([]*genai.Part, 0, 1+len(m.ToolCalls))
	if t := m.Text(); t != "" {
		parts = append(parts, genai.NewPartFromText(t))
	}
	for _, tc := range m.ToolCalls {
		var args map[string]any
		if strings.TrimSpace(tc.Arguments) != "" {
			_ = json.Unmarshal([]byte(tc.Arguments), &args)
		}
		if args == nil {
			args = map[string]any{}
		}
		part := genai.NewPartFromFunctionCall(tc.Name, args)
		part.FunctionCall.ID = tc.ID
		parts = append(parts, part)
	}
	return genai.NewContentFromParts(parts, genai.RoleModel)
}

func mapGeminiToolPart(m agent.Message) *genai.Part {
	name := m.ToolName
	if name == "" {
		name = "tool"
	}
	part := genai.NewPartFromFunctionResponse(name, map[string]any{"output": m.Text()})
	part.FunctionResponse.ID = m.ToolCallID
	for _, p := range m.Parts {
		if p.Type != agent.PartTypeImage {
			continue
		}
		mediaType := p.MediaType
		if mediaType == "" {
			mediaType = "image/png"
		}
		if len(p.Data) > 0 {
			part.FunctionResponse.Parts = append(
				part.FunctionResponse.Parts,
				genai.NewFunctionResponsePartFromBytes(p.Data, mediaType),
			)
		} else if strings.TrimSpace(p.ImageURL) != "" {
			part.FunctionResponse.Parts = append(
				part.FunctionResponse.Parts,
				genai.NewFunctionResponsePartFromURI(strings.TrimSpace(p.ImageURL), mediaType),
			)
		}
	}
	return part
}

func mapGeminiTools(defs []agent.ToolDefinition) []*genai.Tool {
	decls := make([]*genai.FunctionDeclaration, 0, len(defs))
	for _, def := range defs {
		var schema any
		if len(def.Parameters) > 0 {
			_ = json.Unmarshal(def.Parameters, &schema)
		}
		decls = append(decls, &genai.FunctionDeclaration{
			Name:                 def.Name,
			Description:          def.Description,
			ParametersJsonSchema: schema,
		})
	}
	return []*genai.Tool{{FunctionDeclarations: decls}}
}

func mapGeminiUsage(u *genai.GenerateContentResponseUsageMetadata) agent.Usage {
	return agent.Usage{
		InputTokens:     int(u.PromptTokenCount),
		OutputTokens:    int(u.CandidatesTokenCount),
		CachedTokens:    int(u.CachedContentTokenCount),
		ReasoningTokens: int(u.ThoughtsTokenCount),
	}
}

func mapGeminiFinishReason(r genai.FinishReason) agent.StopReason {
	switch r {
	case genai.FinishReasonMaxTokens:
		return agent.StopReasonMaxOutputTokens
	case genai.FinishReasonSafety, genai.FinishReasonRecitation:
		return agent.StopReasonContentFilter
	default:
		return agent.StopReasonEndTurn
	}
}
