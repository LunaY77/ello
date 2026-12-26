package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"

	"github.com/bytedance/sonic"
	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

// DeleteMode controls whether deleting a Bot performs soft archival or hard deletion.
type DeleteMode string

// Supported Bot deletion modes.
const (
	DeleteArchive DeleteMode = "archive"
	DeleteHard    DeleteMode = "hard"
)

// ProjectAccessRole specifies a Bot's authorization level on a Project.
type ProjectAccessRole string

// Supported Bot-Project access roles.
const (
	ProjectAccessMember   ProjectAccessRole = "member"
	ProjectAccessReadOnly ProjectAccessRole = "readonly"
)

// ProjectGrant represents an authorized Bot-Project association.
type ProjectGrant struct {
	BotID      string            `json:"bot_id"`
	ProjectID  string            `json:"project_id"`
	AccessRole ProjectAccessRole `json:"access_role"`
	CreatedAt  string            `json:"created_at"`
}

// ProjectGrantListView wraps Bot-Project access grants for GET /v1/bots/:bot_id/projects.
type ProjectGrantListView struct {
	Items []ProjectGrant `json:"items"`
}

// RuntimeSummary contains read-only runtime counts hydrated in batch.
type RuntimeSummary struct {
	ActiveRunCount     int     `json:"active_run_count"`
	PendingInboxCount  int     `json:"pending_inbox_count"`
	UnreadSessionCount int     `json:"unread_session_count"`
	LastActiveAt       *string `json:"last_active_at,omitempty"`
	NextScheduledAt    *string `json:"next_scheduled_at,omitempty"`
	SessionCount       int     `json:"session_count"`
}

// View is the canonical read-only projection of a Bot entity.
type View struct {
	ID                    string           `json:"id"`
	Name                  string           `json:"name"`
	Role                  string           `json:"role"`
	Icon                  string           `json:"icon"`
	Color                 string           `json:"color"`
	AvatarRef             *string          `json:"avatar_ref,omitempty"`
	Enabled               bool             `json:"enabled"`
	Paused                bool             `json:"paused"`
	Muted                 bool             `json:"muted"`
	ArchivedAt            *string          `json:"archived_at,omitempty"`
	DefaultHarnessID      string           `json:"default_harness_id"`
	DefaultModel          *string          `json:"default_model,omitempty"`
	FallbackModel         *string          `json:"fallback_model,omitempty"`
	DefaultEffort         string           `json:"default_effort"`
	DefaultFast           bool             `json:"default_fast"`
	DefaultPermissionMode string           `json:"default_permission_mode"`
	ComputerTarget        string           `json:"computer_target"`
	WhoCanAsk             string           `json:"who_can_ask"`
	AllowedSkills         []string         `json:"allowed_skills"`
	PatrolConfig          PatrolConfig     `json:"patrol_config"`
	MemTidyConfig         MemoryTidyConfig `json:"mem_tidy_config"`
	NotifyPrefs           NotifyPrefs      `json:"notify_prefs"`
	ProjectIDs            []string         `json:"project_ids"`
	Projects              []ProjectGrant   `json:"projects"`
	FolderID              *string          `json:"folder_id,omitempty"`
	FolderPosition        int64            `json:"folder_position"`
	HomeSessionID         *string          `json:"home_session_id,omitempty"`
	SoulRevision          string           `json:"soul_revision"`
	Revision              int64            `json:"revision"`
	CreatedAt             string           `json:"created_at"`
	UpdatedAt             string           `json:"updated_at"`
	RuntimeSummary        RuntimeSummary   `json:"runtime_summary"`
}

// DetailView extends View with lightweight memory stats (without topic bodies).
type DetailView struct {
	View
	MemoryStats memory.Stats `json:"memory_stats"`
}

// Page holds a keyset-paginated slice of View items.
type Page struct {
	Items      []View  `json:"items"`
	NextCursor *string `json:"next_cursor,omitempty"`
	HasMore    bool    `json:"has_more"`
}

// PatrolConfig defines scheduled patrol settings for a Bot.
type PatrolConfig struct {
	Enabled     bool    `json:"enabled"`
	EverySec    int32   `json:"every_sec"`
	PrecheckCmd *string `json:"precheck_cmd,omitempty"`
}

// DefaultPatrolConfig returns the canonical OpenAPI defaults for BotPatrolConfig.
func DefaultPatrolConfig() PatrolConfig {
	return PatrolConfig{Enabled: false, EverySec: 14400}
}

// MemoryTidyConfig defines automated memory tidy scheduling settings.
type MemoryTidyConfig struct {
	Enabled   bool   `json:"enabled"`
	Cron      string `json:"cron"`
	StaleDays int32  `json:"stale_days"`
}

// DefaultMemoryTidyConfig returns the canonical OpenAPI defaults for BotMemoryTidyConfig.
func DefaultMemoryTidyConfig() MemoryTidyConfig {
	return MemoryTidyConfig{Enabled: true, Cron: "0 4 * * *", StaleDays: 30}
}

// NotifyPrefs configures system notification preferences for a Bot.
type NotifyPrefs struct {
	Ask  bool `json:"ask"`
	Done bool `json:"done"`
	Fail bool `json:"fail"`
}

// DefaultNotifyPrefs returns the canonical OpenAPI defaults for BotNotifyPrefs.
func DefaultNotifyPrefs() NotifyPrefs {
	return NotifyPrefs{Ask: true, Done: false, Fail: true}
}

// CreateBotInput captures parameters for creating a new Bot and its Home Chat.
type CreateBotInput struct {
	Name                  string
	Role                  string
	Icon                  string
	Color                 string
	AvatarRef             *string
	Enabled               *bool
	Paused                *bool
	Muted                 *bool
	DefaultHarnessID      string
	DefaultModel          *string
	FallbackModel         *string
	DefaultEffort         string
	DefaultFast           bool
	DefaultPermissionMode string
	ComputerTarget        string
	WhoCanAsk             string
	AllowedSkills         []string
	PatrolConfig          *PatrolConfig
	MemTidyConfig         *MemoryTidyConfig
	NotifyPrefs           *NotifyPrefs
	ProjectIDs            []string
	FolderID              *string
	FolderPosition        int64
	InitialSoul           *string
}

// UpdateBotInput captures partial optimistic-locked Bot mutations.
// Nil pointer fields are omitted; SetFolderID explicitly distinguishes clearing
// folder_id to nil from leaving folder_id untouched.
type UpdateBotInput struct {
	ExpectedRevision      int64
	Name                  *string
	Role                  *string
	Icon                  *string
	Color                 *string
	SetAvatarRef          bool
	AvatarRef             *string
	Enabled               *bool
	Paused                *bool
	Muted                 *bool
	DefaultHarnessID      *string
	SetDefaultModel       bool
	DefaultModel          *string
	SetFallbackModel      bool
	FallbackModel         *string
	DefaultEffort         *string
	DefaultFast           *bool
	DefaultPermissionMode *string
	ComputerTarget        *string
	WhoCanAsk             *string
	AllowedSkills         *[]string
	PatrolConfig          *PatrolConfig
	MemTidyConfig         *MemoryTidyConfig
	NotifyPrefs           *NotifyPrefs
	ProjectIDs            *[]string
	SetFolderID           bool
	FolderID              *string
	FolderPosition        *int64
}

// ListBotsOptions configures cursor-paginated Bot listing.
type ListBotsOptions struct {
	IncludeArchived bool
	IncludePaused   *bool
	FolderID        *string
	Cursor          string
	Limit           int
}

// DeleteBotOptions configures Bot deletion policy and optimistic lock checks.
type DeleteBotOptions struct {
	Mode               DeleteMode
	ReassignToBotID    *string
	AllowOrphanArchive bool
	ExpectedRevision   *int64
}

// DeleteBotResult summarizes soft archival, hard reassignment, or orphan archival.
type DeleteBotResult struct {
	BotID                     string     `json:"bot_id"`
	Mode                      DeleteMode `json:"mode"`
	HardDeleted               bool       `json:"hard_deleted"`
	BotArchived               bool       `json:"bot_archived"`
	OrphanArchived            bool       `json:"orphan_archived"`
	ArchivedAt                *string    `json:"archived_at,omitempty"`
	ReassignToBotID           *string    `json:"reassign_to_bot_id,omitempty"`
	ReassignedProjectCount    int64      `json:"reassigned_project_count"`
	ReassignedConnectorCount  int64      `json:"reassigned_connector_count"`
	ReassignedWorktreeCount   int64      `json:"reassigned_worktree_count"`
	ReassignedSessionCount    int64      `json:"reassigned_session_count"`
	ReassignedRunCount        int64      `json:"reassigned_run_count"`
	ReassignedAutomationCount int64      `json:"reassigned_automation_count"`
	ArchivedSessionCount      int64      `json:"archived_session_count"`
}

// RunCanceller terminates any in-flight runtime execution (such as active
// harness subprocesses and scheduler goroutines) bound to sessionID before
// ForceStop resets a Bot's Home Chat.
type RunCanceller func(ctx context.Context, sessionID string) error

// HomeSessionResetInput configures atomic rotation of a Bot's Home Chat.
type HomeSessionResetInput struct {
	ExpectedRevision *int64
	ForceStop        bool
	// Waiters optionally overrides the service's AskWaiterRegistry so blocked
	// POST /internal/v1/ask --wait callers wake immediately after ForceStop commits.
	Waiters *inbox.AskWaiterRegistry
	// RunCanceller optionally overrides the service's RunCanceller hook to stop
	// live session runs before committing a forced Home Chat reset.
	RunCanceller RunCanceller
}

// SessionOverridesView mirrors SessionOverrides in docs/openapi.json.
type SessionOverridesView struct {
	Model          *string `json:"model"`
	Effort         *string `json:"effort"`
	Fast           *bool   `json:"fast"`
	PermissionMode *string `json:"permission_mode"`
	ComputerTarget *string `json:"computer_target"`
}

// SessionEffectiveConfigView mirrors SessionEffectiveConfig in docs/openapi.json.
type SessionEffectiveConfigView struct {
	Model          *string `json:"model"`
	FallbackModel  *string `json:"fallback_model"`
	Effort         string  `json:"effort"`
	Fast           bool    `json:"fast"`
	PermissionMode string  `json:"permission_mode"`
	ComputerTarget string  `json:"computer_target"`
}

// SessionContextStatsView mirrors SessionContextStats in docs/openapi.json.
type SessionContextStatsView struct {
	Tokens     int64                 `json:"tokens"`
	PrevTokens int64                 `json:"prev_tokens"`
	Window     int64                 `json:"window"`
	Breakdown  *sse.ContextBreakdown `json:"breakdown"`
}

// SideChatSummaryView mirrors SideChatSummaryView in idl/public/session.proto.
type SideChatSummaryView struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	ForkedAtNodeID *string `json:"forked_at_node_id"`
	ForkAnchorSeq  *int64  `json:"fork_anchor_seq,omitempty"`
	OriginSnippet  *string `json:"origin_snippet,omitempty"`
	UpdatedAt      string  `json:"updated_at"`
	Status         string  `json:"status"`
	HasActiveRun   bool    `json:"has_active_run"`
}

// ActiveRunSummaryView mirrors ActiveRunSummaryView in idl/public/session.proto.
type ActiveRunSummaryView struct {
	ID        string  `json:"id"`
	Status    string  `json:"status"`
	StartedAt *string `json:"started_at"`
}

// SessionView matches SessionView in idl/public/session.proto.
type SessionView struct {
	ID                   string                     `json:"id"`
	SessionKind          string                     `json:"session_kind"`
	BotID                string                     `json:"bot_id"`
	BotName              string                     `json:"bot_name"`
	ProjectID            *string                    `json:"project_id"`
	WorktreeID           *string                    `json:"worktree_id"`
	Branch               *string                    `json:"branch"`
	HarnessID            string                     `json:"harness_id"`
	HarnessRefValid      bool                       `json:"harness_ref_valid"`
	Title                string                     `json:"title"`
	Pinned               bool                       `json:"pinned"`
	Muted                bool                       `json:"muted"`
	Ephemeral            bool                       `json:"ephemeral"`
	ArchivedAt           *string                    `json:"archived_at"`
	ParentSessionID      *string                    `json:"parent_session_id"`
	ParentCallID         *string                    `json:"parent_call_id"`
	ForkedFromSessionID  *string                    `json:"forked_from_session_id"`
	ForkedAtNodeID       *string                    `json:"forked_at_node_id"`
	LatestSeq            int64                      `json:"latest_seq"`
	LastReadSeq          int64                      `json:"last_read_seq"`
	UnreadCount          int64                      `json:"unread_count"`
	Revision             int64                      `json:"revision"`
	CreatedAt            string                     `json:"created_at"`
	UpdatedAt            string                     `json:"updated_at"`
	Overrides            SessionOverridesView       `json:"overrides"`
	EffectiveConfig      SessionEffectiveConfigView `json:"effective_config"`
	Context              SessionContextStatsView    `json:"context"`
	ActiveRun            *ActiveRunSummaryView      `json:"active_run"`
	QueuedCount          int                        `json:"queued_count"`
	SideChats            []SideChatSummaryView      `json:"side_chats"`
	LastSuggestion       *string                    `json:"last_suggestion"`
	CLIResumeCommand     *string                    `json:"cli_resume_command"`
	LastMessagePreview   string                     `json:"last_message_preview"`
	OriginBotID          *string                    `json:"origin_bot_id"`
	OriginBotName        *string                    `json:"origin_bot_name"`
	OriginAutomationID   *string                    `json:"origin_automation_id"`
	OriginAutomationName *string                    `json:"origin_automation_name"`
}

// HomeSessionResetResult is returned by Service.ResetHomeSession.
type HomeSessionResetResult struct {
	Session           SessionView `json:"session"`
	ArchivedSessionID string      `json:"archived_session_id"`
}

// FolderView represents a single-level sidebar Bot folder.
type FolderView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Position  int64  `json:"position"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// FolderListView wraps sidebar Bot folders for GET /v1/bot-folders and reorder.
type FolderListView struct {
	Items []FolderView `json:"items"`
}

// CreateBotFolderInput captures parameters for creating a Bot folder.
type CreateBotFolderInput struct {
	Name     string
	Position *int64
	BotIDs   []string
}

// UpdateBotFolderInput captures partial optimistic-locked folder updates.
type UpdateBotFolderInput struct {
	ExpectedRevision *int64
	Name             *string
	Position         *int64
}

// MarkBotFolderReadResult reports how many unread sessions were marked read.
type MarkBotFolderReadResult struct {
	FolderID           string `json:"folder_id"`
	MarkedSessionCount int    `json:"marked_session_count"`
}

// ---- Outbox Patch Types & JSON Helpers ----

type jsonObjectBuilder struct {
	buf   bytes.Buffer
	count int
}

func newJSONObjectBuilder() *jsonObjectBuilder {
	b := &jsonObjectBuilder{}
	b.buf.WriteByte('{')
	return b
}

func (b *jsonObjectBuilder) writeField(key string, val any) error {
	if b.count > 0 {
		b.buf.WriteByte(',')
	}
	kb, err := json.Marshal(key)
	if err != nil {
		return err
	}
	vb, err := json.Marshal(val)
	if err != nil {
		return err
	}
	b.buf.Write(kb)
	b.buf.WriteByte(':')
	b.buf.Write(vb)
	b.count++
	return nil
}

func (b *jsonObjectBuilder) bytes() []byte {
	b.buf.WriteByte('}')
	return b.buf.Bytes()
}

type botUpdatePlan struct {
	name                  *string
	nameKey               *string
	role                  *string
	icon                  *string
	color                 *string
	setAvatarRef          bool
	avatarRef             *string
	defaultHarnessID      *string
	setDefaultModel       bool
	defaultModel          *string
	setFallbackModel      bool
	fallbackModel         *string
	defaultEffort         *string
	defaultPermissionMode *string
	computerTarget        *string
	whoCanAsk             *string
	setFolderID           bool
	folderID              *string
	folderPosition        *int64
	enabled               *bool
	paused                *bool
	muted                 *bool
	defaultFast           *bool
	allowedSkills         *[]string
	patrolConfig          *PatrolConfig
	memTidyConfig         *MemoryTidyConfig
	notifyPrefs           *NotifyPrefs
	projectIDs            *[]string
}

// MarshalJSON encodes only explicitly updated Bot fields, preserving null clears.
func (p botUpdatePlan) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	checks := []struct {
		ok  bool
		key string
		val any
	}{
		{p.name != nil, "name", p.name},
		{p.role != nil, "role", p.role},
		{p.icon != nil, "icon", p.icon},
		{p.color != nil, "color", p.color},
		{p.defaultHarnessID != nil, "default_harness_id", p.defaultHarnessID},
		{p.defaultEffort != nil, "default_effort", p.defaultEffort},
		{p.setAvatarRef, "avatar_ref", p.avatarRef},
		{p.setDefaultModel, "default_model", p.defaultModel},
		{p.setFallbackModel, "fallback_model", p.fallbackModel},
		{p.defaultPermissionMode != nil, "default_permission_mode", p.defaultPermissionMode},
		{p.computerTarget != nil, "computer_target", p.computerTarget},
		{p.whoCanAsk != nil, "who_can_ask", p.whoCanAsk},
		{p.setFolderID, "folder_id", p.folderID},
		{p.folderPosition != nil, "folder_position", p.folderPosition},
		{p.enabled != nil, "enabled", p.enabled},
		{p.paused != nil, "paused", p.paused},
		{p.muted != nil, "muted", p.muted},
		{p.defaultFast != nil, "default_fast", p.defaultFast},
		{p.allowedSkills != nil, "allowed_skills", p.allowedSkills},
		{p.patrolConfig != nil, "patrol_config", p.patrolConfig},
		{p.memTidyConfig != nil, "mem_tidy_config", p.memTidyConfig},
		{p.notifyPrefs != nil, "notify_prefs", p.notifyPrefs},
		{p.projectIDs != nil, "project_ids", p.projectIDs},
	}
	for _, c := range checks {
		if !c.ok {
			continue
		}
		if err := w.writeField(c.key, c.val); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
}

type botCreatedPatch struct {
	Name string `json:"name"`
}

type sessionCreatedPatch struct {
	SessionKind string `json:"session_kind"`
	Title       string `json:"title"`
}

type sessionArchivedPatch struct {
	ArchivedAt string `json:"archived_at"`
}

type sessionMarkReadPatch struct {
	LastReadSeq int64 `json:"last_read_seq"`
	UnreadCount int   `json:"unread_count"`
}

type runCancelledPatch struct {
	Status  string `json:"status"`
	EndedAt string `json:"ended_at"`
	Reason  string `json:"reason"`
}

type botTogglePatch struct {
	field         string
	value         bool
	syncCompanion bool
	companionKey  string
	companionVal  bool
}

// MarshalJSON emits the toggled Bot flag (and its synchronized companion flag
// when paused and enabled transition together).
func (p botTogglePatch) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	if err := w.writeField(p.field, p.value); err != nil {
		return nil, err
	}
	if p.syncCompanion && p.companionKey != "" {
		if err := w.writeField(p.companionKey, p.companionVal); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
}

type workItemResetPatch struct {
	Status string `json:"status"`
}

type runQueueClearedPatch struct {
	Status string `json:"status"`
}

type botProjectAccessEntry struct {
	ProjectID  string            `json:"project_id"`
	AccessRole ProjectAccessRole `json:"access_role,omitempty"`
	Granted    bool              `json:"granted"`
}

type botProjectAccessPatch struct {
	ProjectAccess botProjectAccessEntry `json:"project_access"`
}

type botArchivedPatch struct {
	ArchivedAt string `json:"archived_at"`
	Enabled    bool   `json:"enabled"`
	Paused     bool   `json:"paused"`
}

type botDeletedPatch struct {
	Mode            string `json:"mode"`
	ReassignToBotID string `json:"reassign_to_bot_id,omitempty"`
}

type botOrphanArchivedPatch struct {
	OrphanArchived bool   `json:"orphan_archived"`
	ArchivedAt     string `json:"archived_at"`
}

type botFolderAssignPatch struct {
	FolderID       string `json:"folder_id"`
	FolderPosition int64  `json:"folder_position"`
}

type botFolderReleasePatch struct {
	FolderID       *string `json:"folder_id"`
	FolderPosition int64   `json:"folder_position"`
}

type folderCreatedPatch struct {
	Name     string `json:"name"`
	Position int64  `json:"position"`
}

type folderUpdatePatch struct {
	hasName     bool
	name        string
	hasPosition bool
	position    int64
}

func (p folderUpdatePatch) isEmpty() bool {
	return !p.hasName && !p.hasPosition
}

// MarshalJSON encodes only modified BotFolder fields.
func (p folderUpdatePatch) MarshalJSON() ([]byte, error) {
	w := newJSONObjectBuilder()
	if p.hasName {
		if err := w.writeField("name", p.name); err != nil {
			return nil, err
		}
	}
	if p.hasPosition {
		if err := w.writeField("position", p.position); err != nil {
			return nil, err
		}
	}
	return w.bytes(), nil
}

type folderPositionPatch struct {
	Position int64 `json:"position"`
}

type folderMarkReadPatch struct {
	MarkedSessionCount int `json:"marked_session_count"`
}

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

func marshalOptionalJSON[T any](v *T, fallback string) string {
	if v == nil {
		return fallback
	}
	return marshalJSONOrDefault(v, fallback)
}

func marshalJSONOrDefault(v any, fallback string) string {
	if v == nil {
		return fallback
	}
	raw, err := sonic.MarshalString(v)
	if err != nil {
		slog.Warn("bot: failed to marshal JSON field; falling back to default", "error", err)
		return fallback
	}
	return raw
}

func parseJSONStructWithDefaults[T any](raw string, defaults T) T {
	out := defaults
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		slog.Warn("bot: failed to unmarshal stored JSON config; using defaults", "error", err)
		return defaults
	}
	return out
}

func parseJSONStringSlice(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("bot: failed to unmarshal stored JSON string slice; using empty slice", "error", err)
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
