package journal

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SessionActivityNoticeCode is the canonical system.notice code written into
// `.v4.jsonl` journals and broadcast over session SSE for unified activity rows.
const SessionActivityNoticeCode = "session.activity"

const (
	activityIDPrefix         = "act_"
	maxActivitySubjectRunes  = 120
	maxActivitySummaryRunes  = 200
	maxActivityStateRunes    = 64
	maxActivityEntityIDRunes = 160
	maxActivityTargetIDRunes = 512
)

// ActivityDomain identifies the originating orchestration or tracking domain
// for a session.activity timeline event.
type ActivityDomain string

// Canonical session.activity domains.
const (
	ActivityDomainWorkItem ActivityDomain = "work_item"
	ActivityDomainMail     ActivityDomain = "mail"
	ActivityDomainSwarm    ActivityDomain = "swarm"
	ActivityDomainWatch    ActivityDomain = "watch"
)

// ActivityVerb identifies the action recorded by a session.activity event.
type ActivityVerb string

// Canonical session.activity verbs.
const (
	ActivityVerbItemUpdated    ActivityVerb = "item_updated"
	ActivityVerbAsked          ActivityVerb = "asked"
	ActivityVerbCommented      ActivityVerb = "commented"
	ActivityVerbHanded         ActivityVerb = "handed"
	ActivityVerbSpawned        ActivityVerb = "spawned"
	ActivityVerbWatchArmed     ActivityVerb = "watch_armed"
	ActivityVerbWatchOver      ActivityVerb = "watch_over"
	ActivityVerbWatchCancelled ActivityVerb = "watch_cancelled"
)

// ActivityTargetKind identifies how a UI client should navigate when a user
// clicks a rendered session.activity row.
type ActivityTargetKind string

// Canonical session.activity navigation target kinds.
const (
	ActivityTargetWorkItem ActivityTargetKind = "work_item"
	ActivityTargetSession  ActivityTargetKind = "session"
	ActivityTargetURL      ActivityTargetKind = "url"
)

// SessionActivityEvent is the structured metadata payload stored in
// `system.notice` (`code = "session.activity"`) journal records and broadcast
// over the session SSE EventBus.
type SessionActivityEvent struct {
	ActivityID   string             `json:"activity_id"`
	Domain       ActivityDomain     `json:"domain"`
	Verb         ActivityVerb       `json:"verb"`
	EntityID     string             `json:"entity_id"`
	State        string             `json:"state"`
	SubjectLabel string             `json:"subject_label"`
	Summary      string             `json:"summary"`
	TargetKind   ActivityTargetKind `json:"target_kind"`
	TargetID     string             `json:"target_id"`
}

// SessionActivitySSEPayload is the strongly-typed SSE frame payload emitted
// on sse.EventSystemNotice right after committing a session.activity record.
type SessionActivitySSEPayload struct {
	Code     string               `json:"code"`
	Text     string               `json:"text"`
	NodeID   string               `json:"node_id"`
	Seq      int64                `json:"seq"`
	Metadata SessionActivityEvent `json:"metadata"`
}

// ActivityPublisher persists a structured session.activity system.notice into
// the target session's `.v4.jsonl` journal + `session_nodes` index and
// synchronously broadcasts it on the session SSE EventBus.
type ActivityPublisher interface {
	PublishActivity(ctx context.Context, sessionID string, event SessionActivityEvent, runID *string) (*model.SessionNode, error)
}

// SessionActivityPublisher adapts a journal Coordinator and session SSE
// EventBus into an ActivityPublisher for domain services (mailbox, swarm,
// work items, and watches).
type SessionActivityPublisher struct {
	coord *Coordinator
	bus   *sse.EventBus
}

// NewActivityPublisher constructs a SessionActivityPublisher wiring coord and bus.
func NewActivityPublisher(coord *Coordinator, bus *sse.EventBus) *SessionActivityPublisher {
	return &SessionActivityPublisher{
		coord: coord,
		bus:   bus,
	}
}

// PublishActivity validates and normalizes event, appends a `system.notice`
// (`code = "session.activity"`) record to sessionID's `.v4.jsonl` journal and
// `session_nodes` table, and synchronously broadcasts the update on EventBus.
func (p *SessionActivityPublisher) PublishActivity(
	ctx context.Context,
	sessionID string,
	event SessionActivityEvent,
	runID *string,
) (*model.SessionNode, error) {
	if p == nil || p.coord == nil {
		return nil, errno.InternalError.WithMessage("session activity publisher requires a journal coordinator")
	}
	bus := p.bus
	if bus == nil {
		bus = p.coord.eventBus()
	}
	return p.coord.publishActivityWithBus(ctx, sessionID, event, runID, bus)
}

// PublishActivity implements ActivityPublisher directly on Coordinator using
// the EventBus configured via SetEventBus (if any).
func (j *Coordinator) PublishActivity(
	ctx context.Context,
	sessionID string,
	event SessionActivityEvent,
	runID *string,
) (*model.SessionNode, error) {
	if j == nil {
		return nil, errno.InternalError.WithMessage("session journal coordinator is nil")
	}
	return j.publishActivityWithBus(ctx, sessionID, event, runID, j.eventBus())
}

func (j *Coordinator) publishActivityWithBus(
	ctx context.Context,
	sessionID string,
	event SessionActivityEvent,
	runID *string,
	bus *sse.EventBus,
) (*model.SessionNode, error) {
	cleanSID := strings.TrimSpace(sessionID)
	if cleanSID == "" {
		return nil, errno.ValidationError.WithMessage("session_id is required for session.activity")
	}
	norm, err := normalizeSessionActivityEvent(event)
	if err != nil {
		return nil, err
	}
	noticeText := formatActivityNoticeText(norm)
	node, err := j.AppendNotice(ctx, cleanSID, SessionActivityNoticeCode, noticeText, norm, runID)
	if err != nil {
		return nil, err
	}

	if bus != nil && !bus.IsClosed() {
		harnessID := j.lookupSessionHarnessID(ctx, cleanSID)
		_, _ = bus.Publish(cleanSID, sse.EventSystemNotice, harnessID, runID, SessionActivitySSEPayload{
			Code:     SessionActivityNoticeCode,
			Text:     noticeText,
			NodeID:   node.NodeID,
			Seq:      node.Seq,
			Metadata: norm,
		})
	}
	return node, nil
}

func (j *Coordinator) lookupSessionHarnessID(ctx context.Context, sessionID string) sse.HarnessID {
	if j == nil || j.db == nil {
		return sse.HarnessNative
	}
	row, err := j.db.ReaderQuery.Session.WithContext(ctx).
		Select(j.db.ReaderQuery.Session.HarnessID).
		Where(j.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil || row == nil {
		return sse.HarnessNative
	}
	return sse.NormalizeHarnessID(row.HarnessID)
}

func normalizeSessionActivityEvent(ev SessionActivityEvent) (SessionActivityEvent, error) {
	if !isValidActivityDomain(ev.Domain) {
		return SessionActivityEvent{}, errno.ValidationError.WithMessage(fmt.Sprintf("invalid session.activity domain %q", ev.Domain))
	}
	if !isValidActivityVerb(ev.Verb) {
		return SessionActivityEvent{}, errno.ValidationError.WithMessage(fmt.Sprintf("invalid session.activity verb %q", ev.Verb))
	}
	if !isValidActivityTargetKind(ev.TargetKind) {
		return SessionActivityEvent{}, errno.ValidationError.WithMessage(fmt.Sprintf("invalid session.activity target_kind %q", ev.TargetKind))
	}

	entityID := TruncateRunes(collapseSingleLine(ev.EntityID), maxActivityEntityIDRunes)
	if entityID == "" {
		return SessionActivityEvent{}, errno.ValidationError.WithMessage("session.activity entity_id is required")
	}
	state := TruncateRunes(collapseSingleLine(ev.State), maxActivityStateRunes)
	if state == "" {
		return SessionActivityEvent{}, errno.ValidationError.WithMessage("session.activity state is required")
	}
	targetID := TruncateRunes(collapseSingleLine(ev.TargetID), maxActivityTargetIDRunes)
	if targetID == "" {
		return SessionActivityEvent{}, errno.ValidationError.WithMessage("session.activity target_id is required")
	}

	activityID := collapseSingleLine(ev.ActivityID)
	if activityID == "" {
		activityID = constants.MustNewPrefixedID(activityIDPrefix)
	}
	// Strip leading '@' prefix so Bot display names never render with '@'.
	subjectLabel := TruncateRunes(strings.TrimLeft(collapseSingleLine(ev.SubjectLabel), "@"), maxActivitySubjectRunes)
	summary := TruncateRunes(collapseSingleLine(ev.Summary), maxActivitySummaryRunes)

	return SessionActivityEvent{
		ActivityID:   activityID,
		Domain:       ev.Domain,
		Verb:         ev.Verb,
		EntityID:     entityID,
		State:        state,
		SubjectLabel: subjectLabel,
		Summary:      summary,
		TargetKind:   ev.TargetKind,
		TargetID:     targetID,
	}, nil
}

func formatActivityNoticeText(ev SessionActivityEvent) string {
	switch {
	case ev.SubjectLabel != "" && ev.Summary != "":
		return fmt.Sprintf("%s: %s", ev.SubjectLabel, ev.Summary)
	case ev.Summary != "":
		return ev.Summary
	case ev.SubjectLabel != "":
		return fmt.Sprintf("%s (%s)", ev.SubjectLabel, ev.State)
	default:
		return fmt.Sprintf("%s (%s)", ev.Verb, ev.State)
	}
}

func collapseSingleLine(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

func isValidActivityDomain(d ActivityDomain) bool {
	switch d {
	case ActivityDomainWorkItem, ActivityDomainMail, ActivityDomainSwarm, ActivityDomainWatch:
		return true
	default:
		return false
	}
}

func isValidActivityVerb(v ActivityVerb) bool {
	switch v {
	case ActivityVerbItemUpdated,
		ActivityVerbAsked,
		ActivityVerbCommented,
		ActivityVerbHanded,
		ActivityVerbSpawned,
		ActivityVerbWatchArmed,
		ActivityVerbWatchOver,
		ActivityVerbWatchCancelled:
		return true
	default:
		return false
	}
}

func isValidActivityTargetKind(k ActivityTargetKind) bool {
	switch k {
	case ActivityTargetWorkItem, ActivityTargetSession, ActivityTargetURL:
		return true
	default:
		return false
	}
}
