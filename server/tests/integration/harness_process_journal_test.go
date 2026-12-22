package integration_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

const integrationHarnessHelperEnv = "ELLO_INTEGRATION_HARNESS_HELPER"

func integrationHelperCmdFactory(mode string) core.CommandFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestIntegrationHarnessHelperProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = []string{integrationHarnessHelperEnv + "=" + mode}
		return cmd
	}
}

// TestIntegrationHarnessHelperProcess acts as a deterministic local subprocess
// simulating Claude, Codex, and AGY streaming tool/thinking/commentary runs
// without network calls or paid API access.
func TestIntegrationHarnessHelperProcess(t *testing.T) {
	mode := os.Getenv(integrationHarnessHelperEnv)
	if mode == "" {
		return
	}
	writeLine := func(v any) {
		b, _ := core.MarshalCanonicalJSON(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)

	switch mode {
	case "claude-process":
		if !sc.Scan() {
			os.Exit(0)
		}
		writeLine(map[string]any{"type": "stream_event", "session_id": "claude_int_1", "event": map[string]any{"delta": map[string]any{"type": "thinking_delta", "thinking": "claude-think-0"}}})
		writeLine(map[string]any{"type": "stream_event", "event": map[string]any{"delta": map[string]any{"type": "text_delta", "text": "claude-commentary-0"}}})
		writeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "cl_tc_1", "name": "Write", "input": map[string]any{"path": "a.txt"}}}}})
		writeLine(map[string]any{"type": "tool_result", "tool_use_id": "cl_tc_1", "name": "Write", "content": "written ok", "is_error": false})
		writeLine(map[string]any{"type": "stream_event", "event": map[string]any{"delta": map[string]any{"type": "thinking_delta", "thinking": "claude-think-1"}}})
		writeLine(map[string]any{"type": "stream_event", "event": map[string]any{"delta": map[string]any{"type": "text_delta", "text": "claude-final-answer"}}})
		writeLine(map[string]any{"type": "result", "session_id": "claude_int_1", "is_error": false, "result": "claude-final-answer", "usage": map[string]any{"input_tokens": 50, "output_tokens": 20}})

	case "codex-process":
		for sc.Scan() {
			var req map[string]any
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				continue
			}
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"serverInfo": map[string]any{"name": "codex-int"}}})
			case "thread/start":
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "thr_int_1"}})
			case "turn/start":
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": "turn_int_1"}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"delta": "codex-think-0"}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"delta": "codex-commentary-0"}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"id": "cx_tc_1", "type": "fileChange"}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"id": "cx_tc_1", "type": "fileChange", "status": "completed", "aggregatedOutput": "patched"}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"delta": "codex-think-1"}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"delta": "codex-final-answer"}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"status": "completed"}}})
			}
		}

	case "agy-process":
		for sc.Scan() {
			var req map[string]any
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				continue
			}
			method, _ := req["method"].(string)
			id := req["id"]
			params, _ := req["params"].(map[string]any)
			switch method {
			case "initialize":
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "acp_int_1"}})
			case "session/load":
				sid, _ := params["sessionId"].(string)
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "REPLAYED_OLD_TURN"}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": sid}})
			case "session/prompt":
				sid, _ := params["sessionId"].(string)
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"text": "agy-think-0"}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "agy-commentary-0"}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "agy_tc_1", "title": "Edit main.go", "kind": "edit", "rawInput": map[string]any{"path": "main.go"}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "agy_tc_1", "status": "completed", "rawOutput": map[string]any{"ok": true}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"text": "agy-think-1"}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "agy-final-answer"}}}})
				writeLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn", "usage": map[string]any{"inputTokens": 70, "outputTokens": 25}}})
			}
		}
	}
	os.Exit(0)
}

type decodedRecordView struct {
	Seq            int64
	Kind           string
	Role           string
	HasFileChanges bool
	ItemType       string
	Text           string
	CallID         string
}

func fetchSessionRecordsByBranch(
	ctx context.Context,
	t *testing.T,
	client *http.Client,
	baseURL, token, sessionID, branch string,
) []decodedRecordView {
	t.Helper()
	queryStr := "?limit=100"
	if branch != "" {
		queryStr = "?branch=" + branch + "&limit=100"
	}
	status, body := doAuthJSON(ctx, t, client, token, http.MethodGet, baseURL+"/v1/sessions/"+sessionID+"/records"+queryStr, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records = %d %s", sessionID, status, body)
	}
	var resp struct {
		Items []struct {
			Seq            int64           `json:"seq"`
			Kind           string          `json:"kind"`
			Role           *string         `json:"role"`
			HasFileChanges bool            `json:"has_file_changes"`
			Data           json.RawMessage `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("unmarshal records response: %v (%s)", err, body)
	}
	out := make([]decodedRecordView, 0, len(resp.Items))
	for _, it := range resp.Items {
		v := decodedRecordView{
			Seq:            it.Seq,
			Kind:           it.Kind,
			HasFileChanges: it.HasFileChanges,
		}
		if it.Role != nil {
			v.Role = *it.Role
		}
		var env struct {
			Item struct {
				Type    string `json:"type"`
				Role    string `json:"role"`
				CallID  string `json:"call_id"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				Summary []struct {
					Text string `json:"text"`
				} `json:"summary"`
			} `json:"item"`
		}
		if err := json.Unmarshal(it.Data, &env); err == nil {
			v.ItemType = env.Item.Type
			v.CallID = env.Item.CallID
			switch env.Item.Type {
			case "reasoning":
				if len(env.Item.Summary) > 0 {
					v.Text = env.Item.Summary[0].Text
				}
			case "message":
				if len(env.Item.Content) > 0 {
					v.Text = env.Item.Content[0].Text
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func fetchSessionRecords(
	ctx context.Context,
	t *testing.T,
	client *http.Client,
	baseURL, token, sessionID string,
) []decodedRecordView {
	return fetchSessionRecordsByBranch(ctx, t, client, baseURL, token, sessionID, "")
}

func waitForRunComplete(
	ctx context.Context,
	t *testing.T,
	client *http.Client,
	baseURL, token, sessionID string,
) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var lastBody string
	for time.Now().Before(deadline) {
		status, body := doAuthJSON(ctx, t, client, token, http.MethodGet, baseURL+"/v1/sessions/"+sessionID+"/records?branch=all&limit=100", nil)
		lastBody = body
		if status == http.StatusOK && strings.Contains(body, `"kind":"run.ended"`) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for run.ended in session %s (last=%s)", sessionID, lastBody)
}

func TestExternalHarnessesProcessJournalPersistsAcrossRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	dbPath := filepath.Join(tmp, "process-journal.db")

	startApp := func() (*app.App, func()) {
		cfg := app.DefaultConfig()
		cfg.Server.Addr = "127.0.0.1:0"
		cfg.Database.Path = dbPath
		rt, err := app.New(ctx, app.Options{
			Version:      "0.2.0-test",
			Config:       cfg,
			DataDir:      tmp,
			InternalAddr: "127.0.0.1:0",
			RefusePublic: true,
		})
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		jCoord := rt.Sessions.Journal()
		rt.Harnesses.Register(claude.NewAdapter(claude.Options{
			Binary:             "claude",
			CmdFactory:         integrationHelperCmdFactory("claude-process"),
			JournalCoordinator: jCoord,
			Redactor:           rt.Redactor.Redactor(),
			ConfigDir:          tmp,
			LookupEnv:          func(string) string { return "" },
		}))
		rt.Harnesses.Register(codex.NewAdapter(codex.Options{
			Binary:             "codex",
			CmdFactory:         integrationHelperCmdFactory("codex-process"),
			JournalCoordinator: jCoord,
			Redactor:           rt.Redactor.Redactor(),
			ConfigDir:          tmp,
			LookupEnv:          func(string) string { return "" },
		}))
		rt.Harnesses.Register(agy.NewAdapter(agy.Options{
			Binary:             "agy",
			CmdFactory:         integrationHelperCmdFactory("agy-process"),
			DisableLiveProbe:   true,
			JournalCoordinator: jCoord,
			Redactor:           rt.Redactor.Redactor(),
		}))

		serveCtx, stopServe := context.WithCancel(ctx)
		serveDone := make(chan error, 1)
		go func() { serveDone <- rt.Serve(serveCtx) }()
		waitHealthz(t, &http.Client{Timeout: 5 * time.Second}, rt.BaseURL)
		return rt, func() {
			stopServe()
			if sErr := <-serveDone; sErr != nil {
				t.Errorf("rt.Serve exited with error: %v", sErr)
			}
			_ = rt.Shutdown(context.WithoutCancel(ctx))
		}
	}

	rt1, stop1 := startApp()
	client := &http.Client{Timeout: 5 * time.Second}

	harnesses := []struct {
		id          string
		finalAnswer string
	}{
		{id: "claude", finalAnswer: "claude-final-answer"},
		{id: "codex", finalAnswer: "codex-final-answer"},
		{id: "agy", finalAnswer: "agy-final-answer"},
	}

	sessionIDs := make(map[string]string, len(harnesses))
	for _, hSpec := range harnesses {
		st, body := doAuthJSON(ctx, t, client, rt1.APIToken, http.MethodPost, rt1.BaseURL+"/v1/bots", map[string]any{
			"name":               "bot-" + hSpec.id,
			"default_harness_id": hSpec.id,
		})
		if st != http.StatusCreated {
			t.Fatalf("create bot %s: %d %s", hSpec.id, st, body)
		}
		var botResp struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &botResp)

		st, body = doAuthJSON(ctx, t, client, rt1.APIToken, http.MethodPost, rt1.BaseURL+"/v1/sessions", map[string]any{
			"bot_id":       botResp.ID,
			"session_kind": "project",
			"harness_id":   hSpec.id,
			"title":        "Process Timeline " + hSpec.id,
		})
		if st != http.StatusCreated {
			t.Fatalf("create session %s: %d %s", hSpec.id, st, body)
		}
		var sessResp struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &sessResp)
		sessionIDs[hSpec.id] = sessResp.ID

		st, body = doAuthJSON(ctx, t, client, rt1.APIToken, http.MethodPost, rt1.BaseURL+"/v1/sessions/"+sessResp.ID+"/messages", map[string]any{
			"segments": []map[string]any{{"type": "text", "text": "Edit file and summarize"}},
		})
		if st != http.StatusAccepted && st != http.StatusOK && st != http.StatusCreated {
			t.Fatalf("send message %s: %d %s", hSpec.id, st, body)
		}
		waitForRunComplete(ctx, t, client, rt1.BaseURL, rt1.APIToken, sessResp.ID)
	}

	assertTimeline := func(phaseLabel, baseURL, token string) {
		wantActive := []struct {
			kind     string
			itemType string
		}{
			{kind: "item", itemType: "message"},              // [0] user turn
			{kind: "run.started"},                            // [1] run.started on active branch
			{kind: "item", itemType: "reasoning"},            // [2] phase 0 thinking
			{kind: "item", itemType: "message"},              // [3] phase 0 commentary
			{kind: "item", itemType: "function_call"},        // [4] tool call
			{kind: "item", itemType: "function_call_output"}, // [5] tool output (HasFileChanges=true)
			{kind: "item", itemType: "reasoning"},            // [6] phase 1 thinking
			{kind: "item", itemType: "message"},              // [7] final answer (HasFileChanges=true, ZERO duplicate)
			{kind: "run.ended"},                              // [8] run.ended on active branch
		}
		for _, hSpec := range harnesses {
			sid := sessionIDs[hSpec.id]
			// Default GET /v1/sessions/:sid/records?limit=100 (branch=active, WITHOUT branch=all)
			// MUST return run.started and run.ended interleaved in exact chronological order.
			recs := fetchSessionRecords(ctx, t, client, baseURL, token, sid)
			if len(recs) != len(wantActive) {
				t.Fatalf("[%s] harness=%s default active records count=%d, want %d; recs=%+v", phaseLabel, hSpec.id, len(recs), len(wantActive), recs)
			}
			for i, w := range wantActive {
				if recs[i].Kind != w.kind || (w.itemType != "" && recs[i].ItemType != w.itemType) {
					t.Fatalf("[%s] harness=%s active rec[%d]=%+v, want %+v", phaseLabel, hSpec.id, i, recs[i], w)
				}
			}
			if recs[0].Role != "user" {
				t.Fatalf("[%s] harness=%s rec[0].Role=%q, want user", phaseLabel, hSpec.id, recs[0].Role)
			}
			if !recs[5].HasFileChanges {
				t.Fatalf("[%s] harness=%s expected tool output HasFileChanges=true", phaseLabel, hSpec.id)
			}
			if recs[7].Text != hSpec.finalAnswer || !recs[7].HasFileChanges {
				t.Fatalf("[%s] harness=%s final record = %+v, want text=%q HasFileChanges=true", phaseLabel, hSpec.id, recs[7], hSpec.finalAnswer)
			}

			// Verify branch=all prepends seq=0 session.created before the exact same active chain.
			allRecs := fetchSessionRecordsByBranch(ctx, t, client, baseURL, token, sid, "all")
			wantAll := append([]struct {
				kind     string
				itemType string
			}{{kind: "session.created"}}, wantActive...)
			if len(allRecs) != len(wantAll) {
				t.Fatalf("[%s] harness=%s branch=all count=%d, want %d; allRecs=%+v", phaseLabel, hSpec.id, len(allRecs), len(wantAll), allRecs)
			}
			for i, w := range wantAll {
				if allRecs[i].Kind != w.kind || (w.itemType != "" && allRecs[i].ItemType != w.itemType) {
					t.Fatalf("[%s] harness=%s branch=all[%d]=%+v, want %+v", phaseLabel, hSpec.id, i, allRecs[i], w)
				}
			}
		}
	}

	// Verify before restart.
	assertTimeline("before-restart", rt1.BaseURL, rt1.APIToken)

	// Gracefully stop server #1 and start fresh server #2 against the same DataDir/DB.
	stop1()
	rt2, stop2 := startApp()
	defer stop2()

	// Verify full chronological timeline survives restart with zero duplicate assistant nodes.
	assertTimeline("after-restart", rt2.BaseURL, rt2.APIToken)
}
