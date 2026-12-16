package bot

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type botUpdatePlan struct {
	name                  *string
	nameKey               *string
	role                  *string
	icon                  *string
	color                 *string
	setAvatarRef          bool
	avatarRef             *string
	defaultHarnessID      *string
	setDefaultModel       bool
	defaultModel          *string
	setFallbackModel      bool
	fallbackModel         *string
	defaultEffort         *string
	defaultPermissionMode *string
	computerTarget        *string
	whoCanAsk             *string
	setFolderID           bool
	folderID              *string
	folderPosition        *int64
	enabled               *bool
	paused                *bool
	muted                 *bool
	defaultFast           *bool
	allowedSkills         *[]string
	toolsConfig           *ToolsConfig
	patrolConfig          *PatrolConfig
	memTidyConfig         *MemoryTidyConfig
	notifyPrefs           *NotifyPrefs
	projectIDs            *[]string
}

// MarshalJSON encodes only explicitly updated Bot fields, preserving null clears.
func (p botUpdatePlan) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	writeOpt := func(ok bool, key string, val any) error {
		if !ok {
			return nil
		}
		return w.writeField(key, val)
	}
	checks := []struct {
		ok  bool
		key string
		val any
	}{
		{p.name != nil, "name", p.name},
		{p.role != nil, "role", p.role},
		{p.icon != nil, "icon", p.icon},
		{p.color != nil, "color", p.color},
		{p.defaultHarnessID != nil, "default_harness_id", p.defaultHarnessID},
		{p.defaultEffort != nil, "default_effort", p.defaultEffort},
		{p.setAvatarRef, "avatar_ref", p.avatarRef},
		{p.setDefaultModel, "default_model", p.defaultModel},
		{p.setFallbackModel, "fallback_model", p.fallbackModel},
		{p.defaultPermissionMode != nil, "default_permission_mode", p.defaultPermissionMode},
		{p.computerTarget != nil, "computer_target", p.computerTarget},
		{p.whoCanAsk != nil, "who_can_ask", p.whoCanAsk},
		{p.setFolderID, "folder_id", p.folderID},
		{p.folderPosition != nil, "folder_position", p.folderPosition},
		{p.enabled != nil, "enabled", p.enabled},
		{p.paused != nil, "paused", p.paused},
		{p.muted != nil, "muted", p.muted},
		{p.defaultFast != nil, "default_fast", p.defaultFast},
		{p.allowedSkills != nil, "allowed_skills", p.allowedSkills},
		{p.toolsConfig != nil, "tools_config", p.toolsConfig},
		{p.patrolConfig != nil, "patrol_config", p.patrolConfig},
		{p.memTidyConfig != nil, "mem_tidy_config", p.memTidyConfig},
		{p.notifyPrefs != nil, "notify_prefs", p.notifyPrefs},
		{p.projectIDs != nil, "project_ids", p.projectIDs},
	}
	for _, c := range checks {
		if err := writeOpt(c.ok, c.key, c.val); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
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
		owner, found, err := s.findBotByNameKey(ctx, caseFoldString(newName))
		if err != nil {
			return nil, err
		}
		if found && owner.ID != botID {
			return nil, errno.BotNameConflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", newName))
		}
	}

	now := s.db.NowISO()
	var updatedRow *model.Bot
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, txErr := s.applyBotUpdateInTx(ctx, tx, botID, in, &plan, now)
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
			Patch:    plan,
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
	plan *botUpdatePlan,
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

	assigns := buildBotUpdateAssigns(tx, *plan, existing.Revision+1, now)
	res, err := tx.Bot.WithContext(ctx).
		Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(in.ExpectedRevision)).
		UpdateSimple(assigns...)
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
		plan.projectIDs = &unique
	}
	return tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
}

func buildBotUpdatePlan(in UpdateBotInput) (botUpdatePlan, string, error) {
	plan := botUpdatePlan{
		role:             in.Role,
		icon:             in.Icon,
		color:            in.Color,
		setAvatarRef:     in.SetAvatarRef,
		avatarRef:        in.AvatarRef,
		defaultHarnessID: in.DefaultHarnessID,
		setDefaultModel:  in.SetDefaultModel,
		defaultModel:     in.DefaultModel,
		setFallbackModel: in.SetFallbackModel,
		fallbackModel:    in.FallbackModel,
		defaultEffort:    in.DefaultEffort,
		setFolderID:      in.SetFolderID,
		folderID:         in.FolderID,
		enabled:          in.Enabled,
		paused:           in.Paused,
		muted:            in.Muted,
		defaultFast:      in.DefaultFast,
		allowedSkills:    in.AllowedSkills,
		toolsConfig:      in.ToolsConfig,
		patrolConfig:     in.PatrolConfig,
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
	if err := validateBotUpdateEnums(in, &plan); err != nil {
		return botUpdatePlan{}, "", err
	}
	if in.SetFolderID && in.FolderID == nil && in.FolderPosition == nil {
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

func validateBotUpdateEnums(in UpdateBotInput, plan *botUpdatePlan) error {
	if in.DefaultPermissionMode != nil {
		if _, ok := validBotPermModes[*in.DefaultPermissionMode]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", *in.DefaultPermissionMode))
		}
		plan.defaultPermissionMode = in.DefaultPermissionMode
	}
	if in.ComputerTarget != nil {
		if _, ok := validComputerTargets[*in.ComputerTarget]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid computer_target %q.", *in.ComputerTarget))
		}
		plan.computerTarget = in.ComputerTarget
	}
	if in.WhoCanAsk != nil {
		if _, ok := validWhoCanAskModes[*in.WhoCanAsk]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid who_can_ask %q.", *in.WhoCanAsk))
		}
		plan.whoCanAsk = in.WhoCanAsk
	}
	return nil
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
	appendStr(b.ComputerTarget, p.computerTarget)
	appendStr(b.WhoCanAsk, p.whoCanAsk)
	if p.setAvatarRef {
		assigns = append(assigns, nullableStringAssign(b.AvatarRef, p.avatarRef))
	}
	if p.setDefaultModel {
		assigns = append(assigns, nullableStringAssign(b.DefaultModel, p.defaultModel))
	}
	if p.setFallbackModel {
		assigns = append(assigns, nullableStringAssign(b.FallbackModel, p.fallbackModel))
	}
	if p.setFolderID {
		assigns = append(assigns, nullableStringAssign(b.FolderID, p.folderID))
	}
	if p.folderPosition != nil {
		assigns = append(assigns, b.FolderPosition.Value(*p.folderPosition))
	}
	return appendBotBoolAndJSONAssigns(tx, p, assigns)
}

func appendBotBoolAndJSONAssigns(tx *query.Query, p botUpdatePlan, assigns []field.AssignExpr) []field.AssignExpr {
	b := tx.Bot
	if p.enabled != nil {
		assigns = append(assigns, b.Enabled.Value(boolToInt64(*p.enabled)))
	}
	if p.paused != nil {
		assigns = append(assigns, b.Paused.Value(boolToInt64(*p.paused)))
	}
	if p.muted != nil {
		assigns = append(assigns, b.Muted.Value(boolToInt64(*p.muted)))
	}
	if p.defaultFast != nil {
		assigns = append(assigns, b.DefaultFast.Value(boolToInt64(*p.defaultFast)))
	}
	if p.allowedSkills != nil {
		assigns = append(assigns, b.AllowedSkillsJSON.Value(marshalJSONOrDefault(*p.allowedSkills, "[]")))
	}
	if p.toolsConfig != nil {
		assigns = append(assigns, b.ToolsConfigJSON.Value(marshalJSONOrDefault(p.toolsConfig, "{}")))
	}
	if p.patrolConfig != nil {
		assigns = append(assigns, b.PatrolConfigJSON.Value(marshalJSONOrDefault(p.patrolConfig, "{}")))
	}
	if p.memTidyConfig != nil {
		assigns = append(assigns, b.MemTidyConfigJSON.Value(marshalJSONOrDefault(p.memTidyConfig, "{}")))
	}
	if p.notifyPrefs != nil {
		assigns = append(assigns, b.NotifyPrefsJSON.Value(marshalJSONOrDefault(p.notifyPrefs, "{}")))
	}
	return assigns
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
	botID, flagName string,
	value bool,
	expectedRev *int64,
) (*View, error) {
	now := s.db.NowISO()
	var updated *model.Bot
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, events, txErr := applyBotToggleInTx(ctx, tx, botID, flagName, value, expectedRev, now)
		if txErr != nil {
			return nil, txErr
		}
		updated = row
		return events, nil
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

func applyBotToggleInTx(
	ctx context.Context,
	tx *query.Query,
	botID, flagName string,
	value bool,
	expectedRev *int64,
	now string,
) (*model.Bot, []dal.OutboxEvent, error) {
	existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, nil, fmt.Errorf("load bot: %w", err)
	}
	if existing.ArchivedAt != nil {
		return nil, nil, errno.BotArchived.WithMessage(fmt.Sprintf("Archived bot %q cannot change %q.", botID, flagName))
	}
	targetRev := existing.Revision
	if expectedRev != nil {
		targetRev = *expectedRev
		if existing.Revision != targetRev {
			return nil, nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
		}
	}
	nextRev := targetRev + 1
	flagAssign := tx.Bot.Muted.Value(boolToInt64(value))
	if flagName == "paused" {
		flagAssign = tx.Bot.Paused.Value(boolToInt64(value))
	}
	res, err := tx.Bot.WithContext(ctx).
		Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(targetRev)).
		UpdateSimple(
			flagAssign,
			tx.Bot.Revision.Value(nextRev),
			tx.Bot.UpdatedAt.Value(now),
		)
	if err != nil {
		return nil, nil, err
	}
	if res.RowsAffected == 0 {
		return nil, nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
	}
	row, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		return nil, nil, err
	}
	events := []dal.OutboxEvent{{
		Entity:   "bot",
		Action:   dal.ChangeActionStateChanged,
		EntityID: botID,
		Scope:    map[string]string{"bot_id": botID},
		Revision: &nextRev,
		Patch:    botTogglePatch{field: flagName, value: value},
	}}
	return row, events, nil
}
