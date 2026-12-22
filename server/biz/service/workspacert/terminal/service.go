// Package terminal manages worktree-scoped PTY terminal sessions, safe
// environment/CWD sandboxing, and cross-platform process-tree inspection.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/charmbracelet/x/ansi"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/pty"
)

const (
	// PrefixTerminal is the ID prefix for managed PTY terminal sessions.
	PrefixTerminal = "term_"
	// DefaultReadTailLines is the default number of recent lines returned by ReadTailOutput.
	DefaultReadTailLines = 100
	// MaxReadTailLines is the hard upper bound on lines returned by ReadTailOutput.
	MaxReadTailLines = 2000

	maxRetainedExitedTerminals = 32
)

// GlobalEventPublisher mirrors eventbus.GlobalEventBus.PublishNamed so
// workspace runtime services emit SSE events without a concrete bus dependency.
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

// WorktreePIDProvider supplies running root OS PIDs owned by a worktree for
// process-tree port attribution.
type WorktreePIDProvider interface {
	GetWorktreeRootPIDs(worktreeID string) []RootPIDEntry
}

// RootPIDEntry associates an optional terminal ID with a running root PID.
type RootPIDEntry struct {
	TerminalID *string
	PID        int
}

// ForegroundProcessInfo summarizes an active foreground child process inside a PTY.
type ForegroundProcessInfo struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Cmdline string `json:"cmdline"`
}

// ProcessMetadata captures process-tree activity for a PTY shell.
type ProcessMetadata struct {
	ShellPID                   int                    `json:"shell_pid"`
	PGID                       int                    `json:"pgid"`
	ForegroundPGID             *int                   `json:"foreground_pgid"`
	HasActiveForegroundProcess bool                   `json:"has_active_foreground_process"`
	ActiveProcessCount         int                    `json:"active_process_count"`
	ForegroundProcess          *ForegroundProcessInfo `json:"foreground_process"`
}

// Snapshot is the read-only snapshot DTO of a managed PTY terminal.
type Snapshot struct {
	ID                         string                 `json:"id"`
	WorktreeID                 string                 `json:"worktree_id"`
	Cwd                        string                 `json:"cwd"`
	Shell                      string                 `json:"shell"`
	Title                      string                 `json:"title"`
	Cols                       int                    `json:"cols"`
	Rows                       int                    `json:"rows"`
	Status                     string                 `json:"status"`
	PID                        int                    `json:"pid"`
	PGID                       int                    `json:"pgid"`
	ExitCode                   *int                   `json:"exit_code"`
	HasActiveForegroundProcess bool                   `json:"has_active_foreground_process"`
	ForegroundProcess          *ForegroundProcessInfo `json:"foreground_process"`
	ActiveProcessCount         int                    `json:"active_process_count"`
	AttachedClients            int                    `json:"attached_clients"`
	CreatedAt                  string                 `json:"created_at"`
	ExitedAt                   *string                `json:"exited_at"`
}

// CreateInput configures a new managed PTY terminal spawn.
type CreateInput struct {
	WorktreeID   string
	WorktreePath string
	Cwd          string
	Cols         int
	Rows         int
	Shell        string
	Args         []string
	// Command records the logical command string launched in the terminal (for
	// example, the shell script passed to Workbench TerminalRun). When empty,
	// CreateTerminal derives a display command from Args or Shell.
	Command string
	Title   string
	Env     map[string]string
}

// ListResponse is the response DTO for GET /v1/worktrees/{wid}/terminals.
type ListResponse struct {
	Items      []*Snapshot `json:"items"`
	NextCursor *string     `json:"next_cursor"`
	HasMore    bool        `json:"has_more"`
}

// DeleteResponse is the response DTO for DELETE /v1/terminals/{tid}.
type DeleteResponse struct {
	Deleted  bool      `json:"deleted"`
	Terminal *Snapshot `json:"terminal"`
}

// SignalResponse is the response DTO for POST /v1/terminals/{tid}/signal.
type SignalResponse struct {
	Signal   string    `json:"signal"`
	Terminal *Snapshot `json:"terminal"`
}

type terminalEventPayload struct {
	WorktreeID string `json:"worktree_id"`
	Status     string `json:"status"`
	PID        int    `json:"pid"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	ExitCode   *int   `json:"exit_code,omitempty"`
}

// ManagedTerminal wraps a pkg/pty.ManagedSession with Ello terminal metadata,
// attached-client reference counting, and foreground process inspection.
type ManagedTerminal struct {
	id         string
	worktreeID string
	cwd        string
	shell      string
	command    string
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

// Command returns the logical command string associated with this terminal.
func (t *ManagedTerminal) Command() string { return t.command }

// Title returns the display title assigned to this terminal.
func (t *ManagedTerminal) Title() string { return t.title }

// CreatedAt returns the RFC3339/ISO-8601 UTC creation timestamp.
func (t *ManagedTerminal) CreatedAt() string { return t.createdAt }

// Done returns a channel that closes once PTY output draining and process exit
// supervision have finished.
func (t *ManagedTerminal) Done() <-chan struct{} { return t.managed.Done() }

// PID returns the root shell OS process identifier (0 when unavailable).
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

// ForegroundProcessState reports whether an active foreground child process is
// running under the shell and its human-readable label.
func (t *ManagedTerminal) ForegroundProcessState(ctx context.Context) (bool, string) {
	if t.Status() != "running" {
		return false, ""
	}
	meta := CollectProcessMetadata(ctx, t.PID())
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

// Snapshot captures a read-only Snapshot including live foreground process metadata.
// When the underlying OS PID is unavailable (<= 0), PID and PGID remain 0 rather
// than fabricating PID 1 (init/launchd).
func (t *ManagedTerminal) Snapshot(ctx context.Context) *Snapshot {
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

	pid := max(0, t.PID())
	var meta ProcessMetadata
	if status == "running" {
		meta = CollectProcessMetadata(ctx, pid)
	} else {
		meta.ShellPID = pid
		meta.PGID = pid
	}
	pgid := meta.PGID
	if pgid <= 0 {
		pgid = pid
	}
	return &Snapshot{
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

// ServiceConfig configures PTY terminal quotas, defaults, and hooks.
type ServiceConfig struct {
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

// Service manages workspace PTY terminals across worktrees.
type Service struct {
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
	exitHooks []func(terminalID string)
	draining  bool
	wg        sync.WaitGroup
}

// NewService constructs a terminal Service backed by pkg/pty.Manager.
func NewService(cfg ServiceConfig) *Service {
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
	return &Service{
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
func (s *Service) DefaultShell() string {
	return s.defaultShell
}

// AddExitHook registers a callback invoked asynchronously (never under s.mu)
// whenever a managed PTY terminal exits naturally or after termination.
func (s *Service) AddExitHook(fn func(terminalID string)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.exitHooks = append(s.exitHooks, fn)
	s.mu.Unlock()
}

// IsDraining reports whether Close has been initiated on Service.
func (s *Service) IsDraining() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.draining
}

// CreateTerminal spawns a real cross-platform PTY terminal in worktreeID.
func (s *Service) CreateTerminal(ctx context.Context, in CreateInput) (*Snapshot, error) {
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

	displayCmd := strings.TrimSpace(in.Command)
	if displayCmd == "" {
		displayCmd = deriveDisplayCommand(resolvedShell, in.Args)
	}

	term := &ManagedTerminal{
		id:         tid,
		worktreeID: in.WorktreeID,
		cwd:        resolvedCwd,
		shell:      resolvedShell,
		command:    displayCmd,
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

func (s *Service) watchTerminalExit(term *ManagedTerminal) {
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
	hooks := slices.Clone(s.exitHooks)
	s.mu.Unlock()

	if stillTracked {
		s.emitTerminalEvent("updated", term)
	}
	// Invoke exit hooks outside s.mu so listeners (such as Workbench lease
	// reconciliation) can safely inspect or clean up terminals without deadlock.
	for _, fn := range hooks {
		fn(term.id)
	}
}

func deriveDisplayCommand(resolvedShell string, args []string) string {
	for i := 0; i < len(args)-1; i++ {
		switch strings.ToLower(strings.TrimSpace(args[i])) {
		case "-c", "/c", "-command":
			if cmd := strings.TrimSpace(args[i+1]); cmd != "" {
				return cmd
			}
		}
	}
	if len(args) > 0 {
		return strings.TrimSpace(resolvedShell + " " + strings.Join(args, " "))
	}
	return resolvedShell
}

func (s *Service) pruneExitedLocked() {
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

func (s *Service) resolveWorktreePath(ctx context.Context, worktreeID, explicitPath string) (string, error) {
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
func (s *Service) GetManagedTerminal(terminalID string) (*ManagedTerminal, error) {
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
func (s *Service) GetTerminal(ctx context.Context, terminalID string) (*Snapshot, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, err
	}
	return term.Snapshot(ctx), nil
}

// ListTerminals lists terminals belonging to worktreeID.
func (s *Service) ListTerminals(
	ctx context.Context,
	worktreeID string,
	includeExited bool,
) (*ListResponse, error) {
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
	items := make([]*Snapshot, 0, len(matching))
	for _, t := range matching {
		items = append(items, t.Snapshot(ctx))
	}
	return &ListResponse{Items: items, HasMore: false}, nil
}

// ResizeTerminal updates terminal dimensions and returns the updated snapshot.
func (s *Service) ResizeTerminal(ctx context.Context, terminalID string, cols, rows int) (*Snapshot, error) {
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
func (s *Service) SignalTerminal(ctx context.Context, terminalID, rawSignal string) (*SignalResponse, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, err
	}
	norm := strings.ToUpper(strings.TrimSpace(rawSignal))
	if err := term.SendSignal(pty.SignalName(norm)); err != nil {
		return nil, err
	}
	return &SignalResponse{
		Signal:   norm,
		Terminal: term.Snapshot(ctx),
	}, nil
}

// ReadTailOutput reads the last maxLines lines from terminalID's bounded PTY
// ring buffer, stripping ANSI escape sequences and redacting secrets via
// redactor. Values <= 0 default to DefaultReadTailLines (100); values above
// MaxReadTailLines (2000) are clamped to 2000.
func (s *Service) ReadTailOutput(terminalID string, maxLines int, redactor *eventbus.SecretRedactor) (string, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return "", err
	}
	return FormatTailOutput(term.RingBuffer().Snapshot(true), maxLines, redactor), nil
}

// FormatTailOutput normalizes raw PTY scrollback bytes into at most maxLines
// ANSI-stripped, secret-redacted lines (default 100, hard cap 2000).
func FormatTailOutput(raw []byte, maxLines int, redactor *eventbus.SecretRedactor) string {
	limit := maxLines
	if limit <= 0 {
		limit = DefaultReadTailLines
	}
	if limit > MaxReadTailLines {
		limit = MaxReadTailLines
	}
	cleaned := ansi.Strip(string(raw))
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	if redactor != nil {
		cleaned = redactor.Redact(cleaned)
	}
	rawLines := strings.Split(cleaned, "\n")
	// Drop trailing blank lines introduced by a terminating newline while
	// preserving interior output lines and ordering.
	for len(rawLines) > 0 && strings.TrimSpace(rawLines[len(rawLines)-1]) == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	if len(rawLines) == 0 {
		return ""
	}
	if len(rawLines) > limit {
		rawLines = rawLines[len(rawLines)-limit:]
	}
	for i := range rawLines {
		rawLines[i] = strings.TrimRight(rawLines[i], " \t")
	}
	return strings.Join(rawLines, "\n")
}

// KillTerminal gracefully terminates terminalID's entire process group (POSIX
// SIGTERM -> grace -> SIGKILL; Windows Job Object termination), waits for PTY
// teardown to record the final exit code, removes the terminal from active
// tracking, and returns the exited Snapshot.
func (s *Service) KillTerminal(ctx context.Context, terminalID string, grace time.Duration) (*Snapshot, error) {
	term, err := s.GetManagedTerminal(terminalID)
	if err != nil {
		return nil, err
	}
	if grace <= 0 {
		grace = proc.DefaultTermGrace
	}

	if term.Status() == "running" {
		pid := term.PID()
		terminatedByGuard := false
		if pid > 1 {
			if guard, gErr := proc.NewTreeGuard(); gErr == nil {
				if aErr := guard.Attach(pid); aErr == nil {
					_, _ = guard.Terminate(ctx, grace)
					terminatedByGuard = true
				} else {
					_ = guard.CloseWithoutKill()
				}
			}
		}
		if !terminatedByGuard && term.Status() == "running" {
			_ = term.SendSignal(pty.SignalTERM)
		}
	}

	s.mu.Lock()
	delete(s.terminals, terminalID)
	s.mu.Unlock()

	// Closing via ptyMgr.Delete closes the PTY master and waits for superviseLoop
	// to drain trailing output and record the final exit code.
	_ = s.ptyMgr.Delete(terminalID)
	if s.portInvalidator != nil {
		s.portInvalidator(term.worktreeID)
	}
	s.emitTerminalEvent("deleted", term)
	return term.Snapshot(ctx), nil
}

// DeleteTerminal terminates and removes terminalID outside the lock.
func (s *Service) DeleteTerminal(ctx context.Context, terminalID string) (*DeleteResponse, error) {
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
	return &DeleteResponse{
		Deleted:  true,
		Terminal: term.Snapshot(ctx),
	}, nil
}

// PruneExitedByIDs removes any exited (non-running) terminals matching ids
// from the service registry and underlying PTY manager without touching live
// terminals, returning the number of pruned entries.
func (s *Service) PruneExitedByIDs(ids []string) int {
	if s == nil || len(ids) == 0 {
		return 0
	}
	s.mu.Lock()
	removed := make([]*ManagedTerminal, 0, len(ids))
	for _, tid := range ids {
		term, ok := s.terminals[tid]
		if !ok || term.Status() == "running" {
			continue
		}
		delete(s.terminals, tid)
		removed = append(removed, term)
	}
	s.mu.Unlock()

	for _, term := range removed {
		_ = s.ptyMgr.Delete(term.id)
		s.emitTerminalEvent("deleted", term)
	}
	return len(removed)
}

// SleepWorktree terminates every active terminal belonging to worktreeID.
func (s *Service) SleepWorktree(_ context.Context, worktreeID string) int {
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
func (s *Service) GetWorktreeRootPIDs(worktreeID string) []RootPIDEntry {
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
func (s *Service) Close() error {
	s.mu.Lock()
	s.draining = true
	clear(s.terminals)
	s.mu.Unlock()

	err := s.ptyMgr.CloseAll()
	s.wg.Wait()
	return err
}

func (s *Service) emitTerminalEvent(op string, term *ManagedTerminal) {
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
