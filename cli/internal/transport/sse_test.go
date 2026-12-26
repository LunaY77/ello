package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestStreamSSEWHATWGParsingCursorAndLargeLines(t *testing.T) {
	largeValue := strings.Repeat("x", 128*1024) // > 64 KiB bufio.Scanner limit
	var (
		gotAuth        string
		gotAccept      string
		gotLastEventID string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotLastEventID = r.Header.Get("Last-Event-ID")

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		// CRLF + LF mixed, :connected, :ping, multiline data, id-less resync_required, >64KiB payload.
		_, _ = fmt.Fprint(w, ":connected\r\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = fmt.Fprint(w, ": ping\n")
		_, _ = fmt.Fprint(w, "id: 101\r\nevent: entity.changed\r\ndata: {\"a\":1,\r\ndata: \"b\":2}\r\n\r\n")
		_, _ = fmt.Fprint(w, "event: resync_required\ndata: {\"reason\":\"cursor_evicted\"}\n\n")
		_, _ = fmt.Fprintf(w, "id: 102\nevent: large.frame\ndata: {\"blob\":%q}\n\n", largeValue)
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	c, err := NewClient(Config{
		BaseURL: srv.URL,
		Token:   "tok_sse_secret",
		Timeout: 50 * time.Millisecond, // Unary timeout must NOT affect StreamSSE.
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	var connectedCount atomic.Int32
	var events []SSEEvent
	err = c.StreamSSE(t.Context(), "/v1/events/stream", url.Values{"after": []string{"100"}}, SSEOptions{
		LastEventID: "100",
		OnConnected: func() {
			connectedCount.Add(1)
		},
	}, func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected clean io.EOF at server close, got %v", err)
	}
	if gotAuth != "Bearer tok_sse_secret" || gotAccept != "text/event-stream" || gotLastEventID != "100" {
		t.Fatalf("unexpected headers auth=%q accept=%q last_event_id=%q", gotAuth, gotAccept, gotLastEventID)
	}
	if connectedCount.Load() != 1 {
		t.Fatalf("expected OnConnected called once, got %d", connectedCount.Load())
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d: %+v", len(events), events)
	}

	// Frame 1: multiline CRLF joined with "\n", LastEventID updated to "101".
	if events[0].ID != "101" || events[0].LastEventID != "101" || events[0].Event != "entity.changed" || events[0].Data != "{\"a\":1,\n\"b\":2}" {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	// Frame 2: resync_required has NO id:, so ID=="" and LastEventID stays "101".
	if events[1].ID != "" || events[1].LastEventID != "101" || events[1].Event != "resync_required" {
		t.Fatalf("resync_required corrupted cursor: %+v", events[1])
	}
	// Frame 3: > 64 KiB single data line parsed cleanly.
	if events[2].ID != "102" || events[2].LastEventID != "102" || !strings.Contains(events[2].Data, largeValue) {
		t.Fatalf("large SSE frame mismatch (len=%d id=%q)", len(events[2].Data), events[2].ID)
	}
}

func TestStreamSSEIdleWatchdogWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		c := &Client{endpoint: "http://127.0.0.1:18421"}

		// Ping comments emitted before 45s keep the stream alive; once silent for 45s it times out.
		go func() {
			_, _ = io.WriteString(pw, ":connected\n")
			time.Sleep(30 * time.Second)
			_, _ = io.WriteString(pw, ": ping\n")
			time.Sleep(30 * time.Second)
			_, _ = io.WriteString(pw, ": ping\n")
			// Now stay silent past the 45s idle timeout.
		}()

		start := time.Now()
		err := c.consumeSSEBody(t.Context(), "/v1/events/stream", pr, SSEOptions{}, DefaultSSEIdleTimeout, DefaultSSEMaxLineBytes, nil)
		elapsed := time.Since(start)
		_ = pw.Close()

		var reqErr *RequestError
		if !errors.As(err, &reqErr) || reqErr.Kind != "timeout" {
			t.Fatalf("expected timeout RequestError, got %v", err)
		}
		// 30s + 30s (two pings) + 45s idle = 105s virtual time.
		if elapsed < 100*time.Second || elapsed > 110*time.Second {
			t.Fatalf("unexpected virtual timeout duration %v (want ~105s)", elapsed)
		}
	})
}

func TestStreamSSEMaxLineLimitAndStopSentinel(t *testing.T) {
	// 1. Line exceeding MaxLineBytes fails cleanly without unbounded allocation.
	pr, pw := io.Pipe()
	c := &Client{endpoint: "http://127.0.0.1:18421"}
	go func() {
		_, _ = io.WriteString(pw, "data: "+strings.Repeat("a", 512)+"\n\n")
		_ = pw.Close()
	}()
	err := c.consumeSSEBody(t.Context(), "/v1/events/stream", pr, SSEOptions{}, time.Second, 128, nil)
	if err == nil || !strings.Contains(err.Error(), "exceeded 128 byte limit") {
		t.Fatalf("expected line size limit error, got %v", err)
	}

	// 2. ErrSSEStop returns nil immediately.
	pr2, pw2 := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw2, "id: 1\nevent: ping\ndata: {\"ok\":true}\n\n")
	}()
	err = c.consumeSSEBody(context.Background(), "/v1/events/stream", pr2, SSEOptions{}, time.Second, 1024, func(ev SSEEvent) error {
		return ErrSSEStop
	})
	_ = pw2.Close()
	if err != nil {
		t.Fatalf("expected nil on ErrSSEStop, got %v", err)
	}
}
