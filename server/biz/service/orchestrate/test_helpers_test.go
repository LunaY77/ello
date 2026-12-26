package orchestrate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func openTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	db, err := dal.Open(context.Background(), dal.Options{
		Path: ":memory:",
	})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type seededActor struct {
	BotID     string
	BotName   string
	SessionID string
}

func seedBotAndSession(t *testing.T, db *dal.DBPair, name, harnessID string, projectID, worktreeID *string) seededActor {
	t.Helper()
	ctx := context.Background()
	botID, err := constants.NewPrefixedID(constants.PrefixBot)
	if err != nil {
		t.Fatalf("NewPrefixedID bot: %v", err)
	}
	sessID, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		t.Fatalf("NewPrefixedID sess: %v", err)
	}
	now := db.NowISO()
	err = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               botID,
			Name:             name,
			NameKey:          name,
			DefaultHarnessID: harnessID,
			Enabled:          1,
			Paused:           0,
			Revision:         1,
			CreatedAt:        now,
			UpdatedAt:        now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          sessID,
			SessionKind: "home",
			BotID:       botID,
			ProjectID:   projectID,
			WorktreeID:  worktreeID,
			HarnessID:   harnessID,
			Title:       "Home " + name,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); cErr != nil {
			return nil, cErr
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("seedBotAndSession(%s): %v", name, err)
	}
	return seededActor{BotID: botID, BotName: name, SessionID: sessID}
}

func seedProjectWorktreeConnector(t *testing.T, db *dal.DBPair, rootPath string) (projectID, worktreeID, connectorID string) {
	t.Helper()
	ctx := context.Background()
	var err error
	projectID, err = constants.NewPrefixedID(constants.PrefixProject)
	if err != nil {
		t.Fatalf("proj id: %v", err)
	}
	worktreeID, err = constants.NewPrefixedID(constants.PrefixWorktree)
	if err != nil {
		t.Fatalf("wt id: %v", err)
	}
	connectorID, err = constants.NewPrefixedID(constants.PrefixConnector)
	if err != nil {
		t.Fatalf("conn id: %v", err)
	}
	now := db.NowISO()
	err = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Project.WithContext(ctx).Create(&model.Project{
			ID:        projectID,
			Name:      "TestProj",
			RootPath:  rootPath,
			IsGitRepo: 1,
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.Worktree.WithContext(ctx).Create(&model.Worktree{
			ID:        worktreeID,
			ProjectID: projectID,
			Path:      rootPath,
			Branch:    "main",
			IsPrimary: 1,
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}); cErr != nil {
			return nil, cErr
		}
		if cErr := tx.Connector.WithContext(ctx).Create(&model.Connector{
			ID:         connectorID,
			Kind:       "telegram",
			Name:       "tg-test",
			Enabled:    1,
			ConfigJSON: "{}",
			Revision:   1,
			CreatedAt:  now,
			UpdatedAt:  now,
		}); cErr != nil {
			return nil, cErr
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("seedProjectWorktreeConnector: %v", err)
	}
	return projectID, worktreeID, connectorID
}

type recordedEvent struct {
	EventName  string
	EntityType string
	EntityID   string
	Op         string
}

type recordingEventPublisher struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (p *recordingEventPublisher) PublishNamed(eventName, entityType, entityID, op string, _ *int64, _ any, _ map[string]string, _ int64) {
	p.mu.Lock()
	p.events = append(p.events, recordedEvent{
		EventName:  eventName,
		EntityType: entityType,
		EntityID:   entityID,
		Op:         op,
	})
	p.mu.Unlock()
}

func (p *recordingEventPublisher) hasEvent(eventName, entityID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ev := range p.events {
		if ev.EventName == eventName && (entityID == "" || ev.EntityID == entityID) {
			return true
		}
	}
	return false
}

type stubScheduler struct {
	mu          sync.Mutex
	submissions []ports.RunSubmissionRequest
	activeRuns  map[string]string
	seq         int
}

func newStubScheduler() *stubScheduler {
	return &stubScheduler{activeRuns: make(map[string]string)}
}

func (s *stubScheduler) SubmitMessage(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.submissions = append(s.submissions, req)
	runID := fmt.Sprintf("run_stub_%d", s.seq)
	return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
}

func (s *stubScheduler) IsRunActive(_ string) bool { return false }

func (s *stubScheduler) ActiveRunID(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeRuns[sessionID]
}

func (s *stubScheduler) RunDoneChannel(_ string) <-chan struct{} { return nil }

func (s *stubScheduler) ReleaseLLMSlot(_ context.Context, _, _, _, _ string) error { return nil }

func (s *stubScheduler) ReacquireLLMSlot(_ context.Context, _, _ string, _ int) error { return nil }

type stubAuthResolver struct {
	modes map[string]ports.AuthMode
}

func (r stubAuthResolver) ResolveAuthMode(_ context.Context, harnessID string) (ports.AuthMode, error) {
	if m, ok := r.modes[harnessID]; ok {
		return m, nil
	}
	return ports.AuthModeUnknown, nil
}

type stubPrecheckRunner struct {
	fn func(ctx context.Context, cmd, cwd string, timeout time.Duration) automation.PrecheckResult
}

func (r stubPrecheckRunner) Run(ctx context.Context, cmd, cwd string, timeout time.Duration) automation.PrecheckResult {
	return r.fn(ctx, cmd, cwd, timeout)
}

type stubExecutor struct {
	fn func(ctx context.Context, req ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error)
}

func (e stubExecutor) Execute(ctx context.Context, req ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
	return e.fn(ctx, req)
}

type stubDelivery struct {
	mu       sync.Mutex
	requests []ports.AutomationDeliveryRequest
	res      ports.AutomationDeliveryResult
	err      error
}

func (d *stubDelivery) Deliver(_ context.Context, req ports.AutomationDeliveryRequest) (ports.AutomationDeliveryResult, error) {
	d.mu.Lock()
	d.requests = append(d.requests, req)
	d.mu.Unlock()
	return d.res, d.err
}

func countOutboxEvents(t *testing.T, db *dal.DBPair, entity, entityID string) int64 {
	t.Helper()
	q := db.ReaderQuery.ChangeEvent
	cnt, err := q.WithContext(context.Background()).
		Where(q.Entity.Eq(entity), q.EntityID.Eq(entityID)).
		Count()
	if err != nil {
		t.Fatalf("countOutboxEvents: %v", err)
	}
	return cnt
}

func strPtr(s string) *string { return &s }

func boolPtr(b bool) *bool { return &b }

func mustJSONRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return json.RawMessage(b)
}
