// Package bot implements Ello's first-class Bot lifecycle, single-name
// uniqueness, @mention longest-prefix matching, Home Chat rotation, Bot-Project
// authorization, safe deletion/reassignment policies, and single-level sidebar
// BotFolders.
//
// Cohesive subdomains live in dedicated zero-cycle subpackages:
//   - bot/inbox: 9-kind approval/intervention cards, SHA-256 args_hash
//     verification, and inline AskWaiterRegistry.
//   - bot/memory: os.OpenRoot-confined SOUL.md, Bot/Project Markdown topic
//     memory, and snapshot-backed Memory Tidy with unified diff & rollback.
//   - bot/workitem: flat WorkItem lifecycle, 2-gate done closing checks,
//     shared artifacts & Range-streaming attachments, interactive needs_you
//     asks, and internal agent bridge scoping.
package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/page"
)

var (
	validBotPermModes = map[string]struct{}{
		"inherit": {}, "ask": {}, "accept_edits": {}, "smart_auto": {}, "full_access": {},
	}
	validWhoCanAskModes = map[string]struct{}{
		"owner_only": {}, "whitelist": {}, "any_connector_peer": {},
	}
	validProjectAccessRoles = map[ProjectAccessRole]struct{}{
		ProjectAccessMember:   {},
		ProjectAccessReadOnly: {},
	}
)

// Service manages first-class multi-Bot lifecycle, single-name uniqueness,
// optimistic concurrency, Home Chat rotation, project authorization, and safe
// deletion policies.
type Service struct {
	db                 *dal.DBPair
	homeDir            string
	sandbox            *memory.RootSandbox
	memory             *memory.Service
	waiters            *inbox.AskWaiterRegistry
	runCanceller       RunCanceller
	sessionInvalidator func(botID string)
	modelNormalizer    ModelNormalizer
	logger             *slog.Logger
}

// NewService constructs a Bot Service backed by db and homeDir.
func NewService(db *dal.DBPair, homeDir string, memSvc *memory.Service, logger *slog.Logger) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	sandbox, err := memory.NewRootSandbox(homeDir)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	if memSvc == nil {
		inboxSvc, iErr := inbox.NewService(db, logger)
		if iErr != nil {
			return nil, iErr
		}
		var mErr error
		memSvc, mErr = memory.NewService(db, homeDir, logger,
			memory.WithCandidatePublisher(NewInboxCandidatePublisher(inboxSvc)),
		)
		if mErr != nil {
			return nil, mErr
		}
	}
	return &Service{
		db:      db,
		homeDir: strings.TrimSpace(homeDir),
		sandbox: sandbox,
		memory:  memSvc,
		logger:  logger,
	}, nil
}

// SetAskWaiters attaches an optional AskWaiterRegistry so ResetHomeSession
// with ForceStop=true wakes blocked POST /v1/ask --wait callers
// immediately after committing ignored inbox transitions.
func (s *Service) SetAskWaiters(waiters *inbox.AskWaiterRegistry) {
	if s != nil {
		s.waiters = waiters
	}
}

// SetRunCanceller attaches an optional RunCanceller hook so ResetHomeSession
// with ForceStop=true terminates live active runs and subprocesses before
// rotating the Home Chat.
func (s *Service) SetRunCanceller(fn RunCanceller) {
	if s != nil {
		s.runCanceller = fn
	}
}

// SetSessionInvalidator attaches an optional hook invoked whenever a Bot is
// paused, disabled, archived, or deleted so long-lived harness session bridge
// credentials and idle reactive routes are immediately revoked.
func (s *Service) SetSessionInvalidator(fn func(botID string)) {
	if s != nil {
		s.sessionInvalidator = fn
	}
}

// SetModelNormalizer attaches a control-plane model normalizer & pool validator
// invoked on write paths (Create, Update, and Offer creation) before SQLite WriteTx.
func (s *Service) SetModelNormalizer(fn ModelNormalizer) {
	if s != nil {
		s.modelNormalizer = fn
	}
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
	if s != nil && s.modelNormalizer != nil {
		return s.modelNormalizer(ctx, harnessID, trimmedModel, trimmedEffort, effortExplicit)
	}
	if sse.NormalizeHarnessID(harnessID) == sse.HarnessAgy {
		return foldAGYModelSuffixFallback(trimmedModel, trimmedEffort, effortExplicit), nil
	}
	return NormalizedModelSelection{Model: trimmedModel, Effort: trimmedEffort}, nil
}

func foldAGYModelSuffixFallback(rawModel, effort string, effortExplicit bool) NormalizedModelSelection {
	idx := strings.LastIndexByte(rawModel, '-')
	if idx > 0 && idx < len(rawModel)-1 {
		suffix := strings.ToLower(strings.TrimSpace(rawModel[idx+1:]))
		switch suffix {
		case "low", "medium", "high", "xhigh":
			base := strings.TrimSpace(rawModel[:idx])
			if base != "" {
				eff := suffix
				if effortExplicit && effort != "" {
					eff = effort
				}
				return NormalizedModelSelection{Model: base, Effort: eff, Folded: true}
			}
		}
	}
	return NormalizedModelSelection{Model: rawModel, Effort: effort}
}

func (s *Service) invalidateBotSessions(botID string) {
	if s != nil && s.sessionInvalidator != nil && strings.TrimSpace(botID) != "" {
		s.sessionInvalidator(botID)
	}
}

// GetSoul reads a Bot's SOUL.md document, SHA-256 digest, and strong ETag.
func (s *Service) GetSoul(ctx context.Context, botID string) (*memory.SoulDocument, error) {
	return s.memory.ReadSoul(ctx, botID)
}

// PutSoul atomically updates a Bot's SOUL.md under base_sha256 optimistic
// checking (or unconditional overwrite when force is true).
func (s *Service) PutSoul(ctx context.Context, botID, content, expectedBaseSHA256 string, force bool) (*memory.SoulDocument, error) {
	return s.memory.WriteSoulBySHA256(ctx, botID, content, expectedBaseSHA256, force)
}

// PreparedBot holds validated Bot metadata and initialized on-disk home files
// ready to be inserted inside a caller-controlled SQLite WriteTx.
type PreparedBot struct {
	Row           *model.Bot
	HomeSessionID string
	ProjectIDs    []string
	FolderID      *string
	cleanup       func()
}

// Cleanup removes the prepared on-disk Bot directory when the surrounding
// SQLite transaction rolls back before commit.
func (p *PreparedBot) Cleanup() {
	if p != nil && p.cleanup != nil {
		p.cleanup()
	}
}

// PrepareBotForTx validates CreateBotInput, initializes the Bot's sandboxed
// home directory + SOUL.md/MEMORY.md/AGENTS.md on disk, and constructs the
// ready-to-insert GORM row without committing SQLite state yet.
func (s *Service) PrepareBotForTx(ctx context.Context, in CreateBotInput) (*PreparedBot, error) {
	name, err := ValidateBotName(in.Name)
	if err != nil {
		return nil, err
	}
	nameKey := caseFoldString(name)

	defaults, err := normalizeCreateDefaults(in)
	if err != nil {
		return nil, err
	}
	effortExplicit := strings.TrimSpace(in.DefaultEffort) != ""
	if sse.NormalizeHarnessID(defaults.harnessID) == sse.HarnessAgy {
		if in.DefaultModel != nil && strings.TrimSpace(*in.DefaultModel) != "" {
			resolved, mErr := s.normalizeHarnessModel(ctx, defaults.harnessID, *in.DefaultModel, in.DefaultEffort, effortExplicit)
			if mErr != nil {
				return nil, mErr
			}
			mCopy := resolved.Model
			in.DefaultModel = &mCopy
			if !effortExplicit && resolved.Folded && resolved.Effort != "" {
				defaults.effort = resolved.Effort
			}
		}
		if in.FallbackModel != nil && strings.TrimSpace(*in.FallbackModel) != "" {
			resolved, mErr := s.normalizeHarnessModel(ctx, defaults.harnessID, *in.FallbackModel, "", false)
			if mErr != nil {
				return nil, mErr
			}
			fbCopy := resolved.Model
			in.FallbackModel = &fbCopy
		}
	}
	uniqueProjects := dedupeIDs(in.ProjectIDs)

	if _, found, err := s.findBotByNameKey(ctx, nameKey); err != nil {
		return nil, err
	} else if found {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", name))
	}
	if err := s.ensureProjectsExist(ctx, uniqueProjects); err != nil {
		return nil, err
	}
	if err := s.ensureFolderExists(ctx, in.FolderID); err != nil {
		return nil, err
	}

	botID, err := constants.NewPrefixedID(constants.PrefixBot)
	if err != nil {
		return nil, fmt.Errorf("generate bot id: %w", err)
	}
	homeSessionID, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		return nil, fmt.Errorf("generate home session id: %w", err)
	}

	initialSoul := memory.DefaultSoulContent(name, defaults.role)
	if in.InitialSoul != nil {
		initialSoul = *in.InitialSoul
	}
	soulETag, err := s.memory.EnsureBotLayout(ctx, botID, initialSoul)
	if err != nil {
		return nil, err
	}
	cleanupFn := func() {
		if rmErr := s.sandbox.RemoveSubtree("bots/" + botID); rmErr != nil {
			s.logger.WarnContext(ctx, "bot: failed to clean up sandbox directory after create rollback",
				"bot_id", botID, "error", rmErr)
		}
	}
	if err := s.SyncBotHomeGuidance(ctx, botID, name); err != nil {
		cleanupFn()
		return nil, err
	}

	now := s.db.NowISO()
	row := buildNewBotRow(botID, name, nameKey, soulETag, defaults, in, now)
	return &PreparedBot{
		Row:           row,
		HomeSessionID: homeSessionID,
		ProjectIDs:    uniqueProjects,
		FolderID:      in.FolderID,
		cleanup:       cleanupFn,
	}, nil
}

// InsertPreparedBotInTx inserts the Bot, its project grants, and its Home Chat
// session inside an existing SQLite WriteTx and returns the matching Outbox events.
func (s *Service) InsertPreparedBotInTx(
	ctx context.Context,
	tx *query.Query,
	prep *PreparedBot,
	now string,
) ([]dal.OutboxEvent, error) {
	if prep == nil || prep.Row == nil {
		return nil, errno.InternalError.WithMessage("prepared bot is required")
	}
	row := *prep.Row
	if now != "" {
		row.CreatedAt = now
		row.UpdatedAt = now
	}
	if row.FolderID != nil && strings.TrimSpace(*row.FolderID) != "" && row.FolderPosition <= 0 {
		nextPos, posErr := nextFolderPositionInTx(ctx, tx, strings.TrimSpace(*row.FolderID))
		if posErr != nil {
			return nil, posErr
		}
		row.FolderPosition = nextPos
		prep.Row.FolderPosition = nextPos
	}
	if err := tx.Bot.WithContext(ctx).Create(&row); err != nil {
		return nil, mapBotWriteError(err, row.Name, prep.FolderID)
	}
	for _, pid := range prep.ProjectIDs {
		if err := tx.BotProject.WithContext(ctx).Create(&model.BotProject{
			BotID:      row.ID,
			ProjectID:  pid,
			AccessRole: string(ProjectAccessMember),
			CreatedAt:  row.CreatedAt,
		}); err != nil {
			return nil, mapBotWriteError(err, row.Name, prep.FolderID)
		}
	}
	home := &model.Session{
		ID:          prep.HomeSessionID,
		SessionKind: "home",
		BotID:       row.ID,
		HarnessID:   row.DefaultHarnessID,
		Title:       row.Name,
		Revision:    1,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}
	if err := tx.Session.WithContext(ctx).Create(home); err != nil {
		return nil, mapBotWriteError(err, row.Name, prep.FolderID)
	}
	rev := int64(1)
	return []dal.OutboxEvent{
		{
			Entity:   "bot",
			Action:   dal.ChangeActionCreated,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.ID},
			Revision: &rev,
			Patch:    botCreatedPatch{Name: row.Name},
		},
		{
			Entity:   "session",
			Action:   dal.ChangeActionCreated,
			EntityID: prep.HomeSessionID,
			Scope:    map[string]string{"bot_id": row.ID, "session_id": prep.HomeSessionID},
			Revision: &rev,
			Patch:    sessionCreatedPatch{SessionKind: "home", Title: row.Name},
		},
	}, nil
}

// Create creates a new Bot with an immutable prefixed ULID, initializes its
// sandboxed home directory + default SOUL.md/MEMORY.md via os.OpenRoot, and
// atomically creates its unique Home Chat session + change_events Outbox.
func (s *Service) Create(ctx context.Context, in CreateBotInput) (*View, error) {
	prep, err := s.PrepareBotForTx(ctx, in)
	if err != nil {
		return nil, err
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return s.InsertPreparedBotInTx(ctx, tx, prep, prep.Row.CreatedAt)
	}); err != nil {
		prep.Cleanup()
		return nil, mapBotWriteError(err, prep.Row.Name, in.FolderID)
	}
	s.ensureSessionScratchDir(ctx, prep.HomeSessionID)

	views, err := s.hydrateBots(ctx, []*model.Bot{prep.Row})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// Get fetches a Bot by its immutable prefixed ULID.
func (s *Service) Get(ctx context.Context, botID string) (*View, error) {
	row, err := s.getBotRow(ctx, botID)
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{row})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// GetByName fetches a Bot by case-insensitive canonical single name.
func (s *Service) GetByName(ctx context.Context, rawName string) (*View, error) {
	nameKey, err := NormalizeBotNameKey(rawName)
	if err != nil {
		return nil, err
	}
	row, found, err := s.findBotByNameKey(ctx, nameKey)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", rawName))
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{row})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// GetDetail fetches a Bot along with its lightweight memory statistics.
func (s *Service) GetDetail(ctx context.Context, botID string) (*DetailView, error) {
	view, err := s.Get(ctx, botID)
	if err != nil {
		return nil, err
	}
	stats, err := s.memory.GetMemoryStats(ctx, botID)
	if err != nil {
		return nil, err
	}
	return &DetailView{
		View:        *view,
		MemoryStats: stats,
	}, nil
}

// List returns a cursor-paginated page of Bots with batched runtime hydration.
func (s *Service) List(ctx context.Context, opts ListBotsOptions) (*Page, error) {
	limit := page.ClampLimit(opts.Limit, 50, 200)
	var (
		curFolderPos int64
		curCreatedAt string
		curID        string
		hasCursor    bool
	)
	if opts.Cursor != "" {
		parts, err := page.DecodeCursor(opts.Cursor, 3)
		if err != nil {
			return nil, err
		}
		pos, pErr := strconv.ParseInt(parts[0], 10, 64)
		if pErr != nil || pos < 0 {
			return nil, errno.InvalidRequest.WithMessage("Invalid pagination cursor.")
		}
		curFolderPos = pos
		curCreatedAt = parts[1]
		curID = parts[2]
		hasCursor = true
	}
	includePaused := true
	if opts.IncludePaused != nil {
		includePaused = *opts.IncludePaused
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.Bot{})
	if !opts.IncludeArchived {
		db = db.Where("archived_at IS NULL")
	}
	if !includePaused {
		db = db.Where("paused = 0 AND enabled <> 0")
	}
	if opts.FolderID != nil && strings.TrimSpace(*opts.FolderID) != "" {
		db = db.Where("folder_id = ?", strings.TrimSpace(*opts.FolderID))
	}
	if hasCursor {
		db = db.Where(
			"(folder_position > ?) OR (folder_position = ? AND created_at > ?) OR (folder_position = ? AND created_at = ? AND id > ?)",
			curFolderPos, curFolderPos, curCreatedAt, curFolderPos, curCreatedAt, curID,
		)
	}
	var rows []*model.Bot
	if err := db.Order("folder_position ASC, created_at ASC, id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list bots: %w", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	views, err := s.hydrateBots(ctx, rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded := page.EncodeCursor(strconv.FormatInt(last.FolderPosition, 10), last.CreatedAt, last.ID)
		nextCursor = &encoded
	}
	return &Page{
		Items:      views,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// Update applies partial updates protected by optimistic lock ExpectedRevision.
func (s *Service) Update(ctx context.Context, botID string, in UpdateBotInput) (*View, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	plan, newName, err := buildBotUpdatePlan(in)
	if err != nil {
		return nil, err
	}
	preExisting, err := s.getBotRow(ctx, botID)
	if err != nil {
		return nil, err
	}
	effectiveHarness := preExisting.DefaultHarnessID
	if in.DefaultHarnessID != nil && strings.TrimSpace(*in.DefaultHarnessID) != "" {
		effectiveHarness = strings.TrimSpace(*in.DefaultHarnessID)
	}
	if sse.NormalizeHarnessID(effectiveHarness) == sse.HarnessAgy {
		effortExplicit := in.DefaultEffort != nil && strings.TrimSpace(*in.DefaultEffort) != ""
		effortVal := ""
		if effortExplicit {
			effortVal = strings.TrimSpace(*in.DefaultEffort)
		}
		if plan.setDefaultModel && plan.defaultModel != nil && strings.TrimSpace(*plan.defaultModel) != "" {
			resolved, mErr := s.normalizeHarnessModel(ctx, effectiveHarness, *plan.defaultModel, effortVal, effortExplicit)
			if mErr != nil {
				return nil, mErr
			}
			mCopy := resolved.Model
			plan.defaultModel = &mCopy
			if !effortExplicit && resolved.Folded && resolved.Effort != "" {
				effCopy := resolved.Effort
				plan.defaultEffort = &effCopy
			}
		} else if !plan.setDefaultModel &&
			in.DefaultHarnessID != nil &&
			sse.NormalizeHarnessID(preExisting.DefaultHarnessID) != sse.HarnessAgy &&
			preExisting.DefaultModel != nil &&
			strings.TrimSpace(*preExisting.DefaultModel) != "" {
			resolved, mErr := s.normalizeHarnessModel(ctx, effectiveHarness, *preExisting.DefaultModel, effortVal, effortExplicit)
			if mErr != nil {
				return nil, mErr
			}
			if resolved.Model != strings.TrimSpace(*preExisting.DefaultModel) {
				mCopy := resolved.Model
				plan.setDefaultModel = true
				plan.defaultModel = &mCopy
			}
			if !effortExplicit && resolved.Folded && resolved.Effort != "" {
				effCopy := resolved.Effort
				plan.defaultEffort = &effCopy
			}
		}
		if plan.setFallbackModel && plan.fallbackModel != nil && strings.TrimSpace(*plan.fallbackModel) != "" {
			resolved, mErr := s.normalizeHarnessModel(ctx, effectiveHarness, *plan.fallbackModel, "", false)
			if mErr != nil {
				return nil, mErr
			}
			fbCopy := resolved.Model
			plan.fallbackModel = &fbCopy
		}
	}
	if in.ProjectIDs.Set && !in.ProjectIDs.Null {
		if err := s.ensureProjectsExist(ctx, dedupeIDs(in.ProjectIDs.Value)); err != nil {
			return nil, err
		}
	}
	if in.FolderID.Set {
		if err := s.ensureFolderExists(ctx, in.FolderID.Ptr()); err != nil {
			return nil, err
		}
	}
	if newName != "" {
		owner, found, err := s.findBotByNameKey(ctx, caseFoldString(newName))
		if err != nil {
			return nil, err
		}
		if found && owner.ID != botID {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", newName))
		}
	}

	now := s.db.NowISO()
	var updatedRow *model.Bot
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
			}
			return nil, fmt.Errorf("load bot for update: %w", err)
		}
		if existing.ArchivedAt != nil {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Archived bot %q cannot be updated.", botID))
		}
		if existing.Revision != in.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(
				fmt.Sprintf("Bot %q revision mismatch: expected %d, current %d.", botID, in.ExpectedRevision, existing.Revision),
			)
		}
		txPlan := plan
		if in.FolderID.Set && !in.FolderID.Null {
			targetFolderID := strings.TrimSpace(in.FolderID.Value)
			if _, fErr := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(targetFolderID)).First(); fErr != nil {
				if errors.Is(fErr, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", targetFolderID))
				}
				return nil, fmt.Errorf("check folder: %w", fErr)
			}
			movingIntoNewFolder := existing.FolderID == nil || *existing.FolderID != targetFolderID
			explicitPositivePos := in.FolderPosition != nil && *in.FolderPosition > 0
			if movingIntoNewFolder && !explicitPositivePos {
				nextPos, posErr := nextFolderPositionInTx(ctx, tx, targetFolderID)
				if posErr != nil {
					return nil, posErr
				}
				txPlan.folderPosition = &nextPos
			}
		}

		assigns := buildBotUpdateAssigns(tx, txPlan, existing.Revision+1, now)
		res, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
		}
		if in.ProjectIDs.Set && !in.ProjectIDs.Null {
			unique := dedupeIDs(in.ProjectIDs.Value)
			if err := reconcileBotProjectsInTx(ctx, tx, botID, unique, now); err != nil {
				return nil, err
			}
			txPlan.projectIDs = &unique
		}
		row, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			return nil, err
		}
		updatedRow = row
		rev := row.Revision
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &rev,
			Patch:    txPlan,
		}}, nil
	})
	if err != nil {
		return nil, mapBotWriteError(err, newName, in.FolderID.Ptr())
	}
	if newName != "" && updatedRow != nil {
		if syncErr := s.SyncBotHomeGuidance(ctx, updatedRow.ID, updatedRow.Name); syncErr != nil {
			s.logger.WarnContext(ctx, "bot: failed to sync AGENTS.md after rename",
				"bot_id", updatedRow.ID, "name", updatedRow.Name, "error", syncErr)
		}
	}
	if updatedRow != nil && (updatedRow.Paused != 0 || updatedRow.Enabled == 0) {
		s.invalidateBotSessions(updatedRow.ID)
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{updatedRow})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// Pause pauses a Bot's automated patrols while retaining manual chat capability.
func (s *Service) Pause(ctx context.Context, botID string, expectedRev *int64) (*View, error) {
	return s.setToggleFlag(ctx, botID, "paused", true, expectedRev)
}

// Resume resumes a paused Bot.
func (s *Service) Resume(ctx context.Context, botID string, expectedRev *int64) (*View, error) {
	return s.setToggleFlag(ctx, botID, "paused", false, expectedRev)
}

// Mute silences system notifications for a Bot while keeping unread counts.
func (s *Service) Mute(ctx context.Context, botID string, expectedRev *int64) (*View, error) {
	return s.setToggleFlag(ctx, botID, "muted", true, expectedRev)
}

// Unmute re-enables system notifications for a Bot.
func (s *Service) Unmute(ctx context.Context, botID string, expectedRev *int64) (*View, error) {
	return s.setToggleFlag(ctx, botID, "muted", false, expectedRev)
}

func (s *Service) setToggleFlag(ctx context.Context, botID, flagName string, value bool, expectedRev *int64) (*View, error) {
	now := s.db.NowISO()
	var updated *model.Bot
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
			}
			return nil, fmt.Errorf("load bot: %w", err)
		}
		if existing.ArchivedAt != nil {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Archived bot %q cannot change %q.", botID, flagName))
		}
		targetRev := existing.Revision
		if expectedRev != nil {
			targetRev = *expectedRev
			if existing.Revision != targetRev {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
			}
		}
		nextRev := targetRev + 1
		assigns := []field.AssignExpr{
			tx.Bot.Revision.Value(nextRev),
			tx.Bot.UpdatedAt.Value(now),
		}
		patch := botTogglePatch{field: flagName, value: value}
		if flagName == "paused" {
			assigns = append(assigns,
				tx.Bot.Paused.Value(dalfield.BoolToInt64(value)),
				tx.Bot.Enabled.Value(dalfield.BoolToInt64(!value)),
			)
			patch.syncCompanion = true
			patch.companionKey = "enabled"
			patch.companionVal = !value
		} else {
			assigns = append(assigns, tx.Bot.Muted.Value(dalfield.BoolToInt64(value)))
		}
		res, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(targetRev)).
			UpdateSimple(assigns...)
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
		}
		row, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			return nil, err
		}
		updated = row
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionStateChanged,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &nextRev,
			Patch:    patch,
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	if flagName == "paused" && value {
		s.invalidateBotSessions(botID)
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{updated})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// ---- Project Authorization ----

// GrantProject idempotently authorizes a Bot to access projectID with role.
func (s *Service) GrantProject(ctx context.Context, botID, projectID string, role ProjectAccessRole) (*ProjectGrant, error) {
	if role == "" {
		role = ProjectAccessMember
	}
	if _, ok := validProjectAccessRoles[role]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid project access_role %q.", role))
	}
	if _, err := s.getBotRow(ctx, botID); err != nil {
		return nil, err
	}
	if err := s.ensureProjectsExist(ctx, []string{projectID}); err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	var grant *model.BotProject
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, findErr := tx.BotProject.WithContext(ctx).
			Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
			First()
		switch {
		case findErr == nil:
			if _, err := tx.BotProject.WithContext(ctx).
				Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
				Update(tx.BotProject.AccessRole, string(role)); err != nil {
				return nil, err
			}
			existing.AccessRole = string(role)
			grant = existing
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			grant = &model.BotProject{
				BotID:      botID,
				ProjectID:  projectID,
				AccessRole: string(role),
				CreatedAt:  now,
			}
			if err := tx.BotProject.WithContext(ctx).Create(grant); err != nil {
				return nil, err
			}
		default:
			return nil, findErr
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID, "project_id": projectID},
			Patch: botProjectAccessPatch{
				ProjectAccess: botProjectAccessEntry{
					ProjectID:  projectID,
					AccessRole: role,
					Granted:    true,
				},
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return &ProjectGrant{
		BotID:      grant.BotID,
		ProjectID:  grant.ProjectID,
		AccessRole: ProjectAccessRole(grant.AccessRole),
		CreatedAt:  grant.CreatedAt,
	}, nil
}

// RevokeProject revokes a Bot's authorization on projectID and reports whether
// a grant row was removed.
func (s *Service) RevokeProject(ctx context.Context, botID, projectID string) (bool, error) {
	if _, err := s.getBotRow(ctx, botID); err != nil {
		return false, err
	}
	removed := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, err := tx.BotProject.WithContext(ctx).
			Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
			Delete()
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		removed = true
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID, "project_id": projectID},
			Patch: botProjectAccessPatch{
				ProjectAccess: botProjectAccessEntry{
					ProjectID: projectID,
					Granted:   false,
				},
			},
		}}, nil
	})
	return removed, err
}

// ListProjects returns all Project grants authorized for botID.
func (s *Service) ListProjects(ctx context.Context, botID string) ([]ProjectGrant, error) {
	if _, err := s.getBotRow(ctx, botID); err != nil {
		return nil, err
	}
	rows, err := s.db.ReaderQuery.BotProject.WithContext(ctx).
		Where(s.db.ReaderQuery.BotProject.BotID.Eq(botID)).
		Order(s.db.ReaderQuery.BotProject.CreatedAt.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list bot projects: %w", err)
	}
	out := make([]ProjectGrant, len(rows))
	for i, r := range rows {
		out[i] = ProjectGrant{
			BotID:      r.BotID,
			ProjectID:  r.ProjectID,
			AccessRole: ProjectAccessRole(r.AccessRole),
			CreatedAt:  r.CreatedAt,
		}
	}
	return out, nil
}

// IsProjectAuthorized reports whether botID holds an active grant on projectID.
func (s *Service) IsProjectAuthorized(ctx context.Context, botID, projectID string) (bool, error) {
	cnt, err := s.db.ReaderQuery.BotProject.WithContext(ctx).
		Where(
			s.db.ReaderQuery.BotProject.BotID.Eq(botID),
			s.db.ReaderQuery.BotProject.ProjectID.Eq(projectID),
		).
		Count()
	if err != nil {
		return false, fmt.Errorf("check bot project auth: %w", err)
	}
	return cnt > 0, nil
}

func reconcileBotProjectsInTx(ctx context.Context, tx *query.Query, botID string, desired []string, now string) error {
	existing, err := tx.BotProject.WithContext(ctx).Where(tx.BotProject.BotID.Eq(botID)).Find()
	if err != nil {
		return fmt.Errorf("list bot projects: %w", err)
	}
	desiredSet := make(map[string]struct{}, len(desired))
	for _, pid := range desired {
		desiredSet[pid] = struct{}{}
	}
	existingSet := make(map[string]struct{}, len(existing))
	var toRemove []string
	for _, row := range existing {
		existingSet[row.ProjectID] = struct{}{}
		if _, keep := desiredSet[row.ProjectID]; !keep {
			toRemove = append(toRemove, row.ProjectID)
		}
	}
	if len(toRemove) > 0 {
		if _, err := tx.BotProject.WithContext(ctx).
			Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.In(toRemove...)).
			Delete(); err != nil {
			return fmt.Errorf("delete removed bot projects: %w", err)
		}
	}
	for _, pid := range desired {
		if _, present := existingSet[pid]; present {
			continue
		}
		if err := tx.BotProject.WithContext(ctx).Create(&model.BotProject{
			BotID:      botID,
			ProjectID:  pid,
			AccessRole: string(ProjectAccessMember),
			CreatedAt:  now,
		}); err != nil {
			return fmt.Errorf("insert bot project grant: %w", err)
		}
	}
	return nil
}

// ---- Hydration & Internal Persistence Helpers ----

type normalizedBotDefaults struct {
	role      string
	icon      string
	color     string
	harnessID string
	effort    string
	permMode  string
	whoCanAsk string
}

func normalizeCreateDefaults(in CreateBotInput) (normalizedBotDefaults, error) {
	d := normalizedBotDefaults{
		role:      in.Role,
		icon:      defaultIfEmpty(in.Icon, "code"),
		color:     defaultIfEmpty(in.Color, "indigo"),
		harnessID: defaultIfEmpty(in.DefaultHarnessID, "native"),
		effort:    defaultIfEmpty(in.DefaultEffort, "medium"),
		permMode:  defaultIfEmpty(in.DefaultPermissionMode, "inherit"),
		whoCanAsk: defaultIfEmpty(in.WhoCanAsk, "owner_only"),
	}
	if _, ok := validBotPermModes[d.permMode]; !ok {
		return d, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", d.permMode))
	}
	if _, ok := validWhoCanAskModes[d.whoCanAsk]; !ok {
		return d, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid who_can_ask %q.", d.whoCanAsk))
	}
	if in.FolderPosition < 0 {
		return d, errno.ValidationError.WithMessage("folder_position must be >= 0.")
	}
	return d, nil
}

func defaultIfEmpty(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}

// nextFolderPositionInTx computes COALESCE(MAX(folder_position), 0) + 1 for
// active (unarchived) bots inside folderID within the caller's WriteTx so
// sequential creations or moves strictly preserve insertion order (1, 2, 3...).
func nextFolderPositionInTx(ctx context.Context, tx *query.Query, folderID string) (int64, error) {
	row, err := tx.Bot.WithContext(ctx).
		Select(tx.Bot.FolderPosition).
		Where(tx.Bot.FolderID.Eq(folderID), tx.Bot.ArchivedAt.IsNull()).
		Order(tx.Bot.FolderPosition.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 1, nil
		}
		return 0, fmt.Errorf("query max folder_position for %q: %w", folderID, err)
	}
	if row == nil || row.FolderPosition < 0 {
		return 1, nil
	}
	return row.FolderPosition + 1, nil
}

func buildNewBotRow(botID, name, nameKey, soulETag string, d normalizedBotDefaults, in CreateBotInput, now string) *model.Bot {
	skills := in.AllowedSkills
	if skills == nil {
		skills = []string{}
	}
	paused := false
	switch {
	case in.Paused != nil:
		paused = *in.Paused
	case in.Enabled != nil:
		paused = !(*in.Enabled)
	}
	enabled := !paused
	muted := false
	if in.Muted != nil {
		muted = *in.Muted
	}
	return &model.Bot{
		ID:                    botID,
		Name:                  name,
		NameKey:               nameKey,
		Role:                  d.role,
		Icon:                  d.icon,
		Color:                 d.color,
		AvatarRef:             in.AvatarRef,
		Enabled:               dalfield.BoolToInt64(enabled),
		Paused:                dalfield.BoolToInt64(paused),
		Muted:                 dalfield.BoolToInt64(muted),
		DefaultHarnessID:      d.harnessID,
		DefaultModel:          in.DefaultModel,
		FallbackModel:         in.FallbackModel,
		DefaultEffort:         d.effort,
		DefaultFast:           dalfield.BoolToInt64(in.DefaultFast),
		DefaultPermissionMode: d.permMode,
		WhoCanAsk:             d.whoCanAsk,
		AllowedSkillsJSON:     marshalJSONOrDefault(skills, "[]"),
		MemTidyConfigJSON:     marshalOptionalJSON(in.MemTidyConfig, "{}"),
		NotifyPrefsJSON:       marshalOptionalJSON(in.NotifyPrefs, "{}"),
		SoulRevision:          soulETag,
		FolderID:              in.FolderID,
		FolderPosition:        in.FolderPosition,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
}

// EnsureSessionScratchDir pre-creates the isolated chat-scratch directory for
// sessionID on disk after its session row has committed to SQLite.
func (s *Service) EnsureSessionScratchDir(ctx context.Context, sessionID string) {
	s.ensureSessionScratchDir(ctx, sessionID)
}

func (s *Service) ensureSessionScratchDir(ctx context.Context, sessionID string) {
	if s == nil || s.homeDir == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	if _, err := visuals.NewVisualScratchService(s.homeDir).EnsureScratchDir(sessionID); err != nil {
		s.logger.WarnContext(ctx, "bot: failed to pre-create home session chat-scratch dir",
			"session_id", sessionID, "error", err)
	}
}

func (s *Service) getBotRow(ctx context.Context, botID string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("get bot %q: %w", botID, err)
	}
	return row, nil
}

func (s *Service) findBotByNameKey(ctx context.Context, nameKey string) (*model.Bot, bool, error) {
	b := s.db.ReaderQuery.Bot
	row, err := b.WithContext(ctx).Where(b.NameKey.Eq(nameKey), b.ArchivedAt.IsNull()).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("find bot by name_key: %w", err)
	}
	return row, true, nil
}

func (s *Service) ensureProjectsExist(ctx context.Context, projectIDs []string) error {
	if len(projectIDs) == 0 {
		return nil
	}
	rows, err := s.db.ReaderQuery.Project.WithContext(ctx).
		Select(s.db.ReaderQuery.Project.ID).
		Where(s.db.ReaderQuery.Project.ID.In(projectIDs...)).
		Find()
	if err != nil {
		return fmt.Errorf("verify projects exist: %w", err)
	}
	found := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		found[r.ID] = struct{}{}
	}
	for _, pid := range projectIDs {
		if _, ok := found[pid]; !ok {
			return errno.NotFound.WithMessage(fmt.Sprintf("Project %q was not found.", pid))
		}
	}
	return nil
}

func (s *Service) ensureFolderExists(ctx context.Context, folderID *string) error {
	if folderID == nil {
		return nil
	}
	_, err := s.db.ReaderQuery.BotFolder.WithContext(ctx).Where(s.db.ReaderQuery.BotFolder.ID.Eq(*folderID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *folderID))
		}
		return fmt.Errorf("check folder %q: %w", *folderID, err)
	}
	return nil
}

func mapBotWriteError(err error, name string, folderID *string) error {
	if err == nil {
		return nil
	}
	lower := strings.ToLower(err.Error())
	if errors.Is(err, gorm.ErrDuplicatedKey) ||
		strings.Contains(lower, "uq_bots_active_name_key") ||
		strings.Contains(lower, "bots.name_key") {
		return errno.Conflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", name)).WithCause(err)
	}
	if folderID != nil && (errors.Is(err, gorm.ErrForeignKeyViolated) || strings.Contains(lower, "foreign key")) {
		return errno.NotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *folderID)).WithCause(err)
	}
	return err
}

func buildBotUpdatePlan(in UpdateBotInput) (botUpdatePlan, string, error) {
	var allowedSkillsPtr *[]string
	if in.AllowedSkills.Set && !in.AllowedSkills.Null {
		skills := in.AllowedSkills.Value
		if skills == nil {
			skills = []string{}
		}
		allowedSkillsPtr = &skills
	}
	plan := botUpdatePlan{
		role:             in.Role,
		icon:             in.Icon,
		color:            in.Color,
		setAvatarRef:     in.AvatarRef.Set,
		avatarRef:        in.AvatarRef.Ptr(),
		defaultHarnessID: in.DefaultHarnessID,
		setDefaultModel:  in.DefaultModel.Set,
		defaultModel:     in.DefaultModel.Ptr(),
		setFallbackModel: in.FallbackModel.Set,
		fallbackModel:    in.FallbackModel.Ptr(),
		defaultEffort:    in.DefaultEffort,
		setFolderID:      in.FolderID.Set,
		folderID:         in.FolderID.Ptr(),
		enabled:          in.Enabled,
		paused:           in.Paused,
		muted:            in.Muted,
		defaultFast:      in.DefaultFast,
		allowedSkills:    allowedSkillsPtr,
		memTidyConfig:    in.MemTidyConfig,
		notifyPrefs:      in.NotifyPrefs,
	}
	var newName string
	if in.Name != nil {
		cleaned, err := ValidateBotName(*in.Name)
		if err != nil {
			return botUpdatePlan{}, "", err
		}
		newName = cleaned
		key := caseFoldString(cleaned)
		plan.name = &cleaned
		plan.nameKey = &key
	}
	if in.DefaultPermissionMode != nil {
		if _, ok := validBotPermModes[*in.DefaultPermissionMode]; !ok {
			return botUpdatePlan{}, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", *in.DefaultPermissionMode))
		}
		plan.defaultPermissionMode = in.DefaultPermissionMode
	}
	if in.WhoCanAsk != nil {
		if _, ok := validWhoCanAskModes[*in.WhoCanAsk]; !ok {
			return botUpdatePlan{}, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid who_can_ask %q.", *in.WhoCanAsk))
		}
		plan.whoCanAsk = in.WhoCanAsk
	}
	switch {
	case in.Paused != nil:
		syncedEnabled := !(*in.Paused)
		plan.paused = in.Paused
		plan.enabled = &syncedEnabled
	case in.Enabled != nil:
		syncedPaused := !(*in.Enabled)
		plan.enabled = in.Enabled
		plan.paused = &syncedPaused
	}
	if in.FolderID.Set && in.FolderID.Ptr() == nil && in.FolderPosition == nil {
		zero := int64(0)
		plan.folderPosition = &zero
	}
	if in.FolderPosition != nil {
		if *in.FolderPosition < 0 {
			return botUpdatePlan{}, "", errno.ValidationError.WithMessage("folder_position must be >= 0.")
		}
		plan.folderPosition = in.FolderPosition
	}
	return plan, newName, nil
}

func buildBotUpdateAssigns(tx *query.Query, p botUpdatePlan, nextRev int64, now string) []field.AssignExpr {
	b := tx.Bot
	assigns := []field.AssignExpr{
		b.Revision.Value(nextRev),
		b.UpdatedAt.Value(now),
	}
	appendStr := func(col field.String, val *string) {
		if val != nil {
			assigns = append(assigns, col.Value(*val))
		}
	}
	appendStr(b.Name, p.name)
	appendStr(b.NameKey, p.nameKey)
	appendStr(b.Role, p.role)
	appendStr(b.Icon, p.icon)
	appendStr(b.Color, p.color)
	appendStr(b.DefaultHarnessID, p.defaultHarnessID)
	appendStr(b.DefaultEffort, p.defaultEffort)
	appendStr(b.DefaultPermissionMode, p.defaultPermissionMode)
	appendStr(b.WhoCanAsk, p.whoCanAsk)
	if p.setAvatarRef {
		assigns = append(assigns, dalfield.NullableString(b.AvatarRef, p.avatarRef))
	}
	if p.setDefaultModel {
		assigns = append(assigns, dalfield.NullableString(b.DefaultModel, p.defaultModel))
	}
	if p.setFallbackModel {
		assigns = append(assigns, dalfield.NullableString(b.FallbackModel, p.fallbackModel))
	}
	if p.setFolderID {
		assigns = append(assigns, dalfield.NullableString(b.FolderID, p.folderID))
	}
	if p.folderPosition != nil {
		assigns = append(assigns, b.FolderPosition.Value(*p.folderPosition))
	}
	if p.enabled != nil {
		assigns = append(assigns, b.Enabled.Value(dalfield.BoolToInt64(*p.enabled)))
	}
	if p.paused != nil {
		assigns = append(assigns, b.Paused.Value(dalfield.BoolToInt64(*p.paused)))
	}
	if p.muted != nil {
		assigns = append(assigns, b.Muted.Value(dalfield.BoolToInt64(*p.muted)))
	}
	if p.defaultFast != nil {
		assigns = append(assigns, b.DefaultFast.Value(dalfield.BoolToInt64(*p.defaultFast)))
	}
	if p.allowedSkills != nil {
		assigns = append(assigns, b.AllowedSkillsJSON.Value(marshalJSONOrDefault(*p.allowedSkills, "[]")))
	}
	if p.memTidyConfig != nil {
		assigns = append(assigns, b.MemTidyConfigJSON.Value(marshalJSONOrDefault(p.memTidyConfig, "{}")))
	}
	if p.notifyPrefs != nil {
		assigns = append(assigns, b.NotifyPrefsJSON.Value(marshalJSONOrDefault(p.notifyPrefs, "{}")))
	}
	return assigns
}

type botHydrationMaps struct {
	grantsByBot   map[string][]ProjectGrant
	homeByBot     map[string]string
	activeRuns    map[string]int
	pendingInbox  map[string]int
	unreadSess    map[string]int
	sessionCount  map[string]int
	lastActiveAt  map[string]string
	nextScheduled map[string]string
}

func (s *Service) hydrateBots(ctx context.Context, rows []*model.Bot) ([]View, error) {
	if len(rows) == 0 {
		return []View{}, nil
	}
	botIDs := make([]string, len(rows))
	for i, r := range rows {
		botIDs[i] = r.ID
	}
	m := &botHydrationMaps{
		grantsByBot:   make(map[string][]ProjectGrant, len(botIDs)),
		homeByBot:     make(map[string]string, len(botIDs)),
		activeRuns:    make(map[string]int, len(botIDs)),
		pendingInbox:  make(map[string]int, len(botIDs)),
		unreadSess:    make(map[string]int, len(botIDs)),
		sessionCount:  make(map[string]int, len(botIDs)),
		lastActiveAt:  make(map[string]string, len(botIDs)),
		nextScheduled: make(map[string]string, len(botIDs)),
	}
	if err := s.loadHydrationData(ctx, botIDs, m); err != nil {
		return nil, err
	}
	out := make([]View, len(rows))
	for i, row := range rows {
		out[i] = assembleBotView(row, m)
	}
	return out, nil
}

func (s *Service) loadHydrationData(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
	grants, err := s.db.ReaderQuery.BotProject.WithContext(ctx).
		Where(s.db.ReaderQuery.BotProject.BotID.In(botIDs...)).
		Order(s.db.ReaderQuery.BotProject.CreatedAt.Asc()).
		Find()
	if err != nil {
		return fmt.Errorf("hydrate bot projects: %w", err)
	}
	for _, g := range grants {
		m.grantsByBot[g.BotID] = append(m.grantsByBot[g.BotID], ProjectGrant{
			BotID:      g.BotID,
			ProjectID:  g.ProjectID,
			AccessRole: ProjectAccessRole(g.AccessRole),
			CreatedAt:  g.CreatedAt,
		})
	}
	homes, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.BotID, s.db.ReaderQuery.Session.ID).
		Where(
			s.db.ReaderQuery.Session.BotID.In(botIDs...),
			s.db.ReaderQuery.Session.SessionKind.Eq("home"),
			s.db.ReaderQuery.Session.ArchivedAt.IsNull(),
		).
		Find()
	if err != nil {
		return fmt.Errorf("hydrate home sessions: %w", err)
	}
	for _, h := range homes {
		m.homeByBot[h.BotID] = h.ID
	}

	type countRow struct {
		BotID string
		Cnt   int
	}
	var runCounts []countRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND status IN ?", botIDs, []string{"running", "queued", "waiting_for_user", "waiting_for_peer"}).
		Group("bot_id").Scan(&runCounts).Error; err != nil {
		return fmt.Errorf("hydrate active runs: %w", err)
	}
	for _, r := range runCounts {
		m.activeRuns[r.BotID] = r.Cnt
	}

	var inboxCounts []countRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.InboxItem{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND state = ?", botIDs, "pending").
		Group("bot_id").Scan(&inboxCounts).Error; err != nil {
		return fmt.Errorf("hydrate pending inbox: %w", err)
	}
	for _, r := range inboxCounts {
		m.pendingInbox[r.BotID] = r.Cnt
	}

	var unreadCounts []countRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Session{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND archived_at IS NULL AND ephemeral = 0 AND muted = 0 AND latest_seq > last_read_seq", botIDs).
		Group("bot_id").Scan(&unreadCounts).Error; err != nil {
		return fmt.Errorf("hydrate unread sessions: %w", err)
	}
	for _, r := range unreadCounts {
		m.unreadSess[r.BotID] = r.Cnt
	}

	var sessCounts []countRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Session{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND archived_at IS NULL AND ephemeral = 0", botIDs).
		Group("bot_id").Scan(&sessCounts).Error; err != nil {
		return fmt.Errorf("hydrate session counts: %w", err)
	}
	for _, r := range sessCounts {
		m.sessionCount[r.BotID] = r.Cnt
	}

	type tsRow struct {
		BotID string
		TS    *string
	}
	var runAct []tsRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).
		Select("bot_id, MAX(COALESCE(ended_at, started_at, created_at)) AS ts").
		Where("bot_id IN ?", botIDs).Group("bot_id").Scan(&runAct).Error; err != nil {
		return fmt.Errorf("hydrate run activity: %w", err)
	}
	for _, r := range runAct {
		if r.TS != nil && *r.TS != "" {
			m.lastActiveAt[r.BotID] = *r.TS
		}
	}

	var sessAct []tsRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Session{}).
		Select("bot_id, MAX(updated_at) AS ts").
		Where("bot_id IN ? AND latest_seq > 0", botIDs).Group("bot_id").Scan(&sessAct).Error; err != nil {
		return fmt.Errorf("hydrate session activity: %w", err)
	}
	for _, r := range sessAct {
		if r.TS != nil && *r.TS != "" && *r.TS > m.lastActiveAt[r.BotID] {
			m.lastActiveAt[r.BotID] = *r.TS
		}
	}

	var sched []tsRow
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Automation{}).
		Select("bot_id, MIN(next_fire_at) AS ts").
		Where("bot_id IN ? AND enabled = 1 AND next_fire_at IS NOT NULL", botIDs).
		Group("bot_id").Scan(&sched).Error; err != nil {
		return fmt.Errorf("hydrate automation schedule: %w", err)
	}
	for _, r := range sched {
		if r.TS != nil && *r.TS != "" {
			m.nextScheduled[r.BotID] = *r.TS
		}
	}
	return nil
}

func assembleBotView(row *model.Bot, m *botHydrationMaps) View {
	grants := m.grantsByBot[row.ID]
	if grants == nil {
		grants = []ProjectGrant{}
	}
	projectIDs := make([]string, len(grants))
	for i, g := range grants {
		projectIDs[i] = g.ProjectID
	}

	var homeID *string
	if h, ok := m.homeByBot[row.ID]; ok {
		homeID = &h
	}
	var lastActive *string
	if ts, ok := m.lastActiveAt[row.ID]; ok && ts != "" {
		lastActive = &ts
	}
	isPaused := row.Paused != 0 || row.Enabled == 0
	var nextSched *string
	if !isPaused && row.ArchivedAt == nil {
		if ts, ok := m.nextScheduled[row.ID]; ok && ts != "" {
			nextSched = &ts
		}
	}

	return View{
		ID:                    row.ID,
		Name:                  row.Name,
		Role:                  row.Role,
		Icon:                  row.Icon,
		Color:                 row.Color,
		AvatarRef:             row.AvatarRef,
		Enabled:               !isPaused,
		Paused:                isPaused,
		Muted:                 row.Muted != 0,
		ArchivedAt:            row.ArchivedAt,
		DefaultHarnessID:      row.DefaultHarnessID,
		DefaultModel:          row.DefaultModel,
		FallbackModel:         row.FallbackModel,
		DefaultEffort:         row.DefaultEffort,
		DefaultFast:           row.DefaultFast != 0,
		DefaultPermissionMode: row.DefaultPermissionMode,
		WhoCanAsk:             row.WhoCanAsk,
		AllowedSkills:         parseJSONStringSlice(row.AllowedSkillsJSON),
		MemTidyConfig:         parseJSONStructWithDefaults(row.MemTidyConfigJSON, DefaultMemoryTidyConfig()),
		NotifyPrefs:           parseJSONStructWithDefaults(row.NotifyPrefsJSON, DefaultNotifyPrefs()),
		ProjectIDs:            projectIDs,
		Projects:              grants,
		FolderID:              row.FolderID,
		FolderPosition:        row.FolderPosition,
		HomeSessionID:         homeID,
		SoulRevision:          row.SoulRevision,
		Revision:              row.Revision,
		CreatedAt:             row.CreatedAt,
		UpdatedAt:             row.UpdatedAt,
		RuntimeSummary: RuntimeSummary{
			ActiveRunCount:     m.activeRuns[row.ID],
			PendingInboxCount:  m.pendingInbox[row.ID],
			UnreadSessionCount: m.unreadSess[row.ID],
			LastActiveAt:       lastActive,
			NextScheduledAt:    nextSched,
			SessionCount:       m.sessionCount[row.ID],
		},
	}
}

func dedupeIDs(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, id := range in {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
