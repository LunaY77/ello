package model

// EventWait represents a durable one-shot event or timeout wait entry stored
// in SQLite. Arriving collaboration or external events and deadline sweeps
// resolve an active row inside a single IMMEDIATE write transaction so alarms
// never double-fire after an early event match.
type EventWait struct {
	ID              string  `gorm:"column:id;primaryKey"`
	TargetBotID     string  `gorm:"column:target_bot_id;not null"`
	TargetSessionID *string `gorm:"column:target_session_id"`
	WorkItemID      *string `gorm:"column:work_item_id"`
	WaitKind        string  `gorm:"column:wait_kind;not null"`
	MatchRefID      string  `gorm:"column:match_ref_id;not null;default:''"`
	EventFilterJSON string  `gorm:"column:event_filter_json;not null;default:'{}'"`
	DeadlineAt      *string `gorm:"column:deadline_at"`
	PromptNote      string  `gorm:"column:prompt_note;not null;default:''"`
	State           string  `gorm:"column:state;not null;default:'active'"`
	OutcomeJSON     *string `gorm:"column:outcome_json"`
	Traceparent     string  `gorm:"column:traceparent;not null;default:''"`
	Tracestate      string  `gorm:"column:tracestate;not null;default:''"`
	CreatedAt       string  `gorm:"column:created_at;not null"`
	ResolvedAt      *string `gorm:"column:resolved_at"`
}

// TableName returns the SQLite table name for EventWait.
func (EventWait) TableName() string {
	return "event_waits"
}
