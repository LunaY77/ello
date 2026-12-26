package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type fakeGitCheckpoint struct {
	mu          sync.Mutex
	counter     int
	restored    []string
	failRestore bool
}

func (f *fakeGitCheckpoint) CreateCheckpoint(_ context.Context, _, label string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counter++
	return label + "-ref", nil
}

func (f *fakeGitCheckpoint) RestoreCheckpoint(_ context.Context, _, checkpointRef string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRestore {
		return errors.New("simulated git restore failure")
	}
	f.restored = append(f.restored, checkpointRef)
	return nil
}

type testFixture struct {
	db     *dal.DBPair
	store  *journal.Store
	svc    *session.Service
	git    *fakeGitCheckpoint
	tmpDir string
	botA   string
	botB   string
	projID string
	wtID   string
	wtPath string
}

func newTestFixture(t *testing.T, runner scheduler.RunnerPort, quotaFn func() *session.QuotaSnapshotForUsage) *testFixture {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmpDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	botA := "bot_alpha"
	botB := "bot_beta"
	projID := "proj_main"
	wtID := "wt_main"
	wtPath := filepath.Join(tmpDir, "worktree-main")
	now := db.NowISO()

	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for _, b := range []*model.Bot{
			{
				ID: botA, Name: "Alpha", NameKey: "alpha", Enabled: 1,
				DefaultHarnessID: string(sse.HarnessClaude), DefaultModel: strPtr("claude-sonnet-4-6"),
				DefaultPermissionMode: "accept_edits", DefaultEffort: "medium",
				ComputerTarget: "local", WhoCanAsk: "owner_only",
				AllowedSkillsJSON: "[]",
				MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1,
				CreatedAt: now, UpdatedAt: now,
			},
			{
				ID: botB, Name: "Beta", NameKey: "beta", Enabled: 1,
				DefaultHarnessID: string(sse.HarnessCodex), DefaultModel: strPtr("gpt-5.4"),
				DefaultPermissionMode: "accept_edits", DefaultEffort: "medium",
				ComputerTarget: "local", WhoCanAsk: "owner_only",
				AllowedSkillsJSON: "[]",
				MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1,
				CreatedAt: now, UpdatedAt: now,
			},
		} {
			if err := tx.Bot.WithContext(ctx).Create(b); err != nil {
				return nil, err
			}
		}
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projID, Name: "Main Project", RootPath: tmpDir, HostID: "local",
			NestedReposJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Worktree.WithContext(ctx).Create(&model.Worktree{
			ID: wtID, ProjectID: projID, Path: wtPath, Branch: "dev",
			OwnerBotID: &botA, KanbanStatus: "in_progress", SleepState: "active",
			LinkedRefsJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}

	git := &fakeGitCheckpoint{}
	svc, err := session.NewService(session.Options{
		DB:               db,
		JournalStore:     store,
		Runner:           runner,
		GitCheckpoint:    git,
		ElloHome:         tmpDir,
		AgyQuotaProvider: quotaFn,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		svc.Bus().Close()
	})

	return &testFixture{
		db: db, store: store, svc: svc, git: git, tmpDir: tmpDir,
		botA: botA, botB: botB, projID: projID, wtID: wtID, wtPath: wtPath,
	}
}

func strPtr(s string) *string                   { return &s }
func boolPtr(b bool) *bool                      { return &b }
func harnessPtr(h sse.HarnessID) *sse.HarnessID { return &h }

func textSegments(s string) []session.MessageSegment {
	return []session.MessageSegment{{Type: "text", Text: s}}
}

func appendTurn(t *testing.T, fx *testFixture, sessID, role string, content any, hasFiles bool) *model.SessionNode {
	t.Helper()
	n, err := fx.svc.Journal().AppendItem(context.Background(), sessjournal.AppendItemParams{
		SessionID:      sessID,
		Role:           role,
		Content:        content,
		HasFileChanges: hasFiles,
	})
	if err != nil {
		t.Fatalf("AppendItem(%s, %s): %v", sessID, role, err)
	}
	return n
}

func TestSessionCRUDAndPagination(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	// Create with Idempotency-Key replay & conflict check.
	created, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:      fx.botA,
		ProjectID:  &fx.projID,
		WorktreeID: &fx.wtID,
		HarnessID:  harnessPtr(sse.HarnessClaude),
		Title:      "Initial Architecture",
	}, "idem-create-1")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if created.ID == "" || created.Revision != 1 || created.HarnessID != string(sse.HarnessClaude) {
		t.Fatalf("unexpected created session: %+v", created)
	}

	replayed, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:      fx.botA,
		ProjectID:  &fx.projID,
		WorktreeID: &fx.wtID,
		HarnessID:  harnessPtr(sse.HarnessClaude),
		Title:      "Initial Architecture",
	}, "idem-create-1")
	if err != nil {
		t.Fatalf("CreateSession idempotent replay: %v", err)
	}
	if replayed.ID != created.ID {
		t.Fatalf("expected idempotent replay ID %s, got %s", created.ID, replayed.ID)
	}

	if _, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botB,
		HarnessID: harnessPtr(sse.HarnessCodex),
		Title:     "Different Payload",
	}, "idem-create-1"); !errors.Is(err, errno.IdempotencyConflict) {
		t.Fatalf("expected IdempotencyConflict, got %v", err)
	}

	// GetSession.
	got, err := fx.svc.GetSession(ctx, created.ID)
	if err != nil || got.ID != created.ID || got.Title != "Initial Architecture" {
		t.Fatalf("GetSession mismatch: got=%+v err=%v", got, err)
	}

	// PatchSession with optimistic lock conflict & success.
	if _, err := fx.svc.PatchSession(ctx, created.ID, session.PatchRequest{
		ExpectedRevision: 99,
		Title:            session.OptionalField[string]{Set: true, Value: strPtr("Stale Update")},
	}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict, got %v", err)
	}

	patched, err := fx.svc.PatchSession(ctx, created.ID, session.PatchRequest{
		ExpectedRevision: 1,
		Title:            session.OptionalField[string]{Set: true, Value: strPtr("Refined Architecture")},
		Pinned:           session.OptionalField[bool]{Set: true, Value: boolPtr(true)},
	})
	if err != nil {
		t.Fatalf("PatchSession: %v", err)
	}
	if patched.Revision != 2 || !patched.Pinned || patched.Title != "Refined Architecture" {
		t.Fatalf("unexpected patched session: %+v", patched)
	}

	// ListSessions keyset cursor pagination & tampered cursor rejection.
	second, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Second Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession second: %v", err)
	}
	page1, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Limit: 1})
	if err != nil {
		t.Fatalf("ListSessions page1: %v", err)
	}
	if len(page1.Items) != 1 || page1.NextCursor == nil {
		t.Fatalf("expected 1 item + next cursor, got %+v", page1)
	}
	page2, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Limit: 1, Cursor: *page1.NextCursor})
	if err != nil {
		t.Fatalf("ListSessions page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.Items[0].ID == page1.Items[0].ID {
		t.Fatalf("unexpected page2 items: %+v", page2)
	}
	if _, err := fx.svc.ListSessions(ctx, session.ListRequest{Cursor: "not-valid-base64!!!"}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidCursor, got %v", err)
	}

	// P1-3 #5: ListSessions includes home sessions by default (IncludeHome == nil),
	// and hides them only when IncludeHome is explicitly false.
	homeSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, SessionKind: session.KindHome, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Home Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession home: %v", err)
	}
	defaultList, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Limit: 20})
	if err != nil {
		t.Fatalf("ListSessions default: %v", err)
	}
	foundHome := false
	for _, it := range defaultList.Items {
		if it.ID == homeSess.ID {
			foundHome = true
		}
	}
	if !foundHome {
		t.Fatalf("expected default ListSessions to include home session %s", homeSess.ID)
	}
	noHomeList, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, IncludeHome: boolPtr(false), Limit: 20})
	if err != nil {
		t.Fatalf("ListSessions IncludeHome=false: %v", err)
	}
	for _, it := range noHomeList.Items {
		if it.ID == homeSess.ID {
			t.Fatalf("expected IncludeHome=false to exclude home session %s", homeSess.ID)
		}
	}

	// P1-2 presenter: BuildCLIResumeCommand must reject '-' option injection.
	badRef := "--dangerously-skip-permissions"
	if cmd := session.BuildCLIResumeCommand(string(sse.HarnessClaude), &badRef, false); cmd != nil {
		t.Fatalf("expected nil resume command for '-' prefixed harness_ref, got %q", *cmd)
	}
	goodRef := "sess_abc_123"
	if cmd := session.BuildCLIResumeCommand(string(sse.HarnessClaude), &goodRef, false); cmd == nil || *cmd != "claude --resume=sess_abc_123" {
		t.Fatalf("unexpected safe Claude resume command: %v", cmd)
	}

	// Verify change_events outbox persisted session events.
	var evCount int64
	if err := fx.db.ReaderDB.Model(&model.ChangeEvent{}).Where("entity = ? AND entity_id = ?", "session", created.ID).Count(&evCount).Error; err != nil {
		t.Fatalf("count change_events: %v", err)
	}
	if evCount < 2 {
		t.Fatalf("expected >=2 session change_events, got %d", evCount)
	}

	// DeleteSession.
	if err := fx.svc.DeleteSession(ctx, second.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := fx.svc.GetSession(ctx, second.ID); !errors.Is(err, errno.NotFound) {
		t.Fatalf("expected ResourceNotFound after delete, got %v", err)
	}
}

func TestSessionRecordsPaginationAndActiveFilter(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude), Title: "Records Test",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Append 4 real JSONL v4 nodes via JournalCoordinator.
	n1 := appendTurn(t, fx, sess.ID, "user", "first prompt", false)
	n2 := appendTurn(t, fx, sess.ID, "assistant", "first answer", true)
	appendTurn(t, fx, sess.ID, "user", "second prompt", false)
	appendTurn(t, fx, sess.ID, "assistant", "second answer", false)

	// Paginated random ReadAt via ListRecords (branch=active MUST exclude seq=0 session.created).
	p1, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 3, Branch: session.RecordBranchActive})
	if err != nil {
		t.Fatalf("ListRecords p1: %v", err)
	}
	if len(p1.Items) != 3 || !p1.HasMore || p1.NextCursor == nil {
		t.Fatalf("unexpected records p1: len=%d hasMore=%v next=%v", len(p1.Items), p1.HasMore, p1.NextCursor)
	}
	if p1.Items[0].Kind == "session.created" || p1.Items[0].Seq == 0 {
		t.Fatalf("branch=active leaked seq=0 session.created metadata row: %+v", p1.Items[0])
	}
	if p1.Items[0].NodeID != n1.NodeID || p1.Items[1].NodeID != n2.NodeID {
		t.Fatalf("unexpected p1 nodes: %s, %s", p1.Items[0].NodeID, p1.Items[1].NodeID)
	}
	if !p1.Items[0].HasFileChangesAfter {
		t.Fatalf("expected n1.HasFileChangesAfter=true because n2 has file changes")
	}
	p2, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 3, Cursor: *p1.NextCursor, Branch: session.RecordBranchActive})
	if err != nil {
		t.Fatalf("ListRecords p2: %v", err)
	}
	if len(p2.Items) != 1 {
		t.Fatalf("expected 1 remaining item on page 2, got %d", len(p2.Items))
	}

	if _, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Cursor: "invalid-seq-cursor"}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidCursor, got %v", err)
	}
}

func TestSessionBotOffersLifecycle(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	offer, err := fx.svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name: "qa-reviewer",
		Role: "Automated QA",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer: %v", err)
	}
	if offer.OfferID == "" || offer.Status != session.BotOfferPending {
		t.Fatalf("unexpected offer: %+v", offer)
	}

	// ResolveBotOffer dismiss & invalid status rejection.
	resolved, err := fx.svc.ResolveBotOffer(ctx, sess.ID, offer.OfferID, session.ResolveBotOfferRequest{
		Status: session.BotOfferDismissed,
	})
	if err != nil {
		t.Fatalf("ResolveBotOffer: %v", err)
	}
	if resolved.Status != session.BotOfferDismissed || resolved.NodeID == "" {
		t.Fatalf("expected dismissed with node_id, got %+v", resolved)
	}
	if _, err := fx.svc.ResolveBotOffer(ctx, sess.ID, offer.OfferID, session.ResolveBotOfferRequest{
		Status: session.BotOfferStatus("invalid_status"),
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for unknown offer status, got %v", err)
	}

	// Verify antigravity alias normalization (maps to agy) and targeted project lookup.
	agyAlias := sse.HarnessID("antigravity")
	offerAgy, err := fx.svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name:             "AGY Helper",
		Role:             "Research assistant",
		DefaultHarnessID: &agyAlias,
		ProjectIDs:       []string{fx.projID, "unmatched_ref"},
	})
	if err != nil {
		t.Fatalf("CreateBotOffer(antigravity): %v", err)
	}
	if offerAgy.Proposal.DefaultHarnessID != sse.HarnessAgy {
		t.Fatalf("expected antigravity alias normalized to agy, got %+v", offerAgy.Proposal)
	}
	if len(offerAgy.Proposal.ProjectIDs) != 2 || offerAgy.Proposal.ProjectIDs[0] != fx.projID || offerAgy.Proposal.ProjectIDs[1] != "unmatched_ref" {
		t.Fatalf("unexpected resolved ProjectIDs: %+v", offerAgy.Proposal.ProjectIDs)
	}

	// Verify inherited AGY proposer bot harness is preserved on offer proposals.
	now := fx.db.NowISO()
	const botAGY = "bot_agy_proposer"
	if err := fx.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botAGY, Name: "AGY Proposer", NameKey: "agy proposer", Enabled: 1,
			DefaultHarnessID: string(sse.HarnessAgy), DefaultPermissionMode: "accept_edits",
			DefaultEffort: "medium", ComputerTarget: "local", WhoCanAsk: "owner_only",
			AllowedSkillsJSON: "[]",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed AGY proposer bot: %v", err)
	}
	agySess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: botAGY, HarnessID: harnessPtr(sse.HarnessAgy),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession(agy): %v", err)
	}
	offerInheritedAGY, err := fx.svc.CreateBotOffer(ctx, agySess.ID, botAGY, nil, session.BotCreateOfferRequest{
		Name: "AGY Inherited Helper",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer(inherited agy): %v", err)
	}
	if offerInheritedAGY.Proposal.DefaultHarnessID != sse.HarnessAgy {
		t.Fatalf("expected inherited AGY offer harness, got %+v", offerInheritedAGY.Proposal)
	}

	// Verify permission mode "inherit" is accepted to match CLI/Bot service contract.
	offerInherit, err := fx.svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name:                  "Inherit Bot",
		DefaultPermissionMode: "inherit",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer(inherit): %v", err)
	}
	if offerInherit.Proposal.DefaultPermissionMode != "inherit" {
		t.Fatalf("expected DefaultPermissionMode=inherit, got %q", offerInherit.Proposal.DefaultPermissionMode)
	}

	// Verify forbidden bot name characters and Unicode control/format/separator chars are rejected.
	for _, badName := range []string{"bad/slash", `bad\back`, "bad`tick", "bad[br]", "bad<lt>", "bad\x00ctrl", "bad\u200bzero", "bad\u2028sep"} {
		if _, err := fx.svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
			Name: badName,
		}); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("CreateBotOffer(%q) = %v, want InvalidBotName", badName, err)
		}
	}
}

func TestSessionForkBranchesPromoteAndSideChatMerge(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	root, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessClaude), Title: "Main Thread",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	n1 := appendTurn(t, fx, root.ID, "user", "design plan", false)
	appendTurn(t, fx, root.ID, "assistant", "initial plan", false)

	// ForkSession (btw side-chat + branch).
	btwFork, err := fx.svc.ForkSession(ctx, root.ID, session.ForkRequest{
		UpToNodeID: &n1.NodeID,
		Mode:       session.ForkModeBtw,
		Title:      strPtr("Side Question"),
	})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}
	if btwFork.Session.SessionKind != session.KindBtw || btwFork.CopiedNodes < 1 {
		t.Fatalf("unexpected btw fork: %+v", btwFork)
	}

	branchFork, err := fx.svc.ForkSession(ctx, root.ID, session.ForkRequest{
		UpToNodeID: &n1.NodeID,
		Mode:       session.ForkModeBranch,
		Title:      strPtr("Alt Branch"),
	})
	if err != nil {
		t.Fatalf("ForkSession branch: %v", err)
	}

	// ListBranches returns grouped siblings with accurate current_index.
	branches, err := fx.svc.ListBranches(ctx, branchFork.Session.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	if branches.RootSessionID != root.ID || len(branches.Groups) == 0 {
		t.Fatalf("unexpected branches: %+v", branches)
	}

	// Add side-chat turns and test MergeSideChat.
	appendTurn(t, fx, btwFork.Session.ID, "user", "check edge case", false)
	appendTurn(t, fx, btwFork.Session.ID, "assistant", "edge case verified", false)
	merged, err := fx.svc.MergeSideChat(ctx, root.ID, btwFork.Session.ID, session.MergeSideChatRequest{
		Mode: sessjournal.SideChatMergeSummary,
	})
	if err != nil {
		t.Fatalf("MergeSideChat: %v", err)
	}
	if merged.MainSessionID != root.ID || !merged.KVCachePreserved || merged.TurnsMerged < 1 {
		t.Fatalf("unexpected merge result: %+v", merged)
	}

	// PromoteSession turns a side-chat into a standalone project session.
	btw2, err := fx.svc.ForkSession(ctx, root.ID, session.ForkRequest{
		UpToNodeID: &n1.NodeID, Mode: session.ForkModeBtw,
	})
	if err != nil {
		t.Fatalf("ForkSession btw2: %v", err)
	}
	promoted, err := fx.svc.PromoteSession(ctx, btw2.Session.ID, session.PromoteSessionRequest{
		Title: strPtr("Promoted Main Thread"),
	})
	if err != nil {
		t.Fatalf("PromoteSession: %v", err)
	}
	if promoted.SessionKind != session.KindProject || promoted.Title != "Promoted Main Thread" {
		t.Fatalf("unexpected promoted session: %+v", promoted)
	}
}

func TestBtwForkAnchorMetadataOverridesAndBranchBoundary(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	root, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessClaude), Title: "Parent Architecture",
		ModelOverride: strPtr("claude-opus-4-6"),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	n1 := appendTurn(t, fx, root.ID, "user", "## Retry Policy\nInspect exponential backoff settings.", false)
	n2 := appendTurn(t, fx, root.ID, "assistant", "**Backoff** uses jittered intervals.\nSecond line omitted.", false)

	// Fork btw anchored at n2 with independent lightweight model/effort/fast overrides.
	btwFork, err := fx.svc.ForkSession(ctx, root.ID, session.ForkRequest{
		UpToNodeID:     &n2.NodeID,
		Mode:           session.ForkModeBtw,
		Title:          strPtr("Backoff side check"),
		ModelOverride:  strPtr("claude-haiku-4-5"),
		EffortOverride: strPtr("low"),
		FastOverride:   boolPtr(true),
	})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}
	if btwFork.Session.Overrides.Model == nil || *btwFork.Session.Overrides.Model != "claude-haiku-4-5" {
		t.Fatalf("expected side model override claude-haiku-4-5, got %+v", btwFork.Session.Overrides)
	}
	if btwFork.Session.Overrides.Effort == nil || *btwFork.Session.Overrides.Effort != "low" {
		t.Fatalf("expected side effort override low, got %+v", btwFork.Session.Overrides)
	}
	if btwFork.Session.Overrides.Fast == nil || !*btwFork.Session.Overrides.Fast {
		t.Fatalf("expected side fast override true, got %+v", btwFork.Session.Overrides)
	}

	// Verify parent session overrides remain completely untouched and SideChatSummary carries fork_anchor_seq + origin_snippet.
	parentView, err := fx.svc.GetSession(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetSession parent: %v", err)
	}
	if parentView.Overrides.Model == nil || *parentView.Overrides.Model != "claude-opus-4-6" {
		t.Fatalf("parent session model override was polluted: %+v", parentView.Overrides)
	}
	if len(parentView.SideChats) != 1 {
		t.Fatalf("expected 1 side chat summary, got %d", len(parentView.SideChats))
	}
	sc := parentView.SideChats[0]
	if sc.ForkedAtNodeID == nil || *sc.ForkedAtNodeID != n2.NodeID {
		t.Fatalf("expected forked_at_node_id=%s, got %+v", n2.NodeID, sc.ForkedAtNodeID)
	}
	if sc.ForkAnchorSeq == nil || *sc.ForkAnchorSeq != n2.Seq {
		t.Fatalf("expected fork_anchor_seq=%d, got %+v", n2.Seq, sc.ForkAnchorSeq)
	}
	if sc.OriginSnippet == nil || *sc.OriginSnippet != "Backoff uses jittered intervals." {
		t.Fatalf("expected clean first-line origin_snippet, got %+v", sc.OriginSnippet)
	}
	_ = n1

	// Verify btw.branch_boundary notice exists in the forked journal and MergeSideChat merges ONLY post-boundary turns.
	_, btwRecs, err := fx.svc.Journal().ReadActiveRecords(ctx, btwFork.Session.ID)
	if err != nil {
		t.Fatalf("ReadActiveRecords btw: %v", err)
	}
	foundBoundary := false
	for _, rec := range btwRecs {
		if rec != nil && rec.Kind == journal.KindSystemNotice && strings.Contains(string(rec.Data), sessjournal.BtwBranchBoundaryNoticeCode) {
			foundBoundary = true
			if !strings.Contains(string(rec.Data), "[Branch Boundary]") || !strings.Contains(string(rec.Data), root.ID) {
				t.Fatalf("unexpected boundary notice payload: %s", string(rec.Data))
			}
		}
	}
	if !foundBoundary {
		t.Fatalf("expected persisted btw.branch_boundary notice in forked btw journal")
	}

	appendTurn(t, fx, btwFork.Session.ID, "user", "Is jitter bounded?", false)
	appendTurn(t, fx, btwFork.Session.ID, "assistant", "Yes, capped at 30s.", false)

	merged, err := fx.svc.MergeSideChat(ctx, root.ID, btwFork.Session.ID, session.MergeSideChatRequest{
		Mode: sessjournal.SideChatMergeSummary,
	})
	if err != nil {
		t.Fatalf("MergeSideChat: %v", err)
	}
	if merged.TurnsMerged != 2 {
		t.Fatalf("expected exactly 2 post-boundary side turns merged, got %d (summary=%q)", merged.TurnsMerged, merged.Summary)
	}
	if strings.Contains(merged.Summary, "Inspect exponential backoff") {
		t.Fatalf("merged summary leaked parent history before branch boundary: %q", merged.Summary)
	}
	if !strings.Contains(merged.Summary, "Is jitter bounded?") || !strings.Contains(merged.Summary, "Yes, capped at 30s.") {
		t.Fatalf("merged summary missing side Q&A: %q", merged.Summary)
	}
}

func TestSessionRewindAndRestore(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	n1 := appendTurn(t, fx, sess.ID, "user", "step 1", false)
	n2 := appendTurn(t, fx, sess.ID, "assistant", "step 1 reply", true)
	n3, err := fx.svc.Journal().AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID:        sess.ID,
		Role:             "user",
		Content:          "step 2 mistake",
		GitCheckpointRef: strPtr("git_chk_before_step2"),
	})
	if err != nil {
		t.Fatalf("append n3: %v", err)
	}
	appendTurn(t, fx, sess.ID, "assistant", "step 2 bad edit", true)

	// Dual-mode non-destructive RewindSession before n3 (discarding n3..n4, keeping n1..n2).
	rewound, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{
		BeforeNodeID: n3.NodeID,
		RevertFiles:  true,
	})
	if err != nil {
		t.Fatalf("RewindSession: %v", err)
	}
	if rewound.RewindID == "" || rewound.DiscardedCount != 2 || rewound.PrefillText != "step 2 mistake" {
		t.Fatalf("unexpected rewind response: %+v", rewound)
	}
	if rewound.NewHeadNodeID == nil || *rewound.NewHeadNodeID != n2.NodeID {
		t.Fatalf("expected new head %s, got %v", n2.NodeID, rewound.NewHeadNodeID)
	}
	// Active view should now contain n1 + n2 (2 nodes, excluding seq=0 session.created).
	activeRecs, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 10, Branch: session.RecordBranchActive})
	if err != nil {
		t.Fatalf("ListRecords active after rewind: %v", err)
	}
	if len(activeRecs.Items) != 2 || activeRecs.Items[0].NodeID != n1.NodeID || activeRecs.Items[1].NodeID != n2.NodeID {
		t.Fatalf("expected 2 active items (n1+n2) after rewind, got %d", len(activeRecs.Items))
	}

	// Atomic RestoreSession using rewind_id + reject double restore.
	restored, err := fx.svc.RestoreSession(ctx, sess.ID, session.RestoreRequest{
		RewindID: rewound.RewindID,
	})
	if err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	if restored.RestoredHeadNodeID == "" || restored.RewindID != rewound.RewindID {
		t.Fatalf("unexpected restore response: %+v", restored)
	}
	if _, err := fx.svc.RestoreSession(ctx, sess.ID, session.RestoreRequest{
		RewindID: rewound.RewindID,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict on second RestoreSession, got %v", err)
	}
}

// TestRunLifecycleRecordsActiveBranchRewindAndRestore verifies that run.started
// and run.ended are persisted on the active branch DAG so default branch=active
// queries return them in chronological order, Rewind discards them atomically
// without leaking stale lifecycle records, and Restore brings them back intact
// while keeping rewind.applied / rewind.restored off-branch.
func TestRunLifecycleRecordsActiveBranchRewindAndRestore(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessAgy),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	run1 := "run_dag_1"
	run2 := "run_dag_2"
	nowRun := fx.db.NowISO()
	for _, rid := range []string{run1, run2} {
		if err := fx.db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
			ID: rid, SessionID: sess.ID, BotID: fx.botA, HarnessID: string(sse.HarnessAgy),
			Status: "completed", TriggerKind: "user", CreatedAt: nowRun,
		}); err != nil {
			t.Fatalf("seed run %s: %v", rid, err)
		}
	}
	u1, err := fx.svc.Journal().AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sess.ID, Role: "user", Content: "turn 1", RunID: &run1,
	})
	if err != nil {
		t.Fatalf("append u1: %v", err)
	}
	s1, err := fx.svc.Journal().AppendRunLifecycleRecord(ctx, sess.ID, journal.KindRunStarted, &run1, map[string]any{
		"run_id": run1, "at": "2026-12-18T05:00:00.000Z",
	})
	if err != nil {
		t.Fatalf("append run1.started: %v", err)
	}
	a1, err := fx.svc.Journal().AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sess.ID, Role: "assistant", Content: "reply 1", RunID: &run1,
	})
	if err != nil {
		t.Fatalf("append a1: %v", err)
	}
	e1, err := fx.svc.Journal().AppendRunLifecycleRecord(ctx, sess.ID, journal.KindRunEnded, &run1, map[string]any{
		"run_id": run1, "at": "2026-12-18T05:00:02.000Z", "status": "completed",
	})
	if err != nil {
		t.Fatalf("append run1.ended: %v", err)
	}

	u2, err := fx.svc.Journal().AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sess.ID, Role: "user", Content: "turn 2", RunID: &run2,
	})
	if err != nil {
		t.Fatalf("append u2: %v", err)
	}
	s2, err := fx.svc.Journal().AppendRunLifecycleRecord(ctx, sess.ID, journal.KindRunStarted, &run2, map[string]any{
		"run_id": run2, "at": "2026-12-18T05:01:00.000Z",
	})
	if err != nil {
		t.Fatalf("append run2.started: %v", err)
	}
	a2, err := fx.svc.Journal().AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sess.ID, Role: "assistant", Content: "reply 2", RunID: &run2,
	})
	if err != nil {
		t.Fatalf("append a2: %v", err)
	}
	e2, err := fx.svc.Journal().AppendRunLifecycleRecord(ctx, sess.ID, journal.KindRunEnded, &run2, map[string]any{
		"run_id": run2, "at": "2026-12-18T05:01:03.000Z", "status": "completed",
	})
	if err != nil {
		t.Fatalf("append run2.ended: %v", err)
	}

	assertActiveIDsAndKinds := func(label string, wantIDs []string, wantKinds []string) {
		t.Helper()
		resp, lErr := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 50})
		if lErr != nil {
			t.Fatalf("[%s] ListRecords(default active): %v", label, lErr)
		}
		if len(resp.Items) != len(wantIDs) {
			t.Fatalf("[%s] active record count = %d, want %d; items=%+v", label, len(resp.Items), len(wantIDs), resp.Items)
		}
		for i := range wantIDs {
			if resp.Items[i].NodeID != wantIDs[i] || resp.Items[i].Kind != wantKinds[i] {
				t.Fatalf("[%s] active[%d] = (%s, %s), want (%s, %s)",
					label, i, resp.Items[i].NodeID, resp.Items[i].Kind, wantIDs[i], wantKinds[i])
			}
		}
	}

	// 1. Default active query returns both turns including run.started and run.ended.
	assertActiveIDsAndKinds("initial",
		[]string{u1.NodeID, s1.NodeID, a1.NodeID, e1.NodeID, u2.NodeID, s2.NodeID, a2.NodeID, e2.NodeID},
		[]string{
			journal.KindItem, journal.KindRunStarted, journal.KindItem, journal.KindRunEnded,
			journal.KindItem, journal.KindRunStarted, journal.KindItem, journal.KindRunEnded,
		},
	)

	// 2. Rewind before u2 discards u2 + run2.started + a2 + run2.ended cleanly.
	rewound, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{
		BeforeNodeID: u2.NodeID,
		RevertFiles:  false,
	})
	if err != nil {
		t.Fatalf("RewindSession before u2: %v", err)
	}
	if rewound.DiscardedCount != 4 {
		t.Fatalf("expected DiscardedCount=4 (u2+run2.started+a2+run2.ended), got %d", rewound.DiscardedCount)
	}
	if rewound.NewHeadNodeID == nil || *rewound.NewHeadNodeID != e1.NodeID {
		t.Fatalf("expected NewHeadNodeID=%s (run1.ended), got %v", e1.NodeID, rewound.NewHeadNodeID)
	}
	assertActiveIDsAndKinds("after-rewind",
		[]string{u1.NodeID, s1.NodeID, a1.NodeID, e1.NodeID},
		[]string{journal.KindItem, journal.KindRunStarted, journal.KindItem, journal.KindRunEnded},
	)

	// 3. Restore brings turn 2 (including run2.started and run2.ended) back intact,
	// while rewind.applied / rewind.restored stay off-branch.
	restored, err := fx.svc.RestoreSession(ctx, sess.ID, session.RestoreRequest{
		RewindID: rewound.RewindID,
	})
	if err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	if restored.RestoredHeadNodeID != e2.NodeID {
		t.Fatalf("expected RestoredHeadNodeID=%s (run2.ended), got %s", e2.NodeID, restored.RestoredHeadNodeID)
	}
	assertActiveIDsAndKinds("after-restore",
		[]string{u1.NodeID, s1.NodeID, a1.NodeID, e1.NodeID, u2.NodeID, s2.NodeID, a2.NodeID, e2.NodeID},
		[]string{
			journal.KindItem, journal.KindRunStarted, journal.KindItem, journal.KindRunEnded,
			journal.KindItem, journal.KindRunStarted, journal.KindItem, journal.KindRunEnded,
		},
	)
}

func TestSessionHandoverModesAndCompact(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessClaude), Title: "Handover Source",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	appendTurn(t, fx, sess.ID, "user", "implement feature X", false)
	appendTurn(t, fx, sess.ID, "assistant", "feature X drafted", false)

	// fork_new_session handover with bidirectional notices & worktree transfer.
	forkHO, err := fx.svc.HandoverSession(ctx, sess.ID, session.HandoverRequest{
		TargetBotID:      fx.botB,
		HarnessPolicy:    session.HandoverForkNewSession,
		HandoffStrategy:  sessjournal.HandoffRecentTurns,
		TransferWorktree: boolPtr(true),
		AutoStartRun:     boolPtr(false),
	})
	if err != nil {
		t.Fatalf("HandoverSession fork_new_session: %v", err)
	}
	if forkHO.Session.ID == sess.ID || forkHO.Session.BotID != fx.botB || !forkHO.WorktreeOwnerUpdated {
		t.Fatalf("unexpected fork handover: %+v", forkHO)
	}
	// Verify handoff pack stripped reasoning & includes system.notice.
	targetRecs, err := fx.svc.ListRecords(ctx, forkHO.Session.ID, session.RecordsRequest{Limit: 10})
	if err != nil {
		t.Fatalf("ListRecords target: %v", err)
	}
	foundNotice := false
	for _, rec := range targetRecs.Items {
		if rec.Kind == "system_notice" || rec.Kind == "system.notice" {
			foundNotice = true
		}
		if strings.Contains(string(rec.Data), "secret reasoning") {
			t.Fatalf("handoff pack must strip reasoning text: %s", string(rec.Data))
		}
	}
	if !foundNotice {
		t.Fatalf("expected handoff.received system notice in forked target session")
	}

	// switch_on_next_turn in-place handover.
	inPlaceHO, err := fx.svc.HandoverSession(ctx, sess.ID, session.HandoverRequest{
		TargetBotID:   fx.botB,
		HarnessPolicy: session.HandoverSwitchOnNextTurn,
		AutoStartRun:  boolPtr(false),
	})
	if err != nil {
		t.Fatalf("HandoverSession switch_on_next_turn: %v", err)
	}
	if inPlaceHO.Session.ID != sess.ID || inPlaceHO.Session.BotID != fx.botB || inPlaceHO.PendingHarnessSwitch == nil {
		t.Fatalf("unexpected in-place handover: %+v", inPlaceHO)
	}

	// CompactSession appends compaction checkpoint node.
	compacted, err := fx.svc.CompactSession(ctx, sess.ID, session.CompactSessionRequest{
		Instructions: strPtr("Keep API contracts"),
	})
	if err != nil {
		t.Fatalf("CompactSession: %v", err)
	}
	if compacted.CheckpointNodeID == nil || *compacted.CheckpointNodeID == "" || compacted.SummaryPreview == "" {
		t.Fatalf("unexpected compact response: %+v", compacted)
	}
}

func TestSessionUpdateSimpleSQLNullAndExplicitZeroValues(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:                  fx.botA,
		ProjectID:              &fx.projID,
		WorktreeID:             &fx.wtID,
		HarnessID:              harnessPtr(sse.HarnessClaude),
		Title:                  "Initial Title",
		ModelOverride:          strPtr("claude-opus-4-6"),
		EffortOverride:         strPtr("high"),
		FastOverride:           boolPtr(true),
		PermissionModeOverride: strPtr("accept_edits"),
		ComputerTargetOverride: strPtr("local"),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// First set pinned=true, muted=true, archived=true so clearing to false/NULL is observable.
	updated, err := fx.svc.PatchSession(ctx, sess.ID, session.PatchRequest{
		ExpectedRevision: sess.Revision,
		Pinned:           session.OptionalField[bool]{Set: true, Value: boolPtr(true)},
		Muted:            session.OptionalField[bool]{Set: true, Value: boolPtr(true)},
		Archived:         session.OptionalField[bool]{Set: true, Value: boolPtr(true)},
	})
	if err != nil {
		t.Fatalf("PatchSession set flags: %v", err)
	}
	if !updated.Pinned || !updated.Muted || updated.ArchivedAt == nil {
		t.Fatalf("expected pinned/muted/archived set, got %+v", updated)
	}

	// Clear every nullable column via UpdateSimple col.Null() and write explicit zero values.
	empty := ""
	cleared, err := fx.svc.PatchSession(ctx, sess.ID, session.PatchRequest{
		ExpectedRevision:       updated.Revision,
		Title:                  session.OptionalField[string]{Set: true, Value: &empty},
		ProjectID:              session.OptionalField[string]{Set: true, Value: nil},
		WorktreeID:             session.OptionalField[string]{Set: true, Value: nil},
		Pinned:                 session.OptionalField[bool]{Set: true, Value: boolPtr(false)},
		Muted:                  session.OptionalField[bool]{Set: true, Value: boolPtr(false)},
		Archived:               session.OptionalField[bool]{Set: true, Value: boolPtr(false)},
		ModelOverride:          session.OptionalField[string]{Set: true, Value: nil},
		EffortOverride:         session.OptionalField[string]{Set: true, Value: nil},
		FastOverride:           session.OptionalField[bool]{Set: true, Value: nil},
		PermissionModeOverride: session.OptionalField[string]{Set: true, Value: nil},
		ComputerTargetOverride: session.OptionalField[string]{Set: true, Value: nil},
	})
	if err != nil {
		t.Fatalf("PatchSession clear nullable and zero values: %v", err)
	}
	if cleared.Title != "" || cleared.Pinned || cleared.Muted || cleared.ArchivedAt != nil ||
		cleared.ProjectID != nil || cleared.WorktreeID != nil ||
		cleared.Overrides.Model != nil || cleared.Overrides.Effort != nil || cleared.Overrides.Fast != nil ||
		cleared.Overrides.PermissionMode != nil || cleared.Overrides.ComputerTarget != nil {
		t.Fatalf("expected cleared fields in response, got %+v", cleared)
	}

	// Verify real SQL NULL storage and explicit zero values directly in SQLite.
	var row struct {
		ProjectNull    int
		WorktreeNull   int
		ModelNull      int
		EffortNull     int
		FastNull       int
		PermNull       int
		ComputerNull   int
		ArchivedAtNull int
		Pinned         int
		Muted          int
		Title          string
	}
	sqlQuery := `SELECT
		project_id IS NULL AS project_null,
		worktree_id IS NULL AS worktree_null,
		model_override IS NULL AS model_null,
		effort_override IS NULL AS effort_null,
		fast_override IS NULL AS fast_null,
		permission_mode_override IS NULL AS perm_null,
		computer_target_override IS NULL AS computer_null,
		archived_at IS NULL AS archived_at_null,
		pinned,
		muted,
		title
		FROM sessions WHERE id = ?`
	if err := fx.db.ReaderDB.WithContext(ctx).Raw(sqlQuery, sess.ID).Scan(&row).Error; err != nil {
		t.Fatalf("raw SQLite verify: %v", err)
	}
	if row.ProjectNull != 1 || row.WorktreeNull != 1 ||
		row.ModelNull != 1 || row.EffortNull != 1 || row.FastNull != 1 ||
		row.PermNull != 1 || row.ComputerNull != 1 || row.ArchivedAtNull != 1 {
		t.Fatalf("expected real SQL NULL for all cleared nullable columns, got %+v", row)
	}
	if row.Pinned != 0 || row.Muted != 0 || row.Title != "" {
		t.Fatalf("expected explicit zero values written to SQLite, got %+v", row)
	}

	// Verify wire JSON uses [] (never null) for empty structured slices.
	rawQueue, err := json.Marshal(scheduler.FormatQueueItemResponse(&model.RunQueueItem{
		ID:           "rq_wire_1",
		SessionID:    sess.ID,
		Status:       string(scheduler.QueueStatusQueued),
		DeliveryMode: string(scheduler.DeliveryQueue),
		PayloadJSON:  `{"text":"hi"}`,
	}))
	if err != nil {
		t.Fatalf("marshal queue response: %v", err)
	}
	if !strings.Contains(string(rawQueue), `"parts":[]`) || !strings.Contains(string(rawQueue), `"segments":[]`) {
		t.Fatalf("expected empty JSON arrays [] in wire JSON, got %s", string(rawQueue))
	}
}

func TestRecordsV4WireSchemaAndContextUpdatedSSE(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "Records v4 reply",
		Usage:         &scheduler.RunUsage{InputTokens: 900, OutputTokens: 120},
		ContextTokens: 1020,
		ContextWindow: 200000,
		ContextBreakdown: &sse.ContextBreakdown{
			Precision:         "exact",
			SystemPrompt:      200,
			Messages:          820,
			AutocompactBuffer: 13000,
			FreeSpace:         185980,
		},
	}
	fx := newTestFixture(t, runner, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessNative), Title: "Records v4 Contract",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sub, err := fx.svc.Bus().Subscribe(sess.ID, "")
	if err != nil {
		t.Fatalf("Bus.Subscribe: %v", err)
	}
	defer sub.Close()

	sendResp, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Inspect records contract"),
	}, "")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	<-runner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	// Append reasoning, function_call, function_call_output, and refusal items via JournalCoordinator.
	runID := *sendResp.RunID
	if _, err := fx.svc.Journal().AppendReasoning(ctx, sessjournal.AppendReasoningParams{
		SessionID:   sess.ID,
		SummaryText: "Checking schema fields",
		RunID:       &runID,
		ResponseID:  "resp_1",
	}); err != nil {
		t.Fatalf("AppendReasoning: %v", err)
	}
	if _, err := fx.svc.Journal().AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
		SessionID:  sess.ID,
		CallID:     "call_read_1",
		Name:       "read",
		Arguments:  `{"file_path":"README.md"}`,
		RunID:      &runID,
		ResponseID: "resp_1",
	}); err != nil {
		t.Fatalf("AppendFunctionCall: %v", err)
	}
	if _, err := fx.svc.Journal().AppendFunctionCallOutput(ctx, sessjournal.AppendFunctionCallOutputParams{
		SessionID: sess.ID,
		CallID:    "call_read_1",
		Output:    "README contents",
		Outcome:   "success",
		RunID:     &runID,
	}); err != nil {
		t.Fatalf("AppendFunctionCallOutput: %v", err)
	}
	if _, err := fx.svc.Journal().AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sess.ID,
		Role:      "assistant",
		Refusal:   "Cannot disclose restricted key",
		RunID:     &runID,
	}); err != nil {
		t.Fatalf("AppendItem refusal: %v", err)
	}

	// Verify GET /v1/sessions/{sid}/records returns canonical Records v4 shapes,
	// including active-branch run.started and run.ended lifecycle records.
	page, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{Limit: 20, Branch: session.RecordBranchActive})
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if len(page.Items) != 8 {
		t.Fatalf("expected 8 active Records v4 records (6 items + run.started + run.ended), got %d", len(page.Items))
	}
	if page.Items[1].Kind != journal.KindRunStarted || page.Items[3].Kind != journal.KindRunEnded {
		t.Fatalf("expected run.started at [1] and run.ended at [3], got %q and %q", page.Items[1].Kind, page.Items[3].Kind)
	}

	type recordDataEnvelope struct {
		Item struct {
			Type      string `json:"type"`
			Role      string `json:"role"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Output    string `json:"output"`
			Content   []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
			Summary []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
		} `json:"item"`
		Meta struct {
			At         string `json:"at"`
			RunID      string `json:"run_id"`
			InputID    string `json:"input_id"`
			ResponseID string `json:"response_id"`
			Outcome    string `json:"outcome"`
		} `json:"meta"`
	}

	var parsed [6]recordDataEnvelope
	itemIdx := 0
	for _, it := range page.Items {
		if it.Kind != journal.KindItem {
			continue
		}
		if uErr := json.Unmarshal(it.Data, &parsed[itemIdx]); uErr != nil {
			t.Fatalf("unmarshal item[%d]: %v (%s)", itemIdx, uErr, string(it.Data))
		}
		if parsed[itemIdx].Meta.At == "" {
			t.Fatalf("item[%d] missing meta.at: %s", itemIdx, string(it.Data))
		}
		itemIdx++
	}
	if itemIdx != 6 {
		t.Fatalf("expected 6 KindItem records, got %d", itemIdx)
	}

	// 0: user message with item.type="message", input_text array, and meta.input_id matching POST /messages.
	if parsed[0].Item.Type != "message" || parsed[0].Item.Role != "user" ||
		len(parsed[0].Item.Content) != 1 || parsed[0].Item.Content[0].Type != "input_text" ||
		parsed[0].Item.Content[0].Text != "Inspect records contract" ||
		parsed[0].Meta.InputID != sendResp.InputID {
		t.Fatalf("user message schema mismatch: %+v (want input_id=%q)", parsed[0], sendResp.InputID)
	}
	// 1: assistant message with item.type="message" and output_text array.
	if parsed[1].Item.Type != "message" || parsed[1].Item.Role != "assistant" ||
		len(parsed[1].Item.Content) != 1 || parsed[1].Item.Content[0].Type != "output_text" ||
		parsed[1].Item.Content[0].Text != "Records v4 reply" {
		t.Fatalf("assistant message schema mismatch: %+v", parsed[1])
	}
	// 2: reasoning with summary_text array.
	if parsed[2].Item.Type != "reasoning" || len(parsed[2].Item.Summary) != 1 ||
		parsed[2].Item.Summary[0].Type != "summary_text" || parsed[2].Item.Summary[0].Text != "Checking schema fields" {
		t.Fatalf("reasoning schema mismatch: %+v", parsed[2])
	}
	// 3: function_call with call_id/name/arguments string and meta.response_id.
	if parsed[3].Item.Type != "function_call" || parsed[3].Item.CallID != "call_read_1" ||
		parsed[3].Item.Name != "read" || parsed[3].Item.Arguments != `{"file_path":"README.md"}` ||
		parsed[3].Meta.ResponseID != "resp_1" {
		t.Fatalf("function_call schema mismatch: %+v", parsed[3])
	}
	// 4: function_call_output with call_id/output and meta.outcome.
	if parsed[4].Item.Type != "function_call_output" || parsed[4].Item.CallID != "call_read_1" ||
		parsed[4].Item.Output != "README contents" || parsed[4].Meta.Outcome != "success" {
		t.Fatalf("function_call_output schema mismatch: %+v", parsed[4])
	}
	// 5: assistant refusal part.
	if parsed[5].Item.Type != "message" || parsed[5].Item.Role != "assistant" ||
		len(parsed[5].Item.Content) != 1 || parsed[5].Item.Content[0].Type != "refusal" ||
		parsed[5].Item.Content[0].Refusal != "Cannot disclose restricted key" {
		t.Fatalf("assistant refusal schema mismatch: %+v", parsed[5])
	}

	// Verify context.updated SSE frame arrived before terminal run.state.
	var sawContextSSE bool
	for {
		item, ok := sub.Next(ctx)
		if !ok || item.Event == nil {
			break
		}
		if item.Event.Event == sse.EventContextUpdated {
			var payload sse.ContextUpdatedEventPayload
			if uErr := json.Unmarshal(item.Event.Payload, &payload); uErr != nil {
				t.Fatalf("unmarshal context.updated payload: %v", uErr)
			}
			if payload.Tokens == 1020 && payload.Window == 200000 &&
				payload.ContextTokens == 1020 && payload.ContextWindow == 200000 &&
				payload.Breakdown != nil && payload.Breakdown.SystemPrompt == 200 {
				sawContextSSE = true
			}
		}
		if item.Event.Event == sse.EventRunState && strings.Contains(string(item.Event.Payload), `"completed"`) {
			break
		}
	}
	if !sawContextSSE {
		t.Fatal("expected context.updated SSE event before terminal run.state=completed")
	}

	// Verify persisted session context matches.
	hydrated, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if hydrated.Context.Tokens != 1020 || hydrated.Context.Window != 200000 || hydrated.Context.Breakdown == nil {
		t.Fatalf("unexpected persisted session context: %+v", hydrated.Context)
	}
}

type contextEmittingRunner struct {
	*fakeRunnerPort
	emitPrev int64
	emitToks int64
	emitWin  int64
	emitBD   *sse.ContextBreakdown
}

func (r *contextEmittingRunner) StartRun(ctx context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	if req.EventBus != nil {
		prev := r.emitPrev
		rid := req.RunID
		_, _ = req.EventBus.Publish(req.SessionID, sse.EventContextUpdated, req.HarnessID, &rid, sse.ContextUpdatedEventPayload{
			Tokens:        r.emitToks,
			PrevTokens:    &prev,
			Window:        r.emitWin,
			ContextTokens: r.emitToks,
			ContextWindow: r.emitWin,
			Breakdown:     r.emitBD,
		})
	}
	return r.fakeRunnerPort.StartRun(ctx, req)
}

func TestContextUpdatedSingleEmissionAndCompactBreakdown(t *testing.T) {
	ctx := context.Background()
	bd := &sse.ContextBreakdown{
		Precision:         "exact",
		SystemPrompt:      20,
		Messages:          1180,
		AutocompactBuffer: 20000,
		FreeSpace:         178800,
	}
	baseRunner := newFakeRunnerPort(false)
	baseRunner.autoReply = &scheduler.RunOutcome{
		Status:           scheduler.RunStatusCompleted,
		AssistantText:    "Detailed explanation with plenty of words so compaction shrinks context tokens measurably.",
		ContextEmitted:   true,
		Usage:            &scheduler.RunUsage{InputTokens: 1000, OutputTokens: 200},
		ContextTokens:    1200,
		ContextWindow:    200000,
		ContextBreakdown: bd,
	}
	runner := &contextEmittingRunner{
		fakeRunnerPort: baseRunner,
		emitPrev:       400,
		emitToks:       1200,
		emitWin:        200000,
		emitBD:         bd,
	}
	fx := newTestFixture(t, runner, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessNative), Title: "Context Single Emit & Compact",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sub, err := fx.svc.Bus().Subscribe(sess.ID, "")
	if err != nil {
		t.Fatalf("Bus.Subscribe: %v", err)
	}
	defer sub.Close()

	if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("Please summarize the module state in detail."),
	}, ""); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	<-baseRunner.startedCh
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	// Verify context.updated was emitted exactly once with real prev_tokens=400 (no duplicate prev_tokens=0).
	var runContextPayloads []sse.ContextUpdatedEventPayload
	for {
		item, ok := sub.Next(ctx)
		if !ok || item.Event == nil {
			break
		}
		if item.Event.Event == sse.EventContextUpdated {
			var p sse.ContextUpdatedEventPayload
			if uErr := json.Unmarshal(item.Event.Payload, &p); uErr != nil {
				t.Fatalf("unmarshal context.updated: %v", uErr)
			}
			runContextPayloads = append(runContextPayloads, p)
		}
		if item.Event.Event == sse.EventRunState && strings.Contains(string(item.Event.Payload), `"completed"`) {
			break
		}
	}
	if len(runContextPayloads) != 1 {
		t.Fatalf("expected exactly 1 context.updated SSE event when ContextEmitted=true, got %d: %+v", len(runContextPayloads), runContextPayloads)
	}
	if runContextPayloads[0].PrevTokens == nil || *runContextPayloads[0].PrevTokens != 400 || runContextPayloads[0].Tokens != 1200 {
		t.Fatalf("expected preserved prev_tokens=400 and tokens=1200, got %+v", runContextPayloads[0])
	}

	// Now compact the session and verify both SSE and GetSession carry the updated breakdown.
	compactResp, err := fx.svc.CompactSession(ctx, sess.ID, session.CompactSessionRequest{})
	if err != nil {
		t.Fatalf("CompactSession: %v", err)
	}
	if !compactResp.Compacted || compactResp.TokensAfter >= compactResp.TokensBefore {
		t.Fatalf("expected compacted token reduction, got %+v", compactResp)
	}

	item, ok := sub.Next(ctx)
	if !ok || item.Event == nil || item.Event.Event != sse.EventContextUpdated {
		t.Fatalf("expected context.updated SSE after CompactSession, got %+v (ok=%v)", item, ok)
	}
	var compactEv sse.ContextUpdatedEventPayload
	if err := json.Unmarshal(item.Event.Payload, &compactEv); err != nil {
		t.Fatalf("unmarshal compact context.updated: %v", err)
	}
	if compactEv.Kind != "context_compacted" || compactEv.Breakdown == nil {
		t.Fatalf("expected context_compacted SSE with breakdown, got %+v", compactEv)
	}
	sumBreakdown := compactEv.Breakdown.SystemPrompt + compactEv.Breakdown.SystemTools +
		compactEv.Breakdown.Skills + compactEv.Breakdown.MemoryFiles + compactEv.Breakdown.Messages
	if sumBreakdown != compactResp.TokensAfter {
		t.Fatalf("expected compact SSE breakdown sum=%d to equal tokens_after=%d (bd=%+v)", sumBreakdown, compactResp.TokensAfter, compactEv.Breakdown)
	}
	wantFree := int64(200000) - compactResp.TokensAfter - 20000
	if compactEv.Breakdown.FreeSpace != wantFree {
		t.Fatalf("expected compact SSE free_space=%d, got %d", wantFree, compactEv.Breakdown.FreeSpace)
	}

	afterCompact, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after compact: %v", err)
	}
	if afterCompact.Context.Breakdown == nil {
		t.Fatalf("expected persisted breakdown on GetSession after compact, got %+v", afterCompact.Context)
	}
	if afterCompact.Context.Tokens != compactResp.TokensAfter ||
		afterCompact.Context.Breakdown.Messages != compactEv.Breakdown.Messages ||
		afterCompact.Context.Breakdown.FreeSpace != wantFree {
		t.Fatalf("GetSession breakdown mismatch after compact: got=%+v want=%+v", afterCompact.Context.Breakdown, compactEv.Breakdown)
	}
}

func TestResolveBotOfferInvokesOnBotOfferResolvedHook(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	var (
		received    []session.BotOfferResolvedEvent
		shouldPanic bool
	)
	svc, err := session.NewService(session.Options{
		DB:           fx.db,
		JournalStore: fx.svc.Journal().Store(),
		Journal:      fx.svc.Journal(),
		OnBotOfferResolved: func(_ context.Context, ev session.BotOfferResolvedEvent) {
			if shouldPanic {
				panic("simulated notification failure")
			}
			received = append(received, ev)
		},
	})
	if err != nil {
		t.Fatalf("NewService with OnBotOfferResolved: %v", err)
	}

	sess, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessNative),
		Title:     "Bot Offer Hook Test",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	offer, err := svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name: "qa-bot",
		Role: "QA Engineer",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer: %v", err)
	}

	// Attempting to transition a pending offer back to pending must return 409 Conflict and NOT fire the hook.
	if _, err := svc.ResolveBotOffer(ctx, sess.ID, offer.OfferID, session.ResolveBotOfferRequest{
		Status: session.BotOfferPending,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict for pending status, got %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("expected 0 callbacks for pending status, got %d", len(received))
	}

	// Resolving as created fires the callback with offer + created bot metadata.
	createdID := "bot_created_qa"
	createdName := "qa-bot"
	resCreated, err := svc.ResolveBotOffer(ctx, sess.ID, offer.OfferID, session.ResolveBotOfferRequest{
		Status:         session.BotOfferCreated,
		CreatedBotID:   &createdID,
		CreatedBotName: &createdName,
	})
	if err != nil {
		t.Fatalf("ResolveBotOffer created: %v", err)
	}
	if resCreated.InboxItemID != offer.OfferID || resCreated.Revision != 2 {
		t.Fatalf("expected inbox_item_id=%q revision=2, got %+v", offer.OfferID, resCreated)
	}
	if len(received) != 1 {
		t.Fatalf("expected 1 callback after created, got %d", len(received))
	}
	if received[0].OfferID != offer.OfferID ||
		received[0].SessionID != sess.ID ||
		received[0].ProposerBotID != fx.botA ||
		received[0].Status != session.BotOfferCreated ||
		received[0].CreatedBotID == nil || *received[0].CreatedBotID != createdID ||
		received[0].CreatedBotName == nil || *received[0].CreatedBotName != createdName {
		t.Fatalf("unexpected created hook event: %+v", received[0])
	}

	// Re-resolving a terminal offer must fail with 409 InboxAlreadyResolved and NOT invoke the callback again.
	if _, err := svc.ResolveBotOffer(ctx, sess.ID, offer.OfferID, session.ResolveBotOfferRequest{
		Status: session.BotOfferDismissed,
	}); !errors.Is(err, errno.CollabAlreadyResolved) {
		t.Fatalf("expected InboxAlreadyResolved re-resolving terminal offer, got %v", err)
	}
	if len(received) != 1 {
		t.Fatalf("expected callback count unchanged after conflict, got %d", len(received))
	}

	// Resolving a second offer as dismissed fires the callback.
	offer2, err := svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name: "qa-bot-2",
		Role: "QA Engineer 2",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer #2: %v", err)
	}
	if _, err := svc.ResolveBotOffer(ctx, sess.ID, offer2.OfferID, session.ResolveBotOfferRequest{
		Status: session.BotOfferDismissed,
	}); err != nil {
		t.Fatalf("ResolveBotOffer dismissed: %v", err)
	}
	if len(received) != 2 || received[1].Status != session.BotOfferDismissed {
		t.Fatalf("expected dismissed callback, got %+v", received)
	}

	// Cancelling a third offer persists terminal cancelled state and blocks subsequent resolve with 409 Conflict.
	offer3, err := svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name: "qa-bot-3",
		Role: "QA Engineer 3",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer #3: %v", err)
	}
	cancelled, err := svc.CancelBotOffer(ctx, sess.ID, offer3.OfferID, fx.botA, "changed mind")
	if err != nil {
		t.Fatalf("CancelBotOffer: %v", err)
	}
	if cancelled.Status != session.BotOfferCancelled {
		t.Fatalf("expected cancelled status, got %s", cancelled.Status)
	}
	if _, err := svc.ResolveBotOffer(ctx, sess.ID, offer3.OfferID, session.ResolveBotOfferRequest{
		Status:         session.BotOfferCreated,
		CreatedBotID:   &createdID,
		CreatedBotName: &createdName,
	}); !errors.Is(err, errno.CollabAlreadyResolved) {
		t.Fatalf("expected InboxAlreadyResolved resolving cancelled offer, got %v", err)
	}

	// Best-effort isolation: a panicking callback must NEVER fail ResolveBotOffer.
	offer4, err := svc.CreateBotOffer(ctx, sess.ID, fx.botA, nil, session.BotCreateOfferRequest{
		Name: "qa-bot-4",
		Role: "QA Engineer 4",
	})
	if err != nil {
		t.Fatalf("CreateBotOffer #4: %v", err)
	}
	shouldPanic = true
	if _, err := svc.ResolveBotOffer(ctx, sess.ID, offer4.OfferID, session.ResolveBotOfferRequest{
		Status: session.BotOfferDismissed,
	}); err != nil {
		t.Fatalf("ResolveBotOffer must succeed even when hook panics, got %v", err)
	}
}

func TestBtwForkAnchorSkipsContiguousReasoningAndToolItems(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	parent, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessNative),
		Title:     "Mid-Run Tool Chain Parent",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}

	appendTurn(t, fx, parent.ID, "user", "Check auth middleware", false)
	appendTurn(t, fx, parent.ID, "assistant", "Inspecting token verifier pipeline", false)

	// Append 12 contiguous assistant reasoning + function_call items (Kind="item",
	// Role="assistant") with zero visible dialogue text — well past 4 nodes.
	runID := "run_tool_chain_1"
	if err := fx.db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: runID, SessionID: parent.ID, BotID: fx.botA, HarnessID: string(sse.HarnessNative),
		Status: "completed", TriggerKind: "user", CreatedAt: fx.db.NowISO(),
	}); err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
	var lastToolNode *model.SessionNode
	for i := 1; i <= 6; i++ {
		if _, err := fx.svc.Journal().AppendReasoning(ctx, sessjournal.AppendReasoningParams{
			SessionID:   parent.ID,
			SummaryText: "Internal reasoning step",
			RunID:       &runID,
			ResponseID:  "resp_chain",
		}); err != nil {
			t.Fatalf("AppendReasoning #%d: %v", i, err)
		}
		lastToolNode, err = fx.svc.Journal().AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
			SessionID:  parent.ID,
			CallID:     "call_step_" + string(rune('0'+i)),
			Name:       "read",
			Arguments:  `{"file_path":"auth.go"}`,
			RunID:      &runID,
			ResponseID: "resp_chain",
		})
		if err != nil {
			t.Fatalf("AppendFunctionCall #%d: %v", i, err)
		}
	}

	// Append a later visible message after the anchor to verify Seq <= anchorSeq
	// prevents future turns from leaking into an earlier anchor's origin_snippet.
	appendTurn(t, fx, parent.ID, "assistant", "Later turn message after fork anchor", false)

	forkResp, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		Mode:       session.ForkModeBtw,
		UpToNodeID: &lastToolNode.NodeID,
		Title:      strPtr("btw: mid-run tool check"),
	})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}

	hydrated, err := fx.svc.GetSession(ctx, parent.ID)
	if err != nil {
		t.Fatalf("GetSession parent: %v", err)
	}
	if len(hydrated.SideChats) != 1 {
		t.Fatalf("expected 1 side chat, got %d", len(hydrated.SideChats))
	}
	sc := hydrated.SideChats[0]
	if sc.ID != forkResp.Session.ID {
		t.Fatalf("side chat ID = %q, want %q", sc.ID, forkResp.Session.ID)
	}
	if sc.ForkAnchorSeq == nil || *sc.ForkAnchorSeq != lastToolNode.Seq {
		t.Fatalf("ForkAnchorSeq = %v, want %d", sc.ForkAnchorSeq, lastToolNode.Seq)
	}
	if sc.OriginSnippet == nil || *sc.OriginSnippet != "Inspecting token verifier pipeline" {
		t.Fatalf("OriginSnippet = %v, want %q", sc.OriginSnippet, "Inspecting token verifier pipeline")
	}
}

func TestBtwForkAnchorBatchSiblingCacheDoesNotSkipOrShortCircuitNewerDialogue(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	parent, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessNative),
		Title:     "Sibling Anchor Batch Parent",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}

	n1 := appendTurn(t, fx, parent.ID, "user", "First parent turn n1", false)
	n2 := appendTurn(t, fx, parent.ID, "assistant", "Second parent turn n2", false)
	runID := "run_sibling_batch_1"
	if err := fx.db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: runID, SessionID: parent.ID, BotID: fx.botA, HarnessID: string(sse.HarnessNative),
		Status: "completed", TriggerKind: "user", CreatedAt: fx.db.NowISO(),
	}); err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
	toolAfterN2, err := fx.svc.Journal().AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
		SessionID:  parent.ID,
		CallID:     "call_after_n2",
		Name:       "read",
		Arguments:  `{"file_path":"a.go"}`,
		RunID:      &runID,
		ResponseID: "resp_sib_1",
	})
	if err != nil {
		t.Fatalf("AppendFunctionCall after n2: %v", err)
	}
	appendTurn(t, fx, parent.ID, "assistant", "Third parent turn n3", false)
	toolAfterN3, err := fx.svc.Journal().AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
		SessionID:  parent.ID,
		CallID:     "call_after_n3",
		Name:       "read",
		Arguments:  `{"file_path":"b.go"}`,
		RunID:      &runID,
		ResponseID: "resp_sib_2",
	})
	if err != nil {
		t.Fatalf("AppendFunctionCall after n3: %v", err)
	}

	// Side A directly anchors on n2 (populates checkedNodes[n2] with non-empty snippet).
	sideA, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		Mode:       session.ForkModeBtw,
		UpToNodeID: &n2.NodeID,
		Title:      strPtr("btw: direct n2"),
	})
	if err != nil {
		t.Fatalf("ForkSession sideA: %v", err)
	}
	// Side B anchors on toolAfterN2: must still resolve to n2 (NOT skip n2 to n1).
	sideB, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		Mode:       session.ForkModeBtw,
		UpToNodeID: &toolAfterN2.NodeID,
		Title:      strPtr("btw: tool after n2"),
	})
	if err != nil {
		t.Fatalf("ForkSession sideB: %v", err)
	}
	// Side C directly anchors on older n1, while Side D anchors on toolAfterN3
	// after unread newer dialogue n3: Side D must resolve to n3 (NOT short-circuit
	// to older cached n2 or n1).
	sideC, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		Mode:       session.ForkModeBtw,
		UpToNodeID: &n1.NodeID,
		Title:      strPtr("btw: direct n1"),
	})
	if err != nil {
		t.Fatalf("ForkSession sideC: %v", err)
	}
	sideD, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		Mode:       session.ForkModeBtw,
		UpToNodeID: &toolAfterN3.NodeID,
		Title:      strPtr("btw: tool after n3"),
	})
	if err != nil {
		t.Fatalf("ForkSession sideD: %v", err)
	}

	hydrated, err := fx.svc.GetSession(ctx, parent.ID)
	if err != nil {
		t.Fatalf("GetSession parent: %v", err)
	}
	gotByID := make(map[string]session.SideChatSummary, len(hydrated.SideChats))
	for _, sc := range hydrated.SideChats {
		gotByID[sc.ID] = sc
	}

	cases := []struct {
		name        string
		sideID      string
		wantSeq     int64
		wantSnippet string
	}{
		{name: "sideA direct n2", sideID: sideA.Session.ID, wantSeq: n2.Seq, wantSnippet: "Second parent turn n2"},
		{name: "sideB tool after n2 keeps cached n2", sideID: sideB.Session.ID, wantSeq: toolAfterN2.Seq, wantSnippet: "Second parent turn n2"},
		{name: "sideC direct n1", sideID: sideC.Session.ID, wantSeq: n1.Seq, wantSnippet: "First parent turn n1"},
		{name: "sideD tool after n3 reads unread n3 over older cache", sideID: sideD.Session.ID, wantSeq: toolAfterN3.Seq, wantSnippet: "Third parent turn n3"},
	}
	for _, tc := range cases {
		sc, ok := gotByID[tc.sideID]
		if !ok {
			t.Fatalf("%s: side chat %s missing from GetSession", tc.name, tc.sideID)
		}
		if sc.ForkAnchorSeq == nil || *sc.ForkAnchorSeq != tc.wantSeq {
			t.Fatalf("%s: ForkAnchorSeq = %v, want %d", tc.name, sc.ForkAnchorSeq, tc.wantSeq)
		}
		if sc.OriginSnippet == nil || *sc.OriginSnippet != tc.wantSnippet {
			t.Fatalf("%s: OriginSnippet = %v, want %q", tc.name, sc.OriginSnippet, tc.wantSnippet)
		}
	}
}
