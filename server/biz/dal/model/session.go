package model

// Session represents a row in the sessions table.
type Session struct {
	ID                        string  `gorm:"column:id;primaryKey"`
	SessionKind               string  `gorm:"column:session_kind;not null"`
	BotID                     string  `gorm:"column:bot_id;not null"`
	ProjectID                 *string `gorm:"column:project_id"`
	WorktreeID                *string `gorm:"column:worktree_id"`
	HarnessID                 string  `gorm:"column:harness_id;not null"`
	HarnessRef                *string `gorm:"column:harness_ref"`
	HarnessRefStale           int64   `gorm:"column:harness_ref_stale;not null"`
	PendingHarnessSwitch      *string `gorm:"column:pending_harness_switch"`
	ParentSessionID           *string `gorm:"column:parent_session_id"`
	ParentCallID              *string `gorm:"column:parent_call_id"`
	ForkedFromSessionID       *string `gorm:"column:forked_from_session_id"`
	ForkedAtNodeID            *string `gorm:"column:forked_at_node_id"`
	ForkAnchorJSON            *string `gorm:"column:fork_anchor_json"`
	Ephemeral                 int64   `gorm:"column:ephemeral;not null"`
	ActiveHeadNodeID          *string `gorm:"column:active_head_node_id"`
	LatestSeq                 int64   `gorm:"column:latest_seq;not null"`
	LastReadSeq               int64   `gorm:"column:last_read_seq;not null"`
	Title                     string  `gorm:"column:title;not null;default:''"`
	Pinned                    int64   `gorm:"column:pinned;not null"`
	Muted                     int64   `gorm:"column:muted;not null"`
	ArchivedAt                *string `gorm:"column:archived_at"`
	ModelOverride             *string `gorm:"column:model_override"`
	EffortOverride            *string `gorm:"column:effort_override"`
	FastOverride              *int64  `gorm:"column:fast_override"`
	PermissionModeOverride    *string `gorm:"column:permission_mode_override"`
	ComputerTargetOverride    *string `gorm:"column:computer_target_override"`
	ContextTokens             int64   `gorm:"column:context_tokens;not null"`
	ContextPrevTokens         int64   `gorm:"column:context_prev_tokens;not null"`
	ContextWindow             int64   `gorm:"column:context_window;not null"`
	ContextBreakdownJSON      *string `gorm:"column:context_breakdown_json"`
	LastSuggestion            *string `gorm:"column:last_suggestion"`
	LastMessagePreview        string  `gorm:"column:last_message_preview;not null;default:''"`
	OriginBotID               *string `gorm:"column:origin_bot_id"`
	OriginAutomationID        *string `gorm:"column:origin_automation_id"`
	Revision                  int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt                 string  `gorm:"column:created_at;not null"`
	UpdatedAt                 string  `gorm:"column:updated_at;not null"`
	FrozenPromptText          string  `gorm:"column:frozen_prompt_text;not null;default:''"`
	FrozenPromptMetaJSON      string  `gorm:"column:frozen_prompt_meta_json;not null;default:'{}'"`
	LastSyncedContextMetaJSON string  `gorm:"column:last_synced_context_meta_json;not null;default:'{}'"`
}

// TableName returns the SQLite table name for Session.
func (Session) TableName() string {
	return "sessions"
}

// SessionNode represents a row in the session_nodes table.
type SessionNode struct {
	NodeID            string  `gorm:"column:node_id;primaryKey"`
	SessionID         string  `gorm:"column:session_id;not null;uniqueIndex:uq_session_nodes_session_seq"`
	ParentNodeID      *string `gorm:"column:parent_node_id"`
	Seq               int64   `gorm:"column:seq;not null;uniqueIndex:uq_session_nodes_session_seq"`
	Kind              string  `gorm:"column:kind;not null"`
	Role              *string `gorm:"column:role"`
	ReplyToNodeID     *string `gorm:"column:reply_to_node_id"`
	RunID             *string `gorm:"column:run_id"`
	InputID           *string `gorm:"column:input_id"`
	SourceKind        *string `gorm:"column:source_kind"`
	SourceConnectorID *string `gorm:"column:source_connector_id"`
	GitCheckpointRef  *string `gorm:"column:git_checkpoint_ref"`
	HasFileChanges    int64   `gorm:"column:has_file_changes;not null"`
	ByteOffset        int64   `gorm:"column:byte_offset;not null"`
	ByteLength        int64   `gorm:"column:byte_length;not null"`
	HasImages         int64   `gorm:"column:has_images;not null"`
	TokenEstimate     int64   `gorm:"column:token_estimate;not null"`
	IsOnActiveBranch  int64   `gorm:"column:is_on_active_branch;not null"`
	CreatedAt         string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for SessionNode.
func (SessionNode) TableName() string {
	return "session_nodes"
}

// SessionRewind represents a row in the session_rewinds table.
type SessionRewind struct {
	RewindID         string  `gorm:"column:rewind_id;primaryKey"`
	SessionID        string  `gorm:"column:session_id;not null"`
	PrevHeadNodeID   string  `gorm:"column:prev_head_node_id;not null"`
	NewHeadNodeID    *string `gorm:"column:new_head_node_id"`
	PrevHarnessRef   *string `gorm:"column:prev_harness_ref"`
	DiscardedCount   int64   `gorm:"column:discarded_count;not null"`
	PrefillText      string  `gorm:"column:prefill_text;not null;default:''"`
	GitCheckpointRef *string `gorm:"column:git_checkpoint_ref"`
	CreatedAt        string  `gorm:"column:created_at;not null"`
	RestoredAt       *string `gorm:"column:restored_at"`
}

// TableName returns the SQLite table name for SessionRewind.
func (SessionRewind) TableName() string {
	return "session_rewinds"
}

// SessionHarnessThread represents a row in the session_harness_threads table.
type SessionHarnessThread struct {
	SessionID        string  `gorm:"column:session_id;primaryKey"`
	HarnessID        string  `gorm:"column:harness_id;primaryKey"`
	NativeRef        string  `gorm:"column:native_ref;not null"`
	SyncedUpToNodeID *string `gorm:"column:synced_up_to_node_id"`
	UpdatedAt        string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for SessionHarnessThread.
func (SessionHarnessThread) TableName() string {
	return "session_harness_threads"
}

// Run represents a row in the runs table.
type Run struct {
	ID                 string  `gorm:"column:id;primaryKey"`
	SessionID          string  `gorm:"column:session_id;not null"`
	BotID              string  `gorm:"column:bot_id;not null"`
	HarnessID          string  `gorm:"column:harness_id;not null"`
	Status             string  `gorm:"column:status;not null"`
	TriggerKind        string  `gorm:"column:trigger_kind;not null"`
	Priority           int64   `gorm:"column:priority;not null"`
	HarnessPID         *int64  `gorm:"column:harness_pid"`
	TraceID            *string `gorm:"column:trace_id"`
	ParentSpanID       *string `gorm:"column:parent_span_id"`
	UsageJSON          *string `gorm:"column:usage_json"`
	CostUSDEst         float64 `gorm:"column:cost_usd_est;not null"`
	CacheSavingsUSDEst float64 `gorm:"column:cache_savings_usd_est;not null"`
	ErrorCode          *string `gorm:"column:error_code"`
	ErrorMessage       *string `gorm:"column:error_message"`
	CreatedAt          string  `gorm:"column:created_at;not null"`
	StartedAt          *string `gorm:"column:started_at"`
	EndedAt            *string `gorm:"column:ended_at"`
	DispatchID         *string `gorm:"column:dispatch_id"`
}

// TableName returns the SQLite table name for Run.
func (Run) TableName() string {
	return "runs"
}

// RunQueueItem represents a row in the run_queue_items table.
type RunQueueItem struct {
	ID           string  `gorm:"column:id;primaryKey"`
	SessionID    string  `gorm:"column:session_id;not null"`
	DeliveryMode string  `gorm:"column:delivery_mode;not null;default:'auto'"`
	Status       string  `gorm:"column:status;not null;default:'queued'"`
	InputID      string  `gorm:"column:input_id;not null;uniqueIndex"`
	PayloadJSON  string  `gorm:"column:payload_json;not null"`
	Position     int64   `gorm:"column:position;not null"`
	CreatedAt    string  `gorm:"column:created_at;not null"`
	UpdatedAt    string  `gorm:"column:updated_at;not null"`
	TriggerKind  string  `gorm:"column:trigger_kind;not null;default:'user'"`
	Priority     int64   `gorm:"column:priority;not null"`
	DispatchID   *string `gorm:"column:dispatch_id"`
	Traceparent  *string `gorm:"column:traceparent"`
	Tracestate   *string `gorm:"column:tracestate"`
}

// TableName returns the SQLite table name for RunQueueItem.
func (RunQueueItem) TableName() string {
	return "run_queue_items"
}
