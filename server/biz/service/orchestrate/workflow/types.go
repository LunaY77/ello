// Package workflow implements scheduled (Cron/Interval), event-driven, manual,
// and one-shot (OnceWait) Workflow automation: strict schedule validation over
// robfig/cron/v3, Ello workflow safety guardrails, pure-argv precheck pipelines
// over mvdan.cc/sh/v3, trust-fenced prompt rendering, run output observability
// with secret redaction, atomic once-wait CAS claims, and a gopool-managed
// background scheduler.
package workflow

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// Run output persistence and preview rune limits.
const (
	// MaxWorkflowOutputSummaryRunes bounds persisted workflow_runs.output_summary
	// after SecretRedactor scrubbing, sliced strictly on UTF-8 rune boundaries.
	MaxWorkflowOutputSummaryRunes = 4000
	// MaxWorkflowOutputPreviewRunes bounds WorkflowRunView.output_preview in run
	// listings and single-run detail responses.
	MaxWorkflowOutputPreviewRunes = 200
)

// TriggerKind identifies how a workflow is triggered.
type TriggerKind string

// Canonical workflow trigger kinds.
const (
	WorkflowTriggerCron     TriggerKind = "cron"
	WorkflowTriggerInterval TriggerKind = "interval"
	WorkflowTriggerEvent    TriggerKind = "event"
	WorkflowTriggerManual   TriggerKind = "manual"
)

// OverlapPolicy controls concurrent runs of the same workflow.
type OverlapPolicy string

// Canonical workflow overlap policies.
const (
	WorkflowOverlapSkip     OverlapPolicy = "skip"
	WorkflowOverlapQueue    OverlapPolicy = "queue"
	WorkflowOverlapParallel OverlapPolicy = "parallel"
)

// DeliveryPolicy controls outbound summary delivery after a run.
type DeliveryPolicy string

// Canonical workflow delivery policies.
const (
	WorkflowDeliveryAlways     DeliveryPolicy = "always"
	WorkflowDeliveryOnNonEmpty DeliveryPolicy = "on_non_empty"
	WorkflowDeliveryOnAlert    DeliveryPolicy = "on_alert"
	WorkflowDeliveryNever      DeliveryPolicy = "never"
)

// LastStatus tracks the latest execution status on a workflow row.
type LastStatus string

// Canonical workflow last_status values.
const (
	WorkflowLastIdle            LastStatus = "idle"
	WorkflowLastRunning         LastStatus = "running"
	WorkflowLastCompleted       LastStatus = "completed"
	WorkflowLastFailed          LastStatus = "failed"
	WorkflowLastSkippedPrecheck LastStatus = "skipped_precheck"
)

// RunSource re-exports ports.WorkflowRunSource for workflow callers.
type RunSource = ports.WorkflowRunSource

// Canonical workflow run trigger sources.
const (
	WorkflowSourceSchedule = ports.WorkflowSourceSchedule
	WorkflowSourceManual   = ports.WorkflowSourceManual
	WorkflowSourceEvent    = ports.WorkflowSourceEvent
)

// RunStatus represents the lifecycle state of a workflow_runs row.
type RunStatus string

// Canonical workflow_runs status values.
const (
	WorkflowRunQueued          RunStatus = "queued"
	WorkflowRunPrechecking     RunStatus = "prechecking"
	WorkflowRunSkippedPrecheck RunStatus = "skipped_precheck"
	WorkflowRunRunning         RunStatus = "running"
	WorkflowRunCompleted       RunStatus = "completed"
	WorkflowRunFailed          RunStatus = "failed"
)

// DeliveryStatus records outbound summary delivery state.
type DeliveryStatus string

// Canonical workflow delivery statuses.
const (
	WorkflowDeliveryStatusPending DeliveryStatus = "pending"
	WorkflowDeliveryStatusSent    DeliveryStatus = "sent"
	WorkflowDeliveryStatusFailed  DeliveryStatus = "failed"
	WorkflowDeliveryStatusSkipped DeliveryStatus = "skipped"
)

// DeliveryReason records the deterministic reason outbound delivery was skipped
// or failed on a workflow run. Successful deliveries leave delivery_reason nil.
type DeliveryReason string

// Canonical workflow delivery skip/failure reasons.
const (
	DeliveryReasonNoTarget        DeliveryReason = "no_target"
	DeliveryReasonPolicyNever     DeliveryReason = "policy_never"
	DeliveryReasonEmptyOutput     DeliveryReason = "empty_output"
	DeliveryReasonNotAlert        DeliveryReason = "not_alert"
	DeliveryReasonPrecheckSkipped DeliveryReason = "precheck_skipped"
	DeliveryReasonRunFailed       DeliveryReason = "run_failed"
	DeliveryReasonDeliveryError   DeliveryReason = "delivery_error"
)

// TriggerDisposition reports whether a workflow trigger was queued or skipped.
type TriggerDisposition string

// Canonical trigger dispositions.
const (
	TriggerDispositionQueued         TriggerDisposition = "queued"
	TriggerDispositionSkippedOverlap TriggerDisposition = "skipped_overlap"
)

// EventTrustContext carries server-verified provenance and actor authorization
// metadata for an external event. It MUST ONLY be populated by trusted server
// verification layers (never unmarshaled from untrusted webhook payloads).
type EventTrustContext struct {
	ActorLevel string
	ActorID    string
	Source     string
	OccurredAt string
	Repo       string
	Subject    string
}

// View is the immutable read-only projection of a workflows row.
type View struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	BotID             string         `json:"bot_id"`
	ProjectID         *string        `json:"project_id,omitempty"`
	WorktreeID        *string        `json:"worktree_id,omitempty"`
	TriggerKind       TriggerKind    `json:"trigger_kind"`
	ScheduleExpr      *string        `json:"schedule_expr,omitempty"`
	Timezone          string         `json:"timezone"`
	OverlapPolicy     OverlapPolicy  `json:"overlap_policy"`
	PrecheckCmd       *string        `json:"precheck_cmd,omitempty"`
	PrecheckTimeoutS  int64          `json:"precheck_timeout_s"`
	Prompt            string         `json:"prompt"`
	DeliveryPolicy    DeliveryPolicy `json:"delivery_policy"`
	TargetConnectorID *string        `json:"target_connector_id,omitempty"`
	TargetPeerID      *string        `json:"target_peer_id,omitempty"`
	Enabled           bool           `json:"enabled"`
	NextFireAt        *string        `json:"next_fire_at,omitempty"`
	LastRunID         *string        `json:"last_run_id,omitempty"`
	LastRunAt         *string        `json:"last_run_at,omitempty"`
	LastStatus        LastStatus     `json:"last_status"`
	Revision          int64          `json:"revision"`
	CreatedAt         string         `json:"created_at"`
	UpdatedAt         string         `json:"updated_at"`
	Once              bool           `json:"once,omitempty"`
	DeadlineAt        *string        `json:"deadline_at,omitempty"`
	WorkItemID        *string        `json:"work_item_id,omitempty"`
}

// RunView is the immutable read-only projection of a workflow_runs row.
// ListWorkflowRuns populates OutputPreview while leaving OutputSummary nil;
// GetWorkflowRun populates both OutputPreview and the full redacted OutputSummary.
type RunView struct {
	ID             string          `json:"id"`
	WorkflowID     string          `json:"workflow_id"`
	SessionID      *string         `json:"session_id,omitempty"`
	RunID          *string         `json:"run_id,omitempty"`
	TriggerSource  RunSource       `json:"trigger_source"`
	Status         RunStatus       `json:"status"`
	PrecheckExit   *int64          `json:"precheck_exit,omitempty"`
	PrecheckOutput *string         `json:"precheck_output,omitempty"`
	DeliveryStatus *DeliveryStatus `json:"delivery_status,omitempty"`
	DeliveryReason *DeliveryReason `json:"delivery_reason,omitempty"`
	OutputPreview  *string         `json:"output_preview,omitempty"`
	OutputSummary  *string         `json:"output_summary,omitempty"`
	DurationMS     *int64          `json:"duration_ms,omitempty"`
	ErrorMessage   *string         `json:"error_message,omitempty"`
	StartedAt      string          `json:"started_at"`
	EndedAt        *string         `json:"ended_at,omitempty"`
}

// Page holds a cursor-paginated slice of View records.
type Page struct {
	Items      []View  `json:"items"`
	NextCursor *string `json:"next_cursor,omitempty"`
	HasMore    bool    `json:"has_more"`
}

// RunPage holds a cursor-paginated slice of RunView records.
type RunPage struct {
	Items      []RunView `json:"items"`
	NextCursor *string   `json:"next_cursor,omitempty"`
	HasMore    bool      `json:"has_more"`
}

// TriggerWorkflowResponse is returned by asynchronous workflow triggers (202).
type TriggerWorkflowResponse struct {
	WorkflowID          string             `json:"workflow_id"`
	WorkflowRunID       *string            `json:"workflow_run_id,omitempty"`
	SessionID           *string            `json:"session_id,omitempty"`
	Status              *RunStatus         `json:"status,omitempty"`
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

// CreateWorkflowInput captures parameters for creating a workflow definition.
type CreateWorkflowInput struct {
	Name              string
	BotID             string
	ProjectID         *string
	WorktreeID        *string
	TriggerKind       TriggerKind
	ScheduleExpr      *string
	Timezone          string
	OverlapPolicy     OverlapPolicy
	PrecheckCmd       *string
	PrecheckTimeoutS  int64
	Prompt            string
	DeliveryPolicy    DeliveryPolicy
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
	TriggerKind          *TriggerKind
	SetScheduleExpr      bool
	ScheduleExpr         *string
	Timezone             *string
	OverlapPolicy        *OverlapPolicy
	SetPrecheckCmd       bool
	PrecheckCmd          *string
	PrecheckTimeoutS     *int64
	Prompt               *string
	DeliveryPolicy       *DeliveryPolicy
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
	TriggerKind *TriggerKind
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
	Source         RunSource
	EventName      *string
	EventPayload   json.RawMessage
	EventTrust     *EventTrustContext
	OverridePrompt *string
	Traceparent    *string
	Tracestate     *string
}

// Outbox event patches for workflows and workflow runs.
type workflowCreatedPatch struct {
	Name        string `json:"name"`
	TriggerKind string `json:"trigger_kind"`
	Enabled     bool   `json:"enabled"`
}

type workflowUpdatedPatch struct {
	WorkflowID  string  `json:"workflow_id"`
	Name        string  `json:"name,omitempty"`
	TriggerKind string  `json:"trigger_kind,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
	LastStatus  string  `json:"last_status,omitempty"`
	LastRunID   *string `json:"last_run_id,omitempty"`
	LastRunAt   *string `json:"last_run_at,omitempty"`
	NextFireAt  *string `json:"next_fire_at,omitempty"`
}

type workflowDeletedPatch struct {
	WorkflowID string `json:"workflow_id"`
}

type workflowRunOutboxPatch struct {
	WorkflowID     string  `json:"workflow_id"`
	WorkflowRunID  string  `json:"workflow_run_id"`
	SessionID      *string `json:"session_id,omitempty"`
	RunID          *string `json:"run_id,omitempty"`
	TriggerSource  string  `json:"trigger_source,omitempty"`
	Status         string  `json:"status"`
	PrecheckExit   *int64  `json:"precheck_exit,omitempty"`
	DeliveryStatus *string `json:"delivery_status,omitempty"`
	DeliveryReason *string `json:"delivery_reason,omitempty"`
	DurationMS     *int64  `json:"duration_ms,omitempty"`
	ErrorMessage   *string `json:"error_message,omitempty"`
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

func isValidWorkflowTriggerKind(k TriggerKind) bool {
	switch k {
	case WorkflowTriggerCron, WorkflowTriggerInterval, WorkflowTriggerEvent, WorkflowTriggerManual:
		return true
	default:
		return false
	}
}

func isValidWorkflowOverlapPolicy(p OverlapPolicy) bool {
	switch p {
	case WorkflowOverlapSkip, WorkflowOverlapQueue, WorkflowOverlapParallel:
		return true
	default:
		return false
	}
}

func isValidWorkflowDeliveryPolicy(p DeliveryPolicy) bool {
	switch p {
	case WorkflowDeliveryAlways, WorkflowDeliveryOnNonEmpty, WorkflowDeliveryOnAlert, WorkflowDeliveryNever:
		return true
	default:
		return false
	}
}

func rowToWorkflowView(row *model.Workflow) View {
	return View{
		ID:                row.ID,
		Name:              row.Name,
		BotID:             row.BotID,
		ProjectID:         row.ProjectID,
		WorktreeID:        row.WorktreeID,
		TriggerKind:       TriggerKind(row.TriggerKind),
		ScheduleExpr:      row.ScheduleExpr,
		Timezone:          row.Timezone,
		OverlapPolicy:     OverlapPolicy(row.OverlapPolicy),
		PrecheckCmd:       row.PrecheckCmd,
		PrecheckTimeoutS:  row.PrecheckTimeoutS,
		Prompt:            row.Prompt,
		DeliveryPolicy:    DeliveryPolicy(row.DeliveryPolicy),
		TargetConnectorID: row.TargetConnectorID,
		TargetPeerID:      row.TargetPeerID,
		Enabled:           row.Enabled != 0,
		NextFireAt:        row.NextFireAt,
		LastRunID:         row.LastRunID,
		LastRunAt:         row.LastRunAt,
		LastStatus:        LastStatus(row.LastStatus),
		Revision:          row.Revision,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
		Once:              row.Once != 0,
		DeadlineAt:        row.DeadlineAt,
		WorkItemID:        row.WorkItemID,
	}
}

func rowToWorkflowRunView(row *model.WorkflowRun, includeSummary bool) RunView {
	var deliv *DeliveryStatus
	if row.DeliveryStatus != nil {
		d := DeliveryStatus(*row.DeliveryStatus)
		deliv = &d
	}
	var reason *DeliveryReason
	if row.DeliveryReason != nil && strings.TrimSpace(*row.DeliveryReason) != "" {
		r := DeliveryReason(*row.DeliveryReason)
		reason = &r
	}
	var preview *string
	var summary *string
	if row.OutputSummary != nil && *row.OutputSummary != "" {
		p := eventbus.TruncateRunesPreservingPlaceholder(
			*row.OutputSummary,
			MaxWorkflowOutputPreviewRunes,
			eventbus.DefaultReplacement,
		)
		preview = &p
		if includeSummary {
			s := *row.OutputSummary
			summary = &s
		}
	}
	return RunView{
		ID:             row.ID,
		WorkflowID:     row.WorkflowID,
		SessionID:      row.SessionID,
		RunID:          row.RunID,
		TriggerSource:  RunSource(row.TriggerSource),
		Status:         RunStatus(row.Status),
		PrecheckExit:   row.PrecheckExit,
		PrecheckOutput: row.PrecheckOutput,
		DeliveryStatus: deliv,
		DeliveryReason: reason,
		OutputPreview:  preview,
		OutputSummary:  summary,
		DurationMS:     row.DurationMS,
		ErrorMessage:   row.ErrorMessage,
		StartedAt:      row.StartedAt,
		EndedAt:        row.EndedAt,
	}
}
