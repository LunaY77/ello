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

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

// PeerResolutionScope describes how a target Bot or Session was resolved.
type PeerResolutionScope string

// Canonical peer routing resolution scopes.
const (
	PeerScopeExplicitSession  PeerResolutionScope = "explicit_session"
	PeerScopeHomeSession      PeerResolutionScope = "home_session"
	PeerScopeItemSession      PeerResolutionScope = "item_session"
	PeerScopeMailCreated      PeerResolutionScope = "mail_created"
	PeerScopeSwarmExisting    PeerResolutionScope = "swarm_existing"
	PeerScopeWorktreeExisting PeerResolutionScope = "worktree_existing"
	PeerScopeSwarmCreated     PeerResolutionScope = "swarm_created"
	PeerScopeBotExisting      PeerResolutionScope = "bot_existing"
	PeerScopeBotInboxOnly     PeerResolutionScope = "bot_inbox_only"
)

// ResolveMailTargetOptions configures explicit point-to-point Mail routing
// without minting any virtual swarm_id.
type ResolveMailTargetOptions struct {
	Target          string
	SessionID       *string
	ItemID          *string
	NewSession      bool
	FromBotID       string
	CallerSessionID string
	ProjectID       *string
	WorktreeID      *string
	Title           string
}

// SessionOverrides carries optional per-session runtime overrides applied only
// to a delegation session without modifying the target Bot's global defaults.
type SessionOverrides struct {
	HarnessID *string
	Model     *string
	Effort    *string
}

// ResolvedPeerTarget describes the resolved target Bot and scoped session.
type ResolvedPeerTarget struct {
	BotID           string              `json:"bot_id"`
	BotName         string              `json:"bot_name"`
	SessionID       string              `json:"session_id"`
	SwarmID         string              `json:"swarm_id"`
	CreatedSession  bool                `json:"created_session"`
	ResolutionScope PeerResolutionScope `json:"resolution_scope"`
}

// ResolvePeerOptions customizes peer resolution within a delegation scope.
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
	Overrides             *SessionOverrides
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

// ResolveMailTarget resolves a point-to-point Mail destination with explicit
// Orca-aligned precedence and zero virtual swarm_id creation:
//  1. Explicit SessionID (--session <sid>) or sess_* target -> that session.
//  2. NewSession (--new-session) -> fresh delegation session on target Bot.
//  3. ItemID (--item <id>) -> target Bot's linked session for that WorkItem,
//     falling back through steps 4–6 when no linked session exists.
//  4. Target Bot's active home session (`session_kind = 'home'`).
//  5. Fallback for minimal setups where no home session exists yet: target
//     Bot's latest active non-ephemeral, non-btw session.
//  6. Lazy home-session creation via ensureHomeSession when the target Bot has
//     no active session at all (e.g. after reset or direct seeding).
func (r *ScopedBotRouter) ResolveMailTarget(ctx context.Context, opts ResolveMailTargetOptions) (ResolvedPeerTarget, error) {
	explicitSID := ports.CleanOptionalText(opts.SessionID)
	cleanedTarget := strings.TrimSpace(opts.Target)
	if explicitSID == nil && strings.HasPrefix(cleanedTarget, constants.PrefixSession) {
		explicitSID = &cleanedTarget
	}
	if explicitSID != nil {
		if opts.NewSession {
			return ResolvedPeerTarget{}, errno.ValidationError.WithMessage("Cannot combine --session with --new-session.")
		}
		sess, err := r.db.ReaderQuery.Session.WithContext(ctx).
			Where(r.db.ReaderQuery.Session.ID.Eq(*explicitSID)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ResolvedPeerTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Session %q was not found.", *explicitSID))
			}
			return ResolvedPeerTarget{}, err
		}
		if sess.ArchivedAt != nil {
			return ResolvedPeerTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Session %q is archived.", *explicitSID))
		}
		botRow, err := r.db.ReaderQuery.Bot.WithContext(ctx).
			Where(r.db.ReaderQuery.Bot.ID.Eq(sess.BotID)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ResolvedPeerTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", sess.BotID))
			}
			return ResolvedPeerTarget{}, err
		}
		// If caller also passed --to bot:<name>, confirm the session belongs to that Bot.
		if cleanedTarget != "" && !strings.HasPrefix(cleanedTarget, constants.PrefixSession) {
			if wantBot, bErr := r.resolveBot(ctx, cleanedTarget); bErr == nil && wantBot.ID != botRow.ID {
				return ResolvedPeerTarget{}, errno.ValidationError.WithMessage(
					fmt.Sprintf("Session %q belongs to bot %q, not %q.", sess.ID, botRow.Name, wantBot.Name),
				)
			}
		}
		return ResolvedPeerTarget{
			BotID:           botRow.ID,
			BotName:         botRow.Name,
			SessionID:       sess.ID,
			CreatedSession:  false,
			ResolutionScope: PeerScopeExplicitSession,
		}, nil
	}

	if cleanedTarget == "" {
		return ResolvedPeerTarget{}, errno.NotFound.WithMessage("Target bot or session is empty.")
	}
	botRow, err := r.resolveBot(ctx, cleanedTarget)
	if err != nil {
		return ResolvedPeerTarget{}, err
	}

	if opts.NewSession {
		title := "Mail: " + botRow.Name
		if trimmed := strings.TrimSpace(opts.Title); trimmed != "" {
			title = ports.TruncateRunes(trimmed, 64)
		}
		parentCall := "mail:" + strings.TrimSpace(opts.FromBotID)
		sid, cErr := r.createDelegationSession(ctx, botRow, opts.ProjectID, opts.WorktreeID, opts.CallerSessionID, parentCall, title, nil)
		if cErr != nil {
			return ResolvedPeerTarget{}, cErr
		}
		return ResolvedPeerTarget{
			BotID:           botRow.ID,
			BotName:         botRow.Name,
			SessionID:       sid,
			CreatedSession:  true,
			ResolutionScope: PeerScopeMailCreated,
		}, nil
	}

	if itemID := ports.CleanOptionalText(opts.ItemID); itemID != nil {
		if sid, iErr := r.findItemSessionForBot(ctx, *itemID, botRow.ID); iErr != nil {
			return ResolvedPeerTarget{}, iErr
		} else if sid != "" {
			return ResolvedPeerTarget{
				BotID:           botRow.ID,
				BotName:         botRow.Name,
				SessionID:       sid,
				CreatedSession:  false,
				ResolutionScope: PeerScopeItemSession,
			}, nil
		}
	}

	// Default: deliver to target Bot's active home session.
	if homeSID, hErr := r.findActiveHomeSession(ctx, botRow.ID); hErr != nil {
		return ResolvedPeerTarget{}, hErr
	} else if homeSID != "" {
		return ResolvedPeerTarget{
			BotID:           botRow.ID,
			BotName:         botRow.Name,
			SessionID:       homeSID,
			CreatedSession:  false,
			ResolutionScope: PeerScopeHomeSession,
		}, nil
	}

	// Fallback for minimal setups where a Bot has a non-home active session.
	if existingSID, eErr := r.findLatestActiveSession(ctx, botRow.ID); eErr != nil {
		return ResolvedPeerTarget{}, eErr
	} else if existingSID != "" {
		return ResolvedPeerTarget{
			BotID:           botRow.ID,
			BotName:         botRow.Name,
			SessionID:       existingSID,
			CreatedSession:  false,
			ResolutionScope: PeerScopeBotExisting,
		}, nil
	}

	// Lazily ensure a clean home session when the target Bot has no active
	// session yet (for example after a home-session reset or direct seeding).
	homeSID, created, hErr := r.ensureHomeSession(ctx, botRow)
	if hErr != nil {
		return ResolvedPeerTarget{}, hErr
	}
	return ResolvedPeerTarget{
		BotID:           botRow.ID,
		BotName:         botRow.Name,
		SessionID:       homeSID,
		CreatedSession:  created,
		ResolutionScope: PeerScopeHomeSession,
	}, nil
}

func (r *ScopedBotRouter) findItemSessionForBot(ctx context.Context, itemID, botID string) (string, error) {
	type sidRow struct {
		SessionID string `gorm:"column:sid"`
	}
	var res sidRow
	err := r.db.ReaderDB.WithContext(ctx).
		Table("delegation_tasks").
		Select("delegation_tasks.assigned_session_id AS sid").
		Joins("JOIN sessions ON sessions.id = delegation_tasks.assigned_session_id").
		Where("delegation_tasks.work_item_id = ? AND delegation_tasks.assigned_bot_id = ? AND delegation_tasks.assigned_session_id IS NOT NULL AND sessions.archived_at IS NULL", itemID, botID).
		Order("delegation_tasks.updated_at DESC, delegation_tasks.id DESC").
		Limit(1).
		Take(&res).Error
	if err == nil && res.SessionID != "" {
		return res.SessionID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

	var itemRow model.WorkItem
	err = r.db.ReaderDB.WithContext(ctx).
		Select("owner_bot_id, session_id").
		Where("id = ?", itemID).
		Take(&itemRow).Error
	if err == nil && itemRow.OwnerBotID == botID && itemRow.SessionID != nil && strings.TrimSpace(*itemRow.SessionID) != "" {
		sess, sErr := r.db.ReaderQuery.Session.WithContext(ctx).
			Where(r.db.ReaderQuery.Session.ID.Eq(strings.TrimSpace(*itemRow.SessionID)), r.db.ReaderQuery.Session.ArchivedAt.IsNull()).
			First()
		if sErr == nil && sess != nil && sess.BotID == botID {
			return sess.ID, nil
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	return "", nil
}

func (r *ScopedBotRouter) findActiveHomeSession(ctx context.Context, botID string) (string, error) {
	sessQ := r.db.ReaderQuery.Session
	row, err := sessQ.WithContext(ctx).
		Select(sessQ.ID).
		Where(
			sessQ.BotID.Eq(botID),
			sessQ.SessionKind.Eq("home"),
			sessQ.ArchivedAt.IsNull(),
		).
		Order(sessQ.UpdatedAt.Desc(), sessQ.ID.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.ID, nil
}

func (r *ScopedBotRouter) findLatestActiveSession(ctx context.Context, botID string) (string, error) {
	sessQ := r.db.ReaderQuery.Session
	row, err := sessQ.WithContext(ctx).
		Select(sessQ.ID).
		Where(
			sessQ.BotID.Eq(botID),
			sessQ.SessionKind.Neq("btw"),
			sessQ.Ephemeral.Eq(0),
			sessQ.ArchivedAt.IsNull(),
		).
		Order(sessQ.UpdatedAt.Desc(), sessQ.ID.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.ID, nil
}

// Resolve resolves opts.Target (explicit sess_* ID, bot_* ID, bot:<id>, @name,
// or case-insensitive Bot name) strictly inside opts.SwarmID.
func (r *ScopedBotRouter) Resolve(ctx context.Context, opts ResolvePeerOptions) (ResolvedPeerTarget, error) {
	cleaned := strings.TrimSpace(opts.Target)
	if cleaned == "" {
		return ResolvedPeerTarget{}, errno.NotFound.WithMessage("Target bot or session is empty.")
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
		return nil, errno.NotFound.WithMessage("Target bot or session is empty.")
	}
	if strings.HasPrefix(cleaned, constants.PrefixSession) {
		sess, err := r.db.ReaderQuery.Session.WithContext(ctx).
			Where(r.db.ReaderQuery.Session.ID.Eq(cleaned)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q was not found.", cleaned))
			}
			return nil, err
		}
		if sess.ArchivedAt != nil {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q is archived.", cleaned))
		}
		botRow, err := r.db.ReaderQuery.Bot.WithContext(ctx).
			Where(r.db.ReaderQuery.Bot.ID.Eq(sess.BotID)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", sess.BotID))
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
			return ResolvedPeerTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Session %q was not found.", sessionID))
		}
		return ResolvedPeerTarget{}, err
	}
	if sess.ArchivedAt != nil {
		return ResolvedPeerTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Session %q is archived.", sessionID))
	}
	boundSwarm, err := FindSwarmIDForSession(ctx, r.db, sessionID)
	if err != nil {
		return ResolvedPeerTarget{}, err
	}
	if boundSwarm != "" && boundSwarm != swarmID {
		return ResolvedPeerTarget{}, errno.AuthForbidden.WithMessage(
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
			return ResolvedPeerTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", sess.BotID))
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
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", rawTarget))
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
	return nil, errno.NotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", rawTarget))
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
		Where(r.db.ReaderQuery.Bot.NameKey.Eq(nameKey), r.db.ReaderQuery.Bot.ArchivedAt.IsNull()).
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

	title := "Delegate " + botRow.Name
	if trimmed := strings.TrimSpace(opts.TaskTitle); trimmed != "" {
		title = botRow.Name + ": " + ports.TruncateRunes(trimmed, 48)
	}
	parentCall := fmt.Sprintf("swarm:%s:%s", opts.SwarmID, botRow.ID)
	sid, err := r.createDelegationSession(ctx, botRow, effProject, effWorktree, opts.CallerSessionID, parentCall, title, opts.Overrides)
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
	if sid, err := r.pickSwarmCompatibleSession(ctx, homeRows, swarmID); err != nil || sid != "" {
		return sid, err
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
	return r.pickSwarmCompatibleSession(ctx, otherRows, swarmID)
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
	return r.pickSwarmCompatibleSession(ctx, rows, swarmID)
}

// pickSwarmCompatibleSession returns the first session in candidates that is
// unbound or already bound to swarmID, resolving all candidates' swarm bindings
// in at most two batched SQL queries plus the already-loaded parent_call_id.
func (r *ScopedBotRouter) pickSwarmCompatibleSession(
	ctx context.Context,
	candidates []*model.Session,
	swarmID string,
) (string, error) {
	if len(candidates) == 0 {
		return "", nil
	}
	boundBySession, err := findSwarmIDsForSessions(ctx, r.db, candidates)
	if err != nil {
		return "", err
	}
	for _, cand := range candidates {
		bound := boundBySession[cand.ID]
		if bound == "" || bound == swarmID {
			return cand.ID, nil
		}
	}
	return "", nil
}

func findSwarmIDsForSessions(
	ctx context.Context,
	db *dal.DBPair,
	sessions []*model.Session,
) (map[string]string, error) {
	out := make(map[string]string, len(sessions))
	if len(sessions) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(sessions))
	idSet := make(map[string]struct{}, len(sessions))
	for _, s := range sessions {
		if s == nil || s.ID == "" {
			continue
		}
		if _, dup := idSet[s.ID]; !dup {
			idSet[s.ID] = struct{}{}
			ids = append(ids, s.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	// 1. Batch lookup from delegation_tasks ordered newest first.
	var taskRows []struct {
		SwarmID              string  `gorm:"column:swarm_id"`
		CoordinatorSessionID string  `gorm:"column:coordinator_session_id"`
		AssignedSessionID    *string `gorm:"column:assigned_session_id"`
	}
	if err := db.ReaderDB.WithContext(ctx).
		Table("delegation_tasks").
		Select("swarm_id, coordinator_session_id, assigned_session_id").
		Where("coordinator_session_id IN ? OR assigned_session_id IN ?", ids, ids).
		Order("updated_at DESC, id DESC").
		Find(&taskRows).Error; err != nil {
		return nil, err
	}
	for _, tr := range taskRows {
		if tr.SwarmID == "" {
			continue
		}
		if _, want := idSet[tr.CoordinatorSessionID]; want {
			if _, ok := out[tr.CoordinatorSessionID]; !ok {
				out[tr.CoordinatorSessionID] = tr.SwarmID
			}
		}
		if tr.AssignedSessionID != nil {
			if _, want := idSet[*tr.AssignedSessionID]; want {
				if _, ok := out[*tr.AssignedSessionID]; !ok {
					out[*tr.AssignedSessionID] = tr.SwarmID
				}
			}
		}
	}

	// 2. Batch lookup from delegation_dispatches for remaining unresolved sessions.
	unresolved := make([]string, 0, len(ids)-len(out))
	for _, id := range ids {
		if _, ok := out[id]; !ok {
			unresolved = append(unresolved, id)
		}
	}
	if len(unresolved) > 0 {
		var dispRows []struct {
			SessionID string `gorm:"column:session_id"`
			SwarmID   string `gorm:"column:swarm_id"`
		}
		if err := db.ReaderDB.WithContext(ctx).
			Table("delegation_dispatches").
			Select("delegation_dispatches.session_id, delegation_tasks.swarm_id").
			Joins("JOIN delegation_tasks ON delegation_tasks.id = delegation_dispatches.task_id").
			Where("delegation_dispatches.session_id IN ?", unresolved).
			Order("delegation_dispatches.started_at DESC, delegation_dispatches.id DESC").
			Find(&dispRows).Error; err != nil {
			return nil, err
		}
		for _, dr := range dispRows {
			if dr.SwarmID == "" {
				continue
			}
			if _, ok := out[dr.SessionID]; !ok {
				out[dr.SessionID] = dr.SwarmID
			}
		}
	}

	// 3. Inspect already-loaded sessions.parent_call_id in memory (zero extra SQL).
	for _, s := range sessions {
		if s == nil {
			continue
		}
		if _, ok := out[s.ID]; ok {
			continue
		}
		if sw := extractSwarmFromParentCall(s.ParentCallID); sw != "" {
			out[s.ID] = sw
		}
	}
	return out, nil
}

func extractSwarmFromParentCall(parentCallID *string) string {
	if parentCallID == nil || !strings.HasPrefix(*parentCallID, "swarm:") {
		return ""
	}
	parts := strings.SplitN(*parentCallID, ":", 3)
	if len(parts) >= 2 && parts[1] != "" {
		return parts[1]
	}
	return ""
}

// PreparedDedicatedSession holds a validated, not-yet-persisted delegation
// session row ready to be inserted atomically inside a caller's SQLite WriteTx
// alongside worktree_leases and delegation_tasks (preventing orphan sessions on
// 409 lease conflicts).
type PreparedDedicatedSession struct {
	Row     *model.Session
	Outbox  dal.OutboxEvent
	Created bool
}

// PrepareDedicatedSession resolves opts.Target and prepares a dedicated
// delegation session without committing any database writes. When opts.Target
// references an existing explicit session ID, prep is nil; otherwise the caller
// MUST invoke CreatePreparedSessionInTx inside its single WriteTx.
func (r *ScopedBotRouter) PrepareDedicatedSession(
	ctx context.Context,
	opts ResolvePeerOptions,
) (ResolvedPeerTarget, *PreparedDedicatedSession, error) {
	cleaned := strings.TrimSpace(opts.Target)
	if cleaned == "" {
		return ResolvedPeerTarget{}, nil, errno.NotFound.WithMessage("Target bot or session is empty.")
	}
	if strings.HasPrefix(cleaned, constants.PrefixSession) {
		target, err := r.resolveExplicitSession(ctx, opts.SwarmID, cleaned)
		return target, nil, err
	}
	botRow, err := r.resolveBot(ctx, cleaned)
	if err != nil {
		return ResolvedPeerTarget{}, nil, err
	}
	effWorktree, effProject, err := r.resolveEffectiveContext(ctx, opts)
	if err != nil {
		return ResolvedPeerTarget{}, nil, err
	}
	title := "Delegate " + botRow.Name
	if trimmed := strings.TrimSpace(opts.TaskTitle); trimmed != "" {
		title = botRow.Name + ": " + ports.TruncateRunes(trimmed, 48)
	}
	parentCall := fmt.Sprintf("swarm:%s:%s", opts.SwarmID, botRow.ID)
	prep, err := r.buildPreparedDelegationSession(ctx, botRow, effProject, effWorktree, opts.CallerSessionID, parentCall, title, opts.Overrides)
	if err != nil {
		return ResolvedPeerTarget{}, nil, err
	}
	return ResolvedPeerTarget{
		BotID:           botRow.ID,
		BotName:         botRow.Name,
		SessionID:       prep.Row.ID,
		SwarmID:         opts.SwarmID,
		CreatedSession:  true,
		ResolutionScope: PeerScopeSwarmCreated,
	}, prep, nil
}

// CreatePreparedSessionInTx inserts prep.Row inside tx using now as its
// timestamp and returns the matching session creation Outbox event.
func CreatePreparedSessionInTx(
	ctx context.Context,
	tx *query.Query,
	prep *PreparedDedicatedSession,
	now string,
) (dal.OutboxEvent, bool, error) {
	if prep == nil || prep.Row == nil {
		return dal.OutboxEvent{}, false, nil
	}
	rowCopy := *prep.Row
	rowCopy.CreatedAt = now
	rowCopy.UpdatedAt = now
	if err := tx.Session.WithContext(ctx).Create(&rowCopy); err != nil {
		return dal.OutboxEvent{}, false, err
	}
	return prep.Outbox, true, nil
}

func (r *ScopedBotRouter) buildPreparedDelegationSession(
	ctx context.Context,
	botRow *model.Bot,
	projectID, worktreeID *string,
	parentSessionID, parentCall, title string,
	overrides *SessionOverrides,
) (*PreparedDedicatedSession, error) {
	sid, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		return nil, err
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
	harnessID := botRow.DefaultHarnessID
	var modelOverride, effortOverride *string
	if err := ValidateSessionOverrides(overrides); err != nil {
		return nil, err
	}
	if overrides != nil {
		if h := ports.CleanOptionalText(overrides.HarnessID); h != nil {
			harnessID = *h
		}
		modelOverride = ports.CleanOptionalText(overrides.Model)
		effortOverride = ports.CleanOptionalText(overrides.Effort)
	}
	var parentCallPtr *string
	if strings.TrimSpace(parentCall) != "" {
		pc := strings.TrimSpace(parentCall)
		parentCallPtr = &pc
	}
	row := &model.Session{
		ID:              sid,
		SessionKind:     "delegation",
		BotID:           botRow.ID,
		OriginBotID:     originBotPtr,
		ProjectID:       projectID,
		WorktreeID:      worktreeID,
		HarnessID:       harnessID,
		ModelOverride:   modelOverride,
		EffortOverride:  effortOverride,
		ParentSessionID: parentPtr,
		ParentCallID:    parentCallPtr,
		Ephemeral:       0,
		Title:           title,
		ContextWindow:   0,
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	rev := int64(1)
	scope := map[string]string{"bot_id": botRow.ID, "session_id": sid}
	if projectID != nil {
		scope["project_id"] = *projectID
	}
	if worktreeID != nil {
		scope["worktree_id"] = *worktreeID
	}
	return &PreparedDedicatedSession{
		Row:     row,
		Created: true,
		Outbox: dal.OutboxEvent{
			Entity:   "session",
			Action:   dal.ChangeActionCreated,
			EntityID: sid,
			Scope:    scope,
			Revision: &rev,
			Patch:    sessionDelegationPatch{SessionKind: "delegation", Title: title},
		},
	}, nil
}

func (r *ScopedBotRouter) createDelegationSession(
	ctx context.Context,
	botRow *model.Bot,
	projectID, worktreeID *string,
	parentSessionID, parentCall, title string,
	overrides *SessionOverrides,
) (string, error) {
	prep, err := r.buildPreparedDelegationSession(ctx, botRow, projectID, worktreeID, parentSessionID, parentCall, title, overrides)
	if err != nil {
		return "", err
	}
	now := r.db.NowISO()
	if err := r.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ev, ok, cErr := CreatePreparedSessionInTx(ctx, tx, prep, now)
		if cErr != nil {
			return nil, cErr
		}
		if !ok {
			return nil, nil
		}
		return []dal.OutboxEvent{ev}, nil
	}); err != nil {
		return "", err
	}
	return prep.Row.ID, nil
}

func (r *ScopedBotRouter) ensureHomeSession(ctx context.Context, botRow *model.Bot) (string, bool, error) {
	unlock := r.locks.Lock("mail:home:" + botRow.ID)
	defer unlock()

	if homeSID, err := r.findActiveHomeSession(ctx, botRow.ID); err != nil {
		return "", false, err
	} else if homeSID != "" {
		return homeSID, false, nil
	}

	sid, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		return "", false, err
	}
	now := r.db.NowISO()
	title := strings.TrimSpace(botRow.Name)
	if title == "" {
		title = "Home"
	}
	row := &model.Session{
		ID:            sid,
		SessionKind:   "home",
		BotID:         botRow.ID,
		HarnessID:     botRow.DefaultHarnessID,
		Ephemeral:     0,
		Title:         title,
		ContextWindow: 0,
		Revision:      1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := r.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Session.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionCreated,
			EntityID: sid,
			Scope:    map[string]string{"bot_id": botRow.ID, "session_id": sid},
			Revision: &rev,
			Patch:    sessionDelegationPatch{SessionKind: "home", Title: title},
		}}, nil
	}); err != nil {
		return "", false, err
	}
	return sid, true, nil
}

// validSessionThinkingEfforts defines the canonical thinking_effort whitelist
// accepted for session-level delegation overrides.
var validSessionThinkingEfforts = map[string]struct{}{
	"none":    {},
	"minimal": {},
	"low":     {},
	"medium":  {},
	"high":    {},
	"xhigh":   {},
	"max":     {},
	"ultra":   {},
}

// ValidateSessionOverrides validates session-level harness_id and
// thinking_effort overrides independently of whether a model override is set.
func ValidateSessionOverrides(overrides *SessionOverrides) error {
	if overrides == nil {
		return nil
	}
	if h := ports.CleanOptionalText(overrides.HarnessID); h != nil {
		if !sse.IsValidHarnessID(*h) {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid harness_id %q (allowed: native|claude|codex|agy).", *h),
			)
		}
	}
	if e := ports.CleanOptionalText(overrides.Effort); e != nil {
		if _, ok := validSessionThinkingEfforts[*e]; !ok {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid thinking_effort %q (allowed: none|minimal|low|medium|high|xhigh|max|ultra).", *e),
			)
		}
	}
	return nil
}

// ApplySessionOverrides updates session-level harness/model/thinking overrides
// strictly on sessions (never modifying the Bot's global default configuration).
// If harnessID differs from the session's active harness, PendingHarnessSwitch
// is staged so the switch takes effect cleanly on the next turn.
func ApplySessionOverrides(
	ctx context.Context,
	db *dal.DBPair,
	sessionID string,
	overrides *SessionOverrides,
) error {
	if db == nil || strings.TrimSpace(sessionID) == "" || overrides == nil {
		return nil
	}
	if err := ValidateSessionOverrides(overrides); err != nil {
		return err
	}
	harnessOpt := ports.CleanOptionalText(overrides.HarnessID)
	modelOpt := ports.CleanOptionalText(overrides.Model)
	effortOpt := ports.CleanOptionalText(overrides.Effort)
	if harnessOpt == nil && modelOpt == nil && effortOpt == nil {
		return nil
	}
	now := db.NowISO()
	return db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		sess, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if err != nil {
			return nil, err
		}
		s := tx.Session
		assigns := make([]field.AssignExpr, 0, 5)
		if harnessOpt != nil && *harnessOpt != sess.HarnessID {
			assigns = append(assigns, s.PendingHarnessSwitch.Value(*harnessOpt))
		}
		if modelOpt != nil {
			assigns = append(assigns, s.ModelOverride.Value(*modelOpt))
		}
		if effortOpt != nil {
			assigns = append(assigns, s.EffortOverride.Value(*effortOpt))
		}
		if len(assigns) == 0 {
			return nil, nil
		}
		nextRev := sess.Revision + 1
		assigns = append(assigns, s.Revision.Value(nextRev), s.UpdatedAt.Value(now))
		if _, err := s.WithContext(ctx).Where(s.ID.Eq(sessionID)).UpdateSimple(assigns...); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": sess.BotID, "session_id": sessionID},
			Revision: &nextRev,
		}}, nil
	})
}

// FindSwarmIDForSession resolves the delegation scope bound to sessionID by
// inspecting delegation_tasks, delegation_dispatches, and delegation parent_call_id.
// Pure point-to-point bot_messages never bind or pollute a session's swarm_id.
func FindSwarmIDForSession(ctx context.Context, db *dal.DBPair, sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	var taskRow model.DelegationTask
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
		Table("delegation_tasks").
		Select("delegation_tasks.swarm_id").
		Joins("JOIN delegation_dispatches ON delegation_dispatches.task_id = delegation_tasks.id").
		Where("delegation_dispatches.session_id = ?", sessionID).
		Order("delegation_dispatches.started_at DESC, delegation_dispatches.id DESC").
		Limit(1).
		Take(&dispRow).Error
	if err == nil && dispRow.SwarmID != "" {
		return dispRow.SwarmID, nil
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

// FindSessionForBotInSwarm looks up an active non-archived delegation session
// belonging to botID inside swarmID across tasks, dispatches, and delegation
// parent_call_id metadata (without scanning point-to-point bot_messages).
func FindSessionForBotInSwarm(ctx context.Context, db *dal.DBPair, swarmID, botID string) (string, error) {
	type sessionIDRow struct {
		SessionID string `gorm:"column:sid"`
	}
	queries := []func() *gorm.DB{
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("delegation_tasks").
				Select("delegation_tasks.assigned_session_id AS sid").
				Joins("JOIN sessions ON sessions.id = delegation_tasks.assigned_session_id").
				Where("delegation_tasks.swarm_id = ? AND delegation_tasks.assigned_bot_id = ? AND delegation_tasks.assigned_session_id IS NOT NULL AND sessions.archived_at IS NULL", swarmID, botID).
				Order("delegation_tasks.updated_at DESC, delegation_tasks.id DESC").
				Limit(1)
		},
		func() *gorm.DB {
			return db.ReaderDB.WithContext(ctx).
				Table("delegation_dispatches").
				Select("delegation_dispatches.session_id AS sid").
				Joins("JOIN delegation_tasks ON delegation_tasks.id = delegation_dispatches.task_id").
				Joins("JOIN sessions ON sessions.id = delegation_dispatches.session_id").
				Where("delegation_tasks.swarm_id = ? AND delegation_dispatches.bot_id = ? AND sessions.archived_at IS NULL", swarmID, botID).
				Order("delegation_dispatches.started_at DESC, delegation_dispatches.id DESC").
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
			return "", errno.AuthForbidden.WithMessage(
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
	return "", errno.NotFound.WithMessage(fmt.Sprintf("No swarm found for session %q.", callerSessionID))
}
