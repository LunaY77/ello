// Package swarm implements multi-bot Swarm task orchestration: task DAG
// creation and promotion, atomic active_dispatch_id fencing against stale
// workers, reverse close gates, deterministic verification with rework/circuit
// breaking, independent review, and transactional Outbox publishing.
package swarm

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Swarm-specific structured domain errors returned across internal/public routes.
var (
	// ErrTaskAlreadyTerminal is returned (HTTP 409) when attempting to report
	// progress or complete a Swarm task that has already reached a terminal state.
	ErrTaskAlreadyTerminal = errno.New(
		40927,
		"TASK_ALREADY_TERMINAL",
		http.StatusConflict,
		false,
		"Swarm task is already in a terminal state.",
	)
)

// TaskStatus represents the persisted lifecycle state of a swarm_tasks row.
type TaskStatus string

// Canonical swarm_tasks status values.
const (
	SwarmTaskPending              TaskStatus = "pending"
	SwarmTaskReady                TaskStatus = "ready"
	SwarmTaskRunning              TaskStatus = "running"
	SwarmTaskAwaitingVerification TaskStatus = "awaiting_verification"
	SwarmTaskBlocked              TaskStatus = "blocked"
	SwarmTaskCompleted            TaskStatus = "completed"
	SwarmTaskFailed               TaskStatus = "failed"
	SwarmTaskCancelled            TaskStatus = "cancelled"
)

// DispatchStatus represents the lifecycle state of a swarm_dispatches row.
type DispatchStatus string

// Canonical swarm_dispatches status values.
const (
	SwarmDispatchPending       DispatchStatus = "pending"
	SwarmDispatchRunning       DispatchStatus = "running"
	SwarmDispatchCompleted     DispatchStatus = "completed"
	SwarmDispatchFailed        DispatchStatus = "failed"
	SwarmDispatchStale         DispatchStatus = "stale"
	SwarmDispatchCancelled     DispatchStatus = "cancelled"
	SwarmDispatchCircuitBroken DispatchStatus = "circuit_broken"
)

// WorktreeMode controls how a spawned Swarm task binds to a Git worktree.
type WorktreeMode string

// Supported Swarm worktree modes.
const (
	WorktreeModeNewChild               WorktreeMode = "new_child"
	WorktreeModeExistingSharedReadonly WorktreeMode = "existing_shared_readonly"
	WorktreeModeExistingExclusive      WorktreeMode = "existing_exclusive"
)

// VerificationVerdict records an independent reviewer's decision on a receipt.
type VerificationVerdict string

// Supported independent review verdicts.
const (
	VerdictApproved         VerificationVerdict = "approved"
	VerdictChangesRequested VerificationVerdict = "changes_requested"
)

// Swarm orchestration safety limits and canonical recovery diagnostics.
const (
	NestedWorkerMaxDepth          = 4
	MaxHandoffPayloadBytes        = 4096
	MaxReceiptStdoutBytes         = 8192
	MaxFailureSummaryRunes        = 1000
	DefaultVerifierTimeoutSeconds = 300
	DefaultMaxAttempts            = 3
	MaxTaskAttempts               = 10

	// OrphanTaskFailureSummary is recorded on running Swarm tasks whose
	// underlying worker run terminated unexpectedly (for example, across a
	// server restart or process exit) so coordinators can immediately identify
	// and reassign the stranded task.
	OrphanTaskFailureSummary = "Worker run terminated unexpectedly (server restart or process exit); use 'ello swarm reassign' to resume."
)

var terminalSwarmTaskStatuses = map[TaskStatus]struct{}{
	SwarmTaskCompleted: {},
	SwarmTaskFailed:    {},
	SwarmTaskCancelled: {},
}

var legalSwarmTaskTransitions = map[TaskStatus]map[TaskStatus]struct{}{
	SwarmTaskPending: {
		SwarmTaskReady:                {},
		SwarmTaskRunning:              {},
		SwarmTaskAwaitingVerification: {},
		SwarmTaskBlocked:              {},
		SwarmTaskCompleted:            {},
		SwarmTaskFailed:               {},
		SwarmTaskCancelled:            {},
	},
	SwarmTaskReady: {
		SwarmTaskRunning:              {},
		SwarmTaskAwaitingVerification: {},
		SwarmTaskBlocked:              {},
		SwarmTaskCompleted:            {},
		SwarmTaskFailed:               {},
		SwarmTaskCancelled:            {},
	},
	SwarmTaskRunning: {
		SwarmTaskAwaitingVerification: {},
		SwarmTaskReady:                {},
		SwarmTaskBlocked:              {},
		SwarmTaskCompleted:            {},
		SwarmTaskFailed:               {},
		SwarmTaskCancelled:            {},
	},
	SwarmTaskAwaitingVerification: {
		SwarmTaskCompleted: {},
		SwarmTaskReady:     {},
		SwarmTaskFailed:    {},
		SwarmTaskCancelled: {},
	},
	SwarmTaskBlocked: {
		SwarmTaskReady:     {},
		SwarmTaskRunning:   {},
		SwarmTaskFailed:    {},
		SwarmTaskCancelled: {},
	},
	SwarmTaskCompleted: {},
	SwarmTaskFailed:    {},
	SwarmTaskCancelled: {},
}

func isTerminalSwarmTaskStatus(st TaskStatus) bool {
	_, ok := terminalSwarmTaskStatuses[st]
	return ok
}

func isLegalSwarmTaskTransition(from, to TaskStatus) bool {
	if from == to {
		return true
	}
	allowed, ok := legalSwarmTaskTransitions[from]
	if !ok {
		return false
	}
	_, permitted := allowed[to]
	return permitted
}

// projectPublicSwarmTaskStatus collapses the internal scheduling ready state
// into pending while preserving awaiting_verification as a first-class status
// across swarm status, task listings, verification outcomes, and review checks.
func projectPublicSwarmTaskStatus(raw string) TaskStatus {
	st := TaskStatus(raw)
	switch st {
	case SwarmTaskReady:
		return SwarmTaskPending
	default:
		return st
	}
}

// PendingApprovalSummary describes a pending user approval blocking a Swarm task's session.
type PendingApprovalSummary = ports.PendingApprovalSummary

// TaskView is the redacted read-only projection of a swarm_tasks record.
type TaskView struct {
	ID                   string                   `json:"id"`
	SwarmID              string                   `json:"swarm_id"`
	CoordinatorSessionID string                   `json:"coordinator_session_id"`
	OriginBotID          *string                  `json:"origin_bot_id,omitempty"`
	OriginBotName        *string                  `json:"origin_bot_name,omitempty"`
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
	ActiveReceiptID      *string                  `json:"active_receipt_id,omitempty"`
	VerificationPolicy   *VerificationPolicy      `json:"verification_policy,omitempty"`
	CoordinatorWake      *CoordinatorWakeView     `json:"coordinator_wake,omitempty"`
}

// DispatchView is the read-only projection of a swarm_dispatches record.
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

// VerificationReceiptView is the read-only projection of a verification_receipts record.
type VerificationReceiptView struct {
	ID            string               `json:"id"`
	TaskID        string               `json:"task_id"`
	DispatchID    string               `json:"dispatch_id"`
	HeadSHA       string               `json:"head_sha"`
	Command       string               `json:"command"`
	Cwd           string               `json:"cwd,omitempty"`
	ExitCode      int64                `json:"exit_code"`
	StdoutTail    string               `json:"stdout_tail"`
	StderrTail    string               `json:"stderr_tail,omitempty"`
	ReviewerBotID *string              `json:"reviewer_bot_id,omitempty"`
	ReviewVerdict *VerificationVerdict `json:"review_verdict,omitempty"`
	ReviewNotes   *string              `json:"review_notes,omitempty"`
	VerifiedAt    string               `json:"verified_at"`
}

// HandoffChangedFile describes per-file line diff stats inside HandoffPayload.
type HandoffChangedFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// HandoffPayload is the structured 4 KB worker submission envelope.
type HandoffPayload struct {
	SchemaVersion         string               `json:"schema_version"`
	TaskID                string               `json:"task_id"`
	DispatchID            string               `json:"dispatch_id"`
	WorktreeID            *string              `json:"worktree_id,omitempty"`
	Branch                *string              `json:"branch,omitempty"`
	BaseSHA               *string              `json:"base_sha,omitempty"`
	HeadSHA               *string              `json:"head_sha,omitempty"`
	Summary               string               `json:"summary"`
	ChangedFiles          []HandoffChangedFile `json:"changed_files"`
	VerificationReceiptID *string              `json:"verification_receipt_id,omitempty"`
	UnresolvedRisks       []string             `json:"unresolved_risks"`
	DetailSessionRef      *string              `json:"detail_session_ref,omitempty"`
}

// VerificationPolicy configures deterministic verification, expected output
// artifacts, and optional independent review for a Swarm task.
type VerificationPolicy struct {
	Command                  *string  `json:"command,omitempty"`
	TimeoutSeconds           int      `json:"timeout_seconds"`
	RequireCleanGit          bool     `json:"require_clean_git"`
	RequireIndependentReview bool     `json:"require_independent_review"`
	ReviewerBotID            *string  `json:"reviewer_bot_id,omitempty"`
	ExpectedOutputs          []string `json:"expected_outputs,omitempty"`
}

// SpawnSpec defines a single Swarm task assignment.
type SpawnSpec struct {
	To                 string
	Title              string
	Spec               json.RawMessage
	WorktreeID         *string
	WorktreeMode       WorktreeMode
	WorkItemID         *string
	DependsOnTaskIDs   []string
	VerificationPolicy json.RawMessage
	MaxAttempts        int64
}

// SpawnTaskInput captures parameters for spawning a single Swarm task.
type SpawnTaskInput struct {
	CoordinatorSessionID string
	CoordinatorBotID     string
	SwarmID              *string
	Spec                 SpawnSpec
	Depth                int64
	Traceparent          *string
	Tracestate           *string
	DispatchRun          bool
}

// SpawnBatchInput captures parameters for spawning a batch of Swarm tasks.
type SpawnBatchInput struct {
	CoordinatorSessionID string
	CoordinatorBotID     string
	SwarmID              *string
	Items                []SpawnSpec
	Traceparent          *string
	Tracestate           *string
	DispatchRun          bool
}

// SpawnResult summarizes a spawned or reassigned task and its dispatch.
type SpawnResult struct {
	Task                TaskView                   `json:"task"`
	Dispatch            DispatchView               `json:"dispatch"`
	Target              routing.ResolvedPeerTarget `json:"target"`
	WokeRunID           *string                    `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string                    `json:"delivery_disposition,omitempty"`
}

// StatusInput captures query parameters for Service.Status.
type StatusInput struct {
	SwarmID         *string
	CallerSessionID string
	Status          *TaskStatus
	Limit           int
}

// StatusSnapshot summarizes tasks, dispatches, and status counts for a Swarm.
type StatusSnapshot struct {
	SwarmID        string         `json:"swarm_id"`
	Tasks          []TaskView     `json:"tasks"`
	Dispatches     []DispatchView `json:"dispatches"`
	CountsByStatus map[string]int `json:"counts_by_status"`
}

// TaskListResponse is the paginated response for GET /v1/swarms/:swarm_id/tasks.
type TaskListResponse struct {
	Items      []TaskView `json:"items"`
	NextCursor *string    `json:"next_cursor,omitempty"`
	HasMore    bool       `json:"has_more"`
}

// ListSwarmTasksInput configures paginated read-only task listing.
type ListSwarmTasksInput struct {
	SwarmID string
	Status  *TaskStatus
	Cursor  string
	Limit   int
}

// ReassignTaskInput captures parameters for reassigning an active Swarm task.
type ReassignTaskInput struct {
	TaskID          string
	To              string
	CallerSessionID string
	CallerBotID     string
	ExpectedSwarmID *string
	WorktreeID      *string
	Reason          *string
	Traceparent     *string
	Tracestate      *string
	DispatchRun     bool
}

// CompleteTaskInput captures parameters for fenced worker progress or completion.
type CompleteTaskInput struct {
	TaskID           string
	DispatchID       string
	Status           TaskStatus
	CallerSessionID  string
	CallerBotID      string
	CallerDispatchID *string
	Result           json.RawMessage
	Summary          *string
	ExpectedSwarmID  *string
}

// CompleteTaskResult returns the updated task and dispatch views.
type CompleteTaskResult struct {
	Task     TaskView     `json:"task"`
	Dispatch DispatchView `json:"dispatch"`
}

// SubmitTaskInput captures parameters for submitting a 4 KB HandoffPayload.
type SubmitTaskInput struct {
	TaskID           string
	DispatchID       string
	HandoffPayload   json.RawMessage
	CallerSessionID  string
	CallerBotID      string
	CallerDispatchID *string
	ExpectedSwarmID  *string
}

// ReviewTaskInput captures parameters for an independent reviewer's verdict.
type ReviewTaskInput struct {
	TaskID          string
	ReceiptID       string
	ReviewerBotID   string
	Verdict         VerificationVerdict
	Notes           *string
	CallerSessionID string
	ExpectedSwarmID *string
}

// CancelTaskInput captures parameters for coordinator-initiated cancellation of
// a pending, running, blocked, or awaiting_verification Swarm task.
type CancelTaskInput struct {
	TaskID           string
	CallerSessionID  string
	CallerBotID      string
	CallerDispatchID *string
	ExpectedSwarmID  *string
	Reason           *string
}

// CancelTaskResult reports the atomic cancellation outcome and whether an
// underlying active or queued worker run was stopped.
type CancelTaskResult struct {
	TaskID       string        `json:"task_id"`
	DispatchID   *string       `json:"dispatch_id,omitempty"`
	Status       TaskStatus    `json:"status"`
	RunCancelled bool          `json:"run_cancelled"`
	Reason       *string       `json:"reason,omitempty"`
	Task         TaskView      `json:"task"`
	Dispatch     *DispatchView `json:"dispatch,omitempty"`
}

// VerificationOutcome is the structured result returned by Submit and Review.
type VerificationOutcome struct {
	Task            TaskView                 `json:"task"`
	Dispatch        DispatchView             `json:"dispatch"`
	Receipt         *VerificationReceiptView `json:"receipt,omitempty"`
	Verdict         string                   `json:"verdict"`
	FailureCount    *int64                   `json:"failure_count,omitempty"`
	PromotedTaskIDs []string                 `json:"promoted_task_ids"`
}

// DagConvergenceReport summarizes whether a Swarm task DAG has stalled.
type DagConvergenceReport struct {
	SwarmID        string
	CountsByStatus map[string]int
	Stalled        bool
	StalledReason  string
}

// Outbox and domain event patches emitted by Swarm transactions.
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
	PromotedByDAG     bool    `json:"promoted_by_dag,omitempty"`
}

type swarmDispatchPatch struct {
	TaskID  string `json:"task_id"`
	Attempt int64  `json:"attempt,omitempty"`
	Status  string `json:"status"`
}

type swarmDAGStalledPayload struct {
	Event          string         `json:"event"`
	SwarmID        string         `json:"swarm_id"`
	CountsByStatus map[string]int `json:"counts_by_status"`
	Reason         string         `json:"reason"`
}

type botMessageOutboxPatch struct {
	Kind         string  `json:"kind,omitempty"`
	Status       string  `json:"status"`
	QueuedAt     *string `json:"queued_at,omitempty"`
	ThreadID     *string `json:"thread_id,omitempty"`
	ReplyToMsgID *string `json:"reply_to_msg_id,omitempty"`
}

type linkedWorkItemSyncPatch struct {
	Status      string  `json:"status"`
	Title       string  `json:"title"`
	SwarmTaskID *string `json:"swarm_task_id,omitempty"`
	OwnerBotID  *string `json:"owner_bot_id,omitempty"`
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
	activeReceiptIDs      map[string]string
	dispatchRunStatus     map[string]string
	queuedDispatchIDs     map[string]bool
	activeRunStatus       map[string]string
	queuedSessionIDs      map[string]bool
	pendingApprovalCounts map[string]int
	pendingApprovals      map[string][]PendingApprovalSummary
	sessionLastActivity   map[string]string
	coordinatorWakes      map[string]*CoordinatorWakeView
}

func (m taskHydrationMaps) resolve(row *model.SwarmTask) (originBotID, originName, assignedName, wtBranch *string) {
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

func (m taskHydrationMaps) resolveRuntime(row *model.SwarmTask) taskRuntimeDiagnostics {
	var diag taskRuntimeDiagnostics
	lastTS := row.UpdatedAt
	rawStatus := TaskStatus(row.Status)
	isTerminal := isTerminalSwarmTaskStatus(rawStatus)
	suppressActiveRun := isTerminal || rawStatus == SwarmTaskAwaitingVerification

	if !suppressActiveRun {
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
	row *model.SwarmTask,
	redactor ports.SecretRedactor,
	originBotID, originName, assignedName, wtBranch, dispatchProgress, activeReceiptID *string,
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
	var parsedPolicy *VerificationPolicy
	if row.VerificationPolicyJSON != nil && strings.TrimSpace(*row.VerificationPolicyJSON) != "" {
		if pol, _, pErr := ParseVerificationPolicy(json.RawMessage(*row.VerificationPolicyJSON)); pErr == nil && pol != nil {
			if redactor != nil && pol.Command != nil {
				redactedCmd := redactor.RedactText(*pol.Command)
				pol.Command = &redactedCmd
			}
			parsedPolicy = pol
		}
	}
	return TaskView{
		ID:                   row.ID,
		SwarmID:              row.SwarmID,
		CoordinatorSessionID: row.CoordinatorSessionID,
		OriginBotID:          resolvedOrigin,
		OriginBotName:        originName,
		Title:                row.Title,
		Spec:                 spec,
		Status:               projectPublicSwarmTaskStatus(row.Status),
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
		ActiveReceiptID:      activeReceiptID,
		VerificationPolicy:   parsedPolicy,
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

func rowToSwarmDispatchView(row *model.SwarmDispatch, redactor ports.SecretRedactor, taskStatus ...TaskStatus) DispatchView {
	st := DispatchStatus(row.Status)
	if st == SwarmDispatchRunning && row.RunID == nil && len(taskStatus) > 0 {
		if taskStatus[0] == SwarmTaskPending || taskStatus[0] == SwarmTaskReady {
			st = SwarmDispatchPending
		}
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

func rowToVerificationReceiptView(row *model.VerificationReceipt, cwd, stderrTail string) VerificationReceiptView {
	var verdict *VerificationVerdict
	if row.ReviewVerdict != nil {
		v := VerificationVerdict(*row.ReviewVerdict)
		verdict = &v
	}
	return VerificationReceiptView{
		ID:            row.ID,
		TaskID:        row.TaskID,
		DispatchID:    row.DispatchID,
		HeadSHA:       row.HeadSHA,
		Command:       row.Command,
		Cwd:           strings.TrimSpace(cwd),
		ExitCode:      row.ExitCode,
		StdoutTail:    row.StdoutTail,
		StderrTail:    stderrTail,
		ReviewerBotID: row.ReviewerBotID,
		ReviewVerdict: verdict,
		ReviewNotes:   row.ReviewNotes,
		VerifiedAt:    row.VerifiedAt,
	}
}
