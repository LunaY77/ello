package session_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestSessionActiveRewindHydrationLifecycle(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessClaude),
		Title:     "Rewind Hydration Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Initially no active_rewind.
	initial, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil || initial.ActiveRewind != nil {
		t.Fatalf("expected nil initial active_rewind, got %+v err=%v", initial.ActiveRewind, err)
	}

	appendTurn(t, fx, sess.ID, "user", "turn 1", false)
	appendTurn(t, fx, sess.ID, "assistant", "reply 1", true)
	n3 := appendTurn(t, fx, sess.ID, "user", "turn 2 mistake", false)
	appendTurn(t, fx, sess.ID, "assistant", "reply 2 mistake", true)

	// 1. Rewind before n3 -> GetSession hydrates active_rewind across refreshes.
	rewound, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{
		BeforeNodeID: n3.NodeID,
		RevertFiles:  false,
	})
	if err != nil {
		t.Fatalf("RewindSession: %v", err)
	}
	hydrated, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after rewind: %v", err)
	}
	if hydrated.ActiveRewind == nil ||
		hydrated.ActiveRewind.RewindID != rewound.RewindID ||
		hydrated.ActiveRewind.DiscardedCount != 2 ||
		hydrated.ActiveRewind.CreatedAt == "" {
		t.Fatalf("unexpected hydrated active_rewind: %+v", hydrated.ActiveRewind)
	}

	// 2. RestoreSession clears active_rewind.
	if _, err := fx.svc.RestoreSession(ctx, sess.ID, session.RestoreRequest{RewindID: rewound.RewindID}); err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	afterRestore, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil || afterRestore.ActiveRewind != nil {
		t.Fatalf("expected active_rewind cleared after restore, got %+v err=%v", afterRestore.ActiveRewind, err)
	}

	// 3. Rewind again, then append a new turn moving active_head_node_id -> active_rewind becomes invalid/nil.
	if _, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{
		BeforeNodeID: n3.NodeID,
		RevertFiles:  false,
	}); err != nil {
		t.Fatalf("second RewindSession: %v", err)
	}
	appendTurn(t, fx, sess.ID, "user", "new divergent branch", false)
	afterNewMsg, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil || afterNewMsg.ActiveRewind != nil {
		t.Fatalf("expected active_rewind cleared after new turn supersedes head, got %+v err=%v", afterNewMsg.ActiveRewind, err)
	}
}

func TestSessionPromptPreviewFrozenPrefixAndAccounting(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sessClaude, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessClaude),
		Title:     "Frozen Claude Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession claude: %v", err)
	}
	sessNative, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessNative),
		Title:     "Native Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession native: %v", err)
	}

	frozenText := "System frozen prefix body with deterministic cache stability."
	frozenMeta := `{"version":1,"memory_generation":3,"frozen_at":"2026-12-30T10:00:00Z"}`
	syncedMeta := `{"memory_generation":2,"last_synced_at":"2026-12-30T10:01:00Z"}`
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		s := tx.Session
		_, uErr := s.WithContext(ctx).Where(s.ID.Eq(sessClaude.ID)).UpdateSimple(
			s.FrozenPromptText.Value(frozenText),
			s.FrozenPromptMetaJSON.Value(frozenMeta),
			s.LastSyncedContextMetaJSON.Value(syncedMeta),
		)
		return nil, uErr
	}); err != nil {
		t.Fatalf("seed frozen prompt fields: %v", err)
	}

	prevClaude, err := fx.svc.GetSessionPromptPreview(ctx, sessClaude.ID)
	if err != nil {
		t.Fatalf("GetSessionPromptPreview claude: %v", err)
	}
	if !prevClaude.PromptFrozen || prevClaude.FrozenPromptTokens <= 0 ||
		prevClaude.FrozenPromptText == nil || *prevClaude.FrozenPromptText != frozenText {
		t.Fatalf("expected frozen prompt fields populated, got frozen=%v tokens=%d text=%v",
			prevClaude.PromptFrozen, prevClaude.FrozenPromptTokens, prevClaude.FrozenPromptText)
	}
	if prevClaude.FrozenPromptMeta == nil || prevClaude.LastSyncedContextMeta == nil {
		t.Fatalf("expected frozen_prompt_meta and last_synced_context_meta hydrated, got %v / %v",
			prevClaude.FrozenPromptMeta, prevClaude.LastSyncedContextMeta)
	}
	if prevClaude.ReservedOutputTokens <= 0 || !prevClaude.ToolsIncludedInHarnessBase {
		t.Fatalf("expected reserved_output_tokens>0 and tools_included_in_harness_base=true for claude, got reserved=%d tools=%v",
			prevClaude.ReservedOutputTokens, prevClaude.ToolsIncludedInHarnessBase)
	}

	prevNative, err := fx.svc.GetSessionPromptPreview(ctx, sessNative.ID)
	if err != nil {
		t.Fatalf("GetSessionPromptPreview native: %v", err)
	}
	if prevNative.PromptFrozen || prevNative.ToolsIncludedInHarnessBase {
		t.Fatalf("expected unfrozen prompt and tools_included_in_harness_base=false for native, got frozen=%v tools=%v",
			prevNative.PromptFrozen, prevNative.ToolsIncludedInHarnessBase)
	}
}

func TestListSessionDelegationsTerminalParentAndPendingChildAsksCount(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	parentSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessNative), Title: "Lead Coordinator",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	now := fx.db.NowISO()
	workerSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	grandchildSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	swarmID := constants.MustNewPrefixedID(constants.PrefixSwarm)
	taskID := constants.MustNewPrefixedID("dt_")
	inbID := constants.MustNewPrefixedID(constants.PrefixInboxItem)

	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, s := range []*model.Session{
			{
				ID: workerSessID, SessionKind: "delegation", BotID: fx.botB,
				ParentSessionID: &parentSess.ID, HarnessID: "native", Title: "Level-1 Worker",
				Revision: 1, CreatedAt: now, UpdatedAt: now,
			},
			{
				ID: grandchildSessID, SessionKind: "delegation", BotID: fx.botB,
				ParentSessionID: &workerSessID, HarnessID: "native", Title: "Depth-2 Grandchild",
				Revision: 1, CreatedAt: now, UpdatedAt: now,
			},
		} {
			if cErr := tx.Session.WithContext(ctx).Create(s); cErr != nil {
				return nil, cErr
			}
		}
		if cErr := tx.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
			ID: taskID, SwarmID: swarmID, CoordinatorSessionID: parentSess.ID,
			Title: "Completed Level-1 Task", SpecJSON: "{}",
			AssignedBotID: &fx.botB, AssignedSessionID: &workerSessID,
			OriginBotID: &fx.botA, Status: "completed", MaxAttempts: 3, Depth: 1,
			Revision: 2, CreatedAt: now, UpdatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.InboxItem.WithContext(ctx).Create(&model.InboxItem{
			ID: inbID, Kind: "choice", BotID: fx.botB, SessionID: &grandchildSessID,
			Title: "二级待拍板事项", PayloadJSON: `{"question":"二级待拍板事项"}`,
			State: "pending", Revision: 1, CreatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed delegation tree: %v", err)
	}

	resp, err := fx.svc.ListSessionDelegations(ctx, parentSess.ID)
	if err != nil {
		t.Fatalf("ListSessionDelegations: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("expected 1 delegation item, got %d (%+v)", len(resp.Items), resp.Items)
	}
	got := resp.Items[0]
	if got.Status != "completed" {
		t.Fatalf("terminal delegation status reverted to %q, want completed", got.Status)
	}
	if got.PendingChildAsksCount != 1 {
		t.Fatalf("expected pending_child_asks_count=1, got %d", got.PendingChildAsksCount)
	}
}

func TestUsageServiceNonBlockingSlowQuotaProviderAndCaching(t *testing.T) {
	ctx := context.Background()
	unblock := make(chan struct{})
	var providerCalls atomic.Int32
	slowQuotaFn := func() *session.QuotaSnapshotForUsage {
		providerCalls.Add(1)
		<-unblock
		return &session.QuotaSnapshotForUsage{
			Buckets: []session.QuotaLimitBucket{
				{ID: "cached-bucket", Group: "agy", Label: "Cached", UsedPercent: 42},
			},
		}
	}

	fx := newTestFixture(t, nil, nil)
	usageSvc := session.NewUsageService(session.UsageOptions{
		DB:               fx.db,
		AgyQuotaProvider: slowQuotaFn,
		QuotaWaitBudget:  25 * time.Millisecond,
		QuotaCacheTTL:    5 * time.Minute,
	})
	t.Cleanup(func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	})

	// 1. Cold slow provider MUST NOT stall GetUsage past QuotaWaitBudget.
	start := time.Now()
	rep1, err := usageSvc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("GetUsage cold slow quota: %v", err)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("expected GetUsage bounded by QuotaWaitBudget (~25ms), took %s", elapsed)
	}
	if rep1 == nil || len(rep1.Limits) == 0 {
		t.Fatalf("expected base concurrency limits returned even when quota probe timed out")
	}

	// 2. Unblock background refresh and wait for cache population; subsequent call returns cached bucket without re-invoking provider.
	close(unblock)
	var foundCached bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rep2, err2 := usageSvc.GetUsage(ctx, session.UsageQuery{Window: session.UsageWindow7d})
		if err2 != nil {
			t.Fatalf("GetUsage cached: %v", err2)
		}
		for _, lim := range rep2.Limits {
			if lim.ID == "agy:cached-bucket" && lim.UsedPercent == 42 {
				foundCached = true
				break
			}
		}
		if foundCached {
			break
		}
		runtimeYield := make(chan struct{})
		close(runtimeYield)
		<-runtimeYield
	}
	if !foundCached {
		t.Fatalf("expected background-refreshed AGY quota bucket cached on subsequent GetUsage")
	}
	// Verify valid JSON marshaling and single-flight provider invocation count == 1.
	if calls := providerCalls.Load(); calls != 1 {
		t.Fatalf("expected single-flight cached provider calls=1, got %d", calls)
	}
	if raw, mErr := json.Marshal(rep1); mErr != nil || len(raw) == 0 {
		t.Fatalf("marshal usage report: %v", mErr)
	}
}
