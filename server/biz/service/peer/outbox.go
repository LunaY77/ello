package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/logger"
)

// OutboxItemStatus values stored in peer_outbox.status.
const (
	OutboxStatusPending = "pending"
	OutboxStatusSending = "sending"
	OutboxStatusHeld    = "held"
	OutboxStatusAcked   = "acked"
	OutboxStatusFailed  = "failed"
	OutboxStatusExpired = "expired"
)

// OutboxEnqueueInput describes a durable cross-peer RPC persisted inside the
// caller's active SQLite WriteTx.
type OutboxEnqueueInput struct {
	PeerID          string
	ConversationKey string
	CoalesceKey     *string
	RequestID       string
	Method          string
	Payload         any
	TTL             time.Duration
}

// EnqueueOutboxInTx persists or coalesces an outbound peer RPC inside tx.
//
// Invariants:
//   - When CoalesceKey is non-empty and a pending item with the same
//     (peer_id, coalesce_key) already exists, its payload_json, request_id,
//     expires_at, and updated_at are overwritten in-place to prevent progress
//     flooding while offline.
//   - Otherwise, active pending/sending/held count for peer_id is checked
//     against MaxOutboxPerPeer; overflow fails closed with errno.RateLimited.
func (s *Service) EnqueueOutboxInTx(
	ctx context.Context,
	tx *query.Query,
	in OutboxEnqueueInput,
	now time.Time,
) (*model.PeerOutbox, error) {
	if strings.TrimSpace(in.PeerID) == "" || strings.TrimSpace(in.Method) == "" {
		return nil, errno.ValidationError.WithMessage("peer_id and method are required for peer_outbox.")
	}
	rawPayload, err := marshalAnyJSON(in.Payload)
	if err != nil {
		return nil, err
	}
	ttl := in.TTL
	if ttl <= 0 {
		ttl = s.cfg.OutboxTTL
	}
	nowISO := dal.FormatISO(now)
	expISO := dal.FormatISO(now.Add(ttl))
	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		var idErr error
		reqID, idErr = constants.NewPrefixedIDAt(constants.PrefixPeerOutbox, now)
		if idErr != nil {
			return nil, idErr
		}
	}

	po := tx.PeerOutbox
	if in.CoalesceKey != nil && strings.TrimSpace(*in.CoalesceKey) != "" {
		ck := strings.TrimSpace(*in.CoalesceKey)
		existing, qErr := po.WithContext(ctx).
			Where(
				po.PeerID.Eq(in.PeerID),
				po.CoalesceKey.Eq(ck),
				po.Status.Eq(OutboxStatusPending),
			).
			First()
		if qErr == nil && existing != nil {
			existing.RequestID = reqID
			existing.Method = in.Method
			existing.PayloadJSON = string(rawPayload)
			existing.ExpiresAt = expISO
			existing.UpdatedAt = nowISO
			if uErr := po.WithContext(ctx).Save(existing); uErr != nil {
				return nil, uErr
			}
			return existing, nil
		}
		if qErr != nil && !errors.Is(qErr, gorm.ErrRecordNotFound) {
			return nil, qErr
		}
	}

	activeCnt, err := po.WithContext(ctx).
		Where(
			po.PeerID.Eq(in.PeerID),
			po.Status.In(OutboxStatusPending, OutboxStatusSending, OutboxStatusHeld),
		).
		Count()
	if err != nil {
		return nil, err
	}
	if int(activeCnt) >= s.cfg.MaxOutboxPerPeer {
		return nil, errno.RateLimited.WithMessage("Peer outbox queue quota exceeded for target server.")
	}

	obxID, err := constants.NewPrefixedIDAt(constants.PrefixPeerOutbox, now)
	if err != nil {
		return nil, err
	}
	var ckPtr *string
	if in.CoalesceKey != nil && strings.TrimSpace(*in.CoalesceKey) != "" {
		ck := strings.TrimSpace(*in.CoalesceKey)
		ckPtr = &ck
	}
	row := &model.PeerOutbox{
		ID:              obxID,
		PeerID:          in.PeerID,
		ConversationKey: strings.TrimSpace(in.ConversationKey),
		CoalesceKey:     ckPtr,
		RequestID:       reqID,
		Method:          in.Method,
		PayloadJSON:     string(rawPayload),
		Status:          OutboxStatusPending,
		Attempts:        0,
		ExpiresAt:       expISO,
		CreatedAt:       nowISO,
		UpdatedAt:       nowISO,
	}
	if err := po.WithContext(ctx).Create(row); err != nil {
		return nil, err
	}
	return row, nil
}

// TriggerOutboxDrain asynchronously drains ready peer_outbox entries for peerID
// with per-peer single-flight coordination and lifecycle WaitGroup tracking so
// Close drains in-flight workers before SQLite pools close.
func (s *Service) TriggerOutboxDrain(ctx context.Context, peerID string) {
	cleanID := strings.TrimSpace(peerID)
	if cleanID == "" {
		return
	}
	s.lifecycleMu.Lock()
	if s.closed {
		s.lifecycleMu.Unlock()
		return
	}
	bgParent := s.bgCtx
	s.drainMu.Lock()
	if s.drainingPeers[cleanID] {
		// Record a dirty trigger so the active worker immediately runs one more
		// pass upon finishing instead of waiting for the periodic sweep timer.
		s.drainAgain[cleanID] = true
		s.drainMu.Unlock()
		s.lifecycleMu.Unlock()
		return
	}
	s.drainingPeers[cleanID] = true
	delete(s.drainAgain, cleanID)
	s.drainMu.Unlock()
	s.bgWg.Add(1)
	s.lifecycleMu.Unlock()

	detachedCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(detachedCtx, func() {
		defer s.bgWg.Done()
		defer func() {
			s.drainMu.Lock()
			delete(s.drainingPeers, cleanID)
			delete(s.drainAgain, cleanID)
			s.drainMu.Unlock()
		}()
		for {
			runCtx, cancel := context.WithTimeout(detachedCtx, 2*time.Minute)
			var stopAfter func() bool
			if bgParent != nil {
				stopAfter = context.AfterFunc(bgParent, cancel)
			}
			_ = s.DrainPeerOutboxSync(runCtx, cleanID)
			if stopAfter != nil {
				stopAfter()
			}
			cancel()

			s.drainMu.Lock()
			again := s.drainAgain[cleanID]
			delete(s.drainAgain, cleanID)
			if !again || (bgParent != nil && bgParent.Err() != nil) {
				delete(s.drainingPeers, cleanID)
				s.drainMu.Unlock()
				return
			}
			s.drainMu.Unlock()
		}
	})
}

// DrainPeerOutboxSync synchronously drains all ready, non-held peer_outbox rows
// for peerID while isolating any conversation_key that encountered a permanent
// poison error (status='held') so sibling conversations continue uninterrupted.
func (s *Service) DrainPeerOutboxSync(ctx context.Context, peerID string) error {
	peerRow, err := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Where(s.db.ReaderQuery.PairedServer.ID.Eq(peerID)).
		First()
	if err != nil || peerRow == nil || peerRow.RevokedAt != nil {
		return nil
	}
	if !s.IsPeerOnline(peerRow) {
		return nil
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	_ = s.expireDueOutboxItems(ctx, peerID, nowISO)

	po := s.db.ReaderQuery.PeerOutbox
	// Recover any stale 'sending' items left behind by an interrupted drain.
	_, _ = s.db.WriterQuery.PeerOutbox.WithContext(ctx).
		Where(
			s.db.WriterQuery.PeerOutbox.PeerID.Eq(peerID),
			s.db.WriterQuery.PeerOutbox.Status.Eq(OutboxStatusSending),
		).
		UpdateSimple(
			s.db.WriterQuery.PeerOutbox.Status.Value(OutboxStatusPending),
			s.db.WriterQuery.PeerOutbox.UpdatedAt.Value(nowISO),
		)

	heldRows, err := po.WithContext(ctx).
		Where(po.PeerID.Eq(peerID), po.Status.Eq(OutboxStatusHeld)).
		Find()
	if err != nil {
		return err
	}
	heldConvs := make(map[string]bool, len(heldRows))
	for _, hr := range heldRows {
		if hr.ConversationKey != "" {
			heldConvs[hr.ConversationKey] = true
		}
	}

	pendingRows, err := po.WithContext(ctx).
		Where(po.PeerID.Eq(peerID), po.Status.Eq(OutboxStatusPending)).
		Order(po.CreatedAt.Asc(), po.ID.Asc()).
		Limit(256).
		Find()
	if err != nil {
		return err
	}

	for _, item := range pendingRows {
		if ctx.Err() != nil || !s.IsPeerOnline(peerRow) {
			break
		}
		if item.ConversationKey != "" && heldConvs[item.ConversationKey] {
			// Skip subsequent frames in an isolated poison conversation while
			// allowing other conversations on this peer to proceed.
			continue
		}
		if item.NextRetryAt != nil && *item.NextRetryAt > nowISO {
			continue
		}
		haltPeerDrain := s.deliverSingleOutboxItem(ctx, peerRow, item, heldConvs)
		if haltPeerDrain {
			break
		}
	}
	return nil
}

func (s *Service) deliverSingleOutboxItem(
	ctx context.Context,
	peerRow *model.PairedServer,
	item *model.PeerOutbox,
	heldConvs map[string]bool,
) (haltPeerDrain bool) {
	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	wpo := s.db.WriterQuery.PeerOutbox

	upd, err := wpo.WithContext(ctx).
		Where(wpo.ID.Eq(item.ID), wpo.Status.Eq(OutboxStatusPending)).
		UpdateSimple(wpo.Status.Value(OutboxStatusSending), wpo.UpdatedAt.Value(nowISO))
	if err != nil || upd.RowsAffected == 0 {
		return false
	}

	envelopePayload, err := injectRequestIDIntoJSON(json.RawMessage(item.PayloadJSON), item.RequestID)
	if err != nil {
		reason := fmt.Sprintf("corrupt outbox payload: %v", err)
		s.markOutboxHeld(ctx, item, reason)
		if item.ConversationKey != "" {
			heldConvs[item.ConversationKey] = true
		}
		return false
	}

	respRaw, rpcErr := s.transport.SendRPC(
		ctx,
		peerRow.ID,
		TunnelChannelPeer,
		item.Method,
		envelopePayload,
		s.cfg.RPCTimeout,
	)
	if rpcErr == nil {
		doneISO := dal.FormatISO(s.nowFunc())
		_, _ = wpo.WithContext(ctx).
			Where(wpo.ID.Eq(item.ID)).
			UpdateSimple(
				wpo.Status.Value(OutboxStatusAcked),
				wpo.Attempts.Value(item.Attempts+1),
				wpo.UpdatedAt.Value(doneISO),
			)
		s.onOutboxItemAcked(ctx, peerRow, item, respRaw, doneISO)
		return false
	}

	if isPermanentOutboxError(rpcErr) {
		reason := rpcErr.Error()
		s.markOutboxHeld(ctx, item, reason)
		if item.ConversationKey != "" {
			heldConvs[item.ConversationKey] = true
		}
		logger.WarnErr(ctx, "peer outbox isolated poison message to held state", rpcErr,
			"peer_id", peerRow.ID, "outbox_id", item.ID, "conversation_key", item.ConversationKey)
		return false
	}

	// Transient transport / timeout failure: schedule retry backoff and stop draining this peer.
	nextAttempt := item.Attempts + 1
	retryDelay := min(time.Duration(1<<min(nextAttempt, 4))*time.Second, 15*time.Second)
	nextRetryISO := dal.FormatISO(s.nowFunc().Add(retryDelay))
	errStr := rpcErr.Error()
	_, _ = wpo.WithContext(ctx).
		Where(wpo.ID.Eq(item.ID)).
		UpdateSimple(
			wpo.Status.Value(OutboxStatusPending),
			wpo.Attempts.Value(nextAttempt),
			wpo.LastError.Value(errStr),
			wpo.NextRetryAt.Value(nextRetryISO),
			wpo.UpdatedAt.Value(dal.FormatISO(s.nowFunc())),
		)
	return true
}

func (s *Service) markOutboxHeld(ctx context.Context, item *model.PeerOutbox, reason string) {
	nowISO := dal.FormatISO(s.nowFunc())
	wpo := s.db.WriterQuery.PeerOutbox
	_, _ = wpo.WithContext(ctx).
		Where(wpo.ID.Eq(item.ID)).
		UpdateSimple(
			wpo.Status.Value(OutboxStatusHeld),
			wpo.HeldReason.Value(reason),
			wpo.LastError.Value(reason),
			wpo.Attempts.Value(item.Attempts+1),
			wpo.UpdatedAt.Value(nowISO),
		)
}

// expireDueOutboxItems marks expired pending peer_outbox entries as expired
// (for peerID if non-empty, or across ALL peers when peerID == "" during
// offline maintenance sweeps), converges any associated queued_offline
// peer_links and local shadow delegation_tasks to failed, resolves waiting
// event_waits, and wakes local task/ask waiters.
func (s *Service) expireDueOutboxItems(ctx context.Context, peerID, nowISO string) error {
	po := s.db.ReaderQuery.PeerOutbox
	q := po.WithContext(ctx).
		Where(
			po.Status.Eq(OutboxStatusPending),
			po.ExpiresAt.Lte(nowISO),
		)
	if strings.TrimSpace(peerID) != "" {
		q = q.Where(po.PeerID.Eq(strings.TrimSpace(peerID)))
	}
	expiredRows, err := q.Find()
	if err != nil || len(expiredRows) == 0 {
		return err
	}

	const expireMsg = "Offline queue TTL expired before peer reconnected."
	resJSON := mustMarshalJSONString(map[string]any{
		"error_code":      errno.Timeout.Code,
		"failure_summary": expireMsg,
	})

	type expiredTaskNotice struct {
		task       *model.DelegationTask
		dispatchID string
		remoteBot  string
	}
	var (
		expiredTasks  []expiredTaskNotice
		expiredLinks  []string
		resolvedWaits []ports.ResolvedEventWait
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		var events []dal.OutboxEvent
		for _, r := range expiredRows {
			upd, uErr := tx.PeerOutbox.WithContext(ctx).
				Where(tx.PeerOutbox.ID.Eq(r.ID), tx.PeerOutbox.Status.Eq(OutboxStatusPending)).
				UpdateSimple(
					tx.PeerOutbox.Status.Value(OutboxStatusExpired),
					tx.PeerOutbox.LastError.Value(expireMsg),
					tx.PeerOutbox.UpdatedAt.Value(nowISO),
				)
			if uErr != nil {
				return nil, uErr
			}
			if upd.RowsAffected == 0 || r.ConversationKey == "" {
				continue
			}

			link, lErr := tx.PeerLink.WithContext(ctx).
				Where(
					tx.PeerLink.ID.Eq(r.ConversationKey),
					tx.PeerLink.State.Eq("queued_offline"),
				).
				First()
			if lErr != nil {
				if errors.Is(lErr, gorm.ErrRecordNotFound) {
					continue
				}
				return nil, lErr
			}
			if _, luErr := tx.PeerLink.WithContext(ctx).
				Where(tx.PeerLink.ID.Eq(link.ID), tx.PeerLink.State.Eq("queued_offline")).
				UpdateSimple(
					tx.PeerLink.State.Value("failed"),
					tx.PeerLink.ErrorCode.Value(errno.Timeout.Code),
					tx.PeerLink.ErrorMessage.Value(expireMsg),
					tx.PeerLink.UpdatedAt.Value(nowISO),
				); luErr != nil {
				return nil, luErr
			}
			expiredLinks = append(expiredLinks, link.ID)

			if link.Direction == "outbound" && link.Kind == "delegate" && link.LocalRefID != "" {
				taskRow, tErr := tx.DelegationTask.WithContext(ctx).
					Where(tx.DelegationTask.ID.Eq(link.LocalRefID)).
					First()
				if tErr == nil && taskRow != nil &&
					(taskRow.Status == string(swarm.SwarmTaskPending) || taskRow.Status == string(swarm.SwarmTaskRunning)) {
					nextRev := taskRow.Revision + 1
					if _, tuErr := tx.DelegationTask.WithContext(ctx).
						Where(tx.DelegationTask.ID.Eq(taskRow.ID)).
						UpdateSimple(
							tx.DelegationTask.Status.Value(string(swarm.SwarmTaskFailed)),
							tx.DelegationTask.ResultJSON.Value(resJSON),
							tx.DelegationTask.Revision.Value(nextRev),
							tx.DelegationTask.UpdatedAt.Value(nowISO),
						); tuErr != nil {
						return nil, tuErr
					}
					taskRow.Status = string(swarm.SwarmTaskFailed)
					taskRow.ResultJSON = &resJSON
					taskRow.Revision = nextRev
					taskRow.UpdatedAt = nowISO
					expiredTasks = append(expiredTasks, expiredTaskNotice{
						task:       taskRow,
						dispatchID: derefStr(taskRow.ActiveDispatchID),
						remoteBot:  link.RemoteBotRef,
					})

					matchRefs := []string{taskRow.ID}
					if taskRow.ActiveDispatchID != nil && *taskRow.ActiveDispatchID != "" {
						matchRefs = append(matchRefs, *taskRow.ActiveDispatchID)
						_, _ = tx.DelegationDispatch.WithContext(ctx).
							Where(tx.DelegationDispatch.ID.Eq(*taskRow.ActiveDispatchID)).
							UpdateSimple(
								tx.DelegationDispatch.Status.Value(string(swarm.SwarmDispatchFailed)),
								tx.DelegationDispatch.EndedAt.Value(nowISO),
								tx.DelegationDispatch.ProgressNote.Value(expireMsg),
							)
					}
					if s.cfg.EventWaits != nil {
						rw, ewEvs, ewErr := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", matchRefs, nowISO)
						if ewErr != nil {
							return nil, ewErr
						}
						resolvedWaits = append(resolvedWaits, rw...)
						events = append(events, ewEvs...)
					}
				}
			} else if link.Direction == "outbound" && link.Kind == "mail" && link.LocalRefID != "" && s.cfg.EventWaits != nil {
				rw, ewEvs, ewErr := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "mail_reply", []string{link.LocalRefID}, nowISO)
				if ewErr != nil {
					return nil, ewErr
				}
				resolvedWaits = append(resolvedWaits, rw...)
				events = append(events, ewEvs...)
			}
		}
		return events, nil
	}); err != nil {
		return err
	}

	if s.cfg.Swarm != nil {
		for _, et := range expiredTasks {
			s.cfg.Swarm.NotifyExternalTaskState(ctx, et.task, et.dispatchID, et.remoteBot, swarm.SwarmTaskFailed, et.task.ResultJSON)
		}
	}
	for _, lid := range expiredLinks {
		s.wakeAskWaiter(lid, &peerMailReplyWire{
			InitiatorLinkID: lid,
			FromBotName:     "system",
			Body:            expireMsg,
			Rejected:        true,
		})
	}
	if len(resolvedWaits) > 0 && s.cfg.EventWaits != nil {
		s.cfg.EventWaits.DispatchResolvedWakes(ctx, resolvedWaits, expireMsg)
	}
	return nil
}

func isPermanentOutboxError(err error) bool {
	if appErr, ok := errno.AsError(err); ok {
		if appErr.Retryable() {
			return false
		}
		st := appErr.HTTPStatus()
		return st >= 400 && st < 500 && st != http.StatusTooManyRequests
	}
	return false
}

// ExecuteIdempotentMutation deduplicates an inbound mutating peer RPC keyed by
// (callerServerID, requestID) and payload_hash against peer_mutation_receipts:
//   - Replaying the exact same (request_id, payload_hash) returns the cached
//     response without re-running mutationFn.
//   - Reusing request_id with a different payload_hash returns 409
//     common.idempotency_conflict (Permanent=true, triggers sender held_reason).
//   - On first execution, mutationFn commits business state + WriteReceiptInTx
//     inside a single WriteTx and runs post-commit local wakeups BEFORE
//     returning the serialized response to the caller tunnel.
func (s *Service) ExecuteIdempotentMutation(
	ctx context.Context,
	callerServerID string,
	requestID string,
	method string,
	rawPayload json.RawMessage,
	mutationFn func(ctx context.Context, payloadHash string) (json.RawMessage, error),
) (json.RawMessage, error) {
	cleanCaller := strings.TrimSpace(callerServerID)
	cleanReqID := strings.TrimSpace(requestID)
	if cleanCaller == "" || cleanReqID == "" {
		return nil, errno.ValidationError.WithMessage("caller_server_id and request_id are required for peer mutation.")
	}
	payloadHash := ComputePayloadHash(canonicalPayloadWithoutReqID(rawPayload))

	pmr := s.db.ReaderQuery.PeerMutationReceipt
	existing, err := pmr.WithContext(ctx).
		Where(pmr.CallerServerID.Eq(cleanCaller), pmr.RequestID.Eq(cleanReqID)).
		First()
	if err == nil && existing != nil {
		if existing.PayloadHash != payloadHash {
			return nil, errno.IdempotencyConflict.WithMessage(
				fmt.Sprintf("Peer request_id %q reused with different payload hash.", cleanReqID),
			)
		}
		return json.RawMessage(existing.ResponseJSON), nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	resp, mutErr := mutationFn(ctx, payloadHash)
	if mutErr == nil {
		return resp, nil
	}
	// If a concurrent request committed the same (caller_server_id, request_id)
	// receipt while mutationFn ran, mutationFn's WriteTx rolled back cleanly
	// without committing duplicate domain rows; check the committed receipt now.
	dup, qErr := pmr.WithContext(ctx).
		Where(pmr.CallerServerID.Eq(cleanCaller), pmr.RequestID.Eq(cleanReqID)).
		First()
	if qErr == nil && dup != nil {
		if dup.PayloadHash != payloadHash {
			return nil, errno.IdempotencyConflict.WithMessage(
				fmt.Sprintf("Peer request_id %q reused with different payload hash.", cleanReqID),
			)
		}
		return json.RawMessage(dup.ResponseJSON), nil
	}
	return nil, mutErr
}

// WriteReceiptInTx persists an idempotency receipt inside the same WriteTx as
// the receiver's business state mutation. Any duplicate-key error is always
// returned so the outer WriteTx rolls back cleanly without leaving duplicate
// business rows; ExecuteIdempotentMutation then resolves the committed receipt.
func (s *Service) WriteReceiptInTx(
	ctx context.Context,
	tx *query.Query,
	callerServerID string,
	requestID string,
	method string,
	payloadHash string,
	response any,
	now time.Time,
) (json.RawMessage, error) {
	respRaw, err := marshalAnyJSON(response)
	if err != nil {
		return nil, err
	}
	nowISO := dal.FormatISO(now)
	expISO := dal.FormatISO(now.Add(s.cfg.ReceiptRetention))
	row := &model.PeerMutationReceipt{
		CallerServerID: strings.TrimSpace(callerServerID),
		RequestID:      strings.TrimSpace(requestID),
		Method:         method,
		PayloadHash:    payloadHash,
		StatusCode:     http.StatusOK,
		ResponseJSON:   string(respRaw),
		CreatedAt:      nowISO,
		ExpiresAt:      expISO,
	}
	if err := tx.PeerMutationReceipt.WithContext(ctx).Create(row); err != nil {
		return nil, err
	}
	return respRaw, nil
}

// PruneMutationReceipts enforces the 30-day TTL and 10,000-row cap on
// peer_mutation_receipts using dialect-neutral queries.
func (s *Service) PruneMutationReceipts(ctx context.Context, now time.Time) error {
	nowISO := dal.FormatISO(now)
	wpmr := s.db.WriterQuery.PeerMutationReceipt
	if _, err := wpmr.WithContext(ctx).Where(wpmr.ExpiresAt.Lte(nowISO)).Delete(); err != nil {
		return err
	}

	rpmr := s.db.ReaderQuery.PeerMutationReceipt
	total, err := rpmr.WithContext(ctx).Count()
	if err != nil || int(total) <= s.cfg.MaxReceipts {
		return err
	}
	excess := int(total) - s.cfg.MaxReceipts
	oldest, err := rpmr.WithContext(ctx).
		Order(rpmr.CreatedAt.Asc()).
		Limit(excess).
		Find()
	if err != nil {
		return err
	}
	for _, r := range oldest {
		_, _ = wpmr.WithContext(ctx).
			Where(wpmr.CallerServerID.Eq(r.CallerServerID), wpmr.RequestID.Eq(r.RequestID)).
			Delete()
	}
	return nil
}

func marshalAnyJSON(v any) (json.RawMessage, error) {
	switch raw := v.(type) {
	case json.RawMessage:
		if len(raw) == 0 {
			return json.RawMessage("{}"), nil
		}
		return raw, nil
	case []byte:
		if len(raw) == 0 {
			return json.RawMessage("{}"), nil
		}
		return json.RawMessage(raw), nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(b), nil
	}
}

func injectRequestIDIntoJSON(raw json.RawMessage, reqID string) (json.RawMessage, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("expected json object: %w", err)
	}
	if existing, ok := obj["request_id"].(string); !ok || strings.TrimSpace(existing) == "" {
		obj["request_id"] = reqID
	}
	out, err := json.Marshal(obj)
	return json.RawMessage(out), err
}

func canonicalPayloadWithoutReqID(raw json.RawMessage) []byte {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw
	}
	delete(obj, "request_id")
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return b
}
