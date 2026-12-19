package orchestrate_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestMailboxSendDedupeHopScopeAndInbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	pub := &recordingEventPublisher{}
	sched := newStubScheduler()

	alice := seedBotAndSession(t, db, "alice", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob", "native", nil, nil)
	eve := seedBotAndSession(t, db, "eve", "native", nil, nil)

	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched), mailbox.WithMailboxEvents(pub), mailbox.WithMailboxTimeouts(30*time.Second, 32, 2))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	var committedMsgIDs []string
	db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev.Entity == "bot_message" {
			committedMsgIDs = append(committedMsgIDs, ev.EntityID)
		}
	})

	// 1. Silent status message never wakes recipient scheduler, emits exactly 1 Outbox event (zero manual double emit).
	stRes, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		Kind:          mailbox.BotMessageKindStatus,
		Body:          "progress 50%",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send status: %v", err)
	}
	if stRes.DeliveryDisposition == nil || *stRes.DeliveryDisposition != "silent_persisted" {
		t.Fatalf("expected silent_persisted, got %v", stRes.DeliveryDisposition)
	}
	if countOutboxEvents(t, db, "bot_message", stRes.Message.ID) != 1 || len(committedMsgIDs) != 1 {
		t.Fatalf("expected single SetOnCommittedChange outbox emit for %s, got committed=%d", stRes.Message.ID, len(committedMsgIDs))
	}
	if pub.hasEvent("bot.message_created", stRes.Message.ID) {
		t.Fatalf("expected zero manual PublishNamed double-emit for %s", stRes.Message.ID)
	}

	// 2. Same-turn SHA-256 deduplication returns existing message.
	runID := "run_same_turn_1"
	first, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &stRes.Message.SwarmID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "please review PR",
		CallerRunID:   &runID,
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send handoff 1: %v", err)
	}
	second, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &stRes.Message.SwarmID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "please review PR",
		CallerRunID:   &runID,
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send handoff 2: %v", err)
	}
	if second.Message.ID != first.Message.ID || second.DeliveryDisposition == nil || *second.DeliveryDisposition != "deduplicated" {
		t.Fatalf("expected deduplicated %s, got id=%s disp=%v", first.Message.ID, second.Message.ID, second.DeliveryDisposition)
	}

	// 3. Unauthorized bot cannot reply to Bob's message -> 403 SWARM_SCOPE_FORBIDDEN.
	if _, err := mailSvc.Reply(ctx, mailbox.MailReplyInput{
		ReplyToMsgID:    first.Message.ID,
		FromSessionID:   eve.SessionID,
		FromBotID:       eve.BotID,
		Body:            "forged reply",
		ExpectedSwarmID: &stRes.Message.SwarmID,
	}); !errors.Is(err, errno.SwarmScopeForbidden) {
		t.Fatalf("expected 403 SWARM_SCOPE_FORBIDDEN on forged reply, got %v", err)
	}

	// 4. Bob reads Inbox with mark_consumed=true -> commits Outbox update via SetOnCommittedChange without double publish.
	beforeConsumed := len(committedMsgIDs)
	msgs, err := mailSvc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    bob.SessionID,
		BotID:        bob.BotID,
		SwarmID:      &stRes.Message.SwarmID,
		MarkConsumed: true,
	})
	if err != nil || len(msgs) != 2 {
		t.Fatalf("expected 2 inbox messages, got len=%d err=%v", len(msgs), err)
	}
	if len(committedMsgIDs) != beforeConsumed+2 || pub.hasEvent("bot.message_consumed", first.Message.ID) {
		t.Fatalf("expected 2 Outbox consume events via SetOnCommittedChange and 0 manual double emits")
	}

	// 5. ListMessages paginates swarm history.
	page, err := mailSvc.ListMessages(ctx, mailbox.ListSwarmMessagesInput{
		SwarmID: stRes.Message.SwarmID,
		Limit:   1,
	})
	if err != nil || len(page.Items) != 1 || !page.HasMore || page.NextCursor == nil {
		t.Fatalf("expected paginated list with has_more=true, got %+v err=%v", page, err)
	}
}

func TestMailboxAskTimeoutSynctest(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	alice := seedBotAndSession(t, db, "alice-to", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob-to", "native", nil, nil)

	synctest.Test(t, func(t *testing.T) {
		mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxTimeouts(30*time.Second, 32, 6))
		if err != nil {
			t.Fatalf("NewMailboxService: %v", err)
		}
		defer mailSvc.Close()

		// Virtual 25-second timeout completes instantaneously inside synctest bubble.
		res, err := mailSvc.Ask(context.Background(), mailbox.MailAskInput{
			FromSessionID: alice.SessionID,
			FromBotID:     alice.BotID,
			To:            bob.SessionID,
			Question:      "What is the deploy status?",
			Wait:          true,
			Timeout:       25 * time.Second,
		})
		if err != nil {
			t.Fatalf("Ask timeout: %v", err)
		}
		if res.Status != mailbox.MailAskTimeout || res.WakeMode != mailbox.MailWakeColdFallback {
			t.Fatalf("expected timeout/cold_fallback, got status=%s wake=%s", res.Status, res.WakeMode)
		}
		if mailSvc.PendingWaiterCount() != 0 {
			t.Fatalf("expected 0 pending waiters after timeout, got %d", mailSvc.PendingWaiterCount())
		}
	})
}

func TestMailboxAskConcurrentReplySynctest(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	pub := &recordingEventPublisher{}
	alice := seedBotAndSession(t, db, "alice-hot", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob-hot", "native", nil, nil)

	synctest.Test(t, func(t *testing.T) {
		sched := newStubScheduler()
		mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched), mailbox.WithMailboxEvents(pub))
		if err != nil {
			t.Fatalf("NewMailboxService: %v", err)
		}
		defer mailSvc.Close()

		type askOut struct {
			res *mailbox.MailAskResult
			err error
		}
		doneCh := make(chan askOut, 1)
		go func() {
			r, aErr := mailSvc.Ask(context.Background(), mailbox.MailAskInput{
				FromSessionID: alice.SessionID,
				FromBotID:     alice.BotID,
				To:            bob.SessionID,
				Question:      "Ready to ship?",
				Wait:          true,
				Timeout:       60 * time.Second,
			})
			doneCh <- askOut{res: r, err: aErr}
		}()

		// Wait until the Ask goroutine is durably blocked on the waiter channel.
		synctest.Wait()
		if mailSvc.PendingWaiterCount() != 1 {
			t.Fatalf("expected 1 active waiter, got %d", mailSvc.PendingWaiterCount())
		}

		// Bob reads pending question from inbox and replies immediately.
		inbox, err := mailSvc.Inbox(context.Background(), mailbox.MailInboxInput{
			SessionID:    bob.SessionID,
			BotID:        bob.BotID,
			MarkConsumed: false,
		})
		if err != nil || len(inbox) != 1 {
			t.Fatalf("expected 1 question in Bob inbox, got len=%d err=%v", len(inbox), err)
		}

		replyRes, err := mailSvc.Reply(context.Background(), mailbox.MailReplyInput{
			ReplyToMsgID:  inbox[0].ID,
			FromSessionID: bob.SessionID,
			FromBotID:     bob.BotID,
			Body:          "All green, ready to ship.",
		})
		if err != nil {
			t.Fatalf("Reply: %v", err)
		}
		if replyRes.DeliveryDisposition == nil || *replyRes.DeliveryDisposition != "hot_woken" {
			t.Fatalf("expected hot_woken disposition, got %v", replyRes.DeliveryDisposition)
		}

		out := <-doneCh
		if out.err != nil {
			t.Fatalf("Ask returned error: %v", out.err)
		}
		if out.res.Status != mailbox.MailAskReplied || out.res.WakeMode != mailbox.MailWakeHot || out.res.Reply == nil {
			t.Fatalf("expected replied/hot with reply, got %+v", out.res)
		}
		if out.res.Reply.ID != replyRes.Message.ID {
			t.Fatalf("reply ID mismatch: got %s want %s", out.res.Reply.ID, replyRes.Message.ID)
		}
		if mailSvc.PendingWaiterCount() != 0 {
			t.Fatalf("expected 0 pending waiters after hot wake, got %d", mailSvc.PendingWaiterCount())
		}
	})
}

func TestMailboxAskCancelAndMutualDeadlockSynctest(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	alice := seedBotAndSession(t, db, "alice-cyc", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob-cyc", "native", nil, nil)

	synctest.Test(t, func(t *testing.T) {
		mailSvc, err := mailbox.NewMailboxService(db)
		if err != nil {
			t.Fatalf("NewMailboxService: %v", err)
		}
		defer mailSvc.Close()

		ctxA, cancelA := context.WithCancel(context.Background())
		resACh := make(chan *mailbox.MailAskResult, 1)
		go func() {
			r, _ := mailSvc.Ask(ctxA, mailbox.MailAskInput{
				FromSessionID: alice.SessionID,
				FromBotID:     alice.BotID,
				To:            bob.SessionID,
				Question:      "Alice asks Bob",
				Wait:          true,
				Timeout:       60 * time.Second,
			})
			resACh <- r
		}()
		synctest.Wait()

		// Mutual A->B->A wait breaks deadlock immediately via cold_fallback.
		resB, err := mailSvc.Ask(context.Background(), mailbox.MailAskInput{
			FromSessionID: bob.SessionID,
			FromBotID:     bob.BotID,
			To:            alice.SessionID,
			Question:      "Bob asks Alice back",
			Wait:          true,
			Timeout:       60 * time.Second,
		})
		if err != nil {
			t.Fatalf("mutual Ask B->A: %v", err)
		}
		if resB.Status != mailbox.MailAskPending || resB.WakeMode != mailbox.MailWakeColdFallback {
			t.Fatalf("expected deadlock broken via pending/cold_fallback, got %s/%s", resB.Status, resB.WakeMode)
		}

		// Cancelling ctxA unblocks Alice cleanly with zero goroutine leaks.
		cancelA()
		resA := <-resACh
		if resA == nil || resA.Status != mailbox.MailAskCancelled {
			t.Fatalf("expected cancelled for Alice, got %+v", resA)
		}
	})
}

func TestMailboxRoutingByBotNameAndIDCreatesDelegationAndWakes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	lead := seedBotAndSession(t, db, "lead-route", "native", nil, nil)
	helper := seedBotAndSession(t, db, "demo-helper", "native", nil, nil)

	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// Send by Bot name omitting swarm_id with wake_target=true -> creates swarm + delegation session + wakes target.
	res1, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: lead.SessionID,
		FromBotID:     lead.BotID,
		To:            "demo-helper",
		Kind:          mailbox.BotMessageKindTask,
		Body:          "Inspect build logs",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send by bot name: %v", err)
	}
	if res1.Message.SwarmID == "" || res1.Message.ToSessionID == nil || res1.WokeSessionID == nil {
		t.Fatalf("expected swarm, delegation session, and wake, got %+v", res1)
	}
	delegID := *res1.Message.ToSessionID
	if delegID == helper.SessionID {
		t.Fatalf("expected dedicated delegation session distinct from home session %s", helper.SessionID)
	}

	// Subsequent Ask by Bot ID reuses the same swarm and delegation session.
	askRes, err := mailSvc.Ask(ctx, mailbox.MailAskInput{
		FromSessionID: lead.SessionID,
		FromBotID:     lead.BotID,
		To:            helper.BotID,
		Question:      "Any errors found?",
		Wait:          false,
	})
	if err != nil {
		t.Fatalf("Ask by bot ID: %v", err)
	}
	if askRes.Message.SwarmID != res1.Message.SwarmID || askRes.Message.ToSessionID == nil || *askRes.Message.ToSessionID != delegID {
		t.Fatalf("expected Ask by bot ID to reuse swarm=%s sess=%s, got %+v", res1.Message.SwarmID, delegID, askRes.Message)
	}

	// Reply from the delegation session marks the question consumed and wakes caller.
	replyRes, err := mailSvc.Reply(ctx, mailbox.MailReplyInput{
		FromSessionID: delegID,
		FromBotID:     helper.BotID,
		ReplyToMsgID:  askRes.Message.ID,
		Body:          "Zero errors found",
	})
	if err != nil {
		t.Fatalf("Reply from delegation session: %v", err)
	}
	if replyRes.Message.ReplyToMsgID == nil || *replyRes.Message.ReplyToMsgID != askRes.Message.ID {
		t.Fatalf("unexpected reply message: %+v", replyRes.Message)
	}

	// Verify all three scheduled deliveries (Send, Ask, Reply) carry exact from_session_id headers.
	sched.mu.Lock()
	subs := append([]string(nil), make([]string, len(sched.submissions))...)
	for i, s := range sched.submissions {
		subs[i] = s.Text
	}
	sched.mu.Unlock()
	if len(subs) != 3 {
		t.Fatalf("expected 3 scheduled mail deliveries (send, ask, reply), got %d", len(subs))
	}
	wantHeaders := []struct {
		label         string
		kind          string
		fromBotID     string
		msgID         string
		swarmID       string
		fromSessionID string
	}{
		{"send", "task", lead.BotID, res1.Message.ID, res1.Message.SwarmID, lead.SessionID},
		{"ask", "question", lead.BotID, askRes.Message.ID, askRes.Message.SwarmID, lead.SessionID},
		{"reply", "reply", helper.BotID, replyRes.Message.ID, replyRes.Message.SwarmID, delegID},
	}
	for i, want := range wantHeaders {
		firstLine := strings.SplitN(subs[i], "\n", 2)[0]
		expected := "[mail:" + want.kind + "] from=" + want.fromBotID +
			" msg_id=" + want.msgID +
			" swarm_id=" + want.swarmID +
			" from_session_id=" + want.fromSessionID
		if firstLine != expected {
			t.Fatalf("%s delivery header = %q, want %q", want.label, firstLine, expected)
		}
	}
}
