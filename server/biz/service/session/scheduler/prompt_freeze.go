package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

const activeChatLookbackWindow = 48 * time.Hour

type sessionPromptFreezeState struct {
	FrozenPromptText          string
	FrozenPromptMetaJSON      string
	LastSyncedContextMetaJSON string
}

// runPromptSyncPlan tracks frozen-prompt initialization, ride-along delta
// advancement, external thread-recreation refreshes, and post-run solo memory
// zero-echo baseline updates across a single Run lifecycle.
type runPromptSyncPlan struct {
	mu                   sync.Mutex
	sessionID            string
	isBtw                bool
	promptInput          sessionprompt.Input
	turnCompactionNodeID string
	turnAnchorNodeID     string
	initialFreeze        bool
	rebuilt              bool
	committedSnap        sessionprompt.ContextSnapshot
	pendingSyncedSnap    *sessionprompt.ContextSnapshot
}

func (s *RunScheduler) latestActiveCompactionNodeID(ctx context.Context, sessionID string) string {
	if s == nil || s.db == nil || s.db.ReaderDB == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	var nodeID string
	row := s.db.ReaderDB.WithContext(ctx).Raw(
		`SELECT node_id FROM session_nodes WHERE session_id = ? AND is_on_active_branch = 1 AND kind = 'compaction' ORDER BY seq DESC LIMIT 1`,
		sessionID,
	).Row()
	if err := row.Scan(&nodeID); err != nil {
		return ""
	}
	return strings.TrimSpace(nodeID)
}

func (s *RunScheduler) isSessionNodeOnActiveBranch(ctx context.Context, sessionID, nodeID string) bool {
	if s == nil || s.db == nil || s.db.ReaderDB == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(nodeID) == "" {
		return true
	}
	var active int
	row := s.db.ReaderDB.WithContext(ctx).Raw(
		`SELECT is_on_active_branch FROM session_nodes WHERE session_id = ? AND node_id = ? LIMIT 1`,
		sessionID,
		strings.TrimSpace(nodeID),
	).Row()
	if err := row.Scan(&active); err != nil {
		return false
	}
	return active == 1
}

func resolveSessionAnchorNodeID(sessRow *model.Session) string {
	if sessRow == nil || sessRow.ActiveHeadNodeID == nil {
		return ""
	}
	return strings.TrimSpace(*sessRow.ActiveHeadNodeID)
}

func (s *RunScheduler) loadSessionPromptFreezeState(ctx context.Context, sessionID string) (sessionPromptFreezeState, error) {
	if s == nil || s.db == nil || s.db.ReaderDB == nil {
		return sessionPromptFreezeState{}, nil
	}
	var out sessionPromptFreezeState
	row := s.db.ReaderDB.WithContext(ctx).Raw(
		`SELECT frozen_prompt_text, frozen_prompt_meta_json, last_synced_context_meta_json FROM sessions WHERE id = ?`,
		sessionID,
	).Row()
	if err := row.Scan(&out.FrozenPromptText, &out.FrozenPromptMetaJSON, &out.LastSyncedContextMetaJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sessionPromptFreezeState{}, nil
		}
		return sessionPromptFreezeState{}, fmt.Errorf("read session prompt freeze columns for %q: %w", sessionID, err)
	}
	return out, nil
}

func (s *RunScheduler) saveSessionFrozenPrompt(
	ctx context.Context,
	sessionID string,
	frozenText string,
	frozenMeta sessionprompt.ContextSnapshot,
	syncedMeta sessionprompt.ContextSnapshot,
) error {
	if s == nil || s.db == nil || s.db.WriterDB == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	frozenJSON, err := marshalContextSnapshotJSON(frozenMeta)
	if err != nil {
		return err
	}
	syncedJSON, err := marshalContextSnapshotJSON(syncedMeta)
	if err != nil {
		return err
	}
	res := s.db.WriterDB.WithContext(ctx).Exec(
		`UPDATE sessions SET frozen_prompt_text = ?, frozen_prompt_meta_json = ?, last_synced_context_meta_json = ? WHERE id = ?`,
		frozenText,
		frozenJSON,
		syncedJSON,
		sessionID,
	)
	return res.Error
}

func (s *RunScheduler) saveSessionSyncedContextMeta(
	ctx context.Context,
	sessionID string,
	syncedMeta sessionprompt.ContextSnapshot,
) error {
	if s == nil || s.db == nil || s.db.WriterDB == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	syncedJSON, err := marshalContextSnapshotJSON(syncedMeta)
	if err != nil {
		return err
	}
	res := s.db.WriterDB.WithContext(ctx).Exec(
		`UPDATE sessions SET last_synced_context_meta_json = ? WHERE id = ?`,
		syncedJSON,
		sessionID,
	)
	return res.Error
}

func (s *RunScheduler) clearSessionFrozenPrompt(ctx context.Context, sessionID string) {
	if s == nil || s.db == nil || s.db.WriterDB == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	_ = s.db.WriterDB.WithContext(ctx).Exec(
		`UPDATE sessions SET frozen_prompt_text = '', frozen_prompt_meta_json = '{}', last_synced_context_meta_json = '{}' WHERE id = ?`,
		sessionID,
	).Error
}

func marshalContextSnapshotJSON(snap sessionprompt.ContextSnapshot) (string, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return "", fmt.Errorf("marshal prompt context snapshot: %w", err)
	}
	return string(raw), nil
}

func parseContextSnapshotJSON(raw string) (sessionprompt.ContextSnapshot, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return sessionprompt.ContextSnapshot{}, false
	}
	var snap sessionprompt.ContextSnapshot
	if err := json.Unmarshal([]byte(trimmed), &snap); err != nil || snap.IsZero() {
		return sessionprompt.ContextSnapshot{}, false
	}
	return snap, true
}

func shouldFreezeFreshPrompt(
	sessRow *model.Session,
	harnessID sse.HarnessID,
	harnessRef *string,
	freezeState sessionPromptFreezeState,
	hasValidSyncedMeta bool,
) bool {
	if sessRow == nil {
		return true
	}
	if strings.TrimSpace(freezeState.FrozenPromptText) == "" || !hasValidSyncedMeta {
		return true
	}
	if sessRow.HarnessRefStale != 0 {
		return true
	}
	if harnessID != sse.HarnessNative && (harnessRef == nil || strings.TrimSpace(*harnessRef) == "") {
		return true
	}
	return false
}

// LoadBotBoundProjects returns all non-archived projects explicitly bound to
// botID (via projects.default_bot_id or bot_projects) in deterministic ID order.
func (s *RunScheduler) LoadBotBoundProjects(ctx context.Context, botID string) []sessionprompt.BoundProject {
	if s == nil || s.db == nil || s.db.ReaderDB == nil || strings.TrimSpace(botID) == "" {
		return nil
	}
	rows, err := s.db.ReaderDB.WithContext(ctx).Raw(
		`SELECT DISTINCT p.id, p.name
		   FROM projects p
		   LEFT JOIN bot_projects bp ON bp.project_id = p.id AND bp.bot_id = ?
		  WHERE p.archived_at IS NULL
		    AND (p.default_bot_id = ? OR bp.bot_id IS NOT NULL)
		  ORDER BY p.id ASC`,
		botID,
		botID,
	).Rows()
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var out []sessionprompt.BoundProject
	for rows.Next() {
		var id, name string
		if scanErr := rows.Scan(&id, &name); scanErr != nil {
			continue
		}
		if strings.TrimSpace(id) != "" {
			out = append(out, sessionprompt.BoundProject{
				ID:   strings.TrimSpace(id),
				Name: strings.TrimSpace(name),
			})
		}
	}
	slices.SortFunc(out, func(a, b sessionprompt.BoundProject) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// QueryRecentActiveBotChats returns up to MaxActiveChatDigests non-ephemeral,
// non-archived peer sessions of botID updated in the last 48 hours.
func (s *RunScheduler) QueryRecentActiveBotChats(
	ctx context.Context,
	botID string,
	currentSessionID string,
) []sessionprompt.ActiveChatDigest {
	return s.queryRecentActiveBotChats(ctx, botID, currentSessionID)
}

// queryRecentActiveBotChats queries up to 8 non-ephemeral, non-archived peer
// sessions of the same Bot updated within the last 48 hours (using
// idx_sessions_bot_updated) that carry a non-empty last_message_preview.
func (s *RunScheduler) queryRecentActiveBotChats(
	ctx context.Context,
	botID string,
	currentSessionID string,
) []sessionprompt.ActiveChatDigest {
	if s == nil || s.db == nil || s.db.ReaderDB == nil || strings.TrimSpace(botID) == "" {
		return nil
	}
	refNow := s.clock().UTC()
	cutoffISO := dal.FormatISO(refNow.Add(-activeChatLookbackWindow))

	rows, err := s.db.ReaderDB.WithContext(ctx).Raw(
		`SELECT id, title, last_message_preview, updated_at
		   FROM sessions
		  WHERE bot_id = ?
		    AND ephemeral = 0
		    AND archived_at IS NULL
		    AND id <> ?
		    AND updated_at >= ?
		    AND TRIM(last_message_preview) <> ''
		  ORDER BY updated_at DESC, id DESC
		  LIMIT ?`,
		botID,
		currentSessionID,
		cutoffISO,
		sessionprompt.MaxActiveChatDigests,
	).Rows()
	if err != nil {
		s.logger.WarnContext(ctx, "failed to query 48h active peer sessions",
			"bot_id", botID, "session_id", currentSessionID, "error", err)
		return nil
	}
	defer func() { _ = rows.Close() }()

	out := make([]sessionprompt.ActiveChatDigest, 0, sessionprompt.MaxActiveChatDigests)
	for rows.Next() {
		var id, title, preview, updatedISO string
		if scanErr := rows.Scan(&id, &title, &preview, &updatedISO); scanErr != nil {
			continue
		}
		if strings.TrimSpace(preview) == "" {
			continue
		}
		updatedAt, _ := dal.ParseISO(updatedISO)
		if s.redactor != nil {
			title = s.redactor.RedactText(title)
			preview = s.redactor.RedactText(preview)
		}
		out = append(out, sessionprompt.ActiveChatDigest{
			SessionID:        id,
			CurrentSessionID: currentSessionID,
			Title:            title,
			Preview:          preview,
			UpdatedAt:        updatedAt,
			Now:              refNow,
		})
	}
	return out
}

// resolvePromptAndDelta implements the cross-harness prefix freeze and
// ride-along context delta strategy for one Run:
//   - On first turn or thread rebuild, assembles PersistentText, freezes it into
//     `sessions.frozen_prompt_text`, records `frozen_prompt_meta_json` and
//     `last_synced_context_meta_json`, and places any 48h active peer chat
//     digest into `contextDeltaMD` (never mutating `systemPrompt`).
//   - On subsequent continuation turns, returns the frozen `frozen_prompt_text`
//     verbatim and computes a compact `contextDeltaMD` against
//     `last_synced_context_meta_json`.
func (s *RunScheduler) resolvePromptAndDelta(
	ctx context.Context,
	asm *sessionprompt.Assembler,
	sessRow *model.Session,
	active *activeRunState,
	harnessRef *string,
	promptIn sessionprompt.Input,
) (systemPrompt, firstRunPrompt, contextDeltaMD string, plan *runPromptSyncPlan) {
	if asm == nil || sessRow == nil {
		return "", "", "", nil
	}

	freezeState, fErr := s.loadSessionPromptFreezeState(ctx, sessRow.ID)
	if fErr != nil {
		s.logger.WarnContext(ctx, "failed to load session prompt freeze state; falling back to fresh assembly",
			"session_id", sessRow.ID, "run_id", active.runID, "error", fErr)
	}
	prevSnap, hasValidSynced := parseContextSnapshotJSON(freezeState.LastSyncedContextMetaJSON)
	frozenSnap, hasValidFrozen := parseContextSnapshotJSON(freezeState.FrozenPromptMetaJSON)
	activeChats := s.queryRecentActiveBotChats(ctx, sessRow.BotID, sessRow.ID)
	activeSig := sessionprompt.ActiveChatsSignature(activeChats)
	latestCompactionID := s.latestActiveCompactionNodeID(ctx, sessRow.ID)
	turnAnchorID := resolveSessionAnchorNodeID(sessRow)

	plan = &runPromptSyncPlan{
		sessionID:            sessRow.ID,
		isBtw:                sessRow.SessionKind == "btw",
		promptInput:          promptIn,
		turnCompactionNodeID: latestCompactionID,
		turnAnchorNodeID:     turnAnchorID,
	}

	if shouldFreezeFreshPrompt(sessRow, active.harnessID, harnessRef, freezeState, hasValidSynced) {
		assembled, err := asm.Assemble(ctx, promptIn)
		if err != nil {
			s.logger.WarnContext(ctx, "failed to assemble host system prompt for run",
				"session_id", sessRow.ID, "run_id", active.runID, "error", err)
			return "", "", "", nil
		}
		currSnap := asm.CaptureContextSnapshot(promptIn)
		currSnap.ActiveChatsDigestSig = activeSig
		currSnap.SyncedCompactionNodeID = latestCompactionID
		currSnap.SyncedAnchorNodeID = turnAnchorID

		systemPrompt = assembled.PersistentText
		firstRunPrompt = assembled.FirstRunText
		if digest := sessionprompt.FormatActiveChatsDigest(activeChats); digest != "" {
			contextDeltaMD = digest
		}

		if err := s.saveSessionFrozenPrompt(ctx, sessRow.ID, systemPrompt, currSnap, currSnap); err != nil {
			s.logger.WarnContext(ctx, "failed to persist frozen prompt state",
				"session_id", sessRow.ID, "run_id", active.runID, "error", err)
		}
		plan.initialFreeze = true
		plan.committedSnap = currSnap
		return systemPrompt, firstRunPrompt, contextDeltaMD, plan
	}

	// Continuation turn: preserve frozen SystemPrompt byte-for-byte for 100% KV cache stability.
	systemPrompt = freezeState.FrozenPromptText
	currSnap := asm.CaptureContextSnapshot(promptIn)
	currSnap.SyncedCompactionNodeID = latestCompactionID
	currSnap.SyncedAnchorNodeID = turnAnchorID

	// Detect history compaction or DAG rewind since the last synced delta.
	// When earlier wire-only [Ello ... update] blocks were compacted or rewound
	// away, diff against frozenSnap (the exact prompt baked into SystemPrompt)
	// so mid-session SOUL/RULES/MEMORY updates are re-emitted cleanly on this turn.
	compactionAdvanced := latestCompactionID != "" && latestCompactionID != prevSnap.SyncedCompactionNodeID
	anchorRewound := prevSnap.SyncedAnchorNodeID != "" && !s.isSessionNodeOnActiveBranch(ctx, sessRow.ID, prevSnap.SyncedAnchorNodeID)

	diffBaseline := prevSnap
	if (compactionAdvanced || anchorRewound) && hasValidFrozen {
		diffBaseline = frozenSnap
		diffBaseline.ActiveChatsDigestSig = ""
	}

	delta, changed := sessionprompt.BuildContextDelta(diffBaseline, currSnap, activeChats)
	currSnap.ActiveChatsDigestSig = activeSig
	if changed {
		contextDeltaMD = delta
		snapCopy := currSnap
		plan.pendingSyncedSnap = &snapCopy
	} else if compactionAdvanced || anchorRewound {
		// History reconciled cleanly against frozenSnap with zero delta; advance
		// compaction/anchor cursors so subsequent turns stay fast-path clean.
		snapCopy := currSnap
		plan.pendingSyncedSnap = &snapCopy
	}
	plan.committedSnap = prevSnap
	return systemPrompt, "", contextDeltaMD, plan
}

func (s *RunScheduler) makePromptRebuildRefresher(plan *runPromptSyncPlan) func(ctx context.Context) (string, string, error) {
	if s == nil || plan == nil {
		return nil
	}
	return func(ctx context.Context) (string, string, error) {
		asm := s.getPromptAssembler()
		if asm == nil {
			return "", "", nil
		}
		refreshIn := plan.promptInput
		refreshIn.FirstRun = false
		assembled, err := asm.Assemble(ctx, refreshIn)
		if err != nil {
			return "", "", err
		}
		freshSnap := asm.CaptureContextSnapshot(refreshIn)
		freshSnap.SyncedCompactionNodeID = s.latestActiveCompactionNodeID(ctx, plan.sessionID)
		freshSnap.SyncedAnchorNodeID = plan.turnAnchorNodeID
		activeChats := s.queryRecentActiveBotChats(ctx, refreshIn.BotID, plan.sessionID)
		activeChatsDelta := sessionprompt.FormatActiveChatsDigest(activeChats)
		// Only advance ActiveChatsDigestSig when returning the digest to ride
		// along with the recreated thread's first turn; otherwise keep it empty
		// so the next turn still delivers active peer chats if any appear.
		if activeChatsDelta != "" {
			freshSnap.ActiveChatsDigestSig = sessionprompt.ActiveChatsSignature(activeChats)
		}

		plan.mu.Lock()
		plan.rebuilt = true
		plan.committedSnap = freshSnap
		plan.pendingSyncedSnap = nil
		plan.mu.Unlock()

		if sErr := s.saveSessionFrozenPrompt(context.WithoutCancel(ctx), plan.sessionID, assembled.PersistentText, freshSnap, freshSnap); sErr != nil {
			s.logger.WarnContext(ctx, "failed to update frozen prompt on thread recreation",
				"session_id", plan.sessionID, "error", sErr)
		}
		return assembled.PersistentText, activeChatsDelta, nil
	}
}

func (s *RunScheduler) commitAcceptedPromptDelta(ctx context.Context, plan *runPromptSyncPlan) {
	if s == nil || plan == nil {
		return
	}
	plan.mu.Lock()
	if plan.rebuilt || plan.pendingSyncedSnap == nil {
		plan.mu.Unlock()
		return
	}
	nextSnap := *plan.pendingSyncedSnap
	plan.committedSnap = nextSnap
	plan.pendingSyncedSnap = nil
	plan.mu.Unlock()

	if err := s.saveSessionSyncedContextMeta(context.WithoutCancel(ctx), plan.sessionID, nextSnap); err != nil {
		s.logger.WarnContext(ctx, "failed to advance synced context metadata after run start",
			"session_id", plan.sessionID, "error", err)
	}
}

func (s *RunScheduler) rollbackFailedInitialFreeze(ctx context.Context, plan *runPromptSyncPlan) {
	if s == nil || plan == nil {
		return
	}
	plan.mu.Lock()
	shouldClear := plan.initialFreeze && !plan.rebuilt
	plan.mu.Unlock()
	if shouldClear {
		s.clearSessionFrozenPrompt(context.WithoutCancel(ctx), plan.sessionID)
	}
}

func (s *RunScheduler) refreshPostRunSelfMemoryBaseline(
	ctx context.Context,
	active *activeRunState,
	plan *runPromptSyncPlan,
	outcome RunOutcome,
) {
	if s == nil || active == nil || plan == nil || plan.isBtw || outcome.Status != RunStatusCompleted {
		return
	}
	active.mu.Lock()
	wroteBot := active.selfWroteBotMemory && !active.externalTouchedBotMemory
	var refreshProjects map[string]struct{}
	for pid := range active.selfWroteProjects {
		if _, ext := active.externalTouchedProjects[pid]; !ext {
			if refreshProjects == nil {
				refreshProjects = make(map[string]struct{})
			}
			refreshProjects[pid] = struct{}{}
		}
	}
	active.mu.Unlock()

	refreshBot := wroteBot && s.wasSoloBotRun(active)
	if !refreshBot && len(refreshProjects) == 0 {
		return
	}
	asm := s.getPromptAssembler()
	if asm == nil {
		return
	}
	postSnap := asm.CaptureContextSnapshot(plan.promptInput)

	plan.mu.Lock()
	updated, changed := sessionprompt.RefreshMemoryBaselineScoped(plan.committedSnap, postSnap, refreshBot, refreshProjects)
	if changed {
		if plan.turnAnchorNodeID != "" {
			updated.SyncedAnchorNodeID = plan.turnAnchorNodeID
		}
		// Keep pre-run SyncedCompactionNodeID intact so any auto-compaction
		// written during this Native run still triggers compactionAdvanced on
		// the next turn and re-emits compacted mid-session SOUL/RULES/MEMORY deltas.
		plan.committedSnap = updated
	}
	plan.mu.Unlock()

	if changed {
		if err := s.saveSessionSyncedContextMeta(context.WithoutCancel(ctx), plan.sessionID, updated); err != nil {
			s.logger.WarnContext(ctx, "failed to refresh post-run self-written memory baseline",
				"session_id", plan.sessionID, "run_id", active.runID, "error", err)
		}
	}
}
