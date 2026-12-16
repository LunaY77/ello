package orchestrate

import (
	"encoding/json"

	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
)

// ListSwarmTasksRequest binds path and query parameters for GET /v1/swarms/:swarm_id/tasks.
type ListSwarmTasksRequest struct {
	SwarmID string  `path:"swarm_id" json:"-"`
	Status  *string `query:"status" json:"-"`
	Cursor  string  `query:"cursor" json:"-"`
	Limit   *int    `query:"limit" json:"-"`
}

// ListSwarmMessagesRequest binds path and query parameters for GET /v1/swarms/:swarm_id/messages.
type ListSwarmMessagesRequest struct {
	SwarmID  string  `path:"swarm_id" json:"-"`
	ThreadID *string `query:"thread_id" json:"-"`
	Kind     *string `query:"kind" json:"-"`
	Status   *string `query:"status" json:"-"`
	Cursor   string  `query:"cursor" json:"-"`
	Limit    *int    `query:"limit" json:"-"`
}

// ListWorkflowsRequest binds query parameters for GET /v1/workflows.
type ListWorkflowsRequest struct {
	BotID       *string `query:"bot_id" json:"-"`
	EnabledOnly bool    `query:"enabled_only" json:"-"`
	TriggerKind *string `query:"trigger_kind" json:"-"`
	Cursor      string  `query:"cursor" json:"-"`
	Limit       *int    `query:"limit" json:"-"`
}

// WorkflowIDPathRequest binds the :wf_id path parameter.
type WorkflowIDPathRequest struct {
	WorkflowID string `path:"wf_id" json:"-"`
}

// ListWorkflowRunsRequest binds path and query parameters for GET /v1/workflows/:wf_id/runs.
type ListWorkflowRunsRequest struct {
	WorkflowID string `path:"wf_id" json:"-"`
	Cursor     string `query:"cursor" json:"-"`
	Limit      *int   `query:"limit" json:"-"`
}

// CreateWorkflowRequest binds the strict JSON body for POST /v1/workflows.
type CreateWorkflowRequest struct {
	Name              string          `json:"name"`
	BotID             string          `json:"bot_id"`
	ProjectID         *string         `json:"project_id"`
	WorktreeID        *string         `json:"worktree_id"`
	TriggerKind       string          `json:"trigger_kind"`
	ScheduleExpr      *string         `json:"schedule_expr"`
	Timezone          string          `json:"timezone"`
	OverlapPolicy     string          `json:"overlap_policy"`
	PrecheckCmd       *string         `json:"precheck_cmd"`
	PrecheckTimeoutS  int64           `json:"precheck_timeout_s"`
	Prompt            string          `json:"prompt"`
	DeliveryPolicy    string          `json:"delivery_policy"`
	TargetConnectorID *string         `json:"target_connector_id"`
	TargetPeerID      *string         `json:"target_peer_id"`
	Enabled           *bool           `json:"enabled"`
	EventFilter       json.RawMessage `json:"event_filter"`
	Once              bool            `json:"once"`
	DeadlineAt        *string         `json:"deadline_at"`
	WorkItemID        *string         `json:"work_item_id"`
}

// UpdateWorkflowRequest binds path + strict PATCH JSON body for PATCH /v1/workflows/:wf_id.
type UpdateWorkflowRequest struct {
	WorkflowID        string  `path:"wf_id" json:"wf_id"`
	ExpectedRevision  int64   `json:"expected_revision"`
	Name              *string `json:"name"`
	ProjectID         *string `json:"project_id"`
	WorktreeID        *string `json:"worktree_id"`
	TriggerKind       *string `json:"trigger_kind"`
	ScheduleExpr      *string `json:"schedule_expr"`
	Timezone          *string `json:"timezone"`
	OverlapPolicy     *string `json:"overlap_policy"`
	PrecheckCmd       *string `json:"precheck_cmd"`
	PrecheckTimeoutS  *int64  `json:"precheck_timeout_s"`
	Prompt            *string `json:"prompt"`
	DeliveryPolicy    *string `json:"delivery_policy"`
	TargetConnectorID *string `json:"target_connector_id"`
	TargetPeerID      *string `json:"target_peer_id"`
	Enabled           *bool   `json:"enabled"`
}

// RunWorkflowRequest binds path + optional JSON body for POST /v1/workflows/:wf_id/run.
type RunWorkflowRequest struct {
	WorkflowID     string          `path:"wf_id" json:"wf_id"`
	EventPayload   json.RawMessage `json:"event_payload"`
	OverridePrompt *string         `json:"override_prompt"`
}

// TriggerEventRequest binds path + optional JSON body for POST /v1/workflows/events/:event_name.
type TriggerEventRequest struct {
	EventName string          `path:"event_name" json:"event_name"`
	Payload   json.RawMessage `json:"payload"`
}

// InternalSwarmSpawnItemRequest defines one task inside a batch spawn request.
type InternalSwarmSpawnItemRequest struct {
	To                 string          `json:"to"`
	Title              string          `json:"title"`
	Spec               json.RawMessage `json:"spec"`
	WorktreeID         *string         `json:"worktree_id"`
	WorktreeMode       string          `json:"worktree_mode"`
	WorkItemID         *string         `json:"work_item_id"`
	DependsOnTaskIDs   []string        `json:"depends_on_task_ids"`
	VerificationPolicy json.RawMessage `json:"verification_policy"`
	MaxAttempts        int64           `json:"max_attempts"`
}

// InternalSwarmSpawnRequest binds POST /internal/v1/swarm/spawn.
type InternalSwarmSpawnRequest struct {
	SwarmID            *string                         `json:"swarm_id"`
	To                 *string                         `json:"to"`
	Title              *string                         `json:"title"`
	Spec               json.RawMessage                 `json:"spec"`
	WorktreeID         *string                         `json:"worktree_id"`
	WorktreeMode       string                          `json:"worktree_mode"`
	WorkItemID         *string                         `json:"work_item_id"`
	DependsOnTaskIDs   []string                        `json:"depends_on_task_ids"`
	VerificationPolicy json.RawMessage                 `json:"verification_policy"`
	MaxAttempts        int64                           `json:"max_attempts"`
	Items              []InternalSwarmSpawnItemRequest `json:"items"`
	DispatchRun        *bool                           `json:"dispatch_run"`
	Traceparent        *string                         `json:"traceparent"`
	Tracestate         *string                         `json:"tracestate"`
}

// InternalSwarmSpawnResponse is the envelope for POST /internal/v1/swarm/spawn.
type InternalSwarmSpawnResponse struct {
	OK       bool                   `json:"ok"`
	SwarmID  string                 `json:"swarm_id"`
	Items    []svc.SwarmSpawnResult `json:"items"`
	Task     *svc.SwarmTaskView     `json:"task,omitempty"`
	Dispatch *svc.SwarmDispatchView `json:"dispatch,omitempty"`
}

// InternalSwarmStatusRequest binds POST /internal/v1/swarm/status.
type InternalSwarmStatusRequest struct {
	SwarmID *string `json:"swarm_id"`
	Status  *string `json:"status"`
	Limit   *int    `json:"limit"`
}

// InternalSwarmStatusResponse is the envelope for POST /internal/v1/swarm/status.
type InternalSwarmStatusResponse struct {
	OK             bool                    `json:"ok"`
	SwarmID        string                  `json:"swarm_id"`
	Tasks          []svc.SwarmTaskView     `json:"tasks"`
	Dispatches     []svc.SwarmDispatchView `json:"dispatches"`
	CountsByStatus map[string]int          `json:"counts_by_status"`
}

// InternalSwarmReassignRequest binds POST /internal/v1/swarm/reassign.
type InternalSwarmReassignRequest struct {
	TaskID      string  `json:"task_id"`
	To          string  `json:"to"`
	SwarmID     *string `json:"swarm_id"`
	WorktreeID  *string `json:"worktree_id"`
	Reason      *string `json:"reason"`
	DispatchRun *bool   `json:"dispatch_run"`
	Traceparent *string `json:"traceparent"`
	Tracestate  *string `json:"tracestate"`
}

// InternalSwarmReassignResponse is the envelope for POST /internal/v1/swarm/reassign.
type InternalSwarmReassignResponse struct {
	OK                  bool                  `json:"ok"`
	Task                svc.SwarmTaskView     `json:"task"`
	Dispatch            svc.SwarmDispatchView `json:"dispatch"`
	WokeRunID           *string               `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string               `json:"delivery_disposition,omitempty"`
}

// InternalSwarmCompleteRequest binds POST /internal/v1/swarm/complete.
type InternalSwarmCompleteRequest struct {
	TaskID     string          `json:"task_id"`
	DispatchID string          `json:"dispatch_id"`
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result"`
	Summary    *string         `json:"summary"`
	SwarmID    *string         `json:"swarm_id"`
}

// InternalSwarmCompleteResponse is the envelope for POST /internal/v1/swarm/complete.
type InternalSwarmCompleteResponse struct {
	OK       bool                  `json:"ok"`
	Task     svc.SwarmTaskView     `json:"task"`
	Dispatch svc.SwarmDispatchView `json:"dispatch"`
}

// InternalSwarmSubmitRequest binds POST /internal/v1/swarm/submit.
type InternalSwarmSubmitRequest struct {
	TaskID         string          `json:"task_id"`
	DispatchID     string          `json:"dispatch_id"`
	HandoffPayload json.RawMessage `json:"handoff_payload"`
	SwarmID        *string         `json:"swarm_id"`
}

// InternalSwarmSubmitResponse is the envelope for POST /internal/v1/swarm/submit.
type InternalSwarmSubmitResponse struct {
	OK   bool                         `json:"ok"`
	Data svc.SwarmVerificationOutcome `json:"data"`
}

// InternalSwarmReviewRequest binds POST /internal/v1/swarm/review.
type InternalSwarmReviewRequest struct {
	TaskID    string  `json:"task_id"`
	ReceiptID string  `json:"receipt_id"`
	Verdict   string  `json:"verdict"`
	Notes     *string `json:"notes"`
}

// InternalSwarmReviewResponse is the envelope for POST /internal/v1/swarm/review.
type InternalSwarmReviewResponse struct {
	OK   bool                         `json:"ok"`
	Data svc.SwarmVerificationOutcome `json:"data"`
}

// InternalMailSendRequest binds POST /internal/v1/mail/send.
type InternalMailSendRequest struct {
	To          string          `json:"to"`
	Body        string          `json:"body"`
	Kind        string          `json:"kind"`
	Payload     json.RawMessage `json:"payload"`
	SwarmID     *string         `json:"swarm_id"`
	ThreadID    *string         `json:"thread_id"`
	WorktreeID  *string         `json:"worktree_id"`
	WakeTarget  *bool           `json:"wake_target"`
	Traceparent *string         `json:"traceparent"`
	Tracestate  *string         `json:"tracestate"`
}

// InternalMailSendResponse is the envelope for POST /internal/v1/mail/send.
type InternalMailSendResponse struct {
	OK                  bool               `json:"ok"`
	Message             svc.BotMessageView `json:"message"`
	WokeSessionID       *string            `json:"woke_session_id,omitempty"`
	WokeRunID           *string            `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string            `json:"delivery_disposition,omitempty"`
}

// InternalMailAskRequest binds POST /internal/v1/mail/ask.
type InternalMailAskRequest struct {
	To             string          `json:"to"`
	Question       string          `json:"question"`
	Payload        json.RawMessage `json:"payload"`
	SwarmID        *string         `json:"swarm_id"`
	ThreadID       *string         `json:"thread_id"`
	WorktreeID     *string         `json:"worktree_id"`
	Wait           bool            `json:"wait"`
	TimeoutSeconds *float64        `json:"timeout_seconds"`
	Traceparent    *string         `json:"traceparent"`
	Tracestate     *string         `json:"tracestate"`
}

// InternalMailAskResponse is the envelope for POST /internal/v1/mail/ask.
type InternalMailAskResponse struct {
	OK       bool                `json:"ok"`
	Status   svc.MailAskStatus   `json:"status"`
	WakeMode svc.MailWakeMode    `json:"wake_mode"`
	Message  svc.BotMessageView  `json:"message"`
	Reply    *svc.BotMessageView `json:"reply,omitempty"`
}

// InternalMailInboxRequest binds POST /internal/v1/mail/inbox.
type InternalMailInboxRequest struct {
	SwarmID      *string `json:"swarm_id"`
	MarkConsumed bool    `json:"mark_consumed"`
	Limit        *int    `json:"limit"`
}

// InternalMailInboxResponse is the envelope for POST /internal/v1/mail/inbox.
type InternalMailInboxResponse struct {
	OK    bool                 `json:"ok"`
	Items []svc.BotMessageView `json:"items"`
}

// InternalMailReplyRequest binds POST /internal/v1/mail/reply.
type InternalMailReplyRequest struct {
	ReplyToMsgID string          `json:"reply_to_msg_id"`
	Body         string          `json:"body"`
	Payload      json.RawMessage `json:"payload"`
	SwarmID      *string         `json:"swarm_id"`
	Traceparent  *string         `json:"traceparent"`
	Tracestate   *string         `json:"tracestate"`
}

// InternalMailReplyResponse is the envelope for POST /internal/v1/mail/reply.
type InternalMailReplyResponse struct {
	OK                  bool               `json:"ok"`
	Message             svc.BotMessageView `json:"message"`
	WokeSessionID       *string            `json:"woke_session_id,omitempty"`
	WokeRunID           *string            `json:"woke_run_id,omitempty"`
	DeliveryDisposition *string            `json:"delivery_disposition,omitempty"`
}
