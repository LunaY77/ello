package agy

// Idle reactive notification and permission routing for live loaded `agy acp`
// sessions between active turns.
//
// Invariants:
//   - When an AGY turn completes normally (`end_turn`) on a healthy long-lived
//     ACPClient, an agyIdleSessionRoute remains registered for its acpSessionID
//     so AGY-internal `schedule` timers and background tasks that fire while the
//     session is idle still route `session/update` outputs into the session
//     Journal + SSE and evaluate `session/request_permission` through Ello's
//     permission engine & L3 guardrails (never returning `-32602 No active route`).
//   - When a new active agyHandle attaches to the same acpSessionID, it first
//     flushes and detaches the idle route atomically so chronological journal
//     order is preserved with zero lost frames.
//   - On StopSession, CancelDispatchRun, session archive/delete, bot pause/
//     disable/delete, ACPClient.Close, or server shutdown, idle routes are
//     flushed and unregistered immediately.

import (
	"context"
	"encoding/json"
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
	if r.started {
		r.mu.Unlock()
		return
	}
	r.started = true
	r.mu.Unlock()

	gopool.CtxGo(baseCtx, func() {
		defer close(r.doneCh)
		var (
			timer  *time.Timer
			timerC <-chan time.Time
		)
		stopTimer := func() {
			if timer == nil {
				return
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerC = nil
		}
		for {
			select {
			case <-r.flushReqCh:
				stopTimer()
				timer = time.NewTimer(r.flushDebounce)
				timerC = timer.C
			case <-timerC:
				timer = nil
				timerC = nil
				flushCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
				r.flushBurst(flushCtx)
				cancel()
			case <-r.stopCh:
				stopTimer()
				flushCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
				r.flushBurst(flushCtx)
				cancel()
				return
			}
		}
	})
}

func (r *agyIdleSessionRoute) handleNotification(n ACPNotification) {
	upd := ParseACPUpdate(n.Params)
	switch upd.Kind {
	case "agent_message_chunk", "text_delta":
		if upd.Text == "" {
			return
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		rec := r.ensureRecorderLocked()
		r.textChunks = append(r.textChunks, upd.Text)
		itemIdx := r.deltaPhase.CurrentItemIndex()
		r.armFlushTimerLocked()
		r.mu.Unlock()

		r.emitEvent(sse.EventTextDelta, core.DeltaEventPayload{Delta: upd.Text, ItemIndex: itemIdx})
		rec.RecordText(upd.Text)

	case "agent_thought_chunk", "thinking_delta":
		if upd.Text == "" {
			return
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		rec := r.ensureRecorderLocked()
		itemIdx := r.deltaPhase.CurrentItemIndex()
		r.armFlushTimerLocked()
		r.mu.Unlock()

		r.emitEvent(sse.EventThinkingDelta, core.DeltaEventPayload{Delta: upd.Text, ItemIndex: itemIdx})
		rec.RecordThinking(upd.Text)

	case "tool_call":
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		rec := r.ensureRecorderLocked()
		r.deltaPhase.MarkToolPhase()
		r.toolMetaByID[upd.ToolID] = agyToolMeta{name: upd.ToolName, kind: upd.ToolKind}
		r.armFlushTimerLocked()
		r.mu.Unlock()

		r.emitEvent(sse.EventToolStarted, core.ToolStartedEventPayload{
			CallID:       upd.ToolID,
			Name:         upd.ToolName,
			DisplayTitle: upd.ToolName,
			Arguments:    core.RedactRawJSON(r.redactor, upd.RawInput),
		})
		rec.RecordToolStartedWithHint(upd.ToolID, upd.ToolName, upd.RawInput, isACPFileMutatingKind(upd.ToolKind))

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
		r.armFlushTimerLocked()
		r.mu.Unlock()

		toolName := upd.ToolName
		if (toolName == "" || toolName == "tool") && meta.name != "" {
			toolName = meta.name
		}
		toolKind := core.FirstNonEmpty(upd.ToolKind, meta.kind)
		outStatus := "ok"
		if upd.Status != "completed" {
			outStatus = "failed"
		}
		r.emitEvent(sse.EventToolFinished, core.ToolFinishedEventPayload{
			CallID:  upd.ToolID,
			Name:    toolName,
			Outcome: outStatus,
			Output:  core.RedactRawJSON(r.redactor, upd.RawOutput),
		})
		rec.RecordToolFinishedWithMeta(upd.ToolID, toolName, outStatus, upd.RawOutput, nil, isACPFileMutatingKind(toolKind))
	}
}

func (r *agyIdleSessionRoute) handleApproval(ctx context.Context, method string, rawParams json.RawMessage) (any, *core.JSONRPCError) {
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

	decision := core.DecideApprovalWithEvents(
		ctx,
		r.reqTemplate,
		r.redactor, sse.HarnessAgy, reqID,
		toolName,
		permission.ToolInputFromJSON(rawArgs),
		rawArgs,
	)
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

func (r *agyIdleSessionRoute) closeAndFlush() {
	r.mu.Lock()
	r.closed = true
	started := r.started
	r.mu.Unlock()

	r.stopOnce.Do(func() {
		close(r.stopCh)
	})
	if started {
		<-r.doneCh
	}
}

// agyIdleRouteManager tracks installed idle routes for live ACP sessions so
// active handles, session stops, bot disables, and client closures can
// atomically take over or detach them.
type agyIdleRouteManager struct {
	mu       sync.Mutex
	byACPSID map[string]*agyIdleSessionRoute
}

func newAGYIdleRouteManager() *agyIdleRouteManager {
	return &agyIdleRouteManager{
		byACPSID: make(map[string]*agyIdleSessionRoute),
	}
}

func (m *agyIdleRouteManager) install(ctx context.Context, route *agyIdleSessionRoute) {
	if m == nil || route == nil || route.client == nil || route.acpSessionID == "" {
		return
	}
	route.startFlushLoop(context.WithoutCancel(ctx))

	m.mu.Lock()
	prev := m.byACPSID[route.acpSessionID]
	m.byACPSID[route.acpSessionID] = route
	m.mu.Unlock()

	if prev != nil && prev != route {
		prev.closeAndFlush()
	}
	route.client.RegisterSessionRoutes(route.acpSessionID, route.handleNotification, route.handleApproval)
}

// takeOver flushes and detaches any idle route for acpSessionID right before
// an active agyHandle attaches its live routes.
func (m *agyIdleRouteManager) takeOver(_ context.Context, acpSessionID string) {
	if m == nil || acpSessionID == "" {
		return
	}
	m.mu.Lock()
	route := m.byACPSID[acpSessionID]
	delete(m.byACPSID, acpSessionID)
	m.mu.Unlock()

	if route != nil {
		route.closeAndFlush()
	}
}

func (m *agyIdleRouteManager) detachMatching(match func(*agyIdleSessionRoute) bool, cancelACP bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	targets := make([]*agyIdleSessionRoute, 0)
	for sid, route := range m.byACPSID {
		if match(route) {
			targets = append(targets, route)
			delete(m.byACPSID, sid)
		}
	}
	m.mu.Unlock()

	for _, route := range targets {
		route.closeAndFlush()
		if route.client != nil {
			route.client.UnregisterSessionRoutes(route.acpSessionID)
			if cancelACP && route.client.IsHealthy() {
				_ = route.client.CancelSession(route.acpSessionID)
			}
		}
	}
}

func (m *agyIdleRouteManager) detachBySession(elloSessionID string, cancelACP bool) {
	sid := strings.TrimSpace(elloSessionID)
	if sid == "" {
		return
	}
	m.detachMatching(func(r *agyIdleSessionRoute) bool {
		return r.elloSessionID == sid
	}, cancelACP)
}

func (m *agyIdleRouteManager) detachByBot(botID string, cancelACP bool) {
	bid := strings.TrimSpace(botID)
	if bid == "" {
		return
	}
	m.detachMatching(func(r *agyIdleSessionRoute) bool {
		return r.botID == bid
	}, cancelACP)
}

func (m *agyIdleRouteManager) detachByClient(client *ACPClient) {
	if client == nil {
		return
	}
	m.detachMatching(func(r *agyIdleSessionRoute) bool {
		return r.client == client
	}, false)
}

func (m *agyIdleRouteManager) closeAll() {
	m.detachMatching(func(_ *agyIdleSessionRoute) bool { return true }, false)
}
