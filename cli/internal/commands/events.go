package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

func newEventsCmd(rt *cliRuntime) *cobra.Command {
	eventsCmd := &cobra.Command{
		Use:   "events",
		Short: "Watch real-time global control-plane events (host-only)",
	}
	eventsCmd.AddCommand(newEventsWatchCmd(rt))
	return eventsCmd
}

func newEventsWatchCmd(rt *cliRuntime) *cobra.Command {
	var (
		afterSeq    string
		filters     []string
		once        bool
		timeoutSecs float64
	)
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Stream global control-plane SSE deltas as NDJSON (host-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello events watch [--after <seq>] [--filter <prefix>] [--once] [--timeout <seconds>] [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello events watch", hint)
			}
			cleanAfter, err := validateOptionalSeqCursor(afterSeq, "--after")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			parsedFilters, err := parseEventFilters(filters)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if timeoutSecs < 0 {
				return rt.failValidation("--timeout must be >= 0 seconds.", hint)
			}

			query := url.Values{}
			var hdrs map[string]string
			if cleanAfter != "" {
				query.Set("after", cleanAfter)
				hdrs = map[string]string{"Last-Event-ID": cleanAfter}
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "GET", "/v1/events/stream", query, hdrs, nil)
			}

			client, err := rt.requireHostV1Client(cmd, "ello events watch", hint)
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
			streamErr := client.StreamSSE(streamCtx, "/v1/events/stream", query, transport.SSEOptions{
				LastEventID: cleanAfter,
			}, func(ev transport.SSEEvent) error {
				if ev.LastEventID != "" {
					lastCursor = ev.LastEventID
				}
				if strings.EqualFold(ev.Event, "resync_required") {
					notice := buildResyncNotice(ev, lastCursor, "ello api GET /v1/events/changes")
					if err := writeNDJSONLine(rt.out, notice); err != nil {
						return err
					}
					return transport.ErrSSEStop
				}
				frameObj := decodeSSEEventJSON(ev)
				if !matchesEventFilters(ev.Event, frameObj, parsedFilters) {
					return nil
				}
				if err := writeNDJSONLine(rt.out, frameObj); err != nil {
					return err
				}
				receivedCount++
				if once {
					return transport.ErrSSEStop
				}
				return nil
			})
			if streamErr == nil {
				return nil
			}
			if timeoutSecs > 0 && errors.Is(streamErr, context.DeadlineExceeded) {
				return rt.failDetail(output.ErrorDetail{
					Type:      output.ErrorTypeURI("STREAM_TIMEOUT"),
					Code:      "STREAM_TIMEOUT",
					Message:   fmt.Sprintf("Global event stream timed out after %.1fs.", timeoutSecs),
					Hint:      hint,
					Retryable: true,
					Details: map[string]any{
						"timeout_seconds": timeoutSecs,
						"events_received": receivedCount,
						"last_event_id":   lastCursor,
					},
				}, output.ExitRuntime)
			}
			if errors.Is(streamErr, io.EOF) {
				return rt.failDetail(output.ErrorDetail{
					Type:      output.ErrorTypeURI("STREAM_CLOSED"),
					Code:      "STREAM_CLOSED",
					Message:   "Global event stream closed unexpectedly by server.",
					Hint:      buildStreamResumeHint("ello events watch", lastCursor),
					Retryable: true,
					Details: map[string]any{
						"events_received": receivedCount,
						"last_event_id":   lastCursor,
					},
				}, output.ExitRuntime)
			}
			return rt.failAPI(streamErr, hint)
		},
	}

	cmd.Flags().StringVar(&afterSeq, "after", "", "Resume events strictly after sequence cursor")
	cmd.Flags().StringArrayVar(&filters, "filter", nil, "Event name or entity prefix filter (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&once, "once", false, "Exit 0 immediately after receiving the first matching event")
	cmd.Flags().Float64Var(&timeoutSecs, "timeout", 0, "Optional overall stream timeout in seconds (0 = unlimited)")
	return cmd
}

func validateOptionalSeqCursor(raw, flagName string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if err := validateNoControlChars(trimmed, flagName); err != nil {
		return "", err
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || n < 0 {
		return "", fmt.Errorf("%s must be a non-negative integer sequence cursor", flagName)
	}
	return strconv.FormatInt(n, 10), nil
}

func parseEventFilters(rawFlags []string) ([]string, error) {
	if len(rawFlags) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(rawFlags))
	for _, raw := range rawFlags {
		if err := validateNoControlChars(raw, "--filter"); err != nil {
			return nil, err
		}
		for _, part := range strings.Split(raw, ",") {
			clean := strings.ToLower(strings.TrimSpace(part))
			if clean != "" {
				out = append(out, clean)
			}
		}
	}
	return out, nil
}

func matchesEventFilters(eventName string, obj map[string]any, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	candidates := make([]string, 0, 5)
	if ev := strings.ToLower(strings.TrimSpace(eventName)); ev != "" {
		candidates = append(candidates, ev)
	}
	if ev, ok := obj["event"].(string); ok && strings.TrimSpace(ev) != "" {
		candidates = append(candidates, strings.ToLower(strings.TrimSpace(ev)))
	}
	entity, _ := obj["entity"].(string)
	op, _ := obj["op"].(string)
	entityID, _ := obj["entity_id"].(string)
	if e := strings.ToLower(strings.TrimSpace(entity)); e != "" {
		candidates = append(candidates, e)
		if o := strings.ToLower(strings.TrimSpace(op)); o != "" {
			candidates = append(candidates, e+"."+o)
		}
		if eid := strings.ToLower(strings.TrimSpace(entityID)); eid != "" {
			candidates = append(candidates, e+":"+eid)
		}
	}

	for _, f := range filters {
		for _, cand := range candidates {
			if strings.HasPrefix(cand, f) {
				return true
			}
		}
	}
	return false
}

func decodeSSEEventJSON(ev transport.SSEEvent) map[string]any {
	trimmed := strings.TrimSpace(ev.Data)
	if trimmed != "" {
		var obj map[string]any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&obj); err == nil && obj != nil {
			if _, hasEvent := obj["event"]; !hasEvent && ev.Event != "" {
				obj["event"] = ev.Event
			}
			if ev.ID != "" {
				if _, hasID := obj["id"]; !hasID {
					obj["id"] = ev.ID
				}
			}
			return obj
		}
	}
	out := map[string]any{
		"event": ev.Event,
		"data":  ev.Data,
	}
	if ev.ID != "" {
		out["id"] = ev.ID
	}
	return out
}

func buildResyncNotice(ev transport.SSEEvent, lastCursor, nextCmd string) map[string]any {
	obj := decodeSSEEventJSON(ev)
	obj["event"] = "resync_required"
	obj["resync_required"] = true
	if lastCursor != "" {
		obj["last_event_id"] = lastCursor
	}
	obj["guidance"] = "SSE stream reported resync_required (cursor gap or slow consumer). Refresh state before resuming the stream."
	obj["next_actions"] = []output.NextAction{
		{Command: nextCmd, Description: "Fetch missed control-plane state"},
	}
	return obj
}

func buildStreamResumeHint(baseCmd, lastCursor string) string {
	if strings.TrimSpace(lastCursor) == "" {
		return "Re-run: " + baseCmd
	}
	return fmt.Sprintf("Resume from last received cursor: %s --after %s", baseCmd, lastCursor)
}

type flusher interface {
	Flush()
}

type errFlusher interface {
	Flush() error
}

func writeNDJSONLine(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		return err
	}
	if f, ok := w.(flusher); ok {
		f.Flush()
	} else if ef, ok := w.(errFlusher); ok {
		_ = ef.Flush()
	}
	return nil
}
