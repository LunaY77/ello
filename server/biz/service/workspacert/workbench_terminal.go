package workspacert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// TerminalRun starts or reuses a managed PTY terminal, attaches a 4-level lease,
// emits workbench.command, and verifies TCP/HTTP/regex readiness.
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

	cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, workbenchCommandPayload{
		Action:     "open_tab",
		BotID:      caller.BotID,
		BotName:    botName,
		TabKind:    "terminal",
		Pane:       pane,
		Focus:      req.Focus,
		TerminalID: termID,
		LeaseID:    leaseSnap.LeaseID,
		Title:      termName,
	})

	probeOut, probeErr := s.waitForProbes(ctx, termID, req.WaitPort, waitHTTPURL, waitRe, timeout)
	if probeErr != nil {
		if !reused {
			report, _ := s.leases.ReclaimLease(context.WithoutCancel(ctx), leaseSnap.LeaseID, ownerScope, "probe_failed_rollback")
			s.clearNamedTerm(ownerScope, termName, termID)
			var eno errno.ErrNo
			if errors.As(probeErr, &eno) {
				details := map[string]string{
					"terminal_id":            termID,
					"rolled_back":            "true",
					"rollback_stopped_count": strconv.Itoa(report.StoppedCount),
					"rollback_failed_count":  strconv.Itoa(report.FailedCount),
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
