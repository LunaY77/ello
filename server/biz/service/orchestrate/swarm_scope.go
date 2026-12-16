package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// FindSwarmIDForSession resolves the Swarm ID bound to sessionID by inspecting
// swarm_tasks, swarm_dispatches, bot_messages, and sessions.parent_call_id.
func FindSwarmIDForSession(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	if id, err := findSwarmIDFromTasks(ctx, db, sessionID); err != nil || id != "" {
		return id, err
	}
	if id, err := findSwarmIDFromDispatches(ctx, db, sessionID); err != nil || id != "" {
		return id, err
	}
	if id, err := findSwarmIDFromMessages(ctx, db, sessionID); err != nil || id != "" {
		return id, err
	}
	return findSwarmIDFromSessionParentCall(ctx, db, sessionID)
}

func findSwarmIDFromTasks(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	var row model.SwarmTask
	err := db.ReaderDB.WithContext(ctx).
		Select("swarm_id").
		Where("coordinator_session_id = ? OR assigned_session_id = ?", sessionID, sessionID).
		Order("updated_at DESC, id DESC").
		Limit(1).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.SwarmID, nil
}

func findSwarmIDFromDispatches(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	var row struct {
		SwarmID string `gorm:"column:swarm_id"`
	}
	err := db.ReaderDB.WithContext(ctx).
		Table("swarm_tasks").
		Select("swarm_tasks.swarm_id").
		Joins("JOIN swarm_dispatches ON swarm_dispatches.task_id = swarm_tasks.id").
		Where("swarm_dispatches.session_id = ?", sessionID).
		Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
		Limit(1).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.SwarmID, nil
}

func findSwarmIDFromMessages(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	var row model.BotMessage
	err := db.ReaderDB.WithContext(ctx).
		Select("swarm_id").
		Where("from_session_id = ? OR to_session_id = ?", sessionID, sessionID).
		Order("created_at DESC, id DESC").
		Limit(1).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.SwarmID, nil
}

func findSwarmIDFromSessionParentCall(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	sess, err := db.ReaderQuery.Session.WithContext(ctx).
		Where(db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if sess.ParentCallID == nil || !strings.HasPrefix(*sess.ParentCallID, "swarm:") {
		return "", nil
	}
	parts := strings.SplitN(*sess.ParentCallID, ":", 3)
	if len(parts) >= 2 && parts[1] != "" {
		return parts[1], nil
	}
	return "", nil
}

func findSessionForBotInSwarm(ctx context.Context, db *dal.DBPair, swarmID, botID string) (string, error) {
	type idRow struct {
		ID string `gorm:"column:sid"`
	}
	queries := []func() *gorm.DB{
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("swarm_tasks").
				Select("swarm_tasks.assigned_session_id AS sid").
				Joins("JOIN sessions ON sessions.id = swarm_tasks.assigned_session_id").
				Where("swarm_tasks.swarm_id = ? AND swarm_tasks.assigned_bot_id = ? AND swarm_tasks.assigned_session_id IS NOT NULL AND sessions.archived_at IS NULL", swarmID, botID).
				Order("swarm_tasks.updated_at DESC, swarm_tasks.id DESC").
				Limit(1)
		},
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("swarm_dispatches").
				Select("swarm_dispatches.session_id AS sid").
				Joins("JOIN swarm_tasks ON swarm_tasks.id = swarm_dispatches.task_id").
				Joins("JOIN sessions ON sessions.id = swarm_dispatches.session_id").
				Where("swarm_tasks.swarm_id = ? AND swarm_dispatches.bot_id = ? AND sessions.archived_at IS NULL", swarmID, botID).
				Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
				Limit(1)
		},
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("bot_messages").
				Select("bot_messages.to_session_id AS sid").
				Joins("JOIN sessions ON sessions.id = bot_messages.to_session_id").
				Where("bot_messages.swarm_id = ? AND bot_messages.to_bot_id = ? AND bot_messages.to_session_id IS NOT NULL AND sessions.archived_at IS NULL", swarmID, botID).
				Order("bot_messages.created_at DESC, bot_messages.id DESC").
				Limit(1)
		},
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("bot_messages").
				Select("bot_messages.from_session_id AS sid").
				Joins("JOIN sessions ON sessions.id = bot_messages.from_session_id").
				Where("bot_messages.swarm_id = ? AND bot_messages.from_bot_id = ? AND bot_messages.from_session_id IS NOT NULL AND sessions.archived_at IS NULL", swarmID, botID).
				Order("bot_messages.created_at DESC, bot_messages.id DESC").
				Limit(1)
		},
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("sessions").
				Select("sessions.id AS sid").
				Where("sessions.bot_id = ? AND sessions.parent_call_id = ? AND sessions.archived_at IS NULL", botID, fmt.Sprintf("swarm:%s:%s", swarmID, botID)).
				Order("sessions.updated_at DESC, sessions.id DESC").
				Limit(1)
		},
	}
	for _, build := range queries {
		var res idRow
		err := build().First(&res).Error
		if err == nil && res.ID != "" {
			return res.ID, nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	return "", nil
}

// ResolveCallerSwarmID enforces that callerSessionID cannot write into a
// different Swarm than the one it is already bound to.
func ResolveCallerSwarmID(ctx context.Context, db *dal.DBPair, callerSessionID string, explicitSwarmID *string, createIfMissing bool) (string, error) {
	bound, err := FindSwarmIDForSession(ctx, db, callerSessionID)
	if err != nil {
		return "", err
	}
	if explicitSwarmID != nil && strings.TrimSpace(*explicitSwarmID) != "" {
		reqSwarm := strings.TrimSpace(*explicitSwarmID)
		if bound != "" && bound != reqSwarm {
			return "", errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Session %q belongs to swarm %q, cannot act in %q.", callerSessionID, bound, reqSwarm),
			).WithDetails(map[string]string{
				"session_id":         callerSessionID,
				"bound_swarm_id":     bound,
				"requested_swarm_id": reqSwarm,
			})
		}
		return reqSwarm, nil
	}
	if bound != "" {
		return bound, nil
	}
	if createIfMissing {
		return constants.NewPrefixedID(constants.PrefixSwarm)
	}
	return "", errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("No swarm found for session %q.", callerSessionID))
}

func truncateRunes(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen])
}
