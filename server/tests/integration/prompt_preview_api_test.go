package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
)

func doAuthedJSON(
	t *testing.T,
	method, url, token string,
	payload any,
) (int, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw
}

func TestPromptPreviewGlobalRulesAndMemoryIndexEndToEnd(t *testing.T) {
	rt, dataDir, cleanup := startAssembledTestServer(t)
	defer cleanup()

	// 1. Auth guard check on new routes.
	if code, _ := doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/settings/global-rules", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/settings/global-rules = %d, want 401", code)
	}

	// 2. Global RULES.md lifecycle: empty -> create -> 409 -> update.
	code, raw := doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/settings/global-rules", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/settings/global-rules = %d (%s)", code, string(raw))
	}
	var emptyRules authmodel.GlobalRulesDocument
	if err := json.Unmarshal(raw, &emptyRules); err != nil {
		t.Fatalf("unmarshal GlobalRulesDocument: %v", err)
	}
	if emptyRules.GetExists() || emptyRules.GetContent() != "" || len(emptyRules.GetEtag()) != 16 {
		t.Fatalf("unexpected empty global rules: %+v", &emptyRules)
	}

	// Missing content field returns 422.
	if code, _ := doAuthedJSON(t, http.MethodPut, rt.BaseURL+"/v1/settings/global-rules", rt.APIToken, map[string]any{
		"expected_etag": emptyRules.GetEtag(),
	}); code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT global-rules without content = %d, want 422", code)
	}

	// Create RULES.md containing the live API token to verify SecretRedactor scrubbing on preview.
	rulesContent := "# Global Rules\nNever leak " + rt.APIToken + " in prompts.\n"
	code, raw = doAuthedJSON(t, http.MethodPut, rt.BaseURL+"/v1/settings/global-rules", rt.APIToken, map[string]any{
		"content":       rulesContent,
		"expected_etag": emptyRules.GetEtag(),
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /v1/settings/global-rules create = %d (%s)", code, string(raw))
	}
	var createdRules authmodel.GlobalRulesDocument
	if err := json.Unmarshal(raw, &createdRules); err != nil {
		t.Fatalf("unmarshal created rules: %v", err)
	}
	if !createdRules.GetExists() || createdRules.GetContent() != rulesContent || createdRules.GetEtag() == emptyRules.GetEtag() {
		t.Fatalf("unexpected created rules: %+v", &createdRules)
	}

	// Stale ETag returns 409.
	if code, _ := doAuthedJSON(t, http.MethodPut, rt.BaseURL+"/v1/settings/global-rules", rt.APIToken, map[string]any{
		"content":       "conflict",
		"expected_etag": emptyRules.GetEtag(),
	}); code != http.StatusConflict {
		t.Fatalf("PUT /v1/settings/global-rules stale etag = %d, want 409", code)
	}

	// 3. Create Bot (which automatically provisions home session, SOUL.md, and MEMORY.md).
	code, raw = doAuthedJSON(t, http.MethodPost, rt.BaseURL+"/v1/bots", rt.APIToken, map[string]any{
		"name":               "PromptInspector",
		"role":               "Backend Engineer",
		"default_harness_id": "claude",
		"initial_soul":       "# PromptInspector\nVerify API token " + rt.APIToken + " stays scrubbed.\n",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", code, string(raw))
	}
	var createdBot struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(raw, &createdBot); err != nil || createdBot.ID == "" {
		t.Fatalf("decode created bot: %v (%s)", err, string(raw))
	}

	// 4. GET read-only derived /v1/bots/:bot_id/memory-index (PUT removed; derived via topic write).
	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/bots/"+createdBot.ID+"/memory-index", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/bots/:id/memory-index = %d (%s)", code, string(raw))
	}
	var memDoc botmodel.BotMemoryIndexDocument
	if err := json.Unmarshal(raw, &memDoc); err != nil {
		t.Fatalf("decode BotMemoryIndexDocument: %v", err)
	}
	if memDoc.GetBotId() != createdBot.ID || len(memDoc.GetEtag()) != 16 {
		t.Fatalf("unexpected memory index doc: %+v", &memDoc)
	}

	if code, _ := doAuthedJSON(t, http.MethodPut, rt.BaseURL+"/v1/bots/"+createdBot.ID+"/memory-index", rt.APIToken, map[string]any{
		"content":       "direct write blocked",
		"expected_etag": memDoc.GetEtag(),
	}); code != http.StatusMethodNotAllowed && code != http.StatusNotFound {
		t.Fatalf("PUT memory-index expected 405/404 on read-only index, got %d", code)
	}

	code, raw = doAuthedJSON(t, http.MethodPut, rt.BaseURL+"/v1/bots/"+createdBot.ID+"/memory/open-root-rule", rt.APIToken, map[string]any{
		"description": "Prefer Go 1.25 os.OpenRoot",
		"type":        "feedback",
		"body":        "Always isolate filesystem sandboxes via Go 1.25 os.OpenRoot.",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /v1/bots/:id/memory/open-root-rule = %d (%s)", code, string(raw))
	}
	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/bots/"+createdBot.ID+"/memory-index", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET updated memory-index = %d (%s)", code, string(raw))
	}
	var updatedMem botmodel.BotMemoryIndexDocument
	if err := json.Unmarshal(raw, &updatedMem); err != nil {
		t.Fatalf("decode updated memory index: %v", err)
	}
	topBytes, err := os.ReadFile(filepath.Join(dataDir, "bots", createdBot.ID, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read top MEMORY.md: %v", err)
	}
	if !strings.Contains(string(topBytes), "open-root-rule") {
		t.Fatalf("derived MEMORY.md missing topic link: got=%q", string(topBytes))
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "bots", createdBot.ID, "memory", "MEMORY.md")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no duplicate memory/MEMORY.md, stat err = %v", statErr)
	}

	// Read authoritative SOUL ETag for cross-checking prompt-preview.
	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/bots/"+createdBot.ID+"/soul", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/bots/:id/soul = %d (%s)", code, string(raw))
	}
	var soulDoc botmodel.SoulDocument
	if err := json.Unmarshal(raw, &soulDoc); err != nil {
		t.Fatalf("decode SoulDocument: %v", err)
	}

	// 5. GET /v1/bots/:bot_id/prompt-preview (bot-level preview without active session).
	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/bots/"+createdBot.ID+"/prompt-preview", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/bots/:id/prompt-preview = %d (%s)", code, string(raw))
	}
	if strings.Contains(string(raw), rt.APIToken) {
		t.Fatalf("bot prompt-preview leaked raw API token")
	}
	var botPreview sessionmodel.PromptPreviewView
	if err := json.Unmarshal(raw, &botPreview); err != nil {
		t.Fatalf("decode bot PromptPreviewView: %v", err)
	}
	if botPreview.GetBotId() != createdBot.ID ||
		botPreview.GetSessionId() != "" ||
		botPreview.GetHarnessId() != "claude" ||
		botPreview.GetEngineChannel() != "claude:append_system_prompt" ||
		botPreview.GetChannelLabel() != "Claude · --append-system-prompt" ||
		botPreview.GetTotalPromptTokens() <= 0 {
		t.Fatalf("unexpected bot prompt preview header: %+v", &botPreview)
	}
	assertEditableETags(t, botPreview.GetLayers(), createdRules.GetEtag(), soulDoc.GetEtag(), updatedMem.GetEtag())

	// 6. Create Home session (or use provisioned home session) and verify First Run visibility before vs after assistant turn.
	homeSID := ""
	if createdBot.HomeSessionID != nil && *createdBot.HomeSessionID != "" {
		homeSID = *createdBot.HomeSessionID
	} else {
		code, raw = doAuthedJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions", rt.APIToken, map[string]any{
			"bot_id":       createdBot.ID,
			"session_kind": "home",
			"harness_id":   "agy",
		})
		if code != http.StatusCreated {
			t.Fatalf("POST /v1/sessions (home) = %d (%s)", code, string(raw))
		}
		var sess struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &sess); err != nil {
			t.Fatalf("decode session: %v", err)
		}
		homeSID = sess.ID
	}

	// Switch session harness to agy and test AGY fallback channel toggle.
	rt.Sessions.SetAGYFallbackHostContextProvider(func(_ context.Context) bool { return true })
	if _, err := rt.DB.WriterQuery.Session.WithContext(t.Context()).
		Where(rt.DB.WriterQuery.Session.ID.Eq(homeSID)).
		Update(rt.DB.WriterQuery.Session.HarnessID, "agy"); err != nil {
		t.Fatalf("update session harness to agy: %v", err)
	}

	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/"+homeSID+"/prompt-preview", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/:sid/prompt-preview (first run) = %d (%s)", code, string(raw))
	}
	if strings.Contains(string(raw), rt.APIToken) {
		t.Fatalf("session prompt-preview leaked raw API token")
	}
	var sessPreview sessionmodel.PromptPreviewView
	if err := json.Unmarshal(raw, &sessPreview); err != nil {
		t.Fatalf("decode session PromptPreviewView: %v", err)
	}
	if sessPreview.GetSessionId() != homeSID ||
		sessPreview.GetEngineChannel() != "agy:first_turn_host_context" ||
		sessPreview.GetChannelLabel() != "AGY · 首轮附注" {
		t.Fatalf("unexpected session prompt preview header: %+v", &sessPreview)
	}
	if !hasLayerCategory(sessPreview.GetLayers(), "first_run") {
		t.Fatalf("expected first_run layer on brand-new home session")
	}

	// Insert an assistant node and verify first_run disappears on next preview,
	// and switch AGY provider back to native ACP channel.
	rt.Sessions.SetAGYFallbackHostContextProvider(func(_ context.Context) bool { return false })
	roleAssistant := "assistant"
	if err := rt.DB.WriterQuery.SessionNode.WithContext(t.Context()).Create(&model.SessionNode{
		NodeID:           "node_assistant_1",
		SessionID:        homeSID,
		Seq:              1,
		Kind:             "message",
		Role:             &roleAssistant,
		IsOnActiveBranch: 1,
		CreatedAt:        rt.DB.NowISO(),
	}); err != nil {
		t.Fatalf("insert assistant session_node: %v", err)
	}

	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/"+homeSID+"/prompt-preview", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/:sid/prompt-preview (after assistant turn) = %d (%s)", code, string(raw))
	}
	var afterPreview sessionmodel.PromptPreviewView
	if err := json.Unmarshal(raw, &afterPreview); err != nil {
		t.Fatalf("decode after-turn PromptPreviewView: %v", err)
	}
	if afterPreview.GetEngineChannel() != "agy:acp_native" || afterPreview.GetChannelLabel() != "AGY · 原生附加" {
		t.Fatalf("unexpected AGY native channel header: %+v", &afterPreview)
	}
	if hasLayerCategory(afterPreview.GetLayers(), "first_run") {
		t.Fatalf("expected first_run layer to disappear after assistant message exists")
	}

	// 7. Bind a project and write a project memory topic; verify Home session prompt-preview
	// injects BOTH Bot MEMORY.md and bound Project MEMORY.md with Editable=false.
	projID := "proj_01PREVIEW_BOUND"
	nowISO := rt.DB.NowISO()
	if err := rt.DB.WriterQuery.Project.WithContext(t.Context()).Create(&model.Project{
		ID:           projID,
		Name:         "PreviewBoundRepo",
		RootPath:     t.TempDir(),
		DefaultBotID: &createdBot.ID,
		CreatedAt:    nowISO,
		UpdatedAt:    nowISO,
	}); err != nil {
		t.Fatalf("seed bound project: %v", err)
	}
	code, raw = doAuthedJSON(t, http.MethodPut, rt.BaseURL+"/v1/projects/"+projID+"/memory/shared-contract", rt.APIToken, map[string]any{
		"description": "Shared project OpenAPI contract",
		"type":        "project",
		"body":        "Always keep /v1/ control plane single-sourced.",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /v1/projects/:id/memory/shared-contract = %d (%s)", code, string(raw))
	}
	code, raw = doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/"+homeSID+"/prompt-preview", rt.APIToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/:sid/prompt-preview (with bound project) = %d (%s)", code, string(raw))
	}
	var boundPreview sessionmodel.PromptPreviewView
	if err := json.Unmarshal(raw, &boundPreview); err != nil {
		t.Fatalf("decode bound PromptPreviewView: %v", err)
	}
	var boundMemLayer *sessionmodel.PromptPreviewLayer
	for _, l := range boundPreview.GetLayers() {
		if l.GetCategory() == "memory" {
			boundMemLayer = l
			break
		}
	}
	if boundMemLayer == nil || boundMemLayer.GetEditable() ||
		!strings.Contains(boundMemLayer.GetContent(), "open-root-rule") ||
		!strings.Contains(boundMemLayer.GetContent(), "shared-contract") {
		t.Fatalf("expected Home session prompt-preview memory layer (editable=false) to include both bot & bound project MEMORY.md, got: %+v", boundMemLayer)
	}

	// 8. Unknown session / bot returns 404.
	if code, _ := doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/sess_missing/prompt-preview", rt.APIToken, nil); code != http.StatusNotFound {
		t.Fatalf("GET missing session prompt-preview = %d, want 404", code)
	}
	if code, _ := doAuthedJSON(t, http.MethodGet, rt.BaseURL+"/v1/bots/bot_missing/prompt-preview", rt.APIToken, nil); code != http.StatusNotFound {
		t.Fatalf("GET missing bot prompt-preview = %d, want 404", code)
	}
}

func assertEditableETags(
	t *testing.T,
	layers []*sessionmodel.PromptPreviewLayer,
	wantRules, wantSoul, wantMem string,
) {
	t.Helper()
	found := make(map[string]string, 2)
	var memLayer *sessionmodel.PromptPreviewLayer
	for _, l := range layers {
		if l.GetCategory() == "memory" {
			memLayer = l
		}
		if l.GetEditable() {
			found[l.GetEditTarget()] = l.GetEtag()
		}
	}
	if found["global_rules"] != wantRules {
		t.Fatalf("global_rules etag = %q, want %q", found["global_rules"], wantRules)
	}
	if found["bot_soul"] != wantSoul {
		t.Fatalf("bot_soul etag = %q, want %q", found["bot_soul"], wantSoul)
	}
	if memLayer == nil || memLayer.GetEditable() || memLayer.GetEtag() != wantMem {
		t.Fatalf("memory preview layer = %+v, want Editable=false and etag=%q", memLayer, wantMem)
	}
}

func hasLayerCategory(layers []*sessionmodel.PromptPreviewLayer, cat string) bool {
	for _, l := range layers {
		if l.GetCategory() == cat {
			return true
		}
	}
	return false
}
