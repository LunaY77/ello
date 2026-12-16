package harness

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/builtin"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/constants"
)

// NativeDomainServices supplies optional in-process business service dependencies
// for NativeAdapter tool callbacks and Inbox HITL approval suspension/resumption.
type NativeDomainServices struct {
	Memory     *botsvc.MemoryService
	WorkItems  *botsvc.WorkItemService
	Inbox      *botsvc.InboxService
	AskWaiters *botsvc.AskWaiterRegistry
}

// botMemoryBridge adapts *botsvc.MemoryService directly to builtin.MemoryStore
// scoped to a single Bot (with optional project scope fallback).
type botMemoryBridge struct {
	svc       *botsvc.MemoryService
	botID     string
	projectID string
}

// List returns visible Bot memory topic summaries.
func (m *botMemoryBridge) List(ctx context.Context) ([]builtin.MemoryEntry, error) {
	if m.svc == nil || m.botID == "" {
		return nil, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	list, err := m.svc.ListBotMemory(ctx, m.botID, "", 200, true)
	if err != nil {
		return nil, err
	}
	out := make([]builtin.MemoryEntry, 0, len(list.Items))
	for _, it := range list.Items {
		out = append(out, builtin.MemoryEntry{
			Name:        it.Name,
			Type:        string(it.Type),
			Description: it.Description,
			Revision:    it.Revision,
			Scope:       "global",
			UpdatedAt:   it.UpdatedAt,
		})
	}
	return out, nil
}

// Read fetches a single Bot memory topic body and revision.
func (m *botMemoryBridge) Read(ctx context.Context, name string) (builtin.MemoryEntry, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemoryEntry{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	detail, err := m.svc.GetBotTopic(ctx, m.botID, name)
	if err != nil {
		return builtin.MemoryEntry{}, err
	}
	return builtin.MemoryEntry{
		Name:        detail.Name,
		Type:        string(detail.Type),
		Description: detail.Description,
		Revision:    detail.Revision,
		Scope:       "global",
		UpdatedAt:   detail.UpdatedAt,
		Body:        detail.Body,
	}, nil
}

// Write creates or updates a Bot (or Project) memory topic with optimistic locking.
func (m *botMemoryBridge) Write(ctx context.Context, input builtin.MemoryWriteInput) (builtin.MemoryWriteResult, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemoryWriteResult{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	var expRev *string
	if trimmed := strings.TrimSpace(input.ExpectedRevision); trimmed != "" {
		expRev = &trimmed
	}
	put := botsvc.PutTopicInput{
		Description:      input.Description,
		Type:             botsvc.MemoryType(input.Type),
		Body:             input.Body,
		ExpectedRevision: expRev,
	}
	var (
		detail *botsvc.MemoryTopicDetail
		err    error
	)
	if input.Scope == "project" && m.projectID != "" {
		detail, err = m.svc.PutProjectTopic(ctx, m.projectID, input.Name, put)
	} else {
		detail, err = m.svc.PutBotTopic(ctx, m.botID, input.Name, put)
	}
	if err != nil {
		return builtin.MemoryWriteResult{}, err
	}
	op := "updated"
	if expRev == nil {
		op = "created"
	}
	return builtin.MemoryWriteResult{
		Name:      detail.Name,
		Operation: op,
		Revision:  detail.Revision,
	}, nil
}

// Delete removes a Bot memory topic after optimistic revision verification.
func (m *botMemoryBridge) Delete(ctx context.Context, name, expectedRevision string) (builtin.MemoryWriteResult, error) {
	if m.svc == nil || m.botID == "" {
		return builtin.MemoryWriteResult{}, agent.NewError(agent.ErrKindTool, "bot memory service is not available")
	}
	if err := m.svc.DeleteBotTopic(ctx, m.botID, name, expectedRevision); err != nil {
		return builtin.MemoryWriteResult{}, err
	}
	return builtin.MemoryWriteResult{
		Name:      name,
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

// registerDomainControlTools mounts in-process WorkItem and AskUser tools onto reg.
func registerDomainControlTools(reg *tool.Registry, svc NativeDomainServices, req RunRequest) error {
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

func newWorkItemReadTool(svc *botsvc.WorkItemService) tool.Tool {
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
    "parent_item_id": {"type": "string"},
    "status": {"type": "string", "enum": ["planned", "in_progress"]},
    "priority": {"type": "string", "enum": ["p0", "p1", "p2", "p3"]}
  },
  "required": ["title"],
  "additionalProperties": false
}`)

func newWorkItemCreateTool(svc *botsvc.WorkItemService, req RunRequest) tool.Tool {
	return &domainFuncTool{
		name:        "item_create",
		description: "Create a tracked work item in Ello WorkItemService.",
		schema:      itemCreateSchema,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				Title        string  `json:"title"`
				Description  string  `json:"description"`
				DoneMeans    string  `json:"done_means"`
				OwnerBotID   string  `json:"owner_bot_id"`
				ParentItemID *string `json:"parent_item_id"`
				Status       string  `json:"status"`
				Priority     string  `json:"priority"`
			}
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid item_create arguments", err)
			}
			ownerID := strings.TrimSpace(args.OwnerBotID)
			if ownerID == "" {
				ownerID = req.BotID
			}
			sessID := req.SessionID
			created, err := svc.CreateItem(ctx, botsvc.CreateWorkItemInput{
				Title:        args.Title,
				Description:  args.Description,
				DoneMeans:    args.DoneMeans,
				OwnerBotID:   ownerID,
				ParentItemID: args.ParentItemID,
				SessionID:    &sessID,
				Status:       botsvc.WorkItemStatus(args.Status),
				Priority:     botsvc.WorkItemPriority(args.Priority),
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

func newWorkItemUpdateTool(svc *botsvc.WorkItemService) tool.Tool {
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
			in := botsvc.UpdateWorkItemInput{
				ExpectedRevision: rev,
				Title:            args.Title,
				Description:      args.Description,
			}
			if args.Status != nil {
				st := botsvc.WorkItemStatus(*args.Status)
				in.Status = &st
			}
			if args.WaitingNote != nil {
				in.SetWaitingNote = true
				in.WaitingNote = args.WaitingNote
			}
			if args.Priority != nil {
				pr := botsvc.WorkItemPriority(*args.Priority)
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

func newWorkItemCommentTool(svc *botsvc.WorkItemService, botID string) tool.Tool {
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
			comment, err := svc.AddComment(ctx, strings.TrimSpace(args.ItemID), botsvc.CreateWorkItemCommentInput{
				AuthorKind:  botsvc.CommentAuthorBot,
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

func newAskUserTool(inbox *botsvc.InboxService, waiters *botsvc.AskWaiterRegistry, req RunRequest) tool.Tool {
	return &domainFuncTool{
		name:        "ask_user",
		description: "Suspend execution and ask the user a structured choice question via Inbox.",
		schema:      askUserSchema,
		execFn: func(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
			var args struct {
				Question    string                `json:"question"`
				Options     []botsvc.ChoiceOption `json:"options"`
				MultiSelect bool                  `json:"multi_select"`
				AllowNote   bool                  `json:"allow_note"`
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
			ch := waiters.Register(itemID)
			defer waiters.Discard(itemID)

			sessID := req.SessionID
			runID := req.RunID
			if _, err := inbox.CreateItem(ctx, botsvc.CreateInboxItemInput{
				ID:        itemID,
				Kind:      botsvc.InboxKindChoice,
				BotID:     req.BotID,
				SessionID: &sessID,
				RunID:     &runID,
				Title:     args.Question,
				Summary:   "User decision required",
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
