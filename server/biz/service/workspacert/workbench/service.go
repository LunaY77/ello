// Package workbench orchestrates Ello's internal Agent Workbench control
// endpoints: strict caller scope isolation, 4-level process-tree leases,
// loopback-confined TCP/HTTP/regex readiness probing with bounded tail buffers,
// atomic stage rollback, and frontend layout acknowledgement tracking.
package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsfiles "github.com/LunaY77/ello/server/biz/service/workspacert/files"
	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Default timing and retention limits for Workbench orchestration.
const (
	DefaultAckWaitTimeout    = 1500 * time.Millisecond
	DefaultProbeInterval     = 100 * time.Millisecond
	MaxTailErrorLines        = 40
	DefaultTerminalReadLines = wsterm.DefaultReadTailLines
	MaxTerminalReadLines     = wsterm.MaxReadTailLines
	maxRetainedTermMeta      = 256
)

// SessionEventPublisher publishes session-scoped realtime events (such as
// workbench.command) and reports whether a live UI subscriber is attached.
type SessionEventPublisher interface {
	SubscriberCount(sessionID string) int
	PublishSessionEvent(sessionID, eventType, harness, runID string, payload any)
}

// GUISubscriberCounter reports the count of active Global SSE subscribers
// registered with client=gui so workbench navigation avoids blocking when no
// desktop UI is connected.
type GUISubscriberCounter interface {
	ActiveGUISubscriberCount() int
}

// WorkItemReadChecker enforces work-item read visibility for Agent Run callers.
type WorkItemReadChecker func(ctx context.Context, botID, sessionID, swarmID, itemID string) error

// ProjectVisibilityChecker reports whether targetProjectID is visible to an
// Agent Run caller under three-tier project visibility rules.
type ProjectVisibilityChecker func(ctx context.Context, botID, boundProjectID, targetProjectID string) (bool, error)

// GlobalEventPublisher broadcasts workbench.command and ui.navigate frames onto
// the Global SSE bus so UI clients viewing another Bot Space or Mission Control
// still receive background staging, navigation, and lease cleanup notifications.
type GlobalEventPublisher interface {
	PublishNamed(
		eventName string,
		entity string,
		entityID string,
		op string,
		revision *int64,
		payload any,
		scope map[string]string,
		explicitSeq int64,
	)
}

// CallerScope identifies the authenticated single-run internal caller.
type CallerScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	WorktreeID string
	SwarmID    string
	Harness    string
	IsAgentRun bool
}

// AckRecord stores a frontend layout confirmation received on POST /v1/workbench/ack.
type AckRecord struct {
	CommandID string  `json:"command_id"`
	Status    string  `json:"status"`
	Detail    *string `json:"detail,omitempty"`
}

// SpaceTerminalRunRequest configures POST /v1/workbench/terminals/run.
type SpaceTerminalRunRequest struct {
	Cmd         string
	Name        string
	Reuse       bool
	WaitPort    *int
	WaitHTTP    string
	WaitPattern string
	WaitExit    bool
	TailLines   int
	Timeout     time.Duration
	Lease       proc.LeaseLevel
	LeaseID     string
	ItemID      string
	Focus       bool
	Split       string
	Cwd         string
	BotID       string
	SessionID   string
	WorktreeID  string
}

// SpaceTerminalRunResponse is returned by POST /v1/workbench/terminals/run.
type SpaceTerminalRunResponse struct {
	OK             bool            `json:"ok"`
	TerminalID     string          `json:"terminal_id"`
	PGID           int             `json:"pgid"`
	Name           string          `json:"name"`
	Reused         bool            `json:"reused"`
	LeaseID        string          `json:"lease_id"`
	LeaseLevel     proc.LeaseLevel `json:"lease_level"`
	ReadyMS        int64           `json:"ready_ms"`
	Port           *int            `json:"port"`
	HTTPStatus     *int            `json:"http_status"`
	MatchedPattern *string         `json:"matched_pattern"`
	Exited         bool            `json:"exited,omitempty"`
	ExitCode       *int            `json:"exit_code,omitempty"`
	CommandOK      *bool           `json:"command_ok,omitempty"`
	TailOutput     string          `json:"tail_output,omitempty"`
	LeaseReleased  bool            `json:"lease_released,omitempty"`
	CommandID      *string         `json:"command_id"`
	AckStatus      string          `json:"ack_status"`
}

// SpaceBrowserOpenRequest configures POST /v1/workbench/browser/open.
type SpaceBrowserOpenRequest struct {
	URL         string
	Split       string
	ReuseOrigin bool
	Focus       bool
	NoOpen      bool
	Title       string
	LeaseID     string
	Summary     string
	BotID       string
	SessionID   string
	WorktreeID  string
}

// SpaceBrowserOpenResponse is returned by POST /v1/workbench/browser/open.
type SpaceBrowserOpenResponse struct {
	OK           bool    `json:"ok"`
	CommandID    string  `json:"command_id"`
	URL          string  `json:"url"`
	Pane         string  `json:"pane"`
	TabKind      string  `json:"tab_kind"`
	ReuseOrigin  bool    `json:"reuse_origin"`
	Reused       bool    `json:"reused"`
	NoOpen       bool    `json:"no_open,omitempty"`
	BrowserTabID *string `json:"browser_tab_id,omitempty"`
	LeaseID      *string `json:"lease_id"`
	AckStatus    string  `json:"ack_status"`
}

// SpaceFileOpenRequest configures POST /v1/workbench/file/open.
type SpaceFileOpenRequest struct {
	Path       string
	Line       *int
	Mode       string
	Split      string
	Focus      bool
	Title      string
	BotID      string
	SessionID  string
	WorktreeID string
}

// SpaceFileOpenResponse is returned by POST /v1/workbench/file/open.
type SpaceFileOpenResponse struct {
	OK        bool    `json:"ok"`
	CommandID string  `json:"command_id"`
	TabKind   string  `json:"tab_kind"`
	Pane      string  `json:"pane"`
	FilePath  *string `json:"file_path"`
	RootKind  *string `json:"root_kind,omitempty"`
	RootID    *string `json:"root_id,omitempty"`
	URL       *string `json:"url"`
	Line      *int    `json:"line"`
	ViewMode  *string `json:"view_mode"`
	AckStatus string  `json:"ack_status"`
}

// SpaceStageRequest configures POST /v1/workbench/stage.
type SpaceStageRequest struct {
	Cmd         string
	Name        string
	Reuse       bool
	WaitPort    *int
	WaitHTTP    string
	WaitPattern string
	URL         string
	Timeout     time.Duration
	Lease       proc.LeaseLevel
	ItemID      string
	Split       string
	ReuseOrigin bool
	Focus       bool
	NoOpen      bool
	Title       string
	Summary     string
	Cwd         string
	BotID       string
	SessionID   string
	WorktreeID  string
}

// SpaceStageResponse is returned by POST /v1/workbench/stage.
type SpaceStageResponse struct {
	OK                bool            `json:"ok"`
	TerminalID        string          `json:"terminal_id"`
	PGID              int             `json:"pgid"`
	LeaseID           string          `json:"lease_id"`
	LeaseLevel        proc.LeaseLevel `json:"lease_level"`
	URL               string          `json:"url"`
	Pane              string          `json:"pane"`
	ReadyMS           int64           `json:"ready_ms"`
	ReusedTerminal    bool            `json:"reused_terminal"`
	Reused            bool            `json:"reused"`
	NoOpen            bool            `json:"no_open,omitempty"`
	BrowserTabID      *string         `json:"browser_tab_id,omitempty"`
	TerminalCommandID *string         `json:"terminal_command_id"`
	BrowserCommandID  string          `json:"browser_command_id"`
	AckStatus         string          `json:"ack_status"`
}

// LeaseView describes one active lease owned by a bot/session space.
type LeaseView struct {
	LeaseID     string          `json:"lease_id"`
	Level       proc.LeaseLevel `json:"level"`
	BotID       string          `json:"bot_id"`
	SessionID   string          `json:"session_id"`
	RunID       string          `json:"run_id"`
	ItemID      string          `json:"item_id,omitempty"`
	TerminalIDs []string        `json:"terminal_ids"`
	Terminals   []TerminalView  `json:"terminals"`
	BrowserTabs int             `json:"browser_tabs"`
	Released    bool            `json:"released"`
}

// SpaceListOptions configures ListSpaceWithOptions.
type SpaceListOptions struct {
	BotID         string
	SessionID     string
	IncludeExited bool
}

// SpaceListResponse is returned by GET /v1/workbench/list.
type SpaceListResponse struct {
	OK                bool           `json:"ok"`
	BotID             string         `json:"bot_id"`
	SessionID         string         `json:"session_id"`
	WorktreeID        *string        `json:"worktree_id"`
	Leases            []LeaseView    `json:"leases"`
	Terminals         []TerminalView `json:"terminals"`
	ExitedHiddenCount int            `json:"exited_hidden_count"`
}

// SpaceCleanupRequest configures POST /v1/workbench/cleanup.
type SpaceCleanupRequest struct {
	LeaseID   string
	AllOwned  bool
	BotID     string
	SessionID string
}

// SpaceCleanupResponse is returned by POST /v1/workbench/cleanup.
type SpaceCleanupResponse struct {
	OK     bool               `json:"ok"`
	Report SpaceCleanupReport `json:"report"`
}

type workbenchCommandPayload struct {
	CommandID        string `json:"command_id"`
	Action           string `json:"action"`
	BotID            string `json:"bot_id"`
	BotName          string `json:"bot_name,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	TabKind          string `json:"tab_kind,omitempty"`
	Pane             string `json:"pane,omitempty"`
	Focus            bool   `json:"focus"`
	TerminalID       string `json:"terminal_id,omitempty"`
	BrowserTabID     string `json:"browser_tab_id,omitempty"`
	LeaseID          string `json:"lease_id,omitempty"`
	URL              string `json:"url,omitempty"`
	ReuseOrigin      *bool  `json:"reuse_origin,omitempty"`
	FilePath         string `json:"file_path,omitempty"`
	RootKind         string `json:"root_kind,omitempty"`
	RootID           string `json:"root_id,omitempty"`
	AllowedLocalRoot string `json:"allowed_local_root,omitempty"`
	ViewMode         string `json:"view_mode,omitempty"`
	Line             *int   `json:"line,omitempty"`
	Title            string `json:"title,omitempty"`
	Summary          string `json:"summary,omitempty"`
}

// ServiceConfig configures Workbench Service dependencies and timings.
type ServiceConfig struct {
	DB               *dal.DBPair
	ElloHome         string
	ScratchBaseDir   string
	Terminals        *wsterm.Service
	PortScanner      *wsports.Scanner
	BrowserOpener    ManagedBrowserOpener
	Leases           *proc.LeaseManager
	SessionPublisher SessionEventPublisher
	GlobalPublisher  GlobalEventPublisher
	GUICounter       GUISubscriberCounter
	WorkItemChecker  WorkItemReadChecker
	ProjectVisible   ProjectVisibilityChecker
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

type workbenchTerminalMeta struct {
	terminalID    string
	name          string
	cmd           string
	leaseID       string
	ownerScope    string
	worktreeID    string
	startedAt     string
	declaredPorts []int
	lastPGID      int
	exited        bool
	exitCode      *int
	lastTail      string
}

type scopedOrigin struct {
	ownerScope string
	originKey  string
}

// Service orchestrates the Workbench ack and internal workbench control
// endpoints with strict caller scope isolation, real TCP/HTTP/regex readiness
// probing, atomic stage rollback, and 4-level process-tree leases.
type Service struct {
	db              *dal.DBPair
	elloHome        string
	scratchBase     string
	customScratch   bool
	terminals       *wsterm.Service
	portScanner     *wsports.Scanner
	leases          *proc.LeaseManager
	sessionPub      SessionEventPublisher
	globalPub       GlobalEventPublisher
	guiCounter      GUISubscriberCounter
	workItemChecker WorkItemReadChecker
	projectVisible  ProjectVisibilityChecker
	redactor        *eventbus.SecretRedactor
	ackWait         time.Duration
	probeInterval   time.Duration
	httpClient      *http.Client
	shellResolver   func(requestedShell, configDefault string) (string, error)
	cmdSeq          atomic.Uint64

	ackMu      sync.Mutex
	ackWaiters map[string]chan AckRecord

	metaMu         sync.Mutex
	browserOpener  ManagedBrowserOpener
	browserTabs    map[string]int
	activeLeaseIDs map[string]struct{}
	namedTerms     map[string]reusableTerminalRef // key: ownerScope + "::" + name
	termMeta       map[string]*workbenchTerminalMeta
	termOrder      []string
	probingTerms   map[string]int
	openedOrigins  map[string]map[string]struct{} // key: ownerScope -> origin -> struct{}
	leaseOrigins   map[string][]scopedOrigin      // key: leaseID -> origins opened under lease
}

// NewService creates a Workbench Service with safe production defaults,
// including a loopback-only HTTP probe client that blocks SSRF to LAN/IMDS/public hosts.
func NewService(cfg ServiceConfig) *Service {
	elloHome := strings.TrimSpace(cfg.ElloHome)
	if elloHome == "" {
		if h, err := os.UserHomeDir(); err == nil {
			elloHome = filepath.Join(h, ".ello")
		}
	}
	if realHome, err := wsgit.CanonicalizePath(elloHome); err == nil {
		elloHome = realHome
	}
	scratchBase := strings.TrimSpace(cfg.ScratchBaseDir)
	customScratch := scratchBase != ""
	if !customScratch {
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
		probeInt = DefaultProbeInterval
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newLoopbackProbeHTTPClient()
	}
	shellResolver := cfg.ShellResolver
	if shellResolver == nil {
		shellResolver = wsterm.ResolveShell
	}
	portScanner := cfg.PortScanner
	if portScanner == nil {
		portScanner = wsports.NewScanner(wsports.Config{CacheTTL: -1})
	}
	svc := &Service{
		db:              cfg.DB,
		elloHome:        elloHome,
		scratchBase:     scratchBase,
		customScratch:   customScratch,
		terminals:       cfg.Terminals,
		portScanner:     portScanner,
		leases:          leases,
		sessionPub:      cfg.SessionPublisher,
		globalPub:       cfg.GlobalPublisher,
		guiCounter:      cfg.GUICounter,
		workItemChecker: cfg.WorkItemChecker,
		projectVisible:  cfg.ProjectVisible,
		redactor:        cfg.Redactor,
		ackWait:         ackWait,
		probeInterval:   probeInt,
		httpClient:      client,
		shellResolver:   shellResolver,
		browserOpener:   cfg.BrowserOpener,
		ackWaiters:      make(map[string]chan AckRecord),
		browserTabs:     make(map[string]int),
		activeLeaseIDs:  make(map[string]struct{}),
		namedTerms:      make(map[string]reusableTerminalRef),
		termMeta:        make(map[string]*workbenchTerminalMeta),
		probingTerms:    make(map[string]int),
		openedOrigins:   make(map[string]map[string]struct{}),
		leaseOrigins:    make(map[string][]scopedOrigin),
	}
	if cfg.Terminals != nil {
		cfg.Terminals.AddExitHook(svc.handleTerminalExited)
	}
	return svc
}

func newLoopbackProbeHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: time.Second, KeepAlive: 10 * time.Second}
	return &http.Client{
		Timeout: time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid probe address %q", netguard.ErrSSRFBlocked, addr)
				}
				if !netguard.IsLoopbackHost(host) {
					return nil, fmt.Errorf("%w: readiness probe host %q must be loopback", netguard.ErrSSRFBlocked, host)
				}
				ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
				if err != nil || len(ips) == 0 {
					return nil, fmt.Errorf("%w: failed to resolve loopback host %q", netguard.ErrSSRFBlocked, host)
				}
				var lastErr error
				for _, ip := range ips {
					u := ip.Unmap()
					if !netguard.IsLoopback(u) {
						return nil, fmt.Errorf("%w: probe host %q resolved to non-loopback IP %s", netguard.ErrSSRFBlocked, host, u)
					}
					conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(u.String(), port))
					if dErr == nil {
						return conn, nil
					}
					lastErr = dErr
				}
				return nil, lastErr
			},
		},
	}
}

// LeaseManager returns the underlying 4-level proc.LeaseManager.
func (s *Service) LeaseManager() *proc.LeaseManager {
	return s.leases
}

// ActiveLeaseCount reports the number of active leases tracked by the
// workbench service in O(1) time without cloning lease snapshots.
func (s *Service) ActiveLeaseCount() int {
	if s == nil {
		return 0
	}
	s.metaMu.Lock()
	n := len(s.activeLeaseIDs)
	s.metaMu.Unlock()
	return n
}

// ReclaimAll reclaims every active lease during server shutdown and clears
// tracked in-memory lease metadata.
func (s *Service) ReclaimAll(ctx context.Context, reason string) proc.CleanupReport {
	if s == nil || s.leases == nil {
		return proc.CleanupReport{}
	}
	report := s.leases.ReclaimAll(ctx, reason)
	s.metaMu.Lock()
	clear(s.activeLeaseIDs)
	clear(s.browserTabs)
	clear(s.namedTerms)
	clear(s.openedOrigins)
	clear(s.leaseOrigins)
	s.metaMu.Unlock()
	return report
}

func (s *Service) trackActiveLease(leaseID string) {
	if leaseID == "" {
		return
	}
	s.metaMu.Lock()
	s.activeLeaseIDs[leaseID] = struct{}{}
	s.metaMu.Unlock()
}

// ScratchDirFor returns the isolated deterministic SHA-256 scratch directory
// path for sessionID via pkg/safefs.ScratchDirFor, preventing path traversal
// from untrusted session IDs and staying 1:1 aligned with session visuals.
// Empty or whitespace-only session IDs return "" so callers never receive the
// shared parent scratch directory.
func (s *Service) ScratchDirFor(sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	if !s.customScratch {
		return safefs.ScratchDirFor(s.elloHome, sessionID)
	}
	hashed := safefs.ScratchDirFor(s.scratchBase, sessionID)
	if hashed == "" {
		return ""
	}
	return filepath.Join(s.scratchBase, filepath.Base(hashed))
}

func workbenchOwnerScope(botID, sessionID string) string {
	return botID + ":" + sessionID
}

// RecordAck records a frontend layout confirmation from POST /v1/workbench/ack
// and wakes any in-flight command waiter immediately.
func (s *Service) RecordAck(commandID, status string, detail *string) (AckRecord, error) {
	cleaned := strings.TrimSpace(commandID)
	if cleaned == "" || len(cleaned) > 128 {
		return AckRecord{}, errno.ValidationError.WithMessage("command_id must be between 1 and 128 characters.")
	}
	if status != "navigated" && status != "layout_applied" && status != "ignored" && status != "failed" {
		return AckRecord{}, errno.ValidationError.WithMessage("Invalid workbench ack status.")
	}
	rec := AckRecord{CommandID: cleaned, Status: status, Detail: detail}

	s.ackMu.Lock()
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

// ListSpace returns active leases and running (alive=true) managed terminals
// belonging to caller's (bot_id, session_id) scope after automatically
// reconciling any exited PTY processes whose leases should be released.
func (s *Service) ListSpace(
	ctx context.Context,
	caller CallerScope,
	requestedBotID, requestedSessionID string,
) (*SpaceListResponse, error) {
	return s.ListSpaceWithOptions(ctx, caller, SpaceListOptions{
		BotID:         requestedBotID,
		SessionID:     requestedSessionID,
		IncludeExited: false,
	})
}

// ListSpaceWithOptions returns active leases and managed terminals belonging to
// caller's (bot_id, session_id) scope. By default (IncludeExited=false) only
// alive terminals are returned and hidden exited terminals are counted in
// ExitedHiddenCount; when IncludeExited=true all retained terminals are included.
func (s *Service) ListSpaceWithOptions(
	ctx context.Context,
	caller CallerScope,
	opts SpaceListOptions,
) (*SpaceListResponse, error) {
	wtID, _, _, err := s.assertCallerScope(ctx, caller, opts.BotID, opts.SessionID, "")
	if err != nil {
		return nil, err
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	// Auto-reconcile exited one-shot/crashed PTY leases before building views.
	s.ReconcileExitedLeases(ctx, ownerScope)

	snaps := s.leases.List(ownerScope, false)
	views := make([]LeaseView, 0, len(snaps))
	for _, sn := range snaps {
		termViews := s.buildTerminalViewsForIDs(ctx, sn.TerminalIDs)
		s.metaMu.Lock()
		tabs := s.browserTabs[sn.LeaseID]
		s.metaMu.Unlock()
		views = append(views, LeaseView{
			LeaseID:     sn.LeaseID,
			Level:       sn.Level,
			BotID:       caller.BotID,
			SessionID:   caller.SessionID,
			RunID:       sn.RunID,
			ItemID:      sn.ItemID,
			TerminalIDs: sn.TerminalIDs,
			Terminals:   termViews,
			BrowserTabs: tabs,
			Released:    sn.Released,
		})
	}
	allTerminals := s.listScopeTerminalViews(ctx, ownerScope)
	visibleTerminals := allTerminals
	exitedHidden := 0
	if !opts.IncludeExited {
		visibleTerminals = make([]TerminalView, 0, len(allTerminals))
		for _, tv := range allTerminals {
			if tv.Alive {
				visibleTerminals = append(visibleTerminals, tv)
			} else {
				exitedHidden++
			}
		}
	}

	var wtPtr *string
	if wtID != "" {
		wtPtr = &wtID
	}
	return &SpaceListResponse{
		OK:                true,
		BotID:             caller.BotID,
		SessionID:         caller.SessionID,
		WorktreeID:        wtPtr,
		Leases:            views,
		Terminals:         visibleTerminals,
		ExitedHiddenCount: exitedHidden,
	}, nil
}

// Cleanup reclaims either a specific lease_id or all leases owned by caller's
// (bot_id, session_id) scope, prunes exited (alive=false) historical terminal
// records from the workbench registry, enforces 403 on cross-scope access,
// scans real listening ports before/after termination, and returns a snake_case
// SpaceCleanupReport.
func (s *Service) Cleanup(
	ctx context.Context,
	caller CallerScope,
	req SpaceCleanupRequest,
) (*SpaceCleanupResponse, error) {
	if _, _, _, err := s.assertCallerScope(ctx, caller, req.BotID, req.SessionID, ""); err != nil {
		return nil, err
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	if strings.TrimSpace(req.LeaseID) != "" {
		targets := s.findLeasesByID(req.LeaseID)
		closedTabs := s.countBrowserTabsForLeases(targets)
		prePorts := s.scanLeasesListeningPorts(ctx, targets)

		rawReport, err := s.leases.ReclaimLease(ctx, req.LeaseID, ownerScope, "cli_cleanup_lease")
		if err != nil {
			if errors.Is(err, proc.ErrLeaseScopeForbidden) {
				return nil, errno.AuthForbidden.WithMessage(err.Error())
			}
			if errors.Is(err, proc.ErrLeaseNotFound) {
				return nil, errno.NotFound.WithMessage("Lease not found.").
					WithDetails(map[string]string{"entity": "lease", "entity_id": req.LeaseID})
			}
			return nil, err
		}
		s.finalizeReclaimedLeases(rawReport.LeaseIDs)
		pruned := s.pruneExitedTerminals(ownerScope)
		report := s.buildSpaceCleanupReport(ctx, rawReport, closedTabs, prePorts, pruned)
		return &SpaceCleanupResponse{OK: true, Report: report}, nil
	}
	if req.AllOwned {
		s.ReconcileExitedLeases(ctx, ownerScope)
		owned := s.leases.List(ownerScope, false)
		closedTabs := s.countBrowserTabsForLeases(owned)
		prePorts := s.scanLeasesListeningPorts(ctx, owned)

		rawReport := s.leases.ReclaimAllOwned(ctx, ownerScope, "cli_cleanup_all_owned")
		s.purgeScopeMetadata(ownerScope, owned)
		s.finalizeReclaimedLeases(rawReport.LeaseIDs)
		pruned := s.pruneExitedTerminals(ownerScope)
		report := s.buildSpaceCleanupReport(ctx, rawReport, closedTabs, prePorts, pruned)
		return &SpaceCleanupResponse{OK: true, Report: report}, nil
	}
	return nil, errno.ValidationError.WithMessage("Specify lease_id or all_owned=true.")
}

// ReclaimRun reclaims all run-level leases associated with runID, cleans up
// in-memory tab/terminal tracking, and broadcasts cleanup_lease commands.
func (s *Service) ReclaimRun(ctx context.Context, runID string) proc.CleanupReport {
	if s == nil || s.leases == nil || strings.TrimSpace(runID) == "" {
		return proc.CleanupReport{}
	}
	report := s.leases.ReclaimForRun(ctx, strings.TrimSpace(runID))
	s.finalizeReclaimedLeases(report.LeaseIDs)
	return report
}

// ReclaimSession reclaims all non-manual leases associated with sessionID,
// cleans up in-memory tab/terminal tracking, and broadcasts cleanup_lease commands.
func (s *Service) ReclaimSession(ctx context.Context, sessionID, reason string) proc.CleanupReport {
	if s == nil || s.leases == nil || strings.TrimSpace(sessionID) == "" {
		return proc.CleanupReport{}
	}
	report := s.leases.ReclaimForSession(ctx, strings.TrimSpace(sessionID), reason)
	s.finalizeReclaimedLeases(report.LeaseIDs)
	return report
}

// ReclaimItem reclaims all acceptance-level leases bound to itemID, cleans up
// in-memory tab/terminal tracking, and broadcasts cleanup_lease commands.
func (s *Service) ReclaimItem(ctx context.Context, itemID, reason string) proc.CleanupReport {
	if s == nil || s.leases == nil || strings.TrimSpace(itemID) == "" {
		return proc.CleanupReport{}
	}
	report := s.leases.ReclaimForItem(ctx, strings.TrimSpace(itemID), reason)
	s.finalizeReclaimedLeases(report.LeaseIDs)
	return report
}

// ReclaimExpired reclaims all acceptance-level leases whose idle TTL has
// expired, cleans up metadata, and broadcasts cleanup_lease commands.
func (s *Service) ReclaimExpired(ctx context.Context) proc.CleanupReport {
	if s == nil || s.leases == nil {
		return proc.CleanupReport{}
	}
	report := s.leases.ReclaimExpiredAcceptance(ctx)
	s.finalizeReclaimedLeases(report.LeaseIDs)
	return report
}

func (s *Service) finalizeReclaimedLeases(leaseIDs []string) {
	if len(leaseIDs) == 0 {
		return
	}
	snapByID := make(map[string]proc.LeaseSnapshot, len(leaseIDs))
	if s.leases != nil {
		for _, snap := range s.leases.List("", true) {
			snapByID[snap.LeaseID] = snap
		}
	}
	for _, lid := range leaseIDs {
		if strings.TrimSpace(lid) == "" {
			continue
		}
		s.purgeLeaseMetadata(lid)
		snap, ok := snapByID[lid]
		if !ok {
			continue
		}
		botID, fallbackSID, _ := strings.Cut(snap.OwnerScope, ":")
		sessID := strings.TrimSpace(snap.SessionID)
		if sessID == "" {
			sessID = strings.TrimSpace(fallbackSID)
		}
		if strings.TrimSpace(botID) == "" {
			continue
		}
		cmdID := fmt.Sprintf("cmd_%d", s.cmdSeq.Add(1))
		payload := workbenchCommandPayload{
			CommandID: cmdID,
			Action:    "cleanup_lease",
			BotID:     botID,
			SessionID: sessID,
			LeaseID:   lid,
		}
		s.publishWorkbenchCommand(sessID, "native", snap.RunID, payload)
	}
}

func (s *Service) publishWorkbenchCommand(sessionID, harness, runID string, payload workbenchCommandPayload) {
	if s.sessionPub != nil && strings.TrimSpace(sessionID) != "" {
		s.sessionPub.PublishSessionEvent(sessionID, "workbench.command", harness, runID, payload)
	}
	if s.globalPub != nil {
		scope := map[string]string{}
		if strings.TrimSpace(payload.BotID) != "" {
			scope["bot_id"] = strings.TrimSpace(payload.BotID)
		}
		if strings.TrimSpace(sessionID) != "" {
			scope["session_id"] = strings.TrimSpace(sessionID)
		}
		s.globalPub.PublishNamed("workbench.command", "workbench", payload.CommandID, "command", nil, payload, scope, 0)
	}
}

func (s *Service) purgeLeaseMetadata(leaseID string) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	delete(s.activeLeaseIDs, leaseID)
	delete(s.browserTabs, leaseID)
	for k, ref := range s.namedTerms {
		if ref.leaseID == leaseID {
			delete(s.namedTerms, k)
		}
	}
	if refs, ok := s.leaseOrigins[leaseID]; ok {
		for _, ref := range refs {
			if origins := s.openedOrigins[ref.ownerScope]; origins != nil {
				delete(origins, ref.originKey)
				if len(origins) == 0 {
					delete(s.openedOrigins, ref.ownerScope)
				}
			}
		}
		delete(s.leaseOrigins, leaseID)
	}
}

func (s *Service) purgeScopeMetadata(ownerScope string, leases []proc.LeaseSnapshot) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	for _, sn := range leases {
		delete(s.activeLeaseIDs, sn.LeaseID)
		delete(s.browserTabs, sn.LeaseID)
		delete(s.leaseOrigins, sn.LeaseID)
	}
	prefix := ownerScope + "::"
	for k := range s.namedTerms {
		if strings.HasPrefix(k, prefix) {
			delete(s.namedTerms, k)
		}
	}
	delete(s.openedOrigins, ownerScope)
}

func (s *Service) emitCommandAndAwaitAck(
	ctx context.Context,
	caller CallerScope,
	payload workbenchCommandPayload,
) (string, string) {
	cmdID := fmt.Sprintf("cmd_%d", s.cmdSeq.Add(1))
	payload.CommandID = cmdID
	if payload.BotID == "" {
		payload.BotID = caller.BotID
	}
	if payload.SessionID == "" {
		payload.SessionID = caller.SessionID
	}
	if s.sessionPub == nil && s.globalPub == nil {
		return cmdID, "headless_ready"
	}
	// A desktop GUI viewing another Bot Space or Mission Control subscribes to
	// Global SSE (?client=gui) rather than this session's stream, so check both
	// session subscribers and active GUI subscribers before falling back to
	// headless_ready.
	hasSub := (s.sessionPub != nil && s.sessionPub.SubscriberCount(caller.SessionID) > 0) ||
		s.activeGUISubscriberCount() > 0
	var waiter chan AckRecord
	if hasSub && s.ackWait > 0 {
		waiter = make(chan AckRecord, 1)
		s.ackMu.Lock()
		s.ackWaiters[cmdID] = waiter
		s.ackMu.Unlock()
	}

	harness := caller.Harness
	if harness == "" {
		harness = "native"
	}
	s.publishWorkbenchCommand(caller.SessionID, harness, caller.RunID, payload)
	if waiter == nil {
		return cmdID, "headless_ready"
	}

	timer := time.NewTimer(s.ackWait)
	defer timer.Stop()
	select {
	case rec := <-waiter:
		return cmdID, rec.Status
	case <-timer.C:
		s.ackMu.Lock()
		if s.ackWaiters[cmdID] == waiter {
			delete(s.ackWaiters, cmdID)
		}
		s.ackMu.Unlock()
		return cmdID, "pending"
	case <-ctx.Done():
		s.ackMu.Lock()
		if s.ackWaiters[cmdID] == waiter {
			delete(s.ackWaiters, cmdID)
		}
		s.ackMu.Unlock()
		return cmdID, "pending"
	}
}

func (s *Service) findReusableTerminal(ownerScope, name string) (reusableTerminalRef, bool) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	ref, ok := s.namedTerms[ownerScope+"::"+name]
	return ref, ok
}

func (s *Service) recordNamedTerm(ownerScope, name, leaseID, termID string) {
	s.metaMu.Lock()
	s.namedTerms[ownerScope+"::"+name] = reusableTerminalRef{
		leaseID:    leaseID,
		terminalID: termID,
		name:       name,
	}
	s.metaMu.Unlock()
}

func (s *Service) clearNamedTerm(ownerScope, name, termID string) {
	s.metaMu.Lock()
	if cur, ok := s.namedTerms[ownerScope+"::"+name]; ok && cur.terminalID == termID {
		delete(s.namedTerms, ownerScope+"::"+name)
	}
	s.metaMu.Unlock()
}

// ---------------------------------------------------------------------------
// BrowserOpen, FileOpen, and Stage
// ---------------------------------------------------------------------------

// BrowserOpen validates a browser URL (http(s) or managed worktree / bot
// workspace / item artifacts local .html), optionally opens or reuses a managed
// browser tab via ManagedBrowserOpener, and emits a workbench.command open_tab
// event unless req.NoOpen is true.
func (s *Service) BrowserOpen(
	ctx context.Context,
	caller CallerScope,
	req SpaceBrowserOpenRequest,
) (*SpaceBrowserOpenResponse, error) {
	wtID, rawWTPath, botName, err := s.assertCallerRawScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	scratchDir := s.ScratchDirFor(caller.SessionID)
	validated, err := s.validateBrowserURL(ctx, caller, req.URL, wtID, rawWTPath, scratchDir)
	if err != nil {
		return nil, err
	}
	safeURL := validated.URL
	pane := paneForSplit(req.Split)
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)
	var leaseIDPtr *string
	if strings.TrimSpace(req.LeaseID) != "" {
		if err := s.assertLeaseOwned(req.LeaseID, ownerScope); err != nil {
			return nil, err
		}
		lid := req.LeaseID
		leaseIDPtr = &lid
	}

	if req.NoOpen {
		return &SpaceBrowserOpenResponse{
			OK:          true,
			URL:         safeURL,
			Pane:        pane,
			TabKind:     "browser",
			ReuseOrigin: req.ReuseOrigin,
			Reused:      false,
			NoOpen:      true,
			LeaseID:     leaseIDPtr,
			AckStatus:   "skipped",
		}, nil
	}

	var browserTabID *string
	reused := false
	if opener := s.getBrowserOpener(); opener != nil {
		openRes, oErr := opener.OpenOrReuseTab(ctx, ManagedBrowserOpenInput{
			URL:         safeURL,
			ReuseOrigin: req.ReuseOrigin,
			Title:       req.Title,
			BotID:       caller.BotID,
			SessionID:   caller.SessionID,
			RunID:       caller.RunID,
			WorktreeID:  wtID,
			LeaseID:     strings.TrimSpace(req.LeaseID),
		})
		if oErr != nil {
			return nil, oErr
		}
		reused = openRes.Reused
		if tid := strings.TrimSpace(openRes.BrowserTabID); tid != "" {
			browserTabID = &tid
		}
		if u := strings.TrimSpace(openRes.URL); u != "" {
			safeURL = u
		}
	} else {
		reused = s.trackOpenedOrigin(ownerScope, strings.TrimSpace(req.LeaseID), safeURL, req.ReuseOrigin)
	}

	if leaseIDPtr != nil && !reused {
		s.metaMu.Lock()
		s.browserTabs[*leaseIDPtr]++
		s.metaMu.Unlock()
	}

	reuseOrigin := req.ReuseOrigin
	payload := workbenchCommandPayload{
		Action:           "open_tab",
		BotID:            caller.BotID,
		BotName:          botName,
		TabKind:          "browser",
		Pane:             pane,
		Focus:            req.Focus,
		URL:              safeURL,
		ReuseOrigin:      &reuseOrigin,
		RootKind:         string(validated.RootKind),
		RootID:           validated.RootID,
		AllowedLocalRoot: validated.AllowedLocalRoot,
		Title:            req.Title,
		Summary:          req.Summary,
	}
	if browserTabID != nil {
		payload.BrowserTabID = *browserTabID
	}
	if leaseIDPtr != nil {
		payload.LeaseID = *leaseIDPtr
	}
	cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, payload)
	return &SpaceBrowserOpenResponse{
		OK:           true,
		CommandID:    cmdID,
		URL:          safeURL,
		Pane:         pane,
		TabKind:      "browser",
		ReuseOrigin:  req.ReuseOrigin,
		Reused:       reused,
		NoOpen:       false,
		BrowserTabID: browserTabID,
		LeaseID:      leaseIDPtr,
		AckStatus:    ackStatus,
	}, nil
}

// FileOpen validates a confined file path across worktree, bot_workspace,
// item_artifacts, and session_scratch scope roots, emitting a
// workbench.command open_tab event carrying explicit root_kind/root_id metadata
// (unlined HTML opens as tab_kind="browser" with allowed_local_root).
func (s *Service) FileOpen(
	ctx context.Context,
	caller CallerScope,
	req SpaceFileOpenRequest,
) (*SpaceFileOpenResponse, error) {
	wtID, rawWTPath, botName, err := s.assertCallerRawScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	scratchDir := s.ScratchDirFor(caller.SessionID)
	bounds := s.makeFileScopeBounds(caller, wtID, rawWTPath, scratchDir)
	target, err := s.resolveWorkbenchFileTarget(ctx, caller, bounds, req.Path, false)
	if err != nil {
		return nil, err
	}
	pane := paneForSplit(req.Split)
	ext := strings.ToLower(filepath.Ext(target.AbsPath))
	isHTML := ext == ".html" || ext == ".htm"
	rootKind := string(target.Root.Kind)
	rootID := target.Root.ID

	if isHTML && req.Line == nil && (req.Mode == "" || req.Mode == "preview") {
		if err := s.assertBrowserLocalHTMLAllowedForTarget(target, scratchDir, bounds.worktreeID, bounds.worktreeRoot); err != nil {
			return nil, err
		}
		fileURI := localPathToFileURI(target.AbsPath)
		title := req.Title
		if title == "" {
			title = filepath.Base(target.AbsPath)
		}
		cmdID, ackStatus := s.emitCommandAndAwaitAck(ctx, caller, workbenchCommandPayload{
			Action:           "open_tab",
			BotID:            caller.BotID,
			BotName:          botName,
			TabKind:          "browser",
			Pane:             pane,
			Focus:            req.Focus,
			URL:              fileURI,
			RootKind:         rootKind,
			RootID:           rootID,
			AllowedLocalRoot: target.Root.Dir,
			Title:            title,
		})
		return &SpaceFileOpenResponse{
			OK:        true,
			CommandID: cmdID,
			TabKind:   "browser",
			Pane:      pane,
			RootKind:  &rootKind,
			RootID:    &rootID,
			URL:       &fileURI,
			AckStatus: ackStatus,
		}, nil
	}

	displayPath := target.RelPosix
	if target.Root.Kind != wsfiles.FileScopeRootWorktree {
		displayPath = target.Root.scopeRoot().FormatScopedPath(target.RelPosix)
	}
	mode := resolveEffectiveFileMode(ext, req.Line, req.Mode)
	title := req.Title
	if title == "" {
		title = filepath.Base(target.AbsPath)
	}
	payload := workbenchCommandPayload{
		Action:   "open_tab",
		BotID:    caller.BotID,
		BotName:  botName,
		TabKind:  "file",
		Pane:     pane,
		Focus:    req.Focus,
		FilePath: displayPath,
		RootKind: rootKind,
		RootID:   rootID,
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
		RootKind:  &rootKind,
		RootID:    &rootID,
		Line:      req.Line,
		ViewMode:  &mode,
		AckStatus: ackStatus,
	}, nil
}

// Stage atomically launches a terminal service, waits for readiness probes, and
// optionally opens (or reuses) the preview URL in the workbench browser and
// managed browser tab; any failure rolls back the newly created lease.
func (s *Service) Stage(
	ctx context.Context,
	caller CallerScope,
	req SpaceStageRequest,
) (*SpaceStageResponse, error) {
	targetURL, err := resolveStageTargetURL(req)
	if err != nil {
		return nil, err
	}
	wtID, rawWTPath, _, err := s.assertCallerRawScope(ctx, caller, req.BotID, req.SessionID, req.WorktreeID)
	if err != nil {
		return nil, err
	}
	validatedURL := ""
	if targetURL != "" {
		scratchDir := s.ScratchDirFor(caller.SessionID)
		validated, vErr := s.validateBrowserURL(ctx, caller, targetURL, wtID, rawWTPath, scratchDir)
		if vErr != nil {
			return nil, vErr
		}
		validatedURL = validated.URL
	}

	stageLease := req.Lease
	if stageLease == "" {
		stageLease = proc.LeaseLevelAcceptance
	}
	termRes, err := s.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         req.Cmd,
		Name:        req.Name,
		Reuse:       req.Reuse,
		WaitPort:    req.WaitPort,
		WaitHTTP:    req.WaitHTTP,
		WaitPattern: req.WaitPattern,
		Timeout:     req.Timeout,
		Lease:       stageLease,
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

	if req.NoOpen {
		return &SpaceStageResponse{
			OK:                true,
			TerminalID:        termRes.TerminalID,
			PGID:              termRes.PGID,
			LeaseID:           termRes.LeaseID,
			LeaseLevel:        termRes.LeaseLevel,
			URL:               validatedURL,
			Pane:              paneForSplit(req.Split),
			ReadyMS:           termRes.ReadyMS,
			ReusedTerminal:    termRes.Reused,
			Reused:            false,
			NoOpen:            true,
			TerminalCommandID: termRes.CommandID,
			BrowserCommandID:  "",
			AckStatus:         termRes.AckStatus,
		}, nil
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
			s.purgeLeaseMetadata(termRes.LeaseID)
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
		Reused:            browserRes.Reused,
		NoOpen:            false,
		BrowserTabID:      browserRes.BrowserTabID,
		TerminalCommandID: termRes.CommandID,
		BrowserCommandID:  browserRes.CommandID,
		AckStatus:         browserRes.AckStatus,
	}, nil
}

// ---------------------------------------------------------------------------
// TerminalRun + Lease Attachment
// ---------------------------------------------------------------------------

// TerminalRun starts or reuses a managed PTY terminal, attaches a 4-level lease,
// emits workbench.command, and verifies TCP/HTTP/regex readiness (or waits for
// natural process exit when req.WaitExit is true).
func (s *Service) TerminalRun(
	ctx context.Context,
	caller CallerScope,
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
	// Hold a probe guard while emitCommandAndAwaitAck + waitForProbes/waitForTerminalExit
	// run so the background PTY exit hook never deletes the terminal before
	// readiness errors or WaitExit tail output are read.
	s.beginTerminalProbe(termID)
	probeEnded := false
	releaseProbe := func(reconcileIfExited bool) {
		if probeEnded {
			return
		}
		probeEnded = true
		s.endTerminalProbe(termID)
		if reconcileIfExited {
			s.reconcileTerminalIfExited(ctx, ownerScope, termID)
		}
	}
	defer releaseProbe(false)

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

	if req.WaitExit {
		exitOut, exitErr := s.waitForTerminalExit(ctx, termID, waitRe, timeout, req.TailLines)
		if exitErr != nil {
			return nil, s.rollbackProbeFailure(ctx, ownerScope, leaseSnap.LeaseID, termName, termID, reused, exitErr)
		}
		releaseProbe(true)
		exitCode := exitOut.exitCode
		cmdOK := exitCode == 0
		leaseReleased := !s.hasActiveLease(ownerScope, leaseSnap.LeaseID)
		return &SpaceTerminalRunResponse{
			OK:             true,
			TerminalID:     termID,
			PGID:           pgid,
			Name:           termName,
			Reused:         reused,
			LeaseID:        leaseSnap.LeaseID,
			LeaseLevel:     leaseSnap.Level,
			ReadyMS:        exitOut.readyMS,
			MatchedPattern: exitOut.matchedPattern,
			Exited:         true,
			ExitCode:       &exitCode,
			CommandOK:      &cmdOK,
			TailOutput:     exitOut.tailOutput,
			LeaseReleased:  leaseReleased,
			CommandID:      &cmdID,
			AckStatus:      ackStatus,
		}, nil
	}

	probeOut, probeErr := s.waitForProbes(ctx, termID, req.WaitPort, waitHTTPURL, waitRe, timeout)
	if probeErr != nil {
		return nil, s.rollbackProbeFailure(ctx, ownerScope, leaseSnap.LeaseID, termName, termID, reused, probeErr)
	}
	releaseProbe(true)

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

func (s *Service) rollbackProbeFailure(
	ctx context.Context,
	ownerScope, leaseID, termName, termID string,
	reused bool,
	probeErr error,
) error {
	if reused {
		return probeErr
	}
	s.snapshotTerminalStateByID(termID)
	report, _ := s.leases.ReclaimLease(context.WithoutCancel(ctx), leaseID, ownerScope, "probe_failed_rollback")
	s.clearNamedTerm(ownerScope, termName, termID)
	s.purgeLeaseMetadata(leaseID)
	if eno, ok := errno.AsError(probeErr); ok {
		details := map[string]string{
			"terminal_id":            termID,
			"rolled_back":            "true",
			"rollback_stopped_count": strconv.Itoa(report.StoppedCount),
			"rollback_failed_count":  strconv.Itoa(report.FailedCount),
		}
		for k, v := range eno.Details() {
			details[k] = v
		}
		return eno.WithDetails(details)
	}
	return probeErr
}

func validateTerminalRunProbeParams(
	req SpaceTerminalRunRequest,
) (waitHTTPURL string, waitRe *regexp.Regexp, timeout time.Duration, level proc.LeaseLevel, err error) {
	if req.WaitExit && (req.WaitPort != nil || strings.TrimSpace(req.WaitHTTP) != "") {
		return "", nil, 0, "", errno.ValidationError.WithMessage(
			"wait_exit cannot be combined with wait_port or wait_http.",
		)
	}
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

func (s *Service) tryReuseWorkbenchTerminal(
	ctx context.Context,
	caller CallerScope,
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
	s.trackActiveLease(ls.LeaseID)
	return ref.terminalID, snap.PGID, ls, true
}

func (s *Service) acquireOrSpawnWorkbenchTerminal(
	ctx context.Context,
	caller CallerScope,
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
			return "", 0, proc.LeaseSnapshot{}, false, errno.AuthForbidden.WithMessage(err.Error())
		}
		return "", 0, proc.LeaseSnapshot{}, false, errno.ValidationError.WithMessage(err.Error())
	}
	createdLeaseID := leaseSnap.LeaseID
	s.trackActiveLease(createdLeaseID)
	committed := false
	defer func() {
		if !committed && leaseCreated {
			_, _ = s.leases.ReclaimLease(context.WithoutCancel(ctx), createdLeaseID, ownerScope, "terminal_spawn_rollback")
			s.purgeLeaseMetadata(createdLeaseID)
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
	cmdArgs := wsterm.BuildShellCommandArgs(resolvedShell, req.Cmd)
	snap, err := s.terminals.CreateTerminal(ctx, wsterm.CreateInput{
		WorktreeID:   effWTID,
		WorktreePath: wtRoot,
		Cwd:          req.Cwd,
		Shell:        resolvedShell,
		Args:         cmdArgs,
		Command:      req.Cmd,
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
	s.recordTermMeta(&workbenchTerminalMeta{
		terminalID:    snap.ID,
		name:          termName,
		cmd:           req.Cmd,
		leaseID:       createdLeaseID,
		ownerScope:    ownerScope,
		worktreeID:    effWTID,
		startedAt:     snap.CreatedAt,
		declaredPorts: ports,
		lastPGID:      snap.PGID,
	})
	s.recordNamedTerm(ownerScope, termName, createdLeaseID, snap.ID)
	committed = true
	return snap.ID, snap.PGID, leaseSnap, false, nil
}

func (s *Service) hasActiveLease(ownerScope, leaseID string) bool {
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
func (s *Service) attachWorkbenchTerminalLease(
	leaseID, termName string,
	snap *wsterm.Snapshot,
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

func (s *Service) isPrematureAttachExit(terminalID string, pid int, attachErr error) bool {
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
