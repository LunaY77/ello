package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const publicWorkflowsPrefix = "/v1/workflows"

// WorkflowExactView preserves explicit boolean and nullable fields from
// GET/POST/PATCH /v1/workflows without omitempty dropping false values.
type WorkflowExactView struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	BotID             string  `json:"bot_id"`
	ProjectID         *string `json:"project_id,omitempty"`
	WorktreeID        *string `json:"worktree_id,omitempty"`
	TriggerKind       string  `json:"trigger_kind"`
	ScheduleExpr      *string `json:"schedule_expr,omitempty"`
	Timezone          string  `json:"timezone"`
	OverlapPolicy     string  `json:"overlap_policy"`
	PrecheckCmd       *string `json:"precheck_cmd,omitempty"`
	PrecheckTimeoutS  int64   `json:"precheck_timeout_s"`
	Prompt            string  `json:"prompt"`
	DeliveryPolicy    string  `json:"delivery_policy"`
	TargetConnectorID *string `json:"target_connector_id,omitempty"`
	TargetPeerID      *string `json:"target_peer_id,omitempty"`
	Enabled           bool    `json:"enabled"`
	NextFireAt        *string `json:"next_fire_at,omitempty"`
	LastRunID         *string `json:"last_run_id,omitempty"`
	LastRunAt         *string `json:"last_run_at,omitempty"`
	LastStatus        string  `json:"last_status"`
	Revision          int64   `json:"revision"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
	Once              bool    `json:"once,omitempty"`
	DeadlineAt        *string `json:"deadline_at,omitempty"`
	WorkItemID        *string `json:"work_item_id,omitempty"`
}

// WorkflowPageExact is the paginated response returned by GET /v1/workflows.
type WorkflowPageExact struct {
	Items      []WorkflowExactView `json:"items"`
	NextCursor *string             `json:"next_cursor,omitempty"`
	HasMore    bool                `json:"has_more"`
}

// WorkflowRunExactView represents a single workflow execution record.
type WorkflowRunExactView struct {
	ID             string  `json:"id"`
	WorkflowID     string  `json:"workflow_id"`
	SessionID      *string `json:"session_id,omitempty"`
	RunID          *string `json:"run_id,omitempty"`
	TriggerSource  string  `json:"trigger_source"`
	Status         string  `json:"status"`
	PrecheckExit   *int64  `json:"precheck_exit,omitempty"`
	PrecheckOutput *string `json:"precheck_output,omitempty"`
	DeliveryStatus *string `json:"delivery_status,omitempty"`
	DeliveryReason *string `json:"delivery_reason,omitempty"`
	OutputPreview  *string `json:"output_preview,omitempty"`
	OutputSummary  *string `json:"output_summary,omitempty"`
	DurationMS     *int64  `json:"duration_ms,omitempty"`
	ErrorMessage   *string `json:"error_message,omitempty"`
	StartedAt      string  `json:"started_at"`
	EndedAt        *string `json:"ended_at,omitempty"`
}

// WorkflowRunPageExact is the paginated response returned by GET /v1/workflows/:wf_id/runs.
type WorkflowRunPageExact struct {
	Items      []WorkflowRunExactView `json:"items"`
	NextCursor *string                `json:"next_cursor,omitempty"`
	HasMore    bool                   `json:"has_more"`
}

// WorkflowTriggerExactResponse is returned by POST /v1/workflows/:wf_id/run.
type WorkflowTriggerExactResponse struct {
	WorkflowID          string  `json:"workflow_id"`
	WorkflowRunID       *string `json:"workflow_run_id,omitempty"`
	SessionID           *string `json:"session_id,omitempty"`
	Status              *string `json:"status,omitempty"`
	Accepted            bool    `json:"accepted"`
	Disposition         string  `json:"disposition"`
	ActiveWorkflowRunID *string `json:"active_workflow_run_id,omitempty"`
}

// WorkflowHarnessConstraintExact describes per-harness auth mode and active
// workflow safety guardrails.
type WorkflowHarnessConstraintExact struct {
	HarnessID                   string   `json:"harness_id"`
	AuthMode                    string   `json:"auth_mode"`
	SubscriptionGuardrailActive bool     `json:"subscription_guardrail_active"`
	MinIntervalSeconds          int64    `json:"min_interval_seconds"`
	AllowedOverlapPolicies      []string `json:"allowed_overlap_policies"`
	GuardrailNote               *string  `json:"guardrail_note,omitempty"`
}

// WorkflowConstraintsExactResponse is returned by GET /v1/workflows/constraints.
type WorkflowConstraintsExactResponse struct {
	BotID                   *string                          `json:"bot_id,omitempty"`
	ResolvedHarnessID       *string                          `json:"resolved_harness_id,omitempty"`
	CLIMinCadenceSeconds    int64                            `json:"cli_min_cadence_seconds"`
	AllowedTriggerKinds     []string                         `json:"allowed_trigger_kinds"`
	AllowedDeliveryPolicies []string                         `json:"allowed_delivery_policies"`
	AllowedOverlapPolicies  []string                         `json:"allowed_overlap_policies"`
	Harnesses               []WorkflowHarnessConstraintExact `json:"harnesses"`
}

// ListWorkflowsExact calls GET /v1/workflows with optional filters.
func (c *Client) ListWorkflowsExact(
	ctx context.Context,
	botID, triggerKind, cursor string,
	enabledOnly bool,
	limit int32,
) (*WorkflowPageExact, error) {
	query := make(url.Values)
	if v := strings.TrimSpace(botID); v != "" {
		query.Set("bot_id", v)
	}
	if enabledOnly {
		query.Set("enabled_only", "true")
	}
	if v := strings.TrimSpace(triggerKind); v != "" {
		query.Set("trigger_kind", v)
	}
	if v := strings.TrimSpace(cursor); v != "" {
		query.Set("cursor", v)
	}
	if limit > 0 {
		query.Set("limit", strconv.FormatInt(int64(limit), 10))
	}
	var resp WorkflowPageExact
	if err := c.tr.DoJSON(ctx, http.MethodGet, publicWorkflowsPrefix, query, nil, &resp); err != nil {
		return nil, fmt.Errorf("ListWorkflows: %w", err)
	}
	if resp.Items == nil {
		resp.Items = []WorkflowExactView{}
	}
	return &resp, nil
}

// GetWorkflowExact calls GET /v1/workflows/:wf_id.
func (c *Client) GetWorkflowExact(ctx context.Context, wfID string) (*WorkflowExactView, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("GetWorkflow: %w", err)
	}
	var resp WorkflowExactView
	if err := c.tr.DoJSON(ctx, http.MethodGet, publicWorkflowsPrefix+"/"+encodedID, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkflow: %w", err)
	}
	return &resp, nil
}

// CreateWorkflowExact calls POST /v1/workflows with exact JSON keys.
func (c *Client) CreateWorkflowExact(ctx context.Context, body map[string]any) (*WorkflowExactView, error) {
	var resp WorkflowExactView
	if err := c.tr.DoJSON(ctx, http.MethodPost, publicWorkflowsPrefix, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("CreateWorkflow: %w", err)
	}
	return &resp, nil
}

// UpdateWorkflowExact calls PATCH /v1/workflows/:wf_id with exact JSON keys
// so explicit false booleans and SQL NULL resets are transmitted verbatim.
func (c *Client) UpdateWorkflowExact(ctx context.Context, wfID string, body map[string]any) (*WorkflowExactView, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("UpdateWorkflow: %w", err)
	}
	var resp WorkflowExactView
	if err := c.tr.DoJSON(ctx, http.MethodPatch, publicWorkflowsPrefix+"/"+encodedID, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("UpdateWorkflow: %w", err)
	}
	return &resp, nil
}

// DeleteWorkflowExact calls DELETE /v1/workflows/:wf_id.
func (c *Client) DeleteWorkflowExact(ctx context.Context, wfID string) error {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return fmt.Errorf("DeleteWorkflow: %w", err)
	}
	if err := c.tr.DoJSON(ctx, http.MethodDelete, publicWorkflowsPrefix+"/"+encodedID, nil, nil, nil); err != nil {
		return fmt.Errorf("DeleteWorkflow: %w", err)
	}
	return nil
}

// RunWorkflowExact calls POST /v1/workflows/:wf_id/run.
func (c *Client) RunWorkflowExact(ctx context.Context, wfID string, body map[string]any) (*WorkflowTriggerExactResponse, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("RunWorkflow: %w", err)
	}
	var reqBody any
	if len(body) > 0 {
		reqBody = body
	}
	var resp WorkflowTriggerExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodPost, publicWorkflowsPrefix+"/"+encodedID+"/run", nil, reqBody, &resp); err != nil {
		return nil, fmt.Errorf("RunWorkflow: %w", err)
	}
	return &resp, nil
}

// ListWorkflowRunsExact calls GET /v1/workflows/:wf_id/runs.
func (c *Client) ListWorkflowRunsExact(ctx context.Context, wfID, cursor string, limit int32) (*WorkflowRunPageExact, error) {
	encodedID, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("ListWorkflowRuns: %w", err)
	}
	query := make(url.Values)
	if v := strings.TrimSpace(cursor); v != "" {
		query.Set("cursor", v)
	}
	if limit > 0 {
		query.Set("limit", strconv.FormatInt(int64(limit), 10))
	}
	var resp WorkflowRunPageExact
	if err := c.tr.DoJSON(ctx, http.MethodGet, publicWorkflowsPrefix+"/"+encodedID+"/runs", query, nil, &resp); err != nil {
		return nil, fmt.Errorf("ListWorkflowRuns: %w", err)
	}
	if resp.Items == nil {
		resp.Items = []WorkflowRunExactView{}
	}
	return &resp, nil
}

// GetWorkflowRunExact calls GET /v1/workflows/:wf_id/runs/:wfr_id.
func (c *Client) GetWorkflowRunExact(ctx context.Context, wfID, wfrID string) (*WorkflowRunExactView, error) {
	encodedWF, err := encodePathParam("wf_id", strings.TrimSpace(wfID))
	if err != nil {
		return nil, fmt.Errorf("GetWorkflowRun: %w", err)
	}
	encodedWFR, err := encodePathParam("wfr_id", strings.TrimSpace(wfrID))
	if err != nil {
		return nil, fmt.Errorf("GetWorkflowRun: %w", err)
	}
	var resp WorkflowRunExactView
	if err := c.tr.DoJSON(ctx, http.MethodGet, publicWorkflowsPrefix+"/"+encodedWF+"/runs/"+encodedWFR, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkflowRun: %w", err)
	}
	return &resp, nil
}

// GetWorkflowConstraintsExact calls GET /v1/workflows/constraints.
func (c *Client) GetWorkflowConstraintsExact(ctx context.Context, harnessID, botID string) (*WorkflowConstraintsExactResponse, error) {
	query := make(url.Values)
	if v := strings.TrimSpace(harnessID); v != "" {
		query.Set("harness_id", v)
	}
	if v := strings.TrimSpace(botID); v != "" {
		query.Set("bot_id", v)
	}
	var resp WorkflowConstraintsExactResponse
	if err := c.tr.DoJSON(ctx, http.MethodGet, publicWorkflowsPrefix+"/constraints", query, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkflowConstraints: %w", err)
	}
	if resp.Harnesses == nil {
		resp.Harnesses = []WorkflowHarnessConstraintExact{}
	}
	return &resp, nil
}
