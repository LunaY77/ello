package model

// BrowserProfile represents a row in the browser_profiles table (DB-006).
type BrowserProfile struct {
	ID           string  `gorm:"column:id;primaryKey"`
	Name         string  `gorm:"column:name;not null"`
	ScopeKind    string  `gorm:"column:scope_kind;not null"`
	OwnerID      *string `gorm:"column:owner_id"`
	PartitionKey string  `gorm:"column:partition_key;not null;uniqueIndex"`
	CreatedAt    string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for BrowserProfile.
func (BrowserProfile) TableName() string {
	return "browser_profiles"
}

// BrowserTab represents a row in the browser_tabs table (DB-007).
type BrowserTab struct {
	ID           string  `gorm:"column:id;primaryKey"`
	SessionID    *string `gorm:"column:session_id"`
	ProjectID    *string `gorm:"column:project_id"`
	ProfileID    string  `gorm:"column:profile_id;not null"`
	URL          string  `gorm:"column:url;not null;default:'about:blank'"`
	Title        string  `gorm:"column:title;not null;default:''"`
	HostKind     string  `gorm:"column:host_kind;not null;default:'desktop'"`
	IsPinned     int64   `gorm:"column:is_pinned;not null"`
	LastActiveAt string  `gorm:"column:last_active_at;not null"`
	CreatedAt    string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for BrowserTab.
func (BrowserTab) TableName() string {
	return "browser_tabs"
}

// PageAnnotation represents a row in the page_annotations table (DB-022).
type PageAnnotation struct {
	ID           string  `gorm:"column:id;primaryKey"`
	SessionID    string  `gorm:"column:session_id;not null"`
	BrowserTabID *string `gorm:"column:browser_tab_id"`
	Intent       string  `gorm:"column:intent;not null;default:'change'"`
	Priority     string  `gorm:"column:priority;not null;default:'normal'"`
	PayloadJSON  string  `gorm:"column:payload_json;not null"`
	Status       string  `gorm:"column:status;not null;default:'draft'"`
	Revision     int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt    string  `gorm:"column:created_at;not null"`
	UpdatedAt    string  `gorm:"column:updated_at;not null"`
}

// TableName returns the SQLite table name for PageAnnotation.
func (PageAnnotation) TableName() string {
	return "page_annotations"
}
