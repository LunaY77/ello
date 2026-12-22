package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

func TestPromoteQueueItemInterruptAndHonestOutcomes(t *testing.T) {
	t.Run("interrupt_true_cancels_active_run_and_dispatches_promoted_item_first", func(t *testing.T) {
		ctx := context.Background()
		// Use a LiveSteer=false runner (matching AGY) to prove ?interrupt=true works across all harnesses.
		runner := newFakeRunnerPort(false)
		fx := newTestFixture(t, runner, nil)

		sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
			BotID:     fx.botA,
			HarnessID: harnessPtr(sse.HarnessAgy),
		}, "")
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}

		// Start active run #1.
		if _, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
			Segments: textSegments("slow-turn-1"),
		}, "msg-int-1"); err != nil {
			t.Fatalf("SendMessage #1: %v", err)
		}
		h1 := <-runner.startedCh

		// Queue Q1 and Q2 behind run #1.
		q1, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
			Segments:     textSegments("queued-first"),
			DeliveryMode: scheduler.DeliveryQueue,
		}, "msg-int-q1")
		if err != nil || q1.QueueItemID == nil {
			t.Fatalf("enqueue Q1: res=%+v err=%v", q1, err)
		}
		q2, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
			Segments:     textSegments("urgent-interrupt-second"),
			DeliveryMode: scheduler.DeliveryQueue,
		}, "msg-int-q2")
		if err != nil || q2.QueueItemID == nil {
			t.Fatalf("enqueue Q2: res=%+v err=%v", q2, err)
		}

		// Promote Q2 with Interrupt=true -> cancels run #1 and drains Q2 immediately ahead of Q1.
		res, err := fx.svc.PromoteQueueItemWithOptions(ctx, sess.ID, *q2.QueueItemID, scheduler.PromoteQueueOptions{
			Interrupt: true,
		})
		if err != nil {
			t.Fatalf("PromoteQueueItemWithOptions(Interrupt=true): %v", err)
		}
		if res.PromoteOutcome != scheduler.PromoteOutcomeInterruptedAndDispatched {
			t.Fatalf("PromoteOutcome = %q, want %q", res.PromoteOutcome, scheduler.PromoteOutcomeInterruptedAndDispatched)
		}
		if !res.ActiveRunInterrupted {
			t.Fatal("expected ActiveRunInterrupted=true")
		}
		if res.LiveSteerSupported == nil || *res.LiveSteerSupported {
			t.Fatalf("expected LiveSteerSupported=false for AGY runner, got %v", res.LiveSteerSupported)
		}

		// Confirm run #1 was cancelled and run #2 starts with Q2's text (NOT Q1!).
		select {
		case <-h1.cancelCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for active run #1 to be cancelled")
		}

		var h2 *fakeRunHandle
		select {
		case h2 = <-runner.startedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for promoted Q2 to dispatch as run #2")
		}
		req2 := runner.lastRequest()
		if len(req2.Inputs) != 1 || req2.Inputs[0].Text != "urgent-interrupt-second" {
			t.Fatalf("expected run #2 to execute promoted Q2, got %+v", req2.Inputs)
		}
		h2.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done-q2"}

		// Q1 should drain after Q2 finishes.
		select {
		case h3 := <-runner.startedCh:
			req3 := runner.lastRequest()
			if len(req3.Inputs) != 1 || req3.Inputs[0].Text != "queued-first" {
				t.Fatalf("expected run #3 to execute Q1, got %+v", req3.Inputs)
			}
			h3.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done-q1"}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Q1 to drain after Q2")
		}
	})

	t.Run("default_promote_distinguishes_live_steered_and_promoted_to_front", func(t *testing.T) {
		ctx := context.Background()

		// 1. LiveSteer=false harness (AGY): promote without interrupt keeps item queued at front honestly.
		noSteerRunner := newFakeRunnerPort(false)
		fxNoSteer := newTestFixture(t, noSteerRunner, nil)
		sessNoSteer, err := fxNoSteer.svc.CreateSession(ctx, session.CreateRequest{
			BotID:     fxNoSteer.botA,
			HarnessID: harnessPtr(sse.HarnessAgy),
		}, "")
		if err != nil {
			t.Fatalf("CreateSession no-steer: %v", err)
		}
		if _, err := fxNoSteer.svc.SendMessage(ctx, sessNoSteer.ID, session.MessageIngressRequest{
			Segments: textSegments("active-no-steer"),
		}, "ns-1"); err != nil {
			t.Fatalf("SendMessage active: %v", err)
		}
		hActive := <-noSteerRunner.startedCh
		q1, _ := fxNoSteer.svc.SendMessage(ctx, sessNoSteer.ID, session.MessageIngressRequest{
			Segments: textSegments("first-queued"), DeliveryMode: scheduler.DeliveryQueue,
		}, "ns-q1")
		q2, _ := fxNoSteer.svc.SendMessage(ctx, sessNoSteer.ID, session.MessageIngressRequest{
			Segments: textSegments("second-promoted"), DeliveryMode: scheduler.DeliveryQueue,
		}, "ns-q2")

		promNoSteer, err := fxNoSteer.svc.PromoteQueueItemWithOptions(ctx, sessNoSteer.ID, *q2.QueueItemID, scheduler.PromoteQueueOptions{
			Interrupt: false,
		})
		if err != nil {
			t.Fatalf("Promote no-steer: %v", err)
		}
		if promNoSteer.PromoteOutcome != scheduler.PromoteOutcomePromotedToFront ||
			promNoSteer.ActiveRunInterrupted ||
			promNoSteer.LiveSteerSupported == nil || *promNoSteer.LiveSteerSupported ||
			promNoSteer.Status != scheduler.QueueStatusQueued {
			t.Fatalf("unexpected no-steer promote result: %+v", promNoSteer)
		}
		// Active run must still be running (not cancelled).
		select {
		case <-hActive.cancelCh:
			t.Fatal("default promote without interrupt must NOT cancel active run")
		default:
		}
		// Q2 must now precede Q1 in queue order.
		list, err := fxNoSteer.svc.ListQueue(ctx, sessNoSteer.ID)
		if err != nil || len(list.Items) != 2 || list.Items[0].ID != *q2.QueueItemID || list.Items[1].ID != *q1.QueueItemID {
			t.Fatalf("expected Q2 ahead of Q1 after promote, got %+v err=%v", list, err)
		}
		hActive.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "ok"}
		// Drain remaining runs cleanly.
		for range 2 {
			select {
			case h := <-noSteerRunner.startedCh:
				h.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "ok"}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out draining remaining queued items")
			}
		}

		// 2. LiveSteer=true harness (Claude/Codex/Native): promote without interrupt injects live steer.
		steerRunner := newFakeRunnerPort(true)
		fxSteer := newTestFixture(t, steerRunner, nil)
		sessSteer, err := fxSteer.svc.CreateSession(ctx, session.CreateRequest{
			BotID:     fxSteer.botA,
			HarnessID: harnessPtr(sse.HarnessClaude),
		}, "")
		if err != nil {
			t.Fatalf("CreateSession steer: %v", err)
		}
		if _, err := fxSteer.svc.SendMessage(ctx, sessSteer.ID, session.MessageIngressRequest{
			Segments: textSegments("active-steer"),
		}, "st-1"); err != nil {
			t.Fatalf("SendMessage active steer: %v", err)
		}
		hSteer := <-steerRunner.startedCh
		qSteer, err := fxSteer.svc.SendMessage(ctx, sessSteer.ID, session.MessageIngressRequest{
			Segments: textSegments("steer-now"), DeliveryMode: scheduler.DeliveryQueue,
		}, "st-q1")
		if err != nil || qSteer.QueueItemID == nil {
			t.Fatalf("enqueue steer item: %+v %v", qSteer, err)
		}

		promSteer, err := fxSteer.svc.PromoteQueueItemWithOptions(ctx, sessSteer.ID, *qSteer.QueueItemID, scheduler.PromoteQueueOptions{
			Interrupt: false,
		})
		if err != nil {
			t.Fatalf("Promote live-steer: %v", err)
		}
		if promSteer.PromoteOutcome != scheduler.PromoteOutcomeLiveSteered ||
			promSteer.ActiveRunInterrupted ||
			promSteer.LiveSteerSupported == nil || !*promSteer.LiveSteerSupported ||
			promSteer.Status != scheduler.QueueStatusInjected {
			t.Fatalf("unexpected live-steer promote result: %+v", promSteer)
		}
		select {
		case steered := <-hSteer.steerCh:
			if steered.Text != "steer-now" {
				t.Fatalf("steered text = %q, want steer-now", steered.Text)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for live steer delivery")
		}
		hSteer.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "steered-done"}
	})
}
