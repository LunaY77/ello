package orchestrate

import "encoding/json"

// Strongly-typed Outbox and Global SSE payload structs for Swarm, Mailbox,
// Workflow, WorkflowRun, and OnceWait entities.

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

type swarmTaskEventPayload struct {
	TaskID               string          `json:"task_id"`
	SwarmID              string          `json:"swarm_id"`
	CoordinatorSessionID string          `json:"coordinator_session_id"`
	OriginBotID          *string         `json:"origin_bot_id,omitempty"`
	OriginBotName        *string         `json:"origin_bot_name,omitempty"`
	Title                string          `json:"title"`
	Status               string          `json:"status"`
	ActiveDispatchID     *string         `json:"active_dispatch_id,omitempty"`
	AssignedBotID        *string         `json:"assigned_bot_id,omitempty"`
	AssignedBotName      *string         `json:"assigned_bot_name,omitempty"`
	AssignedSessionID    *string         `json:"assigned_session_id,omitempty"`
	WorktreeID           *string         `json:"worktree_id,omitempty"`
	WorktreeBranch       *string         `json:"worktree_branch,omitempty"`
	Result               json.RawMessage `json:"result,omitempty"`
	Revision             int64           `json:"revision"`
}

type swarmDispatchEventPayload struct {
	DispatchID string  `json:"dispatch_id"`
	TaskID     string  `json:"task_id"`
	SwarmID    string  `json:"swarm_id"`
	RunID      *string `json:"run_id,omitempty"`
	SessionID  string  `json:"session_id"`
	BotID      string  `json:"bot_id"`
	Attempt    int64   `json:"attempt"`
	Status     string  `json:"status"`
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
	ThreadID     *string `json:"thread_id,omitempty"`
	ReplyToMsgID *string `json:"reply_to_msg_id,omitempty"`
}

type botMessageEventPayload struct {
	MessageID     string          `json:"message_id"`
	SwarmID       string          `json:"swarm_id"`
	FromBotID     string          `json:"from_bot_id"`
	FromSessionID *string         `json:"from_session_id,omitempty"`
	ToBotID       string          `json:"to_bot_id"`
	ToSessionID   *string         `json:"to_session_id,omitempty"`
	ThreadID      *string         `json:"thread_id,omitempty"`
	ReplyToMsgID  *string         `json:"reply_to_msg_id,omitempty"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	DispatchID    *string         `json:"dispatch_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

type sessionDelegationPatch struct {
	SessionKind string `json:"session_kind"`
	Title       string `json:"title"`
}

type linkedWorkItemSyncPatch struct {
	Status      string  `json:"status"`
	Title       string  `json:"title"`
	SwarmTaskID *string `json:"swarm_task_id,omitempty"`
	OwnerBotID  *string `json:"owner_bot_id,omitempty"`
}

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
	DurationMS     *int64  `json:"duration_ms,omitempty"`
	ErrorMessage   *string `json:"error_message,omitempty"`
}

type onceWaitOutboxPatch struct {
	WaitID     string  `json:"wait_id"`
	State      string  `json:"state"`
	EventType  string  `json:"event_type"`
	WorkItemID *string `json:"work_item_id,omitempty"`
}
