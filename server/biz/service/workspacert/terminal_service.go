package workspacert

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/pty"
)

const maxRetainedExitedTerminals = 32

// TerminalServiceConfig configures PTY terminal quotas, defaults, and hooks.
type TerminalServiceConfig struct {
	DB               *dal.DBPair
	PTYManager       *pty.Manager
	CredentialFilter *CredentialFilter
	GlobalBus        GlobalEventPublisher
	PortInvalidator  func(worktreeID string)
	DefaultShell     string
	LoginShell       bool
	TermEnv          string
	DefaultCols      int
	DefaultRows      int
	Clock            func() time.Time
}

// RootPIDEntry associates an optional terminal ID with a running root PID.
type RootPIDEntry struct {
	TerminalID *string
	PID        int
}

// ManagedTerminal wraps a pkg/pty.ManagedSession with Ello terminal metadata,
// attached-client reference counting, and foreground process inspection.
type ManagedTerminal struct {
	id         string
	worktreeID string
	cwd        string
	shell      string
	title      string
	createdAt  string
	managed    *pty.ManagedSession

	attached atomic.Int64

	mu       sync.Mutex
	exitedAt *string
}

// ID returns the unique terminal identifier (prefixed with "term_").
func (t *ManagedTerminal) ID() string { return t.id }

// WorktreeID returns the owning worktree identifier.
func (t *ManagedTerminal) WorktreeID() string { return t.worktreeID }

// PID returns the root shell OS process identifier.
func (t *ManagedTerminal) PID() int { return t.managed.Session.PID() }

// Size returns the current terminal (cols, rows).
func (t *ManagedTerminal) Size() (int, int) { return t.managed.Session.Size() }

// Status returns "running" or "exited".
func (t *ManagedTerminal) Status() string {
	if _, exited := t.managed.Session.ExitCode(); exited || t.managed.Session.IsClosed() {
		return "exited"
	}
	return "running"
}

// ExitCode returns (code, true) once the PTY process has exited.
func (t *ManagedTerminal) ExitCode() (int, bool) {
	return t.managed.Session.ExitCode()
}

// Write forwards input bytes to the underlying PTY session.
func (t *ManagedTerminal) Write(p []byte) (int, error) {
	if t.Status() == "exited" {
		return 0, errno.Conflict.WithMessage("Terminal process has already exited.")
	}
	return t.managed.Session.Write(p)
}

// Resize updates the PTY window dimensions.
func (t *ManagedTerminal) Resize(cols, rows int) error {
	if t.Status() == "exited" {
		return errno.Conflict.WithMessage("Terminal process has already exited.")
	}
	if err := t.managed.Session.Resize(cols, rows); err != nil {
		if errors.Is(err, pty.ErrInvalidDimensions) {
			return errno.InvalidParameter.WithMessage(err.Error())
		}
		if errors.Is(err, pty.ErrSessionClosed) {
			return errno.Conflict.WithMessage("Terminal process has already exited.")
		}
		return err
	}
	return nil
}

// SendSignal delivers a portable terminal signal to the PTY session.
func (t *ManagedTerminal) SendSignal(sig pty.SignalName) error {
	if t.Status() == "exited" {
		return errno.Conflict.WithMessage("Terminal process has already exited.")
	}
	var signaler interface {
		SendSignal(pty.SignalName) error
	} = t.managed.Session
	if err := signaler.SendSignal(sig); err != nil {
		if errors.Is(err, pty.ErrUnsupportedSignal) {
			return errno.InvalidParameter.WithMessage(err.Error())
		}
		if errors.Is(err, pty.ErrSessionClosed) {
			return errno.Conflict.WithMessage("Terminal process has already exited.")
		}
		return err
	}
	return nil
}

// Subscribe atomically snapshots the UTF-8-aligned ring buffer and subscribes
// to live PTY output/exit events.
func (t *ManagedTerminal) Subscribe() *pty.Subscription {
	return t.managed.Subscribe()
}

// RingBuffer returns the terminal's bounded scrollback ring buffer.
func (t *ManagedTerminal) RingBuffer() *pty.ByteRingBuffer {
	return t.managed.RingBuffer()
}

// AttachClient increments the active WebSocket client counter and returns an
// idempotent detach function.
func (t *ManagedTerminal) AttachClient() func() {
	t.attached.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			t.attached.Add(-1)
		})
	}
}

// ForegroundProcessState reports whether an active child process is running
// under the shell and its human-readable label.
func (t *ManagedTerminal) ForegroundProcessState(ctx context.Context) (bool, string) {
	if t.Status() != "running" {
		return false, ""
	}
	meta := collectProcessMetadata(ctx, t.PID())
	if !meta.HasActiveForegroundProcess {
		return false, ""
	}
	if meta.ForegroundProcess != nil {
		if meta.ForegroundProcess.Name != "" {
			return true, meta.ForegroundProcess.Name
		}
		return true, meta.ForegroundProcess.Cmdline
	}
	return true, ""
}

// Snapshot captures a read-only TerminalSnapshot including live foreground process metadata.
func (t *ManagedTerminal) Snapshot(ctx context.Context) *TerminalSnapshot {
	cols, rows := t.Size()
	status := t.Status()
	var exitCode *int
	if code, exited := t.ExitCode(); exited {
		c := code
		exitCode = &c
	}
	t.mu.Lock()
	exitedAt := t.exitedAt
	t.mu.Unlock()

	var meta TerminalProcessMetadata
	if status == "running" {
		meta = collectProcessMetadata(ctx, t.PID())
	} else {
		meta.ShellPID = t.PID()
		meta.PGID = t.PID()
	}
	pgid := meta.PGID
	if pgid <= 0 {
		pgid = t.PID()
	}
	if pgid <= 0 {
		pgid = 1
	}
	pid := t.PID()
	if pid <= 0 {
		pid = 1
	}
	return &TerminalSnapshot{
		ID:                         t.id,
		WorktreeID:                 t.worktreeID,
		Cwd:                        t.cwd,
		Shell:                      t.shell,
		Title:                      t.title,
		Cols:                       cols,
		Rows:                       rows,
		Status:                     status,
		PID:                        pid,
		PGID:                       pgid,
		ExitCode:                   exitCode,
		HasActiveForegroundProcess: meta.HasActiveForegroundProcess,
		ForegroundProcess:          meta.ForegroundProcess,
		ActiveProcessCount:         meta.ActiveProcessCount,
		AttachedClients:            int(max(0, t.attached.Load())),
		CreatedAt:                  t.createdAt,
		ExitedAt:                   exitedAt,
	}
}

// TerminalService manages workspace PTY terminals (HTTP-155..157, HTTP-189..190).
type TerminalService struct {
	db              *dal.DBPair
	ptyMgr          *pty.Manager
	credFilter      *CredentialFilter
	globalBus       GlobalEventPublisher
	portInvalidator func(worktreeID string)
	defaultShell    string
	loginShell      bool
	termEnv         string
	defaultCols     int
	defaultRows     int
	clock           func() time.Time

	mu        sync.Mutex
	terminals map[string]*ManagedTerminal
	draining  bool
	wg        sync.WaitGroup
}

// NewTerminalService constructs a TerminalService backed by pkg/pty.Manager.
func NewTerminalService(cfg TerminalServiceConfig) *TerminalService {
	mgr := cfg.PTYManager
	if mgr == nil {
		mgr = pty.NewManager(pty.ManagerConfig{})
	}
	cf := cfg.CredentialFilter
	if cf == nil {
		cf = NewCredentialFilter(CredentialFilterConfig{})
	}
	cols := cfg.DefaultCols
	if cols <= 0 {
		cols = 80
	}
	rows := cfg.DefaultRows
	if rows <= 0 {
		rows = 24
	}
	termEnv := cfg.TermEnv
	if termEnv == "" {
		termEnv = "xterm-256color"
	}
	clk := cfg.Clock
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	return &TerminalService{
		db:              cfg.DB,
		ptyMgr:          mgr,
		credFilter:      cf,
		globalBus:       cfg.GlobalBus,
		portInvalidator: cfg.PortInvalidator,
		defaultShell:    cfg.DefaultShell,
		loginShell:      cfg.LoginShell,
		termEnv:         termEnv,
		defaultCols:     cols,
		defaultRows:     rows,
		clock:           clk,
		terminals:       make(map[string]*ManagedTerminal),
	}
}

// DefaultShell returns the configured default shell override, if any.
func (s *TerminalService) DefaultShell() string {
	return s.defaultShell
}

// IsDraining reports whether Close has been initiated on TerminalService.
func (s *TerminalService) IsDraining() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.draining
}

// CreateTerminal spawns a real cross-platform PTY terminal in worktreeID (HTTP-190).
func (s *TerminalService) CreateTerminal(ctx context.Context, in CreateTerminalInput) (*TerminalSnapshot, error) {
	if s.IsDraining() {
		return nil, errno.ServerDraining
	}
	cols := in.Cols
	if cols == 0 {
		cols = s.defaultCols
	}
	rows := in.Rows
	if rows == 0 {
		rows = s.defaultRows
	}
	if cols < pty.MinCols || cols > pty.MaxCols || rows < pty.MinRows || rows > pty.MaxRows {
		return nil, errno.InvalidParameter.WithMessage("Terminal cols/rows out of allowed bounds.")
	}

	wtRoot, err := s.resolveWorktreePath(ctx, in.WorktreeID, in.WorktreePath)
	if err != nil {
		return nil, err
	}
	resolvedCwd, err := ValidateTerminalCwd(wtRoot, in.Cwd)
	if err != nil {
		return nil, err
	}
	resolvedShell, err := ResolveShell(in.Shell, s.defaultShell)
	if err != nil {
		return nil, err
	}
	args, err := BuildShellArgs(resolvedShell, in.Args, s.loginShell)
	if err != nil {
		return nil, err
	}
	env := s.credFilter.SanitizeEnv(nil, in.Env, resolvedCwd, s.termEnv)
	tid, err := constants.NewPrefixedID(PrefixTerminal)
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = filepath.Base(resolvedShell)
	}

	managed, err := s.ptyMgr.Create(ctx, pty.CreateRequest{
		ID:         tid,
		WorktreeID: in.WorktreeID,
		Cols:       cols,
		Rows:       rows,
		Dir:        resolvedCwd,
		Env:        env,
		Command:    resolvedShell,
		Args:       args,
	})
	if err != nil {
		if errors.Is(err, pty.ErrSessionLimitReached) {
			return nil, errno.RateLimited.WithMessage("Maximum number of active terminals reached.")
		}
		return nil, fmt.Errorf("create pty terminal: %w", err)
	}

	term := &ManagedTerminal{
		id:         tid,
		worktreeID: in.WorktreeID,
		cwd:        resolvedCwd,
		shell:      resolvedShell,
		title:      title,
		createdAt:  dal.FormatISO(s.clock()),
		managed:    managed,
	}

	s.mu.Lock()
	if s.draining {
		s.mu.Unlock()
		_ = s.ptyMgr.Delete(tid)
		return nil, errno.ServerDraining
	}
	s.terminals[tid] = term
	s.wg.Add(1)
	s.mu.Unlock()

	gopool.CtxGo(context.WithoutCancel(ctx), func() {
		defer s.wg.Done()
		s.watchTerminalExit(term)
	})

	if s.portInvalidator != nil {
		s.portInvalidator(in.WorktreeID)
	}
	s.emitTerminalEvent("created", term)
	return term.Snapshot(ctx), nil
}

func (s *TerminalService) watchTerminalExit(term *ManagedTerminal) {
	<-term.managed.Done()
	ts := dal.FormatISO(s.clock())
	term.mu.Lock()
	term.exitedAt = &ts
	term.mu.Unlock()

	s.mu.Lock()
	_, stillTracked := s.terminals[term.id]
	if stillTracked {
		s.pruneExitedLocked()
	}
	s.mu.Unlock()

	if stillTracked {
		s.emitTerminalEvent("updated", term)
	}
}

func (s *TerminalService) pruneExitedLocked() {
	exited := make([]*ManagedTerminal, 0)
	for _, t := range s.terminals {
		if t.Status() == "exited" {
			exited = append(exited, t)
		}
	}
	overflow := len(exited) - maxRetainedExitedTerminals
	if overflow <= 0 {
		return
	}
	sort.Slice(exited, func(i, j int) bool {
		return exited[i].createdAt < exited[j].createdAt
	})
	for _, t := range exited[:overflow] {
		delete(s.terminals, t.id)
		_ = s.ptyMgr.Delete(t.id)
	}
}

func (s *TerminalService) resolveWorktreePath(ctx context.Context, worktreeID, explicitPath string) (string, error) {
	if strings.TrimSpace(explicitPath) != "" {
		return explicitPath, nil
	}
	if s.db == nil {
		return "", errno.ResourceNotFound.WithMessage("Worktree not found.").
			WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
	}
	w := s.db.ReaderQuery.Worktree
	row, err := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return "", fmt.Errorf("load worktree %q: %w", worktreeID, err)
	}
	return row.Path, nil
}

// GetManagedTerminal returns the live ManagedTerminal handle or ResourceNotFound.
func (s *TerminalService) GetManagedTerminal(terminalID string) (*ManagedTerminal, error) {
	s.mu.Lock()
	term, ok := s.terminals[terminalID]
	s.mu.Unlock()
	if !ok {
		return nil, errno.ResourceNotFound.WithMessage("Terminal not found.").
			WithDetails(map[string]string{"entity": "terminal", "entity_id": terminalID})
	}
	return term, nil
}

// GetTerminal returns the snapshot of a single terminal.
func (s *TerminalService) GetTerminal(ctx context.Context, terminalID string) (*TerminalSnapshot, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, err
	}
	return term.Snapshot(ctx), nil
}

// ListTerminals lists terminals belonging to worktreeID (HTTP-189).
func (s *TerminalService) ListTerminals(
	ctx context.Context,
	worktreeID string,
	includeExited bool,
) (*TerminalListResponse, error) {
	if s.db != nil {
		w := s.db.ReaderQuery.Worktree
		if _, err := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage("Worktree not found.").
					WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
			}
			return nil, fmt.Errorf("load worktree %q: %w", worktreeID, err)
		}
	}

	s.mu.Lock()
	matching := make([]*ManagedTerminal, 0, len(s.terminals))
	for _, t := range s.terminals {
		if t.worktreeID != worktreeID {
			continue
		}
		if !includeExited && t.Status() != "running" {
			continue
		}
		matching = append(matching, t)
	}
	s.mu.Unlock()

	sort.Slice(matching, func(i, j int) bool {
		if matching[i].createdAt != matching[j].createdAt {
			return matching[i].createdAt < matching[j].createdAt
		}
		return matching[i].id < matching[j].id
	})
	items := make([]*TerminalSnapshot, 0, len(matching))
	for _, t := range matching {
		items = append(items, t.Snapshot(ctx))
	}
	return &TerminalListResponse{Items: items, HasMore: false}, nil
}

// ResizeTerminal updates terminal dimensions and returns the updated snapshot (HTTP-156).
func (s *TerminalService) ResizeTerminal(ctx context.Context, terminalID string, cols, rows int) (*TerminalSnapshot, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, err
	}
	if err := term.Resize(cols, rows); err != nil {
		return nil, err
	}
	return term.Snapshot(ctx), nil
}

// SignalTerminal delivers a signal to terminalID and returns the normalized signal + snapshot (HTTP-157).
func (s *TerminalService) SignalTerminal(ctx context.Context, terminalID, rawSignal string) (*SignalTerminalResponse, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, err
	}
	norm := strings.ToUpper(strings.TrimSpace(rawSignal))
	if err := term.SendSignal(pty.SignalName(norm)); err != nil {
		return nil, err
	}
	return &SignalTerminalResponse{
		Signal:   norm,
		Terminal: term.Snapshot(ctx),
	}, nil
}

// DeleteTerminal terminates and removes terminalID outside the lock (HTTP-155).
func (s *TerminalService) DeleteTerminal(ctx context.Context, terminalID string) (*DeleteTerminalResponse, error) {
	s.mu.Lock()
	term, ok := s.terminals[terminalID]
	if ok {
		delete(s.terminals, terminalID)
	}
	s.mu.Unlock()
	if !ok {
		return nil, errno.ResourceNotFound.WithMessage("Terminal not found.").
			WithDetails(map[string]string{"entity": "terminal", "entity_id": terminalID})
	}
	_ = s.ptyMgr.Delete(terminalID)
	if s.portInvalidator != nil {
		s.portInvalidator(term.worktreeID)
	}
	s.emitTerminalEvent("deleted", term)
	return &DeleteTerminalResponse{
		Deleted:  true,
		Terminal: term.Snapshot(ctx),
	}, nil
}

// SleepWorktree terminates every active terminal belonging to worktreeID.
func (s *TerminalService) SleepWorktree(_ context.Context, worktreeID string) int {
	s.mu.Lock()
	targets := make([]*ManagedTerminal, 0)
	for id, t := range s.terminals {
		if t.worktreeID == worktreeID {
			targets = append(targets, t)
			delete(s.terminals, id)
		}
	}
	s.mu.Unlock()

	for _, t := range targets {
		_ = s.ptyMgr.Delete(t.id)
		s.emitTerminalEvent("deleted", t)
	}
	if len(targets) > 0 && s.portInvalidator != nil {
		s.portInvalidator(worktreeID)
	}
	return len(targets)
}

// GetWorktreeRootPIDs returns running terminal root PIDs for PortScanner.
func (s *TerminalService) GetWorktreeRootPIDs(worktreeID string) []RootPIDEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RootPIDEntry, 0, 4)
	for _, t := range s.terminals {
		if t.worktreeID == worktreeID && t.Status() == "running" && t.PID() > 0 {
			tid := t.id
			out = append(out, RootPIDEntry{TerminalID: &tid, PID: t.PID()})
		}
	}
	return out
}

// Close drains and terminates every managed terminal and waits for all exit
// watcher goroutines to finish (zero goroutine leak).
func (s *TerminalService) Close() error {
	s.mu.Lock()
	s.draining = true
	clear(s.terminals)
	s.mu.Unlock()

	err := s.ptyMgr.CloseAll()
	s.wg.Wait()
	return err
}

func (s *TerminalService) emitTerminalEvent(op string, term *ManagedTerminal) {
	if s.globalBus == nil {
		return
	}
	cols, rows := term.Size()
	var exitCode any
	if c, exited := term.ExitCode(); exited {
		exitCode = c
	}
	s.globalBus.PublishNamed(
		"entity.changed",
		"terminal",
		term.id,
		op,
		nil,
		map[string]any{
			"worktree_id": term.worktreeID,
			"status":      term.Status(),
			"pid":         term.PID(),
			"cols":        cols,
			"rows":        rows,
			"exit_code":   exitCode,
		},
		map[string]string{"worktree_id": term.worktreeID},
		0,
	)
}
