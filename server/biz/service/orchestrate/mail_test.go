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
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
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
		if res.Status != mailbox.MailAskTimeout || res.WakeMode != mailbox.MailWakeHot {
			t.Fatalf("expected timeout/hot, got status=%s wake=%s", res.Status, res.WakeMode)
		}
		if res.UsageHint == nil || !strings.Contains(*res.UsageHint, "ello mail reply --to-msg "+res.Message.ID) {
			t.Fatalf("expected idle timeout usage_hint pointing to ello mail reply, got %v", res.UsageHint)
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
	longSecretSummary := "Execute: git push --token sk-proj-supersecretvalue9876543210abcdef\n" +
		strings.Repeat("arg-chunk-", 30)
	if err := db.WriterQuery.InboxItem.WithContext(context.Background()).Create(&model.InboxItem{
		ID:          "inb_diag_cmd_1",
		Kind:        "cmd",
		State:       "pending",
		BotID:       bob.BotID,
		SessionID:   &bob.SessionID,
		RunID:       &runID,
		Title:       "Approve run_command: go test ./...",
		Summary:     longSecretSummary,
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
		if res.Status != mailbox.MailAskTimeout || res.WakeMode != mailbox.MailWakeHot {
			t.Fatalf("expected timeout/hot, got %s/%s", res.Status, res.WakeMode)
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
		gotSummary := res.TargetPendingApprovals[0].Summary
		if gotSummary == "" || !strings.Contains(gotSummary, "Execute: git push") || !strings.HasSuffix(gotSummary, "...") {
			t.Fatalf("expected bounded command summary with ellipsis, got %q", gotSummary)
		}
		if strings.Contains(gotSummary, "sk-proj-supersecretvalue9876543210abcdef") {
			t.Fatalf("secret leaked into mail ask pending approval summary: %q", gotSummary)
		}
		if len([]rune(gotSummary)) > ports.MaxPendingApprovalSummaryRunes {
			t.Fatalf("summary exceeded max rune cap (%d): len=%d summary=%q", ports.MaxPendingApprovalSummaryRunes, len([]rune(gotSummary)), gotSummary)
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

	// Use a 300ms coalescing window so all 3 concurrent Reply calls reliably
	// land inside the same window even under heavy Windows CI -race load.
	mailSvc, err := mailbox.NewMailboxService(
		db,
		mailbox.WithMailboxScheduler(sched),
		mailbox.WithMailboxCoalesceWindow(300*time.Millisecond),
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

	// Verify all 3 replies are marked consumed (with delivered_at and consumed_at)
	// in bot_messages AND recorded in mailbox_deliveries after scheduler injection.
	var consumedCnt int64
	if err := db.ReaderDB.WithContext(ctx).
		Model(&model.BotMessage{}).
		Where("id IN ? AND status = ? AND delivered_at IS NOT NULL AND consumed_at IS NOT NULL", replyIDs, string(mailbox.BotMessageStatusConsumed)).
		Count(&consumedCnt).Error; err != nil {
		t.Fatalf("count consumed replies: %v", err)
	}
	if consumedCnt != 3 {
		t.Fatalf("expected 3 consumed bot_messages rows, got %d", consumedCnt)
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

	// 1. First self-send handoff without swarm_id creates a new swarm + isolated delegation session.
	res1, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            "self-sender",
		Kind:          mailbox.BotMessageKindHandoff,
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

	// 2. Second self-send handoff allocates a fresh dedicated delegation session
	//    inside the bound swarm so concurrent handoffs never stall behind busy turns.
	res2, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            "self-sender",
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "self checkpoint 2",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("self Send 2: %v", err)
	}
	if res2.SwarmCreated || !res2.CreatedSession {
		t.Fatalf("expected swarm_created=false, created_session=true on second self-send handoff, got swarm=%v sess=%v", res2.SwarmCreated, res2.CreatedSession)
	}
	if res2.ResolvedToSessionID == nil || *res2.ResolvedToSessionID == "" || *res2.ResolvedToSessionID == *res1.ResolvedToSessionID || *res2.ResolvedToSessionID == self.SessionID {
		t.Fatalf("expected second self-send handoff to use fresh delegation session distinct from %s and %s, got %v", self.SessionID, *res1.ResolvedToSessionID, res2.ResolvedToSessionID)
	}
	if res2.RoutingNote == nil || *res2.RoutingNote == "" {
		t.Fatalf("expected non-empty routing_note on second self-send")
	}

	// 3. Explicit target session ID reuses that exact session without creating a new one.
	res3, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            *res1.ResolvedToSessionID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "self checkpoint 3 pinned session",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("self Send 3 explicit session: %v", err)
	}
	if res3.SwarmCreated || res3.CreatedSession {
		t.Fatalf("expected explicit session handoff to reuse without creation, got swarm=%v sess=%v", res3.SwarmCreated, res3.CreatedSession)
	}
	if res3.ResolvedToSessionID == nil || *res3.ResolvedToSessionID != *res1.ResolvedToSessionID {
		t.Fatalf("expected explicit session handoff to target %s, got %v", *res1.ResolvedToSessionID, res3.ResolvedToSessionID)
	}
}

type funcScheduler struct {
	*stubScheduler
	onSubmit func(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error)
}

func (f *funcScheduler) SubmitMessage(ctx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
	if f.onSubmit != nil {
		return f.onSubmit(ctx, req)
	}
	return f.stubScheduler.SubmitMessage(ctx, req)
}

func TestMailboxDeliveryDrainsOverflowBeyondBatchCap20(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	sender := seedBotAndSession(t, db, "overflow-sender", "native", nil, nil)
	receiver := seedBotAndSession(t, db, "overflow-receiver", "native", nil, nil)

	mailSvc, err := mailbox.NewMailboxService(
		db,
		mailbox.WithMailboxScheduler(sched),
		mailbox.WithMailboxCoalesceWindow(0),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	swarmID := "swm_overflow_21"
	allIDs := make([]string, 0, 21)
	for i := 1; i <= 20; i++ {
		res, sErr := mailSvc.Send(ctx, mailbox.MailSendInput{
			FromSessionID: sender.SessionID,
			FromBotID:     sender.BotID,
			To:            receiver.SessionID,
			SwarmID:       &swarmID,
			Kind:          mailbox.BotMessageKindQuestion,
			Body:          fmt.Sprintf("backlog-msg-%02d", i),
			WakeTarget:    false,
		})
		if sErr != nil {
			t.Fatalf("Send backlog %d: %v", i, sErr)
		}
		allIDs = append(allIDs, res.Message.ID)
	}

	// Send the 21st wakeable message; leader must drain batch 1 (20 msgs) AND
	// continue to batch 2 for its own trigger message instead of returning batch 1's run_id.
	res21, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: sender.SessionID,
		FromBotID:     sender.BotID,
		To:            receiver.SessionID,
		SwarmID:       &swarmID,
		Kind:          mailbox.BotMessageKindQuestion,
		Body:          "trigger-msg-21",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send 21st message: %v", err)
	}
	allIDs = append(allIDs, res21.Message.ID)

	if res21.DeliveryDisposition == nil || *res21.DeliveryDisposition != "started" {
		t.Fatalf("expected 21st message disposition=started, got %v", res21.DeliveryDisposition)
	}
	if res21.WokeRunID == nil || *res21.WokeRunID != "run_stub_2" {
		t.Fatalf("expected 21st message woke_run_id=run_stub_2 (batch 2), got %v", res21.WokeRunID)
	}
	if res21.Message.Status != mailbox.BotMessageStatusConsumed {
		t.Fatalf("expected 21st message status=consumed after scheduler injection, got %s", res21.Message.Status)
	}
	if res21.Message.DeliveredAt == nil || res21.Message.ConsumedAt == nil {
		t.Fatalf("expected delivered_at and consumed_at timestamps on injected 21st message, got %+v", res21.Message)
	}

	sched.mu.Lock()
	subCount := len(sched.submissions)
	var batch1Text, batch2Text string
	if subCount >= 1 {
		batch1Text = sched.submissions[0].Text
	}
	if subCount >= 2 {
		batch2Text = sched.submissions[1].Text
	}
	sched.mu.Unlock()
	if subCount != 2 {
		t.Fatalf("expected 2 scheduler submissions (20 + 1), got %d", subCount)
	}
	if !strings.HasPrefix(batch1Text, "[mail:batch count=20]\n") {
		t.Fatalf("expected batch 1 header [mail:batch count=20], got:\n%s", batch1Text)
	}
	if !strings.Contains(batch2Text, "msg_id="+res21.Message.ID) || !strings.Contains(batch2Text, "trigger-msg-21") {
		t.Fatalf("expected batch 2 to contain 21st message %s, got:\n%s", res21.Message.ID, batch2Text)
	}

	var consumedCnt, receiptCnt int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("id IN ? AND status = ? AND delivered_at IS NOT NULL AND consumed_at IS NOT NULL", allIDs, string(mailbox.BotMessageStatusConsumed)).
		Count(&consumedCnt).Error; err != nil {
		t.Fatalf("count consumed: %v", err)
	}
	if err := db.ReaderDB.WithContext(ctx).Model(&model.MailboxDelivery{}).
		Where("session_id = ? AND message_id IN ?", receiver.SessionID, allIDs).
		Count(&receiptCnt).Error; err != nil {
		t.Fatalf("count receipts: %v", err)
	}
	if consumedCnt != 21 || receiptCnt != 21 {
		t.Fatalf("expected all 21 messages consumed & receipted, got consumed=%d receipts=%d", consumedCnt, receiptCnt)
	}
}

func TestMailboxDeliveryLeaderCancelReleasesClaimsAndFollowerTakesOver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	coord := seedBotAndSession(t, db, "cancel-coord", "native", nil, nil)
	w1 := seedBotAndSession(t, db, "cancel-w1", "native", nil, nil)
	w2 := seedBotAndSession(t, db, "cancel-w2", "native", nil, nil)

	type callerKey struct{}
	ctx1, cancel1 := context.WithCancel(context.WithValue(ctx, callerKey{}, 0))
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.WithValue(ctx, callerKey{}, 1))
	defer cancel2()
	cancels := [2]context.CancelFunc{cancel1, cancel2}

	var submitMu sync.Mutex
	submitCalls := 0
	cancelledIdx := -1
	var successSubText string

	sched := &funcScheduler{
		stubScheduler: newStubScheduler(),
		onSubmit: func(callCtx context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
			submitMu.Lock()
			submitCalls++
			callNum := submitCalls
			submitMu.Unlock()

			if callNum == 1 {
				leaderIdx, _ := callCtx.Value(callerKey{}).(int)
				submitMu.Lock()
				cancelledIdx = leaderIdx
				submitMu.Unlock()
				cancels[leaderIdx]()
				<-callCtx.Done()
				return ports.RunSubmissionResult{}, callCtx.Err()
			}
			submitMu.Lock()
			successSubText = req.Text
			submitMu.Unlock()
			runID := fmt.Sprintf("run_recovered_%d", callNum)
			return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
		},
	}

	// Use a 500ms coalescing window with an explicit goroutine readiness barrier
	// so all 4 concurrent Reply SQLite writes reliably land inside one batch even
	// under slow shared CI VMs with -race enabled.
	mailSvc, err := mailbox.NewMailboxService(
		db,
		mailbox.WithMailboxScheduler(sched),
		mailbox.WithMailboxCoalesceWindow(500*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	swarmID := "swm_cancel_takeover"
	q1, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: coord.SessionID, FromBotID: coord.BotID, To: w1.SessionID,
		SwarmID: &swarmID, Kind: mailbox.BotMessageKindQuestion, Body: "q1", WakeTarget: false,
	})
	if err != nil {
		t.Fatalf("send q1: %v", err)
	}
	q2, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: coord.SessionID, FromBotID: coord.BotID, To: w2.SessionID,
		SwarmID: &swarmID, Kind: mailbox.BotMessageKindQuestion, Body: "q2", WakeTarget: false,
	})
	if err != nil {
		t.Fatalf("send q2: %v", err)
	}

	// Launch both workers simultaneously; whichever becomes leader is cancelled
	// inside SubmitMessage #1 while the healthy follower takes over and delivers both.
	startGate := make(chan struct{})
	var (
		wg      sync.WaitGroup
		results [2]*mailbox.MailSendResult
		errs    [2]error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-startGate
		results[0], errs[0] = mailSvc.Reply(ctx1, mailbox.MailReplyInput{
			ReplyToMsgID: q1.Message.ID, FromSessionID: w1.SessionID, FromBotID: w1.BotID,
			Body: "reply-worker-1", ExpectedSwarmID: &swarmID,
		})
	}()
	go func() {
		defer wg.Done()
		<-startGate
		results[1], errs[1] = mailSvc.Reply(ctx2, mailbox.MailReplyInput{
			ReplyToMsgID: q2.Message.ID, FromSessionID: w2.SessionID, FromBotID: w2.BotID,
			Body: "reply-worker-2", ExpectedSwarmID: &swarmID,
		})
	}()
	close(startGate)
	wg.Wait()

	for i, rErr := range errs {
		if rErr != nil {
			t.Fatalf("worker %d Reply returned unexpected error: %v", i+1, rErr)
		}
		if results[i] == nil {
			t.Fatalf("worker %d Reply returned nil result", i+1)
		}
	}

	submitMu.Lock()
	gotCalls := submitCalls
	gotCancelled := cancelledIdx
	gotText := successSubText
	submitMu.Unlock()

	if gotCalls != 2 || (gotCancelled != 0 && gotCancelled != 1) {
		t.Fatalf("expected 2 SubmitMessage calls (1 cancelled leader + 1 healthy takeover), got calls=%d cancelledIdx=%d", gotCalls, gotCancelled)
	}
	healthyIdx := 1 - gotCancelled
	if results[healthyIdx].WokeRunID == nil || *results[healthyIdx].WokeRunID != "run_recovered_2" {
		t.Fatalf("expected healthy follower [%d] to succeed with run_recovered_2, got %+v", healthyIdx, results[healthyIdx])
	}
	if !strings.Contains(gotText, results[0].Message.ID) || !strings.Contains(gotText, results[1].Message.ID) {
		t.Fatalf("expected recovered batch to deliver both replies (%s, %s), got:\n%s",
			results[0].Message.ID, results[1].Message.ID, gotText)
	}

	// Verify zero leaked claiming:* rows remain in mailbox_deliveries and both messages are consumed.
	var leakedClaims, consumedCnt int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.MailboxDelivery{}).
		Where("session_id = ? AND operation_id LIKE ?", coord.SessionID, "claiming:%").
		Count(&leakedClaims).Error; err != nil {
		t.Fatalf("count leaked claims: %v", err)
	}
	if leakedClaims != 0 {
		t.Fatalf("expected 0 leaked claiming:* rows, got %d", leakedClaims)
	}
	if err := db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("id IN ? AND status = ? AND delivered_at IS NOT NULL AND consumed_at IS NOT NULL", []string{results[0].Message.ID, results[1].Message.ID}, string(mailbox.BotMessageStatusConsumed)).
		Count(&consumedCnt).Error; err != nil {
		t.Fatalf("count consumed replies: %v", err)
	}
	if consumedCnt != 2 {
		t.Fatalf("expected both replies marked consumed after takeover, got %d", consumedCnt)
	}
}

func TestMailboxDeliveryServerDrainingNoRetryStorm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)

	coord := seedBotAndSession(t, db, "drain-coord", "native", nil, nil)
	workers := []seededActor{
		seedBotAndSession(t, db, "drain-w1", "native", nil, nil),
		seedBotAndSession(t, db, "drain-w2", "native", nil, nil),
		seedBotAndSession(t, db, "drain-w3", "native", nil, nil),
		seedBotAndSession(t, db, "drain-w4", "native", nil, nil),
	}

	var submitMu sync.Mutex
	submitCalls := 0
	sched := &funcScheduler{
		stubScheduler: newStubScheduler(),
		onSubmit: func(_ context.Context, _ ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
			submitMu.Lock()
			submitCalls++
			submitMu.Unlock()
			return ports.RunSubmissionResult{}, errno.ServerDraining
		},
	}

	// Seed initial questions before entering synctest so SQLite's WriterDB
	// single connection is already warm outside the bubble.
	seedMailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxCoalesceWindow(0))
	if err != nil {
		t.Fatalf("seed NewMailboxService: %v", err)
	}
	swarmID := "swm_drain_storm_4"
	qIDs := make([]string, len(workers))
	for i, w := range workers {
		q, sErr := seedMailSvc.Send(ctx, mailbox.MailSendInput{
			FromSessionID: coord.SessionID, FromBotID: coord.BotID, To: w.SessionID,
			SwarmID: &swarmID, Kind: mailbox.BotMessageKindQuestion,
			Body: fmt.Sprintf("drain-q-%d", i+1), WakeTarget: false,
		})
		if sErr != nil {
			seedMailSvc.Close()
			t.Fatalf("send q%d: %v", i+1, sErr)
		}
		qIDs[i] = q.Message.ID
	}
	seedMailSvc.Close()

	// Run concurrent draining replies inside a Go 1.25 synctest bubble so the
	// virtual coalesce clock only advances once all 4 goroutines finish their
	// serialized SQLite WriteTx commits and are durably blocked on the shared
	// leader cycle — eliminating slow-transaction timer splits on Windows -race
	// without real wall-clock sleeps.
	synctest.Test(t, func(t *testing.T) {
		mailSvc, mErr := mailbox.NewMailboxService(
			db,
			mailbox.WithMailboxScheduler(sched),
			mailbox.WithMailboxCoalesceWindow(500*time.Millisecond),
		)
		if mErr != nil {
			t.Fatalf("NewMailboxService: %v", mErr)
		}
		defer mailSvc.Close()

		startGate := make(chan struct{})
		var readyWG sync.WaitGroup
		var wg sync.WaitGroup
		results := make([]*mailbox.MailSendResult, len(workers))
		errs := make([]error, len(workers))
		for i, w := range workers {
			readyWG.Add(1)
			wg.Add(1)
			go func(idx int, worker seededActor, qID string) {
				defer wg.Done()
				readyWG.Done()
				<-startGate
				results[idx], errs[idx] = mailSvc.Reply(ctx, mailbox.MailReplyInput{
					ReplyToMsgID: qID, FromSessionID: worker.SessionID, FromBotID: worker.BotID,
					Body: fmt.Sprintf("drain-reply-%d", idx+1), ExpectedSwarmID: &swarmID,
				})
			}(i, w, qIDs[i])
		}
		readyWG.Wait()
		close(startGate)
		wg.Wait()

		for i, rErr := range errs {
			if rErr != nil {
				t.Fatalf("worker %d Reply error: %v", i+1, rErr)
			}
			if results[i] == nil || results[i].DeliveryDisposition == nil || *results[i].DeliveryDisposition != "cold_deferred_draining" {
				t.Fatalf("worker %d expected cold_deferred_draining, got %+v", i+1, results[i])
			}
		}
	})

	submitMu.Lock()
	gotCalls := submitCalls
	submitMu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("expected exactly 1 SubmitMessage call during draining batch of 4 replies (no retry storm), got %d", gotCalls)
	}

	// All provisional claims must have been released.
	var claimCount int64
	if err := db.ReaderDB.WithContext(ctx).Model(&model.MailboxDelivery{}).
		Where("session_id = ?", coord.SessionID).
		Count(&claimCount).Error; err != nil {
		t.Fatalf("count claims: %v", err)
	}
	if claimCount != 0 {
		t.Fatalf("expected 0 leaked mailbox_deliveries rows after ServerDraining, got %d", claimCount)
	}
}

func TestMailboxDeliveryFortyStaleClaimedRowsDoNotStarveFreshMessage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	sender := seedBotAndSession(t, db, "stale-sender", "native", nil, nil)
	receiver := seedBotAndSession(t, db, "stale-receiver", "native", nil, nil)

	// Seed 40 historical pending+claimed rows (matching the old Limit(maxBatch*2)=40 boundary).
	swarmID := "swm_stale_40"
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 40; i++ {
		msgID := fmt.Sprintf("bmsg_stale_%03d", i)
		ts := baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
			ID:            msgID,
			SwarmID:       swarmID,
			FromSessionID: &sender.SessionID,
			FromBotID:     sender.BotID,
			ToSessionID:   &receiver.SessionID,
			ToBotID:       receiver.BotID,
			Kind:          string(mailbox.BotMessageKindQuestion),
			PayloadJSON:   fmt.Sprintf(`{"body":"stale-%03d"}`, i),
			Status:        string(mailbox.BotMessageStatusPending),
			CreatedAt:     ts,
		}); err != nil {
			t.Fatalf("seed stale bot_message %d: %v", i, err)
		}
		if err := db.WriterQuery.MailboxDelivery.WithContext(ctx).Create(&model.MailboxDelivery{
			SessionID:   receiver.SessionID,
			MessageID:   msgID,
			OperationID: "op_stale_" + msgID,
			DeliveredAt: ts,
		}); err != nil {
			t.Fatalf("seed stale mailbox_delivery %d: %v", i, err)
		}
	}

	mailSvc, err := mailbox.NewMailboxService(
		db,
		mailbox.WithMailboxScheduler(sched),
		mailbox.WithMailboxCoalesceWindow(0),
	)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// Send fresh 41st message; SQL NOT EXISTS must skip all 40 stale claimed rows and deliver M41 cleanly.
	res41, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: sender.SessionID,
		FromBotID:     sender.BotID,
		To:            receiver.SessionID,
		SwarmID:       &swarmID,
		Kind:          mailbox.BotMessageKindQuestion,
		Body:          "fresh-msg-41",
		WakeTarget:    true,
	})
	if err != nil {
		t.Fatalf("Send fresh M41: %v", err)
	}
	if res41.DeliveryDisposition == nil || *res41.DeliveryDisposition != "started" {
		t.Fatalf("expected M41 disposition=started (not starved), got %v", res41.DeliveryDisposition)
	}
	if res41.Message.Status != mailbox.BotMessageStatusConsumed {
		t.Fatalf("expected M41 status=consumed after scheduler injection, got %s", res41.Message.Status)
	}

	sched.mu.Lock()
	subCount := len(sched.submissions)
	var gotText string
	if subCount > 0 {
		gotText = sched.submissions[0].Text
	}
	sched.mu.Unlock()
	if subCount != 1 || !strings.Contains(gotText, "msg_id="+res41.Message.ID) || !strings.Contains(gotText, "fresh-msg-41") {
		t.Fatalf("expected 1 submission delivering M41, got count=%d text=%q", subCount, gotText)
	}
}
