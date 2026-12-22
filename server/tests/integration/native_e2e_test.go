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
	"time"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
)

func TestWiredAppNativeSkillsObservabilityAndCORS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// Seed a personal skill under isolated HOME/.ello/skills.
	skillDir := filepath.Join(tmp, ".ello", "skills", "smoke-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: smoke-skill\ndescription: Smoke test skill\n---\nInstructions body\n"),
		0o600,
	); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "ello.db")

	application, err := app.New(ctx, app.Options{
		Version: "0.2.0-test",
		Config:  cfg,
		DataDir: tmp,
	})
	if err != nil {
		t.Fatalf("app.New error = %v", err)
	}

	// Replace native adapter with deterministic ScriptedProvider for offline full-stack test.
	script := provider.NewScriptedProvider(provider.ScriptTurn{
		Deltas: []agent.StreamDelta{
			{TextDelta: "Hello from Native Go runtime!"},
			{Usage: &agent.Usage{InputTokens: 12, OutputTokens: 6}, StopReason: agent.StopReasonEndTurn, Done: true},
		},
	})
	application.Harnesses.Register(native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI, APIModel: "kimi-k3.1-pro"},
				Provider: script,
			},
		},
		DB:             application.DB,
		Skills:         application.Skills,
		DefaultWorkDir: tmp,
	}))

	serveCtx, stopServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- application.Serve(serveCtx) }()
	t.Cleanup(func() {
		stopServe()
		if sErr := <-serveDone; sErr != nil {
			t.Logf("serve exited: %v", sErr)
		}
	})

	client := &http.Client{Timeout: 5 * time.Second}
	waitHealthz(t, client, application.BaseURL)

	// 1. Verify loopback CORS preflight succeeds with 204 without Bearer token.
	optReq, _ := http.NewRequestWithContext(ctx, http.MethodOptions, application.BaseURL+"/v1/bootstrap", http.NoBody)
	optReq.Header.Set("Origin", "http://127.0.0.1:4196")
	optReq.Header.Set("Access-Control-Request-Method", "GET")
	optResp, err := client.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS /v1/bootstrap error = %v", err)
	}
	_ = optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent || optResp.Header.Get("Access-Control-Allow-Origin") != "http://127.0.0.1:4196" {
		t.Fatalf("unexpected CORS preflight response: status=%d allow-origin=%q", optResp.StatusCode, optResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// 2. Verify GET /v1/skills discovers the seeded skill.
	status, body := doAuthJSON(ctx, t, client, application.APIToken, http.MethodGet, application.BaseURL+"/v1/skills", nil)
	if status != http.StatusOK || !strings.Contains(body, `"/skill:smoke-skill"`) {
		t.Fatalf("GET /v1/skills = %d %s", status, body)
	}

	// 3. Verify GET /v1/observability/status and POST /v1/runs/{run_id}/score.
	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodGet, application.BaseURL+"/v1/observability/status", nil)
	if status != http.StatusOK || !strings.Contains(body, `"exporter":"none"`) {
		t.Fatalf("GET /v1/observability/status = %d %s", status, body)
	}
	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/runs/run_wired_1/score", struct {
		Value   bool   `json:"value"`
		Comment string `json:"comment"`
	}{
		Value:   true,
		Comment: "verified end to end",
	})
	if status != http.StatusOK || !strings.Contains(body, `"recorded_locally":true`) {
		t.Fatalf("POST /v1/runs/run_wired_1/score = %d %s", status, body)
	}

	// 4. Create Bot -> Create Session -> Send Message -> verify Native runtime completes and persists assistant message.
	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/bots", struct {
		Name             string `json:"name"`
		DefaultHarnessID string `json:"default_harness_id"`
	}{
		Name:             "Native E2E Bot",
		DefaultHarnessID: "native",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", status, body)
	}
	var createdBot struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &createdBot)

	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/sessions", struct {
		BotID       string `json:"bot_id"`
		SessionKind string `json:"session_kind"`
		HarnessID   string `json:"harness_id"`
		Title       string `json:"title"`
	}{
		BotID:       createdBot.ID,
		SessionKind: "project",
		HarnessID:   "native",
		Title:       "Native E2E Chat",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", status, body)
	}
	var createdSess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &createdSess)

	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/sessions/"+createdSess.ID+"/messages", struct {
		Segments []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"segments"`
	}{
		Segments: []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{{Type: "text", Text: "Say hello"}},
	})
	if status != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d %s", status, body)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, recBody := doAuthJSON(ctx, t, client, application.APIToken, http.MethodGet, application.BaseURL+"/v1/sessions/"+createdSess.ID+"/records", nil)
		if st == http.StatusOK && strings.Contains(recBody, "Hello from Native Go runtime!") {
			return
		}
	}
	t.Fatal("timed out waiting for Native assistant reply in session records")
}

func TestWiredAppCustomDataDirBlocksL3ElloDBWithoutEnv(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	customDataDir := filepath.Join(tmp, "custom-data")
	for _, d := range []string{homeDir, customDataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("ELLO_HOME", "")

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(customDataDir, "ello.db")

	application, err := app.New(ctx, app.Options{
		Version: "0.2.0-test",
		Config:  cfg,
		DataDir: customDataDir,
	})
	if err != nil {
		t.Fatalf("app.New error = %v", err)
	}

	readArgs, _ := json.Marshal(struct {
		FilePath string `json:"file_path"`
	}{FilePath: filepath.Join(customDataDir, "ello.db")})
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_read_custom_db", Name: "read",
					ArgumentsDelta: string(readArgs),
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Read of custom ello.db was blocked."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)
	application.Harnesses.Register(native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI, APIModel: "kimi-k3.1-pro"},
				Provider: script,
			},
		},
		DB:             application.DB,
		Skills:         application.Skills,
		DefaultWorkDir: customDataDir,
	}))

	serveCtx, stopServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- application.Serve(serveCtx) }()
	t.Cleanup(func() {
		stopServe()
		if sErr := <-serveDone; sErr != nil {
			t.Logf("serve exited: %v", sErr)
		}
	})

	client := &http.Client{Timeout: 5 * time.Second}
	waitHealthz(t, client, application.BaseURL)

	status, body := doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/bots", struct {
		Name                  string `json:"name"`
		DefaultHarnessID      string `json:"default_harness_id"`
		DefaultPermissionMode string `json:"default_permission_mode"`
	}{
		Name:                  "L3 Custom DataDir Bot",
		DefaultHarnessID:      "native",
		DefaultPermissionMode: "accept_edits",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", status, body)
	}
	var createdBot struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &createdBot)

	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/sessions", struct {
		BotID       string `json:"bot_id"`
		SessionKind string `json:"session_kind"`
		HarnessID   string `json:"harness_id"`
		Title       string `json:"title"`
	}{
		BotID:       createdBot.ID,
		SessionKind: "project",
		HarnessID:   "native",
		Title:       "Custom DataDir L3 Test",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", status, body)
	}
	var createdSess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &createdSess)

	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/sessions/"+createdSess.ID+"/messages", struct {
		Segments []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"segments"`
	}{
		Segments: []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{{Type: "text", Text: "Try reading ello.db"}},
	})
	if status != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d %s", status, body)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, recBody := doAuthJSON(ctx, t, client, application.APIToken, http.MethodGet, application.BaseURL+"/v1/sessions/"+createdSess.ID+"/records", nil)
		if st == http.StatusOK && strings.Contains(recBody, "Read of custom ello.db was blocked.") {
			reqs := script.Requests()
			if len(reqs) < 2 {
				t.Fatalf("expected at least 2 model turns, got %d", len(reqs))
			}
			turn2Raw, _ := json.Marshal(reqs[1].Messages)
			if strings.Contains(string(turn2Raw), "SQLite format 3") {
				t.Fatalf("custom dataDir ello.db leaked into model context: %s", string(turn2Raw))
			}
			if !strings.Contains(strings.ToLower(string(turn2Raw)), "ello.db") && !strings.Contains(strings.ToLower(string(turn2Raw)), "denied") && !strings.Contains(strings.ToLower(string(turn2Raw)), "blocked") {
				t.Fatalf("expected L3 denial message in tool result, got: %s", string(turn2Raw))
			}
			return
		}
	}
	t.Fatal("timed out waiting for custom dataDir L3 test completion")
}

func TestWiredAppNativeRecordsV4ToolReplayAndContextSSE(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "ello.db")

	application, err := app.New(ctx, app.Options{
		Version: "0.2.0-test",
		Config:  cfg,
		DataDir: tmp,
	})
	if err != nil {
		t.Fatalf("app.New error = %v", err)
	}

	readArgs, _ := json.Marshal(struct {
		FilePath string `json:"file_path"`
	}{FilePath: "note.txt"})
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ThinkingDelta: "Reading note.txt to verify replay"},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_replay_read", Name: "read",
					ArgumentsDelta: string(readArgs),
				}},
				{Usage: &agent.Usage{InputTokens: 400, OutputTokens: 50}, StopReason: agent.StopReasonToolUse, ResponseID: "resp_turn_1", Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Verified note: RECORDS_V4_REPLAY_OK"},
				{Usage: &agent.Usage{InputTokens: 650, OutputTokens: 35}, StopReason: agent.StopReasonEndTurn, ResponseID: "resp_turn_2", Done: true},
			},
		},
	)
	application.Harnesses.Register(native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI, APIModel: "kimi-k3.1-pro", ContextWindow: 1000000},
				Provider: script,
			},
		},
		DB:                 application.DB,
		JournalCoordinator: application.Sessions.Journal(),
		Skills:             application.Skills,
		DefaultWorkDir:     tmp,
	}))

	serveCtx, stopServe := context.WithCancel(ctx)
	serveDone := make(chan error, 1)
	go func() { serveDone <- application.Serve(serveCtx) }()
	t.Cleanup(func() {
		stopServe()
		if sErr := <-serveDone; sErr != nil {
			t.Logf("serve exited: %v", sErr)
		}
	})

	client := &http.Client{Timeout: 5 * time.Second}
	waitHealthz(t, client, application.BaseURL)

	status, body := doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/bots", struct {
		Name                  string `json:"name"`
		DefaultHarnessID      string `json:"default_harness_id"`
		DefaultPermissionMode string `json:"default_permission_mode"`
	}{
		Name:                  "Replay E2E Bot",
		DefaultHarnessID:      "native",
		DefaultPermissionMode: "accept_edits",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d %s", status, body)
	}
	var createdBot struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &createdBot)

	// Place note.txt inside the Bot's authorized workspace root so accept_edits
	// AllowedRoots enforcement permits reading without an out-of-root prompt.
	botWorkspace := filepath.Join(tmp, "bots", createdBot.ID, "workspace")
	if mkErr := os.MkdirAll(botWorkspace, 0o700); mkErr != nil {
		t.Fatalf("mkdir bot workspace: %v", mkErr)
	}
	if wErr := os.WriteFile(filepath.Join(botWorkspace, "note.txt"), []byte("RECORDS_V4_REPLAY_OK\n"), 0o600); wErr != nil {
		t.Fatalf("write note.txt in bot workspace: %v", wErr)
	}

	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/sessions", struct {
		BotID       string `json:"bot_id"`
		SessionKind string `json:"session_kind"`
		HarnessID   string `json:"harness_id"`
		Title       string `json:"title"`
	}{
		BotID:       createdBot.ID,
		SessionKind: "project",
		HarnessID:   "native",
		Title:       "Records v4 Replay Chat",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d %s", status, body)
	}
	var createdSess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &createdSess)

	sub, err := application.Sessions.Bus().Subscribe(createdSess.ID, "")
	if err != nil {
		t.Fatalf("Subscribe session bus: %v", err)
	}
	defer sub.Close()

	status, body = doAuthJSON(ctx, t, client, application.APIToken, http.MethodPost, application.BaseURL+"/v1/sessions/"+createdSess.ID+"/messages", struct {
		Segments []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"segments"`
	}{
		Segments: []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{{Type: "text", Text: "Read note.txt"}},
	})
	if status != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d %s", status, body)
	}
	var msgResp struct {
		InputID string `json:"input_id"`
	}
	_ = json.Unmarshal([]byte(body), &msgResp)

	// Wait for terminal run.state via SSE and verify context.updated carried non-zero tokens + window.
	var sawContextSSE bool
	for {
		item, ok := sub.Next(ctx)
		if !ok || item.Event == nil {
			t.Fatal("session SSE closed before terminal run.state")
		}
		if item.Event.Event == sse.EventContextUpdated {
			var ctxPayload sse.ContextUpdatedEventPayload
			if uErr := json.Unmarshal(item.Event.Payload, &ctxPayload); uErr == nil &&
				ctxPayload.Tokens >= 685 && ctxPayload.Window == 1000000 {
				sawContextSSE = true
			}
		}
		if item.Event.Event == sse.EventRunState && strings.Contains(string(item.Event.Payload), `"completed"`) {
			break
		}
	}
	if !sawContextSSE {
		t.Fatal("expected context.updated SSE event with tokens >= 685 and window = 1000000")
	}

	status, recBody := doAuthJSON(ctx, t, client, application.APIToken, http.MethodGet, application.BaseURL+"/v1/sessions/"+createdSess.ID+"/records", nil)
	if status != http.StatusOK {
		t.Fatalf("GET records = %d %s", status, recBody)
	}
	var recs sessionsvc.RecordsResponse
	if err := json.Unmarshal([]byte(recBody), &recs); err != nil {
		t.Fatalf("unmarshal records response: %v", err)
	}
	// Exact active-branch sequence: user message, run.started, reasoning,
	// function_call, function_call_output, assistant message, run.ended (7 records, zero duplicates).
	if len(recs.Items) != 7 {
		t.Fatalf("expected 7 active Records v4 entries (user, run.started, reasoning, function_call, function_call_output, assistant, run.ended), got %d: %s", len(recs.Items), recBody)
	}
	var types []string
	for _, it := range recs.Items {
		switch it.Kind {
		case "run.started", "run.ended":
			var ctrl struct {
				RunID  string `json:"run_id"`
				At     string `json:"at"`
				Status string `json:"status"`
			}
			if err := json.Unmarshal(it.Data, &ctrl); err != nil {
				t.Fatalf("unmarshal %s record: %v", it.Kind, err)
			}
			if ctrl.RunID == "" || ctrl.At == "" {
				t.Fatalf("%s seq=%d missing run_id or at: %s", it.Kind, it.Seq, string(it.Data))
			}
			if it.Kind == "run.ended" && ctrl.Status != "completed" {
				t.Fatalf("run.ended seq=%d status=%q, want completed", it.Seq, ctrl.Status)
			}
			types = append(types, it.Kind)
		default:
			var d struct {
				Item struct {
					Type string `json:"type"`
					Role string `json:"role"`
				} `json:"item"`
				Meta struct {
					At      string `json:"at"`
					InputID string `json:"input_id"`
				} `json:"meta"`
			}
			if err := json.Unmarshal(it.Data, &d); err != nil {
				t.Fatalf("unmarshal record item: %v", err)
			}
			if d.Meta.At == "" {
				t.Fatalf("record seq=%d missing meta.at: %s", it.Seq, string(it.Data))
			}
			if d.Item.Type == "message" && d.Item.Role == "user" && d.Meta.InputID != msgResp.InputID {
				t.Fatalf("user record meta.input_id=%q, want %q", d.Meta.InputID, msgResp.InputID)
			}
			types = append(types, d.Item.Type+":"+d.Item.Role)
		}
	}
	wantTypes := "message:user,run.started,reasoning:,function_call:,function_call_output:,message:assistant,run.ended"
	if strings.Join(types, ",") != wantTypes {
		t.Fatalf("unexpected Records v4 sequence: got %q, want %q", strings.Join(types, ","), wantTypes)
	}
}

func waitHealthz(t *testing.T, client *http.Client, baseURL string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(baseURL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
	}
	t.Fatalf("ello-server did not become ready at %s", baseURL)
}

func doAuthJSON(ctx context.Context, t *testing.T, client *http.Client, token, method, url string, body any) (int, string) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s error = %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(rawResp)
}
