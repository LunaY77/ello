package journal_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

func TestSessionActivityPublisherPersistsJournalAndBroadcastsSSE(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(t.TempDir(), "journals")})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := db.NowISO()
	const (
		botID  = "bot_act_1"
		sessID = "sess_act_1"
	)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "Lead", NameKey: "lead", DefaultHarnessID: string(sse.HarnessCodex),
			Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, SessionKind: "home", BotID: botID, HarnessID: string(sse.HarnessCodex),
			Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	coord := sessjournal.NewCoordinator(db, store)
	if _, err := coord.InitSession(ctx, sessID, "", string(sse.HarnessCodex), "gpt-5.4", nil, nil); err != nil {
		t.Fatalf("InitSession: %v", err)
	}
	bus := sse.NewEventBus(sse.BusOptions{})
	t.Cleanup(bus.Close)

	sub, err := bus.Subscribe(sessID, "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(sub.Close)

	pub := sessjournal.NewActivityPublisher(coord, bus)
	runID := "run_act_1"
	if err := db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID: runID, SessionID: sessID, BotID: botID, HarnessID: string(sse.HarnessCodex),
		Status: "running", TriggerKind: "user", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	node, err := pub.PublishActivity(ctx, sessID, sessjournal.SessionActivityEvent{
		ActivityID:   "mail:bmsg_100",
		Domain:       sessjournal.ActivityDomainMail,
		Verb:         sessjournal.ActivityVerbAsked,
		EntityID:     "bmsg_100",
		State:        "waiting",
		SubjectLabel: "@Reviewer",
		Summary:      "Please verify\n\tthe PR & diff",
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     "sess_reviewer_1",
	}, &runID)
	if err != nil {
		t.Fatalf("PublishActivity: %v", err)
	}
	if node.Kind != daljournal.KindSystemNotice || node.Seq != 1 {
		t.Fatalf("unexpected session_node: %+v", node)
	}

	// 1. Verify `.v4.jsonl` persistence and exact metadata fields (including '@' stripping & single-line summary).
	nodes, recs, err := coord.ReadActiveRecords(ctx, sessID)
	if err != nil || len(nodes) != 2 || len(recs) != 2 {
		t.Fatalf("ReadActiveRecords: nodes=%d recs=%d err=%v", len(nodes), len(recs), err)
	}
	var persisted struct {
		Code     string                           `json:"code"`
		Text     string                           `json:"text"`
		Metadata sessjournal.SessionActivityEvent `json:"metadata"`
	}
	if err := json.Unmarshal(recs[1].Data, &persisted); err != nil {
		t.Fatalf("unmarshal persisted record: %v", err)
	}
	if persisted.Code != sessjournal.SessionActivityNoticeCode {
		t.Fatalf("code = %q, want %q", persisted.Code, sessjournal.SessionActivityNoticeCode)
	}
	meta := persisted.Metadata
	if meta.ActivityID != "mail:bmsg_100" || meta.Domain != sessjournal.ActivityDomainMail ||
		meta.Verb != sessjournal.ActivityVerbAsked || meta.EntityID != "bmsg_100" ||
		meta.State != "waiting" || meta.SubjectLabel != "Reviewer" ||
		meta.Summary != "Please verify the PR & diff" ||
		meta.TargetKind != sessjournal.ActivityTargetSession || meta.TargetID != "sess_reviewer_1" {
		t.Fatalf("unexpected persisted metadata: %+v", meta)
	}
	if strings.Contains(string(recs[1].Data), `\u0026`) {
		t.Fatalf("expected unescaped canonical JSON in journal record, got %s", string(recs[1].Data))
	}

	// 2. Verify live SSE broadcast on EventBus.
	item, ok := sub.Next(ctx)
	if !ok || item.Event == nil {
		t.Fatalf("expected live SSE event")
	}
	if item.Event.Event != sse.EventSystemNotice || item.Event.Harness != sse.HarnessCodex {
		t.Fatalf("unexpected SSE envelope: %+v", item.Event)
	}
	var ssePayload sessjournal.SessionActivitySSEPayload
	if err := json.Unmarshal(item.Event.Payload, &ssePayload); err != nil {
		t.Fatalf("unmarshal SSE payload: %v", err)
	}
	if ssePayload.Code != sessjournal.SessionActivityNoticeCode || ssePayload.NodeID != node.NodeID || ssePayload.Seq != node.Seq {
		t.Fatalf("unexpected SSE payload header: %+v", ssePayload)
	}
	if ssePayload.Metadata != meta {
		t.Fatalf("SSE metadata %+v != persisted metadata %+v", ssePayload.Metadata, meta)
	}

	// 3. Verify session.activity notices are excluded from portable handoff turns.
	handoff := sessjournal.CompileHandoffPack(sessjournal.HandoffPackInput{
		Strategy:        sessjournal.HandoffFullTranscript,
		SourceSessionID: sessID,
		Records:         recs,
	})
	if strings.Contains(handoff, "Please verify the PR") {
		t.Fatalf("session.activity notice should not pollute handoff pack:\n%s", handoff)
	}

	// 4. Verify validation rejects invalid domains/verbs/target kinds.
	if _, err := pub.PublishActivity(ctx, sessID, sessjournal.SessionActivityEvent{
		Domain: "invalid", Verb: sessjournal.ActivityVerbAsked, EntityID: "e1", State: "ok",
		TargetKind: sessjournal.ActivityTargetSession, TargetID: "s1",
	}, nil); err == nil {
		t.Fatal("expected validation error for invalid domain")
	}
}
