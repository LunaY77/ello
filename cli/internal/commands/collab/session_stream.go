package collab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

func newSessionStreamCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		afterID     string
		timeoutSecs float64
	)
	const hint = "ello session stream <session_id> [--after <id>] [--timeout <seconds>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "stream <session_id>",
		Short: "Stream per-session SSE events as NDJSON (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello session stream")
			}
			sid := strings.TrimSpace(args[0])
			cleanAfter, err := clictx.ValidateOptionalSeqCursor(afterID, "--after")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("session_id", sid),
				clictx.Reject(timeoutSecs < 0, "--timeout must be >= 0 seconds."),
			); err != nil {
				return err
			}

			// Server GET /v1/sessions/:sid/stream accepts Last-Event-ID header
			// or ?last_event_id=<id> query parameter (never ?after or ?after_seq).
			query := url.Values{}
			var hdrs map[string]string
			if cleanAfter != "" {
				query.Set("last_event_id", cleanAfter)
				hdrs = map[string]string{"Last-Event-ID": cleanAfter}
			}
			streamPath := "/v1/sessions/" + sid + "/stream"
			if rt.IsDryRun() {
				return rt.EmitDryRun(cmd, http.MethodGet, streamPath, query, hdrs, nil)
			}

			client, err := rt.RequireHostV1Client(cmd, "ello session stream", hint)
			if err != nil {
				return err
			}

			streamCtx := cmd.Context()
			var cancel context.CancelFunc
			if timeoutSecs > 0 {
				streamCtx, cancel = context.WithTimeout(streamCtx, time.Duration(timeoutSecs*float64(time.Second)))
				defer cancel()
			}

			var (
				receivedCount int
				lastCursor    = cleanAfter
			)
			streamErr := client.StreamSSE(streamCtx, streamPath, query, transport.SSEOptions{
				LastEventID: cleanAfter,
			}, func(ev transport.SSEEvent) error {
				if ev.LastEventID != "" {
					lastCursor = ev.LastEventID
				}
				if strings.EqualFold(ev.Event, "resync_required") {
					notice := clictx.BuildResyncNotice(ev, lastCursor, fmt.Sprintf("ello session show %s", sid))
					if err := clictx.WriteNDJSONLine(rt.Out(), notice); err != nil {
						return err
					}
					return transport.ErrSSEStop
				}
				if err := clictx.WriteNDJSONLine(rt.Out(), clictx.DecodeSSEEventJSON(ev)); err != nil {
					return err
				}
				receivedCount++
				return nil
			})
			if streamErr == nil {
				return nil
			}
			if timeoutSecs > 0 && errors.Is(streamErr, context.DeadlineExceeded) {
				return clictx.DetailErr(output.ErrorDetail{
					Type:      output.ErrorTypeURI("STREAM_TIMEOUT"),
					Code:      "STREAM_TIMEOUT",
					Message:   fmt.Sprintf("Session stream %s timed out after %.1fs.", sid, timeoutSecs),
					Hint:      clictx.BuildStreamResumeHint("ello session stream "+sid, lastCursor),
					Retryable: true,
					Details: map[string]any{
						"session_id":      sid,
						"timeout_seconds": timeoutSecs,
						"events_received": receivedCount,
						"last_event_id":   lastCursor,
					},
				}, output.ExitRuntime)
			}
			if errors.Is(streamErr, io.EOF) {
				return clictx.DetailErr(output.ErrorDetail{
					Type:      output.ErrorTypeURI("STREAM_CLOSED"),
					Code:      "STREAM_CLOSED",
					Message:   fmt.Sprintf("Session stream %s closed unexpectedly (slow_consumer eviction or disconnect).", sid),
					Hint:      clictx.BuildStreamResumeHint("ello session stream "+sid, lastCursor),
					Retryable: true,
					Details: map[string]any{
						"session_id":      sid,
						"events_received": receivedCount,
						"last_event_id":   lastCursor,
					},
					NextActions: []output.NextAction{
						{Command: buildSessionStreamResumeCommand(sid, lastCursor), Description: "Resume session stream from last cursor"},
					},
				}, output.ExitRuntime)
			}
			return streamErr
		}),
	}

	cmd.Flags().StringVar(&afterID, "after", "", "Resume session events after Last-Event-ID cursor")
	cmd.Flags().Float64Var(&timeoutSecs, "timeout", 0, "Optional overall stream timeout in seconds (0 = unlimited)")
	return cmd
}

func buildSessionStreamResumeCommand(sid, lastCursor string) string {
	if strings.TrimSpace(lastCursor) == "" {
		return "ello session stream " + sid
	}
	return fmt.Sprintf("ello session stream %s --after %s", sid, lastCursor)
}

type sendStreamOutcome struct {
	terminalStatus string
	errCode        string
	errMessage     string
	resynced       bool
	lastCursor     string
}

// runSessionSendStream guarantees zero missed initial frames by connecting to
// GET /v1/sessions/:sid/stream and waiting for the ":connected" comment BEFORE
// sending POST /v1/sessions/:sid/messages, buffering any early events until
// the 202 Accepted response returns run_id, and streaming matching frames until
// a terminal run.state or error frame arrives.
func runSessionSendStream(
	cmd *cobra.Command,
	rt *clictx.Runtime,
	client *api.Client,
	sid string,
	parts []json.RawMessage,
	behavior string,
	idempotencyKey string,
	timeoutSecs float64,
	hint string,
) error {
	baseCtx := cmd.Context()
	var (
		streamCtx    context.Context
		cancelStream context.CancelFunc
	)
	if timeoutSecs > 0 {
		streamCtx, cancelStream = context.WithTimeout(baseCtx, time.Duration(timeoutSecs*float64(time.Second)))
	} else {
		streamCtx, cancelStream = context.WithCancel(baseCtx)
	}
	defer cancelStream()

	connectedCh := make(chan struct{})
	var connectedOnce sync.Once
	streamDone := make(chan struct{})
	var streamRunErr error

	var (
		mu          sync.Mutex
		runIDReady  bool
		targetRunID string
		buffered    []transport.SSEEvent
		outcome     sendStreamOutcome
		writeErr    error
	)

	handleEventLocked := func(ev transport.SSEEvent) error {
		if ev.LastEventID != "" {
			outcome.lastCursor = ev.LastEventID
		}
		if strings.EqualFold(ev.Event, "resync_required") {
			notice := clictx.BuildResyncNotice(ev, outcome.lastCursor, fmt.Sprintf("ello session show %s", sid))
			if err := clictx.WriteNDJSONLine(rt.Out(), notice); err != nil {
				return err
			}
			outcome.resynced = true
			return transport.ErrSSEStop
		}

		obj := clictx.DecodeSSEEventJSON(ev)
		evRunID := clictx.MapString(obj, "run_id")
		if targetRunID != "" && evRunID != "" && evRunID != targetRunID {
			return nil
		}
		if targetRunID != "" && evRunID == "" && !strings.EqualFold(ev.Event, "error") {
			return nil
		}
		if targetRunID == "" && evRunID != "" {
			// Latch onto the first run activated when message ingress queued without an immediate run_id.
			targetRunID = evRunID
		}

		if err := clictx.WriteNDJSONLine(rt.Out(), obj); err != nil {
			return err
		}

		if strings.EqualFold(ev.Event, "error") {
			code, msg := extractSessionErrorPayload(obj)
			outcome.errCode = clictx.FirstNonEmpty(code, "SESSION_RUN_ERROR")
			outcome.errMessage = clictx.FirstNonEmpty(msg, "Session stream reported an error.")
			return transport.ErrSSEStop
		}
		if strings.EqualFold(ev.Event, "run.state") {
			status := extractRunStateStatus(obj)
			if isTerminalSessionRunState(status) {
				outcome.terminalStatus = status
				return transport.ErrSSEStop
			}
		}
		return nil
	}

	streamPath := "/v1/sessions/" + sid + "/stream"
	go func() {
		defer close(streamDone)
		streamRunErr = client.StreamSSE(streamCtx, streamPath, nil, transport.SSEOptions{
			OnConnected: func() {
				connectedOnce.Do(func() { close(connectedCh) })
			},
		}, func(ev transport.SSEEvent) error {
			mu.Lock()
			defer mu.Unlock()
			if !runIDReady {
				buffered = append(buffered, ev)
				return nil
			}
			return handleEventLocked(ev)
		})
	}()

	select {
	case <-connectedCh:
	case <-streamDone:
		if streamRunErr == nil {
			return clictx.RuntimeErr("STREAM_CLOSED", "Session stream closed before handshake completed.", hint, nil)
		}
		return streamRunErr
	case <-streamCtx.Done():
		cancelStream()
		<-streamDone
		if timeoutSecs > 0 && errors.Is(streamCtx.Err(), context.DeadlineExceeded) {
			return clictx.RuntimeErr("STREAM_TIMEOUT", fmt.Sprintf("Timed out after %.1fs waiting for session stream handshake.", timeoutSecs), hint, nil)
		}
		return streamCtx.Err()
	}

	resp, err := client.WithIdempotencyKey(idempotencyKey).SendSessionMessage(streamCtx, &api.SendSessionMessageRequest{
		Sid:          sid,
		Parts:        parts,
		DeliveryMode: api.NonEmptyPtr(behavior),
	})
	if err != nil {
		cancelStream()
		<-streamDone
		return err
	}

	mu.Lock()
	targetRunID = strings.TrimSpace(api.DerefStr(resp.RunId))
	runIDReady = true
	stopNow := false
	for _, ev := range buffered {
		if hErr := handleEventLocked(ev); hErr != nil {
			if errors.Is(hErr, transport.ErrSSEStop) {
				stopNow = true
			} else {
				writeErr = hErr
			}
			break
		}
	}
	buffered = nil
	mu.Unlock()

	if stopNow || writeErr != nil {
		cancelStream()
	}

	<-streamDone
	streamErr := streamRunErr
	mu.Lock()
	finalOutcome := outcome
	finalRunID := targetRunID
	finalWriteErr := writeErr
	mu.Unlock()

	if finalWriteErr != nil {
		return clictx.RuntimeErr("WRITE_FAILED", finalWriteErr.Error(), hint, nil)
	}
	if finalOutcome.terminalStatus == "completed" {
		return nil
	}
	if finalOutcome.terminalStatus != "" {
		code := "RUN_" + strings.ToUpper(finalOutcome.terminalStatus)
		return clictx.DetailErr(output.ErrorDetail{
			Type:    output.ErrorTypeURI(code),
			Code:    code,
			Message: fmt.Sprintf("Session run %s ended with status %q.", clictx.FirstNonEmpty(finalRunID, sid), finalOutcome.terminalStatus),
			Hint:    hint,
			Details: map[string]any{
				"session_id": sid,
				"run_id":     finalRunID,
				"status":     finalOutcome.terminalStatus,
			},
		}, output.ExitRuntime)
	}
	if finalOutcome.errCode != "" {
		return clictx.DetailErr(output.ErrorDetail{
			Type:    output.ErrorTypeURI(finalOutcome.errCode),
			Code:    finalOutcome.errCode,
			Message: finalOutcome.errMessage,
			Hint:    hint,
			Details: map[string]any{
				"session_id": sid,
				"run_id":     finalRunID,
			},
		}, output.ExitRuntime)
	}
	if finalOutcome.resynced {
		return clictx.DetailErr(output.ErrorDetail{
			Type:      output.ErrorTypeURI("STREAM_RESYNC_REQUIRED"),
			Code:      "STREAM_RESYNC_REQUIRED",
			Message:   "Session stream required resync before run completion.",
			Hint:      fmt.Sprintf("Inspect session status with: ello session show %s", sid),
			Retryable: true,
			Details: map[string]any{
				"session_id":    sid,
				"run_id":        finalRunID,
				"last_event_id": finalOutcome.lastCursor,
			},
		}, output.ExitRuntime)
	}
	if timeoutSecs > 0 && (errors.Is(streamErr, context.DeadlineExceeded) || errors.Is(streamCtx.Err(), context.DeadlineExceeded)) {
		return clictx.DetailErr(output.ErrorDetail{
			Type:      output.ErrorTypeURI("STREAM_TIMEOUT"),
			Code:      "STREAM_TIMEOUT",
			Message:   fmt.Sprintf("Timed out after %.1fs waiting for session run %s to finish.", timeoutSecs, clictx.FirstNonEmpty(finalRunID, sid)),
			Hint:      clictx.BuildStreamResumeHint("ello session stream "+sid, finalOutcome.lastCursor),
			Retryable: true,
			Details: map[string]any{
				"session_id":    sid,
				"run_id":        finalRunID,
				"last_event_id": finalOutcome.lastCursor,
			},
		}, output.ExitRuntime)
	}
	if errors.Is(streamErr, io.EOF) {
		return clictx.DetailErr(output.ErrorDetail{
			Type:      output.ErrorTypeURI("STREAM_CLOSED"),
			Code:      "STREAM_CLOSED",
			Message:   fmt.Sprintf("Session stream %s closed before run %s reached a terminal state.", sid, clictx.FirstNonEmpty(finalRunID, "active")),
			Hint:      clictx.BuildStreamResumeHint("ello session stream "+sid, finalOutcome.lastCursor),
			Retryable: true,
			Details: map[string]any{
				"session_id":    sid,
				"run_id":        finalRunID,
				"last_event_id": finalOutcome.lastCursor,
			},
		}, output.ExitRuntime)
	}
	return streamErr
}

func extractRunStateStatus(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	if payload, ok := obj["payload"].(map[string]any); ok {
		if s := clictx.MapString(payload, "status"); s != "" {
			return strings.ToLower(s)
		}
		if s := clictx.MapString(payload, "state"); s != "" {
			return strings.ToLower(s)
		}
	}
	return strings.ToLower(clictx.MapString(obj, "status"))
}

func extractSessionErrorPayload(obj map[string]any) (code, msg string) {
	if obj == nil {
		return "", ""
	}
	if payload, ok := obj["payload"].(map[string]any); ok {
		code = clictx.MapString(payload, "code")
		msg = clictx.MapString(payload, "message")
	}
	if code == "" {
		code = clictx.MapString(obj, "code")
	}
	if msg == "" {
		msg = clictx.MapString(obj, "message")
	}
	return code, msg
}

func isTerminalSessionRunState(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}
