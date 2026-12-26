// Package eventwait implements Ello's unified SQLite-persisted non-blocking
// event and one-shot deadline wait engine (`event_waits`).
//
// Concurrency & atomicity invariants:
//   - Early event resolution (delegate settlement, mail reply, approval
//     resolution, external event) executes inside the same SQLite BEGIN
//     IMMEDIATE WriteTx as the domain state change (`ResolveMatchingInTx`),
//     transitioning `state = 'active'` -> `'resolved_by_event'` atomically.
//     This immediately voids any armed `deadline_at` timer so the target
//     session is NEVER woken twice.
//   - Timeout sweeps (`SweepDueTimeouts`) claim due rows via an atomic
//     compare-and-swap `WHERE id = ? AND state = 'active'` update to
//     `'timed_out'` before delivering a structured wake carrying live target
//     diagnostics.
//   - Active waits persist in SQLite across server restarts and resume
//     scanning automatically when the automation scheduler starts.
package eventwait

import (
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

// WaitKind classifies the event that resolves an event_waits row early.
type WaitKind string

// Canonical event_waits.wait_kind values enforced by ck_event_waits_kind.
const (
	WaitKindDelegateSettled  WaitKind = "delegate_settled"
	WaitKindMailReply        WaitKind = "mail_reply"
	WaitKindApprovalResolved WaitKind = "approval_resolved"
	WaitKindTimer            WaitKind = "timer"
	WaitKindExternalEvent    WaitKind = "external_event"
)

// WaitState represents the lifecycle state of an event_waits row.
type WaitState string

// Canonical event_waits.state values enforced by ck_event_waits_state.
const (
	WaitStateActive          WaitState = "active"
	WaitStateResolvedByEvent WaitState = "resolved_by_event"
	WaitStateTimedOut        WaitState = "timed_out"
	WaitStateCancelled       WaitState = "cancelled"
)

// View is the API projection of a persisted event_waits row.
type View struct {
	ID              string    `json:"id"`
	TargetBotID     string    `json:"target_bot_id"`
	TargetSessionID string    `json:"target_session_id"`
	WorkItemID      *string   `json:"work_item_id,omitempty"`
	WaitKind        WaitKind  `json:"wait_kind"`
	MatchRefID      string    `json:"match_ref_id"`
	DeadlineAt      *string   `json:"deadline_at,omitempty"`
	PromptNote      string    `json:"prompt_note"`
	State           WaitState `json:"state"`
	CreatedAt       string    `json:"created_at"`
	ResolvedAt      *string   `json:"resolved_at,omitempty"`
}

// CreateInput configures a new persistent event_waits registration.
type CreateInput struct {
	TargetBotID     string
	TargetSessionID string
	WorkItemID      *string
	WaitKind        WaitKind
	MatchRefID      string
	Timeout         time.Duration
	DeadlineAt      *time.Time
	PromptNote      string
	Traceparent     string
	Tracestate      string
}

// ListInput filters persisted event_waits rows.
type ListInput struct {
	TargetBotID     *string
	TargetSessionID *string
	WorkItemID      *string
	WaitKind        *WaitKind
	MatchRefID      *string
	State           *WaitState
	Limit           int
}

type eventWaitOutboxPatch struct {
	WaitKind   string  `json:"wait_kind"`
	MatchRefID string  `json:"match_ref_id"`
	State      string  `json:"state"`
	DeadlineAt *string `json:"deadline_at,omitempty"`
	ResolvedAt *string `json:"resolved_at,omitempty"`
}

func isCreatableWaitKind(k WaitKind) bool {
	switch k {
	case WaitKindDelegateSettled, WaitKindMailReply, WaitKindTimer, WaitKindExternalEvent:
		return true
	default:
		return false
	}
}

func isValidWaitKind(k WaitKind) bool {
	switch k {
	case WaitKindDelegateSettled, WaitKindMailReply, WaitKindApprovalResolved,
		WaitKindTimer, WaitKindExternalEvent:
		return true
	default:
		return false
	}
}

func isValidWaitState(st WaitState) bool {
	switch st {
	case WaitStateActive, WaitStateResolvedByEvent, WaitStateTimedOut, WaitStateCancelled:
		return true
	default:
		return false
	}
}

func rowToView(r *model.EventWait) View {
	return View{
		ID:              r.ID,
		TargetBotID:     r.TargetBotID,
		TargetSessionID: r.TargetSessionID,
		WorkItemID:      r.WorkItemID,
		WaitKind:        WaitKind(r.WaitKind),
		MatchRefID:      r.MatchRefID,
		DeadlineAt:      r.DeadlineAt,
		PromptNote:      r.PromptNote,
		State:           WaitState(r.State),
		CreatedAt:       r.CreatedAt,
		ResolvedAt:      r.ResolvedAt,
	}
}
