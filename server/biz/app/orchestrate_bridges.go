package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// orchestrateSchedulerAdapter bridges orchestrate.RunSchedulerPort to session.Service.
type orchestrateSchedulerAdapter struct {
	db       *dal.DBPair
	sessions *sessionsvc.Service
}

var _ ports.RunSchedulerPort = (*orchestrateSchedulerAdapter)(nil)

// SubmitMessage submits a message turn into the target session scheduler.
func (a *orchestrateSchedulerAdapter) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return ports.RunSubmissionResult{}, errno.ServiceUnavailable.WithMessage("Session scheduler is not configured.")
	}
	inputID := strings.TrimSpace(req.InputID)
	if inputID == "" {
		inputID = constants.MustNewPrefixedID(constants.PrefixBotMessage)
	}
	res, err := a.sessions.Scheduler().SubmitMessage(
		ctx,
		req.SessionID, scheduler.RunInputItem{
			InputID:    inputID,
			Text:       req.Text,
			SourceKind: req.SourceKind,
		}, scheduler.DeliveryMode(req.DeliveryMode), req.TriggerKind,
		req.DispatchID,
	)
	if err != nil {
		return ports.RunSubmissionResult{}, err
	}
	return ports.RunSubmissionResult{
		RunID:       res.RunID,
		QueueItemID: res.QueueItemID,
		Disposition: string(res.Disposition),
	}, nil
}

// IsRunActive reports whether runID is currently active in SQLite runs state.
func (a *orchestrateSchedulerAdapter) IsRunActive(runID string) bool {
	if a == nil || a.db == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	r := a.db.ReaderQuery.Run
	row, err := r.WithContext(context.Background()).Where(r.ID.Eq(runID)).First()
	if err != nil || row == nil {
		return false
	}
	return row.Status == "running" || row.Status == "queued"
}

// ActiveRunID returns the active run ID for sessionID, if any.
func (a *orchestrateSchedulerAdapter) ActiveRunID(sessionID string) string {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return ""
	}
	if id := a.sessions.Scheduler().ActiveRunID(sessionID); id != nil {
		return *id
	}
	return ""
}

// ReleaseLLMSlot is a no-op hook when a run pauses for an asynchronous peer reply.
func (a *orchestrateSchedulerAdapter) ReleaseLLMSlot(_ context.Context, _, _, _, _ string) error {
	return nil
}

// ReacquireLLMSlot is a no-op hook when resuming after a peer wait completes.
func (a *orchestrateSchedulerAdapter) ReacquireLLMSlot(_ context.Context, _, _ string, _ int) error {
	return nil
}

// swarmWorktreeAdapter bridges orchestrate.WorktreePort to workspace.Service and DAL leases.
type swarmWorktreeAdapter struct {
	db        *dal.DBPair
	workspace *wssvc.Service
}

var _ ports.WorktreePort = (*swarmWorktreeAdapter)(nil)

// CreateChildWorktree allocates a new child Git worktree for a Swarm task.
func (a *swarmWorktreeAdapter) CreateChildWorktree(
	ctx context.Context,
	projectID string,
	parentWorktreeID *string,
	branch, displayName string,
) (string, error) {
	if a == nil || a.workspace == nil {
		return "", errno.ServiceUnavailable.WithMessage("Workspace service is not configured.")
	}
	res, err := a.workspace.CreateWorktree(ctx, projectID, wssvc.WorktreeCreateInput{
		Branch:           branch,
		DisplayName:      &displayName,
		ParentWorktreeID: parentWorktreeID,
	})
	if err != nil {
		return "", err
	}
	if res == nil || res.GetWorktree() == nil {
		return "", errno.InternalError.WithMessage("Created worktree response was empty.")
	}
	return res.GetWorktree().GetId(), nil
}

// AcquireLease records an exclusive or shared-readonly worktree lease for a dispatch.
func (a *swarmWorktreeAdapter) AcquireLease(ctx context.Context, worktreeID, holderDispatchID, holderSessionID, mode string) error {
	if a == nil || a.db == nil {
		return nil
	}
	leaseMode := firstNonEmptyStr(strings.TrimSpace(mode), "exclusive")
	holderKey := firstNonEmptyStr(holderDispatchID, holderSessionID)
	now := a.db.NowISO()
	return a.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		l := tx.WorktreeLease
		existing, err := l.WithContext(ctx).Where(l.WorktreeID.Eq(worktreeID)).Find()
		if err != nil {
			return nil, err
		}
		alreadyHeld, conflictErr := checkWorktreeLeaseConflict(existing, holderKey, leaseMode)
		if conflictErr != nil || alreadyHeld {
			return nil, conflictErr
		}
		return nil, l.WithContext(ctx).Create(&model.WorktreeLease{
			WorktreeID:       worktreeID,
			HolderKey:        holderKey,
			HolderDispatchID: optionalStrPtr(holderDispatchID),
			HolderSessionID:  optionalStrPtr(holderSessionID),
			Mode:             leaseMode,
			AcquiredAt:       now,
		})
	})
}

func checkWorktreeLeaseConflict(existing []*model.WorktreeLease, holderKey, leaseMode string) (alreadyHeld bool, err error) {
	for _, row := range existing {
		if row.HolderKey == holderKey {
			return true, nil
		}
		if row.Mode == "exclusive" || leaseMode == "exclusive" {
			return false, errno.WorkspaceConflict.WithMessage("Target worktree is leased by another active dispatch.")
		}
	}
	return false, nil
}

func firstNonEmptyStr(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func optionalStrPtr(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

// ReleaseDispatchLeases frees all worktree leases held by dispatchID.
func (a *swarmWorktreeAdapter) ReleaseDispatchLeases(ctx context.Context, dispatchID string) error {
	if a == nil || a.db == nil || strings.TrimSpace(dispatchID) == "" {
		return nil
	}
	return a.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		l := tx.WorktreeLease
		_, err := l.WithContext(ctx).Where(l.HolderDispatchID.Eq(dispatchID)).Delete()
		return nil, err
	})
}

// workflowInboxAdapter records workflow trigger/delivery failures into the Bot Inbox.
type workflowInboxAdapter struct {
	inbox *botinbox.Service
}

var _ ports.InboxFailureRecorder = (*workflowInboxAdapter)(nil)

// RecordFailure inserts a pending failure notice into the Inbox service.
func (a *workflowInboxAdapter) RecordFailure(ctx context.Context, in ports.InboxFailureInput) error {
	if a == nil || a.inbox == nil {
		return nil
	}
	payload := struct {
		RefID        string  `json:"ref_id"`
		ErrorCode    string  `json:"error_code"`
		ErrorMessage string  `json:"error_message"`
		ConnectorID  *string `json:"connector_id,omitempty"`
		HarnessID    *string `json:"harness_id,omitempty"`
		Retryable    bool    `json:"retryable"`
	}{
		RefID:        in.RefID,
		ErrorCode:    in.ErrorCode,
		ErrorMessage: in.ErrorMessage,
		ConnectorID:  in.ConnectorID,
		HarnessID:    in.HarnessID,
		Retryable:    in.Retryable,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = a.inbox.CreateItem(ctx, botinbox.CreateItemInput{
		Kind:      botinbox.KindFail,
		Title:     in.Title,
		Summary:   in.ErrorMessage,
		BotID:     in.BotID,
		SessionID: in.SessionID,
		RunID:     in.RunID,
		Payload:   raw,
	})
	return err
}

// workflowDeliveryAdapter routes workflow summaries through connector.Outbox.
type workflowDeliveryAdapter struct {
	outbox *core.Outbox
}

var _ ports.DeliveryPort = (*workflowDeliveryAdapter)(nil)

// Deliver enqueues and attempts delivery of a workflow run summary.
func (a *workflowDeliveryAdapter) Deliver(ctx context.Context, req ports.WorkflowDeliveryRequest) (ports.WorkflowDeliveryResult, error) {
	if a == nil || a.outbox == nil {
		msg := "Connector outbox is not configured."
		code := errno.ServiceUnavailable.Key
		return ports.WorkflowDeliveryResult{Delivered: false, ErrorCode: &code, ErrorMessage: &msg}, nil
	}
	item, err := a.outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: req.ConnectorID,
		PeerID:      req.PeerID,
		Text:        req.Summary,
		IdemKey:     req.IdemKey,
		Kind:        core.OutboxKindWorkflow,
		SessionID:   req.SessionID,
		RunID:       req.RunID,
		Metadata: map[string]string{
			"workflow_id":     req.WorkflowID,
			"workflow_run_id": req.WorkflowRunID,
			"is_alert":        strconv.FormatBool(req.IsAlert),
		},
	})
	if err != nil {
		appErr := errno.FromError(err)
		return ports.WorkflowDeliveryResult{
			Delivered:    false,
			ErrorCode:    &appErr.Key,
			ErrorMessage: &appErr.Message,
			Retryable:    appErr.Retryable,
		}, nil
	}
	res, err := a.outbox.DeliverItem(ctx, item.ID)
	if err != nil {
		appErr := errno.FromError(err)
		return ports.WorkflowDeliveryResult{
			Delivered:    false,
			ErrorCode:    &appErr.Key,
			ErrorMessage: &appErr.Message,
			Retryable:    appErr.Retryable,
		}, nil
	}
	return ports.WorkflowDeliveryResult{
		Delivered: res.Status == core.OutboxStatusSent,
	}, nil
}

// workflowExecutorAdapter executes workflow runs through session.Service.
type workflowExecutorAdapter struct {
	sessions *sessionsvc.Service
}

var _ ports.WorkflowExecutorPort = (*workflowExecutorAdapter)(nil)

// Execute creates a dedicated session for the workflow run and submits the prompt.
func (a *workflowExecutorAdapter) Execute(ctx context.Context, req ports.WorkflowExecutionRequest) (ports.WorkflowExecutionOutcome, error) {
	if a == nil || a.sessions == nil {
		return ports.WorkflowExecutionOutcome{}, errno.ServiceUnavailable.WithMessage("Session service is not configured.")
	}
	title := fmt.Sprintf("Workflow: %s", strings.TrimSpace(req.WorkflowName))
	var harnessPtr *sse.HarnessID
	if trimmed := strings.TrimSpace(req.HarnessID); trimmed != "" {
		hid := sse.NormalizeHarnessID(trimmed)
		harnessPtr = &hid
	}
	sessResp, err := a.sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:      req.BotID,
		HarnessID:  harnessPtr,
		ProjectID:  req.ProjectID,
		WorktreeID: req.WorktreeID,
		Title:      title,
	}, "")
	if err != nil {
		return ports.WorkflowExecutionOutcome{}, err
	}
	sessID := sessResp.ID
	if req.OnSessionCreated != nil {
		if err := req.OnSessionCreated(ctx, sessID, nil); err != nil {
			return ports.WorkflowExecutionOutcome{}, err
		}
	}
	subRes, err := a.sessions.Scheduler().SubmitMessage(
		ctx,
		sessID, scheduler.RunInputItem{
			InputID:    constants.MustNewPrefixedID(constants.PrefixWorkflowRun),
			Text:       req.Prompt,
			SourceKind: "workflow",
		}, scheduler.DeliveryAuto, "workflow",
		nil,
	)
	if err != nil {
		return ports.WorkflowExecutionOutcome{}, err
	}
	if req.OnSessionCreated != nil && subRes.RunID != nil {
		_ = req.OnSessionCreated(ctx, sessID, subRes.RunID)
	}
	return ports.WorkflowExecutionOutcome{
		Status:    "completed",
		SessionID: &sessID,
		RunID:     subRes.RunID,
		Summary:   fmt.Sprintf("Workflow %q dispatched on session %s.", req.WorkflowName, sessID),
	}, nil
}

// notifyBotOfferResolved delivers a best-effort non-blocking `status` mailbox
// receipt to the proposing Bot session whenever a user resolves an inline bot
// offer as created or dismissed. Failures are logged and never affect
// ResolveBotOffer's main control-plane flow.
func notifyBotOfferResolved(ctx context.Context, mailboxSvc *mailbox.Service, ev sessionsvc.BotOfferResolvedEvent) {
	if mailboxSvc == nil {
		return
	}
	if ev.Status != sessionsvc.BotOfferCreated && ev.Status != sessionsvc.BotOfferDismissed {
		return
	}
	if strings.TrimSpace(ev.SessionID) == "" || strings.TrimSpace(ev.ProposerBotID) == "" {
		return
	}
	payloadBytes, err := json.Marshal(struct {
		Event          string  `json:"event"`
		OfferID        string  `json:"offer_id"`
		Status         string  `json:"status"`
		CreatedBotID   *string `json:"created_bot_id,omitempty"`
		CreatedBotName *string `json:"created_bot_name,omitempty"`
		ResolvedAt     string  `json:"resolved_at"`
	}{
		Event:          sessionsvc.BotCreateOfferResolvedCode,
		OfferID:        ev.OfferID,
		Status:         string(ev.Status),
		CreatedBotID:   ev.CreatedBotID,
		CreatedBotName: ev.CreatedBotName,
		ResolvedAt:     ev.ResolvedAt,
	})
	if err != nil {
		slog.WarnContext(ctx, "bot offer resolved: failed to marshal status payload",
			"offer_id", ev.OfferID, "session_id", ev.SessionID, "err", err)
		return
	}
	body := formatBotOfferResolvedBody(ev)
	if _, err := mailboxSvc.Send(ctx, mailbox.MailSendInput{
		FromBotID:     ev.ProposerBotID,
		FromSessionID: ev.SessionID,
		To:            ev.SessionID,
		Kind:          mailbox.BotMessageKindStatus,
		Body:          body,
		Payload:       payloadBytes,
		WakeTarget:    false,
	}); err != nil {
		slog.WarnContext(ctx, "bot offer resolved: failed to deliver status receipt to proposer mailbox",
			"offer_id", ev.OfferID, "session_id", ev.SessionID, "proposer_bot_id", ev.ProposerBotID, "err", err)
	}
}

func formatBotOfferResolvedBody(ev sessionsvc.BotOfferResolvedEvent) string {
	if ev.Status == sessionsvc.BotOfferCreated {
		switch {
		case ev.CreatedBotName != nil && ev.CreatedBotID != nil:
			return fmt.Sprintf("Bot offer %s resolved as created: %s (%s).", ev.OfferID, *ev.CreatedBotName, *ev.CreatedBotID)
		case ev.CreatedBotID != nil:
			return fmt.Sprintf("Bot offer %s resolved as created (%s).", ev.OfferID, *ev.CreatedBotID)
		default:
			return fmt.Sprintf("Bot offer %s resolved as created.", ev.OfferID)
		}
	}
	return fmt.Sprintf("Bot offer %s was dismissed.", ev.OfferID)
}
