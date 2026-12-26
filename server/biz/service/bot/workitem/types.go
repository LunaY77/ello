package workitem

import (
	"context"

	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
)

// CommentWakeRequest carries the target session and formatted prompt payload
// dispatched after a human user posts a comment on a work item.
type CommentWakeRequest struct {
	SessionID   string
	InputID     string
	Text        string
	SourceKind  string
	TriggerKind string
}

// CommentWakeResult carries the session timeline node and run identifiers
// produced when CommentWakePort wakes a Bot session (immediately started or
// live-steered). Queued wakes leave NodeID nil until RunScheduler persists the
// turn node and triggers AttachCommentSourceFromWake asynchronously.
type CommentWakeResult struct {
	SessionID   string
	NodeID      *string
	RunID       *string
	QueueItemID *string
}

// CommentWakePort submits a wake-up turn into a Bot's session scheduler when
// a user comments on a work item. Implementations must never roll back the
// already-committed comment if scheduling fails.
type CommentWakePort interface {
	WakeSession(ctx context.Context, req CommentWakeRequest) (CommentWakeResult, error)
}

// SourceView points a work item or timeline comment back to the originating
// session timeline node so clients can jump directly to the source conversation.
type SourceView struct {
	SessionID string  `json:"session_id"`
	NodeID    string  `json:"node_id"`
	Seq       int64   `json:"seq"`
	RunID     *string `json:"run_id,omitempty"`
	Reachable bool    `json:"reachable"`
}

// WorkItem pagination safety limits.
const (
	DefaultItemsPageLimit = 50
	MaxItemsPageLimit     = 200
)

// Status represents a work_items lifecycle state.
type Status string

// Canonical work item statuses enforced by ck_work_items_status.
const (
	StatusPlanned    Status = "planned"
	StatusInProgress Status = "in_progress"
	StatusNeedsYou   Status = "needs_you"
	StatusWaiting    Status = "waiting"
	StatusDone       Status = "done"
	StatusCancelled  Status = "cancelled"
)

// Priority represents a work_items priority tier.
type Priority string

// Canonical work item priorities enforced by ck_work_items_priority.
const (
	PriorityP0 Priority = "p0"
	PriorityP1 Priority = "p1"
	PriorityP2 Priority = "p2"
	PriorityP3 Priority = "p3"
)

// CommentAuthorKind identifies who authored a work_item_comments row.
type CommentAuthorKind string

// Canonical work item comment author kinds.
const (
	CommentAuthorUser   CommentAuthorKind = "user"
	CommentAuthorBot    CommentAuthorKind = "bot"
	CommentAuthorSystem CommentAuthorKind = "system"
)

// CommentKind classifies a work_item_comments timeline entry.
type CommentKind string

// Canonical work item comment kinds enforced by ck_work_item_comments_kind.
const (
	CommentKindComment      CommentKind = "comment"
	CommentKindAsk          CommentKind = "ask"
	CommentKindAnswer       CommentKind = "answer"
	CommentKindStatusChange CommentKind = "status_change"
	CommentKindProgress     CommentKind = "progress"
)

// ProgressPayload carries structured checkpoint telemetry persisted on
// kind="progress" work item timeline comments.
type ProgressPayload struct {
	Percent *int   `json:"percent,omitempty"`
	Note    string `json:"note"`
}

// AskState represents the lifecycle state of a work item ask comment.
type AskState string

// Canonical ask lifecycle states stored in work_item_comments.ask_json.
const (
	AskStateOpen       AskState = "open"
	AskStateAnswered   AskState = "answered"
	AskStateSuperseded AskState = "superseded"
	AskStateVoided     AskState = "voided"
)

// AskOption describes one preset selectable option inside an AskPayload.
type AskOption struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Description *string `json:"description,omitempty"`
	Recommended bool    `json:"recommended"`
}

// AskPayload is the structured question payload persisted on kind="ask"
// comments and projected onto View.ActiveAsk while state == "open".
type AskPayload struct {
	CommentID   string      `json:"comment_id"`
	InboxItemID string      `json:"inbox_item_id"`
	Question    string      `json:"question"`
	Options     []AskOption `json:"options"`
	Recommended *string     `json:"recommended,omitempty"`
	State       AskState    `json:"state"`
	MultiSelect bool        `json:"multi_select"`
	CreatedAt   string      `json:"created_at"`
}

// AttachmentView describes a persisted work item attachment.
type AttachmentView struct {
	ItemID      string  `json:"item_id"`
	Filename    string  `json:"filename"`
	URI         string  `json:"uri"`
	ContentType string  `json:"content_type"`
	SizeBytes   int64   `json:"size_bytes"`
	DataBase64  *string `json:"data_base64,omitempty"`
}

// ArtifactSource constants identify whether a listed deliverable resides in
// items/<item_id>/artifacts/ or the compatibility attachments/<item_id>/ dir.
const (
	ArtifactSourceArtifacts   = "artifacts"
	ArtifactSourceAttachments = "attachments"
)

// ArtifactView describes a non-code deliverable registered or stored under
// ~/.ello/items/<item_id>/artifacts/ (or read from attachments/<item_id>/).
type ArtifactView struct {
	ItemID        string  `json:"item_id"`
	Path          string  `json:"path"`
	Filename      string  `json:"filename"`
	URI           string  `json:"uri"`
	ContentType   string  `json:"content_type"`
	SizeBytes     int64   `json:"size_bytes"`
	SHA256        string  `json:"sha256,omitempty"`
	Label         string  `json:"label,omitempty"`
	Kind          string  `json:"kind,omitempty"`
	ProducerBotID *string `json:"producer_bot_id,omitempty"`
	Source        string  `json:"source"`
	UpdatedAt     string  `json:"updated_at"`
}

// ArtifactListResponse lists shared deliverables for a work item.
type ArtifactListResponse struct {
	ItemID       string         `json:"item_id"`
	ArtifactsDir string         `json:"artifacts_dir,omitempty"`
	Artifacts    []ArtifactView `json:"artifacts"`
}

// RegisterArtifactInput registers an existing file under items/<id>/artifacts/
// or writes raw bytes atomically into that shared directory.
type RegisterArtifactInput struct {
	Path          string
	Filename      string
	ContentType   string
	Label         string
	Kind          string
	ProducerBotID *string
	Data          []byte
}

// LinkKind classifies a work_item_links target reference.
type LinkKind string

// ShareAccessLevel defines the explicit access granted via work_item_shares.
type ShareAccessLevel string

// Canonical work item share access levels enforced by ck_work_item_shares_access_level.
const (
	ShareAccessRead  ShareAccessLevel = "read"
	ShareAccessWrite ShareAccessLevel = "write"
)

// ShareView represents a persisted cross-Bot work item share grant.
type ShareView struct {
	ItemID         string           `json:"item_id"`
	BotID          string           `json:"bot_id"`
	BotName        string           `json:"bot_name"`
	AccessLevel    ShareAccessLevel `json:"access_level"`
	GrantedByBotID *string          `json:"granted_by_bot_id,omitempty"`
	CreatedAt      string           `json:"created_at"`
}

// Canonical work item link kinds enforced by ck_work_item_links_kind.
const (
	LinkKindSession       LinkKind = "session"
	LinkKindInboxItem     LinkKind = "inbox_item"
	LinkKindSwarmTask     LinkKind = "swarm_task"
	LinkKindSwarmDispatch LinkKind = "swarm_dispatch"
	LinkKindGitHubPR      LinkKind = "github_pr"
	LinkKindGitHubIssue   LinkKind = "github_issue"
	LinkKindBrowserTab    LinkKind = "browser_tab"
	LinkKindURL           LinkKind = "url"
)

var (
	validStatuses = map[Status]struct{}{
		StatusPlanned: {}, StatusInProgress: {},
		StatusNeedsYou: {}, StatusWaiting: {},
		StatusDone: {}, StatusCancelled: {},
	}
	validPriorities = map[Priority]struct{}{
		PriorityP0: {}, PriorityP1: {},
		PriorityP2: {}, PriorityP3: {},
	}
	validCommentAuthorKinds = map[CommentAuthorKind]struct{}{
		CommentAuthorUser: {}, CommentAuthorBot: {}, CommentAuthorSystem: {},
	}
	validLinkKinds = map[LinkKind]struct{}{
		LinkKindSession: {}, LinkKindInboxItem: {}, LinkKindSwarmTask: {},
		LinkKindSwarmDispatch: {}, LinkKindGitHubPR: {}, LinkKindGitHubIssue: {},
		LinkKindBrowserTab: {}, LinkKindURL: {},
	}
)

func isTerminalStatus(st Status) bool {
	return st == StatusDone || st == StatusCancelled
}

// InternalCallerScope carries the authenticated Run token scope for internal bridge calls.
type InternalCallerScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  *string
	WorktreeID *string
	SwarmID    *string
	DispatchID *string
}

// ProgressSummary aggregates direct child item counts by status.
type ProgressSummary struct {
	Total      int `json:"total"`
	Done       int `json:"done"`
	InProgress int `json:"in_progress"`
	NeedsYou   int `json:"needs_you"`
	Waiting    int `json:"waiting"`
	Cancelled  int `json:"cancelled"`
}

// View is the canonical read-only projection of a work_items record.
type View struct {
	ID                string          `json:"id"`
	ParentItemID      *string         `json:"parent_item_id,omitempty"`
	Depth             int64           `json:"depth"`
	OwnerBotID        string          `json:"owner_bot_id"`
	OwnerBotName      string          `json:"owner_bot_name"`
	OriginBotID       *string         `json:"origin_bot_id,omitempty"`
	OriginBotName     *string         `json:"origin_bot_name,omitempty"`
	ProjectID         *string         `json:"project_id,omitempty"`
	WorktreeID        *string         `json:"worktree_id,omitempty"`
	WorktreeBranch    *string         `json:"worktree_branch,omitempty"`
	SessionID         *string         `json:"session_id,omitempty"`
	SwarmTaskID       *string         `json:"swarm_task_id,omitempty"`
	Title             string          `json:"title"`
	Description       string          `json:"description"`
	DoneMeans         string          `json:"done_means"`
	Status            Status          `json:"status"`
	WaitingNote       *string         `json:"waiting_note,omitempty"`
	Priority          Priority        `json:"priority"`
	PendingInboxCount int             `json:"pending_inbox_count"`
	PendingInboxIDs   []string        `json:"pending_inbox_ids"`
	BlockedByItemIDs  []string        `json:"blocked_by_item_ids"`
	Progress          ProgressSummary `json:"progress"`
	Revision          int64           `json:"revision"`
	CreatedAt         string          `json:"created_at"`
	UpdatedAt         string          `json:"updated_at"`
	ClosedAt          *string         `json:"closed_at,omitempty"`
	ActiveAsk         *AskPayload     `json:"active_ask,omitempty"`
	Source            *SourceView     `json:"source,omitempty"`
	WaitingSince      *string         `json:"waiting_since,omitempty"`
}

// CommentView represents a single work_item_comments entry.
type CommentView struct {
	ID               string            `json:"id"`
	ItemID           string            `json:"item_id"`
	AuthorKind       CommentAuthorKind `json:"author_kind"`
	AuthorBotID      *string           `json:"author_bot_id,omitempty"`
	Kind             CommentKind       `json:"kind"`
	Body             string            `json:"body"`
	Attachments      []string          `json:"attachments"`
	Ask              *AskPayload       `json:"ask,omitempty"`
	Progress         *ProgressPayload  `json:"progress,omitempty"`
	ReplyToCommentID *string           `json:"reply_to_comment_id,omitempty"`
	ReplyToQuestion  *string           `json:"reply_to_question,omitempty"`
	CreatedAt        string            `json:"created_at"`
	Source           *SourceView       `json:"source,omitempty"`
}

// LinkView represents a single work_item_links entry.
type LinkView struct {
	ID          string   `json:"id"`
	ItemID      string   `json:"item_id"`
	LinkKind    LinkKind `json:"link_kind"`
	TargetRef   string   `json:"target_ref"`
	InboxItemID *string  `json:"inbox_item_id,omitempty"`
	Label       string   `json:"label"`
	CreatedAt   string   `json:"created_at"`
}

// DependencyView represents a single directed dependency edge together with
// peer work item title and status metadata (upstream dependency for
// dependencies; downstream blocked work item for dependents).
type DependencyView struct {
	ItemID          string  `json:"item_id"`
	DependsOnItemID string  `json:"depends_on_item_id"`
	CreatedAt       string  `json:"created_at"`
	Title           *string `json:"title,omitempty"`
	Status          *Status `json:"status,omitempty"`
}

// DetailView extends View with links, comments, shared artifacts, and optional
// collaboration scope reference. Children, Dependencies, and Dependents are
// retained as empty slices for flat work items.
type DetailView struct {
	View
	Children     []View           `json:"children"`
	Dependencies []DependencyView `json:"dependencies"`
	Dependents   []DependencyView `json:"dependents"`
	Links        []LinkView       `json:"links"`
	Comments     []CommentView    `json:"comments"`
	Artifacts    []ArtifactView   `json:"artifacts"`
	ArtifactsDir *string          `json:"artifacts_dir,omitempty"`
	SwarmID      *string          `json:"swarm_id,omitempty"`
}

// ListResponse holds a keyset-paginated slice of View items.
type ListResponse struct {
	Items      []View  `json:"items"`
	NextCursor *string `json:"next_cursor,omitempty"`
	HasMore    bool    `json:"has_more"`
}

// CommentListResponse holds a keyset-paginated slice of comments.
type CommentListResponse struct {
	Items      []CommentView `json:"items"`
	NextCursor *string       `json:"next_cursor,omitempty"`
	HasMore    bool          `json:"has_more"`
}

// CreateInput captures parameters for creating a work item.
type CreateInput struct {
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
	Status           Status
	WaitingNote      *string
	Priority         Priority
	DependsOnItemIDs []string
}

// UpdateInput captures partial optimistic-locked work item updates.
// When AutoRevision is true (internal bridge calls omitting expected_revision),
// the service reads the latest revision and atomically retries CAS conflicts.
type UpdateInput struct {
	ExpectedRevision int64
	AutoRevision     bool
	Title            *string
	Description      *string
	DoneMeans        *string
	Status           *Status
	SetWaitingNote   bool
	WaitingNote      *string
	Priority         *Priority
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
	CancelReason     *string
	AllowReopen      bool
	Waiters          *inbox.AskWaiterRegistry
}

// ListOptions configures filtered, keyset-paginated work item queries.
type ListOptions struct {
	Status       *Status
	OwnerBotID   *string
	OriginBotID  *string
	ProjectID    *string
	ParentItemID *string
	SessionID    *string
	RootOnly     bool
	Query        string
	Cursor       string
	Limit        int
}

// CreateCommentInput captures parameters for appending a comment, structured
// progress checkpoint, or answering an ask.
type CreateCommentInput struct {
	AuthorKind       CommentAuthorKind
	AuthorBotID      *string
	Kind             CommentKind
	Body             string
	Attachments      []string
	Progress         *ProgressPayload
	ReplyToAskID     *string
	SelectedOptionID *string
	Plain            bool
	DecidedVia       string
	Waiters          *inbox.AskWaiterRegistry
}

// AskOnWorkItemInput configures a unified internal Needs you ask operation
// (either attaching to an existing scoped work item or auto-creating one).
type AskOnWorkItemInput struct {
	PreInboxItemID string
	ItemID         *string
	Question       string
	Note           *string
	Options        []AskOption
	Recommended    *string
	MultiSelect    bool
}

// AskOnWorkItemResult summarizes the persisted work item, ask comment, and choice inbox card.
type AskOnWorkItemResult struct {
	Item      View           `json:"item"`
	Comment   CommentView    `json:"comment"`
	InboxItem inbox.ItemView `json:"inbox_item"`
	Link      LinkView       `json:"link"`
}

// CancelAskResult confirms cancellation of a pending choice Inbox ask card.
type CancelAskResult struct {
	InboxItemID string  `json:"inbox_item_id"`
	State       string  `json:"state"`
	WorkItemID  *string `json:"work_item_id,omitempty"`
	Reason      *string `json:"reason,omitempty"`
	ResolvedAt  *string `json:"resolved_at,omitempty"`
}

// CreateLinkInput captures parameters for binding a resource link.
type CreateLinkInput struct {
	LinkKind    LinkKind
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
	Options          []inbox.ChoiceOption
	MultiSelect      bool
	AllowNote        *bool
	CommentBody      string
	AuthorBotID      *string
}

// AskNeedsYouResult returns the updated work item, created choice inbox card,
// and bound work_item_link.
type AskNeedsYouResult struct {
	Item      View           `json:"item"`
	InboxItem inbox.ItemView `json:"inbox_item"`
	Link      LinkView       `json:"link"`
}

type workItemPatch struct {
	Status     string `json:"status"`
	Title      string `json:"title"`
	OwnerBotID string `json:"owner_bot_id,omitempty"`
}

type workItemNeedsYouPatch struct {
	Status      Status `json:"status"`
	InboxItemID string `json:"inbox_item_id"`
}

type workItemTouchedPatch struct {
	UpdatedAt string `json:"updated_at"`
}
