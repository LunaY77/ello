package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var errIdempotencyKeyRequired = errno.New(
	40090,
	"IDEMPOTENCY_KEY_REQUIRED",
	http.StatusBadRequest,
	false,
	"Idempotency-Key header is required when resolving high-risk inbox items.",
)

var validInboxDecidedVia = map[string]struct{}{
	"app": {}, "desktop": {}, "cli": {}, "agent_cli": {}, "connector": {}, "api": {}, "system": {},
}

type inboxResolveResponse struct {
	Item       botsvc.InboxItemView          `json:"item"`
	Outcome    botsvc.InboxResolutionOutcome `json:"outcome"`
	Resolution map[string]any                `json:"resolution"`
	ResumedVia string                        `json:"resumed_via"`
}

type inboxResolveBase struct {
	Kind             string  `json:"kind"`
	ExpectedArgsHash *string `json:"expected_args_hash"`
	ExpectedRevision *int64  `json:"expected_revision"`
	DecidedVia       *string `json:"decided_via"`
	Note             *string `json:"note"`
}

// ListInboxItems handles GET /v1/inbox (HTTP-087).
func (h *Handler) ListInboxItems(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.inbox != nil, "Inbox service") {
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	var statePtr *botsvc.InboxState
	if s := optionalQueryString(c, "state"); s != nil {
		st := botsvc.InboxState(*s)
		statePtr = &st
	}
	var kindPtr *botsvc.InboxKind
	if k := optionalQueryString(c, "kind"); k != nil {
		kd := botsvc.InboxKind(*k)
		kindPtr = &kd
	}
	resp, err := h.inbox.ListItems(ctx, botsvc.ListInboxOptions{
		State:     statePtr,
		Kind:      kindPtr,
		BotID:     optionalQueryString(c, "bot_id"),
		SessionID: optionalQueryString(c, "session_id"),
		Cursor:    string(c.QueryArgs().Peek("cursor")),
		Limit:     limit,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetInboxItem handles GET /v1/inbox/:item_id (HTTP-088).
func (h *Handler) GetInboxItem(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.inbox != nil, "Inbox service") {
		return
	}
	resp, err := h.inbox.GetItem(ctx, c.Param("item_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ResolveInboxItem handles POST /v1/inbox/:item_id/resolve (HTTP-089).
func (h *Handler) ResolveInboxItem(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.inbox != nil, "Inbox service") {
		return
	}
	in, kind, err := decodeInboxResolveInput(c.Request.Body())
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if err := validateInboxIdempotencyHeader(c, kind); err != nil {
		mw.WriteError(c, err)
		return
	}
	itemID := c.Param("item_id")
	res, err := h.inbox.Resolve(ctx, itemID, in)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resumedVia := "none"
	if h.waiters != nil && h.waiters.Notify(itemID, res) {
		resumedVia = "inline"
	}
	writeJSON(c, consts.StatusOK, inboxResolveResponse{
		Item:       res.Item,
		Outcome:    res.Outcome,
		Resolution: res.Resolution,
		ResumedVia: resumedVia,
	})
}

func validateInboxIdempotencyHeader(c *app.RequestContext, kind botsvc.InboxKind) error {
	rawHdr := c.Request.Header.Peek("Idempotency-Key")
	hasHdr := len(rawHdr) > 0 || c.Request.Header.Get("Idempotency-Key") != ""
	trimmed := strings.TrimSpace(string(rawHdr))
	if hasHdr && trimmed == "" {
		return errno.InvalidRequest.WithMessage("Idempotency-Key header must not be empty.")
	}
	if botsvc.IsHighRiskInboxKind(kind) && trimmed == "" {
		return errIdempotencyKeyRequired.WithMessage(
			fmt.Sprintf("Idempotency-Key header is required when resolving high-risk inbox item of kind %q.", kind),
		)
	}
	return nil
}

func decodeInboxResolveInput(body []byte) (botsvc.ResolveInboxInput, botsvc.InboxKind, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawMap); err != nil || rawMap == nil {
		return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage("Invalid JSON request body.")
	}
	var kindRaw string
	if rawKind, ok := rawMap["kind"]; ok {
		_ = json.Unmarshal(rawKind, &kindRaw)
	}
	kind := botsvc.InboxKind(strings.TrimSpace(kindRaw))
	base, decision, err := decodeKindSpecificResolution(kind, body)
	if err != nil {
		return botsvc.ResolveInboxInput{}, "", err
	}
	if base.ExpectedRevision != nil && *base.ExpectedRevision < 1 {
		return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if base.ExpectedArgsHash != nil && strings.TrimSpace(*base.ExpectedArgsHash) == "" {
		return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage("expected_args_hash must not be empty.")
	}
	decidedVia := "app"
	if base.DecidedVia != nil {
		if _, ok := validInboxDecidedVia[*base.DecidedVia]; !ok {
			return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid decided_via %q.", *base.DecidedVia))
		}
		decidedVia = *base.DecidedVia
	}
	return botsvc.ResolveInboxInput{
		Decision:            decision,
		ExpectedArgsHash:    base.ExpectedArgsHash,
		ExpectedRevision:    base.ExpectedRevision,
		DecidedVia:          decidedVia,
		Note:                base.Note,
		RequireHighRiskHash: true,
	}, kind, nil
}

func decodeKindSpecificResolution(kind botsvc.InboxKind, body []byte) (inboxResolveBase, map[string]any, error) {
	switch kind {
	case botsvc.InboxKindCmd:
		var req struct {
			inboxResolveBase
			Decision      string  `json:"decision"`
			RememberScope *string `json:"remember_scope"`
		}
		if _, err := decodeStrictJSON(body, &req); err != nil {
			return inboxResolveBase{}, nil, err
		}
		dec := map[string]any{"kind": "cmd", "decision": req.Decision}
		if req.RememberScope != nil {
			dec["remember_scope"] = *req.RememberScope
		}
		return req.inboxResolveBase, dec, nil
	case botsvc.InboxKindChoice:
		var req struct {
			inboxResolveBase
			Decision          *string  `json:"decision"`
			SelectedOptionIDs []string `json:"selected_option_ids"`
		}
		if _, err := decodeStrictJSON(body, &req); err != nil {
			return inboxResolveBase{}, nil, err
		}
		dec := map[string]any{"kind": "choice", "selected_option_ids": req.SelectedOptionIDs}
		if req.Decision != nil {
			dec["decision"] = *req.Decision
		}
		return req.inboxResolveBase, dec, nil
	case botsvc.InboxKindFail:
		var req struct {
			inboxResolveBase
			Action string `json:"action"`
		}
		if _, err := decodeStrictJSON(body, &req); err != nil {
			return inboxResolveBase{}, nil, err
		}
		return req.inboxResolveBase, map[string]any{"kind": "fail", "action": req.Action}, nil
	case botsvc.InboxKindMemoryCandidate:
		var req struct {
			inboxResolveBase
			Action     string  `json:"action"`
			EditedBody *string `json:"edited_body"`
		}
		if _, err := decodeStrictJSON(body, &req); err != nil {
			return inboxResolveBase{}, nil, err
		}
		dec := map[string]any{"kind": "memory_candidate", "action": req.Action}
		if req.EditedBody != nil {
			dec["edited_body"] = *req.EditedBody
		}
		return req.inboxResolveBase, dec, nil
	case botsvc.InboxKindBrowserHandoff:
		var req struct {
			inboxResolveBase
			Action string `json:"action"`
		}
		if _, err := decodeStrictJSON(body, &req); err != nil {
			return inboxResolveBase{}, nil, err
		}
		return req.inboxResolveBase, map[string]any{"kind": "browser_handoff", "action": req.Action}, nil
	case botsvc.InboxKindBrowserWrite, botsvc.InboxKindComputerForeground:
		var req struct {
			inboxResolveBase
			Decision string `json:"decision"`
		}
		if _, err := decodeStrictJSON(body, &req); err != nil {
			return inboxResolveBase{}, nil, err
		}
		return req.inboxResolveBase, map[string]any{"kind": string(kind), "decision": req.Decision}, nil
	default:
		return inboxResolveBase{}, nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported or missing inbox kind %q.", kind))
	}
}
