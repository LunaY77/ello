// Package workspacert implements Ello's Workspace Runtime domain service layer:
// Go 1.25 os.Root sandboxed file tree/CRUD, ripgrep + Go fallback search,
// line-level code comments with atomic Outbox events, interactive PTY terminal
// management, cross-platform listening port discovery, FSWatcher Global SSE
// bridging, Workbench staging/ack orchestration, and internal Agent Bridge
// worktree controls.
package workspacert

import (
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// Default limits and protocol constants aligned 1:1 with Ello OpenAPI contracts.
const (
	DefaultMaxFileBytes     = 2 * 1024 * 1024
	DefaultPreviewBytes     = 64 * 1024
	DefaultTreeDepth        = 2
	MaxTreeDepth            = 10
	DefaultMaxTreeEntries   = 1000
	MaxTreeEntries          = 5000
	MaxDeleteNodes          = 2000
	DefaultGitIgnoreTimeout = 10 * time.Second

	DefaultSearchLimit            = 100
	MaxSearchLimit                = 200
	MaxSearchQueryLength          = 256
	DefaultMaxConcurrentSearches  = 8
	DefaultMaxConcurrentPerWT     = 2
	DefaultRGMaxCount             = 200
	DefaultSearchTimeout          = 15 * time.Second
	DefaultMaxSearchOutputBytes   = 4 * 1024 * 1024
	DefaultMaxSearchLineChars     = 500
	DefaultMaxScannedFiles        = 20_000
	BinarySniffBytes              = 8192
	DefaultCommentsLimit          = 50
	MaxCommentsLimit              = 200
	MaxBatchSendIDs               = 200
	PrefixTerminal                = "term_"
	DefaultPortCacheTTL           = 5 * time.Second
	DefaultPortScanTimeout        = 3 * time.Second
	DefaultAckWaitTimeout         = 1500 * time.Millisecond
	DefaultWorkbenchProbeInterval = 100 * time.Millisecond
	MaxAckHistory                 = 512
	MaxTailErrorLines             = 40
)

// ChangeEventHook receives committed SQLite change_events rows for fan-out.
type ChangeEventHook func(ev *model.ChangeEvent)

// GlobalEventPublisher publishes control-plane delta events (e.g. fs.changed,
// git.status_dirty, terminal lifecycle, code_comment updates) to GlobalEventBus.
type GlobalEventPublisher interface {
	PublishNamed(
		eventName string,
		entity string,
		entityID string,
		op string,
		revision *int64,
		payload map[string]any,
		scope map[string]string,
		explicitSeq int64,
	)
}

// SessionEventPublisher publishes session-scoped realtime events (such as
// workbench.command) and reports whether a live UI subscriber is attached.
type SessionEventPublisher interface {
	SubscriberCount(sessionID string) int
	PublishSessionEvent(sessionID, eventType, harness, runID string, payload map[string]any)
}

// TreeNode represents a single lazy-loaded directory tree node.
type TreeNode struct {
	Name        string      `json:"name"`
	Path        string      `json:"path"`
	Kind        string      `json:"kind"`
	SizeBytes   *int64      `json:"size_bytes"`
	Language    *string     `json:"language"`
	Ignored     bool        `json:"ignored"`
	HasChildren bool        `json:"has_children"`
	Children    []*TreeNode `json:"children"`
}

// TreeResponse is the response DTO for GET /v1/worktrees/{worktree_id}/tree.
type TreeResponse struct {
	WorktreeID     *string     `json:"worktree_id,omitempty"`
	Path           string      `json:"path"`
	Depth          int         `json:"depth"`
	IncludeIgnored bool        `json:"include_ignored"`
	Truncated      bool        `json:"truncated"`
	Entries        []*TreeNode `json:"entries"`
}

// FileContentResponse is the response DTO for file read/write/create operations.
type FileContentResponse struct {
	Path      string  `json:"path"`
	Language  string  `json:"language"`
	ETag      string  `json:"etag"`
	SizeBytes int64   `json:"size_bytes"`
	IsBinary  bool    `json:"is_binary"`
	Truncated bool    `json:"truncated"`
	Content   *string `json:"content"`
}

// DirectoryCreateResponse is the response DTO for POST /v1/worktrees/{id}/dirs.
type DirectoryCreateResponse struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// RenamePathResponse is the response DTO for POST /v1/worktrees/{id}/files/rename.
type RenamePathResponse struct {
	SrcPath string `json:"src_path"`
	DstPath string `json:"dst_path"`
	Kind    string `json:"kind"`
}

// GetTreeInput configures a lazy directory tree query.
type GetTreeInput struct {
	Path           string
	Depth          int
	IncludeIgnored bool
	MaxEntries     int
}

// ReadFileInput configures a sandboxed single-file read.
type ReadFileInput struct {
	Path           string
	AllowTruncated bool
}

// WriteFileInput configures an ETag-guarded atomic file write.
type WriteFileInput struct {
	Path         string
	Content      string
	ExpectedETag string
}

// CreateFileInput configures a sandboxed new-file creation.
type CreateFileInput struct {
	Path          string
	Content       string
	CreateParents bool
}

// CreateDirInput configures a sandboxed directory creation.
type CreateDirInput struct {
	Path    string
	Parents bool
}

// RenamePathInput configures a sandboxed rename/move operation.
type RenamePathInput struct {
	SrcPath   string
	DstPath   string
	Overwrite bool
}

// DeletePathInput configures a sandboxed file, symlink/junction, or directory delete.
type DeletePathInput struct {
	Path           string
	Recursive      bool
	ExpectedETag   *string
	MaxDeleteNodes int
}

// SearchMode distinguishes file-name search from file-content search.
type SearchMode string

// Supported workspace search modes.
const (
	SearchModeNames    SearchMode = "names"
	SearchModeContents SearchMode = "contents"
)

// SearchEngine identifies the backend engine that executed a workspace search.
type SearchEngine string

// Supported search engine identifiers (aligned with frozen OpenAPI SearchEngine enum: "rg" | "python").
const (
	SearchEngineRG     SearchEngine = "rg"
	SearchEnginePython SearchEngine = "python"
	// SearchEngineGo aliases SearchEnginePython ("python") so the pure-Go
	// fallback preserves zero-drift compatibility with docs/openapi.json.
	SearchEngineGo SearchEngine = SearchEnginePython
)

// SearchSubmatch records a rune-indexed match span within a content line.
type SearchSubmatch struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

// SearchMatchItem represents one file-name or file-content search match.
type SearchMatchItem struct {
	Path       string           `json:"path"`
	Kind       string           `json:"kind"`
	Language   string           `json:"language"`
	LineNumber *int             `json:"line_number,omitempty"`
	LineText   *string          `json:"line_text,omitempty"`
	Submatches []SearchSubmatch `json:"submatches"`
}

// SearchInput configures a workspace search query.
type SearchInput struct {
	Mode          SearchMode
	Query         string
	CaseSensitive bool
	WholeWord     bool
	Limit         int
}

// SearchResponse is the response DTO for GET /v1/worktrees/{id}/search.
type SearchResponse struct {
	WorktreeID    *string           `json:"worktree_id,omitempty"`
	Mode          SearchMode        `json:"mode"`
	Query         string            `json:"query"`
	CaseSensitive bool              `json:"case_sensitive"`
	WholeWord     bool              `json:"whole_word"`
	Limit         int               `json:"limit"`
	Truncated     bool              `json:"truncated"`
	Engine        SearchEngine      `json:"engine"`
	Items         []SearchMatchItem `json:"items"`
}

// AnnotationRect holds optional normalized bounding coordinates for anchors.
type AnnotationRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// AnnotationAnchor is the isomorphic anchor payload shared with page annotations.
type AnnotationAnchor struct {
	Kind     string          `json:"kind"`
	URI      string          `json:"uri"`
	Quote    *string         `json:"quote"`
	Selector *string         `json:"selector"`
	Rect     *AnnotationRect `json:"rect"`
}

// CodeCommentView is the public DTO for a persisted line-level code comment.
type CodeCommentView struct {
	ID         string           `json:"id"`
	SessionID  string           `json:"session_id"`
	ProjectID  string           `json:"project_id"`
	WorktreeID string           `json:"worktree_id"`
	FilePath   string           `json:"file_path"`
	CommitSHA  *string          `json:"commit_sha"`
	StartLine  int64            `json:"start_line"`
	EndLine    int64            `json:"end_line"`
	Side       string           `json:"side"`
	Body       string           `json:"body"`
	Status     string           `json:"status"`
	Revision   int64            `json:"revision"`
	Anchor     AnnotationAnchor `json:"anchor"`
	CreatedAt  string           `json:"created_at"`
	UpdatedAt  string           `json:"updated_at"`
}

// ListCodeCommentsInput specifies optional filters and pagination for listing comments.
type ListCodeCommentsInput struct {
	SessionID  *string
	WorktreeID *string
	ProjectID  *string
	FilePath   *string
	Status     *string
	Cursor     string
	Limit      int
}

// CodeCommentListResponse is the paginated response for GET /v1/code-comments.
type CodeCommentListResponse struct {
	Items      []*CodeCommentView `json:"items"`
	NextCursor *string            `json:"next_cursor"`
	HasMore    bool               `json:"has_more"`
}

// CreateCodeCommentInput specifies parameters to create a code comment.
type CreateCodeCommentInput struct {
	SessionID  string
	WorktreeID string
	ProjectID  *string
	FilePath   string
	CommitSHA  *string
	StartLine  int64
	EndLine    int64
	Side       string
	Body       string
}

// UpdateCodeCommentInput specifies optimistic-locked patch fields for a code comment.
type UpdateCodeCommentInput struct {
	ExpectedRevision int64
	Body             *string
	Status           *string
}

// BatchSendCodeCommentsInput requests an atomic open->sent status transition.
type BatchSendCodeCommentsInput struct {
	CommentIDs []string
	SessionID  *string
}

// BatchSendCodeCommentsResponse summarizes the atomic batch-send transition.
type BatchSendCodeCommentsResponse struct {
	SentIDs      []string           `json:"sent_ids"`
	SkippedIDs   []string           `json:"skipped_ids"`
	UpdatedCount int                `json:"updated_count"`
	Items        []*CodeCommentView `json:"items"`
}

// ForegroundProcessInfo summarizes an active foreground child process inside a PTY.
type ForegroundProcessInfo struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Cmdline string `json:"cmdline"`
}

// TerminalProcessMetadata captures process-tree activity for a PTY shell.
type TerminalProcessMetadata struct {
	ShellPID                   int                    `json:"shell_pid"`
	PGID                       int                    `json:"pgid"`
	ForegroundPGID             *int                   `json:"foreground_pgid"`
	HasActiveForegroundProcess bool                   `json:"has_active_foreground_process"`
	ActiveProcessCount         int                    `json:"active_process_count"`
	ForegroundProcess          *ForegroundProcessInfo `json:"foreground_process"`
}

// TerminalSnapshot is the read-only snapshot DTO of a managed PTY terminal.
type TerminalSnapshot struct {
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

// CreateTerminalInput configures a new managed PTY terminal spawn.
type CreateTerminalInput struct {
	WorktreeID   string
	WorktreePath string
	Cwd          string
	Cols         int
	Rows         int
	Shell        string
	Args         []string
	Title        string
	Env          map[string]string
}

// TerminalListResponse is the response DTO for GET /v1/worktrees/{wid}/terminals.
type TerminalListResponse struct {
	Items      []*TerminalSnapshot `json:"items"`
	NextCursor *string             `json:"next_cursor"`
	HasMore    bool                `json:"has_more"`
}

// DeleteTerminalResponse is the response DTO for DELETE /v1/terminals/{tid}.
type DeleteTerminalResponse struct {
	Deleted  bool              `json:"deleted"`
	Terminal *TerminalSnapshot `json:"terminal"`
}

// SignalTerminalResponse is the response DTO for POST /v1/terminals/{tid}/signal.
type SignalTerminalResponse struct {
	Signal   string            `json:"signal"`
	Terminal *TerminalSnapshot `json:"terminal"`
}

// ListeningPort describes one active TCP listening socket owned by a worktree.
type ListeningPort struct {
	Port        int     `json:"port"`
	Host        string  `json:"host"`
	PID         int     `json:"pid"`
	ProcessName string  `json:"process_name"`
	URL         string  `json:"url"`
	WorktreeID  string  `json:"worktree_id"`
	TerminalID  *string `json:"terminal_id"`
}

// ListeningPortListResponse is the response DTO for GET /v1/worktrees/{wid}/ports.
type ListeningPortListResponse struct {
	WorktreeID string          `json:"worktree_id"`
	Items      []ListeningPort `json:"items"`
	NextCursor *string         `json:"next_cursor"`
	HasMore    bool            `json:"has_more"`
}

// FsPathChange represents a normalized relative file-system change.
type FsPathChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// FsChangeBatch aggregates debounced workspace file-system changes.
type FsChangeBatch struct {
	WatchKey   string         `json:"watch_key"`
	WorktreeID string         `json:"worktree_id,omitempty"`
	ProjectID  string         `json:"project_id,omitempty"`
	RootPath   string         `json:"root_path"`
	Changes    []FsPathChange `json:"changes"`
	Overflow   bool           `json:"overflow"`
	TotalCount int            `json:"total_count"`
	GitDirty   bool           `json:"git_dirty"`
}

// FsChangeCallback handles debounced workspace change batches for hot-reload hooks.
type FsChangeCallback func(batch FsChangeBatch)

// WorkbenchCallerScope identifies the authenticated single-run internal caller.
type WorkbenchCallerScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	WorktreeID string
	Harness    string
}

// WorkbenchAckRecord stores a frontend layout confirmation received on POST /v1/workbench/ack.
type WorkbenchAckRecord struct {
	CommandID string  `json:"command_id"`
	Status    string  `json:"status"`
	Detail    *string `json:"detail,omitempty"`
}

// SpaceTerminalRunRequest configures POST /internal/v1/workbench/terminal/run.
type SpaceTerminalRunRequest struct {
	Cmd         string
	Name        string
	Reuse       bool
	WaitPort    *int
	WaitHTTP    string
	WaitPattern string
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

// SpaceTerminalRunResponse is returned by POST /internal/v1/workbench/terminal/run.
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
	CommandID      *string         `json:"command_id"`
	AckStatus      string          `json:"ack_status"`
}

// SpaceBrowserOpenRequest configures POST /internal/v1/workbench/browser/open.
type SpaceBrowserOpenRequest struct {
	URL         string
	Split       string
	ReuseOrigin bool
	Focus       bool
	Title       string
	LeaseID     string
	Summary     string
	BotID       string
	SessionID   string
	WorktreeID  string
}

// SpaceBrowserOpenResponse is returned by POST /internal/v1/workbench/browser/open.
type SpaceBrowserOpenResponse struct {
	OK          bool    `json:"ok"`
	CommandID   string  `json:"command_id"`
	URL         string  `json:"url"`
	Pane        string  `json:"pane"`
	TabKind     string  `json:"tab_kind"`
	ReuseOrigin bool    `json:"reuse_origin"`
	LeaseID     *string `json:"lease_id"`
	AckStatus   string  `json:"ack_status"`
}

// SpaceFileOpenRequest configures POST /internal/v1/workbench/file/open.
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

// SpaceFileOpenResponse is returned by POST /internal/v1/workbench/file/open.
type SpaceFileOpenResponse struct {
	OK        bool    `json:"ok"`
	CommandID string  `json:"command_id"`
	TabKind   string  `json:"tab_kind"`
	Pane      string  `json:"pane"`
	FilePath  *string `json:"file_path"`
	URL       *string `json:"url"`
	Line      *int    `json:"line"`
	ViewMode  *string `json:"view_mode"`
	AckStatus string  `json:"ack_status"`
}

// SpaceStageRequest configures POST /internal/v1/workbench/stage.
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
	Title       string
	Summary     string
	Cwd         string
	BotID       string
	SessionID   string
	WorktreeID  string
}

// SpaceStageResponse is returned by POST /internal/v1/workbench/stage.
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
	TerminalCommandID *string         `json:"terminal_command_id"`
	BrowserCommandID  string          `json:"browser_command_id"`
	AckStatus         string          `json:"ack_status"`
}

// WorkbenchLeaseView describes one active lease owned by a bot/session space.
type WorkbenchLeaseView struct {
	LeaseID     string          `json:"lease_id"`
	Level       proc.LeaseLevel `json:"level"`
	BotID       string          `json:"bot_id"`
	SessionID   string          `json:"session_id"`
	RunID       string          `json:"run_id"`
	ItemID      string          `json:"item_id,omitempty"`
	TerminalIDs []string        `json:"terminal_ids"`
	BrowserTabs int             `json:"browser_tabs"`
	Released    bool            `json:"released"`
}

// SpaceListResponse is returned by GET /internal/v1/workbench/list.
type SpaceListResponse struct {
	OK         bool                 `json:"ok"`
	BotID      string               `json:"bot_id"`
	SessionID  string               `json:"session_id"`
	WorktreeID *string              `json:"worktree_id"`
	Leases     []WorkbenchLeaseView `json:"leases"`
}

// SpaceCleanupRequest configures POST /internal/v1/workbench/cleanup.
type SpaceCleanupRequest struct {
	LeaseID   string
	AllOwned  bool
	BotID     string
	SessionID string
}

// SpaceCleanupResponse is returned by POST /internal/v1/workbench/cleanup.
type SpaceCleanupResponse struct {
	OK     bool               `json:"ok"`
	Report proc.CleanupReport `json:"report"`
}

// InternalWorktreeScope represents the authenticated single-run internal caller
// for /internal/v1/worktree/* endpoints.
type InternalWorktreeScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	WorktreeID string
	DispatchID *string
}

// WorktreeLeaseInfo exposes one active lease row on a worktree.
type WorktreeLeaseInfo struct {
	Mode             string  `json:"mode"`
	HolderDispatchID *string `json:"holder_dispatch_id"`
	HolderSessionID  *string `json:"holder_session_id"`
	AcquiredAt       string  `json:"acquired_at"`
	ExpiresAt        *string `json:"expires_at"`
}

// InternalWorktreeItem pairs a WorktreeInfo with its active leases.
type InternalWorktreeItem struct {
	Worktree *wsmodel.WorktreeInfo `json:"worktree"`
	Lease    *WorktreeLeaseInfo    `json:"lease"`
	Leases   []WorktreeLeaseInfo   `json:"leases"`
}

// InternalWorktreeListInput configures GET /internal/v1/worktree.
type InternalWorktreeListInput struct {
	ProjectID         string
	HideBotWorkspaces bool
	Cursor            string
	Limit             int
}

// InternalWorktreeListResponse is returned by GET /internal/v1/worktree.
type InternalWorktreeListResponse struct {
	ProjectID  string                 `json:"project_id"`
	Items      []InternalWorktreeItem `json:"items"`
	NextCursor *string                `json:"next_cursor"`
	HasMore    bool                   `json:"has_more"`
}

// InternalCreateWorktreeInput configures POST /internal/v1/worktree/create.
type InternalCreateWorktreeInput struct {
	ProjectID        string
	Branch           string
	BaseBranch       *string
	CreateBranch     bool
	StartFromRemote  bool
	RepoRelPaths     []string
	DisplayName      *string
	ParentWorktreeID *string
	AcquireLease     bool
	LeaseMode        string
}

// InternalCreateWorktreeResponse is returned by POST /internal/v1/worktree/create.
type InternalCreateWorktreeResponse struct {
	Worktrees         []*wsmodel.WorktreeInfo `json:"worktrees"`
	LeasedWorktreeIDs []string                `json:"leased_worktree_ids"`
	LeaseMode         *string                 `json:"lease_mode"`
}

// InternalReleaseWorktreeInput configures POST /internal/v1/worktree/release.
type InternalReleaseWorktreeInput struct {
	WorktreeID     string
	DeleteWorktree bool
	DeleteBranch   bool
}

// InternalReleaseWorktreeResponse is returned by POST /internal/v1/worktree/release.
type InternalReleaseWorktreeResponse struct {
	WorktreeID      string `json:"worktree_id"`
	LeaseReleased   bool   `json:"lease_released"`
	WorktreeDeleted bool   `json:"worktree_deleted"`
}

// InternalHandoverWorktreeInput configures POST /internal/v1/worktree/handover.
type InternalHandoverWorktreeInput struct {
	WorktreeID       string
	TargetBotID      string
	Instruction      *string
	HarnessPolicy    string
	ExpectedRevision *int32
}
