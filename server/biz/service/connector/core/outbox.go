package core

import (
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
	"github.com/LunaY77/ello/server/pkg/keylock"
)

const outboxPersistTimeout = 5 * time.Second

// OutboxConfig configures retry attempts, backoff delays, and chunk limits.
type OutboxConfig struct {
	MaxAttempts       int
	BackoffDurations  []time.Duration
	DefaultChunkLimit int
}

// OutboxEnqueueInput specifies parameters to enqueue an outbound message.
type OutboxEnqueueInput struct {
	ConnectorID string
	PeerID      string
	Text        string
	IdemKey     string
	Kind        OutboxKind
	ReplyTo     *string
	SessionID   *string
	RunID       *string
	Metadata    map[string]string
}

// OutboxDeliveryResult summarizes the state of an outbox item after a delivery attempt.
type OutboxDeliveryResult struct {
	OutboxID    string       `json:"outbox_id"`
	ConnectorID string       `json:"connector_id"`
	PeerID      string       `json:"peer_id"`
	Status      OutboxStatus `json:"status"`
	Attempts    int64        `json:"attempts"`
	SentChunks  int          `json:"sent_chunks"`
	TotalChunks int          `json:"total_chunks"`
	ExternalIDs []string     `json:"external_ids"`
	LastError   *string      `json:"last_error,omitempty"`
}

// OutboxAdapterLookup resolves an active Adapter by connectorID.
type OutboxAdapterLookup interface {
	GetAdapter(connectorID string) Adapter
}

type outboxStoredPayload struct {
	Text        string            `json:"text"`
	Chunks      []string          `json:"chunks"`
	SentCount   int               `json:"sent_count"`
	ExternalIDs []string          `json:"external_ids"`
	ReplyTo     *string           `json:"reply_to,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	SendingAt   *string           `json:"sending_at,omitempty"`
}

type outboxEventPatch struct {
	OutboxID string       `json:"outbox_id"`
	Status   OutboxStatus `json:"status"`
	Attempts int64        `json:"attempts"`
}

// Outbox implements reliable chunked outbound delivery with secret redaction,
// idempotent SQLite persistence, crash-safe uncertain-delivery tracking, and
// bounded exponential backoff retry.
//
// State-machine and safety invariants:
//   - Every Enqueue scrubs text and metadata via SecretRedactor before writing
//     to SQLite so plaintext secrets are never persisted in outbox_items.
//   - DeliverItem serializes per outboxID via keylock.Map and atomically claims
//     pending rows in SQLite (`WHERE id = ? AND status = 'pending'` -> 'sending')
//     so concurrent callers never double-send and terminal/in-flight rows
//     (sent, sending, cancelled, dead, uncertain) return idempotently without
//     resurrection.
//   - Before transmitting chunk i, SendingAt is durably written (status=sending).
//     If transport fails with unknown outcome or the process crashes mid-send,
//     retries remain bounded by the adapter's DedupeWindow; once expired, the
//     item transitions to OutboxStatusUncertain instead of risking duplicate send.
//   - Corrupt PayloadJSON fails closed to OutboxStatusDead without transmitting
//     an empty message.
type Outbox struct {
	db        *dal.DBPair
	lookup    OutboxAdapterLookup
	cfg       OutboxConfig
	redactor  SecretRedactor
	itemLocks *keylock.Map[string]

	hookMu                sync.RWMutex
	onExternalMessageSent func(connectorID, peerID, sessionID, externalMsgID string)
}

// SetOnExternalMessageSent registers an optional callback invoked immediately
// whenever an outbound chunk receives an ExternalMessageID from its adapter
// (both on immediate delivery and background retries) so conversation routers
// can map quoted replies before persistProgress completes.
func (o *Outbox) SetOnExternalMessageSent(fn func(connectorID, peerID, sessionID, externalMsgID string)) {
	if o == nil {
		return
	}
	o.hookMu.Lock()
	o.onExternalMessageSent = fn
	o.hookMu.Unlock()
}

// NewOutbox constructs an Outbox over db and adapter lookup.
func NewOutbox(db *dal.DBPair, lookup OutboxAdapterLookup, cfg OutboxConfig, redactor SecretRedactor) *Outbox {
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if len(cfg.BackoffDurations) == 0 {
		cfg.BackoffDurations = []time.Duration{time.Second, 5 * time.Second, 15 * time.Second}
	}
	if cfg.DefaultChunkLimit <= 0 {
		cfg.DefaultChunkLimit = DefaultOutboxChunkLimit
	}
	return &Outbox{
		db:        db,
		lookup:    lookup,
		cfg:       cfg,
		redactor:  redactor,
		itemLocks: keylock.New[string](),
	}
}

// Enqueue scrubs text and metadata via SecretRedactor, chunks the text, and
// idempotently inserts an outbox_items row keyed by IdemKey.
func (o *Outbox) Enqueue(ctx context.Context, in OutboxEnqueueInput) (*model.OutboxItem, error) {
	if strings.TrimSpace(in.ConnectorID) == "" || strings.TrimSpace(in.PeerID) == "" || strings.TrimSpace(in.IdemKey) == "" {
		return nil, errno.ValidationError.WithMessage("connector_id, peer_id, and idem_key are required.")
	}
	kind := in.Kind
	if kind == "" {
		kind = OutboxKindReply
	}
	redactedText := o.redact(in.Text)
	redactedMeta := make(map[string]string, len(in.Metadata))
	for k, v := range in.Metadata {
		redactedMeta[o.redact(k)] = o.redact(v)
	}
	limit := o.cfg.DefaultChunkLimit
	if o.lookup != nil {
		if adapter := o.lookup.GetAdapter(in.ConnectorID); adapter != nil && adapter.ChunkLimit() > 0 {
			limit = adapter.ChunkLimit()
		}
	}
	chunks := SplitParagraphs(redactedText, limit)
	payloadBytes, err := json.Marshal(outboxStoredPayload{
		Text:        redactedText,
		Chunks:      chunks,
		SentCount:   0,
		ExternalIDs: []string{},
		ReplyTo:     CleanOptionalStr(in.ReplyTo),
		Metadata:    redactedMeta,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal outbox payload: %w", err)
	}
	oid, err := constants.NewPrefixedID(constants.PrefixOutboxItem)
	if err != nil {
		return nil, err
	}
	now := o.db.NowISO()
	var saved *model.OutboxItem
	if err := o.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		existing, getErr := tbl.WithContext(ctx).Where(tbl.IdemKey.Eq(in.IdemKey)).First()
		if getErr == nil && existing != nil {
			saved = existing
			return nil, nil
		}
		if getErr != nil && !errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, getErr
		}
		row := &model.OutboxItem{
			ID:          oid,
			ConnectorID: in.ConnectorID,
			PeerID:      in.PeerID,
			SessionID:   CleanOptionalStr(in.SessionID),
			RunID:       CleanOptionalStr(in.RunID),
			Kind:        string(kind),
			IdemKey:     in.IdemKey,
			PayloadJSON: string(payloadBytes),
			Status:      string(OutboxStatusPending),
			Attempts:    0,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if createErr := tbl.WithContext(ctx).Create(row); createErr != nil {
			return nil, createErr
		}
		saved = row
		return nil, nil
	}); err != nil {
		return nil, err
	}
	return saved, nil
}

// DeliverItem delivers remaining chunks of outboxID through its active adapter,
// persisting chunk progress and returning errno.UpstreamError when terminal.
// Concurrent deliveries for the same outboxID serialize on itemLocks and claim
// pending rows atomically (`WHERE id = ? AND status = 'pending'` -> 'sending')
// inside WriteTx; non-pending rows (sent, sending, cancelled, dead, uncertain)
// return idempotently without resending or resurrecting terminal entries.
// Corrupted PayloadJSON aborts delivery immediately as OutboxStatusDead without
// emitting an empty outbound message.
func (o *Outbox) DeliverItem(ctx context.Context, outboxID string) (OutboxDeliveryResult, error) {
	unlock := o.itemLocks.Lock(outboxID)
	defer unlock()

	row, claimed, err := o.claimPendingRow(ctx, outboxID)
	if err != nil {
		return OutboxDeliveryResult{}, err
	}
	if !claimed {
		var payload outboxStoredPayload
		_ = json.Unmarshal([]byte(row.PayloadJSON), &payload)
		if len(payload.Chunks) == 0 && payload.Text != "" {
			payload.Chunks = SplitParagraphs(payload.Text, o.cfg.DefaultChunkLimit)
		}
		return buildOutboxResult(row, payload), nil
	}

	var payload outboxStoredPayload
	if unmarshalErr := json.Unmarshal([]byte(row.PayloadJSON), &payload); unmarshalErr != nil {
		slog.Error("outbox item payload JSON is corrupted; aborting delivery",
			"outbox_id", row.ID,
			"connector_id", row.ConnectorID,
			"err", unmarshalErr,
		)
		dErr := &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "OUTBOX_CORRUPT_PAYLOAD",
			Message:   "Stored outbox payload JSON is corrupted; delivery aborted.",
			Cause:     unmarshalErr,
		}
		return o.finalizeCorruptPayload(ctx, row, dErr)
	}
	if len(payload.Chunks) == 0 {
		payload.Chunks = SplitParagraphs(payload.Text, o.cfg.DefaultChunkLimit)
	}

	var adapter Adapter
	if o.lookup != nil {
		adapter = o.lookup.GetAdapter(row.ConnectorID)
	}
	if adapter == nil {
		dErr := &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: true,
			ErrorCode: "CONNECTOR_OFFLINE",
			Message:   fmt.Sprintf("Connector %q is not connected.", row.ConnectorID),
		}
		return o.recordFailure(ctx, row, payload, dErr, false, 0)
	}
	if o.dedupeWindowExpired(payload, adapter.DedupeWindow()) {
		dErr := &DeliveryError{
			Outcome:   DeliveryOutcomeUnknown,
			Retryable: false,
			ErrorCode: "OUTBOX_DEDUPE_WINDOW_EXPIRED",
			Message:   "Delivery confirmation exceeded adapter dedupe window.",
		}
		return o.finalizeFailure(ctx, row, payload, OutboxStatusUncertain, row.Attempts+1, dErr)
	}
	return o.sendChunks(ctx, row, adapter, payload)
}

// claimPendingRow atomically transitions outboxID from pending to sending
// inside a single WriteTx. If the row is already non-pending (sent, sending,
// cancelled, dead, or uncertain), it returns (row, false, nil) without writing.
func (o *Outbox) claimPendingRow(ctx context.Context, outboxID string) (*model.OutboxItem, bool, error) {
	now := o.db.NowISO()
	var (
		result  *model.OutboxItem
		claimed bool
	)
	err := o.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		cur, getErr := tbl.WithContext(ctx).Where(tbl.ID.Eq(outboxID)).First()
		if getErr != nil {
			if errors.Is(getErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Outbox item %q was not found.", outboxID))
			}
			return nil, getErr
		}
		if cur.Status != string(OutboxStatusPending) {
			result = cur
			claimed = false
			return nil, nil
		}
		res, updErr := tbl.WithContext(ctx).
			Where(tbl.ID.Eq(outboxID), tbl.Status.Eq(string(OutboxStatusPending))).
			UpdateSimple(
				tbl.Status.Value(string(OutboxStatusSending)),
				tbl.UpdatedAt.Value(now),
			)
		if updErr != nil {
			return nil, updErr
		}
		if res.RowsAffected == 0 {
			reloaded, rErr := tbl.WithContext(ctx).Where(tbl.ID.Eq(outboxID)).First()
			if rErr != nil {
				return nil, rErr
			}
			result = reloaded
			claimed = false
			return nil, nil
		}
		cur.Status = string(OutboxStatusSending)
		cur.UpdatedAt = now
		result = cur
		claimed = true
		return nil, nil
	})
	if err != nil {
		return nil, false, err
	}
	return result, claimed, nil
}

// outboxPersistCtx derives a bounded, cancellation-detached context for durable
// state transitions after claimPendingRow has already moved a row into
// status=sending. This guarantees caller cancellation or timeout during
// adapter.Send cannot abort the terminal/retry write and leave the row stuck
// permanently in status=sending with next_retry_at=NULL.
func outboxPersistCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), outboxPersistTimeout)
}

// RecoverOrphanSending reconciles outbox_items left in status=sending after an
// abrupt process crash or restart before the background retry loop begins:
//   - Corrupt PayloadJSON transitions to OutboxStatusDead.
//   - SendingAt == nil proves no adapter.Send call began for the current chunk,
//     so the row safely returns to OutboxStatusPending with next_retry_at=now
//     and unchanged attempt count.
//   - SendingAt != nil means an outbound send may have executed before crash;
//     it reverts to OutboxStatusPending (incrementing attempts and preserving
//     SendingAt for dedupe enforcement) only when the active adapter exposes a
//     positive DedupeWindow that has not expired and attempts remain below
//     MaxAttempts, otherwise failing closed to OutboxStatusUncertain.
func (o *Outbox) RecoverOrphanSending(ctx context.Context) (int, error) {
	if o == nil || o.db == nil {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	tbl := o.db.ReaderQuery.OutboxItem
	rows, err := tbl.WithContext(ctx).
		Where(tbl.Status.Eq(string(OutboxStatusSending))).
		Order(tbl.CreatedAt.Asc()).
		Find()
	if err != nil {
		return 0, fmt.Errorf("query orphan sending outbox items: %w", err)
	}
	recovered := 0
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return recovered, err
		}
		didRecover, recErr := o.recoverOneOrphanSending(ctx, row.ID)
		if recErr != nil {
			return recovered, recErr
		}
		if didRecover {
			recovered++
		}
	}
	return recovered, nil
}

func (o *Outbox) recoverOneOrphanSending(ctx context.Context, outboxID string) (bool, error) {
	unlock := o.itemLocks.Lock(outboxID)
	defer unlock()

	pctx, cancel := outboxPersistCtx(ctx)
	defer cancel()

	now := o.db.NowISO()
	var recovered bool
	err := o.db.WriteTx(pctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		cur, getErr := tbl.WithContext(pctx).Where(tbl.ID.Eq(outboxID)).First()
		if getErr != nil {
			if errors.Is(getErr, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, getErr
		}
		if cur.Status != string(OutboxStatusSending) {
			return nil, nil
		}

		var (
			nextStatus  OutboxStatus
			nextAttempt = cur.Attempts
			lastErr     *string
			nextRetryAt *string
		)
		var payload outboxStoredPayload
		if unmarshalErr := json.Unmarshal([]byte(cur.PayloadJSON), &payload); unmarshalErr != nil {
			nextStatus = OutboxStatusDead
			nextAttempt = cur.Attempts + 1
			msg := "Stored outbox payload JSON is corrupted; aborted during startup recovery."
			lastErr = &msg
		} else if payload.SendingAt == nil {
			nextStatus = OutboxStatusPending
			nextRetryAt = &now
		} else {
			nextAttempt = cur.Attempts + 1
			var window time.Duration
			if o.lookup != nil {
				if adapter := o.lookup.GetAdapter(cur.ConnectorID); adapter != nil {
					window = adapter.DedupeWindow()
				}
			}
			if int(nextAttempt) >= o.cfg.MaxAttempts || o.dedupeWindowExpired(payload, window) {
				nextStatus = OutboxStatusUncertain
				msg := "Recovered orphaned in-flight outbox delivery after restart; marked uncertain to prevent duplicate send."
				lastErr = &msg
			} else {
				nextStatus = OutboxStatusPending
				nextRetryAt = &now
				msg := "Recovered orphaned in-flight outbox delivery after restart; scheduled retry within dedupe window."
				lastErr = &msg
			}
		}

		res, updErr := tbl.WithContext(pctx).
			Where(tbl.ID.Eq(outboxID), tbl.Status.Eq(string(OutboxStatusSending))).
			UpdateSimple(
				tbl.Status.Value(string(nextStatus)),
				tbl.Attempts.Value(nextAttempt),
				NullableStringAssign(tbl.LastError, lastErr),
				NullableStringAssign(tbl.NextRetryAt, nextRetryAt),
				tbl.UpdatedAt.Value(now),
			)
		if updErr != nil {
			return nil, updErr
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		recovered = true
		return []dal.OutboxEvent{{
			Entity:   "outbox_item",
			Action:   dal.ChangeActionStateChanged,
			EntityID: outboxID,
			Patch:    outboxEventPatch{OutboxID: outboxID, Status: nextStatus, Attempts: nextAttempt},
		}}, nil
	})
	return recovered, err
}

// ProcessDueRetries sweeps pending outbox items whose next_retry_at has elapsed
// and attempts delivery for up to limit items, returning the count processed.
func (o *Outbox) ProcessDueRetries(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 32
	}
	nowISO := o.db.NowISO()
	tbl := o.db.ReaderQuery.OutboxItem
	rows, err := tbl.WithContext(ctx).
		Where(tbl.Status.Eq(string(OutboxStatusPending)), tbl.NextRetryAt.IsNotNull(), tbl.NextRetryAt.Lte(nowISO)).
		Order(tbl.NextRetryAt.Asc(), tbl.CreatedAt.Asc()).
		Limit(limit).
		Find()
	if err != nil {
		return 0, fmt.Errorf("query due outbox retries: %w", err)
	}
	processed := 0
	for _, row := range rows {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		if _, deliverErr := o.DeliverItem(ctx, row.ID); deliverErr != nil {
			slog.Debug("outbox retry attempt returned delivery error",
				"outbox_id", row.ID,
				"connector_id", row.ConnectorID,
				"err", deliverErr,
			)
		}
		processed++
	}
	return processed, nil
}

func (o *Outbox) finalizeCorruptPayload(ctx context.Context, row *model.OutboxItem, dErr *DeliveryError) (OutboxDeliveryResult, error) {
	pctx, cancel := outboxPersistCtx(ctx)
	defer cancel()

	now := o.db.NowISO()
	attempts := row.Attempts + 1
	msg := dErr.Message
	var updated *model.OutboxItem
	err := o.db.WriteTx(pctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		if _, updErr := tbl.WithContext(pctx).Where(tbl.ID.Eq(row.ID)).UpdateSimple(
			tbl.Status.Value(string(OutboxStatusDead)),
			tbl.Attempts.Value(attempts),
			tbl.LastError.Value(msg),
			tbl.NextRetryAt.Null(),
			tbl.UpdatedAt.Value(now),
		); updErr != nil {
			return nil, updErr
		}
		cur, getErr := tbl.WithContext(pctx).Where(tbl.ID.Eq(row.ID)).First()
		if getErr != nil {
			return nil, getErr
		}
		updated = cur
		return []dal.OutboxEvent{{
			Entity:   "outbox_item",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Patch:    outboxEventPatch{OutboxID: row.ID, Status: OutboxStatusDead, Attempts: attempts},
		}}, nil
	})
	if err != nil {
		return OutboxDeliveryResult{}, err
	}
	return buildOutboxResult(updated, outboxStoredPayload{}), dErr.ToErrNo()
}

func (o *Outbox) sendChunks(
	ctx context.Context,
	row *model.OutboxItem,
	adapter Adapter,
	payload outboxStoredPayload,
) (OutboxDeliveryResult, error) {
	priorSending := payload.SendingAt != nil
	for idx := payload.SentCount; idx < len(payload.Chunks); idx++ {
		if ctxErr := ctx.Err(); ctxErr != nil && !priorSending {
			dErr := &DeliveryError{
				Outcome:   DeliveryOutcomeRejected,
				Retryable: true,
				ErrorCode: "DELIVERY_CANCELLED",
				Message:   o.redact(ctxErr.Error()),
				Cause:     ctxErr,
			}
			return o.recordFailure(ctx, row, payload, dErr, false, adapter.DedupeWindow())
		}
		now := o.db.NowISO()
		payload.SendingAt = &now
		if _, err := o.persistProgress(ctx, row.ID, OutboxStatusSending, payload, row.Attempts, nil, nil); err != nil {
			return OutboxDeliveryResult{}, err
		}
		chunkIdem := row.IdemKey
		if idx > 0 {
			chunkIdem = fmt.Sprintf("%s#%d", row.IdemKey, idx)
		}
		outPayload := OutboundPayload{
			Text:      o.redact(payload.Chunks[idx]),
			Kind:      OutboxKind(row.Kind),
			ReplyTo:   payload.ReplyTo,
			IdemKey:   chunkIdem,
			PartIndex: idx,
			PartTotal: len(payload.Chunks),
			Metadata:  payload.Metadata,
		}
		receipt, sendErr := adapter.Send(ctx, row.PeerID, outPayload)
		if sendErr != nil {
			dErr := o.normalizeDeliveryError(sendErr)
			return o.recordFailure(ctx, row, payload, dErr, priorSending, adapter.DedupeWindow())
		}
		payload.SentCount = idx + 1
		if receipt.ExternalMessageID != nil && *receipt.ExternalMessageID != "" {
			extID := strings.TrimSpace(*receipt.ExternalMessageID)
			payload.ExternalIDs = append(payload.ExternalIDs, extID)
			if row.SessionID != nil && strings.TrimSpace(*row.SessionID) != "" {
				o.hookMu.RLock()
				cb := o.onExternalMessageSent
				o.hookMu.RUnlock()
				if cb != nil {
					cb(row.ConnectorID, row.PeerID, strings.TrimSpace(*row.SessionID), extID)
				}
			}
		}
		payload.SendingAt = nil
		priorSending = false
	}
	updated, err := o.persistProgress(ctx, row.ID, OutboxStatusSent, payload, row.Attempts, nil, nil)
	if err != nil {
		return OutboxDeliveryResult{}, err
	}
	return buildOutboxResult(updated, payload), nil
}

func (o *Outbox) recordFailure(
	ctx context.Context,
	row *model.OutboxItem,
	payload outboxStoredPayload,
	dErr *DeliveryError,
	priorSending bool,
	dedupeWindow time.Duration,
) (OutboxDeliveryResult, error) {
	attempts := row.Attempts + 1
	uncertain := priorSending || dErr.Outcome == DeliveryOutcomeUnknown
	if uncertain {
		if dedupeWindow <= 0 || int(attempts) >= o.cfg.MaxAttempts {
			return o.finalizeFailure(ctx, row, payload, OutboxStatusUncertain, attempts, dErr)
		}
		return o.scheduleRetry(ctx, row, payload, attempts, dErr, true)
	}
	if !dErr.Retryable || int(attempts) >= o.cfg.MaxAttempts {
		return o.finalizeFailure(ctx, row, payload, OutboxStatusDead, attempts, dErr)
	}
	return o.scheduleRetry(ctx, row, payload, attempts, dErr, false)
}

func (o *Outbox) scheduleRetry(
	ctx context.Context,
	row *model.OutboxItem,
	payload outboxStoredPayload,
	attempts int64,
	dErr *DeliveryError,
	keepSending bool,
) (OutboxDeliveryResult, error) {
	idx := min(int(attempts)-1, len(o.cfg.BackoffDurations)-1)
	if idx < 0 {
		idx = 0
	}
	nextAt := dal.FormatISO(o.db.Now().Add(o.cfg.BackoffDurations[idx]))
	if !keepSending {
		payload.SendingAt = nil
	}
	msg := dErr.Message
	updated, err := o.persistProgress(ctx, row.ID, OutboxStatusPending, payload, attempts, &msg, &nextAt)
	if err != nil {
		return OutboxDeliveryResult{}, err
	}
	return buildOutboxResult(updated, payload), dErr.ToErrNo()
}

func (o *Outbox) finalizeFailure(
	ctx context.Context,
	row *model.OutboxItem,
	payload outboxStoredPayload,
	status OutboxStatus,
	attempts int64,
	dErr *DeliveryError,
) (OutboxDeliveryResult, error) {
	if status == OutboxStatusDead {
		payload.SendingAt = nil
	}
	msg := dErr.Message
	updated, err := o.persistProgress(ctx, row.ID, status, payload, attempts, &msg, nil)
	if err != nil {
		return OutboxDeliveryResult{}, err
	}
	return buildOutboxResult(updated, payload), dErr.ToErrNo()
}

func (o *Outbox) persistProgress(
	ctx context.Context,
	outboxID string,
	status OutboxStatus,
	payload outboxStoredPayload,
	attempts int64,
	lastErr, nextRetryAt *string,
) (*model.OutboxItem, error) {
	pctx, cancel := outboxPersistCtx(ctx)
	defer cancel()

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	now := o.db.NowISO()
	var updated *model.OutboxItem
	err = o.db.WriteTx(pctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		if _, updErr := tbl.WithContext(pctx).Where(tbl.ID.Eq(outboxID)).UpdateSimple(
			tbl.Status.Value(string(status)),
			tbl.PayloadJSON.Value(string(raw)),
			tbl.Attempts.Value(attempts),
			NullableStringAssign(tbl.LastError, lastErr),
			NullableStringAssign(tbl.NextRetryAt, nextRetryAt),
			tbl.UpdatedAt.Value(now),
		); updErr != nil {
			return nil, updErr
		}
		row, getErr := tbl.WithContext(pctx).Where(tbl.ID.Eq(outboxID)).First()
		if getErr != nil {
			return nil, getErr
		}
		updated = row
		if status == OutboxStatusSending {
			return nil, nil
		}
		return []dal.OutboxEvent{{
			Entity:   "outbox_item",
			Action:   dal.ChangeActionStateChanged,
			EntityID: outboxID,
			Patch:    outboxEventPatch{OutboxID: outboxID, Status: status, Attempts: attempts},
		}}, nil
	})
	return updated, err
}

func (o *Outbox) dedupeWindowExpired(payload outboxStoredPayload, window time.Duration) bool {
	if payload.SendingAt == nil {
		return false
	}
	if window <= 0 {
		return true
	}
	ts, err := dal.ParseISO(*payload.SendingAt)
	if err != nil {
		slog.Warn("outbox sending_at timestamp is malformed; treating dedupe window as expired",
			"sending_at", *payload.SendingAt,
			"err", err,
		)
		return true
	}
	return o.db.Now().Sub(ts) > window
}

func (o *Outbox) normalizeDeliveryError(err error) *DeliveryError {
	var dErr *DeliveryError
	if errors.As(err, &dErr) {
		return &DeliveryError{
			Outcome:   dErr.Outcome,
			Retryable: dErr.Retryable,
			ErrorCode: dErr.ErrorCode,
			Message:   o.redact(dErr.Message),
			Cause:     dErr.Cause,
		}
	}
	return &DeliveryError{
		Outcome:   DeliveryOutcomeUnknown,
		Retryable: false,
		ErrorCode: "DELIVERY_EXCEPTION",
		Message:   o.redact(err.Error()),
		Cause:     err,
	}
}

func (o *Outbox) redact(s string) string {
	if o.redactor == nil || s == "" {
		return s
	}
	return o.redactor.RedactText(s)
}

func buildOutboxResult(row *model.OutboxItem, payload outboxStoredPayload) OutboxDeliveryResult {
	ids := payload.ExternalIDs
	if ids == nil {
		ids = []string{}
	}
	return OutboxDeliveryResult{
		OutboxID:    row.ID,
		ConnectorID: row.ConnectorID,
		PeerID:      row.PeerID,
		Status:      OutboxStatus(row.Status),
		Attempts:    row.Attempts,
		SentChunks:  payload.SentCount,
		TotalChunks: len(payload.Chunks),
		ExternalIDs: ids,
		LastError:   row.LastError,
	}
}

// SplitParagraphs splits text into chunks of at most limit runes while keeping
// line boundaries where possible and always returning at least one chunk.
func SplitParagraphs(text string, limit int) []string {
	if limit < 1 {
		limit = 1
	}
	if text == "" {
		return []string{""}
	}
	var parts []string
	var cur strings.Builder
	curRunes := 0
	lines := strings.SplitAfter(text, "\n")
	for _, line := range lines {
		lineRunes := []rune(line)
		if curRunes > 0 && curRunes+len(lineRunes) > limit {
			parts = append(parts, cur.String())
			cur.Reset()
			curRunes = 0
		}
		for len(lineRunes) > 0 {
			take := min(limit-curRunes, len(lineRunes))
			cur.WriteString(string(lineRunes[:take]))
			curRunes += take
			lineRunes = lineRunes[take:]
			if curRunes >= limit {
				parts = append(parts, cur.String())
				cur.Reset()
				curRunes = 0
			}
		}
	}
	if curRunes > 0 || len(parts) == 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
