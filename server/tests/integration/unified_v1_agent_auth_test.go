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

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func doUnifiedHTTPJSON(
	t *testing.T,
	method, fullURL, token string,
	body string,
	extraHeaders map[string]string,
) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = bytes.NewBufferString(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, fullURL, r)
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, fullURL, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, fullURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s %s: %v", method, fullURL, err)
	}
	return resp.StatusCode, raw
}

func TestUnifiedV1RoleAgentRunAuthMatrixAndRootCauseFixes(t *testing.T) {
	rt, tmp, cleanup := startAssembledTestServer(t)
	defer cleanup()

	ctx := context.Background()
	now := rt.DB.NowISO()

	// 1. Create two Bots via public API so SOUL.md & Home Sessions are provisioned.
	createBot := func(name string) (botID, homeSessionID string) {
		code, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/bots", rt.APIToken,
			`{"name":"`+name+`","role":"engineer","default_harness_id":"claude"}`, nil)
		if code != http.StatusCreated {
			t.Fatalf("create bot %s = %d: %s", name, code, string(raw))
		}
		var out struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode bot %s: %v", name, err)
		}
		if out.HomeSessionID == nil || *out.HomeSessionID == "" {
			t.Fatalf("bot %s missing home_session_id", name)
		}
		return out.ID, *out.HomeSessionID
	}
	botA, sessA := createBot("alpha-dev")
	botB, sessB := createBot("beta-rev")

	// Verify chat-scratch directory was pre-created immediately upon Home Session creation.
	scratchDirA := safefs.ScratchDirFor(tmp, sessA)
	if st, err := os.Stat(scratchDirA); err != nil || !st.IsDir() {
		t.Fatalf("expected chat-scratch dir %q pre-created on home session create: err=%v", scratchDirA, err)
	}

	// Verify POST /v1/sessions also pre-creates chat-scratch directory immediately.
	codeSessCreate, rawProjSess := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/sessions", rt.APIToken,
		`{"bot_id":"`+botA+`","session_kind":"project","title":"Scratch check"}`, nil)
	if codeSessCreate != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d: %s", codeSessCreate, string(rawProjSess))
	}
	var createdProjSess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rawProjSess, &createdProjSess)
	scratchDirProj := safefs.ScratchDirFor(tmp, createdProjSess.ID)
	if st, err := os.Stat(scratchDirProj); err != nil || !st.IsDir() {
		t.Fatalf("expected chat-scratch dir %q pre-created on POST /v1/sessions: err=%v", scratchDirProj, err)
	}

	// Seed a child delegation session under sessA so RoleAgentRun can query its delegations.
	childSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := rt.DB.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: childSessID, BotID: botB, SessionKind: "delegation",
		ParentSessionID: &sessA, OriginBotID: &botA,
		HarnessID: "claude", Title: "Delegated child", Revision: 1,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed child delegation session: %v", err)
	}

	// Seed a project and worktree owned by botA.
	projA := constants.MustNewPrefixedID(constants.PrefixProject)
	wtA := constants.MustNewPrefixedID(constants.PrefixWorktree)
	repoPath := filepath.Join(tmp, "repo-alpha")
	mainBranch := "main"
	if err := rt.DB.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID: projA, Name: "alpha-proj", RootPath: repoPath, HostID: "local",
		DefaultBranch: &mainBranch, DefaultBotID: &botA, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := rt.DB.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtA, ProjectID: projA, Path: repoPath, Branch: "feat/alpha",
		IsPrimary: 1, OwnerBotID: &botA, KanbanStatus: "in_progress", SleepState: "active",
		LinkedRefsJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	// Mint a real ert_ single-run token bound to (botA, sessA, projA, wtA).
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	ertToken, err := rt.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:      runID,
		SessionID:  sessA,
		BotID:      botA,
		ProjectID:  &projA,
		WorktreeID: &wtA,
	}, 10*time.Minute)
	if err != nil {
		t.Fatalf("RunTokens.Issue: %v", err)
	}
	defer rt.RunTokens.Revoke(ertToken)

	// 2. RoleAgentRun allowed endpoints on unified /v1/*.
	code, rawWho := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/whoami", ertToken, "", nil)
	if code != http.StatusOK || !strings.Contains(string(rawWho), `"role":"agent_run"`) || !strings.Contains(string(rawWho), botA) {
		t.Fatalf("GET /v1/whoami (ert_) = %d: %s", code, string(rawWho))
	}
	code, _ = doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/auth/whoami", ertToken, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/auth/whoami (ert_) = %d, want 200", code)
	}

	// Empty work items list must strictly preserve "items":[] and "has_more":false.
	code, rawItems := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/items", ertToken, "", nil)
	if code != http.StatusOK || !strings.Contains(string(rawItems), `"items":[]`) || !strings.Contains(string(rawItems), `"has_more":false`) {
		t.Fatalf("GET /v1/items (ert_) = %d: %s", code, string(rawItems))
	}

	// Own session summary preserves zero counters.
	code, rawSess := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/"+sessA, ertToken, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/own = %d: %s", code, string(rawSess))
	}
	for _, want := range []string{`"queued_count":0`, `"pending_inbox_count":0`, `"pending_ask_count":0`, `"work_item_count":0`} {
		if !strings.Contains(string(rawSess), want) {
			t.Fatalf("GET /v1/sessions/own missing %s: %s", want, string(rawSess))
		}
	}

	// Own & child delegations allowed; unrelated botB session delegations -> 403.
	if code, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/"+sessA+"/delegations", ertToken, "", nil); code != http.StatusOK || !strings.Contains(string(raw), childSessID) {
		t.Fatalf("GET /v1/sessions/own/delegations = %d: %s", code, string(raw))
	}
	if code, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/sessions/"+childSessID+"/delegations", ertToken, "", nil); code != http.StatusOK {
		t.Fatalf("GET /v1/sessions/child/delegations = %d: %s", code, string(raw))
	}

	// Memory write (content shortcut) + memory search + own SOUL read + worktrees/ps + waits + audit-logs.
	if code, raw := doUnifiedHTTPJSON(t, http.MethodPut, rt.BaseURL+"/v1/bots/"+botA+"/memory/auth-notes", ertToken, `{"content":"Unified auth check"}`, nil); code != http.StatusOK {
		t.Fatalf("PUT own memory topic = %d: %s", code, string(raw))
	}
	if code, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/memory/search", ertToken, `{"query":"Unified"}`, nil); code != http.StatusOK || !strings.Contains(string(raw), "auth-notes") {
		t.Fatalf("POST /v1/memory/search = %d: %s", code, string(raw))
	}
	if code, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/bots/"+botA+"/soul", ertToken, "", nil); code != http.StatusOK {
		t.Fatalf("GET own SOUL = %d: %s", code, string(raw))
	}
	if code, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/worktrees/ps", ertToken, "", nil); code != http.StatusOK || !strings.Contains(string(raw), wtA) {
		t.Fatalf("GET /v1/worktrees/ps = %d: %s", code, string(raw))
	}
	if code, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/waits", ertToken, "", nil); code != http.StatusOK {
		t.Fatalf("GET /v1/waits = %d: %s", code, string(raw))
	}
	if code, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/connectors/audit-logs", ertToken, "", nil); code != http.StatusOK {
		t.Fatalf("GET /v1/connectors/audit-logs = %d: %s", code, string(raw))
	}

	// 3. RoleAgentRun forbidden escalation matrix -> exact 403 FORBIDDEN.
	forbiddenChecks := []struct {
		name    string
		method  string
		path    string
		body    string
		headers map[string]string
	}{
		{"devices admin", http.MethodGet, "/v1/devices", "", nil},
		{"settings admin", http.MethodGet, "/v1/settings", "", nil},
		{"inbox admin", http.MethodGet, "/v1/inbox", "", nil},
		{"stream ticket", http.MethodPost, "/v1/auth/stream-ticket", `{"channel":"events"}`, nil},
		{"own SOUL write", http.MethodPut, "/v1/bots/" + botA + "/soul", `{"content":"hack","expected_etag":"x"}`, nil},
		{"other Bot SOUL read", http.MethodGet, "/v1/bots/" + botB + "/soul", "", nil},
		{"other Bot memory read", http.MethodGet, "/v1/bots/" + botB + "/memory", "", nil},
		{"other Session read", http.MethodGet, "/v1/sessions/" + sessB, "", nil},
		{"other Session delegations", http.MethodGet, "/v1/sessions/" + sessB + "/delegations", "", nil},
		{"other Bot audit logs", http.MethodGet, "/v1/connectors/audit-logs?bot_id=" + botB, "", nil},
		{"event automation trigger", http.MethodPost, "/v1/automations/events/test", `{}`, nil},
		{"forged X-Ello-Bot-Id", http.MethodGet, "/v1/items", "", map[string]string{"X-Ello-Bot-Id": botB}},
		{"forged X-Ello-Session-Id", http.MethodGet, "/v1/items", "", map[string]string{"X-Ello-Session-Id": sessB}},
	}
	for _, tc := range forbiddenChecks {
		got, raw := doUnifiedHTTPJSON(t, tc.method, rt.BaseURL+tc.path, ertToken, tc.body, tc.headers)
		if got != http.StatusForbidden {
			t.Errorf("RoleAgentRun %s (%s %s) = %d, want 403: %s", tc.name, tc.method, tc.path, got, string(raw))
		}
	}

	// 4. Structured kind="progress" comment via /v1/items/:id/comments.
	code, rawCreated := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/items", ertToken,
		`{"title":"Unified progress item","status":"in_progress"}`, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d: %s", code, string(rawCreated))
	}
	var createdItem struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rawCreated, &createdItem)

	code, rawProg := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/items/"+createdItem.ID+"/comments", ertToken,
		`{"kind":"progress","progress":{"percent":50,"note":"halfway done"}}`, nil)
	if code != http.StatusCreated || !strings.Contains(string(rawProg), `"kind":"progress"`) || !strings.Contains(string(rawProg), `"percent":50`) {
		t.Fatalf("POST progress comment = %d: %s", code, string(rawProg))
	}

	// 5. Worktree handover resolves target Bot pure name ("beta-rev").
	code, rawHO := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/worktrees/"+wtA+"/handover", ertToken,
		`{"target_bot_id":"beta-rev"}`, nil)
	if code != http.StatusOK || !strings.Contains(string(rawHO), botB) {
		t.Fatalf("POST worktree handover by Bot name = %d: %s", code, string(rawHO))
	}
}

func TestUnifiedV1RoleAgentRunSecurityIsolationRegressions(t *testing.T) {
	rt, tmp, cleanup := startAssembledTestServer(t)
	defer cleanup()

	ctx := context.Background()
	now := rt.DB.NowISO()

	createBot := func(name string) (botID, homeSessionID string) {
		code, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/bots", rt.APIToken,
			`{"name":"`+name+`","role":"engineer","default_harness_id":"claude"}`, nil)
		if code != http.StatusCreated {
			t.Fatalf("create bot %s = %d: %s", name, code, string(raw))
		}
		var out struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.HomeSessionID == nil || *out.HomeSessionID == "" {
			t.Fatalf("decode bot %s: %v (%s)", name, err, string(raw))
		}
		return out.ID, *out.HomeSessionID
	}

	coordBot, coordSess := createBot("iso-coord")
	workerBot, _ := createBot("iso-worker")
	outsiderBot, outsiderSess := createBot("iso-outsider")

	// Seed two projects and grant coordBot explicit access to BOTH so we verify
	// that a session bound to projA still strictly denies access to projB.
	projA := constants.MustNewPrefixedID(constants.PrefixProject)
	projB := constants.MustNewPrefixedID(constants.PrefixProject)
	mainBranch := "main"
	for _, p := range []*model.Project{
		{
			ID: projA, Name: "iso-proj-a", RootPath: filepath.Join(tmp, "iso-proj-a"),
			HostID: "local", DefaultBranch: &mainBranch, DefaultBotID: &coordBot,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: projB, Name: "iso-proj-b", RootPath: filepath.Join(tmp, "iso-proj-b"),
			HostID: "local", DefaultBranch: &mainBranch, DefaultBotID: &coordBot,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		},
	} {
		if err := rt.DB.WriterQuery.Project.WithContext(ctx).Create(p); err != nil {
			t.Fatalf("seed project %s: %v", p.ID, err)
		}
		if err := rt.DB.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
			BotID: coordBot, ProjectID: p.ID, AccessRole: "member", CreatedAt: now,
		}); err != nil {
			t.Fatalf("grant bot_project %s: %v", p.ID, err)
		}
	}

	// Seed secret memory topic in projB via operator API.
	if code, raw := doUnifiedHTTPJSON(t, http.MethodPut, rt.BaseURL+"/v1/projects/"+projB+"/memory/secret-b", rt.APIToken,
		`{"description":"Project B secret","type":"reference","body":"UniqueProjectBSecretToken991"}`, nil); code != http.StatusOK {
		t.Fatalf("seed projB memory = %d: %s", code, string(raw))
	}

	issueToken := func(scope workitem.InternalCallerScope) string {
		tok, err := rt.RunTokens.Issue(scope, 10*time.Minute)
		if err != nil {
			t.Fatalf("RunTokens.Issue: %v", err)
		}
		t.Cleanup(func() { rt.RunTokens.Revoke(tok) })
		return tok
	}

	coordToken := issueToken(workitem.InternalCallerScope{
		RunID:     constants.MustNewPrefixedID(constants.PrefixRun),
		SessionID: coordSess,
		BotID:     coordBot,
		ProjectID: &projA,
	})
	outsiderToken := issueToken(workitem.InternalCallerScope{
		RunID:     constants.MustNewPrefixedID(constants.PrefixRun),
		SessionID: outsiderSess,
		BotID:     outsiderBot,
	})

	// ---- 1. /v1/delegate/{status,followup,wait,cancel} third-party isolation ----
	code, rawStart := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/start", coordToken,
		`{"to":"iso-worker","title":"Isolated task","dispatch_run":false}`, nil)
	if code != http.StatusOK {
		t.Fatalf("POST /v1/delegate/start = %d: %s", code, string(rawStart))
	}
	var started struct {
		SwarmID string `json:"swarm_id"`
		Task    struct {
			ID                string `json:"id"`
			AssignedSessionID string `json:"assigned_session_id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(rawStart, &started); err != nil || started.Task.ID == "" || started.SwarmID == "" {
		t.Fatalf("decode delegate start: %v (%s)", err, string(rawStart))
	}

	delegateForbidden := []struct {
		name string
		path string
		body string
	}{
		{"outsider status by task_id", "/v1/delegate/status", `{"task_id":"` + started.Task.ID + `"}`},
		{"outsider status by swarm_id", "/v1/delegate/status", `{"swarm_id":"` + started.SwarmID + `"}`},
		{"outsider followup", "/v1/delegate/followup", `{"task_id":"` + started.Task.ID + `","instruction":"hijack","dispatch_run":false}`},
		{"outsider wait", "/v1/delegate/wait", `{"task_id":"` + started.Task.ID + `","timeout_seconds":1}`},
		{"outsider cancel", "/v1/delegate/cancel", `{"task_id":"` + started.Task.ID + `","reason":"hijack"}`},
	}
	for _, tc := range delegateForbidden {
		got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+tc.path, outsiderToken, tc.body, nil)
		if got != http.StatusForbidden || !strings.Contains(string(raw), "SWARM_SCOPE_FORBIDDEN") {
			t.Errorf("%s = %d (want 403 SWARM_SCOPE_FORBIDDEN): %s", tc.name, got, string(raw))
		}
	}

	// Assigned worker can read status of its own task, but cannot followup or cancel it.
	if started.Task.AssignedSessionID != "" {
		workerToken := issueToken(workitem.InternalCallerScope{
			RunID:     constants.MustNewPrefixedID(constants.PrefixRun),
			SessionID: started.Task.AssignedSessionID,
			BotID:     workerBot,
		})
		if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/status", workerToken,
			`{"task_id":"`+started.Task.ID+`"}`, nil); got != http.StatusOK {
			t.Errorf("assigned worker status = %d, want 200: %s", got, string(raw))
		}
		if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/followup", workerToken,
			`{"task_id":"`+started.Task.ID+`","instruction":"self-followup","dispatch_run":false}`, nil); got != http.StatusForbidden {
			t.Errorf("assigned worker followup = %d, want 403: %s", got, string(raw))
		}
		if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/cancel", workerToken,
			`{"task_id":"`+started.Task.ID+`","reason":"self-cancel"}`, nil); got != http.StatusForbidden {
			t.Errorf("assigned worker cancel = %d, want 403: %s", got, string(raw))
		}
	}

	// Coordinator itself can read status, followup, and cancel.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/status", coordToken,
		`{"task_id":"`+started.Task.ID+`"}`, nil); got != http.StatusOK {
		t.Errorf("coordinator status = %d, want 200: %s", got, string(raw))
	}
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/followup", coordToken,
		`{"task_id":"`+started.Task.ID+`","instruction":"legit followup","dispatch_run":false}`, nil); got != http.StatusOK {
		t.Errorf("coordinator followup = %d, want 200: %s", got, string(raw))
	}
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/delegate/cancel", coordToken,
		`{"task_id":"`+started.Task.ID+`","reason":"cleanup"}`, nil); got != http.StatusOK {
		t.Errorf("coordinator cancel = %d, want 200: %s", got, string(raw))
	}

	// ---- 2. Bound-project RoleAgentRun cross-project memory isolation ----
	projectMemForbidden := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"list projB memory", http.MethodGet, "/v1/projects/" + projB + "/memory", ""},
		{"read projB topic", http.MethodGet, "/v1/projects/" + projB + "/memory/secret-b", ""},
		{"write projB topic", http.MethodPut, "/v1/projects/" + projB + "/memory/secret-b", `{"content":"overwritten"}`},
		{"delete projB topic", http.MethodDelete, "/v1/projects/" + projB + "/memory/secret-b", ""},
		{"search projB scope=project", http.MethodPost, "/v1/memory/search", `{"query":"UniqueProjectBSecretToken991","project_id":"` + projB + `","scope":"project"}`},
		{"search projB default scope", http.MethodPost, "/v1/memory/search", `{"query":"UniqueProjectBSecretToken991","project_id":"` + projB + `"}`},
	}
	for _, tc := range projectMemForbidden {
		got, raw := doUnifiedHTTPJSON(t, tc.method, rt.BaseURL+tc.path, coordToken, tc.body, nil)
		if got != http.StatusForbidden {
			t.Errorf("bound projA caller %s = %d, want 403: %s", tc.name, got, string(raw))
		}
	}
	// Implicit project search without project_id must search only bound projA and NEVER leak projB topics.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/memory/search", coordToken,
		`{"query":"UniqueProjectBSecretToken991","scope":"project"}`, nil); got != http.StatusOK || strings.Contains(string(raw), "UniqueProjectBSecretToken991") || strings.Contains(string(raw), "secret-b") {
		t.Errorf("bound projA implicit project search leaked projB memory: status=%d body=%s", got, string(raw))
	}
	// Positive check: bound projA caller can still access projA memory.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/projects/"+projA+"/memory", coordToken, "", nil); got != http.StatusOK {
		t.Errorf("bound projA list own memory = %d, want 200: %s", got, string(raw))
	}

	// ---- 3. Mail kind="status" & GitHub watch-pr private work-item write isolation ----
	code, rawItem := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/items", coordToken,
		`{"title":"Coord private item","status":"in_progress"}`, nil)
	if code != http.StatusCreated {
		t.Fatalf("create private item = %d: %s", code, string(rawItem))
	}
	var privItem struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rawItem, &privItem)

	// Unrelated third-party mail status write -> 403 WORK_ITEM_SCOPE_FORBIDDEN.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/mail/send", outsiderToken,
		`{"to":"iso-coord","kind":"status","item_id":"`+privItem.ID+`","body":"forged status comment"}`, nil); got != http.StatusForbidden || !strings.Contains(string(raw), "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Errorf("outsider mail status write = %d (want 403 WORK_ITEM_SCOPE_FORBIDDEN): %s", got, string(raw))
	}

	// Unrelated third-party github watch-pr linking private item -> 403 WORK_ITEM_SCOPE_FORBIDDEN.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/github/watch-pr", outsiderToken,
		`{"subject":"LunaY77/ello#446","item_id":"`+privItem.ID+`"}`, nil); got != http.StatusForbidden || !strings.Contains(string(raw), "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Errorf("outsider github watch-pr write = %d (want 403 WORK_ITEM_SCOPE_FORBIDDEN): %s", got, string(raw))
	}

	// Confirm zero comments or links were mutated on the private work item.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodGet, rt.BaseURL+"/v1/items/"+privItem.ID+"/comments", coordToken, "", nil); got != http.StatusOK || !strings.Contains(string(raw), `"items":[]`) {
		t.Errorf("private item comments mutated by unauthorized requests: status=%d body=%s", got, string(raw))
	}

	// Positive check: once coordBot grants write share to outsiderBot, both paths succeed.
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/items/"+privItem.ID+"/share", coordToken,
		`{"with":"iso-outsider","access":"write"}`, nil); got != http.StatusOK {
		t.Fatalf("grant write share = %d: %s", got, string(raw))
	}
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/mail/send", outsiderToken,
		`{"to":"iso-coord","kind":"status","item_id":"`+privItem.ID+`","body":"authorized status comment"}`, nil); got != http.StatusOK {
		t.Errorf("authorized collaborator mail status = %d, want 200: %s", got, string(raw))
	}
	if got, raw := doUnifiedHTTPJSON(t, http.MethodPost, rt.BaseURL+"/v1/github/watch-pr", outsiderToken,
		`{"subject":"LunaY77/ello#446","item_id":"`+privItem.ID+`"}`, nil); got != http.StatusCreated {
		t.Errorf("authorized collaborator github watch-pr = %d, want 201: %s", got, string(raw))
	}
}
