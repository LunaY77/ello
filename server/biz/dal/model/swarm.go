package model

// SwarmTask represents a row in the swarm_tasks table (DB-034).
type SwarmTask struct {
	ID                     string  `gorm:"column:id;primaryKey"`
	SwarmID                string  `gorm:"column:swarm_id;not null"`
	CoordinatorSessionID   string  `gorm:"column:coordinator_session_id;not null"`
	Title                  string  `gorm:"column:title;not null"`
	SpecJSON               string  `gorm:"column:spec_json;not null;default:'{}'"`
	Status                 string  `gorm:"column:status;not null;default:'pending'"`
	ActiveDispatchID       *string `gorm:"column:active_dispatch_id"`
	AssignedBotID          *string `gorm:"column:assigned_bot_id"`
	AssignedSessionID      *string `gorm:"column:assigned_session_id"`
	WorktreeID             *string `gorm:"column:worktree_id"`
	ResultJSON             *string `gorm:"column:result_json"`
	Revision               int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt              string  `gorm:"column:created_at;not null"`
	UpdatedAt              string  `gorm:"column:updated_at;not null"`
	OriginBotID            *string `gorm:"column:origin_bot_id"`
	WorkItemID             *string `gorm:"column:work_item_id"`
	DependsOnTaskIDsJSON   string  `gorm:"column:depends_on_task_ids_json;not null;default:'[]'"`
	VerificationPolicyJSON *string `gorm:"column:verification_policy_json"`
	HandoffPayloadJSON     *string `gorm:"column:handoff_payload_json"`
	FailureCount           int64   `gorm:"column:failure_count;not null"`
	MaxAttempts            int64   `gorm:"column:max_attempts;not null;default:3"`
	Depth                  int64   `gorm:"column:depth;not null;default:1"`
}

// TableName returns the SQLite table name for SwarmTask.
func (SwarmTask) TableName() string {
	return "swarm_tasks"
}

// SwarmDispatch represents a row in the swarm_dispatches table (DB-033).
type SwarmDispatch struct {
	ID              string  `gorm:"column:id;primaryKey"`
	TaskID          string  `gorm:"column:task_id;not null;uniqueIndex:uq_swarm_dispatches_task_attempt"`
	RunID           *string `gorm:"column:run_id"`
	SessionID       string  `gorm:"column:session_id;not null"`
	BotID           string  `gorm:"column:bot_id;not null"`
	Attempt         int64   `gorm:"column:attempt;not null;default:1;uniqueIndex:uq_swarm_dispatches_task_attempt"`
	Status          string  `gorm:"column:status;not null;default:'running'"`
	Traceparent     *string `gorm:"column:traceparent"`
	Tracestate      *string `gorm:"column:tracestate"`
	StartedAt       string  `gorm:"column:started_at;not null"`
	EndedAt         *string `gorm:"column:ended_at"`
	ProgressNote    *string `gorm:"column:progress_note"`
	InfraRetryCount int64   `gorm:"column:infra_retry_count;not null"`
}

// TableName returns the SQLite table name for SwarmDispatch.
func (SwarmDispatch) TableName() string {
	return "swarm_dispatches"
}

// VerificationReceipt represents a row in the verification_receipts table (DB-036).
type VerificationReceipt struct {
	ID            string  `gorm:"column:id;primaryKey"`
	TaskID        string  `gorm:"column:task_id;not null"`
	DispatchID    string  `gorm:"column:dispatch_id;not null"`
	HeadSHA       string  `gorm:"column:head_sha;not null"`
	Command       string  `gorm:"column:command;not null"`
	ExitCode      int64   `gorm:"column:exit_code;not null"`
	StdoutTail    string  `gorm:"column:stdout_tail;not null;default:''"`
	ReviewerBotID *string `gorm:"column:reviewer_bot_id"`
	ReviewVerdict *string `gorm:"column:review_verdict"`
	ReviewNotes   *string `gorm:"column:review_notes"`
	VerifiedAt    string  `gorm:"column:verified_at;not null"`
}

// TableName returns the SQLite table name for VerificationReceipt.
func (VerificationReceipt) TableName() string {
	return "verification_receipts"
}

// SwarmTelemetrySummary represents a row in the swarm_telemetry_summaries table (DB-035).
type SwarmTelemetrySummary struct {
	SwarmID                      string  `gorm:"column:swarm_id;primaryKey"`
	SchemaVersion                string  `gorm:"column:schema_version;not null;default:'telemetry.v1'"`
	ServerVersion                string  `gorm:"column:server_version;not null"`
	ServerGitSHA                 string  `gorm:"column:server_git_sha;not null"`
	ConfigHash                   string  `gorm:"column:config_hash;not null"`
	PlanHash                     string  `gorm:"column:plan_hash;not null"`
	SummaryJSON                  string  `gorm:"column:summary_json;not null;default:'{}'"`
	WallClockMS                  int64   `gorm:"column:wall_clock_ms;not null"`
	SumWorkerActiveMS            int64   `gorm:"column:sum_worker_active_ms;not null"`
	CriticalPathMS               int64   `gorm:"column:critical_path_ms;not null"`
	ParallelSpeedup              float64 `gorm:"column:parallel_speedup;not null"`
	TotalTokens                  int64   `gorm:"column:total_tokens;not null"`
	CoordinationOverheadRatio    float64 `gorm:"column:coordination_overhead_ratio;not null"`
	CoordinatorPeakContextTokens int64   `gorm:"column:coordinator_peak_context_tokens;not null"`
	SubmitCount                  int64   `gorm:"column:submit_count;not null"`
	VerifierRejectCount          int64   `gorm:"column:verifier_reject_count;not null"`
	FalseCompletionRate          float64 `gorm:"column:false_completion_rate;not null"`
	PingPongBlockedCount         int64   `gorm:"column:ping_pong_blocked_count;not null"`
	FinalPass                    *int64  `gorm:"column:final_pass"`
	UpdatedAt                    string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for SwarmTelemetrySummary.
func (SwarmTelemetrySummary) TableName() string {
	return "swarm_telemetry_summaries"
}

// BotMessage represents a row in the bot_messages table (DB-003).
type BotMessage struct {
	ID            string  `gorm:"column:id;primaryKey"`
	SwarmID       string  `gorm:"column:swarm_id;not null"`
	FromSessionID *string `gorm:"column:from_session_id"`
	FromBotID     string  `gorm:"column:from_bot_id;not null"`
	ToSessionID   *string `gorm:"column:to_session_id"`
	ToBotID       string  `gorm:"column:to_bot_id;not null"`
	ThreadID      *string `gorm:"column:thread_id"`
	ReplyToMsgID  *string `gorm:"column:reply_to_msg_id"`
	Kind          string  `gorm:"column:kind;not null"`
	PayloadJSON   string  `gorm:"column:payload_json;not null;default:'{}'"`
	Status        string  `gorm:"column:status;not null;default:'pending'"`
	DispatchID    *string `gorm:"column:dispatch_id"`
	Traceparent   *string `gorm:"column:traceparent"`
	Tracestate    *string `gorm:"column:tracestate"`
	CreatedAt     string  `gorm:"column:created_at;not null"`
	QueuedAt      *string `gorm:"column:queued_at"`
	DeliveredAt   *string `gorm:"column:delivered_at"`
	ConsumedAt    *string `gorm:"column:consumed_at"`
	HopCount      int64   `gorm:"column:hop_count;not null"`
	DedupeKey     *string `gorm:"column:dedupe_key"`
	AwaitsAnswer  int64   `gorm:"column:awaits_answer;not null"`
	ExpiresAt     *string `gorm:"column:expires_at"`
}

// TableName returns the SQLite table name for BotMessage.
func (BotMessage) TableName() string {
	return "bot_messages"
}

// MailboxDelivery represents a row in the mailbox_deliveries table (DB-018).
type MailboxDelivery struct {
	SessionID   string `gorm:"column:session_id;primaryKey"`
	MessageID   string `gorm:"column:message_id;primaryKey"`
	OperationID string `gorm:"column:operation_id;not null"`
	DeliveredAt string `gorm:"column:delivered_at;not null"`
}

// TableName returns the SQLite table name for MailboxDelivery.
func (MailboxDelivery) TableName() string {
	return "mailbox_deliveries"
}
