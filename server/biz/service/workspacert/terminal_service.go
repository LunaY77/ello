package workspacert

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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

// TerminalService manages workspace PTY terminals across worktrees.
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

// CreateTerminal spawns a real cross-platform PTY terminal in worktreeID.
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

// ListTerminals lists terminals belonging to worktreeID.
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

// ResizeTerminal updates terminal dimensions and returns the updated snapshot.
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

// SignalTerminal delivers a signal to terminalID and returns the normalized signal + snapshot.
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

// DeleteTerminal terminates and removes terminalID outside the lock.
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
	var exitCode *int
	if c, exited := term.ExitCode(); exited {
		v := c
		exitCode = &v
	}
	s.globalBus.PublishNamed(
		"entity.changed",
		"terminal",
		term.id,
		op,
		nil,
		terminalEventPayload{
			WorktreeID: term.worktreeID,
			Status:     term.Status(),
			PID:        term.PID(),
			Cols:       cols,
			Rows:       rows,
			ExitCode:   exitCode,
		},
		map[string]string{"worktree_id": term.worktreeID},
		0,
	)
}
