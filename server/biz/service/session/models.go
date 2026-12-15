// Package session implements the Ello Session DAG, Run slot queue & crash
// recovery, Session SSE streaming bus (512-frame replay + 15s heartbeat),
// os.Root-confined Session Visuals reader, and Usage FinOps aggregation.
package session

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ErrNoRecoverableRun is returned (HTTP 409 NO_RECOVERABLE_RUN) when
// ResumeSession is invoked on an idle session with no failed/interrupted run,
// no pending queue items, and no fallback_model.
var ErrNoRecoverableRun = errno.New(
	40926,
	"NO_RECOVERABLE_RUN",
	http.StatusConflict,
	false,
	"Session has no interrupted or failed run to resume.",
)

// HarnessID identifies one of the four canonical Ello execution harnesses.
type HarnessID string

// Canonical HarnessID values aligned across Session, Run, Usage, and SSE.
const (
	HarnessNative HarnessID = "native"
	HarnessClaude HarnessID = "claude"
	HarnessCodex  HarnessID = "codex"
	HarnessAgy    HarnessID = "agy"
)

// CanonicalHarnessOrder defines deterministic display and aggregation ordering.
var CanonicalHarnessOrder = []HarnessID{
	HarnessNative,
	HarnessClaude,
	HarnessCodex,
	HarnessAgy,
}

// NormalizeHarnessID returns a valid HarnessID, defaulting to HarnessNative.
func NormalizeHarnessID(raw string) HarnessID {
	switch HarnessID(raw) {
	case HarnessNative, HarnessClaude, HarnessCodex, HarnessAgy:
		return HarnessID(raw)
	default:
		return HarnessNative
	}
}

// IsValidHarnessID reports whether raw is one of the four canonical harnesses.
func IsValidHarnessID(raw string) bool {
	switch HarnessID(raw) {
	case HarnessNative, HarnessClaude, HarnessCodex, HarnessAgy:
		return true
	default:
		return false
	}
}

// Kind identifies the lifecycle category of a session row.
type Kind string

// Canonical Kind values enforced by ck_sessions_kind.
const (
	KindHome       Kind = "home"
	KindProject    Kind = "project"
	KindBtw        Kind = "btw"
	KindDelegation Kind = "delegation"
	KindWorkflow   Kind = "workflow"
)

// RunStatus represents the persisted lifecycle state of a run.
type RunStatus string

// Canonical RunStatus values enforced by ck_runs_status.
const (
	RunStatusQueued         RunStatus = "queued"
	RunStatusRunning        RunStatus = "running"
	RunStatusWaitingForUser RunStatus = "waiting_for_user"
	RunStatusWaitingForPeer RunStatus = "waiting_for_peer"
	RunStatusCompleted      RunStatus = "completed"
	RunStatusFailed         RunStatus = "failed"
	RunStatusCancelled      RunStatus = "cancelled"
	RunStatusInterrupted    RunStatus = "interrupted"
)

// DeliveryMode controls how mid-run messages are handled.
type DeliveryMode string

// Supported message delivery modes.
const (
	DeliveryAuto      DeliveryMode = "auto"
	DeliverySteer     DeliveryMode = "steer"
	DeliveryQueue     DeliveryMode = "queue"
	DeliveryInterrupt DeliveryMode = "interrupt"
)

// QueueItemStatus represents the lifecycle state of a run_queue_items row.
type QueueItemStatus string

// Canonical QueueItemStatus values enforced by ck_run_queue_status.
const (
	QueueStatusQueued    QueueItemStatus = "queued"
	QueueStatusSteering  QueueItemStatus = "steering"
	QueueStatusInjected  QueueItemStatus = "injected"
	QueueStatusConsumed  QueueItemStatus = "consumed"
	QueueStatusCancelled QueueItemStatus = "cancelled"
)

// SubmissionDisposition describes the outcome of submitting a message.
type SubmissionDisposition string

// Supported message submission dispositions.
const (
	DispositionStarted      SubmissionDisposition = "started"
	DispositionSteered      SubmissionDisposition = "steered"
	DispositionQueued       SubmissionDisposition = "queued"
	DispositionInterrupting SubmissionDisposition = "interrupting"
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

// HandoffStrategy selects how dialogue history is compiled for cross-harness handoff.
type HandoffStrategy string

// Supported cross-harness handoff compilation strategies.
const (
	HandoffLatestStatus   HandoffStrategy = "latest_status"
	HandoffRecentTurns    HandoffStrategy = "recent_turns"
	HandoffFullTranscript HandoffStrategy = "full_transcript"
)

// SideChatMergeMode selects how a btw side-chat is merged back into its parent session.
type SideChatMergeMode string

// Supported side-chat merge modes.
const (
	SideChatMergeSummary      SideChatMergeMode = "summary"
	SideChatMergeVerbatimTail SideChatMergeMode = "verbatim_tail"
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
	BotOfferPending   BotOfferStatus = "pending"
	BotOfferCreated   BotOfferStatus = "created"
	BotOfferDismissed BotOfferStatus = "dismissed"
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

// Priority tiers for run scheduling.
const (
	PriorityInteractive int64 = 100
	PriorityDelegation  int64 = 80
	PriorityConnector   int64 = 60
	PriorityBackground  int64 = 20
)

// DefaultPriorityForTrigger returns the canonical scheduling priority for triggerKind.
func DefaultPriorityForTrigger(triggerKind string) int64 {
	switch triggerKind {
	case "user", "approval_resume":
		return PriorityInteractive
	case "delegation", "mailbox_wake":
		return PriorityDelegation
	case "connector":
		return PriorityConnector
	default:
		return PriorityBackground
	}
}

// IsBackgroundTrigger reports whether triggerKind counts against background quota.
func IsBackgroundTrigger(triggerKind string) bool {
	return triggerKind == "workflow" || triggerKind == "memory_tidy"
}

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
	Segments      []MessageSegment `json:"segments,omitempty"`
	Parts         []map[string]any `json:"parts,omitempty"`
	DeliveryMode  DeliveryMode     `json:"delivery_mode,omitempty"`
	ReplyToNodeID *string          `json:"reply_to_node_id,omitempty"`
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
	ID           string           `json:"id"`
	SessionID    string           `json:"session_id"`
	DeliveryMode DeliveryMode     `json:"delivery_mode"`
	Status       QueueItemStatus  `json:"status"`
	InputID      string           `json:"input_id"`
	SourceKind   string           `json:"source_kind"`
	Text         string           `json:"text"`
	Parts        []map[string]any `json:"parts"`
	Segments     []map[string]any `json:"segments"`
	Position     int64            `json:"position"`
	CreatedAt    string           `json:"created_at"`
	UpdatedAt    string           `json:"updated_at"`
}

// QueueListResponse wraps pending queue items for GET /v1/sessions/{sid}/queue.
type QueueListResponse struct {
	Items []QueueItemResponse `json:"items"`
}

// QueueItemPatchRequest defines fields editable on a queued item.
type QueueItemPatchRequest struct {
	Segments     []MessageSegment `json:"segments,omitempty"`
	Parts        []map[string]any `json:"parts,omitempty"`
	DeliveryMode *DeliveryMode    `json:"delivery_mode,omitempty"`
}

// RewindRequest defines parameters for POST /v1/sessions/{sid}/rewind.
type RewindRequest struct {
	BeforeNodeID string `json:"before_node_id"`
	RevertFiles  bool   `json:"revert_files"`
}

// RewindResponse summarizes a non-destructive DAG rewind.
type RewindResponse struct {
	RewindID                    string           `json:"rewind_id"`
	NewHeadNodeID               *string          `json:"new_head_node_id"`
	DiscardedCount              int64            `json:"discarded_count"`
	PrefillText                 string           `json:"prefill_text"`
	PrefillAttachments          []map[string]any `json:"prefill_attachments"`
	PrefillSegments             []map[string]any `json:"prefill_segments"`
	DiskChangesKept             bool             `json:"disk_changes_kept"`
	HarnessContextResetRequired bool             `json:"harness_context_reset_required"`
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

// BotOfferToolsConfig configures default tool toggles on an inline bot offer.
type BotOfferToolsConfig struct {
	Web      bool `json:"web"`
	Browser  bool `json:"browser"`
	Terminal bool `json:"terminal"`
}

// BotCreateOfferProposal represents the structured bot creation offer payload.
type BotCreateOfferProposal struct {
	Name                  string              `json:"name"`
	Role                  string              `json:"role"`
	AvatarRef             *string             `json:"avatar_ref"`
	InitialSoul           string              `json:"initial_soul"`
	DefaultHarnessID      HarnessID           `json:"default_harness_id"`
	DefaultModel          *string             `json:"default_model"`
	DefaultEffort         string              `json:"default_effort"`
	DefaultFast           bool                `json:"default_fast"`
	DefaultPermissionMode string              `json:"default_permission_mode"`
	ProjectIDs            []string            `json:"project_ids"`
	ToolsConfig           BotOfferToolsConfig `json:"tools_config"`
	ConnectorIDs          []string            `json:"connector_ids"`
}

// BotCreateOfferRequest creates a pending inline bot creation proposal.
type BotCreateOfferRequest struct {
	Name                  string               `json:"name"`
	Role                  string               `json:"role,omitempty"`
	AvatarRef             *string              `json:"avatar_ref,omitempty"`
	InitialSoul           string               `json:"initial_soul,omitempty"`
	DefaultHarnessID      *HarnessID           `json:"default_harness_id,omitempty"`
	DefaultModel          *string              `json:"default_model,omitempty"`
	DefaultEffort         string               `json:"default_effort,omitempty"`
	DefaultFast           bool                 `json:"default_fast,omitempty"`
	DefaultPermissionMode string               `json:"default_permission_mode,omitempty"`
	ProjectIDs            []string             `json:"project_ids,omitempty"`
	ToolsConfig           *BotOfferToolsConfig `json:"tools_config,omitempty"`
	ConnectorIDs          []string             `json:"connector_ids,omitempty"`
}

// BotCreateOfferResponse is the receipt returned after appending a bot.create_offer notice.
type BotCreateOfferResponse struct {
	OfferID         string                 `json:"offer_id"`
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

// ResolveBotOfferRequest defines parameters for POST /v1/sessions/{sid}/bot-offers/{offer_id}.
type ResolveBotOfferRequest struct {
	Status              BotOfferStatus `json:"status"`
	CreatedBotID        *string        `json:"created_bot_id,omitempty"`
	CreatedBotName      *string        `json:"created_bot_name,omitempty"`
	CreatedBotAvatarRef *string        `json:"created_bot_avatar_ref,omitempty"`
}

// ResolveBotOfferResponse is returned after persisting a bot offer resolution.
type ResolveBotOfferResponse struct {
	OfferID             string         `json:"offer_id"`
	SessionID           string         `json:"session_id"`
	NodeID              string         `json:"node_id"`
	Seq                 int64          `json:"seq"`
	Status              BotOfferStatus `json:"status"`
	CreatedBotID        *string        `json:"created_bot_id"`
	CreatedBotName      *string        `json:"created_bot_name"`
	CreatedBotAvatarRef *string        `json:"created_bot_avatar_ref"`
	ResolvedAt          string         `json:"resolved_at"`
}

// StopSessionResponse is returned by POST /v1/sessions/{sid}/stop and /cancel.
type StopSessionResponse struct {
	SessionID string     `json:"session_id"`
	RunID     *string    `json:"run_id"`
	Status    *RunStatus `json:"status"`
	Stopped   bool       `json:"stopped"`
}

// ResumeSessionRequest defines parameters for POST /v1/sessions/{sid}/resume.
type ResumeSessionRequest struct {
	FallbackModel        *string `json:"fallback_model,omitempty"`
	AllowInPlaceHandoff  bool    `json:"allow_in_place_handoff,omitempty"`
}

// ResumeSessionResponse is returned by POST /v1/sessions/{sid}/resume.
type ResumeSessionResponse struct {
	SessionID     string    `json:"session_id"`
	RunID         string    `json:"run_id"`
	Status        RunStatus `json:"status"`
	ModelOverride *string   `json:"model_override"`
}

// CompactSessionRequest defines parameters for POST /v1/sessions/{sid}/compact.
type CompactSessionRequest struct {
	Instructions *string `json:"instructions,omitempty"`
}

// CompactSessionResponse is returned by POST /v1/sessions/{sid}/compact.
type CompactSessionResponse struct {
	SessionID        string    `json:"session_id"`
	HarnessID        HarnessID `json:"harness_id"`
	Compacted        bool      `json:"compacted"`
	TokensBefore     int64     `json:"tokens_before"`
	TokensAfter      int64     `json:"tokens_after"`
	SavedTokens      int64     `json:"saved_tokens"`
	CheckpointNodeID *string   `json:"checkpoint_node_id"`
	SummaryPreview   string    `json:"summary_preview"`
	Revision         int64     `json:"revision"`
}

// RunInputItem is the normalized turn input passed to RunScheduler and RunnerPort.
type RunInputItem struct {
	InputID           string           `json:"input_id"`
	Text              string           `json:"text"`
	Parts             []map[string]any `json:"parts,omitempty"`
	Segments          []map[string]any `json:"segments,omitempty"`
	MentionedBotIDs   []string         `json:"mentioned_bot_ids,omitempty"`
	ReplyToNodeID     *string          `json:"reply_to_node_id,omitempty"`
	SourceKind        string           `json:"source_kind,omitempty"`
	SourceConnectorID *string          `json:"source_connector_id,omitempty"`
}

// RunSubmissionResult reports how RunScheduler accepted a message submission.
type RunSubmissionResult struct {
	Disposition  SubmissionDisposition
	SessionID    string
	RunID        *string
	NodeID       *string
	QueueItemID  *string
	DeliveryMode DeliveryMode
}

// StartupRecoveryReport summarizes work done by RecoverOnStartup.
type StartupRecoveryReport struct {
	InterruptedRunIDs           []string `json:"interrupted_run_ids"`
	InterruptedSessionIDs       []string `json:"interrupted_session_ids"`
	AutoResumedSessionIDs       []string `json:"auto_resumed_session_ids"`
	ContinueThreadsAfterRestart bool     `json:"continue_threads_after_restart"`
	RecoveredDispatchIDs        []string `json:"recovered_dispatch_ids"`
	DrainedQueueSessionIDs      []string `json:"drained_queue_session_ids"`
}

// RunnerCapabilities declares runtime features supported by a harness backend.
type RunnerCapabilities struct {
	LiveSteer           bool
	NativeRewindAnyNode bool
	NativeForkAtHead    bool
	NativeCompact       bool
}

// RunExecRequest provides all context required by RunnerPort to execute a single run.
type RunExecRequest struct {
	RunID           string
	SessionID       string
	BotID           string
	HarnessID       HarnessID
	HarnessRef      *string
	Model           string
	Effort          string
	Fast            bool
	PermissionMode  string
	CWD             string
	Inputs          []RunInputItem
	HandoffMarkdown string
	EventBus        *EventBus
}

// RunUsage holds token counts reported by a completed run.
type RunUsage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
	ReasoningTokens  int64 `json:"reasoning_tokens,omitempty"`
}

// RunOutcome summarizes the terminal result of an executed run.
type RunOutcome struct {
	Status             RunStatus
	AssistantText      string
	HarnessRef         *string
	Usage              *RunUsage
	CostUSDEst         float64
	CacheSavingsUSDEst float64
	ContextTokens      int64
	ContextWindow      int64
	ContextBreakdown   *ContextBreakdown
	LastSuggestion     *string
	HasFileChanges     bool
	ErrorCode          *string
	ErrorMessage       *string
}

// RunHandle controls a live executing run spawned by RunnerPort.
type RunHandle interface {
	RunID() string
	PID() int
	Steer(ctx context.Context, item RunInputItem) (bool, error)
	Cancel(ctx context.Context) error
	ForceKill(ctx context.Context) error
	Wait(ctx context.Context) (RunOutcome, error)
}

// RunnerPort decouples RunScheduler from concrete external/native harness implementations.
type RunnerPort interface {
	Capabilities(harnessID HarnessID) RunnerCapabilities
	StartRun(ctx context.Context, req RunExecRequest) (RunHandle, error)
}

// GitCheckpointPort abstracts worktree checkpoint creation and restoration for Rewind/Restore.
type GitCheckpointPort interface {
	CreateCheckpoint(ctx context.Context, worktreePath, label string) (string, error)
	RestoreCheckpoint(ctx context.Context, worktreePath, checkpointRef string) error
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

// VisualResponse is returned by GET /v1/sessions/{sid}/visuals/{filename}.
type VisualResponse struct {
	Filename       string            `json:"filename"`
	HTML           string            `json:"html"`
	Revision       string            `json:"revision"`
	HasLocalImages bool              `json:"has_local_images"`
	LocalImages    map[string]string `json:"local_images"`
}

// SafeImageReadResult holds a verified, magic-byte-sniffed local visual image.
type SafeImageReadResult struct {
	Content      []byte
	MediaType    string
	Revision     string
	ResolvedPath string
}

// UsageQuery defines filter parameters for GET /v1/usage.
type UsageQuery struct {
	Window  UsageWindow
	BotID   string
	Harness HarnessID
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
	Harness            HarnessID `json:"harness"`
	RunCount           int64     `json:"run_count"`
	SessionCount       int64     `json:"session_count"`
	CostUSDEst         float64   `json:"cost_usd_est"`
	CacheSavingsUSDEst float64   `json:"cache_savings_usd_est"`
	CostShare          float64   `json:"cost_share"`
	InputTokens        int64     `json:"input_tokens"`
	OutputTokens       int64     `json:"output_tokens"`
	CacheReadTokens    int64     `json:"cache_read_tokens"`
	CacheWriteTokens   int64     `json:"cache_write_tokens"`
	TotalTokens        int64     `json:"total_tokens"`
	TokenShare         float64   `json:"token_share"`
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
	ID          string     `json:"id"`
	Harness     *HarnessID `json:"harness"`
	Label       string     `json:"label"`
	Used        int        `json:"used"`
	Limit       int        `json:"limit"`
	UsedPercent float64    `json:"used_percent"`
	Unit        string     `json:"unit"`
	ResetsAt    *string    `json:"resets_at"`
}

// UsageReportResponse is the complete GET /v1/usage FinOps aggregation payload.
type UsageReportResponse struct {
	Window             UsageWindow          `json:"window"`
	WindowStart        string               `json:"window_start"`
	WindowEnd          string               `json:"window_end"`
	BotID              *string              `json:"bot_id"`
	Harness            *HarnessID           `json:"harness"`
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
	DailySeries        []UsageDailyPoint    `json:"daily_series"`
	HeatmapDays        []UsageHeatmapDay    `json:"heatmap_days"`
	ActiveDays         int                  `json:"active_days"`
	CurrentStreak      int                  `json:"current_streak"`
	Limits             []UsageLimitItem     `json:"limits"`
}
