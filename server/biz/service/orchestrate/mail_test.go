package orchestrate_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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

func TestMailboxAskTimeoutPopulatesTargetLiveDiagnostics(t *testing.T) {
	t.Parallel()
	if mailbox.DefaultHotWaitTimeout != 180*time.Second {
		t.Fatalf("DefaultHotWaitTimeout = %s, want 180s", mailbox.DefaultHotWaitTimeout)
	}
	db := openTestDB(t)
	alice := seedBotAndSession(t, db, "alice-diag", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob-diag", "native", nil, nil)

	// Seed an active running run and a pending cmd approval blocking Bob's session.
	now := db.NowISO()
	startedAt := now
	runID := "run_diag_bob_1"
	if err := db.WriterQuery.Run.WithContext(context.Background()).Create(&model.Run{
		ID:          runID,
		SessionID:   bob.SessionID,
		BotID:       bob.BotID,
		HarnessID:   "native",
		Status:      "running",
		TriggerKind: "user",
		Priority:    100,
		CreatedAt:   now,
		StartedAt:   &startedAt,
	}); err != nil {
		t.Fatalf("seed bob active run: %v", err)
	}
	if err := db.WriterQuery.InboxItem.WithContext(context.Background()).Create(&model.InboxItem{
		ID:          "inb_diag_cmd_1",
		Kind:        "cmd",
		State:       "pending",
		BotID:       bob.BotID,
		SessionID:   &bob.SessionID,
		RunID:       &runID,
		Title:       "Approve run_command: go test ./...",
		Summary:     "Waiting for user approval",
		PayloadJSON: `{"tool":"run_command","command_or_args":"go test ./..."}`,
		Revision:    1,
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed bob pending inbox approval: %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		mailSvc, err := mailbox.NewMailboxService(db)
		if err != nil {
			t.Fatalf("NewMailboxService: %v", err)
		}
		defer mailSvc.Close()

		res, err := mailSvc.Ask(context.Background(), mailbox.MailAskInput{
			FromSessionID: alice.SessionID,
			FromBotID:     alice.BotID,
			To:            bob.SessionID,
			Question:      "Did the tests finish?",
			Wait:          true,
			Timeout:       2 * time.Second,
		})
		if err != nil {
			t.Fatalf("Ask timeout with diagnostics: %v", err)
		}
		if res.Status != mailbox.MailAskTimeout || res.WakeMode != mailbox.MailWakeColdFallback {
			t.Fatalf("expected timeout/cold_fallback, got %s/%s", res.Status, res.WakeMode)
		}
		if res.TargetState == nil || *res.TargetState != "waiting_for_user" {
			t.Fatalf("expected target_state=waiting_for_user, got %v", res.TargetState)
		}
		if res.TargetActiveRunID == nil || *res.TargetActiveRunID != runID {
			t.Fatalf("expected target_active_run_id=%s, got %v", runID, res.TargetActiveRunID)
		}
		if res.TargetPendingApprovalCount != 1 || len(res.TargetPendingApprovals) != 1 {
			t.Fatalf("expected 1 pending approval, got count=%d items=%+v", res.TargetPendingApprovalCount, res.TargetPendingApprovals)
		}
		if res.TargetPendingApprovals[0].ID != "inb_diag_cmd_1" || res.TargetPendingApprovals[0].Kind != "cmd" {
			t.Fatalf("unexpected pending approval summary: %+v", res.TargetPendingApprovals[0])
		}
		if res.TargetLastActivityAt == nil || *res.TargetLastActivityAt == "" {
			t.Fatalf("expected non-empty target_last_activity_at")
		}
	})
}

func TestMailboxConcurrentRepliesCoalesceIntoSingleWake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	coord := seedBotAndSession(t, db, "coord-batch", "native", nil, nil)
	w1 := seedBotAndSession(t, db, "worker-batch-1", "native", nil, nil)
	w2 := seedBotAndSession(t, db, "worker-batch-2", "native", nil, nil)
	w3 := seedBotAndSession(t, db, "worker-batch-3", "native", nil, nil)

	// Use a 120ms coalescing window so all 3 concurrent Reply calls reliably
	// land inside the same window under -race without flaky timing.
	mailSvc, err := mailbox.NewMailboxService(
		db,
		mailbox.WithMailboxScheduler(sched),
		mailbox.WithMailboxCoalesceWindow(120*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// Coordinator sends 3 non-blocking questions to 3 workers in the same Swarm.
	swarmID := "swm_batch_coalesce_1"
	workers := []seededActor{w1, w2, w3}
	questionIDs := make([]string, len(workers))
	for i, w := range workers {
		sendRes, sErr := mailSvc.Send(ctx, mailbox.MailSendInput{
			FromSessionID: coord.SessionID,
			FromBotID:     coord.BotID,
			To:            w.SessionID,
			SwarmID:       &swarmID,
			Kind:          mailbox.BotMessageKindQuestion,
			Body:          fmt.Sprintf("Check shard %d", i+1),
			WakeTarget:    false,
		})
		if sErr != nil {
			t.Fatalf("Send question %d: %v", i+1, sErr)
		}
		questionIDs[i] = sendRes.Message.ID
	}

	// All 3 workers reply concurrently targeting coord.SessionID in the same window.
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	replyIDs := make([]string, len(workers))
	replyErrs := make([]error, len(workers))
	for i, w := range workers {
		wg.Add(1)
		go func(idx int, worker seededActor, qID string) {
			defer wg.Done()
			<-startGate
			res, rErr := mailSvc.Reply(ctx, mailbox.MailReplyInput{
				ReplyToMsgID:    qID,
				FromSessionID:   worker.SessionID,
				FromBotID:       worker.BotID,
				Body:            fmt.Sprintf("Shard %d passed", idx+1),
				ExpectedSwarmID: &swarmID,
			})
			replyErrs[idx] = rErr
			if res != nil {
				replyIDs[idx] = res.Message.ID
			}
		}(i, w, questionIDs[i])
	}
	close(startGate)
	wg.Wait()

	for i, rErr := range replyErrs {
		if rErr != nil {
			t.Fatalf("worker %d Reply failed: %v", i+1, rErr)
		}
	}

	// Verify SubmitMessage was triggered EXACTLY ONCE with a [mail:batch count=3] prompt.
	sched.mu.Lock()
	subs := append([]string(nil), make([]string, len(sched.submissions))...)
	for i, sub := range sched.submissions {
		subs[i] = sub.Text
	}
	sched.mu.Unlock()
	if len(subs) != 1 {
		t.Fatalf("expected exactly 1 coalesced scheduler wake for 3 concurrent replies, got %d: %v", len(subs), subs)
	}
	if !strings.HasPrefix(subs[0], "[mail:batch count=3]\n") {
		t.Fatalf("expected [mail:batch count=3] header, got:\n%s", subs[0])
	}
	for i, rID := range replyIDs {
		if !strings.Contains(subs[0], "msg_id="+rID) {
			t.Fatalf("coalesced batch prompt missing reply %d (%s):\n%s", i+1, rID, subs[0])
		}
		if !strings.Contains(subs[0], fmt.Sprintf("Shard %d passed", i+1)) {
			t.Fatalf("coalesced batch prompt missing reply %d body:\n%s", i+1, subs[0])
		}
	}

	// Verify all 3 replies are marked delivered in bot_messages AND recorded in mailbox_deliveries.
	var deliveredCnt int64
	if err := db.ReaderDB.WithContext(ctx).
		Model(&model.BotMessage{}).
		Where("id IN ? AND status = ?", replyIDs, string(mailbox.BotMessageStatusDelivered)).
		Count(&deliveredCnt).Error; err != nil {
		t.Fatalf("count delivered replies: %v", err)
	}
	if deliveredCnt != 3 {
		t.Fatalf("expected 3 delivered bot_messages rows, got %d", deliveredCnt)
	}
	var receiptCnt int64
	if err := db.ReaderDB.WithContext(ctx).
		Model(&model.MailboxDelivery{}).
		Where("session_id = ? AND message_id IN ?", coord.SessionID, replyIDs).
		Count(&receiptCnt).Error; err != nil {
		t.Fatalf("count mailbox_deliveries: %v", err)
	}
	if receiptCnt != 3 {
		t.Fatalf("expected 3 mailbox_deliveries receipts, got %d", receiptCnt)
	}
}

func TestMailboxSendSelfReportsSwarmCreatedAndRoutingNote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	self := seedBotAndSession(t, db, "self-sender", "native", nil, nil)

	mailSvc, err := mailbox.NewMailboxService(db)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// 1. First self-send without swarm_id creates a new swarm + isolated delegation session.
	res1, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            "self-sender",
		Kind:          mailbox.BotMessageKindStatus,
		Body:          "self checkpoint 1",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("self Send 1: %v", err)
	}
	if !res1.SwarmCreated {
		t.Fatalf("expected swarm_created=true on first self-send, got false")
	}
	if !res1.CreatedSession {
		t.Fatalf("expected created_session=true on first self-send, got false")
	}
	if res1.ResolvedToSessionID == nil || *res1.ResolvedToSessionID == "" || *res1.ResolvedToSessionID == self.SessionID {
		t.Fatalf("expected isolated delegation resolved_to_session_id distinct from %s, got %v", self.SessionID, res1.ResolvedToSessionID)
	}
	if res1.RoutingNote == nil || !strings.Contains(*res1.RoutingNote, res1.Message.SwarmID) || !strings.Contains(*res1.RoutingNote, *res1.ResolvedToSessionID) {
		t.Fatalf("expected informative routing_note referencing swarm and session, got %v", res1.RoutingNote)
	}

	// 2. Second self-send reuses the bound swarm and existing delegation session.
	res2, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            "self-sender",
		Kind:          mailbox.BotMessageKindStatus,
		Body:          "self checkpoint 2",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("self Send 2: %v", err)
	}
	if res2.SwarmCreated || res2.CreatedSession {
		t.Fatalf("expected swarm_created=false, created_session=false on second self-send, got swarm=%v sess=%v", res2.SwarmCreated, res2.CreatedSession)
	}
	if res2.ResolvedToSessionID == nil || *res2.ResolvedToSessionID != *res1.ResolvedToSessionID {
		t.Fatalf("expected second self-send to reuse %s, got %v", *res1.ResolvedToSessionID, res2.ResolvedToSessionID)
	}
	if res2.RoutingNote == nil || *res2.RoutingNote == "" {
		t.Fatalf("expected non-empty routing_note on second self-send")
	}
}
