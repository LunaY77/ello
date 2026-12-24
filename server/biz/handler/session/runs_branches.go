package session

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// StopSession handles POST /v1/sessions/:sid/stop, terminating any active run
// and triggering immediate ELLO_RUN_TOKEN revocation via the run cleanup hook.
func (h *Handler) StopSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.StopSessionRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.StopSession(ctx, req.GetSid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CancelSession handles POST /v1/sessions/:sid/cancel, cancelling any active
// run and revoking its bound ELLO_RUN_TOKEN immediately.
func (h *Handler) CancelSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.StopSessionRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.CancelSession(ctx, req.GetSid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ResumeSession handles POST /v1/sessions/:sid/resume (HTTP 202 Accepted).
func (h *Handler) ResumeSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ResumeSessionRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ResumeSession(ctx, req.GetSid(), scheduler.ResumeSessionRequest{
		FallbackModel:       req.FallbackModel,
		AllowInPlaceHandoff: req.GetAllowInPlaceHandoff(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.JSON(c, consts.StatusAccepted, resp)
}

// CompactSession handles POST /v1/sessions/:sid/compact.
func (h *Handler) CompactSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.CompactSessionRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.CompactSession(ctx, req.GetSid(), sessionsvc.CompactSessionRequest{
		Instructions: req.Instructions,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RewindSession handles POST /v1/sessions/:sid/rewind.
func (h *Handler) RewindSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.RewindSessionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("before_node_id") || strings.TrimSpace(req.GetBeforeNodeId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("before_node_id is required."))
		return
	}
	resp, err := h.svc.RewindSession(ctx, req.GetSid(), sessionsvc.RewindRequest{
		BeforeNodeID: req.GetBeforeNodeId(),
		RevertFiles:  req.GetRevertFiles(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RestoreSession handles POST /v1/sessions/:sid/restore.
func (h *Handler) RestoreSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.RestoreSessionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("rewind_id") || strings.TrimSpace(req.GetRewindId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("rewind_id is required."))
		return
	}
	resp, err := h.svc.RestoreSession(ctx, req.GetSid(), sessionsvc.RestoreRequest{
		RewindID: req.GetRewindId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ForkSession handles POST /v1/sessions/:sid/fork (HTTP 201 Created).
func (h *Handler) ForkSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ForkSessionRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var targetHarness *sse.HarnessID
	if req.TargetHarness != nil {
		hid := sse.HarnessID(*req.TargetHarness)
		targetHarness = &hid
	}
	resp, err := h.svc.ForkSession(ctx, req.GetSid(), sessionsvc.ForkRequest{
		Mode:            sessionsvc.ForkMode(req.GetMode()),
		UpToNodeID:      req.UpToNodeId,
		TargetBotID:     req.TargetBotId,
		TargetHarness:   targetHarness,
		HandoffStrategy: journal.HandoffStrategy(req.GetHandoffStrategy()),
		Title:           req.Title,
		ModelOverride:   req.ModelOverride,
		EffortOverride:  req.EffortOverride,
		FastOverride:    req.FastOverride,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// ListSessionBranches handles GET /v1/sessions/:sid/branches.
func (h *Handler) ListSessionBranches(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ListSessionBranchesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ListBranches(ctx, req.GetSid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PromoteSession handles POST /v1/sessions/:sid/promote.
func (h *Handler) PromoteSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.PromoteSessionRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.PromoteSession(ctx, req.GetSid(), sessionsvc.PromoteSessionRequest{
		Title:            req.Title,
		ExpectedRevision: req.ExpectedRevision,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PreviewSideChatMerge handles POST /v1/sessions/:sid/side-chats/:side_id/merge-preview.
func (h *Handler) PreviewSideChatMerge(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.PreviewSideChatMergeRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.PreviewSideChatMerge(ctx, req.GetSid(), req.GetSideId(), sessionsvc.PreviewSideChatMergeRequest{
		Mode: journal.SideChatMergeMode(req.GetMode()),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// MergeSideChat handles POST /v1/sessions/:sid/side-chats/:side_id/merge.
func (h *Handler) MergeSideChat(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.MergeSideChatRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.MergeSideChat(ctx, req.GetSid(), req.GetSideId(), sessionsvc.MergeSideChatRequest{
		Mode:       journal.SideChatMergeMode(req.GetMode()),
		Conclusion: req.Conclusion,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// HandoverSession handles POST /v1/sessions/:sid/handover.
func (h *Handler) HandoverSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.HandoverSessionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("target_bot_id") || strings.TrimSpace(req.GetTargetBotId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("target_bot_id is required."))
		return
	}
	resp, err := h.svc.HandoverSession(ctx, req.GetSid(), sessionsvc.HandoverRequest{
		TargetBotID:      req.GetTargetBotId(),
		Instruction:      req.Instruction,
		HarnessPolicy:    sessionsvc.HandoverHarnessPolicy(req.GetHarnessPolicy()),
		HandoffStrategy:  journal.HandoffStrategy(req.GetHandoffStrategy()),
		TransferWorktree: req.TransferWorktree,
		AutoStartRun:     req.AutoStartRun,
		ExpectedRevision: req.ExpectedRevision,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ResolveBotOffer handles POST /v1/sessions/:sid/bot-offers/:offer_id.
func (h *Handler) ResolveBotOffer(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ResolveBotOfferRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	hasAction := fields.Has("action") && strings.TrimSpace(req.GetAction()) != ""
	hasStatus := fields.Has("status") && strings.TrimSpace(req.GetStatus()) != ""
	if !hasAction && !hasStatus {
		pack.Error(c, errno.ValidationError.WithMessage("Either action or status is required."))
		return
	}
	override := buildBotOfferOverride(&req, fields)
	resp, err := h.svc.ResolveBotOffer(ctx, req.GetSid(), req.GetOfferId(), sessionsvc.ResolveBotOfferRequest{
		Action:              req.GetAction(),
		Status:              sessionsvc.BotOfferStatus(req.GetStatus()),
		CreatedBotID:        req.CreatedBotId,
		CreatedBotName:      req.CreatedBotName,
		CreatedBotAvatarRef: req.CreatedBotAvatarRef,
		Override:            override,
		ExpectedRevision:    req.ExpectedRevision,
		ExpectedArgsHash:    req.ExpectedArgsHash,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func buildBotOfferOverride(
	req *sessionmodel.ResolveBotOfferRequest,
	fields pack.FieldSet,
) *sessionsvc.BotOfferProposalOverride {
	if req == nil {
		return nil
	}
	ov := &sessionsvc.BotOfferProposalOverride{}
	var anySet bool

	if nested := req.OverrideProposal; nested != nil {
		nestedFields := fields.Nested("override_proposal")
		if nested.Name != nil {
			ov.Name = nested.Name
			anySet = true
		}
		if nested.Role != nil {
			ov.Role = nested.Role
			anySet = true
		}
		if nestedFields.Has("avatar_ref") {
			ov.HasAvatarRef = true
			ov.AvatarRef = nested.AvatarRef
			anySet = true
		}
		if nested.InitialSoul != nil {
			ov.InitialSoul = nested.InitialSoul
			anySet = true
		}
		if nested.DefaultHarnessId != nil {
			h := sse.HarnessID(*nested.DefaultHarnessId)
			ov.DefaultHarnessID = &h
			anySet = true
		}
		if nestedFields.Has("default_model") {
			ov.HasDefaultModel = true
			ov.DefaultModel = nested.DefaultModel
			anySet = true
		}
		if nested.DefaultEffort != nil {
			ov.DefaultEffort = nested.DefaultEffort
			anySet = true
		}
		if nested.DefaultFast != nil {
			ov.DefaultFast = nested.DefaultFast
			anySet = true
		}
		if nested.DefaultPermissionMode != nil {
			ov.DefaultPermissionMode = nested.DefaultPermissionMode
			anySet = true
		}
		if nestedFields.Has("project_ids") {
			ov.HasProjectIDs = true
			ov.ProjectIDs = nested.GetProjectIds()
			anySet = true
		}
		if nestedFields.Has("connector_ids") {
			ov.HasConnectorIDs = true
			ov.ConnectorIDs = nested.GetConnectorIds()
			anySet = true
		}
	}

	// Flat optional override fields take precedence when supplied directly on the body.
	if req.Name != nil {
		ov.Name = req.Name
		anySet = true
	}
	if req.Role != nil {
		ov.Role = req.Role
		anySet = true
	}
	if fields.Has("avatar_ref") {
		ov.HasAvatarRef = true
		ov.AvatarRef = req.AvatarRef
		anySet = true
	}
	if req.InitialSoul != nil {
		ov.InitialSoul = req.InitialSoul
		anySet = true
	}
	if req.DefaultHarnessId != nil {
		h := sse.HarnessID(*req.DefaultHarnessId)
		ov.DefaultHarnessID = &h
		anySet = true
	}
	if fields.Has("default_model") {
		ov.HasDefaultModel = true
		ov.DefaultModel = req.DefaultModel
		anySet = true
	}
	if req.DefaultEffort != nil {
		ov.DefaultEffort = req.DefaultEffort
		anySet = true
	}
	if req.DefaultFast != nil {
		ov.DefaultFast = req.DefaultFast
		anySet = true
	}
	if req.DefaultPermissionMode != nil {
		ov.DefaultPermissionMode = req.DefaultPermissionMode
		anySet = true
	}
	if fields.Has("project_ids") {
		ov.HasProjectIDs = true
		ov.ProjectIDs = req.GetProjectIds()
		anySet = true
	}
	if fields.Has("connector_ids") {
		ov.HasConnectorIDs = true
		ov.ConnectorIDs = req.GetConnectorIds()
		anySet = true
	}
	if !anySet {
		return nil
	}
	return ov
}

// GetUsage handles GET /v1/usage.
func (h *Handler) GetUsage(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.GetUsageRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	rawWindow := strings.TrimSpace(req.GetWindow())
	window := sessionsvc.UsageWindow30d
	if rawWindow != "" {
		window = sessionsvc.UsageWindow(rawWindow)
		switch window {
		case sessionsvc.UsageWindow24h, sessionsvc.UsageWindow7d, sessionsvc.UsageWindow30d, sessionsvc.UsageWindow90d:
		default:
			pack.Error(c, errno.ValidationError.WithMessage("window must be one of 24h, 7d, 30d, 90d."))
			return
		}
	}
	rawHarness := strings.TrimSpace(req.GetHarness())
	var harnessID sse.HarnessID
	if rawHarness != "" {
		if !sse.IsValidHarnessID(rawHarness) {
			pack.Error(c, errno.ValidationError.WithMessage("harness must be one of native, claude, codex, agy."))
			return
		}
		harnessID = sse.HarnessID(rawHarness)
	}
	resp, err := h.svc.GetUsage(ctx, sessionsvc.UsageQuery{
		Window:  window,
		BotID:   strings.TrimSpace(req.GetBotId()),
		Harness: harnessID,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}
