package workspacert

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListTerminals handles GET /v1/worktrees/:wid/terminals (HTTP-189).
func (h *Handler) ListTerminals(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.terminals != nil, "TerminalService") {
		return
	}
	includeExited, err := parseBoolQuery(c, "include_exited", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.terminals.ListTerminals(ctx, c.Param("wid"), includeExited)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateTerminal handles POST /v1/worktrees/:wid/terminals (HTTP-190).
func (h *Handler) CreateTerminal(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.terminals != nil, "TerminalService") {
		return
	}
	var body struct {
		Cwd   string `json:"cwd"`
		Cols  int    `json:"cols"`
		Rows  int    `json:"rows"`
		Shell string `json:"shell"`
		Title string `json:"title"`
	}
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	wid := c.Param("wid")
	snap, err := h.terminals.CreateTerminal(ctx, wsrt.CreateTerminalInput{
		WorktreeID: wid,
		Cwd:        body.Cwd,
		Cols:       body.Cols,
		Rows:       body.Rows,
		Shell:      body.Shell,
		Title:      body.Title,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if h.ports != nil {
		h.ports.Invalidate(wid)
	}
	writeJSON(c, consts.StatusCreated, snap)
}

// DeleteTerminal handles DELETE /v1/terminals/:tid (HTTP-155).
func (h *Handler) DeleteTerminal(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.terminals != nil, "TerminalService") {
		return
	}
	resp, err := h.terminals.DeleteTerminal(ctx, c.Param("tid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if h.ports != nil && resp != nil && resp.Terminal != nil {
		h.ports.Invalidate(resp.Terminal.WorktreeID)
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ResizeTerminal handles POST /v1/terminals/:tid/resize (HTTP-156).
func (h *Handler) ResizeTerminal(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.terminals != nil, "TerminalService") {
		return
	}
	var body struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "cols") || !hasRawField(raw, "rows") {
		mw.WriteError(c, errno.ValidationError.WithMessage("cols and rows are required."))
		return
	}
	snap, err := h.terminals.ResizeTerminal(ctx, c.Param("tid"), body.Cols, body.Rows)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, snap)
}

// SignalTerminal handles POST /v1/terminals/:tid/signal (HTTP-157).
func (h *Handler) SignalTerminal(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.terminals != nil, "TerminalService") {
		return
	}
	var body struct {
		Signal string `json:"signal"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "signal") || strings.TrimSpace(body.Signal) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("signal is required."))
		return
	}
	resp, err := h.terminals.SignalTerminal(ctx, c.Param("tid"), body.Signal)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ListWorktreePorts handles GET /v1/worktrees/:wid/ports (HTTP-186).
func (h *Handler) ListWorktreePorts(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.ports != nil, "PortScanner") {
		return
	}
	refresh, err := parseBoolQuery(c, "refresh", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.ports.ListWorktreePorts(ctx, c.Param("wid"), refresh)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// AckWorkbenchCommand handles POST /v1/workbench/ack (HTTP-159).
func (h *Handler) AckWorkbenchCommand(_ context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.workbench != nil, "WorkbenchService") {
		return
	}
	var body struct {
		CommandID string  `json:"command_id"`
		Status    string  `json:"status"`
		Detail    *string `json:"detail"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "command_id") || !hasRawField(raw, "status") {
		mw.WriteError(c, errno.ValidationError.WithMessage("command_id and status are required."))
		return
	}
	if body.Detail != nil && len(*body.Detail) > 500 {
		mw.WriteError(c, errno.ValidationError.WithMessage("detail must not exceed 500 characters."))
		return
	}
	if _, err := h.workbench.RecordAck(body.CommandID, body.Status, body.Detail); err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, map[string]any{"ok": true})
}
