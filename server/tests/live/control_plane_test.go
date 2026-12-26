//go:build live_l1

package live_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestL1AuthBootstrapAndCLIBinaries verifies authentication enforcement,
// real /v1/health and /v1/bootstrap payloads, zero Bearer-token leakage across
// responses and server logs, and end-to-end execution of the standalone
// compiled `ello` CLI binary against the live daemon.
func TestL1AuthBootstrapAndCLIBinaries(t *testing.T) {
	ctx := t.Context()
	srv := startLiveServer(t, liveServerOpts{})

	// 1. Unauthenticated /v1/health MUST return 401.
	unauthResp, unauthBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/health", "", nil)
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/health = %d, want 401 (%s)", unauthResp.StatusCode, string(unauthBody))
	}

	// 2. Authenticated /v1/health returns 200 with db_ok=true and observability summary.
	healthResp, healthBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/health", srv.APIToken, nil)
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /v1/health = %d, want 200 (%s)", healthResp.StatusCode, string(healthBody))
	}
	var health struct {
		Status           string          `json:"status"`
		APISchemaVersion int             `json:"api_schema_version"`
		DBOK             bool            `json:"db_ok"`
		Observability    json.RawMessage `json:"observability"`
	}
	if err := json.Unmarshal(healthBody, &health); err != nil {
		t.Fatalf("decode /v1/health: %v (%s)", err, string(healthBody))
	}
	if health.Status != "ok" || !health.DBOK || health.APISchemaVersion != 2 || len(health.Observability) == 0 {
		t.Fatalf("unexpected /v1/health payload: %s", string(healthBody))
	}

	// 3. Authenticated /v1/bootstrap returns 200 with observability and harness summaries.
	bootResp, bootBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/bootstrap", srv.APIToken, nil)
	if bootResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /v1/bootstrap = %d, want 200 (%s)", bootResp.StatusCode, string(bootBody))
	}
	var boot struct {
		APISchemaVersion int               `json:"api_schema_version"`
		Observability    json.RawMessage   `json:"observability"`
		Harnesses        []json.RawMessage `json:"harnesses"`
	}
	if err := json.Unmarshal(bootBody, &boot); err != nil {
		t.Fatalf("decode /v1/bootstrap: %v (%s)", err, string(bootBody))
	}
	if boot.APISchemaVersion != 2 || len(boot.Observability) == 0 || len(boot.Harnesses) == 0 {
		t.Fatalf("unexpected /v1/bootstrap payload: %s", string(bootBody))
	}

	// 4. Compiled `ello` CLI binary: version, config check --ping, devices list, and doctor.
	cliEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)

	verOut, verErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv, "version", "--json")
	if err != nil {
		t.Fatalf("ello version --json failed: %v (stderr=%s)", err, verErr)
	}
	var cliVer struct {
		Binary  string `json:"binary"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(verOut), &cliVer); err != nil || cliVer.Binary != "ello" || cliVer.Version == "" {
		t.Fatalf("unexpected ello version JSON: %s (err=%v)", verOut, err)
	}

	cfgOut, cfgErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"doctor", "--ping",
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
	)
	if err != nil {
		t.Fatalf("ello doctor --ping failed: %v (stdout=%s stderr=%s)", err, cfgOut, cfgErr)
	}
	var cfgCheck struct {
		OK          bool `json:"ok"`
		Credentials struct {
			Present bool `json:"present"`
		} `json:"credentials"`
		Server struct {
			Reachable bool   `json:"reachable"`
			Version   string `json:"version"`
		} `json:"server"`
	}
	if err := json.Unmarshal([]byte(cfgOut), &cfgCheck); err != nil || !cfgCheck.OK || !cfgCheck.Server.Reachable || !cfgCheck.Credentials.Present {
		t.Fatalf("unexpected ello doctor --ping JSON: %s (err=%v)", cfgOut, err)
	}

	devOut, devErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"devices", "list",
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
		"--json",
	)
	if err != nil {
		t.Fatalf("ello devices list --json failed: %v (stdout=%s stderr=%s)", err, devOut, devErr)
	}
	var devList struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(devOut), &devList); err != nil {
		t.Fatalf("decode ello devices list JSON: %v (%s)", err, devOut)
	}

	docOut, docErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"doctor",
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
		"--json",
	)
	if err != nil {
		t.Fatalf("ello doctor --json failed: %v (stdout=%s stderr=%s)", err, docOut, docErr)
	}
	var docReport struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(docOut), &docReport); err != nil || !docReport.OK {
		t.Fatalf("unexpected ello doctor JSON: %s (err=%v)", docOut, err)
	}

	// 5. Verify Bearer token never leaked in HTTP responses, CLI diagnostics, or server logs.
	assertNoSecretLeak(t, "/v1/health response", string(healthBody), srv.APIToken)
	assertNoSecretLeak(t, "/v1/bootstrap response", string(bootBody), srv.APIToken)
	assertNoSecretLeak(t, "ello doctor --ping output", cfgOut+cfgErr, srv.APIToken)
	assertNoSecretLeak(t, "ello doctor output", docOut+docErr, srv.APIToken)
	assertNoSecretLeak(t, "ello-server stdout/stderr logs", srv.CombinedLogs(), srv.APIToken)
}

// TestL1RealtimeSSEAndSessionStream verifies sub-second `:connected` first
// frames on both Global SSE (/v1/events/stream) and Session SSE
// (/v1/sessions/:sid/stream), live entity.changed delivery after state
// mutation, and strict single-use stream-ticket invalidation (401 on replay).
func TestL1RealtimeSSEAndSessionStream(t *testing.T) {
	ctx := t.Context()
	srv := startLiveServer(t, liveServerOpts{})

	// 1. Mint a single-use Global SSE stream ticket.
	eventsTicket := issueStreamTicket(ctx, t, srv, "events")

	// 2. Connect Global SSE and assert immediate `:connected` first frame (< 1s).
	globalURL := srv.BaseURL + "/v1/events/stream?ticket=" + url.QueryEscape(eventsTicket)
	start := time.Now()
	globalStream, status, raw := openSSEStream(ctx, t, globalURL, "")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/events/stream = %d, want 200 (%s)", status, string(raw))
	}
	defer globalStream.Close()

	firstFrame, err := globalStream.Next(time.Second)
	if err != nil {
		t.Fatalf("global SSE did not emit :connected within 1s: %v", err)
	}
	if firstFrame.Comment != "connected" {
		t.Fatalf("global SSE first frame = %+v, want comment \"connected\"", firstFrame)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("global SSE :connected took %s, want < 1s", elapsed)
	}

	// 3. Reusing the exact same stream ticket MUST return 401.
	replayStream, replayStatus, replayBody := openSSEStream(ctx, t, globalURL, "")
	if replayStream != nil {
		replayStream.Close()
	}
	if replayStatus != http.StatusUnauthorized {
		t.Fatalf("reused stream-ticket GET /v1/events/stream = %d, want 401 (%s)", replayStatus, string(replayBody))
	}

	// 4. Create a Bot and assert real-time `entity.changed` arrives on Global SSE.
	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name": "l1-sse-bot",
		"role": "dev",
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d, want 201 (%s)", botResp.StatusCode, string(botBody))
	}
	var bot struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(botBody, &bot); err != nil || bot.ID == "" {
		t.Fatalf("decode bot response: %v (%s)", err, string(botBody))
	}

	receivedEntityChanged := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ev, nextErr := globalStream.Next(time.Until(deadline))
		if nextErr != nil {
			t.Fatalf("waiting for entity.changed on global SSE: %v", nextErr)
		}
		if ev.Event == "entity.changed" && strings.Contains(ev.Data, bot.ID) {
			receivedEntityChanged = true
			break
		}
	}
	if !receivedEntityChanged {
		t.Fatalf("did not receive entity.changed for bot %s on /v1/events/stream", bot.ID)
	}

	// 5. Create a Session, mint a session stream ticket, and assert `:connected` < 1s.
	sessResp, sessBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, map[string]any{
		"bot_id": bot.ID,
		"title":  "L1 SSE Session",
	})
	if sessResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d, want 201 (%s)", sessResp.StatusCode, string(sessBody))
	}
	var sess struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(sessBody, &sess); err != nil || sess.ID == "" {
		t.Fatalf("decode session response: %v (%s)", err, string(sessBody))
	}

	sessTicket := issueStreamTicket(ctx, t, srv, "session")
	sessURL := srv.BaseURL + "/v1/sessions/" + url.PathEscape(sess.ID) + "/stream?ticket=" + url.QueryEscape(sessTicket)
	sessStart := time.Now()
	sessStream, sessStatus, sessRaw := openSSEStream(ctx, t, sessURL, "")
	if sessStatus != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/stream = %d, want 200 (%s)", sess.ID, sessStatus, string(sessRaw))
	}
	defer sessStream.Close()

	sessFirst, err := sessStream.Next(time.Second)
	if err != nil {
		t.Fatalf("session SSE did not emit :connected within 1s: %v", err)
	}
	if sessFirst.Comment != "connected" {
		t.Fatalf("session SSE first frame = %+v, want comment \"connected\"", sessFirst)
	}
	if elapsed := time.Since(sessStart); elapsed >= time.Second {
		t.Fatalf("session SSE :connected took %s, want < 1s", elapsed)
	}
}

func issueStreamTicket(ctx context.Context, t *testing.T, srv *liveServer, channel string) string {
	t.Helper()
	resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/auth/stream-ticket", srv.APIToken, map[string]any{
		"channel": channel,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/auth/stream-ticket (%s) = %d, want 200 (%s)", channel, resp.StatusCode, string(body))
	}
	var parsed struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Ticket == "" {
		t.Fatalf("decode stream ticket (%s): %v (%s)", channel, err, string(body))
	}
	return parsed.Ticket
}

// TestL1HarnessModelsHotReloadAndSecretRedaction verifies that writing and
// updating $ELLO_HOME/models.json hot-reloads the native harness catalog
// immediately on GET /v1/harnesses (without restarting or calling /probe) while
// keeping custom API keys absent from HTTP responses and server logs.
func TestL1HarnessModelsHotReloadAndSecretRedaction(t *testing.T) {
	ctx := t.Context()
	const secretAPIKey = "sk-live-secret-never-leak-999"

	// Local loopback stub gateway prevents any external network dial while
	// keeping base_url discovery fast and deterministic.
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer gateway.Close()

	srv := startLiveServer(t, liveServerOpts{})
	modelsPath := filepath.Join(srv.ElloHome, "models.json")

	// Prime the harness cache before writing models.json so the subsequent write
	// proves real on-disk cache invalidation without POST /v1/harnesses/probe.
	initResp, initBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/harnesses", srv.APIToken, nil)
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("initial GET /v1/harnesses = %d (%s)", initResp.StatusCode, string(initBody))
	}

	writeModelsFile := func(defaultID, modelID, displayName string, mtimeOffset time.Duration) {
		t.Helper()
		payload := map[string]any{
			"default":  defaultID,
			"base_url": gateway.URL + "/v1",
			"api_key":  secretAPIKey,
			"models": []map[string]any{
				{
					"id":      modelID,
					"name":    displayName,
					"context": 256000,
					"output":  16384,
					"images":  true,
					"efforts": []string{"medium", "high"},
				},
			},
		}
		raw, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			t.Fatalf("marshal models.json: %v", err)
		}
		if err := os.WriteFile(modelsPath, raw, 0o600); err != nil {
			t.Fatalf("write models.json: %v", err)
		}
		ts := time.Now().Add(mtimeOffset)
		if err := os.Chtimes(modelsPath, ts, ts); err != nil {
			t.Fatalf("chtimes models.json: %v", err)
		}
	}

	// Step 1: Write initial models.json and verify immediate visibility via GET /v1/harnesses.
	writeModelsFile("l1-custom/model-alpha", "l1-custom/model-alpha", "L1 Alpha", 2*time.Second)

	resp1, body1 := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/harnesses", srv.APIToken, nil)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/harnesses #1 = %d (%s)", resp1.StatusCode, string(body1))
	}
	assertNativeModelsContain(t, body1, "l1-custom/model-alpha")
	assertNoSecretLeak(t, "GET /v1/harnesses #1", string(body1), secretAPIKey)

	// Step 2: Update models.json in place and verify zero-restart hot reload without /probe.
	writeModelsFile("l1-custom/model-beta", "l1-custom/model-beta", "L1 Beta", 4*time.Second)

	resp2, body2 := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/harnesses", srv.APIToken, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/harnesses #2 = %d (%s)", resp2.StatusCode, string(body2))
	}
	assertNativeModelsContain(t, body2, "l1-custom/model-beta")
	assertNativeModelsNotContain(t, body2, "l1-custom/model-alpha")
	assertNoSecretLeak(t, "GET /v1/harnesses #2", string(body2), secretAPIKey)
	assertNoSecretLeak(t, "ello-server logs after models.json hot reload", srv.CombinedLogs(), secretAPIKey)
}

func assertNativeModelsContain(t *testing.T, raw []byte, wantModelID string) {
	t.Helper()
	var parsed struct {
		Items []struct {
			HarnessID     string `json:"harness_id"`
			Authenticated *bool  `json:"authenticated"`
			Models        []struct {
				ModelID string `json:"model_id"`
			} `json:"models"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode /v1/harnesses: %v (%s)", err, string(raw))
	}
	for _, item := range parsed.Items {
		if item.HarnessID != "native" {
			continue
		}
		if item.Authenticated == nil || !*item.Authenticated {
			t.Fatalf("expected native harness authenticated=true after models.json update: %s", string(raw))
		}
		for _, m := range item.Models {
			if m.ModelID == wantModelID {
				return
			}
		}
		t.Fatalf("native harness models missing %q: %s", wantModelID, string(raw))
	}
	t.Fatalf("native harness entry missing from /v1/harnesses: %s", string(raw))
}

func assertNativeModelsNotContain(t *testing.T, raw []byte, forbiddenModelID string) {
	t.Helper()
	var parsed struct {
		Items []struct {
			HarnessID string `json:"harness_id"`
			Models    []struct {
				ModelID string `json:"model_id"`
			} `json:"models"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode /v1/harnesses: %v (%s)", err, string(raw))
	}
	for _, item := range parsed.Items {
		if item.HarnessID != "native" {
			continue
		}
		for _, m := range item.Models {
			if m.ModelID == forbiddenModelID {
				t.Fatalf("stale model %q still present in native harness after hot reload: %s", forbiddenModelID, string(raw))
			}
		}
		return
	}
	t.Fatalf("native harness entry missing from /v1/harnesses: %s", string(raw))
}
