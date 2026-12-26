package memory_test

import (
	"context"
	"errors"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestPublicSearchScopeResolution(t *testing.T) {
	ctx := context.Background()
	db, homeDir := openMemoryTestEnv(t)

	memSvc, err := memory.NewService(db, homeDir, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	now := db.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	otherBotID := constants.MustNewPrefixedID(constants.PrefixBot)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)

	for _, id := range []string{botID, otherBotID} {
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    id,
			Name:                  "Bot-" + id,
			NameKey:               "bot-" + id,
			Role:                  "dev",
			Icon:                  "bot",
			Color:                 "#3b82f6",
			Enabled:               1,
			DefaultHarnessID:      "native",
			DefaultEffort:         "medium",
			DefaultPermissionMode: "inherit",
			ComputerTarget:        "local",
			WhoCanAsk:             "owner_only",
			AllowedSkillsJSON:     "[]",
			PatrolConfigJSON:      "{}",
			MemTidyConfigJSON:     "{}",
			NotifyPrefsJSON:       "{}",
			SoulRevision:          "init",
			Revision:              1,
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			t.Fatalf("create bot %s: %v", id, err)
		}
		if _, err := memSvc.EnsureBotLayout(ctx, id, "# Bot\n"); err != nil {
			t.Fatalf("EnsureBotLayout %s: %v", id, err)
		}
	}
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID:        projID,
		Name:      "Alpha",
		RootPath:  homeDir,
		HostID:    "local",
		IsGitRepo: 0,
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	if _, err := memSvc.PutBotTopic(ctx, botID, "bot_notes", memory.PutTopicInput{
		Description: "Bot architectural notes",
		Type:        memory.TypeReference,
		Body:        "Hertz declarative validation notes.",
		Maintenance: memory.MaintenanceAuto,
	}); err != nil {
		t.Fatalf("PutBotTopic: %v", err)
	}
	if _, err := memSvc.PutProjectTopic(ctx, projID, "proj_notes", memory.PutTopicInput{
		Description: "Project deployment guide",
		Type:        memory.TypeProject,
		Body:        "Shared project rollout checklist.",
		Maintenance: memory.MaintenanceAuto,
	}); err != nil {
		t.Fatalf("PutProjectTopic: %v", err)
	}

	// 1. Operator defaults to "project" when only project_id is provided.
	res, err := memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query:     "rollout",
		Limit:     10,
		ProjectID: projID,
	})
	if err != nil {
		t.Fatalf("operator project search: %v", err)
	}
	if res.Scope != "project" || len(res.Items) != 1 || res.Items[0].Topic != "proj_notes" {
		t.Fatalf("unexpected operator project search result: %+v", res)
	}

	// 2. Operator defaults to "bot" and requires bot_id when neither is provided.
	if _, err := memSvc.PublicSearch(ctx, memory.PublicSearchInput{Query: "Hertz", Limit: 10}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("operator missing bot_id = %v, want ValidationError", err)
	}

	// 3. Operator explicit bot search succeeds.
	res, err = memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query: "Hertz",
		Limit: 10,
		BotID: botID,
	})
	if err != nil || res.Scope != "bot" || len(res.Items) != 1 || res.Items[0].Topic != "bot_notes" {
		t.Fatalf("operator bot search = (%+v, %v)", res, err)
	}

	// 4. Agent caller cannot search another Bot's memory.
	if _, err := memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query:         "Hertz",
		Limit:         10,
		BotID:         otherBotID,
		IsAgentCaller: true,
		CallerBotID:   botID,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("agent cross-bot search = %v, want Forbidden", err)
	}

	// 5. Agent caller missing CallerBotID fails closed with 403.
	if _, err := memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query:         "Hertz",
		Limit:         10,
		IsAgentCaller: true,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("agent empty caller scope = %v, want Forbidden", err)
	}

	// 6. Agent caller requesting project scope checks project visibility callback.
	if _, err := memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query:         "rollout",
		Limit:         10,
		Scope:         "project",
		ProjectID:     projID,
		IsAgentCaller: true,
		CallerBotID:   botID,
		CheckProjectOK: func(context.Context, string) error {
			return errno.AuthForbidden.WithMessage("denied")
		},
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("agent denied project search = %v, want Forbidden", err)
	}

	res, err = memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query:          "rollout",
		Limit:          10,
		Scope:          "project",
		ProjectID:      projID,
		IsAgentCaller:  true,
		CallerBotID:    botID,
		CheckProjectOK: func(context.Context, string) error { return nil },
	})
	if err != nil || res.Scope != "project" || len(res.Items) != 1 {
		t.Fatalf("agent allowed project search = (%+v, %v)", res, err)
	}

	// 7. Unsupported "personal" scope preserves 400 INVALID_REQUEST.
	if _, err := memSvc.PublicSearch(ctx, memory.PublicSearchInput{
		Query:         "Hertz",
		Limit:         10,
		Scope:         "personal",
		IsAgentCaller: true,
		CallerBotID:   botID,
	}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("personal scope = %v, want InvalidRequest", err)
	}
}
