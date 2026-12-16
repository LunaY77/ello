package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ScopedBotRouter resolves Bot names, IDs, or explicit Session IDs strictly
// within a Swarm scope so cross-swarm session bleeding is impossible.
type ScopedBotRouter struct {
	db     *dal.DBPair
	lockMu sync.Mutex
	locks  map[string]*sync.Mutex
}

// NewScopedBotRouter constructs a ScopedBotRouter backed by db.
func NewScopedBotRouter(db *dal.DBPair) *ScopedBotRouter {
	return &ScopedBotRouter{
		db:    db,
		locks: make(map[string]*sync.Mutex),
	}
}

// ResolvePeerOptions customizes peer resolution within a Swarm scope.
type ResolvePeerOptions struct {
	SwarmID               string
	Target                string
	CallerSessionID       string
	WorktreeID            *string
	ProjectID             *string
	DedicatedSession      bool
	TaskTitle             string
	InheritCallerWorktree bool
}

// Resolve resolves Target (explicit sess_* ID, bot_* ID, bot:<id>, @name, or
// case-insensitive Bot name) strictly inside opts.SwarmID.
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

func (r *ScopedBotRouter) lockFor(swarmID, botID string) *sync.Mutex {
	key := swarmID + ":" + botID
	r.lockMu.Lock()
	mu, ok := r.locks[key]
	if !ok {
		mu = &sync.Mutex{}
		r.locks[key] = mu
	}
	r.lockMu.Unlock()
	return mu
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
	mu := r.lockFor(opts.SwarmID, botRow.ID)
	mu.Lock()
	defer mu.Unlock()

	if !opts.DedicatedSession {
		existingID, err := findSessionForBotInSwarm(ctx, r.db, opts.SwarmID, botRow.ID)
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

	title := "Swarm " + botRow.Name
	if trimmed := strings.TrimSpace(opts.TaskTitle); trimmed != "" {
		title = "Swarm " + botRow.Name + ": " + truncateRunes(trimmed, 48)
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
	var parentPtr *string
	if strings.TrimSpace(parentSessionID) != "" {
		p := strings.TrimSpace(parentSessionID)
		parentPtr = &p
	}
	parentCall := fmt.Sprintf("swarm:%s:%s", swarmID, botRow.ID)
	row := &model.Session{
		ID:              sid,
		SessionKind:     "delegation",
		BotID:           botRow.ID,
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
