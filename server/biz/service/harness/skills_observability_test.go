package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

func writeSkillFile(t *testing.T, root, name, content string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
}

func TestSkillServicePrecedenceProblemsAndValidation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	builtinRoot := filepath.Join(tmp, "builtin")
	personalRoot := filepath.Join(tmp, "personal")
	projectRoot := filepath.Join(tmp, "repo")
	projectSkills := filepath.Join(projectRoot, ".ello", "skills")

	writeSkillFile(t, builtinRoot, "review-pr", "---\nname: review-pr\ndescription: Builtin review skill\n---\n# Body\nBuiltin instructions\n")
	writeSkillFile(t, personalRoot, "review-pr", "---\nname: review-pr\ndescription: Personal review override\n---\nPersonal instructions\n")
	writeSkillFile(t, projectSkills, "review-pr", "---\nname: review-pr\ndescription: Project review override\ndetails: Extra hover guidance\n---\nProject body\n")
	writeSkillFile(t, personalRoot, "broken-skill", "---\nname: wrong-name\ndescription: Mismatched name\n---\nBody\n")

	svc := harnesssvc.NewSkillService(harnesssvc.SkillServiceOptions{
		BuiltinRoots:  []string{builtinRoot},
		PersonalRoots: []string{personalRoot},
	})

	resp, err := svc.ListSkills(context.Background(), harnesssvc.SkillListQuery{
		ProjectRoot: projectRoot,
		Query:       "override",
	})
	if err != nil {
		t.Fatalf("ListSkills error = %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("expected 1 merged skill, got %d (%+v)", len(resp.Items), resp.Items)
	}
	item := resp.Items[0]
	if item.Source != harnesssvc.SkillSourceProject || item.SlashCommand != "/skill:review-pr" {
		t.Fatalf("unexpected merged skill: %+v", item)
	}
	if !strings.Contains(item.Description, "Extra hover guidance") || item.Summary != "Project review override" {
		t.Fatalf("unexpected description/summary: %+v", item)
	}
	if len(resp.Problems) != 1 || !strings.Contains(resp.Problems[0].Message, "does not match directory") {
		t.Fatalf("expected 1 scan problem, got %+v", resp.Problems)
	}

	if _, err := svc.ListSkills(context.Background(), harnesssvc.SkillListQuery{ProjectRoot: "relative/path"}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidRequest for relative project_root, got %v", err)
	}
	forbiddenRoots := []struct {
		name string
		root string
	}{
		{name: "unc_backslash", root: `\\attacker\share\skills`},
		{name: "unc_forward_slash", root: `//attacker/share/skills`},
		{name: "mixed_slash_forward_back", root: `/\attacker\share`},
		{name: "mixed_slash_back_forward", root: `\/attacker/share`},
		{name: "nt_object_backslash", root: `\??\C:\Windows\System32`},
		{name: "nt_object_forward", root: `/??/C:/Windows/System32`},
		{name: "leading_whitespace", root: " " + projectRoot},
		{name: "control_char", root: projectRoot + "\x01bad"},
	}
	for _, tc := range forbiddenRoots {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.ListSkills(context.Background(), harnesssvc.SkillListQuery{ProjectRoot: tc.root}); !errors.Is(err, errno.InvalidRequest) {
				t.Fatalf("expected InvalidRequest for project_root=%q, got %v", tc.root, err)
			}
			if _, err := svc.ListSkills(context.Background(), harnesssvc.SkillListQuery{BotRoot: tc.root}); !errors.Is(err, errno.InvalidRequest) {
				t.Fatalf("expected InvalidRequest for bot_root=%q, got %v", tc.root, err)
			}
		})
	}
	if _, err := svc.ListSkills(context.Background(), harnesssvc.SkillListQuery{HarnessID: "invalid"}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for invalid harness_id, got %v", err)
	}
}

func TestObservabilityServiceStatusTraceResolutionAndScorePersistence(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "obs.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	traceHex := "0123456789abcdef0123456789abcdef"
	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: "bot_obs", Name: "Obs Bot", NameKey: "obs bot",
			DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
			ToolsConfigJSON: "{}", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: "sess_obs", SessionKind: "home", BotID: "bot_obs", HarnessID: "native",
			Title: "Obs", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Run.WithContext(ctx).Create(&model.Run{
			ID: "run_obs_1", SessionID: "sess_obs", BotID: "bot_obs", HarnessID: "native",
			Status: "completed", TriggerKind: "user", TraceID: &traceHex, CreatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	const secretToken = "sk-live-secret-token-xyz"
	var gotScorePayload struct {
		TraceID string `json:"traceId"`
		Name    string `json:"name"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotScorePayload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"score_lf_42"}`))
	}))
	defer srv.Close()

	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, secretToken)))
	scoresClient, err := tracer.NewLangfuseScoresClient(tracer.LangfuseScoresConfig{
		BaseURL:   srv.URL,
		PublicKey: "pk-lf-obs",
		SecretKey: secretToken,
		Redactor:  redactor,
	})
	if err != nil {
		t.Fatalf("NewLangfuseScoresClient: %v", err)
	}

	health := tracer.NewExportHealth(redactor, nil)
	health.RecordSuccess(3)
	svc := harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{
		DB:               pair,
		DataDir:          tmp,
		Health:           health,
		ScoresClient:     scoresClient,
		Redactor:         redactor,
		Exporter:         tracer.ExporterLangfuse,
		ContentPolicy:    tracer.ContentPolicyMetadata,
		LangfuseBaseURL:  srv.URL + "/?leak=" + secretToken,
		ExtraSecretTerms: []string{secretToken},
	})

	status := svc.GetStatus(ctx)
	if !status.LangfuseConfigured || status.ExportHealth.ExportedSpans != 3 {
		t.Fatalf("unexpected observability status: %+v", status)
	}
	if status.LangfuseBaseURL == nil || strings.Contains(*status.LangfuseBaseURL, secretToken) {
		t.Fatalf("expected sanitized LangfuseBaseURL, got %v", status.LangfuseBaseURL)
	}

	comment := "great answer with " + secretToken
	scoreResp, err := svc.CreateRunScore(ctx, harnesssvc.RunScoreInput{
		RunID:        "run_obs_1",
		Value:        harnesssvc.ScoreValue{Kind: harnesssvc.ScoreValueBool, Bool: true},
		Comment:      &comment,
		MetadataJSON: json.RawMessage(`{"token":"` + secretToken + `"}`),
	})
	if err != nil {
		t.Fatalf("CreateRunScore error = %v", err)
	}
	if !scoreResp.RecordedLocally || !scoreResp.LangfuseForwarded || scoreResp.TraceID != traceHex || scoreResp.ScoreID != "score_lf_42" {
		t.Fatalf("unexpected score response: %+v", scoreResp)
	}

	auditPath := filepath.Join(tmp, "observability", "run_scores.jsonl")
	rawAudit, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("read persisted run_scores.jsonl: %v", err)
	}
	if strings.Contains(string(rawAudit), secretToken) {
		t.Fatalf("secret leaked into run_scores.jsonl: %s", string(rawAudit))
	}
	if !strings.Contains(string(rawAudit), traceHex) {
		t.Fatalf("expected resolved trace_id in audit file: %s", string(rawAudit))
	}
}

func TestSkillServiceScansClaudeAndCodexRoots(t *testing.T) {
	homeDir := t.TempDir()
	projDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)

	writeSkill := func(root, name string) {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", dir, err)
		}
		doc := "---\nname: " + name + "\ndescription: Test skill " + name + "\n---\nBody for " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(doc), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}

	writeSkill(filepath.Join(homeDir, ".claude", "skills"), "personal-claude-skill")
	writeSkill(filepath.Join(homeDir, ".codex", "skills"), "personal-codex-skill")
	writeSkill(filepath.Join(projDir, ".claude", "skills"), "project-claude-skill")
	writeSkill(filepath.Join(projDir, ".codex", "skills"), "project-codex-skill")

	svc := harnesssvc.NewSkillService(harnesssvc.SkillServiceOptions{})
	resp, err := svc.ListSkills(context.Background(), harnesssvc.SkillListQuery{ProjectRoot: projDir})
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	found := make(map[string]harnesssvc.SkillSource, len(resp.Items))
	for _, item := range resp.Items {
		found[item.Name] = item.Source
	}
	want := map[string]harnesssvc.SkillSource{
		"personal-claude-skill": harnesssvc.SkillSourcePersonal,
		"personal-codex-skill":  harnesssvc.SkillSourcePersonal,
		"project-claude-skill":  harnesssvc.SkillSourceProject,
		"project-codex-skill":   harnesssvc.SkillSourceProject,
	}
	for name, wantSrc := range want {
		if gotSrc, ok := found[name]; !ok || gotSrc != wantSrc {
			t.Fatalf("expected skill %q with source %q, got ok=%v source=%q (all=%+v)", name, wantSrc, ok, gotSrc, found)
		}
	}
}
