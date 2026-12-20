package harness_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	harnesshandler "github.com/LunaY77/ello/server/biz/handler/harness"
	"github.com/LunaY77/ello/server/biz/pack"
	harnessrouter "github.com/LunaY77/ello/server/biz/router/harness"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/skills"
)

func TestSkillsAndObservabilityHTTPHandlers(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	skillsRoot := filepath.Join(tmp, "skills")
	skillDir := filepath.Join(skillsRoot, "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: demo-skill\ndescription: Demo skill description\n---\nDetailed instructions\n"),
		0o600,
	); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{})
	t.Cleanup(func() { _ = reg.Close() })
	skillSvc := skills.NewSkillService(skills.SkillServiceOptions{
		PersonalRoots: []string{skillsRoot},
	})
	obsSvc := harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{
		DataDir: tmp,
	})

	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	harnessrouter.Register(h, harnesshandler.NewHandler(
		reg,
		harnesshandler.WithSkillService(skillSvc),
		harnesshandler.WithObservabilityService(obsSvc),
	))

	// GET /v1/skills
	rec := performHarness(h, http.MethodGet, "/v1/skills", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/skills = %d %s", rec.Code, rec.Body.String())
	}
	var skillsResp skills.SkillListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &skillsResp); err != nil || len(skillsResp.Items) != 1 {
		t.Fatalf("unexpected /v1/skills response: %s (err=%v)", rec.Body.String(), err)
	}

	// GET /v1/skills invalid relative project_root -> 400
	rec = performHarness(h, http.MethodGet, "/v1/skills?project_root=relative/dir", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for relative project_root, got %d %s", rec.Code, rec.Body.String())
	}

	// GET /v1/observability/status
	rec = performHarness(h, http.MethodGet, "/v1/observability/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/observability/status = %d %s", rec.Code, rec.Body.String())
	}
	var obsResp harnesssvc.ObservabilityStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &obsResp); err != nil || obsResp.Exporter != "none" {
		t.Fatalf("unexpected /v1/observability/status response: %s (err=%v)", rec.Body.String(), err)
	}

	// POST /v1/runs/:run_id/score (valid numeric score)
	rec = performHarness(h, http.MethodPost, "/v1/runs/run_test_1/score", struct {
		Value   float64 `json:"value"`
		Name    string  `json:"name"`
		Source  string  `json:"source"`
		Comment string  `json:"comment"`
	}{
		Value:   0.95,
		Name:    "quality",
		Source:  "verifier",
		Comment: "solid",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/runs/run_test_1/score = %d %s", rec.Code, rec.Body.String())
	}
	var scoreResp harnesssvc.RunScoreResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &scoreResp); err != nil || !scoreResp.RecordedLocally || scoreResp.DataType != "NUMERIC" {
		t.Fatalf("unexpected score response: %s (err=%v)", rec.Body.String(), err)
	}

	// POST /v1/runs/:run_id/score rejects unknown fields and path smuggling -> 422
	rec = performHarness(h, http.MethodPost, "/v1/runs/run_test_1/score", struct {
		Value   bool   `json:"value"`
		Unknown string `json:"unknown"`
	}{
		Value:   true,
		Unknown: "field",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for unknown field, got %d %s", rec.Code, rec.Body.String())
	}
	rec = performHarness(h, http.MethodPost, "/v1/runs/run_test_1/score", struct {
		RunID string `json:"run_id"`
		Value bool   `json:"value"`
	}{
		RunID: "smuggled",
		Value: true,
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for path smuggling, got %d %s", rec.Code, rec.Body.String())
	}
	rec = performHarness(h, http.MethodPost, "/v1/runs/run_test_1/score", struct {
		Value []int `json:"value"`
	}{
		Value: []int{1, 2},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for non-scalar value, got %d %s", rec.Code, rec.Body.String())
	}

	// Omitted optional name/source/metadata falls back to canonical defaults -> 200 OK.
	rec = performHarness(h, http.MethodPost, "/v1/runs/run_test_1/score", json.RawMessage(`{"value":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when optional fields omitted, got %d %s", rec.Code, rec.Body.String())
	}

	// Explicit empty strings or JSON null for non-nullable fields MUST return 422 VALIDATION_ERROR.
	invalidScoreBodies := []struct {
		name string
		raw  string
	}{
		{name: "empty_name", raw: `{"value":true,"name":""}`},
		{name: "null_name", raw: `{"value":true,"name":null}`},
		{name: "empty_source", raw: `{"value":true,"source":""}`},
		{name: "null_source", raw: `{"value":true,"source":null}`},
		{name: "null_metadata", raw: `{"value":true,"metadata":null}`},
	}
	for _, tc := range invalidScoreBodies {
		t.Run(tc.name, func(t *testing.T) {
			r := performHarness(h, http.MethodPost, "/v1/runs/run_test_1/score", json.RawMessage(tc.raw))
			if r.Code != http.StatusUnprocessableEntity {
				t.Fatalf("expected 422 for %s (%s), got %d %s", tc.name, tc.raw, r.Code, r.Body.String())
			}
		})
	}
}

func TestListSkillsResolvesBotIDAndProjectIDQueryParams(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	elloHome := filepath.Join(tmp, "ello-home")
	projRoot := filepath.Join(tmp, "project-alpha")
	botSkillDir := filepath.Join(elloHome, "bots", "bot_sk_1", "skills", "bot-scoped-skill")
	projSkillDir := filepath.Join(projRoot, ".ello", "skills", "proj-scoped-skill")
	for _, d := range []string{botSkillDir, projSkillDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	if err := os.WriteFile(
		filepath.Join(botSkillDir, "SKILL.md"),
		[]byte("---\nname: bot-scoped-skill\ndescription: Bot scoped skill\n---\nBot skill body\n"),
		0o600,
	); err != nil {
		t.Fatalf("write bot SKILL.md: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(projSkillDir, "SKILL.md"),
		[]byte("---\nname: proj-scoped-skill\ndescription: Project scoped skill\n---\nProject skill body\n"),
		0o600,
	); err != nil {
		t.Fatalf("write proj SKILL.md: %v", err)
	}

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: "bot_sk_1", Name: "SkillBot", NameKey: "skillbot",
			DefaultHarnessID: "native", DefaultEffort: "medium",
			DefaultPermissionMode: "accept_edits", ComputerTarget: "local",
			WhoCanAsk: "owner_only", ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]",
			PatrolConfigJSON: "{}", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}",
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: "proj_sk_1", Name: "ProjectAlpha", RootPath: projRoot, HostID: "local",
			NestedReposJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed DB: %v", err)
	}

	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{})
	t.Cleanup(func() { _ = reg.Close() })
	skillSvc := skills.NewSkillService(skills.SkillServiceOptions{
		PersonalRoots: []string{},
	})
	obsSvc := harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{
		DB:      db,
		DataDir: elloHome,
	})

	h := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	harnessrouter.Register(h, harnesshandler.NewHandler(
		reg,
		harnesshandler.WithSkillService(skillSvc),
		harnesshandler.WithObservabilityService(obsSvc),
	))

	rec := performHarness(h, http.MethodGet, "/v1/skills?bot_id=bot_sk_1&project_id=proj_sk_1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/skills?bot_id=&project_id= = %d %s", rec.Code, rec.Body.String())
	}
	var skillsResp skills.SkillListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &skillsResp); err != nil {
		t.Fatalf("decode skills response: %v", err)
	}
	gotNames := make(map[string]skills.SkillSource, len(skillsResp.Items))
	for _, it := range skillsResp.Items {
		gotNames[it.Name] = it.Source
	}
	if gotNames["bot-scoped-skill"] != skills.SkillSourceBot || gotNames["proj-scoped-skill"] != skills.SkillSourceProject {
		t.Fatalf("expected bot-scoped-skill and proj-scoped-skill, got %+v", skillsResp.Items)
	}

	// Unknown bot_id -> 404
	if r404 := performHarness(h, http.MethodGet, "/v1/skills?bot_id=bot_missing", nil); r404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown bot_id, got %d %s", r404.Code, r404.Body.String())
	}
	// Traversal bot_id -> 422
	if r422 := performHarness(h, http.MethodGet, "/v1/skills?bot_id=../escape", nil); r422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for traversal bot_id, got %d %s", r422.Code, r422.Body.String())
	}
}
