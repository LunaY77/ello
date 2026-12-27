package bot

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var errIdempotencyKeyRequired = errno.InvalidRequest.
	WithMessage("Idempotency-Key header is required when resolving high-risk inbox items.").
	WithDetails(map[string]string{"header": "Idempotency-Key"}).
	WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "missing_idempotency_key")

// ListInboxItems handles GET /v1/inbox.
func (h *Handler) ListInboxItems(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.ListInboxItemsRequest) (*inbox.Page, error) {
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
		return h.inbox.ListItems(ctx, inbox.ListOptions{
			State:     statePtr,
			Kind:      kindPtr,
			BotID:     nonEmptyPtr(req.GetBotId()),
			SessionID: nonEmptyPtr(req.GetSessionId()),
			Cursor:    req.GetCursor(),
			Limit:     intOrDefault(req.Limit, 50),
		})
	})
}

// GetInboxItem handles GET /v1/inbox/:item_id.
func (h *Handler) GetInboxItem(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.GetInboxItemRequest) (*inbox.ItemView, error) {
		return h.inbox.GetItem(ctx, req.GetItemId())
	})
}

// ResolveInboxItem handles POST /v1/inbox/:item_id/resolve.
func (h *Handler) ResolveInboxItem(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet) (any, error) {
		if _, isAgent, _ := callerAgentScope(ctx, c); isAgent {
			return nil, errno.AuthHostTokenRequired
		}
		itemID := req.GetItemId()
		expectedWorkItemID := h.lookupChoiceBoundWorkItemID(ctx, inbox.Kind(trimmed(req.GetKind())), itemID, req.GetAttachments())
		in, kind, err := buildInboxResolveInput(req, fields, expectedWorkItemID)
		if err != nil {
			return nil, err
		}
		if err := validateInboxIdempotencyHeader(c, kind); err != nil {
			return nil, err
		}
		if kind == inbox.KindChoice && h.items != nil {
			return h.items.ResolveChoiceInbox(ctx, h.inbox, itemID, in, h.waiters)
		}
		var res *inbox.ResolutionResult
		switch kind {
		case inbox.KindSoulEdit:
			var applier inbox.SoulEditTxApplier
			if h.memory != nil {
				applier = h.memory
			}
			res, err = h.inbox.ResolveSoulEdit(ctx, itemID, in, applier)
		case inbox.KindBotOffer:
			res, err = h.resolveBotOfferInbox(ctx, itemID, in)
		case inbox.KindPeerAsk:
			if h.peerAsks == nil {
				return nil, errno.ServiceUnavailable.WithMessage("Peer approval resolution service is not configured.")
			}
			res, err = h.peerAsks.ResolvePeerAskInbox(ctx, itemID, in)
		default:
			res, err = h.inbox.Resolve(ctx, itemID, in)
		}
		if err != nil {
			return nil, err
		}
		resumedVia := "none"
		if h.waiters != nil && h.waiters.Notify(itemID, res) {
			resumedVia = "inline"
		}
		return inbox.ResolveView{ResolutionResult: *res, ResumedVia: resumedVia}, nil
	})
}

func (h *Handler) resolveBotOfferInbox(
	ctx context.Context,
	itemID string,
	in inbox.ResolveInput,
) (*inbox.ResolutionResult, error) {
	if h.botOffers == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Bot offer resolution service is not configured.")
	}
	act, cleanNote, err := inbox.ParseBotOfferResolutionIntent(in.Decision, in.Note)
	if err != nil {
		return nil, err
	}
	if _, err := h.botOffers.ResolveBotOfferByID(ctx, itemID, sessionsvc.ResolveBotOfferRequest{
		Action:           act,
		ExpectedRevision: in.ExpectedRevision,
		ExpectedArgsHash: in.ExpectedArgsHash,
		DecidedVia:       in.DecidedVia,
		Note:             cleanNote,
	}); err != nil {
		return nil, err
	}
	updated, err := h.inbox.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	outcome := inbox.OutcomeDenied
	if updated.Outcome != nil {
		outcome = *updated.Outcome
	}
	return &inbox.ResolutionResult{
		Item:       *updated,
		Outcome:    outcome,
		Resolution: updated.Resolution,
	}, nil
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

func (h *Handler) lookupChoiceBoundWorkItemID(ctx context.Context, kind inbox.Kind, inboxItemID string, attachments []string) string {
	if kind != inbox.KindChoice || len(attachments) == 0 || h.inbox == nil {
		return ""
	}
	item, err := h.inbox.GetItem(ctx, inboxItemID)
	if err != nil || item == nil {
		return ""
	}
	return inbox.ExtractChoiceWorkItemID(item.Payload)
}

func buildInboxResolveInput(req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet, expectedWorkItemID string) (inbox.ResolveInput, inbox.Kind, error) {
	kind := inbox.Kind(trimmed(req.GetKind()))
	decision, err := buildKindSpecificDecision(kind, req, fields, expectedWorkItemID)
	if err != nil {
		return inbox.ResolveInput{}, "", err
	}
	if req.ExpectedArgsHash != nil && trimmed(*req.ExpectedArgsHash) == "" {
		return inbox.ResolveInput{}, "", errno.ValidationError.WithMessage("expected_args_hash must not be empty.")
	}
	decidedVia := "app"
	if req.DecidedVia != nil {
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

func buildKindSpecificDecision(kind inbox.Kind, req *botmodel.ResolveInboxItemRequest, fields pack.FieldSet, expectedWorkItemID string) (any, error) {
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
		attachments, aErr := inbox.ValidateAttachmentRefs(req.GetAttachments(), expectedWorkItemID)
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
	case inbox.KindPeerAsk:
		if err := rejectDisallowedFields(fields, "decision", "remember_scope"); err != nil {
			return nil, err
		}
		return inbox.PeerAskResolutionDecision{
			Kind:          string(kind),
			Decision:      req.GetDecision(),
			RememberScope: req.RememberScope,
		}, nil
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported or missing inbox kind %q.", kind))
	}
}
