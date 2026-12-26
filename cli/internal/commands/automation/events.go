package automation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

func newEventsCmd(rt *clictx.Runtime) *cobra.Command {
	eventsCmd := &cobra.Command{
		Use:   "events",
		Short: "Watch real-time global control-plane events (host-only)",
	}
	eventsCmd.AddCommand(newEventsWatchCmd(rt))
	return eventsCmd
}

func newEventsWatchCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		afterSeq    string
		filters     []string
		once        bool
		timeoutSecs float64
	)
	const hint = "ello events watch [--after <seq>] [--filter <prefix>] [--once] [--timeout <seconds>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Stream global control-plane SSE deltas as NDJSON (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello events watch")
			}
			cleanAfter, err := clictx.ValidateOptionalSeqCursor(afterSeq, "--after")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			parsedFilters, err := parseEventFilters(filters)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(clictx.Reject(timeoutSecs < 0, "--timeout must be >= 0 seconds.")); err != nil {
				return err
			}

			query := url.Values{}
			var hdrs map[string]string
			if cleanAfter != "" {
				query.Set("after", cleanAfter)
				hdrs = map[string]string{"Last-Event-ID": cleanAfter}
			}
			if rt.IsDryRun() {
				return rt.EmitDryRun(cmd, http.MethodGet, "/v1/events/stream", query, hdrs, nil)
			}

			client, err := rt.RequireHostV1Client(cmd, "ello events watch", hint)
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
					notice := clictx.BuildResyncNotice(ev, lastCursor, "ello api GET /v1/events/changes")
					if err := clictx.WriteNDJSONLine(rt.Out(), notice); err != nil {
						return err
					}
					return transport.ErrSSEStop
				}
				frameObj := clictx.DecodeSSEEventJSON(ev)
				if !matchesEventFilters(ev.Event, frameObj, parsedFilters) {
					return nil
				}
				if err := clictx.WriteNDJSONLine(rt.Out(), frameObj); err != nil {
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
				return clictx.DetailErr(output.ErrorDetail{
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
				return clictx.DetailErr(output.ErrorDetail{
					Type:      output.ErrorTypeURI("STREAM_CLOSED"),
					Code:      "STREAM_CLOSED",
					Message:   "Global event stream closed unexpectedly by server.",
					Hint:      clictx.BuildStreamResumeHint("ello events watch", lastCursor),
					Retryable: true,
					Details: map[string]any{
						"events_received": receivedCount,
						"last_event_id":   lastCursor,
					},
				}, output.ExitRuntime)
			}
			return clictx.APIErr(streamErr)
		}),
	}

	cmd.Flags().StringVar(&afterSeq, "after", "", "Resume events strictly after sequence cursor")
	cmd.Flags().StringArrayVar(&filters, "filter", nil, "Event name or entity prefix filter (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&once, "once", false, "Exit 0 immediately after receiving the first matching event")
	cmd.Flags().Float64Var(&timeoutSecs, "timeout", 0, "Optional overall stream timeout in seconds (0 = unlimited)")
	return cmd
}

func parseEventFilters(rawFlags []string) ([]string, error) {
	if len(rawFlags) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(rawFlags))
	for _, raw := range rawFlags {
		if err := clictx.ValidateNoControlChars(raw, "--filter"); err != nil {
			return nil, err
		}
		for _, part := range strings.Split(raw, ",") {
			if clean := strings.ToLower(strings.TrimSpace(part)); clean != "" {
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
