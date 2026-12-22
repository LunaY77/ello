package orchestrate_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestInternalWorkflowBotScopeIsolationAndGuardrails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	botA := seedBotAndSession(t, db, "wf-bot-a", "agy", nil, nil)
	botB := seedBotAndSession(t, db, "wf-bot-b", "claude", nil, nil)

	eng, err := workflow.NewWorkflowEngine(
		db,
		workflow.WithWorkflowSpawner(func(_ context.Context, fn func()) { fn() }),
		workflow.WithWorkflowExecutor(stubExecutor{
			fn: func(_ context.Context, _ ports.WorkflowExecutionRequest) (ports.WorkflowExecutionOutcome, error) {
				return ports.WorkflowExecutionOutcome{Status: "completed", Summary: "Bot A run complete."}, nil
			},
		}),
		workflow.WithWorkflowAuthResolver(stubAuthResolver{
			modes: map[string]ports.AuthMode{
				"agy":    ports.AuthModeSubscription,
				"claude": ports.AuthModeAPIKey,
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()

	scopeA := ports.CallerScope{RunID: "run_a", SessionID: botA.SessionID, BotID: botA.BotID}
	scopeB := ports.CallerScope{RunID: "run_b", SessionID: botB.SessionID, BotID: botB.BotID}

	// 1. Constraints: omitted params return all 4 harnesses + caller's resolved harness;
	// explicit harness_id filters without conflict; cross-Bot bot_id -> 403 FORBIDDEN.
	allConstraints, err := eng.InternalGetWorkflowConstraints(ctx, scopeA, workflow.GetConstraintsOptions{})
	if err != nil {
		t.Fatalf("InternalGetWorkflowConstraints(): %v", err)
	}
	if len(allConstraints.Harnesses) != 4 || allConstraints.BotID == nil || *allConstraints.BotID != botA.BotID ||
		allConstraints.ResolvedHarnessID == nil || *allConstraints.ResolvedHarnessID != "agy" {
		t.Fatalf("unexpected default internal constraints: %+v", allConstraints)
	}
	claudeOnly, err := eng.InternalGetWorkflowConstraints(ctx, scopeA, workflow.GetConstraintsOptions{HarnessID: strPtr("claude")})
	if err != nil || len(claudeOnly.Harnesses) != 1 || claudeOnly.Harnesses[0].HarnessID != "claude" {
		t.Fatalf("InternalGetWorkflowConstraints(claude) = (%+v, %v), want single claude entry", claudeOnly, err)
	}
	if _, err := eng.InternalGetWorkflowConstraints(ctx, scopeA, workflow.GetConstraintsOptions{BotID: strPtr(botB.BotID)}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected 403 FORBIDDEN for cross-Bot constraints query, got %v", err)
	}

	// 2. Create: omitting bot_id binds scope.BotID; cross-Bot bot_id -> 403; 900s guardrail enforced.
	if _, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:        "Cross-bot create",
		BotID:       botB.BotID,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "nope",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected 403 FORBIDDEN for cross-Bot create, got %v", err)
	}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:         "Too frequent",
		TriggerKind:  workflow.WorkflowTriggerCron,
		ScheduleExpr: strPtr("*/5 * * * *"),
		Prompt:       "too fast",
	}); !errors.Is(err, errno.WorkflowCLIComplianceViolation) {
		t.Fatalf("expected 422 WORKFLOW_CLI_COMPLIANCE_VIOLATION for */5 on agy subscription, got %v", err)
	}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:          "Parallel blocked",
		TriggerKind:   workflow.WorkflowTriggerCron,
		ScheduleExpr:  strPtr("*/15 * * * *"),
		OverlapPolicy: workflow.WorkflowOverlapParallel,
		Prompt:        "parallel disallowed",
	}); !errors.Is(err, errno.WorkflowCLIComplianceViolation) {
		t.Fatalf("expected 422 WORKFLOW_CLI_COMPLIANCE_VIOLATION for parallel overlap on agy, got %v", err)
	}

	wfA, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:         "Bot A Patrol",
		TriggerKind:  workflow.WorkflowTriggerCron,
		ScheduleExpr: strPtr("*/15 * * * *"),
		Prompt:       "Inspect status",
	})
	if err != nil {
		t.Fatalf("InternalCreateWorkflow(botA): %v", err)
	}
	if wfA.BotID != botA.BotID {
		t.Fatalf("expected auto-bound bot_id=%q, got %q", botA.BotID, wfA.BotID)
	}

	wfB, err := eng.InternalCreateWorkflow(ctx, scopeB, workflow.CreateWorkflowInput{
		Name:        "Bot B Patrol",
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Inspect B",
	})
	if err != nil {
		t.Fatalf("InternalCreateWorkflow(botB): %v", err)
	}

	// 3. List: defaults to scope.BotID; cross-Bot bot_id filter -> 403.
	pageA, err := eng.InternalListWorkflows(ctx, scopeA, workflow.ListWorkflowsOptions{Limit: 20})
	if err != nil || len(pageA.Items) != 1 || pageA.Items[0].ID != wfA.ID {
		t.Fatalf("InternalListWorkflows(botA) = (%+v, %v), want only wfA", pageA, err)
	}
	if _, err := eng.InternalListWorkflows(ctx, scopeA, workflow.ListWorkflowsOptions{BotID: strPtr(botB.BotID)}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected 403 FORBIDDEN for cross-Bot list, got %v", err)
	}

	// 4. Run own workflow and inspect runs + run detail.
	trigA, err := eng.InternalRunWorkflow(ctx, scopeA, wfA.ID, workflow.TriggerWorkflowInput{Source: ports.WorkflowSourceManual})
	if err != nil || !trigA.Accepted || trigA.WorkflowRunID == nil {
		t.Fatalf("InternalRunWorkflow(wfA) = (%+v, %v)", trigA, err)
	}
	runsA, err := eng.InternalListWorkflowRuns(ctx, scopeA, wfA.ID, workflow.ListWorkflowRunsOptions{Limit: 10})
	if err != nil || len(runsA.Items) != 1 || runsA.Items[0].ID != *trigA.WorkflowRunID {
		t.Fatalf("InternalListWorkflowRuns(wfA) = (%+v, %v)", runsA, err)
	}
	runDetailA, err := eng.InternalGetWorkflowRun(ctx, scopeA, wfA.ID, *trigA.WorkflowRunID)
	if err != nil || runDetailA.OutputSummary == nil || *runDetailA.OutputSummary != "Bot A run complete." {
		t.Fatalf("InternalGetWorkflowRun(wfA) = (%+v, %v)", runDetailA, err)
	}

	// 5. Cross-Bot access to wfA from scopeB -> 403 FORBIDDEN across all single-resource operations.
	if _, err := eng.InternalGetWorkflow(ctx, scopeB, wfA.ID); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("cross-Bot GetWorkflow = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalUpdateWorkflow(ctx, scopeB, wfA.ID, workflow.UpdateWorkflowInput{
		ExpectedRevision: wfA.Revision,
		Name:             strPtr("Hijacked"),
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("cross-Bot UpdateWorkflow = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalRunWorkflow(ctx, scopeB, wfA.ID, workflow.TriggerWorkflowInput{Source: ports.WorkflowSourceManual}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("cross-Bot RunWorkflow = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalListWorkflowRuns(ctx, scopeB, wfA.ID, workflow.ListWorkflowRunsOptions{}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("cross-Bot ListWorkflowRuns = %v, want 403 FORBIDDEN", err)
	}
	if _, err := eng.InternalGetWorkflowRun(ctx, scopeB, wfA.ID, *trigA.WorkflowRunID); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("cross-Bot GetWorkflowRun = %v, want 403 FORBIDDEN", err)
	}
	if err := eng.InternalDeleteWorkflow(ctx, scopeB, wfA.ID); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("cross-Bot DeleteWorkflow = %v, want 403 FORBIDDEN", err)
	}

	// Cross-workflow run_id lookup under own workflow -> 404 RESOURCE_NOT_FOUND.
	if _, err := eng.InternalGetWorkflowRun(ctx, scopeB, wfB.ID, *trigA.WorkflowRunID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("cross-workflow run lookup = %v, want 404 RESOURCE_NOT_FOUND", err)
	}
	// Missing workflow -> 404 RESOURCE_NOT_FOUND.
	if _, err := eng.InternalGetWorkflow(ctx, scopeA, "wf_missing"); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("missing workflow lookup = %v, want 404 RESOURCE_NOT_FOUND", err)
	}
}

func TestInternalWorkflowAssociatedResourceACLEnforcement(t *testing.T) {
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

	eng, err := workflow.NewWorkflowEngine(db)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()

	scopeA := ports.CallerScope{RunID: "run_acl_a", SessionID: botA.SessionID, BotID: botA.BotID}

	// Authorized resources succeed on create.
	wf, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:              "Authorized WF",
		ProjectID:         &projAllowed,
		WorktreeID:        &wtAllowed,
		WorkItemID:        &itemShared,
		TargetConnectorID: &connAllowed,
		TargetPeerID:      strPtr("peer_ok"),
		TriggerKind:       workflow.WorkflowTriggerManual,
		Prompt:            "All authorized",
	})
	if err != nil {
		t.Fatalf("expected authorized InternalCreateWorkflow to succeed, got %v", err)
	}

	// Unauthorized resource cases on create -> all return 403 FORBIDDEN.
	createForbiddenCases := []struct {
		name string
		in   workflow.CreateWorkflowInput
	}{
		{
			name: "unauthorized_project",
			in: workflow.CreateWorkflowInput{
				Name: "Bad Proj", ProjectID: &projDenied, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
		{
			name: "unauthorized_worktree_without_project_id",
			in: workflow.CreateWorkflowInput{
				Name: "Bad WT", WorktreeID: &wtDenied, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
		{
			name: "private_other_bot_work_item",
			in: workflow.CreateWorkflowInput{
				Name: "Bad Item", WorkItemID: &itemPrivateB, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
		{
			name: "connector_without_bot_acl",
			in: workflow.CreateWorkflowInput{
				Name: "Bad Conn", TargetConnectorID: &connDenied, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
		{
			name: "disabled_connector",
			in: workflow.CreateWorkflowInput{
				Name: "Disabled Conn", TargetConnectorID: &connDisabled, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
		{
			name: "github_allowlist_connector_denied",
			in: workflow.CreateWorkflowInput{
				Name: "GH Allowlist", TargetConnectorID: &connGHAllowlist, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
		{
			name: "non_whitelisted_peer",
			in: workflow.CreateWorkflowInput{
				Name: "Bad Peer", TargetConnectorID: &connAllowed, TargetPeerID: strPtr("peer_stranger"), TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
			},
		},
	}
	for _, tc := range createForbiddenCases {
		t.Run("create_"+tc.name, func(t *testing.T) {
			if _, err := eng.InternalCreateWorkflow(ctx, scopeA, tc.in); !errors.Is(err, errno.Forbidden) {
				t.Fatalf("%s: got %v, want 403 FORBIDDEN", tc.name, err)
			}
		})
	}

	// Bound run project scope cannot bind a different project even if bot_projects granted it.
	scopeBound := ports.CallerScope{RunID: "run_bound", SessionID: botA.SessionID, BotID: botA.BotID, ProjectID: &projDenied}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeBound, workflow.CreateWorkflowInput{
		Name: "Scope Mismatch", ProjectID: &projAllowed, TriggerKind: workflow.WorkflowTriggerManual, Prompt: "p",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("project-bound scope mismatch = %v, want 403 FORBIDDEN", err)
	}

	// Unauthorized resource updates on an owned workflow -> 403 FORBIDDEN.
	updateForbiddenCases := []struct {
		name string
		in   workflow.UpdateWorkflowInput
	}{
		{
			name: "update_unauthorized_project",
			in:   workflow.UpdateWorkflowInput{ExpectedRevision: wf.Revision, SetProjectID: true, ProjectID: &projDenied},
		},
		{
			name: "update_unauthorized_worktree",
			in:   workflow.UpdateWorkflowInput{ExpectedRevision: wf.Revision, SetWorktreeID: true, WorktreeID: &wtDenied},
		},
		{
			name: "update_unauthorized_connector",
			in:   workflow.UpdateWorkflowInput{ExpectedRevision: wf.Revision, SetTargetConnectorID: true, TargetConnectorID: &connDenied},
		},
		{
			name: "update_non_whitelisted_peer",
			in:   workflow.UpdateWorkflowInput{ExpectedRevision: wf.Revision, SetTargetPeerID: true, TargetPeerID: strPtr("peer_stranger")},
		},
	}
	for _, tc := range updateForbiddenCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := eng.InternalUpdateWorkflow(ctx, scopeA, wf.ID, tc.in); !errors.Is(err, errno.Forbidden) {
				t.Fatalf("%s: got %v, want 403 FORBIDDEN", tc.name, err)
			}
		})
	}

	// Own work item also succeeds on create.
	if _, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:        "Own Item WF",
		WorkItemID:  &itemOwn,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Own work item",
	}); err != nil {
		t.Fatalf("expected own work_item_id create to succeed, got %v", err)
	}
}

func TestInternalWorkflowZeroBindingDefaultBotProjectVisibility(t *testing.T) {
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

	eng, err := workflow.NewWorkflowEngine(db)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()

	// (a) Zero-binding default Bot in Home Chat (scope.ProjectID == nil) can create
	// and update workflows bound to any unarchived project or worktree.
	scopeZeroHome := ports.CallerScope{RunID: "run_zero", SessionID: botZero.SessionID, BotID: botZero.BotID}
	wfZero, err := eng.InternalCreateWorkflow(ctx, scopeZeroHome, workflow.CreateWorkflowInput{
		Name:        "Zero Binding Create",
		ProjectID:   &projA,
		WorktreeID:  &wtA,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Inspect projA",
	})
	if err != nil {
		t.Fatalf("zero-binding default Bot create on unarchived project failed: %v", err)
	}
	if _, err := eng.InternalUpdateWorkflow(ctx, scopeZeroHome, wfZero.ID, workflow.UpdateWorkflowInput{
		ExpectedRevision: wfZero.Revision,
		SetProjectID:     true,
		ProjectID:        &projB,
		SetWorktreeID:    true,
		WorktreeID:       &wtB,
	}); err != nil {
		t.Fatalf("zero-binding default Bot update to unarchived project/worktree failed: %v", err)
	}

	// (b) Zero-binding default Bot is still rejected (403) on archived projects.
	if _, err := eng.InternalCreateWorkflow(ctx, scopeZeroHome, workflow.CreateWorkflowInput{
		Name:        "Zero Binding Archived",
		ProjectID:   &projArchived,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Blocked archived",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("zero-binding default Bot on archived project = %v, want 403 FORBIDDEN", err)
	}

	// (c) Restricted Bots (either bot_projects grant or default_bot_id on projA)
	// are strictly denied (403) on projB.
	scopeRestricted := ports.CallerScope{RunID: "run_res", SessionID: botRestricted.SessionID, BotID: botRestricted.BotID}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeRestricted, workflow.CreateWorkflowInput{
		Name:        "Restricted Cross Proj",
		ProjectID:   &projB,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Blocked projB",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("bot_projects-restricted Bot on projB = %v, want 403 FORBIDDEN", err)
	}
	scopeDefOwner := ports.CallerScope{RunID: "run_def", SessionID: botDefaultOwner.SessionID, BotID: botDefaultOwner.BotID}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeDefOwner, workflow.CreateWorkflowInput{
		Name:        "DefaultOwner Cross Proj",
		ProjectID:   &projB,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Blocked projB",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("default_bot_id-bound Bot on projB = %v, want 403 FORBIDDEN", err)
	}

	// (d) Run-scoped Bot locked to projA (even with zero bot_projects bindings)
	// is strictly denied (403) on projB while allowed on projA.
	scopeLockedA := ports.CallerScope{RunID: "run_lock_a", SessionID: botZero.SessionID, BotID: botZero.BotID, ProjectID: &projA}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeLockedA, workflow.CreateWorkflowInput{
		Name:        "Locked Scope ProjA",
		ProjectID:   &projA,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Allowed projA",
	}); err != nil {
		t.Fatalf("project-locked run scope on own projA failed: %v", err)
	}
	if _, err := eng.InternalCreateWorkflow(ctx, scopeLockedA, workflow.CreateWorkflowInput{
		Name:        "Locked Scope ProjB",
		ProjectID:   &projB,
		TriggerKind: workflow.WorkflowTriggerManual,
		Prompt:      "Blocked projB",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("project-locked run scope on projB = %v, want 403 FORBIDDEN", err)
	}
}

func TestInternalWorkflowUpdateTOCTOUAndMergedFieldACLReverification(t *testing.T) {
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

	eng, err := workflow.NewWorkflowEngine(db)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	defer eng.Close()
	scopeA := ports.CallerScope{RunID: "run_toctou_a", SessionID: botA.SessionID, BotID: botA.BotID}

	// 1. Concurrent double-PATCH TOCTOU regression: rev=1 sets target_peer_id="peer_stranger"
	// while rev=2 concurrently sets target_connector_id=connAllowed. Neither interleaving
	// may ever persist (connAllowed, peer_stranger).
	for iter := range 12 {
		wf, cErr := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
			Name:        "TOCTOU Probe",
			TriggerKind: workflow.WorkflowTriggerManual,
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
			_, errPeer = eng.InternalUpdateWorkflow(ctx, scopeA, wf.ID, workflow.UpdateWorkflowInput{
				ExpectedRevision: 1,
				SetTargetPeerID:  true,
				TargetPeerID:     strPtr("peer_stranger"),
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, errConn = eng.InternalUpdateWorkflow(ctx, scopeA, wf.ID, workflow.UpdateWorkflowInput{
				ExpectedRevision:     2,
				SetTargetConnectorID: true,
				TargetConnectorID:    &connAllowed,
			})
		}()
		close(start)
		wg.Wait()

		if errPeer != nil {
			t.Fatalf("iter %d rev=1 peer patch unexpectedly failed: %v", iter, errPeer)
		}
		if !errors.Is(errConn, errno.RevisionConflict) && !errors.Is(errConn, errno.Forbidden) {
			t.Fatalf("iter %d rev=2 conn patch = %v, want 409 REVISION_CONFLICT or 403 FORBIDDEN", iter, errConn)
		}

		// Explicitly retrying rev=2 after rev=1 committed MUST deterministically return 403 FORBIDDEN.
		if _, rErr := eng.InternalUpdateWorkflow(ctx, scopeA, wf.ID, workflow.UpdateWorkflowInput{
			ExpectedRevision:     2,
			SetTargetConnectorID: true,
			TargetConnectorID:    &connAllowed,
		}); !errors.Is(rErr, errno.Forbidden) {
			t.Fatalf("iter %d follow-up rev=2 conn patch = %v, want 403 FORBIDDEN", iter, rErr)
		}

		loaded, gErr := eng.InternalGetWorkflow(ctx, scopeA, wf.ID)
		if gErr != nil {
			t.Fatalf("iter %d get workflow: %v", iter, gErr)
		}
		if loaded.TargetConnectorID != nil && loaded.TargetPeerID != nil && *loaded.TargetPeerID == "peer_stranger" {
			t.Fatalf("iter %d TOCTOU bypass persisted forbidden (connector=%q, peer=%q)", iter, *loaded.TargetConnectorID, *loaded.TargetPeerID)
		}
	}

	// 2. Merged-field ACL re-verification when delivery_policy switches from "never"
	// to "always" after connector ACL is revoked, and when retained worktree_id loses project ACL.
	wfReverify, err := eng.InternalCreateWorkflow(ctx, scopeA, workflow.CreateWorkflowInput{
		Name:              "Reverify WF",
		ProjectID:         &projA,
		WorktreeID:        &wtA,
		DeliveryPolicy:    workflow.WorkflowDeliveryNever,
		TargetConnectorID: &connAllowed,
		TargetPeerID:      strPtr("peer_ok"),
		TriggerKind:       workflow.WorkflowTriggerManual,
		Prompt:            "reverify",
	})
	if err != nil {
		t.Fatalf("create reverify workflow: %v", err)
	}
	if _, err := db.WriterQuery.ConnectorBotACL.WithContext(ctx).
		Where(db.WriterQuery.ConnectorBotACL.ConnectorID.Eq(connAllowed), db.WriterQuery.ConnectorBotACL.BotID.Eq(botA.BotID)).
		Delete(); err != nil {
		t.Fatalf("revoke connector_bot_acl: %v", err)
	}
	always := workflow.WorkflowDeliveryAlways
	if _, err := eng.InternalUpdateWorkflow(ctx, scopeA, wfReverify.ID, workflow.UpdateWorkflowInput{
		ExpectedRevision: wfReverify.Revision,
		DeliveryPolicy:   &always,
	}); !errors.Is(err, errno.Forbidden) {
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
	if _, err := eng.InternalUpdateWorkflow(ctx, scopeA, wfReverify.ID, workflow.UpdateWorkflowInput{
		ExpectedRevision: wfReverify.Revision,
		Name:             strPtr("Retained Revoked Worktree"),
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("updating workflow retaining revoked project/worktree = %v, want 403 FORBIDDEN", err)
	}

	// 3. Ownership transfer guard: after workflows.bot_id transfers to botB,
	// botA's update and delete both fail with 403 FORBIDDEN.
	if _, err := db.WriterQuery.Workflow.WithContext(ctx).
		Where(db.WriterQuery.Workflow.ID.Eq(wfReverify.ID)).
		UpdateSimple(db.WriterQuery.Workflow.BotID.Value(botB.BotID)); err != nil {
		t.Fatalf("transfer workflow ownership to botB: %v", err)
	}
	if _, err := eng.InternalUpdateWorkflow(ctx, scopeA, wfReverify.ID, workflow.UpdateWorkflowInput{
		ExpectedRevision: wfReverify.Revision,
		Name:             strPtr("Post-transfer Update"),
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("post-transfer update by former owner = %v, want 403 FORBIDDEN", err)
	}
	if err := eng.InternalDeleteWorkflow(ctx, scopeA, wfReverify.ID); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("post-transfer delete by former owner = %v, want 403 FORBIDDEN", err)
	}
}
