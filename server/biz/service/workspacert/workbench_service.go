package workspacert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/pty"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)

// WorkbenchServiceConfig configures WorkbenchService dependencies and timings.
type WorkbenchServiceConfig struct {
	DB               *dal.DBPair
	ElloHome         string
	ScratchBaseDir   string
	Terminals        *TerminalService
	Leases           *proc.LeaseManager
	SessionPublisher SessionEventPublisher
	Redactor         *eventbus.SecretRedactor
	AckWaitTimeout   time.Duration
	ProbeInterval    time.Duration
	HTTPClient       *http.Client
	ShellResolver    func(requestedShell, configDefault string) (string, error)
}

type reusableTerminalRef struct {
	leaseID    string
	terminalID string
	name       string
}

// WorkbenchService orchestrates the 7 Workbench endpoints (POST /v1/workbench/ack
// HTTP-159 and /internal/v1/workbench/* INTERNAL-027..032) with strict caller
// scope isolation, real TCP/HTTP/regex readiness probing, atomic stage rollback,
// and 4-level process-tree leases.
type WorkbenchService struct {
	db            *dal.DBPair
	elloHome      string
	scratchBase   string
	terminals     *TerminalService
	leases        *proc.LeaseManager
	sessionPub    SessionEventPublisher
	redactor      *eventbus.SecretRedactor
	ackWait       time.Duration
	probeInterval time.Duration
	httpClient    *http.Client
	shellResolver func(requestedShell, configDefault string) (string, error)
	cmdSeq        atomic.Uint64

	ackMu      sync.Mutex
	ackWaiters map[string]chan WorkbenchAckRecord
	ackHistory map[string]WorkbenchAckRecord
	ackOrder   []string

	metaMu      sync.Mutex
	browserTabs map[string]int
	namedTerms  map[string]reusableTerminalRef // key: scopeKey + "::" + name
}

// NewWorkbenchService creates a WorkbenchService with safe production defaults.
func NewWorkbenchService(cfg WorkbenchServiceConfig) *WorkbenchService {
	elloHome := strings.TrimSpace(cfg.ElloHome)
	if elloHome == "" {
		if h, err := os.UserHomeDir(); err == nil {
			elloHome = filepath.Join(h, ".ello")
		}
	}
	if realHome, err := workspace.CanonicalizePath(elloHome); err == nil {
		elloHome = realHome
	}
	scratchBase := strings.TrimSpace(cfg.ScratchBaseDir)
	if scratchBase == "" {
		scratchBase = filepath.Join(elloHome, "chat-scratch")
	}
	leases := cfg.Leases
	if leases == nil {
		leases = proc.NewLeaseManager()
	}
	ackWait := cfg.AckWaitTimeout
	if ackWait == 0 {
		ackWait = DefaultAckWaitTimeout
	}
	probeInt := cfg.ProbeInterval
	if probeInt <= 0 {
		probeInt = DefaultWorkbenchProbeInterval
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				Proxy: nil,
			},
		}
	}
	shellResolver := cfg.ShellResolver
	if shellResolver == nil {
		shellResolver = ResolveShell
	}
	return &WorkbenchService{
		db:            cfg.DB,
		elloHome:      elloHome,
		scratchBase:   scratchBase,
		terminals:     cfg.Terminals,
		leases:        leases,
		sessionPub:    cfg.SessionPublisher,
		redactor:      cfg.Redactor,
		ackWait:       ackWait,
		probeInterval: probeInt,
		httpClient:    client,
		shellResolver: shellResolver,
		ackWaiters:    make(map[string]chan WorkbenchAckRecord),
		ackHistory:    make(map[string]WorkbenchAckRecord),
		browserTabs:   make(map[string]int),
		namedTerms:    make(map[string]reusableTerminalRef),
	}
}

// LeaseManager returns the underlying 4-level proc.LeaseManager.
func (s *WorkbenchService) LeaseManager() *proc.LeaseManager {
	return s.leases
}

// ScratchDirFor returns the isolated scratch directory path for sessionID.
func (s *WorkbenchService) ScratchDirFor(sessionID string) string {
	return filepath.Join(s.scratchBase, sessionID)
}

func workbenchOwnerScope(botID, sessionID string) string {
	return botID + ":" + sessionID
}

// RecordAck records a frontend layout confirmation from POST /v1/workbench/ack (HTTP-159)
// and wakes any in-flight command waiter immediately.
func (s *WorkbenchService) RecordAck(commandID, status string, detail *string) (WorkbenchAckRecord, error) {
	cleaned := strings.TrimSpace(commandID)
	if cleaned == "" || len(cleaned) > 128 {
		return WorkbenchAckRecord{}, errno.ValidationError.WithMessage("command_id must be between 1 and 128 characters.")
	}
	if status != "layout_applied" && status != "ignored" && status != "failed" {
		return WorkbenchAckRecord{}, errno.ValidationError.WithMessage("Invalid workbench ack status.")
	}
	rec := WorkbenchAckRecord{CommandID: cleaned, Status: status, Detail: detail}

	s.ackMu.Lock()
	if _, exists := s.ackHistory[cleaned]; !exists {
		s.ackOrder = append(s.ackOrder, cleaned)
	}
	s.ackHistory[cleaned] = rec
	for len(s.ackOrder) > MaxAckHistory {
		oldest := s.ackOrder[0]
		s.ackOrder = s.ackOrder[1:]
		delete(s.ackHistory, oldest)
	}
	waiter, hasWaiter := s.ackWaiters[cleaned]
	if hasWaiter {
		delete(s.ackWaiters, cleaned)
	}
	s.ackMu.Unlock()

	if hasWaiter {
		select {
		case waiter <- rec:
		default:
		}
		close(waiter)
	}
	return rec, nil
}

// TerminalRun starts or reuses a managed PTY terminal, attaches a 4-level lease,
// emits workbench.command, and verifies TCP/HTTP/regex readiness (INTERNAL-032).
func (s *WorkbenchService) TerminalRun(
	ctx context.Context,
	caller WorkbenchCallerScope,
	req SpaceTerminalRunRequest,
) (*SpaceTerminalRunResponse, error) {
	if s.terminals == nil {
		return nil, errno.ServiceUnavailable.WithMessage("TerminalService is not configured.")
	}
	if strings.TrimSpace(req.Cmd) == "" {
		return nil, errno.ValidationError.WithMessage("cmd must not be empty.")
	}
	wtID, wtRoot, botName, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	waitHTTPURL, waitRe, timeout, leaseLevel, err := validateTerminalRunProbeParams(req)
	if err != nil {
		return nil, err
	}

	termName := strings.TrimSpace(req.Name)
	if termName == "" {
		firstLine := strings.Split(strings.TrimSpace(req.Cmd), "\n")[0]
		if len(firstLine) > 40 {
			firstLine = firstLine[:40]
		}
		termName = firstLine
	}
	pane := paneForSplit(req.Split)
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)

	termID, pgid, leaseSnap, reused, err := s.acquireOrSpawnWorkbenchTerminal(
		ctx, caller, ownerScope, wtID, wtRoot, termName, leaseLevel, req,
	)
	if err != nil {
		return nil, err
	}

	cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, map[string]any{
		"action":      "open_tab",
		"bot_id":      caller.BotID,
		"bot_name":    botName,
		"tab_kind":    "terminal",
		"pane":        pane,
		"focus":       req.Focus,
		"terminal_id": termID,
		"lease_id":    leaseSnap.LeaseID,
		"title":       termName,
	})

	probeOut, probeErr := s.waitForProbes(ctx, termID, req.WaitPort, waitHTTPURL, waitRe, timeout)
	if probeErr != nil {
		if !reused {
			report, _ := s.leases.ReclaimLease(context.WithoutCancel(ctx), leaseSnap.LeaseID, ownerScope, "probe_failed_rollback")
			s.clearNamedTerm(ownerScope, termName, termID)
			var eno errno.ErrNo
			if errors.As(probeErr, &eno) {
				details := map[string]string{
					"terminal_id":             termID,
					"rolled_back":             "true",
					"rollback_stopped_count":  strconv.Itoa(report.StoppedCount),
					"rollback_failed_count":   strconv.Itoa(report.FailedCount),
				}
				for k, v := range eno.Details {
					details[k] = v
				}
				return nil, eno.WithDetails(details)
			}
		}
		return nil, probeErr
	}

	return &SpaceTerminalRunResponse{
		OK:             true,
		TerminalID:     termID,
		PGID:           pgid,
		Name:           termName,
		Reused:         reused,
		LeaseID:        leaseSnap.LeaseID,
		LeaseLevel:     leaseSnap.Level,
		ReadyMS:        probeOut.readyMS,
		Port:           probeOut.port,
		HTTPStatus:     probeOut.httpStatus,
		MatchedPattern: probeOut.matchedPattern,
		CommandID:      &cmdID,
		AckStatus:      ackStatus,
	}, nil
}

func validateTerminalRunProbeParams(
	req SpaceTerminalRunRequest,
) (waitHTTPURL string, waitRe *regexp.Regexp, timeout time.Duration, level proc.LeaseLevel, err error) {
	if req.WaitPort != nil && (*req.WaitPort < 1 || *req.WaitPort > 65535) {
		return "", nil, 0, "", errno.ValidationError.WithMessage("wait_port must be between 1 and 65535.")
	}
	waitHTTPURL, err = resolveProbeHTTPURL(req.WaitHTTP, req.WaitPort)
	if err != nil {
		return "", nil, 0, "", err
	}
	if req.WaitPattern != "" {
		waitRe, err = regexp.Compile(req.WaitPattern)
		if err != nil {
			return "", nil, 0, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid wait_pattern regex: %v", err))
		}
	}
	timeout = req.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 300*time.Second {
		return "", nil, 0, "", errno.ValidationError.WithMessage("timeout must be <= 300s.")
	}
	level = req.Lease
	if level == "" {
		level = proc.LeaseLevelRun
	}
	if !level.Valid() {
		return "", nil, 0, "", errno.ValidationError.WithMessage("Invalid lease level.")
	}
	return waitHTTPURL, waitRe, timeout, level, nil
}

func (s *WorkbenchService) tryReuseWorkbenchTerminal(
	ctx context.Context,
	caller WorkbenchCallerScope,
	ownerScope, termName string,
	leaseLevel proc.LeaseLevel,
	itemID string,
) (string, int, proc.LeaseSnapshot, bool) {
	ref, ok := s.findReusableTerminal(ownerScope, termName)
	if !ok {
		return "", 0, proc.LeaseSnapshot{}, false
	}
	snap, err := s.terminals.GetTerminal(ctx, ref.terminalID)
	if err != nil || snap.Status != "running" {
		return "", 0, proc.LeaseSnapshot{}, false
	}
	ls, err := s.leases.CreateOrReuse(proc.LeaseSpec{
		LeaseID:    ref.leaseID,
		Level:      leaseLevel,
		OwnerScope: ownerScope,
		SessionID:  caller.SessionID,
		RunID:      caller.RunID,
		ItemID:     itemID,
	})
	if err != nil {
		return "", 0, proc.LeaseSnapshot{}, false
	}
	return ref.terminalID, snap.PGID, ls, true
}

func (s *WorkbenchService) acquireOrSpawnWorkbenchTerminal(
	ctx context.Context,
	caller WorkbenchCallerScope,
	ownerScope, wtID, wtRoot, termName string,
	leaseLevel proc.LeaseLevel,
	req SpaceTerminalRunRequest,
) (string, int, proc.LeaseSnapshot, bool, error) {
	if req.Reuse {
		if tid, pgid, ls, ok := s.tryReuseWorkbenchTerminal(ctx, caller, ownerScope, termName, leaseLevel, req.ItemID); ok {
			return tid, pgid, ls, true, nil
		}
	}

	leaseCreated := !s.hasActiveLease(ownerScope, req.LeaseID)
	leaseSnap, err := s.leases.CreateOrReuse(proc.LeaseSpec{
		LeaseID:    req.LeaseID,
		Level:      leaseLevel,
		OwnerScope: ownerScope,
		SessionID:  caller.SessionID,
		RunID:      caller.RunID,
		ItemID:     req.ItemID,
	})
	if err != nil {
		if errors.Is(err, proc.ErrLeaseScopeForbidden) {
			return "", 0, proc.LeaseSnapshot{}, false, errno.WorkbenchScopeForbidden.WithMessage(err.Error())
		}
		return "", 0, proc.LeaseSnapshot{}, false, errno.ValidationError.WithMessage(err.Error())
	}
	createdLeaseID := leaseSnap.LeaseID
	committed := false
	defer func() {
		if !committed && leaseCreated {
			_, _ = s.leases.ReclaimLease(context.WithoutCancel(ctx), createdLeaseID, ownerScope, "terminal_spawn_rollback")
		}
	}()

	effWTID := wtID
	if effWTID == "" {
		effWTID = "botws_" + caller.BotID
	}
	resolvedShell, err := s.shellResolver("", s.terminals.DefaultShell())
	if err != nil {
		return "", 0, proc.LeaseSnapshot{}, false, err
	}
	cmdArgs := BuildShellCommandArgs(resolvedShell, req.Cmd)
	snap, err := s.terminals.CreateTerminal(ctx, CreateTerminalInput{
		WorktreeID:   effWTID,
		WorktreePath: wtRoot,
		Cwd:          req.Cwd,
		Shell:        resolvedShell,
		Args:         cmdArgs,
		Title:        termName,
	})
	if err != nil {
		return "", 0, proc.LeaseSnapshot{}, false, err
	}
	var ports []int
	if req.WaitPort != nil {
		ports = []int{*req.WaitPort}
	}
	if err := s.attachWorkbenchTerminalLease(createdLeaseID, termName, snap, ports); err != nil {
		_, _ = s.terminals.DeleteTerminal(context.WithoutCancel(ctx), snap.ID)
		return "", 0, proc.LeaseSnapshot{}, false, err
	}
	s.recordNamedTerm(ownerScope, termName, createdLeaseID, snap.ID)
	committed = true
	return snap.ID, snap.PGID, leaseSnap, false, nil
}

func (s *WorkbenchService) hasActiveLease(ownerScope, leaseID string) bool {
	if leaseID == "" {
		return false
	}
	for _, existing := range s.leases.List(ownerScope, false) {
		if existing.LeaseID == leaseID {
			return true
		}
	}
	return false
}

// attachWorkbenchTerminalLease binds a spawned PTY terminal to its lease. If
// the child process exits before or during TreeGuard attachment (e.g.
// syscall.ESRCH or os.ErrProcessDone), it degrades to PID=0 attachment so
// TerminalRun flows into waitForProbes and reports a structured
// WorkbenchProbeFailed with redacted tail_output, exit_code, and rollback.
func (s *WorkbenchService) attachWorkbenchTerminalLease(
	leaseID, termName string,
	snap *TerminalSnapshot,
	ports []int,
) error {
	createdTermID := snap.ID
	stopHook := func(stopCtx context.Context) error {
		_, _ = s.terminals.DeleteTerminal(stopCtx, createdTermID)
		return nil
	}
	attachPID := snap.PID
	if snap.Status != "running" || attachPID <= 1 || attachPID == os.Getpid() {
		attachPID = 0
	}
	_, err := s.leases.AttachTerminal(leaseID, proc.TerminalAttachment{
		TerminalID: createdTermID,
		Name:       termName,
		PID:        attachPID,
		Ports:      ports,
		StopHook:   stopHook,
	})
	if err == nil || attachPID == 0 {
		return err
	}
	if !s.isPrematureAttachExit(createdTermID, attachPID, err) {
		return err
	}
	_, err = s.leases.AttachTerminal(leaseID, proc.TerminalAttachment{
		TerminalID: createdTermID,
		Name:       termName,
		PID:        0,
		Ports:      ports,
		StopHook:   stopHook,
	})
	return err
}

func (s *WorkbenchService) isPrematureAttachExit(terminalID string, pid int, attachErr error) bool {
	if errors.Is(attachErr, proc.ErrLeaseNotFound) ||
		errors.Is(attachErr, proc.ErrLeaseReleased) ||
		errors.Is(attachErr, proc.ErrLeaseScopeForbidden) {
		return false
	}
	if errors.Is(attachErr, syscall.ESRCH) || errors.Is(attachErr, os.ErrProcessDone) {
		return true
	}
	if term, err := s.terminals.GetManagedTerminal(terminalID); err == nil && term.Status() != "running" {
		return true
	}
	return pid > 0 && !proc.IsProcessAlive(pid)
}

// BrowserOpen validates a browser URL (http(s) or bound-worktree local .html)
// and emits a workbench.command open_tab event (INTERNAL-027).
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

	payload := map[string]any{
		"action":       "open_tab",
		"bot_id":       caller.BotID,
		"bot_name":     botName,
		"tab_kind":     "browser",
		"pane":         pane,
		"focus":        req.Focus,
		"url":          safeURL,
		"reuse_origin": req.ReuseOrigin,
	}
	if leaseIDPtr != nil {
		payload["lease_id"] = *leaseIDPtr
	}
	if req.Title != "" {
		payload["title"] = req.Title
	}
	if req.Summary != "" {
		payload["summary"] = req.Summary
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
// workbench.command open_tab event (unlined HTML opens as tab_kind="browser") (INTERNAL-029).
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
		cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, map[string]any{
			"action":   "open_tab",
			"bot_id":   caller.BotID,
			"bot_name": botName,
			"tab_kind": "browser",
			"pane":     pane,
			"focus":    req.Focus,
			"url":      fileURI,
			"title":    title,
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
	payload := map[string]any{
		"action":    "open_tab",
		"bot_id":    caller.BotID,
		"bot_name":  botName,
		"tab_kind":  "file",
		"pane":      pane,
		"focus":     req.Focus,
		"file_path": displayPath,
		"view_mode": mode,
		"title":     title,
	}
	if req.Line != nil {
		payload["line"] = *req.Line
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
// newly created lease (INTERNAL-031).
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

// ListSpace returns all active leases belonging to caller's (bot_id, session_id) scope (INTERNAL-030).
func (s *WorkbenchService) ListSpace(
	ctx context.Context,
	caller WorkbenchCallerScope,
	requestedBotID, requestedSessionID string,
) (*SpaceListResponse, error) {
	wtID, _, _, err := s.assertCallerScope(ctx, caller, requestedBotID, requestedSessionID, "")
	if err != nil {
		return nil, err
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	snaps := s.leases.List(ownerScope, false)

	s.metaMu.Lock()
	views := make([]WorkbenchLeaseView, 0, len(snaps))
	for _, sn := range snaps {
		views = append(views, WorkbenchLeaseView{
			LeaseID:     sn.LeaseID,
			Level:       sn.Level,
			BotID:       caller.BotID,
			SessionID:   caller.SessionID,
			RunID:       sn.RunID,
			ItemID:      sn.ItemID,
			TerminalIDs: sn.TerminalIDs,
			BrowserTabs: s.browserTabs[sn.LeaseID],
			Released:    sn.Released,
		})
	}
	s.metaMu.Unlock()

	var wtPtr *string
	if wtID != "" {
		wtPtr = &wtID
	}
	return &SpaceListResponse{
		OK:         true,
		BotID:      caller.BotID,
		SessionID:  caller.SessionID,
		WorktreeID: wtPtr,
		Leases:     views,
	}, nil
}

// Cleanup reclaims either a specific lease_id or all leases owned by caller's
// (bot_id, session_id) scope, enforcing 403 on cross-scope access (INTERNAL-028).
func (s *WorkbenchService) Cleanup(
	ctx context.Context,
	caller WorkbenchCallerScope,
	req SpaceCleanupRequest,
) (*SpaceCleanupResponse, error) {
	if _, _, _, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, ""); err != nil {
		return nil, err
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	if strings.TrimSpace(req.LeaseID) != "" {
		report, err := s.leases.ReclaimLease(ctx, req.LeaseID, ownerScope, "cli_cleanup_lease")
		if err != nil {
			if errors.Is(err, proc.ErrLeaseScopeForbidden) {
				return nil, errno.WorkbenchScopeForbidden.WithMessage(err.Error())
			}
			if errors.Is(err, proc.ErrLeaseNotFound) {
				return nil, errno.ResourceNotFound.WithMessage("Lease not found.").
					WithDetails(map[string]string{"entity": "lease", "entity_id": req.LeaseID})
			}
			return nil, err
		}
		return &SpaceCleanupResponse{OK: true, Report: report}, nil
	}
	if req.AllOwned {
		report := s.leases.ReclaimAllOwned(ctx, ownerScope, "cli_cleanup_all_owned")
		return &SpaceCleanupResponse{OK: true, Report: report}, nil
	}
	return nil, errno.ValidationError.WithMessage("Specify lease_id or all_owned=true.")
}

func (s *WorkbenchService) assertCallerScope(
	ctx context.Context,
	caller WorkbenchCallerScope,
	reqBotID, reqSessionID, reqWorktreeID string,
) (wtID, wtRoot, botName string, err error) {
	if err := assertExplicitCallerIDs(caller, reqBotID, reqSessionID); err != nil {
		return "", "", "", err
	}
	wtID, rawWTPath, botName, err := s.lookupCallerScopeRows(ctx, caller, reqWorktreeID)
	if err != nil {
		return "", "", "", err
	}
	return wtID, s.resolveCallerWorkspaceRoot(caller.BotID, rawWTPath), botName, nil
}

func assertExplicitCallerIDs(caller WorkbenchCallerScope, reqBotID, reqSessionID string) error {
	if b := strings.TrimSpace(reqBotID); b != "" && b != caller.BotID {
		return errno.WorkbenchScopeForbidden.WithMessage(
			fmt.Sprintf("Cannot control bot %q from run scope bound to %q.", reqBotID, caller.BotID),
		)
	}
	if sid := strings.TrimSpace(reqSessionID); sid != "" && sid != caller.SessionID {
		return errno.WorkbenchScopeForbidden.WithMessage(
			fmt.Sprintf("Cannot control session %q from run scope bound to %q.", reqSessionID, caller.SessionID),
		)
	}
	return nil
}

func (s *WorkbenchService) lookupCallerScopeRows(
	ctx context.Context,
	caller WorkbenchCallerScope,
	reqWorktreeID string,
) (wtID, rawWTPath, botName string, err error) {
	botName = caller.BotID
	effWTID := caller.WorktreeID
	if s.db == nil {
		return effWTID, "", botName, assertWorktreeScopeMatch(effWTID, reqWorktreeID)
	}
	sessQ := s.db.ReaderQuery.Session
	if sessRow, sErr := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(caller.SessionID)).First(); sErr == nil {
		if sessRow.BotID != caller.BotID {
			return "", "", "", errno.WorkbenchScopeForbidden.WithMessage(
				"Authenticated session does not belong to authenticated bot.",
			)
		}
		if effWTID == "" && sessRow.WorktreeID != nil {
			effWTID = *sessRow.WorktreeID
		}
	}
	botQ := s.db.ReaderQuery.Bot
	if botRow, bErr := botQ.WithContext(ctx).Where(botQ.ID.Eq(caller.BotID)).First(); bErr == nil && botRow.Name != "" {
		botName = botRow.Name
	}
	if err := assertWorktreeScopeMatch(effWTID, reqWorktreeID); err != nil {
		return "", "", "", err
	}
	if effWTID != "" {
		wtQ := s.db.ReaderQuery.Worktree
		if wtRow, wErr := wtQ.WithContext(ctx).Where(wtQ.ID.Eq(effWTID)).First(); wErr == nil && wtRow.Path != "" {
			return wtRow.ID, wtRow.Path, botName, nil
		}
	}
	return effWTID, "", botName, nil
}

func (s *WorkbenchService) resolveCallerWorkspaceRoot(botID, rawWTPath string) string {
	if rawWTPath != "" {
		if realWT, err := workspace.CanonicalizePath(rawWTPath); err == nil {
			return realWT
		}
		return filepath.Clean(rawWTPath)
	}
	botWS := filepath.Join(s.elloHome, "bots", botID, "workspace")
	_ = os.MkdirAll(botWS, 0o755)
	if realWS, err := workspace.CanonicalizePath(botWS); err == nil {
		return realWS
	}
	return botWS
}

func assertWorktreeScopeMatch(effWTID, reqWTID string) error {
	req := strings.TrimSpace(reqWTID)
	if req == "" {
		return nil
	}
	if effWTID == "" || req != effWTID {
		return errno.WorkbenchScopeForbidden.WithMessage(
			fmt.Sprintf("Cannot control worktree %q from scope bound to %q.", req, effWTID),
		)
	}
	return nil
}

func (s *WorkbenchService) assertLeaseOwned(leaseID, ownerScope string) error {
	for _, sn := range s.leases.List("", false) {
		if sn.LeaseID == leaseID && sn.OwnerScope != ownerScope {
			return errno.WorkbenchScopeForbidden.WithMessage(
				fmt.Sprintf("Lease %q belongs to another bot/session scope.", leaseID),
			)
		}
	}
	return nil
}

func (s *WorkbenchService) emitCommandAndAwaitAck(
	ctx context.Context,
	caller WorkbenchCallerScope,
	payload map[string]any,
) (string, string) {
	cmdID := fmt.Sprintf("cmd_%d", s.cmdSeq.Add(1))
	payload["command_id"] = cmdID
	if _, ok := payload["bot_id"]; !ok {
		payload["bot_id"] = caller.BotID
	}
	if s.sessionPub == nil {
		return cmdID, "no_subscriber"
	}
	hasSub := s.sessionPub.SubscriberCount(caller.SessionID) > 0
	var waiter chan WorkbenchAckRecord
	if hasSub && s.ackWait > 0 {
		waiter = make(chan WorkbenchAckRecord, 1)
		s.ackMu.Lock()
		s.ackWaiters[cmdID] = waiter
		s.ackMu.Unlock()
	}

	harness := caller.Harness
	if harness == "" {
		harness = "native"
	}
	s.sessionPub.PublishSessionEvent(caller.SessionID, "workbench.command", harness, caller.RunID, payload)
	if waiter == nil {
		return cmdID, "no_subscriber"
	}

	timer := time.NewTimer(s.ackWait)
	defer timer.Stop()
	select {
	case rec := <-waiter:
		return cmdID, rec.Status
	case <-timer.C:
		s.ackMu.Lock()
		delete(s.ackWaiters, cmdID)
		s.ackMu.Unlock()
		return cmdID, "pending"
	case <-ctx.Done():
		s.ackMu.Lock()
		delete(s.ackWaiters, cmdID)
		s.ackMu.Unlock()
		return cmdID, "pending"
	}
}

type probeOutcome struct {
	readyMS        int64
	port           *int
	httpStatus     *int
	matchedPattern *string
}

type probeState struct {
	waitPort    *int
	waitHTTPURL string
	waitPattern *regexp.Regexp
	portReady   bool
	httpReady   bool
	patReady    bool
	httpStatus  *int
	matchedPat  *string
	acc         bytes.Buffer
}

func (p *probeState) isReady() bool {
	return p.portReady && p.httpReady && p.patReady
}

func (p *probeState) evaluate(ctx context.Context, svc *WorkbenchService) {
	if !p.patReady && p.waitPattern != nil && p.acc.Len() > 0 {
		if m := matchOutputPattern(p.acc.Bytes(), p.waitPattern); m != "" {
			p.patReady = true
			p.matchedPat = &m
		}
	}
	if !p.portReady && p.waitPort != nil {
		p.portReady = probeLoopbackTCP(ctx, *p.waitPort)
	}
	if p.portReady && !p.httpReady && p.waitHTTPURL != "" {
		if st, ok := svc.probeHTTPEndpoint(ctx, p.waitHTTPURL); ok {
			p.httpStatus = &st
			p.httpReady = true
		}
	}
}

func (s *WorkbenchService) waitForProbes(
	ctx context.Context,
	terminalID string,
	waitPort *int,
	waitHTTPURL string,
	waitPattern *regexp.Regexp,
	timeout time.Duration,
) (probeOutcome, error) {
	if waitPort == nil && waitHTTPURL == "" && waitPattern == nil {
		return probeOutcome{}, nil
	}
	term, err := s.terminals.GetManagedTerminal(terminalID)
	if err != nil {
		return probeOutcome{}, err
	}
	sub := term.Subscribe()
	defer sub.Cancel()

	start := time.Now()
	deadline := start.Add(timeout)
	ps := &probeState{
		waitPort:    waitPort,
		waitHTTPURL: waitHTTPURL,
		waitPattern: waitPattern,
		portReady:   waitPort == nil,
		httpReady:   waitHTTPURL == "",
		patReady:    waitPattern == nil,
	}
	ps.acc.Write(sub.Replay)

	ticker := time.NewTicker(s.probeInterval)
	defer ticker.Stop()

	for {
		exited, exitCode := drainProbeEvents(sub.Events, &ps.acc)
		ps.evaluate(ctx, s)
		if ps.isReady() {
			return probeOutcome{
				readyMS:        max(int64(0), time.Since(start).Milliseconds()),
				port:           waitPort,
				httpStatus:     ps.httpStatus,
				matchedPattern: ps.matchedPat,
			}, nil
		}
		if exited || term.Status() == "exited" {
			return probeOutcome{}, s.buildProbeExitErr(term, terminalID, exitCode, ps.acc.Bytes())
		}
		if time.Now().After(deadline) {
			return probeOutcome{}, s.probeTimeoutErr(terminalID, timeout, ps.acc.Bytes(), term.RingBuffer())
		}
		if err := s.waitProbeNextTick(ctx, term, terminalID, sub.Events, ticker.C, &ps.acc); err != nil {
			return probeOutcome{}, err
		}
	}
}

func (s *WorkbenchService) buildProbeExitErr(term *ManagedTerminal, terminalID string, fallbackCode int, acc []byte) error {
	code := fallbackCode
	if c, ok := term.ExitCode(); ok {
		code = c
	}
	return s.prematureExitErr(terminalID, code, acc, term.RingBuffer())
}

func (s *WorkbenchService) waitProbeNextTick(
	ctx context.Context,
	term *ManagedTerminal,
	terminalID string,
	events <-chan pty.StreamEvent,
	tick <-chan time.Time,
	acc *bytes.Buffer,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ev, ok := <-events:
		if !ok {
			if c, ex := term.ExitCode(); ex {
				return s.prematureExitErr(terminalID, c, acc.Bytes(), term.RingBuffer())
			}
			return nil
		}
		if ev.Exited {
			return s.prematureExitErr(terminalID, ev.ExitCode, acc.Bytes(), term.RingBuffer())
		}
		if len(ev.Output) > 0 {
			acc.Write(ev.Output)
		}
		return nil
	case <-tick:
		return nil
	}
}

func drainProbeEvents(ch <-chan pty.StreamEvent, acc *bytes.Buffer) (bool, int) {
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return false, 0
			}
			if ev.Exited {
				return true, ev.ExitCode
			}
			if len(ev.Output) > 0 {
				acc.Write(ev.Output)
			}
		default:
			return false, 0
		}
	}
}

func matchOutputPattern(raw []byte, re *regexp.Regexp) string {
	clean := ansiEscapeRe.ReplaceAllString(string(raw), "")
	return re.FindString(clean)
}

func probeLoopbackTCP(ctx context.Context, port int) bool {
	dialer := net.Dialer{Timeout: 400 * time.Millisecond}
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

func (s *WorkbenchService) probeHTTPEndpoint(ctx context.Context, targetURL string) (int, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, false
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, false
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return resp.StatusCode, true
	}
	return 0, false
}

func (s *WorkbenchService) prematureExitErr(terminalID string, exitCode int, acc []byte, ring *pty.ByteRingBuffer) error {
	raw := acc
	if len(raw) == 0 && ring != nil {
		raw = ring.Snapshot(true)
	}
	tail := extractTailLines(raw, s.redactor, MaxTailErrorLines)
	return errno.WorkbenchProbeFailed.WithMessage(
		fmt.Sprintf("Process exited prematurely (exit_code=%d) before readiness probe succeeded.", exitCode),
	).WithDetails(map[string]string{
		"terminal_id": terminalID,
		"exit_code":   strconv.Itoa(exitCode),
		"tail_output": strings.Join(tail, "\n"),
	})
}

func (s *WorkbenchService) probeTimeoutErr(terminalID string, timeout time.Duration, acc []byte, ring *pty.ByteRingBuffer) error {
	raw := acc
	if ring != nil {
		if snap := ring.Snapshot(true); len(snap) > 0 {
			raw = snap
		}
	}
	tail := extractTailLines(raw, s.redactor, MaxTailErrorLines)
	return errno.WorkbenchProbeFailed.WithMessage(
		fmt.Sprintf("Readiness probe timed out after %.1fs.", timeout.Seconds()),
	).WithDetails(map[string]string{
		"terminal_id": terminalID,
		"tail_output": strings.Join(tail, "\n"),
	})
}

func extractTailLines(raw []byte, redactor *eventbus.SecretRedactor, limit int) []string {
	cleaned := ansiEscapeRe.ReplaceAllString(string(raw), "")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	if redactor != nil {
		cleaned = redactor.Redact(cleaned)
	}
	var lines []string
	for _, l := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimRight(l, " \t")
		if strings.TrimSpace(trimmed) != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

func (s *WorkbenchService) validateBrowserURL(rawURL, wtID, wtRoot, scratchDir string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errno.ValidationError.WithMessage("Browser URL must not be empty.")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid HTTP(S) URL: %q", rawURL))
		}
		return trimmed, nil
	}
	if strings.HasPrefix(lower, "ello-preview://") {
		return "", errno.ValidationError.WithMessage(
			"Legacy 'ello-preview://' scheme is removed; pass an http(s):// URL or a local .html path.",
		)
	}
	isWinDrive := len(trimmed) >= 2 && ((trimmed[0] >= 'A' && trimmed[0] <= 'Z') || (trimmed[0] >= 'a' && trimmed[0] <= 'z')) && trimmed[1] == ':'
	if idx := strings.Index(trimmed, "://"); idx > 0 && !strings.EqualFold(trimmed[:idx], "file") && !isWinDrive {
		return "", errno.WorkbenchPathForbidden.WithMessage(
			fmt.Sprintf("Unsupported browser URL scheme %q.", trimmed[:idx]),
		)
	}
	resolved, err := resolveConfinedWorkbenchFile(trimmed, []string{wtRoot, scratchDir}, true)
	if err != nil {
		return "", err
	}
	if err := s.assertBrowserLocalHTMLAllowed(resolved, scratchDir, wtID); err != nil {
		return "", err
	}
	return localPathToFileURI(resolved), nil
}

func (s *WorkbenchService) assertBrowserLocalHTMLAllowed(resolved, scratchDir, wtID string) error {
	if realScratch, err := workspace.CanonicalizePath(scratchDir); err == nil {
		if workspace.IsWithinRoot(realScratch, resolved) {
			return errno.ValidationError.WithMessage(
				"Local file:// browser open is not allowed inside ELLO_CHAT_SCRATCH_DIR.",
			)
		}
	}
	forbiddenHomes := []string{s.elloHome}
	if home, err := os.UserHomeDir(); err == nil {
		forbiddenHomes = append(forbiddenHomes, filepath.Join(home, ".ello"))
	}
	if envHome := strings.TrimSpace(os.Getenv("ELLO_HOME")); envHome != "" {
		forbiddenHomes = append(forbiddenHomes, envHome)
	}
	for _, fh := range forbiddenHomes {
		if realFH, err := workspace.CanonicalizePath(fh); err == nil {
			if workspace.IsWithinRoot(realFH, resolved) {
				return errno.ValidationError.WithMessage(
					"Local file:// browser open requires an .html file inside a bound project worktree outside ELLO_HOME.",
				)
			}
		}
	}
	if wtID == "" {
		return errno.ValidationError.WithMessage(
			"Local file:// browser open requires a bound project worktree.",
		)
	}
	return nil
}

func resolveConfinedWorkbenchFile(rawPath string, allowedRoots []string, requireHTML bool) (string, error) {
	cleaned, err := decodeAndValidateWorkbenchRawPath(rawPath)
	if err != nil {
		return "", err
	}
	realRoots := collectExistingRealRoots(allowedRoots)
	if len(realRoots) == 0 {
		return "", errno.WorkbenchPathForbidden.WithMessage("No authorized workspace or scratch root is available.")
	}
	matchedRoot, relPosix, err := matchWorkbenchRoot(cleaned, realRoots)
	if err != nil {
		return "", err
	}
	resolvedAbs, err := workspace.ResolveContainedPathStrict(matchedRoot, relPosix)
	if err != nil {
		return "", errno.WorkbenchPathForbidden.WithMessage(err.Error())
	}
	if err := statRegularFileInWorkbenchRoot(matchedRoot, relPosix, rawPath); err != nil {
		return "", err
	}
	if requireHTML {
		ext := strings.ToLower(filepath.Ext(resolvedAbs))
		if ext != ".html" && ext != ".htm" {
			return "", errno.WorkbenchPathForbidden.WithMessage("Local browser open only permits .html/.htm files.")
		}
	}
	return resolvedAbs, nil
}

func decodeAndValidateWorkbenchRawPath(rawPath string) (string, error) {
	cleaned := strings.TrimSpace(rawPath)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return "", errno.WorkbenchPathForbidden.WithMessage("Target path must not be empty or contain null bytes.")
	}
	if strings.HasPrefix(strings.ToLower(cleaned), "file://") {
		decoded, err := netguard.ValidateFileURI(cleaned)
		if err != nil {
			return "", errno.WorkbenchPathForbidden.WithMessage(err.Error())
		}
		cleaned = filepath.FromSlash(decoded)
	}
	if workspace.HasWindowsExtendedPrefix(cleaned) || workspace.IsWindowsUNCPath(cleaned) ||
		workspace.IsWindowsDriveRelative(cleaned) || workspace.IsWindowsRootRelative(cleaned) ||
		workspace.HasNTFSADSSyntax(cleaned) {
		return "", errno.WorkbenchPathForbidden.WithMessage("Unsafe local path syntax is forbidden.")
	}
	return cleaned, nil
}

func collectExistingRealRoots(allowedRoots []string) []string {
	realRoots := make([]string, 0, len(allowedRoots))
	for _, r := range allowedRoots {
		if r == "" {
			continue
		}
		if rr, err := ResolveRootReal(r); err == nil {
			realRoots = append(realRoots, rr)
		}
	}
	return realRoots
}

func statRegularFileInWorkbenchRoot(matchedRoot, relPosix, rawPath string) error {
	osRoot, err := OpenSafeRoot(matchedRoot)
	if err != nil {
		return errno.WorkbenchPathForbidden.WithMessage(err.Error())
	}
	defer func() { _ = osRoot.Close() }()

	fi, statErr := osRoot.Stat(relPosix)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return errno.ResourceNotFound.WithMessage("File not found.").
				WithDetails(map[string]string{"entity": "workspace_file", "entity_id": rawPath})
		}
		return errno.WorkbenchPathForbidden.WithMessage(statErr.Error())
	}
	if !fi.Mode().IsRegular() {
		return errno.WorkbenchPathForbidden.WithMessage("Target path must be a regular file.")
	}
	return nil
}

func matchWorkbenchRoot(cleaned string, realRoots []string) (string, string, error) {
	if filepath.IsAbs(cleaned) {
		return matchAbsWorkbenchRoot(cleaned, realRoots)
	}

	relPosix := strings.TrimPrefix(strings.ReplaceAll(cleaned, `\`, "/"), "./")
	for _, r := range realRoots {
		if _, err := os.Lstat(filepath.Join(r, filepath.FromSlash(relPosix))); err == nil {
			return r, relPosix, nil
		}
	}
	return realRoots[0], relPosix, nil
}

func matchAbsWorkbenchRoot(cleaned string, realRoots []string) (string, string, error) {
	norm := filepath.ToSlash(cleaned)
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", "", errno.WorkbenchPathForbidden.WithMessage("Parent traversal ('..') is forbidden.")
		}
	}
	cleanAbs := filepath.Clean(cleaned)
	if root, rel, ok := matchCleanAbsAgainstRoots(cleanAbs, realRoots); ok {
		return root, rel, nil
	}
	// Canonicalize the parent directory so Windows 8.3 short paths (e.g.
	// RUNNER~1) and macOS /var -> /private/var symlinks align with realRoots,
	// while keeping leaf & intermediate symlink/junction enforcement in
	// workspace.ResolveContainedPathStrict.
	parentDir := filepath.Dir(cleanAbs)
	leaf := filepath.Base(cleanAbs)
	if parentDir != cleanAbs && leaf != "" && leaf != "." && leaf != ".." {
		if parentReal, err := workspace.CanonicalizePath(parentDir); err == nil {
			if root, rel, ok := matchParentAndLeafAgainstRoots(parentReal, leaf, realRoots); ok {
				return root, rel, nil
			}
		}
	}
	return "", "", errno.WorkbenchPathForbidden.WithMessage("Path escapes authorized workspace or scratch boundary.")
}

func matchCleanAbsAgainstRoots(cleanAbs string, realRoots []string) (string, string, bool) {
	for _, r := range realRoots {
		if !workspace.IsWithinRoot(r, cleanAbs) {
			continue
		}
		rel, err := filepath.Rel(r, cleanAbs)
		if err == nil && rel != "." && rel != "" {
			return r, filepath.ToSlash(rel), true
		}
	}
	return "", "", false
}

func matchParentAndLeafAgainstRoots(parentReal, leaf string, realRoots []string) (string, string, bool) {
	for _, r := range realRoots {
		if !workspace.IsWithinRoot(r, parentReal) {
			continue
		}
		parentRel, err := filepath.Rel(r, parentReal)
		if err != nil {
			continue
		}
		rel := leaf
		if parentRel != "." && parentRel != "" {
			rel = filepath.ToSlash(parentRel) + "/" + leaf
		}
		if rel != "" && rel != "." {
			return r, rel, true
		}
	}
	return "", "", false
}

func resolveProbeHTTPURL(waitHTTP string, waitPort *int) (string, error) {
	trimmed := strings.TrimSpace(waitHTTP)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed, nil
	}
	if strings.HasPrefix(trimmed, "/") {
		if waitPort == nil {
			return "", errno.ValidationError.WithMessage("Relative wait_http path requires wait_port.")
		}
		return fmt.Sprintf("http://127.0.0.1:%d%s", *waitPort, trimmed), nil
	}
	return "", errno.ValidationError.WithMessage("Invalid wait_http value: expected http(s)://... or leading '/' path.")
}

func resolveStageTargetURL(req SpaceStageRequest) (string, error) {
	if u := strings.TrimSpace(req.URL); u != "" {
		return u, nil
	}
	if h := strings.TrimSpace(req.WaitHTTP); strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return h, nil
	}
	if req.WaitPort != nil {
		suffix := ""
		if h := strings.TrimSpace(req.WaitHTTP); strings.HasPrefix(h, "/") {
			suffix = h
		}
		return fmt.Sprintf("http://127.0.0.1:%d%s", *req.WaitPort, suffix), nil
	}
	return "", errno.ValidationError.WithMessage("stage requires url, wait_port, or full http(s):// wait_http.")
}

func paneForSplit(split string) string {
	if split == "current" {
		return "primary"
	}
	return "secondary"
}

func resolveEffectiveFileMode(ext string, line *int, explicit string) string {
	if line != nil {
		return "source"
	}
	if explicit == "preview" || explicit == "source" || explicit == "diff" {
		return explicit
	}
	if ext == ".md" || ext == ".mdx" {
		return "preview"
	}
	return "source"
}

func relativeOrAbsolutePath(resolved, wtRoot string) string {
	roots := make([]string, 0, 2)
	if wtRoot != "" {
		if realRoot, err := workspace.CanonicalizePath(wtRoot); err == nil && realRoot != "" {
			roots = append(roots, realRoot)
		}
		roots = append(roots, wtRoot)
	}
	for _, root := range roots {
		if workspace.IsWithinRoot(root, resolved) {
			if rel, err := filepath.Rel(root, resolved); err == nil && rel != "." && rel != "" {
				return filepath.ToSlash(rel)
			}
		}
	}
	return resolved
}

func localPathToFileURI(absPath string) string {
	slash := filepath.ToSlash(absPath)
	if runtime.GOOS == "windows" || (len(slash) >= 2 && slash[1] == ':') {
		return "file:///" + slash
	}
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return "file://" + slash
}

func (s *WorkbenchService) findReusableTerminal(ownerScope, name string) (reusableTerminalRef, bool) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	ref, ok := s.namedTerms[ownerScope+"::"+name]
	return ref, ok
}

func (s *WorkbenchService) recordNamedTerm(ownerScope, name, leaseID, termID string) {
	s.metaMu.Lock()
	s.namedTerms[ownerScope+"::"+name] = reusableTerminalRef{
		leaseID:    leaseID,
		terminalID: termID,
		name:       name,
	}
	s.metaMu.Unlock()
}

func (s *WorkbenchService) clearNamedTerm(ownerScope, name, termID string) {
	s.metaMu.Lock()
	if cur, ok := s.namedTerms[ownerScope+"::"+name]; ok && cur.terminalID == termID {
		delete(s.namedTerms, ownerScope+"::"+name)
	}
	s.metaMu.Unlock()
}
