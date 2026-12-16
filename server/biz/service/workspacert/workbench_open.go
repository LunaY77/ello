package workspacert

import (
	"context"
	"path/filepath"
	"strings"
)

// BrowserOpen validates a browser URL (http(s) or bound-worktree local .html)
// and emits a workbench.command open_tab event.
func (s *WorkbenchService) BrowserOpen(
	ctx context.Context,
	caller WorkbenchCallerScope,
	req SpaceBrowserOpenRequest,
) (*SpaceBrowserOpenResponse, error) {
	wtID, wtRoot, botName, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	scratchDir := s.ScratchDirFor(caller.SessionID)
	safeURL, err := s.validateBrowserURL(req.URL, wtID, wtRoot, scratchDir)
	if err != nil {
		return nil, err
	}
	pane := paneForSplit(req.Split)
	var leaseIDPtr *string
	if strings.TrimSpace(req.LeaseID) != "" {
		ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
		if err := s.assertLeaseOwned(req.LeaseID, ownerScope); err != nil {
			return nil, err
		}
		s.metaMu.Lock()
		s.browserTabs[req.LeaseID]++
		s.metaMu.Unlock()
		lid := req.LeaseID
		leaseIDPtr = &lid
	}

	reuseOrigin := req.ReuseOrigin
	payload := workbenchCommandPayload{
		Action:      "open_tab",
		BotID:       caller.BotID,
		BotName:     botName,
		TabKind:     "browser",
		Pane:        pane,
		Focus:       req.Focus,
		URL:         safeURL,
		ReuseOrigin: &reuseOrigin,
		Title:       req.Title,
		Summary:     req.Summary,
	}
	if leaseIDPtr != nil {
		payload.LeaseID = *leaseIDPtr
	}
	cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, payload)
	return &SpaceBrowserOpenResponse{
		OK:          true,
		CommandID:   cmdID,
		URL:         safeURL,
		Pane:        pane,
		TabKind:     "browser",
		ReuseOrigin: req.ReuseOrigin,
		LeaseID:     leaseIDPtr,
		AckStatus:   ackStatus,
	}, nil
}

// FileOpen validates a confined workspace/scratch file path and emits a
// workbench.command open_tab event (unlined HTML opens as tab_kind="browser").
func (s *WorkbenchService) FileOpen(
	ctx context.Context,
	caller WorkbenchCallerScope,
	req SpaceFileOpenRequest,
) (*SpaceFileOpenResponse, error) {
	wtID, wtRoot, botName, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	scratchDir := s.ScratchDirFor(caller.SessionID)
	resolved, err := resolveConfinedWorkbenchFile(req.Path, []string{wtRoot, scratchDir}, false)
	if err != nil {
		return nil, err
	}
	pane := paneForSplit(req.Split)
	ext := strings.ToLower(filepath.Ext(resolved))
	isHTML := ext == ".html" || ext == ".htm"

	if isHTML && req.Line == nil && (req.Mode == "" || req.Mode == "preview") {
		if err := s.assertBrowserLocalHTMLAllowed(resolved, scratchDir, wtID); err != nil {
			return nil, err
		}
		fileURI := localPathToFileURI(resolved)
		title := req.Title
		if title == "" {
			title = filepath.Base(resolved)
		}
		cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, workbenchCommandPayload{
			Action:  "open_tab",
			BotID:   caller.BotID,
			BotName: botName,
			TabKind: "browser",
			Pane:    pane,
			Focus:   req.Focus,
			URL:     fileURI,
			Title:   title,
		})
		return &SpaceFileOpenResponse{
			OK:        true,
			CommandID: cmdID,
			TabKind:   "browser",
			Pane:      pane,
			URL:       &fileURI,
			AckStatus: ackStatus,
		}, nil
	}

	displayPath := relativeOrAbsolutePath(resolved, wtRoot)
	mode := resolveEffectiveFileMode(ext, req.Line, req.Mode)
	title := req.Title
	if title == "" {
		title = filepath.Base(resolved)
	}
	payload := workbenchCommandPayload{
		Action:   "open_tab",
		BotID:    caller.BotID,
		BotName:  botName,
		TabKind:  "file",
		Pane:     pane,
		Focus:    req.Focus,
		FilePath: displayPath,
		ViewMode: mode,
		Line:     req.Line,
		Title:    title,
	}
	cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, payload)
	return &SpaceFileOpenResponse{
		OK:        true,
		CommandID: cmdID,
		TabKind:   "file",
		Pane:      pane,
		FilePath:  &displayPath,
		Line:      req.Line,
		ViewMode:  &mode,
		AckStatus: ackStatus,
	}, nil
}

// Stage atomically launches a terminal service, waits for readiness probes, and
// opens the preview URL in the workbench browser; any failure rolls back the
// newly created lease.
func (s *WorkbenchService) Stage(
	ctx context.Context,
	caller WorkbenchCallerScope,
	req SpaceStageRequest,
) (*SpaceStageResponse, error) {
	targetURL, err := resolveStageTargetURL(req)
	if err != nil {
		return nil, err
	}
	wtID, wtRoot, _, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	scratchDir := s.ScratchDirFor(caller.SessionID)
	validatedURL, err := s.validateBrowserURL(targetURL, wtID, wtRoot, scratchDir)
	if err != nil {
		return nil, err
	}

	termRes, err := s.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         req.Cmd,
		Name:        req.Name,
		Reuse:       req.Reuse,
		WaitPort:    req.WaitPort,
		WaitHTTP:    req.WaitHTTP,
		WaitPattern: req.WaitPattern,
		Timeout:     req.Timeout,
		Lease:       req.Lease,
		ItemID:      req.ItemID,
		Focus:       false,
		Split:       req.Split,
		Cwd:         req.Cwd,
		BotID:       req.BotID,
		SessionID:   req.SessionID,
		WorktreeID:  req.WorktreeID,
	})
	if err != nil {
		return nil, err
	}

	browserRes, bErr := s.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL:         validatedURL,
		Split:       req.Split,
		ReuseOrigin: req.ReuseOrigin,
		Focus:       req.Focus,
		Title:       req.Title,
		LeaseID:     termRes.LeaseID,
		Summary:     req.Summary,
		BotID:       req.BotID,
		SessionID:   req.SessionID,
		WorktreeID:  req.WorktreeID,
	})
	if bErr != nil {
		if !termRes.Reused {
			ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
			_, _ = s.leases.ReclaimLease(context.WithoutCancel(ctx), termRes.LeaseID, ownerScope, "stage_browser_open_rollback")
		}
		return nil, bErr
	}
	return &SpaceStageResponse{
		OK:                true,
		TerminalID:        termRes.TerminalID,
		PGID:              termRes.PGID,
		LeaseID:           termRes.LeaseID,
		LeaseLevel:        termRes.LeaseLevel,
		URL:               browserRes.URL,
		Pane:              browserRes.Pane,
		ReadyMS:           termRes.ReadyMS,
		ReusedTerminal:    termRes.Reused,
		TerminalCommandID: termRes.CommandID,
		BrowserCommandID:  browserRes.CommandID,
		AckStatus:         browserRes.AckStatus,
	}, nil
}
