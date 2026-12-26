package orchestrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	orchrouter "github.com/LunaY77/ello/server/biz/router/orchestrate"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

var (
	_ orchrouter.ServiceHandler         = (*Handler)(nil)
	_ orchrouter.InternalServiceHandler = (*Handler)(nil)
)

type stubTokenVerifier struct {
	tokens map[string]*middleware.Principal
}

func (v stubTokenVerifier) VerifyBearerToken(_ context.Context, rawToken, _ string) (*middleware.Principal, error) {
	if p, ok := v.tokens[rawToken]; ok {
		cp := *p
		return &cp, nil
	}
	return nil, errno.Unauthorized
}

func (v stubTokenVerifier) VerifyStreamTicket(ctx context.Context, ticket, addr string) (*middleware.Principal, error) {
	return v.VerifyBearerToken(ctx, ticket, addr)
}

type blockingExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (e *blockingExecutor) Execute(ctx context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
	if e.started != nil {
		select {
		case e.started <- struct{}{}:
		default:
		}
	}
	if e.release != nil {
		select {
		case <-e.release:
		case <-ctx.Done():
			return ports.AutomationExecutionOutcome{Status: "failed"}, ctx.Err()
		}
	}
	return ports.AutomationExecutionOutcome{Status: "completed", Summary: "done"}, nil
}

type e2eEnv struct {
	engine     *route.Engine
	db         *dal.DBPair
	autoEngine *automation.Engine
	mailSvc    *mailbox.Service
	exec       *blockingExecutor
	lead       actorFixture
	dev        actorFixture
	reviewer   actorFixture
	projID     string
	wtID       string
	scopes     map[string]*ports.CallerScope
}

type actorFixture struct {
	botID  string
	sessID string
}

func newE2EEnv(t *testing.T) *e2eEnv {
	t.Helper()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rootDir := t.TempDir()
	projID, wtID := seedWorkspace(t, db, rootDir)
	lead := seedActor(t, db, "lead", &projID, &wtID)
	dev := seedActor(t, db, "dev", &projID, &wtID)
	rev := seedActor(t, db, "reviewer", &projID, &wtID)

	exec := &blockingExecutor{}
	eventWaitSvc, err := eventwait.NewService(db)
	if err != nil {
		t.Fatalf("eventwait.NewService: %v", err)
	}
	swarmSvc, err := swarm.NewSwarmService(db, swarm.WithSwarmEventWaits(eventWaitSvc))
	if err != nil {
		t.Fatalf("NewSwarmService: %v", err)
	}
	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxEventWaits(eventWaitSvc))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	t.Cleanup(mailSvc.Close)
	autoEng, err := automation.NewAutomationEngine(db, automation.WithAutomationExecutor(exec), automation.WithAutomationWorkspaceRoot(rootDir))
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	t.Cleanup(autoEng.Close)

	verifier := stubTokenVerifier{
		tokens: map[string]*middleware.Principal{
			"admin-tok": {DeviceID: "dev_admin", Role: middleware.RoleLocalAdmin, Scopes: []string{"*"}},
			"ui-tok":    {DeviceID: "dev_ui", Role: middleware.RoleUIClient, Scopes: []string{"*"}},
			"node-tok":  {DeviceID: "dev_node", Role: middleware.RoleExecutionNode, Scopes: []string{"*"}},
		},
	}

	env := &e2eEnv{
		db:         db,
		autoEngine: autoEng,
		mailSvc:    mailSvc,
		exec:       exec,
		lead:       lead,
		dev:        dev,
		reviewer:   rev,
		projID:     projID,
		wtID:       wtID,
		scopes: map[string]*ports.CallerScope{
			"lead-run": {RunID: "run_lead", SessionID: lead.sessID, BotID: lead.botID},
			"dev-run":  {RunID: "run_dev", SessionID: dev.sessID, BotID: dev.botID},
			"rev-run":  {RunID: "run_rev", SessionID: rev.sessID, BotID: rev.botID},
		},
	}

	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)

	h := NewHandler(Config{
		Swarm:      swarmSvc,
		Mailbox:    mailSvc,
		Automation: autoEng,
		EventWaits: eventWaitSvc,
	})
	orchrouter.RegisterProtected(engine, h, middleware.RouteMiddlewareConfig{
		Verifier: verifier,
	})
	orchrouter.RegisterInternal(engine, h, func(reqCtx context.Context, c *app.RequestContext) {
		if sc, ok := env.scopes[string(c.GetHeader("X-Test-Run-Token"))]; ok {
			c.Set(middleware.AgentScopeReqKey, sc)
		}
		c.Next(reqCtx)
	})
	env.engine = engine
	return env
}

func seedWorkspace(t *testing.T, db *dal.DBPair, root string) (string, string) {
	t.Helper()
	ctx := context.Background()
	projID, _ := constants.NewPrefixedID(constants.PrefixProject)
	wtID, _ := constants.NewPrefixedID(constants.PrefixWorktree)
	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projID, Name: "E2E", RootPath: root, IsGitRepo: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Worktree.WithContext(ctx).Create(&model.Worktree{
			ID: wtID, ProjectID: projID, Path: root, Branch: "main", IsPrimary: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seedWorkspace: %v", err)
	}
	return projID, wtID
}

func seedActor(t *testing.T, db *dal.DBPair, name string, projID, wtID *string) actorFixture {
	t.Helper()
	ctx := context.Background()
	botID, _ := constants.NewPrefixedID(constants.PrefixBot)
	sessID, _ := constants.NewPrefixedID(constants.PrefixSession)
	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: name, NameKey: name, DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, SessionKind: "home", BotID: botID, ProjectID: projID, WorktreeID: wtID, HarnessID: "native", Title: name, Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seedActor(%s): %v", name, err)
	}
	return actorFixture{botID: botID, sessID: sessID}
}

func doJSON(engine *route.Engine, method, path, body string, headers ...ut.Header) *ut.ResponseRecorder {
	var b *ut.Body
	if body != "" {
		raw := []byte(body)
		b = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
		headers = append(headers, ut.Header{Key: "Content-Type", Value: "application/json"})
	}
	return ut.PerformRequest(engine, method, path, b, headers...)
}

func authHeader(tok string) ut.Header {
	return ut.Header{Key: "Authorization", Value: "Bearer " + tok}
}

func TestPublicAutomationRoutesRBACStrictJSONNullClearAndOverlap(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	// 1. Auth 401 and RBAC 403 (execution_node rejected, ui_client allowed).
	if rec := doJSON(env.engine, http.MethodGet, "/v1/automations", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/automations = %d, want 401", rec.Code)
	}
	if rec := doJSON(env.engine, http.MethodGet, "/v1/automations", "", authHeader("node-tok")); rec.Code != http.StatusForbidden {
		t.Fatalf("execution_node GET /v1/automations = %d, want 403", rec.Code)
	}
	if rec := doJSON(env.engine, http.MethodGet, "/v1/automations", "", authHeader("ui-tok")); rec.Code != http.StatusOK {
		t.Fatalf("ui_client GET /v1/automations = %d, want 200", rec.Code)
	}

	// 2. Strict JSON validation: case-variant key & null on non-nullable field -> 422.
	caseVarBody := `{"Name":"BadCase","bot_id":"` + env.lead.botID + `","trigger_kind":"manual","prompt":"hi"}`
	if rec := doJSON(env.engine, http.MethodPost, "/v1/automations", caseVarBody, authHeader("admin-tok")); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("case-variant key POST /v1/automations = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	nullNameBody := `{"name":null,"bot_id":"` + env.lead.botID + `","trigger_kind":"manual","prompt":"hi"}`
	if rec := doJSON(env.engine, http.MethodPost, "/v1/automations", nullNameBody, authHeader("admin-tok")); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("null non-nullable POST /v1/automations = %d, want 422: %s", rec.Code, rec.Body.String())
	}

	// 3. Create automation (201) -> Get (200) -> Disable/Enable (200) -> Patch SQL NULL clear (200).
	createBody := `{"name":"CI Patrol","bot_id":"` + env.lead.botID + `","project_id":"` + env.projID + `","worktree_id":"` + env.wtID + `","trigger_kind":"event","schedule_expr":"github.pr_*","precheck_cmd":"git status","overlap_policy":"skip","prompt":"Check PR"}`
	rec := doJSON(env.engine, http.MethodPost, "/v1/automations", createBody, authHeader("admin-tok"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/automations = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created automation.View
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	// Static prefix POST /v1/automations/events/:event_name must route ahead of /:automation_id.
	evRec := doJSON(env.engine, http.MethodPost, "/v1/automations/events/github.pr_opened", `{"payload":{"pr":203}}`, authHeader("admin-tok"))
	if evRec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/automations/events/github.pr_opened = %d, want 202: %s", evRec.Code, evRec.Body.String())
	}
	_ = env.autoEngine.WaitIdle(context.Background())

	// GET /v1/automations/:automation_id
	getRec := doJSON(env.engine, http.MethodGet, "/v1/automations/"+created.ID, "", authHeader("admin-tok"))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/automations/:automation_id = %d, want 200", getRec.Code)
	}

	// POST /v1/automations/:automation_id/disable & /enable
	disRec := doJSON(env.engine, http.MethodPost, "/v1/automations/"+created.ID+"/disable", `{}`, authHeader("admin-tok"))
	if disRec.Code != http.StatusOK || !strings.Contains(disRec.Body.String(), `"enabled":false`) {
		t.Fatalf("POST /v1/automations/:automation_id/disable = %d %s, want 200 enabled=false", disRec.Code, disRec.Body.String())
	}
	enRec := doJSON(env.engine, http.MethodPost, "/v1/automations/"+created.ID+"/enable", `{}`, authHeader("admin-tok"))
	if enRec.Code != http.StatusOK || !strings.Contains(enRec.Body.String(), `"enabled":true`) {
		t.Fatalf("POST /v1/automations/:automation_id/enable = %d %s, want 200 enabled=true", enRec.Code, enRec.Body.String())
	}
	var enabledView automation.View
	if err := json.Unmarshal(enRec.Body.Bytes(), &enabledView); err != nil {
		t.Fatalf("unmarshal enabledView: %v", err)
	}

	// PATCH /v1/automations/:automation_id clearing nullable fields to SQL NULL.
	patchBody := `{"expected_revision":` + string(rune('0'+enabledView.Revision)) + `,"trigger_kind":"manual","project_id":null,"worktree_id":null,"schedule_expr":null,"precheck_cmd":null}`
	patchRec := doJSON(env.engine, http.MethodPatch, "/v1/automations/"+created.ID, patchBody, authHeader("admin-tok"))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /v1/automations/:automation_id = %d, want 200: %s", patchRec.Code, patchRec.Body.String())
	}
	var patched automation.View
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("unmarshal patched: %v", err)
	}
	if patched.ProjectID != nil || patched.WorktreeID != nil || patched.ScheduleExpr != nil || patched.PrecheckCmd != nil {
		t.Fatalf("expected nullable fields cleared via PATCH null, got %+v", patched)
	}

	// 4. POST /v1/automations/:automation_id/run -> 202 Accepted, second overlapping run -> 409 WORKFLOW_OVERLAP_SKIPPED.
	env.exec.started = make(chan struct{}, 2)
	env.exec.release = make(chan struct{})
	run1 := doJSON(env.engine, http.MethodPost, "/v1/automations/"+created.ID+"/run", `{}`, authHeader("admin-tok"))
	if run1.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/automations/:automation_id/run #1 = %d, want 202: %s", run1.Code, run1.Body.String())
	}
	<-env.exec.started
	run2 := doJSON(env.engine, http.MethodPost, "/v1/automations/"+created.ID+"/run", `{}`, authHeader("admin-tok"))
	if run2.Code != http.StatusConflict {
		t.Fatalf("POST /v1/automations/:automation_id/run overlap = %d, want 409: %s", run2.Code, run2.Body.String())
	}
	close(env.exec.release)
	_ = env.autoEngine.WaitIdle(context.Background())

	// 5. GET /v1/automations/:automation_id/runs pagination + 400 WORKFLOW_INVALID_CURSOR.
	runsRec := doJSON(env.engine, http.MethodGet, "/v1/automations/"+created.ID+"/runs?limit=1", "", authHeader("admin-tok"))
	if runsRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/automations/:automation_id/runs = %d, want 200", runsRec.Code)
	}
	badCur := doJSON(env.engine, http.MethodGet, "/v1/automations/"+created.ID+"/runs?cursor=bad!!", "", authHeader("admin-tok"))
	if badCur.Code != http.StatusBadRequest {
		t.Fatalf("GET /v1/automations/:automation_id/runs invalid cursor = %d, want 400", badCur.Code)
	}

	// 6. DELETE /v1/automations/:automation_id -> 204 No Content.
	delRec := doJSON(env.engine, http.MethodDelete, "/v1/automations/"+created.ID, "", authHeader("admin-tok"))
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/automations/:automation_id = %d, want 204", delRec.Code)
	}
}

func TestInternalSwarmMailAndPublicSwarmReadRoutes(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	// 1. Missing internal scope -> 401; spoofed X-Ello-Bot-Id -> 403 SWARM_SCOPE_FORBIDDEN.
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/status", `{}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing scope status = %d, want 401", rec.Code)
	}
	spoofRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/status", `{}`,
		ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"},
		ut.Header{Key: "X-Ello-Bot-Id", Value: "bot_spoofed"},
	)
	if spoofRec.Code != http.StatusForbidden {
		t.Fatalf("spoofed X-Ello-Bot-Id = %d, want 403", spoofRec.Code)
	}

	leadHdr := ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"}

	// 2. POST /internal/v1/swarm/spawn (case-variant rejected 422, valid succeeds 200).
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/spawn", `{"To":"dev","title":"X"}`, leadHdr); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("case-variant spawn = %d, want 422", rec.Code)
	}
	spawnRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/spawn",
		`{"to":"dev","title":"Build feature","dispatch_run":false}`, leadHdr)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/swarm/spawn = %d, want 200: %s", spawnRec.Code, spawnRec.Body.String())
	}
	var spResp InternalSwarmSpawnResponse
	if err := json.Unmarshal(spawnRec.Body.Bytes(), &spResp); err != nil || spResp.Task == nil || spResp.Dispatch == nil {
		t.Fatalf("unmarshal spawn resp: %v (%s)", err, spawnRec.Body.String())
	}
	swarmID := spResp.SwarmID
	firstDispID := spResp.Dispatch.ID

	// 3. POST /internal/v1/swarm/status -> 200.
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/status", `{"swarm_id":"`+swarmID+`"}`, leadHdr); rec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/swarm/status = %d, want 200", rec.Code)
	}

	// 4. POST /internal/v1/swarm/reassign -> 200 (invalidates firstDispID).
	reassRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/reassign",
		`{"task_id":"`+spResp.Task.ID+`","to":"dev","reason":"retry","dispatch_run":false}`, leadHdr)
	if reassRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/swarm/reassign = %d, want 200: %s", reassRec.Code, reassRec.Body.String())
	}
	var reassResp InternalSwarmReassignResponse
	if err := json.Unmarshal(reassRec.Body.Bytes(), &reassResp); err != nil {
		t.Fatalf("unmarshal reassign: %v", err)
	}

	// 5. POST /internal/v1/swarm/complete with stale dispatch -> 409 STALE_DISPATCH.
	staleRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/complete",
		`{"task_id":"`+spResp.Task.ID+`","dispatch_id":"`+firstDispID+`","status":"completed"}`, leadHdr)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale POST /internal/v1/swarm/complete = %d, want 409: %s", staleRec.Code, staleRec.Body.String())
	}

	// Active dispatch completion via /internal/v1/delegate/done -> 200 completed with artifacts.
	doneBody := `{"task_id":"` + spResp.Task.ID + `","dispatch_id":"` + reassResp.Dispatch.ID + `","status":"completed","summary":"Done","artifacts":[{"kind":"file","ref":"report.md","label":"Summary"}]}`
	doneRec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/done", doneBody, leadHdr)
	if doneRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/delegate/done = %d, want 200: %s", doneRec.Code, doneRec.Body.String())
	}

	// Start a delegation task via /internal/v1/delegate/start, follow up, and complete via /internal/v1/swarm/complete.
	delStartRec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/start",
		`{"swarm_id":"`+swarmID+`","to":"dev","title":"Second task","dispatch_run":false}`, leadHdr)
	if delStartRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/delegate/start = %d, want 200: %s", delStartRec.Code, delStartRec.Body.String())
	}
	var sp2 InternalSwarmSpawnResponse
	_ = json.Unmarshal(delStartRec.Body.Bytes(), &sp2)
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/followup",
		`{"task_id":"`+sp2.Task.ID+`","instruction":"Add details","dispatch_run":false}`, leadHdr); rec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/delegate/followup = %d, want 200: %s", rec.Code, rec.Body.String())
	} else {
		var fuResp InternalSwarmReassignResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &fuResp)
		if fuResp.Dispatch.ID != "" {
			d := fuResp.Dispatch
			sp2.Dispatch = &d
		}
	}
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/complete",
		`{"task_id":"`+sp2.Task.ID+`","dispatch_id":"`+sp2.Dispatch.ID+`","status":"completed","summary":"ok"}`, leadHdr); rec.Code != http.StatusOK {
		t.Fatalf("active POST /internal/v1/swarm/complete = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Event waits CRUD: POST /internal/v1/waits, GET /internal/v1/waits, POST /internal/v1/waits/:wait_id/cancel.
	waitCreateRec := doJSON(env.engine, http.MethodPost, "/internal/v1/waits",
		`{"wait_kind":"timer","timeout_seconds":120,"prompt_note":"Check build"}`, leadHdr)
	if waitCreateRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/waits = %d, want 200: %s", waitCreateRec.Code, waitCreateRec.Body.String())
	}
	var createdWait struct {
		OK   bool `json:"ok"`
		Wait struct {
			ID string `json:"id"`
		} `json:"wait"`
	}
	if err := json.Unmarshal(waitCreateRec.Body.Bytes(), &createdWait); err != nil || !createdWait.OK || createdWait.Wait.ID == "" {
		t.Fatalf("decode created wait: err=%v body=%s", err, waitCreateRec.Body.String())
	}
	if listWaitRec := doJSON(env.engine, http.MethodGet, "/internal/v1/waits?state=active", "", leadHdr); listWaitRec.Code != http.StatusOK || !strings.Contains(listWaitRec.Body.String(), createdWait.Wait.ID) {
		t.Fatalf("GET /internal/v1/waits = %d body=%s", listWaitRec.Code, listWaitRec.Body.String())
	}
	if cancelWaitRec := doJSON(env.engine, http.MethodPost, "/internal/v1/waits/"+createdWait.Wait.ID+"/cancel", `{}`, leadHdr); cancelWaitRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/waits/:id/cancel = %d body=%s", cancelWaitRec.Code, cancelWaitRec.Body.String())
	}

	// 6. All 4 internal Mail routes: send, ask, inbox, reply.
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/mail/send",
		`{"to":"`+env.dev.sessID+`","swarm_id":"`+swarmID+`","kind":"status","body":"hello","wake_target":false}`, leadHdr); rec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/send = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	askRec := doJSON(env.engine, http.MethodPost, "/internal/v1/mail/ask",
		`{"to":"`+env.dev.sessID+`","swarm_id":"`+swarmID+`","question":"ETA?","wait":false}`, leadHdr)
	if askRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/ask = %d, want 200: %s", askRec.Code, askRec.Body.String())
	}
	var askResp InternalMailAskResponse
	_ = json.Unmarshal(askRec.Body.Bytes(), &askResp)

	devHdr := ut.Header{Key: "X-Test-Run-Token", Value: "dev-run"}
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/mail/inbox",
		`{"swarm_id":"`+swarmID+`","mark_consumed":false}`, devHdr); rec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/inbox = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/mail/reply",
		`{"reply_to_msg_id":"`+askResp.Message.ID+`","body":"5 minutes"}`, devHdr); rec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/reply = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// 7. Public read routes: GET /v1/swarms/:swarm_id/{tasks,messages}.
	if rec := doJSON(env.engine, http.MethodGet, "/v1/swarms/"+swarmID+"/tasks", "", authHeader("ui-tok")); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/swarms/:swarm_id/tasks = %d, want 200", rec.Code)
	}
	if rec := doJSON(env.engine, http.MethodGet, "/v1/swarms/"+swarmID+"/messages", "", authHeader("ui-tok")); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/swarms/:swarm_id/messages = %d, want 200", rec.Code)
	}
}

func TestInternalRoutesCrossSwarmTokenScopeAndZeroLeak(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	// Seed a real task and message in Swarm B via lead.
	leadHdr := ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"}
	spRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/spawn",
		`{"to":"dev","title":"Swarm B Secret Task","dispatch_run":false}`, leadHdr)
	if spRec.Code != http.StatusOK {
		t.Fatalf("seed Swarm B task: %d %s", spRec.Code, spRec.Body.String())
	}
	var spB InternalSwarmSpawnResponse
	if err := json.Unmarshal(spRec.Body.Bytes(), &spB); err != nil || spB.Task == nil || spB.Dispatch == nil {
		t.Fatalf("unmarshal spB: %v", err)
	}
	swarmB := spB.SwarmID

	askRec := doJSON(env.engine, http.MethodPost, "/internal/v1/mail/ask",
		`{"to":"`+env.dev.sessID+`","swarm_id":"`+swarmB+`","question":"Secret?","wait":false}`, leadHdr)
	var askB InternalMailAskResponse
	if err := json.Unmarshal(askRec.Body.Bytes(), &askB); err != nil {
		t.Fatalf("unmarshal askB: %v", err)
	}

	// Register a fresh actor whose run token is strictly scoped to Swarm A
	// (no DB records yet, and client omits X-Ello-Swarm-Id header).
	swarmA := "swm_token_scoped_A"
	scopedActor := seedActor(t, env.db, "scoped-a", &env.projID, &env.wtID)
	env.scopes["scoped-a-run"] = &ports.CallerScope{
		RunID:     "run_scoped_a",
		SessionID: scopedActor.sessID,
		BotID:     scopedActor.botID,
		SwarmID:   &swarmA,
	}
	scopedHdr := ut.Header{Key: "X-Test-Run-Token", Value: "scoped-a-run"}

	probes := []struct {
		name string
		path string
		body string
	}{
		{"swarm/spawn", "/internal/v1/swarm/spawn", `{"swarm_id":"` + swarmB + `","to":"dev","title":"Injected","dispatch_run":false}`},
		{"swarm/status", "/internal/v1/swarm/status", `{"swarm_id":"` + swarmB + `"}`},
		{"swarm/reassign", "/internal/v1/swarm/reassign", `{"swarm_id":"` + swarmB + `","task_id":"` + spB.Task.ID + `","to":"dev"}`},
		{"swarm/complete-body-swarm", "/internal/v1/swarm/complete", `{"swarm_id":"` + swarmB + `","task_id":"` + spB.Task.ID + `","dispatch_id":"sdsp_nonexistent_probe","status":"completed"}`},
		{"mail/send", "/internal/v1/mail/send", `{"swarm_id":"` + swarmB + `","to":"` + env.dev.sessID + `","kind":"status","body":"forged"}`},
		{"mail/ask", "/internal/v1/mail/ask", `{"swarm_id":"` + swarmB + `","to":"` + env.dev.sessID + `","question":"forged?","wait":false}`},
		{"mail/inbox", "/internal/v1/mail/inbox", `{"swarm_id":"` + swarmB + `","mark_consumed":false}`},
		{"mail/reply", "/internal/v1/mail/reply", `{"swarm_id":"` + swarmB + `","reply_to_msg_id":"` + askB.Message.ID + `","body":"forged"}`},
	}

	for _, tc := range probes {
		rec := doJSON(env.engine, http.MethodPost, tc.path, tc.body, scopedHdr)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("cross-swarm probe %s (%s) = HTTP %d, want 403: %s", tc.name, tc.path, rec.Code, rec.Body.String())
		}
		var errResp InternalErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("unmarshal error response for %s: %v", tc.name, err)
		}
		if errResp.ErrorCode != "SWARM_SCOPE_FORBIDDEN" {
			t.Fatalf("probe %s error_code=%q, want SWARM_SCOPE_FORBIDDEN", tc.name, errResp.ErrorCode)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte(spB.Dispatch.ID)) || errResp.Details["active_dispatch_id"] != "" {
			t.Fatalf("probe %s leaked active_dispatch_id: %s", tc.name, rec.Body.String())
		}
	}
}

func TestInternalSwarmSpawnBatchNestedStrictValidationAndNilGuard(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	leadHdr := ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"}

	invalidCases := []struct {
		name string
		body string
	}{
		{name: "null_item_element", body: `{"items":[null]}`},
		{name: "second_item_null", body: `{"items":[{"to":"dev","title":"ok"},null]}`},
		{name: "non_object_item", body: `{"items":["not-an-object"]}`},
		{name: "case_variant_keys", body: `{"items":[{"To":"dev","Title":"smuggled"}]}`},
		{name: "unknown_nested_key", body: `{"items":[{"to":"dev","title":"ok","extra_field":1}]}`},
		{name: "null_to", body: `{"items":[{"to":null,"title":"ok"}]}`},
		{name: "null_title", body: `{"items":[{"to":"dev","title":null}]}`},
		{name: "null_spec", body: `{"items":[{"to":"dev","title":"ok","spec":null}]}`},
		{name: "null_worktree_mode", body: `{"items":[{"to":"dev","title":"ok","worktree_mode":null}]}`},
		{name: "null_depends_on_task_ids", body: `{"items":[{"to":"dev","title":"ok","depends_on_task_ids":null}]}`},
		{name: "null_verification_policy", body: `{"items":[{"to":"dev","title":"ok","verification_policy":null}]}`},
		{name: "null_max_attempts", body: `{"items":[{"to":"dev","title":"ok","max_attempts":null}]}`},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/spawn", tc.body, leadHdr)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("POST /internal/v1/swarm/spawn (%s) = HTTP %d, want 422: %s", tc.name, rec.Code, rec.Body.String())
			}
			var errResp InternalErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal error response for %s: %v", tc.name, err)
			}
			if errResp.ErrorCode != "VALIDATION_ERROR" {
				t.Fatalf("case %s error_code=%q, want VALIDATION_ERROR", tc.name, errResp.ErrorCode)
			}
		})
	}

	// Valid batch spawn with nullable worktree_id/work_item_id explicitly null must succeed.
	validBody := `{"items":[{"to":"dev","title":"Batch item 1","worktree_id":null,"work_item_id":null}],"dispatch_run":false}`
	rec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/spawn", validBody, leadHdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid batch spawn = HTTP %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

type recordingWakeScheduler struct {
	mu          sync.Mutex
	submissions []ports.RunSubmissionRequest
}

func (s *recordingWakeScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submissions = append(s.submissions, req)
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
}

func (s *recordingWakeScheduler) IsRunActive(string) bool { return false }

func (s *recordingWakeScheduler) ActiveRunID(string) string { return "" }

func (s *recordingWakeScheduler) RunDoneChannel(string) <-chan struct{} { return nil }

func (s *recordingWakeScheduler) ReleaseLLMSlot(context.Context, string, string, string, string) error {
	return nil
}

func (s *recordingWakeScheduler) ReacquireLLMSlot(context.Context, string, string, int) error {
	return nil
}

func (s *recordingWakeScheduler) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.submissions)
}

func TestInternalMailOmittedSwarmBotRoutingWakeAndAskReply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lead := seedActor(t, db, "lead-mail", nil, nil)
	helper := seedActor(t, db, "demo-helper", nil, nil)

	sched := &recordingWakeScheduler{}
	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	t.Cleanup(mailSvc.Close)

	scopes := map[string]*ports.CallerScope{
		"lead-run": {RunID: "run_lead_mail", SessionID: lead.sessID, BotID: lead.botID},
	}
	opt := config.NewOptions(nil)
	opt.CustomBinder = pack.NewStrictBinder()
	engine := route.NewEngine(opt)
	h := NewHandler(Config{Mailbox: mailSvc})
	orchrouter.RegisterInternal(engine, h, func(reqCtx context.Context, c *app.RequestContext) {
		if sc, ok := scopes[string(c.GetHeader("X-Test-Run-Token"))]; ok {
			c.Set(middleware.AgentScopeReqKey, sc)
		}
		c.Next(reqCtx)
	})

	leadHdr := ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"}

	// 1. Omitted swarm_id + Bot name routing + wake_target=true delivers to home session with nil swarm_id.
	sendRec := doJSON(engine, http.MethodPost, "/internal/v1/mail/send",
		`{"to":"demo-helper","kind":"task","body":"Audit README","wake_target":true}`, leadHdr)
	if sendRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/send by bot name = %d, want 200: %s", sendRec.Code, sendRec.Body.String())
	}
	var sendResp InternalMailSendResponse
	if err := json.Unmarshal(sendRec.Body.Bytes(), &sendResp); err != nil {
		t.Fatalf("unmarshal send response: %v", err)
	}
	if !sendResp.OK || sendResp.Message == nil || sendResp.Message.ID == "" || sendResp.Message.SwarmID != nil || sendResp.Message.ToSessionID == nil {
		t.Fatalf("expected P2P mail with nil swarm_id, got %+v", sendResp)
	}
	if *sendResp.Message.ToSessionID != helper.sessID {
		t.Fatalf("expected default bot route to target home session %s, got %s", helper.sessID, *sendResp.Message.ToSessionID)
	}
	if sendResp.WokeSessionID == nil || *sendResp.WokeSessionID != helper.sessID || sendResp.WokeRunID == nil {
		t.Fatalf("expected target home session to wake, got %+v", sendResp)
	}
	if sched.count() != 1 {
		t.Fatalf("expected 1 scheduler wake, got %d", sched.count())
	}

	// 2. Status send NEVER wakes target, and --kind status --new-session is rejected (422).
	badStatusRec := doJSON(engine, http.MethodPost, "/internal/v1/mail/send",
		`{"to":"`+helper.botID+`","kind":"status","body":"Bad combo","new_session":true}`, leadHdr)
	if badStatusRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /internal/v1/mail/send status+new_session = %d, want 422: %s", badStatusRec.Code, badStatusRec.Body.String())
	}
	statusRec := doJSON(engine, http.MethodPost, "/internal/v1/mail/send",
		`{"to":"`+helper.botID+`","kind":"status","body":"FYI status","wake_target":true}`, leadHdr)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/send by bot ID = %d, want 200: %s", statusRec.Code, statusRec.Body.String())
	}
	var statusResp InternalMailSendResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal status response: %v", err)
	}
	if statusResp.Delivered {
		t.Fatalf("status message must not wake peer, got %+v", statusResp)
	}
	if sched.count() != 1 {
		t.Fatalf("status message must stay silent, got wake count %d", sched.count())
	}

	// 3. Explicit new_session opens a fresh delegation session, and mail/reply from it succeeds.
	askRec := doJSON(engine, http.MethodPost, "/internal/v1/mail/ask",
		`{"to":"`+helper.botID+`","question":"Ready?","new_session":true,"wait":false}`, leadHdr)
	if askRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/ask = %d, want 200: %s", askRec.Code, askRec.Body.String())
	}
	var askResp InternalMailAskResponse
	if err := json.Unmarshal(askRec.Body.Bytes(), &askResp); err != nil {
		t.Fatalf("unmarshal ask response: %v", err)
	}
	if askResp.Message.ID == "" || askResp.Message.SwarmID != nil || askResp.Message.ToSessionID == nil || *askResp.Message.ToSessionID == helper.sessID {
		t.Fatalf("expected new_session ask response with nil swarm_id, got %+v", askResp)
	}
	if sched.count() != 2 {
		t.Fatalf("expected mail/ask to wake target session (count=2), got %d", sched.count())
	}

	delegSID := *askResp.Message.ToSessionID
	scopes["helper-deleg-run"] = &ports.CallerScope{
		RunID:     "run_helper_deleg",
		SessionID: delegSID,
		BotID:     helper.botID,
	}
	replyRec := doJSON(engine, http.MethodPost, "/internal/v1/mail/reply",
		`{"reply_to_msg_id":"`+askResp.Message.ID+`","body":"All clear"}`,
		ut.Header{Key: "X-Test-Run-Token", Value: "helper-deleg-run"})
	if replyRec.Code != http.StatusOK {
		t.Fatalf("POST /internal/v1/mail/reply = %d, want 200: %s", replyRec.Code, replyRec.Body.String())
	}
}

func TestWriteInternalDomainErrorLogsRedacted5xx(t *testing.T) {
	var buf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	redactor := eventbus.NewSecretRedactor()
	const fakeSecret = "sk-supersecretvalue9876543210abcdef"

	h := NewHandler(Config{Redactor: redactor})
	rc := app.NewContext(0)
	rc.Request.SetRequestURI("/internal/v1/mail/send")

	h.writeInternalDomainError(context.Background(), rc, errors.New("sqlite3 failure leaking "+fakeSecret))

	if rc.Response.StatusCode() != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rc.Response.StatusCode())
	}
	logged := buf.String()
	if !strings.Contains(logged, `path=/internal/v1/mail/send`) || !strings.Contains(logged, `error_code=INTERNAL_ERROR`) {
		t.Fatalf("expected structured slog entry with path and error_code, got: %s", logged)
	}
	if strings.Contains(logged, fakeSecret) {
		t.Fatalf("secret leaked into slog output: %s", logged)
	}
}

func TestInternalSwarmStatusAndMailAskExposeRedactedApprovalSummary(t *testing.T) {
	env := newE2EEnv(t)
	ctx := context.Background()
	leadHdr := ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"}

	// 1. Spawn a Swarm task assigned to dev.
	spawnRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/spawn",
		`{"to":"dev","title":"Verify approval summary","dispatch_run":false}`, leadHdr)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("spawn = %d body=%s", spawnRec.Code, spawnRec.Body.String())
	}
	var spawnResp InternalSwarmSpawnResponse
	if err := json.Unmarshal(spawnRec.Body.Bytes(), &spawnResp); err != nil || spawnResp.Task == nil || spawnResp.Task.AssignedSessionID == nil {
		t.Fatalf("decode spawn response: err=%v body=%s", err, spawnRec.Body.String())
	}
	assignedSID := *spawnResp.Task.AssignedSessionID

	// 2. Seed a pending cmd inbox item on the assigned session containing a secret and >240 chars.
	const leakedSecret = "sk-live-secret-token-9999888877776666"
	rawSummary := "run_command: deploy --api-key=" + leakedSecret + "\n" + strings.Repeat("flag-data-", 30)
	now := env.db.NowISO()
	if err := env.db.WriterQuery.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID:          "inb_http_approval_1",
		Kind:        "cmd",
		State:       "pending",
		BotID:       env.dev.botID,
		SessionID:   &assignedSID,
		Title:       "Approve run_command",
		Summary:     rawSummary,
		PayloadJSON: `{"tool":"run_command"}`,
		Revision:    1,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed inbox item: %v", err)
	}

	// 3. POST /internal/v1/swarm/status returns redacted, bounded summary.
	statusRec := doJSON(env.engine, http.MethodPost, "/internal/v1/swarm/status",
		`{"swarm_id":"`+spawnResp.SwarmID+`"}`, leadHdr)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("swarm status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}
	if strings.Contains(statusRec.Body.String(), leakedSecret) {
		t.Fatalf("secret leaked in POST /internal/v1/swarm/status response: %s", statusRec.Body.String())
	}
	var statusResp InternalSwarmStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusResp); err != nil || len(statusResp.Tasks) != 1 || len(statusResp.Tasks[0].PendingApprovals) != 1 {
		t.Fatalf("unexpected swarm status response: err=%v body=%s", err, statusRec.Body.String())
	}
	swarmSummary := statusResp.Tasks[0].PendingApprovals[0].Summary
	if !strings.Contains(swarmSummary, "run_command: deploy") || !strings.HasSuffix(swarmSummary, "...") || len([]rune(swarmSummary)) > ports.MaxPendingApprovalSummaryRunes {
		t.Fatalf("unexpected swarm approval summary: %q", swarmSummary)
	}

	// 4. POST /internal/v1/mail/ask (non-blocking against same target session) returns redacted, bounded summary.
	askRec := doJSON(env.engine, http.MethodPost, "/internal/v1/mail/ask",
		`{"to":"`+assignedSID+`","question":"Are you blocked?","swarm_id":"`+spawnResp.SwarmID+`","wait":false}`, leadHdr)
	if askRec.Code != http.StatusOK {
		t.Fatalf("mail ask = %d body=%s", askRec.Code, askRec.Body.String())
	}
	if strings.Contains(askRec.Body.String(), leakedSecret) {
		t.Fatalf("secret leaked in POST /internal/v1/mail/ask response: %s", askRec.Body.String())
	}
	var askResp InternalMailAskResponse
	if err := json.Unmarshal(askRec.Body.Bytes(), &askResp); err != nil || len(askResp.TargetPendingApprovals) != 1 {
		t.Fatalf("unexpected mail ask response: err=%v body=%s", err, askRec.Body.String())
	}
	askSummary := askResp.TargetPendingApprovals[0].Summary
	if askSummary != swarmSummary {
		t.Fatalf("mail ask summary %q != swarm status summary %q", askSummary, swarmSummary)
	}
}

func TestInternalSwarmCancelAndUnknownFieldDiagnostics(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	leadHdr := ut.Header{Key: "X-Test-Run-Token", Value: "lead-run"}

	// 1. Unknown field on /internal/v1/delegate/start returns 422 VALIDATION_ERROR.
	badSpawn := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/start",
		`{"to":"dev","title":"Bad field","unknown_extra_field":true,"dispatch_run":false}`, leadHdr)
	if badSpawn.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown field on delegate/start = %d, want 422: %s", badSpawn.Code, badSpawn.Body.String())
	}

	// 2. Start a task, verify missing task_id -> 422, cancel -> 200, duplicate cancel -> 409.
	spawnRec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/start",
		`{"to":"dev","title":"Cancel via HTTP","dispatch_run":false}`, leadHdr)
	if spawnRec.Code != http.StatusOK {
		t.Fatalf("delegate start = %d body=%s", spawnRec.Code, spawnRec.Body.String())
	}
	var spResp InternalSwarmSpawnResponse
	if err := json.Unmarshal(spawnRec.Body.Bytes(), &spResp); err != nil || spResp.Task == nil || spResp.Dispatch == nil {
		t.Fatalf("decode delegate start response: err=%v body=%s", err, spawnRec.Body.String())
	}

	if rec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/cancel", `{"reason":"missing id"}`, leadHdr); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cancel without task_id = %d, want 422: %s", rec.Code, rec.Body.String())
	}

	cancelRec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/cancel",
		`{"task_id":"`+spResp.Task.ID+`","reason":"No longer needed"}`, leadHdr)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("delegate cancel = %d, want 200: %s", cancelRec.Code, cancelRec.Body.String())
	}
	var cancelResp InternalSwarmCancelResponse
	if err := json.Unmarshal(cancelRec.Body.Bytes(), &cancelResp); err != nil {
		t.Fatalf("decode cancel response: %v", err)
	}
	if !cancelResp.OK || cancelResp.Status != "cancelled" || cancelResp.TaskID != spResp.Task.ID || cancelResp.DispatchID == nil || *cancelResp.DispatchID != spResp.Dispatch.ID {
		t.Fatalf("unexpected cancel response: %+v", cancelResp)
	}

	if dupRec := doJSON(env.engine, http.MethodPost, "/internal/v1/delegate/cancel", `{"task_id":"`+spResp.Task.ID+`"}`, leadHdr); dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate cancel = %d, want 409: %s", dupRec.Code, dupRec.Body.String())
	}
}
