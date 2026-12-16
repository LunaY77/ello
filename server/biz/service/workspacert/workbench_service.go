package workspacert

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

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

// WorkbenchService orchestrates the Workbench ack and internal workbench
// control endpoints with strict caller scope isolation, real TCP/HTTP/regex
// readiness probing, atomic stage rollback, and 4-level process-tree leases.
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

// RecordAck records a frontend layout confirmation from POST /v1/workbench/ack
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

// ListSpace returns all active leases belonging to caller's (bot_id, session_id) scope.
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
// (bot_id, session_id) scope, enforcing 403 on cross-scope access.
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

func (s *WorkbenchService) emitCommandAndAwaitAck(
	ctx context.Context,
	caller WorkbenchCallerScope,
	payload workbenchCommandPayload,
) (string, string) {
	cmdID := fmt.Sprintf("cmd_%d", s.cmdSeq.Add(1))
	payload.CommandID = cmdID
	if payload.BotID == "" {
		payload.BotID = caller.BotID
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
