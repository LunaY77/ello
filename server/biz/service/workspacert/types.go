// Package workspacert implements Ello's Workspace Runtime domain service layer:
// Go 1.25 os.Root sandboxed file tree/CRUD, ripgrep + Go fallback search,
// line-level code comments with atomic Outbox events, interactive PTY terminal
// management, cross-platform listening port discovery, FSWatcher Global SSE
// bridging, Workbench staging/ack orchestration, and internal Agent Bridge
// worktree controls.
package workspacert

import (
	"time"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal/model"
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

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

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
		payload any,
		scope map[string]string,
		explicitSeq int64,
	)
}

// SessionEventPublisher publishes session-scoped realtime events (such as
// workbench.command) and reports whether a live UI subscriber is attached.
type SessionEventPublisher interface {
	SubscriberCount(sessionID string) int
	PublishSessionEvent(sessionID, eventType, harness, runID string, payload any)
}

type codeCommentPatch struct {
	FilePath  string            `json:"file_path,omitempty"`
	Status    string            `json:"status,omitempty"`
	BatchSent bool              `json:"batch_sent,omitempty"`
	Anchor    *AnnotationAnchor `json:"anchor,omitempty"`
}

type terminalEventPayload struct {
	WorktreeID string `json:"worktree_id"`
	Status     string `json:"status"`
	PID        int    `json:"pid"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	ExitCode   *int   `json:"exit_code"`
}

type fsChangedEventPayload struct {
	WorktreeID string         `json:"worktree_id"`
	Paths      []string       `json:"paths"`
	Changes    []FsPathChange `json:"changes"`
	Overflow   bool           `json:"overflow"`
	TotalCount int            `json:"total_count"`
}

type gitStatusDirtyEventPayload struct {
	WorktreeID string   `json:"worktree_id"`
	Paths      []string `json:"paths"`
	Overflow   bool     `json:"overflow"`
}

type workbenchCommandPayload struct {
	CommandID   string `json:"command_id"`
	Action      string `json:"action"`
	BotID       string `json:"bot_id"`
	BotName     string `json:"bot_name,omitempty"`
	TabKind     string `json:"tab_kind,omitempty"`
	Pane        string `json:"pane,omitempty"`
	Focus       bool   `json:"focus"`
	TerminalID  string `json:"terminal_id,omitempty"`
	LeaseID     string `json:"lease_id,omitempty"`
	URL         string `json:"url,omitempty"`
	ReuseOrigin *bool  `json:"reuse_origin,omitempty"`
	FilePath    string `json:"file_path,omitempty"`
	ViewMode    string `json:"view_mode,omitempty"`
	Line        *int   `json:"line,omitempty"`
	Title       string `json:"title,omitempty"`
	Summary     string `json:"summary,omitempty"`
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
