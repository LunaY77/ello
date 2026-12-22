package agy

// Idle reactive notification and permission routing for live loaded `agy acp`
// sessions between active turns.
//
// Invariants:
//   - When an AGY turn completes normally (`end_turn`) on a healthy long-lived
//     ACPClient, an agyIdleSessionRoute remains registered for its acpSessionID
//     (always constructing a brand-new ProcessJournalRecorder lazily, never
//     reusing a completed turn handle's flushed recorder) so AGY-internal
//     `schedule` timers and background tasks that fire while the session is
//     idle still route `session/update` outputs into the session Journal + SSE
//     and evaluate `session/request_permission` through Ello's permission
//     engine & L3 guardrails (never returning `-32602 No active route`).
//   - All in-memory recorder mutations (`RecordText`, `RecordThinking`,
//     `RecordToolStartedWithHint`, `RecordToolFinishedWithMeta`) execute inside
//     `r.mu` strictly mutually exclusive with `flushBurst` swapping
//     `r.recorder = nil`; SSE broadcasts and `FlushTerminal` I/O stay outside `r.mu`.
//   - `handleApproval` checks `r.closed` at entry, cancels in-flight HITL
//     approval evaluation immediately when `r.stopCh` closes, and re-checks
//     `r.closed` before returning so a closed/revoked route NEVER approves a
//     tool call (fail-closed).
//   - `agyIdleRouteManager` serializes `byACPSID` map updates together with
//     `ACPClient.RegisterSessionRoutes` / `UnregisterSessionRoutes` under `m.mu`
//     (strictly ordered `m.mu -> c.mu` / `m.mu -> r.mu`, zero AB-BA cycles) so
//     `detachMatching` and `installIfAllowed` can never re-register a closed route.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const defaultIdleReactiveFlushDebounce = 1500 * time.Millisecond

type agyIdleSessionRoute struct {
	acpSessionID  string
	elloSessionID string
	botID         string
	client        *ACPClient
	reqTemplate   core.RunRequest
	journalCoord  *sessjournal.Coordinator
	redactor      *eventbus.SecretRedactor
	flushDebounce time.Duration

	mu           sync.Mutex
	closed       bool
	started      bool
	recorder     *core.ProcessJournalRecorder
	deltaPhase   core.DeltaPhaseTracker
	toolMetaByID map[string]agyToolMeta
	textChunks   []string

	flushReqCh chan struct{}
	stopOnce   sync.Once
	stopCh     chan struct{}
	doneCh     chan struct{}
}

func newAGYIdleSessionRoute(
	acpSessionID string,
	client *ACPClient,
	req core.RunRequest,
	journalCoord *sessjournal.Coordinator,
	redactor *eventbus.SecretRedactor,
	debounce time.Duration,
) *agyIdleSessionRoute {
	if debounce <= 0 {
		debounce = defaultIdleReactiveFlushDebounce
	}
	template := core.RunRequest{
		RunID:          "",
		SessionID:      req.SessionID,
		BotID:          req.BotID,
		ProjectID:      req.ProjectID,
		HarnessID:      sse.HarnessAgy,
		Model:          req.Model,
		PermissionMode: req.PermissionMode,
		Boundary: core.ExecutionBoundary{
			CWD:             req.Boundary.CWD,
			Roots:           slices.Clone(req.Boundary.Roots),
			AllowFullAccess: req.Boundary.AllowFullAccess,
		},
		EventSink: req.EventSink,
		Approval:  req.Approval,
		Redactor:  redactor,
	}
	return &agyIdleSessionRoute{
		acpSessionID:  acpSessionID,
		elloSessionID: req.SessionID,
		botID:         req.BotID,
		client:        client,
		reqTemplate:   template,
		journalCoord:  journalCoord,
		redactor:      redactor,
		flushDebounce: debounce,
		toolMetaByID:  make(map[string]agyToolMeta),
		flushReqCh:    make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
}

func (r *agyIdleSessionRoute) ensureRecorderLocked() *core.ProcessJournalRecorder {
	if r.recorder == nil {
		r.recorder = core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
			Coordinator: r.journalCoord,
			SessionID:   r.elloSessionID,
			RunID:       "",
			Model:       r.reqTemplate.Model,
			Redactor:    r.redactor,
			EventSink:   r.reqTemplate.EventSink,
			HarnessID:   sse.HarnessAgy,
		})
	}
	return r.recorder
}

func (r *agyIdleSessionRoute) isClosed() bool {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	return closed
}

func (r *agyIdleSessionRoute) armFlushTimerLocked() {
	if r.closed {
		return
	}
	select {
	case r.flushReqCh <- struct{}{}:
	default:
	}
}

func (r *agyIdleSessionRoute) startFlushLoop(baseCtx context.Context) {
	r.mu.Lock()
	if r.started || r.closed {
		r.mu.Unlock()
		return
	}
	r.started = true
	r.mu.Unlock()

	gopool.CtxGo(baseCtx, func() {
		defer close(r.doneCh)
		var timer *time.Timer
		var timerC <-chan time.Time
		stopTimer := func() {
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer, timerC = nil, nil
			}
		}
		flushWithTimeout := func() {
			flushCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
			r.flushBurst(flushCtx)
			cancel()
		}
		for {
			select {
			case <-r.flushReqCh:
				stopTimer()
				timer = time.NewTimer(r.flushDebounce)
				timerC = timer.C
			case <-timerC:
				timer, timerC = nil, nil
				flushWithTimeout()
			case <-r.stopCh:
				stopTimer()
				flushWithTimeout()
				return
			}
		}
	})
}

func (r *agyIdleSessionRoute) handleNotification(n ACPNotification) {
	upd := ParseACPUpdate(n.Params)
	switch upd.Kind {
	case "agent_message_chunk", "text_delta", "agent_thought_chunk", "thinking_delta":
		if upd.Text == "" {
			return
		}
		isThinking := upd.Kind == "agent_thought_chunk" || upd.Kind == "thinking_delta"
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		rec := r.ensureRecorderLocked()
		itemIdx := r.deltaPhase.CurrentItemIndex()
		if isThinking {
			rec.RecordThinking(upd.Text)
		} else {
			r.textChunks = append(r.textChunks, upd.Text)
			rec.RecordText(upd.Text)
		}
		r.armFlushTimerLocked()
		r.mu.Unlock()

		evType := sse.EventTextDelta
		if isThinking {
			evType = sse.EventThinkingDelta
		}
		r.emitEvent(evType, core.DeltaEventPayload{Delta: upd.Text, ItemIndex: itemIdx})

	case "tool_call":
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		rec := r.ensureRecorderLocked()
		r.deltaPhase.MarkToolPhase()
		r.toolMetaByID[upd.ToolID] = agyToolMeta{name: upd.ToolName, kind: upd.ToolKind}
		rec.RecordToolStartedWithHint(upd.ToolID, upd.ToolName, upd.RawInput, isACPFileMutatingKind(upd.ToolKind))
		r.armFlushTimerLocked()
		r.mu.Unlock()

		r.emitEvent(sse.EventToolStarted, core.ToolStartedEventPayload{
			CallID:       upd.ToolID,
			Name:         upd.ToolName,
			DisplayTitle: upd.ToolName,
			Arguments:    core.RedactRawJSON(r.redactor, upd.RawInput),
		})

	case "tool_call_update":
		if upd.Status != "completed" && upd.Status != "failed" && upd.Status != "error" {
			return
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		rec := r.ensureRecorderLocked()
		r.deltaPhase.MarkToolPhase()
		meta := r.toolMetaByID[upd.ToolID]
		toolName := upd.ToolName
		if (toolName == "" || toolName == "tool") && meta.name != "" {
			toolName = meta.name
		}
		toolKind := core.FirstNonEmpty(upd.ToolKind, meta.kind)
		outStatus := "ok"
		if upd.Status != "completed" {
			outStatus = "failed"
		}
		rec.RecordToolFinishedWithMeta(upd.ToolID, toolName, outStatus, upd.RawOutput, nil, isACPFileMutatingKind(toolKind))
		r.armFlushTimerLocked()
		r.mu.Unlock()

		r.emitEvent(sse.EventToolFinished, core.ToolFinishedEventPayload{
			CallID:  upd.ToolID,
			Name:    toolName,
			Outcome: outStatus,
			Output:  core.RedactRawJSON(r.redactor, upd.RawOutput),
		})
	}
}

func (r *agyIdleSessionRoute) handleApproval(ctx context.Context, method string, rawParams json.RawMessage) (any, *core.JSONRPCError) {
	if r.isClosed() {
		return nil, &core.JSONRPCError{
			Code:    -32602,
			Message: fmt.Sprintf("Idle route closed for sessionId=%q", r.acpSessionID),
		}
	}
	if method != "session/request_permission" {
		return acpPermissionResponse{Outcome: acpPermissionOutcome{Outcome: "cancelled"}}, nil
	}
	var params acpPermissionRequestParams
	if core.IsJSONObject(rawParams) {
		_ = json.Unmarshal(rawParams, &params)
	}
	var toolCall acpPermissionToolCall
	if core.IsJSONObject(params.ToolCall) {
		_ = json.Unmarshal(params.ToolCall, &toolCall)
	}
	tcID, _ := core.ExtractStrictJSONString(toolCall.ToolCallID)
	reqIDRaw, _ := core.ExtractStrictJSONString(params.RequestID)
	reqID := core.FirstNonEmpty(tcID, reqIDRaw, "acp_idle_perm")

	name, _ := core.ExtractStrictJSONString(toolCall.Name)
	title, _ := core.ExtractStrictJSONString(toolCall.Title)
	kind, _ := core.ExtractStrictJSONString(toolCall.Kind)
	toolName := core.FirstNonEmpty(name, title, kind, "tool")
	rawArgs := core.NormalizeJSONObjectRaw(toolCall.RawInput)

	// Cancel in-flight approval evaluation immediately if this idle route is
	// closed/revoked while waiting on HITL approval.
	evalCtx, evalCancel := context.WithCancel(ctx)
	defer evalCancel()
	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-r.stopCh:
			evalCancel()
		case <-doneWatch:
		}
	}()

	decision := core.DecideApprovalWithEvents(
		evalCtx,
		r.reqTemplate,
		r.redactor, sse.HarnessAgy, reqID,
		toolName,
		permission.ToolInputFromJSON(rawArgs),
		rawArgs,
	)
	if r.isClosed() {
		return acpPermissionResponse{Outcome: acpPermissionOutcome{Outcome: "cancelled"}}, nil
	}
	return acpPermissionResponse{
		Outcome: selectACPPermissionOutcome(decision, params.Options),
	}, nil
}

func (r *agyIdleSessionRoute) emitEvent(evType sse.EventType, payload any) {
	if r.reqTemplate.EventSink == nil {
		return
	}
	r.reqTemplate.EventSink.Emit(r.elloSessionID, evType, sse.HarnessAgy, nil, payload)
}

func (r *agyIdleSessionRoute) flushBurst(ctx context.Context) {
	r.mu.Lock()
	rec := r.recorder
	r.recorder = nil
	text := strings.Join(r.textChunks, "")
	r.textChunks = nil
	r.mu.Unlock()

	if rec != nil {
		_, _ = rec.FlushTerminal(ctx, nil, text)
	}
}

// markClosed marks the route closed and signals stopCh without blocking on
// flush completion so agyIdleRouteManager can update state atomically under m.mu.
func (r *agyIdleSessionRoute) markClosed() bool {
	r.mu.Lock()
	r.closed = true
	started := r.started
	r.mu.Unlock()
	r.stopOnce.Do(func() { close(r.stopCh) })
	return started
}

func (r *agyIdleSessionRoute) waitFlushDone(started bool) {
	if started {
		<-r.doneCh
	}
}

func (r *agyIdleSessionRoute) closeAndFlush() { r.waitFlushDone(r.markClosed()) }

// agyIdleRouteManager tracks installed idle routes for live ACP sessions so
// active handles, session stops, bot disables, and client closures can
// atomically take over or detach them.
type agyIdleRouteManager struct {
	mu       sync.Mutex
	byACPSID map[string]*agyIdleSessionRoute
}

func newAGYIdleRouteManager() *agyIdleRouteManager {
	return &agyIdleRouteManager{byACPSID: make(map[string]*agyIdleSessionRoute)}
}

// installIfAllowed atomically verifies allowFn (when non-nil), records route
// in m.byACPSID, starts its flush loop, and registers its handlers on
// ACPClient under m.mu so concurrent detachMatching calls can never race with
// registration and leave a closed route registered on ACPClient.
func (m *agyIdleRouteManager) installIfAllowed(
	ctx context.Context,
	route *agyIdleSessionRoute,
	allowFn func() bool,
) bool {
	if m == nil || route == nil || route.client == nil || route.acpSessionID == "" {
		return false
	}

	m.mu.Lock()
	if (allowFn != nil && !allowFn()) || route.isClosed() || !route.client.IsHealthy() {
		m.mu.Unlock()
		return false
	}
	prev := m.byACPSID[route.acpSessionID]
	var prevStarted bool
	if prev != nil && prev != route {
		prevStarted = prev.markClosed()
	}
	m.byACPSID[route.acpSessionID] = route
	route.startFlushLoop(context.WithoutCancel(ctx))
	route.client.RegisterSessionRoutes(route.acpSessionID, route.handleNotification, route.handleApproval)
	m.mu.Unlock()

	if prev != nil && prev != route {
		prev.waitFlushDone(prevStarted)
	}
	return true
}

// takeOver flushes and detaches any idle route for acpSessionID right before
// an active agyHandle attaches its live routes.
func (m *agyIdleRouteManager) takeOver(_ context.Context, acpSessionID string) {
	if m == nil || acpSessionID == "" {
		return
	}
	m.mu.Lock()
	route := m.byACPSID[acpSessionID]
	var started bool
	if route != nil {
		delete(m.byACPSID, acpSessionID)
		started = route.markClosed()
		if route.client != nil {
			route.client.UnregisterSessionRoutes(route.acpSessionID)
		}
	}
	m.mu.Unlock()

	if route != nil {
		route.waitFlushDone(started)
	}
}

func (m *agyIdleRouteManager) detachMatching(match func(*agyIdleSessionRoute) bool, cancelACP bool) {
	if m == nil {
		return
	}
	type detachedRoute struct {
		route   *agyIdleSessionRoute
		started bool
	}
	m.mu.Lock()
	targets := make([]detachedRoute, 0)
	for sid, route := range m.byACPSID {
		if match(route) {
			delete(m.byACPSID, sid)
			started := route.markClosed()
			if route.client != nil {
				route.client.UnregisterSessionRoutes(route.acpSessionID)
			}
			targets = append(targets, detachedRoute{route: route, started: started})
		}
	}
	m.mu.Unlock()

	for _, target := range targets {
		target.route.waitFlushDone(target.started)
		if cancelACP && target.route.client != nil && target.route.client.IsHealthy() {
			_ = target.route.client.CancelSession(target.route.acpSessionID)
		}
	}
}

func (m *agyIdleRouteManager) detachBySession(elloSessionID string, cancelACP bool) {
	if sid := strings.TrimSpace(elloSessionID); sid != "" {
		m.detachMatching(func(r *agyIdleSessionRoute) bool { return r.elloSessionID == sid }, cancelACP)
	}
}

func (m *agyIdleRouteManager) detachByBot(botID string, cancelACP bool) {
	if bid := strings.TrimSpace(botID); bid != "" {
		m.detachMatching(func(r *agyIdleSessionRoute) bool { return r.botID == bid }, cancelACP)
	}
}

func (m *agyIdleRouteManager) detachByClient(client *ACPClient) {
	if client != nil {
		m.detachMatching(func(r *agyIdleSessionRoute) bool { return r.client == client }, false)
	}
}

func (m *agyIdleRouteManager) closeAll() {
	m.detachMatching(func(_ *agyIdleSessionRoute) bool { return true }, false)
}
