package agentbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	botmemory "github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultSoulWaitTimeout = 300 * time.Second
	maxSoulWaitTimeout     = 3600 * time.Second
)

// InternalGetBotSoul handles GET /internal/v1/bots/soul, reading the calling
// Bot's own SOUL.md document, SHA-256 digest, and revision metadata.
func (h *Handler) InternalGetBotSoul(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	doc, botName, err := h.readCallerSoul(ctx, scope.BotID)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, &bridgemodel.InternalBotSoulResponse{
		Ok:        true,
		BotId:     doc.BotID,
		BotName:   botName,
		Content:   h.redactText(doc.Content),
		Sha256:    doc.SHA256,
		Etag:      doc.ETag,
		Revision:  doc.Revision,
		UpdatedAt: doc.UpdatedAt,
	})
}

// InternalProposeBotSoulEdit handles POST /internal/v1/bots/soul/propose.
// It computes a standard Unified Diff + line stats, creates a pending
// kind="soul_edit" Inbox item, appends a system.notice (code="bot.soul_proposal")
// to the caller's session, and optionally blocks waiting for owner approval
// while releasing and reacquiring the LLM concurrency slot.
func (h *Handler) InternalProposeBotSoulEdit(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.inbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "INBOX_UNAVAILABLE", "Inbox service is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalProposeBotSoulEditRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if fields.IsNull("proposed_content") || strings.TrimSpace(req.GetProposedContent()) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("proposed_content must not be empty."))
		return
	}
	if fields.Has("expected_revision") && (fields.IsNull("expected_revision") || strings.TrimSpace(req.GetExpectedRevision()) == "") {
		WriteDomainError(c, errno.ValidationError.WithMessage("expected_revision must not be empty when provided."))
		return
	}

	doc, botName, err := h.readCallerSoul(ctx, scope.BotID)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	baseSHA := doc.SHA256
	if baseSHA == "" {
		baseSHA = botmemory.ComputeSHA256([]byte(doc.Content))
	}
	if req.ExpectedRevision != nil {
		wantRev := strings.TrimSpace(*req.ExpectedRevision)
		if !strings.EqualFold(wantRev, doc.Revision) &&
			!strings.EqualFold(wantRev, doc.ETag) &&
			!strings.EqualFold(wantRev, baseSHA) {
			WriteDomainError(c, errno.RevisionConflict.WithMessage(
				fmt.Sprintf("SOUL.md revision mismatch: expected %q, current revision %q (sha256 %q).", wantRev, doc.Revision, baseSHA),
			).WithDetails(map[string]string{
				"expected_revision": wantRev,
				"current_revision":  doc.Revision,
				"current_sha256":    baseSHA,
			}))
			return
		}
	}
	proposedContent := req.GetProposedContent()
	if proposedContent == doc.Content {
		WriteDomainError(c, errno.ValidationError.WithMessage("proposed_content is identical to the current SOUL.md."))
		return
	}

	proposedSHA := botmemory.ComputeSHA256([]byte(proposedContent))
	unifiedDiff, addedLines, removedLines := botmemory.BuildUnifiedDiffWithStats(
		"SOUL.md (current)",
		"SOUL.md (proposed)",
		doc.Content,
		proposedContent,
	)

	var reasonPtr *string
	if req.Reason != nil && strings.TrimSpace(*req.Reason) != "" {
		r := strings.TrimSpace(*req.Reason)
		reasonPtr = &r
	}

	payloadRaw, err := botinbox.MarshalCanonicalJSON(botinbox.SoulEditPayload{
		BotID:           scope.BotID,
		BotName:         botName,
		BaseRevision:    doc.Revision,
		BaseSHA256:      baseSHA,
		ProposedSHA256:  proposedSHA,
		OldContent:      doc.Content,
		ProposedContent: proposedContent,
		UnifiedDiff:     unifiedDiff,
		AddedLines:      addedLines,
		RemovedLines:    removedLines,
		Reason:          reasonPtr,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}

	summary := fmt.Sprintf("+%d / -%d lines", addedLines, removedLines)
	if reasonPtr != nil {
		summary = *reasonPtr + " (" + summary + ")"
	}
	item, err := h.inbox.CreateItem(ctx, botinbox.CreateItemInput{
		Kind:      botinbox.KindSoulEdit,
		BotID:     scope.BotID,
		SessionID: nonEmptyPtr(scope.SessionID),
		RunID:     nonEmptyPtr(scope.RunID),
		Title:     fmt.Sprintf("SOUL.md update proposal for %s", botName),
		Summary:   summary,
		Payload:   json.RawMessage(payloadRaw),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}

	if strings.TrimSpace(scope.SessionID) != "" {
		_, _, _ = h.inbox.EmitNotice(ctx, scope.SessionID, botinbox.SoulProposalNoticeCode,
			fmt.Sprintf("Proposed SOUL.md edit for %s (+%d/-%d lines).", botName, addedLines, removedLines),
			botinbox.SoulProposalNoticeMeta{
				InboxItemID:    item.ID,
				BotID:          scope.BotID,
				BotName:        botName,
				BaseSHA256:     baseSHA,
				ProposedSHA256: proposedSHA,
				AddedLines:     addedLines,
				RemovedLines:   removedLines,
				Reason:         reasonPtr,
			}, nonEmptyPtr(scope.RunID))
	}

	baseRev := doc.Revision
	resp := &bridgemodel.InternalProposeBotSoulEditResponse{
		Ok:             true,
		InboxItemId:    item.ID,
		Status:         "pending",
		BotId:          scope.BotID,
		BotName:        botName,
		BaseRevision:   &baseRev,
		BaseSha256:     baseSHA,
		ProposedSha256: proposedSHA,
		UnifiedDiff:    unifiedDiff,
		AddedLines:     int32(addedLines),
		RemovedLines:   int32(removedLines),
		Reason:         reasonPtr,
	}
	if !req.GetWait() {
		pack.Created(c, resp)
		return
	}

	timeout := durationFromOptionalSeconds(req.TimeoutSeconds)
	if timeout <= 0 {
		timeout = defaultSoulWaitTimeout
	}
	if timeout > maxSoulWaitTimeout {
		timeout = maxSoulWaitTimeout
	}
	resolved, timedOut := h.waitForSoulResolution(ctx, *scope, item.ID, timeout)
	if timedOut {
		resp.Status = "timeout"
		pack.OK(c, resp)
		return
	}
	if resolved != nil {
		applySoulResolutionToResponse(resp, resolved)
	}
	pack.OK(c, resp)
}

func (h *Handler) readCallerSoul(ctx context.Context, botID string) (*botmemory.SoulDocument, string, error) {
	botName := botID
	if h != nil && h.bots != nil {
		if bView, err := h.bots.Get(ctx, botID); err == nil && bView != nil && strings.TrimSpace(bView.Name) != "" {
			botName = bView.Name
		}
		doc, err := h.bots.GetSoul(ctx, botID)
		if err != nil {
			return nil, "", err
		}
		return doc, botName, nil
	}
	if h != nil && h.memory != nil {
		doc, err := h.memory.ReadSoul(ctx, botID)
		if err != nil {
			return nil, "", err
		}
		return doc, botName, nil
	}
	return nil, "", errno.ServiceUnavailable.WithMessage("Bot SOUL service is not configured on internal bridge.")
}

func (h *Handler) waitForSoulResolution(
	ctx context.Context,
	scope workitem.InternalCallerScope,
	inboxItemID string,
	timeout time.Duration,
) (*botinbox.ResolutionResult, bool) {
	var ch <-chan *botinbox.ResolutionResult
	if h.waiters != nil {
		var cancelWait func()
		ch, cancelWait = h.waiters.RegisterWithCancel(inboxItemID)
		defer cancelWait()
	}

	// Re-check stored state after registering the waiter to avoid missing an
	// instant resolution that committed before RegisterWithCancel ran.
	if cur, err := h.inbox.GetItem(ctx, inboxItemID); err == nil && cur != nil && cur.State != botinbox.StatePending {
		outcome := botinbox.OutcomeDismissed
		if cur.Outcome != nil {
			outcome = *cur.Outcome
		}
		return &botinbox.ResolutionResult{
			Item:       *cur,
			Outcome:    outcome,
			Resolution: cur.Resolution,
		}, false
	}

	slotReleased := false
	if h.slots != nil {
		if err := h.slots.ReleaseSlot(ctx, scope, inboxItemID); err == nil {
			slotReleased = true
			defer func() {
				if slotReleased {
					_ = h.slots.ReacquireSlot(context.WithoutCancel(ctx), scope, inboxItemID)
				}
			}()
		}
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case res := <-ch:
		return res, false
	case <-timer.C:
		return nil, true
	case <-ctx.Done():
		return nil, true
	}
}

func applySoulResolutionToResponse(resp *bridgemodel.InternalProposeBotSoulEditResponse, res *botinbox.ResolutionResult) {
	var dec botinbox.SoulEditResolutionMeta
	if len(res.Resolution) > 0 {
		_ = json.Unmarshal(res.Resolution, &dec)
	}
	resp.Note = dec.Note
	resp.NewSha256 = dec.NewSHA256
	resp.UpdatedAt = res.Item.ResolvedAt
	switch res.Item.State {
	case botinbox.StateResolved:
		approved := true
		resp.Status = "approved"
		resp.Approved = &approved
	case botinbox.StateRejected:
		approved := false
		resp.Status = "rejected"
		resp.Approved = &approved
	default:
		resp.Status = string(res.Item.State)
	}
}

// InternalCancelBotSoulEdit handles POST /internal/v1/bots/soul/proposals/:inbox_item_id/cancel.
func (h *Handler) InternalCancelBotSoulEdit(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.inbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "INBOX_UNAVAILABLE", "Inbox service is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalCancelBotSoulEditRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	cancelRes, resolutionRes, err := h.inbox.CancelSoulEdit(ctx, req.GetInboxItemId(), scope.BotID, req.Reason)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if h.waiters != nil && resolutionRes != nil {
		h.waiters.Notify(cancelRes.InboxItemID, resolutionRes)
	}
	pack.OK(c, &bridgemodel.InternalCancelBotSoulEditResponse{
		Ok:          true,
		InboxItemId: cancelRes.InboxItemID,
		State:       string(cancelRes.State),
		BotId:       cancelRes.BotID,
		Reason:      cancelRes.Reason,
		ResolvedAt:  cancelRes.ResolvedAt,
	})
}
