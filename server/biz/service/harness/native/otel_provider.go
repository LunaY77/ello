package native

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// otelGenerationProvider wraps an agent.Provider to record a child
// `ello.generation` OpenTelemetry span (`langfuse.observation.type="generation"`)
// around each Native ReAct LLM turn without coupling pkg/agent to tracing.
type otelGenerationProvider struct {
	inner        agent.Provider
	sessionID    string
	botID        string
	botName      string
	runID        string
	defaultModel string
	emittedUsage atomic.Bool
}

func newOTelGenerationProvider(
	inner agent.Provider,
	req core.RunRequest,
	defaultModel string,
) *otelGenerationProvider {
	if inner == nil {
		return nil
	}
	return &otelGenerationProvider{
		inner:        inner,
		sessionID:    strings.TrimSpace(req.SessionID),
		botID:        strings.TrimSpace(req.BotID),
		botName:      strings.TrimSpace(req.BotName),
		runID:        strings.TrimSpace(req.RunID),
		defaultModel: strings.TrimSpace(defaultModel),
	}
}

// EmittedUsage reports whether at least one recording `ello.generation` span
// recorded token usage during this run.
func (p *otelGenerationProvider) EmittedUsage() bool {
	if p == nil {
		return false
	}
	return p.emittedUsage.Load()
}

// Stream opens an `ello.generation` child span parented to ctx (the active
// `ello.run` span), records model metadata, turn TTFT, token usage, cost
// estimate, and error status, and forwards deltas transparently. When tracing
// is inactive (non-recording span), it delegates directly with zero goroutine
// overhead.
func (p *otelGenerationProvider) Stream(ctx context.Context, req agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	policy := tracer.CurrentContentPolicy()
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		modelName = p.defaultModel
	}

	attrs := core.CommonLangfuseAttrs(p.sessionID, p.botID, "generation")
	if policy != tracer.ContentPolicyNone {
		if modelName != "" {
			attrs = append(attrs, attribute.String(core.AttrGenAIRequestModel, modelName))
		}
		if p.runID != "" {
			attrs = append(attrs, attribute.String(core.AttrLangfuseMetaRunID, p.runID))
		}
		if p.botName != "" {
			attrs = append(attrs, attribute.String(core.AttrLangfuseMetaBotName, p.botName))
		}
		attrs = append(attrs, attribute.String(core.AttrLangfuseMetaHarness, string(sse.HarnessNative)))
	}
	if policy == tracer.ContentPolicyFull {
		if inputText := extractLastGenerationInput(req.Messages); inputText != "" {
			attrs = append(attrs, attribute.String(
				core.AttrLangfuseObservationInput,
				tracer.RedactSpanText(inputText),
			))
		}
	}

	genCtx, genSpan := tracer.StartSpan(ctx, "ello.generation", attrs...)
	if !genSpan.IsRecording() {
		genSpan.End()
		return p.inner.Stream(ctx, req)
	}

	upstream, err := p.inner.Stream(genCtx, req)
	if err != nil {
		tracer.RecordRedactedError(genSpan, err)
		genSpan.End()
		return nil, err
	}

	out := make(chan agent.StreamDelta, 16)
	gopool.CtxGo(genCtx, func() {
		defer close(out)
		defer genSpan.End()

		var (
			ttftRecorded   bool
			resolvedModel  = modelName
			usage          *agent.Usage
			streamErr      error
			completedClean bool
			outputBuf      strings.Builder
		)
		for delta := range upstream {
			if !ttftRecorded && (delta.TextDelta != "" || delta.ThinkingDelta != "" || delta.ToolCallDelta != nil) {
				ttftRecorded = true
				if policy != tracer.ContentPolicyNone {
					genSpan.SetAttributes(attribute.String(
						core.AttrLangfuseCompletionStartTime,
						time.Now().UTC().Format(time.RFC3339Nano),
					))
				}
			}
			if m := strings.TrimSpace(delta.Model); m != "" {
				resolvedModel = m
			}
			if delta.Usage != nil {
				uCopy := *delta.Usage
				usage = &uCopy
			}
			if policy == tracer.ContentPolicyFull && delta.TextDelta != "" {
				outputBuf.WriteString(delta.TextDelta)
			}
			if delta.Err != nil {
				streamErr = delta.Err
			}
			if delta.Done {
				completedClean = true
			}
			select {
			case out <- delta:
			case <-genCtx.Done():
				if streamErr == nil {
					streamErr = genCtx.Err()
				}
				p.finishGenerationSpan(genSpan, policy, resolvedModel, usage, outputBuf.String(), streamErr)
				return
			}
		}
		if streamErr == nil && !completedClean && genCtx.Err() != nil {
			streamErr = genCtx.Err()
		}
		p.finishGenerationSpan(genSpan, policy, resolvedModel, usage, outputBuf.String(), streamErr)
	})
	return out, nil
}

func (p *otelGenerationProvider) finishGenerationSpan(
	genSpan trace.Span,
	policy tracer.ContentPolicy,
	modelName string,
	usage *agent.Usage,
	outputText string,
	streamErr error,
) {
	attrs := make([]attribute.KeyValue, 0, 7)
	if policy != tracer.ContentPolicyNone {
		if trimmed := strings.TrimSpace(modelName); trimmed != "" {
			attrs = append(attrs, attribute.String(core.AttrGenAIRequestModel, trimmed))
		}
		if usage != nil {
			runUsage := &scheduler.RunUsage{
				Model:            strings.TrimSpace(modelName),
				InputTokens:      int64(usage.InputTokens),
				OutputTokens:     int64(usage.OutputTokens),
				CacheReadTokens:  int64(usage.CachedTokens),
				CacheWriteTokens: int64(usage.CacheWriteTokens),
				ReasoningTokens:  int64(usage.ReasoningTokens),
			}
			attrs = append(attrs,
				attribute.Int64(core.AttrGenAIUsageInputTokens, runUsage.InputTokens),
				attribute.Int64(core.AttrGenAIUsageOutputTokens, runUsage.OutputTokens),
			)
			if usageJSON := core.MarshalUsageDetailsJSON(runUsage); usageJSON != "" {
				attrs = append(attrs, attribute.String(core.AttrLangfuseUsageDetails, usageJSON))
			}
			if costUSD, _ := core.EstimateRunCostUSD(sse.HarnessNative, modelName, runUsage); costUSD > 0 {
				if costJSON := core.MarshalCostDetailsJSON(costUSD); costJSON != "" {
					attrs = append(attrs, attribute.String(core.AttrLangfuseCostDetails, costJSON))
				}
			}
			p.emittedUsage.Store(true)
		}
	}
	if policy == tracer.ContentPolicyFull && strings.TrimSpace(outputText) != "" {
		attrs = append(attrs, attribute.String(
			core.AttrLangfuseObservationOutput,
			tracer.RedactSpanText(outputText),
		))
	}
	if len(attrs) > 0 {
		genSpan.SetAttributes(attrs...)
	}
	if streamErr != nil {
		tracer.RecordRedactedError(genSpan, streamErr)
	}
}

func extractLastGenerationInput(messages []agent.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == agent.RoleUser || messages[i].Role == agent.RoleTool {
			if txt := strings.TrimSpace(messages[i].Text()); txt != "" {
				return txt
			}
		}
	}
	return ""
}
