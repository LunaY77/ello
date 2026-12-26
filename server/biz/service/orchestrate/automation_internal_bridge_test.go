package orchestrate_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestInternalAutomationBotScopeIsolationAndGuardrails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	botA := seedBotAndSession(t, db, "auto-bot-a", "agy", nil, nil)
	botB := seedBotAndSession(t, db, "auto-bot-b", "claude", nil, nil)

	eng, err := automation.NewAutomationEngine(
		db,
		automation.WithAutomationSpawner(func(_ context.Context, fn func()) { fn() }),
		automation.WithAutomationExecutor(stubExecutor{
			fn: func(_ context.Context, _ ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
				return ports.AutomationExecutionOutcome{Status: "completed", Summary: "Bot A run complete."}, nil
			},
		}),
		automation.WithAutomationAuthResolver(stubAuthResolver{
			modes: map[string]ports.AuthMode{
				"agy":    ports.AuthModeSubscription,
				"claude": ports.AuthModeAPIKey,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	scopeA := ports.CallerScope{RunID: "run_a", SessionID: botA.SessionID, BotID: botA.BotID}
	scopeB := ports.CallerScope{RunID: "run_b", SessionID: botB.SessionID, BotID: botB.BotID}

	// 1. Constraints: omitted params return all 4 harnesses + caller's resolved harness;
	// explicit harness_id filters without conflict; cross-Bot bot_id -> 403 FORBIDDEN.
	allConstraints, err := eng.InternalGetAutomationConstraints(ctx, scopeA, automation.GetConstraintsOptions{})
	if err != nil {
		t.Fatalf("InternalGetAutomationConstraints(): %v", err)
	}
	if len(allConstraints.Harnesses) != 4 || allConstraints.BotID == nil || *allConstraints.BotID != botA.BotID ||
		allConstraints.ResolvedHarnessID == nil || *allConstraints.ResolvedHarnessID != "agy" {
		t.Fatalf("unexpected default internal constraints: %+v", allConstraints)
	}
	claudeOnly, err := eng.InternalGetAutomationConstraints(ctx, scopeA, automation.GetConstraintsOptions{HarnessID: strPtr("claude")})
	if err != nil || len(claudeOnly.Harnesses) != 1 || claudeOnly.Harnesses[0].HarnessID != "claude" {
		t.Fatalf("InternalGetAutomationConstraints(claude) = (%+v, %v), want single claude entry", claudeOnly, err)
	}
	if _, err := eng.InternalGetAutomationConstraints(ctx, scopeA, automation.GetConstraintsOptions{BotID: strPtr(botB.BotID)}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("expected 403 FORBIDDEN for cross-Bot constraints query, got %v", err)
	}

	// 2. Create: omitting bot_id binds scope.BotID; cross-Bot bot_id -> 403; 900s guardrail enforced.
	if _, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:        "Cross-bot create",
		BotID:       botB.BotID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "nope",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("expected 403 FORBIDDEN for cross-Bot create, got %v", err)
	}
	if _, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:         "Too frequent",
		TriggerKind:  automation.TriggerCron,
		ScheduleExpr: strPtr("*/5 * * * *"),
		Prompt:       "too fast",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected 422 WORKFLOW_CLI_COMPLIANCE_VIOLATION for */5 on agy subscription, got %v", err)
	}
	if _, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:          "Parallel blocked",
		TriggerKind:   automation.TriggerCron,
		ScheduleExpr:  strPtr("*/15 * * * *"),
		OverlapPolicy: automation.OverlapParallel,
		Prompt:        "parallel disallowed",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected 422 WORKFLOW_CLI_COMPLIANCE_VIOLATION for parallel overlap on agy, got %v", err)
	}

	autoA, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:         "Bot A Patrol",
		TriggerKind:  automation.TriggerCron,
		ScheduleExpr: strPtr("*/15 * * * *"),
		Prompt:       "Inspect status",
	})
	if err != nil {
		t.Fatalf("InternalCreateAutomation(botA): %v", err)
	}
	if autoA.BotID != botA.BotID {
		t.Fatalf("expected auto-bound bot_id=%q, got %q", botA.BotID, autoA.BotID)
	}

	autoB, err := eng.InternalCreateAutomation(ctx, scopeB, automation.CreateAutomationInput{
		Name:        "Bot B Patrol",
		TriggerKind: automation.TriggerManual,
		Prompt:      "Inspect B",
	})
	if err != nil {
		t.Fatalf("InternalCreateAutomation(botB): %v", err)
	}

	// 3. List: defaults to scope.BotID; cross-Bot bot_id filter -> 403.
	pageA, err := eng.InternalListAutomations(ctx, scopeA, automation.ListAutomationsOptions{Limit: 20})
	if err != nil || len(pageA.Items) != 1 || pageA.Items[0].ID != autoA.ID {
		t.Fatalf("InternalListAutomations(botA) = (%+v, %v), want only autoA", pageA, err)
	}
	if _, err := eng.InternalListAutomations(ctx, scopeA, automation.ListAutomationsOptions{BotID: strPtr(botB.BotID)}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("expected 403 FORBIDDEN for cross-Bot list, got %v", err)
	}

	// 4. Run own automation and inspect runs + run detail.
	trigA, err := eng.InternalRunAutomation(ctx, scopeA, autoA.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual})
	if err != nil || !trigA.Accepted || trigA.AutomationRunID == nil {
		t.Fatalf("InternalRunAutomation(autoA) = (%+v, %v)", trigA, err)
	}
	runsA, err := eng.InternalListAutomationRuns(ctx, scopeA, autoA.ID, automation.ListAutomationRunsOptions{Limit: 10})
	if err != nil || len(runsA.Items) != 1 || runsA.Items[0].ID != *trigA.AutomationRunID {
		t.Fatalf("InternalListAutomationRuns(autoA) = (%+v, %v)", runsA, err)
	}
	runDetailA, err := eng.InternalGetAutomationRun(ctx, scopeA, autoA.ID, *trigA.AutomationRunID)
	if err != nil || runDetailA.OutputSummary == nil || *runDetailA.OutputSummary != "Bot A run complete." {
		t.Fatalf("InternalGetAutomationRun(autoA) = (%+v, %v)", runDetailA, err)
	}

	// 5. Cross-Bot access to autoA from scopeB -> 403 FORBIDDEN across all single-resource operations.
	if _, err := eng.InternalGetAutomation(ctx, scopeB, autoA.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-Bot GetAutomation = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalUpdateAutomation(ctx, scopeB, autoA.ID, automation.UpdateAutomationInput{
		ExpectedRevision: autoA.Revision,
		Name:             strPtr("Hijacked"),
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-Bot UpdateAutomation = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalRunAutomation(ctx, scopeB, autoA.ID, automation.TriggerAutomationInput{Source: ports.AutomationSourceManual}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-Bot RunAutomation = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalListAutomationRuns(ctx, scopeB, autoA.ID, automation.ListAutomationRunsOptions{}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-Bot ListAutomationRuns = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalGetAutomationRun(ctx, scopeB, autoA.ID, *trigA.AutomationRunID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-Bot GetAutomationRun = %v, want 403 FORBIDDEN", err)
	}
	if err := eng.InternalDeleteAutomation(ctx, scopeB, autoA.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-Bot DeleteAutomation = %v, want 403 FORBIDDEN", err)
	}

	// Cross-automation run_id lookup under own automation -> 404 RESOURCE_NOT_FOUND.
	if _, err := eng.InternalGetAutomationRun(ctx, scopeB, autoB.ID, *trigA.AutomationRunID); !errors.Is(err, errno.NotFound) {
		t.Fatalf("cross-automation run lookup = %v, want 404 RESOURCE_NOT_FOUND", err)
	}
	// Missing automation -> 404 RESOURCE_NOT_FOUND.
	if _, err := eng.InternalGetAutomation(ctx, scopeA, "auto_missing"); !errors.Is(err, errno.NotFound) {
		t.Fatalf("missing automation lookup = %v, want 404 RESOURCE_NOT_FOUND", err)
	}
}

func TestInternalAutomationAssociatedResourceACLEnforcement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	now := db.NowISO()

	botA := seedBotAndSession(t, db, "acl-bot-a", "native", nil, nil)
	botB := seedBotAndSession(t, db, "acl-bot-b", "native", nil, nil)

	projAllowed, wtAllowed, connAllowed := seedProjectWorktreeConnector(t, db, t.TempDir())
	projDenied, wtDenied, connDenied := seedProjectWorktreeConnector(t, db, t.TempDir())

	// Grant botA access only to projAllowed and connAllowed (+ whitelist peer_ok).
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      botA.BotID,
		ProjectID:  projAllowed,
		AccessRole: "member",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed bot_projects: %v", err)
	}
	if err := db.WriterQuery.ConnectorBotACL.WithContext(ctx).Create(&model.ConnectorBotACL{
		ConnectorID: connAllowed,
		BotID:       botA.BotID,
	}); err != nil {
		t.Fatalf("seed connector_bot_acl: %v", err)
	}
	if err := db.WriterQuery.ConnectorWhitelist.WithContext(ctx).Create(&model.ConnectorWhitelist{
		ConnectorID: connAllowed,
		PeerID:      "peer_ok",
		PeerKind:    "dm",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed connector_whitelist: %v", err)
	}

	// Seed a disabled connector with ACL granted to verify disabled connectors are rejected.
	connDisabled := constants.MustNewPrefixedID(constants.PrefixConnector)
	if err := db.WriterQuery.Connector.WithContext(ctx).Create(&model.Connector{
		ID:         connDisabled,
		Kind:       "feishu",
		Name:       "disabled-feishu",
		Enabled:    0,
		ConfigJSON: "{}",
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("seed disabled connector: %v", err)
	}
	if err := db.WriterQuery.ConnectorBotACL.WithContext(ctx).Create(&model.ConnectorBotACL{
		ConnectorID: connDisabled,
		BotID:       botA.BotID,
	}); err != nil {
		t.Fatalf("seed disabled connector acl: %v", err)
	}

	// Seed a GitHub connector in allowlist mode without botA in ACL.
	connGHAllowlist := constants.MustNewPrefixedID(constants.PrefixConnector)
	if err := db.WriterQuery.Connector.WithContext(ctx).Create(&model.Connector{
		ID:         connGHAllowlist,
		Kind:       "github",
		Name:       "gh-restricted",
		Enabled:    1,
		ConfigJSON: `{"mode":"allowlist"}`,
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("seed github allowlist connector: %v", err)
	}

	// Seed work items: owned by botA, shared with botA, and private to botB.
	itemOwn := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	itemShared := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	itemPrivateB := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	for _, wi := range []*model.WorkItem{
		{ID: itemOwn, OwnerBotID: botA.BotID, Title: "Own", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: itemShared, OwnerBotID: botB.BotID, Title: "Shared", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: itemPrivateB, OwnerBotID: botB.BotID, Title: "Private B", Status: "planned", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.WorkItem.WithContext(ctx).Create(wi); err != nil {
			t.Fatalf("seed work item %s: %v", wi.ID, err)
		}
	}
	if err := db.WriterQuery.WorkItemShare.WithContext(ctx).Create(&model.WorkItemShare{
		ItemID:      itemShared,
		BotID:       botA.BotID,
		AccessLevel: "read",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed work_item_share: %v", err)
	}

	eng, err := automation.NewAutomationEngine(db)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	scopeA := ports.CallerScope{RunID: "run_acl_a", SessionID: botA.SessionID, BotID: botA.BotID}

	// Authorized resources succeed on create.
	autoView, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:              "Authorized Automation",
		ProjectID:         &projAllowed,
		WorktreeID:        &wtAllowed,
		WorkItemID:        &itemShared,
		TargetConnectorID: &connAllowed,
		TargetPeerID:      strPtr("peer_ok"),
		TriggerKind:       automation.TriggerManual,
		Prompt:            "All authorized",
	})
	if err != nil {
		t.Fatalf("expected authorized InternalCreateAutomation to succeed, got %v", err)
	}

	// Unauthorized resource cases on create -> all return 403 FORBIDDEN.
	createForbiddenCases := []struct {
		name string
		in   automation.CreateAutomationInput
	}{
		{
			name: "unauthorized_project",
			in: automation.CreateAutomationInput{
				Name: "Bad Proj", ProjectID: &projDenied, TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
		{
			name: "unauthorized_worktree_without_project_id",
			in: automation.CreateAutomationInput{
				Name: "Bad WT", WorktreeID: &wtDenied, TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
		{
			name: "private_other_bot_work_item",
			in: automation.CreateAutomationInput{
				Name: "Bad Item", WorkItemID: &itemPrivateB, TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
		{
			name: "connector_without_bot_acl",
			in: automation.CreateAutomationInput{
				Name: "Bad Conn", TargetConnectorID: &connDenied, TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
		{
			name: "disabled_connector",
			in: automation.CreateAutomationInput{
				Name: "Disabled Conn", TargetConnectorID: &connDisabled, TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
		{
			name: "github_allowlist_connector_denied",
			in: automation.CreateAutomationInput{
				Name: "GH Allowlist", TargetConnectorID: &connGHAllowlist, TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
		{
			name: "non_whitelisted_peer",
			in: automation.CreateAutomationInput{
				Name: "Bad Peer", TargetConnectorID: &connAllowed, TargetPeerID: strPtr("peer_stranger"), TriggerKind: automation.TriggerManual, Prompt: "p",
			},
		},
	}
	for _, tc := range createForbiddenCases {
		t.Run("create_"+tc.name, func(t *testing.T) {
			if _, err := eng.InternalCreateAutomation(ctx, scopeA, tc.in); !errors.Is(err, errno.AuthForbidden) {
				t.Fatalf("%s: got %v, want 403 FORBIDDEN", tc.name, err)
			}
		})
	}

	// Bound run project scope cannot bind a different project even if bot_projects granted it.
	scopeBound := ports.CallerScope{RunID: "run_bound", SessionID: botA.SessionID, BotID: botA.BotID, ProjectID: &projDenied}
	if _, err := eng.InternalCreateAutomation(ctx, scopeBound, automation.CreateAutomationInput{
		Name: "Scope Mismatch", ProjectID: &projAllowed, TriggerKind: automation.TriggerManual, Prompt: "p",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("project-bound scope mismatch = %v, want 403 FORBIDDEN", err)
	}

	// Unauthorized resource updates on an owned automation -> 403 FORBIDDEN.
	updateForbiddenCases := []struct {
		name string
		in   automation.UpdateAutomationInput
	}{
		{
			name: "update_unauthorized_project",
			in:   automation.UpdateAutomationInput{ExpectedRevision: autoView.Revision, ProjectID: pack.PatchSet(projDenied)},
		},
		{
			name: "update_unauthorized_worktree",
			in:   automation.UpdateAutomationInput{ExpectedRevision: autoView.Revision, WorktreeID: pack.PatchSet(wtDenied)},
		},
		{
			name: "update_unauthorized_connector",
			in:   automation.UpdateAutomationInput{ExpectedRevision: autoView.Revision, TargetConnectorID: pack.PatchSet(connDenied)},
		},
		{
			name: "update_non_whitelisted_peer",
			in:   automation.UpdateAutomationInput{ExpectedRevision: autoView.Revision, TargetPeerID: pack.PatchSet("peer_stranger")},
		},
	}
	for _, tc := range updateForbiddenCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := eng.InternalUpdateAutomation(ctx, scopeA, autoView.ID, tc.in); !errors.Is(err, errno.AuthForbidden) {
				t.Fatalf("%s: got %v, want 403 FORBIDDEN", tc.name, err)
			}
		})
	}

	// Own work item also succeeds on create.
	if _, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:        "Own Item Automation",
		WorkItemID:  &itemOwn,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Own work item",
	}); err != nil {
		t.Fatalf("expected own work_item_id create to succeed, got %v", err)
	}
}

func TestInternalAutomationZeroBindingDefaultBotProjectVisibility(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	now := db.NowISO()

	botZero := seedBotAndSession(t, db, "default-open-bot", "native", nil, nil)
	botRestricted := seedBotAndSession(t, db, "restricted-bot", "native", nil, nil)
	botDefaultOwner := seedBotAndSession(t, db, "default-owner-bot", "native", nil, nil)

	projA, wtA, _ := seedProjectWorktreeConnector(t, db, t.TempDir())
	projB, wtB, _ := seedProjectWorktreeConnector(t, db, t.TempDir())

	// Seed an archived project and a project where botDefaultOwner is default_bot_id.
	projArchived := constants.MustNewPrefixedID(constants.PrefixProject)
	archivedAt := now
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID:         projArchived,
		Name:       "ArchivedProj",
		RootPath:   t.TempDir(),
		IsGitRepo:  1,
		ArchivedAt: &archivedAt,
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("seed archived project: %v", err)
	}
	if _, err := db.WriterQuery.Project.WithContext(ctx).
		Where(db.WriterQuery.Project.ID.Eq(projA)).
		UpdateSimple(db.WriterQuery.Project.DefaultBotID.Value(botDefaultOwner.BotID)); err != nil {
		t.Fatalf("set default_bot_id on projA: %v", err)
	}
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      botRestricted.BotID,
		ProjectID:  projA,
		AccessRole: "member",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed bot_projects grant: %v", err)
	}

	eng, err := automation.NewAutomationEngine(db)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	// (a) Zero-binding default Bot in Home Chat (scope.ProjectID == nil) can create
	// and update automations bound to any unarchived project or worktree.
	scopeZeroHome := ports.CallerScope{RunID: "run_zero", SessionID: botZero.SessionID, BotID: botZero.BotID}
	autoZero, err := eng.InternalCreateAutomation(ctx, scopeZeroHome, automation.CreateAutomationInput{
		Name:        "Zero Binding Create",
		ProjectID:   &projA,
		WorktreeID:  &wtA,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Inspect projA",
	})
	if err != nil {
		t.Fatalf("zero-binding default Bot create on unarchived project failed: %v", err)
	}
	if _, err := eng.InternalUpdateAutomation(ctx, scopeZeroHome, autoZero.ID, automation.UpdateAutomationInput{
		ExpectedRevision: autoZero.Revision,
		ProjectID:        pack.PatchSet(projB),
		WorktreeID:       pack.PatchSet(wtB),
	}); err != nil {
		t.Fatalf("zero-binding default Bot update to unarchived project/worktree failed: %v", err)
	}

	// (b) Zero-binding default Bot is still rejected (403) on archived projects.
	if _, err := eng.InternalCreateAutomation(ctx, scopeZeroHome, automation.CreateAutomationInput{
		Name:        "Zero Binding Archived",
		ProjectID:   &projArchived,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Blocked archived",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("zero-binding default Bot on archived project = %v, want 403 FORBIDDEN", err)
	}

	// (c) Restricted Bots (either bot_projects grant or default_bot_id on projA)
	// are strictly denied (403) on projB.
	scopeRestricted := ports.CallerScope{RunID: "run_res", SessionID: botRestricted.SessionID, BotID: botRestricted.BotID}
	if _, err := eng.InternalCreateAutomation(ctx, scopeRestricted, automation.CreateAutomationInput{
		Name:        "Restricted Cross Proj",
		ProjectID:   &projB,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Blocked projB",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("bot_projects-restricted Bot on projB = %v, want 403 FORBIDDEN", err)
	}
	scopeDefOwner := ports.CallerScope{RunID: "run_def", SessionID: botDefaultOwner.SessionID, BotID: botDefaultOwner.BotID}
	if _, err := eng.InternalCreateAutomation(ctx, scopeDefOwner, automation.CreateAutomationInput{
		Name:        "DefaultOwner Cross Proj",
		ProjectID:   &projB,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Blocked projB",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("default_bot_id-bound Bot on projB = %v, want 403 FORBIDDEN", err)
	}

	// (d) Run-scoped Bot locked to projA (even with zero bot_projects bindings)
	// is strictly denied (403) on projB while allowed on projA.
	scopeLockedA := ports.CallerScope{RunID: "run_lock_a", SessionID: botZero.SessionID, BotID: botZero.BotID, ProjectID: &projA}
	if _, err := eng.InternalCreateAutomation(ctx, scopeLockedA, automation.CreateAutomationInput{
		Name:        "Locked Scope ProjA",
		ProjectID:   &projA,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Allowed projA",
	}); err != nil {
		t.Fatalf("project-locked run scope on own projA failed: %v", err)
	}
	if _, err := eng.InternalCreateAutomation(ctx, scopeLockedA, automation.CreateAutomationInput{
		Name:        "Locked Scope ProjB",
		ProjectID:   &projB,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Blocked projB",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("project-locked run scope on projB = %v, want 403 FORBIDDEN", err)
	}
}

func TestInternalAutomationUpdateTOCTOUAndMergedFieldACLReverification(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	now := db.NowISO()

	botA := seedBotAndSession(t, db, "toctou-bot-a", "native", nil, nil)
	botB := seedBotAndSession(t, db, "toctou-bot-b", "native", nil, nil)
	projA, wtA, connAllowed := seedProjectWorktreeConnector(t, db, t.TempDir())
	projB, _, _ := seedProjectWorktreeConnector(t, db, t.TempDir())

	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      botA.BotID,
		ProjectID:  projA,
		AccessRole: "member",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed bot_projects projA: %v", err)
	}
	if err := db.WriterQuery.ConnectorBotACL.WithContext(ctx).Create(&model.ConnectorBotACL{
		ConnectorID: connAllowed,
		BotID:       botA.BotID,
	}); err != nil {
		t.Fatalf("seed connector_bot_acl: %v", err)
	}
	if err := db.WriterQuery.ConnectorWhitelist.WithContext(ctx).Create(&model.ConnectorWhitelist{
		ConnectorID: connAllowed,
		PeerID:      "peer_ok",
		PeerKind:    "dm",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed connector_whitelist: %v", err)
	}

	eng, err := automation.NewAutomationEngine(db)
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()
	scopeA := ports.CallerScope{RunID: "run_toctou_a", SessionID: botA.SessionID, BotID: botA.BotID}

	// 1. Concurrent double-PATCH TOCTOU regression: rev=1 sets target_peer_id="peer_stranger"
	// while rev=2 concurrently sets target_connector_id=connAllowed. Neither interleaving
	// may ever persist (connAllowed, peer_stranger).
	for iter := range 12 {
		autoView, cErr := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
			Name:        "TOCTOU Probe",
			TriggerKind: automation.TriggerManual,
			Prompt:      "probe",
		})
		if cErr != nil {
			t.Fatalf("iter %d create: %v", iter, cErr)
		}

		start := make(chan struct{})
		var (
			wg      sync.WaitGroup
			errPeer error
			errConn error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, errPeer = eng.InternalUpdateAutomation(ctx, scopeA, autoView.ID, automation.UpdateAutomationInput{
				ExpectedRevision: 1,
				TargetPeerID:     pack.PatchSet("peer_stranger"),
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, errConn = eng.InternalUpdateAutomation(ctx, scopeA, autoView.ID, automation.UpdateAutomationInput{
				ExpectedRevision:  2,
				TargetConnectorID: pack.PatchSet(connAllowed),
			})
		}()
		close(start)
		wg.Wait()

		if errPeer != nil {
			t.Fatalf("iter %d rev=1 peer patch unexpectedly failed: %v", iter, errPeer)
		}
		if !errors.Is(errConn, errno.RevisionConflict) && !errors.Is(errConn, errno.AuthForbidden) {
			t.Fatalf("iter %d rev=2 conn patch = %v, want 409 REVISION_CONFLICT or 403 FORBIDDEN", iter, errConn)
		}

		// Explicitly retrying rev=2 after rev=1 committed MUST deterministically return 403 FORBIDDEN.
		if _, rErr := eng.InternalUpdateAutomation(ctx, scopeA, autoView.ID, automation.UpdateAutomationInput{
			ExpectedRevision:  2,
			TargetConnectorID: pack.PatchSet(connAllowed),
		}); !errors.Is(rErr, errno.AuthForbidden) {
			t.Fatalf("iter %d follow-up rev=2 conn patch = %v, want 403 FORBIDDEN", iter, rErr)
		}

		loaded, gErr := eng.InternalGetAutomation(ctx, scopeA, autoView.ID)
		if gErr != nil {
			t.Fatalf("iter %d get automation: %v", iter, gErr)
		}
		if loaded.TargetConnectorID != nil && loaded.TargetPeerID != nil && *loaded.TargetPeerID == "peer_stranger" {
			t.Fatalf("iter %d TOCTOU bypass persisted forbidden (connector=%q, peer=%q)", iter, *loaded.TargetConnectorID, *loaded.TargetPeerID)
		}
	}

	// 2. Merged-field ACL re-verification when delivery_policy switches from "never"
	// to "always" after connector ACL is revoked, and when retained worktree_id loses project ACL.
	autoReverify, err := eng.InternalCreateAutomation(ctx, scopeA, automation.CreateAutomationInput{
		Name:              "Reverify Automation",
		ProjectID:         &projA,
		WorktreeID:        &wtA,
		DeliveryPolicy:    automation.DeliveryNever,
		TargetConnectorID: &connAllowed,
		TargetPeerID:      strPtr("peer_ok"),
		TriggerKind:       automation.TriggerManual,
		Prompt:            "reverify",
	})
	if err != nil {
		t.Fatalf("create reverify automation: %v", err)
	}
	if _, err := db.WriterQuery.ConnectorBotACL.WithContext(ctx).
		Where(db.WriterQuery.ConnectorBotACL.ConnectorID.Eq(connAllowed), db.WriterQuery.ConnectorBotACL.BotID.Eq(botA.BotID)).
		Delete(); err != nil {
		t.Fatalf("revoke connector_bot_acl: %v", err)
	}
	always := automation.DeliveryAlways
	if _, err := eng.InternalUpdateAutomation(ctx, scopeA, autoReverify.ID, automation.UpdateAutomationInput{
		ExpectedRevision: autoReverify.Revision,
		DeliveryPolicy:   &always,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("switching delivery_policy never->always with revoked connector ACL = %v, want 403 FORBIDDEN", err)
	}

	// Replace botA's project whitelist from projA to projB so retained wtA/projA are no longer authorized.
	if _, err := db.WriterQuery.BotProject.WithContext(ctx).
		Where(db.WriterQuery.BotProject.BotID.Eq(botA.BotID), db.WriterQuery.BotProject.ProjectID.Eq(projA)).
		Delete(); err != nil {
		t.Fatalf("revoke projA grant: %v", err)
	}
	if err := db.WriterQuery.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID:      botA.BotID,
		ProjectID:  projB,
		AccessRole: "member",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("grant projB: %v", err)
	}
	if _, err := eng.InternalUpdateAutomation(ctx, scopeA, autoReverify.ID, automation.UpdateAutomationInput{
		ExpectedRevision: autoReverify.Revision,
		Name:             strPtr("Retained Revoked Worktree"),
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("updating automation retaining revoked project/worktree = %v, want 403 FORBIDDEN", err)
	}

	// 3. Ownership transfer guard: after automations.bot_id transfers to botB,
	// botA's update and delete both fail with 403 FORBIDDEN.
	if _, err := db.WriterQuery.Automation.WithContext(ctx).
		Where(db.WriterQuery.Automation.ID.Eq(autoReverify.ID)).
		UpdateSimple(db.WriterQuery.Automation.BotID.Value(botB.BotID)); err != nil {
		t.Fatalf("transfer automation ownership to botB: %v", err)
	}
	if _, err := eng.InternalUpdateAutomation(ctx, scopeA, autoReverify.ID, automation.UpdateAutomationInput{
		ExpectedRevision: autoReverify.Revision,
		Name:             strPtr("Post-transfer Update"),
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("post-transfer update by former owner = %v, want 403 FORBIDDEN", err)
	}
	if err := eng.InternalDeleteAutomation(ctx, scopeA, autoReverify.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("post-transfer delete by former owner = %v, want 403 FORBIDDEN", err)
	}
}

func TestInternalCreateAutomationResolvesThreeSegmentParentCallIDSwarmScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	botA := seedBotAndSession(t, db, "auto-3seg-a", "native", nil, nil)
	botB := seedBotAndSession(t, db, "auto-3seg-b", "native", nil, nil)
	botC := seedBotAndSession(t, db, "auto-3seg-c", "native", nil, nil)

	eng, err := automation.NewAutomationEngine(db, automation.WithAutomationWorkspaceRoot(t.TempDir()))
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	defer eng.Close()

	now := db.NowISO()
	swarmID := "swm_3seg_auto_1"
	taskID := "stask_3seg_auto_1"
	if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   taskID,
		SwarmID:              swarmID,
		CoordinatorSessionID: botA.SessionID,
		Title:                "Three-segment automation scope task",
		Status:               "running",
		AssignedBotID:        &botA.BotID,
		AssignedSessionID:    &botA.SessionID,
		OriginBotID:          &botA.BotID,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed delegation_task: %v", err)
	}

	itemID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	if err := db.WriterQuery.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID:          itemID,
		OwnerBotID:  botA.BotID,
		SwarmTaskID: &taskID,
		Title:       "Swarm-linked work item for automation",
		Status:      "in_progress",
		Priority:    "p2",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed work_item: %v", err)
	}

	// Bot B joins the same Swarm solely via 3-segment sessions.parent_call_id ("swarm:<swarm_id>:<bot_id>").
	sameParent := "swarm:" + swarmID + ":" + botB.BotID
	sameSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:           sameSessID,
		SessionKind:  "project",
		BotID:        botB.BotID,
		HarnessID:    "native",
		Title:        "Bot B swarm peer session",
		ParentCallID: &sameParent,
		Revision:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed sameSessID: %v", err)
	}

	scopeSameSwarm := ports.CallerScope{
		RunID:     "run_3seg_b",
		SessionID: sameSessID,
		BotID:     botB.BotID,
	}
	if _, err := eng.InternalCreateAutomation(ctx, scopeSameSwarm, automation.CreateAutomationInput{
		Name:        "Same Swarm 3-Segment Auto",
		WorkItemID:  &itemID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Follow up swarm item",
	}); err != nil {
		t.Fatalf("InternalCreateAutomation with matching 3-segment parent_call_id failed: %v", err)
	}

	// Bot C with a foreign 3-segment swarm ID must be rejected with 403.
	otherParent := "swarm:swm_foreign_999:" + botC.BotID
	otherSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:           otherSessID,
		SessionKind:  "project",
		BotID:        botC.BotID,
		HarnessID:    "native",
		Title:        "Bot C foreign swarm session",
		ParentCallID: &otherParent,
		Revision:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("seed otherSessID: %v", err)
	}
	scopeOtherSwarm := ports.CallerScope{
		RunID:     "run_3seg_c",
		SessionID: otherSessID,
		BotID:     botC.BotID,
	}
	if _, err := eng.InternalCreateAutomation(ctx, scopeOtherSwarm, automation.CreateAutomationInput{
		Name:        "Foreign Swarm 3-Segment Auto",
		WorkItemID:  &itemID,
		TriggerKind: automation.TriggerManual,
		Prompt:      "Should be forbidden",
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("InternalCreateAutomation with foreign 3-segment parent_call_id = %v, want 403 auth.forbidden", err)
	}
}
