package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
// idempotent persistence, and exponential backoff retry.
type Outbox struct {
	db       *dal.DBPair
	lookup   OutboxAdapterLookup
	cfg      OutboxConfig
	redactor SecretRedactor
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
	return &Outbox{db: db, lookup: lookup, cfg: cfg, redactor: redactor}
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
		ReplyTo:     cleanOptionalStr(in.ReplyTo),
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
			SessionID:   cleanOptionalStr(in.SessionID),
			RunID:       cleanOptionalStr(in.RunID),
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
// persisting chunk progress and returning errno.DeliveryFailed when terminal.
func (o *Outbox) DeliverItem(ctx context.Context, outboxID string) (OutboxDeliveryResult, error) {
	row, err := o.getOutboxRow(ctx, outboxID)
	if err != nil {
		return OutboxDeliveryResult{}, err
	}
	var payload outboxStoredPayload
	_ = json.Unmarshal([]byte(row.PayloadJSON), &payload)
	if len(payload.Chunks) == 0 {
		payload.Chunks = SplitParagraphs(payload.Text, o.cfg.DefaultChunkLimit)
	}
	if row.Status == string(OutboxStatusSent) || row.Status == string(OutboxStatusCancelled) {
		return buildOutboxResult(row, payload), nil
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

func (o *Outbox) sendChunks(
	ctx context.Context,
	row *model.OutboxItem,
	adapter Adapter,
	payload outboxStoredPayload,
) (OutboxDeliveryResult, error) {
	priorSending := payload.SendingAt != nil
	for idx := payload.SentCount; idx < len(payload.Chunks); idx++ {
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
			payload.ExternalIDs = append(payload.ExternalIDs, *receipt.ExternalMessageID)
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
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	now := o.db.NowISO()
	var updated *model.OutboxItem
	err = o.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		if _, updErr := tbl.WithContext(ctx).Where(tbl.ID.Eq(outboxID)).UpdateSimple(
			tbl.Status.Value(string(status)),
			tbl.PayloadJSON.Value(string(raw)),
			tbl.Attempts.Value(attempts),
			nullableStringAssign(tbl.LastError, lastErr),
			nullableStringAssign(tbl.NextRetryAt, nextRetryAt),
			tbl.UpdatedAt.Value(now),
		); updErr != nil {
			return nil, updErr
		}
		row, getErr := tbl.WithContext(ctx).Where(tbl.ID.Eq(outboxID)).First()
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

func (o *Outbox) getOutboxRow(ctx context.Context, outboxID string) (*model.OutboxItem, error) {
	tbl := o.db.ReaderQuery.OutboxItem
	row, err := tbl.WithContext(ctx).Where(tbl.ID.Eq(outboxID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Outbox item %q was not found.", outboxID))
		}
		return nil, err
	}
	return row, nil
}

func (o *Outbox) dedupeWindowExpired(payload outboxStoredPayload, window time.Duration) bool {
	if window <= 0 || payload.SendingAt == nil {
		return false
	}
	ts, err := dal.ParseISO(*payload.SendingAt)
	if err != nil {
		return false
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
