package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

func TestRecordsPaginationBeforeSeqAndAroundSeq(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Records Pagination",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Append 12 active nodes (seq 1..12) and mark an off-branch node at seq 13 to verify active filtering.
	for i := 1; i <= 12; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		appendTurn(t, fx, sess.ID, role, "msg", false)
	}
	offBranch := appendTurn(t, fx, sess.ID, "user", "discarded", false)
	if _, err := fx.db.WriterQuery.SessionNode.WithContext(ctx).
		Where(fx.db.WriterQuery.SessionNode.NodeID.Eq(offBranch.NodeID)).
		Update(fx.db.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("mark off-branch node: %v", err)
	}

	seqsOf := func(items []session.RecordItemResponse) []int64 {
		out := make([]int64, len(items))
		for i, it := range items {
			out[i] = it.Seq
		}
		return out
	}

	// 1. before_seq-only pagination must select the N records immediately preceding before_seq
	//    via DESC+LIMIT then reverse back into ascending order, with accurate has_more / has_more_before.
	pageBefore, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{
		BeforeSeq: int64Ptr(10),
		Limit:     3,
		Branch:    session.RecordBranchActive,
	})
	if err != nil {
		t.Fatalf("ListRecords(before_seq=10, limit=3): %v", err)
	}
	wantBefore := []int64{7, 8, 9}
	gotBefore := seqsOf(pageBefore.Items)
	if !equalInt64Slice(gotBefore, wantBefore) {
		t.Fatalf("before_seq=10 limit=3 seqs = %v, want %v", gotBefore, wantBefore)
	}
	if !pageBefore.HasMore || !pageBefore.HasMoreBefore {
		t.Fatalf("expected HasMore=true & HasMoreBefore=true, got %+v", pageBefore)
	}

	pageBeforeEdge, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{
		BeforeSeq: int64Ptr(4),
		Limit:     5,
		Branch:    session.RecordBranchActive,
	})
	if err != nil {
		t.Fatalf("ListRecords(before_seq=4, limit=5): %v", err)
	}
	if !equalInt64Slice(seqsOf(pageBeforeEdge.Items), []int64{1, 2, 3}) || pageBeforeEdge.HasMore || pageBeforeEdge.HasMoreBefore {
		t.Fatalf("unexpected edge before_seq result: seqs=%v hasMore=%t hasMoreBefore=%t",
			seqsOf(pageBeforeEdge.Items), pageBeforeEdge.HasMore, pageBeforeEdge.HasMoreBefore)
	}

	// 2. around_seq table-driven boundary tests.
	cases := []struct {
		name           string
		around         int64
		beforeLim      *int
		afterLim       *int
		wantSeqs       []int64
		wantMoreBefore bool
		wantMoreAfter  bool
	}{
		{
			name:           "middle_window",
			around:         6,
			beforeLim:      intPtr(2),
			afterLim:       intPtr(2),
			wantSeqs:       []int64{4, 5, 6, 7, 8},
			wantMoreBefore: true,
			wantMoreAfter:  true,
		},
		{
			name:           "start_edge",
			around:         1,
			beforeLim:      intPtr(2),
			afterLim:       intPtr(2),
			wantSeqs:       []int64{1, 2, 3},
			wantMoreBefore: false,
			wantMoreAfter:  true,
		},
		{
			name:           "end_edge_skips_off_branch",
			around:         12,
			beforeLim:      intPtr(2),
			afterLim:       intPtr(2),
			wantSeqs:       []int64{10, 11, 12},
			wantMoreBefore: true,
			wantMoreAfter:  false,
		},
		{
			name:           "zero_before_and_after_limits",
			around:         6,
			beforeLim:      intPtr(0),
			afterLim:       intPtr(0),
			wantSeqs:       []int64{6},
			wantMoreBefore: true,
			wantMoreAfter:  true,
		},
		{
			name:           "default_limits_25_return_full_active_history",
			around:         6,
			wantSeqs:       []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
			wantMoreBefore: false,
			wantMoreAfter:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, rErr := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{
				AroundSeq:   int64Ptr(tc.around),
				BeforeLimit: tc.beforeLim,
				AfterLimit:  tc.afterLim,
				Branch:      session.RecordBranchActive,
			})
			if rErr != nil {
				t.Fatalf("ListRecords around_seq=%d: %v", tc.around, rErr)
			}
			if got := seqsOf(resp.Items); !equalInt64Slice(got, tc.wantSeqs) {
				t.Fatalf("seqs = %v, want %v", got, tc.wantSeqs)
			}
			if resp.HasMoreBefore != tc.wantMoreBefore || resp.HasMoreAfter != tc.wantMoreAfter {
				t.Fatalf("has_more_before=%t has_more_after=%t, want %t/%t",
					resp.HasMoreBefore, resp.HasMoreAfter, tc.wantMoreBefore, tc.wantMoreAfter)
			}
		})
	}

	// 3. Invalid around_seq combinations must be rejected with 422 VALIDATION_ERROR.
	for _, bad := range []session.RecordsRequest{
		{AroundSeq: int64Ptr(6), AfterSeq: int64Ptr(1)},
		{AroundSeq: int64Ptr(6), BeforeSeq: int64Ptr(10)},
		{AroundSeq: int64Ptr(6), Cursor: session.EncodeSeqCursor(2)},
		{AroundSeq: int64Ptr(6), BeforeLimit: intPtr(-1)},
		{AroundSeq: int64Ptr(6), AfterLimit: intPtr(201)},
	} {
		if _, err := fx.svc.ListRecords(ctx, sess.ID, bad); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("expected errno.ValidationError for %+v, got %v", bad, err)
		}
	}
}

func TestSchedulerSteerNodeIDAndQueuedWorkItemWakeCallback(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(true)
	fx := newTestFixture(t, runner, nil)

	type wakeNotice struct {
		commentID string
		sessionID string
		nodeID    string
		runID     string
	}
	var (
		mu      sync.Mutex
		notices []wakeNotice
		doneCh  = make(chan wakeNotice, 4)
	)
	fx.svc.Scheduler().SetOnWorkItemWakePersisted(func(_ context.Context, commentID, sessionID, nodeID string, runID *string) {
		rid := ""
		if runID != nil {
			rid = *runID
		}
		n := wakeNotice{commentID: commentID, sessionID: sessionID, nodeID: nodeID, runID: rid}
		mu.Lock()
		notices = append(notices, n)
		mu.Unlock()
		doneCh <- n
	})

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessClaude),
		Title:     "Steer and Queued Wake",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Start active run #1.
	first, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("initial run"),
	}, "run-1")
	if err != nil || first.NodeID == nil || *first.NodeID == "" {
		t.Fatalf("SendMessage #1: res=%+v err=%v", first, err)
	}
	h1 := <-runner.startedCh

	// 1. Live steer MUST populate RunSubmissionResult.NodeID immediately!
	steered, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments:     textSegments("live steer input"),
		DeliveryMode: scheduler.DeliverySteer,
	}, "steer-1")
	if err != nil {
		t.Fatalf("SendMessage steer: %v", err)
	}
	if steered.Disposition != scheduler.DispositionSteered || steered.NodeID == nil || *steered.NodeID == "" {
		t.Fatalf("expected live steer to return persisted NodeID, got %+v", steered)
	}
	<-h1.steerCh

	// 2. Queued work item wake turns (`wiask:` and `wicmt:` prefixes) must trigger
	//    OnWorkItemWakePersisted once run #1 ends and the queue drains into run #2.
	for _, cid := range []string{"wiask:wicmt_ask_99", "wicmt:wicmt_note_100"} {
		partsRaw, _ := json.Marshal([]map[string]string{{"type": "input_text", "text": "wake " + cid}})
		var parts []json.RawMessage
		_ = json.Unmarshal(partsRaw, &parts)
		qRes, qErr := fx.svc.Scheduler().SubmitMessage(ctx, sess.ID, scheduler.RunInputItem{
			InputID:    cid,
			Text:       "wake " + cid,
			Parts:      parts,
			SourceKind: "work_item_comment",
		}, scheduler.DeliveryQueue, "user", nil)
		if qErr != nil || qRes.Disposition != scheduler.DispositionQueued {
			t.Fatalf("enqueue %s: res=%+v err=%v", cid, qRes, qErr)
		}
	}

	// Complete run #1 so the scheduler drains queued items into run #2.
	h1.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done 1"}
	h2 := <-runner.startedCh

	gotByComment := make(map[string]wakeNotice, 2)
	for range 2 {
		select {
		case n := <-doneCh:
			gotByComment[n.commentID] = n
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for OnWorkItemWakePersisted callbacks; received %+v", gotByComment)
		}
	}
	for _, wantCmt := range []string{"wicmt_ask_99", "wicmt_note_100"} {
		n, ok := gotByComment[wantCmt]
		if !ok || n.sessionID != sess.ID || n.nodeID == "" || n.runID != h2.RunID() {
			t.Fatalf("unexpected async wake callback for %s: %+v (want runID=%s)", wantCmt, n, h2.RunID())
		}
	}
	h2.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done 2"}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun sess: %v", err)
	}
}

func equalInt64Slice(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
