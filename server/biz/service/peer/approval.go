package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// PeerAskAllowanceScope constants accepted when resolving a kind="peer_ask" card.
const (
	PeerAskDecisionAllowOnce   = "allow_once"
	PeerAskDecisionAlwaysAllow = "always_allow"
	PeerAskDecisionDeny        = "deny"
)

func (s *Service) hasGlobalAlwaysAllow(ctx context.Context, peerFingerprint string) bool {
	pa := s.db.ReaderQuery.PeerAllowance
	row, err := pa.WithContext(ctx).
		Where(pa.PeerFingerprint.Eq(peerFingerprint), pa.LocalBotID.Eq("*")).
		First()
	return err == nil && row != nil && row.Policy == policyAlwaysAllow
}

func (s *Service) lookupInboundPolicy(ctx context.Context, peerFingerprint, localBotID string) string {
	pa := s.db.ReaderQuery.PeerAllowance
	if localBotID != "" {
		row, err := pa.WithContext(ctx).
			Where(pa.PeerFingerprint.Eq(peerFingerprint), pa.LocalBotID.Eq(localBotID)).
			First()
		if err == nil && row != nil {
			return row.Policy
		}
	}
	wildcard, err := pa.WithContext(ctx).
		Where(pa.PeerFingerprint.Eq(peerFingerprint), pa.LocalBotID.Eq("*")).
		First()
	if err == nil && wildcard != nil {
		return wildcard.Policy
	}
	return policyAsk
}

func (s *Service) createPeerAskCardInTx(
	ctx context.Context,
	tx *query.Query,
	peerRow *model.PairedServer,
	localBot *model.Bot,
	link *model.PeerLink,
	requestKind string,
	remoteSender string,
	rawTitle string,
	rawSummary string,
	nowISO string,
) (*model.InboxItem, dal.OutboxEvent, error) {
	safePeerName := SanitizePeerPlainText(peerRow.Name, 80, true)
	safeSender := SanitizePeerPlainText(remoteSender, 80, true)
	if safeSender == "" {
		safeSender = "remote-bot"
	}
	safeSubject := SanitizePeerPlainText(rawTitle, 160, true)
	if safeSubject == "" {
		safeSubject = requestKind
	}
	cardTitle := fmt.Sprintf("Peer %s (%s) requests %s on %s: %s",
		safePeerName, safeSender, requestKind, localBot.Name, safeSubject)
	cardTitle = SanitizePeerPlainText(cardTitle, 240, true)
	safeSummary := SanitizePeerPlainText(rawSummary, 600, false)

	payloadStruct := inbox.PeerAskPayload{
		PeerLinkID:      link.ID,
		PeerID:          peerRow.ID,
		PeerServerID:    peerRow.ServerID,
		PeerName:        safePeerName,
		PeerFingerprint: peerRow.Fingerprint,
		RemoteBotName:   safeSender,
		RequestKind:     requestKind,
		TargetBotID:     localBot.ID,
		TargetBotName:   localBot.Name,
		Subject:         safeSubject,
		Preview:         safeSummary,
	}
	normPayload, err := inbox.MarshalCanonicalJSON(payloadStruct)
	if err != nil {
		return nil, dal.OutboxEvent{}, err
	}
	digest, err := inbox.ComputeArgsHash(inbox.KindPeerAsk, json.RawMessage(normPayload))
	if err != nil {
		return nil, dal.OutboxEvent{}, err
	}
	inbID := ""
	if link.InboxItemID != nil && *link.InboxItemID != "" {
		inbID = *link.InboxItemID
	} else {
		return nil, dal.OutboxEvent{}, errors.New("peer_ask link missing preallocated inbox_item_id")
	}

	inbRow := &model.InboxItem{
		ID:          inbID,
		Kind:        string(inbox.KindPeerAsk),
		State:       string(inbox.StatePending),
		BotID:       localBot.ID,
		Title:       cardTitle,
		Summary:     safeSummary,
		PayloadJSON: string(normPayload),
		ArgsHash:    &digest,
		Revision:    1,
		CreatedAt:   nowISO,
	}
	if err := tx.InboxItem.WithContext(ctx).Create(inbRow); err != nil {
		return nil, dal.OutboxEvent{}, err
	}
	rev := int64(1)
	ev := dal.OutboxEvent{
		Entity:   "inbox",
		Action:   dal.ChangeActionCreated,
		EntityID: inbID,
		Scope:    map[string]string{"bot_id": localBot.ID},
		Revision: &rev,
		Patch: inbox.CreatedPatch{
			Kind:  inbox.KindPeerAsk,
			State: inbox.StatePending,
			Title: cardTitle,
		},
	}
	return inbRow, ev, nil
}

// ResolvePeerAskInbox atomically resolves a pending kind="peer_ask" inbox card
// using host/UI credentials (RoleAgentRun is blocked at the route boundary):
//   - "allow" / "allow_once": approves and immediately executes the deferred
//     inbound mail or delegation request.
//   - "always_allow": persists a permanent always_allow rule in peer_allowances
//     for (peer_fingerprint, target_bot_id) and executes the deferred request.
//   - "deny": rejects the deferred request, marks peer_links failed, and
//     enqueues a deterministic rejection notification back to the calling peer.
func (s *Service) ResolvePeerAskInbox(
	ctx context.Context,
	itemID string,
	in inbox.ResolveInput,
) (*inbox.ResolutionResult, error) {
	if s.cfg.Inbox == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Inbox service is not configured.")
	}

	wantsApprove := decisionWantsApprove(in.Decision)

	pl := s.db.ReaderQuery.PeerLink
	link, linkErr := pl.WithContext(ctx).Where(pl.InboxItemID.Eq(itemID)).First()
	if linkErr != nil && !errors.Is(linkErr, gorm.ErrRecordNotFound) {
		return nil, linkErr
	}
	var peerRow *model.PairedServer
	if link != nil {
		pr, pErr := s.db.ReaderQuery.PairedServer.WithContext(ctx).
			Where(s.db.ReaderQuery.PairedServer.ID.Eq(link.PeerID)).
			First()
		if pErr != nil && !errors.Is(pErr, gorm.ErrRecordNotFound) {
			return nil, pErr
		}
		peerRow = pr
		// Pre-check revocation BEFORE mutating inbox_items so approving a card
		// from a revoked peer fails closed without leaving an approved card.
		if wantsApprove && (peerRow == nil || peerRow.RevokedAt != nil) {
			return nil, errno.AuthForbidden.WithMessage("Paired server has been revoked; cannot approve deferred request.")
		}
	}

	res, err := s.cfg.Inbox.Resolve(ctx, itemID, in)
	if err != nil {
		return nil, err
	}
	if link == nil || peerRow == nil {
		return res, nil
	}

	var parsedDec struct {
		Decision      string `json:"decision"`
		RememberScope string `json:"remember_scope"`
	}
	var parsedStr string
	if json.Unmarshal(res.Resolution, &parsedStr) == nil && strings.TrimSpace(parsedStr) != "" {
		parsedDec.Decision = strings.ToLower(strings.TrimSpace(parsedStr))
	} else {
		_ = json.Unmarshal(res.Resolution, &parsedDec)
		parsedDec.Decision = strings.ToLower(strings.TrimSpace(parsedDec.Decision))
		parsedDec.RememberScope = strings.ToLower(strings.TrimSpace(parsedDec.RememberScope))
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)

	isApproved := res.Outcome == inbox.OutcomeApproved
	if isApproved && (parsedDec.Decision == PeerAskDecisionAlwaysAllow || parsedDec.RememberScope == "always") {
		targetBotID := "*"
		if link.LocalBotID != nil && strings.TrimSpace(*link.LocalBotID) != "" {
			targetBotID = strings.TrimSpace(*link.LocalBotID)
		}
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			freshPeer, qErr := tx.PairedServer.WithContext(ctx).
				Where(tx.PairedServer.ID.Eq(peerRow.ID)).
				First()
			if qErr != nil {
				return nil, qErr
			}
			if freshPeer.RevokedAt != nil {
				return nil, errno.AuthForbidden.WithMessage("Paired server was revoked; cannot grant always_allow.")
			}
			_, aErr := s.upsertAllowanceInTx(ctx, tx, freshPeer.Fingerprint, targetBotID, policyAlwaysAllow, nowISO)
			return nil, aErr
		}); err != nil {
			return nil, err
		}
	}

	if !isApproved {
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			errCode := errno.AuthForbidden.Code
			errMsg := "Remote peer request was denied by host owner."
			if _, uErr := tx.PeerLink.WithContext(ctx).
				Where(tx.PeerLink.ID.Eq(link.ID)).
				UpdateSimple(
					tx.PeerLink.State.Value("failed"),
					tx.PeerLink.ErrorCode.Value(errCode),
					tx.PeerLink.ErrorMessage.Value(errMsg),
					tx.PeerLink.UpdatedAt.Value(nowISO),
				); uErr != nil {
				return nil, uErr
			}
			switch link.Kind {
			case "delegate":
				var wire peerDelegateStartWire
				_ = json.Unmarshal([]byte(link.PayloadJSON), &wire)
				evWire := peerDelegateEventWire{
					InitiatorLinkID: wire.InitiatorLinkID,
					InitiatorTaskID: wire.InitiatorTaskID,
					RemoteLinkID:    link.ID,
					Status:          "failed",
					Summary:         errMsg,
					ErrorCode:       errCode,
					ErrorMessage:    errMsg,
				}
				_, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
					PeerID:          peerRow.ID,
					ConversationKey: link.ConversationKey,
					RequestID:       "deny_deleg_" + link.ID,
					Method:          rpcMethodDelegateEvent,
					Payload:         evWire,
				}, now)
				return nil, oErr
			case "mail":
				var wire peerMailDeliverWire
				_ = json.Unmarshal([]byte(link.PayloadJSON), &wire)
				if wire.AwaitsReply {
					repWire := peerMailReplyWire{
						InitiatorLinkID: wire.InitiatorLinkID,
						InitiatorMsgID:  wire.InitiatorMsgID,
						RemoteLinkID:    link.ID,
						FromBotName:     "system",
						Body:            "[Peer Request Denied] Host owner denied this cross-peer question.",
						Rejected:        true,
					}
					_, oErr := s.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
						PeerID:          peerRow.ID,
						ConversationKey: link.ConversationKey,
						RequestID:       "deny_mail_" + link.ID,
						Method:          rpcMethodMailReply,
						Payload:         repWire,
					}, now)
					return nil, oErr
				}
			}
			return nil, nil
		}); err != nil {
			return nil, err
		}
		s.TriggerOutboxDrain(ctx, peerRow.ID)
		return res, nil
	}

	// Re-check latest revocation status before executing the deferred request.
	freshPeer, pErr := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Where(s.db.ReaderQuery.PairedServer.ID.Eq(peerRow.ID)).
		First()
	if pErr != nil || freshPeer == nil || freshPeer.RevokedAt != nil {
		return nil, errno.AuthForbidden.WithMessage("Paired server has been revoked; cannot execute deferred request.")
	}
	if link.StopOwed != 0 || link.State == "cancelled" {
		return res, nil
	}
	if execErr := s.executeApprovedInboundLink(ctx, freshPeer, link); execErr != nil {
		return nil, execErr
	}
	return res, nil
}

// decisionWantsApprove reports whether a raw inbox ResolveInput.Decision payload
// represents an approval (handling both object forms like {"decision":"deny"}
// and shorthand plain strings like "deny" / "reject").
func decisionWantsApprove(dec any) bool {
	if s, ok := dec.(string); ok {
		norm := strings.ToLower(strings.TrimSpace(s))
		return norm != PeerAskDecisionDeny && norm != "reject"
	}
	raw, err := marshalAnyJSON(dec)
	if err != nil {
		return true
	}
	var asStr string
	if json.Unmarshal(raw, &asStr) == nil {
		norm := strings.ToLower(strings.TrimSpace(asStr))
		return norm != PeerAskDecisionDeny && norm != "reject"
	}
	var asObj struct {
		Decision string `json:"decision"`
	}
	if json.Unmarshal(raw, &asObj) == nil {
		norm := strings.ToLower(strings.TrimSpace(asObj.Decision))
		return norm != PeerAskDecisionDeny && norm != "reject"
	}
	return true
}
