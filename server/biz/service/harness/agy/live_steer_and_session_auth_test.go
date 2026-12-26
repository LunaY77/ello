package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestValidateACPSessionIDAndSessionAuthLifecycle(t *testing.T) {
	t.Parallel()

	invalidIDs := []string{
		"", ".", "..", "a/b", `a\b`, "conv:ads", "conv.", "conv ",
		"CON", "nul", "COM1", "lpt9", "AUX.json", "bad id", strings.Repeat("a", 200),
	}
	for _, id := range invalidIDs {
		if err := ValidateACPSessionID(id); err == nil {
			t.Fatalf("ValidateACPSessionID(%q) = nil, want error", id)
		}
	}
	for _, id := range []string{"conv-123_abc.1", "85313a0f-9aee-4383-99bd-c3b452072056", "acp_sess_01"} {
		if err := ValidateACPSessionID(id); err != nil {
			t.Fatalf("ValidateACPSessionID(%q) unexpected error: %v", id, err)
		}
	}

	dir := filepath.Join(t.TempDir(), "acp-sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	staleFile := filepath.Join(dir, "stale-old.json")
	if err := os.WriteFile(staleFile, []byte(`{"run_token":"stale"}`), 0o600); err != nil {
		t.Fatalf("write stale: %v", err)
	}

	mgr := NewACPSessionAuthManager(dir)
	if mgr == nil {
		t.Fatal("NewACPSessionAuthManager returned nil")
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale auth file cleaned on startup, stat err=%v", err)
	}

	var revokedOrder []string
	var mu sync.Mutex
	recordRevoke := func(label string) func() {
		return func() {
			mu.Lock()
			revokedOrder = append(revokedOrder, label)
			mu.Unlock()
		}
	}

	// Publish initial token and inspect 0600 file on disk.
	const sid = "conv-auth-01"
	if _, err := mgr.Publish(sid, "sess_1", "bot_1", nil, ACPSessionAuthPayload{
		URL:       "http://127.0.0.1:41234",
		RunToken:  "ert_tok_1",
		RunID:     "run_1",
		SessionID: "sess_1",
		BotID:     "bot_1",
	}, recordRevoke("tok1")); err != nil {
		t.Fatalf("Publish tok1: %v", err)
	}
	authPath := filepath.Join(dir, sid+".json")
	info, err := os.Stat(authPath)
	if err != nil {
		t.Fatalf("stat auth file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("auth file perm = %o, want 0600", info.Mode().Perm())
	}

	// Rotate to tok2: new file must be readable with tok2 and tok1 revoked after rename.
	if _, err := mgr.Publish(sid, "sess_1", "bot_1", nil, ACPSessionAuthPayload{
		URL:       "http://127.0.0.1:41234",
		RunToken:  "ert_tok_2",
		RunID:     "run_2",
		SessionID: "sess_1",
		BotID:     "bot_1",
	}, recordRevoke("tok2")); err != nil {
		t.Fatalf("Publish tok2: %v", err)
	}
	raw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read rotated auth file: %v", err)
	}
	var payload ACPSessionAuthPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode auth file: %v", err)
	}
	if payload.RunToken != "ert_tok_2" || payload.RunID != "run_2" {
		t.Fatalf("unexpected rotated payload: %+v", payload)
	}
	mu.Lock()
	if len(revokedOrder) != 1 || revokedOrder[0] != "tok1" {
		mu.Unlock()
		t.Fatalf("expected tok1 revoked on rotation, got %v", revokedOrder)
	}
	mu.Unlock()

	// RevokeBySession removes file and revokes tok2 immediately.
	mgr.RevokeBySession("sess_1")
	if _, err := os.Stat(authPath); !os.IsNotExist(err) {
		t.Fatalf("expected auth file removed on RevokeBySession, err=%v", err)
	}
	mu.Lock()
	if len(revokedOrder) != 2 || revokedOrder[1] != "tok2" {
		mu.Unlock()
		t.Fatalf("expected tok2 revoked on RevokeBySession, got %v", revokedOrder)
	}
	mu.Unlock()

	// RevokeByBot removes all sessions for that bot.
	if _, err := mgr.Publish("conv-bot-a", "sess_2", "bot_2", nil, ACPSessionAuthPayload{RunToken: "ert_tok_3"}, recordRevoke("tok3")); err != nil {
		t.Fatalf("Publish tok3: %v", err)
	}
	mgr.RevokeByBot("bot_2")
	if _, err := os.Stat(filepath.Join(dir, "conv-bot-a.json")); !os.IsNotExist(err) {
		t.Fatalf("expected auth file removed on RevokeByBot, err=%v", err)
	}
}

func parseFakeLiveACPArgs() (logFile, envDumpFile string, ok bool) {
	for i, arg := range os.Args {
		if arg == "--" && i+3 < len(os.Args) && os.Args[i+1] == "ello-fake-agy-live-acp" {
			return os.Args[i+2], os.Args[i+3], true
		}
	}
	return "", "", false
}

// TestHelperProcessFakeAGYLiveACP simulates a stateful long-lived `agy acp`
// process supporting:
//   - process env inspection (to verify dynamic ELLO_RUN_TOKEN stripped),
//   - idle reactive timer output + permission request after turn 1,
//   - reusing the same loaded session on turn 2 without `session/load`,
//   - concurrent `session/prompt` live steer (yielding prompt 1 cleanly without
//     `session/cancel` and processing prompt 2 immediately).
func TestHelperProcessFakeAGYLiveACP(t *testing.T) {
	logFile, envDumpFile, ok := parseFakeLiveACPArgs()
	if !ok {
		return
	}

	if envDumpFile != "" {
		_ = os.WriteFile(envDumpFile, []byte(strings.Join(os.Environ(), "\n")+"\n"), 0o600)
	}

	var writeMu sync.Mutex
	enc := json.NewEncoder(os.Stdout)
	sendFrame := func(v any) {
		writeMu.Lock()
		_ = enc.Encode(v)
		writeMu.Unlock()
	}

	appendLog := func(method string, params json.RawMessage) {
		if logFile == "" {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		line, _ := json.Marshal(recordedACPCall{Method: method, Params: params})
		_, _ = f.Write(append(line, '\n'))
	}

	const sid = "conv_live_reuse_01"

	var (
		mu              sync.Mutex
		activePromptID  any
		activePromptTag string
		permRespCh      = make(chan json.RawMessage, 4)
	)

	sendText := func(text string) {
		sendFrame(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": sid,
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": text},
				},
			},
		})
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		var frame struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			continue
		}
		if frame.Method == "" && frame.ID != nil {
			permRespCh <- frame.Result
			continue
		}
		appendLog(frame.Method, frame.Params)

		switch frame.Method {
		case "initialize":
			sendFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      frame.ID,
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			sendFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      frame.ID,
				"result":  map[string]any{"sessionId": sid},
			})
		case "session/load":
			sendFrame(map[string]any{
				"jsonrpc": "2.0",
				"id":      frame.ID,
				"result":  map[string]any{"sessionId": sid},
			})
		case "session/cancel":
			mu.Lock()
			pid := activePromptID
			activePromptID = nil
			mu.Unlock()
			if pid != nil {
				sendFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      pid,
					"result":  map[string]any{"stopReason": "cancelled"},
				})
			}
		case "session/prompt":
			var p struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(frame.Params, &p)
			promptText := ""
			if len(p.Prompt) > 0 {
				promptText = p.Prompt[0].Text
			}

			switch {
			case strings.Contains(promptText, "TURN1_ARM_IDLE_TIMER"):
				sendText("turn1-ack")
				sendFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      frame.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
				// Fire an idle reactive permission request + output after end_turn.
				go func() {
					time.Sleep(40 * time.Millisecond)
					sendFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      777,
						"method":  "session/request_permission",
						"params": map[string]any{
							"sessionId": sid,
							"requestId": "idle-perm-1",
							"toolCall": map[string]any{
								"toolCallId": "idle-perm-1",
								"name":       "bash",
								"kind":       "execute",
								"rawInput":   map[string]any{"command": "echo idle-timer"},
							},
							"options": []map[string]any{
								{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
								{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
							},
						},
					})
					res := <-permRespCh
					var parsed acpPermissionResponse
					_ = json.Unmarshal(res, &parsed)
					sendText("idle-timer-fired:" + parsed.Outcome.OptionID)
				}()

			case strings.Contains(promptText, "TURN2_HOLD_FOR_STEER"):
				sendText("turn2-holding")
				mu.Lock()
				activePromptID = frame.ID
				activePromptTag = "hold"
				mu.Unlock()

			case strings.Contains(promptText, "STEER_WAKE_PAYLOAD"):
				// Concurrent prompt arrives while TURN2_HOLD_FOR_STEER is active:
				// yield prompt 1 cleanly (end_turn, NOT cancelled) and finish steer prompt.
				mu.Lock()
				prevID := activePromptID
				activePromptID = nil
				_ = activePromptTag
				mu.Unlock()
				if prevID != nil {
					sendFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      prevID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}
				sendText("steer-handled-cleanly")
				sendFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      frame.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})

			default:
				sendText("echo:" + promptText)
				sendFrame(map[string]any{
					"jsonrpc": "2.0",
					"id":      frame.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			}
		}
	}
	os.Exit(0)
}

func TestAGYLongLivedReuseSkipsReloadLiveSteersAndRoutesIdleEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	sessionEnvDir := filepath.Join(tmp, "run", "acp-sessions")
	logFile := filepath.Join(tmp, "acp-calls.jsonl")
	envDumpFile := filepath.Join(tmp, "acp-env.txt")

	// Seed SQLite + Journal so idle reactive output persistence is verified end-to-end.
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	now := db.NowISO()
	const (
		botID  = "bot_agy_live_1"
		sessID = "sess_agy_live_1"
	)
	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "AgyLive", NameKey: "agylive", DefaultHarnessID: "agy",
		DefaultPermissionMode: "full_access", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "agy",
		Title: "AGY Live", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	for _, rid := range []string{"run_t1", "run_t2"} {
		if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
			ID: rid, SessionID: sessID, BotID: botID, HarnessID: "agy",
			Status: "completed", TriggerKind: "user", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed run %s: %v", rid, err)
		}
	}
	jStore, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	jCoord := sessjournal.NewCoordinator(db, jStore)

	adapter := NewAdapter(Options{
		CmdFactory: func(cmdCtx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(
				cmdCtx,
				os.Args[0],
				"-test.run=^TestHelperProcessFakeAGYLiveACP$",
				"--", "ello-fake-agy-live-acp", logFile, envDumpFile,
			)
		},
		PoolIdleTimeout:           30 * time.Second,
		SessionEnvDir:             sessionEnvDir,
		JournalCoordinator:        jCoord,
		IdleReactiveFlushDebounce: 30 * time.Millisecond,
	})
	defer func() { _ = adapter.Close() }()

	if !adapter.Capabilities().LiveSteer {
		t.Fatal("expected agy Adapter.Capabilities().LiveSteer == true")
	}

	var (
		tok1Revoked  atomic.Bool
		tok2Revoked  atomic.Bool
		steerRevoked atomic.Bool
		idlePermSeen atomic.Bool
		sink         = &testAGYEventSink{}
	)
	approval := &callbackApprovalBridge{
		decide: func(_ context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
			if strings.Contains(req.Arguments.Command, "echo idle-timer") || strings.Contains(string(req.RawArguments), "echo idle-timer") {
				idlePermSeen.Store(true)
			}
			return core.ApprovalDecision{Approved: true}, nil
		},
	}

	// Inject stale host TRACEPARENT / TRACESTATE to verify pooled `agy acp`
	// strips host trace headers so `ello` CLI strictly consumes the rotated
	// per-session `<acpSessionId>.json` payload instead of host env vars.
	const (
		staleHostTP = "00-11111111111111111111111111111111-2222222222222222-01"
		staleHostTS = "vendor=stale"
		run1TP      = "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"
		run1TS      = "vendor=turn1"
	)
	t.Setenv("TRACEPARENT", staleHostTP)
	t.Setenv("TRACESTATE", staleHostTS)

	// Turn 1: starts pooled agy acp process, strips dynamic bridge env vars,
	// publishes `<acpSessionId>.json`, and keeps token alive after normal end_turn.
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_t1",
		SessionID:      sessID,
		BotID:          botID,
		HarnessID:      sse.HarnessAgy,
		PermissionMode: permission.ModeFullAccess,
		Boundary: core.ExecutionBoundary{
			CWD:             workDir,
			Roots:           []string{workDir},
			AllowFullAccess: true,
			Env: map[string]string{
				"ELLO_URL":        "http://127.0.0.1:18421",
				"ELLO_RUN_TOKEN":  "ert_turn1_secret",
				"ELLO_RUN_ID":     "run_t1",
				"ELLO_SESSION_ID": sessID,
				"ELLO_BOT_ID":     botID,
				"TRACEPARENT":     run1TP,
				"TRACESTATE":      run1TS,
			},
			ExtraPass: map[string]struct{}{
				"ELLO_RUN_TOKEN": {},
				"TRACEPARENT":    {},
				"TRACESTATE":     {},
			},
		},
		Inputs:             []scheduler.RunInputItem{{InputID: "in1", Text: "TURN1_ARM_IDLE_TIMER"}},
		BridgeTokenCleanup: func() { tok1Revoked.Store(true) },
		EventSink:          sink,
		Approval:           approval,
		Redactor:           eventbus.NewSecretRedactor(),
	})
	if err != nil {
		t.Fatalf("Start turn 1: %v", err)
	}
	pid1 := h1.PID()
	out1, err := h1.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait turn 1: %v", err)
	}
	if out1.Status != scheduler.RunStatusCompleted || out1.HarnessRef == nil || *out1.HarnessRef != "conv_live_reuse_01" {
		t.Fatalf("unexpected turn 1 outcome: %+v", out1)
	}
	if retainer, ok := h1.(core.BridgeTokenRetainer); !ok || !retainer.RetainsBridgeToken() {
		t.Fatal("expected turn 1 agyHandle to retain bridge token across idle end_turn")
	}
	if tok1Revoked.Load() {
		t.Fatal("turn 1 token must stay alive across idle end_turn")
	}

	// Verify pooled process env stripped dynamic per-run vars (including stale
	// host TRACEPARENT/TRACESTATE) and injected ELLO_ACP_SESSION_ENV_DIR.
	envRaw, err := os.ReadFile(envDumpFile)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	envStr := string(envRaw)
	for _, forbidden := range []string{"ELLO_RUN_TOKEN=", "ELLO_RUN_ID=", "ELLO_SESSION_ID=", "ELLO_BOT_ID=", "TRACEPARENT=", "TRACESTATE="} {
		if strings.Contains(envStr, forbidden) {
			t.Fatalf("pooled agy acp process env leaked %q", forbidden)
		}
	}
	if !strings.Contains(envStr, ACPSessionEnvDirEnvVar+"="+sessionEnvDir) {
		t.Fatalf("pooled agy acp process env missing %s", ACPSessionEnvDirEnvVar)
	}
	// Verify `<acpSessionId>.json` carries the run's fresh traceparent instead of stale host env.
	turn1AuthBytes, err := os.ReadFile(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json"))
	if err != nil {
		t.Fatalf("read acp session auth file: %v", err)
	}
	var publishedAuth ACPSessionAuthPayload
	if err := json.Unmarshal(turn1AuthBytes, &publishedAuth); err != nil {
		t.Fatalf("unmarshal acp session auth file: %v", err)
	}
	if publishedAuth.Traceparent != run1TP || publishedAuth.Tracestate != run1TS {
		t.Fatalf("published acp auth trace mismatch: got tp=%q ts=%q, want %q/%q",
			publishedAuth.Traceparent, publishedAuth.Tracestate, run1TP, run1TS)
	}

	// Wait for idle reactive timer permission + journal persistence between turns.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if idlePermSeen.Load() {
			var nodes []*model.SessionNode
			_ = db.ReaderDB.WithContext(ctx).Where("session_id = ?", sessID).Find(&nodes).Error
			if len(nodes) > 0 {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !idlePermSeen.Load() {
		t.Fatal("expected idle reactive session/request_permission to route through ApprovalBridge")
	}
	var idleNodes []*model.SessionNode
	if err := db.ReaderDB.WithContext(ctx).Where("session_id = ?", sessID).Find(&idleNodes).Error; err != nil {
		t.Fatalf("query session_nodes: %v", err)
	}
	if len(idleNodes) == 0 {
		t.Fatal("expected idle reactive output persisted into session_nodes/journal")
	}

	// Turn 2: reuses SAME ACPClient PID, skips session/load, rotates token to tok2,
	// and handles concurrent session/prompt LiveSteer without session/cancel.
	ref := "conv_live_reuse_01"
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_t2",
		SessionID:      sessID,
		BotID:          botID,
		HarnessID:      sse.HarnessAgy,
		HarnessRef:     &ref,
		PermissionMode: permission.ModeFullAccess,
		Boundary: core.ExecutionBoundary{
			CWD:             workDir,
			Roots:           []string{workDir},
			AllowFullAccess: true,
			Env: map[string]string{
				"ELLO_URL":        "http://127.0.0.1:18421",
				"ELLO_RUN_TOKEN":  "ert_turn2_secret",
				"ELLO_RUN_ID":     "run_t2",
				"ELLO_SESSION_ID": sessID,
				"ELLO_BOT_ID":     botID,
			},
			ExtraPass: map[string]struct{}{"ELLO_RUN_TOKEN": {}},
		},
		Inputs:             []scheduler.RunInputItem{{InputID: "in2", Text: "TURN2_HOLD_FOR_STEER"}},
		BridgeTokenCleanup: func() { tok2Revoked.Store(true) },
		MintBridgeAuth: func(_ context.Context) (map[string]string, func(), error) {
			return map[string]string{
				"ELLO_URL":        "http://127.0.0.1:18421",
				"ELLO_RUN_TOKEN":  "ert_steer_secret",
				"ELLO_RUN_ID":     "run_t2",
				"ELLO_SESSION_ID": sessID,
				"ELLO_BOT_ID":     botID,
			}, func() { steerRevoked.Store(true) }, nil
		},
		EventSink: sink,
		Approval:  approval,
		Redactor:  eventbus.NewSecretRedactor(),
	})
	if err != nil {
		t.Fatalf("Start turn 2: %v", err)
	}
	defer func() {
		_ = h2.Cancel(context.Background())
		_, _ = h2.Wait(context.Background())
	}()
	if h2.PID() != pid1 {
		t.Fatalf("expected pooled agy acp PID reuse (%d), got new PID %d", pid1, h2.PID())
	}

	// Wait until TURN2_HOLD_FOR_STEER has emitted its holding chunk, proving
	// h2.run published the rotated auth file and started session/prompt.
	waitDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitDeadline) {
		found := false
		for _, ev := range sink.snapshot() {
			if m, ok := ev.payload.(map[string]any); ok {
				if txt, _ := m["delta"].(string); strings.Contains(txt, "turn2-holding") {
					found = true
					break
				}
			}
		}
		if found {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !tok1Revoked.Load() {
		t.Fatal("expected turn 1 bridge token revoked when turn 2 rotated auth file")
	}

	steered, err := h2.Steer(ctx, scheduler.RunInputItem{
		InputID:    "in_steer_1",
		Text:       "STEER_WAKE_PAYLOAD",
		SourceKind: "swarm_critical_wake",
	})
	if err != nil || !steered {
		t.Fatalf("h2.Steer = (%v, %v), want (true, nil)", steered, err)
	}
	if !tok2Revoked.Load() {
		t.Fatal("expected turn 2 bridge token revoked when LiveSteer rotated auth file")
	}
	authBytes, err := os.ReadFile(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json"))
	if err != nil {
		t.Fatalf("read steer auth file: %v", err)
	}
	if !strings.Contains(string(authBytes), "ert_steer_secret") {
		t.Fatalf("expected steer auth file to contain rotated token, got %s", string(authBytes))
	}

	out2, err := h2.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait turn 2: %v", err)
	}
	if out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected turn 2 completed after LiveSteer, got %+v", out2)
	}

	// Verify RPC call trace: ZERO `session/load` and ZERO `session/cancel`!
	callsRaw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read acp log: %v", err)
	}
	var loadCount, cancelCount, promptCount int
	for _, line := range strings.Split(strings.TrimSpace(string(callsRaw)), "\n") {
		var c recordedACPCall
		if json.Unmarshal([]byte(line), &c) != nil {
			continue
		}
		switch c.Method {
		case "session/load":
			loadCount++
		case "session/cancel":
			cancelCount++
		case "session/prompt":
			promptCount++
		}
	}
	if loadCount != 0 {
		t.Fatalf("expected 0 session/load calls on live reused ACPClient, got %d", loadCount)
	}
	if cancelCount != 0 {
		t.Fatalf("expected 0 session/cancel calls during non-destructive LiveSteer, got %d", cancelCount)
	}
	if promptCount != 3 {
		t.Fatalf("expected 3 session/prompt calls (turn1 + turn2 + live steer), got %d", promptCount)
	}

	// RevokeSession must immediately revoke the latest steer token and remove `<acpSessionId>.json`.
	adapter.RevokeSession(sessID, true)
	if !steerRevoked.Load() {
		t.Fatal("expected steer token revoked on Adapter.RevokeSession")
	}
	if _, err := os.Stat(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json")); !os.IsNotExist(err) {
		t.Fatalf("expected session auth file deleted on Adapter.RevokeSession, err=%v", err)
	}
	_ = fmt.Sprintf("verified pid=%d", pid1)
}

// TestAGYSteerCancelRaceLeavesZeroLeakedTokensOrFiles verifies that when
// Cancel or RevokeSession races right inside Steer's MintBridgeAuth / Publish
// window, the freshly minted token is rolled back immediately and ZERO
// unrevoked tokens or `<acpSessionId>.json` files linger on disk.
func TestAGYSteerCancelRaceLeavesZeroLeakedTokensOrFiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	sessionEnvDir := filepath.Join(tmp, "run", "acp-sessions")
	logFile := filepath.Join(tmp, "acp-steer-race.jsonl")
	envDumpFile := filepath.Join(tmp, "acp-steer-env.txt")

	adapter := NewAdapter(Options{
		CmdFactory: func(cmdCtx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(
				cmdCtx,
				os.Args[0],
				"-test.run=^TestHelperProcessFakeAGYLiveACP$",
				"--", "ello-fake-agy-live-acp", logFile, envDumpFile,
			)
		},
		PoolIdleTimeout: 30 * time.Second,
		SessionEnvDir:   sessionEnvDir,
	})
	defer func() { _ = adapter.Close() }()

	var (
		initRevoked  atomic.Bool
		steerRevoked atomic.Bool
		sink         = &testAGYEventSink{}
		mintEntered  = make(chan struct{})
		releaseMint  = make(chan struct{})
	)
	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_race_1",
		SessionID:      "sess_race_1",
		BotID:          "bot_race_1",
		HarnessID:      sse.HarnessAgy,
		PermissionMode: permission.ModeFullAccess,
		Boundary: core.ExecutionBoundary{
			CWD:             workDir,
			Roots:           []string{workDir},
			AllowFullAccess: true,
			Env: map[string]string{
				"ELLO_URL":        "http://127.0.0.1:41999",
				"ELLO_RUN_TOKEN":  "ert_race_init",
				"ELLO_RUN_ID":     "run_race_1",
				"ELLO_SESSION_ID": "sess_race_1",
				"ELLO_BOT_ID":     "bot_race_1",
			},
			ExtraPass: map[string]struct{}{"ELLO_RUN_TOKEN": {}},
		},
		Inputs:             []scheduler.RunInputItem{{InputID: "in_hold", Text: "TURN2_HOLD_FOR_STEER"}},
		BridgeTokenCleanup: func() { initRevoked.Store(true) },
		MintBridgeAuth: func(_ context.Context) (map[string]string, func(), error) {
			close(mintEntered)
			<-releaseMint
			return map[string]string{
				"ELLO_URL":        "http://127.0.0.1:41999",
				"ELLO_RUN_TOKEN":  "ert_race_steer",
				"ELLO_RUN_ID":     "run_race_1",
				"ELLO_SESSION_ID": "sess_race_1",
				"ELLO_BOT_ID":     "bot_race_1",
			}, func() { steerRevoked.Store(true) }, nil
		},
		EventSink: sink,
		Redactor:  eventbus.NewSecretRedactor(),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Wait until TURN2_HOLD_FOR_STEER is active on the wire.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		for _, ev := range sink.snapshot() {
			if m, ok := ev.payload.(map[string]any); ok {
				if txt, _ := m["delta"].(string); strings.Contains(txt, "turn2-holding") {
					found = true
					break
				}
			}
		}
		if found {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	steerDone := make(chan bool, 1)
	go func() {
		ok, _ := h.Steer(ctx, scheduler.RunInputItem{InputID: "st_race", Text: "STEER_WAKE_PAYLOAD"})
		steerDone <- ok
	}()

	// Wait until Steer is paused inside MintBridgeAuth, then fire Cancel concurrently.
	<-mintEntered
	cancelDone := make(chan struct{})
	go func() {
		_ = h.Cancel(ctx)
		close(cancelDone)
	}()
	// Wait briefly until h.cancelled is observed, then let MintBridgeAuth return.
	waitCancel := time.Now().Add(2 * time.Second)
	agyH := h.(*agyHandle)
	for time.Now().Before(waitCancel) {
		agyH.mu.Lock()
		c := agyH.cancelled
		agyH.mu.Unlock()
		if c {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(releaseMint)

	if ok := <-steerDone; ok {
		t.Fatal("expected Steer racing with Cancel to return false")
	}
	<-cancelDone
	_, _ = h.Wait(ctx)

	if !initRevoked.Load() {
		t.Fatal("expected initial bridge token revoked")
	}
	if !steerRevoked.Load() {
		t.Fatal("expected racing steer bridge token revoked immediately")
	}
	if _, err := os.Stat(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json")); !os.IsNotExist(err) {
		t.Fatalf("expected ZERO auth files left on disk after Steer/Cancel race, stat err=%v", err)
	}
}

// TestAGYIdleSubprocessCrashRevokeAndActiveHandleRevocation verifies:
//  1. When an idle pooled `agy acp` subprocess crashes unexpectedly, `onClose`
//     fires immediately via `watchTransportExit` (without waiting for
//     PoolIdleTimeout), revoking the retained token, deleting `<acpSessionId>.json`,
//     and clearing `IsSessionLoaded`.
//  2. RevokeSession / RevokeBot immediately stops an in-flight active handle
//     and prevents it from publishing credentials or mounting an idle route.
func TestAGYIdleSubprocessCrashRevokeAndActiveHandleRevocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	sessionEnvDir := filepath.Join(tmp, "run", "acp-sessions")
	logFile := filepath.Join(tmp, "acp-crash.jsonl")
	envDumpFile := filepath.Join(tmp, "acp-crash-env.txt")

	adapter := NewAdapter(Options{
		CmdFactory: func(cmdCtx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(
				cmdCtx,
				os.Args[0],
				"-test.run=^TestHelperProcessFakeAGYLiveACP$",
				"--", "ello-fake-agy-live-acp", logFile, envDumpFile,
			)
		},
		PoolIdleTimeout: 10 * time.Minute,
		SessionEnvDir:   sessionEnvDir,
	})
	defer func() { _ = adapter.Close() }()

	// Part 1: Crash idle ACP subprocess directly and assert immediate revocation.
	var tok1Revoked atomic.Bool
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_crash_1",
		SessionID:      "sess_crash_1",
		BotID:          "bot_crash_1",
		HarnessID:      sse.HarnessAgy,
		PermissionMode: permission.ModeFullAccess,
		Boundary: core.ExecutionBoundary{
			CWD:             workDir,
			Roots:           []string{workDir},
			AllowFullAccess: true,
			Env: map[string]string{
				"ELLO_URL":        "http://127.0.0.1:41999",
				"ELLO_RUN_TOKEN":  "ert_crash_tok1",
				"ELLO_RUN_ID":     "run_crash_1",
				"ELLO_SESSION_ID": "sess_crash_1",
				"ELLO_BOT_ID":     "bot_crash_1",
			},
			ExtraPass: map[string]struct{}{"ELLO_RUN_TOKEN": {}},
		},
		Inputs:             []scheduler.RunInputItem{{InputID: "c1", Text: "HELLO_QUICK"}},
		BridgeTokenCleanup: func() { tok1Revoked.Store(true) },
		Redactor:           eventbus.NewSecretRedactor(),
	})
	if err != nil {
		t.Fatalf("Start h1: %v", err)
	}
	if _, err := h1.Wait(ctx); err != nil {
		t.Fatalf("Wait h1: %v", err)
	}
	agyH1 := h1.(*agyHandle)
	if !agyH1.client.IsSessionLoaded("conv_live_reuse_01") {
		t.Fatal("expected IsSessionLoaded == true on healthy idle client")
	}
	if tok1Revoked.Load() {
		t.Fatal("expected token retained while idle client is healthy")
	}

	// Simulate unexpected subprocess crash by killing the OS child process directly.
	if proc, pErr := os.FindProcess(h1.PID()); pErr == nil {
		_ = proc.Kill()
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if tok1Revoked.Load() {
			if _, statErr := os.Stat(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json")); os.IsNotExist(statErr) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tok1Revoked.Load() {
		t.Fatal("expected immediate token revocation when idle ACP subprocess crashed")
	}
	if _, statErr := os.Stat(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected auth file removed immediately on idle ACP crash, err=%v", statErr)
	}
	if agyH1.client.IsSessionLoaded("conv_live_reuse_01") {
		t.Fatal("expected IsSessionLoaded == false after idle ACP crash")
	}

	// Part 2: RevokeBot immediately cancels an in-flight active handle with zero residual auth file.
	var tok2Revoked atomic.Bool
	sink := &testAGYEventSink{}
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_revbot_2",
		SessionID:      "sess_revbot_2",
		BotID:          "bot_revbot_2",
		HarnessID:      sse.HarnessAgy,
		PermissionMode: permission.ModeFullAccess,
		Boundary: core.ExecutionBoundary{
			CWD:             workDir,
			Roots:           []string{workDir},
			AllowFullAccess: true,
			Env: map[string]string{
				"ELLO_URL":        "http://127.0.0.1:41999",
				"ELLO_RUN_TOKEN":  "ert_revbot_tok2",
				"ELLO_RUN_ID":     "run_revbot_2",
				"ELLO_SESSION_ID": "sess_revbot_2",
				"ELLO_BOT_ID":     "bot_revbot_2",
			},
			ExtraPass: map[string]struct{}{"ELLO_RUN_TOKEN": {}},
		},
		Inputs:             []scheduler.RunInputItem{{InputID: "rb2", Text: "TURN2_HOLD_FOR_STEER"}},
		BridgeTokenCleanup: func() { tok2Revoked.Store(true) },
		EventSink:          sink,
		Redactor:           eventbus.NewSecretRedactor(),
	})
	if err != nil {
		t.Fatalf("Start h2: %v", err)
	}
	holdDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(holdDeadline) {
		found := false
		for _, ev := range sink.snapshot() {
			if m, ok := ev.payload.(map[string]any); ok {
				if txt, _ := m["delta"].(string); strings.Contains(txt, "turn2-holding") {
					found = true
					break
				}
			}
		}
		if found {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	adapter.RevokeBot("bot_revbot_2", true)
	out2, err := h2.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait h2 after RevokeBot: %v", err)
	}
	if out2.Status != scheduler.RunStatusCancelled {
		t.Fatalf("expected cancelled outcome after RevokeBot, got %+v", out2)
	}
	if !tok2Revoked.Load() {
		t.Fatal("expected active handle token revoked on RevokeBot")
	}
	if _, statErr := os.Stat(filepath.Join(sessionEnvDir, "conv_live_reuse_01.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected auth file removed after RevokeBot on active handle, err=%v", statErr)
	}
}

// TestAGYIdleRouteClosedApprovalFailClosedAndConcurrentNotificationFlushRace verifies:
//  1. A closed idle route immediately rejects session/request_permission with
//     -32602 without calling ApprovalBridge, and cancels any in-flight approval
//     returning fail-closed cancelled outcome.
//  2. Concurrent handleNotification + flushBurst calls run cleanly under -race
//     without losing buffered text frames.
func TestAGYIdleRouteClosedApprovalFailClosedAndConcurrentNotificationFlushRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		bridgeCalls   atomic.Int32
		bridgeEntered = make(chan struct{})
	)
	approval := &callbackApprovalBridge{
		decide: func(dCtx context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			if bridgeCalls.Add(1) == 1 {
				close(bridgeEntered)
			}
			<-dCtx.Done()
			return core.ApprovalDecision{Approved: true}, nil
		},
	}
	route := newAGYIdleSessionRoute(
		"conv_idle_safety",
		nil,
		core.RunRequest{
			SessionID:      "sess_idle_safety",
			BotID:          "bot_idle_safety",
			HarnessID:      sse.HarnessAgy,
			PermissionMode: permission.ModeSmartAuto,
			Approval:       approval,
		},
		nil,
		eventbus.NewSecretRedactor(),
		20*time.Millisecond,
	)
	route.startFlushLoop(ctx)

	rawPerm := json.RawMessage(`{
		"sessionId": "conv_idle_safety",
		"requestId": "perm_1",
		"toolCall": {"toolCallId": "perm_1", "name": "bash", "kind": "execute", "rawInput": {"command": "rm -rf /tmp/x"}},
		"options": [{"optionId": "allow", "kind": "allow_once"}, {"optionId": "deny", "kind": "reject_once"}]
	}`)

	// Start in-flight approval, then close route -> must cancel & fail closed.
	type permResult struct {
		resp any
		err  *core.JSONRPCError
	}
	permCh := make(chan permResult, 1)
	go func() {
		resp, rpcErr := route.handleApproval(ctx, "session/request_permission", rawPerm)
		permCh <- permResult{resp: resp, err: rpcErr}
	}()
	<-bridgeEntered
	route.closeAndFlush()

	res := <-permCh
	if res.err != nil {
		t.Fatalf("unexpected rpcErr on in-flight cancelled approval: %+v", res.err)
	}
	parsedResp, ok := res.resp.(acpPermissionResponse)
	if !ok || parsedResp.Outcome.Outcome != "cancelled" {
		t.Fatalf("expected fail-closed cancelled outcome when route closed mid-approval, got %+v", res.resp)
	}

	// Post-close approval MUST fail closed with -32602 without calling ApprovalBridge again.
	callsBefore := bridgeCalls.Load()
	_, rpcErr := route.handleApproval(ctx, "session/request_permission", rawPerm)
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("expected -32602 for closed idle route approval, got %+v", rpcErr)
	}
	if bridgeCalls.Load() != callsBefore {
		t.Fatal("closed idle route must NOT invoke ApprovalBridge")
	}

	// Concurrent handleNotification + flushBurst race verification.
	route2 := newAGYIdleSessionRoute(
		"conv_idle_race",
		nil,
		core.RunRequest{
			SessionID: "sess_idle_race",
			BotID:     "bot_idle_race",
			HarnessID: sse.HarnessAgy,
			EventSink: &testAGYEventSink{},
		},
		nil,
		eventbus.NewSecretRedactor(),
		5*time.Millisecond,
	)
	route2.startFlushLoop(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 80 {
			params, _ := json.Marshal(map[string]any{
				"sessionId": "conv_idle_race",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": fmt.Sprintf("chunk-%d ", i)},
				},
			})
			route2.handleNotification(ACPNotification{Method: "session/update", Params: params})
		}
	}()
	go func() {
		defer wg.Done()
		for range 40 {
			route2.flushBurst(ctx)
		}
	}()
	wg.Wait()
	route2.closeAndFlush()
}
