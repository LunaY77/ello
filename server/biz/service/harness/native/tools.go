package native

// In-process domain control tools (Bot Memory, WorkItems, AskUser) and
// Fail-Closed Inbox HITL approval bridge for NativeAdapter.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/permission/shell"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/builtin"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// DomainServices supplies optional in-process business service dependencies
// for Native Adapter tool callbacks and Inbox HITL approval suspension/resumption.
type DomainServices struct {
	Memory     *memory.Service
	WorkItems  *workitem.Service
	Inbox      *botinbox.Service
	AskWaiters *botinbox.AskWaiterRegistry
}

// NewInboxInteractiveApprover constructs a Fail-Closed interactive HITL approver
// backed by InboxService and AskWaiterRegistry. Waiters are pre-registered
// before persisting the pending `cmd` Inbox item to prevent lost wakeups.
func NewInboxInteractiveApprover(
	inbox *botinbox.Service,
	waiters *botinbox.AskWaiterRegistry,
) func(ctx context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
	return func(ctx context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
		if inbox == nil || waiters == nil {
			return core.ApprovalDecision{Approved: false, Reason: "Interactive approval inbox is not configured."}, nil
		}
		cmdText, riskLevel, payload, err := buildCmdInboxPayload(req)
		if err != nil {
			return core.ApprovalDecision{Approved: false, Reason: err.Error()}, nil
		}
		itemID, err := constants.NewPrefixedID(constants.PrefixInboxItem)
		if err != nil {
			return core.ApprovalDecision{Approved: false, Reason: "Failed to allocate approval request ID: " + err.Error()}, nil
		}
		ch, cancelWaiter := waiters.RegisterWithCancel(itemID)
		defer cancelWaiter()

		sessID := req.SessionID
		runID := req.RunID
		callID := req.RequestID
		created, err := inbox.CreateItem(ctx, botinbox.CreateItemInput{
			ID:        itemID,
			Kind:      botinbox.KindCmd,
			BotID:     req.BotID,
			SessionID: &sessID,
			RunID:     &runID,
			CallID:    &callID,
			Title:     botinbox.FormatCmdTitle(req.ToolName, cmdText),
			Summary:   cmdText,
			Payload:   payload,
		})
		if err != nil {
			return core.ApprovalDecision{Approved: false, Reason: "Failed to persist approval request: " + err.Error()}, nil
		}
		if req.OnRequested != nil && created != nil {
			var argsHash string
			if created.ArgsHash != nil {
				argsHash = *created.ArgsHash
			}
			req.OnRequested(core.ApprovalRequestedEventPayload{
				RequestID:   req.RequestID,
				InboxItemID: created.ID,
				ToolName:    req.ToolName,
				Arguments:   core.NormalizeJSONObjectRaw(req.RawArguments),
				Summary:     created.Summary,
				ArgsHash:    argsHash,
				Revision:    created.Revision,
				RiskLevel:   riskLevel,
			})
		}
		return waitInboxApprovalDecision(ctx, ch)
	}
}

func buildCmdInboxPayload(req core.ApprovalRequest) (string, string, json.RawMessage, error) {
	cmdText := extractApprovalCommandText(req)
	commandOrArgs := req.RawArguments
	trimmedArgs := strings.TrimSpace(string(commandOrArgs))
	if len(trimmedArgs) == 0 || trimmedArgs[0] != '{' || !json.Valid(commandOrArgs) {
		encoded, err := json.Marshal(cmdText)
		if err != nil {
			return "", "", nil, fmt.Errorf("failed to encode approval command: %w", err)
		}
		commandOrArgs = json.RawMessage(encoded)
	}
	targetPaths := permission.CollectPaths(req.Arguments, permission.RiskMetadata{})
	if targetPaths == nil {
		targetPaths = []string{}
	}
	var cwdPtr *string
	if trimmedCWD := strings.TrimSpace(req.CWD); trimmedCWD != "" {
		cwdPtr = &trimmedCWD
	}
	riskLevel := string(shell.RiskL2)
	payload, err := json.Marshal(struct {
		Tool          string          `json:"tool"`
		CommandOrArgs json.RawMessage `json:"command_or_args"`
		CWD           *string         `json:"cwd,omitempty"`
		RiskLevel     string          `json:"risk_level"`
		TargetPaths   []string        `json:"target_paths"`
	}{
		Tool:          req.ToolName,
		CommandOrArgs: commandOrArgs,
		CWD:           cwdPtr,
		RiskLevel:     riskLevel,
		TargetPaths:   targetPaths,
	})
	if err != nil {
		return "", "", nil, fmt.Errorf("failed to encode approval payload: %w", err)
	}
	return cmdText, riskLevel, json.RawMessage(payload), nil
}

func waitInboxApprovalDecision(ctx context.Context, ch <-chan *botinbox.ResolutionResult) (core.ApprovalDecision, error) {
	select {
	case res := <-ch:
		if res != nil && res.Outcome == botinbox.OutcomeApproved {
			return core.ApprovalDecision{
				Approved:      true,
				Reason:        "Approved via Inbox.",
				RememberScope: extractInboxRememberScope(res.Resolution),
			}, nil
		}
		reason := "Denied by user."
		if res != nil && res.Outcome != "" {
			reason = fmt.Sprintf("Approval %s.", res.Outcome)
		}
		return core.ApprovalDecision{Approved: false, Reason: reason}, nil
	case <-ctx.Done():
		return core.ApprovalDecision{Approved: false, Reason: "Approval cancelled before user response."}, nil
	}
}

func extractInboxRememberScope(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		RememberScope string `json:"remember_scope"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.RememberScope)
}

func buildNativeApprovalHook(req core.RunRequest, redactor *eventbus.SecretRedactor) agent.ApprovalHook {
	bridge := req.Approval
	hasExternalBridge := bridge != nil
	if !hasExternalBridge {
		roots := req.Boundary.Roots
		if len(roots) == 0 && req.Boundary.CWD != "" {
			roots = []string{req.Boundary.CWD}
		}
		bridge = &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{
				CWD:             req.Boundary.CWD,
				AllowedRoots:    roots,
				AllowFullAccess: req.Boundary.AllowFullAccess,
			},
		}
	}
	return agent.ApprovalHookFunc(func(ctx context.Context, areq agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if isInternalControlTool(areq.ToolName) {
			return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
		}
		requestID := "apr_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		toolInput := permission.ToolInputFromJSON(areq.Arguments)
		rawArgs := json.RawMessage(`{}`)
		if len(areq.Arguments) > 0 && json.Valid(areq.Arguments) {
			rawArgs = areq.Arguments
		}
		approvalReq := core.ApprovalRequest{
			RequestID:       requestID,
			RunID:           req.RunID,
			SessionID:       req.SessionID,
			BotID:           req.BotID,
			HarnessID:       sse.HarnessNative,
			ToolName:        areq.ToolName,
			Arguments:       toolInput,
			RawArguments:    rawArgs,
			PermissionMode:  req.PermissionMode,
			CWD:             req.Boundary.CWD,
			Roots:           slices.Clone(req.Boundary.Roots),
			AllowFullAccess: req.Boundary.AllowFullAccess,
		}
		if pre, handled := precheckPermissionBridge(ctx, bridge, approvalReq); handled {
			if pre.Approved {
				return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
			}
			return agent.ApprovalDecision{
				Action: agent.ApprovalDeny,
				Reason: redactor.RedactText(pre.Reason),
			}, nil
		}
		if !hasExternalBridge {
			return agent.ApprovalDecision{
				Action: agent.ApprovalDeny,
				Reason: "Tool execution denied: no interactive approval bridge configured.",
			}, nil
		}

		return resolveInteractiveApproval(ctx, req, approvalReq, redactor)
	})
}

func resolveInteractiveApproval(
	ctx context.Context,
	req core.RunRequest,
	approvalReq core.ApprovalRequest,
	redactor *eventbus.SecretRedactor,
) (agent.ApprovalDecision, error) {
	dec := core.DecideApprovalWithEvents(
		ctx,
		req,
		redactor,
		sse.HarnessNative,
		approvalReq.RequestID,
		approvalReq.ToolName,
		approvalReq.Arguments,
		approvalReq.RawArguments,
	)
	if !dec.Approved {
		reason := strings.TrimSpace(dec.Reason)
		if reason == "" {
			reason = "Tool execution denied by approval policy."
		}
		return agent.ApprovalDecision{Action: agent.ApprovalDeny, Reason: redactor.RedactText(reason)}, nil
	}
	if len(dec.ModifiedArguments) > 0 {
		return agent.ApprovalDecision{
			Action:            agent.ApprovalModify,
			ModifiedArguments: dec.ModifiedArguments,
		}, nil
	}
	return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
}

func precheckPermissionBridge(ctx context.Context, bridge core.ApprovalBridge, req core.ApprovalRequest) (core.ApprovalDecision, bool) {
	pb, ok := bridge.(*core.PermissionApprovalBridge)
	if !ok || pb == nil || pb.Engine == nil {
		return core.ApprovalDecision{}, false
	}
	policy := pb.EffectivePolicy(req)
	decision, err := pb.Engine.Decide(ctx, policy, req.PermissionMode, req.ToolName, req.Arguments, nil, "")
	if err != nil {
		return core.ApprovalDecision{Approved: false, Reason: err.Error()}, true
	}
	switch decision.Action {
	case permission.ActionAllow:
		return core.ApprovalDecision{Approved: true}, true
	case permission.ActionHardBlockedL3, permission.ActionDeny:
		return core.ApprovalDecision{Approved: false, Reason: decision.Reason}, true
	case permission.ActionAsk:
		if pb.MatchPreApproved(req, policy) {
			return core.ApprovalDecision{Approved: true, Reason: "Approved via remembered session rule."}, true
		}
		return core.ApprovalDecision{}, false
	default:
		return core.ApprovalDecision{Approved: false, Reason: decision.Reason}, true
	}
}

func isInternalControlTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "ask_user", "item_read", "item_create", "item_update", "item_comment", "spawn_subagent":
		return true
	default:
		return false
	}
}

func extractApprovalCommandText(req core.ApprovalRequest) string {
	if cmd, ok := req.Arguments.StringField("command"); ok && strings.TrimSpace(cmd) != "" {
		return strings.TrimSpace(cmd)
	}
	if cmd, ok := req.Arguments.StringField("CommandLine"); ok && strings.TrimSpace(cmd) != "" {
		return strings.TrimSpace(cmd)
	}
	if p, ok := req.Arguments.StringField("file_path"); ok && strings.TrimSpace(p) != "" {
		return req.ToolName + " " + strings.TrimSpace(p)
	}
	if p, ok := req.Arguments.StringField("path"); ok && strings.TrimSpace(p) != "" {
		return req.ToolName + " " + strings.TrimSpace(p)
	}
	return req.ToolName
}

// --- Bot Memory & Domain Control Tools ---

type botMemoryBridge struct {
	svc       *memory.Service
	botID     string
	projectID string
	sessionID string
	runID     string
}

func (m *botMemoryBridge) writeCaller() memory.WriteCaller {
	return memory.WriteCaller{
		IsAgentRun: true,
		BotID:      strings.TrimSpace(m.botID),
		SessionID:  strings.TrimSpace(m.sessionID),
		RunID:      strings.TrimSpace(m.runID),
	}
}

// Search queries Bot or bound Project memory topics through memory.Service.SearchMemory,
// forwarding IncludeArchive and IncludeSessions options directly to SQLite FTS5.
func (m *botMemoryBridge) Search(ctx context.Context, input builtin.MemorySearchInput) (builtin.MemorySearchResult, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemorySearchResult{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	scope, err := builtin.NormalizeMemoryScope(input.Scope)
	if err != nil {
		return builtin.MemorySearchResult{}, err
	}
	var projPtr *string
	if trimmedProj := strings.TrimSpace(m.projectID); trimmedProj != "" {
		projPtr = &trimmedProj
	}
	if scope == builtin.MemoryScopeProject && projPtr == nil {
		return builtin.MemorySearchResult{}, agent.NewError(agent.ErrKindTool, "project memory scope requires a session bound to a project")
	}
	res, err := m.svc.SearchMemory(ctx, memory.SearchMemoryInput{
		Scope:           scope,
		BotID:           m.botID,
		ProjectID:       projPtr,
		Query:           input.Query,
		Limit:           input.Limit,
		IncludeArchive:  input.IncludeArchive,
		IncludeSessions: input.IncludeSessions,
	})
	if err != nil {
		return builtin.MemorySearchResult{}, err
	}
	if res == nil {
		return builtin.MemorySearchResult{Scope: scope}, nil
	}
	count := max(len(res.Items), len(res.Hits))
	hits := make([]builtin.MemorySearchHit, 0, count)
	for i := range count {
		var h builtin.MemorySearchHit
		h.Scope = res.Scope
		if i < len(res.Items) {
			it := res.Items[i]
			h.Topic = it.Topic
			h.Description = it.Description
			h.Type = it.Type
			h.Revision = it.Revision
			h.Path = it.URI
			if it.Scope != "" {
				h.Scope = it.Scope
			}
		}
		if i < len(res.Hits) {
			sh := res.Hits[i]
			if sh.Path != "" {
				h.Path = sh.Path
			}
			h.Snippet = sh.Snippet
			h.Score = sh.Score
		}
		hits = append(hits, h)
	}
	return builtin.MemorySearchResult{
		Scope: res.Scope,
		Hits:  hits,
	}, nil
}

// List returns visible Bot memory topic summaries and, when projectID is bound,
// shared project memory topic summaries tagged with Scope="project".
func (m *botMemoryBridge) List(ctx context.Context) ([]builtin.MemoryEntry, error) {
	if m.svc == nil || m.botID == "" {
		return nil, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	list, err := m.svc.ListBotMemory(ctx, m.botID, "", 200, true)
	if err != nil {
		return nil, err
	}
	out := make([]builtin.MemoryEntry, 0, len(list.Items)+8)
	for _, it := range list.Items {
		out = append(out, builtin.MemoryEntry{
			Name:        it.Name,
			Type:        string(it.Type),
			Description: it.Description,
			Revision:    it.Revision,
			Scope:       builtin.MemoryScopeBot,
			UpdatedAt:   it.UpdatedAt,
		})
	}
	if strings.TrimSpace(m.projectID) != "" {
		if projList, pErr := m.svc.ListProjectMemory(ctx, m.projectID, "", 200, true); pErr == nil && projList != nil {
			for _, it := range projList.Items {
				out = append(out, builtin.MemoryEntry{
					Name:        it.Name,
					Type:        string(it.Type),
					Description: it.Description,
					Revision:    it.Revision,
					Scope:       builtin.MemoryScopeProject,
					UpdatedAt:   it.UpdatedAt,
				})
			}
		}
	}
	return out, nil
}

func (m *botMemoryBridge) Read(ctx context.Context, name string) (builtin.MemoryEntry, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemoryEntry{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	trimmed := strings.TrimSpace(name)
	if topic, hasProjPrefix := strings.CutPrefix(trimmed, "project:"); hasProjPrefix {
		if strings.TrimSpace(m.projectID) == "" {
			return builtin.MemoryEntry{}, agent.NewError(agent.ErrKindTool, "project memory scope requires a session bound to a project")
		}
		detail, err := m.svc.GetProjectTopic(ctx, m.projectID, strings.TrimSpace(topic))
		if err != nil {
			return builtin.MemoryEntry{}, err
		}
		return toBuiltinMemoryEntry(detail, builtin.MemoryScopeProject), nil
	}
	detail, err := m.svc.GetBotTopic(ctx, m.botID, trimmed)
	if err == nil && detail != nil {
		return toBuiltinMemoryEntry(detail, builtin.MemoryScopeBot), nil
	}
	if strings.TrimSpace(m.projectID) != "" && errors.Is(err, errno.NotFound) {
		if projDetail, pErr := m.svc.GetProjectTopic(ctx, m.projectID, trimmed); pErr == nil && projDetail != nil {
			return toBuiltinMemoryEntry(projDetail, builtin.MemoryScopeProject), nil
		}
	}
	return builtin.MemoryEntry{}, err
}

func toBuiltinMemoryEntry(detail *memory.TopicDetail, scope string) builtin.MemoryEntry {
	return builtin.MemoryEntry{
		Name:        detail.Name,
		Type:        string(detail.Type),
		Description: detail.Description,
		Revision:    detail.Revision,
		Scope:       scope,
		UpdatedAt:   detail.UpdatedAt,
		Body:        detail.Body,
	}
}

func (m *botMemoryBridge) Write(ctx context.Context, input builtin.MemoryWriteInput) (builtin.MemoryWriteResult, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemoryWriteResult{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	var expRev *string
	if trimmed := strings.TrimSpace(input.ExpectedRevision); trimmed != "" {
		expRev = &trimmed
	}
	put := memory.PutTopicInput{
		Description:      input.Description,
		Type:             memory.Type(input.Type),
		Body:             input.Body,
		ExpectedRevision: expRev,
		Caller:           m.writeCaller(),
	}
	var (
		detail *memory.TopicDetail
		err    error
	)
	scope, sErr := builtin.NormalizeMemoryScope(input.Scope)
	if sErr != nil {
		return builtin.MemoryWriteResult{}, sErr
	}
	if scope == builtin.MemoryScopeProject {
		if strings.TrimSpace(m.projectID) == "" {
			return builtin.MemoryWriteResult{}, agent.NewError(agent.ErrKindTool, "project memory scope requires a session bound to a project")
		}
		detail, err = m.svc.PutProjectTopic(ctx, m.projectID, input.Name, put)
	} else {
		detail, err = m.svc.PutBotTopic(ctx, m.botID, input.Name, put)
	}
	if err != nil {
		return builtin.MemoryWriteResult{}, err
	}
	op := "updated"
	if detail.Status == memory.TopicStatusPendingApproval {
		op = "pending_approval"
	} else if expRev == nil {
		op = "created"
	}
	return builtin.MemoryWriteResult{
		Name:      detail.Name,
		Operation: op,
		Revision:  detail.Revision,
	}, nil
}

// Delete removes a Bot or project memory topic after optimistic revision,
// project write-role, and provenance governance verification.
func (m *botMemoryBridge) Delete(ctx context.Context, name, expectedRevision string) (builtin.MemoryWriteResult, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemoryWriteResult{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	caller := m.writeCaller()
	trimmed := strings.TrimSpace(name)
	if topic, hasProjPrefix := strings.CutPrefix(trimmed, "project:"); hasProjPrefix {
		if strings.TrimSpace(m.projectID) == "" {
			return builtin.MemoryWriteResult{}, agent.NewError(agent.ErrKindTool, "project memory scope requires a session bound to a project")
		}
		cleanTopic := strings.TrimSpace(topic)
		if err := m.svc.DeleteProjectTopicWithCaller(ctx, m.projectID, cleanTopic, expectedRevision, caller); err != nil {
			return builtin.MemoryWriteResult{}, err
		}
		return builtin.MemoryWriteResult{Name: cleanTopic, Operation: "deleted"}, nil
	}
	err := m.svc.DeleteBotTopicWithCaller(ctx, m.botID, trimmed, expectedRevision, caller)
	if err != nil && strings.TrimSpace(m.projectID) != "" && errors.Is(err, errno.NotFound) {
		pErr := m.svc.DeleteProjectTopicWithCaller(ctx, m.projectID, trimmed, expectedRevision, caller)
		if pErr == nil {
			return builtin.MemoryWriteResult{Name: trimmed, Operation: "deleted"}, nil
		}
		if !errors.Is(pErr, errno.NotFound) {
			return builtin.MemoryWriteResult{}, pErr
		}
	}
	if err != nil {
		return builtin.MemoryWriteResult{}, err
	}
	return builtin.MemoryWriteResult{
		Name:      trimmed,
		Operation: "deleted",
	}, nil
}

type domainFuncTool struct {
	name           string
	description    string
	schema         json.RawMessage
	readOnly       bool
	concurrentSafe bool
	execFn         func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error)
}

// Name returns the registered tool identifier.
func (t *domainFuncTool) Name() string { return t.name }

// Description returns the human-readable tool description.
func (t *domainFuncTool) Description() string { return t.description }

// Schema returns the strict JSON Schema for tool arguments.
func (t *domainFuncTool) Schema() json.RawMessage { return t.schema }

// ReadOnly reports whether the tool only reads state.
func (t *domainFuncTool) ReadOnly() bool { return t.readOnly }

// ConcurrentSafe reports whether concurrent execution is safe.
func (t *domainFuncTool) ConcurrentSafe() bool { return t.concurrentSafe }

// Timeout returns 0 so the scheduler applies default lifecycle bounds.
func (t *domainFuncTool) Timeout() time.Duration { return 0 }

// Execute invokes the bound domain tool callback.
func (t *domainFuncTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	return t.execFn(ctx, rawArgs)
}

func registerDomainControlTools(reg *tool.Registry, svc DomainServices, req core.RunRequest) error {
	if svc.WorkItems != nil {
		tools := []tool.Tool{
			newWorkItemReadTool(svc.WorkItems),
			newWorkItemCreateTool(svc.WorkItems, req),
			newWorkItemUpdateTool(svc.WorkItems),
			newWorkItemCommentTool(svc.WorkItems, req.BotID),
		}
		for _, t := range tools {
			if err := reg.Replace(t); err != nil {
				return err
			}
		}
	}
	if svc.Inbox != nil && svc.AskWaiters != nil {
		if err := reg.Replace(newAskUserTool(svc.Inbox, svc.AskWaiters, req)); err != nil {
			return err
		}
	}
	return nil
}

var itemReadSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "item_id": {"type": "string", "minLength": 1}
  },
  "required": ["item_id"],
  "additionalProperties": false
}`)

func newWorkItemReadTool(svc *workitem.Service) tool.Tool {
	return &domainFuncTool{
		name:           "item_read",
		description:    "Read a work item's status, description, links, and comments.",
		schema:         itemReadSchema,
		readOnly:       true,
		concurrentSafe: true,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid item_read arguments", err)
			}
			detail, err := svc.GetItem(ctx, strings.TrimSpace(args.ItemID))
			if err != nil {
				return tool.Result{}, err
			}
			raw, err := json.Marshal(detail)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Content: string(raw), Summary: detail.Title}, nil
		},
	}
}

var itemCreateSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "title": {"type": "string", "minLength": 1},
    "description": {"type": "string"},
    "done_means": {"type": "string"},
    "owner_bot_id": {"type": "string"},
    "status": {"type": "string", "enum": ["planned", "in_progress"]},
    "priority": {"type": "string", "enum": ["p0", "p1", "p2", "p3"]}
  },
  "required": ["title"],
  "additionalProperties": false
}`)

func newWorkItemCreateTool(svc *workitem.Service, req core.RunRequest) tool.Tool {
	return &domainFuncTool{
		name:        "item_create",
		description: "Create a tracked work item in Ello WorkItemService.",
		schema:      itemCreateSchema,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				Title       string `json:"title"`
				Description string `json:"description"`
				DoneMeans   string `json:"done_means"`
				OwnerBotID  string `json:"owner_bot_id"`
				Status      string `json:"status"`
				Priority    string `json:"priority"`
			}
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid item_create arguments", err)
			}
			ownerID := strings.TrimSpace(args.OwnerBotID)
			if ownerID == "" {
				ownerID = req.BotID
			}
			sessID := req.SessionID
			created, err := svc.CreateItem(ctx, workitem.CreateInput{
				Title:       args.Title,
				Description: args.Description,
				DoneMeans:   args.DoneMeans,
				OwnerBotID:  ownerID,
				SessionID:   &sessID,
				Status:      workitem.Status(args.Status),
				Priority:    workitem.Priority(args.Priority),
			})
			if err != nil {
				return tool.Result{}, err
			}
			raw, err := json.Marshal(created)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Content: string(raw), Summary: created.ID}, nil
		},
	}
}

var itemUpdateSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "item_id": {"type": "string", "minLength": 1},
    "expected_revision": {"type": "integer", "minimum": 1},
    "status": {"type": "string", "enum": ["planned", "in_progress", "needs_you", "waiting", "done", "cancelled"]},
    "title": {"type": "string"},
    "description": {"type": "string"},
    "waiting_note": {"type": "string"},
    "priority": {"type": "string", "enum": ["p0", "p1", "p2", "p3"]}
  },
  "required": ["item_id"],
  "additionalProperties": false
}`)

func newWorkItemUpdateTool(svc *workitem.Service) tool.Tool {
	return &domainFuncTool{
		name:        "item_update",
		description: "Update a work item's status, fields, or priority.",
		schema:      itemUpdateSchema,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				ItemID           string  `json:"item_id"`
				ExpectedRevision *int64  `json:"expected_revision"`
				Status           *string `json:"status"`
				Title            *string `json:"title"`
				Description      *string `json:"description"`
				WaitingNote      *string `json:"waiting_note"`
				Priority         *string `json:"priority"`
			}
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid item_update arguments", err)
			}
			rev := int64(0)
			if args.ExpectedRevision != nil {
				rev = *args.ExpectedRevision
			} else {
				cur, err := svc.GetItem(ctx, strings.TrimSpace(args.ItemID))
				if err != nil {
					return tool.Result{}, err
				}
				rev = cur.Revision
			}
			in := workitem.UpdateInput{
				ExpectedRevision: rev,
				Title:            args.Title,
				Description:      args.Description,
			}
			if args.Status != nil {
				st := workitem.Status(*args.Status)
				in.Status = &st
			}
			if args.WaitingNote != nil {
				in.SetWaitingNote = true
				in.WaitingNote = args.WaitingNote
			}
			if args.Priority != nil {
				pr := workitem.Priority(*args.Priority)
				in.Priority = &pr
			}
			updated, err := svc.UpdateItem(ctx, strings.TrimSpace(args.ItemID), in)
			if err != nil {
				return tool.Result{}, err
			}
			raw, err := json.Marshal(updated)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Content: string(raw), Summary: updated.ID + " " + string(updated.Status)}, nil
		},
	}
}

var itemCommentSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "item_id": {"type": "string", "minLength": 1},
    "text": {"type": "string", "minLength": 1}
  },
  "required": ["item_id", "text"],
  "additionalProperties": false
}`)

func newWorkItemCommentTool(svc *workitem.Service, botID string) tool.Tool {
	return &domainFuncTool{
		name:        "item_comment",
		description: "Append a progress or verdict comment onto a work item.",
		schema:      itemCommentSchema,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				ItemID string `json:"item_id"`
				Text   string `json:"text"`
			}
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid item_comment arguments", err)
			}
			author := botID
			comment, err := svc.AddComment(ctx, strings.TrimSpace(args.ItemID), workitem.CreateCommentInput{
				AuthorKind:  workitem.CommentAuthorBot,
				AuthorBotID: &author,
				Body:        args.Text,
			})
			if err != nil {
				return tool.Result{}, err
			}
			raw, err := json.Marshal(comment)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Content: string(raw), Summary: comment.ID}, nil
		},
	}
}

var askUserSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "question": {"type": "string", "minLength": 1},
    "options": {
      "type": "array",
      "minItems": 2,
      "items": {
        "type": "object",
        "properties": {
          "id": {"type": "string", "minLength": 1},
          "label": {"type": "string", "minLength": 1},
          "description": {"type": "string"},
          "recommended": {"type": "boolean"}
        },
        "required": ["id", "label"],
        "additionalProperties": false
      }
    },
    "multi_select": {"type": "boolean"},
    "allow_note": {"type": "boolean"}
  },
  "required": ["question", "options"],
  "additionalProperties": false
}`)

func newAskUserTool(inbox *botinbox.Service, waiters *botinbox.AskWaiterRegistry, req core.RunRequest) tool.Tool {
	return &domainFuncTool{
		name:        "ask_user",
		description: "Suspend execution and ask the user a structured choice question via Inbox.",
		schema:      askUserSchema,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				Question    string                  `json:"question"`
				Options     []botinbox.ChoiceOption `json:"options"`
				MultiSelect bool                    `json:"multi_select"`
				AllowNote   bool                    `json:"allow_note"`
			}
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid ask_user arguments", err)
			}
			payloadRaw, err := json.Marshal(args)
			if err != nil {
				return tool.Result{}, err
			}
			itemID, err := constants.NewPrefixedID(constants.PrefixInboxItem)
			if err != nil {
				return tool.Result{}, err
			}
			ch, cancelWaiter := waiters.RegisterWithCancel(itemID)
			defer cancelWaiter()

			sessID := req.SessionID
			runID := req.RunID
			if _, err := inbox.CreateItem(ctx, botinbox.CreateItemInput{
				ID:        itemID,
				Kind:      botinbox.KindChoice,
				BotID:     req.BotID,
				SessionID: &sessID,
				RunID:     &runID,
				Title:     botinbox.FormatChoiceTitle(args.Question),
				Summary:   "等待你确认事项",
				Payload:   json.RawMessage(payloadRaw),
			}); err != nil {
				return tool.Result{}, err
			}

			select {
			case res := <-ch:
				if res == nil {
					return tool.Result{}, agent.NewError(agent.ErrKindCancelled, "user question dismissed without resolution")
				}
				raw, mErr := json.Marshal(res)
				if mErr != nil {
					return tool.Result{}, mErr
				}
				return tool.Result{Content: string(raw), Summary: string(res.Outcome)}, nil
			case <-ctx.Done():
				return tool.Result{}, ctx.Err()
			}
		},
	}
}
