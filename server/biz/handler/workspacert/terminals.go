package workspacert

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	wsrtmodel "github.com/LunaY77/ello/server/biz/model/public/workspacert"
	"github.com/LunaY77/ello/server/biz/pack"
	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const maxAckDetailLength = 500

// ListTerminals handles GET /v1/worktrees/:wid/terminals.
func (h *Handler) ListTerminals(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.ListTerminalsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.terminals.ListTerminals(ctx, req.GetWid(), req.GetIncludeExited())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateTerminal handles POST /v1/worktrees/:wid/terminals (HTTP 201 Created).
func (h *Handler) CreateTerminal(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.CreateTerminalRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	wid := req.GetWid()
	snap, err := h.terminals.CreateTerminal(ctx, wsterm.CreateInput{
		WorktreeID: wid,
		Cwd:        req.GetCwd(),
		Cols:       int(req.GetCols()),
		Rows:       int(req.GetRows()),
		Shell:      req.GetShell(),
		Title:      req.GetTitle(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h.ports != nil {
		h.ports.Invalidate(wid)
	}
	pack.Created(c, snap)
}

// DeleteTerminal handles DELETE /v1/terminals/:tid.
func (h *Handler) DeleteTerminal(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.DeleteTerminalRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.terminals.DeleteTerminal(ctx, req.GetTid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	if h.ports != nil && resp != nil && resp.Terminal != nil {
		h.ports.Invalidate(resp.Terminal.WorktreeID)
	}
	pack.OK(c, resp)
}

// ResizeTerminal handles POST /v1/terminals/:tid/resize.
func (h *Handler) ResizeTerminal(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.ResizeTerminalRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("cols") || !fields.Has("rows") {
		pack.Error(c, errno.ValidationError.WithMessage("cols and rows are required."))
		return
	}
	snap, err := h.terminals.ResizeTerminal(ctx, req.GetTid(), int(req.GetCols()), int(req.GetRows()))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, snap)
}

// SignalTerminal handles POST /v1/terminals/:tid/signal.
func (h *Handler) SignalTerminal(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.SignalTerminalRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("signal") || strings.TrimSpace(req.GetSignal()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("signal is required."))
		return
	}
	resp, err := h.terminals.SignalTerminal(ctx, req.GetTid(), req.GetSignal())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListWorktreePorts handles GET /v1/worktrees/:wid/ports.
func (h *Handler) ListWorktreePorts(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.ListWorktreePortsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.ports.ListWorktreePorts(ctx, req.GetWid(), req.GetRefresh())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// AckWorkbenchCommand handles POST /v1/workbench/ack.
func (h *Handler) AckWorkbenchCommand(_ context.Context, c *app.RequestContext) {
	var req wsrtmodel.WorkbenchAckRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("command_id") || !fields.Has("status") {
		pack.Error(c, errno.ValidationError.WithMessage("command_id and status are required."))
		return
	}
	if req.Detail != nil && len(*req.Detail) > maxAckDetailLength {
		pack.Error(c, errno.ValidationError.WithMessage("detail must not exceed 500 characters."))
		return
	}
	if _, err := h.workbench.RecordAck(req.GetCommandId(), req.GetStatus(), req.Detail); err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, &wsrtmodel.WorkbenchAckResponse{Ok: true})
}
