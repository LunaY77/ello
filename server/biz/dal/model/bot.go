// Package model defines GORM database entity structs for all 43 Ello
// control-plane tables. Entities in this package are strictly isolated from
// IDL transport DTOs in server/biz/model.
package model

// BotFolder represents a row in the bot_folders table (DB-002).
type BotFolder struct {
	ID        string `gorm:"column:id;primaryKey"`
	Name      string `gorm:"column:name;not null"`
	Position  int64  `gorm:"column:position;not null"`
	Revision  int64  `gorm:"column:revision;not null;default:1"`
	CreatedAt string `gorm:"column:created_at;not null"`
	UpdatedAt string `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for BotFolder.
func (BotFolder) TableName() string {
	return "bot_folders"
}

// Bot represents a row in the bots table (DB-005).
type Bot struct {
	ID                    string  `gorm:"column:id;primaryKey"`
	Name                  string  `gorm:"column:name;not null"`
	NameKey               string  `gorm:"column:name_key;not null;uniqueIndex:uq_bots_name_key"`
	Role                  string  `gorm:"column:role;not null;default:''"`
	Icon                  string  `gorm:"column:icon;not null;default:'code'"`
	Color                 string  `gorm:"column:color;not null;default:'indigo'"`
	AvatarRef             *string `gorm:"column:avatar_ref"`
	Enabled               int64   `gorm:"column:enabled;not null"`
	Paused                int64   `gorm:"column:paused;not null"`
	Muted                 int64   `gorm:"column:muted;not null"`
	ArchivedAt            *string `gorm:"column:archived_at"`
	DefaultHarnessID      string  `gorm:"column:default_harness_id;not null;default:'native'"`
	DefaultModel          *string `gorm:"column:default_model"`
	FallbackModel         *string `gorm:"column:fallback_model"`
	DefaultEffort         string  `gorm:"column:default_effort;not null;default:'medium'"`
	DefaultFast           int64   `gorm:"column:default_fast;not null"`
	DefaultPermissionMode string  `gorm:"column:default_permission_mode;not null;default:'inherit'"`
	ComputerTarget        string  `gorm:"column:computer_target;not null;default:'local'"`
	WhoCanAsk             string  `gorm:"column:who_can_ask;not null;default:'owner_only'"`
	ToolsConfigJSON       string  `gorm:"column:tools_config_json;not null;default:'{}'"`
	AllowedSkillsJSON     string  `gorm:"column:allowed_skills_json;not null;default:'[]'"`
	PatrolConfigJSON      string  `gorm:"column:patrol_config_json;not null;default:'{}'"`
	MemTidyConfigJSON     string  `gorm:"column:mem_tidy_config_json;not null;default:'{}'"`
	NotifyPrefsJSON       string  `gorm:"column:notify_prefs_json;not null;default:'{}'"`
	SoulRevision          string  `gorm:"column:soul_revision;not null;default:''"`
	FolderID              *string `gorm:"column:folder_id"`
	FolderPosition        int64   `gorm:"column:folder_position;not null"`
	Revision              int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt             string  `gorm:"column:created_at;not null"`
	UpdatedAt             string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for Bot.
func (Bot) TableName() string {
	return "bots"
}

// BotProject represents a row in the bot_projects join table (DB-004).
type BotProject struct {
	BotID      string `gorm:"column:bot_id;primaryKey"`
	ProjectID  string `gorm:"column:project_id;primaryKey"`
	AccessRole string `gorm:"column:access_role;not null;default:'member'"`
	CreatedAt  string `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for BotProject.
func (BotProject) TableName() string {
	return "bot_projects"
}

// MemoryTidyRun represents a row in the memory_tidy_runs table (DB-019).
type MemoryTidyRun struct {
	ID              string  `gorm:"column:id;primaryKey"`
	BotID           string  `gorm:"column:bot_id;not null"`
	SessionID       *string `gorm:"column:session_id"`
	Status          string  `gorm:"column:status;not null"`
	SnapshotDir     string  `gorm:"column:snapshot_dir;not null"`
	SessionsScanned int64   `gorm:"column:sessions_scanned;not null"`
	ChangesCount    int64   `gorm:"column:changes_count;not null"`
	DiffSummaryJSON string  `gorm:"column:diff_summary_json;not null;default:'{}'"`
	DurationMS      int64   `gorm:"column:duration_ms;not null"`
	CreatedAt       string  `gorm:"column:created_at;not null"`
	UndoneAt        *string `gorm:"column:undone_at"`
}

// TableName returns the SQLite table name for MemoryTidyRun.
func (MemoryTidyRun) TableName() string {
	return "memory_tidy_runs"
}
