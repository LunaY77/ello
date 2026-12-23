package scheduler

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	maxRunActivityRunes     = 140
	maxTrackedActivityItems = 1024
)

// RunActivityEvent is the strongly-typed in-memory summary forwarded to
// GlobalRunActivityPublisher for throttled Global SSE "run.activity" delivery.
type RunActivityEvent struct {
	BotID           string
	SessionID       string
	ParentSessionID *string
	RunID           string
	Status          string
	CurrentActivity string
}

// GlobalRunActivityPublisher forwards secret-redacted, throttled run activity
// updates to the Global SSE event bus without writing to SQLite change_events.
type GlobalRunActivityPublisher interface {
	PublishRunActivity(ev RunActivityEvent)
	ClearRunActivity(runID string)
}

type runActivityRecord struct {
	runID           string
	botID           string
	sessionID       string
	parentSessionID *string
	status          RunStatus
	currentActivity string
}

// RunActivityTracker maintains the latest secret-redacted, truncated live
// activity phrase per active run purely in memory (zero SQLite writes) and
// forwards throttled summary events to GlobalRunActivityPublisher.
//
// Concurrency invariant: RunActivityTracker.mu is ALWAYS released before
// calling publisher.PublishRunActivity or publisher.ClearRunActivity so lock
// ordering stays strictly acyclic with GlobalEventBus and RunScheduler.
type RunActivityTracker struct {
	mu        sync.RWMutex
	byRun     map[string]*runActivityRecord
	bySession map[string]string
	redactor  *eventbus.SecretRedactor
	publisher GlobalRunActivityPublisher
}

// NewRunActivityTracker constructs an in-memory RunActivityTracker.
func NewRunActivityTracker(redactor *eventbus.SecretRedactor, publisher GlobalRunActivityPublisher) *RunActivityTracker {
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	return &RunActivityTracker{
		byRun:     make(map[string]*runActivityRecord),
		bySession: make(map[string]string),
		redactor:  redactor,
		publisher: publisher,
	}
}

// TrackRun registers a newly scheduled active run with its owning bot, session,
// and optional parent_session_id so subsequent session SSE events project
// accurate Global SSE run.activity scopes.
func (t *RunActivityTracker) TrackRun(
	runID, botID, sessionID string,
	parentSessionID *string,
	status RunStatus,
) {
	if t == nil {
		return
	}
	rid := strings.TrimSpace(runID)
	sid := strings.TrimSpace(sessionID)
	if rid == "" || sid == "" {
		return
	}
	if status == "" {
		status = RunStatusQueued
	}
	t.mu.Lock()
	if len(t.byRun) >= maxTrackedActivityItems {
		for k, rec := range t.byRun {
			if rec.sessionID != sid {
				delete(t.byRun, k)
				if t.bySession[rec.sessionID] == k {
					delete(t.bySession, rec.sessionID)
				}
				break
			}
		}
	}
	rec := &runActivityRecord{
		runID:           rid,
		botID:           strings.TrimSpace(botID),
		sessionID:       sid,
		parentSessionID: sse.CloneStringPtr(parentSessionID),
		status:          status,
	}
	t.byRun[rid] = rec
	t.bySession[sid] = rid
	t.mu.Unlock()
}

// ClearRun removes runID from in-memory tracking and clears its Global SSE
// throttle entry so completed or abnormally exited runs never leak memory.
func (t *RunActivityTracker) ClearRun(runID, sessionID string) {
	if t == nil {
		return
	}
	rid := strings.TrimSpace(runID)
	sid := strings.TrimSpace(sessionID)
	t.mu.Lock()
	if rec, ok := t.byRun[rid]; ok {
		if sid == "" {
			sid = rec.sessionID
		}
		delete(t.byRun, rid)
	}
	if sid != "" && t.bySession[sid] == rid {
		delete(t.bySession, sid)
	}
	pub := t.publisher
	t.mu.Unlock()

	if pub != nil && rid != "" {
		pub.ClearRunActivity(rid)
	}
}

// CurrentActivityForRun returns the latest redacted live activity phrase for
// runID, or nil when no live phrase has been recorded.
func (t *RunActivityTracker) CurrentActivityForRun(runID string) *string {
	if t == nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	t.mu.RLock()
	rec := t.byRun[strings.TrimSpace(runID)]
	var phrase string
	if rec != nil {
		phrase = rec.currentActivity
	}
	t.mu.RUnlock()
	if phrase == "" {
		return nil
	}
	return &phrase
}

// CurrentActivityForSession returns the latest redacted live activity phrase
// for sessionID's active run, or nil when none is active.
func (t *RunActivityTracker) CurrentActivityForSession(sessionID string) *string {
	if t == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	t.mu.RLock()
	rid := t.bySession[strings.TrimSpace(sessionID)]
	var phrase string
	if rid != "" {
		if rec := t.byRun[rid]; rec != nil {
			phrase = rec.currentActivity
		}
	}
	t.mu.RUnlock()
	if phrase == "" {
		return nil
	}
	return &phrase
}

// ObserveEvent updates the live activity phrase for an active run from
// tool.started, approval.requested, approval.resolved, and run.state session
// SSE events and forwards a summary event to GlobalRunActivityPublisher.
func (t *RunActivityTracker) ObserveEvent(ev sse.StreamEvent) {
	if t == nil {
		return
	}
	switch ev.Event {
	case sse.EventToolStarted, sse.EventApprovalRequested, sse.EventApprovalResolved, sse.EventRunState:
	default:
		return
	}

	runID := ""
	if ev.RunID != nil {
		runID = strings.TrimSpace(*ev.RunID)
	}
	sessionID := strings.TrimSpace(ev.SessionID)
	if sessionID == "" {
		return
	}

	nextStatus, nextPhrase, isTerminal, hasUpdate := t.deriveActivityUpdate(ev)
	if !hasUpdate {
		return
	}

	var (
		outEvent *RunActivityEvent
		pub      GlobalRunActivityPublisher
	)
	t.mu.Lock()
	pub = t.publisher
	if runID == "" {
		runID = t.bySession[sessionID]
	}
	if runID == "" {
		t.mu.Unlock()
		return
	}
	rec := t.byRun[runID]
	if rec == nil && !isTerminal {
		rec = &runActivityRecord{
			runID:     runID,
			sessionID: sessionID,
			status:    RunStatusRunning,
		}
		t.byRun[runID] = rec
		t.bySession[sessionID] = runID
	}
	if isTerminal {
		var botID string
		var parentSID *string
		if rec != nil {
			botID = rec.botID
			parentSID = sse.CloneStringPtr(rec.parentSessionID)
			delete(t.byRun, runID)
			if t.bySession[rec.sessionID] == runID {
				delete(t.bySession, rec.sessionID)
			}
		} else if t.bySession[sessionID] == runID {
			delete(t.bySession, sessionID)
		}
		if pub != nil {
			outEvent = &RunActivityEvent{
				BotID:           botID,
				SessionID:       sessionID,
				ParentSessionID: parentSID,
				RunID:           runID,
				Status:          string(nextStatus),
				CurrentActivity: "",
			}
		}
		t.mu.Unlock()
		if pub != nil && outEvent != nil {
			pub.PublishRunActivity(*outEvent)
		}
		return
	}

	if nextStatus != "" {
		rec.status = nextStatus
	}
	if nextPhrase != "" {
		rec.currentActivity = nextPhrase
	}
	if pub != nil {
		outEvent = &RunActivityEvent{
			BotID:           rec.botID,
			SessionID:       rec.sessionID,
			ParentSessionID: sse.CloneStringPtr(rec.parentSessionID),
			RunID:           rec.runID,
			Status:          string(rec.status),
			CurrentActivity: rec.currentActivity,
		}
	}
	t.mu.Unlock()

	if pub != nil && outEvent != nil {
		pub.PublishRunActivity(*outEvent)
	}
}

func (t *RunActivityTracker) deriveActivityUpdate(ev sse.StreamEvent) (status RunStatus, phrase string, isTerminal bool, ok bool) {
	switch ev.Event {
	case sse.EventToolStarted:
		rawPhrase := formatToolStartedActivity(ev.Payload)
		if rawPhrase == "" {
			return "", "", false, false
		}
		return RunStatusRunning, t.sanitizePhrase(rawPhrase), false, true

	case sse.EventApprovalRequested:
		rawPhrase := formatApprovalRequestedActivity(ev.Payload)
		return RunStatusWaitingForUser, t.sanitizePhrase(rawPhrase), false, true

	case sse.EventApprovalResolved:
		return RunStatusRunning, t.sanitizePhrase("Resuming after approval"), false, true

	case sse.EventRunState:
		var p struct {
			Status string `json:"status"`
			State  string `json:"state"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		st := RunStatus(strings.TrimSpace(p.Status))
		switch st {
		case RunStatusCompleted, RunStatusFailed, RunStatusCancelled, RunStatusInterrupted:
			return st, "", true, true
		case RunStatusQueued, RunStatusRunning, RunStatusWaitingForUser, RunStatusWaitingForPeer:
			return st, "", false, true
		}
		switch strings.TrimSpace(p.State) {
		case "compacting":
			return RunStatusRunning, t.sanitizePhrase("Compacting context"), false, true
		case "retrying":
			return RunStatusRunning, t.sanitizePhrase("Retrying model request"), false, true
		}
	}
	return "", "", false, false
}

func (t *RunActivityTracker) sanitizePhrase(raw string) string {
	collapsed := strings.Join(strings.Fields(raw), " ")
	if collapsed == "" {
		return ""
	}
	return t.redactor.RedactAndTruncate(collapsed, maxRunActivityRunes)
}

func formatToolStartedActivity(raw json.RawMessage) string {
	var p struct {
		Name            string          `json:"name"`
		ToolName        string          `json:"tool_name"`
		DisplayTitle    string          `json:"display_title"`
		DisplaySubtitle string          `json:"display_subtitle"`
		Summary         string          `json:"summary"`
		Arguments       json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	title := strings.TrimSpace(p.DisplayTitle)
	if title == "" {
		title = strings.TrimSpace(p.ToolName)
	}
	if title == "" {
		title = strings.TrimSpace(p.Name)
	}
	detail := strings.TrimSpace(p.DisplaySubtitle)
	if detail == "" {
		detail = strings.TrimSpace(p.Summary)
	}
	if detail == "" {
		detail = extractToolArgHint(p.Arguments)
	}
	switch {
	case title != "" && detail != "":
		return title + ": " + detail
	case title != "":
		return "Running " + title
	case detail != "":
		return detail
	default:
		return ""
	}
}

func extractToolArgHint(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) == 0 {
		return ""
	}
	for _, key := range []string{"command", "cmd", "file_path", "path", "pattern", "query", "url"} {
		v, ok := fields[key].(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if key == "file_path" || key == "path" {
			base := filepath.Base(strings.ReplaceAll(trimmed, `\`, "/"))
			if base != "" && base != "." && base != "/" {
				return base
			}
		}
		if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		return trimmed
	}
	return ""
}

func formatApprovalRequestedActivity(raw json.RawMessage) string {
	var p struct {
		ToolName string `json:"tool_name"`
		Summary  string `json:"summary"`
	}
	_ = json.Unmarshal(raw, &p)
	if s := strings.TrimSpace(p.Summary); s != "" {
		return "Waiting for approval: " + s
	}
	if tn := strings.TrimSpace(p.ToolName); tn != "" {
		return "Waiting for approval: " + tn
	}
	return "Waiting for approval"
}
