package session

import "encoding/json"

// ActiveRunSummary summarizes a session's currently active run.
type ActiveRunSummary struct {
	ID        string    `json:"id"`
	Status    RunStatus `json:"status"`
	StartedAt *string   `json:"started_at"`
}

// SideChatSummary summarizes a btw side-chat attached to a main session.
type SideChatSummary struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	ForkedAtNodeID *string `json:"forked_at_node_id"`
	UpdatedAt      string  `json:"updated_at"`
}

// EffectiveConfig captures resolved runtime configuration for a session.
type EffectiveConfig struct {
	Model          *string `json:"model"`
	FallbackModel  *string `json:"fallback_model"`
	Effort         string  `json:"effort"`
	Fast           bool    `json:"fast"`
	PermissionMode string  `json:"permission_mode"`
	ComputerTarget string  `json:"computer_target"`
}

// Overrides captures explicit per-session overrides (nil inherits bot default).
type Overrides struct {
	Model          *string `json:"model"`
	Effort         *string `json:"effort"`
	Fast           *bool   `json:"fast"`
	PermissionMode *string `json:"permission_mode"`
	ComputerTarget *string `json:"computer_target"`
}

// ContextBreakdown stores the 7-row exact/estimated context window breakdown.
type ContextBreakdown struct {
	Precision         string `json:"precision"`
	SystemPrompt      int64  `json:"system_prompt"`
	SystemTools       int64  `json:"system_tools"`
	Skills            int64  `json:"skills"`
	MemoryFiles       int64  `json:"memory_files"`
	Messages          int64  `json:"messages"`
	AutocompactBuffer int64  `json:"autocompact_buffer"`
	FreeSpace         int64  `json:"free_space"`
}

// ContextStats holds real-time context window usage stats for a session.
type ContextStats struct {
	Tokens     int64             `json:"tokens"`
	PrevTokens int64             `json:"prev_tokens"`
	Window     int64             `json:"window"`
	Breakdown  *ContextBreakdown `json:"breakdown"`
}

// Response is the hydrated control-plane view of a session.
type Response struct {
	ID                  string            `json:"id"`
	SessionKind         Kind              `json:"session_kind"`
	BotID               string            `json:"bot_id"`
	BotName             string            `json:"bot_name"`
	ProjectID           *string           `json:"project_id"`
	WorktreeID          *string           `json:"worktree_id"`
	Branch              *string           `json:"branch"`
	HarnessID           string            `json:"harness_id"`
	HarnessRefValid     bool              `json:"harness_ref_valid"`
	CLIResumeCommand    *string           `json:"cli_resume_command"`
	ParentSessionID     *string           `json:"parent_session_id"`
	ParentCallID        *string           `json:"parent_call_id"`
	ForkedFromSessionID *string           `json:"forked_from_session_id"`
	ForkedAtNodeID      *string           `json:"forked_at_node_id"`
	Ephemeral           bool              `json:"ephemeral"`
	Title               string            `json:"title"`
	Pinned              bool              `json:"pinned"`
	Muted               bool              `json:"muted"`
	ArchivedAt          *string           `json:"archived_at"`
	LatestSeq           int64             `json:"latest_seq"`
	LastReadSeq         int64             `json:"last_read_seq"`
	UnreadCount         int64             `json:"unread_count"`
	ActiveRun           *ActiveRunSummary `json:"active_run"`
	QueuedCount         int64             `json:"queued_count"`
	SideChats           []SideChatSummary `json:"side_chats"`
	EffectiveConfig     EffectiveConfig   `json:"effective_config"`
	Overrides           Overrides         `json:"overrides"`
	Context             ContextStats      `json:"context"`
	LastSuggestion      *string           `json:"last_suggestion"`
	Revision            int64             `json:"revision"`
	CreatedAt           string            `json:"created_at"`
	UpdatedAt           string            `json:"updated_at"`
}

// ListRequest defines filter and pagination parameters for GET /v1/sessions.
type ListRequest struct {
	BotID            string
	ProjectID        string
	WorktreeID       string
	SessionKind      Kind
	IncludeEphemeral bool
	IncludeArchived  bool
	IncludeHome      *bool
	UnreadOnly       bool
	Query            string
	Cursor           string
	Limit            int
}

// ListResponse is the keyset-paginated session list payload.
type ListResponse struct {
	Items      []Response `json:"items"`
	NextCursor *string    `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
}

// CreateRequest defines parameters for POST /v1/sessions.
type CreateRequest struct {
	BotID                  string     `json:"bot_id"`
	SessionKind            Kind       `json:"session_kind,omitempty"`
	ProjectID              *string    `json:"project_id,omitempty"`
	WorktreeID             *string    `json:"worktree_id,omitempty"`
	HarnessID              *HarnessID `json:"harness_id,omitempty"`
	Title                  string     `json:"title,omitempty"`
	Ephemeral              *bool      `json:"ephemeral,omitempty"`
	ModelOverride          *string    `json:"model_override,omitempty"`
	EffortOverride         *string    `json:"effort_override,omitempty"`
	FastOverride           *bool      `json:"fast_override,omitempty"`
	PermissionModeOverride *string    `json:"permission_mode_override,omitempty"`
	ComputerTargetOverride *string    `json:"computer_target_override,omitempty"`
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
	ComputerTargetOverride OptionalField[string]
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
	AfterSeq  *int64
	BeforeSeq *int64
	Cursor    string
	Limit     int
	Branch    RecordBranchMode
}

// RecordsResponse is the paginated record list returned by ListRecords.
type RecordsResponse struct {
	Items      []RecordItemResponse `json:"items"`
	NextCursor *string              `json:"next_cursor"`
	HasMore    bool                 `json:"has_more"`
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
	Segments      []MessageSegment  `json:"segments,omitempty"`
	Parts         []json.RawMessage `json:"parts,omitempty"`
	DeliveryMode  DeliveryMode      `json:"delivery_mode,omitempty"`
	ReplyToNodeID *string           `json:"reply_to_node_id,omitempty"`
}

// MessageIngressResponse is the response for POST /v1/sessions/{sid}/messages.
type MessageIngressResponse struct {
	SessionID     string                `json:"session_id"`
	Disposition   SubmissionDisposition `json:"disposition"`
	DeliveryMode  DeliveryMode          `json:"delivery_mode"`
	InputID       string                `json:"input_id"`
	RunID         *string               `json:"run_id"`
	NodeID        *string               `json:"node_id"`
	QueueItemID   *string               `json:"queue_item_id"`
	RenderedText  string                `json:"rendered_text"`
	MentionedBots []ResolvedBotMention  `json:"mentioned_bots"`
	FileMentions  []ResolvedFileMention `json:"file_mentions"`
	ChatMentions  []ResolvedChatMention `json:"chat_mentions"`
	Commands      []string              `json:"commands"`
	Skills        []string              `json:"skills"`
	Replayed      bool                  `json:"replayed"`
}

// QueueItemResponse represents a pending Steer/Queue entry for GET/PATCH/POST queue routes.
type QueueItemResponse struct {
	ID           string            `json:"id"`
	SessionID    string            `json:"session_id"`
	DeliveryMode DeliveryMode      `json:"delivery_mode"`
	Status       QueueItemStatus   `json:"status"`
	InputID      string            `json:"input_id"`
	SourceKind   string            `json:"source_kind"`
	Text         string            `json:"text"`
	Parts        []json.RawMessage `json:"parts"`
	Segments     []json.RawMessage `json:"segments"`
	Position     int64             `json:"position"`
	CreatedAt    string            `json:"created_at"`
	UpdatedAt    string            `json:"updated_at"`
}

// QueueListResponse wraps pending queue items for GET /v1/sessions/{sid}/queue.
type QueueListResponse struct {
	Items []QueueItemResponse `json:"items"`
}

// QueueItemPatchRequest defines fields editable on a queued item.
type QueueItemPatchRequest struct {
	Segments     []MessageSegment  `json:"segments,omitempty"`
	Parts        []json.RawMessage `json:"parts,omitempty"`
	DeliveryMode *DeliveryMode     `json:"delivery_mode,omitempty"`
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
	Mode            ForkMode        `json:"mode,omitempty"`
	UpToNodeID      *string         `json:"up_to_node_id,omitempty"`
	TargetBotID     *string         `json:"target_bot_id,omitempty"`
	TargetHarness   *HarnessID      `json:"target_harness,omitempty"`
	HandoffStrategy HandoffStrategy `json:"handoff_strategy,omitempty"`
	Title           *string         `json:"title,omitempty"`
}

// ForkResponse returns the newly forked session and lineage metadata.
type ForkResponse struct {
	Session             Response         `json:"session"`
	ForkedFromSessionID string           `json:"forked_from_session_id"`
	ForkedAtNodeID      *string          `json:"forked_at_node_id"`
	CopiedNodes         int              `json:"copied_nodes"`
	HandoffStrategy     *HandoffStrategy `json:"handoff_strategy"`
	HandoffSummary      *string          `json:"handoff_summary"`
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

// MergeSideChatRequest defines parameters for POST /v1/sessions/{sid}/side-chats/{side_id}/merge.
type MergeSideChatRequest struct {
	Mode       SideChatMergeMode `json:"mode,omitempty"`
	Conclusion *string           `json:"conclusion,omitempty"`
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
	TargetBotID      string                `json:"target_bot_id"`
	Instruction      *string               `json:"instruction,omitempty"`
	HarnessPolicy    HandoverHarnessPolicy `json:"harness_policy,omitempty"`
	HandoffStrategy  HandoffStrategy       `json:"handoff_strategy,omitempty"`
	TransferWorktree *bool                 `json:"transfer_worktree,omitempty"`
	AutoStartRun     *bool                 `json:"auto_start_run,omitempty"`
	ExpectedRevision *int64                `json:"expected_revision,omitempty"`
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
