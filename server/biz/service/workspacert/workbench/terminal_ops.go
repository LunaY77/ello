package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// ManagedBrowserOpenInput describes a request from Workbench Stage or
// BrowserOpen to open or reuse a managed browser tab controllable via
// `ello browser`.
type ManagedBrowserOpenInput struct {
	URL         string
	ReuseOrigin bool
	Title       string
	BotID       string
	SessionID   string
	RunID       string
	WorktreeID  string
	LeaseID     string
}

// ManagedBrowserOpenResult reports the managed browser tab opened or reused by
// a ManagedBrowserOpener implementation.
type ManagedBrowserOpenResult struct {
	BrowserTabID string
	URL          string
	Reused       bool
}

// ManagedBrowserOpener is an optional port interface on Service that bridges
// Workbench Stage and BrowserOpen with Ello's managed browser tab service so
// staged services can return a real browser_tab_id controllable by `ello browser`.
type ManagedBrowserOpener interface {
	OpenOrReuseTab(ctx context.Context, in ManagedBrowserOpenInput) (ManagedBrowserOpenResult, error)
}

// TerminalView describes a workbench-managed PTY terminal's runtime state for
// ListSpace responses and lease inspection.
type TerminalView struct {
	TerminalID string `json:"terminal_id"`
	Name       string `json:"name"`
	Cmd        string `json:"cmd"`
	Alive      bool   `json:"alive"`
	PGID       int    `json:"pgid"`
	ExitCode   *int   `json:"exit_code"`
	Ports      []int  `json:"ports"`
	LeaseID    string `json:"lease_id,omitempty"`
	StartedAt  string `json:"started_at"`
}

// SpaceCleanupReport summarizes the verified outcome of reclaiming one or more
// workbench leases and pruning exited historical terminals, serialized strictly
// with snake_case JSON keys.
type SpaceCleanupReport struct {
	CleanedLeases         []string `json:"cleaned_leases"`
	TerminatedTerminals   []string `json:"terminated_terminals"`
	PrunedExitedTerminals int      `json:"pruned_exited_terminals"`
	ClosedTabs            int      `json:"closed_tabs"`
	ReleasedPorts         []int    `json:"released_ports"`
	Errors                []string `json:"errors"`
	Reason                string   `json:"reason,omitempty"`
	StoppedCount          int      `json:"stopped_count"`
	FailedCount           int      `json:"failed_count"`
}

// SpaceTerminalReadRequest configures TerminalRead.
type SpaceTerminalReadRequest struct {
	TerminalID string
	Lines      int
	BotID      string
	SessionID  string
	WorktreeID string
}

// SpaceTerminalReadResponse is returned by TerminalRead.
type SpaceTerminalReadResponse struct {
	OK         bool   `json:"ok"`
	TerminalID string `json:"terminal_id"`
	Name       string `json:"name"`
	Cmd        string `json:"cmd"`
	Alive      bool   `json:"alive"`
	PGID       int    `json:"pgid"`
	ExitCode   *int   `json:"exit_code"`
	Ports      []int  `json:"ports"`
	TailOutput string `json:"tail_output"`
	LeaseID    string `json:"lease_id,omitempty"`
	StartedAt  string `json:"started_at"`
}

// SpaceTerminalWaitRequest configures TerminalWait.
type SpaceTerminalWaitRequest struct {
	TerminalID  string
	WaitPort    *int
	WaitHTTP    string
	WaitPattern string
	WaitExit    bool
	Timeout     time.Duration
	Lines       int
	BotID       string
	SessionID   string
	WorktreeID  string
}

// SpaceTerminalWaitResponse is returned by TerminalWait.
type SpaceTerminalWaitResponse struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	Name           string  `json:"name"`
	Matched        bool    `json:"matched"`
	Alive          bool    `json:"alive"`
	Exited         bool    `json:"exited"`
	ExitCode       *int    `json:"exit_code"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int    `json:"port"`
	HTTPStatus     *int    `json:"http_status"`
	MatchedPattern *string `json:"matched_pattern"`
	TailOutput     string  `json:"tail_output"`
	Output         string  `json:"output"`
	LeaseID        string  `json:"lease_id,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
}

// SpaceTerminalKillRequest configures TerminalKill.
type SpaceTerminalKillRequest struct {
	TerminalID string
	Grace      time.Duration
	BotID      string
	SessionID  string
	WorktreeID string
}

// SpaceTerminalKillResponse is returned by TerminalKill.
type SpaceTerminalKillResponse struct {
	OK            bool   `json:"ok"`
	TerminalID    string `json:"terminal_id"`
	Name          string `json:"name"`
	Killed        bool   `json:"killed"`
	PGID          int    `json:"pgid"`
	ExitCode      *int   `json:"exit_code"`
	LeaseID       string `json:"lease_id,omitempty"`
	LeaseReleased bool   `json:"lease_released"`
	ReleasedPorts []int  `json:"released_ports"`
}

// SetBrowserOpener attaches or replaces the optional ManagedBrowserOpener port
// interface used by Stage and BrowserOpen.
func (s *Service) SetBrowserOpener(opener ManagedBrowserOpener) {
	if s == nil {
		return
	}
	s.metaMu.Lock()
	s.browserOpener = opener
	s.metaMu.Unlock()
}

func (s *Service) getBrowserOpener() ManagedBrowserOpener {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	return s.browserOpener
}

// TerminalRead reads the last N lines (default 100, capped at 2000, redacted
// through SecretRedactor) from a managed PTY terminal ring buffer alongside its
// runtime metadata and live listening ports.
func (s *Service) TerminalRead(
	ctx context.Context,
	caller CallerScope,
	req SpaceTerminalReadRequest,
) (*SpaceTerminalReadResponse, error) {
	if s.terminals == nil {
		return nil, errno.ServiceUnavailable.WithMessage("TerminalService is not configured.")
	}
	termID := strings.TrimSpace(req.TerminalID)
	if termID == "" {
		return nil, errno.ValidationError.WithMessage("terminal_id must not be empty.")
	}
	if req.Lines < 0 {
		return nil, errno.ValidationError.WithMessage("lines must be >= 0.")
	}
	wtID, _, _, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	meta, term, err := s.resolveScopedTerminal(ownerScope, wtID, caller.BotID, termID)
	if err != nil {
		return nil, err
	}

	view := s.buildTerminalView(ctx, termID, meta, term)
	var tail string
	if term != nil {
		tail = wsterm.FormatTailOutput(term.RingBuffer().Snapshot(true), req.Lines, s.redactor)
	} else if meta != nil {
		tail = wsterm.FormatTailOutput([]byte(meta.lastTail), req.Lines, s.redactor)
	}
	return &SpaceTerminalReadResponse{
		OK:         true,
		TerminalID: view.TerminalID,
		Name:       view.Name,
		Cmd:        view.Cmd,
		Alive:      view.Alive,
		PGID:       view.PGID,
		ExitCode:   view.ExitCode,
		Ports:      view.Ports,
		TailOutput: tail,
		LeaseID:    view.LeaseID,
		StartedAt:  view.StartedAt,
	}, nil
}

// TerminalWait blocks until terminalID satisfies wait_port / wait_http /
// wait_pattern or exits naturally (wait_exit=true), returning the process exit
// code and redacted tail_output.
func (s *Service) TerminalWait(
	ctx context.Context,
	caller CallerScope,
	req SpaceTerminalWaitRequest,
) (*SpaceTerminalWaitResponse, error) {
	if s.terminals == nil {
		return nil, errno.ServiceUnavailable.WithMessage("TerminalService is not configured.")
	}
	termID := strings.TrimSpace(req.TerminalID)
	if termID == "" {
		return nil, errno.ValidationError.WithMessage("terminal_id must not be empty.")
	}
	if req.WaitPort == nil && strings.TrimSpace(req.WaitHTTP) == "" && strings.TrimSpace(req.WaitPattern) == "" && !req.WaitExit {
		return nil, errno.ValidationError.WithMessage(
			"TerminalWait requires at least one of wait_port, wait_http, wait_pattern, or wait_exit.",
		)
	}
	wtID, _, _, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	waitHTTPURL, waitRe, timeout, err := validateTerminalWaitParams(req)
	if err != nil {
		return nil, err
	}

	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	meta, term, err := s.resolveScopedTerminal(ownerScope, wtID, caller.BotID, termID)
	if err != nil {
		return nil, err
	}
	termName := ""
	leaseID := ""
	if meta != nil {
		termName = meta.name
		leaseID = meta.leaseID
	}
	if termName == "" && term != nil {
		termName = term.Title()
	}

	// Handle already-reaped terminals gracefully when waiting for exit.
	if term == nil {
		if !req.WaitExit {
			return nil, errno.UpstreamError.WithMessage("Terminal process has already exited.")
		}
		tail := ""
		var exitCode *int
		if meta != nil {
			tail = wsterm.FormatTailOutput([]byte(meta.lastTail), req.Lines, s.redactor)
			if meta.exitCode != nil {
				c := *meta.exitCode
				exitCode = &c
			}
		}
		var matchedPat *string
		if waitRe != nil {
			if m := waitRe.FindString(tail); m != "" {
				matchedPat = &m
			} else {
				details := map[string]string{
					"terminal_id": termID,
					"tail_output": tail,
				}
				if exitCode != nil {
					details["exit_code"] = fmt.Sprintf("%d", *exitCode)
				}
				return nil, errno.UpstreamError.WithMessage(
					fmt.Sprintf("Process exited without matching wait_pattern %q.", waitRe.String()),
				).WithDetails(details)
			}
		}
		s.ReconcileExitedLeases(ctx, ownerScope)
		return &SpaceTerminalWaitResponse{
			OK:             true,
			TerminalID:     termID,
			Name:           termName,
			Matched:        true,
			Alive:          false,
			Exited:         true,
			ExitCode:       exitCode,
			CommandOK:      commandOKFromExitCode(exitCode),
			MatchedPattern: matchedPat,
			TailOutput:     tail,
			Output:         tail,
			LeaseID:        leaseID,
			LeaseReleased:  leaseID != "" && !s.hasActiveLease(ownerScope, leaseID),
		}, nil
	}

	s.beginTerminalProbe(termID)
	probeEnded := false
	releaseProbe := func(reconcile bool) {
		if probeEnded {
			return
		}
		probeEnded = true
		s.endTerminalProbe(termID)
		if reconcile {
			s.reconcileTerminalIfExited(ctx, ownerScope, termID)
		}
	}
	defer releaseProbe(false)

	if req.WaitExit {
		exitOut, exitErr := s.waitForTerminalExit(ctx, termID, waitRe, timeout, req.Lines)
		if exitErr != nil {
			return nil, exitErr
		}
		releaseProbe(true)
		code := exitOut.exitCode
		return &SpaceTerminalWaitResponse{
			OK:             true,
			TerminalID:     termID,
			Name:           termName,
			Matched:        true,
			Alive:          false,
			Exited:         true,
			ExitCode:       &code,
			CommandOK:      commandOKFromExitCode(&code),
			ReadyMS:        exitOut.readyMS,
			MatchedPattern: exitOut.matchedPattern,
			TailOutput:     exitOut.tailOutput,
			Output:         exitOut.tailOutput,
			LeaseID:        leaseID,
			LeaseReleased:  leaseID != "" && !s.hasActiveLease(ownerScope, leaseID),
		}, nil
	}

	probeOut, probeErr := s.waitForProbes(ctx, termID, req.WaitPort, waitHTTPURL, waitRe, timeout)
	if probeErr != nil {
		releaseProbe(true)
		return nil, probeErr
	}
	releaseProbe(false)
	tail := wsterm.FormatTailOutput(term.RingBuffer().Snapshot(true), req.Lines, s.redactor)
	var exitCode *int
	if c, ex := term.ExitCode(); ex {
		v := c
		exitCode = &v
	}
	return &SpaceTerminalWaitResponse{
		OK:             true,
		TerminalID:     termID,
		Name:           termName,
		Matched:        true,
		Alive:          term.Status() == "running",
		Exited:         term.Status() != "running",
		ExitCode:       exitCode,
		CommandOK:      commandOKFromExitCode(exitCode),
		ReadyMS:        probeOut.readyMS,
		Port:           probeOut.port,
		HTTPStatus:     probeOut.httpStatus,
		MatchedPattern: probeOut.matchedPattern,
		TailOutput:     tail,
		Output:         tail,
		LeaseID:        leaseID,
		LeaseReleased:  leaseID != "" && !s.hasActiveLease(ownerScope, leaseID),
	}, nil
}

// TerminalKill gracefully terminates terminalID's process group (POSIX
// SIGTERM -> grace -> SIGKILL / Windows Job Object), releases the associated
// lease when no other live terminals remain on it, and returns genuinely
// released listening ports.
func (s *Service) TerminalKill(
	ctx context.Context,
	caller CallerScope,
	req SpaceTerminalKillRequest,
) (*SpaceTerminalKillResponse, error) {
	if s.terminals == nil {
		return nil, errno.ServiceUnavailable.WithMessage("TerminalService is not configured.")
	}
	termID := strings.TrimSpace(req.TerminalID)
	if termID == "" {
		return nil, errno.ValidationError.WithMessage("terminal_id must not be empty.")
	}
	wtID, _, _, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	meta, term, err := s.resolveScopedTerminal(ownerScope, wtID, caller.BotID, termID)
	if err != nil {
		return nil, err
	}

	var prePorts []int
	if term != nil {
		prePorts = s.scanTerminalCandidatePorts(ctx, term, meta)
	}
	if term != nil {
		s.snapshotTerminalOutputBeforeRemoval(termID, term)
	}

	var snap *wsterm.Snapshot
	if term != nil {
		snap, err = s.terminals.KillTerminal(ctx, termID, req.Grace)
		if err != nil && !errors.Is(err, errno.NotFound) {
			return nil, err
		}
	}

	termName := ""
	leaseID := ""
	pgid := 0
	var exitCode *int
	if meta != nil {
		termName = meta.name
		leaseID = meta.leaseID
		pgid = meta.lastPGID
		if meta.exitCode != nil {
			c := *meta.exitCode
			exitCode = &c
		}
	}
	if snap != nil {
		if termName == "" {
			termName = snap.Title
		}
		if snap.PGID > 0 {
			pgid = snap.PGID
		}
		if snap.ExitCode != nil {
			c := *snap.ExitCode
			exitCode = &c
		}
	}
	s.markTermMetaExited(termID, pgid, exitCode, "")
	if termName != "" {
		s.clearNamedTerm(ownerScope, termName, termID)
	}

	leaseReleased := false
	if leaseID != "" && !s.hasAnyLiveTerminalOnLease(leaseID, termID) {
		report, rErr := s.leases.ReclaimLease(ctx, leaseID, ownerScope, "terminal_kill")
		if rErr == nil {
			s.finalizeReclaimedLeases(report.LeaseIDs)
			leaseReleased = true
		}
	}

	releasedPorts := s.verifyReleasedPorts(ctx, prePorts)
	return &SpaceTerminalKillResponse{
		OK:            true,
		TerminalID:    termID,
		Name:          termName,
		Killed:        true,
		PGID:          pgid,
		ExitCode:      exitCode,
		LeaseID:       leaseID,
		LeaseReleased: leaseReleased,
		ReleasedPorts: releasedPorts,
	}, nil
}

// ReconcileExitedLeases inspects active leases (optionally scoped to
// ownerScope), snapshots output/exit codes for any terminals whose PTY process
// has already exited, and automatically releases leases whose attached
// terminals have all exited. It returns the list of newly released lease IDs.
func (s *Service) ReconcileExitedLeases(ctx context.Context, ownerScope string) []string {
	if s == nil || s.leases == nil {
		return []string{}
	}
	active := s.leases.List(ownerScope, false)
	reclaimed := make([]string, 0)
	for _, sn := range active {
		if len(sn.TerminalIDs) == 0 {
			continue
		}
		if s.leaseHasProbingOrLiveTerminal(sn.TerminalIDs) {
			continue
		}
		// Snapshot exited terminal state BEFORE ReclaimLease triggers stopHook
		// (which deletes the PTY handle from terminal.Service).
		for _, tid := range sn.TerminalIDs {
			s.snapshotTerminalStateByID(tid)
		}
		report, err := s.leases.ReclaimLease(context.WithoutCancel(ctx), sn.LeaseID, sn.OwnerScope, "process_exited_reconcile")
		if err != nil {
			continue
		}
		s.finalizeReclaimedLeases(report.LeaseIDs)
		reclaimed = append(reclaimed, report.LeaseIDs...)
	}
	return reclaimed
}

func (s *Service) handleTerminalExited(terminalID string) {
	if s == nil || strings.TrimSpace(terminalID) == "" {
		return
	}
	s.snapshotTerminalStateByID(terminalID)
	if s.isTerminalProbing(terminalID) {
		return
	}
	s.metaMu.Lock()
	meta := s.termMeta[terminalID]
	ownerScope := ""
	termName := ""
	if meta != nil {
		ownerScope = meta.ownerScope
		termName = meta.name
	}
	s.metaMu.Unlock()

	if ownerScope != "" && termName != "" {
		s.clearNamedTerm(ownerScope, termName, terminalID)
	}
	s.ReconcileExitedLeases(context.Background(), ownerScope)
}

func (s *Service) reconcileTerminalIfExited(ctx context.Context, ownerScope, terminalID string) {
	if s == nil || s.terminals == nil {
		return
	}
	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil || term.Status() != "running" {
		s.snapshotTerminalStateByID(terminalID)
		s.ReconcileExitedLeases(ctx, ownerScope)
	}
}

func (s *Service) leaseHasProbingOrLiveTerminal(termIDs []string) bool {
	for _, tid := range termIDs {
		if s.isTerminalProbing(tid) {
			return true
		}
		if s.isTerminalAlive(tid) {
			return true
		}
	}
	return false
}

func (s *Service) hasAnyLiveTerminalOnLease(leaseID, excludeTermID string) bool {
	if s.leases == nil {
		return false
	}
	for _, sn := range s.leases.List("", false) {
		if sn.LeaseID != leaseID {
			continue
		}
		for _, tid := range sn.TerminalIDs {
			if tid == excludeTermID {
				continue
			}
			if s.isTerminalAlive(tid) {
				return true
			}
		}
	}
	return false
}

func (s *Service) isTerminalAlive(terminalID string) bool {
	if s.terminals == nil {
		return false
	}
	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil {
		return false
	}
	return term.Status() == "running"
}

func (s *Service) snapshotTerminalStateByID(terminalID string) {
	if s.terminals == nil {
		return
	}
	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil {
		return
	}
	s.snapshotTerminalOutputBeforeRemoval(terminalID, term)
}

func (s *Service) snapshotTerminalOutputBeforeRemoval(terminalID string, term *wsterm.ManagedTerminal) {
	if term == nil {
		return
	}
	var exitCode *int
	if c, ex := term.ExitCode(); ex {
		v := c
		exitCode = &v
	}
	tail := wsterm.FormatTailOutput(term.RingBuffer().Snapshot(true), MaxTerminalReadLines, s.redactor)
	pgid := max(0, term.PID())
	s.markTermMetaExited(terminalID, pgid, exitCode, tail)
}

func (s *Service) markTermMetaExited(terminalID string, pgid int, exitCode *int, tail string) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	meta, ok := s.termMeta[terminalID]
	if !ok {
		return
	}
	meta.exited = true
	if pgid > 0 {
		meta.lastPGID = pgid
	}
	if exitCode != nil {
		c := *exitCode
		meta.exitCode = &c
	}
	if tail != "" {
		meta.lastTail = tail
	}
	s.evictExitedTermMetaLocked()
}

func (s *Service) recordTermMeta(meta *workbenchTerminalMeta) {
	if meta == nil || meta.terminalID == "" {
		return
	}
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if _, exists := s.termMeta[meta.terminalID]; !exists {
		s.termOrder = append(s.termOrder, meta.terminalID)
	}
	s.termMeta[meta.terminalID] = meta
	s.evictExitedTermMetaLocked()
}

// evictExitedTermMetaLocked bounds retained terminal metadata to
// maxRetainedTermMeta by evicting only already-exited entries in FIFO order.
// Active (non-exited) terminals remain in termOrder so long-lived processes
// are never orphaned and become eligible for eviction as soon as they exit.
func (s *Service) evictExitedTermMetaLocked() {
	if len(s.termOrder) <= maxRetainedTermMeta {
		return
	}
	excess := len(s.termOrder) - maxRetainedTermMeta
	kept := s.termOrder[:0]
	for _, id := range s.termOrder {
		meta, ok := s.termMeta[id]
		if !ok {
			continue
		}
		if excess > 0 && meta.exited {
			delete(s.termMeta, id)
			excess--
			continue
		}
		kept = append(kept, id)
	}
	clear(s.termOrder[len(kept):])
	s.termOrder = kept
}

func (s *Service) beginTerminalProbe(terminalID string) {
	s.metaMu.Lock()
	s.probingTerms[terminalID]++
	s.metaMu.Unlock()
}

func (s *Service) endTerminalProbe(terminalID string) {
	s.metaMu.Lock()
	if n := s.probingTerms[terminalID]; n <= 1 {
		delete(s.probingTerms, terminalID)
	} else {
		s.probingTerms[terminalID] = n - 1
	}
	s.metaMu.Unlock()
}

func (s *Service) isTerminalProbing(terminalID string) bool {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	return s.probingTerms[terminalID] > 0
}

func (s *Service) resolveScopedTerminal(
	ownerScope, wtID, botID, terminalID string,
) (*workbenchTerminalMeta, *wsterm.ManagedTerminal, error) {
	s.metaMu.Lock()
	meta := cloneTerminalMeta(s.termMeta[terminalID])
	s.metaMu.Unlock()

	if meta != nil {
		if meta.ownerScope != ownerScope {
			return nil, nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Terminal %q belongs to another bot/session scope.", terminalID),
			)
		}
		term, _ := s.terminals.GetManagedTerminal(terminalID)
		return meta, term, nil
	}

	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, nil, err
	}
	effWTID := wtID
	if effWTID == "" {
		effWTID = "botws_" + botID
	}
	if term.WorktreeID() != effWTID {
		return nil, nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Terminal %q belongs to another worktree scope.", terminalID),
		)
	}
	return nil, term, nil
}

func cloneTerminalMeta(src *workbenchTerminalMeta) *workbenchTerminalMeta {
	if src == nil {
		return nil
	}
	cp := *src
	cp.declaredPorts = append([]int(nil), src.declaredPorts...)
	if src.exitCode != nil {
		c := *src.exitCode
		cp.exitCode = &c
	}
	return &cp
}

func (s *Service) buildTerminalViewsForIDs(ctx context.Context, termIDs []string) []TerminalView {
	out := make([]TerminalView, 0, len(termIDs))
	for _, tid := range termIDs {
		s.metaMu.Lock()
		meta := cloneTerminalMeta(s.termMeta[tid])
		s.metaMu.Unlock()
		var term *wsterm.ManagedTerminal
		if s.terminals != nil {
			term, _ = s.terminals.GetManagedTerminal(tid)
		}
		out = append(out, s.buildTerminalView(ctx, tid, meta, term))
	}
	return out
}

func (s *Service) listScopeTerminalViews(ctx context.Context, ownerScope string) []TerminalView {
	s.metaMu.Lock()
	metas := make([]*workbenchTerminalMeta, 0, len(s.termMeta))
	for _, m := range s.termMeta {
		if m.ownerScope == ownerScope {
			metas = append(metas, cloneTerminalMeta(m))
		}
	}
	s.metaMu.Unlock()

	sort.Slice(metas, func(i, j int) bool {
		if metas[i].startedAt != metas[j].startedAt {
			return metas[i].startedAt < metas[j].startedAt
		}
		return metas[i].terminalID < metas[j].terminalID
	})
	out := make([]TerminalView, 0, len(metas))
	for _, m := range metas {
		var term *wsterm.ManagedTerminal
		if s.terminals != nil {
			term, _ = s.terminals.GetManagedTerminal(m.terminalID)
		}
		out = append(out, s.buildTerminalView(ctx, m.terminalID, m, term))
	}
	return out
}

func (s *Service) buildTerminalView(
	ctx context.Context,
	terminalID string,
	meta *workbenchTerminalMeta,
	term *wsterm.ManagedTerminal,
) TerminalView {
	view := TerminalView{
		TerminalID: terminalID,
		Ports:      []int{},
	}
	if meta != nil {
		view.Name = meta.name
		view.Cmd = meta.cmd
		view.LeaseID = meta.leaseID
		view.StartedAt = meta.startedAt
		view.PGID = meta.lastPGID
		if meta.exitCode != nil {
			c := *meta.exitCode
			view.ExitCode = &c
		}
	}
	if term != nil {
		snap := term.Snapshot(ctx)
		if view.Name == "" {
			view.Name = snap.Title
		}
		if view.Cmd == "" {
			view.Cmd = term.Command()
		}
		if view.StartedAt == "" {
			view.StartedAt = snap.CreatedAt
		}
		view.Alive = snap.Status == "running"
		if snap.PGID > 0 {
			view.PGID = snap.PGID
		}
		if snap.ExitCode != nil {
			c := *snap.ExitCode
			view.ExitCode = &c
		}
		if view.Alive {
			view.Ports = s.scanTerminalListeningPorts(ctx, term)
		}
	}
	if view.Ports == nil {
		view.Ports = []int{}
	}
	return view
}

func (s *Service) scanTerminalListeningPorts(ctx context.Context, term *wsterm.ManagedTerminal) []int {
	if s.portScanner == nil || term == nil || term.Status() != "running" || term.PID() <= 0 {
		return []int{}
	}
	tid := term.ID()
	items := s.portScanner.ScanPIDListeningPorts(ctx, []wsterm.RootPIDEntry{
		{TerminalID: &tid, PID: term.PID()},
	})
	return uniqueSortedPortNumbers(items)
}

func (s *Service) scanTerminalCandidatePorts(
	ctx context.Context,
	term *wsterm.ManagedTerminal,
	meta *workbenchTerminalMeta,
) []int {
	portSet := make(map[int]struct{})
	for _, p := range s.scanTerminalListeningPorts(ctx, term) {
		portSet[p] = struct{}{}
	}
	// Fallback for environments without lsof where wait_port was listening
	// immediately prior to termination.
	if len(portSet) == 0 && meta != nil {
		for _, dp := range meta.declaredPorts {
			if dp > 0 && probeLoopbackTCP(ctx, dp) {
				portSet[dp] = struct{}{}
			}
		}
	}
	return sortedIntSet(portSet)
}

func (s *Service) findLeasesByID(leaseID string) []proc.LeaseSnapshot {
	if s.leases == nil {
		return nil
	}
	for _, sn := range s.leases.List("", false) {
		if sn.LeaseID == leaseID {
			return []proc.LeaseSnapshot{sn}
		}
	}
	return nil
}

func (s *Service) countBrowserTabsForLeases(leases []proc.LeaseSnapshot) int {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	total := 0
	for _, sn := range leases {
		total += s.browserTabs[sn.LeaseID]
	}
	return total
}

func (s *Service) scanLeasesListeningPorts(ctx context.Context, leases []proc.LeaseSnapshot) []int {
	roots := make([]wsterm.RootPIDEntry, 0, len(leases))
	declared := make(map[int]struct{})
	seenPID := make(map[int]struct{})

	for _, sn := range leases {
		for _, tid := range sn.TerminalIDs {
			s.metaMu.Lock()
			meta := cloneTerminalMeta(s.termMeta[tid])
			s.metaMu.Unlock()
			if meta != nil {
				for _, dp := range meta.declaredPorts {
					if dp > 0 {
						declared[dp] = struct{}{}
					}
				}
			}
			if s.terminals == nil {
				continue
			}
			term, err := s.terminals.GetManagedTerminal(tid)
			if err != nil || term.Status() != "running" || term.PID() <= 0 {
				continue
			}
			if _, dup := seenPID[term.PID()]; dup {
				continue
			}
			seenPID[term.PID()] = struct{}{}
			idCopy := tid
			roots = append(roots, wsterm.RootPIDEntry{TerminalID: &idCopy, PID: term.PID()})
		}
	}

	portSet := make(map[int]struct{})
	if s.portScanner != nil && len(roots) > 0 {
		for _, item := range s.portScanner.ScanPIDListeningPorts(ctx, roots) {
			if item.Port > 0 {
				portSet[item.Port] = struct{}{}
			}
		}
	}
	if len(portSet) == 0 && len(declared) > 0 {
		for dp := range declared {
			if probeLoopbackTCP(ctx, dp) {
				portSet[dp] = struct{}{}
			}
		}
	}
	return sortedIntSet(portSet)
}

func (s *Service) verifyReleasedPorts(ctx context.Context, prePorts []int) []int {
	if len(prePorts) == 0 {
		return []int{}
	}
	deadline := time.Now().Add(400 * time.Millisecond)
	remaining := append([]int(nil), prePorts...)
	released := make(map[int]struct{}, len(prePorts))

	for len(remaining) > 0 {
		stillOpen := remaining[:0]
		for _, p := range remaining {
			if !probeLoopbackTCP(ctx, p) {
				released[p] = struct{}{}
			} else {
				stillOpen = append(stillOpen, p)
			}
		}
		remaining = stillOpen
		if len(remaining) == 0 || time.Now().After(deadline) {
			break
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return sortedIntSet(released)
		case <-timer.C:
		}
	}
	return sortedIntSet(released)
}

func (s *Service) buildSpaceCleanupReport(
	ctx context.Context,
	raw proc.CleanupReport,
	closedTabs int,
	prePorts []int,
	prunedExited int,
) SpaceCleanupReport {
	cleanedLeases := make([]string, 0, len(raw.LeaseIDs))
	cleanedLeases = append(cleanedLeases, raw.LeaseIDs...)

	terminatedTerminals := make([]string, 0, len(raw.Verdicts))
	errs := make([]string, 0)
	for _, v := range raw.Verdicts {
		if v.Stopped && v.TerminalID != "" {
			terminatedTerminals = append(terminatedTerminals, v.TerminalID)
		}
		if v.Err != nil {
			errs = append(errs, v.Err.Error())
		}
	}
	slices.Sort(terminatedTerminals)

	releasedPorts := s.verifyReleasedPorts(ctx, prePorts)
	return SpaceCleanupReport{
		CleanedLeases:         cleanedLeases,
		TerminatedTerminals:   terminatedTerminals,
		PrunedExitedTerminals: prunedExited,
		ClosedTabs:            closedTabs,
		ReleasedPorts:         releasedPorts,
		Errors:                errs,
		Reason:                raw.Reason,
		StoppedCount:          raw.StoppedCount,
		FailedCount:           raw.FailedCount,
	}
}

func commandOKFromExitCode(exitCode *int) *bool {
	if exitCode == nil {
		return nil
	}
	ok := *exitCode == 0
	return &ok
}

// activeLeaseProtectedSet returns the lease IDs and terminal IDs currently
// attached to active (unreleased) leases in ownerScope so pruning exited
// historical terminals never strips metadata or PTY records still referenced
// by another live lease (for example, during single-lease Cleanup).
func (s *Service) activeLeaseProtectedSet(ownerScope string) (map[string]struct{}, map[string]struct{}) {
	activeLeases := make(map[string]struct{})
	activeTerms := make(map[string]struct{})
	if s.leases == nil {
		return activeLeases, activeTerms
	}
	for _, sn := range s.leases.List(ownerScope, false) {
		if sn.LeaseID != "" {
			activeLeases[sn.LeaseID] = struct{}{}
		}
		for _, tid := range sn.TerminalIDs {
			if tid != "" {
				activeTerms[tid] = struct{}{}
			}
		}
	}
	return activeLeases, activeTerms
}

func isProtectedByActiveLease(
	tid string,
	meta *workbenchTerminalMeta,
	activeLeases, activeTerms map[string]struct{},
) bool {
	if _, pinned := activeTerms[tid]; pinned {
		return true
	}
	if meta != nil && meta.leaseID != "" {
		if _, alive := activeLeases[meta.leaseID]; alive {
			return true
		}
	}
	return false
}

// pruneExitedTerminals removes exited (alive=false, non-probing) terminal
// records belonging to ownerScope that are NOT referenced by any still-active
// lease from both the workbench metadata registry and the underlying terminal
// service, returning the number of pruned records.
func (s *Service) pruneExitedTerminals(ownerScope string) int {
	activeLeases, activeTerms := s.activeLeaseProtectedSet(ownerScope)

	s.metaMu.Lock()
	candidates := make([]string, 0)
	for tid, meta := range s.termMeta {
		if meta.ownerScope == ownerScope && s.probingTerms[tid] == 0 &&
			!isProtectedByActiveLease(tid, meta, activeLeases, activeTerms) {
			candidates = append(candidates, tid)
		}
	}
	s.metaMu.Unlock()

	deadSet := make(map[string]struct{}, len(candidates))
	for _, tid := range candidates {
		if !s.isTerminalAlive(tid) {
			deadSet[tid] = struct{}{}
		}
	}
	if len(deadSet) == 0 {
		return 0
	}

	// Re-snapshot active leases right before deletion so a lease created or
	// extended concurrently while probing liveness is never stripped.
	activeLeases, activeTerms = s.activeLeaseProtectedSet(ownerScope)

	s.metaMu.Lock()
	prunedIDs := make([]string, 0, len(deadSet))
	for tid := range deadSet {
		meta, exists := s.termMeta[tid]
		if !exists || meta.ownerScope != ownerScope || s.probingTerms[tid] > 0 ||
			isProtectedByActiveLease(tid, meta, activeLeases, activeTerms) {
			continue
		}
		delete(s.termMeta, tid)
		if meta.name != "" {
			key := ownerScope + "::" + meta.name
			if cur, ok := s.namedTerms[key]; ok && cur.terminalID == tid {
				delete(s.namedTerms, key)
			}
		}
		prunedIDs = append(prunedIDs, tid)
	}
	if len(prunedIDs) > 0 {
		prunedSet := make(map[string]struct{}, len(prunedIDs))
		for _, tid := range prunedIDs {
			prunedSet[tid] = struct{}{}
		}
		keptOrder := s.termOrder[:0]
		for _, tid := range s.termOrder {
			if _, removed := prunedSet[tid]; !removed {
				keptOrder = append(keptOrder, tid)
			}
		}
		s.termOrder = keptOrder
	}
	s.metaMu.Unlock()

	if s.terminals != nil && len(prunedIDs) > 0 {
		s.terminals.PruneExitedByIDs(prunedIDs)
	}
	return len(prunedIDs)
}

func (s *Service) trackOpenedOrigin(ownerScope, leaseID, safeURL string, reuseOrigin bool) bool {
	originKey := extractOriginKey(safeURL)
	if originKey == "" {
		return false
	}
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	origins := s.openedOrigins[ownerScope]
	if origins == nil {
		origins = make(map[string]struct{})
		s.openedOrigins[ownerScope] = origins
	}
	_, alreadyOpen := origins[originKey]
	origins[originKey] = struct{}{}
	if leaseID != "" {
		s.leaseOrigins[leaseID] = append(s.leaseOrigins[leaseID], scopedOrigin{
			ownerScope: ownerScope,
			originKey:  originKey,
		})
	}
	return reuseOrigin && alreadyOpen
}

func extractOriginKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "http" || scheme == "https" {
		if u.Host == "" {
			return ""
		}
		return scheme + "://" + strings.ToLower(u.Host)
	}
	if scheme == "file" {
		return u.String()
	}
	return ""
}

func validateTerminalWaitParams(
	req SpaceTerminalWaitRequest,
) (waitHTTPURL string, waitRe *regexp.Regexp, timeout time.Duration, err error) {
	if req.Lines < 0 {
		return "", nil, 0, errno.ValidationError.WithMessage("lines must be >= 0.")
	}
	if req.WaitExit && (req.WaitPort != nil || strings.TrimSpace(req.WaitHTTP) != "") {
		return "", nil, 0, errno.ValidationError.WithMessage(
			"wait_exit cannot be combined with wait_port or wait_http.",
		)
	}
	if req.WaitPort != nil && (*req.WaitPort < 1 || *req.WaitPort > 65535) {
		return "", nil, 0, errno.ValidationError.WithMessage("wait_port must be between 1 and 65535.")
	}
	waitHTTPURL, err = resolveProbeHTTPURL(req.WaitHTTP, req.WaitPort)
	if err != nil {
		return "", nil, 0, err
	}
	if req.WaitPattern != "" {
		waitRe, err = regexp.Compile(req.WaitPattern)
		if err != nil {
			return "", nil, 0, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid wait_pattern regex: %v", err))
		}
	}
	timeout = req.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 300*time.Second {
		return "", nil, 0, errno.ValidationError.WithMessage("timeout must be <= 300s.")
	}
	return waitHTTPURL, waitRe, timeout, nil
}

func uniqueSortedPortNumbers(items []wsports.ListeningPort) []int {
	if len(items) == 0 {
		return []int{}
	}
	set := make(map[int]struct{}, len(items))
	for _, it := range items {
		if it.Port > 0 {
			set[it.Port] = struct{}{}
		}
	}
	return sortedIntSet(set)
}

func sortedIntSet(set map[int]struct{}) []int {
	if len(set) == 0 {
		return []int{}
	}
	out := make([]int, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
