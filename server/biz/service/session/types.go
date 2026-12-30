// Package session implements the unified Ello Session control-plane facade:
// session CRUD, DAG records, message compilation, fork/branch/rewind/handover/
// side-chat flows, inline bot offers, and Usage FinOps aggregation.
//
// Core subsystems live in dedicated sub-packages:
//   - session/sse: multiplexed per-session SSE bus with 512-frame replay and 15s pings
//   - session/journal: JSONL v4 + SQLite session_nodes coordinator and handoff compiler
//   - session/scheduler: serial per-session run execution, concurrency gate, queue/steer, recovery
//   - session/visuals: os.Root-confined visual HTML and local image reader
package session

import (
	"context"
	"encoding/json"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

// Kind identifies the lifecycle category of a session row.
type Kind string

// Canonical Kind values enforced by ck_sessions_kind.
const (
	KindHome       Kind = "home"
	KindProject    Kind = "project"
	KindBtw        Kind = "btw"
	KindDelegation Kind = "delegation"
	KindAutomation Kind = "automation"
)

// ForkMode selects how a session fork is created.
type ForkMode string

// Supported session fork modes.
const (
	ForkModeBtw        ForkMode = "btw"
	ForkModeHandoff    ForkMode = "handoff"
	ForkModeBranch     ForkMode = "branch"
	ForkModeStandalone ForkMode = "standalone"
	ForkModeEditFork   ForkMode = "edit_fork"
)

// HandoverHarnessPolicy controls how handover handles harness differences.
type HandoverHarnessPolicy string

// Supported handover harness policies.
const (
	HandoverKeepCurrent      HandoverHarnessPolicy = "keep_current"
	HandoverSwitchOnNextTurn HandoverHarnessPolicy = "switch_on_next_turn"
	HandoverForkNewSession   HandoverHarnessPolicy = "fork_new_session"
)

// RecordBranchMode selects active-branch or full-history record listing.
type RecordBranchMode string

// Supported record branch listing modes.
const (
	RecordBranchActive RecordBranchMode = "active"
	RecordBranchAll    RecordBranchMode = "all"
)

// BotOfferStatus represents the persisted resolution state of an inline bot offer.
type BotOfferStatus string

// Supported inline bot offer states.
const (
	BotOfferPending    BotOfferStatus = "pending"
	BotOfferCreated    BotOfferStatus = "created"
	BotOfferAccepted   BotOfferStatus = "accepted"
	BotOfferApproved   BotOfferStatus = "approved"
	BotOfferRejected   BotOfferStatus = "rejected"
	BotOfferCancelled  BotOfferStatus = "cancelled"
	BotOfferDismissed  BotOfferStatus = "dismissed"
	BotOfferExpired    BotOfferStatus = "expired"
	BotOfferSuperseded BotOfferStatus = "superseded"
)

// UsageWindow identifies the aggregation lookback window for GET /v1/usage.
type UsageWindow string

// Supported GET /v1/usage windows.
const (
	UsageWindow24h UsageWindow = "24h"
	UsageWindow7d  UsageWindow = "7d"
	UsageWindow30d UsageWindow = "30d"
	UsageWindow90d UsageWindow = "90d"
)

// Canonical system.notice codes for inline bot creation offers.
const (
	BotCreateOfferCode         = "bot.create_offer"
	BotCreateOfferResolvedCode = "bot.create_offer.resolved"
)

// ActiveRunSummary summarizes a session's currently active run.
type ActiveRunSummary struct {
	ID              string              `json:"id"`
	Status          scheduler.RunStatus `json:"status"`
	StartedAt       *string             `json:"started_at"`
	CurrentActivity *string             `json:"current_activity,omitempty"`
}

// ActiveRewindSummary describes the latest un-restored rewind checkpoint on a session.
type ActiveRewindSummary struct {
	RewindID       string `json:"rewind_id"`
	DiscardedCount int64  `json:"discarded_count"`
	CreatedAt      string `json:"created_at"`
}

// DelegationStatus classifies a delegated child session or Swarm task into the
// canonical 4-state LiveDelegation summary lifecycle.
type DelegationStatus string

// Canonical DelegationStatus values aligned with SessionDelegationView.status.
const (
	DelegationStatusNeedsYou  DelegationStatus = "needs_you"
	DelegationStatusRunning   DelegationStatus = "running"
	DelegationStatusFailed    DelegationStatus = "failed"
	DelegationStatusCompleted DelegationStatus = "completed"
)

// DelegationPendingDecision describes the active pending choice or approval
// card blocking a delegated worker session for inline resolution.
type DelegationPendingDecision struct {
	InboxItemID string   `json:"inbox_item_id"`
	AskID       string   `json:"ask_id"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	ArgsHash    *string  `json:"args_hash,omitempty"`
	Revision    int64    `json:"revision"`
}

// DelegationItem is one deduplicated child delegation session or Swarm task
// entry returned by GET /v1/sessions/:sid/delegations.
type DelegationItem struct {
	ID                    string                     `json:"id"`
	SessionID             string                     `json:"session_id"`
	TaskID                *string                    `json:"task_id,omitempty"`
	BotID                 string                     `json:"bot_id"`
	BotName               string                     `json:"bot_name"`
	BotAvatarRef          *string                    `json:"bot_avatar_ref,omitempty"`
	OriginBotName         *string                    `json:"origin_bot_name,omitempty"`
	Title                 string                     `json:"title"`
	Status                DelegationStatus           `json:"status"`
	CurrentActivity       *string                    `json:"current_activity,omitempty"`
	StartedAt             string                     `json:"started_at"`
	ElapsedSeconds        int64                      `json:"elapsed_seconds"`
	Branch                *string                    `json:"branch,omitempty"`
	SubWorkerCount        int32                      `json:"sub_worker_count"`
	Brief                 *string                    `json:"brief,omitempty"`
	PendingDecision       *DelegationPendingDecision `json:"pending_decision,omitempty"`
	PendingChildAsksCount int32                      `json:"pending_child_asks_count"`
}

// DelegationsResponse is returned by GET /v1/sessions/:sid/delegations.
type DelegationsResponse struct {
	Items []DelegationItem `json:"items"`
}

// SideChatSummary summarizes a btw side-chat attached to a main session.
type SideChatSummary struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	ForkedAtNodeID *string `json:"forked_at_node_id"`
	ForkAnchorSeq  *int64  `json:"fork_anchor_seq,omitempty"`
	OriginSnippet  *string `json:"origin_snippet,omitempty"`
	UpdatedAt      string  `json:"updated_at"`
	Status         string  `json:"status"`
	HasActiveRun   bool    `json:"has_active_run"`
}

// Overrides captures explicit per-session overrides (nil inherits bot default).
type Overrides struct {
	Model          *string `json:"model"`
	Effort         *string `json:"effort"`
	Fast           *bool   `json:"fast"`
	PermissionMode *string `json:"permission_mode"`
}

// NormalizedModelSelection holds the normalized model identifier and effective
// effort level returned by a control-plane ModelNormalizer.
type NormalizedModelSelection struct {
	Model  string
	Effort string
	Folded bool
}

// ModelNormalizer normalizes and validates a model identifier for harnessID at
// session or bot-offer write time before committing to SQLite.
type ModelNormalizer func(
	ctx context.Context,
	harnessID, model, effort string,
	effortExplicit bool,
) (NormalizedModelSelection, error)

// ContextStats holds real-time context window usage stats for a session.
type ContextStats struct {
	Tokens     int64                 `json:"tokens"`
	PrevTokens int64                 `json:"prev_tokens"`
	Window     int64                 `json:"window"`
	Breakdown  *sse.ContextBreakdown `json:"breakdown"`
}

// Response is the hydrated control-plane view of a session.
type Response struct {
	ID                   string                    `json:"id"`
	SessionKind          Kind                      `json:"session_kind"`
	BotID                string                    `json:"bot_id"`
	BotName              string                    `json:"bot_name"`
	ProjectID            *string                   `json:"project_id"`
	WorktreeID           *string                   `json:"worktree_id"`
	Branch               *string                   `json:"branch"`
	HarnessID            string                    `json:"harness_id"`
	HarnessRefValid      bool                      `json:"harness_ref_valid"`
	CLIResumeCommand     *string                   `json:"cli_resume_command"`
	ParentSessionID      *string                   `json:"parent_session_id"`
	ParentCallID         *string                   `json:"parent_call_id"`
	ForkedFromSessionID  *string                   `json:"forked_from_session_id"`
	ForkedAtNodeID       *string                   `json:"forked_at_node_id"`
	Ephemeral            bool                      `json:"ephemeral"`
	Title                string                    `json:"title"`
	Pinned               bool                      `json:"pinned"`
	Muted                bool                      `json:"muted"`
	ArchivedAt           *string                   `json:"archived_at"`
	LatestSeq            int64                     `json:"latest_seq"`
	LastReadSeq          int64                     `json:"last_read_seq"`
	UnreadCount          int64                     `json:"unread_count"`
	MailUnreadCount      int64                     `json:"mail_unread_count"`
	ActiveRun            *ActiveRunSummary         `json:"active_run"`
	QueuedCount          int64                     `json:"queued_count"`
	SideChats            []SideChatSummary         `json:"side_chats"`
	EffectiveConfig      scheduler.EffectiveConfig `json:"effective_config"`
	Overrides            Overrides                 `json:"overrides"`
	Context              ContextStats              `json:"context"`
	LastSuggestion       *string                   `json:"last_suggestion"`
	Revision             int64                     `json:"revision"`
	CreatedAt            string                    `json:"created_at"`
	UpdatedAt            string                    `json:"updated_at"`
	LastMessagePreview   string                    `json:"last_message_preview"`
	OriginBotID          *string                   `json:"origin_bot_id"`
	OriginBotName        *string                   `json:"origin_bot_name"`
	OriginAutomationID   *string                   `json:"origin_automation_id"`
	OriginAutomationName *string                   `json:"origin_automation_name"`
	WorktreePath         *string                   `json:"worktree_path,omitempty"`
	PendingInboxCount    int32                     `json:"pending_inbox_count"`
	PendingAskCount      int32                     `json:"pending_ask_count"`
	WorkItemCount        int32                     `json:"work_item_count"`
	ActiveRewind         *ActiveRewindSummary      `json:"active_rewind,omitempty"`
}

// ListRequest defines filter and pagination parameters for GET /v1/sessions.
type ListRequest struct {
	BotID              string
	OriginBotID        string
	ParentSessionID    string
	OriginAutomationID string
	ProjectID          string
	WorktreeID         string
	SessionKind        Kind
	IncludeEphemeral   bool
	IncludeArchived    bool
	IncludeHome        *bool
	UnreadOnly         bool
	Live               *bool
	Query              string
	Cursor             string
	Limit              int
}

// ListResponse is the keyset-paginated session list payload.
type ListResponse struct {
	Items      []Response `json:"items"`
	NextCursor *string    `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
	Total      int32      `json:"total"`
}

// ConnectorRouteBinding binds a newly created session atomically to a
// persistent (connector_id, peer_id, bot_id) row in connector_routes.
type ConnectorRouteBinding struct {
	ConnectorID string
	PeerID      string
}

// CreateRequest defines parameters for POST /v1/sessions.
type CreateRequest struct {
	BotID                  string                 `json:"bot_id"`
	SessionKind            Kind                   `json:"session_kind,omitempty"`
	ProjectID              *string                `json:"project_id,omitempty"`
	WorktreeID             *string                `json:"worktree_id,omitempty"`
	OriginBotID            *string                `json:"origin_bot_id,omitempty"`
	OriginAutomationID     *string                `json:"origin_automation_id,omitempty"`
	HarnessID              *sse.HarnessID         `json:"harness_id,omitempty"`
	Title                  string                 `json:"title,omitempty"`
	Ephemeral              *bool                  `json:"ephemeral,omitempty"`
	ModelOverride          *string                `json:"model_override,omitempty"`
	EffortOverride         *string                `json:"effort_override,omitempty"`
	FastOverride           *bool                  `json:"fast_override,omitempty"`
	PermissionModeOverride *string                `json:"permission_mode_override,omitempty"`
	ConnectorRoute         *ConnectorRouteBinding `json:"-"`
}

// OptionalField tracks explicit field presence (including explicit null) in PATCH requests.
type OptionalField[T any] struct {
	Set   bool
	Value *T
}

// PatchRequest defines parameters for optimistic-locked PATCH /v1/sessions/{sid}.
type PatchRequest struct {
	ExpectedRevision       int64
	Title                  OptionalField[string]
	ProjectID              OptionalField[string]
	WorktreeID             OptionalField[string]
	Pinned                 OptionalField[bool]
	Muted                  OptionalField[bool]
	Archived               OptionalField[bool]
	MarkReadSeq            OptionalField[int64]
	ModelOverride          OptionalField[string]
	EffortOverride         OptionalField[string]
	FastOverride           OptionalField[bool]
	PermissionModeOverride OptionalField[string]
}

// RecordItemResponse represents one DAG JSONL v4 record projected via O(k) ReadAt.
type RecordItemResponse struct {
	NodeID              string          `json:"node_id"`
	ParentNodeID        *string         `json:"parent_node_id"`
	Seq                 int64           `json:"seq"`
	Kind                string          `json:"kind"`
	Role                *string         `json:"role"`
	URI                 string          `json:"uri"`
	ReplyToNodeID       *string         `json:"reply_to_node_id"`
	RunID               *string         `json:"run_id"`
	InputID             *string         `json:"input_id"`
	SourceKind          *string         `json:"source_kind"`
	SourceConnectorID   *string         `json:"source_connector_id"`
	GitCheckpointRef    *string         `json:"git_checkpoint_ref"`
	HasFileChanges      bool            `json:"has_file_changes"`
	HasFileChangesAfter bool            `json:"has_file_changes_after"`
	HasImages           bool            `json:"has_images"`
	TokenEstimate       int64           `json:"token_estimate"`
	IsOnActiveBranch    bool            `json:"is_on_active_branch"`
	CreatedAt           string          `json:"created_at"`
	Data                json.RawMessage `json:"data"`
}

// RecordsRequest defines pagination parameters for GET /v1/sessions/{sid}/records.
type RecordsRequest struct {
	AfterSeq    *int64
	BeforeSeq   *int64
	AroundSeq   *int64
	BeforeLimit *int
	AfterLimit  *int
	Cursor      string
	Limit       int
	Branch      RecordBranchMode
}

// RecordsResponse is the paginated record list returned by ListRecords.
type RecordsResponse struct {
	Items         []RecordItemResponse `json:"items"`
	NextCursor    *string              `json:"next_cursor"`
	HasMore       bool                 `json:"has_more"`
	HasMoreBefore bool                 `json:"has_more_before"`
	HasMoreAfter  bool                 `json:"has_more_after"`
}

// MessageSegment represents one order-preserving rich Composer segment.
type MessageSegment struct {
	Type         string  `json:"type"`
	Text         string  `json:"text,omitempty"`
	BotID        *string `json:"bot_id,omitempty"`
	Name         *string `json:"name,omitempty"`
	Path         string  `json:"path,omitempty"`
	ProjectID    *string `json:"project_id,omitempty"`
	StartLine    *int    `json:"start_line,omitempty"`
	EndLine      *int    `json:"end_line,omitempty"`
	SessionID    string  `json:"session_id,omitempty"`
	NodeID       *string `json:"node_id,omitempty"`
	Title        *string `json:"title,omitempty"`
	Args         string  `json:"args,omitempty"`
	Source       *string `json:"source,omitempty"`
	Index        int     `json:"index,omitempty"`
	AttachmentID string  `json:"attachment_id,omitempty"`
}

// ResolvedBotMention records a resolved @bot mention in appearance order.
type ResolvedBotMention struct {
	Position int    `json:"position"`
	BotID    string `json:"bot_id"`
	Name     string `json:"name"`
}

// ResolvedFileMention records a resolved @file mention with canonical ello:// URI.
type ResolvedFileMention struct {
	Position  int     `json:"position"`
	Path      string  `json:"path"`
	URI       *string `json:"uri"`
	StartLine *int    `json:"start_line,omitempty"`
	EndLine   *int    `json:"end_line,omitempty"`
}

// ResolvedChatMention records a resolved @chat mention with canonical ello:// URI.
type ResolvedChatMention struct {
	Position  int     `json:"position"`
	SessionID string  `json:"session_id"`
	NodeID    *string `json:"node_id,omitempty"`
	URI       string  `json:"uri"`
	Title     *string `json:"title,omitempty"`
}

// MessageIngressRequest is the payload for POST /v1/sessions/{sid}/messages.
type MessageIngressRequest struct {
	Segments      []MessageSegment       `json:"segments,omitempty"`
	Parts         []json.RawMessage      `json:"parts,omitempty"`
	DeliveryMode  scheduler.DeliveryMode `json:"delivery_mode,omitempty"`
	ReplyToNodeID *string                `json:"reply_to_node_id,omitempty"`
}

// MessageIngressResponse is the response for POST /v1/sessions/{sid}/messages.
type MessageIngressResponse struct {
	SessionID     string                          `json:"session_id"`
	Disposition   scheduler.SubmissionDisposition `json:"disposition"`
	DeliveryMode  scheduler.DeliveryMode          `json:"delivery_mode"`
	InputID       string                          `json:"input_id"`
	RunID         *string                         `json:"run_id"`
	NodeID        *string                         `json:"node_id"`
	QueueItemID   *string                         `json:"queue_item_id"`
	RenderedText  string                          `json:"rendered_text"`
	MentionedBots []ResolvedBotMention            `json:"mentioned_bots"`
	FileMentions  []ResolvedFileMention           `json:"file_mentions"`
	ChatMentions  []ResolvedChatMention           `json:"chat_mentions"`
	Commands      []string                        `json:"commands"`
	Skills        []string                        `json:"skills"`
	Replayed      bool                            `json:"replayed"`
}

// QueueListResponse wraps pending queue items for GET /v1/sessions/{sid}/queue.
type QueueListResponse struct {
	Items []scheduler.QueueItemResponse `json:"items"`
}

// QueueItemPatchRequest defines fields editable on a queued item.
type QueueItemPatchRequest struct {
	Segments     []MessageSegment        `json:"segments,omitempty"`
	Parts        []json.RawMessage       `json:"parts,omitempty"`
	DeliveryMode *scheduler.DeliveryMode `json:"delivery_mode,omitempty"`
}

// StopSessionResponse is returned by POST /v1/sessions/{sid}/stop and /cancel.
type StopSessionResponse struct {
	SessionID string               `json:"session_id"`
	RunID     *string              `json:"run_id"`
	Status    *scheduler.RunStatus `json:"status"`
	Stopped   bool                 `json:"stopped"`
}

// ResumeSessionResponse is returned by POST /v1/sessions/{sid}/resume.
type ResumeSessionResponse struct {
	SessionID     string              `json:"session_id"`
	RunID         string              `json:"run_id"`
	Status        scheduler.RunStatus `json:"status"`
	ModelOverride *string             `json:"model_override"`
}

// CompactSessionRequest defines parameters for POST /v1/sessions/{sid}/compact.
type CompactSessionRequest struct {
	Instructions *string `json:"instructions,omitempty"`
}

// CompactSessionResponse is returned by POST /v1/sessions/{sid}/compact.
type CompactSessionResponse struct {
	SessionID        string        `json:"session_id"`
	HarnessID        sse.HarnessID `json:"harness_id"`
	Compacted        bool          `json:"compacted"`
	TokensBefore     int64         `json:"tokens_before"`
	TokensAfter      int64         `json:"tokens_after"`
	SavedTokens      int64         `json:"saved_tokens"`
	CheckpointNodeID *string       `json:"checkpoint_node_id"`
	SummaryPreview   string        `json:"summary_preview"`
	Revision         int64         `json:"revision"`
}

// RewindRequest defines parameters for POST /v1/sessions/{sid}/rewind.
type RewindRequest struct {
	BeforeNodeID string `json:"before_node_id"`
	RevertFiles  bool   `json:"revert_files"`
}

// RewindResponse summarizes a non-destructive DAG rewind.
type RewindResponse struct {
	RewindID                    string            `json:"rewind_id"`
	NewHeadNodeID               *string           `json:"new_head_node_id"`
	DiscardedCount              int64             `json:"discarded_count"`
	PrefillText                 string            `json:"prefill_text"`
	PrefillAttachments          []json.RawMessage `json:"prefill_attachments"`
	PrefillSegments             []json.RawMessage `json:"prefill_segments"`
	DiskChangesKept             bool              `json:"disk_changes_kept"`
	HarnessContextResetRequired bool              `json:"harness_context_reset_required"`
}

// RestoreRequest defines parameters for POST /v1/sessions/{sid}/restore (rewind_id only).
type RestoreRequest struct {
	RewindID string `json:"rewind_id"`
}

// RestoreResponse summarizes a server-side atomic restore.
type RestoreResponse struct {
	RewindID           string `json:"rewind_id"`
	RestoredHeadNodeID string `json:"restored_head_node_id"`
	HarnessRefRestored bool   `json:"harness_ref_restored"`
	FilesRestored      bool   `json:"files_restored"`
	Revision           int64  `json:"revision"`
}

// ForkRequest defines parameters for POST /v1/sessions/{sid}/fork.
type ForkRequest struct {
	Mode            ForkMode                `json:"mode,omitempty"`
	UpToNodeID      *string                 `json:"up_to_node_id,omitempty"`
	TargetBotID     *string                 `json:"target_bot_id,omitempty"`
	TargetHarness   *sse.HarnessID          `json:"target_harness,omitempty"`
	HandoffStrategy journal.HandoffStrategy `json:"handoff_strategy,omitempty"`
	Title           *string                 `json:"title,omitempty"`
	ModelOverride   *string                 `json:"model_override,omitempty"`
	EffortOverride  *string                 `json:"effort_override,omitempty"`
	FastOverride    *bool                   `json:"fast_override,omitempty"`
}

// ForkResponse returns the newly forked session and lineage metadata.
type ForkResponse struct {
	Session             Response                 `json:"session"`
	ForkedFromSessionID string                   `json:"forked_from_session_id"`
	ForkedAtNodeID      *string                  `json:"forked_at_node_id"`
	CopiedNodes         int                      `json:"copied_nodes"`
	HandoffStrategy     *journal.HandoffStrategy `json:"handoff_strategy"`
	HandoffSummary      *string                  `json:"handoff_summary"`
}

// BranchSummary describes one sibling branch at a fork anchor.
type BranchSummary struct {
	SessionID           string  `json:"session_id"`
	Title               string  `json:"title"`
	ForkedFromSessionID *string `json:"forked_from_session_id"`
	ForkedAtNodeID      *string `json:"forked_at_node_id"`
	IsCurrent           bool    `json:"is_current"`
	LatestSeq           int64   `json:"latest_seq"`
	CreatedAt           string  `json:"created_at"`
	UpdatedAt           string  `json:"updated_at"`
}

// BranchGroup aggregates sibling branches sharing one forked_at_node_id.
type BranchGroup struct {
	ForkedAtNodeID string          `json:"forked_at_node_id"`
	Branches       []BranchSummary `json:"branches"`
	Total          int             `json:"total"`
	CurrentIndex   int             `json:"current_index"`
}

// BranchesResponse is returned by GET /v1/sessions/{sid}/branches.
type BranchesResponse struct {
	SessionID     string        `json:"session_id"`
	RootSessionID string        `json:"root_session_id"`
	Groups        []BranchGroup `json:"groups"`
}

// PromoteSessionRequest defines parameters for POST /v1/sessions/{sid}/promote.
type PromoteSessionRequest struct {
	Title            *string `json:"title,omitempty"`
	ExpectedRevision *int64  `json:"expected_revision,omitempty"`
}

// PreviewSideChatMergeRequest defines parameters for POST /v1/sessions/{sid}/side-chats/{side_id}/merge-preview.
type PreviewSideChatMergeRequest struct {
	Mode journal.SideChatMergeMode `json:"mode,omitempty"`
}

// PreviewSideChatMergeResponse returns a side-effect-free distilled conclusion
// draft and metadata for user review before committing a side-chat merge.
type PreviewSideChatMergeResponse struct {
	MainSessionID   string  `json:"main_session_id"`
	SideChatID      string  `json:"side_chat_id"`
	DraftConclusion string  `json:"draft_conclusion"`
	TurnsAnalyzed   int     `json:"turns_analyzed"`
	DistilledBy     string  `json:"distilled_by"`
	Model           *string `json:"model,omitempty"`
}

// MergeSideChatRequest defines parameters for POST /v1/sessions/{sid}/side-chats/{side_id}/merge.
type MergeSideChatRequest struct {
	Mode       journal.SideChatMergeMode `json:"mode,omitempty"`
	Conclusion *string                   `json:"conclusion,omitempty"`
}

// MergeSideChatResponse summarizes merging a btw side-chat back into its parent session.
type MergeSideChatResponse struct {
	MainSessionID    string `json:"main_session_id"`
	SideChatID       string `json:"side_chat_id"`
	MergedNodeID     string `json:"merged_node_id"`
	MergedSeq        int64  `json:"merged_seq"`
	Summary          string `json:"summary"`
	TurnsMerged      int    `json:"turns_merged"`
	KVCachePreserved bool   `json:"kv_cache_preserved"`
}

// HandoverRequest defines parameters for POST /v1/sessions/{sid}/handover.
type HandoverRequest struct {
	TargetBotID      string                  `json:"target_bot_id"`
	Instruction      *string                 `json:"instruction,omitempty"`
	HarnessPolicy    HandoverHarnessPolicy   `json:"harness_policy,omitempty"`
	HandoffStrategy  journal.HandoffStrategy `json:"handoff_strategy,omitempty"`
	TransferWorktree *bool                   `json:"transfer_worktree,omitempty"`
	AutoStartRun     *bool                   `json:"auto_start_run,omitempty"`
	ExpectedRevision *int64                  `json:"expected_revision,omitempty"`
}

// HandoverResponse summarizes session handover completion.
type HandoverResponse struct {
	Mode                   HandoverHarnessPolicy `json:"mode"`
	Session                Response              `json:"session"`
	SourceSessionID        string                `json:"source_session_id"`
	PreviousBotID          string                `json:"previous_bot_id"`
	TargetBotID            string                `json:"target_bot_id"`
	WorktreeOwnerUpdated   bool                  `json:"worktree_owner_updated"`
	PendingHarnessSwitch   *string               `json:"pending_harness_switch"`
	InstructionRunID       *string               `json:"instruction_run_id"`
	InstructionQueueItemID *string               `json:"instruction_queue_item_id"`
	HandoffSummary         *string               `json:"handoff_summary"`
	ActiveRunInterrupted   bool                  `json:"active_run_interrupted"`
}

// BotCreateOfferProposal represents the structured bot creation offer payload.
type BotCreateOfferProposal struct {
	Name                  string        `json:"name"`
	Role                  string        `json:"role"`
	AvatarRef             *string       `json:"avatar_ref"`
	InitialSoul           string        `json:"initial_soul"`
	DefaultHarnessID      sse.HarnessID `json:"default_harness_id"`
	DefaultModel          *string       `json:"default_model"`
	DefaultEffort         string        `json:"default_effort"`
	DefaultFast           bool          `json:"default_fast"`
	DefaultPermissionMode string        `json:"default_permission_mode"`
	ProjectIDs            []string      `json:"project_ids"`
	ConnectorIDs          []string      `json:"connector_ids"`
}

// BotCreateOfferRequest creates a pending inline bot creation proposal.
type BotCreateOfferRequest struct {
	Name                  string         `json:"name"`
	Role                  string         `json:"role,omitempty"`
	AvatarRef             *string        `json:"avatar_ref,omitempty"`
	InitialSoul           string         `json:"initial_soul,omitempty"`
	DefaultHarnessID      *sse.HarnessID `json:"default_harness_id,omitempty"`
	DefaultModel          *string        `json:"default_model,omitempty"`
	DefaultEffort         string         `json:"default_effort,omitempty"`
	DefaultFast           bool           `json:"default_fast,omitempty"`
	DefaultPermissionMode string         `json:"default_permission_mode,omitempty"`
	ProjectIDs            []string       `json:"project_ids,omitempty"`
	ConnectorIDs          []string       `json:"connector_ids,omitempty"`
}

// BotCreateOfferResponse is the receipt returned after persisting a pending
// kind="bot_offer" inbox_items row and appending the session reference notice.
type BotCreateOfferResponse struct {
	OfferID         string                 `json:"offer_id"`
	InboxItemID     string                 `json:"inbox_item_id,omitempty"`
	SessionID       string                 `json:"session_id"`
	NodeID          string                 `json:"node_id"`
	Seq             int64                  `json:"seq"`
	ProposerBotID   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Proposal        BotCreateOfferProposal `json:"proposal"`
	Status          BotOfferStatus         `json:"status"`
	CreatedBotID    *string                `json:"created_bot_id"`
	OfferedAt       string                 `json:"offered_at"`
}

// BotOfferStatusView is the authoritative SQLite projection of a bot_offer
// inbox_items record used by internal bridge introspection endpoints.
type BotOfferStatusView struct {
	OfferID         string                 `json:"offer_id"`
	InboxItemID     string                 `json:"inbox_item_id"`
	SessionID       string                 `json:"session_id"`
	ProposerBotID   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Status          string                 `json:"status"`
	RawStatus       *string                `json:"raw_status,omitempty"`
	Proposal        BotCreateOfferProposal `json:"proposal"`
	CreatedBotID    *string                `json:"created_bot_id,omitempty"`
	CreatedBotName  *string                `json:"created_bot_name,omitempty"`
	OfferedAt       string                 `json:"offered_at"`
	ResolvedAt      *string                `json:"resolved_at,omitempty"`
	Revision        int64                  `json:"revision"`
}

// BotOfferProposalOverride captures optional proposal fields overridden by the
// user when atomically approving an inline Bot creation offer.
type BotOfferProposalOverride struct {
	Name                  *string        `json:"name,omitempty"`
	Role                  *string        `json:"role,omitempty"`
	HasAvatarRef          bool           `json:"-"`
	AvatarRef             *string        `json:"avatar_ref,omitempty"`
	InitialSoul           *string        `json:"initial_soul,omitempty"`
	DefaultHarnessID      *sse.HarnessID `json:"default_harness_id,omitempty"`
	HasDefaultModel       bool           `json:"-"`
	DefaultModel          *string        `json:"default_model,omitempty"`
	DefaultEffort         *string        `json:"default_effort,omitempty"`
	DefaultFast           *bool          `json:"default_fast,omitempty"`
	DefaultPermissionMode *string        `json:"default_permission_mode,omitempty"`
	HasProjectIDs         bool           `json:"-"`
	ProjectIDs            []string       `json:"project_ids,omitempty"`
	HasConnectorIDs       bool           `json:"-"`
	ConnectorIDs          []string       `json:"connector_ids,omitempty"`
}

// AtomicBotOfferCreateInput is passed to BotOfferCreatorPort to atomically
// create a Bot and grant all requested connector ACLs when an offer is accepted.
type AtomicBotOfferCreateInput struct {
	Name                  string
	Role                  string
	AvatarRef             *string
	InitialSoul           string
	DefaultHarnessID      sse.HarnessID
	DefaultModel          *string
	DefaultEffort         string
	DefaultFast           bool
	DefaultPermissionMode string
	ProjectIDs            []string
	ConnectorIDs          []string
}

// AtomicBotOfferCreatedBot holds the persisted Bot identity returned after
// atomic server-side Bot offer approval.
type AtomicBotOfferCreatedBot struct {
	BotID     string
	BotName   string
	AvatarRef *string
}

// PreparedOfferBot holds validated Bot metadata and disk setup ready to execute
// inside the same SQLite WriteTx that claims the pending bot_offer inbox row.
// AfterCommit, when non-nil, runs best-effort post-commit filesystem setup
// (such as pre-creating the new Bot's Home session chat-scratch directory)
// strictly after the surrounding SQLite transaction commits.
type PreparedOfferBot struct {
	Bot         *AtomicBotOfferCreatedBot
	ApplyTx     func(ctx context.Context, tx *query.Query, now string) ([]dal.OutboxEvent, error)
	AfterCommit func(ctx context.Context)
	Cleanup     func()
}

// BotOfferCreatorPort abstracts single-transaction Bot creation and connector
// ACL granting for server-side Bot Offer approval without coupling session to
// bot or connector domain packages.
type BotOfferCreatorPort interface {
	PrepareBotForOffer(ctx context.Context, in AtomicBotOfferCreateInput) (*PreparedOfferBot, error)
}

// ResolveBotOfferRequest defines parameters for POST /v1/sessions/{sid}/bot-offers/{offer_id}.
type ResolveBotOfferRequest struct {
	Action              string                    `json:"action,omitempty"`
	Status              BotOfferStatus            `json:"status,omitempty"`
	CreatedBotID        *string                   `json:"created_bot_id,omitempty"`
	CreatedBotName      *string                   `json:"created_bot_name,omitempty"`
	CreatedBotAvatarRef *string                   `json:"created_bot_avatar_ref,omitempty"`
	Override            *BotOfferProposalOverride `json:"override_proposal,omitempty"`
	ExpectedRevision    *int64                    `json:"expected_revision,omitempty"`
	ExpectedArgsHash    *string                   `json:"expected_args_hash,omitempty"`
	DecidedVia          string                    `json:"decided_via,omitempty"`
	Note                *string                   `json:"note,omitempty"`
}

// ResolveBotOfferResponse is returned after persisting a bot offer resolution.
type ResolveBotOfferResponse struct {
	OfferID             string         `json:"offer_id"`
	InboxItemID         string         `json:"inbox_item_id,omitempty"`
	SessionID           string         `json:"session_id"`
	NodeID              string         `json:"node_id"`
	Seq                 int64          `json:"seq"`
	Status              BotOfferStatus `json:"status"`
	CreatedBotID        *string        `json:"created_bot_id"`
	CreatedBotName      *string        `json:"created_bot_name"`
	CreatedBotAvatarRef *string        `json:"created_bot_avatar_ref"`
	ResolvedAt          string         `json:"resolved_at"`
	Revision            int64          `json:"revision,omitempty"`
	SessionWoken        *bool          `json:"session_woken,omitempty"`
	WakeRunID           *string        `json:"wake_run_id,omitempty"`
}

// BotOfferResolvedEvent carries the resolved inline bot offer details passed
// to Options.OnBotOfferResolved for non-blocking proposer notification.
type BotOfferResolvedEvent struct {
	OfferID        string
	SessionID      string
	ProposerBotID  string
	Status         BotOfferStatus
	CreatedBotID   *string
	CreatedBotName *string
	ResolvedAt     string
}

// QuotaLimitBucket carries one external quota bucket for GET /v1/usage limits aggregation.
type QuotaLimitBucket struct {
	ID          string
	Group       string
	Label       string
	UsedPercent int
	ResetsAt    *string
}

// QuotaSnapshotForUsage supplies optional external quota buckets to UsageService.
type QuotaSnapshotForUsage struct {
	Buckets []QuotaLimitBucket
}

// UsageQuery defines filter parameters for GET /v1/usage.
type UsageQuery struct {
	Window  UsageWindow
	BotID   string
	Harness sse.HarnessID
}

// UsageByBotItem aggregates FinOps totals for a single bot.
type UsageByBotItem struct {
	BotID              string  `json:"bot_id"`
	BotName            string  `json:"bot_name"`
	RunCount           int64   `json:"run_count"`
	SessionCount       int64   `json:"session_count"`
	CostUSDEst         float64 `json:"cost_usd_est"`
	CacheSavingsUSDEst float64 `json:"cache_savings_usd_est"`
	InputTokens        int64   `json:"input_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	CacheReadTokens    int64   `json:"cache_read_tokens"`
	CacheWriteTokens   int64   `json:"cache_write_tokens"`
	TotalTokens        int64   `json:"total_tokens"`
}

// UsageByHarnessItem aggregates FinOps totals and shares for a single harness.
type UsageByHarnessItem struct {
	Harness            sse.HarnessID `json:"harness"`
	RunCount           int64         `json:"run_count"`
	SessionCount       int64         `json:"session_count"`
	CostUSDEst         float64       `json:"cost_usd_est"`
	CacheSavingsUSDEst float64       `json:"cache_savings_usd_est"`
	CostShare          float64       `json:"cost_share"`
	InputTokens        int64         `json:"input_tokens"`
	OutputTokens       int64         `json:"output_tokens"`
	CacheReadTokens    int64         `json:"cache_read_tokens"`
	CacheWriteTokens   int64         `json:"cache_write_tokens"`
	TotalTokens        int64         `json:"total_tokens"`
	TokenShare         float64       `json:"token_share"`
}

// UsageByModelItem aggregates FinOps totals for a single (model, harness) pair.
type UsageByModelItem struct {
	Model              string        `json:"model"`
	Harness            sse.HarnessID `json:"harness"`
	RunCount           int64         `json:"run_count"`
	SessionCount       int64         `json:"session_count"`
	InputTokens        int64         `json:"input_tokens"`
	OutputTokens       int64         `json:"output_tokens"`
	CachedTokens       int64         `json:"cached_tokens"`
	CacheReadTokens    int64         `json:"cache_read_tokens"`
	CacheWriteTokens   int64         `json:"cache_write_tokens"`
	TotalTokens        int64         `json:"total_tokens"`
	CostUSDEst         float64       `json:"cost_usd_est"`
	CacheSavingsUSDEst float64       `json:"cache_savings_usd_est"`
}

// UsageDailyPoint represents one UTC calendar day in GET /v1/usage daily_series.
type UsageDailyPoint struct {
	Date               string             `json:"date"`
	RunCount           int64              `json:"run_count"`
	SessionCount       int64              `json:"session_count"`
	CostUSDEst         float64            `json:"cost_usd_est"`
	CacheSavingsUSDEst float64            `json:"cache_savings_usd_est"`
	InputTokens        int64              `json:"input_tokens"`
	OutputTokens       int64              `json:"output_tokens"`
	CacheReadTokens    int64              `json:"cache_read_tokens"`
	CacheWriteTokens   int64              `json:"cache_write_tokens"`
	TotalTokens        int64              `json:"total_tokens"`
	CostByHarness      map[string]float64 `json:"cost_by_harness"`
	TokensByHarness    map[string]int64   `json:"tokens_by_harness"`
}

// UsageHeatmapDay represents one cell in the 44x7 (308-day) activity heatmap.
type UsageHeatmapDay struct {
	Date         string  `json:"date"`
	RunCount     int64   `json:"run_count"`
	SessionCount int64   `json:"session_count"`
	TotalTokens  int64   `json:"total_tokens"`
	CostUSDEst   float64 `json:"cost_usd_est"`
	Level        int     `json:"level"`
}

// UsageLimitItem reports one concurrency or external quota utilization bar.
type UsageLimitItem struct {
	ID          string         `json:"id"`
	Harness     *sse.HarnessID `json:"harness"`
	Label       string         `json:"label"`
	Used        int            `json:"used"`
	Limit       int            `json:"limit"`
	UsedPercent float64        `json:"used_percent"`
	Unit        string         `json:"unit"`
	ResetsAt    *string        `json:"resets_at"`
}

// UsageReportResponse is the complete GET /v1/usage FinOps aggregation payload.
type UsageReportResponse struct {
	Window             UsageWindow          `json:"window"`
	WindowStart        string               `json:"window_start"`
	WindowEnd          string               `json:"window_end"`
	BotID              *string              `json:"bot_id"`
	Harness            *sse.HarnessID       `json:"harness"`
	CostUSDEst         float64              `json:"cost_usd_est"`
	CacheSavingsUSDEst float64              `json:"cache_savings_usd_est"`
	InputTokens        int64                `json:"input_tokens"`
	OutputTokens       int64                `json:"output_tokens"`
	CacheReadTokens    int64                `json:"cache_read_tokens"`
	CacheWriteTokens   int64                `json:"cache_write_tokens"`
	TotalTokens        int64                `json:"total_tokens"`
	RunCount           int64                `json:"run_count"`
	SessionCount       int64                `json:"session_count"`
	ByBot              []UsageByBotItem     `json:"by_bot"`
	ByHarness          []UsageByHarnessItem `json:"by_harness"`
	ByModel            []UsageByModelItem   `json:"by_model"`
	DailySeries        []UsageDailyPoint    `json:"daily_series"`
	HeatmapDays        []UsageHeatmapDay    `json:"heatmap_days"`
	ActiveDays         int                  `json:"active_days"`
	CurrentStreak      int                  `json:"current_streak"`
	Limits             []UsageLimitItem     `json:"limits"`
}
