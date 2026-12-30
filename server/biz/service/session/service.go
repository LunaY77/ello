package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/biz/service/utilityllm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/keylock"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	defaultPageLimit                    = 50
	maxPageLimit                        = 200
	defaultAroundSideLimit              = 25
	defaultCompactionBufferTokens int64 = 20000
)

// sessionLivePredicateSQL is the canonical SQLite predicate defining a "live"
// session (live=true) across list filtering and sidebar grouping:
//   - at least one active run (running, queued, waiting_for_user, waiting_for_peer)
//   - OR at least one pending inbox item bound to the session
//   - OR at least one needs_you work item bound to the session
//   - OR unmuted unread records (muted = 0 AND latest_seq > last_read_seq).
//
// Because every term evaluates to non-null 0/1 in SQLite, `live=true` and
// `live=false` (`NOT (...)`) partition the filtered session set cleanly with
// zero overlap and zero omission (muted-unread sessions fall into live=false).
const sessionLivePredicateSQL = "(" +
	"EXISTS (SELECT 1 FROM runs AS r WHERE r.session_id = sessions.id AND r.status IN ('running','queued','waiting_for_user','waiting_for_peer')) " +
	"OR EXISTS (SELECT 1 FROM inbox_items AS i WHERE i.session_id = sessions.id AND i.state = 'pending') " +
	"OR EXISTS (SELECT 1 FROM work_items AS w WHERE w.session_id = sessions.id AND w.status = 'needs_you') " +
	"OR (sessions.muted = 0 AND sessions.latest_seq > sessions.last_read_seq)" +
	")"

// Options configures the unified Session control-plane Service.
type Options struct {
	DB                             *dal.DBPair
	JournalStore                   *daljournal.Store
	Journal                        *sessionjournal.Coordinator
	Runner                         scheduler.RunnerPort
	Bus                            *sse.EventBus
	Gate                           *scheduler.ConcurrencyGate
	GitCheckpoint                  scheduler.GitCheckpointPort
	Redactor                       *eventbus.SecretRedactor
	GlobalActivity                 scheduler.GlobalRunActivityPublisher
	ElloHome                       string
	AgyQuotaProvider               func() *QuotaSnapshotForUsage
	AGYFallbackHostContextProvider func(ctx context.Context) bool
	BotOfferCreator                BotOfferCreatorPort
	OnBotOfferResolved             func(ctx context.Context, ev BotOfferResolvedEvent)
	OnSessionTerminated            func(sessionID string)
	ModelNormalizer                ModelNormalizer
	UtilityLLM                     utilityllm.Completer
	Logger                         *slog.Logger
}

type offerLockKey struct {
	sessionID string
	offerID   string
}

// Service is the unified Session control-plane facade:
// session CRUD, DAG records, message compilation, fork/branch/rewind/handover/
// side-chat flows, inline bot offers, and Usage FinOps aggregation.
type Service struct {
	db                  *dal.DBPair
	journal             *sessionjournal.Coordinator
	scheduler           *scheduler.RunScheduler
	runner              scheduler.RunnerPort
	bus                 *sse.EventBus
	gitCheckpoint       scheduler.GitCheckpointPort
	visuals             *visuals.VisualScratchService
	usage               *UsageService
	redactor            *eventbus.SecretRedactor
	elloHome            string
	logger              *slog.Logger
	promptMu            sync.RWMutex
	offerLocks          keylock.Map[offerLockKey]
	agyFallbackProvider func(ctx context.Context) bool
	botOfferCreator     BotOfferCreatorPort
	onBotOfferResolved  func(ctx context.Context, ev BotOfferResolvedEvent)
	onSessionTerminated func(sessionID string)
	modelNormalizer     ModelNormalizer
	utilityLLM          utilityllm.Completer
	autoTitleInFlight   sync.Map
	autoTitleWG         sync.WaitGroup
	autoTitleClosed     atomic.Bool
	autoTitleCancelMu   sync.Mutex
	autoTitleCancels    map[string]context.CancelFunc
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
	redactor := opts.Redactor
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	bus := opts.Bus
	if bus == nil {
		bus = sse.NewEventBus(sse.BusOptions{Redactor: redactor})
	}
	gate := opts.Gate
	if gate == nil {
		gate = scheduler.NewConcurrencyGate(nil, nil)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	jCoord := opts.Journal
	if jCoord == nil {
		jCoord = sessionjournal.NewCoordinator(opts.DB, opts.JournalStore)
	}
	jCoord.SetRedactor(redactor)
	sched := scheduler.NewRunScheduler(scheduler.RunSchedulerOptions{
		DB:               opts.DB,
		Journal:          jCoord,
		Runner:           opts.Runner,
		Bus:              bus,
		Gate:             gate,
		GitCheckpoint:    opts.GitCheckpoint,
		Redactor:         redactor,
		GlobalActivity:   opts.GlobalActivity,
		OnSessionStopped: opts.OnSessionTerminated,
		Logger:           logger,
	})
	var vis *visuals.VisualScratchService
	if strings.TrimSpace(opts.ElloHome) != "" {
		vis = visuals.NewVisualScratchService(opts.ElloHome)
	}
	usageSvc := NewUsageService(UsageOptions{
		DB:               opts.DB,
		Gate:             gate,
		AgyQuotaProvider: opts.AgyQuotaProvider,
	})
	svc := &Service{
		db:                  opts.DB,
		journal:             jCoord,
		scheduler:           sched,
		runner:              opts.Runner,
		bus:                 bus,
		gitCheckpoint:       opts.GitCheckpoint,
		visuals:             vis,
		usage:               usageSvc,
		redactor:            redactor,
		elloHome:            opts.ElloHome,
		logger:              logger,
		agyFallbackProvider: opts.AGYFallbackHostContextProvider,
		botOfferCreator:     opts.BotOfferCreator,
		onBotOfferResolved:  opts.OnBotOfferResolved,
		onSessionTerminated: opts.OnSessionTerminated,
		modelNormalizer:     opts.ModelNormalizer,
		utilityLLM:          opts.UtilityLLM,
		autoTitleCancels:    make(map[string]context.CancelFunc),
	}
	sched.SetOnRunCompleted(svc.handleRunCompletedAutoTitle)
	return svc, nil
}

// SetBotOfferCreator attaches or replaces the BotOfferCreatorPort used for
// atomic server-side Bot creation when a user accepts an inline Bot offer.
func (s *Service) SetBotOfferCreator(creator BotOfferCreatorPort) {
	if s == nil {
		return
	}
	s.promptMu.Lock()
	s.botOfferCreator = creator
	s.promptMu.Unlock()
}

// SetModelNormalizer attaches a control-plane model normalizer & pool validator
// invoked on session create/patch and bot-offer proposal write paths.
func (s *Service) SetModelNormalizer(fn ModelNormalizer) {
	if s == nil {
		return
	}
	s.promptMu.Lock()
	s.modelNormalizer = fn
	s.promptMu.Unlock()
}

func (s *Service) normalizeHarnessModel(
	ctx context.Context,
	harnessID, rawModel, effort string,
	effortExplicit bool,
) (NormalizedModelSelection, error) {
	trimmedModel := strings.TrimSpace(rawModel)
	trimmedEffort := strings.ToLower(strings.TrimSpace(effort))
	if trimmedModel == "" {
		return NormalizedModelSelection{Effort: trimmedEffort}, nil
	}
	s.promptMu.RLock()
	fn := s.modelNormalizer
	s.promptMu.RUnlock()
	if fn != nil {
		return fn(ctx, harnessID, trimmedModel, trimmedEffort, effortExplicit)
	}
	if sse.NormalizeHarnessID(harnessID) == sse.HarnessAgy {
		idx := strings.LastIndexByte(trimmedModel, '-')
		if idx > 0 && idx < len(trimmedModel)-1 {
			suffix := strings.ToLower(strings.TrimSpace(trimmedModel[idx+1:]))
			switch suffix {
			case "low", "medium", "high", "xhigh":
				base := strings.TrimSpace(trimmedModel[:idx])
				if base != "" {
					eff := suffix
					if effortExplicit && trimmedEffort != "" {
						eff = trimmedEffort
					}
					return NormalizedModelSelection{Model: base, Effort: eff, Folded: true}, nil
				}
			}
		}
	}
	return NormalizedModelSelection{Model: trimmedModel, Effort: trimmedEffort}, nil
}

func (s *Service) getBotOfferCreator() BotOfferCreatorPort {
	s.promptMu.RLock()
	creator := s.botOfferCreator
	s.promptMu.RUnlock()
	return creator
}

// Bus returns the single-session SSE event bus.
func (s *Service) Bus() *sse.EventBus {
	return s.bus
}

// Scheduler returns the underlying RunScheduler.
func (s *Service) Scheduler() *scheduler.RunScheduler {
	return s.scheduler
}

// Journal returns the underlying JournalCoordinator.
func (s *Service) Journal() *sessionjournal.Coordinator {
	return s.journal
}

// --- Session CRUD ---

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
			if _, sErr := s.db.Idempotency().Save(ctx, &model.IdempotencyKey{
				IdemKey:      idempotencyKey,
				Method:       "POST",
				Route:        "/v1/sessions",
				RequestHash:  hash,
				StatusCode:   201,
				ResponseJSON: string(raw),
			}, dal.DefaultIdempotencyTTL); sErr != nil {
				s.logger.WarnContext(ctx, "failed to save create-session idempotency key", "error", sErr)
			}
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
	harnessID := sse.NormalizeHarnessID(bot.DefaultHarnessID)
	if req.HarnessID != nil && sse.IsValidHarnessID(string(*req.HarnessID)) {
		harnessID = *req.HarnessID
	}
	if harnessID == sse.HarnessAgy && req.ModelOverride != nil && strings.TrimSpace(*req.ModelOverride) != "" {
		effortExplicit := req.EffortOverride != nil && strings.TrimSpace(*req.EffortOverride) != ""
		effortVal := ""
		if effortExplicit {
			effortVal = strings.TrimSpace(*req.EffortOverride)
		}
		resolved, mErr := s.normalizeHarnessModel(ctx, string(harnessID), *req.ModelOverride, effortVal, effortExplicit)
		if mErr != nil {
			return nil, mErr
		}
		mCopy := resolved.Model
		req.ModelOverride = &mCopy
		if !effortExplicit && resolved.Folded && resolved.Effort != "" {
			effCopy := resolved.Effort
			req.EffortOverride = &effCopy
		}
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
	permModeStr, err := parsePermissionModeOverride(req.PermissionModeOverride)
	if err != nil {
		return nil, err
	}
	permModeOverride := stringPtrOrNil(permModeStr)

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
		OriginBotID:            sse.CloneStringPtr(req.OriginBotID),
		OriginAutomationID:     sse.CloneStringPtr(req.OriginAutomationID),
		Ephemeral:              boolToInt64(ephemeral),
		Title:                  strings.TrimSpace(req.Title),
		ModelOverride:          sse.CloneStringPtr(req.ModelOverride),
		EffortOverride:         sse.CloneStringPtr(req.EffortOverride),
		FastOverride:           fastOverride,
		PermissionModeOverride: permModeOverride,
		Revision:               1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Session.WithContext(ctx).Create(row); cErr != nil {
			return nil, fmt.Errorf("create session %q: %w", sid, cErr)
		}
		if req.ConnectorRoute != nil {
			connID := strings.TrimSpace(req.ConnectorRoute.ConnectorID)
			peerID := strings.TrimSpace(req.ConnectorRoute.PeerID)
			if connID != "" && peerID != "" {
				route := &model.ConnectorRoute{
					ConnectorID:     connID,
					PeerID:          peerID,
					BotID:           bot.ID,
					ActiveSessionID: sid,
					UpdatedAt:       now,
				}
				if rErr := tx.ConnectorRoute.WithContext(ctx).
					Clauses(clause.OnConflict{
						Columns:   []clause.Column{{Name: "connector_id"}, {Name: "peer_id"}, {Name: "bot_id"}},
						DoUpdates: clause.AssignmentColumns([]string{"active_session_id", "updated_at"}),
					}).
					Create(route); rErr != nil {
					return nil, fmt.Errorf("upsert connector route for session %q: %w", sid, rErr)
				}
			}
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
	if s.visuals != nil {
		if _, scErr := s.visuals.EnsureScratchDir(sid); scErr != nil {
			s.logger.WarnContext(ctx, "failed to pre-create session scratch directory",
				"session_id", sid, "error", scErr)
		}
	}
	return s.GetSession(ctx, sid)
}

// GetSession loads and hydrates a single session (GET /v1/sessions/{sid}).
func (s *Service) GetSession(ctx context.Context, sessionID string) (*Response, error) {
	row, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	hydrated, err := hydrateSessionsWithJournal(
		ctx, s.db, s.journal, s.logger,
		s.scheduler.CurrentActivityForRun,
		s.scheduler.CurrentActivityForSession,
		[]*model.Session{row},
	)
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
	var total int64
	if err := applySessionListFilters(s.db.ReaderDB.WithContext(ctx).Model(&model.Session{}), req).Count(&total).Error; err != nil {
		return nil, fmt.Errorf("count sessions: %w", err)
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
	items, err := hydrateSessionsWithJournal(
		ctx, s.db, s.journal, s.logger,
		s.scheduler.CurrentActivityForRun,
		s.scheduler.CurrentActivityForSession,
		rows,
	)
	if err != nil {
		return nil, err
	}
	return &ListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Total:      int32(total),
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
	if req.PermissionModeOverride.Set {
		permModeStr, permErr := parsePermissionModeOverride(req.PermissionModeOverride.Value)
		if permErr != nil {
			return nil, permErr
		}
		req.PermissionModeOverride.Value = stringPtrOrNil(permModeStr)
	}
	if sse.NormalizeHarnessID(existing.HarnessID) == sse.HarnessAgy &&
		req.ModelOverride.Set && req.ModelOverride.Value != nil &&
		strings.TrimSpace(*req.ModelOverride.Value) != "" {
		effortExplicit := req.EffortOverride.Set && req.EffortOverride.Value != nil &&
			strings.TrimSpace(*req.EffortOverride.Value) != ""
		effortVal := ""
		if effortExplicit {
			effortVal = strings.TrimSpace(*req.EffortOverride.Value)
		}
		resolved, mErr := s.normalizeHarnessModel(ctx, existing.HarnessID, *req.ModelOverride.Value, effortVal, effortExplicit)
		if mErr != nil {
			return nil, mErr
		}
		mCopy := resolved.Model
		req.ModelOverride.Value = &mCopy
		if !effortExplicit && resolved.Folded && resolved.Effort != "" {
			effCopy := resolved.Effort
			req.EffortOverride = OptionalField[string]{Set: true, Value: &effCopy}
		}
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
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessionID))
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
	if req.Archived.Set && req.Archived.Value != nil && *req.Archived.Value && s.onSessionTerminated != nil {
		s.onSessionTerminated(sessionID)
	}
	return s.GetSession(ctx, sessionID)
}

// DeleteSession deletes a non-home session while holding its session lock,
// rejecting deletion when an active run exists, and synchronously cleans up
// the session's JSONL v4 journal file and chat-scratch directory.
func (s *Service) DeleteSession(ctx context.Context, sessionID string) error {
	unlock := s.scheduler.LockSession(sessionID)
	defer unlock()

	existing, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if existing.SessionKind == string(KindHome) {
		return errno.Conflict.WithMessage("Bot home session cannot be deleted.")
	}
	if err := s.scheduler.AssertNoActiveRun(ctx, sessionID); err != nil {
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
	if s.onSessionTerminated != nil {
		s.onSessionTerminated(sessionID)
	}
	s.bus.ClearSession(sessionID)

	// Clean up on-disk session journal and visual scratch artifacts so deleted
	// sessions do not accumulate orphaned files on disk.
	if s.journal != nil {
		if jErr := s.journal.DeleteSessionJournal(sessionID); jErr != nil {
			s.logger.WarnContext(ctx, "failed to remove deleted session journal file", "session_id", sessionID, "error", jErr)
		}
	}
	if s.visuals != nil {
		if vErr := s.visuals.DeleteScratchDir(sessionID); vErr != nil {
			s.logger.WarnContext(ctx, "failed to remove deleted session scratch dir", "session_id", sessionID, "error", vErr)
		}
	} else if scratchDir := safefs.ScratchDirFor(s.elloHome, sessionID); scratchDir != "" {
		if isLink, lErr := safefs.IsSymlinkOrReparsePoint(scratchDir); lErr == nil && !isLink {
			if rErr := os.RemoveAll(scratchDir); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
				s.logger.WarnContext(ctx, "failed to remove deleted session scratch dir", "session_id", sessionID, "error", rErr)
			}
		}
	}
	return nil
}

// ListRecords returns paginated DAG JSONL v4 records via O(k) ReadAt
// (GET /v1/sessions/{sid}/records). Supports forward cursor/after_seq paging,
// backward before_seq paging, and centered around_seq window lookups.
func (s *Service) ListRecords(ctx context.Context, sessionID string, req RecordsRequest) (*RecordsResponse, error) {
	if _, err := s.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}
	activeOnly := req.Branch == "" || req.Branch == RecordBranchActive
	if req.AroundSeq != nil {
		if *req.AroundSeq < 0 {
			return nil, errno.ValidationError.WithMessage("around_seq must be an integer >= 0.")
		}
		if req.AfterSeq != nil || req.BeforeSeq != nil || strings.TrimSpace(req.Cursor) != "" {
			return nil, errno.ValidationError.WithMessage("around_seq cannot be combined with after_seq, before_seq, or cursor.")
		}
		beforeLim, err := clampAroundSideLimit("before_limit", req.BeforeLimit)
		if err != nil {
			return nil, err
		}
		afterLim, err := clampAroundSideLimit("after_limit", req.AfterLimit)
		if err != nil {
			return nil, err
		}
		nodes, recs, maxChanged, hasMoreBefore, hasMoreAfter, err := s.journal.ReadNodesAroundSeq(
			ctx, sessionID, activeOnly, *req.AroundSeq, beforeLim, afterLim,
		)
		if err != nil {
			return nil, err
		}
		items := BuildRecordItems(sessionID, nodes, recs, maxChanged)
		var nextCursor *string
		if hasMoreAfter && len(nodes) > 0 {
			c := EncodeSeqCursor(nodes[len(nodes)-1].Seq)
			nextCursor = &c
		}
		return &RecordsResponse{
			Items:         items,
			NextCursor:    nextCursor,
			HasMore:       hasMoreAfter,
			HasMoreBefore: hasMoreBefore,
			HasMoreAfter:  hasMoreAfter,
		}, nil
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
	nodes, recs, maxChanged, hasMore, err := s.journal.ReadNodesPage(ctx, sessionID, activeOnly, effectiveAfter, req.BeforeSeq, limit)
	if err != nil {
		return nil, err
	}
	items := BuildRecordItems(sessionID, nodes, recs, maxChanged)
	backwardOnly := req.BeforeSeq != nil && effectiveAfter == nil
	var nextCursor *string
	if hasMore && len(nodes) > 0 && !backwardOnly {
		c := EncodeSeqCursor(nodes[len(nodes)-1].Seq)
		nextCursor = &c
	}
	return &RecordsResponse{
		Items:         items,
		NextCursor:    nextCursor,
		HasMore:       hasMore,
		HasMoreBefore: backwardOnly && hasMore,
		HasMoreAfter:  !backwardOnly && hasMore,
	}, nil
}

func clampAroundSideLimit(name string, raw *int) (int, error) {
	if raw == nil {
		return defaultAroundSideLimit, nil
	}
	if *raw < 0 || *raw > maxPageLimit {
		return 0, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be between 0 and %d.", name, maxPageLimit))
	}
	return *raw, nil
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

// StreamSessionFrames verifies session existence and streams structured SSE
// WireFrames directly to writeFrame without intermediate string assembly.
func (s *Service) StreamSessionFrames(
	ctx context.Context,
	sessionID, lastEventID string,
	writeFrame func(frame sse.WireFrame) error,
) error {
	if _, err := s.requireSession(ctx, sessionID); err != nil {
		return err
	}
	if s.bus == nil {
		return errno.ServiceUnavailable.WithMessage("Session event bus is not configured.")
	}
	return s.bus.StreamSSEFrames(ctx, sessionID, lastEventID, writeFrame)
}

// GetSessionVisual reads an os.Root-confined visual HTML file for sessionID
// (GET /v1/sessions/{sid}/visuals/{filename}).
func (s *Service) GetSessionVisual(ctx context.Context, sessionID, filename string) (*visuals.VisualResponse, error) {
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
func (s *Service) GetSessionVisualImage(ctx context.Context, sessionID, rawPath string) (*visuals.SafeImageReadResult, error) {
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

// --- Message ingress, queue, run control, and compaction ---

// SendMessage accepts user segments[]/parts[], validates reply_to_node_id,
// enforces Idempotency-Key replay, and submits to RunScheduler (POST /v1/sessions/{sid}/messages).
func (s *Service) SendMessage(
	ctx context.Context,
	sessionID string,
	req MessageIngressRequest,
	idempotencyKey string,
) (*MessageIngressResponse, error) {
	route := "/v1/sessions/" + sessionID + "/messages"
	if strings.TrimSpace(idempotencyKey) != "" {
		hash, err := hashRequestPayload(req)
		if err != nil {
			return nil, err
		}
		if existing, found, err := s.db.Idempotency().Lookup(ctx, idempotencyKey, "POST", route, hash); err != nil {
			return nil, err
		} else if found && existing != nil {
			var cached MessageIngressResponse
			if uErr := json.Unmarshal([]byte(existing.ResponseJSON), &cached); uErr == nil {
				cached.Replayed = true
				return &cached, nil
			}
		}
		resp, err := s.sendMessageInner(ctx, sessionID, req)
		if err != nil {
			return nil, err
		}
		if raw, mErr := json.Marshal(resp); mErr == nil {
			if _, sErr := s.db.Idempotency().Save(ctx, &model.IdempotencyKey{
				IdemKey:      idempotencyKey,
				Method:       "POST",
				Route:        route,
				RequestHash:  hash,
				StatusCode:   202,
				ResponseJSON: string(raw),
			}, dal.DefaultIdempotencyTTL); sErr != nil {
				s.logger.WarnContext(ctx, "failed to save send-message idempotency key", "error", sErr)
			}
		}
		return resp, nil
	}
	return s.sendMessageInner(ctx, sessionID, req)
}

func (s *Service) sendMessageInner(ctx context.Context, sessionID string, req MessageIngressRequest) (*MessageIngressResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if req.ReplyToNodeID != nil && strings.TrimSpace(*req.ReplyToNodeID) != "" {
		if err := s.verifyNodeBelongsToSession(ctx, sessionID, *req.ReplyToNodeID); err != nil {
			return nil, err
		}
	}
	compiled, err := CompileMessagePayload(ctx, s.db, sessRow, req.Segments, req.Parts)
	if err != nil {
		return nil, err
	}
	inputID := constants.MustNewPrefixedID("inp_")
	botIDs := make([]string, 0, len(compiled.MentionedBots))
	for _, m := range compiled.MentionedBots {
		botIDs = append(botIDs, m.BotID)
	}
	runInput := scheduler.RunInputItem{
		InputID:         inputID,
		Text:            compiled.FullText,
		Parts:           compiled.Parts,
		Segments:        compiled.SerializedSegments,
		MentionedBotIDs: botIDs,
		ReplyToNodeID:   sse.CloneStringPtr(req.ReplyToNodeID),
		SourceKind:      "app",
	}
	mode := req.DeliveryMode
	if mode == "" {
		mode = scheduler.DeliveryAuto
	}
	sub, err := s.scheduler.SubmitMessage(ctx, sessionID, runInput, mode, "user", nil)
	if err != nil {
		return nil, err
	}
	if len(compiled.CodeCommentIDs) > 0 {
		if cErr := s.markCodeCommentsSent(ctx, compiled.CodeCommentIDs); cErr != nil {
			s.logger.WarnContext(ctx, "failed to transition attached code comments to sent",
				"session_id", sessionID, "error", cErr)
		}
	}
	return &MessageIngressResponse{
		SessionID:     sessionID,
		Disposition:   sub.Disposition,
		DeliveryMode:  sub.DeliveryMode,
		InputID:       inputID,
		RunID:         sub.RunID,
		NodeID:        sub.NodeID,
		QueueItemID:   sub.QueueItemID,
		RenderedText:  compiled.RenderedText,
		MentionedBots: compiled.MentionedBots,
		FileMentions:  compiled.FileMentions,
		ChatMentions:  compiled.ChatMentions,
		Commands:      compiled.Commands,
		Skills:        compiled.Skills,
		Replayed:      false,
	}, nil
}

// ListQueue lists pending Steer/Queue entries (GET /v1/sessions/{sid}/queue).
func (s *Service) ListQueue(ctx context.Context, sessionID string) (*QueueListResponse, error) {
	rows, err := s.scheduler.ListQueue(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	items := make([]scheduler.QueueItemResponse, 0, len(rows))
	for _, r := range rows {
		items = append(items, scheduler.FormatQueueItemResponse(r))
	}
	return &QueueListResponse{Items: items}, nil
}

// PatchQueueItem edits a queued item's content or delivery mode (PATCH /v1/sessions/{sid}/queue/{qid}).
func (s *Service) PatchQueueItem(ctx context.Context, sessionID, queueItemID string, req QueueItemPatchRequest) (*scheduler.QueueItemResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var compiledInput *scheduler.RunInputItem
	if len(req.Segments) > 0 || len(req.Parts) > 0 {
		compiled, cErr := CompileMessagePayload(ctx, s.db, sessRow, req.Segments, req.Parts)
		if cErr != nil {
			return nil, cErr
		}
		botIDs := make([]string, 0, len(compiled.MentionedBots))
		for _, m := range compiled.MentionedBots {
			botIDs = append(botIDs, m.BotID)
		}
		compiledInput = &scheduler.RunInputItem{
			InputID:         constants.MustNewPrefixedID("inp_"),
			Text:            compiled.FullText,
			Parts:           compiled.Parts,
			Segments:        compiled.SerializedSegments,
			MentionedBotIDs: botIDs,
			SourceKind:      "app",
		}
	}
	updated, err := s.scheduler.UpdateQueueItem(ctx, sessionID, queueItemID, compiledInput, req.DeliveryMode)
	if err != nil {
		return nil, err
	}
	resp := scheduler.FormatQueueItemResponse(updated)
	return &resp, nil
}

// DeleteQueueItem cancels a queued message (DELETE /v1/sessions/{sid}/queue/{qid}).
func (s *Service) DeleteQueueItem(ctx context.Context, sessionID, queueItemID string) error {
	_, err := s.scheduler.DeleteQueueItem(ctx, sessionID, queueItemID)
	return err
}

// PromoteQueueItem promotes a queued item to front and tries live steer / immediate run
// (POST /v1/sessions/{sid}/queue/{qid}/promote).
func (s *Service) PromoteQueueItem(ctx context.Context, sessionID, queueItemID string) (*scheduler.QueueItemResponse, error) {
	promoted, err := s.scheduler.PromoteQueueItem(ctx, sessionID, queueItemID)
	if err != nil {
		return nil, err
	}
	resp := scheduler.FormatQueueItemResponse(promoted)
	return &resp, nil
}

// StopSession stops the session's active run (POST /v1/sessions/{sid}/stop).
func (s *Service) StopSession(ctx context.Context, sessionID string) (*StopSessionResponse, error) {
	runRow, stopped, err := s.scheduler.StopSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !stopped || runRow == nil {
		return &StopSessionResponse{SessionID: sessionID, Stopped: false}, nil
	}
	st := scheduler.RunStatus(runRow.Status)
	return &StopSessionResponse{
		SessionID: sessionID,
		RunID:     &runRow.ID,
		Status:    &st,
		Stopped:   true,
	}, nil
}

// CancelSession aliases StopSession (POST /v1/sessions/{sid}/cancel).
func (s *Service) CancelSession(ctx context.Context, sessionID string) (*StopSessionResponse, error) {
	return s.StopSession(ctx, sessionID)
}

const forceStopWaitTimeout = 5 * time.Second

// CancelSessionRun cancels any active run on sessionID and waits up to a
// bounded grace timeout for the active run goroutine and harness subprocess to
// exit cleanly. Its signature matches bot.RunCanceller directly so app wiring
// can pass s.CancelSessionRun to botSvc.SetRunCanceller.
func (s *Service) CancelSessionRun(ctx context.Context, sessionID string) error {
	if s == nil || s.scheduler == nil {
		return nil
	}
	resp, err := s.StopSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if resp != nil && resp.Stopped {
		waitCtx, cancel := context.WithTimeout(ctx, forceStopWaitTimeout)
		defer cancel()
		_ = s.scheduler.WaitActiveRun(waitCtx, sessionID)
	}
	return nil
}

// ResumeSession resumes an interrupted session (POST /v1/sessions/{sid}/resume).
func (s *Service) ResumeSession(ctx context.Context, sessionID string, req scheduler.ResumeSessionRequest) (*ResumeSessionResponse, error) {
	runRow, err := s.scheduler.ResumeSession(ctx, sessionID, req)
	if err != nil {
		return nil, err
	}
	updated, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return &ResumeSessionResponse{
		SessionID:     sessionID,
		RunID:         runRow.ID,
		Status:        scheduler.RunStatus(runRow.Status),
		ModelOverride: sse.CloneStringPtr(updated.ModelOverride),
	}, nil
}

// CompactSession writes a DAG v4 compaction checkpoint and updates context token
// watermarks using offline BPE token estimation (POST /v1/sessions/{sid}/compact).
func (s *Service) CompactSession(ctx context.Context, sessionID string, req CompactSessionRequest) (*CompactSessionResponse, error) {
	unlock := s.scheduler.LockSession(sessionID)
	defer unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.scheduler.AssertNoActiveRun(ctx, sessionID); err != nil {
		return nil, err
	}
	harnessID := sse.NormalizeHarnessID(sessRow.HarnessID)
	itemNodes, itemRecs, estTokens, err := s.loadActiveItemNodesAndRecords(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	tokensBefore := max(sessRow.ContextTokens, estTokens)
	if len(itemRecs) == 0 {
		return &CompactSessionResponse{
			SessionID:    sessionID,
			HarnessID:    harnessID,
			Compacted:    false,
			TokensBefore: tokensBefore,
			TokensAfter:  tokensBefore,
			Revision:     sessRow.Revision,
		}, nil
	}

	firstKeptNodeID, keptTailTokens := selectCompactionFirstKeptTurn(itemNodes, itemRecs)
	summary := buildCompactionSummaryText(sessionID, itemRecs, req.Instructions)
	cpNode, err := s.journal.AppendCompaction(ctx, sessionID, summary, firstKeptNodeID, tokensBefore)
	if err != nil {
		return nil, err
	}
	summaryTokens := max(int64(1), sessionjournal.EstimateTokenCount(summary))
	tokensAfter := min(tokensBefore, summaryTokens+keptTailTokens)
	breakdown := buildCompactedContextBreakdown(sessRow, tokensAfter)
	newRev, err := s.commitCompactionTx(ctx, sessionID, cpNode.NodeID, tokensBefore, tokensAfter, breakdown)
	if err != nil {
		return nil, err
	}
	if s.bus != nil && !s.bus.IsClosed() {
		prev := tokensBefore
		_, _ = s.bus.Publish(sessionID, sse.EventContextUpdated, harnessID, nil, sse.ContextUpdatedEventPayload{
			Tokens:        tokensAfter,
			PrevTokens:    &prev,
			Window:        sessRow.ContextWindow,
			ContextTokens: tokensAfter,
			ContextWindow: sessRow.ContextWindow,
			Breakdown:     breakdown,
			Kind:          "context_compacted",
			TokensBefore:  tokensBefore,
			TokensAfter:   tokensAfter,
		})
	}
	return &CompactSessionResponse{
		SessionID:        sessionID,
		HarnessID:        harnessID,
		Compacted:        true,
		TokensBefore:     tokensBefore,
		TokensAfter:      tokensAfter,
		SavedTokens:      max(int64(0), tokensBefore-tokensAfter),
		CheckpointNodeID: &cpNode.NodeID,
		SummaryPreview:   sessionjournal.TruncateRunes(summary, 280),
		Revision:         newRev,
	}, nil
}

// --- Internal helpers & scope validation ---

func (s *Service) loadActiveItemNodesAndRecords(
	ctx context.Context,
	sessionID string,
) ([]*model.SessionNode, []*daljournal.Record, int64, error) {
	nodes, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil {
		return nil, nil, 0, err
	}
	// Scope active item scanning and token estimation to the effective context
	// window starting from the latest KindCompaction checkpoint (if present) so
	// repeated manual /compact calls never re-count already compacted turns.
	startIdx := 0
	var estTokens int64
	latestCompIdx := -1
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i] != nil && recs[i].Kind == daljournal.KindCompaction {
			latestCompIdx = i
			break
		}
	}
	if latestCompIdx >= 0 {
		var comp struct {
			Summary         string `json:"summary"`
			FirstKeptNodeID string `json:"first_kept_node_id"`
		}
		if json.Unmarshal(recs[latestCompIdx].Data, &comp) == nil {
			if summary := strings.TrimSpace(comp.Summary); summary != "" {
				estTokens += sessionjournal.EstimateTokenCount(summary)
			}
			startIdx = latestCompIdx + 1
			if target := strings.TrimSpace(comp.FirstKeptNodeID); target != "" {
				for i, n := range nodes {
					if n != nil && n.NodeID == target {
						startIdx = i
						break
					}
				}
			}
		} else {
			startIdx = latestCompIdx + 1
		}
	}

	itemNodes := make([]*model.SessionNode, 0, len(recs)-startIdx)
	itemRecs := make([]*daljournal.Record, 0, len(recs)-startIdx)
	for i := startIdx; i < len(recs); i++ {
		r := recs[i]
		if r == nil || r.Kind != daljournal.KindItem {
			continue
		}
		var node *model.SessionNode
		if i < len(nodes) {
			node = nodes[i]
		}
		itemNodes = append(itemNodes, node)
		itemRecs = append(itemRecs, r)
		estTokens += sessionjournal.EstimateTokenCount(string(r.Data))
	}
	return itemNodes, itemRecs, estTokens, nil
}

// selectCompactionFirstKeptTurn picks a tool-pair-safe user-turn boundary to
// preserve verbatim after compaction. When at least two user turns exist, it
// keeps the latest complete user turn (`User -> ToolCalls -> Assistant`); when
// only a single user turn exists, it returns `""` so the entire completed turn
// is replaced by the checkpoint summary.
func selectCompactionFirstKeptTurn(
	itemNodes []*model.SessionNode,
	itemRecs []*daljournal.Record,
) (firstKeptNodeID string, keptTailTokens int64) {
	userIndices := make([]int, 0, 8)
	for i, rec := range itemRecs {
		isUser := false
		if i < len(itemNodes) && itemNodes[i] != nil && itemNodes[i].Role != nil {
			isUser = *itemNodes[i].Role == "user"
		} else if rec != nil {
			var env struct {
				Item *sessionjournal.StoredJournalItem `json:"item"`
			}
			if json.Unmarshal(rec.Data, &env) == nil && env.Item != nil {
				isUser = env.Item.Role == "user" || env.Item.Type == "user_message"
			}
		}
		if isUser {
			userIndices = append(userIndices, i)
		}
	}
	if len(userIndices) < 2 {
		return "", 0
	}
	cutIdx := userIndices[len(userIndices)-1]
	nodeID := itemRecs[cutIdx].NodeID
	if cutIdx < len(itemNodes) && itemNodes[cutIdx] != nil && itemNodes[cutIdx].NodeID != "" {
		nodeID = itemNodes[cutIdx].NodeID
	}
	var tailTokens int64
	for i := cutIdx; i < len(itemRecs); i++ {
		if itemRecs[i] != nil {
			tailTokens += sessionjournal.EstimateTokenCount(string(itemRecs[i].Data))
		}
	}
	return nodeID, tailTokens
}

func buildCompactionSummaryText(sessionID string, itemRecs []*daljournal.Record, instructions *string) string {
	summary := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:        sessionjournal.HandoffLatestStatus,
		SourceSessionID: sessionID,
		Records:         itemRecs,
	})
	if instructions != nil && strings.TrimSpace(*instructions) != "" {
		return fmt.Sprintf("Compaction focus: %s\n\n%s", strings.TrimSpace(*instructions), summary)
	}
	return summary
}

func buildCompactedContextBreakdown(sessRow *model.Session, tokensAfter int64) *sse.ContextBreakdown {
	existing := parseContextBreakdown(sessRow.ContextBreakdownJSON)
	buffer := defaultCompactionBufferTokens
	var sysPrompt, sysTools, skills, memFiles int64
	if existing != nil {
		if existing.AutocompactBuffer > 0 {
			buffer = existing.AutocompactBuffer
		}
		fixedOverhead := existing.SystemPrompt + existing.SystemTools + existing.Skills + existing.MemoryFiles
		if fixedOverhead > 0 && fixedOverhead <= tokensAfter {
			sysPrompt = existing.SystemPrompt
			sysTools = existing.SystemTools
			skills = existing.Skills
			memFiles = existing.MemoryFiles
		}
	}
	messages := max(int64(0), tokensAfter-sysPrompt-sysTools-skills-memFiles)
	freeSpace := max(int64(0), sessRow.ContextWindow-tokensAfter-buffer)
	return &sse.ContextBreakdown{
		Precision:         "estimated",
		SystemPrompt:      sysPrompt,
		SystemTools:       sysTools,
		Skills:            skills,
		MemoryFiles:       memFiles,
		Messages:          messages,
		AutocompactBuffer: buffer,
		FreeSpace:         freeSpace,
	}
}

func (s *Service) commitCompactionTx(
	ctx context.Context,
	sessionID, checkpointNodeID string,
	tokensBefore, tokensAfter int64,
	breakdown *sse.ContextBreakdown,
) (int64, error) {
	now := s.db.NowISO()
	var newRev int64
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session %q for compaction: %w", sessionID, lErr)
		}
		newRev = live.Revision + 1
		assigns := []field.AssignExpr{
			tx.Session.ContextPrevTokens.Value(tokensBefore),
			tx.Session.ContextTokens.Value(tokensAfter),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		}
		if sse.NormalizeHarnessID(live.HarnessID) != sse.HarnessNative &&
			live.HarnessRef != nil && strings.TrimSpace(*live.HarnessRef) != "" {
			assigns = append(assigns, tx.Session.HarnessRefStale.Value(1))
		}
		if breakdown != nil {
			if raw, mErr := json.Marshal(breakdown); mErr == nil {
				assigns = append(assigns, tx.Session.ContextBreakdownJSON.Value(string(raw)))
			}
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session %q context after compaction: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &newRev,
			Patch: sessionCompactionPatch{
				ContextTokens:     tokensAfter,
				ContextPrevTokens: tokensBefore,
				CheckpointNodeID:  checkpointNodeID,
			},
		}}, nil
	})
	return newRev, err
}

func (s *Service) resolveSessionWorkspaceRoots(ctx context.Context, sessRow *model.Session) []string {
	var roots []string
	appendRoot := func(dir string) {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			return
		}
		cleaned := filepath.Clean(trimmed)
		for _, existing := range roots {
			if existing == cleaned {
				return
			}
		}
		roots = append(roots, cleaned)
	}
	if sessRow.WorktreeID != nil && *sessRow.WorktreeID != "" {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil && wt.Path != "" {
			appendRoot(wt.Path)
		}
	}
	if sessRow.ProjectID != nil && *sessRow.ProjectID != "" {
		if p, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(*sessRow.ProjectID)).First(); err == nil && p.RootPath != "" {
			appendRoot(p.RootPath)
		}
	}
	elloHome := strings.TrimSpace(s.elloHome)
	if elloHome == "" {
		elloHome = strings.TrimSpace(os.Getenv("ELLO_HOME"))
	}
	if elloHome != "" {
		if safeBotID, err := memory.ValidateSafeSegment(strings.TrimSpace(sessRow.BotID), "bot_id"); err == nil {
			appendRoot(filepath.Join(elloHome, "bots", safeBotID, "workspace"))
		}
		for _, itemID := range scheduler.CollectLinkedWorkItemIDs(ctx, s.db, sessRow.ID) {
			if safeItemID, err := memory.ValidateSafeSegment(itemID, "item_id"); err == nil {
				appendRoot(filepath.Join(elloHome, "items", safeItemID, "artifacts"))
			}
		}
	}
	return roots
}

func applySessionListFilters(db *gorm.DB, req ListRequest) *gorm.DB {
	if req.BotID != "" {
		db = db.Where("bot_id = ?", req.BotID)
	}
	if req.OriginBotID != "" {
		db = db.Where("origin_bot_id = ?", req.OriginBotID)
	}
	if req.ParentSessionID != "" {
		db = db.Where("parent_session_id = ?", req.ParentSessionID)
	}
	if req.OriginAutomationID != "" {
		db = db.Where("origin_automation_id = ?", req.OriginAutomationID)
	}
	if req.ProjectID != "" {
		db = db.Where("project_id = ?", req.ProjectID)
	}
	if req.WorktreeID != "" {
		db = db.Where("worktree_id = ?", req.WorktreeID)
	}
	if req.SessionKind != "" {
		db = db.Where("session_kind = ?", string(req.SessionKind))
	} else if req.IncludeHome != nil && !*req.IncludeHome {
		db = db.Where("session_kind != ?", string(KindHome))
	}
	if !req.IncludeEphemeral {
		db = db.Where("ephemeral = 0")
	}
	if !req.IncludeArchived {
		db = db.Where("archived_at IS NULL")
	}
	if req.UnreadOnly {
		db = db.Where("latest_seq > last_read_seq")
	}
	if req.Live != nil {
		if *req.Live {
			db = db.Where(sessionLivePredicateSQL)
		} else {
			db = db.Where("NOT " + sessionLivePredicateSQL)
		}
	}
	if q := strings.TrimSpace(req.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		db = db.Where("LOWER(title) LIKE ?", like)
	}
	return db
}

func (s *Service) querySessionsPage(
	ctx context.Context,
	req ListRequest,
	cursor *Cursor,
	limit int,
) ([]*model.Session, error) {
	db := applySessionListFilters(s.db.ReaderDB.WithContext(ctx).Model(&model.Session{}), req)
	if cursor != nil {
		db = db.Where(
			"(pinned < ?) OR (pinned = ? AND updated_at < ?) OR (pinned = ? AND updated_at = ? AND id < ?)",
			cursor.Pinned, cursor.Pinned, cursor.UpdatedAt, cursor.Pinned, cursor.UpdatedAt, cursor.ID,
		)
	}
	var rows []*model.Session
	if err := db.Order("pinned DESC, updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return rows, nil
}

func (s *Service) validateSessionScope(
	ctx context.Context,
	kind Kind,
	botID string,
	projectID, worktreeID *string,
) (*string, *model.Worktree, error) {
	if kind == KindHome {
		return nil, nil, s.validateHomeScope(ctx, botID, projectID, worktreeID)
	}
	resolvedProject, wt, err := s.resolveWorktreeScope(ctx, projectID, worktreeID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.ensureProjectExists(ctx, resolvedProject); err != nil {
		return nil, nil, err
	}
	return resolvedProject, wt, nil
}

func (s *Service) validateHomeScope(ctx context.Context, botID string, projectID, worktreeID *string) error {
	if (projectID != nil && *projectID != "") || (worktreeID != nil && *worktreeID != "") {
		return errno.InvalidRequest.WithMessage("Home session must not bind a project_id or worktree_id.")
	}
	sess := s.db.ReaderQuery.Session
	existing, err := sess.WithContext(ctx).
		Where(sess.BotID.Eq(botID), sess.SessionKind.Eq(string(KindHome)), sess.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return fmt.Errorf("check existing home session for bot %q: %w", botID, err)
	}
	if existing != nil {
		return errno.Conflict.WithMessage(fmt.Sprintf("Bot %q already has an active home session %q.", botID, existing.ID))
	}
	return nil
}

func (s *Service) resolveWorktreeScope(ctx context.Context, projectID, worktreeID *string) (*string, *model.Worktree, error) {
	resolvedProject := sse.CloneStringPtr(projectID)
	if worktreeID == nil || *worktreeID == "" {
		return resolvedProject, nil, nil
	}
	row, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Worktree %q not found.", *worktreeID))
		}
		return nil, nil, fmt.Errorf("load worktree %q: %w", *worktreeID, err)
	}
	if resolvedProject != nil && *resolvedProject != "" && row.ProjectID != *resolvedProject {
		return nil, nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Worktree %q does not belong to project %q.", *worktreeID, *resolvedProject),
		)
	}
	pid := row.ProjectID
	return &pid, row, nil
}

func (s *Service) ensureProjectExists(ctx context.Context, projectID *string) error {
	if projectID == nil || *projectID == "" {
		return nil
	}
	if _, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(*projectID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage(fmt.Sprintf("Project %q not found.", *projectID))
		}
		return fmt.Errorf("load project %q: %w", *projectID, err)
	}
	return nil
}

func (s *Service) resolveWorkspacePatch(
	ctx context.Context,
	req PatchRequest,
) (OptionalField[string], OptionalField[string], error) {
	proj := req.ProjectID
	wt := req.WorktreeID
	if wt.Set && wt.Value != nil && *wt.Value != "" {
		row, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*wt.Value)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return proj, wt, errno.NotFound.WithMessage(fmt.Sprintf("Worktree %q not found.", *wt.Value))
			}
			return proj, wt, fmt.Errorf("load worktree %q: %w", *wt.Value, err)
		}
		if !proj.Set || proj.Value == nil {
			pid := row.ProjectID
			proj = OptionalField[string]{Set: true, Value: &pid}
		} else if *proj.Value != row.ProjectID {
			return proj, wt, errno.InvalidRequest.WithMessage(
				fmt.Sprintf("Worktree %q does not belong to project %q.", *wt.Value, *proj.Value),
			)
		}
	} else if proj.Set && proj.Value == nil && !wt.Set {
		wt = OptionalField[string]{Set: true, Value: nil}
	}
	if proj.Set {
		if err := s.ensureProjectExists(ctx, proj.Value); err != nil {
			return proj, wt, err
		}
	}
	return proj, wt, nil
}

func buildSessionPatchAssigns(
	tx *query.Query,
	req PatchRequest,
	proj, wt OptionalField[string],
	nextRev int64,
	now string,
) ([]field.AssignExpr, map[string]json.RawMessage) {
	sess := tx.Session
	assigns := []field.AssignExpr{
		sess.Revision.Value(nextRev),
		sess.UpdatedAt.Value(now),
	}
	patch := map[string]json.RawMessage{
		"revision":   mustRawJSON(nextRev),
		"updated_at": mustRawJSON(now),
	}
	assigns = appendMetadataPatchAssigns(tx, assigns, patch, req, proj, wt, now)
	assigns = appendOverridePatchAssigns(tx, assigns, patch, req)
	return assigns, patch
}

func appendMetadataPatchAssigns(
	tx *query.Query,
	assigns []field.AssignExpr,
	patch map[string]json.RawMessage,
	req PatchRequest,
	proj, wt OptionalField[string],
	now string,
) []field.AssignExpr {
	sess := tx.Session
	if req.Title.Set && req.Title.Value != nil {
		title := strings.TrimSpace(*req.Title.Value)
		assigns = append(assigns, sess.Title.Value(title))
		patch["title"] = mustRawJSON(title)
	}
	if proj.Set {
		assigns = append(assigns, nullableStringAssign(sess.ProjectID, proj.Value))
		patch["project_id"] = mustRawJSON(proj.Value)
	}
	if wt.Set {
		assigns = append(assigns, nullableStringAssign(sess.WorktreeID, wt.Value))
		patch["worktree_id"] = mustRawJSON(wt.Value)
	}
	if req.Pinned.Set && req.Pinned.Value != nil {
		v := boolToInt64(*req.Pinned.Value)
		assigns = append(assigns, sess.Pinned.Value(v))
		patch["pinned"] = mustRawJSON(v)
	}
	if req.Muted.Set && req.Muted.Value != nil {
		v := boolToInt64(*req.Muted.Value)
		assigns = append(assigns, sess.Muted.Value(v))
		patch["muted"] = mustRawJSON(v)
	}
	if req.Archived.Set {
		if req.Archived.Value != nil && *req.Archived.Value {
			assigns = append(assigns, sess.ArchivedAt.Value(now))
			patch["archived_at"] = mustRawJSON(now)
		} else {
			assigns = append(assigns, sess.ArchivedAt.Null())
			patch["archived_at"] = json.RawMessage(`null`)
		}
	}
	if req.MarkReadSeq.Set && req.MarkReadSeq.Value != nil {
		assigns = append(assigns, sess.LastReadSeq.Value(*req.MarkReadSeq.Value))
		patch["last_read_seq"] = mustRawJSON(*req.MarkReadSeq.Value)
	}
	return assigns
}

func appendOverridePatchAssigns(
	tx *query.Query,
	assigns []field.AssignExpr,
	patch map[string]json.RawMessage,
	req PatchRequest,
) []field.AssignExpr {
	sess := tx.Session
	if req.ModelOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.ModelOverride, req.ModelOverride.Value))
		patch["model_override"] = mustRawJSON(req.ModelOverride.Value)
	}
	if req.EffortOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.EffortOverride, req.EffortOverride.Value))
		patch["effort_override"] = mustRawJSON(req.EffortOverride.Value)
	}
	if req.FastOverride.Set {
		assigns = append(assigns, nullableBoolInt64Assign(sess.FastOverride, req.FastOverride.Value))
		if req.FastOverride.Value != nil {
			patch["fast_override"] = mustRawJSON(boolToInt64(*req.FastOverride.Value))
		} else {
			patch["fast_override"] = json.RawMessage(`null`)
		}
	}
	if req.PermissionModeOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.PermissionModeOverride, req.PermissionModeOverride.Value))
		patch["permission_mode_override"] = mustRawJSON(req.PermissionModeOverride.Value)
	}
	return assigns
}

// parsePermissionModeOverride validates an optional session
// permission_mode_override value. Empty strings and "inherit" resolve to
// ("", nil) so callers clear the database column to NULL; any unknown literal
// fails with 422 VALIDATION_ERROR before reaching the SQLite CHECK constraint.
func parsePermissionModeOverride(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" || strings.EqualFold(trimmed, "inherit") {
		return "", nil
	}
	switch trimmed {
	case "ask", "accept_edits", "smart_auto", "full_access":
		return trimmed, nil
	default:
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid permission_mode_override %q (allowed: inherit, ask, accept_edits, smart_auto, full_access).", trimmed),
		).WithDetails(map[string]string{
			"field":                    "permission_mode_override",
			"permission_mode_override": trimmed,
			"allowed":                  "inherit,ask,accept_edits,smart_auto,full_access",
		})
	}
}

func stringPtrOrNil(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

type codeCommentSentPatch struct {
	FilePath  string `json:"file_path"`
	Status    string `json:"status"`
	BatchSent bool   `json:"batch_sent"`
}

func (s *Service) markCodeCommentsSent(ctx context.Context, commentIDs []string) error {
	if s.db == nil || len(commentIDs) == 0 {
		return nil
	}
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cc := tx.CodeComment
		rows, err := cc.WithContext(ctx).Where(cc.ID.In(commentIDs...)).Find()
		if err != nil {
			return nil, err
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, row := range rows {
			if row == nil || row.Status != "open" {
				continue
			}
			nextRev := row.Revision + 1
			if _, uErr := cc.WithContext(ctx).
				Where(cc.ID.Eq(row.ID), cc.Status.Eq("open")).
				UpdateSimple(
					cc.Status.Value("sent"),
					cc.Revision.Value(nextRev),
					cc.UpdatedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			revCopy := nextRev
			events = append(events, dal.OutboxEvent{
				Entity:   "code_comment",
				Action:   dal.ChangeActionUpdated,
				EntityID: row.ID,
				Scope: map[string]string{
					"project_id":  row.ProjectID,
					"worktree_id": row.WorktreeID,
					"session_id":  row.SessionID,
				},
				Revision: &revCopy,
				Patch: codeCommentSentPatch{
					FilePath:  row.FilePath,
					Status:    "sent",
					BatchSent: true,
				},
			})
		}
		return events, nil
	})
}

func mustRawJSON(v any) json.RawMessage {
	raw, err := sse.MarshalCanonicalJSONBytes(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return json.RawMessage(raw)
}

func (s *Service) requireSession(ctx context.Context, sessionID string) (*model.Session, error) {
	return s.scheduler.RequireSession(ctx, sessionID)
}

func (s *Service) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q not found.", botID))
		}
		return nil, fmt.Errorf("load bot %q: %w", botID, err)
	}
	return row, nil
}

func clampPageLimit(limit int) (int, error) {
	if limit == 0 {
		return defaultPageLimit, nil
	}
	if limit < 1 || limit > maxPageLimit {
		return 0, errno.InvalidRequest.WithMessage(fmt.Sprintf("Pagination limit must be between 1 and %d.", maxPageLimit))
	}
	return limit, nil
}

func hashRequestPayload(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal payload for idempotency hash: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

func nullableBoolInt64Assign(col field.Int64, val *bool) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(boolToInt64(*val))
}

// StartupRecoveryReport returns the latest server-startup recovery report
// produced by the session scheduler.
func (s *Service) StartupRecoveryReport() scheduler.StartupRecoveryReport {
	if s == nil || s.scheduler == nil {
		return scheduler.StartupRecoveryReport{}
	}
	return s.scheduler.LastRecoveryReport()
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// --- Outbox patch payload types ---

type sessionCreatedPatch struct {
	SessionKind string `json:"session_kind"`
	HarnessID   string `json:"harness_id"`
}

type sessionForkedPatch struct {
	ForkedFromSessionID string `json:"forked_from_session_id"`
	SessionKind         string `json:"session_kind"`
}

type sessionPromotedPatch struct {
	SessionKind string `json:"session_kind"`
	Ephemeral   bool   `json:"ephemeral"`
}

type sessionArchivedPatch struct {
	ArchivedAt string `json:"archived_at"`
}

type sessionHandoverPatch struct {
	BotID                string  `json:"bot_id"`
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type sessionCompactionPatch struct {
	ContextTokens     int64  `json:"context_tokens"`
	ContextPrevTokens int64  `json:"context_prev_tokens"`
	CheckpointNodeID  string `json:"checkpoint_node_id"`
}

type sessionRewindPatch struct {
	RewindID        string  `json:"rewind_id"`
	NewHeadNodeID   *string `json:"new_head_node_id"`
	DiskChangesKept bool    `json:"disk_changes_kept"`
}

type sessionRestorePatch struct {
	RestoredRewindID   string `json:"restored_rewind_id"`
	RestoredHeadNodeID string `json:"restored_head_node_id"`
}

type worktreeOwnerPatch struct {
	OwnerBotID string `json:"owner_bot_id"`
}
