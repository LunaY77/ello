package model

// Project represents a row in the projects table. Active projects enforce
// uniqueness on root_path via uq_projects_active_root_path (WHERE archived_at IS NULL).
type Project struct {
	ID              string  `gorm:"column:id;primaryKey"`
	Name            string  `gorm:"column:name;not null"`
	RootPath        string  `gorm:"column:root_path;not null"`
	HostID          string  `gorm:"column:host_id;not null;default:'local'"`
	IsGitRepo       int64   `gorm:"column:is_git_repo;not null"`
	NestedReposJSON string  `gorm:"column:nested_repos_json;not null;default:'[]'"`
	DefaultBranch   *string `gorm:"column:default_branch"`
	RepoRemote      *string `gorm:"column:repo_remote"`
	GitProvider     *string `gorm:"column:git_provider"`
	DefaultBotID    *string `gorm:"column:default_bot_id"`
	ArchivedAt      *string `gorm:"column:archived_at"`
	Revision        int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt       string  `gorm:"column:created_at;not null"`
	UpdatedAt       string  `gorm:"column:updated_at;not null"`
	GHAccountJSON   *string `gorm:"column:gh_account_json"`
}

// TableName returns the SQLite table name for Project.
func (Project) TableName() string {
	return "projects"
}

// Worktree represents a row in the worktrees table.
type Worktree struct {
	ID               string  `gorm:"column:id;primaryKey"`
	ProjectID        string  `gorm:"column:project_id;not null;uniqueIndex:uq_worktrees_project_path"`
	RepoRelPath      string  `gorm:"column:repo_rel_path;not null;default:''"`
	Path             string  `gorm:"column:path;not null;uniqueIndex:uq_worktrees_project_path"`
	Branch           string  `gorm:"column:branch;not null;default:''"`
	BaseBranch       *string `gorm:"column:base_branch"`
	IsPrimary        int64   `gorm:"column:is_primary;not null"`
	OwnerBotID       *string `gorm:"column:owner_bot_id"`
	ParentWorktreeID *string `gorm:"column:parent_worktree_id"`
	DisplayName      *string `gorm:"column:display_name"`
	Emoji            *string `gorm:"column:emoji"`
	KanbanStatus     string  `gorm:"column:kanban_status;not null;default:'in_progress'"`
	SleepState       string  `gorm:"column:sleep_state;not null;default:'active'"`
	NotesMD          string  `gorm:"column:notes_md;not null;default:''"`
	LinkedRefsJSON   string  `gorm:"column:linked_refs_json;not null;default:'[]'"`
	Revision         int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt        string  `gorm:"column:created_at;not null"`
	UpdatedAt        string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for Worktree.
func (Worktree) TableName() string {
	return "worktrees"
}

// CodeComment represents a row in the code_comments table.
type CodeComment struct {
	ID         string  `gorm:"column:id;primaryKey"`
	SessionID  string  `gorm:"column:session_id;not null"`
	ProjectID  string  `gorm:"column:project_id;not null"`
	WorktreeID string  `gorm:"column:worktree_id;not null"`
	FilePath   string  `gorm:"column:file_path;not null"`
	CommitSHA  *string `gorm:"column:commit_sha"`
	StartLine  int64   `gorm:"column:start_line;not null"`
	EndLine    int64   `gorm:"column:end_line;not null"`
	Side       string  `gorm:"column:side;not null;default:'file'"`
	Body       string  `gorm:"column:body;not null"`
	Status     string  `gorm:"column:status;not null;default:'open'"`
	Revision   int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt  string  `gorm:"column:created_at;not null"`
	UpdatedAt  string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for CodeComment.
func (CodeComment) TableName() string {
	return "code_comments"
}

// WorktreeLease represents a row in the worktree_leases table.
type WorktreeLease struct {
	WorktreeID       string  `gorm:"column:worktree_id;primaryKey"`
	HolderKey        string  `gorm:"column:holder_key;primaryKey"`
	HolderDispatchID *string `gorm:"column:holder_dispatch_id"`
	HolderSessionID  *string `gorm:"column:holder_session_id"`
	Mode             string  `gorm:"column:mode;not null;default:'exclusive'"`
	AcquiredAt       string  `gorm:"column:acquired_at;not null"`
	ExpiresAt        *string `gorm:"column:expires_at"`
}

// TableName returns the SQLite table name for WorktreeLease.
func (WorktreeLease) TableName() string {
	return "worktree_leases"
}

// RetiredWorktreeName represents a row in the retired_worktree_names table.
type RetiredWorktreeName struct {
	ProjectID   string `gorm:"column:project_id;primaryKey"`
	DirBasename string `gorm:"column:dir_basename;primaryKey"`
	RetiredAt   string `gorm:"column:retired_at;not null"`
}

// TableName returns the SQLite table name for RetiredWorktreeName.
func (RetiredWorktreeName) TableName() string {
	return "retired_worktree_names"
}
