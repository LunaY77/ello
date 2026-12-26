package model

// DelegationTask represents a row in the delegation_tasks table.
type DelegationTask struct {
	ID                   string  `gorm:"column:id;primaryKey"`
	SwarmID              string  `gorm:"column:swarm_id;not null"`
	CoordinatorSessionID string  `gorm:"column:coordinator_session_id;not null"`
	Title                string  `gorm:"column:title;not null"`
	SpecJSON             string  `gorm:"column:spec_json;not null;default:'{}'"`
	Status               string  `gorm:"column:status;not null;default:'pending'"`
	ActiveDispatchID     *string `gorm:"column:active_dispatch_id"`
	AssignedBotID        *string `gorm:"column:assigned_bot_id"`
	AssignedSessionID    *string `gorm:"column:assigned_session_id"`
	WorktreeID           *string `gorm:"column:worktree_id"`
	ResultJSON           *string `gorm:"column:result_json"`
	Revision             int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt            string  `gorm:"column:created_at;not null"`
	UpdatedAt            string  `gorm:"column:updated_at;not null"`
	OriginBotID          *string `gorm:"column:origin_bot_id"`
	WorkItemID           *string `gorm:"column:work_item_id"`
	MaxAttempts          int64   `gorm:"column:max_attempts;not null;default:3"`
	Depth                int64   `gorm:"column:depth;not null;default:1"`
}

// TableName returns the SQLite table name for DelegationTask.
func (DelegationTask) TableName() string {
	return "delegation_tasks"
}

// DelegationDispatch represents a row in the delegation_dispatches table.
type DelegationDispatch struct {
	ID           string  `gorm:"column:id;primaryKey"`
	TaskID       string  `gorm:"column:task_id;not null;uniqueIndex:uq_delegation_dispatches_task_attempt"`
	RunID        *string `gorm:"column:run_id"`
	SessionID    string  `gorm:"column:session_id;not null"`
	BotID        string  `gorm:"column:bot_id;not null"`
	Attempt      int64   `gorm:"column:attempt;not null;default:1;uniqueIndex:uq_delegation_dispatches_task_attempt"`
	Status       string  `gorm:"column:status;not null;default:'running'"`
	Traceparent  *string `gorm:"column:traceparent"`
	Tracestate   *string `gorm:"column:tracestate"`
	StartedAt    string  `gorm:"column:started_at;not null"`
	EndedAt      *string `gorm:"column:ended_at"`
	ProgressNote *string `gorm:"column:progress_note"`
}

// TableName returns the SQLite table name for DelegationDispatch.
func (DelegationDispatch) TableName() string {
	return "delegation_dispatches"
}

// BotMessage represents a point-to-point message row in the bot_messages table.
type BotMessage struct {
	ID            string  `gorm:"column:id;primaryKey"`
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
	AwaitsAnswer  int64   `gorm:"column:awaits_answer;not null"`
}

// TableName returns the SQLite table name for BotMessage.
func (BotMessage) TableName() string {
	return "bot_messages"
}

// MailboxDelivery represents a delivery receipt row in the mailbox_deliveries table.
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
