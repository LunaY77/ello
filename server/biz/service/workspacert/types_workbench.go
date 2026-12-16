package workspacert

import (
	"time"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/proc"
)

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
