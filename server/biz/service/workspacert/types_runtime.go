package workspacert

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
