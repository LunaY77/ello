package bot

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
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
	var statePtr *inbox.State
	if s := nonEmptyPtr(req.GetState()); s != nil {
		st := inbox.State(*s)
		statePtr = &st
	}
	var kindPtr *inbox.Kind
	if k := nonEmptyPtr(req.GetKind()); k != nil {
		kd := inbox.Kind(*k)
		kindPtr = &kd
	}
	resp, err := h.inbox.ListItems(ctx, inbox.ListOptions{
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
	if kind == inbox.KindChoice && h.items != nil {
		view, rErr := h.items.ResolveChoiceInbox(ctx, h.inbox, itemID, in, h.waiters)
		if rErr != nil {
			pack.Error(c, rErr)
			return
		}
		pack.OK(c, view)
		return
	}
	if kind == inbox.KindSoulEdit {
		var applier inbox.SoulEditTxApplier
		if h.memory != nil {
			applier = h.memory
		}
		res, rErr := h.inbox.ResolveSoulEdit(ctx, itemID, in, applier)
		if rErr != nil {
			pack.Error(c, rErr)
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
		return
	}
	if kind == inbox.KindBotOffer {
		if h.botOffers == nil {
			pack.Error(c, errno.ServiceUnavailable.WithMessage("Bot offer resolution service is not configured."))
			return
		}
		act, cleanNote, pErr := inbox.ParseBotOfferResolutionIntent(in.Decision, in.Note)
		if pErr != nil {
			pack.Error(c, pErr)
			return
		}
		if _, rErr := h.botOffers.ResolveBotOfferByID(ctx, itemID, sessionsvc.ResolveBotOfferRequest{
			Action:           act,
			ExpectedRevision: in.ExpectedRevision,
			ExpectedArgsHash: in.ExpectedArgsHash,
			DecidedVia:       in.DecidedVia,
			Note:             cleanNote,
		}); rErr != nil {
			pack.Error(c, rErr)
			return
		}
		updated, gErr := h.inbox.GetItem(ctx, itemID)
		if gErr != nil {
			pack.Error(c, gErr)
			return
		}
		outcome := inbox.OutcomeDenied
		if updated.Outcome != nil {
			outcome = *updated.Outcome
		}
		res := &inbox.ResolutionResult{
			Item:       *updated,
			Outcome:    outcome,
			Resolution: updated.Resolution,
		}
		resumedVia := "none"
		if h.waiters != nil && h.waiters.Notify(itemID, res) {
			resumedVia = "inline"
		}
		pack.OK(c, inbox.ResolveView{
			ResolutionResult: *res,
			ResumedVia:       resumedVia,
		})
		return
	}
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

func validateInboxIdempotencyHeader(c *app.RequestContext, kind inbox.Kind) error {
	rawHdr := c.Request.Header.Peek("Idempotency-Key")
	hasHdr := len(rawHdr) > 0 || c.Request.Header.Get("Idempotency-Key") != ""
	trimmed := strings.TrimSpace(string(rawHdr))
	if hasHdr && trimmed == "" {
		return errno.InvalidRequest.WithMessage("Idempotency-Key header must not be empty.")
	}
	if inbox.IsHighRiskKind(kind) && trimmed == "" {
		return errIdempotencyKeyRequired.WithMessage(
			fmt.Sprintf("Idempotency-Key header is required when resolving high-risk inbox item of kind %q.", kind),
		)
	}
	return nil
}

func buildInboxResolveInput(req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet) (inbox.ResolveInput, inbox.Kind, error) {
	kind := inbox.Kind(strings.TrimSpace(req.GetKind()))
	decision, err := buildKindSpecificDecision(kind, req, fields)
	if err != nil {
		return inbox.ResolveInput{}, "", err
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		return inbox.ResolveInput{}, "", errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if req.ExpectedArgsHash != nil && strings.TrimSpace(*req.ExpectedArgsHash) == "" {
		return inbox.ResolveInput{}, "", errno.ValidationError.WithMessage("expected_args_hash must not be empty.")
	}
	decidedVia := "app"
	if req.DecidedVia != nil {
		if _, ok := validInboxDecidedVia[*req.DecidedVia]; !ok {
			return inbox.ResolveInput{}, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid decided_via %q.", *req.DecidedVia))
		}
		decidedVia = *req.DecidedVia
	}
	return inbox.ResolveInput{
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

func buildKindSpecificDecision(kind inbox.Kind, req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet) (any, error) {
	switch kind {
	case inbox.KindCmd:
		if err := rejectDisallowedFields(fields, "decision", "remember_scope"); err != nil {
			return nil, err
		}
		return inbox.CmdResolutionDecision{
			Kind:          string(kind),
			Decision:      req.GetDecision(),
			RememberScope: req.RememberScope,
		}, nil
	case inbox.KindChoice:
		if err := rejectDisallowedFields(fields, "decision", "selected_option_ids", "attachments"); err != nil {
			return nil, err
		}
		if fields.Has("attachments") && fields.IsNull("attachments") {
			return nil, errno.ValidationError.WithMessage(`field "attachments" must not be null.`)
		}
		attachments, aErr := inbox.ValidateAttachmentRefs(req.GetAttachments(), "")
		if aErr != nil {
			return nil, aErr
		}
		return inbox.ChoiceResolutionDecision{
			Kind:              string(kind),
			Decision:          req.Decision,
			SelectedOptionIDs: req.GetSelectedOptionIds(),
			Attachments:       attachments,
		}, nil
	case inbox.KindFail:
		if err := rejectDisallowedFields(fields, "action"); err != nil {
			return nil, err
		}
		return inbox.FailResolutionDecision{Kind: string(kind), Action: req.GetAction()}, nil
	case inbox.KindMemoryCandidate:
		if err := rejectDisallowedFields(fields, "action", "edited_body"); err != nil {
			return nil, err
		}
		return inbox.MemoryCandidateResolutionDecision{
			Kind:       string(kind),
			Action:     req.GetAction(),
			EditedBody: req.EditedBody,
		}, nil
	case inbox.KindBrowserHandoff:
		if err := rejectDisallowedFields(fields, "action"); err != nil {
			return nil, err
		}
		return inbox.BrowserHandoffResolutionDecision{Kind: string(kind), Action: req.GetAction()}, nil
	case inbox.KindBrowserWrite, inbox.KindComputerForeground:
		if err := rejectDisallowedFields(fields, "decision", "remember_scope"); err != nil {
			return nil, err
		}
		if fields.Has("remember_scope") {
			if fields.IsNull("remember_scope") || req.RememberScope == nil {
				return nil, errno.ValidationError.WithMessage(`field "remember_scope" must not be null.`)
			}
			// High-risk browser/foreground approvals never allow persistent auto-approval
			// scopes ("session"/"project"/"always"); accept only omitted, "", or "once".
			if *req.RememberScope != "" && *req.RememberScope != "once" {
				return nil, errno.ValidationError.WithMessage(
					fmt.Sprintf("High-risk %s approval does not allow persistent remember_scope %q; only \"once\" or omitted is permitted.", kind, *req.RememberScope),
				)
			}
		}
		return inbox.AllowDenyResolutionDecision{Kind: string(kind), Decision: req.GetDecision()}, nil
	case inbox.KindSoulEdit:
		if err := rejectDisallowedFields(fields, "decision", "action", "force"); err != nil {
			return nil, err
		}
		if fields.Has("force") && fields.IsNull("force") {
			return nil, errno.ValidationError.WithMessage(`field "force" must not be null.`)
		}
		return inbox.SoulEditResolutionDecision{
			Kind:     string(kind),
			Decision: req.GetDecision(),
			Action:   req.GetAction(),
			Force:    req.GetForce(),
			Note:     req.Note,
		}, nil
	case inbox.KindBotOffer:
		if err := rejectDisallowedFields(fields, "decision", "action"); err != nil {
			return nil, err
		}
		return inbox.BotOfferResolutionDecision{
			Kind:     string(kind),
			Decision: req.GetDecision(),
			Action:   req.GetAction(),
			Note:     req.Note,
		}, nil
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported or missing inbox kind %q.", kind))
	}
}
