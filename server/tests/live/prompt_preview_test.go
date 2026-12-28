//go:build live_l1

package live_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestL1PromptPreviewGlobalRulesAndMemoryIndex boots a real compiled
// ello-server binary under an isolated ELLO_HOME and verifies:
//   - GET/PUT /v1/settings/global-rules (empty -> create -> 409 -> update)
//   - GET /v1/bots/:bot_id/memory-index (read-only derived index, direct PUT rejected)
//   - GET /v1/bots/:bot_id/prompt-preview & GET /v1/sessions/:sid/prompt-preview
//     (layers, authoritative ETags, non-zero tokens, zero secret leakage, First Run)
func TestL1PromptPreviewGlobalRulesAndMemoryIndex(t *testing.T) {
	ctx := t.Context()
	srv := startLiveServer(t, liveServerOpts{})

	// 1. Global RULES.md starts empty (exists=false) with deterministic 16-hex ETag.
	resp, body := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/settings/global-rules", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/settings/global-rules = %d (%s)", resp.StatusCode, string(body))
	}
	var emptyRules struct {
		Content   string `json:"content"`
		ETag      string `json:"etag"`
		Exists    bool   `json:"exists"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(body, &emptyRules); err != nil {
		t.Fatalf("decode empty global-rules: %v", err)
	}
	if emptyRules.Exists || emptyRules.Content != "" || len(emptyRules.ETag) != 16 {
		t.Fatalf("unexpected initial global-rules: %+v", emptyRules)
	}

	// 2. First create RULES.md (embedding live APIToken to prove redaction on preview).
	rulesV1 := "# Host Global Rules\nDo not print " + srv.APIToken + ".\n"
	resp, body = doJSONRequest(ctx, t, http.MethodPut, srv.BaseURL+"/v1/settings/global-rules", srv.APIToken, map[string]any{
		"content":       rulesV1,
		"expected_etag": emptyRules.ETag,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /v1/settings/global-rules create = %d (%s)", resp.StatusCode, string(body))
	}
	var rulesDoc struct {
		Content   string `json:"content"`
		ETag      string `json:"etag"`
		Exists    bool   `json:"exists"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(body, &rulesDoc); err != nil {
		t.Fatalf("decode created global-rules: %v", err)
	}
	if !rulesDoc.Exists || rulesDoc.Content != rulesV1 || rulesDoc.ETag == emptyRules.ETag {
		t.Fatalf("unexpected created global-rules: %+v", rulesDoc)
	}

	// 3. Stale ETag returns 409 CONFLICT.
	resp, body = doJSONRequest(ctx, t, http.MethodPut, srv.BaseURL+"/v1/settings/global-rules", srv.APIToken, map[string]any{
		"content":       "stale",
		"expected_etag": emptyRules.ETag,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("PUT global-rules stale etag = %d, want 409 (%s)", resp.StatusCode, string(body))
	}

	// 4. Create Bot and verify read-only /v1/bots/:id/memory-index derived from topic writes.
	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":               "LivePromptBot",
		"role":               "Live Test Engineer",
		"default_harness_id": "native",
		"initial_soul":       "# LivePromptBot\nSecret guard " + srv.APIToken + ".\n",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", resp.StatusCode, string(body))
	}
	var botCreated struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(body, &botCreated); err != nil || botCreated.ID == "" {
		t.Fatalf("decode bot: %v (%s)", err, string(body))
	}

	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/memory-index", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET memory-index = %d (%s)", resp.StatusCode, string(body))
	}
	var memInit struct {
		BotID     string `json:"bot_id"`
		Content   string `json:"content"`
		ETag      string `json:"etag"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(body, &memInit); err != nil {
		t.Fatalf("decode memory-index: %v", err)
	}

	// Direct PUT /memory-index is removed (read-only derived index).
	resp, _ = doJSONRequest(ctx, t, http.MethodPut, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/memory-index", srv.APIToken, map[string]any{
		"content":       "direct write blocked",
		"expected_etag": memInit.ETag,
	})
	if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("PUT memory-index = %d, want 405/404", resp.StatusCode)
	}

	resp, body = doJSONRequest(ctx, t, http.MethodPut, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/memory/live-verified", srv.APIToken, map[string]any{
		"description": "Live L1 verified",
		"type":        "reference",
		"body":        "Durable memory verified in isolated ELLO_HOME.",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT memory/live-verified = %d (%s)", resp.StatusCode, string(body))
	}
	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/memory-index", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET updated memory-index = %d (%s)", resp.StatusCode, string(body))
	}
	var memUpdated struct {
		ETag string `json:"etag"`
	}
	if err := json.Unmarshal(body, &memUpdated); err != nil {
		t.Fatalf("decode updated memory-index: %v", err)
	}

	// Verify only top-level bots/<id>/MEMORY.md is written on disk (no duplicate memory/MEMORY.md).
	topRaw, err := os.ReadFile(filepath.Join(srv.ElloHome, "bots", botCreated.ID, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read top MEMORY.md: %v", err)
	}
	if !strings.Contains(string(topRaw), "live-verified") {
		t.Fatalf("derived MEMORY.md missing topic link: got=%q", string(topRaw))
	}
	if _, statErr := os.Stat(filepath.Join(srv.ElloHome, "bots", botCreated.ID, "memory", "MEMORY.md")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no duplicate memory/MEMORY.md, stat err = %v", statErr)
	}

	// 5. Verify Bot-level and Session-level prompt-preview responses.
	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/prompt-preview", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET bot prompt-preview = %d (%s)", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), srv.APIToken) {
		t.Fatalf("bot prompt-preview leaked raw API token")
	}

	var botPrev struct {
		BotID             string `json:"bot_id"`
		SessionID         string `json:"session_id"`
		ChannelLabel      string `json:"channel_label"`
		TotalPromptTokens int64  `json:"total_prompt_tokens"`
		Layers            []struct {
			Category   string `json:"category"`
			EditTarget string `json:"edit_target"`
			ETag       string `json:"etag"`
			Tokens     int64  `json:"tokens"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(body, &botPrev); err != nil {
		t.Fatalf("decode bot prompt-preview: %v", err)
	}
	if botPrev.BotID != botCreated.ID || botPrev.SessionID != "" || botPrev.ChannelLabel != "Native · system" || botPrev.TotalPromptTokens <= 0 {
		t.Fatalf("unexpected bot prompt-preview: %+v", botPrev)
	}

	homeSID := ""
	if botCreated.HomeSessionID != nil {
		homeSID = *botCreated.HomeSessionID
	}
	if homeSID == "" {
		resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, map[string]any{
			"bot_id":       botCreated.ID,
			"session_kind": "home",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/sessions = %d (%s)", resp.StatusCode, string(body))
		}
		var s struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &s); err != nil {
			t.Fatalf("decode session: %v", err)
		}
		homeSID = s.ID
	}

	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+homeSID+"/prompt-preview", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET session prompt-preview = %d (%s)", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), srv.APIToken) {
		t.Fatalf("session prompt-preview leaked raw API token")
	}
	if !strings.Contains(string(body), `"category":"first_run"`) {
		t.Fatalf("expected first_run layer on brand-new home session preview: %s", string(body))
	}
	if !strings.Contains(string(body), `"etag":"`+rulesDoc.ETag+`"`) || !strings.Contains(string(body), `"etag":"`+memUpdated.ETag+`"`) {
		t.Fatalf("expected authoritative rules & memory ETags in session prompt-preview: %s", string(body))
	}
}
