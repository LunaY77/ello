package orchestrate

// Strongly-typed Outbox and transient event payload structs for Swarm, Mailbox,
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
