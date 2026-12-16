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
	_, found, err := s.findBotByNameKey(ctx, nameKey)
	if err != nil {
		return err
	}
	if found {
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
		ToolsConfigJSON:       marshalOptionalJSON(in.ToolsConfig, "{}"),
		AllowedSkillsJSON:     marshalJSONOrDefault(skills, "[]"),
		PatrolConfigJSON:      marshalOptionalJSON(in.PatrolConfig, "{}"),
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
				Patch:    botCreatedPatch{Name: row.Name},
			},
			{
				Entity:   "session",
				Action:   dal.ChangeActionCreated,
				EntityID: homeSessionID,
				Scope:    map[string]string{"bot_id": row.ID, "session_id": homeSessionID},
				Revision: &rev,
				Patch:    sessionCreatedPatch{SessionKind: "home", Title: row.Name},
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
	row, found, err := s.findBotByNameKey(ctx, nameKey)
	if err != nil {
		return nil, err
	}
	if !found {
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

func (s *Service) findBotByNameKey(ctx context.Context, nameKey string) (*model.Bot, bool, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.NameKey.Eq(nameKey)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("find bot by name_key: %w", err)
	}
	return row, true, nil
}
