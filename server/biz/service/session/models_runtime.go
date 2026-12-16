package session

import (
	"context"
	"encoding/json"
)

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
	FallbackModel       *string `json:"fallback_model,omitempty"`
	AllowInPlaceHandoff bool    `json:"allow_in_place_handoff,omitempty"`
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
	InputID           string            `json:"input_id"`
	Text              string            `json:"text"`
	Parts             []json.RawMessage `json:"parts,omitempty"`
	Segments          []json.RawMessage `json:"segments,omitempty"`
	MentionedBotIDs   []string          `json:"mentioned_bot_ids,omitempty"`
	ReplyToNodeID     *string           `json:"reply_to_node_id,omitempty"`
	SourceKind        string            `json:"source_kind,omitempty"`
	SourceConnectorID *string           `json:"source_connector_id,omitempty"`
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
	AssistantPersisted bool
	ContextEmitted     bool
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
