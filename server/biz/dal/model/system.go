package model

// ChangeEvent represents a row in the change_events Outbox table (DB-008).
type ChangeEvent struct {
	Seq       int64   `gorm:"column:seq;primaryKey;autoIncrement"`
	Entity    string  `gorm:"column:entity;not null"`
	Action    string  `gorm:"column:action;not null"`
	EntityID  string  `gorm:"column:entity_id;not null"`
	ScopeJSON string  `gorm:"column:scope_json;not null;default:'{}'"`
	Revision  *int64  `gorm:"column:revision"`
	PatchJSON *string `gorm:"column:patch_json"`
	CreatedAt string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for ChangeEvent.
func (ChangeEvent) TableName() string {
	return "change_events"
}

// IdempotencyKey represents a row in the idempotency_keys table (DB-015).
type IdempotencyKey struct {
	IdemKey      string `gorm:"column:idem_key;primaryKey"`
	Method       string `gorm:"column:method;not null"`
	Route        string `gorm:"column:route;not null"`
	RequestHash  string `gorm:"column:request_hash;not null"`
	StatusCode   int64  `gorm:"column:status_code;not null"`
	ResponseJSON string `gorm:"column:response_json;not null"`
	CreatedAt    string `gorm:"column:created_at;not null"`
	ExpiresAt    string `gorm:"column:expires_at;not null"`
}

// TableName returns the SQLite table name for IdempotencyKey.
func (IdempotencyKey) TableName() string {
	return "idempotency_keys"
}

// AppSetting represents a row in the app_settings table (DB-001).
type AppSetting struct {
	Key       string `gorm:"column:key;primaryKey"`
	ValueJSON string `gorm:"column:value_json;not null"`
	Revision  int64  `gorm:"column:revision;not null;default:1"`
	UpdatedAt string `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for AppSetting.
func (AppSetting) TableName() string {
	return "app_settings"
}
