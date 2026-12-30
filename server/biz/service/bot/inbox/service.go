// Package inbox manages approval and intervention cards across all 6 canonical
// kinds (cmd, choice, fail, memory_candidate, soul_edit, and bot_offer).
//
// Security and concurrency invariants:
//   - Every created card payload is strictly validated (rejecting unknown keys,
//     case-variant key smuggling, and explicit JSON null values) and
//     canonicalized into a key-sorted JSON document whose
//     SHA-256 digest is persisted as args_hash.
//   - Resolve verifies pending state, expiry, optimistic lock revision, stored
//     args_hash integrity (detecting out-of-band DB payload tampering), and for
//     high-risk kinds optional caller expected_args_hash in constant time inside
//     a single SQLite write transaction paired with atomic change_events outbox
//     emission.
//   - AskWaiterRegistry coordinates blocking inline waiters for agent ask calls
//     with HTTP resolution endpoints without leaking channels.
package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/page"
)

// Service manages Inbox card persistence, resolution, expiry, and session
// dismissal backed by dual-pool SQLite and atomic change_events outbox writes.
type Service struct {
	db            *dal.DBPair
	logger        *slog.Logger
	noticeMu      sync.RWMutex
	noticeEmitter NoticeEmitter
	soulMu        sync.Mutex
}

// NewService constructs a Service backed by db.
func NewService(db *dal.DBPair, logger *slog.Logger) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{db: db, logger: logger}, nil
}

// SetNoticeEmitter registers an optional callback that appends system.notice
// records to session JSONL v4 journals and broadcasts SSE notice events.
func (s *Service) SetNoticeEmitter(fn NoticeEmitter) {
	if s == nil {
		return
	}
	s.noticeMu.Lock()
	s.noticeEmitter = fn
	s.noticeMu.Unlock()
}

// EmitNotice writes a session system.notice via the registered NoticeEmitter.
// When no emitter is attached or sessionID is empty, it returns ("", 0, nil).
func (s *Service) EmitNotice(
	ctx context.Context,
	sessionID, code, text string,
	metadata any,
	runID *string,
) (string, int64, error) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return "", 0, nil
	}
	s.noticeMu.RLock()
	fn := s.noticeEmitter
	s.noticeMu.RUnlock()
	if fn == nil {
		return "", 0, nil
	}
	return fn(ctx, strings.TrimSpace(sessionID), code, text, metadata, runID)
}

// CreateItem validates payload for kind, computes deterministic args_hash,
// persists the pending inbox_items row, and emits an atomic Outbox event.
func (s *Service) CreateItem(ctx context.Context, in CreateItemInput) (*ItemView, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, errno.ValidationError.WithMessage("Inbox item title must not be blank.")
	}
	normalized, err := ValidatePayload(in.Kind, in.Payload)
	if err != nil {
		return nil, err
	}
	if in.Kind == KindSoulEdit {
		var sp SoulEditPayload
		if uErr := json.Unmarshal(normalized, &sp); uErr != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid soul_edit payload: %v", uErr))
		}
		if payloadBotID := strings.TrimSpace(sp.BotID); payloadBotID != "" && payloadBotID != strings.TrimSpace(in.BotID) {
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("soul_edit payload bot_id %q does not match inbox item bot_id %q.", payloadBotID, strings.TrimSpace(in.BotID)),
			)
		}
	}
	digest, err := ComputeArgsHash(in.Kind, normalized)
	if err != nil {
		return nil, fmt.Errorf("compute inbox args_hash: %w", err)
	}
	itemID := in.ID
	if itemID == "" {
		var idErr error
		itemID, idErr = constants.NewPrefixedID(constants.PrefixInboxItem)
		if idErr != nil {
			return nil, fmt.Errorf("generate inbox item id: %w", idErr)
		}
	}
	now := s.db.NowISO()
	row := &model.InboxItem{
		ID:          itemID,
		Kind:        string(in.Kind),
		State:       string(StatePending),
		BotID:       in.BotID,
		SessionID:   in.SessionID,
		RunID:       in.RunID,
		CallID:      in.CallID,
		Title:       strings.TrimSpace(in.Title),
		Summary:     in.Summary,
		PayloadJSON: string(normalized),
		ArgsHash:    &digest,
		ExpiresAt:   in.ExpiresAt,
		Revision:    1,
		CreatedAt:   now,
	}

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(in.BotID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", in.BotID))
			}
			return nil, err
		}
		var extraEvents []dal.OutboxEvent
		if in.Kind == KindChoice {
			ev, bindErr := s.ensureChoiceBoundWorkItemInTx(ctx, tx, in, row, now)
			if bindErr != nil {
				return nil, bindErr
			}
			extraEvents = append(extraEvents, ev...)
		}
		if err := tx.InboxItem.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		if in.Kind == KindChoice {
			if linkErr := s.createChoiceWorkItemLinkInTx(ctx, tx, row, now); linkErr != nil {
				return nil, linkErr
			}
		}
		rev := int64(1)
		events := make([]dal.OutboxEvent, 0, len(extraEvents)+1)
		events = append(events, extraEvents...)
		events = append(events, dal.OutboxEvent{
			Entity:   "inbox",
			Action:   dal.ChangeActionCreated,
			EntityID: itemID,
			Scope:    outboxScope(in.BotID, in.SessionID),
			Revision: &rev,
			Patch:    CreatedPatch{Kind: in.Kind, State: StatePending, Title: row.Title},
		})
		return events, nil
	}); err != nil {
		return nil, err
	}
	views := []ItemView{RowToView(row)}
	s.hydrateSourceNodeSeqs(ctx, views)
	return &views[0], nil
}

type autoBoundAskPayload struct {
	CommentID   string         `json:"comment_id"`
	InboxItemID string         `json:"inbox_item_id"`
	Question    string         `json:"question"`
	Options     []ChoiceOption `json:"options"`
	Recommended *string        `json:"recommended,omitempty"`
	State       string         `json:"state"`
	MultiSelect bool           `json:"multi_select"`
	CreatedAt   string         `json:"created_at"`
}

func (s *Service) ensureChoiceBoundWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	in CreateItemInput,
	row *model.InboxItem,
	now string,
) ([]dal.OutboxEvent, error) {
	var cp choicePayload
	if err := json.Unmarshal([]byte(row.PayloadJSON), &cp); err != nil {
		return nil, err
	}
	if cp.WorkItemID != nil && *cp.WorkItemID != "" && cp.CommentID != nil && *cp.CommentID != "" {
		return nil, nil
	}

	workItemID, err := constants.NewPrefixedID(constants.PrefixWorkItem)
	if err != nil {
		return nil, fmt.Errorf("generate work item id for choice card: %w", err)
	}
	commentID, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return nil, fmt.Errorf("generate ask comment id for choice card: %w", err)
	}

	var validSessionID, projectID, worktreeID *string
	if in.SessionID != nil && strings.TrimSpace(*in.SessionID) != "" {
		sess, sErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(strings.TrimSpace(*in.SessionID))).First()
		if sErr == nil && sess != nil {
			sid := sess.ID
			validSessionID = &sid
			projectID = sess.ProjectID
			worktreeID = sess.WorktreeID
		}
	}

	titleRunes := []rune(strings.TrimSpace(cp.Question))
	if len(titleRunes) > 240 {
		titleRunes = titleRunes[:240]
	}
	wiTitle := string(titleRunes)
	if wiTitle == "" {
		wiTitle = row.Title
	}
	originBotID := in.BotID
	wiRow := &model.WorkItem{
		ID:          workItemID,
		OwnerBotID:  in.BotID,
		OriginBotID: &originBotID,
		ProjectID:   projectID,
		WorktreeID:  worktreeID,
		SessionID:   validSessionID,
		Title:       wiTitle,
		Description: "",
		DoneMeans:   "",
		Status:      "needs_you",
		Priority:    "p2",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := tx.WorkItem.WithContext(ctx).Create(wiRow); err != nil {
		return nil, err
	}

	opts := cp.Options
	if opts == nil {
		opts = []ChoiceOption{}
	}
	rec := cp.Recommended
	if rec == nil {
		for _, opt := range opts {
			if opt.Recommended {
				lbl := opt.Label
				rec = &lbl
				break
			}
		}
	}
	askBytes, err := EncodeJSONNoEscape(autoBoundAskPayload{
		CommentID:   commentID,
		InboxItemID: row.ID,
		Question:    strings.TrimSpace(cp.Question),
		Options:     opts,
		Recommended: rec,
		State:       "open",
		MultiSelect: cp.MultiSelect,
		CreatedAt:   now,
	})
	if err != nil {
		return nil, err
	}
	askStr := string(askBytes)
	noteBody := ""
	if cp.Context != nil {
		noteBody = strings.TrimSpace(*cp.Context)
	}
	if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID:              commentID,
		ItemID:          workItemID,
		AuthorKind:      "bot",
		AuthorBotID:     &originBotID,
		Kind:            "ask",
		Body:            noteBody,
		AttachmentsJSON: "[]",
		AskJSON:         &askStr,
		CreatedAt:       now,
	}); err != nil {
		return nil, err
	}

	cp.ItemID = &workItemID
	cp.WorkItemID = &workItemID
	cp.CommentID = &commentID
	cp.Options = opts
	enrichedPayload, err := MarshalCanonicalJSON(cp)
	if err != nil {
		return nil, err
	}
	digest, err := ComputeArgsHash(KindChoice, json.RawMessage(enrichedPayload))
	if err != nil {
		return nil, err
	}
	row.PayloadJSON = string(enrichedPayload)
	row.ArgsHash = &digest

	wiRev := int64(1)
	scope := map[string]string{"bot_id": in.BotID, "item_id": workItemID}
	if projectID != nil {
		scope["project_id"] = *projectID
	}
	if validSessionID != nil {
		scope["session_id"] = *validSessionID
	}
	return []dal.OutboxEvent{{
		Entity:   "work_item",
		Action:   dal.ChangeActionCreated,
		EntityID: workItemID,
		Scope:    scope,
		Revision: &wiRev,
		Patch: struct {
			Status string `json:"status"`
			Title  string `json:"title"`
		}{Status: wiRow.Status, Title: wiRow.Title},
	}}, nil
}

func (s *Service) createChoiceWorkItemLinkInTx(
	ctx context.Context,
	tx *query.Query,
	row *model.InboxItem,
	now string,
) error {
	var cp choicePayload
	if err := json.Unmarshal([]byte(row.PayloadJSON), &cp); err != nil {
		return nil
	}
	if cp.WorkItemID == nil || *cp.WorkItemID == "" {
		return nil
	}
	existingCnt, err := tx.WorkItemLink.WithContext(ctx).
		Where(tx.WorkItemLink.ItemID.Eq(*cp.WorkItemID), tx.WorkItemLink.InboxItemID.Eq(row.ID)).
		Count()
	if err != nil || existingCnt > 0 {
		return err
	}
	linkID, err := constants.NewPrefixedID(constants.PrefixWorkItemLink)
	if err != nil {
		return err
	}
	inboxID := row.ID
	return tx.WorkItemLink.WithContext(ctx).Create(&model.WorkItemLink{
		ID:          linkID,
		ItemID:      *cp.WorkItemID,
		LinkKind:    "inbox_item",
		TargetRef:   inboxID,
		InboxItemID: &inboxID,
		Label:       row.Title,
		CreatedAt:   now,
	})
}

// CreateChoiceItem creates a validated "choice" Inbox item from strongly typed fields.
func (s *Service) CreateChoiceItem(ctx context.Context, in ChoiceInboxInput) (*ItemView, error) {
	allowNote := in.AllowNote
	opts := in.Options
	if opts == nil {
		opts = []ChoiceOption{}
	}
	payload, err := MarshalCanonicalJSON(choicePayload{
		ItemID:      in.ItemID,
		WorkItemID:  in.WorkItemID,
		CommentID:   in.CommentID,
		Question:    in.Question,
		Context:     in.Context,
		Recommended: in.Recommended,
		MultiSelect: in.MultiSelect,
		Options:     opts,
		AllowNote:   &allowNote,
	})
	if err != nil {
		return nil, err
	}
	return s.CreateItem(ctx, CreateItemInput{
		ID:        in.ID,
		Kind:      KindChoice,
		BotID:     in.BotID,
		SessionID: in.SessionID,
		RunID:     in.RunID,
		Title:     in.Title,
		Summary:   in.Summary,
		Payload:   json.RawMessage(payload),
	})
}

// GetItem fetches a single Inbox item by ID.
func (s *Service) GetItem(ctx context.Context, itemID string) (*ItemView, error) {
	row, err := s.db.ReaderQuery.InboxItem.WithContext(ctx).Where(s.db.ReaderQuery.InboxItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
		}
		return nil, fmt.Errorf("get inbox item: %w", err)
	}
	items := []ItemView{RowToView(row)}
	s.hydrateSourceNodeSeqs(ctx, items)
	return &items[0], nil
}

// CountPending returns the count of pending inbox items (optionally scoped to botID).
func (s *Service) CountPending(ctx context.Context, botID *string) (int64, error) {
	q := s.db.ReaderQuery.InboxItem.WithContext(ctx).Where(s.db.ReaderQuery.InboxItem.State.Eq(string(StatePending)))
	if botID != nil && *botID != "" {
		q = q.Where(s.db.ReaderQuery.InboxItem.BotID.Eq(*botID))
	}
	return q.Count()
}

// ListItems returns filtered, keyset-paginated Inbox items ordered by (created_at DESC, id DESC).
func (s *Service) ListItems(ctx context.Context, opts ListOptions) (*Page, error) {
	limit := page.ClampLimit(opts.Limit, 50, 200)
	curCreatedAt, curID, hasCursor, err := page.DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.InboxItem{})
	if opts.State != nil {
		db = db.Where("state = ?", string(*opts.State))
	}
	if opts.Kind != nil {
		db = db.Where("kind = ?", string(*opts.Kind))
	}
	if opts.BotID != nil {
		db = db.Where("bot_id = ?", *opts.BotID)
	}
	if opts.SessionID != nil {
		db = db.Where("session_id = ?", *opts.SessionID)
	}
	if hasCursor {
		db = db.Where("(created_at < ?) OR (created_at = ? AND id < ?)", curCreatedAt, curCreatedAt, curID)
	}
	var rows []*model.InboxItem
	if err := db.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list inbox items: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]ItemView, len(rows))
	for i, r := range rows {
		items[i] = RowToView(r)
	}
	s.hydrateSourceNodeSeqs(ctx, items)
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := page.EncodeCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &Page{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// hydrateSourceNodeSeqs batch-populates ItemView.SourceNodeSeq across items
// without N+1 queries so right-pane timeline anchors jump directly to the
// originating session turn.
func (s *Service) hydrateSourceNodeSeqs(ctx context.Context, items []ItemView) {
	if s == nil || len(items) == 0 {
		return
	}
	// 1. Choice cards linked to a work_item_comments row with source_node_id.
	commentIdxByID := make(map[string][]int)
	commentIDs := make([]string, 0)
	for i := range items {
		if items[i].Kind != KindChoice || len(items[i].Payload) == 0 {
			continue
		}
		var cp struct {
			CommentID string `json:"comment_id"`
		}
		if json.Unmarshal(items[i].Payload, &cp) == nil {
			cid := strings.TrimSpace(cp.CommentID)
			if cid != "" {
				if _, seen := commentIdxByID[cid]; !seen {
					commentIDs = append(commentIDs, cid)
				}
				commentIdxByID[cid] = append(commentIdxByID[cid], i)
			}
		}
	}
	if len(commentIDs) > 0 {
		type commentSrcRow struct {
			ID           string  `gorm:"column:id"`
			SourceNodeID *string `gorm:"column:source_node_id"`
		}
		var cRows []commentSrcRow
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.WorkItemComment{}).
			Select("id, source_node_id").
			Where("id IN ? AND source_node_id IS NOT NULL AND source_node_id != ''", commentIDs).
			Find(&cRows).Error; err == nil && len(cRows) > 0 {
			nodeIDs := make([]string, 0, len(cRows))
			nodeByComment := make(map[string]string, len(cRows))
			for _, cr := range cRows {
				if cr.SourceNodeID != nil && strings.TrimSpace(*cr.SourceNodeID) != "" {
					nid := strings.TrimSpace(*cr.SourceNodeID)
					nodeByComment[cr.ID] = nid
					nodeIDs = append(nodeIDs, nid)
				}
			}
			if len(nodeIDs) > 0 {
				type nodeSeqRow struct {
					NodeID    string `gorm:"column:node_id"`
					SessionID string `gorm:"column:session_id"`
					Seq       int64  `gorm:"column:seq"`
				}
				var nRows []nodeSeqRow
				if err := s.db.ReaderDB.WithContext(ctx).
					Model(&model.SessionNode{}).
					Select("node_id, session_id, seq").
					Where("node_id IN ? AND is_on_active_branch = 1", nodeIDs).
					Find(&nRows).Error; err == nil {
					nodeByID := make(map[string]nodeSeqRow, len(nRows))
					for _, nr := range nRows {
						nodeByID[nr.NodeID] = nr
					}
					for cid, nid := range nodeByComment {
						if nr, ok := nodeByID[nid]; ok {
							for _, idx := range commentIdxByID[cid] {
								if items[idx].SessionID != nil {
									wantSID := strings.TrimSpace(*items[idx].SessionID)
									if wantSID != "" && nr.SessionID != wantSID {
										continue
									}
								}
								v := nr.Seq
								items[idx].SourceNodeSeq = &v
							}
						}
					}
				}
			}
		}
	}

	// 2. Remaining items with (session_id, run_id) -> MAX(seq) for that run.
	runIDSet := make(map[string]struct{})
	for i := range items {
		if items[i].SourceNodeSeq != nil || items[i].SessionID == nil || items[i].RunID == nil {
			continue
		}
		if strings.TrimSpace(*items[i].SessionID) != "" && strings.TrimSpace(*items[i].RunID) != "" {
			runIDSet[strings.TrimSpace(*items[i].RunID)] = struct{}{}
		}
	}
	if len(runIDSet) > 0 {
		runIDs := make([]string, 0, len(runIDSet))
		for rid := range runIDSet {
			runIDs = append(runIDs, rid)
		}
		type runSeqRow struct {
			SessionID string `gorm:"column:session_id"`
			RunID     string `gorm:"column:run_id"`
			MaxSeq    int64  `gorm:"column:max_seq"`
		}
		var rRows []runSeqRow
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.SessionNode{}).
			Select("session_id, run_id, MAX(seq) AS max_seq").
			Where("run_id IN ? AND is_on_active_branch = 1", runIDs).
			Group("session_id, run_id").
			Find(&rRows).Error; err == nil && len(rRows) > 0 {
			type srKey struct{ sid, rid string }
			seqByRun := make(map[srKey]int64, len(rRows))
			for _, rr := range rRows {
				seqByRun[srKey{sid: rr.SessionID, rid: rr.RunID}] = rr.MaxSeq
			}
			for i := range items {
				if items[i].SourceNodeSeq != nil || items[i].SessionID == nil || items[i].RunID == nil {
					continue
				}
				key := srKey{sid: strings.TrimSpace(*items[i].SessionID), rid: strings.TrimSpace(*items[i].RunID)}
				if seq, ok := seqByRun[key]; ok {
					v := seq
					items[i].SourceNodeSeq = &v
				}
			}
		}
	}

	// 3. Fallback for remaining session-bound items without run_id anchor:
	//    use the latest active-branch seq in that session.
	sessIDSet := make(map[string]struct{})
	for i := range items {
		if items[i].SourceNodeSeq != nil || items[i].SessionID == nil {
			continue
		}
		if sid := strings.TrimSpace(*items[i].SessionID); sid != "" {
			sessIDSet[sid] = struct{}{}
		}
	}
	if len(sessIDSet) > 0 {
		sessIDs := make([]string, 0, len(sessIDSet))
		for sid := range sessIDSet {
			sessIDs = append(sessIDs, sid)
		}
		type sessSeqRow struct {
			SessionID string `gorm:"column:session_id"`
			MaxSeq    int64  `gorm:"column:max_seq"`
		}
		var sRows []sessSeqRow
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.SessionNode{}).
			Select("session_id, MAX(seq) AS max_seq").
			Where("session_id IN ? AND is_on_active_branch = 1", sessIDs).
			Group("session_id").
			Find(&sRows).Error; err == nil && len(sRows) > 0 {
			seqBySess := make(map[string]int64, len(sRows))
			for _, sr := range sRows {
				seqBySess[sr.SessionID] = sr.MaxSeq
			}
			for i := range items {
				if items[i].SourceNodeSeq != nil || items[i].SessionID == nil {
					continue
				}
				if seq, ok := seqBySess[strings.TrimSpace(*items[i].SessionID)]; ok {
					v := seq
					items[i].SourceNodeSeq = &v
				}
			}
		}
	}
}

// Resolve atomically verifies pending state, expiry, optimistic lock revision,
// stored args_hash integrity, optional caller expected_args_hash, and kind-specific
// resolution payload before committing state + atomic change_events Outbox.
func (s *Service) Resolve(ctx context.Context, itemID string, in ResolveInput) (*ResolutionResult, error) {
	decidedVia := strings.TrimSpace(in.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}
	nowTime := s.db.Now()
	nowISO := dal.FormatISO(nowTime)

	var (
		result      *ResolutionResult
		expiredItem bool
	)
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
			}
			return nil, err
		}
		if row.State != string(StatePending) {
			return nil, errno.CollabAlreadyResolved.WithMessage(
				fmt.Sprintf("Inbox item %q is already in terminal state %q.", row.ID, row.State),
			)
		}
		if s.isExpired(ctx, row, nowTime) {
			expiredItem = true
			return nil, errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Inbox item %q has expired.", row.ID))
		}
		if in.ExpectedRevision != nil && row.Revision != *in.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(
				fmt.Sprintf("Inbox item %q revision mismatch: expected %d, current %d.", row.ID, *in.ExpectedRevision, row.Revision),
			)
		}

		newState, outVal, normalizedRes, err := verifyHashesAndResolution(row, in)
		if err != nil {
			return nil, err
		}

		nextRev := row.Revision + 1
		upd, err := tx.InboxItem.WithContext(ctx).
			Where(
				tx.InboxItem.ID.Eq(itemID),
				tx.InboxItem.State.Eq(string(StatePending)),
				tx.InboxItem.Revision.Eq(row.Revision),
			).
			UpdateSimple(
				tx.InboxItem.State.Value(string(newState)),
				tx.InboxItem.ResolutionJSON.Value(string(normalizedRes)),
				tx.InboxItem.DecidedVia.Value(decidedVia),
				tx.InboxItem.ResolvedAt.Value(nowISO),
				tx.InboxItem.Revision.Value(nextRev),
			)
		if err != nil {
			return nil, err
		}
		if upd.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on inbox item %q.", itemID))
		}
		if row.Kind == string(KindChoice) {
			targetAskState := "voided"
			if newState == StateResolved {
				targetAskState = "answered"
			}
			if _, syncErr := s.syncLinkedChoiceAskStateInTx(ctx, tx, row, targetAskState); syncErr != nil {
				return nil, syncErr
			}
		}
		updated, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
		if err != nil {
			return nil, err
		}
		result = &ResolutionResult{
			Item:       RowToView(updated),
			Outcome:    outVal,
			Resolution: normalizedRes,
		}
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: itemID,
			Scope:    outboxScope(updated.BotID, updated.SessionID),
			Revision: &nextRev,
			Patch:    StatePatch{State: newState, Outcome: outVal, DecidedVia: decidedVia},
		}}, nil
	})
	if err != nil {
		if expiredItem {
			if expErr := s.expireSingleIfPending(ctx, itemID, nowISO); expErr != nil {
				s.logger.WarnContext(ctx, "inbox: failed to persist lazy expiry transition",
					"item_id", itemID, "error", expErr)
			}
		}
		return nil, err
	}
	return result, nil
}

// SoulEditTxApplier provides per-Bot locked disk snapshot, atomic write, and
// rollback hooks invoked by ResolveSoulEdit around its single SQLite WriteTx.
// Keeping the signature pure-stdlib avoids package cycles with bot/memory.
type SoulEditTxApplier interface {
	// LockBotSoul acquires the per-Bot SOUL mutex and returns its unlock func.
	LockBotSoul(botID string) func()
	// SnapshotSoulLocked reads current SOUL.md bytes, existence, SHA-256, and
	// ETag while the caller holds LockBotSoul(botID).
	SnapshotSoulLocked(botID string) (oldBytes []byte, existed bool, currentSHA, currentETag string, err error)
	// WriteSoulDiskLocked atomically writes content to SOUL.md while the caller
	// holds LockBotSoul(botID) and returns the resulting ETag and SHA-256.
	WriteSoulDiskLocked(botID string, content []byte) (newETag, newSHA string, err error)
	// RestoreSoulDiskLocked restores SOUL.md to its pre-transaction disk state
	// when SQLite commit fails after WriteSoulDiskLocked succeeded.
	RestoreSoulDiskLocked(botID string, prevBytes []byte, existed bool) error
}

// MemoryCandidateTxApplier provides per-Bot/per-Project locked disk mutation,
// FTS5 + memory_generation updates, and byte-for-byte rollback hooks invoked by
// ResolveMemoryCandidate around its single SQLite WriteTx.
type MemoryCandidateTxApplier interface {
	LockMemoryCandidate(botID, projectID string) func()
	ValidateCandidateContent(topicName, description, body string) error
	ApplyMemoryCandidateAcceptLocked(
		ctx context.Context,
		tx *query.Query,
		spec MemoryCandidateCommitSpec,
	) (events []dal.OutboxEvent, rollbackDisk func(), err error)
	ApplyMemoryCandidateRejectLocked(
		botID, topicName string,
	) (rollbackDisk func(), err error)
	// NotifyMemoryCandidateCommitted is invoked strictly after WriteTx commits
	// and all memory/inbox locks are released.
	NotifyMemoryCandidateCommitted(scope, scopeID string)
}

// ResolveMemoryCandidate atomically validates and resolves a pending
// kind="memory_candidate" Inbox item with zero TOCTOU window between
// inbox_items state, target Bot/Project memory/<topic>.md, derived MEMORY.md,
// SQLite FTS5 tables, bots.memory_generation, and inferred/<topic>.md cleanup:
//   - Acquires s.soulMu and target Bot (+ Project) memory locks outside WriteTx.
//   - On accept / edit_accept: performs CAS on inbox_items, writes memory/<topic>.md
//     with source="owner" & status="active", rebuilds MEMORY.md, updates FTS5 &
//     memory_generation inside tx, removes inferred/<topic>.md, and emits both
//     memory and inbox Outbox SSE events; rolls back disk byte-for-byte on tx error.
//   - On reject: marks the card rejected and removes inferred/<topic>.md draft.
func (s *Service) ResolveMemoryCandidate(
	ctx context.Context,
	itemID string,
	in ResolveInput,
	applier MemoryCandidateTxApplier,
) (*ResolutionResult, error) {
	decidedVia := strings.TrimSpace(in.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}
	nowTime := s.db.Now()
	nowISO := dal.FormatISO(nowTime)

	var (
		result           *ResolutionResult
		expiredItem      bool
		txErr            error
		committedScope   string
		committedScopeID string
	)

	func() {
		s.soulMu.Lock()
		defer s.soulMu.Unlock()

		preRow, preErr := s.db.ReaderQuery.InboxItem.WithContext(ctx).
			Select(s.db.ReaderQuery.InboxItem.BotID, s.db.ReaderQuery.InboxItem.Kind, s.db.ReaderQuery.InboxItem.PayloadJSON).
			Where(s.db.ReaderQuery.InboxItem.ID.Eq(itemID)).
			First()
		if preErr != nil {
			if errors.Is(preErr, gorm.ErrRecordNotFound) {
				txErr = errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
				return
			}
			txErr = preErr
			return
		}
		if Kind(preRow.Kind) != KindMemoryCandidate {
			txErr = errno.ValidationError.WithMessage(
				fmt.Sprintf("Inbox item %q has kind %q, expected %q.", itemID, preRow.Kind, KindMemoryCandidate),
			)
			return
		}
		lockedBotID := strings.TrimSpace(preRow.BotID)
		if lockedBotID == "" {
			txErr = errno.ValidationError.WithMessage(fmt.Sprintf("Inbox item %q is missing bot_id.", itemID))
			return
		}
		var prePayload MemoryCandidatePayload
		_ = json.Unmarshal(parseStoredJSONObject(preRow.PayloadJSON), &prePayload)
		lockedProjID := ""
		if prePayload.ProjectID != nil {
			lockedProjID = strings.TrimSpace(*prePayload.ProjectID)
		}

		if applier != nil {
			unlockMem := applier.LockMemoryCandidate(lockedBotID, lockedProjID)
			defer unlockMem()
		}

		var rollbackDisk func()
		txErr = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
				}
				return nil, err
			}
			if Kind(row.Kind) != KindMemoryCandidate {
				return nil, errno.ValidationError.WithMessage(
					fmt.Sprintf("Inbox item %q has kind %q, expected %q.", row.ID, row.Kind, KindMemoryCandidate),
				)
			}
			if row.State != string(StatePending) {
				return nil, errno.CollabAlreadyResolved.WithMessage(
					fmt.Sprintf("Inbox item %q is already in terminal state %q.", row.ID, row.State),
				)
			}
			if s.isExpired(ctx, row, nowTime) {
				expiredItem = true
				return nil, errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Inbox item %q has expired.", row.ID))
			}
			if in.ExpectedRevision != nil && row.Revision != *in.ExpectedRevision {
				return nil, errno.RevisionConflict.WithMessage(
					fmt.Sprintf("Inbox item %q revision mismatch: expected %d, current %d.", row.ID, *in.ExpectedRevision, row.Revision),
				)
			}

			resolvedState, outVal, normalizedRes, vErr := verifyHashesAndResolution(row, in)
			if vErr != nil {
				return nil, vErr
			}
			var decodedPayload MemoryCandidatePayload
			if uErr := json.Unmarshal(parseStoredJSONObject(row.PayloadJSON), &decodedPayload); uErr != nil {
				return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Corrupted memory_candidate payload: %v", uErr))
			}
			rowBotID := strings.TrimSpace(row.BotID)
			if payloadBotID := strings.TrimSpace(decodedPayload.BotID); payloadBotID != "" && payloadBotID != rowBotID {
				return nil, errno.AuthForbidden.WithMessage(
					fmt.Sprintf("memory_candidate payload bot_id %q does not match inbox item bot_id %q.", payloadBotID, rowBotID),
				)
			}
			if rowBotID == "" || rowBotID != lockedBotID {
				return nil, errno.Conflict.WithMessage(
					fmt.Sprintf("Inbox item %q bot ownership changed concurrently during memory_candidate resolution.", row.ID),
				)
			}
			rowProjID := ""
			if decodedPayload.ProjectID != nil {
				rowProjID = strings.TrimSpace(*decodedPayload.ProjectID)
			}
			if rowProjID != lockedProjID {
				return nil, errno.Conflict.WithMessage(
					fmt.Sprintf("Inbox item %q project target changed concurrently during memory_candidate resolution.", row.ID),
				)
			}

			var decodedRes memoryCandidateResolutionNormalized
			if uErr := json.Unmarshal(normalizedRes, &decodedRes); uErr != nil {
				return nil, uErr
			}

			finalBody := decodedPayload.ProposedDiff
			if decodedRes.Action == "edit_accept" && decodedRes.EditedBody != nil {
				finalBody = *decodedRes.EditedBody
			}
			desc := strings.TrimSpace(decodedPayload.Description)
			if desc == "" {
				desc = strings.TrimSpace(row.Summary)
			}
			if resolvedState == StateResolved && applier != nil {
				if valErr := applier.ValidateCandidateContent(decodedPayload.TopicName, desc, finalBody); valErr != nil {
					return nil, valErr
				}
			}

			nextRev := row.Revision + 1
			upd, uErr := tx.InboxItem.WithContext(ctx).
				Where(
					tx.InboxItem.ID.Eq(itemID),
					tx.InboxItem.Kind.Eq(string(KindMemoryCandidate)),
					tx.InboxItem.State.Eq(string(StatePending)),
					tx.InboxItem.Revision.Eq(row.Revision),
				).
				UpdateSimple(
					tx.InboxItem.State.Value(string(resolvedState)),
					tx.InboxItem.ResolutionJSON.Value(string(normalizedRes)),
					tx.InboxItem.DecidedVia.Value(decidedVia),
					tx.InboxItem.ResolvedAt.Value(nowISO),
					tx.InboxItem.Revision.Value(nextRev),
				)
			if uErr != nil {
				return nil, uErr
			}
			if upd.RowsAffected == 0 {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on inbox item %q.", itemID))
			}

			var events []dal.OutboxEvent
			if applier != nil {
				if resolvedState == StateResolved {
					memEvents, rbFn, appErr := applier.ApplyMemoryCandidateAcceptLocked(ctx, tx, MemoryCandidateCommitSpec{
						BotID:       rowBotID,
						Scope:       decodedPayload.Scope,
						ProjectID:   rowProjID,
						TopicName:   decodedPayload.TopicName,
						MemoryType:  decodedPayload.MemoryType,
						Description: desc,
						Body:        finalBody,
						NowISO:      nowISO,
					})
					if appErr != nil {
						return nil, appErr
					}
					rollbackDisk = rbFn
					events = append(events, memEvents...)
					if strings.EqualFold(strings.TrimSpace(decodedPayload.Scope), "project") && rowProjID != "" {
						committedScope = "project"
						committedScopeID = rowProjID
					} else {
						committedScope = "bot"
						committedScopeID = rowBotID
					}
				} else {
					rbFn, rejErr := applier.ApplyMemoryCandidateRejectLocked(rowBotID, decodedPayload.TopicName)
					if rejErr != nil {
						return nil, rejErr
					}
					rollbackDisk = rbFn
				}
			}

			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: itemID,
				Scope:    outboxScope(row.BotID, row.SessionID),
				Revision: &nextRev,
				Patch:    StatePatch{State: resolvedState, Outcome: outVal, DecidedVia: decidedVia},
			})

			updated, fErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
			if fErr != nil {
				return nil, fErr
			}
			result = &ResolutionResult{
				Item:       RowToView(updated),
				Outcome:    outVal,
				Resolution: normalizedRes,
			}
			return events, nil
		})

		if txErr != nil && rollbackDisk != nil {
			rollbackDisk()
		}
	}()

	if txErr != nil {
		if expiredItem {
			if expErr := s.expireSingleIfPending(ctx, itemID, nowISO); expErr != nil {
				s.logger.WarnContext(ctx, "inbox: failed to persist lazy expiry transition for memory_candidate",
					"item_id", itemID, "error", expErr)
			}
		}
		return nil, txErr
	}
	if applier != nil && committedScope != "" && committedScopeID != "" {
		applier.NotifyMemoryCandidateCommitted(committedScope, committedScopeID)
	}
	return result, nil
}

type soulProposalResolvedNoticeMeta struct {
	InboxItemID    string  `json:"inbox_item_id"`
	BotID          string  `json:"bot_id"`
	BotName        string  `json:"bot_name"`
	Status         string  `json:"status"`
	BaseSHA256     string  `json:"base_sha256"`
	ProposedSHA256 string  `json:"proposed_sha256"`
	NewSHA256      *string `json:"new_sha256,omitempty"`
	Note           *string `json:"note,omitempty"`
	ResolvedAt     string  `json:"resolved_at"`
}

// ResolveSoulEdit atomically validates and resolves a pending kind="soul_edit"
// Inbox item with zero TOCTOU window between inbox_items state, bots.soul_revision,
// and on-disk SOUL.md:
//   - Acquires s.soulMu and the per-Bot SOUL lock before starting WriteTx.
//   - Inside a single SQLite WriteTx, verifies state=="pending", expiry,
//     expected_revision, args_hash integrity, and (on approval) base_sha256 /
//     base_revision against both disk and bots.soul_revision.
//   - Claims inbox_items and updates bots.soul_revision via CAS WHERE clauses
//     BEFORE writing SOUL.md to disk; if disk write fails, the transaction rolls
//     back cleanly; if SQLite commit fails after disk write, SOUL.md is restored
//     byte-for-byte from the pre-transaction snapshot.
func (s *Service) ResolveSoulEdit(
	ctx context.Context,
	itemID string,
	in ResolveInput,
	applier SoulEditTxApplier,
) (*ResolutionResult, error) {
	decidedVia := strings.TrimSpace(in.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}
	nowTime := s.db.Now()
	nowISO := dal.FormatISO(nowTime)

	var (
		result      *ResolutionResult
		payload     SoulEditPayload
		parsedRes   soulEditResolutionNormalized
		newState    State
		newSHA      *string
		expiredItem bool
		txErr       error
	)

	func() {
		s.soulMu.Lock()
		defer s.soulMu.Unlock()

		// Pre-read bot_id and kind to acquire the per-Bot disk mutex outside
		// WriteTx so the canonical lock hierarchy (soulMu -> botSoulLock -> WriteTx)
		// always holds. Any lookup failure fails closed rather than writing unlocked.
		preRow, preErr := s.db.ReaderQuery.InboxItem.WithContext(ctx).
			Select(s.db.ReaderQuery.InboxItem.BotID, s.db.ReaderQuery.InboxItem.Kind).
			Where(s.db.ReaderQuery.InboxItem.ID.Eq(itemID)).
			First()
		if preErr != nil {
			if errors.Is(preErr, gorm.ErrRecordNotFound) {
				txErr = errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
				return
			}
			txErr = preErr
			return
		}
		if Kind(preRow.Kind) != KindSoulEdit {
			txErr = errno.ValidationError.WithMessage(
				fmt.Sprintf("Inbox item %q has kind %q, expected %q.", itemID, preRow.Kind, KindSoulEdit),
			)
			return
		}
		lockedBotID := strings.TrimSpace(preRow.BotID)
		if lockedBotID == "" {
			txErr = errno.ValidationError.WithMessage(fmt.Sprintf("Inbox item %q is missing bot_id.", itemID))
			return
		}
		if applier != nil {
			unlockBot := applier.LockBotSoul(lockedBotID)
			defer unlockBot()
		}

		var (
			diskWritten bool
			snapBotID   string
			snapBytes   []byte
			snapExisted bool
		)

		txErr = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
				}
				return nil, err
			}
			if Kind(row.Kind) != KindSoulEdit {
				return nil, errno.ValidationError.WithMessage(
					fmt.Sprintf("Inbox item %q has kind %q, expected %q.", row.ID, row.Kind, KindSoulEdit),
				)
			}
			if row.State != string(StatePending) {
				return nil, errno.CollabAlreadyResolved.WithMessage(
					fmt.Sprintf("Inbox item %q is already in terminal state %q.", row.ID, row.State),
				)
			}
			if s.isExpired(ctx, row, nowTime) {
				expiredItem = true
				return nil, errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Inbox item %q has expired.", row.ID))
			}
			if in.ExpectedRevision != nil && row.Revision != *in.ExpectedRevision {
				return nil, errno.RevisionConflict.WithMessage(
					fmt.Sprintf("Inbox item %q revision mismatch: expected %d, current %d.", row.ID, *in.ExpectedRevision, row.Revision),
				)
			}

			resolvedState, outVal, normalizedRes, vErr := verifyHashesAndResolution(row, in)
			if vErr != nil {
				return nil, vErr
			}
			var decodedPayload SoulEditPayload
			if uErr := json.Unmarshal(parseStoredJSONObject(row.PayloadJSON), &decodedPayload); uErr != nil {
				return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Corrupted soul_edit payload: %v", uErr))
			}
			rowBotID := strings.TrimSpace(row.BotID)
			if payloadBotID := strings.TrimSpace(decodedPayload.BotID); payloadBotID != "" && payloadBotID != rowBotID {
				return nil, errno.AuthForbidden.WithMessage(
					fmt.Sprintf("soul_edit payload bot_id %q does not match inbox item bot_id %q.", payloadBotID, rowBotID),
				)
			}
			if rowBotID == "" || rowBotID != lockedBotID {
				return nil, errno.Conflict.WithMessage(
					fmt.Sprintf("Inbox item %q bot ownership changed concurrently during SOUL.md resolution.", row.ID),
				)
			}
			var decodedRes soulEditResolutionNormalized
			if uErr := json.Unmarshal(normalizedRes, &decodedRes); uErr != nil {
				return nil, uErr
			}

			events := make([]dal.OutboxEvent, 0, 2)
			var appliedNewSHA *string

			if resolvedState == StateResolved {
				if applier == nil {
					return nil, errno.ServiceUnavailable.WithMessage("SOUL.md persistence service is not configured.")
				}
				targetBotID := lockedBotID
				botRow, bErr := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(targetBotID)).First()
				if bErr != nil {
					if errors.Is(bErr, gorm.ErrRecordNotFound) {
						return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", targetBotID))
					}
					return nil, bErr
				}
				oldBytes, existed, curSHA, curETag, snapErr := applier.SnapshotSoulLocked(targetBotID)
				if snapErr != nil {
					return nil, snapErr
				}
				wantSHA := strings.TrimSpace(decodedPayload.BaseSHA256)
				wantRev := strings.TrimSpace(decodedPayload.BaseRevision)
				if !decodedRes.Force {
					if wantSHA != "" && curSHA != wantSHA {
						return nil, errno.RevisionConflict.WithMessage(
							fmt.Sprintf("SOUL.md changed since proposal (expected base_sha256 %q, current %q).", wantSHA, curSHA),
						).WithDetails(map[string]string{
							"expected_sha256": wantSHA,
							"current_sha256":  curSHA,
						})
					}
					if wantRev != "" && botRow.SoulRevision != wantRev && curETag != wantRev {
						return nil, errno.RevisionConflict.WithMessage(
							fmt.Sprintf("SOUL.md revision changed since proposal (expected %q, current %q).", wantRev, botRow.SoulRevision),
						).WithDetails(map[string]string{
							"expected_revision": wantRev,
							"current_revision":  botRow.SoulRevision,
						})
					}
				}

				// WriteDisk computes canonical ETag/SHA256 AFTER both SQLite CAS
				// guards below succeed so a cancelled/expired/stale proposal can
				// never overwrite SOUL.md on disk.
				proposedBytes := []byte(decodedPayload.ProposedContent)
				proposedSHA := strings.TrimSpace(decodedPayload.ProposedSHA256)
				if proposedSHA != "" {
					sVal := proposedSHA
					appliedNewSHA = &sVal
					decodedRes.NewSHA256 = appliedNewSHA
					if enriched, mErr := MarshalCanonicalJSON(decodedRes); mErr == nil {
						normalizedRes = json.RawMessage(enriched)
					}
				}

				nextRev := row.Revision + 1
				upd, uErr := tx.InboxItem.WithContext(ctx).
					Where(
						tx.InboxItem.ID.Eq(itemID),
						tx.InboxItem.Kind.Eq(string(KindSoulEdit)),
						tx.InboxItem.State.Eq(string(StatePending)),
						tx.InboxItem.Revision.Eq(row.Revision),
					).
					UpdateSimple(
						tx.InboxItem.State.Value(string(resolvedState)),
						tx.InboxItem.ResolutionJSON.Value(string(normalizedRes)),
						tx.InboxItem.DecidedVia.Value(decidedVia),
						tx.InboxItem.ResolvedAt.Value(nowISO),
						tx.InboxItem.Revision.Value(nextRev),
					)
				if uErr != nil {
					return nil, uErr
				}
				if upd.RowsAffected == 0 {
					return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on inbox item %q.", itemID))
				}

				newETag, writtenSHA, wErr := applier.WriteSoulDiskLocked(targetBotID, proposedBytes)
				if wErr != nil {
					return nil, wErr
				}
				diskWritten = true
				snapBotID = targetBotID
				snapBytes = oldBytes
				snapExisted = existed

				if strings.TrimSpace(writtenSHA) != "" && (appliedNewSHA == nil || *appliedNewSHA != writtenSHA) {
					sVal := strings.TrimSpace(writtenSHA)
					appliedNewSHA = &sVal
					decodedRes.NewSHA256 = appliedNewSHA
					if enriched, mErr := MarshalCanonicalJSON(decodedRes); mErr == nil {
						normalizedRes = json.RawMessage(enriched)
						if _, rErr := tx.InboxItem.WithContext(ctx).
							Where(tx.InboxItem.ID.Eq(itemID)).
							Update(tx.InboxItem.ResolutionJSON, string(normalizedRes)); rErr != nil {
							return nil, rErr
						}
					}
				}

				nextBotRev := botRow.Revision + 1
				botUpd, bUpdErr := tx.Bot.WithContext(ctx).
					Where(tx.Bot.ID.Eq(targetBotID), tx.Bot.Revision.Eq(botRow.Revision)).
					UpdateSimple(
						tx.Bot.SoulRevision.Value(newETag),
						tx.Bot.Revision.Value(nextBotRev),
						tx.Bot.UpdatedAt.Value(nowISO),
					)
				if bUpdErr != nil {
					return nil, bUpdErr
				}
				if botUpd.RowsAffected == 0 {
					return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", targetBotID))
				}

				events = append(events, dal.OutboxEvent{
					Entity:   "bot",
					Action:   dal.ChangeActionUpdated,
					EntityID: targetBotID,
					Scope:    map[string]string{"bot_id": targetBotID},
					Revision: &nextBotRev,
					Patch: struct {
						SoulRevision string `json:"soul_revision"`
						ETag         string `json:"etag"`
					}{SoulRevision: newETag, ETag: newETag},
				})
				events = append(events, dal.OutboxEvent{
					Entity:   "inbox",
					Action:   dal.ChangeActionStateChanged,
					EntityID: itemID,
					Scope:    outboxScope(row.BotID, row.SessionID),
					Revision: &nextRev,
					Patch:    StatePatch{State: resolvedState, Outcome: outVal, DecidedVia: decidedVia},
				})
			} else {
				nextRev := row.Revision + 1
				upd, uErr := tx.InboxItem.WithContext(ctx).
					Where(
						tx.InboxItem.ID.Eq(itemID),
						tx.InboxItem.Kind.Eq(string(KindSoulEdit)),
						tx.InboxItem.State.Eq(string(StatePending)),
						tx.InboxItem.Revision.Eq(row.Revision),
					).
					UpdateSimple(
						tx.InboxItem.State.Value(string(resolvedState)),
						tx.InboxItem.ResolutionJSON.Value(string(normalizedRes)),
						tx.InboxItem.DecidedVia.Value(decidedVia),
						tx.InboxItem.ResolvedAt.Value(nowISO),
						tx.InboxItem.Revision.Value(nextRev),
					)
				if uErr != nil {
					return nil, uErr
				}
				if upd.RowsAffected == 0 {
					return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on inbox item %q.", itemID))
				}
				events = append(events, dal.OutboxEvent{
					Entity:   "inbox",
					Action:   dal.ChangeActionStateChanged,
					EntityID: itemID,
					Scope:    outboxScope(row.BotID, row.SessionID),
					Revision: &nextRev,
					Patch:    StatePatch{State: resolvedState, Outcome: outVal, DecidedVia: decidedVia},
				})
			}

			updated, fErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
			if fErr != nil {
				return nil, fErr
			}
			result = &ResolutionResult{
				Item:       RowToView(updated),
				Outcome:    outVal,
				Resolution: normalizedRes,
			}
			payload = decodedPayload
			parsedRes = decodedRes
			newState = resolvedState
			newSHA = appliedNewSHA
			return events, nil
		})

		if txErr != nil && diskWritten && applier != nil {
			if restoreErr := applier.RestoreSoulDiskLocked(snapBotID, snapBytes, snapExisted); restoreErr != nil {
				s.logger.ErrorContext(ctx, "inbox: failed to roll back SOUL.md disk write after WriteTx failure",
					"item_id", itemID, "bot_id", snapBotID, "error", restoreErr)
			}
		}
	}()

	if txErr != nil {
		if expiredItem {
			if expErr := s.expireSingleIfPending(ctx, itemID, nowISO); expErr != nil {
				s.logger.WarnContext(ctx, "inbox: failed to persist lazy expiry transition for soul_edit",
					"item_id", itemID, "error", expErr)
			}
		}
		return nil, txErr
	}

	noticeStatus := "rejected"
	noticeText := fmt.Sprintf("Rejected SOUL.md edit proposal for %s.", payload.BotName)
	if newState == StateResolved {
		noticeStatus = "approved"
		noticeText = fmt.Sprintf("Approved and applied SOUL.md edit proposal for %s.", payload.BotName)
	}
	if result.Item.SessionID != nil && strings.TrimSpace(*result.Item.SessionID) != "" {
		if _, _, nErr := s.EmitNotice(ctx, *result.Item.SessionID, SoulProposalResolvedNoticeCode, noticeText, soulProposalResolvedNoticeMeta{
			InboxItemID:    itemID,
			BotID:          payload.BotID,
			BotName:        payload.BotName,
			Status:         noticeStatus,
			BaseSHA256:     payload.BaseSHA256,
			ProposedSHA256: payload.ProposedSHA256,
			NewSHA256:      newSHA,
			Note:           parsedRes.Note,
			ResolvedAt:     nowISO,
		}, nil); nErr != nil {
			s.logger.WarnContext(ctx, "inbox: failed to emit soul_edit resolved system.notice",
				"item_id", itemID, "session_id", *result.Item.SessionID, "error", nErr)
		}
	}
	return result, nil
}

// CancelSoulEdit atomically cancels a pending kind="soul_edit" proposal created
// by callerBotID, transitioning state to "cancelled" inside WriteTx with CAS,
// emitting a Global SSE Outbox event and session notice, and returning the
// committed ResolutionResult for inline waiter wakeup.
func (s *Service) CancelSoulEdit(
	ctx context.Context,
	itemID, callerBotID string,
	reason *string,
) (*SoulEditCancelResult, *ResolutionResult, error) {
	cleanID := strings.TrimSpace(itemID)
	if cleanID == "" {
		return nil, nil, errno.ValidationError.WithMessage("inbox_item_id is required.")
	}
	cleanReason := "cancelled_by_bot"
	var reasonOut *string
	if reason != nil && strings.TrimSpace(*reason) != "" {
		cleanReason = strings.TrimSpace(*reason)
		r := cleanReason
		reasonOut = &r
	}
	resBytes, err := MarshalCanonicalJSON(SystemDismissedResolution{
		Outcome: OutcomeDismissed,
		Reason:  cleanReason,
	})
	if err != nil {
		return nil, nil, err
	}
	resStr := string(resBytes)
	nowISO := s.db.NowISO()

	var (
		res       *ResolutionResult
		payload   SoulEditPayload
		sessionID *string
		botID     string
	)

	s.soulMu.Lock()
	txErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, rErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(cleanID)).First()
		if rErr != nil {
			if errors.Is(rErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("SOUL edit proposal %q was not found.", cleanID))
			}
			return nil, rErr
		}
		if Kind(row.Kind) != KindSoulEdit {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Inbox item %q is not a soul_edit proposal.", cleanID))
		}
		if callerBotID != "" && row.BotID != callerBotID {
			return nil, errno.AuthForbidden.WithMessage(fmt.Sprintf("Bot %q cannot cancel SOUL edit proposal %q belonging to another bot.", callerBotID, cleanID))
		}
		if row.State != string(StatePending) {
			return nil, errno.CollabAlreadyResolved.WithMessage(
				fmt.Sprintf("SOUL edit proposal %q is already in terminal state %q.", cleanID, row.State),
			)
		}

		nextRev := row.Revision + 1
		upd, uErr := tx.InboxItem.WithContext(ctx).
			Where(
				tx.InboxItem.ID.Eq(cleanID),
				tx.InboxItem.Kind.Eq(string(KindSoulEdit)),
				tx.InboxItem.State.Eq(string(StatePending)),
				tx.InboxItem.Revision.Eq(row.Revision),
			).
			UpdateSimple(
				tx.InboxItem.State.Value(string(StateCancelled)),
				tx.InboxItem.ResolutionJSON.Value(resStr),
				tx.InboxItem.DecidedVia.Value("agent_cli"),
				tx.InboxItem.ResolvedAt.Value(nowISO),
				tx.InboxItem.Revision.Value(nextRev),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Concurrent modification on SOUL edit proposal %q.", cleanID))
		}
		updated, fErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(cleanID)).First()
		if fErr != nil {
			return nil, fErr
		}
		_ = json.Unmarshal(parseStoredJSONObject(updated.PayloadJSON), &payload)
		botID = updated.BotID
		sessionID = updated.SessionID
		res = &ResolutionResult{
			Item:       RowToView(updated),
			Outcome:    OutcomeDismissed,
			Resolution: json.RawMessage(resBytes),
		}
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: cleanID,
			Scope:    outboxScope(updated.BotID, updated.SessionID),
			Revision: &nextRev,
			Patch:    StatePatch{State: StateCancelled, Outcome: OutcomeDismissed, DecidedVia: "agent_cli", Reason: cleanReason},
		}}, nil
	})
	s.soulMu.Unlock()
	if txErr != nil {
		return nil, nil, txErr
	}

	if sessionID != nil && strings.TrimSpace(*sessionID) != "" {
		botName := payload.BotName
		if botName == "" {
			botName = botID
		}
		if _, _, nErr := s.EmitNotice(ctx, *sessionID, SoulProposalResolvedNoticeCode,
			fmt.Sprintf("Cancelled SOUL.md edit proposal for %s.", botName),
			soulProposalResolvedNoticeMeta{
				InboxItemID:    cleanID,
				BotID:          botID,
				BotName:        botName,
				Status:         "cancelled",
				BaseSHA256:     payload.BaseSHA256,
				ProposedSHA256: payload.ProposedSHA256,
				Note:           reasonOut,
				ResolvedAt:     nowISO,
			}, nil); nErr != nil {
			s.logger.WarnContext(ctx, "inbox: failed to emit soul_edit cancelled system.notice",
				"item_id", cleanID, "session_id", *sessionID, "error", nErr)
		}
	}

	return &SoulEditCancelResult{
		InboxItemID: cleanID,
		State:       StateCancelled,
		BotID:       botID,
		Reason:      reasonOut,
		ResolvedAt:  &nowISO,
	}, res, nil
}

// ExpireDue transitions pending inbox items past their expires_at timestamp
// using RFC3339 time parsing (via dal.ParseISO) and atomic Outbox events.
// Acquires s.soulMu so expiry is strictly serialized with ResolveSoulEdit.
func (s *Service) ExpireDue(ctx context.Context, cutoff *time.Time) (int, error) {
	s.soulMu.Lock()
	defer s.soulMu.Unlock()

	nowTime := s.db.Now()
	if cutoff != nil {
		nowTime = cutoff.UTC()
	}
	nowISO := dal.FormatISO(nowTime)
	expired := 0

	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		pending, txErr := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.State.Eq(string(StatePending)), tx.InboxItem.ExpiresAt.IsNotNull()).
			Find()
		if txErr != nil {
			return nil, txErr
		}
		var events []dal.OutboxEvent
		for _, row := range pending {
			if !s.isExpired(ctx, row, nowTime) {
				continue
			}
			nextRev := row.Revision + 1
			if _, err := tx.InboxItem.WithContext(ctx).
				Where(tx.InboxItem.ID.Eq(row.ID), tx.InboxItem.State.Eq(string(StatePending))).
				UpdateSimple(
					tx.InboxItem.State.Value(string(StateExpired)),
					tx.InboxItem.ResolvedAt.Value(nowISO),
					tx.InboxItem.Revision.Value(nextRev),
				); err != nil {
				return nil, err
			}
			expired++
			if row.Kind == string(KindChoice) {
				if _, syncErr := s.syncLinkedChoiceAskStateInTx(ctx, tx, row, "voided"); syncErr != nil {
					return nil, syncErr
				}
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    outboxScope(row.BotID, row.SessionID),
				Revision: &nextRev,
				Patch:    StatePatch{State: StateExpired},
			})
		}
		return events, nil
	})
	return expired, err
}

// IgnorePendingForSession atomically transitions pending inbox items associated
// with sessionID (optionally filtered by runIDs) to state="ignored".
// Acquires s.soulMu so session-wide dismissal is strictly serialized with ResolveSoulEdit.
func (s *Service) IgnorePendingForSession(
	ctx context.Context,
	sessionID, reason string,
	runIDs []string,
) ([]ItemView, error) {
	s.soulMu.Lock()
	defer s.soulMu.Unlock()

	nowISO := s.db.NowISO()
	resBytes, err := MarshalCanonicalJSON(SystemDismissedResolution{
		Outcome: OutcomeDismissed,
		Reason:  reason,
	})
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	var updated []*model.InboxItem
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		q := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(StatePending)))
		if len(runIDs) > 0 {
			q = q.Where(tx.InboxItem.RunID.In(runIDs...))
		}
		rows, txErr := q.Find()
		if txErr != nil || len(rows) == 0 {
			return nil, txErr
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, row := range rows {
			nextRev := row.Revision + 1
			if _, err := tx.InboxItem.WithContext(ctx).
				Where(tx.InboxItem.ID.Eq(row.ID)).
				UpdateSimple(
					tx.InboxItem.State.Value(string(StateIgnored)),
					tx.InboxItem.ResolutionJSON.Value(resStr),
					tx.InboxItem.DecidedVia.Value("system"),
					tx.InboxItem.ResolvedAt.Value(nowISO),
					tx.InboxItem.Revision.Value(nextRev),
				); err != nil {
				return nil, err
			}
			via := "system"
			row.State = string(StateIgnored)
			row.ResolutionJSON = &resStr
			row.DecidedVia = &via
			row.ResolvedAt = &nowISO
			row.Revision = nextRev
			updated = append(updated, row)
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessionID},
				Revision: &nextRev,
				Patch:    StatePatch{State: StateIgnored, Reason: reason},
			})
			if row.Kind == string(KindChoice) {
				wiEvs, vErr := s.voidLinkedWorkItemAskOnDismissInTx(ctx, tx, row, reason, nowISO)
				if vErr != nil {
					return nil, vErr
				}
				events = append(events, wiEvs...)
			}
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	views := make([]ItemView, len(updated))
	for i, r := range updated {
		views[i] = RowToView(r)
	}
	return views, nil
}

func (s *Service) syncLinkedChoiceAskStateInTx(
	ctx context.Context,
	tx *query.Query,
	inboxRow *model.InboxItem,
	targetState string,
) (string, error) {
	var cp choicePayload
	if err := json.Unmarshal([]byte(inboxRow.PayloadJSON), &cp); err != nil {
		return "", nil
	}
	workItemID := ""
	if cp.WorkItemID != nil && *cp.WorkItemID != "" {
		workItemID = *cp.WorkItemID
	} else if cp.ItemID != nil && *cp.ItemID != "" {
		workItemID = *cp.ItemID
	}
	if workItemID == "" {
		link, lErr := tx.WorkItemLink.WithContext(ctx).
			Where(tx.WorkItemLink.InboxItemID.Eq(inboxRow.ID)).
			First()
		if lErr == nil && link != nil {
			workItemID = link.ItemID
		}
	}
	if workItemID == "" {
		return "", nil
	}

	askComments, err := tx.WorkItemComment.WithContext(ctx).
		Where(tx.WorkItemComment.ItemID.Eq(workItemID), tx.WorkItemComment.Kind.Eq("ask")).
		Find()
	if err != nil {
		return "", err
	}
	for _, cmt := range askComments {
		if cmt.AskJSON == nil || *cmt.AskJSON == "" {
			continue
		}
		var askObj autoBoundAskPayload
		if uErr := json.Unmarshal([]byte(*cmt.AskJSON), &askObj); uErr != nil {
			continue
		}
		if (askObj.InboxItemID == inboxRow.ID || (cp.CommentID != nil && *cp.CommentID == cmt.ID)) && askObj.State == "open" {
			askObj.State = targetState
			if updatedBytes, mErr := EncodeJSONNoEscape(askObj); mErr == nil {
				updatedStr := string(updatedBytes)
				if _, uErr := tx.WorkItemComment.WithContext(ctx).
					Where(tx.WorkItemComment.ID.Eq(cmt.ID)).
					Update(tx.WorkItemComment.AskJSON, updatedStr); uErr != nil {
					return "", uErr
				}
			}
		}
	}
	return workItemID, nil
}

func (s *Service) voidLinkedWorkItemAskOnDismissInTx(
	ctx context.Context,
	tx *query.Query,
	inboxRow *model.InboxItem,
	reason, nowISO string,
) ([]dal.OutboxEvent, error) {
	workItemID, err := s.syncLinkedChoiceAskStateInTx(ctx, tx, inboxRow, "voided")
	if err != nil || workItemID == "" {
		return nil, err
	}

	item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(workItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if item.Status != "needs_you" {
		return nil, nil
	}

	// Only transition out of needs_you when no other pending inbox items remain linked.
	links, err := tx.WorkItemLink.WithContext(ctx).
		Where(tx.WorkItemLink.ItemID.Eq(workItemID), tx.WorkItemLink.InboxItemID.IsNotNull()).
		Find()
	if err != nil {
		return nil, err
	}
	otherIDs := make([]string, 0, len(links))
	for _, l := range links {
		if l.InboxItemID != nil && *l.InboxItemID != "" && *l.InboxItemID != inboxRow.ID {
			otherIDs = append(otherIDs, *l.InboxItemID)
		}
	}
	if len(otherIDs) > 0 {
		cnt, cErr := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.ID.In(otherIDs...), tx.InboxItem.State.Eq(string(StatePending))).
			Count()
		if cErr != nil {
			return nil, cErr
		}
		if cnt > 0 {
			return nil, nil
		}
	}

	cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return nil, err
	}
	noteText := "Session reset; pending question voided."
	if strings.TrimSpace(reason) != "" {
		noteText = fmt.Sprintf("Pending question voided (%s).", strings.TrimSpace(reason))
	}
	if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID:              cid,
		ItemID:          workItemID,
		AuthorKind:      "system",
		Kind:            "status_change",
		Body:            noteText,
		AttachmentsJSON: "[]",
		CreatedAt:       nowISO,
	}); err != nil {
		return nil, err
	}

	nextRev := item.Revision + 1
	if _, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(workItemID)).
		UpdateSimple(
			tx.WorkItem.Status.Value("in_progress"),
			tx.WorkItem.ClosedAt.Null(),
			tx.WorkItem.Revision.Value(nextRev),
			tx.WorkItem.UpdatedAt.Value(nowISO),
		); err != nil {
		return nil, err
	}
	scope := map[string]string{"owner_bot_id": item.OwnerBotID}
	if item.SessionID != nil {
		scope["session_id"] = *item.SessionID
	}
	return []dal.OutboxEvent{{
		Entity:   "work_item",
		Action:   dal.ChangeActionStateChanged,
		EntityID: workItemID,
		Scope:    scope,
		Revision: &nextRev,
		Patch: struct {
			Status string `json:"status"`
			Title  string `json:"title"`
		}{Status: "in_progress", Title: item.Title},
	}}, nil
}

func (s *Service) expireSingleIfPending(ctx context.Context, itemID, nowISO string) error {
	s.soulMu.Lock()
	defer s.soulMu.Unlock()

	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if row.State != string(StatePending) {
			return nil, nil
		}
		nextRev := row.Revision + 1
		if _, err := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.ID.Eq(itemID), tx.InboxItem.State.Eq(string(StatePending))).
			UpdateSimple(
				tx.InboxItem.State.Value(string(StateExpired)),
				tx.InboxItem.ResolvedAt.Value(nowISO),
				tx.InboxItem.Revision.Value(nextRev),
			); err != nil {
			return nil, err
		}
		if row.Kind == string(KindChoice) {
			if _, syncErr := s.syncLinkedChoiceAskStateInTx(ctx, tx, row, "voided"); syncErr != nil {
				return nil, syncErr
			}
		}
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: itemID,
			Scope:    outboxScope(row.BotID, row.SessionID),
			Revision: &nextRev,
			Patch:    StatePatch{State: StateExpired},
		}}, nil
	})
}

func (s *Service) isExpired(ctx context.Context, row *model.InboxItem, now time.Time) bool {
	if row.ExpiresAt == nil || strings.TrimSpace(*row.ExpiresAt) == "" {
		return false
	}
	exp, err := dal.ParseISO(*row.ExpiresAt)
	if err != nil {
		s.logger.WarnContext(ctx, "inbox: malformed expires_at timestamp on inbox item",
			"item_id", row.ID, "expires_at", *row.ExpiresAt, "error", err)
		return false
	}
	return !exp.After(now.UTC())
}

func verifyHashesAndResolution(
	row *model.InboxItem,
	in ResolveInput,
) (State, ResolutionOutcome, json.RawMessage, error) {
	kind := Kind(row.Kind)
	storedPayload := parseStoredJSONObject(row.PayloadJSON)
	computedHash, err := ComputeArgsHash(kind, storedPayload)
	if err != nil {
		return "", "", nil, fmt.Errorf("recompute inbox args_hash: %w", err)
	}
	storedHash := ""
	if row.ArgsHash != nil {
		storedHash = *row.ArgsHash
	}
	if !VerifyArgsHash(storedHash, computedHash) {
		return "", "", nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Stored payload for inbox item %q failed args_hash integrity verification.", row.ID),
		).WithDetails(map[string]string{"reason": "stored_payload_tampered"})
	}

	newState, outcome, normalizedRes, err := ValidateAndNormalizeResolution(kind, storedPayload, in.Decision, in.Note)
	if err != nil {
		return "", "", nil, err
	}
	if in.RequireHighRiskHash && IsHighRiskKind(kind) &&
		(in.ExpectedArgsHash == nil || strings.TrimSpace(*in.ExpectedArgsHash) == "") {
		return "", "", nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("expected_args_hash is required when resolving high-risk inbox item of kind %q.", kind),
		)
	}
	if in.ExpectedArgsHash != nil && !VerifyArgsHash(storedHash, *in.ExpectedArgsHash) {
		return "", "", nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Caller expected_args_hash does not match inbox item %q.", row.ID),
		).WithDetails(map[string]string{"reason": "expected_args_hash_mismatch"})
	}
	return newState, outcome, normalizedRes, nil
}

func outboxScope(botID string, sessionID *string) map[string]string {
	scope := map[string]string{"bot_id": botID}
	if sessionID != nil {
		scope["session_id"] = *sessionID
	}
	return scope
}

func parseStoredJSONObject(raw string) json.RawMessage {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(trimmed)
}

// RowToView projects a database inbox_items row into its read-only API view.
func RowToView(row *model.InboxItem) ItemView {
	var resRaw json.RawMessage
	var outcome *ResolutionOutcome
	if row.ResolutionJSON != nil && *row.ResolutionJSON != "" {
		resRaw = parseStoredJSONObject(*row.ResolutionJSON)
		var meta struct {
			Outcome string `json:"outcome"`
		}
		if err := json.Unmarshal(resRaw, &meta); err != nil {
			slog.Warn("inbox: failed to decode stored resolution_json", "item_id", row.ID, "error", err)
		} else if meta.Outcome != "" {
			o := ResolutionOutcome(meta.Outcome)
			outcome = &o
		}
	}
	return ItemView{
		ID:         row.ID,
		Kind:       Kind(row.Kind),
		State:      State(row.State),
		Outcome:    outcome,
		BotID:      row.BotID,
		SessionID:  row.SessionID,
		RunID:      row.RunID,
		CallID:     row.CallID,
		Title:      row.Title,
		Summary:    row.Summary,
		Payload:    parseStoredJSONObject(row.PayloadJSON),
		ArgsHash:   row.ArgsHash,
		Resolution: resRaw,
		DecidedVia: row.DecidedVia,
		ExpiresAt:  row.ExpiresAt,
		Revision:   row.Revision,
		CreatedAt:  row.CreatedAt,
		ResolvedAt: row.ResolvedAt,
	}
}

// AskWaiterRegistry coordinates inline waiters for blocking ask and approval
// calls with POST /v1/inbox/:item_id/resolve so resolutions wake all active
// waiters for an inbox item immediately without leaking channels.
//
// Concurrency invariants:
//   - Multiple callers may concurrently wait on the same pending inboxItemID
//     (e.g., pending-card deduplication in automation gates). Each registration
//     is stored in a per-item channel set so registering a second waiter never
//     overwrites or strands an earlier waiter.
//   - RegisterWithCancel returns an idempotent unsubscribe closure that removes
//     only that caller's exact channel handle, preventing a timed-out or
//     cancelled caller from clobbering another live waiter on the same item.
//   - Notify fans out res non-blockingly to every registered channel for
//     inboxItemID and clears that item's bucket atomically under mu.
type AskWaiterRegistry struct {
	mu      sync.Mutex
	waiters map[string]map[chan *ResolutionResult]struct{}
}

// NewAskWaiterRegistry constructs an empty AskWaiterRegistry.
func NewAskWaiterRegistry() *AskWaiterRegistry {
	return &AskWaiterRegistry{
		waiters: make(map[string]map[chan *ResolutionResult]struct{}),
	}
}

// Register creates a buffered notification channel for inboxItemID and adds it
// to the item's active waiter set. Prefer RegisterWithCancel when multiple
// callers may share an inboxItemID so cleanup removes only the caller's handle.
func (r *AskWaiterRegistry) Register(inboxItemID string) <-chan *ResolutionResult {
	ch, _ := r.RegisterWithCancel(inboxItemID)
	return ch
}

// RegisterWithCancel creates a buffered notification channel for inboxItemID
// and returns both the receive-only channel and an idempotent cancel function
// that removes only this exact channel handle from the registry.
func (r *AskWaiterRegistry) RegisterWithCancel(inboxItemID string) (<-chan *ResolutionResult, func()) {
	ch := make(chan *ResolutionResult, 1)
	if r == nil {
		return ch, func() {}
	}
	r.mu.Lock()
	bucket, ok := r.waiters[inboxItemID]
	if !ok {
		bucket = make(map[chan *ResolutionResult]struct{}, 1)
		r.waiters[inboxItemID] = bucket
	}
	bucket[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.discardChan(inboxItemID, ch)
	}
}

func (r *AskWaiterRegistry) discardChan(inboxItemID string, ch chan *ResolutionResult) {
	if r == nil || ch == nil {
		return
	}
	r.mu.Lock()
	if bucket, ok := r.waiters[inboxItemID]; ok {
		delete(bucket, ch)
		if len(bucket) == 0 {
			delete(r.waiters, inboxItemID)
		}
	}
	r.mu.Unlock()
}

// Discard removes all pending waiter channels for inboxItemID.
func (r *AskWaiterRegistry) Discard(inboxItemID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.waiters, inboxItemID)
	r.mu.Unlock()
}

// Notify delivers res non-blockingly to every registered waiter channel for
// inboxItemID while holding r.mu and returns true when at least one inline
// waiter was woken (resumed_via="inline").
//
// Concurrency invariant: every registered channel has buffer capacity 1 and
// uses a non-blocking send, so delivering inside r.mu never blocks while
// establishing a strict happens-before relationship with RegisterWithCancel's
// unsubscribe closure (discardChan). If Notify returns true, the result is
// guaranteed to be buffered in ch before a racing cancelWaiter() returns.
func (r *AskWaiterRegistry) Notify(inboxItemID string, res *ResolutionResult) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	bucket, ok := r.waiters[inboxItemID]
	if !ok || len(bucket) == 0 {
		return false
	}
	delete(r.waiters, inboxItemID)
	for ch := range bucket {
		select {
		case ch <- res:
		default:
		}
	}
	return true
}
