package orchestrate

import (
	"encoding/json"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

// SwarmTaskStatus represents the persisted lifecycle state of a swarm_tasks row.
type SwarmTaskStatus string

// Canonical swarm_tasks status values.
const (
	SwarmTaskPending              SwarmTaskStatus = "pending"
	SwarmTaskReady                SwarmTaskStatus = "ready"
	SwarmTaskRunning              SwarmTaskStatus = "running"
	SwarmTaskAwaitingVerification SwarmTaskStatus = "awaiting_verification"
	SwarmTaskBlocked              SwarmTaskStatus = "blocked"
	SwarmTaskCompleted            SwarmTaskStatus = "completed"
	SwarmTaskFailed               SwarmTaskStatus = "failed"
	SwarmTaskCancelled            SwarmTaskStatus = "cancelled"
)

// SwarmDispatchStatus represents the lifecycle state of a swarm_dispatches row.
type SwarmDispatchStatus string

// Canonical swarm_dispatches status values.
const (
	SwarmDispatchRunning       SwarmDispatchStatus = "running"
	SwarmDispatchCompleted     SwarmDispatchStatus = "completed"
	SwarmDispatchFailed        SwarmDispatchStatus = "failed"
	SwarmDispatchStale         SwarmDispatchStatus = "stale"
	SwarmDispatchCancelled     SwarmDispatchStatus = "cancelled"
	SwarmDispatchCircuitBroken SwarmDispatchStatus = "circuit_broken"
)

// SwarmWorktreeMode controls how a spawned Swarm task binds to a Git worktree.
type SwarmWorktreeMode string

// Supported Swarm worktree modes.
const (
	WorktreeModeNewChild               SwarmWorktreeMode = "new_child"
	WorktreeModeExistingSharedReadonly SwarmWorktreeMode = "existing_shared_readonly"
	WorktreeModeExistingExclusive      SwarmWorktreeMode = "existing_exclusive"
)

// VerificationVerdict records an independent reviewer's decision on a receipt.
type VerificationVerdict string

// Supported independent review verdicts.
const (
	VerdictApproved         VerificationVerdict = "approved"
	VerdictChangesRequested VerificationVerdict = "changes_requested"
)

// PeerResolutionScope describes how a target Bot or Session was resolved.
type PeerResolutionScope string

// Canonical peer routing resolution scopes.
const (
	PeerScopeExplicitSession  PeerResolutionScope = "explicit_session"
	PeerScopeSwarmExisting    PeerResolutionScope = "swarm_existing"
	PeerScopeWorktreeExisting PeerResolutionScope = "worktree_existing"
	PeerScopeSwarmCreated     PeerResolutionScope = "swarm_created"
)

// Swarm orchestration safety limits.
const (
	NestedWorkerMaxDepth          = 4
	MaxHandoffPayloadBytes        = 4096
	MaxReceiptStdoutBytes         = 8192
	DefaultVerifierTimeoutSeconds = 300
	DefaultMaxAttempts            = 3
	MaxTaskAttempts               = 10
)

var terminalSwarmTaskStatuses = map[SwarmTaskStatus]struct{}{
	SwarmTaskCompleted: {},
	SwarmTaskFailed:    {},
	SwarmTaskCancelled: {},
}

var legalSwarmTaskTransitions = map[SwarmTaskStatus]map[SwarmTaskStatus]struct{}{
	SwarmTaskPending: {
		SwarmTaskReady:     {},
		SwarmTaskRunning:   {},
		SwarmTaskCancelled: {},
	},
	SwarmTaskReady: {
		SwarmTaskRunning:   {},
		SwarmTaskBlocked:   {},
		SwarmTaskCancelled: {},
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

func isTerminalSwarmTaskStatus(st SwarmTaskStatus) bool {
	_, ok := terminalSwarmTaskStatuses[st]
	return ok
}

func isLegalSwarmTaskTransition(from, to SwarmTaskStatus) bool {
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

// SwarmTaskView is the redacted read-only projection of a swarm_tasks record.
type SwarmTaskView struct {
	ID                   string          `json:"id"`
	SwarmID              string          `json:"swarm_id"`
	CoordinatorSessionID string          `json:"coordinator_session_id"`
	OriginBotID          *string         `json:"origin_bot_id,omitempty"`
	OriginBotName        *string         `json:"origin_bot_name,omitempty"`
	Title                string          `json:"title"`
	Spec                 json.RawMessage `json:"spec"`
	Status               SwarmTaskStatus `json:"status"`
	ActiveDispatchID     *string         `json:"active_dispatch_id,omitempty"`
	AssignedBotID        *string         `json:"assigned_bot_id,omitempty"`
	AssignedBotName      *string         `json:"assigned_bot_name,omitempty"`
	AssignedSessionID    *string         `json:"assigned_session_id,omitempty"`
	WorktreeID           *string         `json:"worktree_id,omitempty"`
	WorktreeBranch       *string         `json:"worktree_branch,omitempty"`
	Result               json.RawMessage `json:"result,omitempty"`
	Revision             int64           `json:"revision"`
	CreatedAt            string          `json:"created_at"`
	UpdatedAt            string          `json:"updated_at"`
}

// SwarmDispatchView is the read-only projection of a swarm_dispatches record.
type SwarmDispatchView struct {
	ID          string              `json:"id"`
	TaskID      string              `json:"task_id"`
	RunID       *string             `json:"run_id,omitempty"`
	SessionID   string              `json:"session_id"`
	BotID       string              `json:"bot_id"`
	Attempt     int64               `json:"attempt"`
	Status      SwarmDispatchStatus `json:"status"`
	Traceparent *string             `json:"traceparent,omitempty"`
	Tracestate  *string             `json:"tracestate,omitempty"`
	StartedAt   string              `json:"started_at"`
	EndedAt     *string             `json:"ended_at,omitempty"`
}

// VerificationReceiptView is the read-only projection of a verification_receipts record.
type VerificationReceiptView struct {
	ID            string               `json:"id"`
	TaskID        string               `json:"task_id"`
	DispatchID    string               `json:"dispatch_id"`
	HeadSHA       string               `json:"head_sha"`
	Command       string               `json:"command"`
	ExitCode      int64                `json:"exit_code"`
	StdoutTail    string               `json:"stdout_tail"`
	ReviewerBotID *string              `json:"reviewer_bot_id,omitempty"`
	ReviewVerdict *VerificationVerdict `json:"review_verdict,omitempty"`
	ReviewNotes   *string              `json:"review_notes,omitempty"`
	VerifiedAt    string               `json:"verified_at"`
}

// ResolvedPeerTarget describes the resolved target Bot and scoped session.
type ResolvedPeerTarget struct {
	BotID           string              `json:"bot_id"`
	BotName         string              `json:"bot_name"`
	SessionID       string              `json:"session_id"`
	SwarmID         string              `json:"swarm_id"`
	CreatedSession  bool                `json:"created_session"`
	ResolutionScope PeerResolutionScope `json:"resolution_scope"`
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

// VerificationPolicy configures deterministic verification and optional
// independent review for a Swarm task.
type VerificationPolicy struct {
	Command                  *string `json:"command,omitempty"`
	TimeoutSeconds           int     `json:"timeout_seconds"`
	RequireCleanGit          bool    `json:"require_clean_git"`
	RequireIndependentReview bool    `json:"require_independent_review"`
	ReviewerBotID            *string `json:"reviewer_bot_id,omitempty"`
}

// SwarmSpawnSpec defines a single Swarm task assignment.
type SwarmSpawnSpec struct {
	To                 string
	Title              string
	Spec               json.RawMessage
	WorktreeID         *string
	WorktreeMode       SwarmWorktreeMode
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
	Spec                 SwarmSpawnSpec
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
	Items                []SwarmSpawnSpec
	Traceparent          *string
	Tracestate           *string
	DispatchRun          bool
}

// SwarmSpawnResult summarizes a spawned or reassigned task and its dispatch.
type SwarmSpawnResult struct {
	Task                SwarmTaskView      `json:"task"`
	Dispatch            SwarmDispatchView  `json:"dispatch"`
	Target              ResolvedPeerTarget `json:"target"`
	WokeRunID           *string            `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string            `json:"delivery_disposition,omitempty"`
}

// SwarmStatusInput captures query parameters for SwarmStatus.
type SwarmStatusInput struct {
	SwarmID         *string
	CallerSessionID string
	Status          *SwarmTaskStatus
	Limit           int
}

// SwarmStatusSnapshot summarizes tasks, dispatches, and counts for a Swarm.
type SwarmStatusSnapshot struct {
	SwarmID        string              `json:"swarm_id"`
	Tasks          []SwarmTaskView     `json:"tasks"`
	Dispatches     []SwarmDispatchView `json:"dispatches"`
	CountsByStatus map[string]int      `json:"counts_by_status"`
}

// SwarmTaskListResponse is the paginated response for GET /v1/swarms/:swarm_id/tasks.
type SwarmTaskListResponse struct {
	Items      []SwarmTaskView `json:"items"`
	NextCursor *string         `json:"next_cursor,omitempty"`
	HasMore    bool            `json:"has_more"`
}

// ListSwarmTasksInput configures paginated read-only task listing.
type ListSwarmTasksInput struct {
	SwarmID string
	Status  *SwarmTaskStatus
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
	Status           SwarmTaskStatus
	CallerSessionID  string
	CallerBotID      string
	CallerDispatchID *string
	Result           json.RawMessage
	Summary          *string
	ExpectedSwarmID  *string
}

// CompleteTaskResult returns the updated task and dispatch views.
type CompleteTaskResult struct {
	Task     SwarmTaskView     `json:"task"`
	Dispatch SwarmDispatchView `json:"dispatch"`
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

// SwarmVerificationOutcome is the structured result returned by Submit and Review.
type SwarmVerificationOutcome struct {
	Task            SwarmTaskView            `json:"task"`
	Dispatch        SwarmDispatchView        `json:"dispatch"`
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

type taskHydrationMaps struct {
	sessionBotIDs    map[string]string
	botNames         map[string]string
	worktreeBranches map[string]string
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

func rowToSwarmTaskView(row *model.SwarmTask, redactor SecretRedactor, originBotID, originName, assignedName, wtBranch *string) SwarmTaskView {
	spec := redactJSONObject(parseStoredJSONObject(row.SpecJSON), redactor)
	result := parseOptionalStoredJSONObject(row.ResultJSON)
	if result != nil {
		result = redactJSONObject(result, redactor)
	}
	publicStatus := SwarmTaskStatus(row.Status)
	switch publicStatus {
	case SwarmTaskReady:
		publicStatus = SwarmTaskPending
	case SwarmTaskAwaitingVerification:
		publicStatus = SwarmTaskRunning
	}
	resolvedOrigin := originBotID
	if resolvedOrigin == nil {
		resolvedOrigin = row.OriginBotID
	}
	return SwarmTaskView{
		ID:                   row.ID,
		SwarmID:              row.SwarmID,
		CoordinatorSessionID: row.CoordinatorSessionID,
		OriginBotID:          resolvedOrigin,
		OriginBotName:        originName,
		Title:                row.Title,
		Spec:                 spec,
		Status:               publicStatus,
		ActiveDispatchID:     row.ActiveDispatchID,
		AssignedBotID:        row.AssignedBotID,
		AssignedBotName:      assignedName,
		AssignedSessionID:    row.AssignedSessionID,
		WorktreeID:           row.WorktreeID,
		WorktreeBranch:       wtBranch,
		Result:               result,
		Revision:             row.Revision,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
	}
}

func rowToSwarmDispatchView(row *model.SwarmDispatch) SwarmDispatchView {
	return SwarmDispatchView{
		ID:          row.ID,
		TaskID:      row.TaskID,
		RunID:       row.RunID,
		SessionID:   row.SessionID,
		BotID:       row.BotID,
		Attempt:     row.Attempt,
		Status:      SwarmDispatchStatus(row.Status),
		Traceparent: row.Traceparent,
		Tracestate:  row.Tracestate,
		StartedAt:   row.StartedAt,
		EndedAt:     row.EndedAt,
	}
}

func rowToVerificationReceiptView(row *model.VerificationReceipt) VerificationReceiptView {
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
		ExitCode:      row.ExitCode,
		StdoutTail:    row.StdoutTail,
		ReviewerBotID: row.ReviewerBotID,
		ReviewVerdict: verdict,
		ReviewNotes:   row.ReviewNotes,
		VerifiedAt:    row.VerifiedAt,
	}
}
