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

func TestMailboxSendScopeAndInbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sched := newStubScheduler()

	alice := seedBotAndSession(t, db, "alice", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob", "native", nil, nil)
	eve := seedBotAndSession(t, db, "eve", "native", nil, nil)

	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched), mailbox.WithMailboxTimeouts(30*time.Second, 32, 2))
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

	// 1. Status mail never wakes recipient scheduler and never persists a peer mail row.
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
	if stRes.Delivered || stRes.DeliveryDisposition == nil || *stRes.DeliveryDisposition != "suppressed_no_wake" {
		t.Fatalf("expected suppressed_no_wake, got delivered=%v disp=%v", stRes.Delivered, stRes.DeliveryDisposition)
	}
	if len(sched.submissions) != 0 {
		t.Fatalf("expected 0 scheduler wakes on status send, got %d", len(sched.submissions))
	}

	// 2. Explicit swarm_id handoffs persist distinct messages (no silent SHA-256 deduplication).
	swarmID := "swm_p2p_scope_1"
	now := db.NowISO()
	if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   "stask_mail_scope_1",
		SwarmID:              swarmID,
		CoordinatorSessionID: alice.SessionID,
		Title:                "Scope binding for mailbox test",
		Status:               "running",
		AssignedBotID:        &bob.BotID,
		AssignedSessionID:    &bob.SessionID,
		OriginBotID:          &alice.BotID,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed delegation_task for swarm scope: %v", err)
	}
	runID := "run_same_turn_1"
	first, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &swarmID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "please review PR",
		CallerRunID:   &runID,
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send handoff 1: %v", err)
	}
	if countOutboxEvents(t, db, "bot_message", first.Message.ID) != 1 || len(committedMsgIDs) != 1 {
		t.Fatalf("expected single SetOnCommittedChange outbox emit for %s, got committed=%d", first.Message.ID, len(committedMsgIDs))
	}
	second, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: alice.SessionID,
		FromBotID:     alice.BotID,
		To:            bob.SessionID,
		SwarmID:       &swarmID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "please review PR",
		CallerRunID:   &runID,
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("Send handoff 2: %v", err)
	}
	if second.Message.ID == first.Message.ID {
		t.Fatalf("expected distinct message IDs without silent SHA-256 deduplication, got same %s", first.Message.ID)
	}

	// 3. Unauthorized bot cannot reply to Bob's message -> 403 SWARM_SCOPE_FORBIDDEN.
	if _, err := mailSvc.Reply(ctx, mailbox.MailReplyInput{
		ReplyToMsgID:    first.Message.ID,
		FromSessionID:   eve.SessionID,
		FromBotID:       eve.BotID,
		Body:            "forged reply",
		ExpectedSwarmID: &swarmID,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("expected 403 SWARM_SCOPE_FORBIDDEN on forged reply, got %v", err)
	}

	// 4. Default pull-only Inbox previews unread without consuming; MarkConsumed=true consumes.
	preview, err := mailSvc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    bob.SessionID,
		BotID:        bob.BotID,
		MarkConsumed: false,
	})
	if err != nil || len(preview) != 2 {
		t.Fatalf("expected 2 preview inbox messages, got len=%d err=%v", len(preview), err)
	}
	beforeConsumed := len(committedMsgIDs)
	msgs, err := mailSvc.Inbox(ctx, mailbox.MailInboxInput{
		SessionID:    bob.SessionID,
		BotID:        bob.BotID,
		SwarmID:      &swarmID,
		MarkConsumed: true,
	})
	if err != nil || len(msgs) != 2 {
		t.Fatalf("expected 2 inbox messages, got len=%d err=%v", len(msgs), err)
	}
	if len(committedMsgIDs) != beforeConsumed+2 {
		t.Fatalf("expected 2 Outbox consume events via SetOnCommittedChange, got %d", len(committedMsgIDs)-beforeConsumed)
	}

	// 5. ListMessages paginates swarm history.
	page, err := mailSvc.ListMessages(ctx, mailbox.ListSwarmMessagesInput{
		SwarmID: swarmID,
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
	alice := seedBotAndSession(t, db, "alice-hot", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob-hot", "native", nil, nil)

	synctest.Test(t, func(t *testing.T) {
		sched := newStubScheduler()
		mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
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

		// Bob receives the question immediately via scheduler submission (0ms idle
		// delivery) and replies with the delivered message ID.
		sched.mu.Lock()
		subCnt := len(sched.submissions)
		var subText string
		if subCnt > 0 {
			subText = sched.submissions[0].Text
		}
		sched.mu.Unlock()
		if subCnt != 1 {
			t.Fatalf("expected 1 immediate scheduler delivery for Bob, got %d", subCnt)
		}
		idx := strings.Index(subText, "msg_id=")
		if idx < 0 {
			t.Fatalf("scheduler delivery missing msg_id=: %q", subText)
		}
		questionMsgID := strings.Fields(subText[idx+len("msg_id="):])[0]

		replyRes, err := mailSvc.Reply(context.Background(), mailbox.MailReplyInput{
			ReplyToMsgID:  questionMsgID,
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

func TestMailboxRoutingByBotNameRoutesToHomeWithoutSwarmID(t *testing.T) {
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

	// Send by Bot name omitting swarm_id -> delivers to target Bot's home session with nil swarm_id.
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
	if res1.Message.SwarmID != nil || res1.Message.ToSessionID == nil || *res1.Message.ToSessionID != helper.SessionID || res1.WokeSessionID == nil {
		t.Fatalf("expected nil swarm_id and home session %s, got %+v", helper.SessionID, res1)
	}

	// Subsequent Ask by Bot ID also routes to home session with nil swarm_id.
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
	if askRes.Message.SwarmID != nil || askRes.Message.ToSessionID == nil || *askRes.Message.ToSessionID != helper.SessionID {
		t.Fatalf("expected Ask by bot ID to target home sess=%s with nil swarm_id, got %+v", helper.SessionID, askRes.Message)
	}

	// Reply marks the question consumed and wakes caller.
	replyRes, err := mailSvc.Reply(ctx, mailbox.MailReplyInput{
		FromSessionID: helper.SessionID,
		FromBotID:     helper.BotID,
		ReplyToMsgID:  askRes.Message.ID,
		Body:          "Zero errors found",
	})
	if err != nil {
		t.Fatalf("Reply from home session: %v", err)
	}
	if replyRes.Message.ReplyToMsgID == nil || *replyRes.Message.ReplyToMsgID != askRes.Message.ID {
		t.Fatalf("unexpected reply message: %+v", replyRes.Message)
	}

	// Verify scheduled deliveries carry exact from_session_id headers without fabricated swarm_id.
	sched.mu.Lock()
	subs := make([]string, len(sched.submissions))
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
		fromSessionID string
	}{
		{"send", "task", lead.BotID, res1.Message.ID, lead.SessionID},
		{"ask", "question", lead.BotID, askRes.Message.ID, lead.SessionID},
		{"reply", "reply", helper.BotID, replyRes.Message.ID, helper.SessionID},
	}
	for i, want := range wantHeaders {
		firstLine := strings.SplitN(subs[i], "\n", 2)[0]
		expected := "[mail:" + want.kind + "] from=" + want.fromBotID +
			" msg_id=" + want.msgID +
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

	coord := seedBotAndSession(t, db, "coord-batch", "native", nil, nil)
	w0 := seedBotAndSession(t, db, "worker-batch-0", "native", nil, nil)
	w1 := seedBotAndSession(t, db, "worker-batch-1", "native", nil, nil)
	w2 := seedBotAndSession(t, db, "worker-batch-2", "native", nil, nil)
	w3 := seedBotAndSession(t, db, "worker-batch-3", "native", nil, nil)

	// Seed questions outside synctest so SQLite WriterDB is warm.
	seedMailSvc, err := mailbox.NewMailboxService(db)
	if err != nil {
		t.Fatalf("seed NewMailboxService: %v", err)
	}
	swarmID := "swm_batch_coalesce_1"
	allWorkers := []seededActor{w0, w1, w2, w3}
	questionIDs := make([]string, len(allWorkers))
	for i, w := range allWorkers {
		sendRes, sErr := seedMailSvc.Send(ctx, mailbox.MailSendInput{
			FromSessionID: coord.SessionID,
			FromBotID:     coord.BotID,
			To:            w.SessionID,
			SwarmID:       &swarmID,
			Kind:          mailbox.BotMessageKindQuestion,
			Body:          fmt.Sprintf("Check shard %d", i),
			WakeTarget:    false,
		})
		if sErr != nil {
			seedMailSvc.Close()
			t.Fatalf("Send question %d: %v", i, sErr)
		}
		questionIDs[i] = sendRes.Message.ID
	}
	seedMailSvc.Close()

	synctest.Test(t, func(t *testing.T) {
		// Channels must be created inside the synctest bubble so receives are
		// durably blocked for synctest.Wait.
		firstInFlight := make(chan struct{})
		releaseFirst := make(chan struct{})
		var (
			subMu sync.Mutex
			subs  []ports.RunSubmissionRequest
		)
		sched := &funcScheduler{
			stubScheduler: newStubScheduler(),
			onSubmit: func(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
				subMu.Lock()
				callNum := len(subs) + 1
				subs = append(subs, req)
				subMu.Unlock()
				if callNum == 1 {
					close(firstInFlight)
					<-releaseFirst
				}
				runID := fmt.Sprintf("run_coalesce_%d", callNum)
				return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
			},
		}

		mailSvc, mErr := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
		if mErr != nil {
			t.Fatalf("NewMailboxService: %v", mErr)
		}
		defer mailSvc.Close()

		// 1. Idle leader w0 delivers immediately (0ms delay) and blocks inside SubmitMessage.
		var w0Res *mailbox.MailSendResult
		var w0Err error
		w0Done := make(chan struct{})
		go func() {
			defer close(w0Done)
			w0Res, w0Err = mailSvc.Reply(ctx, mailbox.MailReplyInput{
				ReplyToMsgID:    questionIDs[0],
				FromSessionID:   w0.SessionID,
				FromBotID:       w0.BotID,
				Body:            "Shard 0 immediate",
				ExpectedSwarmID: &swarmID,
			})
		}()
		<-firstInFlight

		// 2. While w0's delivery is in flight, w1/w2/w3 reply concurrently (with one
		//    carrying a DispatchID to verify batch DispatchID preservation).
		workers := []seededActor{w1, w2, w3}
		replyIDs := make([]string, len(workers))
		replyErrs := make([]error, len(workers))
		var wg sync.WaitGroup
		for i, w := range workers {
			wg.Add(1)
			go func(idx int, worker seededActor, qID string) {
				defer wg.Done()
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
			}(i, w, questionIDs[i+1])
		}

		// Wait until all 3 followers have persisted their rows and are durably
		// waiting on w0's in-flight delivery cycle, then release w0.
		synctest.Wait()
		close(releaseFirst)
		<-w0Done
		wg.Wait()

		if w0Err != nil || w0Res == nil {
			t.Fatalf("w0 Reply failed: %v", w0Err)
		}
		for i, rErr := range replyErrs {
			if rErr != nil {
				t.Fatalf("worker %d Reply failed: %v", i+1, rErr)
			}
		}

		// Verify 2 total wakes: immediate idle delivery for w0 + single coalesced batch for w1/w2/w3.
		subMu.Lock()
		gotSubs := append([]ports.RunSubmissionRequest(nil), subs...)
		subMu.Unlock()
		if len(gotSubs) != 2 {
			t.Fatalf("expected 2 wakes (1 immediate + 1 coalesced batch of 3), got %d", len(gotSubs))
		}
		if !strings.Contains(gotSubs[0].Text, "Shard 0 immediate") {
			t.Fatalf("expected first wake to deliver Shard 0 immediately, got:\n%s", gotSubs[0].Text)
		}
		if !strings.HasPrefix(gotSubs[1].Text, "[mail:batch count=3]\n") {
			t.Fatalf("expected [mail:batch count=3] header on second wake, got:\n%s", gotSubs[1].Text)
		}
		for i, rID := range replyIDs {
			if !strings.Contains(gotSubs[1].Text, "msg_id="+rID) || !strings.Contains(gotSubs[1].Text, fmt.Sprintf("Shard %d passed", i+1)) {
				t.Fatalf("coalesced batch prompt missing reply %d (%s):\n%s", i+1, rID, gotSubs[1].Text)
			}
		}

		allReplyIDs := append([]string{w0Res.Message.ID}, replyIDs...)
		var consumedCnt, receiptCnt int64
		if err := db.ReaderDB.WithContext(ctx).
			Model(&model.BotMessage{}).
			Where("id IN ? AND status = ? AND delivered_at IS NOT NULL AND consumed_at IS NOT NULL", allReplyIDs, string(mailbox.BotMessageStatusConsumed)).
			Count(&consumedCnt).Error; err != nil {
			t.Fatalf("count consumed replies: %v", err)
		}
		if consumedCnt != 4 {
			t.Fatalf("expected 4 consumed bot_messages rows, got %d", consumedCnt)
		}
		if err := db.ReaderDB.WithContext(ctx).
			Model(&model.MailboxDelivery{}).
			Where("session_id = ? AND message_id IN ?", coord.SessionID, allReplyIDs).
			Count(&receiptCnt).Error; err != nil {
			t.Fatalf("count mailbox_deliveries: %v", err)
		}
		if receiptCnt != 4 {
			t.Fatalf("expected 4 mailbox_deliveries receipts, got %d", receiptCnt)
		}
	})
}

func TestMailboxSendNewSessionAndExplicitSessionWithoutSwarmID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	self := seedBotAndSession(t, db, "self-sender", "native", nil, nil)

	mailSvc, err := mailbox.NewMailboxService(db)
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// 1. Explicit --new-session creates an isolated session with zero swarm_id minting.
	res1, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            "self-sender",
		NewSession:    true,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "self checkpoint 1",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("self Send --new-session 1: %v", err)
	}
	if res1.SwarmCreated || res1.Message.SwarmID != nil || !res1.CreatedSession {
		t.Fatalf("expected swarm_created=false, nil swarm_id, created_session=true, got %+v", res1)
	}
	if res1.ResolvedToSessionID == nil || *res1.ResolvedToSessionID == "" || *res1.ResolvedToSessionID == self.SessionID {
		t.Fatalf("expected isolated session distinct from %s, got %v", self.SessionID, res1.ResolvedToSessionID)
	}

	// 2. Explicit target session ID reuses that exact session without creating a new one.
	res2, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: self.SessionID,
		FromBotID:     self.BotID,
		To:            *res1.ResolvedToSessionID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "self checkpoint 2 pinned session",
		WakeTarget:    false,
	})
	if err != nil {
		t.Fatalf("self Send explicit session: %v", err)
	}
	if res2.CreatedSession || res2.ResolvedToSessionID == nil || *res2.ResolvedToSessionID != *res1.ResolvedToSessionID {
		t.Fatalf("expected explicit session reuse of %s, got %+v", *res1.ResolvedToSessionID, res2)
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

	var submitMu sync.Mutex
	submitCalls := 0
	cancelledIdx := -1
	var successSubText string

	seedMailSvc, err := mailbox.NewMailboxService(db)
	if err != nil {
		t.Fatalf("seed NewMailboxService: %v", err)
	}
	swarmID := "swm_cancel_takeover"
	q1, err := seedMailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: coord.SessionID, FromBotID: coord.BotID, To: w1.SessionID,
		SwarmID: &swarmID, Kind: mailbox.BotMessageKindQuestion, Body: "q1", WakeTarget: false,
	})
	if err != nil {
		seedMailSvc.Close()
		t.Fatalf("send q1: %v", err)
	}
	q2, err := seedMailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: coord.SessionID, FromBotID: coord.BotID, To: w2.SessionID,
		SwarmID: &swarmID, Kind: mailbox.BotMessageKindQuestion, Body: "q2", WakeTarget: false,
	})
	if err != nil {
		seedMailSvc.Close()
		t.Fatalf("send q2: %v", err)
	}
	seedMailSvc.Close()

	var (
		results [2]*mailbox.MailSendResult
		errs    [2]error
	)
	synctest.Test(t, func(t *testing.T) {
		ctx1, cancel1 := context.WithCancel(context.WithValue(ctx, callerKey{}, 0))
		defer cancel1()
		ctx2, cancel2 := context.WithCancel(context.WithValue(ctx, callerKey{}, 1))
		defer cancel2()
		cancels := [2]context.CancelFunc{cancel1, cancel2}

		leaderInSubmit := make(chan struct{})
		releaseCancel := make(chan struct{})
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
					close(leaderInSubmit)
					<-releaseCancel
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

		mailSvc, mErr := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
		if mErr != nil {
			t.Fatalf("NewMailboxService: %v", mErr)
		}
		defer mailSvc.Close()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			results[0], errs[0] = mailSvc.Reply(ctx1, mailbox.MailReplyInput{
				ReplyToMsgID: q1.Message.ID, FromSessionID: w1.SessionID, FromBotID: w1.BotID,
				Body: "reply-worker-1", ExpectedSwarmID: &swarmID,
			})
		}()
		<-leaderInSubmit
		go func() {
			defer wg.Done()
			results[1], errs[1] = mailSvc.Reply(ctx2, mailbox.MailReplyInput{
				ReplyToMsgID: q2.Message.ID, FromSessionID: w2.SessionID, FromBotID: w2.BotID,
				Body: "reply-worker-2", ExpectedSwarmID: &swarmID,
			})
		}()
		// Wait until the follower has persisted its reply and is waiting on the
		// leader's delivery cycle, then cancel the leader inside SubmitMessage #1.
		synctest.Wait()
		close(releaseCancel)
		wg.Wait()
	})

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
			return ports.RunSubmissionResult{}, errno.ServiceUnavailable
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
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 40; i++ {
		msgID := fmt.Sprintf("bmsg_stale_%03d", i)
		ts := baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		if err := db.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
			ID:            msgID,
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

type slotTrackingScheduler struct {
	*stubScheduler
	activeRunID string
	onRelease   func(ctx context.Context, runID string)
	onReacquire func(ctx context.Context, runID string)
}

func (s *slotTrackingScheduler) IsRunActive(runID string) bool {
	return s.activeRunID != "" && runID == s.activeRunID
}

func (s *slotTrackingScheduler) ReleaseLLMSlot(ctx context.Context, runID, _, _, _ string) error {
	if s.onRelease != nil {
		s.onRelease(ctx, runID)
	}
	return nil
}

func (s *slotTrackingScheduler) ReacquireLLMSlot(ctx context.Context, runID, _ string, _ int) error {
	if s.onReacquire != nil {
		s.onReacquire(ctx, runID)
	}
	return nil
}

func TestMailboxAskCancelReacquiresSlotWithDetachedContextAndDrainsReply(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	alice := seedBotAndSession(t, db, "alice-slot", "native", nil, nil)
	bob := seedBotAndSession(t, db, "bob-slot", "native", nil, nil)

	var (
		reacquireMu     sync.Mutex
		reacquireCalled bool
		reacquireCtxErr error
	)
	slotReleasedCh := make(chan struct{}, 1)
	callerRunID := "run_slot_cancel_1"
	sched := &slotTrackingScheduler{
		stubScheduler: newStubScheduler(),
		activeRunID:   callerRunID,
		onRelease: func(_ context.Context, _ string) {
			select {
			case slotReleasedCh <- struct{}{}:
			default:
			}
		},
		onReacquire: func(rCtx context.Context, _ string) {
			reacquireMu.Lock()
			reacquireCalled = true
			reacquireCtxErr = rCtx.Err()
			reacquireMu.Unlock()
		},
	}
	sched.activeRuns[alice.SessionID] = callerRunID

	// 1. Client HTTP context cancellation must STILL invoke ReacquireLLMSlot
	//    with a non-cancelled detached context so the LLM slot never leaks.
	mailSvc1, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	askCtx, cancelAsk := context.WithCancel(context.Background())
	doneCh := make(chan *mailbox.MailAskResult, 1)
	errCh := make(chan error, 1)
	go func() {
		res, aErr := mailSvc1.Ask(askCtx, mailbox.MailAskInput{
			FromSessionID: alice.SessionID,
			FromBotID:     alice.BotID,
			To:            bob.SessionID,
			Question:      "Will slot survive cancel?",
			CallerRunID:   &callerRunID,
			Wait:          true,
			Timeout:       30 * time.Second,
		})
		doneCh <- res
		errCh <- aErr
	}()

	select {
	case <-slotReleasedCh:
	case <-time.After(5 * time.Second):
		cancelAsk()
		t.Fatal("timed out waiting for ReleaseLLMSlot")
	}
	cancelAsk()
	res := <-doneCh
	if err := <-errCh; err != nil {
		mailSvc1.Close()
		t.Fatalf("Ask returned error: %v", err)
	}
	if res == nil || res.Status != mailbox.MailAskCancelled {
		mailSvc1.Close()
		t.Fatalf("expected MailAskCancelled, got %+v", res)
	}
	reacquireMu.Lock()
	called := reacquireCalled
	ctxErr := reacquireCtxErr
	reacquireMu.Unlock()
	if !called {
		mailSvc1.Close()
		t.Fatal("expected ReacquireLLMSlot to be called on cancelled Ask")
	}
	if ctxErr != nil {
		mailSvc1.Close()
		t.Fatalf("ReacquireLLMSlot received cancelled context (%v); slot would leak", ctxErr)
	}
	if mailSvc1.PendingWaiterCount() != 0 {
		mailSvc1.Close()
		t.Fatalf("expected 0 pending waiters, got %d", mailSvc1.PendingWaiterCount())
	}
	mailSvc1.Close()

	// 2. Concurrent Reply racing with cancelAsk() across real OS threads under
	//    -race must either wake Ask with the reply OR deliver cold fallback —
	//    never drop the reply silently.
	for iter := 0; iter < 15; iter++ {
		deliveredCh := make(chan string, 1)
		raceSched := &funcScheduler{
			stubScheduler: newStubScheduler(),
			onSubmit: func(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
				if idx := strings.Index(req.Text, "msg_id="); idx >= 0 {
					qID := strings.Fields(req.Text[idx+len("msg_id="):])[0]
					select {
					case deliveredCh <- qID:
					default:
					}
				}
				runID := fmt.Sprintf("run_race_%d", iter)
				return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
			},
		}
		mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(raceSched))
		if err != nil {
			t.Fatalf("NewMailboxService: %v", err)
		}

		askCtx, cancelAsk := context.WithCancel(context.Background())
		var askRes *mailbox.MailAskResult
		var askErr error
		askDone := make(chan struct{})
		go func() {
			defer close(askDone)
			askRes, askErr = mailSvc.Ask(askCtx, mailbox.MailAskInput{
				FromSessionID: alice.SessionID,
				FromBotID:     alice.BotID,
				To:            bob.SessionID,
				Question:      fmt.Sprintf("Race check %d", iter),
				Wait:          true,
				Timeout:       5 * time.Second,
			})
		}()

		var qID string
		select {
		case qID = <-deliveredCh:
		case <-time.After(5 * time.Second):
			cancelAsk()
			<-askDone
			mailSvc.Close()
			t.Fatalf("iter %d timed out waiting for question delivery", iter)
		}

		var replyRes *mailbox.MailSendResult
		var replyErr error
		replyDone := make(chan struct{})
		go func() {
			defer close(replyDone)
			replyRes, replyErr = mailSvc.Reply(context.Background(), mailbox.MailReplyInput{
				ReplyToMsgID:  qID,
				FromSessionID: bob.SessionID,
				FromBotID:     bob.BotID,
				Body:          fmt.Sprintf("late-reply-%d", iter),
			})
		}()
		cancelAsk()
		<-askDone
		<-replyDone
		mailSvc.Close()

		if askErr != nil || replyErr != nil {
			t.Fatalf("iter %d askErr=%v replyErr=%v", iter, askErr, replyErr)
		}
		gotHot := askRes != nil && askRes.Status == mailbox.MailAskReplied && askRes.Reply != nil && askRes.Reply.ID == replyRes.Message.ID
		gotCold := replyRes != nil && replyRes.DeliveryDisposition != nil && *replyRes.DeliveryDisposition != "hot_woken"
		if !gotHot && !gotCold {
			t.Fatalf("iter %d LOST WAKEUP: ask=%+v replyDisp=%v", iter, askRes, replyRes.DeliveryDisposition)
		}
	}
}

func TestMailboxCoalescedBatchPreservesNonEmptyDispatchID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	sender := seedBotAndSession(t, db, "disp-sender", "native", nil, nil)
	receiver := seedBotAndSession(t, db, "disp-receiver", "native", nil, nil)

	var (
		mu   sync.Mutex
		subs []ports.RunSubmissionRequest
	)
	sched := &funcScheduler{
		stubScheduler: newStubScheduler(),
		onSubmit: func(_ context.Context, req ports.RunSubmissionRequest) (ports.RunSubmissionResult, error) {
			mu.Lock()
			subs = append(subs, req)
			mu.Unlock()
			runID := "run_disp_batch_1"
			return ports.RunSubmissionResult{RunID: &runID, Disposition: "started"}, nil
		},
	}

	mailSvc, err := mailbox.NewMailboxService(db, mailbox.WithMailboxScheduler(sched))
	if err != nil {
		t.Fatalf("NewMailboxService: %v", err)
	}
	defer mailSvc.Close()

	// Seed a delegation task + dispatch row to satisfy bot_messages.dispatch_id FK.
	now := db.NowISO()
	taskID := "stask_disp_batch_1"
	dispID := "sdisp_keep_123"
	if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   taskID,
		SwarmID:              "swm_disp_batch_1",
		CoordinatorSessionID: sender.SessionID,
		Title:                "Dispatch attribution batch check",
		Status:               "running",
		AssignedBotID:        &receiver.BotID,
		AssignedSessionID:    &receiver.SessionID,
		OriginBotID:          &sender.BotID,
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed delegation_task: %v", err)
	}
	if err := db.WriterQuery.DelegationDispatch.WithContext(ctx).Create(&model.DelegationDispatch{
		ID:        dispID,
		TaskID:    taskID,
		SessionID: receiver.SessionID,
		BotID:     receiver.BotID,
		Attempt:   1,
		Status:    "running",
		StartedAt: now,
	}); err != nil {
		t.Fatalf("seed delegation_dispatch: %v", err)
	}

	// Seed a pending message without DispatchID first, then wake with a task
	// message carrying DispatchID so both are claimed together.
	if _, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: sender.SessionID,
		FromBotID:     sender.BotID,
		To:            receiver.SessionID,
		Kind:          mailbox.BotMessageKindHandoff,
		Body:          "earlier handoff without dispatch",
		WakeTarget:    false,
	}); err != nil {
		t.Fatalf("Send handoff: %v", err)
	}
	if _, err := mailSvc.Send(ctx, mailbox.MailSendInput{
		FromSessionID: sender.SessionID,
		FromBotID:     sender.BotID,
		To:            receiver.SessionID,
		Kind:          mailbox.BotMessageKindTask,
		Body:          "task carrying dispatch id",
		DispatchID:    &dispID,
		WakeTarget:    true,
	}); err != nil {
		t.Fatalf("Send task: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(subs) != 1 {
		t.Fatalf("expected 1 coalesced submission, got %d", len(subs))
	}
	if subs[0].DispatchID == nil || *subs[0].DispatchID != dispID {
		t.Fatalf("coalesced batch dropped DispatchID: got %v want %q", subs[0].DispatchID, dispID)
	}
}
