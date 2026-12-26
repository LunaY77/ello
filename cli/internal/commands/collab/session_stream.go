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
				problem, exitCode := output.NewProblem(
					output.CodeTimeout,
					fmt.Sprintf("Session stream %s timed out after %.1fs.", sid, timeoutSecs),
				)
				problem.Hint = clictx.BuildStreamResumeHint("ello session stream "+sid, lastCursor)
				problem.Details = map[string]any{
					"reason":          "stream_timeout",
					"session_id":      sid,
					"timeout_seconds": timeoutSecs,
					"events_received": receivedCount,
					"last_event_id":   lastCursor,
				}
				return clictx.DetailErr(problem, exitCode)
			}
			if errors.Is(streamErr, io.EOF) {
				problem, exitCode := output.NewProblem(
					output.CodeServiceUnavailable,
					fmt.Sprintf("Session stream %s closed unexpectedly (slow_consumer eviction or disconnect).", sid),
				)
				problem.Hint = clictx.BuildStreamResumeHint("ello session stream "+sid, lastCursor)
				problem.Details = map[string]any{
					"reason":          "stream_closed",
					"session_id":      sid,
					"events_received": receivedCount,
					"last_event_id":   lastCursor,
				}
				problem.NextActions = []output.NextAction{
					{Command: buildSessionStreamResumeCommand(sid, lastCursor), Description: "Resume session stream from last cursor"},
				}
				return clictx.DetailErr(problem, exitCode)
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
	problem        *output.ProblemDetail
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
			problem := extractSessionErrorProblem(obj)
			outcome.problem = &problem
			return transport.ErrSSEStop
		}
		if strings.EqualFold(ev.Event, "run.state") {
			status := extractRunStateStatus(obj)
			if isTerminalSessionRunState(status) {
				outcome.terminalStatus = status
				if problem, ok := extractRunStateErrorProblem(obj); ok {
					outcome.problem = &problem
				}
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
			return clictx.RetryableErr(
				output.CodeServiceUnavailable,
				"Session stream closed before handshake completed.",
				hint,
				map[string]any{"reason": "stream_closed", "session_id": sid},
			)
		}
		return streamRunErr
	case <-streamCtx.Done():
		cancelStream()
		<-streamDone
		if timeoutSecs > 0 && errors.Is(streamCtx.Err(), context.DeadlineExceeded) {
			return clictx.RetryableErr(
				output.CodeTimeout,
				fmt.Sprintf("Timed out after %.1fs waiting for session stream handshake.", timeoutSecs),
				hint,
				map[string]any{"reason": "stream_timeout", "session_id": sid, "timeout_seconds": timeoutSecs},
			)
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
		return clictx.RuntimeErr(
			output.CodeInternalError,
			finalWriteErr.Error(),
			hint,
			map[string]any{"reason": "write_failed", "session_id": sid, "run_id": finalRunID},
		)
	}
	if finalOutcome.terminalStatus == "completed" {
		return nil
	}
	if finalOutcome.problem != nil {
		problem := *finalOutcome.problem
		if problem.Details == nil {
			problem.Details = make(map[string]any, 3)
		}
		if _, exists := problem.Details["session_id"]; !exists {
			problem.Details["session_id"] = sid
		}
		if finalRunID != "" {
			if _, exists := problem.Details["run_id"]; !exists {
				problem.Details["run_id"] = finalRunID
			}
		}
		if finalOutcome.terminalStatus != "" {
			if _, exists := problem.Details["status"]; !exists {
				problem.Details["status"] = finalOutcome.terminalStatus
			}
		}
		if strings.TrimSpace(problem.Hint) == "" {
			problem.Hint = hint
		}
		exitCode := clictx.ClassifyExitCode(problem.Code, problem.Status, problem.Retryable)
		return clictx.DetailErr(problem, exitCode)
	}
	if finalOutcome.terminalStatus != "" {
		code := canonicalCodeForRunTerminalStatus(finalOutcome.terminalStatus)
		problem, exitCode := output.NewProblem(
			code,
			fmt.Sprintf("Session run %s ended with status %q.", clictx.FirstNonEmpty(finalRunID, sid), finalOutcome.terminalStatus),
		)
		problem.Hint = hint
		problem.Details = map[string]any{
			"session_id": sid,
			"run_id":     finalRunID,
			"status":     finalOutcome.terminalStatus,
		}
		return clictx.DetailErr(problem, exitCode)
	}
	if finalOutcome.resynced {
		problem, exitCode := output.NewProblem(
			output.CodeServiceUnavailable,
			"Session stream required resync before run completion.",
		)
		problem.Hint = fmt.Sprintf("Inspect session status with: ello session show %s", sid)
		problem.Details = map[string]any{
			"reason":        "stream_resync_required",
			"session_id":    sid,
			"run_id":        finalRunID,
			"last_event_id": finalOutcome.lastCursor,
		}
		return clictx.DetailErr(problem, exitCode)
	}
	if timeoutSecs > 0 && (errors.Is(streamErr, context.DeadlineExceeded) || errors.Is(streamCtx.Err(), context.DeadlineExceeded)) {
		problem, exitCode := output.NewProblem(
			output.CodeTimeout,
			fmt.Sprintf("Timed out after %.1fs waiting for session run %s to finish.", timeoutSecs, clictx.FirstNonEmpty(finalRunID, sid)),
		)
		problem.Hint = clictx.BuildStreamResumeHint("ello session stream "+sid, finalOutcome.lastCursor)
		problem.Details = map[string]any{
			"reason":          "stream_timeout",
			"session_id":      sid,
			"run_id":          finalRunID,
			"timeout_seconds": timeoutSecs,
			"last_event_id":   finalOutcome.lastCursor,
		}
		return clictx.DetailErr(problem, exitCode)
	}
	if errors.Is(streamErr, io.EOF) {
		problem, exitCode := output.NewProblem(
			output.CodeServiceUnavailable,
			fmt.Sprintf("Session stream %s closed before run %s reached a terminal state.", sid, clictx.FirstNonEmpty(finalRunID, "active")),
		)
		problem.Hint = clictx.BuildStreamResumeHint("ello session stream "+sid, finalOutcome.lastCursor)
		problem.Details = map[string]any{
			"reason":        "stream_closed",
			"session_id":    sid,
			"run_id":        finalRunID,
			"last_event_id": finalOutcome.lastCursor,
		}
		return clictx.DetailErr(problem, exitCode)
	}
	return streamErr
}

func canonicalCodeForRunTerminalStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "cancelled":
		return output.CodeSessionRunCancelled
	case "interrupted":
		return output.CodeServiceUnavailable
	default:
		return output.CodeHarnessExecutionError
	}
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

// extractRunStateErrorProblem extracts an optional embedded ProblemDetail from
// terminal run.state / run.ended payloads when the server included one.
func extractRunStateErrorProblem(obj map[string]any) (output.ProblemDetail, bool) {
	if obj == nil {
		return output.ProblemDetail{}, false
	}
	payload, _ := obj["payload"].(map[string]any)
	if payload != nil {
		if errObj, ok := payload["error"].(map[string]any); ok {
			if pd, parsed := parseProblemDetailMap(errObj); parsed {
				return pd, true
			}
		}
		if code := clictx.MapString(payload, "error_code"); code != "" {
			detail := clictx.FirstNonEmpty(clictx.MapString(payload, "error_detail"), clictx.MapString(payload, "error_message"), clictx.MapString(payload, "detail"))
			pd, _ := output.NewProblem(code, detail)
			pd.TraceID = clictx.MapString(payload, "trace_id")
			pd.RequestID = clictx.MapString(payload, "request_id")
			return pd, true
		}
	}
	if errObj, ok := obj["error"].(map[string]any); ok {
		if pd, parsed := parseProblemDetailMap(errObj); parsed {
			return pd, true
		}
	}
	return output.ProblemDetail{}, false
}

// extractSessionErrorProblem decodes a flat RFC 9457 ProblemDetail (including
// trace_id, request_id, origin, retryable, retry_after_seconds, hint, fields,
// and details) from an SSE `event: error` frame.
func extractSessionErrorProblem(obj map[string]any) output.ProblemDetail {
	if obj != nil {
		if payload, ok := obj["payload"].(map[string]any); ok {
			if pd, parsed := parseProblemDetailMap(payload); parsed {
				if pd.TraceID == "" {
					pd.TraceID = clictx.MapString(obj, "trace_id")
				}
				return pd
			}
		}
		if pd, parsed := parseProblemDetailMap(obj); parsed {
			return pd
		}
	}
	pd, _ := output.NewProblem(output.CodeHarnessExecutionError, "Session stream reported an error.")
	return pd
}

func parseProblemDetailMap(m map[string]any) (output.ProblemDetail, bool) {
	if m == nil {
		return output.ProblemDetail{}, false
	}
	code := clictx.MapString(m, "code")
	detail := clictx.FirstNonEmpty(clictx.MapString(m, "detail"), clictx.MapString(m, "message"))
	if code == "" && detail == "" {
		return output.ProblemDetail{}, false
	}
	if code == "" {
		code = output.CodeHarnessExecutionError
	}
	spec, known := output.LookupErrorSpec(code)
	pd := output.ProblemDetail{
		Type:      clictx.FirstNonEmpty(clictx.MapString(m, "type"), output.ErrorTypeURI(code)),
		Title:     clictx.MapString(m, "title"),
		Detail:    detail,
		Instance:  clictx.MapString(m, "instance"),
		Code:      code,
		Origin:    clictx.MapString(m, "origin"),
		Hint:      clictx.MapString(m, "hint"),
		RequestID: clictx.MapString(m, "request_id"),
		TraceID:   clictx.MapString(m, "trace_id"),
	}
	if statusVal, ok := mapInt(m, "status"); ok && statusVal > 0 {
		pd.Status = statusVal
	} else if known {
		pd.Status = spec.HTTPStatus
	}
	if pd.Title == "" && known {
		pd.Title = spec.Title
	}
	if pd.Origin == "" && known {
		pd.Origin = spec.Origin
	}
	if retryable, ok := m["retryable"].(bool); ok {
		pd.Retryable = retryable
	} else if known {
		pd.Retryable = spec.Retryable
	}
	if retryAfter, ok := mapInt(m, "retry_after_seconds"); ok && retryAfter > 0 {
		v := retryAfter
		pd.RetryAfterSeconds = &v
	}
	if rawDetails, ok := m["details"].(map[string]any); ok && len(rawDetails) > 0 {
		copied := make(map[string]any, len(rawDetails))
		for k, v := range rawDetails {
			copied[k] = v
		}
		pd.Details = copied
	}
	if rawFields, ok := m["fields"].([]any); ok && len(rawFields) > 0 {
		fields := make([]output.FieldError, 0, len(rawFields))
		for _, item := range rawFields {
			fm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fields = append(fields, output.FieldError{
				Path:    clictx.MapString(fm, "path"),
				Reason:  clictx.MapString(fm, "reason"),
				Message: clictx.MapString(fm, "message"),
			})
		}
		if len(fields) > 0 {
			pd.Fields = fields
		}
	}
	if pd.Detail == "" {
		pd.Detail = clictx.FirstNonEmpty(pd.Title, "Session stream reported an error.")
	}
	return pd, true
}

func mapInt(m map[string]any, key string) (int, bool) {
	raw, ok := m[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	default:
		return 0, false
	}
}

func isTerminalSessionRunState(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}
