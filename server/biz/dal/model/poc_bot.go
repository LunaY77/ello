// Package model defines GORM database entity structs physically isolated from
// IDL transport DTOs in server/biz/model.
package model

// PocBot represents a row in the poc_bots table used for M0 DAL verification.
type PocBot struct {
	ID        string `gorm:"column:id;primaryKey"`
	Name      string `gorm:"column:name;uniqueIndex;not null"`
	Role      string `gorm:"column:role;not null;default:''"`
	Revision  int64  `gorm:"column:revision;not null;default:1"`
	CreatedAt string `gorm:"column:created_at;not null"`
	UpdatedAt string `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for PocBot.
func (PocBot) TableName() string {
	return "poc_bots"
}

// ChangeEvent represents a row in the change_events Outbox table.
type ChangeEvent struct {
	Seq         int64  `gorm:"column:seq;primaryKey;autoIncrement"`
	Entity      string `gorm:"column:entity;not null"`
	Action      string `gorm:"column:action;not null"`
	EntityID    string `gorm:"column:entity_id;not null"`
	PayloadJSON string `gorm:"column:payload_json;not null;default:'{}'"`
	CreatedAt   string `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for ChangeEvent.
func (ChangeEvent) TableName() string {
	return "change_events"
}
