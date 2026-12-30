package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// shortAskWaitSlotSkipThreshold is the strict upper bound (in seconds) below
// which POST /v1/ask --wait keeps its concurrency slot instead of releasing
// and reacquiring it, avoiding unnecessary slot churn on brief probes.
const shortAskWaitSlotSkipThreshold = 5.0

// AskChoicePayloadView decodes the canonical choice Inbox payload JSON for
// GET /v1/ask listing projections.
type AskChoicePayloadView struct {
	ItemID      string               `json:"item_id"`
	WorkItemID  string               `json:"work_item_id"`
	CommentID   string               `json:"comment_id"`
	Question    string               `json:"question"`
	Recommended *string              `json:"recommended"`
	MultiSelect bool                 `json:"multi_select"`
	Options     []inbox.ChoiceOption `json:"options"`
}

// AskChoiceResolutionView decodes the committed selected_option_ids resolution
// JSON on a resolved choice Inbox card.
type AskChoiceResolutionView struct {
	SelectedOptionIDs []string `json:"selected_option_ids"`
	Note              string   `json:"note"`
	Reason            string   `json:"reason"`
}

// AskUser handles POST /v1/ask for scoped RoleAgentRun callers.
func (h *Handler) AskUser(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || (h.items == nil && h.inbox == nil) {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Ask inbox service is not configured."))
		return
	}
	var req botmodel.AskUserRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	askOpts, recLabel, err := validateAskRequest(&req)
	if err != nil {
		pack.Error(c, err)
		return
	}

	var (
		preItemID    string
		waitCh       <-chan *inbox.ResolutionResult
		cancelWaiter func()
	)
	if req.GetWait() {
		preItemID, err = constants.NewPrefixedID(constants.PrefixInboxItem)
		if err != nil {
			pack.Error(c, err)
			return
		}
		// Pre-register the inline waiter BEFORE persisting the inbox row so
		// concurrent Resolve/Reset calls occurring immediately after commit
		// always find and wake this waiter without any lost-wakeup window.
		if h.waiters != nil {
			waitCh, cancelWaiter = h.waiters.RegisterWithCancel(preItemID)
			defer cancelWaiter()
		}
	}

	var (
		item                *inbox.ItemView
		workItemID          string
		commentID           string
		replacedInboxItemID *string
	)
	if h.items != nil {
		askRes, aErr := h.items.AskOnWorkItem(ctx, *scope, workitem.AskOnWorkItemInput{
			PreInboxItemID:     preItemID,
			ItemID:             req.ItemId,
			Question:           req.GetQuestion(),
			Note:               req.Note,
			Options:            askOpts,
			Recommended:        recLabel,
			MultiSelect:        req.GetMultiSelect(),
			ReplaceInboxItemID: req.ReplaceInboxItemId,
		}, h.waiters)
		if aErr != nil {
			pack.Error(c, aErr)
			return
		}
		item = &askRes.InboxItem
		workItemID = askRes.Item.ID
		commentID = askRes.Comment.ID
		replacedInboxItemID = askRes.ReplacedInboxItemID
	} else {
		created, cErr := h.createAskInboxItem(ctx, scope, preItemID, &req, askOpts, recLabel)
		if cErr != nil {
			pack.Error(c, cErr)
			return
		}
		item = created
		workItemID, commentID = extractBoundIDsFromInboxPayload(item.Payload)
	}

	if !req.GetWait() {
		pack.OK(c, inbox.AskUserResult{
			OK:                  true,
			InboxItemID:         item.ID,
			WorkItemID:          workItemID,
			CommentID:           commentID,
			Status:              "pending",
			ReplacedInboxItemID: replacedInboxItemID,
		})
		return
	}

	resp, waitErr := h.waitForAskResolution(
		ctx, *scope, item, workItemID, commentID, waitCh, cancelWaiter, req.TimeoutSeconds, req.GetCancelOnTimeout(),
	)
	if waitErr != nil {
		pack.Error(c, waitErr)
		return
	}
	resp.ReplacedInboxItemID = replacedInboxItemID
	pack.OK(c, resp)
}

func parseAskOptionSpec(raw string) (label string, desc *string) {
	trimmedSpec := strings.TrimSpace(raw)
	if left, right, ok := strings.Cut(trimmedSpec, " | "); ok {
		l := strings.TrimSpace(left)
		r := strings.TrimSpace(right)
		if l != "" && r != "" {
			return l, &r
		}
	}
	return trimmedSpec, nil
}

func validateAskRequest(req *botmodel.AskUserRequest) ([]workitem.AskOption, *string, error) {
	question := req.GetQuestion()
	if strings.TrimSpace(question) == "" || utf8.RuneCountInString(question) > 4000 {
		return nil, nil, errno.ValidationError.WithMessage("question length must be between 1 and 4000 characters.")
	}
	options := req.GetOptions()
	if len(options) > 16 {
		return nil, nil, errno.ValidationError.WithMessage("options must have at most 16 entries.")
	}
	if len(options) == 1 {
		return nil, nil, errno.ValidationError.WithMessage("At least 2 options are required when options are specified.")
	}
	if req.GetMultiSelect() && len(options) < 2 {
		return nil, nil, errno.ValidationError.WithMessage("multi_select requires at least 2 options.")
	}
	if req.TimeoutSeconds != nil && (*req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600) {
		return nil, nil, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600.")
	}
	var rawRec string
	if req.Recommended != nil {
		rawRec = strings.TrimSpace(*req.Recommended)
		if rawRec == "" {
			return nil, nil, errno.ValidationError.WithMessage("recommended must not be empty when provided.")
		}
		if len(options) == 0 {
			return nil, nil, errno.ValidationError.WithMessage("recommended cannot be specified when options is empty.")
		}
	}
	seenLabels := make(map[string]struct{}, len(options))
	askOpts := make([]workitem.AskOption, len(options))
	var matchedRec *string
	for i, rawOpt := range options {
		if strings.TrimSpace(rawOpt) == "" {
			return nil, nil, errno.ValidationError.WithMessage("options must not contain empty strings.")
		}
		optID := fmt.Sprintf("opt_%d", i+1)
		idxStr := strconv.Itoa(i + 1)
		label, desc := parseAskOptionSpec(rawOpt)
		normLabel := strings.ToLower(strings.TrimSpace(label))
		if normLabel == "" {
			return nil, nil, errno.ValidationError.WithMessage("option label must not be empty.")
		}
		if _, dup := seenLabels[normLabel]; dup {
			return nil, nil, errno.ValidationError.WithMessage(fmt.Sprintf("Duplicate option label %q.", label))
		}
		seenLabels[normLabel] = struct{}{}
		isRec := rawRec != "" && (rawRec == strings.TrimSpace(rawOpt) || rawRec == label || rawRec == optID || rawRec == idxStr)
		if isRec && matchedRec == nil {
			l := label
			matchedRec = &l
		}
		askOpts[i] = workitem.AskOption{
			ID:          optID,
			Label:       label,
			Description: desc,
			Recommended: isRec,
		}
	}
	if rawRec != "" && matchedRec == nil {
		return nil, nil, errno.ValidationError.WithMessage("recommended must match one of the provided options or its 1-based index.")
	}
	return askOpts, matchedRec, nil
}

func (h *Handler) createAskInboxItem(
	ctx context.Context,
	scope *workitem.InternalCallerScope,
	preItemID string,
	req *botmodel.AskUserRequest,
	askOpts []workitem.AskOption,
	recLabel *string,
) (*inbox.ItemView, error) {
	question := req.GetQuestion()
	title := inbox.FormatChoiceTitle(question)
	summary := truncateRunes(question, 200)
	var ctxPtr *string
	if req.Note != nil && strings.TrimSpace(*req.Note) != "" {
		trimmedNote := strings.TrimSpace(*req.Note)
		summary = trimmedNote
		ctxPtr = &trimmedNote
	}
	choiceOpts := make([]inbox.ChoiceOption, len(askOpts))
	for i, o := range askOpts {
		choiceOpts[i] = inbox.ChoiceOption{
			ID:          o.ID,
			Label:       o.Label,
			Description: o.Description,
			Recommended: o.Recommended,
		}
	}
	return h.inbox.CreateChoiceItem(ctx, inbox.ChoiceInboxInput{
		ID:          preItemID,
		BotID:       scope.BotID,
		SessionID:   nonEmptyPtr(scope.SessionID),
		RunID:       nonEmptyPtr(scope.RunID),
		ItemID:      req.ItemId,
		WorkItemID:  req.ItemId,
		Title:       title,
		Summary:     summary,
		Question:    question,
		Context:     ctxPtr,
		Recommended: recLabel,
		MultiSelect: req.GetMultiSelect(),
		Options:     choiceOpts,
		AllowNote:   true,
	})
}

func extractBoundIDsFromInboxPayload(raw json.RawMessage) (workItemID, commentID string) {
	if len(raw) == 0 {
		return "", ""
	}
	var parsed AskChoicePayloadView
	if json.Unmarshal(raw, &parsed) != nil {
		return "", ""
	}
	if parsed.WorkItemID != "" {
		workItemID = parsed.WorkItemID
	} else {
		workItemID = parsed.ItemID
	}
	return workItemID, parsed.CommentID
}

func (h *Handler) waitForAskResolution(
	ctx context.Context,
	scope workitem.InternalCallerScope,
	item *inbox.ItemView,
	workItemID, commentID string,
	ch <-chan *inbox.ResolutionResult,
	cancelWaiter func(),
	timeoutSeconds *float64,
	cancelOnTimeout bool,
) (inbox.AskUserResult, error) {
	if ch == nil {
		approved := false
		note := "Ask waiter registry is not configured."
		return inbox.AskUserResult{
			OK: true, InboxItemID: item.ID, WorkItemID: workItemID, CommentID: commentID,
			Status: "cancelled", Approved: &approved, Note: &note,
		}, nil
	}

	// Skip releasing the concurrency slot for very short wait probes (<5s) to
	// avoid gratuitous slot churn. For normal waits (>=5s or unbounded), once a
	// slot is released it MUST be fully reacquired via ReacquireSlot(ctx, ...)
	// before returning HTTP 200 so the parent run never resumes as an uncounted
	// ghost run stuck in waiting_for_user.
	shouldReleaseSlot := h.slots != nil &&
		(timeoutSeconds == nil || *timeoutSeconds <= 0 || *timeoutSeconds >= shortAskWaitSlotSkipThreshold)
	slotReleased := false
	reacquired := false
	if shouldReleaseSlot {
		if err := h.slots.ReleaseSlot(ctx, scope, item.ID); err == nil {
			slotReleased = true
			defer func() {
				if slotReleased && !reacquired {
					_ = h.slots.ReacquireSlot(ctx, scope, item.ID)
				}
			}()
		}
	}

	result := h.awaitAskOutcome(ctx, scope, item, workItemID, commentID, ch, cancelWaiter, timeoutSeconds, cancelOnTimeout)

	if slotReleased {
		reacquired = true
		if err := h.slots.ReacquireSlot(ctx, scope, item.ID); err != nil {
			slog.WarnContext(ctx, "bot: failed to reacquire concurrency slot after ask wait",
				"run_id", scope.RunID,
				"inbox_item_id", item.ID,
				"error", err,
			)
			if ctx.Err() != nil {
				approved := false
				return inbox.AskUserResult{
					OK: true, InboxItemID: item.ID, WorkItemID: workItemID, CommentID: commentID,
					Status: "cancelled", Approved: &approved,
				}, nil
			}
			return inbox.AskUserResult{}, errno.ServiceUnavailable.WithMessage("Failed to reacquire concurrency slot after ask wait.")
		}
	}
	return result, nil
}

func (h *Handler) awaitAskOutcome(
	ctx context.Context,
	scope workitem.InternalCallerScope,
	item *inbox.ItemView,
	workItemID, commentID string,
	ch <-chan *inbox.ResolutionResult,
	cancelWaiter func(),
	timeoutSeconds *float64,
	cancelOnTimeout bool,
) inbox.AskUserResult {
	waitCtx := ctx
	var cancel context.CancelFunc
	if timeoutSeconds != nil && *timeoutSeconds > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, time.Duration(*timeoutSeconds*float64(time.Second)))
		defer cancel()
	}

	select {
	case res := <-ch:
		return h.buildAskResolutionResponse(item.ID, workItemID, commentID, res)
	case <-waitCtx.Done():
		// Unregister the inline waiter FIRST (atomic under AskWaiterRegistry.mu)
		// before CancelAsk or ReacquireSlot runs so any human answer committed
		// strictly before cancelWaiter() is readable below and any answer
		// arriving after observes Notify()==false and wakes via durable_resume.
		if cancelWaiter != nil {
			cancelWaiter()
		}
		select {
		case raced := <-ch:
			if raced != nil {
				return h.buildAskResolutionResponse(item.ID, workItemID, commentID, raced)
			}
		default:
		}

		approved := false
		if ctx.Err() != nil {
			return inbox.AskUserResult{
				OK: true, InboxItemID: item.ID, WorkItemID: workItemID, CommentID: commentID,
				Status: "cancelled", Approved: &approved,
			}
		}
		cancelled := false
		if cancelOnTimeout {
			reason := "wait_timeout"
			if h.items != nil {
				_, cErr := h.items.CancelAsk(ctx, scope, item.ID, &reason, h.waiters)
				if cErr == nil {
					cancelled = true
				} else if !errors.Is(cErr, errno.CollabAlreadyResolved) {
					slog.WarnContext(ctx, "bot: auto-cancel ask on wait timeout failed",
						"inbox_item_id", item.ID, "run_id", scope.RunID, "error", cErr)
				}
			} else if h.inbox != nil {
				_, cErr := h.inbox.Resolve(ctx, item.ID, inbox.ResolveInput{
					Decision:   "dismissed",
					DecidedVia: "agent_cli",
					Note:       &reason,
				})
				if cErr == nil {
					cancelled = true
				} else if !errors.Is(cErr, errno.CollabAlreadyResolved) {
					slog.WarnContext(ctx, "bot: auto-dismiss ask on wait timeout failed",
						"inbox_item_id", item.ID, "run_id", scope.RunID, "error", cErr)
				}
			}
		}
		note := "Timed out waiting for user decision."
		return inbox.AskUserResult{
			OK: true, InboxItemID: item.ID, WorkItemID: workItemID, CommentID: commentID,
			Status: "timeout", Cancelled: cancelled, Approved: &approved, Note: &note,
		}
	}
}

func (h *Handler) buildAskResolutionResponse(
	inboxItemID, workItemID, commentID string,
	res *inbox.ResolutionResult,
) inbox.AskUserResult {
	if res == nil {
		approved := false
		return inbox.AskUserResult{
			OK: true, InboxItemID: inboxItemID, WorkItemID: workItemID, CommentID: commentID,
			Status: "cancelled", Approved: &approved,
		}
	}
	detail := inbox.ExtractChoiceOutcomeDetail(res)
	status := "cancelled"
	if detail.Approved {
		status = "resolved"
	}
	redactOpt := func(val string) *string {
		if val == "" {
			return nil
		}
		r := h.redactText(val)
		return &r
	}
	var redactedAtts []string
	if len(detail.Attachments) > 0 {
		redactedAtts = make([]string, len(detail.Attachments))
		for i, a := range detail.Attachments {
			normalized := strings.TrimSpace(a)
			if normalized != "" && !strings.Contains(normalized, "/") && workItemID != "" {
				normalized = "/v1/items/" + workItemID + "/attachments/" + normalized
			}
			redactedAtts[i] = h.redactText(normalized)
		}
	}
	var approvedPtr *bool
	if !detail.Approved {
		f := false
		approvedPtr = &f
	} else if detail.HasBooleanApproval {
		v := detail.BooleanApproved
		approvedPtr = &v
	}
	return inbox.AskUserResult{
		OK:                true,
		InboxItemID:       inboxItemID,
		WorkItemID:        workItemID,
		CommentID:         commentID,
		Status:            status,
		Approved:          approvedPtr,
		Choice:            redactOpt(detail.Choice),
		Note:              redactOpt(detail.Note),
		SelectedOptionID:  redactOpt(detail.SelectedOptionID),
		SelectedOptionIDs: detail.SelectedOptionIDs,
		SelectedLabel:     redactOpt(detail.SelectedLabel),
		ReplyText:         redactOpt(detail.ReplyText),
		Attachments:       redactedAtts,
	}
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

// CancelAsk handles POST /v1/ask/:inbox_item_id/cancel.
func (h *Handler) CancelAsk(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.items == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Ask service is not configured."))
		return
	}
	var req botmodel.CancelAskRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	res, err := h.items.CancelAsk(ctx, *scope, req.GetInboxItemId(), req.Reason, h.waiters)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, &botmodel.CancelAskResponse{
		Ok:          true,
		InboxItemId: res.InboxItemID,
		State:       res.State,
		WorkItemId:  res.WorkItemID,
		Reason:      res.Reason,
		ResolvedAt:  res.ResolvedAt,
	})
}

// ListAsks handles GET /v1/ask, returning pending, resolved, approved,
// rejected, cancelled, ignored, superseded, expired, or all choice Inbox items
// scoped to the caller's Bot and Session.
func (h *Handler) ListAsks(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.inbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Ask inbox service is not configured."))
		return
	}
	var req botmodel.ListAsksRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt32("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	rawState := strings.ToLower(strings.TrimSpace(req.GetState()))
	if rawState == "" {
		rawState = "pending"
	}
	var (
		statePtr       *inbox.State
		onlySuperseded bool
	)
	switch rawState {
	case "pending":
		st := inbox.StatePending
		statePtr = &st
	case "resolved":
		st := inbox.StateResolved
		statePtr = &st
	case "approved":
		st := inbox.StateApproved
		statePtr = &st
	case "rejected":
		st := inbox.StateRejected
		statePtr = &st
	case "cancelled":
		st := inbox.StateCancelled
		statePtr = &st
	case "expired":
		st := inbox.StateExpired
		statePtr = &st
	case "ignored":
		st := inbox.StateIgnored
		statePtr = &st
	case "superseded":
		statePtr = nil
		onlySuperseded = true
	case "all":
		statePtr = nil
	default:
		pack.Error(c, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid state %q (allowed: pending, resolved, approved, rejected, cancelled, ignored, superseded, expired, all).", rawState),
		))
		return
	}
	kind := inbox.KindChoice
	botID := scope.BotID
	queryLimit := limit
	if onlySuperseded {
		queryLimit = 200
	}
	page, err := h.inbox.ListItems(ctx, inbox.ListOptions{
		Kind:      &kind,
		State:     statePtr,
		BotID:     &botID,
		SessionID: nonEmptyPtr(scope.SessionID),
		Cursor:    req.GetCursor(),
		Limit:     queryLimit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	items := make([]*botmodel.AskItemView, 0, len(page.Items))
	for _, it := range page.Items {
		view := h.toAskItemView(it)
		if onlySuperseded && view.State != "superseded" {
			continue
		}
		items = append(items, view)
		if onlySuperseded && len(items) >= limit {
			break
		}
	}
	nextCur := page.NextCursor
	hasMore := page.HasMore
	if onlySuperseded {
		hasMore = false
		nextCur = nil
	}
	pack.OK(c, &botmodel.ListAsksResponse{
		Items:      items,
		NextCursor: nextCur,
		HasMore:    hasMore,
	})
}

func (h *Handler) toAskItemView(it inbox.ItemView) *botmodel.AskItemView {
	question := it.Title
	var (
		opts        = make([]string, 0)
		optDetails  []*botmodel.WorkItemAskOptionView
		multiSelect bool
		recommended *string
		labelByID   = make(map[string]string)
		workItemID  string
		commentID   string
	)
	if len(it.Payload) > 0 {
		var payload AskChoicePayloadView
		if err := json.Unmarshal(it.Payload, &payload); err == nil {
			if strings.TrimSpace(payload.Question) != "" {
				question = payload.Question
			}
			if payload.WorkItemID != "" {
				workItemID = payload.WorkItemID
			} else {
				workItemID = payload.ItemID
			}
			commentID = payload.CommentID
			multiSelect = payload.MultiSelect
			if payload.Recommended != nil && strings.TrimSpace(*payload.Recommended) != "" {
				rec := h.redactText(strings.TrimSpace(*payload.Recommended))
				recommended = &rec
			}
			opts = make([]string, 0, len(payload.Options))
			optDetails = make([]*botmodel.WorkItemAskOptionView, 0, len(payload.Options))
			for _, o := range payload.Options {
				label := h.redactText(o.Label)
				opts = append(opts, label)
				labelByID[o.ID] = label
				var descPtr *string
				if o.Description != nil && strings.TrimSpace(*o.Description) != "" {
					d := h.redactText(strings.TrimSpace(*o.Description))
					descPtr = &d
				}
				optDetails = append(optDetails, &botmodel.WorkItemAskOptionView{
					Id:          o.ID,
					Label:       label,
					Description: descPtr,
					Recommended: o.Recommended,
				})
				if o.Recommended && recommended == nil {
					rec := label
					recommended = &rec
				}
			}
		}
	}
	var (
		choicePtr    *string
		replyTextPtr *string
		displayState = string(it.State)
	)
	if len(it.Resolution) > 0 {
		var res AskChoiceResolutionView
		if err := json.Unmarshal(it.Resolution, &res); err == nil {
			if it.State == inbox.StateIgnored && strings.HasPrefix(strings.ToLower(strings.TrimSpace(res.Reason)), "superseded") {
				displayState = "superseded"
			}
			if strings.TrimSpace(res.Note) != "" {
				rt := h.redactText(strings.TrimSpace(res.Note))
				replyTextPtr = &rt
			}
			if len(res.SelectedOptionIDs) > 0 {
				resolvedLabels := make([]string, 0, len(res.SelectedOptionIDs))
				for _, oid := range res.SelectedOptionIDs {
					if lbl, ok := labelByID[oid]; ok && lbl != "" {
						resolvedLabels = append(resolvedLabels, lbl)
					} else if oid != "" {
						resolvedLabels = append(resolvedLabels, h.redactText(oid))
					}
				}
				if len(resolvedLabels) > 0 {
					joined := strings.Join(resolvedLabels, ", ")
					choicePtr = &joined
				}
			}
		}
	}
	return &botmodel.AskItemView{
		InboxItemId:   it.ID,
		WorkItemId:    workItemID,
		CommentId:     commentID,
		State:         displayState,
		Question:      h.redactText(question),
		Options:       opts,
		OptionDetails: optDetails,
		MultiSelect:   multiSelect,
		Recommended:   recommended,
		Choice:        choicePtr,
		ReplyText:     replyTextPtr,
		CreatedAt:     it.CreatedAt,
		ResolvedAt:    it.ResolvedAt,
	}
}

func botOfferStatusViewToProto(v *sessionsvc.BotOfferStatusView) *botmodel.BotOfferStatusResponse {
	p := v.Proposal
	inbID := v.InboxItemID
	if inbID == "" {
		inbID = v.OfferID
	}
	return &botmodel.BotOfferStatusResponse{
		OfferId:         v.OfferID,
		InboxItemId:     &inbID,
		SessionId:       v.SessionID,
		ProposerBotId:   v.ProposerBotID,
		ProposerBotName: v.ProposerBotName,
		Status:          v.Status,
		Proposal: &botmodel.BotCreateOfferProposal{
			Name:                  p.Name,
			Role:                  p.Role,
			AvatarRef:             p.AvatarRef,
			InitialSoul:           p.InitialSoul,
			DefaultHarnessId:      string(p.DefaultHarnessID),
			DefaultModel:          p.DefaultModel,
			DefaultEffort:         p.DefaultEffort,
			DefaultFast:           p.DefaultFast,
			DefaultPermissionMode: p.DefaultPermissionMode,
			ProjectIds:            p.ProjectIDs,
			ConnectorIds:          p.ConnectorIDs,
		},
		CreatedBotId:   v.CreatedBotID,
		CreatedBotName: v.CreatedBotName,
		OfferedAt:      v.OfferedAt,
		ResolvedAt:     v.ResolvedAt,
		RawStatus:      v.RawStatus,
	}
}

// CreateBotOffer handles POST /v1/bots/offer (HTTP 201 Created).
func (h *Handler) CreateBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.botOfferLifecycle == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Bot offer service is not configured."))
		return
	}
	var req botmodel.CreateBotOfferRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var harnessID *sse.HarnessID
	if req.DefaultHarnessId != nil {
		hid := sse.HarnessID(*req.DefaultHarnessId)
		harnessID = &hid
	}
	resp, err := h.botOfferLifecycle.CreateBotOffer(ctx, scope.SessionID, scope.BotID, nonEmptyPtr(scope.RunID), sessionsvc.BotCreateOfferRequest{
		Name:                  req.GetName(),
		Role:                  req.GetRole(),
		AvatarRef:             req.AvatarRef,
		InitialSoul:           req.GetInitialSoul(),
		DefaultHarnessID:      harnessID,
		DefaultModel:          req.DefaultModel,
		DefaultEffort:         req.GetDefaultEffort(),
		DefaultFast:           req.GetDefaultFast(),
		DefaultPermissionMode: req.GetDefaultPermissionMode(),
		ProjectIDs:            req.GetProjectIds(),
		ConnectorIDs:          req.GetConnectorIds(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// ListBotOffers handles GET /v1/bots/offers with unified status normalization
// (resolved/accepted/approved -> created, ignored -> dismissed).
func (h *Handler) ListBotOffers(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.botOfferLifecycle == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Bot offer service is not configured."))
		return
	}
	var req botmodel.ListBotOffersRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt32("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	filterStatus := strings.ToLower(strings.TrimSpace(req.GetStatus()))
	switch filterStatus {
	case "accepted", "approved", "resolved":
		filterStatus = "created"
	case "ignored":
		filterStatus = "dismissed"
	}
	switch filterStatus {
	case "", "all", "pending", "created", "rejected", "dismissed", "cancelled", "expired", "superseded":
	default:
		pack.Error(c, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid offer status filter %q (allowed: pending, created, resolved, rejected, dismissed, ignored, cancelled, expired, superseded, all).", req.GetStatus()),
		))
		return
	}

	views, err := h.botOfferLifecycle.ListBotOffers(ctx, scope.SessionID, filterStatus, limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	items := make([]*botmodel.BotOfferStatusResponse, 0, len(views))
	for i := range views {
		items = append(items, botOfferStatusViewToProto(&views[i]))
	}
	pack.OK(c, &botmodel.ListBotOffersResponse{
		Ok:    true,
		Items: items,
	})
}

// GetBotOffer handles GET /v1/bots/offers/:offer_id.
func (h *Handler) GetBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.botOfferLifecycle == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Bot offer service is not configured."))
		return
	}
	var req botmodel.GetBotOfferRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	offerID := strings.TrimSpace(req.GetOfferId())
	if offerID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("offer_id must not be empty."))
		return
	}
	view, err := h.botOfferLifecycle.GetBotOffer(ctx, offerID, scope.SessionID, scope.BotID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, botOfferStatusViewToProto(view))
}

// CancelBotOffer handles POST /v1/bots/offers/:offer_id/cancel.
func (h *Handler) CancelBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, err := requireAgentScope(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h == nil || h.botOfferLifecycle == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Bot offer cancellation is not configured."))
		return
	}
	var req botmodel.CancelBotOfferRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	offerID := strings.TrimSpace(req.GetOfferId())
	if offerID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("offer_id must not be empty."))
		return
	}
	reason := ""
	if req.Reason != nil {
		reason = strings.TrimSpace(*req.Reason)
	}
	if _, err := h.botOfferLifecycle.CancelBotOffer(ctx, scope.SessionID, offerID, scope.BotID, reason); err != nil {
		pack.Error(c, err)
		return
	}
	if view, gErr := h.botOfferLifecycle.GetBotOffer(ctx, offerID, scope.SessionID, scope.BotID); gErr == nil && view != nil {
		pack.OK(c, botOfferStatusViewToProto(view))
		return
	}
	inbID := offerID
	pack.OK(c, &botmodel.BotOfferStatusResponse{
		OfferId:       offerID,
		InboxItemId:   &inbID,
		SessionId:     scope.SessionID,
		ProposerBotId: scope.BotID,
		Status:        "cancelled",
	})
}
