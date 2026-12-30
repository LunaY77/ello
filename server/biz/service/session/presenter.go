package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// promotedFromBtwAnchorJSON is stored in sessions.fork_anchor_json when a btw
// side-chat is promoted to a standalone project session so parent side_chats
// hydration distinguishes promoted btw chats from ordinary branch forks.
const promotedFromBtwAnchorJSON = `{"promoted_from":"btw"}`

// BuildCLIResumeCommand builds a shell-safe read-only CLI resume command for
// the current host OS when harness_ref is valid, not stale, and cannot trigger
// CLI option injection.
func BuildCLIResumeCommand(harnessID string, harnessRef *string, harnessRefStale bool) *string {
	return BuildCLIResumeCommandForOS(runtime.GOOS, harnessID, harnessRef, harnessRefStale)
}

// BuildCLIResumeCommandForOS builds a platform-adapted CLI resume command.
//
// Security invariants:
//   - Rejects blank, stale, flag-like (`-` prefix), or CR/LF/NUL-containing refs.
//   - On POSIX shells, wraps non-trivial values in single quotes (`'\”`).
//   - On Windows, fails closed (returns nil) whenever harnessRef contains any
//     character outside the cmd.exe + PowerShell mutually-safe allowlist
//     (`[a-zA-Z0-9_\-./:@ ]`), blocking `"`, `%`, `\`, backtick, `$`, `&`, `|`,
//     `;`, `<`, `>`, `^`, `!`, `(`, `)`, `\t`, and control characters from quote
//     escape or command injection. Benign spaces are wrapped in double quotes.
func BuildCLIResumeCommandForOS(goos, harnessID string, harnessRef *string, harnessRefStale bool) *string {
	if harnessRef == nil || harnessRefStale {
		return nil
	}
	ref := strings.TrimSpace(*harnessRef)
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\r\n\x00") {
		return nil
	}
	quoted, ok := quoteCLIArgForOS(goos, ref)
	if !ok {
		return nil
	}
	var cmd string
	switch sse.HarnessID(harnessID) {
	case sse.HarnessClaude:
		cmd = "claude --resume=" + quoted
	case sse.HarnessCodex:
		cmd = "codex resume -- " + quoted
	case sse.HarnessAgy:
		cmd = "agy --conversation=" + quoted
	default:
		return nil
	}
	return &cmd
}

func isShellSafeChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '_' || c == '-' || c == '.' || c == '/' || c == ':' || c == '@'
}

func quoteCLIArgForOS(goos, s string) (string, bool) {
	if s == "" {
		return "", false
	}
	safe := true
	for i := 0; i < len(s); i++ {
		if !isShellSafeChar(s[i]) {
			safe = false
			break
		}
	}
	if safe {
		return s, true
	}
	if goos == "windows" {
		// Fail closed on any character that cannot be quoted safely and identically
		// across both cmd.exe and PowerShell (`"`, `%`, `\`, backtick, `$`, `&`, `|`,
		// `;`, `<`, `>`, `^`, `!`, `(`, `)`, `\t`, and control/non-ASCII bytes).
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !isShellSafeChar(c) && c != ' ' {
				return "", false
			}
		}
		return `"` + s + `"`, true
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", true
}

// Cursor is the decoded keyset pagination tuple (pinned, updated_at, id).
type Cursor struct {
	Pinned    int64
	UpdatedAt string
	ID        string
}

// EncodeSessionCursor encodes (pinned, updatedAt, sessionID) as URL-safe Base64.
func EncodeSessionCursor(pinned int64, updatedAt, sessionID string) string {
	raw := fmt.Sprintf("%d|%s|%s", pinned, updatedAt, sessionID)
	return base64.URLEncoding.EncodeToString([]byte(raw))
}

// DecodeSessionCursor strictly decodes a session list cursor or returns errno.InvalidRequest.
// When cursor is blank, it returns (Cursor{}, false, nil).
func DecodeSessionCursor(cursor string) (Cursor, bool, error) {
	if strings.TrimSpace(cursor) == "" {
		return Cursor{}, false, nil
	}
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return Cursor{}, false, errno.InvalidRequest.WithMessage("Invalid session pagination cursor.")
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
		return Cursor{}, false, errno.InvalidRequest.WithMessage("Invalid session pagination cursor.")
	}
	pinned, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || (pinned != 0 && pinned != 1) {
		return Cursor{}, false, errno.InvalidRequest.WithMessage("Invalid session pagination cursor.")
	}
	return Cursor{
		Pinned:    pinned,
		UpdatedAt: parts[1],
		ID:        parts[2],
	}, true, nil
}

// EncodeSeqCursor encodes a non-negative record seq integer as URL-safe Base64.
func EncodeSeqCursor(seq int64) string {
	return base64.URLEncoding.EncodeToString([]byte(strconv.FormatInt(seq, 10)))
}

// DecodeSeqCursor strictly decodes a record seq cursor or returns errno.InvalidRequest.
// When cursor is blank, it returns (0, false, nil).
func DecodeSeqCursor(cursor string) (int64, bool, error) {
	if strings.TrimSpace(cursor) == "" {
		return 0, false, nil
	}
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, false, errno.InvalidRequest.WithMessage("Invalid record pagination cursor.")
	}
	val, err := strconv.ParseInt(string(decoded), 10, 64)
	if err != nil || val < 0 {
		return 0, false, errno.InvalidRequest.WithMessage("Invalid record pagination cursor.")
	}
	return val, true, nil
}

// --- Batch session hydration (zero N+1) ---

type hydrateContext struct {
	bots               map[string]*model.Bot
	worktrees          map[string]*model.Worktree
	automations        map[string]string
	activeRuns         map[string]*model.Run
	queueCounts        map[string]int64
	mailUnreadCounts   map[string]int64
	pendingInboxCounts map[string]int32
	pendingAskCounts   map[string]int32
	workItemCounts     map[string]int32
	activeRewinds      map[string]*model.SessionRewind
	sideChats          map[string][]SideChatSummary
	globalPermMode     string
	activityForRun     func(runID string) *string
	activityForSess    func(sessionID string) *string
}

// HydrateSessions batch-loads bots, worktrees, automations, active runs, queued
// counts, and side-chats with zero N+1 queries.
func HydrateSessions(ctx context.Context, db *dal.DBPair, rows []*model.Session) ([]Response, error) {
	return hydrateSessionsWithJournal(ctx, db, nil, nil, nil, nil, rows)
}

func hydrateSessionsWithJournal(
	ctx context.Context,
	db *dal.DBPair,
	jCoord *sessionjournal.Coordinator,
	logger *slog.Logger,
	activityForRun func(runID string) *string,
	activityForSess func(sessionID string) *string,
	rows []*model.Session,
) ([]Response, error) {
	if len(rows) == 0 {
		return []Response{}, nil
	}
	if jCoord != nil && jCoord.Store() != nil {
		backfillMissingPreviewsBatch(ctx, db, jCoord, logger, rows)
	}
	hctx, err := loadHydrateContext(ctx, db, jCoord, rows)
	if err != nil {
		return nil, err
	}
	hctx.activityForRun = activityForRun
	hctx.activityForSess = activityForSess
	out := make([]Response, 0, len(rows))
	for _, row := range rows {
		out = append(out, assembleSessionResponse(row, hctx))
	}
	return out, nil
}

// backfillMissingPreviewsBatch lazily populates sessions.last_message_preview
// for pre-existing rows where last_message_preview == "" and latest_seq > 0.
// It runs at most ONE ranked SQL query over session_nodes for the whole page,
// reads only the candidate dialogue nodes via O(k) ReadAt, and persists all
// discovered previews in ONE WriteTx without bumping session revision or
// updated_at so list order and optimistic locks remain untouched.
func backfillMissingPreviewsBatch(
	ctx context.Context,
	db *dal.DBPair,
	jCoord *sessionjournal.Coordinator,
	logger *slog.Logger,
	rows []*model.Session,
) {
	needRows := make(map[string]*model.Session)
	needIDs := make([]string, 0)
	for _, row := range rows {
		if row != nil && row.LastMessagePreview == "" && row.LatestSeq > 0 {
			if jCoord.HasNoPreviewAtSeq(row.ID, row.LatestSeq) {
				continue
			}
			if _, seen := needRows[row.ID]; !seen {
				needRows[row.ID] = row
				needIDs = append(needIDs, row.ID)
			}
		}
	}
	if len(needIDs) == 0 {
		return
	}

	var candidates []*model.SessionNode
	err := db.ReaderDB.WithContext(ctx).Raw(
		`WITH ranked AS (
			SELECT node_id, session_id, parent_node_id, seq, kind, role, byte_offset, byte_length, is_on_active_branch, created_at,
				ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY seq DESC) AS rn_all,
				ROW_NUMBER() OVER (PARTITION BY session_id, role ORDER BY seq DESC) AS rn_role
			FROM session_nodes
			WHERE session_id IN ? AND is_on_active_branch = 1 AND kind = 'item' AND role IN ('user', 'assistant')
		)
		SELECT node_id, session_id, parent_node_id, seq, kind, role, byte_offset, byte_length, is_on_active_branch, created_at
		FROM ranked
		WHERE rn_all <= 32 OR (role = 'user' AND rn_role = 1)
		ORDER BY session_id, seq DESC`,
		needIDs,
	).Scan(&candidates).Error
	if err != nil {
		if logger != nil {
			logger.WarnContext(ctx, "session: failed to query candidate nodes for lazy preview backfill", "error", err)
		}
		return
	}

	bySession := make(map[string][]*model.SessionNode, len(needIDs))
	for _, n := range candidates {
		bySession[n.SessionID] = append(bySession[n.SessionID], n)
	}

	redactor := jCoord.Redactor()
	updates := make(map[string]string, len(bySession))
	readFailed := make(map[string]bool)
	for sid, sessNodes := range bySession {
		recs, rErr := jCoord.Store().ReadNodes(ctx, sid, sessNodes)
		if rErr != nil {
			readFailed[sid] = true
			if logger != nil {
				logger.WarnContext(ctx, "session: failed to read journal nodes for lazy preview backfill", "session_id", sid, "error", rErr)
			}
			continue
		}
		// sessNodes is already ordered seq DESC; take the first visible user/assistant message.
		for i, n := range sessNodes {
			if i >= len(recs) || recs[i] == nil || n.Role == nil {
				continue
			}
			if text, ok := sessionjournal.ExtractVisibleDialogueText(*n.Role, recs[i].Data); ok {
				if preview := sessionjournal.FormatMessagePreview(text, redactor); preview != "" {
					updates[sid] = preview
					needRows[sid].LastMessagePreview = preview
					break
				}
			}
		}
	}
	for _, sid := range needIDs {
		if _, found := updates[sid]; found || readFailed[sid] {
			continue
		}
		if row := needRows[sid]; row != nil {
			jCoord.MarkNoPreviewAtSeq(sid, row.LatestSeq)
		}
	}
	if len(updates) == 0 {
		return
	}

	if wErr := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		for sid, preview := range updates {
			if _, uErr := tx.Session.WithContext(ctx).
				Where(tx.Session.ID.Eq(sid), tx.Session.LastMessagePreview.Eq("")).
				Update(tx.Session.LastMessagePreview, preview); uErr != nil {
				return nil, uErr
			}
		}
		return nil, nil
	}); wErr != nil && logger != nil {
		logger.WarnContext(ctx, "session: failed to persist lazy last_message_preview backfill", "count", len(updates), "error", wErr)
	}
}

func loadHydrateContext(
	ctx context.Context,
	db *dal.DBPair,
	jCoord *sessionjournal.Coordinator,
	rows []*model.Session,
) (*hydrateContext, error) {
	sessionIDs := make([]string, 0, len(rows))
	botIDSet := make(map[string]struct{}, len(rows)*2)
	wtIDSet := make(map[string]struct{}, len(rows))
	autoIDSet := make(map[string]struct{})
	for _, r := range rows {
		sessionIDs = append(sessionIDs, r.ID)
		botIDSet[r.BotID] = struct{}{}
		if r.OriginBotID != nil && *r.OriginBotID != "" {
			botIDSet[*r.OriginBotID] = struct{}{}
		}
		if r.WorktreeID != nil && *r.WorktreeID != "" {
			wtIDSet[*r.WorktreeID] = struct{}{}
		}
		if r.OriginAutomationID != nil && *r.OriginAutomationID != "" {
			autoIDSet[*r.OriginAutomationID] = struct{}{}
		}
	}

	hctx := &hydrateContext{
		bots:               make(map[string]*model.Bot, len(botIDSet)),
		worktrees:          make(map[string]*model.Worktree, len(wtIDSet)),
		automations:        make(map[string]string, len(autoIDSet)),
		activeRuns:         make(map[string]*model.Run),
		queueCounts:        make(map[string]int64),
		mailUnreadCounts:   make(map[string]int64),
		pendingInboxCounts: make(map[string]int32),
		pendingAskCounts:   make(map[string]int32),
		workItemCounts:     make(map[string]int32),
		activeRewinds:      make(map[string]*model.SessionRewind),
		sideChats:          make(map[string][]SideChatSummary),
		globalPermMode:     scheduler.ReadGlobalDefaultPermissionMode(ctx, db),
	}

	if err := loadBotsWorktreesAndAutomations(ctx, db, botIDSet, wtIDSet, autoIDSet, hctx); err != nil {
		return nil, err
	}
	if err := loadRunsQueuesAndSideChats(ctx, db, jCoord, sessionIDs, hctx); err != nil {
		return nil, err
	}
	return hctx, nil
}

func loadBotsWorktreesAndAutomations(
	ctx context.Context,
	db *dal.DBPair,
	botIDSet, wtIDSet, autoIDSet map[string]struct{},
	hctx *hydrateContext,
) error {
	botIDs := mapKeys(botIDSet)
	if len(botIDs) > 0 {
		bots, err := db.ReaderQuery.Bot.WithContext(ctx).Where(db.ReaderQuery.Bot.ID.In(botIDs...)).Find()
		if err != nil {
			return fmt.Errorf("batch load bots for sessions: %w", err)
		}
		for _, b := range bots {
			hctx.bots[b.ID] = b
		}
	}
	wtIDs := mapKeys(wtIDSet)
	if len(wtIDs) > 0 {
		wts, err := db.ReaderQuery.Worktree.WithContext(ctx).Where(db.ReaderQuery.Worktree.ID.In(wtIDs...)).Find()
		if err != nil {
			return fmt.Errorf("batch load worktrees for sessions: %w", err)
		}
		for _, w := range wts {
			hctx.worktrees[w.ID] = w
		}
	}
	autoIDs := mapKeys(autoIDSet)
	if len(autoIDs) > 0 {
		autos, err := db.ReaderQuery.Automation.WithContext(ctx).
			Select(db.ReaderQuery.Automation.ID, db.ReaderQuery.Automation.Name).
			Where(db.ReaderQuery.Automation.ID.In(autoIDs...)).
			Find()
		if err != nil {
			return fmt.Errorf("batch load automations for sessions: %w", err)
		}
		for _, auto := range autos {
			hctx.automations[auto.ID] = auto.Name
		}
	}
	return nil
}

func loadRunsQueuesAndSideChats(
	ctx context.Context,
	db *dal.DBPair,
	jCoord *sessionjournal.Coordinator,
	sessionIDs []string,
	hctx *hydrateContext,
) error {
	s := db.ReaderQuery.Session
	sideRows, err := s.WithContext(ctx).
		Where(s.ForkedFromSessionID.In(sessionIDs...)).
		Where(
			s.WithContext(ctx).
				Where(s.SessionKind.Eq(string(KindBtw))).
				Or(s.ForkAnchorJSON.Eq(promotedFromBtwAnchorJSON)),
		).
		Order(s.UpdatedAt.Desc(), s.ID.Desc()).
		Find()
	if err != nil {
		return fmt.Errorf("batch load btw side chats: %w", err)
	}

	runQueryIDs := make([]string, 0, len(sessionIDs)+len(sideRows))
	runQueryIDs = append(runQueryIDs, sessionIDs...)
	for _, side := range sideRows {
		runQueryIDs = append(runQueryIDs, side.ID)
	}

	r := db.ReaderQuery.Run
	runs, err := r.WithContext(ctx).
		Where(
			r.SessionID.In(runQueryIDs...),
			r.Status.In(
				string(scheduler.RunStatusQueued),
				string(scheduler.RunStatusRunning),
				string(scheduler.RunStatusWaitingForUser),
				string(scheduler.RunStatusWaitingForPeer),
			),
		).
		Find()
	if err != nil {
		return fmt.Errorf("batch load active runs: %w", err)
	}
	for _, run := range runs {
		hctx.activeRuns[run.SessionID] = run
	}

	rq := db.ReaderQuery.RunQueueItem
	qRows, err := rq.WithContext(ctx).
		Where(
			rq.SessionID.In(sessionIDs...),
			rq.Status.In(string(scheduler.QueueStatusQueued), string(scheduler.QueueStatusSteering)),
		).
		Find()
	if err != nil {
		return fmt.Errorf("batch load pending queue items: %w", err)
	}
	for _, qi := range qRows {
		hctx.queueCounts[qi.SessionID]++
	}

	var mailUnreadRows []struct {
		ToSessionID string
		Cnt         int64
	}
	if err := db.ReaderDB.WithContext(ctx).
		Table("bot_messages").
		Select("to_session_id, COUNT(*) AS cnt").
		Where("to_session_id IN ? AND status IN ? AND kind != ?", sessionIDs, []string{"pending", "delivered"}, "status").
		Group("to_session_id").
		Scan(&mailUnreadRows).Error; err != nil {
		return fmt.Errorf("batch load bot mail unread counts: %w", err)
	}
	for _, mr := range mailUnreadRows {
		hctx.mailUnreadCounts[mr.ToSessionID] = mr.Cnt
	}

	var pendingInboxRows []struct {
		SessionID string
		Kind      string
		Cnt       int32
	}
	if err := db.ReaderDB.WithContext(ctx).
		Table("inbox_items").
		Select("session_id, kind, COUNT(*) AS cnt").
		Where("session_id IN ? AND state = ?", sessionIDs, "pending").
		Group("session_id, kind").
		Scan(&pendingInboxRows).Error; err != nil {
		return fmt.Errorf("batch load pending inbox counts for sessions: %w", err)
	}
	for _, ir := range pendingInboxRows {
		hctx.pendingInboxCounts[ir.SessionID] += ir.Cnt
		if ir.Kind == "choice" {
			hctx.pendingAskCounts[ir.SessionID] += ir.Cnt
		}
	}

	var workItemCountRows []struct {
		SID string
		Cnt int32
	}
	if err := db.ReaderDB.WithContext(ctx).Raw(
		`SELECT sid, COUNT(DISTINCT wid) AS cnt FROM (
			SELECT session_id AS sid, id AS wid FROM work_items WHERE session_id IN ?
			UNION
			SELECT target_ref AS sid, item_id AS wid FROM work_item_links WHERE link_kind = 'session' AND target_ref IN ?
		) GROUP BY sid`,
		sessionIDs,
		sessionIDs,
	).Scan(&workItemCountRows).Error; err != nil {
		return fmt.Errorf("batch load work item counts for sessions: %w", err)
	}
	for _, wr := range workItemCountRows {
		hctx.workItemCounts[wr.SID] = wr.Cnt
	}

	var activeRewindRows []*model.SessionRewind
	if err := db.ReaderDB.WithContext(ctx).Raw(
		`WITH ranked AS (
			SELECT rewind_id, session_id, prev_head_node_id, new_head_node_id, discarded_count, created_at, restored_at,
				ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY created_at DESC, rowid DESC) AS rn
			FROM session_rewinds
			WHERE session_id IN ?
		)
		SELECT rewind_id, session_id, prev_head_node_id, new_head_node_id, discarded_count, created_at, restored_at
		FROM ranked
		WHERE rn = 1 AND restored_at IS NULL`,
		sessionIDs,
	).Scan(&activeRewindRows).Error; err != nil {
		return fmt.Errorf("batch load active session rewinds: %w", err)
	}
	for _, rw := range activeRewindRows {
		hctx.activeRewinds[rw.SessionID] = rw
	}

	var anchorMetaBySide map[string]sessionjournal.ForkAnchorMeta
	if len(sideRows) > 0 {
		if jCoord != nil {
			anchorMetaBySide = jCoord.BatchResolveForkAnchorMeta(ctx, sideRows)
		} else {
			anchorMetaBySide = sessionjournal.BatchResolveForkAnchorSeqOnly(ctx, db, sideRows)
		}
	}

	for _, side := range sideRows {
		if side.ForkedFromSessionID == nil {
			continue
		}
		parentID := *side.ForkedFromSessionID
		meta := anchorMetaBySide[side.ID]
		hctx.sideChats[parentID] = append(hctx.sideChats[parentID], SideChatSummary{
			ID:             side.ID,
			Title:          side.Title,
			ForkedAtNodeID: sse.CloneStringPtr(side.ForkedAtNodeID),
			ForkAnchorSeq:  meta.AnchorSeq,
			OriginSnippet:  sse.CloneStringPtr(meta.OriginSnippet),
			UpdatedAt:      side.UpdatedAt,
			Status:         sideChatStatusForRow(side),
			HasActiveRun:   hctx.activeRuns[side.ID] != nil,
		})
	}
	return nil
}

func sideChatStatusForRow(side *model.Session) string {
	if side == nil {
		return "active"
	}
	if side.SessionKind != string(KindBtw) {
		return "promoted"
	}
	if side.ArchivedAt != nil {
		return "merged"
	}
	return "active"
}

func assembleSessionResponse(row *model.Session, hctx *hydrateContext) Response {
	bot := hctx.bots[row.BotID]
	var wt *model.Worktree
	if row.WorktreeID != nil {
		wt = hctx.worktrees[*row.WorktreeID]
	}
	harnessRefStale := row.HarnessRefStale != 0
	harnessRefValid := row.HarnessRef != nil && *row.HarnessRef != "" && !harnessRefStale
	cliCmd := BuildCLIResumeCommand(row.HarnessID, row.HarnessRef, harnessRefStale)

	botName := row.BotID
	if bot != nil {
		botName = bot.Name
	}
	var branch *string
	var worktreePath *string
	if wt != nil {
		if wt.Branch != "" {
			b := wt.Branch
			branch = &b
		}
		if p := strings.TrimSpace(wt.Path); p != "" {
			worktreePath = &p
		}
	}

	var activeSummary *ActiveRunSummary
	if activeRun := hctx.activeRuns[row.ID]; activeRun != nil {
		var curAct *string
		if hctx.activityForRun != nil {
			curAct = hctx.activityForRun(activeRun.ID)
		}
		if curAct == nil && hctx.activityForSess != nil {
			curAct = hctx.activityForSess(row.ID)
		}
		activeSummary = &ActiveRunSummary{
			ID:              activeRun.ID,
			Status:          scheduler.RunStatus(activeRun.Status),
			StartedAt:       sse.CloneStringPtr(activeRun.StartedAt),
			CurrentActivity: curAct,
		}
	}
	sides := hctx.sideChats[row.ID]
	if sides == nil {
		sides = []SideChatSummary{}
	}

	var originBotName *string
	if row.OriginBotID != nil && *row.OriginBotID != "" {
		if ob := hctx.bots[*row.OriginBotID]; ob != nil && ob.Name != "" {
			n := ob.Name
			originBotName = &n
		}
	}
	var originAutomationName *string
	if row.OriginAutomationID != nil && *row.OriginAutomationID != "" {
		if autoName, ok := hctx.automations[*row.OriginAutomationID]; ok && autoName != "" {
			n := autoName
			originAutomationName = &n
		}
	}

	var activeRewind *ActiveRewindSummary
	if rw := hctx.activeRewinds[row.ID]; rw != nil && equalOptionalString(row.ActiveHeadNodeID, rw.NewHeadNodeID) {
		activeRewind = &ActiveRewindSummary{
			RewindID:       rw.RewindID,
			DiscardedCount: rw.DiscardedCount,
			CreatedAt:      rw.CreatedAt,
		}
	}

	unread := max(int64(0), row.LatestSeq-row.LastReadSeq)
	return Response{
		ID:                  row.ID,
		SessionKind:         Kind(row.SessionKind),
		BotID:               row.BotID,
		BotName:             botName,
		ProjectID:           sse.CloneStringPtr(row.ProjectID),
		WorktreeID:          sse.CloneStringPtr(row.WorktreeID),
		Branch:              branch,
		HarnessID:           row.HarnessID,
		HarnessRefValid:     harnessRefValid,
		CLIResumeCommand:    cliCmd,
		ParentSessionID:     sse.CloneStringPtr(row.ParentSessionID),
		ParentCallID:        sse.CloneStringPtr(row.ParentCallID),
		ForkedFromSessionID: sse.CloneStringPtr(row.ForkedFromSessionID),
		ForkedAtNodeID:      sse.CloneStringPtr(row.ForkedAtNodeID),
		Ephemeral:           row.Ephemeral != 0,
		Title:               row.Title,
		Pinned:              row.Pinned != 0,
		Muted:               row.Muted != 0,
		ArchivedAt:          sse.CloneStringPtr(row.ArchivedAt),
		LatestSeq:           row.LatestSeq,
		LastReadSeq:         row.LastReadSeq,
		UnreadCount:         unread,
		MailUnreadCount:     hctx.mailUnreadCounts[row.ID],
		ActiveRun:           activeSummary,
		QueuedCount:         hctx.queueCounts[row.ID],
		SideChats:           sides,
		EffectiveConfig:     scheduler.ResolveEffectiveConfig(row, bot, hctx.globalPermMode),
		Overrides:           buildOverrides(row),
		Context: ContextStats{
			Tokens:     row.ContextTokens,
			PrevTokens: row.ContextPrevTokens,
			Window:     row.ContextWindow,
			Breakdown:  parseContextBreakdown(row.ContextBreakdownJSON),
		},
		LastSuggestion:       sse.CloneStringPtr(row.LastSuggestion),
		Revision:             row.Revision,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		LastMessagePreview:   row.LastMessagePreview,
		OriginBotID:          sse.CloneStringPtr(row.OriginBotID),
		OriginBotName:        originBotName,
		OriginAutomationID:   sse.CloneStringPtr(row.OriginAutomationID),
		OriginAutomationName: originAutomationName,
		WorktreePath:         worktreePath,
		PendingInboxCount:    hctx.pendingInboxCounts[row.ID],
		PendingAskCount:      hctx.pendingAskCounts[row.ID],
		WorkItemCount:        hctx.workItemCounts[row.ID],
		ActiveRewind:         activeRewind,
	}
}

func equalOptionalString(a, b *string) bool {
	sa := ""
	if a != nil {
		sa = strings.TrimSpace(*a)
	}
	sb := ""
	if b != nil {
		sb = strings.TrimSpace(*b)
	}
	return sa == sb
}

func buildOverrides(row *model.Session) Overrides {
	var fastPtr *bool
	if row.FastOverride != nil {
		v := *row.FastOverride != 0
		fastPtr = &v
	}
	return Overrides{
		Model:          sse.CloneStringPtr(row.ModelOverride),
		Effort:         sse.CloneStringPtr(row.EffortOverride),
		Fast:           fastPtr,
		PermissionMode: sse.CloneStringPtr(row.PermissionModeOverride),
	}
}

func parseContextBreakdown(raw *string) *sse.ContextBreakdown {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var out sse.ContextBreakdown
	if err := json.Unmarshal([]byte(*raw), &out); err != nil {
		return nil
	}
	return &out
}

// BuildRecordItems projects SQLite session_nodes rows and ReadAt journal
// records into API RecordItemResponse slices with has_file_changes_after.
func BuildRecordItems(
	sessionID string,
	nodes []*model.SessionNode,
	records []*daljournal.Record,
	maxChangedSeq *int64,
) []RecordItemResponse {
	items := make([]RecordItemResponse, 0, len(nodes))
	for i, row := range nodes {
		var data json.RawMessage
		if i < len(records) && records[i] != nil {
			data = records[i].Data
		} else {
			data = json.RawMessage(`{}`)
		}
		active := row.IsOnActiveBranch != 0
		hasAfter := active && maxChangedSeq != nil && *maxChangedSeq >= row.Seq
		items = append(items, RecordItemResponse{
			NodeID:              row.NodeID,
			ParentNodeID:        sse.CloneStringPtr(row.ParentNodeID),
			Seq:                 row.Seq,
			Kind:                row.Kind,
			Role:                sse.CloneStringPtr(row.Role),
			URI:                 sessionjournal.FormatSessionURI(sessionID, row.NodeID),
			ReplyToNodeID:       sse.CloneStringPtr(row.ReplyToNodeID),
			RunID:               sse.CloneStringPtr(row.RunID),
			InputID:             sse.CloneStringPtr(row.InputID),
			SourceKind:          sse.CloneStringPtr(row.SourceKind),
			SourceConnectorID:   sse.CloneStringPtr(row.SourceConnectorID),
			GitCheckpointRef:    sse.CloneStringPtr(row.GitCheckpointRef),
			HasFileChanges:      row.HasFileChanges != 0,
			HasFileChangesAfter: hasAfter,
			HasImages:           row.HasImages != 0,
			TokenEstimate:       row.TokenEstimate,
			IsOnActiveBranch:    active,
			CreatedAt:           row.CreatedAt,
			Data:                data,
		})
	}
	return items
}

func mapKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}

// --- Rich Composer segment & structured part compilation ---

// CompiledMessagePayload holds the normalized text, structured parts, and
// ordered mention/command/skill indexes derived from Composer segments[].
type CompiledMessagePayload struct {
	RenderedText       string
	FullText           string
	Parts              []json.RawMessage
	SerializedSegments []json.RawMessage
	MentionedBots      []ResolvedBotMention
	FileMentions       []ResolvedFileMention
	ChatMentions       []ResolvedChatMention
	Commands           []string
	Skills             []string
	CodeCommentIDs     []string
	HasImages          bool
}

type segmentAcc struct {
	pieces        []string
	serialized    []json.RawMessage
	mentionedBots []ResolvedBotMention
	fileMentions  []ResolvedFileMention
	chatMentions  []ResolvedChatMention
	commands      []string
	skills        []string
	imageRefs     []int
}

type textSegmentWire struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type botSegmentWire struct {
	Type  string `json:"type"`
	BotID string `json:"bot_id"`
	Name  string `json:"name"`
}

type fileSegmentWire struct {
	Type      string  `json:"type"`
	Path      string  `json:"path"`
	ProjectID *string `json:"project_id"`
	URI       *string `json:"uri"`
	StartLine *int    `json:"start_line"`
	EndLine   *int    `json:"end_line"`
}

type chatSegmentWire struct {
	Type      string  `json:"type"`
	SessionID string  `json:"session_id"`
	NodeID    *string `json:"node_id"`
	URI       string  `json:"uri"`
	Title     *string `json:"title"`
}

type cmdSegmentWire struct {
	Type string `json:"type"`
	Name string `json:"name"`
	Args string `json:"args"`
}

type skillSegmentWire struct {
	Type   string  `json:"type"`
	Name   string  `json:"name"`
	Source *string `json:"source"`
}

type imageRefSegmentWire struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	AttachmentID string `json:"attachment_id"`
}

type inputTextPartWire struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codeCommentBatchPartWire struct {
	Type         string   `json:"type"`
	CommentIDs   []string `json:"comment_ids"`
	ExpandedText string   `json:"expanded_text,omitempty"`
}

type structuredPartHeader struct {
	Type         json.RawMessage `json:"type"`
	Text         json.RawMessage `json:"text"`
	ExpandedText json.RawMessage `json:"expanded_text"`
}

// CompileMessagePayload compiles order-preserving segments[] and structured
// parts[] into a normalized RunInput payload.
func CompileMessagePayload(
	ctx context.Context,
	db *dal.DBPair,
	sessRow *model.Session,
	segments []MessageSegment,
	parts []json.RawMessage,
) (*CompiledMessagePayload, error) {
	if len(segments) == 0 && len(parts) == 0 {
		return nil, errno.ValidationError.WithMessage("Message requires non-empty 'segments' or 'parts'.")
	}
	acc := &segmentAcc{
		pieces:        make([]string, 0, len(segments)),
		serialized:    make([]json.RawMessage, 0, len(segments)),
		mentionedBots: []ResolvedBotMention{},
		fileMentions:  []ResolvedFileMention{},
		chatMentions:  []ResolvedChatMention{},
		commands:      []string{},
		skills:        []string{},
	}
	for pos, seg := range segments {
		if err := compileSingleSegment(ctx, db, sessRow.ProjectID, pos, seg, acc); err != nil {
			return nil, err
		}
	}

	normParts, imageCount, commentIDs, err := normalizeStructuredParts(ctx, db, sessRow, parts)
	if err != nil {
		return nil, err
	}
	for _, refIdx := range acc.imageRefs {
		if refIdx < 1 || refIdx > imageCount {
			return nil, errno.InvalidRequest.WithMessage(
				fmt.Sprintf("ImageRefSegment index %d exceeds input_image count (%d) in parts.", refIdx, imageCount),
			)
		}
	}

	onlyImageRefs := len(segments) > 0 && len(acc.imageRefs) == len(segments)
	rendered, fullText, mergedParts := mergeTextAndParts(strings.Join(acc.pieces, ""), normParts, onlyImageRefs, len(commentIDs))
	if len(mergedParts) == 0 {
		return nil, errno.InvalidRequest.WithMessage("Message payload contains no text or structured parts.")
	}

	return &CompiledMessagePayload{
		RenderedText:       rendered,
		FullText:           fullText,
		Parts:              mergedParts,
		SerializedSegments: acc.serialized,
		MentionedBots:      acc.mentionedBots,
		FileMentions:       acc.fileMentions,
		ChatMentions:       acc.chatMentions,
		Commands:           acc.commands,
		Skills:             acc.skills,
		CodeCommentIDs:     commentIDs,
		HasImages:          imageCount > 0,
	}, nil
}

func appendSerializedSegment(acc *segmentAcc, seg any) error {
	raw, err := sse.MarshalCanonicalJSONBytes(seg)
	if err != nil {
		return fmt.Errorf("marshal message segment: %w", err)
	}
	acc.serialized = append(acc.serialized, json.RawMessage(raw))
	return nil
}

func compileSingleSegment(
	ctx context.Context,
	db *dal.DBPair,
	defaultProjectID *string,
	pos int,
	seg MessageSegment,
	acc *segmentAcc,
) error {
	switch seg.Type {
	case "text":
		acc.pieces = append(acc.pieces, seg.Text)
		return appendSerializedSegment(acc, textSegmentWire{Type: "text", Text: seg.Text})
	case "bot":
		return compileBotSegment(ctx, db, pos, seg, acc)
	case "file":
		return compileFileSegment(defaultProjectID, pos, seg, acc)
	case "chat":
		return compileChatSegment(pos, seg, acc)
	case "cmd":
		return compileCommandSegment(seg, acc)
	case "skill":
		return compileSkillSegment(seg, acc)
	case "image_ref":
		if seg.Index < 1 || strings.TrimSpace(seg.AttachmentID) == "" {
			return errno.InvalidRequest.WithMessage("ImageRefSegment requires index >= 1 and non-empty attachment_id.")
		}
		acc.imageRefs = append(acc.imageRefs, seg.Index)
		acc.pieces = append(acc.pieces, fmt.Sprintf("[Image #%d]", seg.Index))
		return appendSerializedSegment(acc, imageRefSegmentWire{
			Type:         "image_ref",
			Index:        seg.Index,
			AttachmentID: seg.AttachmentID,
		})
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported message segment type %q.", seg.Type))
	}
}

func compileBotSegment(ctx context.Context, db *dal.DBPair, pos int, seg MessageSegment, acc *segmentAcc) error {
	var botRow *model.Bot
	var err error
	b := db.ReaderQuery.Bot
	switch {
	case seg.BotID != nil && strings.TrimSpace(*seg.BotID) != "":
		botRow, err = b.WithContext(ctx).Where(b.ID.Eq(strings.TrimSpace(*seg.BotID))).First()
	case seg.Name != nil && strings.TrimSpace(*seg.Name) != "":
		cleanName := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(*seg.Name), "@"))
		botRow, err = b.WithContext(ctx).Where(b.NameKey.Eq(cleanName), b.ArchivedAt.IsNull()).First()
	default:
		return errno.ValidationError.WithMessage("Bot mention segment requires 'bot_id' or 'name'.")
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage("Mentioned bot was not found.")
		}
		return fmt.Errorf("resolve bot mention: %w", err)
	}
	acc.pieces = append(acc.pieces, "@"+botRow.Name)
	acc.mentionedBots = append(acc.mentionedBots, ResolvedBotMention{
		Position: pos,
		BotID:    botRow.ID,
		Name:     botRow.Name,
	})
	return appendSerializedSegment(acc, botSegmentWire{
		Type:  "bot",
		BotID: botRow.ID,
		Name:  botRow.Name,
	})
}

func compileFileSegment(defaultProjectID *string, pos int, seg MessageSegment, acc *segmentAcc) error {
	if strings.TrimSpace(seg.Path) == "" {
		return errno.ValidationError.WithMessage("File mention segment requires non-empty path.")
	}
	if seg.EndLine != nil && seg.StartLine == nil {
		return errno.ValidationError.WithMessage("end_line requires start_line in file mention segment.")
	}
	if seg.StartLine != nil && seg.EndLine != nil && *seg.EndLine < *seg.StartLine {
		return errno.ValidationError.WithMessage("end_line must be >= start_line in file mention segment.")
	}
	pid := defaultProjectID
	if seg.ProjectID != nil && strings.TrimSpace(*seg.ProjectID) != "" {
		pid = seg.ProjectID
	}
	var uriPtr *string
	lineSuffix := formatLineSuffix(seg.StartLine, seg.EndLine)
	if pid != nil && strings.TrimSpace(*pid) != "" {
		cleanPath := strings.TrimPrefix(strings.ReplaceAll(seg.Path, `\`, "/"), "/")
		candidate := "ello://projects/" + strings.TrimSpace(*pid) + "/files/" + cleanPath + lineSuffix
		if _, err := netguard.ParseElloURI(candidate); err != nil {
			return errno.InvalidRequest.WithMessage(err.Error())
		}
		uriPtr = &candidate
	}
	acc.pieces = append(acc.pieces, "@"+seg.Path+lineSuffix)
	acc.fileMentions = append(acc.fileMentions, ResolvedFileMention{
		Position:  pos,
		Path:      seg.Path,
		URI:       uriPtr,
		StartLine: seg.StartLine,
		EndLine:   seg.EndLine,
	})
	return appendSerializedSegment(acc, fileSegmentWire{
		Type:      "file",
		Path:      seg.Path,
		ProjectID: pid,
		URI:       uriPtr,
		StartLine: seg.StartLine,
		EndLine:   seg.EndLine,
	})
}

func compileChatSegment(pos int, seg MessageSegment, acc *segmentAcc) error {
	if strings.TrimSpace(seg.SessionID) == "" {
		return errno.ValidationError.WithMessage("Chat mention segment requires non-empty session_id.")
	}
	nodeID := ""
	if seg.NodeID != nil {
		nodeID = strings.TrimSpace(*seg.NodeID)
	}
	uri := sessionjournal.FormatSessionURI(strings.TrimSpace(seg.SessionID), nodeID)
	if _, err := netguard.ParseElloURI(uri); err != nil {
		return errno.InvalidRequest.WithMessage(err.Error())
	}
	nodeSuffix := ""
	if nodeID != "" {
		nodeSuffix = "#" + nodeID
	}
	acc.pieces = append(acc.pieces, "@chat:"+seg.SessionID+nodeSuffix)
	acc.chatMentions = append(acc.chatMentions, ResolvedChatMention{
		Position:  pos,
		SessionID: seg.SessionID,
		NodeID:    sse.CloneStringPtr(seg.NodeID),
		URI:       uri,
		Title:     sse.CloneStringPtr(seg.Title),
	})
	return appendSerializedSegment(acc, chatSegmentWire{
		Type:      "chat",
		SessionID: seg.SessionID,
		NodeID:    seg.NodeID,
		URI:       uri,
		Title:     seg.Title,
	})
}

func compileCommandSegment(seg MessageSegment, acc *segmentAcc) error {
	raw := ""
	if seg.Name != nil {
		raw = *seg.Name
	}
	name := strings.TrimSpace(strings.TrimLeft(raw, "/"))
	if name == "" {
		return errno.InvalidRequest.WithMessage("Command segment name must not be empty.")
	}
	acc.commands = append(acc.commands, name)
	acc.pieces = append(acc.pieces, strings.TrimRight("/"+name+" "+seg.Args, " "))
	return appendSerializedSegment(acc, cmdSegmentWire{
		Type: "cmd",
		Name: name,
		Args: seg.Args,
	})
}

func compileSkillSegment(seg MessageSegment, acc *segmentAcc) error {
	raw := ""
	if seg.Name != nil {
		raw = strings.TrimSpace(*seg.Name)
	}
	raw = strings.TrimPrefix(raw, "/skill:")
	name := strings.TrimSpace(strings.TrimLeft(raw, "$/"))
	if name == "" {
		return errno.InvalidRequest.WithMessage("Skill segment name must not be empty.")
	}
	acc.skills = append(acc.skills, name)
	acc.pieces = append(acc.pieces, "$"+name)
	return appendSerializedSegment(acc, skillSegmentWire{
		Type:   "skill",
		Name:   name,
		Source: seg.Source,
	})
}

func formatLineSuffix(startLine, endLine *int) string {
	if startLine == nil {
		return ""
	}
	if endLine != nil {
		return fmt.Sprintf("#L%d-L%d", *startLine, *endLine)
	}
	return fmt.Sprintf("#L%d", *startLine)
}

const (
	maxCodeCommentBatchIDs   = 100
	maxCodeSnippetLines      = 80
	maxCodeSnippetReadBytes  = 256 * 1024
	maxCodeSnippetChunkChars = 8192
)

func normalizeStructuredParts(
	ctx context.Context,
	db *dal.DBPair,
	sessRow *model.Session,
	parts []json.RawMessage,
) ([]json.RawMessage, int, []string, error) {
	out := make([]json.RawMessage, 0, len(parts))
	imageCount := 0
	var allCommentIDs []string
	seenComments := make(map[string]struct{})
	for _, raw := range parts {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' || !json.Valid(trimmed) {
			return nil, 0, nil, errno.InvalidRequest.WithMessage("Structured part must not be null.")
		}
		var hdr structuredPartHeader
		if err := json.Unmarshal(trimmed, &hdr); err != nil {
			return nil, 0, nil, errno.InvalidRequest.WithMessage("Structured part must be a valid JSON object.")
		}
		pType, _ := sse.ExtractStrictJSONString(hdr.Type)
		switch pType {
		case "input_text", "text":
			text, ok := sse.ExtractStrictJSONString(hdr.Text)
			if !ok {
				return nil, 0, nil, errno.InvalidRequest.WithMessage("input_text part requires string 'text'.")
			}
			encoded, err := sse.MarshalCanonicalJSONBytes(inputTextPartWire{Type: "input_text", Text: text})
			if err != nil {
				return nil, 0, nil, fmt.Errorf("marshal input_text part: %w", err)
			}
			out = append(out, json.RawMessage(encoded))
		case "input_image":
			imageCount++
			out = append(out, sse.CloneRawJSON(trimmed))
		case "code_comment_batch":
			normalizedPart, batchIDs, err := expandCodeCommentBatchPart(ctx, db, sessRow, trimmed)
			if err != nil {
				return nil, 0, nil, err
			}
			out = append(out, normalizedPart)
			for _, cid := range batchIDs {
				if _, dup := seenComments[cid]; !dup {
					seenComments[cid] = struct{}{}
					allCommentIDs = append(allCommentIDs, cid)
				}
			}
		default:
			if strings.TrimSpace(pType) == "" {
				return nil, 0, nil, errno.InvalidRequest.WithMessage("Structured part requires non-empty 'type'.")
			}
			out = append(out, sse.CloneRawJSON(trimmed))
		}
	}
	return out, imageCount, allCommentIDs, nil
}

func expandCodeCommentBatchPart(
	ctx context.Context,
	db *dal.DBPair,
	sessRow *model.Session,
	rawPart []byte,
) (json.RawMessage, []string, error) {
	var wire codeCommentBatchPartWire
	if err := json.Unmarshal(rawPart, &wire); err != nil {
		return nil, nil, errno.InvalidRequest.WithMessage("Invalid code_comment_batch part.")
	}
	if len(wire.CommentIDs) == 0 || len(wire.CommentIDs) > maxCodeCommentBatchIDs {
		return nil, nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("code_comment_batch comment_ids must contain between 1 and %d entries.", maxCodeCommentBatchIDs),
		)
	}
	uniqueIDs := make([]string, 0, len(wire.CommentIDs))
	seen := make(map[string]struct{}, len(wire.CommentIDs))
	for _, rawID := range wire.CommentIDs {
		cid := strings.TrimSpace(rawID)
		if cid == "" {
			return nil, nil, errno.InvalidRequest.WithMessage("code_comment_batch comment_ids must not contain empty IDs.")
		}
		if _, dup := seen[cid]; !dup {
			seen[cid] = struct{}{}
			uniqueIDs = append(uniqueIDs, cid)
		}
	}
	if db == nil {
		encoded, err := sse.MarshalCanonicalJSONBytes(codeCommentBatchPartWire{
			Type:         "code_comment_batch",
			CommentIDs:   uniqueIDs,
			ExpandedText: wire.ExpandedText,
		})
		if err != nil {
			return nil, nil, err
		}
		return json.RawMessage(encoded), uniqueIDs, nil
	}

	cc := db.ReaderQuery.CodeComment
	rows, err := cc.WithContext(ctx).Where(cc.ID.In(uniqueIDs...)).Find()
	if err != nil {
		return nil, nil, fmt.Errorf("load code comments for batch expansion: %w", err)
	}
	byID := make(map[string]*model.CodeComment, len(rows))
	wtIDSet := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
		if strings.TrimSpace(r.WorktreeID) != "" {
			wtIDSet[r.WorktreeID] = struct{}{}
		}
	}
	ordered := make([]*model.CodeComment, 0, len(uniqueIDs))
	for _, cid := range uniqueIDs {
		row, ok := byID[cid]
		if !ok || row == nil {
			return nil, nil, errno.NotFound.WithMessage("Code comment not found.").
				WithDetails(map[string]string{"entity": "code_comment", "entity_id": cid})
		}
		if sessRow != nil && row.SessionID != sessRow.ID &&
			(sessRow.ProjectID == nil || row.ProjectID != *sessRow.ProjectID) {
			return nil, nil, errno.InvalidRequest.WithMessage(
				fmt.Sprintf("Code comment %q does not belong to session %q.", cid, sessRow.ID),
			)
		}
		ordered = append(ordered, row)
	}

	wtPaths := make(map[string]string, len(wtIDSet))
	if len(wtIDSet) > 0 {
		wtIDs := mapKeys(wtIDSet)
		wtRows, wErr := db.ReaderQuery.Worktree.WithContext(ctx).Where(db.ReaderQuery.Worktree.ID.In(wtIDs...)).Find()
		if wErr == nil {
			for _, wt := range wtRows {
				wtPaths[wt.ID] = wt.Path
			}
		}
	}

	expanded := formatCodeCommentBatchMarkdown(ordered, wtPaths)
	encoded, err := sse.MarshalCanonicalJSONBytes(codeCommentBatchPartWire{
		Type:         "code_comment_batch",
		CommentIDs:   uniqueIDs,
		ExpandedText: expanded,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("marshal expanded code_comment_batch part: %w", err)
	}
	return json.RawMessage(encoded), uniqueIDs, nil
}

func formatCodeCommentBatchMarkdown(comments []*model.CodeComment, wtPaths map[string]string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<code_comments count=%q>\n", strconv.Itoa(len(comments)))
	for idx, c := range comments {
		if idx > 0 {
			sb.WriteByte('\n')
		}
		lineLabel := fmt.Sprintf("L%d", c.StartLine)
		if c.EndLine > c.StartLine {
			lineLabel = fmt.Sprintf("L%d-L%d", c.StartLine, c.EndLine)
		}
		side := strings.TrimSpace(c.Side)
		if side == "" {
			side = "file"
		}
		fmt.Fprintf(&sb, "### Comment %d: `%s` (%s, side: %s)\n", idx+1, c.FilePath, lineLabel, side)
		if snippet := readBoundedCodeCommentSnippet(wtPaths[c.WorktreeID], c.FilePath, c.StartLine, c.EndLine); snippet != "" {
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(c.FilePath)), ".")
			sb.WriteString("```")
			sb.WriteString(ext)
			sb.WriteByte('\n')
			sb.WriteString(snippet)
			if !strings.HasSuffix(snippet, "\n") {
				sb.WriteByte('\n')
			}
			sb.WriteString("```\n")
		}
		sb.WriteString("Comment: ")
		sb.WriteString(strings.TrimSpace(c.Body))
		sb.WriteByte('\n')
	}
	sb.WriteString("</code_comments>")
	return sb.String()
}

func readBoundedCodeCommentSnippet(worktreeRoot, relFilePath string, startLine, endLine int64) string {
	root := strings.TrimSpace(worktreeRoot)
	rel := strings.TrimSpace(relFilePath)
	if root == "" || rel == "" || startLine < 1 {
		return ""
	}
	if endLine < startLine {
		endLine = startLine
	}
	if endLine-startLine+1 > maxCodeSnippetLines {
		endLine = startLine + maxCodeSnippetLines - 1
	}
	sb, err := safefs.Open(root)
	if err != nil {
		return ""
	}
	defer func() { _ = sb.Close() }()

	relSlash, _, err := sb.Resolve(rel, true)
	if err != nil {
		return ""
	}
	f, err := sb.OSRoot().Open(relSlash)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxCodeSnippetReadBytes))
	if err != nil || len(raw) == 0 || bytes.IndexByte(raw, 0) >= 0 {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if int(startLine) > len(lines) {
		return ""
	}
	hi := min(int(endLine), len(lines))
	var out strings.Builder
	for lineNo := int(startLine); lineNo <= hi; lineNo++ {
		fmt.Fprintf(&out, "%4d | %s\n", lineNo, lines[lineNo-1])
		if out.Len() >= maxCodeSnippetChunkChars {
			break
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

func mergeTextAndParts(
	renderedText string,
	normParts []json.RawMessage,
	onlyImageRefs bool,
	commentCount int,
) (rendered, fullText string, merged []json.RawMessage) {
	hasTextPart := false
	for _, p := range normParts {
		if sse.PartTypeOfRaw(p) == "input_text" {
			hasTextPart = true
			break
		}
	}
	merged = normParts
	if !hasTextPart && renderedText != "" && (!onlyImageRefs || len(normParts) == 0) {
		if encoded, err := sse.MarshalCanonicalJSONBytes(inputTextPartWire{Type: "input_text", Text: renderedText}); err == nil {
			merged = append([]json.RawMessage{json.RawMessage(encoded)}, normParts...)
		}
	}
	var textFragments []string
	var expandedFragments []string
	for _, p := range merged {
		if txt, ok := extractInputTextPart(p); ok && txt != "" {
			textFragments = append(textFragments, txt)
		} else if exp, ok := extractExpandedBatchTextPart(p); ok && exp != "" {
			expandedFragments = append(expandedFragments, exp)
		}
	}
	allFragments := make([]string, 0, len(textFragments)+len(expandedFragments))
	allFragments = append(allFragments, textFragments...)
	allFragments = append(allFragments, expandedFragments...)
	if len(allFragments) > 0 {
		fullText = strings.Join(allFragments, "\n\n")
	} else {
		fullText = renderedText
	}
	switch {
	case renderedText != "":
		rendered = renderedText
	case len(textFragments) > 0:
		rendered = strings.Join(textFragments, "\n\n")
	case commentCount == 1:
		rendered = "[Attached 1 code comment]"
	case commentCount > 1:
		rendered = fmt.Sprintf("[Attached %d code comments]", commentCount)
	default:
		rendered = fullText
	}
	return rendered, fullText, merged
}

func extractExpandedBatchTextPart(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	var hdr structuredPartHeader
	if err := json.Unmarshal(trimmed, &hdr); err != nil {
		return "", false
	}
	t, ok := sse.ExtractStrictJSONString(hdr.Type)
	if !ok || t != "code_comment_batch" {
		return "", false
	}
	return sse.ExtractStrictJSONString(hdr.ExpandedText)
}

func extractInputTextPart(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	var hdr structuredPartHeader
	if err := json.Unmarshal(trimmed, &hdr); err != nil {
		return "", false
	}
	t, ok := sse.ExtractStrictJSONString(hdr.Type)
	if !ok || t != "input_text" {
		return "", false
	}
	return sse.ExtractStrictJSONString(hdr.Text)
}
