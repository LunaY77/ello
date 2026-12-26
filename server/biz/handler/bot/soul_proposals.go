package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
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

// ProposeBotSoulEdit handles POST /v1/bots/soul/propose for scoped RoleAgentRun
// callers. It computes a standard Unified Diff + line stats, creates a pending
// kind="soul_edit" Inbox item, appends a system.notice (code="bot.soul_proposal")
// to the caller's session, and optionally blocks waiting for owner approval
// while releasing and reacquiring the LLM concurrency slot.
func (h *Handler) ProposeBotSoulEdit(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.inbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Inbox service is not configured."))
		return
	}
	var req botmodel.ProposeBotSoulEditRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if fields.IsNull("proposed_content") || strings.TrimSpace(req.GetProposedContent()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("proposed_content must not be empty."))
		return
	}
	if fields.Has("expected_revision") && (fields.IsNull("expected_revision") || strings.TrimSpace(req.GetExpectedRevision()) == "") {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must not be empty when provided."))
		return
	}

	doc, botName, err := h.readCallerSoul(ctx, scope.BotID)
	if err != nil {
		pack.Error(c, err)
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
			pack.Error(c, errno.RevisionConflict.WithMessage(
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
		pack.Error(c, errno.ValidationError.WithMessage("proposed_content is identical to the current SOUL.md."))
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
		pack.Error(c, err)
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
		pack.Error(c, err)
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
	resp := &botmodel.ProposeBotSoulEditResponse{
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
	return nil, "", errno.ServiceUnavailable.WithMessage("Bot SOUL service is not configured.")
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

func applySoulResolutionToResponse(resp *botmodel.ProposeBotSoulEditResponse, res *botinbox.ResolutionResult) {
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

// CancelBotSoulEdit handles POST /v1/bots/soul/proposals/:inbox_item_id/cancel.
// Only the originating Bot may cancel its own pending SOUL.md proposal; the
// terminal state is unified as "cancelled" and any inline waiter is woken.
func (h *Handler) CancelBotSoulEdit(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.inbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Inbox service is not configured."))
		return
	}
	var req botmodel.CancelBotSoulEditRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	cancelRes, resolutionRes, err := h.inbox.CancelSoulEdit(ctx, req.GetInboxItemId(), scope.BotID, req.Reason)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h.waiters != nil && resolutionRes != nil {
		h.waiters.Notify(cancelRes.InboxItemID, resolutionRes)
	}
	pack.OK(c, &botmodel.CancelBotSoulEditResponse{
		Ok:          true,
		InboxItemId: cancelRes.InboxItemID,
		State:       string(cancelRes.State),
		BotId:       cancelRes.BotID,
		Reason:      cancelRes.Reason,
		ResolvedAt:  cancelRes.ResolvedAt,
	})
}
