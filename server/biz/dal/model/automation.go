package model

// Automation represents a row in the automations table.
type Automation struct {
	ID                string  `gorm:"column:id;primaryKey"`
	Name              string  `gorm:"column:name;not null"`
	BotID             string  `gorm:"column:bot_id;not null"`
	ProjectID         *string `gorm:"column:project_id"`
	WorktreeID        *string `gorm:"column:worktree_id"`
	TriggerKind       string  `gorm:"column:trigger_kind;not null"`
	ScheduleExpr      *string `gorm:"column:schedule_expr"`
	Timezone          string  `gorm:"column:timezone;not null;default:'UTC'"`
	OverlapPolicy     string  `gorm:"column:overlap_policy;not null;default:'skip'"`
	PrecheckCmd       *string `gorm:"column:precheck_cmd"`
	PrecheckTimeoutS  int64   `gorm:"column:precheck_timeout_s;not null;default:15"`
	Prompt            string  `gorm:"column:prompt;not null"`
	DeliveryPolicy    string  `gorm:"column:delivery_policy;not null;default:'on_non_empty'"`
	TargetConnectorID *string `gorm:"column:target_connector_id"`
	TargetPeerID      *string `gorm:"column:target_peer_id"`
	Enabled           int64   `gorm:"column:enabled;not null"`
	NextFireAt        *string `gorm:"column:next_fire_at"`
	LastRunID         *string `gorm:"column:last_run_id"`
	LastRunAt         *string `gorm:"column:last_run_at"`
	LastStatus        string  `gorm:"column:last_status;not null;default:'idle'"`
	Revision          int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt         string  `gorm:"column:created_at;not null"`
	UpdatedAt         string  `gorm:"column:updated_at;not null"`
	EventFilterJSON   *string `gorm:"column:event_filter_json"`
	Once              int64   `gorm:"column:once;not null"`
	DeadlineAt        *string `gorm:"column:deadline_at"`
	WorkItemID        *string `gorm:"column:work_item_id"`
}

// TableName returns the SQLite table name for Automation.
func (Automation) TableName() string {
	return "automations"
}

// AutomationRun represents a row in the automation_runs table.
type AutomationRun struct {
	ID             string  `gorm:"column:id;primaryKey"`
	AutomationID   string  `gorm:"column:automation_id;not null"`
	SessionID      *string `gorm:"column:session_id"`
	RunID          *string `gorm:"column:run_id"`
	TriggerSource  string  `gorm:"column:trigger_source;not null"`
	Status         string  `gorm:"column:status;not null"`
	PrecheckExit   *int64  `gorm:"column:precheck_exit"`
	PrecheckOutput *string `gorm:"column:precheck_output"`
	DeliveryStatus *string `gorm:"column:delivery_status"`
	DeliveryReason *string `gorm:"column:delivery_reason"`
	OutputSummary  *string `gorm:"column:output_summary"`
	DurationMS     *int64  `gorm:"column:duration_ms"`
	ErrorCode      *string `gorm:"column:error_code"`
	ErrorMessage   *string `gorm:"column:error_message"`
	StartedAt      string  `gorm:"column:started_at;not null"`
	EndedAt        *string `gorm:"column:ended_at"`
}

// TableName returns the SQLite table name for AutomationRun.
func (AutomationRun) TableName() string {
	return "automation_runs"
}

// OnceWait represents a row in the once_waits table.
type OnceWait struct {
	ID              string  `gorm:"column:id;primaryKey"`
	OwnerBotID      string  `gorm:"column:owner_bot_id;not null"`
	OwnerSessionID  *string `gorm:"column:owner_session_id"`
	WorkItemID      *string `gorm:"column:work_item_id"`
	EventType       string  `gorm:"column:event_type;not null"`
	EventFilterJSON string  `gorm:"column:event_filter_json;not null;default:'{}'"`
	Prompt          string  `gorm:"column:prompt;not null;default:''"`
	DeadlineAt      string  `gorm:"column:deadline_at;not null"`
	State           string  `gorm:"column:state;not null;default:'armed'"`
	OutcomeJSON     *string `gorm:"column:outcome_json"`
	CreatedAt       string  `gorm:"column:created_at;not null"`
	ConsumedAt      *string `gorm:"column:consumed_at"`
}

// TableName returns the SQLite table name for OnceWait.
func (OnceWait) TableName() string {
	return "once_waits"
}
