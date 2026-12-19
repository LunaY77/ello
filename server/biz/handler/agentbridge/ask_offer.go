package agentbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// AskUser handles POST /internal/v1/ask.
func (h *Handler) AskUser(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.inbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "ASK_PORT_UNAVAILABLE", "Ask inbox port is not configured.", false, nil)
		return
	}
	var req bridgemodel.AskUserRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	choiceOpts, err := validateAskRequest(&req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}

	var (
		preItemID string
		waitCh    <-chan *inbox.ResolutionResult
	)
	if req.GetWait() {
		preItemID, err = constants.NewPrefixedID(constants.PrefixInboxItem)
		if err != nil {
			WriteDomainError(c, err)
			return
		}
		// Pre-register the inline waiter BEFORE persisting the inbox row so
		// concurrent Resolve/Reset calls occurring immediately after commit
		// always find and wake this waiter without any lost-wakeup window.
		if h.waiters != nil {
			waitCh = h.waiters.Register(preItemID)
			defer h.waiters.Discard(preItemID)
		}
	}

	item, err := h.createAskInboxItem(ctx, scope, preItemID, &req, choiceOpts)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !req.GetWait() {
		pack.OK(c, inbox.AskUserResult{
			OK:          true,
			InboxItemID: item.ID,
			Status:      "pending",
		})
		return
	}

	resp := h.waitForAskResolution(ctx, *scope, item, waitCh, req.TimeoutSeconds)
	pack.OK(c, resp)
}

func validateAskRequest(req *bridgemodel.AskUserRequest) ([]inbox.ChoiceOption, error) {
	question := req.GetQuestion()
	if strings.TrimSpace(question) == "" || utf8.RuneCountInString(question) > 4000 {
		return nil, errno.ValidationError.WithMessage("question length must be between 1 and 4000 characters.")
	}
	options := req.GetOptions()
	if len(options) > 16 {
		return nil, errno.ValidationError.WithMessage("options must have at most 16 entries.")
	}
	if req.TimeoutSeconds != nil && (*req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600) {
		return nil, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600.")
	}
	if req.Recommended != nil && strings.TrimSpace(*req.Recommended) == "" {
		return nil, errno.ValidationError.WithMessage("recommended must not be empty when provided.")
	}
	for _, opt := range options {
		if strings.TrimSpace(opt) == "" {
			return nil, errno.ValidationError.WithMessage("options must not contain empty strings.")
		}
	}
	if req.Recommended != nil && len(options) > 0 && !slices.Contains(options, *req.Recommended) {
		return nil, errno.ValidationError.WithMessage("recommended must match one of the provided options.")
	}
	if len(options) == 0 {
		options = []string{"Approve", "Deny"}
	}
	choiceOpts := make([]inbox.ChoiceOption, len(options))
	for i, label := range options {
		rec := req.Recommended != nil && label == *req.Recommended
		choiceOpts[i] = inbox.ChoiceOption{
			ID:          fmt.Sprintf("opt_%d", i+1),
			Label:       label,
			Recommended: rec,
		}
	}
	return choiceOpts, nil
}

func (h *Handler) createAskInboxItem(
	ctx context.Context,
	scope *workitem.InternalCallerScope,
	preItemID string,
	req *bridgemodel.AskUserRequest,
	choiceOpts []inbox.ChoiceOption,
) (*inbox.ItemView, error) {
	question := req.GetQuestion()
	title := truncateRunes(question, 120)
	summary := truncateRunes(question, 200)
	if req.Note != nil && strings.TrimSpace(*req.Note) != "" {
		summary = *req.Note
	}
	return h.inbox.CreateChoiceItem(ctx, inbox.ChoiceInboxInput{
		ID:          preItemID,
		BotID:       scope.BotID,
		SessionID:   nonEmptyPtr(scope.SessionID),
		RunID:       nonEmptyPtr(scope.RunID),
		Title:       title,
		Summary:     summary,
		Question:    question,
		MultiSelect: false,
		Options:     choiceOpts,
		AllowNote:   true,
	})
}

func (h *Handler) waitForAskResolution(
	ctx context.Context,
	scope workitem.InternalCallerScope,
	item *inbox.ItemView,
	ch <-chan *inbox.ResolutionResult,
	timeoutSeconds *float64,
) inbox.AskUserResult {
	if ch == nil {
		approved := false
		note := "Ask waiter registry is not configured."
		return inbox.AskUserResult{OK: true, InboxItemID: item.ID, Status: "cancelled", Approved: &approved, Note: &note}
	}

	slotReleased := false
	if h.slots != nil {
		if err := h.slots.ReleaseSlot(ctx, scope, item.ID); err == nil {
			slotReleased = true
			defer func() {
				if slotReleased {
					_ = h.slots.ReacquireSlot(context.WithoutCancel(ctx), scope, item.ID)
				}
			}()
		}
	}

	waitCtx := ctx
	var cancel context.CancelFunc
	if timeoutSeconds != nil && *timeoutSeconds > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, time.Duration(*timeoutSeconds*float64(time.Second)))
		defer cancel()
	}

	select {
	case res := <-ch:
		return h.buildAskResolutionResponse(item.ID, res)
	case <-waitCtx.Done():
		approved := false
		if ctx.Err() != nil {
			return inbox.AskUserResult{OK: true, InboxItemID: item.ID, Status: "cancelled", Approved: &approved}
		}
		note := "Timed out waiting for user decision."
		return inbox.AskUserResult{OK: true, InboxItemID: item.ID, Status: "timeout", Approved: &approved, Note: &note}
	}
}

func (h *Handler) buildAskResolutionResponse(inboxItemID string, res *inbox.ResolutionResult) inbox.AskUserResult {
	if res == nil {
		approved := false
		return inbox.AskUserResult{OK: true, InboxItemID: inboxItemID, Status: "cancelled", Approved: &approved}
	}
	approved, choice, note := inbox.ExtractChoiceOutcome(res)
	status := "cancelled"
	if approved {
		status = "resolved"
	}
	var choicePtr, notePtr *string
	if choice != "" {
		redacted := h.redactText(choice)
		choicePtr = &redacted
	}
	if note != "" {
		redacted := h.redactText(note)
		notePtr = &redacted
	}
	return inbox.AskUserResult{
		OK:          true,
		InboxItemID: inboxItemID,
		Status:      status,
		Approved:    &approved,
		Choice:      choicePtr,
		Note:        notePtr,
	}
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

// CreateBotOffer handles POST /internal/v1/bots/offer (HTTP 201 Created).
// It delegates directly to session.Service.CreateBotOffer so the proposal is
// written as a bot.create_offer system.notice node in the session's JSONL v4
// journal and broadcast live over the session SSE bus.
func (h *Handler) CreateBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.botOffers == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_OFFER_PORT_UNAVAILABLE", "Bot offer service is not configured on internal bridge.", false, nil)
		return
	}
	var req bridgemodel.InternalBotOfferRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	var toolsCfg *sessionsvc.BotOfferToolsConfig
	if req.ToolsConfig != nil {
		toolsCfg = &sessionsvc.BotOfferToolsConfig{
			Web:      req.ToolsConfig.GetWeb(),
			Browser:  req.ToolsConfig.GetBrowser(),
			Terminal: req.ToolsConfig.GetTerminal(),
		}
	}
	var harnessID *sse.HarnessID
	if req.DefaultHarnessId != nil {
		hid := sse.HarnessID(*req.DefaultHarnessId)
		harnessID = &hid
	}
	resp, err := h.botOffers.CreateBotOffer(ctx, scope.SessionID, scope.BotID, nonEmptyPtr(scope.RunID), sessionsvc.BotCreateOfferRequest{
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
		ToolsConfig:           toolsCfg,
		ConnectorIDs:          req.GetConnectorIds(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.Created(c, resp)
}

// AskChoicePayloadView decodes the canonical choice Inbox payload JSON for
// GET /internal/v1/ask listing projections.
type AskChoicePayloadView struct {
	Question string               `json:"question"`
	Options  []inbox.ChoiceOption `json:"options"`
}

// AskChoiceResolutionView decodes the committed selected_option_ids resolution
// JSON on a resolved choice Inbox card.
type AskChoiceResolutionView struct {
	SelectedOptionIDs []string `json:"selected_option_ids"`
}

// InternalListAsks handles GET /internal/v1/ask, returning pending or all
// choice Inbox items scoped to the caller's Bot and Session.
func (h *Handler) InternalListAsks(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.inbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "ASK_PORT_UNAVAILABLE", "Ask inbox port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalListAsksRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	rawState := strings.ToLower(strings.TrimSpace(req.GetState()))
	if rawState == "" {
		rawState = "pending"
	}
	var statePtr *inbox.State
	switch rawState {
	case "pending":
		st := inbox.StatePending
		statePtr = &st
	case "all":
		statePtr = nil
	default:
		WriteDomainError(c, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid state %q (allowed: pending, all).", rawState),
		))
		return
	}
	kind := inbox.KindChoice
	botID := scope.BotID
	page, err := h.inbox.ListItems(ctx, inbox.ListOptions{
		Kind:      &kind,
		State:     statePtr,
		BotID:     &botID,
		SessionID: nonEmptyPtr(scope.SessionID),
		Cursor:    req.GetCursor(),
		Limit:     limit,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	items := make([]*bridgemodel.InternalAskItemView, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, h.toInternalAskItemView(it))
	}
	pack.OK(c, &bridgemodel.InternalListAsksResponse{
		Items:      items,
		NextCursor: page.NextCursor,
		HasMore:    page.HasMore,
	})
}

func (h *Handler) toInternalAskItemView(it inbox.ItemView) *bridgemodel.InternalAskItemView {
	question := it.Title
	var (
		opts        = make([]string, 0)
		recommended *string
		labelByID   = make(map[string]string)
	)
	if len(it.Payload) > 0 {
		var payload AskChoicePayloadView
		if err := json.Unmarshal(it.Payload, &payload); err == nil {
			if strings.TrimSpace(payload.Question) != "" {
				question = payload.Question
			}
			opts = make([]string, 0, len(payload.Options))
			for _, o := range payload.Options {
				label := h.redactText(o.Label)
				opts = append(opts, label)
				labelByID[o.ID] = label
				if o.Recommended && recommended == nil {
					rec := label
					recommended = &rec
				}
			}
		}
	}
	var choicePtr *string
	if len(it.Resolution) > 0 {
		var res AskChoiceResolutionView
		if err := json.Unmarshal(it.Resolution, &res); err == nil && len(res.SelectedOptionIDs) > 0 {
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
	return &bridgemodel.InternalAskItemView{
		InboxItemId: it.ID,
		State:       string(it.State),
		Question:    h.redactText(question),
		Options:     opts,
		Recommended: recommended,
		Choice:      choicePtr,
		CreatedAt:   it.CreatedAt,
		ResolvedAt:  it.ResolvedAt,
	}
}
