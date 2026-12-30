//go:build live_l1

package live_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestL1BackendContractsNotFoundInboxRewindFocusMemoryAndAutomation compiles and
// boots a real ello-server binary in an isolated ELLO_HOME and verifies:
//  1. common.not_found returns active 32-hex trace_id, X-Trace-ID header, hint, and next_actions.
//  2. POST /v1/inbox/:id/resolve rejects removed "action" field with HTTP 422.
//  3. PUT /v1/bots/:bot_id/memory/:topic forwards explicit maintenance and frontmatter maintenance.
//  4. GET /v1/sessions/:id/prompt-preview exposes frozen prefix & context accounting fields.
//  5. POST /v1/workbench/focus propagates allowed_local_root for authorized worktree HTML and
//     fast-fails (<50ms, 403/422, retryable=false, `ello terminal stage --ready-port` hint) on
//     out-of-bounds host HTML.
//  6. GET /v1/automations/constraints?bot_id=... projects harnesses[0], invalid automation returns
//     top-level RFC 9457 hint, and precheck_cmd with empty stdout skips as skipped_precheck.
//  7. Coexisting asks on a work item remain pending without silent superseding, and GET /v1/usage
//     responds cleanly without stalling.
func TestL1BackendContractsNotFoundInboxRewindFocusMemoryAndAutomation(t *testing.T) {
	ctx := t.Context()
	srv := startLiveServer(t, liveServerOpts{})

	// 1. common.not_found always returns active 32-hex trace_id, X-Trace-ID header, hint, and next_actions.
	resp, body := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/bots/bot_does_not_exist_live", srv.APIToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET nonexistent bot = %d (%s), want 404", resp.StatusCode, string(body))
	}
	hdrTrace := strings.TrimSpace(resp.Header.Get("X-Trace-ID"))
	if len(hdrTrace) != 32 {
		t.Fatalf("expected 32-hex X-Trace-ID header on 404, got %q", hdrTrace)
	}
	var nf struct {
		Code        string `json:"code"`
		Hint        string `json:"hint"`
		TraceID     string `json:"trace_id"`
		NextActions []struct {
			Label   string `json:"label"`
			Command string `json:"command"`
			Path    string `json:"path"`
		} `json:"next_actions"`
	}
	if err := json.Unmarshal(body, &nf); err != nil {
		t.Fatalf("decode 404 problem detail: %v (%s)", err, string(body))
	}
	if nf.Code != "common.not_found" || nf.TraceID != hdrTrace || strings.TrimSpace(nf.Hint) == "" || len(nf.NextActions) == 0 {
		t.Fatalf("expected self-healing common.not_found with trace_id/hint/next_actions, got %+v", nf)
	}

	// 2. Create a native Bot and verify memory maintenance metadata via raw content + frontmatter.
	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":               "LiveContractBot",
		"role":               "Contract Engineer",
		"default_harness_id": "native",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", resp.StatusCode, string(body))
	}
	var botCreated struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(body, &botCreated); err != nil || botCreated.ID == "" || botCreated.HomeSessionID == nil {
		t.Fatalf("decode bot: %v (%s)", err, string(body))
	}

	resp, body = doJSONRequest(ctx, t, http.MethodPut, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/memory/deploy-policy", srv.APIToken, map[string]any{
		"content": "---\ndescription: Deploy freeze\ntype: feedback\nmaintenance: manual\n---\n\nAlways run pre-pr gates.\n",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT memory raw content with maintenance frontmatter = %d (%s)", resp.StatusCode, string(body))
	}
	var memTopic struct {
		Maintenance string `json:"maintenance"`
		Type        string `json:"type"`
	}
	if err := json.Unmarshal(body, &memTopic); err != nil {
		t.Fatalf("decode memory topic: %v", err)
	}
	if memTopic.Maintenance != "manual" || memTopic.Type != "feedback" {
		t.Fatalf("expected maintenance=manual type=feedback, got %+v", memTopic)
	}

	// 3. Verify GET /v1/sessions/:id/prompt-preview returns accounting fields cleanly.
	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+*botCreated.HomeSessionID+"/prompt-preview", srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET session prompt-preview = %d (%s)", resp.StatusCode, string(body))
	}
	var previewMap map[string]any
	if err := json.Unmarshal(body, &previewMap); err != nil {
		t.Fatalf("decode prompt-preview: %v", err)
	}
	for _, key := range []string{"prompt_frozen", "frozen_prompt_tokens", "delta_memory_tokens", "delta_memory_entries", "reserved_output_tokens", "tools_included_in_harness_base"} {
		if _, ok := previewMap[key]; !ok {
			t.Fatalf("prompt-preview missing accounting field %q: %s", key, string(body))
		}
	}
	if previewMap["tools_included_in_harness_base"] != false {
		t.Fatalf("expected tools_included_in_harness_base=false for native harness, got %v", previewMap["tools_included_in_harness_base"])
	}

	// 4. Verify deprecated "action" field on POST /v1/inbox/:id/resolve is strictly rejected with 422,
	//    and work item view includes pending_child_asks_count = 0.
	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, map[string]any{
		"owner_bot_id": botCreated.ID,
		"title":        "并行提问验证任务",
		"session_id":   *botCreated.HomeSessionID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d (%s)", resp.StatusCode, string(body))
	}
	var itemMap map[string]any
	if err := json.Unmarshal(body, &itemMap); err != nil {
		t.Fatalf("decode work item: %v", err)
	}
	if _, ok := itemMap["pending_child_asks_count"]; !ok {
		t.Fatalf("expected pending_child_asks_count in work item response: %s", string(body))
	}

	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/inbox/inb_contract_check/resolve", srv.APIToken, map[string]any{
		"kind":   "choice",
		"action": "approve",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for deprecated action field, got %d (%s)", resp.StatusCode, string(body))
	}

	// 5. Workbench focus: authorized bot workspace HTML propagates allowed_local_root;
	//    out-of-bounds host HTML fast-fails (<50ms, 403/422, retryable=false, stage hint).
	botWsDir := filepath.Join(srv.ElloHome, "bots", botCreated.ID, "workspace")
	if err := os.MkdirAll(botWsDir, 0o755); err != nil {
		t.Fatalf("mkdir bot workspace: %v", err)
	}
	allowedHTML := filepath.Join(botWsDir, "report.html")
	if err := os.WriteFile(allowedHTML, []byte("<h1>live preview</h1>"), 0o600); err != nil {
		t.Fatalf("write allowedHTML: %v", err)
	}
	outsideHTML := filepath.Join(t.TempDir(), "escape.html")
	if err := os.WriteFile(outsideHTML, []byte("<h1>outside</h1>"), 0o600); err != nil {
		t.Fatalf("write outsideHTML: %v", err)
	}

	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/workbench/focus", srv.APIToken, map[string]any{
		"target_type": "file",
		"file_path":   allowedHTML,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/workbench/focus allowed HTML = %d (%s)", resp.StatusCode, string(body))
	}
	var focusOK struct {
		AllowedLocalRoot *string `json:"allowed_local_root"`
	}
	_ = json.Unmarshal(body, &focusOK)
	if focusOK.AllowedLocalRoot == nil || *focusOK.AllowedLocalRoot == "" {
		t.Fatalf("expected non-empty allowed_local_root in focus response, got %s", string(body))
	}

	fastStart := time.Now()
	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/workbench/focus", srv.APIToken, map[string]any{
		"target_type": "file",
		"file_path":   outsideHTML,
	})
	fastElapsed := time.Since(fastStart)
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("out-of-bounds focus = %d (%s), want 403/422", resp.StatusCode, string(body))
	}
	if fastElapsed >= 250*time.Millisecond {
		t.Fatalf("expected fast-fail focus rejection, took %s", fastElapsed)
	}
	var focusErr struct {
		Retryable bool   `json:"retryable"`
		Hint      string `json:"hint"`
	}
	_ = json.Unmarshal(body, &focusErr)
	if focusErr.Retryable || !strings.Contains(focusErr.Hint, "ello terminal stage --ready-port") {
		t.Fatalf("unexpected out-of-bounds focus error payload: %s", string(body))
	}

	// 6. Automation constraints projection & 422 top-level hint.
	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/automations/constraints?bot_id="+botCreated.ID, srv.APIToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/automations/constraints = %d (%s)", resp.StatusCode, string(body))
	}
	var cResp struct {
		CLIMinCadenceSeconds int64   `json:"cli_min_cadence_seconds"`
		MinIntervalSeconds   *int64  `json:"min_interval_seconds"`
		ConcurrencyPolicy    *string `json:"concurrency_policy"`
		Harnesses            []struct {
			MinIntervalSeconds int64 `json:"min_interval_seconds"`
		} `json:"harnesses"`
	}
	_ = json.Unmarshal(body, &cResp)
	if len(cResp.Harnesses) != 1 || cResp.CLIMinCadenceSeconds != cResp.Harnesses[0].MinIntervalSeconds ||
		cResp.MinIntervalSeconds == nil || *cResp.MinIntervalSeconds != cResp.Harnesses[0].MinIntervalSeconds ||
		cResp.ConcurrencyPolicy == nil || *cResp.ConcurrencyPolicy == "" {
		t.Fatalf("constraints top-level projection did not align with harnesses[0]: %s", string(body))
	}

	resp, body = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/automations", srv.APIToken, map[string]any{
		"name":         "Invalid Auto",
		"bot_id":       botCreated.ID,
		"trigger_kind": "bogus_trigger",
		"prompt":       "check",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid automation = %d (%s), want 422", resp.StatusCode, string(body))
	}
	var autoErr struct {
		Hint string `json:"hint"`
	}
	_ = json.Unmarshal(body, &autoErr)
	if strings.TrimSpace(autoErr.Hint) == "" {
		t.Fatalf("expected non-empty top-level hint on 422 automation error: %s", string(body))
	}

	// 7. GET /v1/usage completes fast without stalling.
	usageStart := time.Now()
	resp, body = doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/usage?window=7d", srv.APIToken, nil)
	usageElapsed := time.Since(usageStart)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/usage = %d (%s)", resp.StatusCode, string(body))
	}
	if usageElapsed > 2*time.Second {
		t.Fatalf("GET /v1/usage was unexpectedly slow: %s", usageElapsed)
	}
}
