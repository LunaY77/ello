package journal

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEstimateItemTokenCountSkipsBase64ImagePayloads(t *testing.T) {
	t.Parallel()

	bigBase64 := strings.Repeat("QUFBQUFBQUFBQUFB", 8192) // ~131 KiB synthetic base64 payload
	textPart, _ := json.Marshal(map[string]string{
		"type": "input_text",
		"text": "Describe this screenshot concisely.",
	})
	imgPart, _ := json.Marshal(map[string]string{
		"type":      "input_image",
		"image_url": "data:image/png;base64," + bigBase64,
	})
	parts := []json.RawMessage{textPart, imgPart}
	raw, _ := json.Marshal(map[string]any{
		"item": map[string]any{"type": "message", "role": "user", "content": parts},
		"meta": map[string]any{"parts": parts},
	})

	tokens := estimateItemTokenCount(parts, raw, true)
	if tokens < estimatedTokensPerImage || tokens > estimatedTokensPerImage+200 {
		t.Fatalf("expected bounded token estimate around %d for text + 1 image, got %d", estimatedTokensPerImage, tokens)
	}

	// Non-image content still uses full BPE estimation.
	plainRaw := []byte(`{"item":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello world"}]}}`)
	plainTokens := estimateItemTokenCount("hello world", plainRaw, false)
	if plainTokens <= 0 {
		t.Fatalf("expected positive token estimate for plain text, got %d", plainTokens)
	}
}
