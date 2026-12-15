package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestSSEBusAll19EventTypesAndBrowserTabIDContract(t *testing.T) {
	bus := session.NewEventBus(session.BusOptions{})
	defer bus.Close()

	runID := "run_sse_all"
	allEvents := []struct {
		evType  session.SSEEventType
		payload map[string]any
	}{
		{session.EventRunState, map[string]any{"status": "running"}},
		{session.EventTextDelta, map[string]any{"delta": "hello & <world>"}},
		{session.EventThinkingDelta, map[string]any{"delta": "step 1"}},
		{session.EventToolStarted, map[string]any{"call_id": "c1", "name": "bash"}},
		{session.EventToolDelta, map[string]any{"call_id": "c1", "delta": "out"}},
		{session.EventToolFinished, map[string]any{"call_id": "c1", "outcome": "ok"}},
		{session.EventApprovalRequested, map[string]any{"request_id": "r1", "tool_name": "bash"}},
		{session.EventApprovalResolved, map[string]any{"request_id": "r1", "approved": true}},
		{session.EventContextUpdated, map[string]any{"tokens": 1200, "window": 1000000}},
		{session.EventSubagentStarted, map[string]any{"subagent_id": "sa1"}},
		{session.EventSubagentProgress, map[string]any{"subagent_id": "sa1", "pct": 50}},
		{session.EventSubagentCompleted, map[string]any{"subagent_id": "sa1", "status": "ok"}},
		{session.EventQueueUpdated, map[string]any{"count": 1}},
		{session.EventBrowserAgentCursor, map[string]any{"browser_tab_id": "tab_1", "x": 10, "y": 20}},
		{session.EventBrowserHandoffRequired, map[string]any{"browser_tab_id": "tab_1", "reason": "captcha"}},
		{session.EventWorkbenchCommand, map[string]any{"command": "open_file", "path": "main.go"}},
		{session.EventSuggestionGenerated, map[string]any{"suggestion": "Run tests"}},
		{session.EventSystemNotice, map[string]any{"code": "info", "message": "API key sk-proj-1234567890abcdefghijklmnop"}},
		{session.EventError, map[string]any{"code": "HARNESS_PROCESS_ERROR", "message": "boom"}},
	}

	for _, tc := range allEvents {
		ev, err := bus.Publish("sess_1", tc.evType, session.HarnessClaude, &runID, tc.payload)
		if err != nil {
			t.Fatalf("Publish(%s): %v", tc.evType, err)
		}
		wire, err := (session.StreamItem{Event: &ev}).FormatSSE(nil)
		if err != nil {
			t.Fatalf("FormatSSE(%s): %v", tc.evType, err)
		}
		if !strings.Contains(wire, fmt.Sprintf("event: %s\n", tc.evType)) {
			t.Fatalf("missing event header for %s: %s", tc.evType, wire)
		}
		if tc.evType == session.EventTextDelta && !strings.Contains(wire, "hello & <world>") {
			t.Fatalf("expected SetEscapeHTML(false) literal characters, got %s", wire)
		}
	}

	// Browser contract: reject forbidden browser_page_id and invalid handoff reason.
	if _, err := bus.Publish("sess_1", session.EventBrowserAgentCursor, session.HarnessClaude, &runID, map[string]any{
		"browser_page_id": "legacy_page",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for browser_page_id, got %v", err)
	}
	if _, err := bus.Publish("sess_1", session.EventBrowserHandoffRequired, session.HarnessClaude, &runID, map[string]any{
		"browser_tab_id": "tab_1",
		"reason":         "invalid_reason",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for invalid handoff reason, got %v", err)
	}
}

func TestSSEBusRingReplayAndOverflowResync(t *testing.T) {
	ctx := context.Background()
	bus := session.NewEventBus(session.BusOptions{
		MaxReplay: 512,
	})
	defer bus.Close()

	// Publish 520 events into a 512-frame bounded ring -> seqs 1..8 evicted, 9..520 retained.
	for i := 1; i <= 520; i++ {
		if _, err := bus.Publish("sess_ring", session.EventTextDelta, session.HarnessClaude, nil, map[string]any{"i": i}); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}

	// Inside replay window (Last-Event-ID = 515) -> exact replay of 516..520.
	sub, err := bus.Subscribe("sess_ring", "515")
	if err != nil {
		t.Fatalf("Subscribe(515): %v", err)
	}
	for expectedSeq := int64(516); expectedSeq <= 520; expectedSeq++ {
		item, ok := sub.Next(ctx)
		if !ok || item.Event == nil || item.Event.Seq != expectedSeq {
			t.Fatalf("expected replayed seq %d, got ok=%v item=%+v", expectedSeq, ok, item)
		}
	}
	sub.Close()

	// Evicted cursor (Last-Event-ID = 3) -> resync_required (cursor_evicted).
	subEvicted, err := bus.Subscribe("sess_ring", "3")
	if err != nil {
		t.Fatalf("Subscribe(3): %v", err)
	}
	evictedItem, ok := subEvicted.Next(ctx)
	subEvicted.Close()
	if !ok || evictedItem.Resync == nil || evictedItem.Resync.Reason != session.ResyncCursorEvicted {
		t.Fatalf("expected cursor_evicted resync, got %+v", evictedItem)
	}

	// Cursor ahead (Last-Event-ID = 999) -> resync_required (cursor_ahead).
	subAhead, err := bus.Subscribe("sess_ring", "999")
	if err != nil {
		t.Fatalf("Subscribe(999): %v", err)
	}
	aheadItem, ok := subAhead.Next(ctx)
	subAhead.Close()
	if !ok || aheadItem.Resync == nil || aheadItem.Resync.Reason != session.ResyncCursorAhead {
		t.Fatalf("expected cursor_ahead resync, got %+v", aheadItem)
	}

	// Invalid cursor -> resync_required (invalid_cursor).
	subBad, err := bus.Subscribe("sess_ring", "not-a-number")
	if err != nil {
		t.Fatalf("Subscribe(bad): %v", err)
	}
	badItem, ok := subBad.Next(ctx)
	subBad.Close()
	if !ok || badItem.Resync == nil || badItem.Resync.Reason != session.ResyncInvalidCursor {
		t.Fatalf("expected invalid_cursor resync, got %+v", badItem)
	}
	wire, err := badItem.FormatSSE(nil)
	if err != nil || !strings.Contains(wire, "event: resync_required\n") {
		t.Fatalf("unexpected resync SSE wire: %q err=%v", wire, err)
	}
	for _, line := range strings.Split(wire, "\n") {
		if strings.HasPrefix(line, "data: ") {
			var decoded map[string]any
			if jErr := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &decoded); jErr != nil {
				t.Fatalf("invalid resync JSON: %v", jErr)
			}
		}
	}
}

func TestSSEBusHeartbeat15sSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bus := session.NewEventBus(session.BusOptions{
			HeartbeatInterval: 15 * time.Second,
			Clock:             time.Now,
		})
		defer bus.Close()

		ctx, cancel := context.WithCancel(context.Background())
		var mu sync.Mutex
		var frames []string
		doneCh := make(chan error, 1)

		go func() {
			doneCh <- bus.StreamSSE(ctx, "sess_hb", "", func(frame string) error {
				mu.Lock()
				frames = append(frames, frame)
				count := len(frames)
				mu.Unlock()
				if count >= 2 {
					cancel()
				}
				return nil
			})
		}()

		synctest.Wait()
		time.Sleep(15 * time.Second)
		synctest.Wait()
		time.Sleep(15 * time.Second)
		synctest.Wait()

		err := <-doneCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after 2 heartbeats, got %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(frames) < 2 || frames[0] != session.SSEHeartbeatFrame || frames[1] != session.SSEHeartbeatFrame {
			t.Fatalf("expected 2 ': ping\\n\\n' heartbeats, got %q", frames)
		}
	})
}

func TestSSEBusSlowConsumerEvictionNoDeadlock(t *testing.T) {
	ctx := context.Background()
	bus := session.NewEventBus(session.BusOptions{
		MaxReplay:         64,
		SubscriberBufSize: 4,
	})
	defer bus.Close()

	slowSub, err := bus.Subscribe("sess_slow", "")
	if err != nil {
		t.Fatalf("Subscribe slow: %v", err)
	}
	fastSub, err := bus.Subscribe("sess_slow", "")
	if err != nil {
		t.Fatalf("Subscribe fast: %v", err)
	}
	defer fastSub.Close()

	// Drain fastSub in lockstep for each frame so fastSub never overflows its
	// 4-slot queue while slowSub ignores all frames and gets evicted without deadlock.
	ackCh := make(chan struct{}, 1)
	fastDone := make(chan int, 1)
	go func() {
		received := 0
		for range 20 {
			if _, ok := fastSub.Next(ctx); !ok {
				break
			}
			received++
			ackCh <- struct{}{}
		}
		fastDone <- received
	}()

	for i := 1; i <= 20; i++ {
		if _, err := bus.Publish("sess_slow", session.EventTextDelta, session.HarnessClaude, nil, map[string]any{"i": i}); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
		<-ackCh
	}

	select {
	case <-slowSub.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("expected slow consumer to be evicted cleanly")
	}
	if !slowSub.Evicted() {
		t.Fatalf("expected slowSub.Evicted() == true")
	}
	slowSub.Close()

	if got := <-fastDone; got != 20 {
		t.Fatalf("expected fast subscriber to receive all 20 frames, got %d", got)
	}
}
