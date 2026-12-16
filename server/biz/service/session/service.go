package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 200
)

// Options configures the unified Session control-plane Service.
type Options struct {
	DB               *dal.DBPair
	JournalStore     *journal.Store
	Journal          *JournalCoordinator
	Runner           RunnerPort
	Bus              *EventBus
	Gate             *ConcurrencyGate
	GitCheckpoint    GitCheckpointPort
	ElloHome         string
	AgyQuotaProvider func() *QuotaSnapshotForUsage
	Logger           *slog.Logger
}

// Service is the unified Session DAG, Run Queue, SSE, Visuals, and Usage facade.
type Service struct {
	db            *dal.DBPair
	journal       *JournalCoordinator
	scheduler     *RunScheduler
	runner        RunnerPort
	bus           *EventBus
	gitCheckpoint GitCheckpointPort
	visuals       *VisualScratchService
	usage         *UsageService
	elloHome      string
	logger        *slog.Logger
}

// NewService constructs a Service wiring DAL, JSONL v4 Journal, RunScheduler,
// EventBus, VisualScratchService, and UsageService.
func NewService(opts Options) (*Service, error) {
	if opts.DB == nil {
		return nil, errors.New("session service requires non-nil DBPair")
	}
	if opts.JournalStore == nil && opts.Journal != nil {
		opts.JournalStore = opts.Journal.Store()
	}
	if opts.JournalStore == nil {
		return nil, errors.New("session service requires non-nil journal.Store")
	}
	bus := opts.Bus
	if bus == nil {
		bus = NewEventBus(BusOptions{})
	}
	gate := opts.Gate
	if gate == nil {
		gate = NewConcurrencyGate(nil, nil)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	jCoord := opts.Journal
	if jCoord == nil {
		jCoord = NewJournalCoordinator(opts.DB, opts.JournalStore)
	}
	sched := NewRunScheduler(RunSchedulerOptions{
		DB:            opts.DB,
		Journal:       jCoord,
		Runner:        opts.Runner,
		Bus:           bus,
		Gate:          gate,
		GitCheckpoint: opts.GitCheckpoint,
		Logger:        logger,
	})
	var visuals *VisualScratchService
	if strings.TrimSpace(opts.ElloHome) != "" {
		visuals = NewVisualScratchService(opts.ElloHome)
	}
	usageSvc := NewUsageService(UsageOptions{
		DB:               opts.DB,
		Gate:             gate,
		AgyQuotaProvider: opts.AgyQuotaProvider,
	})
	return &Service{
		db:            opts.DB,
		journal:       jCoord,
		scheduler:     sched,
		runner:        opts.Runner,
		bus:           bus,
		gitCheckpoint: opts.GitCheckpoint,
		visuals:       visuals,
		usage:         usageSvc,
		elloHome:      opts.ElloHome,
		logger:        logger,
	}, nil
}

// Bus returns the single-session SSE event bus.
func (s *Service) Bus() *EventBus {
	return s.bus
}

// Scheduler returns the underlying RunScheduler.
func (s *Service) Scheduler() *RunScheduler {
	return s.scheduler
}

// Journal returns the underlying JournalCoordinator.
func (s *Service) Journal() *JournalCoordinator {
	return s.journal
}

// CreateSession creates a session, initializes its JSONL v4 journal, and
// supports optional Idempotency-Key deduplication (POST /v1/sessions).
func (s *Service) CreateSession(ctx context.Context, req CreateRequest, idempotencyKey string) (*Response, error) {
	if strings.TrimSpace(req.BotID) == "" {
		return nil, errno.ValidationError.WithMessage("bot_id is required.")
	}
	if strings.TrimSpace(idempotencyKey) != "" {
		hash, err := hashRequestPayload(req)
		if err != nil {
			return nil, err
		}
		if existing, found, err := s.db.Idempotency().Lookup(ctx, idempotencyKey, "POST", "/v1/sessions", hash); err != nil {
			return nil, err
		} else if found && existing != nil {
			var cached Response
			if uErr := json.Unmarshal([]byte(existing.ResponseJSON), &cached); uErr == nil {
				return &cached, nil
			}
		}
		resp, err := s.createSessionInner(ctx, req)
		if err != nil {
			return nil, err
		}
		if raw, mErr := json.Marshal(resp); mErr == nil {
			_, _ = s.db.Idempotency().Save(ctx, &model.IdempotencyKey{
				IdemKey:      idempotencyKey,
				Method:       "POST",
				Route:        "/v1/sessions",
				RequestHash:  hash,
				StatusCode:   201,
				ResponseJSON: string(raw),
			}, dal.DefaultIdempotencyTTL)
		}
		return resp, nil
	}
	return s.createSessionInner(ctx, req)
}

func (s *Service) createSessionInner(ctx context.Context, req CreateRequest) (*Response, error) {
	bot, err := s.requireBot(ctx, req.BotID)
	if err != nil {
		return nil, err
	}
	kind := req.SessionKind
	if kind == "" {
		kind = KindProject
	}
	projectID, wt, err := s.validateSessionScope(ctx, kind, bot.ID, req.ProjectID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	harnessID := NormalizeHarnessID(bot.DefaultHarnessID)
	if req.HarnessID != nil && IsValidHarnessID(string(*req.HarnessID)) {
		harnessID = *req.HarnessID
	}
	ephemeral := kind == KindBtw
	if req.Ephemeral != nil {
		ephemeral = *req.Ephemeral
	}
	var fastOverride *int64
	if req.FastOverride != nil {
		v := boolToInt64(*req.FastOverride)
		fastOverride = &v
	}

	now := s.db.NowISO()
	sid := constants.MustNewPrefixedID(constants.PrefixSession)
	var wtID *string
	if wt != nil {
		id := wt.ID
		wtID = &id
	}
	row := &model.Session{
		ID:                     sid,
		SessionKind:            string(kind),
		BotID:                  bot.ID,
		ProjectID:              projectID,
		WorktreeID:             wtID,
		HarnessID:              string(harnessID),
		Ephemeral:              boolToInt64(ephemeral),
		Title:                  strings.TrimSpace(req.Title),
		ModelOverride:          cloneStringPtr(req.ModelOverride),
		EffortOverride:         cloneStringPtr(req.EffortOverride),
		FastOverride:           fastOverride,
		PermissionModeOverride: cloneStringPtr(req.PermissionModeOverride),
		ComputerTargetOverride: cloneStringPtr(req.ComputerTargetOverride),
		Revision:               1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Session.WithContext(ctx).Create(row); cErr != nil {
			return nil, fmt.Errorf("create session %q: %w", sid, cErr)
		}
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionCreated,
			EntityID: sid,
			Scope:    map[string]string{"bot_id": bot.ID, "session_id": sid},
			Revision: &rev,
			Patch:    sessionCreatedPatch{SessionKind: string(kind), HarnessID: string(harnessID)},
		}}, nil
	})
	if err != nil {
		return nil, err
	}

	cwd := s.resolveSessionCWD(ctx, wtID, bot.ID)
	effModel := resolveEffectiveModel(req.ModelOverride, bot.DefaultModel)
	if _, err := s.journal.InitSession(ctx, sid, cwd, bot.Name, effModel, nil, nil); err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sid)
}

// GetSession loads and hydrates a single session (GET /v1/sessions/{sid}).
func (s *Service) GetSession(ctx context.Context, sessionID string) (*Response, error) {
	row, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	hydrated, err := HydrateSessions(ctx, s.db, []*model.Session{row})
	if err != nil {
		return nil, err
	}
	return &hydrated[0], nil
}

// ListSessions lists sessions with filters and keyset cursor pagination (GET /v1/sessions).
func (s *Service) ListSessions(ctx context.Context, req ListRequest) (*ListResponse, error) {
	limit, err := clampPageLimit(req.Limit)
	if err != nil {
		return nil, err
	}
	decoded, hasCursor, err := DecodeSessionCursor(req.Cursor)
	if err != nil {
		return nil, err
	}
	var cursorPtr *Cursor
	if hasCursor {
		cursorPtr = &decoded
	}
	rows, err := s.querySessionsPage(ctx, req, cursorPtr, limit)
	if err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		c := EncodeSessionCursor(last.Pinned, last.UpdatedAt, last.ID)
		nextCursor = &c
	}
	items, err := HydrateSessions(ctx, s.db, rows)
	if err != nil {
		return nil, err
	}
	return &ListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// PatchSession updates session metadata with optimistic locking (PATCH /v1/sessions/{sid}).
func (s *Service) PatchSession(ctx context.Context, sessionID string, req PatchRequest) (*Response, error) {
	if req.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	existing, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if req.Archived.Set && req.Archived.Value != nil && *req.Archived.Value && existing.SessionKind == string(KindHome) {
		return nil, errno.Conflict.WithMessage("Bot home session cannot be archived.")
	}
	projUpdate, wtUpdate, err := s.resolveWorkspacePatch(ctx, req)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			if errors.Is(lErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessionID))
			}
			return nil, fmt.Errorf("reload session %q for patch: %w", sessionID, lErr)
		}
		if live.Revision != req.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(
				fmt.Sprintf("Session %q revision mismatch: expected %d, current %d.", sessionID, req.ExpectedRevision, live.Revision),
			)
		}
		rev := live.Revision + 1
		assigns, patch := buildSessionPatchAssigns(tx, req, projUpdate, wtUpdate, rev, now)
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session %q: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &rev,
			Patch:    patch,
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sessionID)
}

// DeleteSession deletes a non-home session while holding its session lock
// and rejecting deletion when an active run exists (DELETE /v1/sessions/{sid}).
func (s *Service) DeleteSession(ctx context.Context, sessionID string) error {
	mu := s.scheduler.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	existing, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if existing.SessionKind == string(KindHome) {
		return errno.Conflict.WithMessage("Bot home session cannot be deleted.")
	}
	if err := s.scheduler.assertNoActiveRun(ctx, sessionID); err != nil {
		return err
	}

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, dErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).Delete(); dErr != nil {
			return nil, fmt.Errorf("delete session %q: %w", sessionID, dErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionDeleted,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": existing.BotID, "session_id": sessionID},
		}}, nil
	})
	if err != nil {
		return err
	}
	s.bus.ClearSession(sessionID)
	return nil
}

// ListRecords returns paginated DAG JSONL v4 records via O(k) ReadAt
// (GET /v1/sessions/{sid}/records).
func (s *Service) ListRecords(ctx context.Context, sessionID string, req RecordsRequest) (*RecordsResponse, error) {
	if _, err := s.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}
	limit, err := clampPageLimit(req.Limit)
	if err != nil {
		return nil, err
	}
	effectiveAfter := req.AfterSeq
	if effectiveAfter == nil && req.Cursor != "" {
		seq, hasSeq, cErr := DecodeSeqCursor(req.Cursor)
		if cErr != nil {
			return nil, cErr
		}
		if hasSeq {
			effectiveAfter = &seq
		}
	}
	activeOnly := req.Branch == "" || req.Branch == RecordBranchActive
	nodes, recs, maxChanged, hasMore, err := s.journal.ReadNodesPage(ctx, sessionID, activeOnly, effectiveAfter, req.BeforeSeq, limit)
	if err != nil {
		return nil, err
	}
	items := BuildRecordItems(sessionID, nodes, recs, maxChanged)
	var nextCursor *string
	if hasMore && len(nodes) > 0 {
		c := EncodeSeqCursor(nodes[len(nodes)-1].Seq)
		nextCursor = &c
	}
	return &RecordsResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// StreamSession verifies session existence and streams SSE frames with 15s
// heartbeat and Last-Event-ID replay/resync (GET /v1/sessions/{sid}/stream).
func (s *Service) StreamSession(
	ctx context.Context,
	sessionID, lastEventID string,
	writeFrame func(frame string) error,
) error {
	if _, err := s.requireSession(ctx, sessionID); err != nil {
		return err
	}
	if s.bus == nil {
		return errno.ServiceUnavailable.WithMessage("Session event bus is not configured.")
	}
	return s.bus.StreamSSE(ctx, sessionID, lastEventID, writeFrame)
}

// GetSessionVisual reads an os.Root-confined visual HTML file for sessionID
// (GET /v1/sessions/{sid}/visuals/{filename}).
func (s *Service) GetSessionVisual(ctx context.Context, sessionID, filename string) (*VisualResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if s.visuals == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Visual scratch service is not configured.")
	}
	roots := s.resolveSessionWorkspaceRoots(ctx, sessRow)
	return s.visuals.ReadVisualHTML(sessionID, filename, roots)
}

// GetSessionVisualImage safely reads a magic-byte-verified image referenced
// by a visual card (GET /v1/sessions/{sid}/visuals/image).
func (s *Service) GetSessionVisualImage(ctx context.Context, sessionID, rawPath string) (*SafeImageReadResult, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if s.visuals == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Visual scratch service is not configured.")
	}
	roots := s.resolveSessionWorkspaceRoots(ctx, sessRow)
	return s.visuals.ReadVisualImage(sessionID, rawPath, roots)
}

// GetUsage aggregates FinOps token/cost/heatmap/limit metrics (GET /v1/usage).
func (s *Service) GetUsage(ctx context.Context, q UsageQuery) (*UsageReportResponse, error) {
	return s.usage.GetUsage(ctx, q)
}
