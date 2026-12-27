package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// handleInboundTunnelRequest authenticates trust_revision and routes incoming
// full-duplex WebSocket RPC frames across TunnelChannelPeer ("peer") and the
// reserved TunnelChannelExec ("exec") seam.
func (s *Service) handleInboundTunnelRequest(
	ctx context.Context,
	peerID string,
	peerServerID string,
	frame TunnelFrame,
) TunnelFrame {
	respFrame := TunnelFrame{
		Type:      FrameTypeResp,
		Channel:   frame.Channel,
		ID:        frame.ID,
		Method:    frame.Method,
		Timestamp: s.nowFunc().UnixMilli(),
	}

	peerRow, err := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Where(s.db.ReaderQuery.PairedServer.ID.Eq(peerID)).
		First()
	if err != nil || peerRow == nil || peerRow.RevokedAt != nil {
		respFrame.Error = toTunnelRPCError(errno.AuthForbidden.WithMessage("Paired server is unknown or revoked."))
		return respFrame
	}
	if frame.TrustRev <= 0 || frame.TrustRev != peerRow.TrustRevision {
		respFrame.Error = toTunnelRPCError(errno.AuthForbidden.WithMessage("Invalid or stale peer trust_revision."))
		return respFrame
	}

	channel := frame.Channel
	if channel == "" {
		channel = TunnelChannelPeer
	}
	if channel == TunnelChannelExec {
		h := s.execChannelHandler()
		if h == nil {
			respFrame.Error = toTunnelRPCError(errno.ServiceUnavailable.WithMessage("Remote execution channel is not enabled on this server."))
			return respFrame
		}
		payload, hErr := h(ctx, peerID, peerServerID, frame.Method, frame.Payload)
		if hErr != nil {
			respFrame.Error = toTunnelRPCError(hErr)
			return respFrame
		}
		respFrame.Payload = payload
		return respFrame
	}
	if channel != TunnelChannelPeer {
		respFrame.Error = toTunnelRPCError(errno.InvalidRequest.WithMessage(fmt.Sprintf("Unsupported peer tunnel channel %q.", channel)))
		return respFrame
	}

	var (
		outPayload json.RawMessage
		rpcErr     error
	)
	switch frame.Method {
	case rpcMethodMailDeliver:
		outPayload, rpcErr = s.handleInboundMailDeliver(ctx, peerRow, frame.Payload)
	case rpcMethodMailReply:
		outPayload, rpcErr = s.handleInboundMailReply(ctx, peerRow, frame.Payload)
	case rpcMethodDelegateStart:
		outPayload, rpcErr = s.handleInboundDelegateStart(ctx, peerRow, frame.Payload)
	case rpcMethodDelegateFollowup:
		outPayload, rpcErr = s.handleInboundDelegateFollowup(ctx, peerRow, frame.Payload)
	case rpcMethodDelegateCancel:
		outPayload, rpcErr = s.handleInboundDelegateCancel(ctx, peerRow, frame.Payload)
	case rpcMethodDelegateEvent:
		outPayload, rpcErr = s.handleInboundDelegateEvent(ctx, peerRow, frame.Payload)
	case rpcMethodBotsSync:
		outPayload, rpcErr = s.handleInboundBotsSync(ctx)
	case rpcMethodProxyHTTP:
		outPayload, rpcErr = s.handleInboundProxyHTTP(ctx, peerRow, frame.Payload)
	default:
		rpcErr = errno.NotFound.WithMessage(fmt.Sprintf("Unknown peer RPC method %q.", frame.Method))
	}
	if rpcErr != nil {
		respFrame.Error = toTunnelRPCError(rpcErr)
		return respFrame
	}
	respFrame.Payload = outPayload
	return respFrame
}

func toTunnelRPCError(err error) *TunnelRPCError {
	if err == nil {
		return nil
	}
	if appErr, ok := errno.AsError(err); ok {
		st := appErr.HTTPStatus()
		perm := !appErr.Retryable() && st >= 400 && st < 500 && st != http.StatusTooManyRequests
		return &TunnelRPCError{
			Code:      appErr.Code(),
			Status:    st,
			Message:   appErr.Detail(),
			Permanent: perm,
		}
	}
	return &TunnelRPCError{
		Code:    errno.InternalError.Code,
		Status:  http.StatusInternalServerError,
		Message: err.Error(),
	}
}

func (s *Service) handleInboundBotsSync(ctx context.Context) (json.RawMessage, error) {
	bots := s.collectLocalBotSummaries(ctx)
	raw, err := json.Marshal(bots)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// handleInboundMailDeliver receives peer.mail.deliver, enforces 1-hop limit
// and peer_allowances (creating a plain-text sanitized peer_ask inbox card when
// policy == "ask"), commits idempotently with peer_mutation_receipts, and wakes
// the local target Bot session.
func (s *Service) handleInboundMailDeliver(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	var wire peerMailDeliverWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer.mail.deliver payload.")
	}
	if wire.OriginHop > 1 {
		return nil, errno.PolicyBlocked.WithMessage("Multi-hop cross-peer forwarding (origin_hop > 1) is forbidden.")
	}
	if wire.OriginHop <= 0 {
		wire.OriginHop = 1
	}

	return s.ExecuteIdempotentMutation(ctx, peerRow.ServerID, wire.RequestID, rpcMethodMailDeliver, raw,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			router := routing.NewScopedBotRouter(s.db)
			targetBot, err := router.LookupTargetBot(ctx, wire.To)
			if err != nil {
				return nil, err
			}
			policy := s.lookupInboundPolicy(ctx, peerRow.Fingerprint, targetBot.ID)
			if policy == policyDeny {
				return nil, errno.AuthForbidden.WithMessage(
					fmt.Sprintf("Inbound peer requests from %q to bot %q are denied by policy.", peerRow.Name, targetBot.Name),
				)
			}

			now := s.nowFunc()
			nowISO := dal.FormatISO(now)
			linkID, err := constants.NewPrefixedIDAt(constants.PrefixPeerLink, now)
			if err != nil {
				return nil, err
			}

			if policy == policyAsk {
				inbID, idErr := constants.NewPrefixedIDAt(constants.PrefixInboxItem, now)
				if idErr != nil {
					return nil, idErr
				}
				linkRow := &model.PeerLink{
					ID:              linkID,
					PeerID:          peerRow.ID,
					PeerServerID:    peerRow.ServerID,
					Direction:       "inbound",
					Kind:            "mail",
					OriginHop:       wire.OriginHop,
					ConversationKey: wire.InitiatorLinkID,
					RemoteRefID:     wire.InitiatorMsgID,
					LocalBotID:      &targetBot.ID,
					RemoteBotRef:    wire.FromBotName,
					InboxItemID:     &inbID,
					State:           "pending_approval",
					Freshness:       freshnessLive,
					PayloadJSON:     string(raw),
					CreatedAt:       nowISO,
					UpdatedAt:       nowISO,
				}
				ack := peerMailDeliverAck{
					OK:              true,
					Status:          "pending_approval",
					RemoteLinkID:    linkID,
					InboxItemID:     &inbID,
					PendingApproval: true,
				}
				var receiptResp json.RawMessage
				if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
					_, ev, cErr := s.createPeerAskCardInTx(
						ctx, tx, peerRow, targetBot, linkRow,
						"mail:"+wire.Kind, wire.FromBotName, wire.Kind, wire.Body, nowISO,
					)
					if cErr != nil {
						return nil, cErr
					}
					if err := tx.PeerLink.WithContext(ctx).Create(linkRow); err != nil {
						return nil, err
					}
					rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodMailDeliver, payloadHash, ack, now)
					if rErr != nil {
						return nil, rErr
					}
					receiptResp = rr
					return []dal.OutboxEvent{ev}, nil
				}); err != nil {
					return nil, err
				}
				return receiptResp, nil
			}

			// policyAlwaysAllow: resolve target session, persist message + link + receipt in one WriteTx, then wake.
			resolved, err := router.ResolveMailTarget(ctx, routing.ResolveMailTargetOptions{
				Target:     targetBot.ID,
				NewSession: wire.NewSession,
				FromBotID:  targetBot.ID,
				Title:      SanitizePeerPlainText(wire.Body, 64, true),
			})
			if err != nil {
				return nil, err
			}
			msgID, err := constants.NewPrefixedIDAt(constants.PrefixBotMessage, now)
			if err != nil {
				return nil, err
			}
			msgRow := buildInboundPeerMailRow(msgID, peerRow, targetBot.ID, resolved.SessionID, wire, linkID, nowISO)
			linkRow := &model.PeerLink{
				ID:              linkID,
				PeerID:          peerRow.ID,
				PeerServerID:    peerRow.ServerID,
				Direction:       "inbound",
				Kind:            "mail",
				OriginHop:       wire.OriginHop,
				ConversationKey: wire.InitiatorLinkID,
				LocalRefID:      msgID,
				RemoteRefID:     wire.InitiatorMsgID,
				LocalBotID:      &targetBot.ID,
				LocalSessionID:  optionalStrPtr(resolved.SessionID),
				RemoteBotRef:    wire.FromBotName,
				State:           "running",
				Freshness:       freshnessLive,
				PayloadJSON:     string(raw),
				CreatedAt:       nowISO,
				UpdatedAt:       nowISO,
			}
			ack := peerMailDeliverAck{
				OK:              true,
				Status:          "delivered",
				RemoteLinkID:    linkID,
				RemoteMessageID: msgID,
			}

			var receiptResp json.RawMessage
			if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
					return nil, err
				}
				if err := tx.PeerLink.WithContext(ctx).Create(linkRow); err != nil {
					return nil, err
				}
				rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodMailDeliver, payloadHash, ack, now)
				if rErr != nil {
					return nil, rErr
				}
				receiptResp = rr
				return []dal.OutboxEvent{{
					Entity:   "bot_message",
					Action:   dal.ChangeActionCreated,
					EntityID: msgID,
					Scope:    routing.BotMessageOutboxScope(msgRow, resolved.SessionID),
					Patch:    map[string]any{"kind": msgRow.Kind, "status": msgRow.Status, "peer_id": peerRow.ID},
				}}, nil
			}); err != nil {
				return nil, err
			}

			if s.cfg.Mailbox != nil {
				s.cfg.Mailbox.DeliverExternalMessage(ctx, msgRow)
			}
			return receiptResp, nil
		},
	)
}

// handleInboundMailReply imports a reverse peer.mail.reply inside a single
// WriteTx (updating peer_links + creating local reply BotMessage + resolving
// matching mail_reply event_waits + writing peer_mutation_receipts), wakes the
// local waiting session or inline ask waiter BEFORE returning ACK to the peer.
func (s *Service) handleInboundMailReply(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	var wire peerMailReplyWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer.mail.reply payload.")
	}
	return s.ExecuteIdempotentMutation(ctx, peerRow.ServerID, wire.RequestID, rpcMethodMailReply, raw,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			pl := s.db.ReaderQuery.PeerLink
			link, err := pl.WithContext(ctx).
				Where(pl.ID.Eq(wire.InitiatorLinkID), pl.PeerID.Eq(peerRow.ID), pl.Direction.Eq("outbound")).
				First()
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.WithMessage(fmt.Sprintf("Outbound peer mail link %q was not found.", wire.InitiatorLinkID))
				}
				return nil, err
			}

			now := s.nowFunc()
			nowISO := dal.FormatISO(now)
			replyMsgID, err := constants.NewPrefixedIDAt(constants.PrefixBotMessage, now)
			if err != nil {
				return nil, err
			}

			localBotID := derefStr(link.LocalBotID)
			localSID := derefStr(link.LocalSessionID)
			replyPayload := mustMarshalJSONString(map[string]any{
				"body":            wire.Body,
				"from_peer":       peerRow.Name,
				"peer_id":         peerRow.ID,
				"from_remote_bot": wire.FromBotName,
				"peer_link_id":    link.ID,
				"rejected":        wire.Rejected,
			})
			replyRow := &model.BotMessage{
				ID:            replyMsgID,
				FromSessionID: nil,
				FromBotID:     localBotID,
				ToSessionID:   optionalStrPtr(localSID),
				ToBotID:       localBotID,
				ReplyToMsgID:  optionalStrPtr(link.LocalRefID),
				Kind:          string(mailbox.BotMessageKindReply),
				PayloadJSON:   replyPayload,
				Status:        string(mailbox.BotMessageStatusPending),
				AwaitsAnswer:  0,
				CreatedAt:     nowISO,
			}

			nextState := "completed"
			if wire.Rejected {
				nextState = "failed"
			}
			var (
				resolvedWaits []ports.ResolvedEventWait
				receiptResp   json.RawMessage
			)
			ack := map[string]any{"ok": true, "local_reply_id": replyMsgID}

			if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				if localBotID != "" {
					if err := tx.BotMessage.WithContext(ctx).Create(replyRow); err != nil {
						return nil, err
					}
				}
				_, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
					tx.PeerLink.State.Value(nextState),
					tx.PeerLink.Freshness.Value(freshnessLive),
					tx.PeerLink.ReconnectDeadlineAt.Null(),
					tx.PeerLink.ResultJSON.Value(replyPayload),
					tx.PeerLink.LastSyncedAt.Value(nowISO),
					tx.PeerLink.UpdatedAt.Value(nowISO),
				)
				if uErr != nil {
					return nil, uErr
				}
				var events []dal.OutboxEvent
				if s.cfg.EventWaits != nil {
					refs := []string{link.ID}
					if link.LocalRefID != "" {
						refs = append(refs, link.LocalRefID)
					}
					rw, ewEvs, ewErr := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "mail_reply", refs, nowISO)
					if ewErr != nil {
						return nil, ewErr
					}
					resolvedWaits = rw
					events = append(events, ewEvs...)
				}
				rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodMailReply, payloadHash, ack, now)
				if rErr != nil {
					return nil, rErr
				}
				receiptResp = rr
				if localBotID != "" {
					events = append(events, dal.OutboxEvent{
						Entity:   "bot_message",
						Action:   dal.ChangeActionCreated,
						EntityID: replyMsgID,
						Scope:    routing.BotMessageOutboxScope(replyRow, localSID),
						Patch:    map[string]any{"kind": "reply", "status": "pending", "peer_id": peerRow.ID},
					})
				}
				return events, nil
			}); err != nil {
				return nil, err
			}

			// Wake inline ask waiter or cold-deliver to the local session BEFORE sending ACK.
			hotWoken := s.wakeAskWaiter(link.ID, &wire)
			if !hotWoken && localBotID != "" && localSID != "" && s.cfg.Mailbox != nil {
				s.cfg.Mailbox.DeliverExternalMessage(ctx, replyRow)
			}
			if len(resolvedWaits) > 0 && s.cfg.EventWaits != nil {
				s.cfg.EventWaits.DispatchResolvedWakes(ctx, resolvedWaits, fmt.Sprintf("Cross-peer reply from %s@%s: %s", wire.FromBotName, peerRow.Name, SanitizePeerPlainText(wire.Body, 160, true)))
			}
			return receiptResp, nil
		},
	)
}

// handleInboundDelegateStart receives peer.delegate.start, enforces 1-hop limit
// and peer_allowances (creating a plain-text sanitized peer_ask card when policy
// is "ask"), spawns the local worker task via swarm.Service when allowed, and
// persists peer_links + peer_mutation_receipts atomically.
func (s *Service) handleInboundDelegateStart(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	var wire peerDelegateStartWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer.delegate.start payload.")
	}
	if wire.OriginHop > 1 {
		return nil, errno.PolicyBlocked.WithMessage("Multi-hop cross-peer forwarding (origin_hop > 1) is forbidden.")
	}
	if wire.OriginHop <= 0 {
		wire.OriginHop = 1
	}

	return s.ExecuteIdempotentMutation(ctx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateStart, raw,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			if s.cfg.Swarm == nil {
				return nil, errno.ServiceUnavailable.WithMessage("Delegation service is not configured on target peer.")
			}
			router := routing.NewScopedBotRouter(s.db)
			targetBot, err := router.LookupTargetBot(ctx, wire.To)
			if err != nil {
				return nil, err
			}
			policy := s.lookupInboundPolicy(ctx, peerRow.Fingerprint, targetBot.ID)
			if policy == policyDeny {
				return nil, errno.AuthForbidden.WithMessage(
					fmt.Sprintf("Inbound peer delegation from %q to bot %q is denied by policy.", peerRow.Name, targetBot.Name),
				)
			}

			now := s.nowFunc()
			nowISO := dal.FormatISO(now)
			linkID, err := constants.NewPrefixedIDAt(constants.PrefixPeerLink, now)
			if err != nil {
				return nil, err
			}

			if policy == policyAsk {
				inbID, idErr := constants.NewPrefixedIDAt(constants.PrefixInboxItem, now)
				if idErr != nil {
					return nil, idErr
				}
				linkRow := &model.PeerLink{
					ID:              linkID,
					PeerID:          peerRow.ID,
					PeerServerID:    peerRow.ServerID,
					Direction:       "inbound",
					Kind:            "delegate",
					OriginHop:       wire.OriginHop,
					ConversationKey: wire.InitiatorLinkID,
					RemoteRefID:     wire.InitiatorTaskID,
					LocalBotID:      &targetBot.ID,
					RemoteBotRef:    wire.FromBotName,
					InboxItemID:     &inbID,
					State:           "pending_approval",
					Freshness:       freshnessLive,
					PayloadJSON:     string(raw),
					CreatedAt:       nowISO,
					UpdatedAt:       nowISO,
				}
				ack := peerDelegateStartAck{
					OK:              true,
					Status:          "pending_approval",
					RemoteLinkID:    linkID,
					InboxItemID:     &inbID,
					PendingApproval: true,
				}
				var receiptResp json.RawMessage
				if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
					_, ev, cErr := s.createPeerAskCardInTx(
						ctx, tx, peerRow, targetBot, linkRow,
						"delegate", wire.FromBotName, wire.Title, string(wire.Spec), nowISO,
					)
					if cErr != nil {
						return nil, cErr
					}
					if err := tx.PeerLink.WithContext(ctx).Create(linkRow); err != nil {
						return nil, err
					}
					rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateStart, payloadHash, ack, now)
					if rErr != nil {
						return nil, rErr
					}
					receiptResp = rr
					return []dal.OutboxEvent{ev}, nil
				}); err != nil {
					return nil, err
				}
				return receiptResp, nil
			}

			// Persist delegation_tasks + delegation_dispatches + peer_links +
			// peer_mutation_receipts in ONE atomic WriteTx BEFORE Swarm.Spawn
			// dispatches any worker Run, eliminating the fast-completion race.
			var receiptResp json.RawMessage
			if _, err := s.spawnInboundDelegation(ctx, router, targetBot, wire,
				func(txCtx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error {
					linkRow := &model.PeerLink{
						ID:              linkID,
						PeerID:          peerRow.ID,
						PeerServerID:    peerRow.ServerID,
						Direction:       "inbound",
						Kind:            "delegate",
						OriginHop:       wire.OriginHop,
						ConversationKey: wire.InitiatorLinkID,
						LocalRefID:      task.ID,
						RemoteRefID:     wire.InitiatorTaskID,
						LocalDispatchID: &disp.ID,
						LocalBotID:      &targetBot.ID,
						LocalSessionID:  &disp.SessionID,
						RemoteBotRef:    targetBot.Name,
						State:           "running",
						Freshness:       freshnessLive,
						PayloadJSON:     string(raw),
						CreatedAt:       nowISO,
						UpdatedAt:       nowISO,
					}
					if cErr := tx.PeerLink.WithContext(txCtx).Create(linkRow); cErr != nil {
						return cErr
					}
					ack := peerDelegateStartAck{
						OK:               true,
						Status:           task.Status,
						RemoteLinkID:     linkID,
						RemoteTaskID:     task.ID,
						RemoteDispatchID: disp.ID,
					}
					rr, rErr := s.WriteReceiptInTx(txCtx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateStart, payloadHash, ack, now)
					if rErr != nil {
						return rErr
					}
					receiptResp = rr
					return nil
				},
			); err != nil {
				return nil, err
			}
			return receiptResp, nil
		},
	)
}

func (s *Service) handleInboundDelegateFollowup(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	var wire peerDelegateFollowupWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer.delegate.followup payload.")
	}
	return s.ExecuteIdempotentMutation(ctx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateFollowup, raw,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			if s.cfg.Swarm == nil {
				return nil, errno.ServiceUnavailable.WithMessage("Delegation service is not configured.")
			}
			link, err := s.findInboundDelegateLink(ctx, peerRow.ID, wire.InitiatorLinkID, wire.RemoteLinkID)
			if err != nil {
				return nil, err
			}
			if link.LocalRefID == "" {
				return nil, errno.Conflict.WithMessage("Inbound peer delegation is still pending approval.")
			}

			// Resolve the local coordinator Bot & session persisted on the
			// inbound task so Swarm.Followup writes a FK-valid bot_messages row
			// (from_bot_id != "").
			taskRow, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
				Where(s.db.ReaderQuery.DelegationTask.ID.Eq(link.LocalRefID)).
				First()
			if tErr != nil {
				if errors.Is(tErr, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.WithMessage("Inbound peer delegation task was not found.")
				}
				return nil, tErr
			}
			callerBotID := strings.TrimSpace(derefStr(taskRow.OriginBotID))
			if callerBotID == "" {
				callerBotID = strings.TrimSpace(derefStr(link.LocalBotID))
			}
			if callerBotID == "" {
				callerBotID = strings.TrimSpace(derefStr(taskRow.AssignedBotID))
			}
			callerSessionID := strings.TrimSpace(taskRow.CoordinatorSessionID)

			// Resolve the effective target Bot BEFORE invoking Swarm.Followup
			// and enforce peer_allowances fail-closed so a peer cannot switch
			// to a denied/protected Bot via --to or continue on a Bot whose
			// policy was downgraded to deny.
			prevBotID := strings.TrimSpace(derefStr(taskRow.AssignedBotID))
			if prevBotID == "" {
				prevBotID = strings.TrimSpace(derefStr(link.LocalBotID))
			}
			targetRef := strings.TrimSpace(wire.To)
			if targetRef == "" {
				targetRef = prevBotID
			}
			router := routing.NewScopedBotRouter(s.db)
			targetBot, bErr := router.LookupTargetBot(ctx, targetRef)
			if bErr != nil {
				return nil, bErr
			}
			policy := s.lookupInboundPolicy(ctx, peerRow.Fingerprint, targetBot.ID)
			if policy == policyDeny {
				return nil, errno.AuthForbidden.WithMessage(
					fmt.Sprintf("Inbound peer delegation followup from %q to bot %q is denied by policy.", peerRow.Name, targetBot.Name),
				)
			}
			if targetBot.ID != prevBotID && policy != policyAlwaysAllow {
				return nil, errno.AuthForbidden.WithMessage(
					fmt.Sprintf("Cannot switch inbound peer delegation from %q to protected bot %q without always_allow policy.", peerRow.Name, targetBot.Name),
				)
			}

			now := s.nowFunc()
			nowISO := dal.FormatISO(now)
			var receiptResp json.RawMessage
			if _, err := s.cfg.Swarm.Followup(ctx, swarm.FollowupTaskInput{
				TaskID:          link.LocalRefID,
				To:              targetBot.ID,
				CallerSessionID: callerSessionID,
				CallerBotID:     callerBotID,
				Instruction:     wire.Instruction,
				Fresh:           wire.Fresh,
				HarnessID:       wire.HarnessID,
				Model:           wire.Model,
				ThinkingEffort:  wire.ThinkingEffort,
				Traceparent:     wire.Traceparent,
				Tracestate:      wire.Tracestate,
				DispatchRun:     wire.DispatchRun,
				OnPersistedTx: func(txCtx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error {
					if _, uErr := tx.PeerLink.WithContext(txCtx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
						tx.PeerLink.LocalBotID.Value(targetBot.ID),
						tx.PeerLink.RemoteBotRef.Value(targetBot.Name),
						tx.PeerLink.LocalDispatchID.Value(disp.ID),
						tx.PeerLink.LocalSessionID.Value(disp.SessionID),
						tx.PeerLink.State.Value("running"),
						tx.PeerLink.UpdatedAt.Value(nowISO),
					); uErr != nil {
						return uErr
					}
					ack := peerDelegateStartAck{
						OK:               true,
						Status:           task.Status,
						RemoteLinkID:     link.ID,
						RemoteTaskID:     task.ID,
						RemoteDispatchID: disp.ID,
					}
					rr, rErr := s.WriteReceiptInTx(txCtx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateFollowup, payloadHash, ack, now)
					if rErr != nil {
						return rErr
					}
					receiptResp = rr
					return nil
				},
			}); err != nil {
				return nil, err
			}
			return receiptResp, nil
		},
	)
}

func (s *Service) handleInboundDelegateCancel(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	var wire peerDelegateCancelWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer.delegate.cancel payload.")
	}
	return s.ExecuteIdempotentMutation(ctx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateCancel, raw,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			link, err := s.findInboundDelegateLink(ctx, peerRow.ID, wire.InitiatorLinkID, wire.RemoteLinkID)
			if err != nil {
				if errors.Is(err, errno.NotFound) {
					// Already gone or never reached this server: ack idempotently.
					now := s.nowFunc()
					ack := peerDelegateCancelAck{OK: true, RunCancelled: false, Status: "cancelled"}
					var receiptResp json.RawMessage
					_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
						rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateCancel, payloadHash, ack, now)
						receiptResp = rr
						return nil, rErr
					})
					return receiptResp, nil
				}
				return nil, err
			}

			now := s.nowFunc()
			nowISO := dal.FormatISO(now)
			runCancelled := false
			finalStatus := string(swarm.SwarmTaskCancelled)
			if isTerminalPeerState(link.State) {
				finalStatus = link.State
			}
			var finalResult json.RawMessage

			if link.LocalRefID != "" && s.cfg.Swarm != nil {
				res, cErr := s.cfg.Swarm.Cancel(ctx, swarm.CancelTaskInput{
					TaskID: link.LocalRefID,
					Reason: wire.Reason,
				})
				if cErr != nil && !errors.Is(cErr, errno.Conflict) && !errors.Is(cErr, errno.NotFound) {
					return nil, cErr
				}
				if res != nil {
					runCancelled = res.RunCancelled
				}
				// Always inspect the authoritative persisted task status so a
				// late stop_owed cancel arriving after offline completion never
				// overwrites completed/failed results or misreports "cancelled".
				if tRow, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
					Where(s.db.ReaderQuery.DelegationTask.ID.Eq(link.LocalRefID)).
					First(); tErr == nil && tRow != nil && isTerminalPeerState(tRow.Status) {
					finalStatus = tRow.Status
					if tRow.ResultJSON != nil && strings.TrimSpace(*tRow.ResultJSON) != "" {
						finalResult = json.RawMessage(*tRow.ResultJSON)
					}
				}
			}

			ack := peerDelegateCancelAck{
				OK:           true,
				RunCancelled: runCancelled,
				Status:       finalStatus,
				Result:       finalResult,
			}
			var receiptResp json.RawMessage
			if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				if _, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
					tx.PeerLink.State.Value(finalStatus),
					tx.PeerLink.StopOwed.Value(0),
					tx.PeerLink.UpdatedAt.Value(nowISO),
				); uErr != nil {
					return nil, uErr
				}
				if finalStatus == string(swarm.SwarmTaskCancelled) && link.InboxItemID != nil && *link.InboxItemID != "" {
					_, _ = tx.InboxItem.WithContext(ctx).
						Where(tx.InboxItem.ID.Eq(*link.InboxItemID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
						UpdateSimple(tx.InboxItem.State.Value(string(inbox.StateCancelled)), tx.InboxItem.ResolvedAt.Value(nowISO))
				}
				rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateCancel, payloadHash, ack, now)
				if rErr != nil {
					return nil, rErr
				}
				receiptResp = rr
				return nil, nil
			}); err != nil {
				return nil, err
			}
			return receiptResp, nil
		},
	)
}

// handleInboundDelegateEvent imports a remote progress or terminal completion
// event inside a single WriteTx (updating peer_links, shadow delegation_tasks,
// delegation_dispatches, work_item timeline, event_waits, and
// peer_mutation_receipts) and wakes local waiting sessions BEFORE sending ACK.
func (s *Service) handleInboundDelegateEvent(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	var wire peerDelegateEventWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer.delegate.event payload.")
	}
	return s.ExecuteIdempotentMutation(ctx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateEvent, raw,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			pl := s.db.ReaderQuery.PeerLink
			link, err := pl.WithContext(ctx).
				Where(pl.ID.Eq(wire.InitiatorLinkID), pl.PeerID.Eq(peerRow.ID), pl.Direction.Eq("outbound")).
				First()
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, errno.NotFound.WithMessage(fmt.Sprintf("Outbound peer delegation link %q was not found.", wire.InitiatorLinkID))
				}
				return nil, err
			}

			now := s.nowFunc()
			nowISO := dal.FormatISO(now)
			newStatus := swarm.TaskStatus(strings.TrimSpace(wire.Status))
			if newStatus == "" {
				newStatus = swarm.SwarmTaskRunning
			}
			isTerminal := newStatus == swarm.SwarmTaskCompleted || newStatus == swarm.SwarmTaskFailed || newStatus == swarm.SwarmTaskCancelled

			resStr := ""
			if len(wire.Result) > 0 && string(wire.Result) != "null" {
				resStr = string(wire.Result)
			} else if wire.Summary != "" || wire.ErrorMessage != "" {
				resStr = mustMarshalJSONString(map[string]any{
					"summary":         wire.Summary,
					"error_code":      wire.ErrorCode,
					"failure_summary": wire.ErrorMessage,
					"restarted":       wire.Restarted,
				})
			}

			var (
				updatedTask   *model.DelegationTask
				resolvedWaits []ports.ResolvedEventWait
				receiptResp   json.RawMessage
				ignoredStale  bool
			)
			ack := map[string]any{"ok": true, "task_id": link.LocalRefID, "status": string(newStatus)}

			if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				freshLink, flErr := tx.PeerLink.WithContext(ctx).
					Where(tx.PeerLink.ID.Eq(link.ID)).
					First()
				if flErr != nil {
					return nil, flErr
				}
				var tRow *model.DelegationTask
				if freshLink.LocalRefID != "" {
					tr, tErr := tx.DelegationTask.WithContext(ctx).
						Where(tx.DelegationTask.ID.Eq(freshLink.LocalRefID)).
						First()
					if tErr == nil {
						tRow = tr
					} else if !errors.Is(tErr, gorm.ErrRecordNotFound) {
						return nil, tErr
					}
				}

				// Enforce strict terminal-state monotonicity: once a local
				// link or shadow task has settled (completed, failed — e.g.
				// via 3h lid-sleep grace expiry — or cancelled), late or
				// out-of-order remote events MUST NEVER regress its state or
				// trigger duplicate wakes. Persist the receipt cleanly so the
				// sender's outbox drains without poisoning.
				if isTerminalPeerState(freshLink.State) || (tRow != nil && isTerminalPeerState(tRow.Status)) {
					ignoredStale = true
					if freshLink.StopOwed != 0 {
						_, _ = tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(freshLink.ID)).UpdateSimple(
							tx.PeerLink.StopOwed.Value(0),
							tx.PeerLink.UpdatedAt.Value(nowISO),
						)
					}
					curState := freshLink.State
					if tRow != nil && isTerminalPeerState(tRow.Status) {
						curState = tRow.Status
					}
					staleAck := map[string]any{
						"ok":            true,
						"ignored_stale": true,
						"task_id":       freshLink.LocalRefID,
						"status":        curState,
					}
					rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateEvent, payloadHash, staleAck, now)
					if rErr != nil {
						return nil, rErr
					}
					receiptResp = rr
					return nil, nil
				}

				linkState := string(newStatus)
				nextStopOwed := freshLink.StopOwed
				if isTerminal {
					nextStopOwed = 0
				}
				if resStr != "" {
					if _, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(freshLink.ID)).UpdateSimple(
						tx.PeerLink.State.Value(linkState),
						tx.PeerLink.StopOwed.Value(nextStopOwed),
						tx.PeerLink.Freshness.Value(freshnessLive),
						tx.PeerLink.ReconnectDeadlineAt.Null(),
						tx.PeerLink.ResultJSON.Value(resStr),
						tx.PeerLink.ErrorCode.Value(wire.ErrorCode),
						tx.PeerLink.ErrorMessage.Value(wire.ErrorMessage),
						tx.PeerLink.LastSyncedAt.Value(nowISO),
						tx.PeerLink.UpdatedAt.Value(nowISO),
					); uErr != nil {
						return nil, uErr
					}
				} else {
					if _, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(freshLink.ID)).UpdateSimple(
						tx.PeerLink.State.Value(linkState),
						tx.PeerLink.StopOwed.Value(nextStopOwed),
						tx.PeerLink.Freshness.Value(freshnessLive),
						tx.PeerLink.ReconnectDeadlineAt.Null(),
						tx.PeerLink.LastSyncedAt.Value(nowISO),
						tx.PeerLink.UpdatedAt.Value(nowISO),
					); uErr != nil {
						return nil, uErr
					}
				}

				var events []dal.OutboxEvent
				if tRow != nil {
					nextRev := tRow.Revision + 1
					if resStr != "" {
						if _, uErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(tRow.ID)).UpdateSimple(
							tx.DelegationTask.Status.Value(string(newStatus)),
							tx.DelegationTask.ResultJSON.Value(resStr),
							tx.DelegationTask.Revision.Value(nextRev),
							tx.DelegationTask.UpdatedAt.Value(nowISO),
						); uErr != nil {
							return nil, uErr
						}
						tRow.ResultJSON = &resStr
					} else {
						if _, uErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(tRow.ID)).UpdateSimple(
							tx.DelegationTask.Status.Value(string(newStatus)),
							tx.DelegationTask.Revision.Value(nextRev),
							tx.DelegationTask.UpdatedAt.Value(nowISO),
						); uErr != nil {
							return nil, uErr
						}
					}
					tRow.Status = string(newStatus)
					tRow.Revision = nextRev
					tRow.UpdatedAt = nowISO
					updatedTask = tRow

					if tRow.ActiveDispatchID != nil && *tRow.ActiveDispatchID != "" {
						if isTerminal {
							_, _ = tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(*tRow.ActiveDispatchID)).UpdateSimple(
								tx.DelegationDispatch.Status.Value(string(newStatus)),
								tx.DelegationDispatch.EndedAt.Value(nowISO),
								tx.DelegationDispatch.ProgressNote.Value(wire.Summary),
							)
						} else if wire.Summary != "" {
							_, _ = tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(*tRow.ActiveDispatchID)).UpdateSimple(
								tx.DelegationDispatch.ProgressNote.Value(wire.Summary),
							)
						}
					}
					if isTerminal && tRow.WorkItemID != nil && strings.TrimSpace(*tRow.WorkItemID) != "" {
						label := freshLink.RemoteBotRef
						if label == "" {
							label = peerRow.Name
						}
						body := workitem.FormatSwarmTaskSettledEvent(string(newStatus), label, tRow.Title)
						if wiEvs, wiErr := workitem.RecordSystemEventInTx(ctx, tx, *tRow.WorkItemID, body, nowISO); wiErr == nil {
							events = append(events, wiEvs...)
						}
					}
					events = append(events, dal.OutboxEvent{
						Entity:   "swarm_task",
						Action:   dal.ChangeActionUpdated,
						EntityID: tRow.ID,
						Scope:    map[string]string{"swarm_id": tRow.SwarmID, "peer_id": peerRow.ID},
						Revision: &nextRev,
						Patch:    map[string]any{"status": string(newStatus), "peer_id": peerRow.ID},
					})
				}

				if isTerminal && s.cfg.EventWaits != nil {
					refs := []string{freshLink.ID}
					if freshLink.LocalRefID != "" {
						refs = append(refs, freshLink.LocalRefID)
					}
					if freshLink.LocalDispatchID != nil && *freshLink.LocalDispatchID != "" {
						refs = append(refs, *freshLink.LocalDispatchID)
					}
					rw, ewEvs, ewErr := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", refs, nowISO)
					if ewErr != nil {
						return nil, ewErr
					}
					resolvedWaits = rw
					events = append(events, ewEvs...)
				}

				rr, rErr := s.WriteReceiptInTx(ctx, tx, peerRow.ServerID, wire.RequestID, rpcMethodDelegateEvent, payloadHash, ack, now)
				if rErr != nil {
					return nil, rErr
				}
				receiptResp = rr
				return events, nil
			}); err != nil {
				return nil, err
			}
			if ignoredStale {
				return receiptResp, nil
			}

			// Wake local coordinator / wait callers BEFORE sending ACK to sender peer.
			if updatedTask != nil && s.cfg.Swarm != nil {
				remoteLabel := wire.RemoteBotName
				if remoteLabel == "" {
					remoteLabel = link.RemoteBotRef
				}
				s.cfg.Swarm.NotifyExternalTaskState(ctx, updatedTask, derefStr(updatedTask.ActiveDispatchID), remoteLabel, newStatus, updatedTask.ResultJSON)
			}
			if len(resolvedWaits) > 0 && s.cfg.EventWaits != nil {
				summary := wire.Summary
				if summary == "" {
					summary = fmt.Sprintf("Remote delegation on %s settled with status=%s.", peerRow.Name, newStatus)
				}
				s.cfg.EventWaits.DispatchResolvedWakes(ctx, resolvedWaits, summary)
			}
			return receiptResp, nil
		},
	)
}

// executeApprovedInboundLink runs a deferred inbound mail or delegation link
// immediately after the host owner approves its kind="peer_ask" inbox card.
func (s *Service) executeApprovedInboundLink(ctx context.Context, peerRow *model.PairedServer, link *model.PeerLink) error {
	router := routing.NewScopedBotRouter(s.db)
	nowISO := dal.FormatISO(s.nowFunc())

	switch link.Kind {
	case "mail":
		var wire peerMailDeliverWire
		if err := json.Unmarshal([]byte(link.PayloadJSON), &wire); err != nil {
			return err
		}
		targetRef := derefStr(link.LocalBotID)
		if targetRef == "" {
			targetRef = wire.To
		}
		resolved, err := router.ResolveMailTarget(ctx, routing.ResolveMailTargetOptions{
			Target:     targetRef,
			NewSession: wire.NewSession,
			FromBotID:  targetRef,
			Title:      SanitizePeerPlainText(wire.Body, 64, true),
		})
		if err != nil {
			return err
		}
		msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
		if err != nil {
			return err
		}
		msgRow := buildInboundPeerMailRow(msgID, peerRow, resolved.BotID, resolved.SessionID, wire, link.ID, nowISO)
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
				return nil, err
			}
			_, uErr := tx.PeerLink.WithContext(ctx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
				tx.PeerLink.LocalRefID.Value(msgID),
				tx.PeerLink.LocalSessionID.Value(resolved.SessionID),
				tx.PeerLink.State.Value("running"),
				tx.PeerLink.UpdatedAt.Value(nowISO),
			)
			if uErr != nil {
				return nil, uErr
			}
			return []dal.OutboxEvent{{
				Entity:   "bot_message",
				Action:   dal.ChangeActionCreated,
				EntityID: msgID,
				Scope:    routing.BotMessageOutboxScope(msgRow, resolved.SessionID),
				Patch:    map[string]any{"kind": msgRow.Kind, "status": msgRow.Status, "peer_id": peerRow.ID},
			}}, nil
		}); err != nil {
			return err
		}
		if s.cfg.Mailbox != nil {
			s.cfg.Mailbox.DeliverExternalMessage(ctx, msgRow)
		}
		return nil

	case "delegate":
		if s.cfg.Swarm == nil {
			return errno.ServiceUnavailable.WithMessage("Delegation service is not configured.")
		}
		var wire peerDelegateStartWire
		if err := json.Unmarshal([]byte(link.PayloadJSON), &wire); err != nil {
			return err
		}
		targetRef := derefStr(link.LocalBotID)
		if targetRef == "" {
			targetRef = wire.To
		}
		targetBot, err := router.LookupTargetBot(ctx, targetRef)
		if err != nil {
			return err
		}
		_, err = s.spawnInboundDelegation(ctx, router, targetBot, wire,
			func(txCtx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error {
				_, uErr := tx.PeerLink.WithContext(txCtx).Where(tx.PeerLink.ID.Eq(link.ID)).UpdateSimple(
					tx.PeerLink.LocalRefID.Value(task.ID),
					tx.PeerLink.LocalDispatchID.Value(disp.ID),
					tx.PeerLink.LocalSessionID.Value(disp.SessionID),
					tx.PeerLink.State.Value("running"),
					tx.PeerLink.UpdatedAt.Value(nowISO),
				)
				return uErr
			},
		)
		return err
	default:
		return nil
	}
}

// Atomic reverse WriteTx hooks invoked by swarm.Service and mailbox.Service.

func (s *Service) enqueueInboundTaskUpdateInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.DelegationTask,
	disp *model.DelegationDispatch,
	nowISO string,
) (string, error) {
	if task == nil {
		return "", nil
	}
	pl := tx.PeerLink
	link, err := pl.WithContext(ctx).
		Where(pl.Direction.Eq("inbound"), pl.Kind.Eq("delegate"), pl.LocalRefID.Eq(task.ID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	var wire peerDelegateStartWire
	_ = json.Unmarshal([]byte(link.PayloadJSON), &wire)

	isTerminal := isTerminalPeerState(task.Status)
	// Never enqueue stale non-terminal progress once the inbound link has
	// already entered a terminal state.
	if !isTerminal && isTerminalPeerState(link.State) {
		return "", nil
	}

	summary := ""
	if disp != nil && disp.ProgressNote != nil {
		summary = strings.TrimSpace(*disp.ProgressNote)
	}
	var resRaw json.RawMessage
	if task.ResultJSON != nil && strings.TrimSpace(*task.ResultJSON) != "" {
		resRaw = json.RawMessage(*task.ResultJSON)
	}

	// Unify crash-orphan restart semantics whether converged by
	// swarm.RecoverOrphanRunningTasks (dispatch_run=true) or by
	// peer.RecoverOrphanedLinksOnStartup so the initiating peer always
	// receives restarted=true + host.unavailable immediately on reconnect.
	var (
		restarted bool
		errCode   string
		errMsg    string
	)
	if task.Status == string(swarm.SwarmTaskFailed) && len(resRaw) > 0 {
		var meta map[string]any
		if json.Unmarshal(resRaw, &meta) == nil && meta != nil {
			orphanRec, _ := meta["orphan_recovered"].(bool)
			restartedFlag, _ := meta["restarted"].(bool)
			if ec, ok := meta["error_code"].(string); ok {
				errCode = strings.TrimSpace(ec)
			}
			if fs, ok := meta["failure_summary"].(string); ok {
				errMsg = strings.TrimSpace(fs)
			}
			if orphanRec || restartedFlag {
				restarted = true
				if errCode == "" {
					errCode = errno.HostUnavailable.Code
				}
				if errMsg == "" {
					errMsg = "Remote peer restarted while delegation was running."
				}
				if summary == "" {
					summary = errMsg
				}
				meta["restarted"] = true
				meta["error_code"] = errCode
				meta["failure_summary"] = errMsg
				if normalized, mErr := json.Marshal(meta); mErr == nil {
					resRaw = json.RawMessage(normalized)
				}
			}
		}
	}

	evWire := peerDelegateEventWire{
		InitiatorLinkID: wire.InitiatorLinkID,
		InitiatorTaskID: wire.InitiatorTaskID,
		RemoteLinkID:    link.ID,
		RemoteTaskID:    task.ID,
		RemoteBotName:   link.RemoteBotRef,
		Status:          task.Status,
		Summary:         summary,
		Result:          resRaw,
		ErrorCode:       errCode,
		ErrorMessage:    errMsg,
		Restarted:       restarted,
	}

	var coalescePtr *string
	reqID := fmt.Sprintf("delev_%s_r%d", link.ID, task.Revision)
	progressKey := "progress:" + link.ID
	if !isTerminal {
		coalescePtr = &progressKey
	} else {
		// Supersede any queued non-terminal progress update so stale "running"
		// frames never trail or waste bandwidth ahead of a terminal event.
		_, _ = tx.PeerOutbox.WithContext(ctx).
			Where(
				tx.PeerOutbox.PeerID.Eq(link.PeerID),
				tx.PeerOutbox.CoalesceKey.Eq(progressKey),
				tx.PeerOutbox.Status.Eq(OutboxStatusPending),
			).
			UpdateSimple(
				tx.PeerOutbox.Status.Value(OutboxStatusAcked),
				tx.PeerOutbox.UpdatedAt.Value(nowISO),
			)
	}
	now, pErr := dal.ParseISO(nowISO)
	if pErr != nil {
		now = s.nowFunc()
	}

	if errCode != "" || errMsg != "" {
		_, _ = pl.WithContext(ctx).Where(pl.ID.Eq(link.ID)).UpdateSimple(
			pl.State.Value(task.Status),
			pl.ErrorCode.Value(errCode),
			pl.ErrorMessage.Value(errMsg),
			pl.UpdatedAt.Value(nowISO),
		)
	} else {
		_, _ = pl.WithContext(ctx).Where(pl.ID.Eq(link.ID)).UpdateSimple(
			pl.State.Value(task.Status),
			pl.UpdatedAt.Value(nowISO),
		)
	}
	if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
		PeerID:          link.PeerID,
		ConversationKey: link.ConversationKey,
		CoalesceKey:     coalescePtr,
		RequestID:       reqID,
		Method:          rpcMethodDelegateEvent,
		Payload:         evWire,
	}, now); oErr != nil {
		return "", oErr
	}
	return link.PeerID, nil
}

func (s *Service) enqueueInboundMailReplyInTx(
	ctx context.Context,
	tx *query.Query,
	origMsg *model.BotMessage,
	replyMsg *model.BotMessage,
	nowISO string,
) (string, error) {
	if origMsg == nil || replyMsg == nil {
		return "", nil
	}
	pl := tx.PeerLink
	link, err := pl.WithContext(ctx).
		Where(pl.Direction.Eq("inbound"), pl.Kind.Eq("mail"), pl.LocalRefID.Eq(origMsg.ID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	var origWire peerMailDeliverWire
	_ = json.Unmarshal([]byte(link.PayloadJSON), &origWire)

	var bodyObj struct {
		Body string `json:"body"`
	}
	_ = json.Unmarshal([]byte(replyMsg.PayloadJSON), &bodyObj)
	fromBotName := s.lookupLocalBotName(ctx, replyMsg.FromBotID)

	repWire := peerMailReplyWire{
		InitiatorLinkID: origWire.InitiatorLinkID,
		InitiatorMsgID:  origWire.InitiatorMsgID,
		RemoteLinkID:    link.ID,
		RemoteReplyID:   replyMsg.ID,
		FromBotName:     fromBotName,
		Body:            bodyObj.Body,
		Payload:         json.RawMessage(replyMsg.PayloadJSON),
	}

	// Mark the local outbound reply copy consumed so the replying Bot never
	// receives its own reply back in its own local inbox.
	_, _ = tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.ID.Eq(replyMsg.ID)).UpdateSimple(
		tx.BotMessage.Status.Value(string(mailbox.BotMessageStatusConsumed)),
		tx.BotMessage.DeliveredAt.Value(nowISO),
		tx.BotMessage.ConsumedAt.Value(nowISO),
	)
	_, _ = pl.WithContext(ctx).Where(pl.ID.Eq(link.ID)).UpdateSimple(
		pl.State.Value("completed"),
		pl.UpdatedAt.Value(nowISO),
	)

	now, pErr := dal.ParseISO(nowISO)
	if pErr != nil {
		now = s.nowFunc()
	}
	if _, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
		PeerID:          link.PeerID,
		ConversationKey: link.ConversationKey,
		RequestID:       "mrep_" + replyMsg.ID,
		Method:          rpcMethodMailReply,
		Payload:         repWire,
	}, now); oErr != nil {
		return "", oErr
	}
	return link.PeerID, nil
}

func (s *Service) spawnInboundDelegation(
	ctx context.Context,
	router *routing.ScopedBotRouter,
	targetBot *model.Bot,
	wire peerDelegateStartWire,
	onPersistedTx func(ctx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error,
) (*swarm.SpawnResult, error) {
	homeTarget, err := router.ResolveMailTarget(ctx, routing.ResolveMailTargetOptions{
		Target:    targetBot.ID,
		FromBotID: targetBot.ID,
	})
	if err != nil {
		return nil, err
	}
	return s.cfg.Swarm.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: homeTarget.SessionID,
		CoordinatorBotID:     targetBot.ID,
		Spec: swarm.SpawnSpec{
			To:             targetBot.ID,
			Title:          wire.Title,
			Spec:           wire.Spec,
			WorktreeMode:   swarm.WorktreeModeNone,
			HarnessID:      wire.HarnessID,
			Model:          wire.Model,
			ThinkingEffort: wire.ThinkingEffort,
			MaxAttempts:    wire.MaxAttempts,
		},
		Traceparent:   wire.Traceparent,
		Tracestate:    wire.Tracestate,
		DispatchRun:   wire.DispatchRun,
		OnPersistedTx: onPersistedTx,
	})
}

func (s *Service) findInboundDelegateLink(
	ctx context.Context,
	peerID, initiatorLinkID, remoteLinkID string,
) (*model.PeerLink, error) {
	pl := s.db.ReaderQuery.PeerLink
	if strings.TrimSpace(remoteLinkID) != "" {
		row, err := pl.WithContext(ctx).
			Where(pl.ID.Eq(strings.TrimSpace(remoteLinkID)), pl.PeerID.Eq(peerID), pl.Direction.Eq("inbound")).
			First()
		if err == nil && row != nil {
			return row, nil
		}
	}
	if strings.TrimSpace(initiatorLinkID) != "" {
		row, err := pl.WithContext(ctx).
			Where(pl.ConversationKey.Eq(strings.TrimSpace(initiatorLinkID)), pl.PeerID.Eq(peerID), pl.Direction.Eq("inbound"), pl.Kind.Eq("delegate")).
			First()
		if err == nil && row != nil {
			return row, nil
		}
	}
	return nil, errno.NotFound.WithMessage("Inbound federated delegation link was not found.")
}

func isTerminalPeerState(st string) bool {
	switch strings.TrimSpace(st) {
	case string(swarm.SwarmTaskCompleted), string(swarm.SwarmTaskFailed), string(swarm.SwarmTaskCancelled):
		return true
	default:
		return false
	}
}

func buildInboundPeerMailRow(
	msgID string,
	peerRow *model.PairedServer,
	targetBotID string,
	targetSessionID string,
	wire peerMailDeliverWire,
	linkID string,
	nowISO string,
) *model.BotMessage {
	payloadObj := map[string]any{
		"body":            wire.Body,
		"from_peer":       peerRow.Name,
		"peer_id":         peerRow.ID,
		"from_remote_bot": wire.FromBotName,
		"peer_link_id":    linkID,
	}
	if wire.Kind == string(mailbox.BotMessageKindQuestion) {
		payloadObj["question"] = wire.Body
	}
	if len(wire.Payload) > 0 && string(wire.Payload) != "null" {
		var extra map[string]any
		if json.Unmarshal(wire.Payload, &extra) == nil {
			for k, v := range extra {
				if _, exists := payloadObj[k]; !exists {
					payloadObj[k] = v
				}
			}
		}
	}
	return &model.BotMessage{
		ID:            msgID,
		FromSessionID: nil,
		FromBotID:     targetBotID,
		ToSessionID:   optionalStrPtr(targetSessionID),
		ToBotID:       targetBotID,
		Kind:          wire.Kind,
		PayloadJSON:   mustMarshalJSONString(payloadObj),
		Status:        string(mailbox.BotMessageStatusPending),
		Traceparent:   wire.Traceparent,
		Tracestate:    wire.Tracestate,
		AwaitsAnswer:  boolToInt64(wire.AwaitsReply),
		CreatedAt:     nowISO,
	}
}
