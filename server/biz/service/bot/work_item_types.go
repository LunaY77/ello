package bot

// WorkItem hierarchy, DAG, and pagination safety limits.
const (
	MaxItemTreeDepth           = 3
	MaxItemDependenciesPerNode = 32
	MaxDAGTraversalNodes       = 512
	DefaultItemsPageLimit      = 50
	MaxItemsPageLimit          = 200
)

// WorkItemStatus represents a work_items lifecycle state.
type WorkItemStatus string

// Canonical work item statuses enforced by ck_work_items_status.
const (
	WorkItemStatusPlanned    WorkItemStatus = "planned"
	WorkItemStatusInProgress WorkItemStatus = "in_progress"
	WorkItemStatusNeedsYou   WorkItemStatus = "needs_you"
	WorkItemStatusWaiting    WorkItemStatus = "waiting"
	WorkItemStatusDone       WorkItemStatus = "done"
	WorkItemStatusCancelled  WorkItemStatus = "cancelled"
)

// WorkItemPriority represents a work_items priority tier.
type WorkItemPriority string

// Canonical work item priorities enforced by ck_work_items_priority.
const (
	WorkItemPriorityP0 WorkItemPriority = "p0"
	WorkItemPriorityP1 WorkItemPriority = "p1"
	WorkItemPriorityP2 WorkItemPriority = "p2"
	WorkItemPriorityP3 WorkItemPriority = "p3"
)

// WorkItemCommentAuthorKind identifies who authored a work_item_comments row.
type WorkItemCommentAuthorKind string

// Canonical work item comment author kinds.
const (
	CommentAuthorUser   WorkItemCommentAuthorKind = "user"
	CommentAuthorBot    WorkItemCommentAuthorKind = "bot"
	CommentAuthorSystem WorkItemCommentAuthorKind = "system"
)

// WorkItemLinkKind classifies a work_item_links target reference.
type WorkItemLinkKind string

// Canonical work item link kinds enforced by ck_work_item_links_kind.
const (
	LinkKindSession       WorkItemLinkKind = "session"
	LinkKindInboxItem     WorkItemLinkKind = "inbox_item"
	LinkKindSwarmTask     WorkItemLinkKind = "swarm_task"
	LinkKindSwarmDispatch WorkItemLinkKind = "swarm_dispatch"
	LinkKindGitHubPR      WorkItemLinkKind = "github_pr"
	LinkKindGitHubIssue   WorkItemLinkKind = "github_issue"
	LinkKindBrowserTab    WorkItemLinkKind = "browser_tab"
	LinkKindURL           WorkItemLinkKind = "url"
)

var (
	validWorkItemStatuses = map[WorkItemStatus]struct{}{
		WorkItemStatusPlanned: {}, WorkItemStatusInProgress: {},
		WorkItemStatusNeedsYou: {}, WorkItemStatusWaiting: {},
		WorkItemStatusDone: {}, WorkItemStatusCancelled: {},
	}
	validWorkItemPriorities = map[WorkItemPriority]struct{}{
		WorkItemPriorityP0: {}, WorkItemPriorityP1: {},
		WorkItemPriorityP2: {}, WorkItemPriorityP3: {},
	}
	validCommentAuthorKinds = map[WorkItemCommentAuthorKind]struct{}{
		CommentAuthorUser: {}, CommentAuthorBot: {}, CommentAuthorSystem: {},
	}
	validWorkItemLinkKinds = map[WorkItemLinkKind]struct{}{
		LinkKindSession: {}, LinkKindInboxItem: {}, LinkKindSwarmTask: {},
		LinkKindSwarmDispatch: {}, LinkKindGitHubPR: {}, LinkKindGitHubIssue: {},
		LinkKindBrowserTab: {}, LinkKindURL: {},
	}
)

func isTerminalWorkItemStatus(st WorkItemStatus) bool {
	return st == WorkItemStatusDone || st == WorkItemStatusCancelled
}

// WorkItemProgressSummary aggregates direct child item counts by status.
type WorkItemProgressSummary struct {
	Total      int `json:"total"`
	Done       int `json:"done"`
	InProgress int `json:"in_progress"`
	NeedsYou   int `json:"needs_you"`
	Waiting    int `json:"waiting"`
	Cancelled  int `json:"cancelled"`
}

// WorkItemView is the canonical read-only projection of a work_items record.
type WorkItemView struct {
	ID                string                  `json:"id"`
	ParentItemID      *string                 `json:"parent_item_id,omitempty"`
	Depth             int64                   `json:"depth"`
	OwnerBotID        string                  `json:"owner_bot_id"`
	OwnerBotName      string                  `json:"owner_bot_name"`
	OriginBotID       *string                 `json:"origin_bot_id,omitempty"`
	OriginBotName     *string                 `json:"origin_bot_name,omitempty"`
	ProjectID         *string                 `json:"project_id,omitempty"`
	WorktreeID        *string                 `json:"worktree_id,omitempty"`
	WorktreeBranch    *string                 `json:"worktree_branch,omitempty"`
	SessionID         *string                 `json:"session_id,omitempty"`
	SwarmTaskID       *string                 `json:"swarm_task_id,omitempty"`
	Title             string                  `json:"title"`
	Description       string                  `json:"description"`
	DoneMeans         string                  `json:"done_means"`
	Status            WorkItemStatus          `json:"status"`
	WaitingNote       *string                 `json:"waiting_note,omitempty"`
	Priority          WorkItemPriority        `json:"priority"`
	PendingInboxCount int                     `json:"pending_inbox_count"`
	PendingInboxIDs   []string                `json:"pending_inbox_ids"`
	BlockedByItemIDs  []string                `json:"blocked_by_item_ids"`
	Progress          WorkItemProgressSummary `json:"progress"`
	Revision          int64                   `json:"revision"`
	CreatedAt         string                  `json:"created_at"`
	UpdatedAt         string                  `json:"updated_at"`
	ClosedAt          *string                 `json:"closed_at,omitempty"`
}

// WorkItemCommentView represents a single work_item_comments entry.
type WorkItemCommentView struct {
	ID          string                    `json:"id"`
	ItemID      string                    `json:"item_id"`
	AuthorKind  WorkItemCommentAuthorKind `json:"author_kind"`
	AuthorBotID *string                   `json:"author_bot_id,omitempty"`
	Body        string                    `json:"body"`
	Attachments []string                  `json:"attachments"`
	CreatedAt   string                    `json:"created_at"`
}

// WorkItemLinkView represents a single work_item_links entry.
type WorkItemLinkView struct {
	ID          string           `json:"id"`
	ItemID      string           `json:"item_id"`
	LinkKind    WorkItemLinkKind `json:"link_kind"`
	TargetRef   string           `json:"target_ref"`
	InboxItemID *string          `json:"inbox_item_id,omitempty"`
	Label       string           `json:"label"`
	CreatedAt   string           `json:"created_at"`
}

// WorkItemDependencyView represents a single directed dependency edge.
type WorkItemDependencyView struct {
	ItemID          string `json:"item_id"`
	DependsOnItemID string `json:"depends_on_item_id"`
	CreatedAt       string `json:"created_at"`
}

// WorkItemDetailView extends WorkItemView with children, dependencies, and links.
type WorkItemDetailView struct {
	WorkItemView
	Children     []WorkItemView           `json:"children"`
	Dependencies []WorkItemDependencyView `json:"dependencies"`
	Links        []WorkItemLinkView       `json:"links"`
}

// WorkItemListResponse holds a keyset-paginated slice of WorkItemView items.
type WorkItemListResponse struct {
	Items      []WorkItemView `json:"items"`
	NextCursor *string        `json:"next_cursor,omitempty"`
	HasMore    bool           `json:"has_more"`
}

// WorkItemCommentListResponse holds a keyset-paginated slice of comments.
type WorkItemCommentListResponse struct {
	Items      []WorkItemCommentView `json:"items"`
	NextCursor *string               `json:"next_cursor,omitempty"`
	HasMore    bool                  `json:"has_more"`
}

// CreateWorkItemInput captures parameters for creating a work item.
type CreateWorkItemInput struct {
	OwnerBotID       string
	OriginBotID      *string
	ParentItemID     *string
	ProjectID        *string
	WorktreeID       *string
	SessionID        *string
	SwarmTaskID      *string
	Title            string
	Description      string
	DoneMeans        string
	Status           WorkItemStatus
	WaitingNote      *string
	Priority         WorkItemPriority
	DependsOnItemIDs []string
}

// UpdateWorkItemInput captures partial optimistic-locked work item updates.
type UpdateWorkItemInput struct {
	ExpectedRevision int64
	Title            *string
	Description      *string
	DoneMeans        *string
	Status           *WorkItemStatus
	SetWaitingNote   bool
	WaitingNote      *string
	Priority         *WorkItemPriority
	OwnerBotID       *string
	SetParentItemID  bool
	ParentItemID     *string
	SetProjectID     bool
	ProjectID        *string
	SetWorktreeID    bool
	WorktreeID       *string
	SetSessionID     bool
	SessionID        *string
	SetSwarmTaskID   bool
	SwarmTaskID      *string
	Force            bool
	ForceReason      *string
}

// ListWorkItemsOptions configures filtered, keyset-paginated work item queries.
type ListWorkItemsOptions struct {
	Status       *WorkItemStatus
	OwnerBotID   *string
	OriginBotID  *string
	ProjectID    *string
	ParentItemID *string
	RootOnly     bool
	Query        string
	Cursor       string
	Limit        int
}

// CreateWorkItemCommentInput captures parameters for appending a comment.
type CreateWorkItemCommentInput struct {
	AuthorKind  WorkItemCommentAuthorKind
	AuthorBotID *string
	Body        string
	Attachments []string
}

// CreateWorkItemLinkInput captures parameters for binding a resource link.
type CreateWorkItemLinkInput struct {
	LinkKind    WorkItemLinkKind
	TargetRef   string
	InboxItemID *string
	Label       string
}

// AskNeedsYouInput atomically transitions a work item to "needs_you", creates
// a linked "choice" approval card with selectable options, and optionally
// appends a context comment.
type AskNeedsYouInput struct {
	ExpectedRevision int64
	Question         string
	Options          []ChoiceOption
	MultiSelect      bool
	AllowNote        *bool
	CommentBody      string
	AuthorBotID      *string
}

// AskNeedsYouResult returns the updated work item, created choice inbox card,
// and bound work_item_link.
type AskNeedsYouResult struct {
	Item      WorkItemView     `json:"item"`
	InboxItem InboxItemView    `json:"inbox_item"`
	Link      WorkItemLinkView `json:"link"`
}
