// Package compaction implements offline BPE token estimation via
// github.com/tiktoken-go/tokenizer, deterministic KV-cache-friendly tool-output
// pruning, WorkingLedger workspace state tracking, Checkpoint rendering, and
// prefix-preserving summary compaction with Map-Reduce overflow fallback.
package compaction

import (
	"encoding/json"
	"sync"

	"github.com/tiktoken-go/tokenizer"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	// ImageTokens is the fixed token allowance per image block so base64 data
	// is never miscounted as hundreds of thousands of text tokens.
	ImageTokens = 2000
	// EncryptedReasoningTokens is the fixed placeholder token count for opaque
	// encrypted reasoning payloads.
	EncryptedReasoningTokens = 64
)

var (
	codecOnce   sync.Once
	cachedCodec tokenizer.Codec
)

func getCodec() tokenizer.Codec {
	codecOnce.Do(func() {
		if c, err := tokenizer.Get(tokenizer.Cl100kBase); err == nil {
			cachedCodec = c
		}
	})
	return cachedCodec
}

// EstimateText counts BPE tokens for text using offline cl100k_base (with an
// ASCII/CJK heuristic fallback only if tokenizer initialization ever fails).
func EstimateText(text string) int {
	if text == "" {
		return 0
	}
	if c := getCodec(); c != nil {
		if n, err := c.Count(text); err == nil {
			return n
		}
	}
	ascii := 0
	total := 0
	for _, r := range text {
		total++
		if r < 128 {
			ascii++
		}
	}
	nonASCII := total - ascii
	return max(1, ascii/4+(nonASCII*2)/3)
}

// EstimateToolSchemas estimates the fixed prompt token cost of advertised tool definitions.
func EstimateToolSchemas(defs []agent.ToolDefinition) int {
	if len(defs) == 0 {
		return 0
	}
	raw, err := json.Marshal(defs)
	if err != nil {
		return 0
	}
	return EstimateText(string(raw))
}

// EstimateMessages estimates total tokens across messages and optional tool schemas,
// applying safetyFactor when > 1.0.
func EstimateMessages(messages []agent.Message, defs []agent.ToolDefinition, safetyFactor float64) int {
	tokens := EstimateToolSchemas(defs)
	for _, msg := range messages {
		tokens += estimateMessage(msg)
	}
	if safetyFactor > 1.0 {
		return int(float64(tokens) * safetyFactor)
	}
	return tokens
}

func estimateMessage(m agent.Message) int {
	tokens := 0
	if len(m.Parts) > 0 {
		tokens += estimateParts(m.Parts)
	}
	if m.Content != "" {
		tokens += EstimateText(m.Content)
	}
	if m.Reasoning != "" {
		tokens += EstimateText(m.Reasoning)
	}
	if m.EncryptedReason != "" {
		tokens += EncryptedReasoningTokens
	}
	for _, tc := range m.ToolCalls {
		tokens += EstimateText(tc.Name) + EstimateText(tc.Arguments)
	}
	return tokens
}

func estimateParts(parts []agent.ContentPart) int {
	tokens := 0
	for _, p := range parts {
		switch p.Type {
		case agent.PartTypeText:
			tokens += EstimateText(p.Text)
		case agent.PartTypeImage:
			tokens += ImageTokens
		case agent.PartTypeSnapshot:
			if p.Text != "" {
				tokens += EstimateText(p.Text)
			} else {
				tokens += EstimateText(p.Summary)
			}
		}
	}
	return tokens
}
