package agentbridge

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type askRequestBody struct {
	Question       string   `json:"question"`
	Options        []string `json:"options"`
	Recommended    *string  `json:"recommended"`
	Note           *string  `json:"note"`
	Wait           bool     `json:"wait"`
	TimeoutSeconds *float64 `json:"timeout_seconds"`
}

type askResponseBody struct {
	OK          bool    `json:"ok"`
	InboxItemID string  `json:"inbox_item_id"`
	Status      string  `json:"status"`
	Approved    *bool   `json:"approved"`
	Choice      *string `json:"choice"`
	Note        *string `json:"note"`
}

// AskUser handles POST /internal/v1/ask (INTERNAL-001).
func (h *Handler) AskUser(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.inbox == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "ASK_PORT_UNAVAILABLE", "Ask inbox port is not configured.", false, nil)
		return
	}
	var body askRequestBody
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	choiceOpts, err := validateAskRequest(body)
	if err != nil {
		writeDomainError(c, err)
		return
	}

	var (
		preItemID string
		waitCh    <-chan *botsvc.InboxResolutionResult
	)
	if body.Wait {
		preItemID, err = constants.NewPrefixedID(constants.PrefixInboxItem)
		if err != nil {
			writeDomainError(c, err)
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

	item, err := h.createAskInboxItem(ctx, scope, preItemID, body, choiceOpts)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !body.Wait {
		writeJSON(c, consts.StatusOK, askResponseBody{
			OK:          true,
			InboxItemID: item.ID,
			Status:      "pending",
		})
		return
	}

	resp := h.waitForAskResolution(ctx, *scope, item, waitCh, body.TimeoutSeconds)
	writeJSON(c, consts.StatusOK, resp)
}

func validateAskRequest(body askRequestBody) ([]botsvc.ChoiceOption, error) {
	q := strings.TrimSpace(body.Question)
	if q == "" || utf8.RuneCountInString(body.Question) > 4000 {
		return nil, errno.ValidationError.WithMessage("question length must be between 1 and 4000 characters.")
	}
	if len(body.Options) > 16 {
		return nil, errno.ValidationError.WithMessage("options must have at most 16 entries.")
	}
	if body.TimeoutSeconds != nil && (*body.TimeoutSeconds <= 0 || *body.TimeoutSeconds > 3600) {
		return nil, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600.")
	}
	if body.Recommended != nil && strings.TrimSpace(*body.Recommended) == "" {
		return nil, errno.ValidationError.WithMessage("recommended must not be empty when provided.")
	}
	for _, opt := range body.Options {
		if strings.TrimSpace(opt) == "" {
			return nil, errno.ValidationError.WithMessage("options must not contain empty strings.")
		}
	}
	if body.Recommended != nil && len(body.Options) > 0 && !slices.Contains(body.Options, *body.Recommended) {
		return nil, errno.ValidationError.WithMessage("recommended must match one of the provided options.")
	}
	opts := body.Options
	if len(opts) == 0 {
		opts = []string{"Approve", "Deny"}
	}
	choiceOpts := make([]botsvc.ChoiceOption, len(opts))
	for i, label := range opts {
		rec := body.Recommended != nil && label == *body.Recommended
		choiceOpts[i] = botsvc.ChoiceOption{
			ID:          fmt.Sprintf("opt_%d", i+1),
			Label:       label,
			Recommended: rec,
		}
	}
	return choiceOpts, nil
}

func (h *Handler) createAskInboxItem(
	ctx context.Context,
	scope *botsvc.InternalCallerScope,
	preItemID string,
	body askRequestBody,
	choiceOpts []botsvc.ChoiceOption,
) (*botsvc.InboxItemView, error) {
	title := truncateRunes(body.Question, 120)
	summary := truncateRunes(body.Question, 200)
	if body.Note != nil && strings.TrimSpace(*body.Note) != "" {
		summary = *body.Note
	}
	var sessPtr, runPtr *string
	if scope.SessionID != "" {
		s := scope.SessionID
		sessPtr = &s
	}
	if scope.RunID != "" {
		r := scope.RunID
		runPtr = &r
	}
	return h.inbox.CreateItem(ctx, botsvc.CreateInboxItemInput{
		ID:        preItemID,
		Kind:      botsvc.InboxKindChoice,
		BotID:     scope.BotID,
		SessionID: sessPtr,
		RunID:     runPtr,
		Title:     title,
		Summary:   summary,
		Payload: map[string]any{
			"question":     body.Question,
			"multi_select": false,
			"options":      choiceOpts,
			"allow_note":   true,
		},
	})
}

func (h *Handler) waitForAskResolution(
	ctx context.Context,
	scope botsvc.InternalCallerScope,
	item *botsvc.InboxItemView,
	ch <-chan *botsvc.InboxResolutionResult,
	timeoutSeconds *float64,
) askResponseBody {
	if ch == nil {
		approved := false
		note := "Ask waiter registry is not configured."
		return askResponseBody{OK: true, InboxItemID: item.ID, Status: "cancelled", Approved: &approved, Note: &note}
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
			return askResponseBody{OK: true, InboxItemID: item.ID, Status: "cancelled", Approved: &approved}
		}
		note := "Timed out waiting for user decision."
		return askResponseBody{OK: true, InboxItemID: item.ID, Status: "timeout", Approved: &approved, Note: &note}
	}
}

func (h *Handler) buildAskResolutionResponse(inboxItemID string, res *botsvc.InboxResolutionResult) askResponseBody {
	if res == nil {
		approved := false
		return askResponseBody{OK: true, InboxItemID: inboxItemID, Status: "cancelled", Approved: &approved}
	}
	approved := res.Item.State == botsvc.InboxStateResolved
	status := "cancelled"
	if approved {
		status = "resolved"
	}
	var choicePtr, notePtr *string
	if sel, ok := res.Resolution["selected_option_ids"].([]any); ok && len(sel) > 0 {
		if optID, ok2 := sel[0].(string); ok2 && optID != "" {
			label := resolveChoiceOptionLabel(res.Item.Payload, optID)
			redacted := h.redactText(label)
			choicePtr = &redacted
		}
	}
	if rawNote, ok := res.Resolution["note"].(string); ok && rawNote != "" {
		redacted := h.redactText(rawNote)
		notePtr = &redacted
	}
	return askResponseBody{
		OK:          true,
		InboxItemID: inboxItemID,
		Status:      status,
		Approved:    &approved,
		Choice:      choicePtr,
		Note:        notePtr,
	}
}

func resolveChoiceOptionLabel(payload map[string]any, optID string) string {
	rawOpts, ok := payload["options"].([]any)
	if !ok {
		return optID
	}
	for _, entry := range rawOpts {
		if m, ok := entry.(map[string]any); ok {
			if id, _ := m["id"].(string); id == optID {
				if lbl, _ := m["label"].(string); lbl != "" {
					return lbl
				}
			}
		}
	}
	return optID
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

// CreateBotOffer handles POST /internal/v1/bots/offer (INTERNAL-002, HTTP 201 Created).
func (h *Handler) CreateBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.bots == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_OFFER_PORT_UNAVAILABLE", "Bot offer service is not configured on internal bridge.", false, nil)
		return
	}
	var body struct {
		Name                  string                      `json:"name"`
		Role                  string                      `json:"role"`
		AvatarRef             *string                     `json:"avatar_ref"`
		InitialSoul           string                      `json:"initial_soul"`
		DefaultHarnessID      *string                     `json:"default_harness_id"`
		DefaultModel          *string                     `json:"default_model"`
		DefaultEffort         string                      `json:"default_effort"`
		DefaultFast           bool                        `json:"default_fast"`
		DefaultPermissionMode string                      `json:"default_permission_mode"`
		ProjectIDs            []string                    `json:"project_ids"`
		ToolsConfig           *botsvc.OfferToolsConfig `json:"tools_config"`
		ConnectorIDs          []string                    `json:"connector_ids"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	var runPtr *string
	if scope.RunID != "" {
		r := scope.RunID
		runPtr = &r
	}
	resp, err := h.bots.CreateBotOffer(ctx, botsvc.CreateBotOfferInput{
		SessionID:             scope.SessionID,
		ProposerBotID:         scope.BotID,
		RunID:                 runPtr,
		Name:                  body.Name,
		Role:                  body.Role,
		AvatarRef:             body.AvatarRef,
		InitialSoul:           body.InitialSoul,
		DefaultHarnessID:      body.DefaultHarnessID,
		DefaultModel:          body.DefaultModel,
		DefaultEffort:         body.DefaultEffort,
		DefaultFast:           body.DefaultFast,
		DefaultPermissionMode: body.DefaultPermissionMode,
		ProjectIDs:            body.ProjectIDs,
		ToolsConfig:           body.ToolsConfig,
		ConnectorIDs:          body.ConnectorIDs,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}
