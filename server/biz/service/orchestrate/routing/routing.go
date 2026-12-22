// Package routing provides Swarm-scoped Bot/Session peer resolution and Swarm
// membership lookup shared by the swarm and mailbox services.
//
// Security & concurrency invariants:
//   - A session bound to one Swarm can never resolve or mutate targets in
//     another Swarm (403 SWARM_SCOPE_FORBIDDEN).
//   - Concurrent resolutions for the same (swarm_id, bot_id) pair are serialized
//     through a reference-counted pkg/keylock.Map so idle lock keys are reclaimed
//     automatically without unbounded map growth.
package routing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

// PeerResolutionScope describes how a target Bot or Session was resolved.
type PeerResolutionScope string

// Canonical peer routing resolution scopes.
const (
	PeerScopeExplicitSession  PeerResolutionScope = "explicit_session"
	PeerScopeSwarmExisting    PeerResolutionScope = "swarm_existing"
	PeerScopeWorktreeExisting PeerResolutionScope = "worktree_existing"
	PeerScopeSwarmCreated     PeerResolutionScope = "swarm_created"
	PeerScopeBotExisting      PeerResolutionScope = "bot_existing"
	PeerScopeBotInboxOnly     PeerResolutionScope = "bot_inbox_only"
)

// ResolvedPeerTarget describes the resolved target Bot and scoped session.
type ResolvedPeerTarget struct {
	BotID           string              `json:"bot_id"`
	BotName         string              `json:"bot_name"`
	SessionID       string              `json:"session_id"`
	SwarmID         string              `json:"swarm_id"`
	CreatedSession  bool                `json:"created_session"`
	ResolutionScope PeerResolutionScope `json:"resolution_scope"`
}

// ResolvePeerOptions customizes peer resolution within a Swarm scope.
type ResolvePeerOptions struct {
	SwarmID               string
	Target                string
	CallerSessionID       string
	WorktreeID            *string
	ProjectID             *string
	DedicatedSession      bool
	NoCreateSession       bool
	TaskTitle             string
	InheritCallerWorktree bool
}

type sessionDelegationPatch struct {
	SessionKind string `json:"session_kind"`
	Title       string `json:"title"`
}

// ScopedBotRouter resolves Bot names, IDs, or explicit Session IDs strictly
// within a Swarm scope so cross-swarm session bleeding is impossible.
type ScopedBotRouter struct {
	db    *dal.DBPair
	locks *keylock.Map[string]
}

// NewScopedBotRouter constructs a ScopedBotRouter backed by db.
func NewScopedBotRouter(db *dal.DBPair) *ScopedBotRouter {
	return &ScopedBotRouter{
		db:    db,
		locks: keylock.New[string](),
	}
}

// Resolve resolves opts.Target (explicit sess_* ID, bot_* ID, bot:<id>, @name,
// or case-insensitive Bot name) strictly inside opts.SwarmID.
func (r *ScopedBotRouter) Resolve(ctx context.Context, opts ResolvePeerOptions) (ResolvedPeerTarget, error) {
	cleaned := strings.TrimSpace(opts.Target)
	if cleaned == "" {
		return ResolvedPeerTarget{}, errno.SwarmTargetNotFound.WithMessage("Target bot or session is empty.")
	}
	if strings.HasPrefix(cleaned, constants.PrefixSession) {
		return r.resolveExplicitSession(ctx, opts.SwarmID, cleaned)
	}
	botRow, err := r.resolveBot(ctx, cleaned)
	if err != nil {
		return ResolvedPeerTarget{}, err
	}
	return r.resolveBotSession(ctx, botRow, opts)
}

// LookupTargetBot performs a read-only lookup of the active target Bot for
// target (explicit sess_* ID, bot_* ID, bot:<id>, @name, or Bot name) without
// creating any sessions or worktrees. Callers use it for target validation
// before allocating resources.
func (r *ScopedBotRouter) LookupTargetBot(ctx context.Context, target string) (*model.Bot, error) {
	cleaned := strings.TrimSpace(target)
	if cleaned == "" {
		return nil, errno.SwarmTargetNotFound.WithMessage("Target bot or session is empty.")
	}
	if strings.HasPrefix(cleaned, constants.PrefixSession) {
		sess, err := r.db.ReaderQuery.Session.WithContext(ctx).
			Where(r.db.ReaderQuery.Session.ID.Eq(cleaned)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Session %q was not found.", cleaned))
			}
			return nil, err
		}
		if sess.ArchivedAt != nil {
			return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Session %q is archived.", cleaned))
		}
		botRow, err := r.db.ReaderQuery.Bot.WithContext(ctx).
			Where(r.db.ReaderQuery.Bot.ID.Eq(sess.BotID)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", sess.BotID))
			}
			return nil, err
		}
		return botRow, nil
	}
	return r.resolveBot(ctx, cleaned)
}

func (r *ScopedBotRouter) resolveExplicitSession(ctx context.Context, swarmID, sessionID string) (ResolvedPeerTarget, error) {
	sess, err := r.db.ReaderQuery.Session.WithContext(ctx).
		Where(r.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ResolvedPeerTarget{}, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Session %q was not found.", sessionID))
		}
		return ResolvedPeerTarget{}, err
	}
	if sess.ArchivedAt != nil {
		return ResolvedPeerTarget{}, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Session %q is archived.", sessionID))
	}
	boundSwarm, err := FindSwarmIDForSession(ctx, r.db, sessionID)
	if err != nil {
		return ResolvedPeerTarget{}, err
	}
	if boundSwarm != "" && boundSwarm != swarmID {
		return ResolvedPeerTarget{}, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Session %q belongs to swarm %q, not %q.", sessionID, boundSwarm, swarmID),
		).WithDetails(map[string]string{
			"target_session_id": sessionID,
			"target_swarm_id":   boundSwarm,
			"caller_swarm_id":   swarmID,
		})
	}
	botRow, err := r.db.ReaderQuery.Bot.WithContext(ctx).
		Where(r.db.ReaderQuery.Bot.ID.Eq(sess.BotID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ResolvedPeerTarget{}, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", sess.BotID))
		}
		return ResolvedPeerTarget{}, err
	}
	return ResolvedPeerTarget{
		BotID:           botRow.ID,
		BotName:         botRow.Name,
		SessionID:       sess.ID,
		SwarmID:         swarmID,
		CreatedSession:  false,
		ResolutionScope: PeerScopeExplicitSession,
	}, nil
}

func (r *ScopedBotRouter) resolveBot(ctx context.Context, rawTarget string) (*model.Bot, error) {
	cleaned := strings.TrimSpace(rawTarget)
	if len(cleaned) >= 4 && strings.EqualFold(cleaned[:4], "bot:") {
		cleaned = strings.TrimSpace(cleaned[4:])
	}
	normalized := strings.TrimSpace(strings.TrimLeft(cleaned, "@"))
	if normalized == "" {
		return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", rawTarget))
	}

	lookups := []func(context.Context, string) (*model.Bot, bool, error){r.lookupBotByName, r.lookupBotByID}
	if strings.HasPrefix(normalized, constants.PrefixBot) {
		lookups = []func(context.Context, string) (*model.Bot, bool, error){r.lookupBotByID, r.lookupBotByName}
	}
	for _, fn := range lookups {
		row, found, err := fn(ctx, normalized)
		if err != nil {
			return nil, err
		}
		if found {
			if row.ArchivedAt != nil {
				break
			}
			return row, nil
		}
	}
	return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", rawTarget))
}

func (r *ScopedBotRouter) lookupBotByID(ctx context.Context, id string) (*model.Bot, bool, error) {
	row, err := r.db.ReaderQuery.Bot.WithContext(ctx).
		Where(r.db.ReaderQuery.Bot.ID.Eq(id)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func (r *ScopedBotRouter) lookupBotByName(ctx context.Context, raw string) (*model.Bot, bool, error) {
	nameKey, err := botsvc.NormalizeBotNameKey(raw)
	if err != nil {
		return nil, false, nil
	}
	row, qErr := r.db.ReaderQuery.Bot.WithContext(ctx).
		Where(r.db.ReaderQuery.Bot.NameKey.Eq(nameKey)).
		First()
	if errors.Is(qErr, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if qErr != nil {
		return nil, false, qErr
	}
	return row, true, nil
}

func (r *ScopedBotRouter) resolveBotSession(
	ctx context.Context,
	botRow *model.Bot,
	opts ResolvePeerOptions,
) (ResolvedPeerTarget, error) {
	unlock := r.locks.Lock(opts.SwarmID + ":" + botRow.ID)
	defer unlock()

	if !opts.DedicatedSession {
		existingID, err := FindSessionForBotInSwarm(ctx, r.db, opts.SwarmID, botRow.ID)
		if err != nil {
			return ResolvedPeerTarget{}, err
		}
		if existingID != "" {
			return ResolvedPeerTarget{
				BotID:           botRow.ID,
				BotName:         botRow.Name,
				SessionID:       existingID,
				SwarmID:         opts.SwarmID,
				CreatedSession:  false,
				ResolutionScope: PeerScopeSwarmExisting,
			}, nil
		}
	}

	effWorktree, effProject, err := r.resolveEffectiveContext(ctx, opts)
	if err != nil {
		return ResolvedPeerTarget{}, err
	}

	if !opts.DedicatedSession && effWorktree != nil {
		wtSessID, err := r.findUnboundWorktreeSession(ctx, opts.SwarmID, botRow.ID, *effWorktree)
		if err != nil {
			return ResolvedPeerTarget{}, err
		}
		if wtSessID != "" {
			return ResolvedPeerTarget{
				BotID:           botRow.ID,
				BotName:         botRow.Name,
				SessionID:       wtSessID,
				SwarmID:         opts.SwarmID,
				CreatedSession:  false,
				ResolutionScope: PeerScopeWorktreeExisting,
			}, nil
		}
	}

	// Silent status messages (NoCreateSession=true) must never fabricate an
	// empty ghost delegation session that will never be woken. Reuse the target
	// Bot's existing Home/non-ephemeral session when scope-compatible, or fall
	// back to bot-scoped inbox persistence (empty SessionID).
	if opts.NoCreateSession {
		existingSID, err := r.findExistingSessionWithoutCreate(ctx, opts.SwarmID, botRow.ID)
		if err != nil {
			return ResolvedPeerTarget{}, err
		}
		if existingSID != "" {
			return ResolvedPeerTarget{
				BotID:           botRow.ID,
				BotName:         botRow.Name,
				SessionID:       existingSID,
				SwarmID:         opts.SwarmID,
				CreatedSession:  false,
				ResolutionScope: PeerScopeBotExisting,
			}, nil
		}
		return ResolvedPeerTarget{
			BotID:           botRow.ID,
			BotName:         botRow.Name,
			SessionID:       "",
			SwarmID:         opts.SwarmID,
			CreatedSession:  false,
			ResolutionScope: PeerScopeBotInboxOnly,
		}, nil
	}

	title := "Swarm " + botRow.Name
	if trimmed := strings.TrimSpace(opts.TaskTitle); trimmed != "" {
		title = "Swarm " + botRow.Name + ": " + ports.TruncateRunes(trimmed, 48)
	}
	sid, err := r.createDelegationSession(ctx, botRow, effProject, effWorktree, opts.CallerSessionID, opts.SwarmID, title)
	if err != nil {
		return ResolvedPeerTarget{}, err
	}
	return ResolvedPeerTarget{
		BotID:           botRow.ID,
		BotName:         botRow.Name,
		SessionID:       sid,
		SwarmID:         opts.SwarmID,
		CreatedSession:  true,
		ResolutionScope: PeerScopeSwarmCreated,
	}, nil
}

// findExistingSessionWithoutCreate searches for an active non-archived session
// owned by botID (preferring its Home session, then other non-ephemeral
// sessions) that is either unbound or already associated with swarmID.
func (r *ScopedBotRouter) findExistingSessionWithoutCreate(ctx context.Context, swarmID, botID string) (string, error) {
	sessQ := r.db.ReaderQuery.Session
	homeRows, err := sessQ.WithContext(ctx).
		Where(
			sessQ.BotID.Eq(botID),
			sessQ.SessionKind.Eq("home"),
			sessQ.ArchivedAt.IsNull(),
		).
		Order(sessQ.UpdatedAt.Desc(), sessQ.ID.Desc()).
		Limit(10).
		Find()
	if err != nil {
		return "", err
	}
	for _, cand := range homeRows {
		bound, bErr := FindSwarmIDForSession(ctx, r.db, cand.ID)
		if bErr != nil {
			return "", bErr
		}
		if bound == "" || bound == swarmID {
			return cand.ID, nil
		}
	}

	otherRows, err := sessQ.WithContext(ctx).
		Where(
			sessQ.BotID.Eq(botID),
			sessQ.SessionKind.Neq("home"),
			sessQ.Ephemeral.Eq(0),
			sessQ.ArchivedAt.IsNull(),
		).
		Order(sessQ.Pinned.Desc(), sessQ.UpdatedAt.Desc(), sessQ.ID.Desc()).
		Limit(20).
		Find()
	if err != nil {
		return "", err
	}
	for _, cand := range otherRows {
		bound, bErr := FindSwarmIDForSession(ctx, r.db, cand.ID)
		if bErr != nil {
			return "", bErr
		}
		if bound == "" || bound == swarmID {
			return cand.ID, nil
		}
	}
	return "", nil
}

func (r *ScopedBotRouter) resolveEffectiveContext(ctx context.Context, opts ResolvePeerOptions) (worktreeID, projectID *string, err error) {
	worktreeID = opts.WorktreeID
	projectID = opts.ProjectID
	if opts.CallerSessionID == "" || (worktreeID != nil && projectID != nil) {
		return worktreeID, projectID, nil
	}
	caller, qErr := r.db.ReaderQuery.Session.WithContext(ctx).
		Where(r.db.ReaderQuery.Session.ID.Eq(opts.CallerSessionID)).
		First()
	if qErr != nil {
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return worktreeID, projectID, nil
		}
		return nil, nil, qErr
	}
	if worktreeID == nil && opts.InheritCallerWorktree {
		worktreeID = caller.WorktreeID
	}
	if projectID == nil {
		projectID = caller.ProjectID
	}
	return worktreeID, projectID, nil
}

func (r *ScopedBotRouter) findUnboundWorktreeSession(ctx context.Context, swarmID, botID, worktreeID string) (string, error) {
	sessQ := r.db.ReaderQuery.Session
	rows, err := sessQ.WithContext(ctx).
		Where(
			sessQ.BotID.Eq(botID),
			sessQ.WorktreeID.Eq(worktreeID),
			sessQ.SessionKind.Eq("delegation"),
			sessQ.Ephemeral.Eq(0),
			sessQ.ArchivedAt.IsNull(),
		).
		Order(sessQ.Pinned.Desc(), sessQ.UpdatedAt.Desc(), sessQ.ID.Desc()).
		Limit(20).
		Find()
	if err != nil {
		return "", err
	}
	for _, cand := range rows {
		bound, bErr := FindSwarmIDForSession(ctx, r.db, cand.ID)
		if bErr != nil {
			return "", bErr
		}
		if bound == "" || bound == swarmID {
			return cand.ID, nil
		}
	}
	return "", nil
}

func (r *ScopedBotRouter) createDelegationSession(
	ctx context.Context,
	botRow *model.Bot,
	projectID, worktreeID *string,
	parentSessionID, swarmID, title string,
) (string, error) {
	sid, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		return "", err
	}
	now := r.db.NowISO()
	var parentPtr, originBotPtr *string
	if trimmed := strings.TrimSpace(parentSessionID); trimmed != "" {
		parentPtr = &trimmed
		if parentRow, pErr := r.db.ReaderQuery.Session.WithContext(ctx).
			Select(r.db.ReaderQuery.Session.BotID).
			Where(r.db.ReaderQuery.Session.ID.Eq(trimmed)).
			First(); pErr == nil && parentRow != nil && parentRow.BotID != "" {
			ob := parentRow.BotID
			originBotPtr = &ob
		}
	}
	parentCall := fmt.Sprintf("swarm:%s:%s", swarmID, botRow.ID)
	row := &model.Session{
		ID:              sid,
		SessionKind:     "delegation",
		BotID:           botRow.ID,
		OriginBotID:     originBotPtr,
		ProjectID:       projectID,
		WorktreeID:      worktreeID,
		HarnessID:       botRow.DefaultHarnessID,
		ParentSessionID: parentPtr,
		ParentCallID:    &parentCall,
		Ephemeral:       0,
		Title:           title,
		ContextWindow:   0,
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := r.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Session.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		rev := int64(1)
		scope := map[string]string{"bot_id": botRow.ID, "session_id": sid}
		if projectID != nil {
			scope["project_id"] = *projectID
		}
		if worktreeID != nil {
			scope["worktree_id"] = *worktreeID
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionCreated,
			EntityID: sid,
			Scope:    scope,
			Revision: &rev,
			Patch:    sessionDelegationPatch{SessionKind: "delegation", Title: title},
		}}, nil
	}); err != nil {
		return "", err
	}
	return sid, nil
}

// FindSwarmIDForSession resolves the Swarm ID bound to sessionID by inspecting
// swarm_tasks, swarm_dispatches, bot_messages, and sessions.parent_call_id.
func FindSwarmIDForSession(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	var taskRow model.SwarmTask
	err := db.ReaderDB.WithContext(ctx).
		Select("swarm_id").
		Where("coordinator_session_id = ? OR assigned_session_id = ?", sessionID, sessionID).
		Order("updated_at DESC, id DESC").
		Limit(1).
		Take(&taskRow).Error
	if err == nil && taskRow.SwarmID != "" {
		return taskRow.SwarmID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

	var dispRow struct {
		SwarmID string `gorm:"column:swarm_id"`
	}
	err = db.ReaderDB.WithContext(ctx).
		Table("swarm_tasks").
		Select("swarm_tasks.swarm_id").
		Joins("JOIN swarm_dispatches ON swarm_dispatches.task_id = swarm_tasks.id").
		Where("swarm_dispatches.session_id = ?", sessionID).
		Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
		Limit(1).
		Take(&dispRow).Error
	if err == nil && dispRow.SwarmID != "" {
		return dispRow.SwarmID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

	var msgRow model.BotMessage
	err = db.ReaderDB.WithContext(ctx).
		Select("swarm_id").
		Where("from_session_id = ? OR to_session_id = ?", sessionID, sessionID).
		Order("created_at DESC, id DESC").
		Limit(1).
		Take(&msgRow).Error
	if err == nil && msgRow.SwarmID != "" {
		return msgRow.SwarmID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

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

// FindSessionForBotInSwarm looks up an active non-archived session belonging to
// botID inside swarmID across tasks, dispatches, mailbox history, and
// delegation parent_call_id metadata.
//
// SQLite/GORM invariant: queries use Take (never First) with a non-PK projection
// struct so GORM does not synthesize an implicit "ORDER BY <table>.sid" clause
// referencing the SELECT alias instead of a physical table column.
func FindSessionForBotInSwarm(ctx context.Context, db *dal.DBPair, swarmID, botID string) (string, error) {
	type sessionIDRow struct {
		SessionID string `gorm:"column:sid"`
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
		var res sessionIDRow
		err := build().Take(&res).Error
		if err == nil && res.SessionID != "" {
			return res.SessionID, nil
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
