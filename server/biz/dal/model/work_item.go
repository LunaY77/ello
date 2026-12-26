package model

// WorkItem represents a row in the work_items table.
type WorkItem struct {
	ID                     string  `gorm:"column:id;primaryKey"`
	ParentItemID           *string `gorm:"column:parent_item_id"`
	Depth                  int64   `gorm:"column:depth;not null;default:1"`
	OwnerBotID             string  `gorm:"column:owner_bot_id;not null"`
	OriginBotID            *string `gorm:"column:origin_bot_id"`
	ProjectID              *string `gorm:"column:project_id"`
	WorktreeID             *string `gorm:"column:worktree_id"`
	SessionID              *string `gorm:"column:session_id"`
	SwarmTaskID            *string `gorm:"column:swarm_task_id"`
	Title                  string  `gorm:"column:title;not null"`
	Description            string  `gorm:"column:description;not null;default:''"`
	DoneMeans              string  `gorm:"column:done_means;not null;default:''"`
	Status                 string  `gorm:"column:status;not null;default:'planned'"`
	WaitingNote            *string `gorm:"column:waiting_note"`
	Priority               string  `gorm:"column:priority;not null;default:'p2'"`
	Revision               int64   `gorm:"column:revision;not null;default:1"`
	CreatedAt              string  `gorm:"column:created_at;not null"`
	UpdatedAt              string  `gorm:"column:updated_at;not null"`
	ClosedAt               *string `gorm:"column:closed_at"`
	VerificationPolicyJSON *string `gorm:"column:verification_policy_json"`
	LatestReceiptID        *string `gorm:"column:latest_receipt_id"`
	SourceSessionID        *string `gorm:"column:source_session_id"`
	SourceNodeID           *string `gorm:"column:source_node_id"`
}

// TableName returns the SQLite table name for WorkItem.
func (WorkItem) TableName() string {
	return "work_items"
}

// WorkItemComment represents a row in the work_item_comments table.
type WorkItemComment struct {
	ID               string  `gorm:"column:id;primaryKey"`
	ItemID           string  `gorm:"column:item_id;not null"`
	AuthorKind       string  `gorm:"column:author_kind;not null"`
	AuthorBotID      *string `gorm:"column:author_bot_id"`
	Kind             string  `gorm:"column:kind;not null;default:'comment'"`
	Body             string  `gorm:"column:body;not null"`
	AttachmentsJSON  string  `gorm:"column:attachments_json;not null;default:'[]'"`
	AskJSON          *string `gorm:"column:ask_json"`
	ProgressJSON     *string `gorm:"column:progress_json"`
	ReplyToCommentID *string `gorm:"column:reply_to_comment_id"`
	ReplyToQuestion  *string `gorm:"column:reply_to_question"`
	SourceSessionID  *string `gorm:"column:source_session_id"`
	SourceNodeID     *string `gorm:"column:source_node_id"`
	SourceRunID      *string `gorm:"column:source_run_id"`
	CreatedAt        string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for WorkItemComment.
func (WorkItemComment) TableName() string {
	return "work_item_comments"
}

// WorkItemLink represents a row in the work_item_links table.
type WorkItemLink struct {
	ID          string  `gorm:"column:id;primaryKey"`
	ItemID      string  `gorm:"column:item_id;not null"`
	LinkKind    string  `gorm:"column:link_kind;not null"`
	TargetRef   string  `gorm:"column:target_ref;not null"`
	InboxItemID *string `gorm:"column:inbox_item_id"`
	Label       string  `gorm:"column:label;not null;default:''"`
	CreatedAt   string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for WorkItemLink.
func (WorkItemLink) TableName() string {
	return "work_item_links"
}

// ItemDependency represents a row in the item_dependencies table.
type ItemDependency struct {
	ItemID          string `gorm:"column:item_id;primaryKey"`
	DependsOnItemID string `gorm:"column:depends_on_item_id;primaryKey"`
	CreatedAt       string `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for ItemDependency.
func (ItemDependency) TableName() string {
	return "item_dependencies"
}

// WorkItemShare represents an explicit cross-Bot read or write share grant on
// a work item in the work_item_shares table.
type WorkItemShare struct {
	ItemID         string  `gorm:"column:item_id;primaryKey"`
	BotID          string  `gorm:"column:bot_id;primaryKey"`
	AccessLevel    string  `gorm:"column:access_level;not null;default:'read'"`
	GrantedByBotID *string `gorm:"column:granted_by_bot_id"`
	CreatedAt      string  `gorm:"column:created_at;not null"`
}

// TableName returns the SQLite table name for WorkItemShare.
func (WorkItemShare) TableName() string {
	return "work_item_shares"
}
