package model

// BotFolder represents a row in the bot_folders table.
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

// Bot represents a row in the bots table. Active bots enforce case-insensitive
// uniqueness on name_key via uq_bots_active_name_key (WHERE archived_at IS NULL).
type Bot struct {
	ID                    string  `gorm:"column:id;primaryKey"`
	Name                  string  `gorm:"column:name;not null"`
	NameKey               string  `gorm:"column:name_key;not null"`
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
	AllowedSkillsJSON     string  `gorm:"column:allowed_skills_json;not null;default:'[]'"`
	MemTidyConfigJSON     string  `gorm:"column:mem_tidy_config_json;not null;default:'{}'"`
	NotifyPrefsJSON       string  `gorm:"column:notify_prefs_json;not null;default:'{}'"`
	SoulRevision          string  `gorm:"column:soul_revision;not null;default:''"`
	MemoryGeneration      int64   `gorm:"column:memory_generation;not null;default:0"`
	MemoryTidyLeaseUntil  *string `gorm:"column:memory_tidy_lease_until"`
	MemoryTidyLeaseOwner  *string `gorm:"column:memory_tidy_lease_owner"`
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

// BotProject represents a row in the bot_projects join table.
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

// MemoryTidyRun represents a row in the memory_tidy_runs table.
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

// MemoryIndexMeta represents a derived summary and trust metadata row in
// memory_index_meta. The table can be rebuilt deterministically from Markdown
// source files on disk.
type MemoryIndexMeta struct {
	DocKey        string `gorm:"column:doc_key;primaryKey"`
	ScopeKind     string `gorm:"column:scope_kind;not null"`
	ScopeID       string `gorm:"column:scope_id;not null"`
	Topic         string `gorm:"column:topic;not null"`
	Status        string `gorm:"column:status;not null"`
	SourceTrust   string `gorm:"column:source_trust;not null"`
	UpdatedAt     string `gorm:"column:updated_at;not null"`
	ContentSHA256 string `gorm:"column:content_sha256;not null"`
	L0Summary     string `gorm:"column:l0_summary;not null"`
	L1Outline     string `gorm:"column:l1_outline;not null"`
	CodeRefsJSON  string `gorm:"column:code_refs_json;not null;default:'[]'"`
	IndexedAt     string `gorm:"column:indexed_at;not null"`
}

// TableName returns the SQLite table name for MemoryIndexMeta.
func (MemoryIndexMeta) TableName() string {
	return "memory_index_meta"
}

// MemoryChunk represents a code-fence-safe Markdown chunk indexed by
// memory_chunks_fts.
type MemoryChunk struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	DocKey       string `gorm:"column:doc_key;not null"`
	ScopeKind    string `gorm:"column:scope_kind;not null"`
	ScopeID      string `gorm:"column:scope_id;not null"`
	Topic        string `gorm:"column:topic;not null"`
	Status       string `gorm:"column:status;not null"`
	ChunkIndex   int64  `gorm:"column:chunk_index;not null"`
	Heading      string `gorm:"column:heading;not null;default:''"`
	RawText      string `gorm:"column:raw_text;not null"`
	SearchTokens string `gorm:"column:search_tokens;not null"`
}

// TableName returns the SQLite table name for MemoryChunk.
func (MemoryChunk) TableName() string {
	return "memory_chunks"
}

// SessionChunk represents a derived transcript turn chunk indexed by
// session_chunks_fts for Bot-isolated session history search.
type SessionChunk struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	SessionID    string `gorm:"column:session_id;not null"`
	BotID        string `gorm:"column:bot_id;not null"`
	SessionKind  string `gorm:"column:session_kind;not null"`
	IsAutomation int64  `gorm:"column:is_automation;not null;default:0"`
	NodeSeq      int64  `gorm:"column:node_seq;not null"`
	Role         string `gorm:"column:role;not null"`
	UpdatedAt    string `gorm:"column:updated_at;not null"`
	RawText      string `gorm:"column:raw_text;not null"`
	SearchTokens string `gorm:"column:search_tokens;not null"`
}

// TableName returns the SQLite table name for SessionChunk.
func (SessionChunk) TableName() string {
	return "session_chunks"
}

// MemoryEmbedding reserves optional vector embedding storage keyed by
// memory_chunks.id.
type MemoryEmbedding struct {
	ChunkID          int64  `gorm:"column:chunk_id;primaryKey"`
	ModelID          string `gorm:"column:model_id;not null"`
	EmbedFingerprint string `gorm:"column:embed_fingerprint;not null"`
	Dim              int64  `gorm:"column:dim;not null"`
	VectorBlob       []byte `gorm:"column:vector_blob;not null"`
	UpdatedAt        string `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for MemoryEmbedding.
func (MemoryEmbedding) TableName() string {
	return "memory_embeddings"
}
