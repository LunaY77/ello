package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	validBotPermModes = map[string]struct{}{
		"inherit": {}, "ask": {}, "accept_edits": {}, "smart_auto": {}, "full_access": {},
	}
	validComputerTargets = map[string]struct{}{
		"local": {}, "cloud": {},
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
// optimistic concurrency, project authorization, and safe deletion policies.
type Service struct {
	db      *dal.DBPair
	sandbox *rootSandbox
	memory  *MemoryService
	waiters *AskWaiterRegistry
	logger  *slog.Logger
}

// SetAskWaiters attaches an optional AskWaiterRegistry so ResetHomeSession
// with ForceStop=true wakes blocked POST /internal/v1/ask --wait callers
// immediately after committing ignored inbox transitions.
func (s *Service) SetAskWaiters(waiters *AskWaiterRegistry) {
	if s != nil {
		s.waiters = waiters
	}
}

// NewService constructs a Bot Service backed by db and homeDir.
func NewService(db *dal.DBPair, homeDir string, memory *MemoryService, logger *slog.Logger) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	sandbox, err := newRootSandbox(homeDir)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	if memory == nil {
		var mErr error
		memory, mErr = NewMemoryService(db, homeDir, logger)
		if mErr != nil {
			return nil, mErr
		}
	}
	return &Service{
		db:      db,
		sandbox: sandbox,
		memory:  memory,
		logger:  logger,
	}, nil
}

// Create creates a new Bot with an immutable prefixed ULID, initializes its
// sandboxed home directory + default SOUL.md/MEMORY.md via os.OpenRoot, and
// atomically creates its unique Home Chat session + change_events Outbox.
func (s *Service) Create(ctx context.Context, in CreateBotInput) (*View, error) {
	name, err := ValidateBotName(in.Name)
	if err != nil {
		return nil, err
	}
	nameKey := caseFoldString(name)

	defaults, err := normalizeCreateDefaults(in)
	if err != nil {
		return nil, err
	}
	uniqueProjects := dedupeIDs(in.ProjectIDs)

	if err := s.preflightCreateChecks(ctx, name, nameKey, uniqueProjects, in.FolderID); err != nil {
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

	initialSoul := DefaultSoulContent(name, defaults.role)
	if in.InitialSoul != nil {
		initialSoul = *in.InitialSoul
	}
	soulETag, err := s.memory.EnsureBotLayout(ctx, botID, initialSoul)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	row := buildNewBotRow(botID, name, nameKey, soulETag, defaults, in, now)
	if err := s.insertBotWithHomeTx(ctx, row, homeSessionID, uniqueProjects, now); err != nil {
		_ = s.sandbox.removeSubtree("bots/" + botID)
		return nil, mapBotWriteError(err, name, in.FolderID)
	}

	views, err := s.hydrateBots(ctx, []*model.Bot{row})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

type normalizedBotDefaults struct {
	role           string
	icon           string
	color          string
	harnessID      string
	effort         string
	permMode       string
	computerTarget string
	whoCanAsk      string
}

func normalizeCreateDefaults(in CreateBotInput) (normalizedBotDefaults, error) {
	d := normalizedBotDefaults{
		role:           in.Role,
		icon:           defaultIfEmpty(in.Icon, "code"),
		color:          defaultIfEmpty(in.Color, "indigo"),
		harnessID:      defaultIfEmpty(in.DefaultHarnessID, "native"),
		effort:         defaultIfEmpty(in.DefaultEffort, "medium"),
		permMode:       defaultIfEmpty(in.DefaultPermissionMode, "inherit"),
		computerTarget: defaultIfEmpty(in.ComputerTarget, "local"),
		whoCanAsk:      defaultIfEmpty(in.WhoCanAsk, "owner_only"),
	}
	if _, ok := validBotPermModes[d.permMode]; !ok {
		return d, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", d.permMode))
	}
	if _, ok := validComputerTargets[d.computerTarget]; !ok {
		return d, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer_target %q.", d.computerTarget))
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

func (s *Service) preflightCreateChecks(
	ctx context.Context,
	name, nameKey string,
	projectIDs []string,
	folderID *string,
) error {
	existing, err := s.findBotByNameKey(ctx, nameKey)
	if err != nil {
		return err
	}
	if existing != nil {
		return errno.BotNameConflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", name))
	}
	if err := s.ensureProjectsExist(ctx, projectIDs); err != nil {
		return err
	}
	return s.ensureFolderExists(ctx, folderID)
}

func buildNewBotRow(
	botID, name, nameKey, soulETag string,
	d normalizedBotDefaults,
	in CreateBotInput,
	now string,
) *model.Bot {
	skills := in.AllowedSkills
	if skills == nil {
		skills = []string{}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	paused := false
	if in.Paused != nil {
		paused = *in.Paused
	}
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
		Enabled:               boolToInt64(enabled),
		Paused:                boolToInt64(paused),
		Muted:                 boolToInt64(muted),
		DefaultHarnessID:      d.harnessID,
		DefaultModel:          in.DefaultModel,
		FallbackModel:         in.FallbackModel,
		DefaultEffort:         d.effort,
		DefaultFast:           boolToInt64(in.DefaultFast),
		DefaultPermissionMode: d.permMode,
		ComputerTarget:        d.computerTarget,
		WhoCanAsk:             d.whoCanAsk,
		ToolsConfigJSON:       marshalJSONOrDefault(in.ToolsConfig, "{}"),
		AllowedSkillsJSON:     marshalJSONOrDefault(skills, "[]"),
		PatrolConfigJSON:      marshalJSONOrDefault(in.PatrolConfig, "{}"),
		MemTidyConfigJSON:     marshalJSONOrDefault(in.MemTidyConfig, "{}"),
		NotifyPrefsJSON:       marshalJSONOrDefault(in.NotifyPrefs, "{}"),
		SoulRevision:          soulETag,
		FolderID:              in.FolderID,
		FolderPosition:        in.FolderPosition,
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
}

func (s *Service) insertBotWithHomeTx(
	ctx context.Context,
	row *model.Bot,
	homeSessionID string,
	projectIDs []string,
	now string,
) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		for _, pid := range projectIDs {
			grant := &model.BotProject{
				BotID:      row.ID,
				ProjectID:  pid,
				AccessRole: string(ProjectAccessMember),
				CreatedAt:  now,
			}
			if err := tx.BotProject.WithContext(ctx).Create(grant); err != nil {
				return nil, err
			}
		}
		home := &model.Session{
			ID:          homeSessionID,
			SessionKind: "home",
			BotID:       row.ID,
			HarnessID:   row.DefaultHarnessID,
			Title:       row.Name,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := tx.Session.WithContext(ctx).Create(home); err != nil {
			return nil, err
		}
		rev := int64(1)
		return []dal.OutboxEvent{
			{
				Entity:   "bot",
				Action:   dal.ChangeActionCreated,
				EntityID: row.ID,
				Scope:    map[string]string{"bot_id": row.ID},
				Revision: &rev,
				Patch:    map[string]any{"name": row.Name},
			},
			{
				Entity:   "session",
				Action:   dal.ChangeActionCreated,
				EntityID: homeSessionID,
				Scope:    map[string]string{"bot_id": row.ID, "session_id": homeSessionID},
				Revision: &rev,
				Patch:    map[string]any{"session_kind": "home", "title": row.Name},
			},
		}, nil
	})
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
	row, err := s.findBotByNameKey(ctx, nameKey)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", rawName))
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
	limit := clampPageLimit(opts.Limit, 50, 200)
	curCreatedAt, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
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
		db = db.Where("paused = 0")
	}
	if opts.FolderID != nil && strings.TrimSpace(*opts.FolderID) != "" {
		db = db.Where("folder_id = ?", strings.TrimSpace(*opts.FolderID))
	}
	if hasCursor {
		db = db.Where("(created_at > ?) OR (created_at = ? AND id > ?)", curCreatedAt, curCreatedAt, curID)
	}
	var rows []*model.Bot
	if err := db.Order("created_at ASC, id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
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
		encoded := EncodeCursor(last.CreatedAt, last.ID)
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
	updates, patch, newName, err := buildBotUpdateMap(in)
	if err != nil {
		return nil, err
	}
	if in.ProjectIDs != nil {
		if err := s.ensureProjectsExist(ctx, dedupeIDs(*in.ProjectIDs)); err != nil {
			return nil, err
		}
	}
	if in.SetFolderID {
		if err := s.ensureFolderExists(ctx, in.FolderID); err != nil {
			return nil, err
		}
	}
	if newName != "" {
		owner, err := s.findBotByNameKey(ctx, caseFoldString(newName))
		if err != nil {
			return nil, err
		}
		if owner != nil && owner.ID != botID {
			return nil, errno.BotNameConflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", newName))
		}
	}

	now := s.db.NowISO()
	updates["updated_at"] = now
	var updatedRow *model.Bot
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, txErr := s.applyBotUpdateInTx(ctx, tx, botID, in, updates, patch, now)
		if txErr != nil {
			return nil, txErr
		}
		updatedRow = row
		rev := row.Revision
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &rev,
			Patch:    patch,
		}}, nil
	})
	if err != nil {
		return nil, mapBotWriteError(err, newName, in.FolderID)
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{updatedRow})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (s *Service) applyBotUpdateInTx(
	ctx context.Context,
	tx *query.Query,
	botID string,
	in UpdateBotInput,
	updates map[string]any,
	patch map[string]any,
	now string,
) (*model.Bot, error) {
	existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("load bot for update: %w", err)
	}
	if existing.ArchivedAt != nil {
		return nil, errno.BotArchived.WithMessage(fmt.Sprintf("Archived bot %q cannot be updated.", botID))
	}
	if existing.Revision != in.ExpectedRevision {
		return nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Bot %q revision mismatch: expected %d, current %d.", botID, in.ExpectedRevision, existing.Revision),
		)
	}
	if in.SetFolderID && in.FolderID != nil {
		if _, fErr := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(*in.FolderID)).First(); fErr != nil {
			if errors.Is(fErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *in.FolderID))
			}
			return nil, fmt.Errorf("check folder: %w", fErr)
		}
	}

	updates["revision"] = existing.Revision + 1
	res, err := tx.Bot.WithContext(ctx).
		Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(in.ExpectedRevision)).
		Updates(updates)
	if err != nil {
		return nil, err
	}
	if res.RowsAffected == 0 {
		return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
	}
	if in.ProjectIDs != nil {
		unique := dedupeIDs(*in.ProjectIDs)
		if err := reconcileBotProjectsInTx(ctx, tx, botID, unique, now); err != nil {
			return nil, err
		}
		patch["project_ids"] = unique
	}
	return tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
}

func buildBotUpdateMap(in UpdateBotInput) (updates map[string]any, patch map[string]any, newName string, err error) {
	updates = make(map[string]any)
	patch = make(map[string]any)

	if in.Name != nil {
		cleaned, vErr := ValidateBotName(*in.Name)
		if vErr != nil {
			return nil, nil, "", vErr
		}
		newName = cleaned
		updates["name"] = cleaned
		updates["name_key"] = caseFoldString(cleaned)
		patch["name"] = cleaned
	}
	if err := applyScalarBotUpdates(in, updates, patch); err != nil {
		return nil, nil, "", err
	}
	applyBoolAndJSONBotUpdates(in, updates, patch)
	return updates, patch, newName, nil
}

func applyScalarBotUpdates(in UpdateBotInput, updates, patch map[string]any) error {
	setStr := func(col string, ptr *string) {
		if ptr != nil {
			updates[col] = *ptr
			patch[col] = *ptr
		}
	}
	setStr("role", in.Role)
	setStr("icon", in.Icon)
	setStr("color", in.Color)
	setStr("default_harness_id", in.DefaultHarnessID)
	setStr("default_effort", in.DefaultEffort)
	setNullableStr(in.SetAvatarRef, "avatar_ref", in.AvatarRef, updates, patch)
	setNullableStr(in.SetDefaultModel, "default_model", in.DefaultModel, updates, patch)
	setNullableStr(in.SetFallbackModel, "fallback_model", in.FallbackModel, updates, patch)

	if err := validateEnumUpdate("default_permission_mode", in.DefaultPermissionMode, validBotPermModes, updates, patch); err != nil {
		return err
	}
	if err := validateEnumUpdate("computer_target", in.ComputerTarget, validComputerTargets, updates, patch); err != nil {
		return err
	}
	if err := validateEnumUpdate("who_can_ask", in.WhoCanAsk, validWhoCanAskModes, updates, patch); err != nil {
		return err
	}
	return applyFolderBotUpdates(in, updates, patch)
}

func setNullableStr(set bool, col string, val *string, updates, patch map[string]any) {
	if set {
		updates[col] = val
		patch[col] = val
	}
}

func validateEnumUpdate(col string, val *string, allowed map[string]struct{}, updates, patch map[string]any) error {
	if val == nil {
		return nil
	}
	if _, ok := allowed[*val]; !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid %s %q.", col, *val))
	}
	updates[col] = *val
	patch[col] = *val
	return nil
}

func applyFolderBotUpdates(in UpdateBotInput, updates, patch map[string]any) error {
	if in.SetFolderID {
		updates["folder_id"] = in.FolderID
		patch["folder_id"] = in.FolderID
		if in.FolderID == nil && in.FolderPosition == nil {
			updates["folder_position"] = int64(0)
			patch["folder_position"] = int64(0)
		}
	}
	if in.FolderPosition != nil {
		if *in.FolderPosition < 0 {
			return errno.ValidationError.WithMessage("folder_position must be >= 0.")
		}
		updates["folder_position"] = *in.FolderPosition
		patch["folder_position"] = *in.FolderPosition
	}
	return nil
}

func applyBoolAndJSONBotUpdates(in UpdateBotInput, updates, patch map[string]any) {
	if in.Enabled != nil {
		updates["enabled"] = boolToInt64(*in.Enabled)
		patch["enabled"] = *in.Enabled
	}
	if in.Paused != nil {
		updates["paused"] = boolToInt64(*in.Paused)
		patch["paused"] = *in.Paused
	}
	if in.Muted != nil {
		updates["muted"] = boolToInt64(*in.Muted)
		patch["muted"] = *in.Muted
	}
	if in.DefaultFast != nil {
		updates["default_fast"] = boolToInt64(*in.DefaultFast)
		patch["default_fast"] = *in.DefaultFast
	}
	if in.AllowedSkills != nil {
		updates["allowed_skills_json"] = marshalJSONOrDefault(*in.AllowedSkills, "[]")
		patch["allowed_skills"] = *in.AllowedSkills
	}
	if in.ToolsConfig != nil {
		updates["tools_config_json"] = marshalJSONOrDefault(in.ToolsConfig, "{}")
		patch["tools_config"] = in.ToolsConfig
	}
	if in.PatrolConfig != nil {
		updates["patrol_config_json"] = marshalJSONOrDefault(in.PatrolConfig, "{}")
		patch["patrol_config"] = in.PatrolConfig
	}
	if in.MemTidyConfig != nil {
		updates["mem_tidy_config_json"] = marshalJSONOrDefault(in.MemTidyConfig, "{}")
		patch["mem_tidy_config"] = in.MemTidyConfig
	}
	if in.NotifyPrefs != nil {
		updates["notify_prefs_json"] = marshalJSONOrDefault(in.NotifyPrefs, "{}")
		patch["notify_prefs"] = in.NotifyPrefs
	}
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

func (s *Service) setToggleFlag(
	ctx context.Context,
	botID, field string,
	value bool,
	expectedRev *int64,
) (*View, error) {
	now := s.db.NowISO()
	var updated *model.Bot
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
			}
			return nil, fmt.Errorf("load bot: %w", err)
		}
		if existing.ArchivedAt != nil {
			return nil, errno.BotArchived.WithMessage(fmt.Sprintf("Archived bot %q cannot change %q.", botID, field))
		}
		targetRev := existing.Revision
		if expectedRev != nil {
			targetRev = *expectedRev
			if existing.Revision != targetRev {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
			}
		}
		nextRev := targetRev + 1
		res, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(targetRev)).
			Updates(map[string]any{
				field:        boolToInt64(value),
				"revision":   nextRev,
				"updated_at": now,
			})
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
			Patch:    map[string]any{field: value},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{updated})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// GrantProject idempotently authorizes a Bot to access projectID with role.
func (s *Service) GrantProject(
	ctx context.Context,
	botID, projectID string,
	role ProjectAccessRole,
) (*ProjectGrant, error) {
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
		if findErr == nil {
			if _, err := tx.BotProject.WithContext(ctx).
				Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
				Update(tx.BotProject.AccessRole, string(role)); err != nil {
				return nil, err
			}
			existing.AccessRole = string(role)
			grant = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			grant = &model.BotProject{
				BotID:      botID,
				ProjectID:  projectID,
				AccessRole: string(role),
				CreatedAt:  now,
			}
			if err := tx.BotProject.WithContext(ctx).Create(grant); err != nil {
				return nil, err
			}
		} else {
			return nil, findErr
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID, "project_id": projectID},
			Patch:    map[string]any{"project_access": map[string]any{"project_id": projectID, "access_role": role, "granted": true}},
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
			Patch:    map[string]any{"project_access": map[string]any{"project_id": projectID, "granted": false}},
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

// ---- Hydration & Lookup Helpers ----

func (s *Service) getBotRow(ctx context.Context, botID string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("get bot %q: %w", botID, err)
	}
	return row, nil
}

func (s *Service) findBotByNameKey(ctx context.Context, nameKey string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.NameKey.Eq(nameKey)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("find bot by name_key: %w", err)
	}
	return row, nil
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
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", pid))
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
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *folderID))
		}
		return fmt.Errorf("check folder %q: %w", *folderID, err)
	}
	return nil
}

type botHydrationMaps struct {
	grantsByBot   map[string][]ProjectGrant
	homeByBot     map[string]string
	activeRuns    map[string]int
	pendingInbox  map[string]int
	unreadSess    map[string]int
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
	maps, err := s.loadHydrationMaps(ctx, botIDs)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(rows))
	for i, row := range rows {
		out[i] = assembleBotView(row, maps)
	}
	return out, nil
}

func (s *Service) loadHydrationMaps(ctx context.Context, botIDs []string) (*botHydrationMaps, error) {
	m := &botHydrationMaps{
		grantsByBot:   make(map[string][]ProjectGrant, len(botIDs)),
		homeByBot:     make(map[string]string, len(botIDs)),
		activeRuns:    make(map[string]int, len(botIDs)),
		pendingInbox:  make(map[string]int, len(botIDs)),
		unreadSess:    make(map[string]int, len(botIDs)),
		lastActiveAt:  make(map[string]string, len(botIDs)),
		nextScheduled: make(map[string]string, len(botIDs)),
	}
	if err := s.loadGrantsAndHomes(ctx, botIDs, m); err != nil {
		return nil, err
	}
	if err := s.loadRuntimeCounts(ctx, botIDs, m); err != nil {
		return nil, err
	}
	if err := s.loadActivityAndSchedule(ctx, botIDs, m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Service) loadGrantsAndHomes(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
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
	return nil
}

type botCountRow struct {
	BotID string
	Cnt   int
}

func (s *Service) loadRuntimeCounts(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
	var runCounts []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND status IN ?", botIDs, []string{"running", "waiting_for_user"}).
		Group("bot_id").
		Scan(&runCounts).Error; err != nil {
		return fmt.Errorf("hydrate active runs: %w", err)
	}
	for _, r := range runCounts {
		m.activeRuns[r.BotID] = r.Cnt
	}

	var inboxCounts []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND state = ?", botIDs, "pending").
		Group("bot_id").
		Scan(&inboxCounts).Error; err != nil {
		return fmt.Errorf("hydrate pending inbox: %w", err)
	}
	for _, r := range inboxCounts {
		m.pendingInbox[r.BotID] = r.Cnt
	}

	var unreadCounts []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND archived_at IS NULL AND ephemeral = 0 AND latest_seq > last_read_seq", botIDs).
		Group("bot_id").
		Scan(&unreadCounts).Error; err != nil {
		return fmt.Errorf("hydrate unread sessions: %w", err)
	}
	for _, r := range unreadCounts {
		m.unreadSess[r.BotID] = r.Cnt
	}
	return nil
}

type botTSRow struct {
	BotID string
	TS    *string
}

func (s *Service) loadActivityAndSchedule(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
	var runAct []botTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("bot_id, MAX(COALESCE(ended_at, started_at, created_at)) AS ts").
		Where("bot_id IN ?", botIDs).
		Group("bot_id").
		Scan(&runAct).Error; err != nil {
		return fmt.Errorf("hydrate run activity: %w", err)
	}
	for _, r := range runAct {
		if r.TS != nil && *r.TS != "" {
			m.lastActiveAt[r.BotID] = *r.TS
		}
	}

	var sessAct []botTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Select("bot_id, MAX(updated_at) AS ts").
		Where("bot_id IN ? AND latest_seq > 0", botIDs).
		Group("bot_id").
		Scan(&sessAct).Error; err != nil {
		return fmt.Errorf("hydrate session activity: %w", err)
	}
	for _, r := range sessAct {
		if r.TS != nil && *r.TS != "" && *r.TS > m.lastActiveAt[r.BotID] {
			m.lastActiveAt[r.BotID] = *r.TS
		}
	}

	var sched []botTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Workflow{}).
		Select("bot_id, MIN(next_fire_at) AS ts").
		Where("bot_id IN ? AND enabled = 1 AND next_fire_at IS NOT NULL", botIDs).
		Group("bot_id").
		Scan(&sched).Error; err != nil {
		return fmt.Errorf("hydrate workflow schedule: %w", err)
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
	var nextSched *string
	isSchedulable := row.Enabled != 0 && row.Paused == 0 && row.ArchivedAt == nil
	if isSchedulable {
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
		Enabled:               row.Enabled != 0,
		Paused:                row.Paused != 0,
		Muted:                 row.Muted != 0,
		ArchivedAt:            row.ArchivedAt,
		DefaultHarnessID:      row.DefaultHarnessID,
		DefaultModel:          row.DefaultModel,
		FallbackModel:         row.FallbackModel,
		DefaultEffort:         row.DefaultEffort,
		DefaultFast:           row.DefaultFast != 0,
		DefaultPermissionMode: row.DefaultPermissionMode,
		ComputerTarget:        row.ComputerTarget,
		WhoCanAsk:             row.WhoCanAsk,
		ToolsConfig:           parseJSONMap(row.ToolsConfigJSON),
		AllowedSkills:         parseJSONStringSlice(row.AllowedSkillsJSON),
		PatrolConfig:          parseJSONMap(row.PatrolConfigJSON),
		MemTidyConfig:         parseJSONMap(row.MemTidyConfigJSON),
		NotifyPrefs:           parseJSONMap(row.NotifyPrefsJSON),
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
		},
	}
}

func mapBotWriteError(err error, name string, folderID *string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(strings.ToLower(err.Error()), "uq_bots_name_key") || strings.Contains(strings.ToLower(err.Error()), "bots.name_key") {
		return errno.BotNameConflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", name)).WithCause(err)
	}
	if folderID != nil && (errors.Is(err, gorm.ErrForeignKeyViolated) || strings.Contains(strings.ToLower(err.Error()), "foreign key")) {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *folderID)).WithCause(err)
	}
	return err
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
