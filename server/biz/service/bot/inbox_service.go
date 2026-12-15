package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InboxService manages all 7 approval/intervention card kinds with
// deterministic SHA-256 args_hash tamper verification, optimistic concurrency,
// expiry/ignore transitions, and atomic change_events Outbox commits.
type InboxService struct {
	db     *dal.DBPair
	logger *slog.Logger
}

// NewInboxService constructs an InboxService backed by db.
func NewInboxService(db *dal.DBPair, logger *slog.Logger) (*InboxService, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &InboxService{db: db, logger: logger}, nil
}

// CreateItem validates payload for kind, computes deterministic args_hash,
// persists the pending inbox_items row, and emits an atomic Outbox event.
func (s *InboxService) CreateItem(ctx context.Context, in CreateInboxItemInput) (*InboxItemView, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, errno.InboxInvalidPayload.WithMessage("Inbox item title must not be blank.")
	}
	normalized, err := ValidateInboxPayload(in.Kind, in.Payload)
	if err != nil {
		return nil, err
	}
	digest, err := ComputeArgsHash(in.Kind, normalized)
	if err != nil {
		return nil, fmt.Errorf("compute inbox args_hash: %w", err)
	}
	payloadRaw, err := marshalCanonicalJSON(normalized)
	if err != nil {
		return nil, fmt.Errorf("marshal inbox payload: %w", err)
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
		State:       string(InboxStatePending),
		BotID:       in.BotID,
		SessionID:   in.SessionID,
		RunID:       in.RunID,
		CallID:      in.CallID,
		Title:       strings.TrimSpace(in.Title),
		Summary:     in.Summary,
		PayloadJSON: string(payloadRaw),
		ArgsHash:    &digest,
		ExpiresAt:   in.ExpiresAt,
		Revision:    1,
		CreatedAt:   now,
	}

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(in.BotID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", in.BotID))
			}
			return nil, err
		}
		if err := tx.InboxItem.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		rev := int64(1)
		scope := map[string]any{"bot_id": in.BotID}
		if in.SessionID != nil {
			scope["session_id"] = *in.SessionID
		}
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionCreated,
			EntityID: itemID,
			Scope:    scope,
			Revision: &rev,
			Patch:    map[string]any{"kind": in.Kind, "state": InboxStatePending, "title": row.Title},
		}}, nil
	}); err != nil {
		return nil, err
	}
	v := inboxRowToView(row)
	return &v, nil
}

// GetItem fetches a single Inbox item by ID.
func (s *InboxService) GetItem(ctx context.Context, itemID string) (*InboxItemView, error) {
	row, err := s.db.ReaderQuery.InboxItem.WithContext(ctx).Where(s.db.ReaderQuery.InboxItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
		}
		return nil, fmt.Errorf("get inbox item: %w", err)
	}
	v := inboxRowToView(row)
	return &v, nil
}

// CountPending returns the count of pending inbox items (optionally scoped to botID).
func (s *InboxService) CountPending(ctx context.Context, botID *string) (int64, error) {
	q := s.db.ReaderQuery.InboxItem.WithContext(ctx).Where(s.db.ReaderQuery.InboxItem.State.Eq(string(InboxStatePending)))
	if botID != nil && *botID != "" {
		q = q.Where(s.db.ReaderQuery.InboxItem.BotID.Eq(*botID))
	}
	return q.Count()
}

// ListItems returns filtered, keyset-paginated Inbox items ordered by (created_at DESC, id DESC).
func (s *InboxService) ListItems(ctx context.Context, opts ListInboxOptions) (*InboxPage, error) {
	limit := clampPageLimit(opts.Limit, 50, 200)
	curCreatedAt, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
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
	items := make([]InboxItemView, len(rows))
	for i, r := range rows {
		items[i] = inboxRowToView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := EncodeCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &InboxPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// Resolve atomically verifies pending state, expiry, optimistic lock revision,
// stored args_hash integrity, optional caller expected_args_hash, and kind-specific
// resolution payload before committing state + atomic change_events Outbox.
func (s *InboxService) Resolve(ctx context.Context, itemID string, in ResolveInboxInput) (*InboxResolutionResult, error) {
	decidedVia := strings.TrimSpace(in.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}
	nowTime := s.db.Now()
	nowISO := dal.FormatISO(nowTime)

	var (
		result      *InboxResolutionResult
		expiredItem bool
	)
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, events, wasExpired, txErr := commitInboxResolutionInTx(ctx, tx, itemID, in, decidedVia, nowTime, nowISO)
		if wasExpired {
			expiredItem = true
		}
		if txErr != nil {
			return nil, txErr
		}
		result = res
		return events, nil
	})
	if err != nil {
		if expiredItem {
			_ = s.expireSingleIfPending(ctx, itemID, nowISO)
		}
		return nil, err
	}
	return result, nil
}

func commitInboxResolutionInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	in ResolveInboxInput,
	decidedVia string,
	nowTime time.Time,
	nowISO string,
) (*InboxResolutionResult, []dal.OutboxEvent, bool, error) {
	row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, false, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", itemID))
		}
		return nil, nil, false, err
	}
	if err := checkInboxPendingAndRevision(row, nowTime, in.ExpectedRevision); err != nil {
		return nil, nil, errors.Is(err, errno.InboxAlreadyResolved) && isInboxExpired(row, nowTime), err
	}
	newState, outVal, normalizedRes, err := verifyInboxHashesAndResolution(row, in)
	if err != nil {
		return nil, nil, false, err
	}
	resBytes, err := json.Marshal(normalizedRes)
	if err != nil {
		return nil, nil, false, fmt.Errorf("marshal inbox resolution: %w", err)
	}
	nextRev := row.Revision + 1
	upd, err := tx.InboxItem.WithContext(ctx).
		Where(
			tx.InboxItem.ID.Eq(itemID),
			tx.InboxItem.State.Eq(string(InboxStatePending)),
			tx.InboxItem.Revision.Eq(row.Revision),
		).
		Updates(map[string]any{
			"state":           string(newState),
			"resolution_json": string(resBytes),
			"decided_via":     decidedVia,
			"resolved_at":     nowISO,
			"revision":        nextRev,
		})
	if err != nil {
		return nil, nil, false, err
	}
	if upd.RowsAffected == 0 {
		return nil, nil, false, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on inbox item %q.", itemID))
	}
	updated, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
	if err != nil {
		return nil, nil, false, err
	}
	scope := map[string]any{"bot_id": updated.BotID}
	if updated.SessionID != nil {
		scope["session_id"] = *updated.SessionID
	}
	events := []dal.OutboxEvent{{
		Entity:   "inbox",
		Action:   dal.ChangeActionStateChanged,
		EntityID: itemID,
		Scope:    scope,
		Revision: &nextRev,
		Patch:    map[string]any{"state": newState, "outcome": outVal, "decided_via": decidedVia},
	}}
	return &InboxResolutionResult{Item: inboxRowToView(updated), Outcome: outVal, Resolution: normalizedRes}, events, false, nil
}

// ExpireDue marks all pending inbox items whose expires_at <= cutoff as expired
// using RFC3339 time parsing (via dal.ParseISO) and atomic Outbox events.
func (s *InboxService) ExpireDue(ctx context.Context, cutoff *time.Time) (int, error) {
	nowTime := s.db.Now()
	if cutoff != nil {
		nowTime = cutoff.UTC()
	}
	nowISO := dal.FormatISO(nowTime)
	expired := 0

	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		pending, txErr := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.State.Eq(string(InboxStatePending)), tx.InboxItem.ExpiresAt.IsNotNull()).
			Find()
		if txErr != nil {
			return nil, txErr
		}
		var events []dal.OutboxEvent
		for _, row := range pending {
			if !isInboxExpired(row, nowTime) {
				continue
			}
			nextRev := row.Revision + 1
			if _, err := tx.InboxItem.WithContext(ctx).
				Where(tx.InboxItem.ID.Eq(row.ID), tx.InboxItem.State.Eq(string(InboxStatePending))).
				Updates(map[string]any{
					"state":       string(InboxStateExpired),
					"resolved_at": nowISO,
					"revision":    nextRev,
				}); err != nil {
				return nil, err
			}
			expired++
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]any{"bot_id": row.BotID},
				Revision: &nextRev,
				Patch:    map[string]any{"state": InboxStateExpired},
			})
		}
		return events, nil
	})
	return expired, err
}

// IgnorePendingForSession atomically transitions pending inbox items associated
// with sessionID (optionally filtered by runIDs) to state="ignored".
func (s *InboxService) IgnorePendingForSession(
	ctx context.Context,
	sessionID, reason string,
	runIDs []string,
) ([]InboxItemView, error) {
	nowISO := s.db.NowISO()
	resBytes, err := json.Marshal(map[string]any{"outcome": InboxOutcomeDismissed, "reason": reason})
	if err != nil {
		return nil, err
	}
	var updated []*model.InboxItem
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		q := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(InboxStatePending)))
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
			if _, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(row.ID)).Updates(map[string]any{
				"state":           string(InboxStateIgnored),
				"resolution_json": string(resBytes),
				"decided_via":     "system",
				"resolved_at":     nowISO,
				"revision":        nextRev,
			}); err != nil {
				return nil, err
			}
			resStr := string(resBytes)
			via := "system"
			row.State = string(InboxStateIgnored)
			row.ResolutionJSON = &resStr
			row.DecidedVia = &via
			row.ResolvedAt = &nowISO
			row.Revision = nextRev
			updated = append(updated, row)
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]any{"bot_id": row.BotID, "session_id": sessionID},
				Revision: &nextRev,
				Patch:    map[string]any{"state": InboxStateIgnored, "reason": reason},
			})
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	views := make([]InboxItemView, len(updated))
	for i, r := range updated {
		views[i] = inboxRowToView(r)
	}
	return views, nil
}

func (s *InboxService) expireSingleIfPending(ctx context.Context, itemID, nowISO string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).First()
		if err != nil || row.State != string(InboxStatePending) {
			return nil, nil
		}
		nextRev := row.Revision + 1
		if _, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(itemID)).Updates(map[string]any{
			"state":       string(InboxStateExpired),
			"resolved_at": nowISO,
			"revision":    nextRev,
		}); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: itemID,
			Scope:    map[string]any{"bot_id": row.BotID},
			Revision: &nextRev,
			Patch:    map[string]any{"state": InboxStateExpired},
		}}, nil
	})
}

func checkInboxPendingAndRevision(row *model.InboxItem, now time.Time, expectedRev *int64) error {
	if row.State != string(InboxStatePending) {
		return errno.InboxAlreadyResolved.WithMessage(
			fmt.Sprintf("Inbox item %q is already in terminal state %q.", row.ID, row.State),
		)
	}
	if isInboxExpired(row, now) {
		return errno.InboxAlreadyResolved.WithMessage(fmt.Sprintf("Inbox item %q has expired.", row.ID))
	}
	if expectedRev != nil && row.Revision != *expectedRev {
		return errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Inbox item %q revision mismatch: expected %d, current %d.", row.ID, *expectedRev, row.Revision),
		)
	}
	return nil
}

func isInboxExpired(row *model.InboxItem, now time.Time) bool {
	if row.ExpiresAt == nil || strings.TrimSpace(*row.ExpiresAt) == "" {
		return false
	}
	exp, err := dal.ParseISO(*row.ExpiresAt)
	if err != nil {
		return false
	}
	return !exp.After(now.UTC())
}

func verifyInboxHashesAndResolution(
	row *model.InboxItem,
	in ResolveInboxInput,
) (InboxState, InboxResolutionOutcome, map[string]any, error) {
	kind := InboxKind(row.Kind)
	storedPayload := parseJSONMap(row.PayloadJSON)
	computedHash, err := ComputeArgsHash(kind, storedPayload)
	if err != nil {
		return "", "", nil, fmt.Errorf("recompute inbox args_hash: %w", err)
	}
	storedHash := ""
	if row.ArgsHash != nil {
		storedHash = *row.ArgsHash
	}
	if !VerifyArgsHash(storedHash, computedHash) {
		return "", "", nil, errno.InboxHashMismatch.WithMessage(
			fmt.Sprintf("Stored payload for inbox item %q failed args_hash integrity verification.", row.ID),
		).WithDetails(map[string]string{"reason": "stored_payload_tampered"})
	}

	newState, outcome, normalizedRes, err := ValidateAndNormalizeResolution(kind, storedPayload, in.Decision, in.Note)
	if err != nil {
		return "", "", nil, err
	}
	if in.RequireHighRiskHash && IsHighRiskInboxKind(kind) &&
		(in.ExpectedArgsHash == nil || strings.TrimSpace(*in.ExpectedArgsHash) == "") {
		return "", "", nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("expected_args_hash is required when resolving high-risk inbox item of kind %q.", kind),
		)
	}
	if in.ExpectedArgsHash != nil && !VerifyArgsHash(storedHash, *in.ExpectedArgsHash) {
		return "", "", nil, errno.InboxHashMismatch.WithMessage(
			fmt.Sprintf("Caller expected_args_hash does not match inbox item %q.", row.ID),
		).WithDetails(map[string]string{"reason": "expected_args_hash_mismatch"})
	}
	return newState, outcome, normalizedRes, nil
}

func inboxRowToView(row *model.InboxItem) InboxItemView {
	var resMap map[string]any
	var outcome *InboxResolutionOutcome
	if row.ResolutionJSON != nil && *row.ResolutionJSON != "" {
		resMap = parseJSONMap(*row.ResolutionJSON)
		if rawOut, ok := resMap["outcome"].(string); ok && rawOut != "" {
			o := InboxResolutionOutcome(rawOut)
			outcome = &o
		}
	}
	return InboxItemView{
		ID:         row.ID,
		Kind:       InboxKind(row.Kind),
		State:      InboxState(row.State),
		Outcome:    outcome,
		BotID:      row.BotID,
		SessionID:  row.SessionID,
		RunID:      row.RunID,
		CallID:     row.CallID,
		Title:      row.Title,
		Summary:    row.Summary,
		Payload:    parseJSONMap(row.PayloadJSON),
		ArgsHash:   row.ArgsHash,
		Resolution: resMap,
		DecidedVia: row.DecidedVia,
		ExpiresAt:  row.ExpiresAt,
		Revision:   row.Revision,
		CreatedAt:  row.CreatedAt,
		ResolvedAt: row.ResolvedAt,
	}
}
