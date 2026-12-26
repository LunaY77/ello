package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LunaY77/ello/cli/internal/transport"
)

// Ptr returns a heap-allocated pointer to v for populating optional generated DTO fields.
func Ptr[T any](v T) *T {
	return &v
}

// NonEmptyPtr returns a pointer to the trimmed string when non-empty, or nil when blank.
func NonEmptyPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// PositiveInt32Ptr returns a pointer to n when n > 0, or nil otherwise.
func PositiveInt32Ptr(n int32) *int32 {
	if n <= 0 {
		return nil
	}
	return &n
}

// DerefStr returns *p when non-nil, or the empty string otherwise.
func DerefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// HealthzResponse represents the payload returned by GET /healthz.
type HealthzResponse struct {
	OK            bool   `json:"ok"`
	Version       string `json:"version"`
	DesktopOnline bool   `json:"desktop_online"`
}

// Healthz probes the control-plane liveness endpoint.
func (c *Client) Healthz(ctx context.Context) (*HealthzResponse, error) {
	var resp HealthzResponse
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/healthz", nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("Healthz: %w", err)
	}
	return &resp, nil
}

// WithTimeout returns a shallow Client clone whose underlying transport uses
// the specified request timeout (used by blocking wait operations).
func (c *Client) WithTimeout(timeout time.Duration) *Client {
	if c == nil || timeout <= 0 {
		return c
	}
	return &Client{tr: c.tr.WithTimeout(timeout)}
}

// WithHeader returns a shallow Client clone with an extra HTTP request header
// attached (such as Idempotency-Key).
func (c *Client) WithHeader(key, value string) *Client {
	if c == nil {
		return nil
	}
	return &Client{tr: c.tr.WithHeader(key, value)}
}

// WithIdempotencyKey attaches the Idempotency-Key HTTP header when key is non-empty.
func (c *Client) WithIdempotencyKey(key string) *Client {
	if c == nil || strings.TrimSpace(key) == "" {
		return c
	}
	return c.WithHeader("Idempotency-Key", strings.TrimSpace(key))
}

// DoRawJSON executes an arbitrary authenticated JSON HTTP request against the
// control plane and returns the raw JSON response bytes (nil/empty on 204/HEAD).
func (c *Client) DoRawJSON(ctx context.Context, method, reqPath string, query url.Values, body any) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.tr.DoJSON(ctx, method, reqPath, query, body, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// StreamSSE subscribes to a control-plane Server-Sent Events stream using the
// client's authenticated transport with Timeout: 0 and read-idle watchdog.
func (c *Client) StreamSSE(
	ctx context.Context,
	reqPath string,
	query url.Values,
	opts transport.SSEOptions,
	onEvent func(transport.SSEEvent) error,
) error {
	return c.tr.StreamSSE(ctx, reqPath, query, opts, onEvent)
}

// UpdateAutomationPatch calls PATCH /v1/automations/:automation_id with exact
// JSON keys so explicit false booleans and explicit null resets are transmitted
// verbatim without omitempty stripping.
func (c *Client) UpdateAutomationPatch(ctx context.Context, automationID string, body map[string]any) (*AutomationView, error) {
	encodedID, err := encodePathParam("automation_id", strings.TrimSpace(automationID))
	if err != nil {
		return nil, fmt.Errorf("UpdateAutomation: %w", err)
	}
	var resp AutomationView
	if err := c.tr.DoJSON(ctx, http.MethodPatch, "/v1/automations/"+encodedID, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("UpdateAutomation: %w", err)
	}
	return &resp, nil
}

// GetWorkItemAttachmentBase64 fetches a work item attachment encoded as base64
// JSON from GET /v1/items/{item_id}/attachments/{attachment_id}?encoding=base64.
func (c *Client) GetWorkItemAttachmentBase64(ctx context.Context, itemID, attachmentID string) (map[string]any, error) {
	encItem, err := encodePathParam("item_id", itemID)
	if err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	encAtt, err := encodePathParam("attachment_id", attachmentID)
	if err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	q := url.Values{"encoding": []string{"base64"}}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/items/"+encItem+"/attachments/"+encAtt, q, nil, &resp); err != nil {
		return nil, fmt.Errorf("GetWorkItemAttachmentBase64: %w", err)
	}
	return resp, nil
}

// TerminalRunResult preserves the full workbench terminal run payload including
// exact exit_code=0, command_ok=false, ready_ms, and lease_level fields.
type TerminalRunResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	PGID           int32   `json:"pgid"`
	Name           string  `json:"name"`
	Reused         bool    `json:"reused"`
	LeaseID        string  `json:"lease_id"`
	LeaseLevel     string  `json:"lease_level"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	Exited         bool    `json:"exited"`
	ExitCode       *int32  `json:"exit_code,omitempty"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	TailOutput     string  `json:"tail_output,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
	CommandID      *string `json:"command_id,omitempty"`
	AckStatus      string  `json:"ack_status"`
}

// TerminalWaitResult preserves the full workbench terminal wait payload
// including boolean matched, exit_code=0, and command_ok=false fields.
type TerminalWaitResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	Name           string  `json:"name"`
	Matched        bool    `json:"matched"`
	Alive          bool    `json:"alive"`
	Exited         bool    `json:"exited"`
	ExitCode       *int32  `json:"exit_code"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	TailOutput     string  `json:"tail_output"`
	Output         string  `json:"output"`
	LeaseID        string  `json:"lease_id,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
}

// TerminalRun calls POST /v1/workbench/terminals/run using the generated
// request DTO while decoding the full workbench runtime response shape.
func (c *Client) TerminalRun(ctx context.Context, req *WorkbenchTerminalRunRequest) (*TerminalRunResult, error) {
	var resp TerminalRunResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/terminals/run", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalRun: %w", err)
	}
	return &resp, nil
}

// TerminalWait calls POST /v1/workbench/terminals/wait using the generated
// request DTO while decoding the full workbench runtime response shape.
func (c *Client) TerminalWait(ctx context.Context, req *WorkbenchTerminalWaitRequest) (*TerminalWaitResult, error) {
	var resp TerminalWaitResult
	if err := c.tr.DoJSON(ctx, http.MethodPost, "/v1/workbench/terminals/wait", nil, req, &resp); err != nil {
		return nil, fmt.Errorf("TerminalWait: %w", err)
	}
	return &resp, nil
}

// TerminalStage calls POST /v1/workbench/stage preserving exact runtime fields.
func (c *Client) TerminalStage(ctx context.Context, req *WorkbenchStageRequest) (map[string]any, error) {
	return c.postMap(ctx, "TerminalStage", "/v1/workbench/stage", req)
}

// TerminalList calls GET /v1/workbench/list preserving exited_hidden_count and non-nil slices.
func (c *Client) TerminalList(ctx context.Context, includeExited bool, botID, sessionID string) (map[string]any, error) {
	q := url.Values{}
	if includeExited {
		q.Set("include_exited", "true")
	}
	if strings.TrimSpace(botID) != "" {
		q.Set("bot_id", strings.TrimSpace(botID))
	}
	if strings.TrimSpace(sessionID) != "" {
		q.Set("session_id", strings.TrimSpace(sessionID))
	}
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodGet, "/v1/workbench/list", q, nil, &resp); err != nil {
		return nil, fmt.Errorf("TerminalList: %w", err)
	}
	return ensureMapSlices(resp, "leases", "terminals"), nil
}

// TerminalCleanup calls POST /v1/workbench/cleanup preserving the nested report object.
func (c *Client) TerminalCleanup(ctx context.Context, req *WorkbenchCleanupRequest) (map[string]any, error) {
	resp, err := c.postMap(ctx, "TerminalCleanup", "/v1/workbench/cleanup", req)
	if err != nil {
		return nil, err
	}
	if report, ok := resp["report"].(map[string]any); ok {
		ensureMapSlices(report, "cleaned_leases", "terminated_terminals", "released_ports", "errors")
	}
	return resp, nil
}

// AskUserRaw calls POST /internal/v1/ask and returns the decoded JSON map so
// timeout cancellation metadata (cancelled=true) is preserved verbatim.
func (c *Client) AskUserRaw(ctx context.Context, req *AskUserRequest) (map[string]any, error) {
	return c.postMap(ctx, "AskUserRaw", "/internal/v1/ask", req)
}

// ProposeBotSoulEdit calls POST /internal/v1/bots/soul/propose and returns the
// decoded JSON map so explicit false booleans (such as approved: false on
// rejection) and zero line counts are preserved verbatim.
func (c *Client) ProposeBotSoulEdit(ctx context.Context, req *InternalProposeBotSoulEditRequest) (map[string]any, error) {
	return c.postMap(ctx, "ProposeBotSoulEdit", "/internal/v1/bots/soul/propose", req)
}

// BrowserBatchRequest executes a sequence of actions via POST /internal/v1/browser/batch
// preserving explicit bail=false and verbatim JSON step objects.
type BrowserBatchRequest struct {
	BrowserTabID string          `json:"browser_tab_id"`
	Steps        json.RawMessage `json:"steps"`
	Bail         bool            `json:"bail"`
	ExpectURL    string          `json:"expect_url,omitempty"`
}

// InternalBrowserPost posts a browser bridge action to /internal/v1/browser/<action>.
func (c *Client) InternalBrowserPost(ctx context.Context, action string, body any) (map[string]any, error) {
	return c.postMap(ctx, "InternalBrowserPost("+action+")", "/internal/v1/browser/"+action, body)
}

func (c *Client) postMap(ctx context.Context, op, routePath string, body any) (map[string]any, error) {
	var resp map[string]any
	if err := c.tr.DoJSON(ctx, http.MethodPost, routePath, nil, body, &resp); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return resp, nil
}

func ensureMapSlices(m map[string]any, keys ...string) map[string]any {
	if m == nil {
		m = map[string]any{}
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok || m[k] == nil {
			m[k] = []any{}
		}
	}
	return m
}
