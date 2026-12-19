package prompt_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func sha256ETag16(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

func TestChannelLabelTable(t *testing.T) {
	tests := []struct {
		channel string
		want    string
	}{
		{prompt.ChannelNativeSystemMessage, "Native · system"},
		{prompt.ChannelClaudeAppendSystemPrompt, "Claude · --append-system-prompt"},
		{prompt.ChannelCodexDeveloperInstructions, "Codex · instructions"},
		{prompt.ChannelAGYACPNative, "AGY · 原生附加"},
		{prompt.ChannelAGYFirstTurnHostContext, "AGY · 首轮附注"},
	}
	for _, tc := range tests {
		if got := prompt.ChannelLabel(tc.channel); got != tc.want {
			t.Errorf("ChannelLabel(%q) = %q, want %q", tc.channel, got, tc.want)
		}
	}
}

func TestAssemblePreviewEmptyGlobalRulesRetainedForUI(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	botDir := filepath.Join(tmp, "bots", "bot_alpha")
	if err := os.MkdirAll(botDir, 0o700); err != nil {
		t.Fatalf("mkdir botDir: %v", err)
	}
	soulBytes := []byte("# Alpha\nCareful engineer.\n")
	if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), soulBytes, 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}

	asm := prompt.NewAssembler(prompt.Options{ElloHome: tmp})
	in := prompt.Input{
		BotID:       "bot_alpha",
		BotName:     "Alpha",
		SessionID:   "sess_1",
		SessionKind: "home",
		HarnessID:   sse.HarnessNative,
		FirstRun:    false,
	}

	// Live LLM prompt omits empty RULES.md (zero wasted tokens).
	live, err := asm.Assemble(t.Context(), in)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	for _, l := range live.Layers {
		if l.Category == prompt.CategoryGlobalRules {
			t.Fatalf("Assemble must omit empty global_rules layer")
		}
	}

	// Prompt preview retains empty global_rules at index 2 with authoritative empty ETag.
	preview, err := asm.AssemblePreview(t.Context(), in)
	if err != nil {
		t.Fatalf("AssemblePreview: %v", err)
	}
	if preview.TotalPromptTokens != live.TotalTokens() {
		t.Fatalf("TotalPromptTokens = %d, want %d", preview.TotalPromptTokens, live.TotalTokens())
	}
	if preview.ChannelLabel != "Native · system" {
		t.Fatalf("ChannelLabel = %q, want %q", preview.ChannelLabel, "Native · system")
	}
	if len(preview.Layers) != 6 {
		t.Fatalf("len(Layers) = %d, want 6", len(preview.Layers))
	}
	if preview.Layers[0].Category != string(prompt.CategoryHostRuntime) || preview.Layers[0].Label != "宿主环境" {
		t.Fatalf("layer[0] = %+v", preview.Layers[0])
	}
	if preview.Layers[1].Category != string(prompt.CategoryTools) || preview.Layers[1].Label != "官方技能 (skills/ello)" {
		t.Fatalf("layer[1] = %+v", preview.Layers[1])
	}
	gr := preview.Layers[2]
	if gr.Category != string(prompt.CategoryGlobalRules) ||
		gr.Label != "全局规则" ||
		gr.Tokens != 0 ||
		gr.Content != "" ||
		!gr.Editable ||
		gr.EditTarget != "global_rules" ||
		gr.ETag != sha256ETag16(nil) {
		t.Fatalf("unexpected empty global_rules preview layer: %+v", gr)
	}
	soul := preview.Layers[3]
	if soul.Label != "SOUL.md" || !soul.MonospaceLabel || !soul.Editable || soul.EditTarget != "bot_soul" || soul.ETag != sha256ETag16(soulBytes) {
		t.Fatalf("unexpected soul preview layer: %+v", soul)
	}
	mem := preview.Layers[4]
	if mem.Label != "MEMORY.md" || !mem.MonospaceLabel || !mem.Editable || mem.EditTarget != "bot_memory" || mem.ETag != sha256ETag16(nil) {
		t.Fatalf("unexpected memory preview layer: %+v", mem)
	}
	if preview.Layers[5].Category != string(prompt.CategoryCoreRules) || preview.Layers[5].Label != "行为规范" {
		t.Fatalf("layer[5] = %+v", preview.Layers[5])
	}
}

func TestAssemblePreviewRedactionFirstRunAndRawETags(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	const secretVal = "ello_live_secret_token_9876543210"
	reg := eventbus.NewInMemorySecretRegistry(16, 4, secretVal)
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	botDir := filepath.Join(tmp, "bots", "bot_beta")
	if err := os.MkdirAll(botDir, 0o700); err != nil {
		t.Fatalf("mkdir botDir: %v", err)
	}
	rulesBytes := []byte("Never expose " + secretVal + " in output.\n")
	soulBytes := []byte("Soul with token " + secretVal + ".\n")
	memLines := []string{"- fact 1 " + secretVal, "- fact 2", "- fact 3", "- fact 4"}
	memBytes := []byte(strings.Join(memLines, "\n") + "\n")

	if err := os.WriteFile(filepath.Join(tmp, "RULES.md"), rulesBytes, 0o600); err != nil {
		t.Fatalf("write RULES.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), soulBytes, 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(botDir, "MEMORY.md"), memBytes, 0o600); err != nil {
		t.Fatalf("write MEMORY.md: %v", err)
	}

	asm := prompt.NewAssembler(prompt.Options{
		ElloHome:       tmp,
		MaxMemoryLines: 2,
		Redactor:       redactor,
	})
	preview, err := asm.AssemblePreview(t.Context(), prompt.Input{
		BotID:                  "bot_beta",
		BotName:                "Beta",
		BotRole:                "QA " + secretVal,
		SessionID:              "sess_first",
		SessionKind:            "home",
		HarnessID:              sse.HarnessAgy,
		AGYFallbackHostContext: true,
		FirstRun:               true,
	})
	if err != nil {
		t.Fatalf("AssemblePreview: %v", err)
	}
	if preview.EngineChannel != prompt.ChannelAGYFirstTurnHostContext || preview.ChannelLabel != "AGY · 首轮附注" {
		t.Fatalf("channel = (%q, %q)", preview.EngineChannel, preview.ChannelLabel)
	}
	if len(preview.Layers) != 7 {
		t.Fatalf("len(Layers) = %d, want 7 (including first_run)", len(preview.Layers))
	}

	for _, l := range preview.Layers {
		if strings.Contains(l.Content, secretVal) {
			t.Fatalf("layer %q leaked secret value", l.Category)
		}
	}
	if preview.Layers[2].ETag != sha256ETag16(rulesBytes) || preview.Layers[2].Tokens <= 0 {
		t.Fatalf("global_rules layer = %+v", preview.Layers[2])
	}
	if preview.Layers[3].ETag != sha256ETag16(soulBytes) {
		t.Fatalf("soul etag = %q, want %q", preview.Layers[3].ETag, sha256ETag16(soulBytes))
	}
	if preview.Layers[4].ETag != sha256ETag16(memBytes) || preview.Layers[4].TruncatedLines != 2 {
		t.Fatalf("memory layer = %+v (want truncated_lines=2)", preview.Layers[4])
	}
	if preview.Layers[6].Category != string(prompt.CategoryFirstRun) || preview.Layers[6].Label != "首次引导 (First Run)" {
		t.Fatalf("first_run layer = %+v", preview.Layers[6])
	}
}
