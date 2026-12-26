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

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestSSEBusAll19EventTypesAndBrowserTabIDContract(t *testing.T) {
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()

	runID := "run_sse_all"
	allEvents := []struct {
		evType  sse.EventType
		payload map[string]any
	}{
		{sse.EventRunState, map[string]any{"status": "running"}},
		{sse.EventTextDelta, map[string]any{"delta": "hello & <world>"}},
		{sse.EventThinkingDelta, map[string]any{"delta": "step 1"}},
		{sse.EventToolStarted, map[string]any{"call_id": "c1", "name": "bash"}},
		{sse.EventToolDelta, map[string]any{"call_id": "c1", "delta": "out"}},
		{sse.EventToolFinished, map[string]any{"call_id": "c1", "outcome": "ok"}},
		{sse.EventApprovalRequested, map[string]any{"request_id": "r1", "tool_name": "bash"}},
		{sse.EventApprovalResolved, map[string]any{"request_id": "r1", "approved": true}},
		{sse.EventContextUpdated, map[string]any{"tokens": 1200, "window": 1000000}},
		{sse.EventSubagentStarted, map[string]any{"subagent_id": "sa1"}},
		{sse.EventSubagentProgress, map[string]any{"subagent_id": "sa1", "pct": 50}},
		{sse.EventSubagentCompleted, map[string]any{"subagent_id": "sa1", "status": "ok"}},
		{sse.EventQueueUpdated, map[string]any{"count": 1}},
		{sse.EventBrowserAgentCursor, map[string]any{"browser_tab_id": "tab_1", "x": 10, "y": 20}},
		{sse.EventBrowserHandoffRequired, map[string]any{"browser_tab_id": "tab_1", "reason": "captcha"}},
		{sse.EventWorkbenchCommand, map[string]any{"command": "open_file", "path": "main.go"}},
		{sse.EventSuggestionGenerated, map[string]any{"suggestion": "Run tests"}},
		{sse.EventSystemNotice, map[string]any{"code": "info", "message": "API key sk-proj-1234567890abcdefghijklmnop"}},
		{sse.EventError, map[string]any{"code": "HARNESS_PROCESS_ERROR", "message": "boom"}},
	}

	for _, tc := range allEvents {
		ev, err := bus.Publish("sess_1", tc.evType, sse.HarnessClaude, &runID, tc.payload)
		if err != nil {
			t.Fatalf("Publish(%s): %v", tc.evType, err)
		}
		wire, err := (sse.StreamItem{Event: &ev}).FormatSSE(nil)
		if err != nil {
			t.Fatalf("FormatSSE(%s): %v", tc.evType, err)
		}
		if !strings.Contains(wire, fmt.Sprintf("event: %s\n", tc.evType)) {
			t.Fatalf("missing event header for %s: %s", tc.evType, wire)
		}
		if tc.evType == sse.EventTextDelta && !strings.Contains(wire, "hello & <world>") {
			t.Fatalf("expected SetEscapeHTML(false) literal characters, got %s", wire)
		}
	}

	// Browser contract: reject forbidden browser_page_id and invalid handoff reason.
	if _, err := bus.Publish("sess_1", sse.EventBrowserAgentCursor, sse.HarnessClaude, &runID, map[string]any{
		"browser_page_id": "stale_page",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for browser_page_id, got %v", err)
	}
	if _, err := bus.Publish("sess_1", sse.EventBrowserHandoffRequired, sse.HarnessClaude, &runID, map[string]any{
		"browser_tab_id": "tab_1",
		"reason":         "invalid_reason",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for invalid handoff reason, got %v", err)
	}
}

func TestSSEBusRingReplayAndOverflowResync(t *testing.T) {
	ctx := context.Background()
	bus := sse.NewEventBus(sse.BusOptions{
		MaxReplay: 512,
	})
	defer bus.Close()

	// Publish 520 events into a 512-frame bounded ring -> seqs 1..8 evicted, 9..520 retained.
	for i := 1; i <= 520; i++ {
		if _, err := bus.Publish("sess_ring", sse.EventTextDelta, sse.HarnessClaude, nil, map[string]any{"i": i}); err != nil {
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
	if !ok || evictedItem.Resync == nil || evictedItem.Resync.Reason != sse.ResyncCursorEvicted {
		t.Fatalf("expected cursor_evicted resync, got %+v", evictedItem)
	}

	// Cursor ahead (Last-Event-ID = 999) -> resync_required (cursor_ahead).
	subAhead, err := bus.Subscribe("sess_ring", "999")
	if err != nil {
		t.Fatalf("Subscribe(999): %v", err)
	}
	aheadItem, ok := subAhead.Next(ctx)
	subAhead.Close()
	if !ok || aheadItem.Resync == nil || aheadItem.Resync.Reason != sse.ResyncCursorAhead {
		t.Fatalf("expected cursor_ahead resync, got %+v", aheadItem)
	}

	// Invalid cursor -> resync_required (invalid_cursor).
	subBad, err := bus.Subscribe("sess_ring", "not-a-number")
	if err != nil {
		t.Fatalf("Subscribe(bad): %v", err)
	}
	badItem, ok := subBad.Next(ctx)
	subBad.Close()
	if !ok || badItem.Resync == nil || badItem.Resync.Reason != sse.ResyncInvalidCursor {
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
		bus := sse.NewEventBus(sse.BusOptions{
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
				if count >= 3 {
					cancel()
				}
				return nil
			})
		}()

		// Initial ": connected\n\n" comment flushes immediately at t=0.
		synctest.Wait()
		mu.Lock()
		initialCount := len(frames)
		var initialFrame string
		if initialCount > 0 {
			initialFrame = frames[0]
		}
		mu.Unlock()
		if initialCount != 1 || initialFrame != sse.SSEConnectedFrame {
			t.Fatalf("expected immediate ': connected\\n\\n' frame at t=0, got count=%d frame=%q", initialCount, initialFrame)
		}

		time.Sleep(15 * time.Second)
		synctest.Wait()
		time.Sleep(15 * time.Second)
		synctest.Wait()

		err := <-doneCh
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after connected + 2 heartbeats, got %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(frames) < 3 ||
			frames[0] != sse.SSEConnectedFrame ||
			frames[1] != sse.SSEHeartbeatFrame ||
			frames[2] != sse.SSEHeartbeatFrame {
			t.Fatalf("expected connected + 2 ': ping\\n\\n' heartbeats, got %q", frames)
		}
	})
}

func TestSSEBusSlowConsumerEvictionNoDeadlock(t *testing.T) {
	ctx := context.Background()
	bus := sse.NewEventBus(sse.BusOptions{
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
		if _, err := bus.Publish("sess_slow", sse.EventTextDelta, sse.HarnessClaude, nil, map[string]any{"i": i}); err != nil {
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
	// Draining slowSub after eviction delivers the buffered events followed by a
	// resync_required (slow_consumer) notice before returning false.
	var sawSlowResync bool
	for range 10 {
		item, ok := slowSub.Next(ctx)
		if !ok {
			break
		}
		if item.Resync != nil && item.Resync.Reason == sse.ResyncSlowConsumer {
			sawSlowResync = true
		}
	}
	if !sawSlowResync {
		t.Fatal("expected slow_consumer resync_required notice on evicted subscription")
	}
	slowSub.Close()

	if got := <-fastDone; got != 20 {
		t.Fatalf("expected fast subscriber to receive all 20 frames, got %d", got)
	}
}

func TestSSEBusJSONSafeRedactionAndBrowserValidation(t *testing.T) {
	redactor := eventbus.NewSecretRedactor(eventbus.WithReplacement(`[MASK"ED\n]`))
	bus := sse.NewEventBus(sse.BusOptions{Redactor: redactor})
	defer bus.Close()

	// 1. JSON-safe redaction preserves valid JSON and SetEscapeHTML(false) even when
	// secrets and custom replacement placeholders contain quotes, backslashes, or HTML.
	ev, err := bus.Publish("sess_redact", sse.EventToolFinished, sse.HarnessClaude, nil, struct {
		APIKey string `json:"api_key"`
		Output string `json:"output"`
		Nested struct {
			Authorization string `json:"authorization"`
			Note          string `json:"note"`
		} `json:"nested"`
	}{
		APIKey: "sk-ant-api03-1234567890abcdefghij",
		Output: "cmd <a & b> \"quote\" \\ path OPENAI_API_KEY=sk-proj-1234567890abcdefghijklmnop\nline2",
		Nested: struct {
			Authorization string `json:"authorization"`
			Note          string `json:"note"`
		}{
			Authorization: "Bearer super_secret_token_999999",
			Note:          "a < b & c > d",
		},
	})
	if err != nil {
		t.Fatalf("Publish redacted payload: %v", err)
	}
	if !json.Valid(ev.Payload) {
		t.Fatalf("redacted payload is not valid JSON: %s", string(ev.Payload))
	}
	payloadStr := string(ev.Payload)
	if strings.Contains(payloadStr, "sk-ant-api03") || strings.Contains(payloadStr, "sk-proj-1234") || strings.Contains(payloadStr, "super_secret_token") {
		t.Fatalf("secret leaked into SSE payload: %s", payloadStr)
	}
	if !strings.Contains(payloadStr, "a < b & c > d") {
		t.Fatalf("expected SetEscapeHTML(false) literal HTML chars, got %s", payloadStr)
	}
	wire, err := (sse.StreamItem{Event: &ev}).FormatSSE(redactor)
	if err != nil {
		t.Fatalf("FormatSSE redacted event: %v", err)
	}
	for _, line := range strings.Split(wire, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if !json.Valid([]byte(data)) {
				t.Fatalf("SSE wire data line is not valid JSON: %s", data)
			}
		}
	}

	// Nil payload falls back to canonical {}.
	emptyEv, err := bus.Publish("sess_redact", sse.EventRunState, sse.HarnessClaude, nil, nil)
	if err != nil || string(emptyEv.Payload) != "{}" {
		t.Fatalf("expected {} fallback for nil payload, got payload=%s err=%v", string(emptyEv.Payload), err)
	}

	// 2. Browser event contract: reject case-insensitive browser_page_id, case-smuggled
	// browser_tab_id, JSON null / non-string / blank browser_tab_id, and null/invalid reason.
	invalidCases := []struct {
		name    string
		evType  sse.EventType
		payload json.RawMessage
	}{
		{"lowercase browser_page_id", sse.EventBrowserAgentCursor, json.RawMessage(`{"browser_page_id":"p1","browser_tab_id":"t1"}`)},
		{"uppercase BROWSER_PAGE_ID", sse.EventBrowserAgentCursor, json.RawMessage(`{"BROWSER_PAGE_ID":"p1","browser_tab_id":"t1"}`)},
		{"mixed Browser_Page_Id", sse.EventBrowserHandoffRequired, json.RawMessage(`{"Browser_Page_Id":"p1","browser_tab_id":"t1","reason":"captcha"}`)},
		{"mixed Browser_Tab_Id", sse.EventBrowserAgentCursor, json.RawMessage(`{"Browser_Tab_Id":"t1"}`)},
		{"null browser_tab_id", sse.EventBrowserAgentCursor, json.RawMessage(`{"browser_tab_id":null}`)},
		{"numeric browser_tab_id", sse.EventBrowserAgentCursor, json.RawMessage(`{"browser_tab_id":42}`)},
		{"blank browser_tab_id", sse.EventBrowserAgentCursor, json.RawMessage(`{"browser_tab_id":"   "}`)},
		{"null handoff reason", sse.EventBrowserHandoffRequired, json.RawMessage(`{"browser_tab_id":"t1","reason":null}`)},
		{"invalid handoff reason", sse.EventBrowserHandoffRequired, json.RawMessage(`{"browser_tab_id":"t1","reason":"unknown"}`)},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := bus.Publish("sess_browser", tc.evType, sse.HarnessNative, nil, tc.payload); !errors.Is(err, errno.ValidationError) {
				t.Fatalf("expected ValidationError for %s, got %v", tc.name, err)
			}
		})
	}
	if _, err := bus.Publish("sess_browser", sse.EventBrowserHandoffRequired, sse.HarnessNative, nil, json.RawMessage(`{"browser_tab_id":"tab_ok","reason":"captcha"}`)); err != nil {
		t.Fatalf("expected valid browser handoff event to pass, got %v", err)
	}
}

func TestSSEEncodeWireFrameAndFormatSSERedactUnredactedBusEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Construct a bus without a configured redactor so Publish populates wireData
	// while leaving ev.redacted == false.
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()

	sub, err := bus.Subscribe("sess_unredacted", "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	const (
		keySecret   = "sk-ant-api03-secretvalue1234567890"
		inlineToken = "sk-proj-inlineleak9876543210abcdef"
	)
	ev, err := bus.Publish("sess_unredacted", sse.EventToolFinished, sse.HarnessNative, nil, map[string]any{
		"api_key": keySecret,
		"output":  "leaked " + inlineToken + " <ok & safe>",
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	item, ok := sub.Next(ctx)
	if !ok || item.Event == nil {
		t.Fatalf("expected subscribed stream item, got ok=%v item=%+v", ok, item)
	}

	redactor := eventbus.NewSecretRedactor(nil)
	for _, tc := range []struct {
		name string
		item sse.StreamItem
	}{
		{"published_value", sse.StreamItem{Event: &ev}},
		{"subscribed_item", item},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame, fErr := tc.item.EncodeWireFrame(redactor)
			if fErr != nil {
				t.Fatalf("EncodeWireFrame: %v", fErr)
			}
			dataStr := string(frame.Data)
			if !json.Valid(frame.Data) {
				t.Fatalf("EncodeWireFrame produced invalid JSON: %s", dataStr)
			}
			if strings.Contains(dataStr, keySecret) || strings.Contains(dataStr, inlineToken) {
				t.Fatalf("EncodeWireFrame leaked plaintext secret from unredacted bus: %s", dataStr)
			}
			if !strings.Contains(dataStr, "[REDACTED]") {
				t.Fatalf("expected [REDACTED] placeholder in EncodeWireFrame data: %s", dataStr)
			}
			if !strings.Contains(dataStr, "<ok & safe>") {
				t.Fatalf("expected canonical non-HTML-escaped JSON, got: %s", dataStr)
			}

			wire, wErr := tc.item.FormatSSE(redactor)
			if wErr != nil {
				t.Fatalf("FormatSSE: %v", wErr)
			}
			if strings.Contains(wire, keySecret) || strings.Contains(wire, inlineToken) {
				t.Fatalf("FormatSSE leaked plaintext secret from unredacted bus: %s", wire)
			}
			if !strings.Contains(wire, "[REDACTED]") {
				t.Fatalf("expected [REDACTED] placeholder in FormatSSE wire: %s", wire)
			}
		})
	}
}
