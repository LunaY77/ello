package orchestrate

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// WorkflowTriggerKind identifies how a workflow is triggered.
type WorkflowTriggerKind string

// Canonical workflow trigger kinds.
const (
	WorkflowTriggerCron     WorkflowTriggerKind = "cron"
	WorkflowTriggerInterval WorkflowTriggerKind = "interval"
	WorkflowTriggerEvent    WorkflowTriggerKind = "event"
	WorkflowTriggerManual   WorkflowTriggerKind = "manual"
)

// WorkflowOverlapPolicy controls concurrent runs of the same workflow.
type WorkflowOverlapPolicy string

// Canonical workflow overlap policies.
const (
	WorkflowOverlapSkip     WorkflowOverlapPolicy = "skip"
	WorkflowOverlapQueue    WorkflowOverlapPolicy = "queue"
	WorkflowOverlapParallel WorkflowOverlapPolicy = "parallel"
)

// WorkflowDeliveryPolicy controls outbound summary delivery after a run.
type WorkflowDeliveryPolicy string

// Canonical workflow delivery policies.
const (
	WorkflowDeliveryAlways     WorkflowDeliveryPolicy = "always"
	WorkflowDeliveryOnNonEmpty WorkflowDeliveryPolicy = "on_non_empty"
	WorkflowDeliveryOnAlert    WorkflowDeliveryPolicy = "on_alert"
	WorkflowDeliveryNever      WorkflowDeliveryPolicy = "never"
)

// WorkflowLastStatus tracks the latest execution status on a workflow row.
type WorkflowLastStatus string

// Canonical workflow last_status values.
const (
	WorkflowLastIdle            WorkflowLastStatus = "idle"
	WorkflowLastRunning         WorkflowLastStatus = "running"
	WorkflowLastCompleted       WorkflowLastStatus = "completed"
	WorkflowLastFailed          WorkflowLastStatus = "failed"
	WorkflowLastSkippedPrecheck WorkflowLastStatus = "skipped_precheck"
)

// WorkflowRunSource identifies what initiated a workflow_runs row.
type WorkflowRunSource string

// Canonical workflow run trigger sources.
const (
	WorkflowSourceSchedule WorkflowRunSource = "schedule"
	WorkflowSourceManual   WorkflowRunSource = "manual"
	WorkflowSourceEvent    WorkflowRunSource = "event"
)

// WorkflowRunStatus represents the lifecycle state of a workflow_runs row.
type WorkflowRunStatus string

// Canonical workflow_runs status values.
const (
	WorkflowRunQueued          WorkflowRunStatus = "queued"
	WorkflowRunPrechecking     WorkflowRunStatus = "prechecking"
	WorkflowRunSkippedPrecheck WorkflowRunStatus = "skipped_precheck"
	WorkflowRunRunning         WorkflowRunStatus = "running"
	WorkflowRunCompleted       WorkflowRunStatus = "completed"
	WorkflowRunFailed          WorkflowRunStatus = "failed"
)

// WorkflowDeliveryStatus records outbound summary delivery state.
type WorkflowDeliveryStatus string

// Canonical workflow delivery statuses.
const (
	WorkflowDeliveryStatusPending WorkflowDeliveryStatus = "pending"
	WorkflowDeliveryStatusSent    WorkflowDeliveryStatus = "sent"
	WorkflowDeliveryStatusFailed  WorkflowDeliveryStatus = "failed"
	WorkflowDeliveryStatusSkipped WorkflowDeliveryStatus = "skipped"
)

// OnceWaitState represents the lifecycle state of a once_waits row.
type OnceWaitState string

// Canonical once_waits states.
const (
	OnceWaitArmed     OnceWaitState = "armed"
	OnceWaitFired     OnceWaitState = "fired"
	OnceWaitExpired   OnceWaitState = "expired"
	OnceWaitCancelled OnceWaitState = "cancelled"
)

// TriggerDisposition reports whether a workflow trigger was queued or skipped.
type TriggerDisposition string

// Canonical trigger dispositions.
const (
	TriggerDispositionQueued         TriggerDisposition = "queued"
	TriggerDispositionSkippedOverlap TriggerDisposition = "skipped_overlap"
)

// WorkflowView is the immutable read-only projection of a workflows row.
type WorkflowView struct {
	ID                string                 `json:"id"`
	Name              string                 `json:"name"`
	BotID             string                 `json:"bot_id"`
	ProjectID         *string                `json:"project_id,omitempty"`
	WorktreeID        *string                `json:"worktree_id,omitempty"`
	TriggerKind       WorkflowTriggerKind    `json:"trigger_kind"`
	ScheduleExpr      *string                `json:"schedule_expr,omitempty"`
	Timezone          string                 `json:"timezone"`
	OverlapPolicy     WorkflowOverlapPolicy  `json:"overlap_policy"`
	PrecheckCmd       *string                `json:"precheck_cmd,omitempty"`
	PrecheckTimeoutS  int64                  `json:"precheck_timeout_s"`
	Prompt            string                 `json:"prompt"`
	DeliveryPolicy    WorkflowDeliveryPolicy `json:"delivery_policy"`
	TargetConnectorID *string                `json:"target_connector_id,omitempty"`
	TargetPeerID      *string                `json:"target_peer_id,omitempty"`
	Enabled           bool                   `json:"enabled"`
	NextFireAt        *string                `json:"next_fire_at,omitempty"`
	LastRunID         *string                `json:"last_run_id,omitempty"`
	LastStatus        WorkflowLastStatus     `json:"last_status"`
	Revision          int64                  `json:"revision"`
	CreatedAt         string                 `json:"created_at"`
	UpdatedAt         string                 `json:"updated_at"`
	Once              bool                   `json:"once,omitempty"`
	DeadlineAt        *string                `json:"deadline_at,omitempty"`
	WorkItemID        *string                `json:"work_item_id,omitempty"`
}

// WorkflowRunView is the immutable read-only projection of a workflow_runs row.
type WorkflowRunView struct {
	ID             string                  `json:"id"`
	WorkflowID     string                  `json:"workflow_id"`
	SessionID      *string                 `json:"session_id,omitempty"`
	RunID          *string                 `json:"run_id,omitempty"`
	TriggerSource  WorkflowRunSource       `json:"trigger_source"`
	Status         WorkflowRunStatus       `json:"status"`
	PrecheckExit   *int64                  `json:"precheck_exit,omitempty"`
	PrecheckOutput *string                 `json:"precheck_output,omitempty"`
	DeliveryStatus *WorkflowDeliveryStatus `json:"delivery_status,omitempty"`
	DurationMS     *int64                  `json:"duration_ms,omitempty"`
	ErrorMessage   *string                 `json:"error_message,omitempty"`
	StartedAt      string                  `json:"started_at"`
	EndedAt        *string                 `json:"ended_at,omitempty"`
}

// WorkflowPage holds a cursor-paginated slice of WorkflowView records.
type WorkflowPage struct {
	Items      []WorkflowView `json:"items"`
	NextCursor *string        `json:"next_cursor,omitempty"`
	HasMore    bool           `json:"has_more"`
}

// WorkflowRunPage holds a cursor-paginated slice of WorkflowRunView records.
type WorkflowRunPage struct {
	Items      []WorkflowRunView `json:"items"`
	NextCursor *string           `json:"next_cursor,omitempty"`
	HasMore    bool              `json:"has_more"`
}

// TriggerWorkflowResponse is returned by asynchronous workflow triggers (202).
type TriggerWorkflowResponse struct {
	WorkflowID          string             `json:"workflow_id"`
	WorkflowRunID       *string            `json:"workflow_run_id,omitempty"`
	SessionID           *string            `json:"session_id,omitempty"`
	Status              *WorkflowRunStatus `json:"status,omitempty"`
	Accepted            bool               `json:"accepted"`
	Disposition         TriggerDisposition `json:"disposition"`
	ActiveWorkflowRunID *string            `json:"active_workflow_run_id,omitempty"`
}

// TriggerEventResponse summarizes all event workflows matched by an event name.
type TriggerEventResponse struct {
	EventName    string                    `json:"event_name"`
	MatchedCount int                       `json:"matched_count"`
	Triggered    []TriggerWorkflowResponse `json:"triggered"`
}

// OnceWaitView is the immutable read-only projection of a once_waits row.
type OnceWaitView struct {
	ID             string          `json:"id"`
	OwnerBotID     string          `json:"owner_bot_id"`
	OwnerSessionID *string         `json:"owner_session_id,omitempty"`
	WorkItemID     *string         `json:"work_item_id,omitempty"`
	EventType      string          `json:"event_type"`
	EventFilter    json.RawMessage `json:"event_filter"`
	Prompt         string          `json:"prompt"`
	DeadlineAt     string          `json:"deadline_at"`
	State          OnceWaitState   `json:"state"`
	Outcome        json.RawMessage `json:"outcome,omitempty"`
	CreatedAt      string          `json:"created_at"`
	ConsumedAt     *string         `json:"consumed_at,omitempty"`
}

// CreateWorkflowInput captures parameters for creating a workflow definition.
type CreateWorkflowInput struct {
	Name              string
	BotID             string
	ProjectID         *string
	WorktreeID        *string
	TriggerKind       WorkflowTriggerKind
	ScheduleExpr      *string
	Timezone          string
	OverlapPolicy     WorkflowOverlapPolicy
	PrecheckCmd       *string
	PrecheckTimeoutS  int64
	Prompt            string
	DeliveryPolicy    WorkflowDeliveryPolicy
	TargetConnectorID *string
	TargetPeerID      *string
	Enabled           *bool
	EventFilter       json.RawMessage
	Once              bool
	DeadlineAt        *string
	WorkItemID        *string
}

// UpdateWorkflowInput captures optimistic-locked partial workflow updates.
// Explicit Set* flags distinguish omitted PATCH keys from explicit JSON null.
type UpdateWorkflowInput struct {
	ExpectedRevision     int64
	Name                 *string
	SetProjectID         bool
	ProjectID            *string
	SetWorktreeID        bool
	WorktreeID           *string
	TriggerKind          *WorkflowTriggerKind
	SetScheduleExpr      bool
	ScheduleExpr         *string
	Timezone             *string
	OverlapPolicy        *WorkflowOverlapPolicy
	SetPrecheckCmd       bool
	PrecheckCmd          *string
	PrecheckTimeoutS     *int64
	Prompt               *string
	DeliveryPolicy       *WorkflowDeliveryPolicy
	SetTargetConnectorID bool
	TargetConnectorID    *string
	SetTargetPeerID      bool
	TargetPeerID         *string
	Enabled              *bool
}

// ListWorkflowsOptions configures cursor-paginated workflow listing.
type ListWorkflowsOptions struct {
	BotID       *string
	EnabledOnly bool
	TriggerKind *WorkflowTriggerKind
	Cursor      string
	Limit       int
}

// ListWorkflowRunsOptions configures cursor-paginated run history listing.
type ListWorkflowRunsOptions struct {
	Cursor string
	Limit  int
}

// TriggerWorkflowInput captures parameters for triggering a single workflow.
type TriggerWorkflowInput struct {
	Source         WorkflowRunSource
	EventName      *string
	EventPayload   json.RawMessage
	OverridePrompt *string
	Traceparent    *string
	Tracestate     *string
}

// CreateOnceWaitInput captures parameters for arming a one-shot event/deadline wait.
type CreateOnceWaitInput struct {
	OwnerBotID     string
	OwnerSessionID *string
	WorkItemID     *string
	EventType      string
	EventFilter    json.RawMessage
	Prompt         string
	DeadlineAt     string
}

// EncodePairCursor encodes a (timestamp, id) keyset pagination pair using
// standard URL-safe base64.
func EncodePairCursor(ts, entityID string) string {
	return base64.URLEncoding.EncodeToString([]byte(ts + "|" + entityID))
}

// DecodePairCursor decodes a URL-safe base64 keyset cursor into (ts, id),
// returning 400 WORKFLOW_INVALID_CURSOR when malformed or tampered.
func DecodePairCursor(cursor string) (ts, entityID string, hasCursor bool, err error) {
	if cursor == "" {
		return "", "", false, nil
	}
	raw, decErr := base64.URLEncoding.DecodeString(cursor)
	if decErr != nil {
		return "", "", false, errno.WorkflowInvalidCursor.WithMessage("Invalid pagination cursor.")
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false, errno.WorkflowInvalidCursor.WithMessage("Invalid pagination cursor.")
	}
	return parts[0], parts[1], true, nil
}

func isValidWorkflowTriggerKind(k WorkflowTriggerKind) bool {
	switch k {
	case WorkflowTriggerCron, WorkflowTriggerInterval, WorkflowTriggerEvent, WorkflowTriggerManual:
		return true
	default:
		return false
	}
}

func isValidWorkflowOverlapPolicy(p WorkflowOverlapPolicy) bool {
	switch p {
	case WorkflowOverlapSkip, WorkflowOverlapQueue, WorkflowOverlapParallel:
		return true
	default:
		return false
	}
}

func isValidWorkflowDeliveryPolicy(p WorkflowDeliveryPolicy) bool {
	switch p {
	case WorkflowDeliveryAlways, WorkflowDeliveryOnNonEmpty, WorkflowDeliveryOnAlert, WorkflowDeliveryNever:
		return true
	default:
		return false
	}
}

func rowToWorkflowView(row *model.Workflow) WorkflowView {
	return WorkflowView{
		ID:                row.ID,
		Name:              row.Name,
		BotID:             row.BotID,
		ProjectID:         row.ProjectID,
		WorktreeID:        row.WorktreeID,
		TriggerKind:       WorkflowTriggerKind(row.TriggerKind),
		ScheduleExpr:      row.ScheduleExpr,
		Timezone:          row.Timezone,
		OverlapPolicy:     WorkflowOverlapPolicy(row.OverlapPolicy),
		PrecheckCmd:       row.PrecheckCmd,
		PrecheckTimeoutS:  row.PrecheckTimeoutS,
		Prompt:            row.Prompt,
		DeliveryPolicy:    WorkflowDeliveryPolicy(row.DeliveryPolicy),
		TargetConnectorID: row.TargetConnectorID,
		TargetPeerID:      row.TargetPeerID,
		Enabled:           row.Enabled != 0,
		NextFireAt:        row.NextFireAt,
		LastRunID:         row.LastRunID,
		LastStatus:        WorkflowLastStatus(row.LastStatus),
		Revision:          row.Revision,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
		Once:              row.Once != 0,
		DeadlineAt:        row.DeadlineAt,
		WorkItemID:        row.WorkItemID,
	}
}

func rowToWorkflowRunView(row *model.WorkflowRun) WorkflowRunView {
	var deliv *WorkflowDeliveryStatus
	if row.DeliveryStatus != nil {
		d := WorkflowDeliveryStatus(*row.DeliveryStatus)
		deliv = &d
	}
	return WorkflowRunView{
		ID:             row.ID,
		WorkflowID:     row.WorkflowID,
		SessionID:      row.SessionID,
		RunID:          row.RunID,
		TriggerSource:  WorkflowRunSource(row.TriggerSource),
		Status:         WorkflowRunStatus(row.Status),
		PrecheckExit:   row.PrecheckExit,
		PrecheckOutput: row.PrecheckOutput,
		DeliveryStatus: deliv,
		DurationMS:     row.DurationMS,
		ErrorMessage:   row.ErrorMessage,
		StartedAt:      row.StartedAt,
		EndedAt:        row.EndedAt,
	}
}

func rowToOnceWaitView(row *model.OnceWait) OnceWaitView {
	return OnceWaitView{
		ID:             row.ID,
		OwnerBotID:     row.OwnerBotID,
		OwnerSessionID: row.OwnerSessionID,
		WorkItemID:     row.WorkItemID,
		EventType:      row.EventType,
		EventFilter:    parseStoredJSONObject(row.EventFilterJSON),
		Prompt:         row.Prompt,
		DeadlineAt:     row.DeadlineAt,
		State:          OnceWaitState(row.State),
		Outcome:        parseOptionalStoredJSONObject(row.OutcomeJSON),
		CreatedAt:      row.CreatedAt,
		ConsumedAt:     row.ConsumedAt,
	}
}
