// Package swarm implements Ello's universal thin Delegate and Swarm task
// orchestration engine:
//   - All targets are Bots (`--to bot:<name>`) with 100% optional Git worktree
//     isolation (`worktree_mode=none` by default for non-Git tasks).
//   - Atomic single-writer `active_dispatch_id` fencing rejects stale or
//     superseded workers with `409 STALE_DISPATCH`.
//   - Session-level harness, model, and thinking effort overrides persist only
//     on `sessions` after validating against the owner's configured model pool,
//     never modifying the target Bot's global defaults.
//   - Three-tier `Followup` session continuation (live reuse -> dormant resume
//     -> fresh session with top-injected handoff summary) alongside explicit
//     `--fresh` blank sessions.
//   - Strong cancellation that confirms subprocess termination via
//     `RunCancelPort` before releasing worktree leases and propagates
//     `STOP_UNKNOWN` instead of swallowing failures into 200 OK.
//   - Single-transaction integration with persistent `event_waits` so early
//     settlement atomically voids deadline alarms with zero double-wake.
package swarm

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Swarm-specific structured domain errors returned across control-plane routes.
var (
	// ErrTaskAlreadyTerminal is returned (HTTP 409) when attempting to report
	// progress or complete a task that has already reached a terminal state.
	ErrTaskAlreadyTerminal = errno.Conflict.
		WithMessage("Delegation task is already in a terminal state.").
		WithDetails(map[string]string{"reason": "task_already_terminal"}).
		WithDiagnosis(errno.CategoryConflict, errno.StageService, "task_already_terminal")
)

// TaskStatus represents the persisted lifecycle state of a delegation_tasks row.
type TaskStatus string

// Canonical delegation_tasks status values.
const (
	SwarmTaskPending   TaskStatus = "pending"
	SwarmTaskRunning   TaskStatus = "running"
	SwarmTaskBlocked   TaskStatus = "blocked"
	SwarmTaskCompleted TaskStatus = "completed"
	SwarmTaskFailed    TaskStatus = "failed"
	SwarmTaskCancelled TaskStatus = "cancelled"
)

// DispatchStatus represents the lifecycle state of a delegation_dispatches row.
type DispatchStatus string

// Canonical delegation_dispatches status values.
const (
	SwarmDispatchPending   DispatchStatus = "pending"
	SwarmDispatchRunning   DispatchStatus = "running"
	SwarmDispatchCompleted DispatchStatus = "completed"
	SwarmDispatchFailed    DispatchStatus = "failed"
	SwarmDispatchStale     DispatchStatus = "stale"
	SwarmDispatchCancelled DispatchStatus = "cancelled"
)

// WorktreeMode controls how a delegated task binds to a Git worktree.
type WorktreeMode string

// Supported delegation worktree modes. WorktreeModeNone is the default when no
// worktree is requested so non-Git tasks run directly in the Bot workspace.
const (
	WorktreeModeNone                   WorktreeMode = "none"
	WorktreeModeNewChild               WorktreeMode = "new_child"
	WorktreeModeExistingSharedReadonly WorktreeMode = "existing_shared_readonly"
	WorktreeModeExistingExclusive      WorktreeMode = "existing_exclusive"
)

// SessionReuseMode reports how Followup resolved the worker's target session.
type SessionReuseMode string

// Canonical Followup session continuation modes.
const (
	SessionReuseLive             SessionReuseMode = "live_reuse"
	SessionReuseResumed          SessionReuseMode = "resumed"
	SessionReuseFreshWithHandoff SessionReuseMode = "fresh_with_handoff"
	SessionReuseFreshBlank       SessionReuseMode = "fresh_blank"
)

// Delegation safety limits and canonical recovery diagnostics.
const (
	NestedWorkerMaxDepth = 4
	DefaultMaxAttempts   = 3
	MaxTaskAttempts      = 10

	// OrphanTaskFailureSummary is recorded on running tasks whose underlying
	// worker run terminated unexpectedly across a restart or process exit.
	OrphanTaskFailureSummary = "Worker run terminated unexpectedly (server restart or process exit); use 'ello delegate followup' to resume."
)

// ArtifactHandle records an optional verifiable output pointer (commit SHA, PR
// URL, file path, command output, or URL) reported on task completion.
type ArtifactHandle struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Label string `json:"label,omitempty"`
}

// PendingApprovalSummary describes a pending user approval blocking a session.
type PendingApprovalSummary = ports.PendingApprovalSummary

// CoordinatorWakeView summarizes the delivery state of the coordinator
// notification for a task's active dispatch.
type CoordinatorWakeView struct {
	MessageID   *string `json:"message_id,omitempty"`
	State       string  `json:"state"`
	QueuedAt    *string `json:"queued_at"`
	DeliveredAt *string `json:"delivered_at"`
}

// TaskView is the redacted read-only projection of a delegation_tasks record.
type TaskView struct {
	ID                   string                   `json:"id"`
	SwarmID              string                   `json:"swarm_id"`
	CoordinatorSessionID string                   `json:"coordinator_session_id"`
	OriginBotID          *string                  `json:"origin_bot_id,omitempty"`
	OriginBotName        *string                  `json:"origin_bot_name,omitempty"`
	WorkItemID           *string                  `json:"work_item_id,omitempty"`
	Title                string                   `json:"title"`
	Spec                 json.RawMessage          `json:"spec"`
	Status               TaskStatus               `json:"status"`
	ActiveDispatchID     *string                  `json:"active_dispatch_id,omitempty"`
	AssignedBotID        *string                  `json:"assigned_bot_id,omitempty"`
	AssignedBotName      *string                  `json:"assigned_bot_name,omitempty"`
	AssignedSessionID    *string                  `json:"assigned_session_id,omitempty"`
	WorktreeID           *string                  `json:"worktree_id,omitempty"`
	WorktreeBranch       *string                  `json:"worktree_branch,omitempty"`
	Result               json.RawMessage          `json:"result,omitempty"`
	ProgressSummary      *string                  `json:"progress_summary,omitempty"`
	Revision             int64                    `json:"revision"`
	CreatedAt            string                   `json:"created_at"`
	UpdatedAt            string                   `json:"updated_at"`
	WaitingForUser       bool                     `json:"waiting_for_user"`
	PendingApprovalCount int                      `json:"pending_approval_count"`
	PendingApprovals     []PendingApprovalSummary `json:"pending_approvals,omitempty"`
	ActiveRunStatus      *string                  `json:"active_run_status,omitempty"`
	LastProgressAt       *string                  `json:"last_progress_at,omitempty"`
	CoordinatorWake      *CoordinatorWakeView     `json:"coordinator_wake,omitempty"`
	PeerID               *string                  `json:"peer_id,omitempty"`
	PeerName             *string                  `json:"peer_name,omitempty"`
	Freshness            *string                  `json:"freshness,omitempty"`
	StopOwed             bool                     `json:"stop_owed,omitempty"`
	ReconnectDeadlineAt  *string                  `json:"reconnect_deadline_at,omitempty"`
}

// DispatchView is the read-only projection of a delegation_dispatches record.
type DispatchView struct {
	ID           string         `json:"id"`
	TaskID       string         `json:"task_id"`
	RunID        *string        `json:"run_id,omitempty"`
	SessionID    string         `json:"session_id"`
	BotID        string         `json:"bot_id"`
	Attempt      int64          `json:"attempt"`
	Status       DispatchStatus `json:"status"`
	ProgressNote *string        `json:"progress_note,omitempty"`
	Traceparent  *string        `json:"traceparent,omitempty"`
	Tracestate   *string        `json:"tracestate,omitempty"`
	StartedAt    string         `json:"started_at"`
	EndedAt      *string        `json:"ended_at,omitempty"`
}

// SpawnSpec defines a single delegation task assignment.
type SpawnSpec struct {
	To             string
	Title          string
	Spec           json.RawMessage
	WorktreeID     *string
	WorktreeMode   WorktreeMode
	WorkItemID     *string
	HarnessID      *string
	Model          *string
	ThinkingEffort *string
	MaxAttempts    int64
}

// SpawnTaskInput captures parameters for starting a single delegation task.
type SpawnTaskInput struct {
	CoordinatorSessionID string
	CoordinatorBotID     string
	SwarmID              *string
	Spec                 SpawnSpec
	Depth                int64
	WaitTimeout          time.Duration
	WaitNote             *string
	Traceparent          *string
	Tracestate           *string
	DispatchRun          bool
	// OnPersistedTx runs inside the same WriteTx that persists the task and
	// dispatch, before any scheduler Run is started.
	OnPersistedTx func(ctx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error
}

// SpawnBatchInput captures parameters for starting a batch of delegation tasks.
type SpawnBatchInput struct {
	CoordinatorSessionID string
	CoordinatorBotID     string
	SwarmID              *string
	Items                []SpawnSpec
	WaitTimeout          time.Duration
	WaitNote             *string
	Traceparent          *string
	Tracestate           *string
	DispatchRun          bool
}

// SpawnResult summarizes a started or followed-up task and its dispatch.
type SpawnResult struct {
	Task                TaskView                   `json:"task"`
	Dispatch            DispatchView               `json:"dispatch"`
	Target              routing.ResolvedPeerTarget `json:"target"`
	WokeRunID           *string                    `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                    `json:"delivery_disposition,omitempty"`
	SessionReuseMode    SessionReuseMode           `json:"session_reuse_mode,omitempty"`
	EventWaitID         *string                    `json:"event_wait_id,omitempty"`
}

// FollowupTaskInput captures parameters for continuing a delegated task on its
// original session (live -> resumed -> fresh_with_handoff) or starting a clean
// blank session when Fresh is true or reassigning to another Bot.
type FollowupTaskInput struct {
	TaskID          string
	To              string
	CallerSessionID string
	CallerBotID     string
	ExpectedSwarmID *string
	Instruction     *string
	Fresh           bool
	WorktreeID      *string
	HarnessID       *string
	Model           *string
	ThinkingEffort  *string
	WaitTimeout     time.Duration
	WaitNote        *string
	Traceparent     *string
	Tracestate      *string
	DispatchRun     bool
	// OnPersistedTx runs inside the same WriteTx that persists the followup
	// dispatch, before any scheduler Run is started.
	OnPersistedTx func(ctx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error
}

// ReassignTaskInput captures parameters for reassigning a task (compatibility
// entry delegating to Followup).
type ReassignTaskInput struct {
	TaskID          string
	To              string
	CallerSessionID string
	CallerBotID     string
	ExpectedSwarmID *string
	WorktreeID      *string
	Reason          *string
	Fresh           bool
	HarnessID       *string
	Model           *string
	ThinkingEffort  *string
	WaitTimeout     time.Duration
	WaitNote        *string
	Traceparent     *string
	Tracestate      *string
	DispatchRun     bool
}

// CompleteTaskInput captures parameters for fenced worker progress or terminal
// completion reporting.
type CompleteTaskInput struct {
	TaskID           string
	DispatchID       string
	Status           TaskStatus
	CallerSessionID  string
	CallerBotID      string
	CallerDispatchID *string
	Result           json.RawMessage
	Summary          *string
	Artifacts        []ArtifactHandle
	ExpectedSwarmID  *string
}

// CompleteTaskResult returns the updated task and dispatch views.
type CompleteTaskResult struct {
	Task     TaskView     `json:"task"`
	Dispatch DispatchView `json:"dispatch"`
}

// CancelTaskInput captures parameters for cancelling a delegation task and
// stopping its worker run.
type CancelTaskInput struct {
	TaskID           string
	CallerSessionID  string
	CallerBotID      string
	CallerDispatchID *string
	ExpectedSwarmID  *string
	Reason           *string
}

// CancelTaskResult reports the cancellation outcome and whether an active or
// queued worker run was stopped.
type CancelTaskResult struct {
	TaskID       string        `json:"task_id"`
	DispatchID   *string       `json:"dispatch_id,omitempty"`
	Status       TaskStatus    `json:"status"`
	RunCancelled bool          `json:"run_cancelled"`
	Reason       *string       `json:"reason,omitempty"`
	Task         TaskView      `json:"task"`
	Dispatch     *DispatchView `json:"dispatch,omitempty"`
}

// StatusInput captures query parameters for Service.Status.
type StatusInput struct {
	SwarmID         *string
	TaskID          *string
	CallerSessionID string
	CallerBotID     string
	ExpectedSwarmID *string
	Status          *TaskStatus
	Limit           int
}

// StatusSnapshot summarizes tasks, dispatches, and status counts.
type StatusSnapshot struct {
	SwarmID        string         `json:"swarm_id"`
	Tasks          []TaskView     `json:"tasks"`
	Dispatches     []DispatchView `json:"dispatches"`
	CountsByStatus map[string]int `json:"counts_by_status"`
}

// ListSwarmTasksInput configures paginated read-only task listing.
type ListSwarmTasksInput struct {
	SwarmID string
	Status  *TaskStatus
	Cursor  string
	Limit   int
}

// TaskListResponse is the paginated response for GET /v1/swarms/:swarm_id/tasks.
type TaskListResponse struct {
	Items      []TaskView `json:"items"`
	NextCursor *string    `json:"next_cursor,omitempty"`
	HasMore    bool       `json:"has_more"`
}

var terminalTaskStatuses = map[TaskStatus]struct{}{
	SwarmTaskCompleted: {},
	SwarmTaskFailed:    {},
	SwarmTaskCancelled: {},
}

func isTerminalSwarmTaskStatus(st TaskStatus) bool {
	_, ok := terminalTaskStatuses[st]
	return ok
}

func isLegalSwarmTaskTransition(from, to TaskStatus) bool {
	if from == to {
		return true
	}
	if isTerminalSwarmTaskStatus(from) {
		return false
	}
	switch to {
	case SwarmTaskRunning, SwarmTaskBlocked, SwarmTaskCompleted, SwarmTaskFailed, SwarmTaskCancelled:
		return true
	default:
		return false
	}
}

func isValidWorktreeMode(mode WorktreeMode) bool {
	switch mode {
	case "", WorktreeModeNone, WorktreeModeNewChild, WorktreeModeExistingExclusive, WorktreeModeExistingSharedReadonly:
		return true
	default:
		return false
	}
}

type swarmTaskCreatedPatch struct {
	Status           string `json:"status"`
	ActiveDispatchID string `json:"active_dispatch_id"`
	Title            string `json:"title"`
}

type swarmTaskUpdatedPatch struct {
	Status            string  `json:"status"`
	ActiveDispatchID  *string `json:"active_dispatch_id,omitempty"`
	AssignedBotID     *string `json:"assigned_bot_id,omitempty"`
	AssignedSessionID *string `json:"assigned_session_id,omitempty"`
}

type swarmDispatchPatch struct {
	TaskID  string `json:"task_id"`
	Attempt int64  `json:"attempt,omitempty"`
	Status  string `json:"status"`
}

type botMessageOutboxPatch struct {
	Kind     string  `json:"kind,omitempty"`
	Status   string  `json:"status"`
	QueuedAt *string `json:"queued_at,omitempty"`
}

type linkedWorkItemSyncPatch struct {
	Status      string  `json:"status"`
	Title       string  `json:"title"`
	SwarmTaskID *string `json:"swarm_task_id,omitempty"`
}

type taskRuntimeDiagnostics struct {
	waitingForUser       bool
	pendingApprovalCount int
	pendingApprovals     []PendingApprovalSummary
	activeRunStatus      *string
	lastProgressAt       *string
}

type taskHydrationMaps struct {
	sessionBotIDs         map[string]string
	botNames              map[string]string
	worktreeBranches      map[string]string
	dispatchProgressNotes map[string]string
	dispatchRunStatus     map[string]string
	queuedDispatchIDs     map[string]bool
	activeRunStatus       map[string]string
	queuedSessionIDs      map[string]bool
	pendingApprovalCounts map[string]int
	pendingApprovals      map[string][]PendingApprovalSummary
	sessionLastActivity   map[string]string
	coordinatorWakes      map[string]*CoordinatorWakeView
	peerLinks             map[string]*model.PeerLink
	peerNames             map[string]string
}

func (m taskHydrationMaps) resolve(row *model.DelegationTask) (originBotID, originName, assignedName, wtBranch *string) {
	if row.OriginBotID != nil {
		originBotID = row.OriginBotID
	} else if bid, ok := m.sessionBotIDs[row.CoordinatorSessionID]; ok {
		b := bid
		originBotID = &b
	}
	if originBotID != nil {
		if name, ok := m.botNames[*originBotID]; ok {
			n := name
			originName = &n
		}
	}
	if row.AssignedBotID != nil {
		if name, ok := m.botNames[*row.AssignedBotID]; ok {
			n := name
			assignedName = &n
		}
	}
	if row.WorktreeID != nil {
		if br, ok := m.worktreeBranches[*row.WorktreeID]; ok && br != "" {
			b := br
			wtBranch = &b
		}
	}
	return originBotID, originName, assignedName, wtBranch
}

func (m taskHydrationMaps) resolveRuntime(row *model.DelegationTask) taskRuntimeDiagnostics {
	var diag taskRuntimeDiagnostics
	lastTS := row.UpdatedAt
	isTerminal := isTerminalSwarmTaskStatus(TaskStatus(row.Status))

	if !isTerminal {
		if row.ActiveDispatchID != nil && *row.ActiveDispatchID != "" {
			dispID := *row.ActiveDispatchID
			if st, ok := m.dispatchRunStatus[dispID]; ok && st != "" {
				stCopy := st
				diag.activeRunStatus = &stCopy
			} else if m.queuedDispatchIDs[dispID] {
				q := "queued"
				diag.activeRunStatus = &q
			}
		}
		if diag.activeRunStatus == nil && row.AssignedSessionID != nil && *row.AssignedSessionID != "" {
			sid := *row.AssignedSessionID
			if st, ok := m.activeRunStatus[sid]; ok && st != "" {
				stCopy := st
				diag.activeRunStatus = &stCopy
			} else if m.queuedSessionIDs[sid] {
				q := "queued"
				diag.activeRunStatus = &q
			}
		}
	}

	if row.AssignedSessionID != nil && *row.AssignedSessionID != "" {
		sid := *row.AssignedSessionID
		if !isTerminal {
			if cnt := m.pendingApprovalCounts[sid]; cnt > 0 {
				diag.pendingApprovalCount = cnt
				diag.pendingApprovals = m.pendingApprovals[sid]
			}
		}
		if sessTS := m.sessionLastActivity[sid]; sessTS > lastTS {
			lastTS = sessTS
		}
	}
	diag.waitingForUser = !isTerminal && (diag.pendingApprovalCount > 0 || (diag.activeRunStatus != nil && *diag.activeRunStatus == "waiting_for_user"))
	if lastTS != "" {
		tsCopy := lastTS
		diag.lastProgressAt = &tsCopy
	}
	return diag
}

func rowToSwarmTaskView(
	row *model.DelegationTask,
	redactor ports.SecretRedactor,
	originBotID, originName, assignedName, wtBranch, dispatchProgress *string,
	runtimeDiag taskRuntimeDiagnostics,
	coordinatorWake *CoordinatorWakeView,
) TaskView {
	spec := ports.RedactJSONObject(ports.ParseStoredJSONObject(row.SpecJSON), redactor)
	result := ports.ParseOptionalStoredJSONObject(row.ResultJSON)
	if result != nil {
		result = ports.RedactJSONObject(result, redactor)
	}
	progressSummary := resolveTaskProgressSummary(dispatchProgress, result, redactor)
	resolvedOrigin := originBotID
	if resolvedOrigin == nil {
		resolvedOrigin = row.OriginBotID
	}
	return TaskView{
		ID:                   row.ID,
		SwarmID:              row.SwarmID,
		CoordinatorSessionID: row.CoordinatorSessionID,
		OriginBotID:          resolvedOrigin,
		OriginBotName:        originName,
		WorkItemID:           row.WorkItemID,
		Title:                row.Title,
		Spec:                 spec,
		Status:               TaskStatus(row.Status),
		ActiveDispatchID:     row.ActiveDispatchID,
		AssignedBotID:        row.AssignedBotID,
		AssignedBotName:      assignedName,
		AssignedSessionID:    row.AssignedSessionID,
		WorktreeID:           row.WorktreeID,
		WorktreeBranch:       wtBranch,
		Result:               result,
		ProgressSummary:      progressSummary,
		Revision:             row.Revision,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		WaitingForUser:       runtimeDiag.waitingForUser,
		PendingApprovalCount: runtimeDiag.pendingApprovalCount,
		PendingApprovals:     runtimeDiag.pendingApprovals,
		ActiveRunStatus:      runtimeDiag.activeRunStatus,
		LastProgressAt:       runtimeDiag.lastProgressAt,
		CoordinatorWake:      coordinatorWake,
	}
}

func resolveTaskProgressSummary(dispatchProgress *string, redactedResult json.RawMessage, redactor ports.SecretRedactor) *string {
	if dispatchProgress != nil {
		if trimmed := strings.TrimSpace(*dispatchProgress); trimmed != "" {
			if redactor != nil {
				trimmed = redactor.RedactText(trimmed)
			}
			return &trimmed
		}
	}
	if len(redactedResult) > 0 {
		var body struct {
			Summary        string `json:"summary"`
			FailureSummary string `json:"failure_summary"`
			Reason         string `json:"reason"`
		}
		if json.Unmarshal(redactedResult, &body) == nil {
			for _, cand := range []string{body.Summary, body.FailureSummary, body.Reason} {
				if trimmed := strings.TrimSpace(cand); trimmed != "" {
					return &trimmed
				}
			}
		}
	}
	return nil
}

func rowToSwarmDispatchView(row *model.DelegationDispatch, redactor ports.SecretRedactor, taskStatus ...TaskStatus) DispatchView {
	st := DispatchStatus(row.Status)
	if st == SwarmDispatchRunning && row.RunID == nil && len(taskStatus) > 0 && taskStatus[0] == SwarmTaskPending {
		st = SwarmDispatchPending
	}
	var progressNote *string
	if row.ProgressNote != nil {
		if trimmed := strings.TrimSpace(*row.ProgressNote); trimmed != "" {
			if redactor != nil {
				trimmed = redactor.RedactText(trimmed)
			}
			progressNote = &trimmed
		}
	}
	return DispatchView{
		ID:           row.ID,
		TaskID:       row.TaskID,
		RunID:        row.RunID,
		SessionID:    row.SessionID,
		BotID:        row.BotID,
		Attempt:      row.Attempt,
		Status:       st,
		ProgressNote: progressNote,
		Traceparent:  row.Traceparent,
		Tracestate:   row.Tracestate,
		StartedAt:    row.StartedAt,
		EndedAt:      row.EndedAt,
	}
}
