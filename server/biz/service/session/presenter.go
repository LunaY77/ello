package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// BuildCLIResumeCommand builds a shell-safe read-only CLI resume command when
// harness_ref is valid, not stale, and cannot trigger CLI option injection.
func BuildCLIResumeCommand(harnessID string, harnessRef *string, harnessRefStale bool) *string {
	if harnessRef == nil || harnessRefStale {
		return nil
	}
	ref := strings.TrimSpace(*harnessRef)
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\r\n\x00") {
		return nil
	}
	quoted := shellQuote(ref)
	var cmd string
	switch HarnessID(harnessID) {
	case HarnessClaude:
		cmd = "claude --resume=" + quoted
	case HarnessCodex:
		cmd = "codex resume -- " + quoted
	case HarnessAgy:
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

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		if !isShellSafeChar(s[i]) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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

// DecodeSessionCursor strictly decodes a session list cursor or returns errno.InvalidCursor.
// When cursor is blank, it returns (Cursor{}, false, nil).
func DecodeSessionCursor(cursor string) (Cursor, bool, error) {
	if strings.TrimSpace(cursor) == "" {
		return Cursor{}, false, nil
	}
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return Cursor{}, false, errno.InvalidCursor.WithMessage("Invalid session pagination cursor.")
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
		return Cursor{}, false, errno.InvalidCursor.WithMessage("Invalid session pagination cursor.")
	}
	pinned, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || (pinned != 0 && pinned != 1) {
		return Cursor{}, false, errno.InvalidCursor.WithMessage("Invalid session pagination cursor.")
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

// DecodeSeqCursor strictly decodes a record seq cursor or returns errno.InvalidCursor.
// When cursor is blank, it returns (0, false, nil).
func DecodeSeqCursor(cursor string) (int64, bool, error) {
	if strings.TrimSpace(cursor) == "" {
		return 0, false, nil
	}
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, false, errno.InvalidCursor.WithMessage("Invalid record pagination cursor.")
	}
	val, err := strconv.ParseInt(string(decoded), 10, 64)
	if err != nil || val < 0 {
		return 0, false, errno.InvalidCursor.WithMessage("Invalid record pagination cursor.")
	}
	return val, true, nil
}

type hydrateContext struct {
	bots        map[string]*model.Bot
	worktrees   map[string]*model.Worktree
	activeRuns  map[string]*model.Run
	queueCounts map[string]int64
	sideChats   map[string][]SideChatSummary
}

// HydrateSessions batch-loads bots, worktrees, active runs, queued counts, and
// btw side-chats with zero N+1 queries.
func HydrateSessions(ctx context.Context, db *dal.DBPair, rows []*model.Session) ([]Response, error) {
	if len(rows) == 0 {
		return []Response{}, nil
	}
	hctx, err := loadHydrateContext(ctx, db, rows)
	if err != nil {
		return nil, err
	}
	out := make([]Response, 0, len(rows))
	for _, row := range rows {
		out = append(out, assembleSessionResponse(row, hctx))
	}
	return out, nil
}

func loadHydrateContext(ctx context.Context, db *dal.DBPair, rows []*model.Session) (*hydrateContext, error) {
	sessionIDs := make([]string, 0, len(rows))
	botIDSet := make(map[string]struct{}, len(rows))
	wtIDSet := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		sessionIDs = append(sessionIDs, r.ID)
		botIDSet[r.BotID] = struct{}{}
		if r.WorktreeID != nil && *r.WorktreeID != "" {
			wtIDSet[*r.WorktreeID] = struct{}{}
		}
	}

	hctx := &hydrateContext{
		bots:        make(map[string]*model.Bot, len(botIDSet)),
		worktrees:   make(map[string]*model.Worktree, len(wtIDSet)),
		activeRuns:  make(map[string]*model.Run),
		queueCounts: make(map[string]int64),
		sideChats:   make(map[string][]SideChatSummary),
	}

	if err := loadBotsAndWorktrees(ctx, db, botIDSet, wtIDSet, hctx); err != nil {
		return nil, err
	}
	if err := loadRunsQueuesAndSideChats(ctx, db, sessionIDs, hctx); err != nil {
		return nil, err
	}
	return hctx, nil
}

func loadBotsAndWorktrees(
	ctx context.Context,
	db *dal.DBPair,
	botIDSet, wtIDSet map[string]struct{},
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
	return nil
}

func loadRunsQueuesAndSideChats(
	ctx context.Context,
	db *dal.DBPair,
	sessionIDs []string,
	hctx *hydrateContext,
) error {
	r := db.ReaderQuery.Run
	runs, err := r.WithContext(ctx).
		Where(
			r.SessionID.In(sessionIDs...),
			r.Status.In(
				string(RunStatusQueued),
				string(RunStatusRunning),
				string(RunStatusWaitingForUser),
				string(RunStatusWaitingForPeer),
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
			rq.Status.In(string(QueueStatusQueued), string(QueueStatusSteering)),
		).
		Find()
	if err != nil {
		return fmt.Errorf("batch load pending queue items: %w", err)
	}
	for _, qi := range qRows {
		hctx.queueCounts[qi.SessionID]++
	}

	s := db.ReaderQuery.Session
	sideRows, err := s.WithContext(ctx).
		Where(s.ForkedFromSessionID.In(sessionIDs...), s.SessionKind.Eq(string(KindBtw))).
		Order(s.UpdatedAt.Desc(), s.ID.Desc()).
		Find()
	if err != nil {
		return fmt.Errorf("batch load btw side chats: %w", err)
	}
	for _, side := range sideRows {
		if side.ForkedFromSessionID == nil {
			continue
		}
		parentID := *side.ForkedFromSessionID
		hctx.sideChats[parentID] = append(hctx.sideChats[parentID], SideChatSummary{
			ID:             side.ID,
			Title:          side.Title,
			ForkedAtNodeID: cloneStringPtr(side.ForkedAtNodeID),
			UpdatedAt:      side.UpdatedAt,
		})
	}
	return nil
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
	if wt != nil && wt.Branch != "" {
		b := wt.Branch
		branch = &b
	}

	var activeSummary *ActiveRunSummary
	if activeRun := hctx.activeRuns[row.ID]; activeRun != nil {
		activeSummary = &ActiveRunSummary{
			ID:        activeRun.ID,
			Status:    RunStatus(activeRun.Status),
			StartedAt: cloneStringPtr(activeRun.StartedAt),
		}
	}
	sides := hctx.sideChats[row.ID]
	if sides == nil {
		sides = []SideChatSummary{}
	}

	unread := max(int64(0), row.LatestSeq-row.LastReadSeq)
	return Response{
		ID:                  row.ID,
		SessionKind:         Kind(row.SessionKind),
		BotID:               row.BotID,
		BotName:             botName,
		ProjectID:           cloneStringPtr(row.ProjectID),
		WorktreeID:          cloneStringPtr(row.WorktreeID),
		Branch:              branch,
		HarnessID:           row.HarnessID,
		HarnessRefValid:     harnessRefValid,
		CLIResumeCommand:    cliCmd,
		ParentSessionID:     cloneStringPtr(row.ParentSessionID),
		ParentCallID:        cloneStringPtr(row.ParentCallID),
		ForkedFromSessionID: cloneStringPtr(row.ForkedFromSessionID),
		ForkedAtNodeID:      cloneStringPtr(row.ForkedAtNodeID),
		Ephemeral:           row.Ephemeral != 0,
		Title:               row.Title,
		Pinned:              row.Pinned != 0,
		Muted:               row.Muted != 0,
		ArchivedAt:          cloneStringPtr(row.ArchivedAt),
		LatestSeq:           row.LatestSeq,
		LastReadSeq:         row.LastReadSeq,
		UnreadCount:         unread,
		ActiveRun:           activeSummary,
		QueuedCount:         hctx.queueCounts[row.ID],
		SideChats:           sides,
		EffectiveConfig:     resolveEffectiveConfig(row, bot),
		Overrides:           buildOverrides(row),
		Context: ContextStats{
			Tokens:     row.ContextTokens,
			PrevTokens: row.ContextPrevTokens,
			Window:     row.ContextWindow,
			Breakdown:  parseContextBreakdown(row.ContextBreakdownJSON),
		},
		LastSuggestion: cloneStringPtr(row.LastSuggestion),
		Revision:       row.Revision,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

func resolveEffectiveConfig(row *model.Session, bot *model.Bot) EffectiveConfig {
	effModel := cloneStringPtr(row.ModelOverride)
	var fallback *string
	effort := "medium"
	fast := false
	permMode := "accept_edits"
	compTarget := "local"

	if bot != nil {
		if effModel == nil {
			effModel = cloneStringPtr(bot.DefaultModel)
		}
		fallback = cloneStringPtr(bot.FallbackModel)
		if bot.DefaultEffort != "" {
			effort = bot.DefaultEffort
		}
		fast = bot.DefaultFast != 0
		if bot.DefaultPermissionMode != "" && bot.DefaultPermissionMode != "inherit" {
			permMode = bot.DefaultPermissionMode
		}
		if bot.ComputerTarget != "" {
			compTarget = bot.ComputerTarget
		}
	}
	if row.EffortOverride != nil && *row.EffortOverride != "" {
		effort = *row.EffortOverride
	}
	if row.FastOverride != nil {
		fast = *row.FastOverride != 0
	}
	if row.PermissionModeOverride != nil && *row.PermissionModeOverride != "" {
		permMode = *row.PermissionModeOverride
	}
	if row.ComputerTargetOverride != nil && *row.ComputerTargetOverride != "" {
		compTarget = *row.ComputerTargetOverride
	}
	return EffectiveConfig{
		Model:          effModel,
		FallbackModel:  fallback,
		Effort:         effort,
		Fast:           fast,
		PermissionMode: permMode,
		ComputerTarget: compTarget,
	}
}

func buildOverrides(row *model.Session) Overrides {
	var fastPtr *bool
	if row.FastOverride != nil {
		v := *row.FastOverride != 0
		fastPtr = &v
	}
	return Overrides{
		Model:          cloneStringPtr(row.ModelOverride),
		Effort:         cloneStringPtr(row.EffortOverride),
		Fast:           fastPtr,
		PermissionMode: cloneStringPtr(row.PermissionModeOverride),
		ComputerTarget: cloneStringPtr(row.ComputerTargetOverride),
	}
}

func parseContextBreakdown(raw *string) *ContextBreakdown {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var out ContextBreakdown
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
	records []*journal.Record,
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
			ParentNodeID:        cloneStringPtr(row.ParentNodeID),
			Seq:                 row.Seq,
			Kind:                row.Kind,
			Role:                cloneStringPtr(row.Role),
			URI:                 FormatSessionURI(sessionID, row.NodeID),
			ReplyToNodeID:       cloneStringPtr(row.ReplyToNodeID),
			RunID:               cloneStringPtr(row.RunID),
			InputID:             cloneStringPtr(row.InputID),
			SourceKind:          cloneStringPtr(row.SourceKind),
			SourceConnectorID:   cloneStringPtr(row.SourceConnectorID),
			GitCheckpointRef:    cloneStringPtr(row.GitCheckpointRef),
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

// FormatSessionURI constructs a canonical ello://sessions/{sid}[#{node_id}] URI.
func FormatSessionURI(sessionID, nodeID string) string {
	if nodeID == "" {
		return "ello://sessions/" + sessionID
	}
	return "ello://sessions/" + sessionID + "#" + nodeID
}

func mapKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}
