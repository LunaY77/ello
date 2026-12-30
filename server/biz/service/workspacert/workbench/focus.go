package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsfiles "github.com/LunaY77/ello/server/biz/service/workspacert/files"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	maxFocusRequestIDLen    = 128
	maxSessionAncestorDepth = 32
)

// FocusCaller captures the authenticated principal and peer locality used to
// enforce anti-focus-hijack and scope isolation policies on POST /v1/workbench/focus.
//
// Security invariants:
//   - RoleAgentRun callers always have IsAgentRun=true and AllowFocus=false.
//   - Only RoleLocalAdmin callers originating from loopback or UDS receive AllowFocus=true.
//   - Remote LAN/Tailscale ui_client callers receive AllowFocus=false.
type FocusCaller struct {
	IsAgentRun bool
	AllowFocus bool
	BotID      string
	SessionID  string
	RunID      string
	ProjectID  string
	WorktreeID string
	SwarmID    string
}

// FocusRequest carries validated inputs for POST /v1/workbench/focus.
type FocusRequest struct {
	TargetType string
	TargetID   string
	BotID      string
	SessionID  string
	WorktreeID string
	FilePath   string
	Line       *int
	URL        string
	Tab        string
	Focus      bool
	RequestID  string
}

// FocusResponse reports the outcome of POST /v1/workbench/focus.
type FocusResponse struct {
	OK               bool    `json:"ok"`
	RequestID        string  `json:"request_id"`
	TargetType       string  `json:"target_type"`
	TargetID         *string `json:"target_id,omitempty"`
	Focus            bool    `json:"focus"`
	DeliveredToGUI   bool    `json:"delivered_to_gui"`
	AckStatus        string  `json:"ack_status"`
	AllowedLocalRoot *string `json:"allowed_local_root,omitempty"`
}

// UINavigatePayload is the transient in-memory Global SSE payload emitted on
// event="ui.navigate" without persisting to SQLite change_events.
type UINavigatePayload struct {
	RequestID        string `json:"request_id"`
	TargetType       string `json:"target_type"`
	TargetID         string `json:"target_id,omitempty"`
	BotID            string `json:"bot_id,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	WorktreeID       string `json:"worktree_id,omitempty"`
	FilePath         string `json:"file_path,omitempty"`
	Line             *int   `json:"line,omitempty"`
	URL              string `json:"url,omitempty"`
	Tab              string `json:"tab,omitempty"`
	AllowedLocalRoot string `json:"allowed_local_root,omitempty"`
	Focus            bool   `json:"focus"`
	At               string `json:"at"`
}

type resolvedFocusTarget struct {
	targetID         string
	botID            string
	sessionID        string
	worktreeID       string
	filePath         string
	absPath          string
	allowedLocalRoot string
	matchedRoot      *workbenchFileRoot
	line             *int
	url              string
	tab              string
}

// Focus validates entity existence and caller isolation rules, enforces
// anti-focus-hijack policy, broadcasts a transient ui.navigate event when at
// least one client=gui Global SSE subscriber is connected, and awaits an
// optional POST /v1/workbench/ack acknowledgement up to DefaultAckWaitTimeout.
func (s *Service) Focus(ctx context.Context, caller FocusCaller, req FocusRequest) (*FocusResponse, error) {
	if err := validateFocusRequestControlChars(req); err != nil {
		return nil, err
	}
	targetType := strings.ToLower(strings.TrimSpace(req.TargetType))
	if !isSupportedFocusTargetType(targetType) {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported target_type %q.", req.TargetType),
		)
	}
	if req.Line != nil && *req.Line < 1 {
		return nil, errno.ValidationError.WithMessage("line must be a positive integer.")
	}
	requestID, err := s.resolveFocusRequestID(req.RequestID)
	if err != nil {
		return nil, err
	}

	// Hard anti-focus-hijack invariant: RoleAgentRun and any non-local caller
	// can never raise or steal desktop window focus regardless of request body.
	effectiveFocus := req.Focus && caller.AllowFocus && !caller.IsAgentRun

	resolved, err := s.resolveFocusTarget(ctx, caller, targetType, req)
	if err != nil {
		return nil, err
	}

	var targetIDPtr *string
	if resolved.targetID != "" {
		tid := resolved.targetID
		targetIDPtr = &tid
	}
	var allowedLocalRootPtr *string
	if strings.TrimSpace(resolved.allowedLocalRoot) != "" {
		r := strings.TrimSpace(resolved.allowedLocalRoot)
		allowedLocalRootPtr = &r
	}

	if s.globalPub == nil || s.activeGUISubscriberCount() == 0 {
		return &FocusResponse{
			OK:               true,
			RequestID:        requestID,
			TargetType:       targetType,
			TargetID:         targetIDPtr,
			Focus:            effectiveFocus,
			DeliveredToGUI:   false,
			AckStatus:        "no_gui_connected",
			AllowedLocalRoot: allowedLocalRootPtr,
		}, nil
	}

	payload := UINavigatePayload{
		RequestID:        requestID,
		TargetType:       targetType,
		TargetID:         resolved.targetID,
		BotID:            resolved.botID,
		SessionID:        resolved.sessionID,
		WorktreeID:       resolved.worktreeID,
		FilePath:         resolved.filePath,
		Line:             resolved.line,
		URL:              resolved.url,
		Tab:              resolved.tab,
		AllowedLocalRoot: resolved.allowedLocalRoot,
		Focus:            effectiveFocus,
		At:               dal.FormatISO(time.Now()),
	}
	scope := make(map[string]string, 3)
	if resolved.botID != "" {
		scope["bot_id"] = resolved.botID
	}
	if resolved.sessionID != "" {
		scope["session_id"] = resolved.sessionID
	}
	if resolved.worktreeID != "" {
		scope["worktree_id"] = resolved.worktreeID
	}

	ackStatus, err := s.publishNavigateAndAwaitAck(ctx, requestID, payload, scope)
	if err != nil {
		return nil, err
	}
	return &FocusResponse{
		OK:               true,
		RequestID:        requestID,
		TargetType:       targetType,
		TargetID:         targetIDPtr,
		Focus:            effectiveFocus,
		DeliveredToGUI:   true,
		AckStatus:        ackStatus,
		AllowedLocalRoot: allowedLocalRootPtr,
	}, nil
}

func (s *Service) activeGUISubscriberCount() int {
	if s == nil {
		return 0
	}
	if s.guiCounter != nil {
		return s.guiCounter.ActiveGUISubscriberCount()
	}
	if counter, ok := s.globalPub.(GUISubscriberCounter); ok {
		return counter.ActiveGUISubscriberCount()
	}
	return 0
}

func (s *Service) publishNavigateAndAwaitAck(
	ctx context.Context,
	requestID string,
	payload UINavigatePayload,
	scope map[string]string,
) (string, error) {
	var waiter chan AckRecord
	if s.ackWait > 0 {
		waiter = make(chan AckRecord, 1)
		s.ackMu.Lock()
		if _, exists := s.ackWaiters[requestID]; exists {
			s.ackMu.Unlock()
			return "", errno.Conflict.WithMessage(
				fmt.Sprintf("A workbench navigation request with request_id %q is already in flight.", requestID),
			)
		}
		s.ackWaiters[requestID] = waiter
		s.ackMu.Unlock()
	}

	// Pre-registering ackWaiters before PublishNamed eliminates the race where a
	// fast desktop client acknowledges ui.navigate before this goroutine selects.
	s.globalPub.PublishNamed("ui.navigate", "workbench", requestID, "navigate", nil, payload, scope, 0)
	if waiter == nil {
		return "pending", nil
	}

	timer := time.NewTimer(s.ackWait)
	defer timer.Stop()
	select {
	case rec := <-waiter:
		return rec.Status, nil
	case <-timer.C:
		s.ackMu.Lock()
		if s.ackWaiters[requestID] == waiter {
			delete(s.ackWaiters, requestID)
		}
		s.ackMu.Unlock()
		return "pending", nil
	case <-ctx.Done():
		s.ackMu.Lock()
		if s.ackWaiters[requestID] == waiter {
			delete(s.ackWaiters, requestID)
		}
		s.ackMu.Unlock()
		return "pending", nil
	}
}

func (s *Service) resolveFocusRequestID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Sprintf("nav_%d", s.cmdSeq.Add(1)), nil
	}
	if len(trimmed) > maxFocusRequestIDLen {
		return "", errno.ValidationError.WithMessage("request_id must be <= 128 characters.")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "cmd_") {
		return "", errno.ValidationError.WithMessage("request_id must not use reserved internal prefix 'cmd_'.")
	}
	if hasFocusControlChar(trimmed) {
		return "", errno.ValidationError.WithMessage("request_id must not contain control characters.")
	}
	return trimmed, nil
}

func validateFocusRequestControlChars(req FocusRequest) error {
	fields := []struct {
		name  string
		value string
	}{
		{name: "target_type", value: req.TargetType},
		{name: "target_id", value: req.TargetID},
		{name: "bot_id", value: req.BotID},
		{name: "session_id", value: req.SessionID},
		{name: "worktree_id", value: req.WorktreeID},
		{name: "file_path", value: req.FilePath},
		{name: "url", value: req.URL},
		{name: "tab", value: req.Tab},
		{name: "request_id", value: req.RequestID},
	}
	for _, f := range fields {
		if hasFocusControlChar(f.value) {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("%s must not contain ASCII control characters.", f.name),
			)
		}
	}
	return nil
}

func hasFocusControlChar(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// assertAgentExplicitScopeFields rejects untrusted request-body bot_id or
// session_id fields that disagree with the authenticated Agent Run scope.
func assertAgentExplicitScopeFields(caller FocusCaller, reqBotID, reqSessionID string, allowDifferentBot, allowDifferentSession bool) error {
	if !caller.IsAgentRun {
		return nil
	}
	if !allowDifferentBot {
		if b := strings.TrimSpace(reqBotID); b != "" && b != caller.BotID {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Agent run cannot target bot %q outside authenticated bot scope %q.", b, caller.BotID),
			)
		}
	}
	if !allowDifferentSession {
		if sid := strings.TrimSpace(reqSessionID); sid != "" && sid != caller.SessionID {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Agent run cannot target session %q outside authenticated session scope %q.", sid, caller.SessionID),
			)
		}
	}
	return nil
}

func isSupportedFocusTargetType(t string) bool {
	switch t {
	case "session", "bot", "work_item", "diff", "terminal", "file", "browser", "url",
		"mission_control", "automations", "settings":
		return true
	default:
		return false
	}
}

func (s *Service) resolveFocusTarget(
	ctx context.Context,
	caller FocusCaller,
	targetType string,
	req FocusRequest,
) (resolvedFocusTarget, error) {
	switch targetType {
	case "mission_control", "automations", "settings":
		if caller.IsAgentRun {
			return resolvedFocusTarget{}, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Agent run cannot navigate to host global view %q.", targetType),
			)
		}
		return resolvedFocusTarget{
			targetID: strings.TrimSpace(req.TargetID),
			tab:      strings.TrimSpace(req.Tab),
		}, nil
	case "bot":
		return s.resolveFocusBot(ctx, caller, req)
	case "session":
		return s.resolveFocusSession(ctx, caller, req)
	case "work_item":
		return s.resolveFocusWorkItem(ctx, caller, req)
	case "terminal":
		return s.resolveFocusTerminal(ctx, caller, req)
	case "file":
		return s.resolveFocusFile(ctx, caller, req, false)
	case "diff":
		return s.resolveFocusFile(ctx, caller, req, true)
	case "url", "browser":
		return s.resolveFocusURL(ctx, caller, req)
	default:
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("Unsupported target_type.")
	}
}

func (s *Service) resolveFocusBot(ctx context.Context, caller FocusCaller, req FocusRequest) (resolvedFocusTarget, error) {
	if err := assertAgentExplicitScopeFields(caller, "", req.SessionID, true, false); err != nil {
		return resolvedFocusTarget{}, err
	}
	if caller.IsAgentRun && strings.TrimSpace(req.WorktreeID) != "" {
		if _, _, err := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, caller.SessionID); err != nil {
			return resolvedFocusTarget{}, err
		}
	}
	ref := firstNonEmptyString(req.TargetID, req.BotID)
	if ref == "" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("target_id or bot_id is required for target_type=bot.")
	}
	if strings.TrimSpace(req.TargetID) != "" && strings.TrimSpace(req.BotID) != "" &&
		strings.TrimSpace(req.TargetID) != strings.TrimSpace(req.BotID) {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("target_id and bot_id must match when both are provided.")
	}
	tab := strings.ToLower(strings.TrimSpace(req.Tab))
	if tab != "" && tab != "chats" && tab != "items" && tab != "about" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("tab must be one of chats, items, or about.")
	}
	botRow, err := s.lookupBotByIDOrName(ctx, ref)
	if err != nil {
		return resolvedFocusTarget{}, err
	}
	if caller.IsAgentRun && botRow.ID != caller.BotID {
		return resolvedFocusTarget{}, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Agent run cannot navigate to bot %q outside authenticated bot scope %q.", botRow.ID, caller.BotID),
		)
	}
	return resolvedFocusTarget{
		targetID: botRow.ID,
		botID:    botRow.ID,
		tab:      tab,
	}, nil
}

func (s *Service) lookupBotByIDOrName(ctx context.Context, ref string) (*model.Bot, error) {
	cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	if cleaned == "" {
		return nil, errno.NotFound.WithMessage("Bot not found.")
	}
	if s.db == nil {
		return &model.Bot{ID: cleaned, Name: cleaned}, nil
	}
	botQ := s.db.ReaderQuery.Bot
	row, err := botQ.WithContext(ctx).Where(botQ.ID.Eq(cleaned), botQ.ArchivedAt.IsNull()).First()
	if err == nil && row != nil {
		return row, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("lookup bot %q: %w", cleaned, err)
	}
	byName, nErr := botQ.WithContext(ctx).
		Where(botQ.NameKey.Eq(strings.ToLower(cleaned)), botQ.ArchivedAt.IsNull()).
		First()
	if nErr != nil {
		if errors.Is(nErr, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q not found.", ref)).
				WithDetails(map[string]string{"entity": "bot", "entity_id": ref})
		}
		return nil, fmt.Errorf("lookup bot by name %q: %w", cleaned, nErr)
	}
	return byName, nil
}

func (s *Service) resolveFocusSession(ctx context.Context, caller FocusCaller, req FocusRequest) (resolvedFocusTarget, error) {
	if err := assertAgentExplicitScopeFields(caller, req.BotID, "", false, true); err != nil {
		return resolvedFocusTarget{}, err
	}
	if caller.IsAgentRun && strings.TrimSpace(req.WorktreeID) != "" {
		if _, _, err := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, caller.SessionID); err != nil {
			return resolvedFocusTarget{}, err
		}
	}
	sid := firstNonEmptyString(req.TargetID, req.SessionID)
	if sid == "" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("target_id or session_id is required for target_type=session.")
	}
	if strings.TrimSpace(req.TargetID) != "" && strings.TrimSpace(req.SessionID) != "" &&
		strings.TrimSpace(req.TargetID) != strings.TrimSpace(req.SessionID) {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("target_id and session_id must match when both are provided.")
	}
	row, err := s.loadSessionRow(ctx, sid)
	if err != nil {
		return resolvedFocusTarget{}, err
	}
	if caller.IsAgentRun {
		allowed, aErr := s.isOwnOrDescendantSession(ctx, caller.SessionID, row.ID)
		if aErr != nil {
			return resolvedFocusTarget{}, aErr
		}
		if !allowed {
			return resolvedFocusTarget{}, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Agent run cannot open session %q outside its own session or descendant subtree.", sid),
			)
		}
	}
	var wtID string
	if row.WorktreeID != nil {
		wtID = strings.TrimSpace(*row.WorktreeID)
	}
	return resolvedFocusTarget{
		targetID:   row.ID,
		botID:      row.BotID,
		sessionID:  row.ID,
		worktreeID: wtID,
	}, nil
}

func (s *Service) loadSessionRow(ctx context.Context, sid string) (*model.Session, error) {
	if s.db == nil {
		return nil, errno.NotFound.WithMessage("Session not found.")
	}
	sessQ := s.db.ReaderQuery.Session
	row, err := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(sid)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q not found.", sid)).
				WithDetails(map[string]string{"entity": "session", "entity_id": sid})
		}
		return nil, fmt.Errorf("lookup session %q: %w", sid, err)
	}
	return row, nil
}

func (s *Service) isOwnOrDescendantSession(ctx context.Context, callerSessionID, targetSessionID string) (bool, error) {
	callerSID := strings.TrimSpace(callerSessionID)
	targetSID := strings.TrimSpace(targetSessionID)
	if callerSID == "" || targetSID == "" {
		return false, nil
	}
	if callerSID == targetSID {
		return true, nil
	}
	if s.db == nil {
		return false, nil
	}
	cur := targetSID
	visited := make(map[string]struct{}, 8)
	for range maxSessionAncestorDepth {
		if _, seen := visited[cur]; seen {
			return false, nil
		}
		visited[cur] = struct{}{}
		row, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.ParentSessionID).
			Where(s.db.ReaderQuery.Session.ID.Eq(cur)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, fmt.Errorf("walk session parent chain for %q: %w", cur, err)
		}
		if row.ParentSessionID == nil || strings.TrimSpace(*row.ParentSessionID) == "" {
			return false, nil
		}
		parentID := strings.TrimSpace(*row.ParentSessionID)
		if parentID == callerSID {
			return true, nil
		}
		cur = parentID
	}
	return false, nil
}

func (s *Service) resolveFocusWorkItem(ctx context.Context, caller FocusCaller, req FocusRequest) (resolvedFocusTarget, error) {
	if err := assertAgentExplicitScopeFields(caller, req.BotID, req.SessionID, false, false); err != nil {
		return resolvedFocusTarget{}, err
	}
	if caller.IsAgentRun && strings.TrimSpace(req.WorktreeID) != "" {
		if _, _, err := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, caller.SessionID); err != nil {
			return resolvedFocusTarget{}, err
		}
	}
	itemID := strings.TrimSpace(req.TargetID)
	if itemID == "" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("target_id is required for target_type=work_item.")
	}
	if s.db == nil {
		return resolvedFocusTarget{}, errno.NotFound.WithMessage("Work item not found.")
	}
	itemQ := s.db.ReaderQuery.WorkItem
	row, err := itemQ.WithContext(ctx).Where(itemQ.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return resolvedFocusTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Work item %q not found.", itemID)).
				WithDetails(map[string]string{"entity": "work_item", "entity_id": itemID})
		}
		return resolvedFocusTarget{}, fmt.Errorf("lookup work item %q: %w", itemID, err)
	}
	if caller.IsAgentRun {
		if s.workItemChecker != nil {
			if checkErr := s.workItemChecker(ctx, caller.BotID, caller.SessionID, caller.SwarmID, row.ID); checkErr != nil {
				return resolvedFocusTarget{}, checkErr
			}
		} else if row.OwnerBotID != caller.BotID && (row.OriginBotID == nil || *row.OriginBotID != caller.BotID) {
			return resolvedFocusTarget{}, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Work item %q is outside caller read scope.", itemID),
			)
		}
	}
	var sessID, wtID string
	if row.SessionID != nil {
		sessID = strings.TrimSpace(*row.SessionID)
	}
	if row.WorktreeID != nil {
		wtID = strings.TrimSpace(*row.WorktreeID)
	}
	return resolvedFocusTarget{
		targetID:   row.ID,
		botID:      row.OwnerBotID,
		sessionID:  sessID,
		worktreeID: wtID,
	}, nil
}

func (s *Service) resolveFocusTerminal(ctx context.Context, caller FocusCaller, req FocusRequest) (resolvedFocusTarget, error) {
	if err := assertAgentExplicitScopeFields(caller, req.BotID, req.SessionID, false, false); err != nil {
		return resolvedFocusTarget{}, err
	}
	tid := strings.TrimSpace(req.TargetID)
	if tid == "" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("target_id is required for target_type=terminal.")
	}
	var (
		wtID  string
		found bool
	)
	if s.terminals != nil {
		if snap, err := s.terminals.GetTerminal(ctx, tid); err == nil && snap != nil {
			found = true
			wtID = snap.WorktreeID
		}
	}
	meta, hasMeta := s.lookupTermMeta(tid)
	if hasMeta {
		found = true
		if wtID == "" {
			wtID = meta.worktreeID
		}
	}
	if !found {
		return resolvedFocusTarget{}, errno.NotFound.WithMessage(fmt.Sprintf("Terminal %q not found.", tid)).
			WithDetails(map[string]string{"entity": "terminal", "entity_id": tid})
	}
	if caller.IsAgentRun {
		if reqWT := strings.TrimSpace(req.WorktreeID); reqWT != "" && reqWT != wtID {
			return resolvedFocusTarget{}, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Worktree %q does not match terminal %q scope.", reqWT, tid),
			)
		}
		if !s.isTerminalVisibleToAgent(ctx, caller, tid, wtID, meta, hasMeta) {
			return resolvedFocusTarget{}, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Terminal %q is outside caller lease and worktree scope.", tid),
			)
		}
		return resolvedFocusTarget{
			targetID:   tid,
			botID:      caller.BotID,
			sessionID:  caller.SessionID,
			worktreeID: wtID,
		}, nil
	}
	return resolvedFocusTarget{
		targetID:   tid,
		botID:      strings.TrimSpace(req.BotID),
		sessionID:  strings.TrimSpace(req.SessionID),
		worktreeID: wtID,
	}, nil
}

func (s *Service) lookupTermMeta(tid string) (*workbenchTerminalMeta, bool) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	m, ok := s.termMeta[tid]
	if !ok || m == nil {
		return nil, false
	}
	cp := *m
	return &cp, true
}

func (s *Service) isTerminalVisibleToAgent(
	ctx context.Context,
	caller FocusCaller,
	tid, wtID string,
	meta *workbenchTerminalMeta,
	hasMeta bool,
) bool {
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	// Leased/managed workbench terminals are strictly bound to their ownerScope
	// even when multiple agents share the same worktree.
	if hasMeta {
		return meta.ownerScope == ownerScope
	}
	if s.leases != nil {
		for _, lease := range s.leases.List("", false) {
			for _, attachedID := range lease.TerminalIDs {
				if attachedID == tid {
					return lease.OwnerScope == ownerScope
				}
			}
		}
	}
	effWTID, _, err := s.resolveAgentBoundWorktree(ctx, caller)
	if err == nil && effWTID != "" && wtID == effWTID {
		return true
	}
	return false
}

func (s *Service) resolveFocusFile(
	ctx context.Context,
	caller FocusCaller,
	req FocusRequest,
	isDiff bool,
) (resolvedFocusTarget, error) {
	if err := assertAgentExplicitScopeFields(caller, req.BotID, req.SessionID, false, false); err != nil {
		return resolvedFocusTarget{}, err
	}
	rawPath := firstNonEmptyString(req.FilePath, req.TargetID)
	if !isDiff && rawPath == "" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("file_path is required for target_type=file.")
	}
	if isDiff && rawPath == "" {
		reqSID := req.SessionID
		if caller.IsAgentRun {
			reqSID = caller.SessionID
		}
		wtID, _, err := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, reqSID)
		if err != nil {
			return resolvedFocusTarget{}, err
		}
		botID := strings.TrimSpace(req.BotID)
		sessID := strings.TrimSpace(req.SessionID)
		if caller.IsAgentRun {
			botID = caller.BotID
			sessID = caller.SessionID
		}
		return resolvedFocusTarget{
			targetID:   wtID,
			botID:      botID,
			sessionID:  sessID,
			worktreeID: wtID,
			line:       req.Line,
		}, nil
	}

	if caller.IsAgentRun {
		return s.resolveAgentFocusFile(ctx, caller, req, rawPath)
	}
	return s.resolveHostFocusFile(ctx, req, rawPath, false)
}

func (s *Service) resolveAgentFocusFile(
	ctx context.Context,
	caller FocusCaller,
	req FocusRequest,
	rawPath string,
) (resolvedFocusTarget, error) {
	wtID, wtPath, err := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, caller.SessionID)
	if err != nil {
		return resolvedFocusTarget{}, err
	}
	scope := CallerScope{
		RunID:      caller.RunID,
		SessionID:  caller.SessionID,
		BotID:      caller.BotID,
		ProjectID:  caller.ProjectID,
		WorktreeID: wtID,
		SwarmID:    caller.SwarmID,
		IsAgentRun: true,
	}
	scratchDir := s.ScratchDirFor(caller.SessionID)
	bounds := s.makeFileScopeBounds(scope, wtID, wtPath, scratchDir)
	target, err := s.resolveWorkbenchFileTarget(ctx, scope, bounds, rawPath, false)
	if err != nil {
		return resolvedFocusTarget{}, attachLocalPreviewStageHint(err)
	}
	if target.Root.Kind == wsfiles.FileScopeRootBotWorkspace && target.Root.ID != caller.BotID {
		return resolvedFocusTarget{}, errno.AuthForbidden.
			WithMessage(fmt.Sprintf("Agent run caller %q cannot focus another bot's workspace (%q).", caller.BotID, target.Root.ID)).
			WithHint(localFileHTTPAlternativeHint)
	}
	displayPath := target.RelPosix
	resolvedWTID := wtID
	if target.Root.Kind == wsfiles.FileScopeRootWorktree {
		resolvedWTID = target.Root.ID
	} else {
		displayPath = target.Root.scopeRoot().FormatScopedPath(target.RelPosix)
	}
	allowedRoot := ""
	if target.Root.AllowLocalHTML && strings.TrimSpace(target.Root.Dir) != "" {
		allowedRoot = target.Root.Dir
	}
	rootCopy := target.Root
	return resolvedFocusTarget{
		targetID:         displayPath,
		botID:            caller.BotID,
		sessionID:        caller.SessionID,
		worktreeID:       resolvedWTID,
		filePath:         displayPath,
		absPath:          target.AbsPath,
		allowedLocalRoot: allowedRoot,
		matchedRoot:      &rootCopy,
		line:             req.Line,
	}, nil
}

func (s *Service) resolveHostFocusFile(
	ctx context.Context,
	req FocusRequest,
	rawPath string,
	requireHTML bool,
) (resolvedFocusTarget, error) {
	trimmed := strings.TrimSpace(rawPath)
	elloHomes := s.collectForbiddenElloHomes()

	// Support explicit scoped file paths (<kind>:<id>/<rel>) for host callers
	// using the same confined root validator as AgentRun callers.
	if _, _, hasExplicit, _ := wsfiles.ParseExplicitScopedFilePath(trimmed); hasExplicit {
		wtID, wtPath, wtErr := s.resolveRequestedWorktree(ctx, FocusCaller{IsAgentRun: false}, req.WorktreeID, req.SessionID)
		if wtErr != nil {
			return resolvedFocusTarget{}, wtErr
		}
		hostScope := CallerScope{
			BotID:      strings.TrimSpace(req.BotID),
			SessionID:  strings.TrimSpace(req.SessionID),
			WorktreeID: wtID,
			IsAgentRun: false,
		}
		scratchDir := ""
		if hostScope.SessionID != "" {
			scratchDir = s.ScratchDirFor(hostScope.SessionID)
		}
		bounds := s.makeFileScopeBounds(hostScope, wtID, wtPath, scratchDir)
		target, tErr := s.resolveWorkbenchFileTarget(ctx, hostScope, bounds, trimmed, requireHTML)
		if tErr != nil {
			return resolvedFocusTarget{}, attachLocalPreviewStageHint(tErr)
		}
		if requireHTML {
			if err := s.assertBrowserLocalHTMLAllowedForTarget(target, scratchDir, bounds.worktreeID, bounds.worktreeRoot); err != nil {
				return resolvedFocusTarget{}, err
			}
		}
		displayPath := target.RelPosix
		resolvedWTID := wtID
		if target.Root.Kind == wsfiles.FileScopeRootWorktree {
			resolvedWTID = target.Root.ID
		} else {
			displayPath = target.Root.scopeRoot().FormatScopedPath(target.RelPosix)
		}
		allowedRoot := ""
		if target.Root.AllowLocalHTML {
			allowedRoot = target.Root.Dir
		}
		rootCopy := target.Root
		return resolvedFocusTarget{
			targetID:         displayPath,
			botID:            strings.TrimSpace(req.BotID),
			sessionID:        strings.TrimSpace(req.SessionID),
			worktreeID:       resolvedWTID,
			filePath:         displayPath,
			absPath:          target.AbsPath,
			allowedLocalRoot: allowedRoot,
			matchedRoot:      &rootCopy,
			line:             req.Line,
		}, nil
	}

	cleaned, err := decodeAndValidateWorkbenchRawPath(rawPath)
	if err != nil {
		return resolvedFocusTarget{}, attachLocalPreviewStageHint(err)
	}
	if wsfiles.IsSensitivePath(cleaned, elloHomes) {
		return resolvedFocusTarget{}, errno.WorkspacePathForbidden.
			WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
			WithHint(localFileHTTPAlternativeHint)
	}

	reqWT := strings.TrimSpace(req.WorktreeID)
	if reqWT != "" {
		wtRow, wtErr := s.loadWorktreeRow(ctx, reqWT)
		if wtErr != nil {
			return resolvedFocusTarget{}, wtErr
		}
		realRoot, rErr := wsfiles.ResolveRootReal(wtRow.Path)
		if rErr != nil {
			return resolvedFocusTarget{}, errno.NotFound.WithMessage("Worktree root directory not found.")
		}
		root := workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootWorktree,
			ID:             wtRow.ID,
			Dir:            realRoot,
			AllowLocalHTML: true,
		}
		relPosix, relErr := relativePathUnderRoot(cleaned, realRoot)
		if relErr != nil {
			return resolvedFocusTarget{}, attachLocalPreviewStageHint(relErr)
		}
		target, fErr := finalizeConfinedWorkbenchFile(root, relPosix, rawPath, elloHomes, requireHTML)
		if fErr != nil {
			return resolvedFocusTarget{}, attachLocalPreviewStageHint(fErr)
		}
		if requireHTML {
			if err := s.assertBrowserLocalHTMLAllowedForTarget(target, "", wtRow.ID, realRoot); err != nil {
				return resolvedFocusTarget{}, err
			}
		}
		rootCopy := target.Root
		return resolvedFocusTarget{
			targetID:         target.RelPosix,
			botID:            strings.TrimSpace(req.BotID),
			sessionID:        strings.TrimSpace(req.SessionID),
			worktreeID:       wtRow.ID,
			filePath:         target.RelPosix,
			absPath:          target.AbsPath,
			allowedLocalRoot: target.Root.Dir,
			matchedRoot:      &rootCopy,
			line:             req.Line,
		}, nil
	}

	// Host path without explicit worktree_id: reject traversal segments and match
	// strictly against authorized roots (registered worktrees, bots/<id>/workspace,
	// or items/<id>/artifacts); fast-fail unauthorized host paths.
	for _, seg := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if seg == ".." {
			return resolvedFocusTarget{}, errno.WorkspacePathForbidden.
				WithMessage("Parent traversal ('..') is forbidden.").
				WithHint(localFileHTTPAlternativeHint)
		}
	}
	if !filepath.IsAbs(cleaned) {
		if sid := strings.TrimSpace(req.SessionID); sid != "" {
			if sessRow, sErr := s.loadSessionRow(ctx, sid); sErr == nil && sessRow.WorktreeID != nil && strings.TrimSpace(*sessRow.WorktreeID) != "" {
				reqCopy := req
				reqCopy.WorktreeID = strings.TrimSpace(*sessRow.WorktreeID)
				return s.resolveHostFocusFile(ctx, reqCopy, rawPath, requireHTML)
			}
		}
		return resolvedFocusTarget{}, errno.ValidationError.
			WithMessage("Relative file_path requires worktree_id (or pass an absolute path inside an authorized workspace root).").
			WithHint(localFileHTTPAlternativeHint)
	}

	if target, matched, mErr := s.matchRegisteredWorktreeForHostFile(ctx, cleaned, rawPath, elloHomes, requireHTML); mErr != nil {
		return resolvedFocusTarget{}, attachLocalPreviewStageHint(mErr)
	} else if matched {
		if requireHTML {
			if err := s.assertBrowserLocalHTMLAllowedForTarget(target, "", target.Root.ID, target.Root.Dir); err != nil {
				return resolvedFocusTarget{}, err
			}
		}
		rootCopy := target.Root
		return resolvedFocusTarget{
			targetID:         target.RelPosix,
			botID:            strings.TrimSpace(req.BotID),
			sessionID:        strings.TrimSpace(req.SessionID),
			worktreeID:       target.Root.ID,
			filePath:         target.RelPosix,
			absPath:          target.AbsPath,
			allowedLocalRoot: target.Root.Dir,
			matchedRoot:      &rootCopy,
			line:             req.Line,
		}, nil
	}

	if target, matched, mErr := s.matchManagedElloRootForHostFile(ctx, cleaned, rawPath, elloHomes, requireHTML); mErr != nil {
		return resolvedFocusTarget{}, attachLocalPreviewStageHint(mErr)
	} else if matched {
		if requireHTML {
			if err := s.assertBrowserLocalHTMLAllowedForTarget(target, "", "", ""); err != nil {
				return resolvedFocusTarget{}, err
			}
		}
		displayPath := target.Root.scopeRoot().FormatScopedPath(target.RelPosix)
		rootCopy := target.Root
		return resolvedFocusTarget{
			targetID:         displayPath,
			botID:            strings.TrimSpace(req.BotID),
			sessionID:        strings.TrimSpace(req.SessionID),
			filePath:         displayPath,
			absPath:          target.AbsPath,
			allowedLocalRoot: target.Root.Dir,
			matchedRoot:      &rootCopy,
			line:             req.Line,
		}, nil
	}

	// Fast-fail out-of-bounds, scratch, or arbitrary host paths outside authorized
	// workspace roots (registered worktrees, bots/<id>/workspace, items/<id>/artifacts).
	if realAbs, cErr := wsgit.CanonicalizePath(cleaned); cErr == nil {
		if wsfiles.IsSensitivePath(realAbs, elloHomes) {
			return resolvedFocusTarget{}, errno.WorkspacePathForbidden.
				WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
				WithHint(localFileHTTPAlternativeHint)
		}
		if s.isWithinScratchBoundary(realAbs, "") {
			return resolvedFocusTarget{}, errno.ValidationError.
				WithMessage("Local file focus/preview is not allowed inside ELLO_CHAT_SCRATCH_DIR.").
				WithHint(localFileHTTPAlternativeHint)
		}
	}
	return resolvedFocusTarget{}, errno.WorkspacePathForbidden.
		WithMessage("Target path is outside authorized workspace roots (bound worktree, bots/<id>/workspace, or items/<id>/artifacts).").
		WithHint(localFileHTTPAlternativeHint)
}

func (s *Service) resolveFocusURL(ctx context.Context, caller FocusCaller, req FocusRequest) (resolvedFocusTarget, error) {
	if err := assertAgentExplicitScopeFields(caller, req.BotID, req.SessionID, false, false); err != nil {
		return resolvedFocusTarget{}, err
	}
	rawURL := firstNonEmptyString(req.URL, req.TargetID)
	if rawURL == "" {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("url is required for target_type=url/browser.")
	}
	if hasFocusControlChar(rawURL) {
		return resolvedFocusTarget{}, errno.ValidationError.WithMessage("url must not contain ASCII control characters.")
	}
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	for _, blocked := range []string{"javascript:", "data:", "vbscript:", "blob:", "about:"} {
		if strings.HasPrefix(lower, blocked) {
			return resolvedFocusTarget{}, errno.WorkspacePathForbidden.WithMessage(
				fmt.Sprintf("URL scheme %q is forbidden.", strings.TrimSuffix(blocked, ":")),
			)
		}
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return resolvedFocusTarget{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid HTTP(S) URL: %q", rawURL))
		}
		if caller.IsAgentRun {
			wtID, _, wtErr := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, caller.SessionID)
			if wtErr != nil {
				return resolvedFocusTarget{}, wtErr
			}
			return resolvedFocusTarget{
				targetID:   u.String(),
				botID:      caller.BotID,
				sessionID:  caller.SessionID,
				worktreeID: wtID,
				url:        u.String(),
			}, nil
		}
		return resolvedFocusTarget{
			targetID:   u.String(),
			botID:      strings.TrimSpace(req.BotID),
			sessionID:  strings.TrimSpace(req.SessionID),
			worktreeID: strings.TrimSpace(req.WorktreeID),
			url:        u.String(),
		}, nil
	}

	if caller.IsAgentRun {
		wtID, wtPath, err := s.resolveRequestedWorktree(ctx, caller, req.WorktreeID, caller.SessionID)
		if err != nil {
			return resolvedFocusTarget{}, err
		}
		scope := CallerScope{
			RunID:      caller.RunID,
			SessionID:  caller.SessionID,
			BotID:      caller.BotID,
			ProjectID:  caller.ProjectID,
			WorktreeID: wtID,
			SwarmID:    caller.SwarmID,
			IsAgentRun: true,
		}
		scratchDir := s.ScratchDirFor(caller.SessionID)
		validated, vErr := s.validateBrowserURL(ctx, scope, rawURL, wtID, wtPath, scratchDir)
		if vErr != nil {
			return resolvedFocusTarget{}, attachLocalPreviewStageHint(vErr)
		}
		if validated.RootKind == wsfiles.FileScopeRootBotWorkspace && validated.RootID != caller.BotID {
			return resolvedFocusTarget{}, errno.AuthForbidden.
				WithMessage(fmt.Sprintf("Agent run caller %q cannot focus another bot's workspace (%q).", caller.BotID, validated.RootID)).
				WithHint(localFileHTTPAlternativeHint)
		}
		return resolvedFocusTarget{
			targetID:         validated.URL,
			botID:            caller.BotID,
			sessionID:        caller.SessionID,
			worktreeID:       wtID,
			url:              validated.URL,
			allowedLocalRoot: validated.AllowedLocalRoot,
		}, nil
	}

	// Host local .html preview path or file:// URI.
	if _, _, hasExplicit, _ := wsfiles.ParseExplicitScopedFilePath(strings.TrimSpace(rawURL)); !hasExplicit {
		isWinDrive := len(rawURL) >= 2 && safefs.IsASCIIAlpha(rawURL[0]) && rawURL[1] == ':'
		if idx := strings.Index(rawURL, "://"); idx > 0 && !strings.EqualFold(rawURL[:idx], "file") && !isWinDrive {
			return resolvedFocusTarget{}, errno.WorkspacePathForbidden.
				WithMessage(fmt.Sprintf("Unsupported URL scheme %q.", rawURL[:idx])).
				WithHint(localFileHTTPAlternativeHint)
		}
	}
	resFile, err := s.resolveHostFocusFile(ctx, FocusRequest{
		FilePath:   rawURL,
		BotID:      req.BotID,
		SessionID:  req.SessionID,
		WorktreeID: req.WorktreeID,
	}, rawURL, true)
	if err != nil {
		return resolvedFocusTarget{}, attachLocalPreviewStageHint(err)
	}
	absForURI := resFile.absPath
	if absForURI == "" {
		absForURI = resFile.filePath
	}
	fileURI := localPathToFileURI(absForURI)
	return resolvedFocusTarget{
		targetID:         fileURI,
		botID:            resFile.botID,
		sessionID:        resFile.sessionID,
		worktreeID:       resFile.worktreeID,
		url:              fileURI,
		allowedLocalRoot: resFile.allowedLocalRoot,
	}, nil
}

func (s *Service) resolveRequestedWorktree(
	ctx context.Context,
	caller FocusCaller,
	reqWorktreeID string,
	sessionID string,
) (wtID, wtPath string, err error) {
	reqWT := strings.TrimSpace(reqWorktreeID)
	if reqWT != "" {
		wtRow, wErr := s.loadWorktreeRow(ctx, reqWT)
		if wErr != nil {
			return "", "", wErr
		}
		if caller.IsAgentRun {
			boundWTID, _, _ := s.resolveAgentBoundWorktree(ctx, caller)
			if wtRow.ID != boundWTID {
				visible, vErr := s.isWorktreeProjectVisible(ctx, caller, wtRow.ProjectID)
				if vErr != nil {
					return "", "", vErr
				}
				if !visible {
					return "", "", errno.AuthForbidden.WithMessage(
						fmt.Sprintf("Worktree %q is outside caller visible project scope.", reqWT),
					)
				}
			}
		}
		return wtRow.ID, wtRow.Path, nil
	}
	if caller.IsAgentRun {
		return s.resolveAgentBoundWorktree(ctx, caller)
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		sessRow, sErr := s.loadSessionRow(ctx, sid)
		if sErr != nil {
			return "", "", sErr
		}
		if sessRow.WorktreeID != nil && strings.TrimSpace(*sessRow.WorktreeID) != "" {
			wtRow, wErr := s.loadWorktreeRow(ctx, strings.TrimSpace(*sessRow.WorktreeID))
			if wErr != nil {
				return "", "", wErr
			}
			return wtRow.ID, wtRow.Path, nil
		}
	}
	return "", "", nil
}

func (s *Service) resolveAgentBoundWorktree(ctx context.Context, caller FocusCaller) (wtID, wtPath string, err error) {
	effWTID := strings.TrimSpace(caller.WorktreeID)
	if effWTID == "" && s.db != nil && strings.TrimSpace(caller.SessionID) != "" {
		if sessRow, sErr := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.WorktreeID).
			Where(s.db.ReaderQuery.Session.ID.Eq(caller.SessionID)).
			First(); sErr == nil && sessRow != nil && sessRow.WorktreeID != nil {
			effWTID = strings.TrimSpace(*sessRow.WorktreeID)
		}
	}
	if effWTID == "" || s.db == nil {
		return effWTID, "", nil
	}
	wtRow, wErr := s.loadWorktreeRow(ctx, effWTID)
	if wErr != nil {
		if errors.Is(wErr, errno.NotFound) {
			return effWTID, "", nil
		}
		return "", "", wErr
	}
	return wtRow.ID, wtRow.Path, nil
}

func (s *Service) isWorktreeProjectVisible(ctx context.Context, caller FocusCaller, targetProjectID string) (bool, error) {
	if caller.ProjectID != "" && caller.ProjectID == targetProjectID {
		return true, nil
	}
	if s.projectVisible != nil {
		return s.projectVisible(ctx, caller.BotID, caller.ProjectID, targetProjectID)
	}
	return false, nil
}

func (s *Service) loadWorktreeRow(ctx context.Context, wid string) (*model.Worktree, error) {
	if s.db == nil {
		return nil, errno.NotFound.WithMessage("Worktree not found.")
	}
	wtQ := s.db.ReaderQuery.Worktree
	row, err := wtQ.WithContext(ctx).Where(wtQ.ID.Eq(wid)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Worktree %q not found.", wid)).
				WithDetails(map[string]string{"entity": "worktree", "entity_id": wid})
		}
		return nil, fmt.Errorf("lookup worktree %q: %w", wid, err)
	}
	return row, nil
}

func (s *Service) matchRegisteredWorktreeForHostFile(
	ctx context.Context,
	cleanedAbs, rawPath string,
	elloHomes []string,
	requireHTML bool,
) (resolvedWorkbenchFile, bool, error) {
	if s.db == nil {
		return resolvedWorkbenchFile{}, false, nil
	}
	rows, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Find()
	if err != nil {
		return resolvedWorkbenchFile{}, false, fmt.Errorf("list worktrees for focus file match: %w", err)
	}
	roots := make([]workbenchFileRoot, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Path) == "" {
			continue
		}
		if realRoot, rErr := wsfiles.ResolveRootReal(row.Path); rErr == nil {
			roots = append(roots, workbenchFileRoot{
				Kind:           wsfiles.FileScopeRootWorktree,
				ID:             row.ID,
				Dir:            realRoot,
				AllowLocalHTML: true,
			})
		}
	}
	cleanAbs := filepath.Clean(cleanedAbs)
	root, rel, ok := matchCleanAbsAgainstWorkbenchRoots(cleanAbs, roots)
	if !ok {
		parentDir := filepath.Dir(cleanAbs)
		leaf := filepath.Base(cleanAbs)
		if parentDir != cleanAbs && leaf != "" && leaf != "." && leaf != ".." {
			if pr, pErr := wsgit.CanonicalizePath(parentDir); pErr == nil {
				root, rel, ok = matchParentAndLeafAgainstWorkbenchRoots(pr, leaf, roots)
			}
		}
	}
	if !ok {
		return resolvedWorkbenchFile{}, false, nil
	}
	target, fErr := finalizeConfinedWorkbenchFile(root, rel, rawPath, elloHomes, requireHTML)
	if fErr != nil {
		return resolvedWorkbenchFile{}, true, fErr
	}
	return target, true, nil
}

func (s *Service) matchManagedElloRootForHostFile(
	ctx context.Context,
	cleanedAbs, rawPath string,
	elloHomes []string,
	requireHTML bool,
) (resolvedWorkbenchFile, bool, error) {
	if strings.TrimSpace(s.elloHome) == "" {
		return resolvedWorkbenchFile{}, false, nil
	}
	realHome, err := wsfiles.ResolveRootReal(s.elloHome)
	if err != nil {
		return resolvedWorkbenchFile{}, false, nil
	}
	cleanAbs := filepath.Clean(cleanedAbs)
	cleanHome := filepath.Clean(s.elloHome)
	if !wsgit.IsWithinRoot(realHome, cleanAbs) {
		if wsgit.IsWithinRoot(cleanHome, cleanAbs) {
			if relClean, rErr := filepath.Rel(cleanHome, cleanAbs); rErr == nil && relClean != "" && relClean != "." && !strings.HasPrefix(relClean, "..") {
				cleanAbs = filepath.Join(realHome, relClean)
			}
		}
	}
	if !wsgit.IsWithinRoot(realHome, cleanAbs) {
		parentDir := filepath.Dir(cleanAbs)
		leaf := filepath.Base(cleanAbs)
		if parentDir == cleanAbs || leaf == "" || leaf == "." || leaf == ".." {
			return resolvedWorkbenchFile{}, false, nil
		}
		pr, pErr := wsgit.CanonicalizePath(parentDir)
		if pErr != nil || !wsgit.IsWithinRoot(realHome, pr) {
			return resolvedWorkbenchFile{}, false, nil
		}
		cleanAbs = filepath.Join(pr, leaf)
	}
	relHome, err := filepath.Rel(realHome, cleanAbs)
	if err != nil || relHome == "" || relHome == "." || strings.HasPrefix(relHome, "..") {
		return resolvedWorkbenchFile{}, false, nil
	}
	segs := strings.Split(filepath.ToSlash(relHome), "/")
	if len(segs) < 4 {
		return resolvedWorkbenchFile{}, false, nil
	}
	var root workbenchFileRoot
	var relPosix string
	switch {
	case managedSegEqual(segs[0], "bots") && managedSegEqual(segs[2], "workspace"):
		botID, idErr := wsfiles.ValidateSafeScopeID(segs[1], "bot_id")
		if idErr != nil {
			return resolvedWorkbenchFile{}, false, nil
		}
		if vErr := s.verifyManagedBotExists(ctx, botID); vErr != nil {
			return resolvedWorkbenchFile{}, true, vErr
		}
		dir, dErr := s.resolveManagedElloSubdir("bots", botID, "workspace", false)
		if dErr != nil {
			return resolvedWorkbenchFile{}, true, dErr
		}
		if _, stErr := os.Stat(dir); stErr != nil {
			if errors.Is(stErr, os.ErrNotExist) {
				return resolvedWorkbenchFile{}, true, errno.NotFound.WithMessage("Bot workspace directory not found.")
			}
			return resolvedWorkbenchFile{}, true, errno.WorkspacePathForbidden.WithMessage("Failed to access bot workspace directory.")
		}
		root = workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootBotWorkspace,
			ID:             botID,
			Dir:            dir,
			AllowLocalHTML: true,
		}
		relPosix = strings.Join(segs[3:], "/")
	case managedSegEqual(segs[0], "items") && managedSegEqual(segs[2], "artifacts"):
		itemID, idErr := wsfiles.ValidateSafeScopeID(segs[1], "item_id")
		if idErr != nil {
			return resolvedWorkbenchFile{}, false, nil
		}
		if vErr := s.verifyManagedWorkItemExists(ctx, itemID); vErr != nil {
			return resolvedWorkbenchFile{}, true, vErr
		}
		dir, dErr := s.resolveManagedElloSubdir("items", itemID, "artifacts", false)
		if dErr != nil {
			return resolvedWorkbenchFile{}, true, dErr
		}
		if _, stErr := os.Stat(dir); stErr != nil {
			if errors.Is(stErr, os.ErrNotExist) {
				return resolvedWorkbenchFile{}, true, errno.NotFound.WithMessage("Work item artifacts directory not found.")
			}
			return resolvedWorkbenchFile{}, true, errno.WorkspacePathForbidden.WithMessage("Failed to access work item artifacts directory.")
		}
		root = workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootItemArtifacts,
			ID:             itemID,
			Dir:            dir,
			ReadOnly:       true,
			AllowLocalHTML: true,
		}
		relPosix = strings.Join(segs[3:], "/")
	default:
		return resolvedWorkbenchFile{}, false, nil
	}
	target, fErr := finalizeConfinedWorkbenchFile(root, relPosix, rawPath, elloHomes, requireHTML)
	if fErr != nil {
		return resolvedWorkbenchFile{}, true, fErr
	}
	return target, true, nil
}

func managedSegEqual(seg, literal string) bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(seg, literal)
	}
	return seg == literal
}

func attachLocalPreviewStageHint(err error) error {
	if err == nil {
		return nil
	}
	appErr, ok := errno.AsError(err)
	if !ok {
		return err
	}
	if appErr.Code() != errno.WorkspacePathForbidden.Code && appErr.Code() != errno.ValidationError.Code {
		return err
	}
	if strings.Contains(appErr.Hint(), "ello terminal stage") {
		return appErr
	}
	return appErr.WithHint(localFileHTTPAlternativeHint)
}

func relativePathUnderRoot(cleaned, realRoot string) (string, error) {
	for _, seg := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if seg == ".." {
			return "", errno.WorkspacePathForbidden.WithMessage("Parent traversal ('..') is forbidden.")
		}
	}
	if !filepath.IsAbs(cleaned) {
		return strings.TrimPrefix(strings.ReplaceAll(cleaned, `\`, "/"), "./"), nil
	}
	cleanAbs := filepath.Clean(cleaned)
	if wsgit.IsWithinRoot(realRoot, cleanAbs) {
		rel, err := filepath.Rel(realRoot, cleanAbs)
		if err == nil && rel != "." && rel != "" {
			return filepath.ToSlash(rel), nil
		}
	}
	parentDir := filepath.Dir(cleanAbs)
	leaf := filepath.Base(cleanAbs)
	if parentDir != cleanAbs && leaf != "" && leaf != "." && leaf != ".." {
		if pr, err := wsgit.CanonicalizePath(parentDir); err == nil && wsgit.IsWithinRoot(realRoot, pr) {
			pRel, rErr := filepath.Rel(realRoot, pr)
			if rErr == nil {
				if pRel == "." || pRel == "" {
					return leaf, nil
				}
				return filepath.ToSlash(pRel) + "/" + leaf, nil
			}
		}
	}
	return "", errno.WorkspacePathForbidden.WithMessage("Path escapes requested worktree root.")
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
