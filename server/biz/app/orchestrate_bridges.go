package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type releasedRunSlot struct {
	permit     scheduler.SlotPermit
	sessionID  string
	waitStatus string
}

type runStatusOutboxPatch struct {
	Status         string `json:"status"`
	PreviousStatus string `json:"previous_status,omitempty"`
}

// runSlotCoordinator releases and reacquires RunScheduler ConcurrencyGate
// permits while an active run blocks on `ello mail ask --wait` or `ello ask --wait`,
// preventing multi-Bot or user-approval concurrency deadlocks under external
// harness quotas.
//
// Concurrency & accounting invariant:
//   - At most one release may be active per runID at a time.
//   - If a run exits or is cancelled before Reacquire finishes, any newly
//     reacquired permit is immediately returned to Gate so active counts never leak.
type runSlotCoordinator struct {
	db       *dal.DBPair
	sessions *sessionsvc.Service

	mu       sync.Mutex
	released map[string]releasedRunSlot
}

var _ bothandler.SlotReleaser = (*runSlotCoordinator)(nil)

func newRunSlotCoordinator(db *dal.DBPair, sessions *sessionsvc.Service) *runSlotCoordinator {
	return &runSlotCoordinator{
		db:       db,
		sessions: sessions,
		released: make(map[string]releasedRunSlot),
	}
}

// ReleaseSlot implements bothandler.SlotReleaser for POST /v1/ask and POST /v1/bots/soul/propose (wait=true).
func (c *runSlotCoordinator) ReleaseSlot(ctx context.Context, scope workitem.InternalCallerScope, _ string) error {
	return c.release(ctx, scope.RunID, string(scheduler.RunStatusWaitingForUser))
}

// ReacquireSlot implements bothandler.SlotReleaser for POST /v1/ask and POST /v1/bots/soul/propose (wait=true).
func (c *runSlotCoordinator) ReacquireSlot(ctx context.Context, scope workitem.InternalCallerScope, _ string) error {
	return c.reacquire(ctx, scope.RunID)
}

func (c *runSlotCoordinator) gate() *scheduler.ConcurrencyGate {
	if c == nil || c.sessions == nil || c.sessions.Scheduler() == nil {
		return nil
	}
	return c.sessions.Scheduler().Gate()
}

func (c *runSlotCoordinator) isInMemoryRunActive(sessionID, runID string) bool {
	if c == nil || c.sessions == nil || c.sessions.Scheduler() == nil {
		return false
	}
	active := c.sessions.Scheduler().ActiveRunID(sessionID)
	return active != nil && *active == runID
}

func (c *runSlotCoordinator) runDoneChannel(runID string) <-chan struct{} {
	if c == nil || c.sessions == nil || c.sessions.Scheduler() == nil {
		return nil
	}
	return c.sessions.Scheduler().RunDoneChannel(runID)
}

func (c *runSlotCoordinator) release(ctx context.Context, runID, waitStatus string) error {
	gate := c.gate()
	cleanRunID := strings.TrimSpace(runID)
	if gate == nil || c.db == nil || cleanRunID == "" {
		return nil
	}
	if waitStatus != string(scheduler.RunStatusWaitingForPeer) && waitStatus != string(scheduler.RunStatusWaitingForUser) {
		waitStatus = string(scheduler.RunStatusWaitingForPeer)
	}

	r := c.db.ReaderQuery.Run
	row, err := r.WithContext(ctx).Where(r.ID.Eq(cleanRunID)).First()
	if err != nil || row == nil {
		return err
	}
	if !c.isInMemoryRunActive(row.SessionID, cleanRunID) {
		return nil
	}

	permit := scheduler.SlotPermit{
		RunID:        cleanRunID,
		BotID:        row.BotID,
		HarnessID:    sse.NormalizeHarnessID(row.HarnessID),
		IsBackground: scheduler.IsBackgroundTrigger(row.TriggerKind),
	}

	c.mu.Lock()
	if _, already := c.released[cleanRunID]; already {
		c.mu.Unlock()
		return nil
	}
	c.released[cleanRunID] = releasedRunSlot{
		permit:     permit,
		sessionID:  row.SessionID,
		waitStatus: waitStatus,
	}
	c.mu.Unlock()

	gate.Release(permit)
	c.transitionWaitingRunStatus(ctx, cleanRunID, row.SessionID, row.BotID, permit.HarnessID, string(scheduler.RunStatusRunning), waitStatus)
	return nil
}

// reacquire restores the ConcurrencyGate permit and `runs.status = "running"`
// for cleanRunID. Reacquisition is bound strictly to the active Run's lifetime
// (`runDoneChannel`) rather than the ephemeral HTTP request ctx: if a single
// `ello delegate wait` / `ello mail ask --wait` / `ello ask --wait` HTTP call is
// cancelled (e.g. CLI timeout or SIGINT) while the Run itself keeps executing,
// reacquire MUST still regain the slot permit and restore `running` status so
// the Run never continues without a permit or stuck in `waiting_for_peer`.
func (c *runSlotCoordinator) reacquire(ctx context.Context, runID string) error {
	gate := c.gate()
	cleanRunID := strings.TrimSpace(runID)
	if gate == nil || c.db == nil || cleanRunID == "" {
		return nil
	}

	c.mu.Lock()
	entry, ok := c.released[cleanRunID]
	if ok {
		delete(c.released, cleanRunID)
	}
	c.mu.Unlock()
	if !ok {
		return nil
	}
	if !c.isInMemoryRunActive(entry.sessionID, cleanRunID) {
		return nil
	}

	runDone := c.runDoneChannel(cleanRunID)
	if runDone == nil {
		return nil
	}
	reacquireCtx, cancelReacquire := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelReacquire()
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-runDone:
			cancelReacquire()
		case <-stopWatch:
		}
	}()

	newPermit, err := gate.Acquire(
		reacquireCtx,
		entry.permit.RunID,
		entry.permit.BotID,
		entry.permit.HarnessID,
		scheduler.PriorityInteractive,
		entry.permit.IsBackground,
	)
	if err != nil {
		if !c.isInMemoryRunActive(entry.sessionID, cleanRunID) {
			return nil
		}
		return err
	}
	if !c.isInMemoryRunActive(entry.sessionID, cleanRunID) {
		gate.Release(newPermit)
		return nil
	}
	c.transitionWaitingRunStatus(reacquireCtx, cleanRunID, entry.sessionID, entry.permit.BotID, entry.permit.HarnessID, entry.waitStatus, string(scheduler.RunStatusRunning))
	return nil
}

func (c *runSlotCoordinator) transitionWaitingRunStatus(
	ctx context.Context,
	runID, sessionID, botID string,
	harnessID sse.HarnessID,
	fromStatus, toStatus string,
) {
	if c == nil || c.db == nil {
		return
	}
	var updated bool
	_ = c.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, err := tx.Run.WithContext(ctx).
			Where(tx.Run.ID.Eq(runID), tx.Run.Status.Eq(fromStatus)).
			UpdateSimple(tx.Run.Status.Value(toStatus))
		if err != nil || res.RowsAffected == 0 {
			return nil, err
		}
		updated = true
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: runID,
			Scope:    map[string]string{"bot_id": botID, "session_id": sessionID, "run_id": runID},
			Patch:    runStatusOutboxPatch{Status: toStatus, PreviousStatus: fromStatus},
		}}, nil
	})
	if updated && c.sessions != nil && c.sessions.Bus() != nil && !c.sessions.Bus().IsClosed() {
		rid := runID
		_, _ = c.sessions.Bus().Publish(sessionID, sse.EventRunState, harnessID, &rid, map[string]string{
			"status": toStatus,
		})
	}
}

// orchestrateSchedulerAdapter bridges orchestrate.RunSchedulerPort to session.Service.
type orchestrateSchedulerAdapter struct {
	db                 *dal.DBPair
	sessions           *sessionsvc.Service
	slots              *runSlotCoordinator
	onSessionCancelled func(sessionID string)
}

var (
	_ ports.RunSchedulerPort = (*orchestrateSchedulerAdapter)(nil)
	_ ports.RunCancelPort    = (*orchestrateSchedulerAdapter)(nil)
	_ ports.QueueCancelPort  = (*orchestrateSchedulerAdapter)(nil)
)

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
			InputID:     inputID,
			Text:        req.Text,
			SourceKind:  req.SourceKind,
			Traceparent: derefTrimmedStr(req.Traceparent),
			Tracestate:  derefTrimmedStr(req.Tracestate),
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

// IsRunActive reports whether runID is currently active (including waiting states).
func (a *orchestrateSchedulerAdapter) IsRunActive(runID string) bool {
	if a == nil || a.db == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	r := a.db.ReaderQuery.Run
	row, err := r.WithContext(context.Background()).Where(r.ID.Eq(runID)).First()
	if err != nil || row == nil {
		return false
	}
	switch row.Status {
	case string(scheduler.RunStatusRunning),
		string(scheduler.RunStatusQueued),
		string(scheduler.RunStatusWaitingForPeer),
		string(scheduler.RunStatusWaitingForUser):
		return true
	default:
		return false
	}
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

// RunDoneChannel exposes the closed-on-exit channel for runID so blocking
// peer waits (e.g. `mail ask --wait`) can exit immediately when the target
// run finishes without calling `mail reply`.
func (a *orchestrateSchedulerAdapter) RunDoneChannel(runID string) <-chan struct{} {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return nil
	}
	return a.sessions.Scheduler().RunDoneChannel(runID)
}

// ReleaseLLMSlot releases the active run's concurrency slot while awaiting a peer reply.
func (a *orchestrateSchedulerAdapter) ReleaseLLMSlot(ctx context.Context, runID, status, _, _ string) error {
	if a == nil || a.slots == nil {
		return nil
	}
	return a.slots.release(ctx, runID, status)
}

// ReacquireLLMSlot reacquires the run's concurrency slot once the peer wait completes.
func (a *orchestrateSchedulerAdapter) ReacquireLLMSlot(ctx context.Context, runID, _ string, _ int) error {
	if a == nil || a.slots == nil {
		return nil
	}
	return a.slots.reacquire(ctx, runID)
}

// CancelQueueItem cancels a pending wake run_queue_item on sessionID when its
// linked mailbox messages have already been consumed inline.
func (a *orchestrateSchedulerAdapter) CancelQueueItem(ctx context.Context, sessionID, queueItemID string) error {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	qid := strings.TrimSpace(queueItemID)
	if sid == "" || qid == "" {
		return nil
	}
	_, err := a.sessions.Scheduler().DeleteQueueItem(ctx, sid, qid)
	if errors.Is(err, errno.NotFound) || errors.Is(err, errno.Conflict) {
		return nil
	}
	return err
}

// CancelDispatchRun removes all pending queued/steering run_queue_items on the
// target delegation session and forcefully stops any active/steered/resumed
// run via RunScheduler.StopSession (which applies the 3s grace + ForceKill
// escalation and returns STOP_UNKNOWN if process exit cannot be confirmed).
func (a *orchestrateSchedulerAdapter) CancelDispatchRun(ctx context.Context, sessionID, _, _ string) (bool, error) {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return false, nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false, nil
	}
	sched := a.sessions.Scheduler()
	cancelled := false

	// 1. Purge every pending/steering queue item on the delegation session so
	// stopping the active run cannot promote a stale queued turn.
	if items, err := sched.ListQueue(ctx, sid); err == nil {
		for _, item := range items {
			if item == nil {
				continue
			}
			if _, dErr := sched.DeleteQueueItem(ctx, sid, item.ID); dErr == nil {
				cancelled = true
			}
		}
	}

	// 2. Stop the target session's active/orphan run directly without strict
	// dispatch_id filtering so LiveSteer, queued, and resumed turns are never
	// left behind. StopSession enforces 3s ForceKill escalation and propagates
	// ErrStopUnknown honestly if exit cannot be confirmed.
	_, stopped, err := sched.StopSession(ctx, sid)
	if err != nil {
		return cancelled, err
	}
	if stopped {
		cancelled = true
	}
	if a.onSessionCancelled != nil {
		a.onSessionCancelled(sid)
	}
	return cancelled, nil
}

// harnessModelPoolValidator validates optional session-level model overrides
// against the owner's discovered model pool for the target harness without
// mutating Bot global defaults.
type harnessModelPoolValidator struct {
	registry *harnesssvc.Registry
}

var (
	_ ports.ModelPoolValidator  = (*harnessModelPoolValidator)(nil)
	_ ports.ModelPoolNormalizer = (*harnessModelPoolValidator)(nil)
)

// ValidateSessionModel checks whether modelName belongs to the configured
// model pool for harnessID. For AGY, trailing effort suffixes (-low, -medium,
// -high, -xhigh) are folded against discovered base families before validation
// and unknown models fail fast with HTTP 422 listing available model IDs.
func (v *harnessModelPoolValidator) ValidateSessionModel(ctx context.Context, harnessID, modelName string) error {
	_, err := v.NormalizeSessionModel(ctx, harnessID, modelName, "", false)
	return err
}

// NormalizeSessionModel folds trailing AGY effort suffixes and validates the
// requested model against the target harness's discovered model pool.
func (v *harnessModelPoolValidator) NormalizeSessionModel(
	ctx context.Context,
	harnessID, modelName, effort string,
	effortExplicit bool,
) (ports.NormalizedSessionModel, error) {
	wantModel := strings.TrimSpace(modelName)
	wantEffort := strings.ToLower(strings.TrimSpace(effort))
	if v == nil || v.registry == nil || wantModel == "" {
		return ports.NormalizedSessionModel{Model: wantModel, Effort: wantEffort}, nil
	}
	targetHarness := sse.NormalizeHarnessID(harnessID)
	if targetHarness == sse.HarnessAgy {
		resolved, err := v.registry.NormalizeAndValidateModel(ctx, string(targetHarness), wantModel, wantEffort, effortExplicit)
		if err != nil {
			return ports.NormalizedSessionModel{}, err
		}
		return ports.NormalizedSessionModel{
			Model:  resolved.Model,
			Effort: resolved.Effort,
			Folded: resolved.Folded,
		}, nil
	}
	list, err := v.registry.ListHarnesses(ctx)
	if err != nil {
		return ports.NormalizedSessionModel{}, err
	}
	for _, h := range list.Items {
		if h.HarnessID != targetHarness {
			continue
		}
		available := make([]string, 0, len(h.Models))
		for _, m := range h.Models {
			id := strings.TrimSpace(m.ModelID)
			if id != "" {
				available = append(available, id)
			}
			if strings.EqualFold(id, wantModel) {
				return ports.NormalizedSessionModel{Model: id, Effort: wantEffort}, nil
			}
		}
		details := map[string]string{
			"field":      "model",
			"harness_id": string(targetHarness),
			"model":      wantModel,
		}
		msg := fmt.Sprintf("Model %q is not in the configured model pool for harness %q.", wantModel, targetHarness)
		appErr := errno.ValidationError.WithMessage(msg)
		if len(available) > 0 {
			availStr := strings.Join(available, ", ")
			details["available_models"] = availStr
			appErr = appErr.
				WithMessage(fmt.Sprintf("Model %q is not in the configured model pool for harness %q; available models: %s.", wantModel, targetHarness, availStr)).
				WithHint(fmt.Sprintf("Choose one of the available %s models: %s.", targetHarness, availStr))
		}
		return ports.NormalizedSessionModel{}, appErr.WithDetails(details)
	}
	return ports.NormalizedSessionModel{}, errno.ValidationError.WithMessage(
		fmt.Sprintf("Harness %q is not registered.", harnessID),
	)
}

// swarmWorktreeAdapter bridges orchestrate.WorktreePort to workspace.Service and DAL leases.
type swarmWorktreeAdapter struct {
	db        *dal.DBPair
	workspace *wssvc.Service
}

var _ ports.WorktreePort = (*swarmWorktreeAdapter)(nil)

// CreateChildWorktree allocates a new child Git worktree and branch for a Swarm task.
func (a *swarmWorktreeAdapter) CreateChildWorktree(
	ctx context.Context,
	projectID string,
	parentWorktreeID *string,
	branch, displayName string,
) (string, error) {
	if a == nil || a.workspace == nil {
		return "", errno.ServiceUnavailable.WithMessage("Workspace service is not configured.")
	}
	var baseBranch *string
	if a.db != nil && parentWorktreeID != nil && strings.TrimSpace(*parentWorktreeID) != "" {
		w := a.db.ReaderQuery.Worktree
		if parentWT, err := w.WithContext(ctx).Select(w.Branch).Where(w.ID.Eq(strings.TrimSpace(*parentWorktreeID))).First(); err == nil && parentWT != nil {
			if b := strings.TrimSpace(parentWT.Branch); b != "" && b != "HEAD" {
				baseBranch = &b
			}
		}
	}
	res, err := a.workspace.CreateWorktree(ctx, projectID, wssvc.WorktreeCreateInput{
		Branch:           branch,
		BaseBranch:       baseBranch,
		CreateBranch:     true,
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
	holderKey := formatCanonicalLeaseHolderKey(holderDispatchID, holderSessionID)
	now := a.db.NowISO()
	return a.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		l := tx.WorktreeLease
		existing, err := l.WithContext(ctx).Where(l.WorktreeID.Eq(worktreeID)).Find()
		if err != nil {
			return nil, err
		}
		expiredKeys, alreadyHeld, conflictErr := inspectWorktreeLeases(existing, holderKey, leaseMode, now)
		if conflictErr != nil {
			return nil, conflictErr
		}
		if len(expiredKeys) > 0 {
			if _, dErr := l.WithContext(ctx).
				Where(l.WorktreeID.Eq(worktreeID), l.HolderKey.In(expiredKeys...)).
				Delete(); dErr != nil {
				return nil, dErr
			}
		}
		if alreadyHeld {
			_, uErr := l.WithContext(ctx).
				Where(l.WorktreeID.Eq(worktreeID), l.HolderKey.Eq(holderKey)).
				UpdateSimple(
					l.Mode.Value(leaseMode),
					l.AcquiredAt.Value(now),
				)
			return nil, uErr
		}
		return nil, l.WithContext(ctx).Create(&model.WorktreeLease{
			WorktreeID:       worktreeID,
			HolderKey:        holderKey,
			HolderDispatchID: optionalStrPtr(strings.TrimSpace(holderDispatchID)),
			HolderSessionID:  optionalStrPtr(strings.TrimSpace(holderSessionID)),
			Mode:             leaseMode,
			AcquiredAt:       now,
		})
	})
}

func formatCanonicalLeaseHolderKey(holderDispatchID, holderSessionID string) string {
	if disp := strings.TrimSpace(holderDispatchID); disp != "" {
		if strings.HasPrefix(disp, "dispatch:") {
			return disp
		}
		return "dispatch:" + disp
	}
	sess := strings.TrimSpace(holderSessionID)
	if strings.HasPrefix(sess, "session:") {
		return sess
	}
	return "session:" + sess
}

func inspectWorktreeLeases(existing []*model.WorktreeLease, holderKey, leaseMode, now string) (expiredKeys []string, alreadyHeld bool, err error) {
	for _, row := range existing {
		if row.ExpiresAt != nil && strings.TrimSpace(*row.ExpiresAt) != "" && *row.ExpiresAt <= now {
			expiredKeys = append(expiredKeys, row.HolderKey)
			continue
		}
		if row.HolderKey == holderKey {
			alreadyHeld = true
			continue
		}
		if row.Mode == "exclusive" || leaseMode == "exclusive" {
			return nil, false, errno.Conflict.WithMessage("Target worktree is leased by another active dispatch.")
		}
	}
	return expiredKeys, alreadyHeld, nil
}

func firstNonEmptyStr(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func derefTrimmedStr(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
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

// automationInboxAdapter records automation trigger/delivery failures into the Bot Inbox.
type automationInboxAdapter struct {
	inbox *botinbox.Service
}

var _ ports.InboxFailureRecorder = (*automationInboxAdapter)(nil)

// RecordFailure inserts a pending failure notice into the Inbox service.
func (a *automationInboxAdapter) RecordFailure(ctx context.Context, in ports.InboxFailureInput) error {
	if a == nil || a.inbox == nil {
		return nil
	}
	payload := struct {
		FailureSource string  `json:"failure_source"`
		RefID         string  `json:"ref_id"`
		ErrorCode     string  `json:"error_code"`
		ErrorMessage  string  `json:"error_message"`
		ConnectorID   *string `json:"connector_id,omitempty"`
		HarnessID     *string `json:"harness_id,omitempty"`
		Retryable     bool    `json:"retryable"`
	}{
		FailureSource: "automation",
		RefID:         in.RefID,
		ErrorCode:     in.ErrorCode,
		ErrorMessage:  in.ErrorMessage,
		ConnectorID:   in.ConnectorID,
		HarnessID:     in.HarnessID,
		Retryable:     in.Retryable,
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

// automationDeliveryAdapter routes automation summaries through connector.Outbox.
type automationDeliveryAdapter struct {
	outbox *core.Outbox
}

var _ ports.DeliveryPort = (*automationDeliveryAdapter)(nil)

// Deliver enqueues and attempts delivery of an automation run summary.
func (a *automationDeliveryAdapter) Deliver(ctx context.Context, req ports.AutomationDeliveryRequest) (ports.AutomationDeliveryResult, error) {
	if a == nil || a.outbox == nil {
		msg := "Connector outbox is not configured."
		code := errno.ServiceUnavailable.Code
		return ports.AutomationDeliveryResult{Delivered: false, ErrorCode: &code, ErrorMessage: &msg}, nil
	}
	item, err := a.outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: req.ConnectorID,
		PeerID:      req.PeerID,
		Text:        req.Summary,
		IdemKey:     req.IdemKey,
		Kind:        core.OutboxKindAutomation,
		SessionID:   req.SessionID,
		RunID:       req.RunID,
		Metadata: map[string]string{
			"automation_id":     req.AutomationID,
			"automation_run_id": req.AutomationRunID,
			"is_alert":          strconv.FormatBool(req.IsAlert),
		},
	})
	if err != nil {
		appErr := errno.FromError(err)
		code := appErr.Code()
		msg := appErr.Detail()
		return ports.AutomationDeliveryResult{
			Delivered:    false,
			ErrorCode:    &code,
			ErrorMessage: &msg,
			Retryable:    appErr.Retryable(),
		}, nil
	}
	res, err := a.outbox.DeliverItem(ctx, item.ID)
	if err != nil {
		appErr := errno.FromError(err)
		code := appErr.Code()
		msg := appErr.Detail()
		return ports.AutomationDeliveryResult{
			Delivered:    false,
			ErrorCode:    &code,
			ErrorMessage: &msg,
			Retryable:    appErr.Retryable(),
		}, nil
	}
	return ports.AutomationDeliveryResult{
		Delivered: res.Status == core.OutboxStatusSent,
	}, nil
}

// automationExecutorAdapter executes automation runs through session.Service and
// awaits the triggered session Run's terminal outcome before returning.
type automationExecutorAdapter struct {
	db        *dal.DBPair
	sessions  *sessionsvc.Service
	activity  sessionjournal.ActivityPublisher
	workItems *workitem.Service
}

var _ ports.AutomationExecutorPort = (*automationExecutorAdapter)(nil)

// Execute resolves or creates an automation session, submits the prompt turn,
// waits for the session Run to reach a terminal status, and extracts the
// assistant's final output summary and alert classification.
func (a *automationExecutorAdapter) Execute(ctx context.Context, req ports.AutomationExecutionRequest) (ports.AutomationExecutionOutcome, error) {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return ports.AutomationExecutionOutcome{}, errno.ServiceUnavailable.WithMessage("Session service is not configured.")
	}
	sessID, err := a.resolveOrCreateExecutionSession(ctx, req)
	if err != nil {
		return ports.AutomationExecutionOutcome{}, err
	}
	if req.IsOnceWait || strings.HasPrefix(strings.TrimSpace(req.AutomationName), "once-wait:") {
		a.handleOnceWaitTriggeredNotices(ctx, sessID, req)
	}
	if req.OnSessionCreated != nil {
		if err := req.OnSessionCreated(ctx, sessID, nil); err != nil {
			return ports.AutomationExecutionOutcome{}, err
		}
	}

	var sub *sse.Subscription
	if a.sessions.Bus() != nil && !a.sessions.Bus().IsClosed() {
		sub, _ = a.sessions.Bus().Subscribe(sessID, "")
		if sub != nil {
			defer sub.Close()
		}
	}

	subRes, err := a.sessions.Scheduler().SubmitMessage(
		ctx,
		sessID, scheduler.RunInputItem{
			InputID:     constants.MustNewPrefixedID(constants.PrefixAutomationRun),
			Text:        req.Prompt,
			SourceKind:  "automation",
			Traceparent: derefTrimmedStr(req.Traceparent),
			Tracestate:  derefTrimmedStr(req.Tracestate),
		}, scheduler.DeliveryAuto, "automation",
		nil,
	)
	if err != nil {
		return ports.AutomationExecutionOutcome{}, err
	}
	isQueuedSubmission := subRes.Disposition == scheduler.DispositionQueued || subRes.Disposition == scheduler.DispositionInterrupting
	var initialBoundRunID *string
	if !isQueuedSubmission && subRes.RunID != nil {
		initialBoundRunID = subRes.RunID
	}
	if req.OnSessionCreated != nil {
		_ = req.OnSessionCreated(ctx, sessID, initialBoundRunID)
	}

	finalRun, summary, waitErr := awaitSubmittedTurnCompletion(ctx, a.db, a.sessions, sessID, subRes, sub)
	if waitErr != nil {
		return ports.AutomationExecutionOutcome{}, waitErr
	}
	var finalRunID *string
	if finalRun != nil && finalRun.ID != "" {
		idCopy := finalRun.ID
		finalRunID = &idCopy
		if req.OnSessionCreated != nil && (initialBoundRunID == nil || *initialBoundRunID != idCopy) {
			_ = req.OnSessionCreated(ctx, sessID, finalRunID)
		}
	} else if !isQueuedSubmission {
		finalRunID = subRes.RunID
	}

	status := "completed"
	var errCode, errMsg *string
	if finalRun != nil {
		if finalRun.Status != string(scheduler.RunStatusCompleted) {
			status = "failed"
			errCode = finalRun.ErrorCode
			errMsg = finalRun.ErrorMessage
			if errMsg == nil || strings.TrimSpace(*errMsg) == "" {
				m := fmt.Sprintf("Session run %s finished with status %q.", finalRun.ID, finalRun.Status)
				errMsg = &m
			}
		}
	}
	if scheduler.IsNoReplyText(summary) {
		summary = ""
	}
	isAlert := status != "completed" || summaryIndicatesAlert(summary)
	return ports.AutomationExecutionOutcome{
		Status:       status,
		SessionID:    &sessID,
		RunID:        finalRunID,
		Summary:      summary,
		IsAlert:      isAlert,
		ErrorCode:    errCode,
		ErrorMessage: errMsg,
	}, nil
}

// isRealAutomationExecution reports whether req originates from a stored
// automations row rather than a one-shot once_wait wake. Classification relies
// on the explicit IsOnceWait flag and defensive once-wait guards instead of
// requiring a specific automation ID prefix, so existing records with arbitrary
// primary keys still create automation sessions linked via origin_automation_id.
func isRealAutomationExecution(req ports.AutomationExecutionRequest) bool {
	autoID := strings.TrimSpace(req.AutomationID)
	if autoID == "" || req.IsOnceWait {
		return false
	}
	if strings.HasPrefix(autoID, constants.PrefixOnceWait) {
		return false
	}
	return !strings.HasPrefix(strings.TrimSpace(req.AutomationName), "once-wait:")
}

func (a *automationExecutorAdapter) resolveOrCreateExecutionSession(ctx context.Context, req ports.AutomationExecutionRequest) (string, error) {
	if req.SessionID != nil && strings.TrimSpace(*req.SessionID) != "" && a.db != nil {
		candID := strings.TrimSpace(*req.SessionID)
		s := a.db.ReaderQuery.Session
		if row, err := s.WithContext(ctx).Where(s.ID.Eq(candID)).First(); err == nil && row != nil && row.ArchivedAt == nil && row.BotID == req.BotID {
			return row.ID, nil
		}
	}
	var harnessPtr *sse.HarnessID
	if trimmed := strings.TrimSpace(req.HarnessID); trimmed != "" {
		hid := sse.NormalizeHarnessID(trimmed)
		harnessPtr = &hid
	}
	var originAutomationID *string
	sessionKind := sessionsvc.KindProject
	title := strings.TrimSpace(req.AutomationName)
	if isRealAutomationExecution(req) {
		autoID := strings.TrimSpace(req.AutomationID)
		originAutomationID = &autoID
		sessionKind = sessionsvc.KindAutomation
		title = fmt.Sprintf("Automation: %s", title)
	} else if title == "" {
		title = "Once-wait"
	}
	sessResp, err := a.sessions.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:              req.BotID,
		SessionKind:        sessionKind,
		OriginAutomationID: originAutomationID,
		HarnessID:          harnessPtr,
		ProjectID:          req.ProjectID,
		WorktreeID:         req.WorktreeID,
		Title:              title,
	}, "")
	if err != nil {
		return "", err
	}
	return sessResp.ID, nil
}

// awaitSubmittedTurnCompletion blocks until a submitted session turn reaches a
// terminal Run status (handling direct started, steered, and queued
// submissions) and extracts the assistant's persisted reply text for that run.
func awaitSubmittedTurnCompletion(
	ctx context.Context,
	db *dal.DBPair,
	sessions *sessionsvc.Service,
	sessionID string,
	subRes scheduler.RunSubmissionResult,
	sub *sse.Subscription,
) (*model.Run, string, error) {
	if db == nil || sessions == nil {
		return nil, "", nil
	}
	var targetRunID, prevRunID string
	isQueued := subRes.Disposition == scheduler.DispositionQueued || subRes.Disposition == scheduler.DispositionInterrupting
	if subRes.RunID != nil {
		trimmed := strings.TrimSpace(*subRes.RunID)
		if isQueued {
			// For queued/interrupting submissions, subRes.RunID identifies the
			// currently running predecessor run, NOT the queued turn's future run.
			prevRunID = trimmed
		} else {
			targetRunID = trimmed
		}
	}
	queueItemID := ""
	if subRes.QueueItemID != nil {
		queueItemID = strings.TrimSpace(*subRes.QueueItemID)
	}

	if sub == nil && sessions.Bus() != nil && !sessions.Bus().IsClosed() {
		var sErr error
		sub, sErr = sessions.Bus().Subscribe(sessionID, "")
		if sErr == nil && sub != nil {
			defer sub.Close()
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if targetRunID == "" && queueItemID != "" {
			resolvedRunID, cancelled, qErr := lookupPromotedQueueRunID(ctx, db, sessionID, queueItemID, prevRunID)
			if qErr != nil {
				return nil, "", qErr
			}
			if cancelled {
				msg := "Queued turn was cancelled before execution."
				code := "RUN_CANCELLED"
				return &model.Run{
					SessionID:    sessionID,
					Status:       string(scheduler.RunStatusCancelled),
					ErrorCode:    &code,
					ErrorMessage: &msg,
				}, "", nil
			}
			targetRunID = resolvedRunID
		}

		if targetRunID != "" {
			runRow, terminal, rErr := lookupRunIfTerminal(ctx, db, targetRunID)
			if rErr != nil {
				return nil, "", rErr
			}
			if terminal {
				summary := extractRunAssistantSummary(ctx, sessions, sessionID, targetRunID)
				return runRow, summary, nil
			}
		}

		if sub == nil {
			if wErr := sessions.Scheduler().WaitActiveRun(ctx, sessionID); wErr != nil {
				return nil, "", wErr
			}
			if targetRunID == "" && queueItemID == "" {
				return nil, "", nil
			}
			continue
		}
		if _, ok := sub.Next(ctx); !ok {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			sub = nil
		}
	}
}

func lookupPromotedQueueRunID(
	ctx context.Context,
	db *dal.DBPair,
	sessionID, queueItemID, prevRunID string,
) (runID string, cancelled bool, err error) {
	q := db.ReaderQuery.RunQueueItem
	item, qErr := q.WithContext(ctx).Where(q.ID.Eq(queueItemID)).First()
	if qErr != nil {
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return "", true, nil
		}
		return "", false, qErr
	}
	switch item.Status {
	case string(scheduler.QueueStatusCancelled):
		return "", true, nil
	case string(scheduler.QueueStatusQueued), string(scheduler.QueueStatusSteering):
		return "", false, nil
	default:
		// First try an exact 1-to-1 lookup via session_nodes(session_id, input_id)
		// written when the scheduler promotes or injects the queued item.
		if cleanInputID := strings.TrimSpace(item.InputID); cleanInputID != "" {
			sn := db.ReaderQuery.SessionNode
			nodeQuery := sn.WithContext(ctx).Where(
				sn.SessionID.Eq(sessionID),
				sn.InputID.Eq(cleanInputID),
				sn.RunID.IsNotNull(),
			)
			if prevRunID != "" && item.Status != string(scheduler.QueueStatusInjected) {
				nodeQuery = nodeQuery.Where(sn.RunID.Neq(prevRunID))
			}
			if nodeRow, nErr := nodeQuery.Order(sn.Seq.Desc()).First(); nErr == nil && nodeRow != nil && nodeRow.RunID != nil {
				if trimmed := strings.TrimSpace(*nodeRow.RunID); trimmed != "" {
					return trimmed, false, nil
				}
			}
		}

		// Fallback: locate the earliest run created at or after item.CreatedAt,
		// explicitly excluding the predecessor run that was active when queued.
		r := db.ReaderQuery.Run
		runQuery := r.WithContext(ctx).Where(r.SessionID.Eq(sessionID), r.CreatedAt.Gte(item.CreatedAt))
		if prevRunID != "" && item.Status != string(scheduler.QueueStatusInjected) {
			runQuery = runQuery.Where(r.ID.Neq(prevRunID))
		}
		row, rErr := runQuery.Order(r.CreatedAt.Asc(), r.ID.Asc()).First()
		if rErr != nil {
			if errors.Is(rErr, gorm.ErrRecordNotFound) {
				return "", false, nil
			}
			return "", false, rErr
		}
		return row.ID, false, nil
	}
}

func lookupRunIfTerminal(ctx context.Context, db *dal.DBPair, runID string) (*model.Run, bool, error) {
	r := db.ReaderQuery.Run
	row, err := r.WithContext(ctx).Where(r.ID.Eq(runID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	switch row.Status {
	case string(scheduler.RunStatusCompleted),
		string(scheduler.RunStatusFailed),
		string(scheduler.RunStatusCancelled),
		string(scheduler.RunStatusInterrupted):
		return row, true, nil
	default:
		return row, false, nil
	}
}

func extractRunAssistantSummary(ctx context.Context, sessions *sessionsvc.Service, sessionID, runID string) string {
	if sessions == nil || sessions.Journal() == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	_, recs, err := sessions.Journal().ReadActiveRecords(ctx, sessionID)
	if err != nil || len(recs) == 0 {
		return ""
	}
	var parts []string
	var fallbackLast string
	for _, rec := range recs {
		if rec == nil || rec.Kind != daljournal.KindItem {
			continue
		}
		var env struct {
			Item *sessionjournal.StoredJournalItem `json:"item"`
		}
		if err := json.Unmarshal(rec.Data, &env); err != nil || env.Item == nil || env.Item.Role != "assistant" {
			continue
		}
		txt := strings.TrimSpace(sessionjournal.ExtractContentText(env.Item.Content))
		if txt == "" {
			continue
		}
		fallbackLast = txt
		if runID != "" && rec.RunID != nil && *rec.RunID == runID {
			parts = append(parts, txt)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n\n")
	}
	if runID == "" {
		return fallbackLast
	}
	return ""
}

func summaryIndicatesAlert(summary string) bool {
	trimmed := strings.TrimSpace(summary)
	if trimmed == "" {
		return false
	}
	upper := strings.ToUpper(trimmed)
	for _, prefix := range []string{"[ALERT]", "[ELLO_ALERT]", "ALERT:"} {
		if strings.HasPrefix(upper, prefix) || strings.Contains(upper, "\n"+prefix) {
			return true
		}
	}
	return false
}

// handleOnceWaitTriggeredNotices records both the terminal watch_over
// session.activity notice and the corresponding system lifecycle timeline entry
// on any linked work item when a once_wait fires or reaches its deadline.
func (a *automationExecutorAdapter) handleOnceWaitTriggeredNotices(
	ctx context.Context,
	sessionID string,
	req ports.AutomationExecutionRequest,
) {
	if a == nil {
		return
	}
	waitID := strings.TrimSpace(req.AutomationID)
	if waitID == "" {
		return
	}
	var waitRow *model.EventWait
	if a.db != nil {
		if row, err := a.db.ReaderQuery.EventWait.WithContext(ctx).
			Where(a.db.ReaderQuery.EventWait.ID.Eq(waitID)).
			First(); err == nil && row != nil {
			waitRow = row
		}
	}
	a.emitOnceWaitOverActivity(ctx, sessionID, waitID, waitRow, req)
	a.recordOnceWaitWorkItemEvent(ctx, waitID, waitRow, req)
}

// emitOnceWaitOverActivity records a terminal watch_over session.activity
// notice on the originating session when a once_wait wakes it up due to a
// matched event or deadline expiry.
func (a *automationExecutorAdapter) emitOnceWaitOverActivity(
	ctx context.Context,
	sessionID, waitID string,
	waitRow *model.EventWait,
	req ports.AutomationExecutionRequest,
) {
	if a == nil || a.activity == nil {
		return
	}
	cleanSID := strings.TrimSpace(sessionID)
	if cleanSID == "" || waitID == "" {
		return
	}
	subjectLabel, targetKind, targetID := describeOnceWaitActivityTarget(waitRow, waitID, cleanSID)
	summary := resolveOnceWaitTriggerSummary(waitRow, req)
	if _, err := a.activity.PublishActivity(ctx, cleanSID, sessionjournal.SessionActivityEvent{
		ActivityID:   "watch:" + waitID,
		Domain:       sessionjournal.ActivityDomainWatch,
		Verb:         sessionjournal.ActivityVerbWatchOver,
		EntityID:     waitID,
		State:        "done",
		SubjectLabel: subjectLabel,
		Summary:      summary,
		TargetKind:   targetKind,
		TargetID:     targetID,
	}, nil); err != nil {
		slog.WarnContext(ctx, "once_wait: failed to publish watch_over session.activity",
			"wait_id", waitID, "session_id", cleanSID, "err", err)
	}
}

func (a *automationExecutorAdapter) recordOnceWaitWorkItemEvent(
	ctx context.Context,
	waitID string,
	waitRow *model.EventWait,
	req ports.AutomationExecutionRequest,
) {
	if a == nil || waitRow == nil || waitRow.WorkItemID == nil || strings.TrimSpace(*waitRow.WorkItemID) == "" {
		return
	}
	itemID := strings.TrimSpace(*waitRow.WorkItemID)
	prSubject := extractOnceWaitPRSubject(waitRow)
	summaryZH := formatOnceWaitTriggerSummaryZH(waitRow, req)
	body := workitem.FormatWatchPRTriggeredEvent(prSubject, summaryZH)

	var err error
	if a.workItems != nil {
		err = a.workItems.RecordSystemEvent(ctx, itemID, body)
	} else if a.db != nil {
		err = workitem.RecordSystemEventWithDB(ctx, a.db, itemID, body)
	}
	if err != nil {
		slog.WarnContext(ctx, "once_wait: failed to record work_item timeline event",
			"wait_id", waitID, "work_item_id", itemID, "err", err)
	}
}

func extractOnceWaitPRSubject(row *model.EventWait) string {
	if row == nil || strings.TrimSpace(row.EventFilterJSON) == "" {
		return ""
	}
	var filter struct {
		Host    string `json:"host"`
		Subject string `json:"subject"`
	}
	if json.Unmarshal([]byte(row.EventFilterJSON), &filter) != nil {
		return ""
	}
	subj := strings.TrimSpace(filter.Subject)
	if subj == "" {
		return ""
	}
	if parsed, err := github.ParseGitHubRef(subj, filter.Host, "pr"); err == nil {
		return fmt.Sprintf("%s/%s#%d", parsed.Owner, parsed.Repo, parsed.Number)
	}
	return subj
}

func formatOnceWaitTriggerSummaryZH(row *model.EventWait, req ports.AutomationExecutionRequest) string {
	raw := strings.ToLower(strings.TrimSpace(resolveOnceWaitTriggerSummary(row, req)))
	switch raw {
	case "github.ci_passed":
		return "CI 检查已通过"
	case "github.ci_failed":
		return "CI 检查失败"
	case "github.ci_finished":
		if extractOnceWaitCIStatus(row, req) == "failed" {
			return "CI 检查已完成（含失败项）"
		}
		return "CI 检查已完成"
	case "github.pr_merged":
		return "PR 已合并"
	case "github.pr_closed":
		return "PR 已关闭"
	case "github.pr_conflicted":
		return "PR 出现合并冲突"
	case "github.pr_review_submitted":
		switch extractOnceWaitReviewState(row, req) {
		case "APPROVED":
			return "收到评审通过"
		case "CHANGES_REQUESTED":
			return "收到评审修改意见"
		default:
			return "收到新评审"
		}
	case "github.pr_review_comment":
		return "收到新评审评论"
	case "github.issue_comment":
		return "收到新评论"
	case "deadline_expired":
		return "到达等待截止时间"
	default:
		if row != nil && strings.TrimSpace(row.State) == "timed_out" {
			return "到达等待截止时间"
		}
		if raw == "" || raw == "triggered" {
			return "监听事件已触发"
		}
		return resolveOnceWaitTriggerSummary(row, req)
	}
}

func extractOnceWaitReviewState(row *model.EventWait, req ports.AutomationExecutionRequest) string {
	return strings.ToUpper(extractOnceWaitExtraField(row, req, "review_state"))
}

func extractOnceWaitCIStatus(row *model.EventWait, req ports.AutomationExecutionRequest) string {
	return strings.ToLower(extractOnceWaitExtraField(row, req, "ci_status"))
}

func extractOnceWaitExtraField(row *model.EventWait, req ports.AutomationExecutionRequest, key string) string {
	parseField := func(raw []byte) string {
		if len(raw) == 0 {
			return ""
		}
		var env struct {
			Extra   map[string]string `json:"extra"`
			Payload struct {
				Extra map[string]string `json:"extra"`
			} `json:"payload"`
		}
		if json.Unmarshal(raw, &env) != nil {
			return ""
		}
		if s := strings.TrimSpace(env.Extra[key]); s != "" {
			return s
		}
		return strings.TrimSpace(env.Payload.Extra[key])
	}
	if s := parseField(req.EventPayload); s != "" {
		return s
	}
	if row != nil && row.OutcomeJSON != nil {
		return parseField([]byte(*row.OutcomeJSON))
	}
	return ""
}

func describeOnceWaitActivityTarget(
	row *model.EventWait,
	fallbackID, sessionID string,
) (subjectLabel string, targetKind sessionjournal.ActivityTargetKind, targetID string) {
	if row != nil {
		if strings.TrimSpace(row.EventFilterJSON) != "" {
			var filter struct {
				Host    string `json:"host"`
				Subject string `json:"subject"`
			}
			if json.Unmarshal([]byte(row.EventFilterJSON), &filter) == nil && strings.TrimSpace(filter.Subject) != "" {
				if parsed, err := github.ParseGitHubRef(filter.Subject, filter.Host, "pr"); err == nil {
					return fmt.Sprintf("PR %s/%s#%d", parsed.Owner, parsed.Repo, parsed.Number),
						sessionjournal.ActivityTargetURL,
						fmt.Sprintf("https://%s/%s/%s/pull/%d", parsed.Host, parsed.Owner, parsed.Repo, parsed.Number)
				}
				return "PR " + strings.TrimSpace(filter.Subject), sessionjournal.ActivityTargetSession, sessionID
			}
		}
		if row.WorkItemID != nil && strings.TrimSpace(*row.WorkItemID) != "" {
			wid := strings.TrimSpace(*row.WorkItemID)
			return fallbackID, sessionjournal.ActivityTargetWorkItem, wid
		}
	}
	return fallbackID, sessionjournal.ActivityTargetSession, sessionID
}

func resolveOnceWaitTriggerSummary(row *model.EventWait, req ports.AutomationExecutionRequest) string {
	if row != nil && row.OutcomeJSON != nil && strings.TrimSpace(*row.OutcomeJSON) != "" {
		var outcome struct {
			EventType string `json:"event_type"`
			Reason    string `json:"reason"`
		}
		if json.Unmarshal([]byte(*row.OutcomeJSON), &outcome) == nil {
			if et := strings.TrimSpace(outcome.EventType); et != "" {
				return et
			}
			if reason := strings.TrimSpace(outcome.Reason); reason != "" {
				return reason
			}
		}
	}
	if len(req.EventPayload) > 0 {
		var ev struct {
			EventType string `json:"event_type"`
			Reason    string `json:"reason"`
		}
		if json.Unmarshal(req.EventPayload, &ev) == nil {
			if et := strings.TrimSpace(ev.EventType); et != "" {
				return et
			}
			if reason := strings.TrimSpace(ev.Reason); reason != "" {
				return reason
			}
		}
	}
	if req.EventName != nil && strings.TrimSpace(*req.EventName) != "" {
		return strings.TrimSpace(*req.EventName)
	}
	if row != nil && strings.TrimSpace(row.State) == "timed_out" {
		return "deadline_expired"
	}
	return "triggered"
}
