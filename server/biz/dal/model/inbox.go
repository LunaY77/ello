package model

// InboxItem represents a row in the inbox_items table (DB-016).
type InboxItem struct {
	ID             string  `gorm:"column:id;primaryKey"`
	Kind           string  `gorm:"column:kind;not null"`
	State          string  `gorm:"column:state;not null;default:'pending'"`
	BotID          string  `gorm:"column:bot_id;not null"`
	SessionID      *string `gorm:"column:session_id"`
	RunID          *string `gorm:"column:run_id"`
	CallID         *string `gorm:"column:call_id"`
	Title          string  `gorm:"column:title;not null"`
	Summary        string  `gorm:"column:summary;not null;default:''"`
	PayloadJSON    string  `gorm:"column:payload_json;not null"`
	ArgsHash       *string `gorm:"column:args_hash"`
	ResolutionJSON *string `gorm:"column:resolution_json"`
	DecidedVia     *string `gorm:"column:decided_via"`
	ExpiresAt      *string `gorm:"column:expires_at"`
	Revision       int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt      string  `gorm:"column:created_at;not null"`
	ResolvedAt     *string `gorm:"column:resolved_at"`
}

// TableName returns the SQLite table name for InboxItem.
func (InboxItem) TableName() string {
	return "inbox_items"
}
