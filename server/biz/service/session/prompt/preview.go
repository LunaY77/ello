package prompt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// PreviewLayer is the UI-ready structured projection of a single assembled
// Host System Prompt layer, including localized display labels, edit target
// metadata, authoritative document ETag, BPE token estimate, and scrubbed text.
type PreviewLayer struct {
	ID             string `json:"id"`
	Category       string `json:"category"`
	Label          string `json:"label"`
	MonospaceLabel bool   `json:"monospace_label"`
	Editable       bool   `json:"editable"`
	EditTarget     string `json:"edit_target"`
	ETag           string `json:"etag,omitempty"`
	Tokens         int64  `json:"tokens"`
	TruncatedLines int32  `json:"truncated_lines,omitempty"`
	Content        string `json:"content"`
}

// PreviewResult is the strongly-typed domain output of Assembler.AssemblePreview,
// directly consumed by GET /v1/sessions/:sid/prompt-preview and
// GET /v1/bots/:bot_id/prompt-preview with zero duplicated prompt assembly.
type PreviewResult struct {
	BotID             string         `json:"bot_id"`
	SessionID         string         `json:"session_id"`
	HarnessID         string         `json:"harness_id"`
	EngineChannel     string         `json:"engine_channel"`
	ChannelLabel      string         `json:"channel_label"`
	TotalPromptTokens int64          `json:"total_prompt_tokens"`
	Layers            []PreviewLayer `json:"layers"`
}

// ChannelLabel maps a canonical EngineChannel identifier to its concise
// human-readable UI badge label.
func ChannelLabel(engineChannel string) string {
	switch engineChannel {
	case ChannelNativeSystemMessage:
		return "Native · system"
	case ChannelClaudeAppendSystemPrompt:
		return "Claude · --append-system-prompt"
	case ChannelCodexDeveloperInstructions:
		return "Codex · instructions"
	case ChannelAGYACPNative:
		return "AGY · 原生附加"
	case ChannelAGYFirstTurnHostContext:
		return "AGY · 首轮附注"
	default:
		return engineChannel
	}
}

// LayerDisplayMeta maps a LayerCategory to its canonical localized label,
// monospace typography hint, editability flag, and inline edit target key.
func LayerDisplayMeta(cat LayerCategory, fallbackTitle string) (label string, monospace bool, editable bool, editTarget string) {
	switch cat {
	case CategoryHostRuntime:
		return "宿主环境", false, false, ""
	case CategoryTools:
		return "官方技能 (skills/ello)", false, false, ""
	case CategoryGlobalRules:
		return "全局规则", false, true, "global_rules"
	case CategorySoul:
		return "SOUL.md", true, true, "bot_soul"
	case CategoryMemory:
		return "MEMORY.md", true, false, ""
	case CategoryCoreRules:
		return "行为规范", false, false, ""
	case CategoryFirstRun:
		return "首次引导 (First Run)", false, false, ""
	case CategorySkillPointer:
		if trimmed := strings.TrimSpace(fallbackTitle); trimmed != "" {
			return trimmed, false, false, ""
		}
		return "技能索引", false, false, ""
	default:
		if trimmed := strings.TrimSpace(fallbackTitle); trimmed != "" {
			return trimmed, false, false, ""
		}
		return string(cat), false, false, ""
	}
}

// AssemblePreview executes Assemble and projects its layers into a PreviewResult.
//
// Invariants:
//   - Always reuses Assemble(ctx, in) directly so prompt-preview stays 100%
//     aligned with live harness prompt injection.
//   - Retains an editable `global_rules` layer (tokens: 0, content: "") even
//     when $ELLO_HOME/RULES.md is absent or empty, attaching the authoritative
//     raw-file strong ETag so clients can create RULES.md in place without
//     wasting LLM tokens during live runs.
//   - Every editable layer carries its authoritative 16-hex SHA-256 ETag over
//     raw on-disk bytes, while every layer's Content passes through the
//     configured SecretRedactor as defense-in-depth.
func (a *Assembler) AssemblePreview(ctx context.Context, in Input) (PreviewResult, error) {
	assembled, err := a.Assemble(ctx, in)
	if err != nil {
		return PreviewResult{}, err
	}

	botID := strings.TrimSpace(in.BotID)
	rulesETag, soulETag, memoryETag := a.computePreviewETags(botID, in)

	layers := make([]PreviewLayer, 0, len(assembled.Layers)+1)
	hasGlobalRules := false
	for _, l := range assembled.Layers {
		if l.Category == CategoryGlobalRules {
			hasGlobalRules = true
		}
		layers = append(layers, a.toPreviewLayer(l, rulesETag, soulETag, memoryETag))
	}

	if !hasGlobalRules {
		emptyRules := PreviewLayer{
			ID:             "global_rules",
			Category:       string(CategoryGlobalRules),
			Label:          "全局规则",
			MonospaceLabel: false,
			Editable:       true,
			EditTarget:     "global_rules",
			ETag:           rulesETag,
			Tokens:         0,
			Content:        "",
		}
		layers = insertGlobalRulesLayer(layers, emptyRules)
	}

	var totalTokens int64
	for _, l := range layers {
		totalTokens += l.Tokens
	}

	return PreviewResult{
		BotID:             botID,
		SessionID:         strings.TrimSpace(in.SessionID),
		HarnessID:         string(sse.NormalizeHarnessID(string(in.HarnessID))),
		EngineChannel:     assembled.EngineChannel,
		ChannelLabel:      ChannelLabel(assembled.EngineChannel),
		TotalPromptTokens: totalTokens,
		Layers:            layers,
	}, nil
}

func (a *Assembler) toPreviewLayer(l Layer, rulesETag, soulETag, memoryETag string) PreviewLayer {
	label, mono, editable, editTarget := LayerDisplayMeta(l.Category, l.Title)
	var etag string
	switch l.Category {
	case CategoryGlobalRules:
		etag = rulesETag
	case CategorySoul:
		etag = soulETag
	case CategoryMemory:
		etag = memoryETag
	}
	content := l.Content
	if a != nil && a.redactor != nil && content != "" {
		content = a.redactor.RedactText(content)
	}
	var trunc int32
	if l.TruncatedLines > 0 {
		trunc = int32(l.TruncatedLines)
	}
	return PreviewLayer{
		ID:             l.ID,
		Category:       string(l.Category),
		Label:          label,
		MonospaceLabel: mono,
		Editable:       editable,
		EditTarget:     editTarget,
		ETag:           etag,
		Tokens:         l.TokenEstimate,
		TruncatedLines: trunc,
		Content:        content,
	}
}

func insertGlobalRulesLayer(layers []PreviewLayer, item PreviewLayer) []PreviewLayer {
	insertAt := len(layers)
	for i, l := range layers {
		if l.Category == string(CategoryTools) {
			insertAt = i + 1
			break
		}
		if l.Category == string(CategorySoul) {
			insertAt = i
			break
		}
	}
	out := make([]PreviewLayer, 0, len(layers)+1)
	out = append(out, layers[:insertAt]...)
	out = append(out, item)
	out = append(out, layers[insertAt:]...)
	return out
}

func (a *Assembler) computePreviewETags(botID string, in Input) (rulesETag, soulETag, memoryETag string) {
	emptyETag := computeStrongETag(nil)
	rulesETag, soulETag, memoryETag = emptyETag, emptyETag, emptyETag
	if a == nil || a.elloHome == "" {
		return rulesETag, soulETag, memoryETag
	}
	sb, err := safefs.Open(a.elloHome)
	if err != nil {
		return rulesETag, soulETag, memoryETag
	}
	defer func() { _ = sb.Close() }()

	if raw, ok := a.readConfinedRawBytes(sb, "RULES.md"); ok {
		rulesETag = computeStrongETag(raw)
	}
	var botMemRaw []byte
	if safeBot, ok := safeBotSegment(botID); ok {
		if raw, found := a.readConfinedRawBytes(sb, "bots/"+safeBot+"/SOUL.md"); found {
			soulETag = computeStrongETag(raw)
		}
		if raw, found := a.readConfinedRawBytes(sb, "bots/"+safeBot+"/MEMORY.md"); found {
			botMemRaw = raw
			memoryETag = computeStrongETag(raw)
		}
	}

	// Incorporate any non-empty bound project MEMORY.md bytes into the read-only
	// memory layer ETag while preserving exact raw-file ETag parity when unbound.
	bound := resolveBoundProjects(in)
	if len(bound) > 0 {
		h := sha256.New()
		_, _ = h.Write(botMemRaw)
		hasProjMem := false
		for _, bp := range bound {
			if raw, found := a.readConfinedRawBytes(sb, "projects/"+bp.ID+"/memory/MEMORY.md"); found && len(strings.TrimSpace(string(raw))) > 0 {
				hasProjMem = true
				_, _ = h.Write([]byte("\n--project:" + bp.ID + "--\n"))
				_, _ = h.Write(raw)
			}
		}
		if hasProjMem {
			memoryETag = hex.EncodeToString(h.Sum(nil))[:16]
		}
	}
	return rulesETag, soulETag, memoryETag
}

func (a *Assembler) readConfinedRawBytes(sb *safefs.Sandbox, relSlash string) ([]byte, bool) {
	if sb == nil {
		return nil, false
	}
	if _, _, err := sb.Resolve(relSlash, false); err != nil {
		return nil, false
	}
	f, err := sb.OSRoot().Open(relSlash)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false
		}
		return nil, false
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false
	}
	return data, true
}

func computeStrongETag(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}
