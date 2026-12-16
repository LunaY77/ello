package bot

import (
	"bytes"
	"encoding/json"

	"github.com/bytedance/sonic"
)

// DeleteMode controls whether deleting a Bot performs soft archival or hard deletion.
type DeleteMode string

// Supported Bot deletion modes.
const (
	DeleteArchive DeleteMode = "archive"
	DeleteHard    DeleteMode = "hard"
)

// ProjectAccessRole specifies a Bot's authorization level on a Project.
type ProjectAccessRole string

// Supported Bot-Project access roles.
const (
	ProjectAccessMember   ProjectAccessRole = "member"
	ProjectAccessReadOnly ProjectAccessRole = "readonly"
)

// ProjectGrant represents an authorized Bot-Project association.
type ProjectGrant struct {
	BotID      string            `json:"bot_id"`
	ProjectID  string            `json:"project_id"`
	AccessRole ProjectAccessRole `json:"access_role"`
	CreatedAt  string            `json:"created_at"`
}

// RuntimeSummary contains read-only runtime counts hydrated in batch.
type RuntimeSummary struct {
	ActiveRunCount     int     `json:"active_run_count"`
	PendingInboxCount  int     `json:"pending_inbox_count"`
	UnreadSessionCount int     `json:"unread_session_count"`
	LastActiveAt       *string `json:"last_active_at,omitempty"`
	NextScheduledAt    *string `json:"next_scheduled_at,omitempty"`
}

// View is the canonical read-only projection of a Bot entity.
type View struct {
	ID                    string           `json:"id"`
	Name                  string           `json:"name"`
	Role                  string           `json:"role"`
	Icon                  string           `json:"icon"`
	Color                 string           `json:"color"`
	AvatarRef             *string          `json:"avatar_ref,omitempty"`
	Enabled               bool             `json:"enabled"`
	Paused                bool             `json:"paused"`
	Muted                 bool             `json:"muted"`
	ArchivedAt            *string          `json:"archived_at,omitempty"`
	DefaultHarnessID      string           `json:"default_harness_id"`
	DefaultModel          *string          `json:"default_model,omitempty"`
	FallbackModel         *string          `json:"fallback_model,omitempty"`
	DefaultEffort         string           `json:"default_effort"`
	DefaultFast           bool             `json:"default_fast"`
	DefaultPermissionMode string           `json:"default_permission_mode"`
	ComputerTarget        string           `json:"computer_target"`
	WhoCanAsk             string           `json:"who_can_ask"`
	ToolsConfig           ToolsConfig      `json:"tools_config"`
	AllowedSkills         []string         `json:"allowed_skills"`
	PatrolConfig          PatrolConfig     `json:"patrol_config"`
	MemTidyConfig         MemoryTidyConfig `json:"mem_tidy_config"`
	NotifyPrefs           NotifyPrefs      `json:"notify_prefs"`
	ProjectIDs            []string         `json:"project_ids"`
	Projects              []ProjectGrant   `json:"projects"`
	FolderID              *string          `json:"folder_id,omitempty"`
	FolderPosition        int64            `json:"folder_position"`
	HomeSessionID         *string          `json:"home_session_id,omitempty"`
	SoulRevision          string           `json:"soul_revision"`
	Revision              int64            `json:"revision"`
	CreatedAt             string           `json:"created_at"`
	UpdatedAt             string           `json:"updated_at"`
	RuntimeSummary        RuntimeSummary   `json:"runtime_summary"`
}

// DetailView extends View with lightweight memory stats (without topic bodies).
type DetailView struct {
	View
	MemoryStats MemoryStats `json:"memory_stats"`
}

// Page holds a keyset-paginated slice of View items.
type Page struct {
	Items      []View  `json:"items"`
	NextCursor *string `json:"next_cursor,omitempty"`
	HasMore    bool    `json:"has_more"`
}

// ToolsConfig defines per-Bot tool capability toggles.
type ToolsConfig struct {
	Web         bool `json:"web"`
	Browser     bool `json:"browser"`
	Terminal    bool `json:"terminal"`
	ComputerUse bool `json:"computer_use"`
}

// DefaultToolsConfig returns the canonical OpenAPI defaults for BotToolsConfig.
func DefaultToolsConfig() ToolsConfig {
	return ToolsConfig{
		Web:         true,
		Browser:     false,
		Terminal:    true,
		ComputerUse: false,
	}
}

// PatrolConfig defines scheduled patrol settings for a Bot.
type PatrolConfig struct {
	Enabled     bool    `json:"enabled"`
	EverySec    int32   `json:"every_sec"`
	PrecheckCmd *string `json:"precheck_cmd,omitempty"`
}

// DefaultPatrolConfig returns the canonical OpenAPI defaults for BotPatrolConfig.
func DefaultPatrolConfig() PatrolConfig {
	return PatrolConfig{
		Enabled:  false,
		EverySec: 14400,
	}
}

// MemoryTidyConfig defines automated memory tidy scheduling settings.
type MemoryTidyConfig struct {
	Enabled   bool   `json:"enabled"`
	Cron      string `json:"cron"`
	StaleDays int32  `json:"stale_days"`
}

// DefaultMemoryTidyConfig returns the canonical OpenAPI defaults for BotMemoryTidyConfig.
func DefaultMemoryTidyConfig() MemoryTidyConfig {
	return MemoryTidyConfig{
		Enabled:   true,
		Cron:      "0 4 * * *",
		StaleDays: 30,
	}
}

// NotifyPrefs configures system notification preferences for a Bot.
type NotifyPrefs struct {
	Ask  bool `json:"ask"`
	Done bool `json:"done"`
	Fail bool `json:"fail"`
}

// DefaultNotifyPrefs returns the canonical OpenAPI defaults for BotNotifyPrefs.
func DefaultNotifyPrefs() NotifyPrefs {
	return NotifyPrefs{
		Ask:  true,
		Done: false,
		Fail: true,
	}
}

// CreateBotInput captures parameters for creating a new Bot and its Home Chat.
type CreateBotInput struct {
	Name                  string
	Role                  string
	Icon                  string
	Color                 string
	AvatarRef             *string
	Enabled               *bool
	Paused                *bool
	Muted                 *bool
	DefaultHarnessID      string
	DefaultModel          *string
	FallbackModel         *string
	DefaultEffort         string
	DefaultFast           bool
	DefaultPermissionMode string
	ComputerTarget        string
	WhoCanAsk             string
	ToolsConfig           *ToolsConfig
	AllowedSkills         []string
	PatrolConfig          *PatrolConfig
	MemTidyConfig         *MemoryTidyConfig
	NotifyPrefs           *NotifyPrefs
	ProjectIDs            []string
	FolderID              *string
	FolderPosition        int64
	InitialSoul           *string
}

// UpdateBotInput captures partial optimistic-locked Bot mutations.
// Nil pointer fields are omitted; SetFolderID explicitly distinguishes clearing
// folder_id to nil from leaving folder_id untouched.
type UpdateBotInput struct {
	ExpectedRevision      int64
	Name                  *string
	Role                  *string
	Icon                  *string
	Color                 *string
	SetAvatarRef          bool
	AvatarRef             *string
	Enabled               *bool
	Paused                *bool
	Muted                 *bool
	DefaultHarnessID      *string
	SetDefaultModel       bool
	DefaultModel          *string
	SetFallbackModel      bool
	FallbackModel         *string
	DefaultEffort         *string
	DefaultFast           *bool
	DefaultPermissionMode *string
	ComputerTarget        *string
	WhoCanAsk             *string
	ToolsConfig           *ToolsConfig
	AllowedSkills         *[]string
	PatrolConfig          *PatrolConfig
	MemTidyConfig         *MemoryTidyConfig
	NotifyPrefs           *NotifyPrefs
	ProjectIDs            *[]string
	SetFolderID           bool
	FolderID              *string
	FolderPosition        *int64
}

// ListBotsOptions configures cursor-paginated Bot listing.
type ListBotsOptions struct {
	IncludeArchived bool
	IncludePaused   *bool
	FolderID        *string
	Cursor          string
	Limit           int
}

// DeleteBotOptions configures Bot deletion policy and optimistic lock checks.
type DeleteBotOptions struct {
	Mode               DeleteMode
	ReassignToBotID    *string
	AllowOrphanArchive bool
	ExpectedRevision   *int64
}

// DeleteBotResult summarizes soft archival, hard reassignment, or orphan archival.
type DeleteBotResult struct {
	BotID                    string     `json:"bot_id"`
	Mode                     DeleteMode `json:"mode"`
	HardDeleted              bool       `json:"hard_deleted"`
	BotArchived              bool       `json:"bot_archived"`
	OrphanArchived           bool       `json:"orphan_archived"`
	ArchivedAt               *string    `json:"archived_at,omitempty"`
	ReassignToBotID          *string    `json:"reassign_to_bot_id,omitempty"`
	ReassignedProjectCount   int64      `json:"reassigned_project_count"`
	ReassignedConnectorCount int64      `json:"reassigned_connector_count"`
	ReassignedWorktreeCount  int64      `json:"reassigned_worktree_count"`
	ReassignedSessionCount   int64      `json:"reassigned_session_count"`
	ReassignedRunCount       int64      `json:"reassigned_run_count"`
	ReassignedWorkflowCount  int64      `json:"reassigned_workflow_count"`
	ArchivedSessionCount     int64      `json:"archived_session_count"`
}

// FolderView represents a single-level sidebar Bot folder.
type FolderView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Position  int64  `json:"position"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// CreateBotFolderInput captures parameters for creating a Bot folder.
type CreateBotFolderInput struct {
	Name     string
	Position *int64
	BotIDs   []string
}

// UpdateBotFolderInput captures partial optimistic-locked folder updates.
type UpdateBotFolderInput struct {
	ExpectedRevision *int64
	Name             *string
	Position         *int64
}

// MarkBotFolderReadResult reports how many unread sessions were marked read.
type MarkBotFolderReadResult struct {
	FolderID           string `json:"folder_id"`
	MarkedSessionCount int    `json:"marked_session_count"`
}

func marshalOptionalJSON[T any](v *T, fallback string) string {
	if v == nil {
		return fallback
	}
	return marshalJSONOrDefault(v, fallback)
}

func marshalJSONOrDefault(v any, fallback string) string {
	if v == nil {
		return fallback
	}
	raw, err := sonic.MarshalString(v)
	if err != nil {
		return fallback
	}
	return raw
}

func parseJSONStructWithDefaults[T any](raw string, defaults T) T {
	out := defaults
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return defaults
	}
	return out
}

func parseJSONStringSlice(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
