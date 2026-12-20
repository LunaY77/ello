package core

import (
	"math"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

// ModelPricingUSD holds reference token rates in USD per 1,000,000 tokens.
type ModelPricingUSD struct {
	InputPerMTok      float64
	OutputPerMTok     float64
	CacheReadPerMTok  float64
	CacheWritePerMTok float64
}

// EstimateRunCostUSD computes reference estimated USD cost and prompt-cache
// USD savings for a completed or partial run based on model family and built-in
// reference per-million-token pricing tables.
//
// Accounting invariant:
//   - Anthropic / Claude usage reports uncached `input_tokens` separately from
//     `cache_read_tokens` and `cache_write_tokens`.
//   - OpenAI / Codex / Gemini / OpenAI-compatible usage includes cached tokens
//     inside `input_tokens` when `input_tokens >= cache_read_tokens`, so cached
//     reads are subtracted before applying the uncached input rate to prevent
//     double-charging cached tokens.
func EstimateRunCostUSD(
	harnessID sse.HarnessID,
	modelID string,
	usage *scheduler.RunUsage,
) (costUSD, cacheSavingsUSD float64) {
	if usage == nil {
		return 0, 0
	}
	inTok := max(int64(0), usage.InputTokens)
	outTok := max(int64(0), usage.OutputTokens)
	cacheRead := max(int64(0), usage.CacheReadTokens)
	cacheWrite := max(int64(0), usage.CacheWriteTokens)
	if inTok == 0 && outTok == 0 && cacheRead == 0 && cacheWrite == 0 {
		return 0, 0
	}

	rates, isAnthropicStyle := lookupReferencePricing(harnessID, modelID)
	uncachedInput := inTok
	if !isAnthropicStyle && uncachedInput >= cacheRead {
		uncachedInput -= cacheRead
	}

	rawCost := (float64(uncachedInput)*rates.InputPerMTok +
		float64(outTok)*rates.OutputPerMTok +
		float64(cacheRead)*rates.CacheReadPerMTok +
		float64(cacheWrite)*rates.CacheWritePerMTok) / 1_000_000.0

	var rawSavings float64
	if cacheRead > 0 && rates.InputPerMTok > rates.CacheReadPerMTok {
		rawSavings = float64(cacheRead) * (rates.InputPerMTok - rates.CacheReadPerMTok) / 1_000_000.0
	}
	return roundUSD(rawCost), roundUSD(rawSavings)
}

func lookupReferencePricing(harnessID sse.HarnessID, rawModelID string) (rates ModelPricingUSD, anthropicAccounting bool) {
	norm := normalizePricingModelID(rawModelID)
	isClaudeHarness := harnessID == sse.HarnessClaude

	switch {
	case strings.Contains(norm, "opus"):
		return ModelPricingUSD{InputPerMTok: 15.0, OutputPerMTok: 75.0, CacheReadPerMTok: 1.5, CacheWritePerMTok: 18.75}, true
	case strings.Contains(norm, "haiku"):
		return ModelPricingUSD{InputPerMTok: 0.8, OutputPerMTok: 4.0, CacheReadPerMTok: 0.08, CacheWritePerMTok: 1.0}, true
	case strings.Contains(norm, "sonnet") || strings.Contains(norm, "claude"):
		return ModelPricingUSD{InputPerMTok: 3.0, OutputPerMTok: 15.0, CacheReadPerMTok: 0.3, CacheWritePerMTok: 3.75}, true
	case strings.Contains(norm, "gpt-5.3-codex") || strings.Contains(norm, "codex-mini"):
		return ModelPricingUSD{InputPerMTok: 1.5, OutputPerMTok: 6.0, CacheReadPerMTok: 0.15, CacheWritePerMTok: 1.5}, isClaudeHarness
	case strings.Contains(norm, "gpt-4o-mini") || strings.Contains(norm, "gpt-4.1-mini") || strings.Contains(norm, "o4-mini"):
		return ModelPricingUSD{InputPerMTok: 0.4, OutputPerMTok: 1.6, CacheReadPerMTok: 0.1, CacheWritePerMTok: 0.4}, isClaudeHarness
	case strings.HasPrefix(norm, "gpt-") || strings.HasPrefix(norm, "o1") || strings.HasPrefix(norm, "o3") || strings.HasPrefix(norm, "o4") || strings.Contains(norm, "codex"):
		return ModelPricingUSD{InputPerMTok: 2.5, OutputPerMTok: 10.0, CacheReadPerMTok: 0.25, CacheWritePerMTok: 2.5}, isClaudeHarness
	case strings.Contains(norm, "flash") || strings.Contains(norm, "helium"):
		return ModelPricingUSD{InputPerMTok: 0.3, OutputPerMTok: 2.5, CacheReadPerMTok: 0.075, CacheWritePerMTok: 0.3}, isClaudeHarness
	case strings.Contains(norm, "gemini") || strings.Contains(norm, "neon") || strings.Contains(norm, "carbon") || strings.Contains(norm, "hydrogen"):
		return ModelPricingUSD{InputPerMTok: 1.25, OutputPerMTok: 10.0, CacheReadPerMTok: 0.3125, CacheWritePerMTok: 1.25}, isClaudeHarness
	case strings.Contains(norm, "kimi") || strings.HasPrefix(norm, "k3") || strings.HasPrefix(norm, "k2"):
		return ModelPricingUSD{InputPerMTok: 0.6, OutputPerMTok: 2.5, CacheReadPerMTok: 0.15, CacheWritePerMTok: 0.6}, isClaudeHarness
	case strings.Contains(norm, "glm"):
		return ModelPricingUSD{InputPerMTok: 0.6, OutputPerMTok: 2.2, CacheReadPerMTok: 0.15, CacheWritePerMTok: 0.6}, isClaudeHarness
	case strings.Contains(norm, "deepseek"):
		return ModelPricingUSD{InputPerMTok: 0.27, OutputPerMTok: 1.1, CacheReadPerMTok: 0.07, CacheWritePerMTok: 0.27}, isClaudeHarness
	}

	switch harnessID {
	case sse.HarnessClaude:
		return ModelPricingUSD{InputPerMTok: 3.0, OutputPerMTok: 15.0, CacheReadPerMTok: 0.3, CacheWritePerMTok: 3.75}, true
	case sse.HarnessCodex:
		return ModelPricingUSD{InputPerMTok: 2.5, OutputPerMTok: 10.0, CacheReadPerMTok: 0.25, CacheWritePerMTok: 2.5}, false
	case sse.HarnessAgy:
		return ModelPricingUSD{InputPerMTok: 1.25, OutputPerMTok: 10.0, CacheReadPerMTok: 0.3125, CacheWritePerMTok: 1.25}, false
	default:
		return ModelPricingUSD{InputPerMTok: 1.0, OutputPerMTok: 4.0, CacheReadPerMTok: 0.25, CacheWritePerMTok: 1.0}, false
	}
}

func normalizePricingModelID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	if idx := strings.IndexByte(s, '['); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func roundUSD(v float64) float64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1e8) / 1e8
}
