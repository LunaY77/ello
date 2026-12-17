package bot

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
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

// ListInboxItems handles GET /v1/inbox.
func (h *Handler) ListInboxItems(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListInboxItemsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var statePtr *botsvc.InboxState
	if s := nonEmptyPtr(req.GetState()); s != nil {
		st := botsvc.InboxState(*s)
		statePtr = &st
	}
	var kindPtr *botsvc.InboxKind
	if k := nonEmptyPtr(req.GetKind()); k != nil {
		kd := botsvc.InboxKind(*k)
		kindPtr = &kd
	}
	resp, err := h.inbox.ListItems(ctx, botsvc.ListInboxOptions{
		State:     statePtr,
		Kind:      kindPtr,
		BotID:     nonEmptyPtr(req.GetBotId()),
		SessionID: nonEmptyPtr(req.GetSessionId()),
		Cursor:    req.GetCursor(),
		Limit:     limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetInboxItem handles GET /v1/inbox/:item_id.
func (h *Handler) GetInboxItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetInboxItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.inbox.GetItem(ctx, req.GetItemId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ResolveInboxItem handles POST /v1/inbox/:item_id/resolve.
func (h *Handler) ResolveInboxItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ResolveInboxItemRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	in, kind, err := buildInboxResolveInput(&req, fields)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := validateInboxIdempotencyHeader(c, kind); err != nil {
		pack.Error(c, err)
		return
	}
	itemID := req.GetItemId()
	res, err := h.inbox.Resolve(ctx, itemID, in)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resumedVia := "none"
	if h.waiters != nil && h.waiters.Notify(itemID, res) {
		resumedVia = "inline"
	}
	pack.OK(c, inbox.ResolveView{
		ResolutionResult: *res,
		ResumedVia:       resumedVia,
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

func buildInboxResolveInput(req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet) (botsvc.ResolveInboxInput, botsvc.InboxKind, error) {
	kind := botsvc.InboxKind(strings.TrimSpace(req.GetKind()))
	decision, err := buildKindSpecificDecision(kind, req, fields)
	if err != nil {
		return botsvc.ResolveInboxInput{}, "", err
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if req.ExpectedArgsHash != nil && strings.TrimSpace(*req.ExpectedArgsHash) == "" {
		return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage("expected_args_hash must not be empty.")
	}
	decidedVia := "app"
	if req.DecidedVia != nil {
		if _, ok := validInboxDecidedVia[*req.DecidedVia]; !ok {
			return botsvc.ResolveInboxInput{}, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid decided_via %q.", *req.DecidedVia))
		}
		decidedVia = *req.DecidedVia
	}
	return botsvc.ResolveInboxInput{
		Decision:            decision,
		ExpectedArgsHash:    req.ExpectedArgsHash,
		ExpectedRevision:    req.ExpectedRevision,
		DecidedVia:          decidedVia,
		Note:                req.Note,
		RequireHighRiskHash: true,
	}, kind, nil
}

var inboxBaseFields = map[string]struct{}{
	"kind": {}, "expected_args_hash": {}, "expected_revision": {}, "decided_via": {}, "note": {},
}

func rejectDisallowedFields(fields pack.FieldSet, allowed ...string) error {
	okSet := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		okSet[k] = struct{}{}
	}
	for k := range fields {
		if _, isBase := inboxBaseFields[k]; isBase {
			continue
		}
		if _, isAllowed := okSet[k]; !isAllowed {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q", k))
		}
	}
	return nil
}

func buildKindSpecificDecision(kind botsvc.InboxKind, req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet) (any, error) {
	switch kind {
	case botsvc.InboxKindCmd:
		if err := rejectDisallowedFields(fields, "decision", "remember_scope"); err != nil {
			return nil, err
		}
		return botsvc.CmdResolutionDecision{
			Kind:          string(kind),
			Decision:      req.GetDecision(),
			RememberScope: req.RememberScope,
		}, nil
	case botsvc.InboxKindChoice:
		if err := rejectDisallowedFields(fields, "decision", "selected_option_ids"); err != nil {
			return nil, err
		}
		return botsvc.ChoiceResolutionDecision{
			Kind:              string(kind),
			Decision:          req.Decision,
			SelectedOptionIDs: req.GetSelectedOptionIds(),
		}, nil
	case botsvc.InboxKindFail:
		if err := rejectDisallowedFields(fields, "action"); err != nil {
			return nil, err
		}
		return botsvc.FailResolutionDecision{Kind: string(kind), Action: req.GetAction()}, nil
	case botsvc.InboxKindMemoryCandidate:
		if err := rejectDisallowedFields(fields, "action", "edited_body"); err != nil {
			return nil, err
		}
		return botsvc.MemoryCandidateResolutionDecision{
			Kind:       string(kind),
			Action:     req.GetAction(),
			EditedBody: req.EditedBody,
		}, nil
	case botsvc.InboxKindBrowserHandoff:
		if err := rejectDisallowedFields(fields, "action"); err != nil {
			return nil, err
		}
		return botsvc.BrowserHandoffResolutionDecision{Kind: string(kind), Action: req.GetAction()}, nil
	case botsvc.InboxKindBrowserWrite, botsvc.InboxKindComputerForeground:
		if err := rejectDisallowedFields(fields, "decision"); err != nil {
			return nil, err
		}
		return botsvc.AllowDenyResolutionDecision{Kind: string(kind), Decision: req.GetDecision()}, nil
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported or missing inbox kind %q.", kind))
	}
}
