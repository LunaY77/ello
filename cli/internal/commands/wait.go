package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validEventWaitKinds  = []string{"delegate_settled", "mail_reply", "approval_resolved", "timer", "external_event"}
	validEventWaitStates = []string{"active", "resolved_by_event", "timed_out", "cancelled"}
)

func newWaitCmd(rt *cliRuntime) *cobra.Command {
	waitCmd := &cobra.Command{
		Use:   "wait",
		Short: "Register, list, and cancel persistent non-blocking event/deadline waits",
	}
	waitCmd.AddCommand(
		newWaitCreateCmd(rt),
		newWaitListCmd(rt),
		newWaitCancelCmd(rt),
	)
	return waitCmd
}

func newWaitCreateCmd(rt *cliRuntime) *cobra.Command {
	var (
		kind       string
		refID      string
		itemID     string
		timeoutSec float64
		deadlineAt string
		note       string
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Arm a persistent SQLite event or deadline wait and end the turn without blocking",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello wait create --kind delegate_settled|mail_reply|approval_resolved|timer|external_event [--ref '<id>'] [--timeout 600] [--note '<note>'] --json"
			k := strings.TrimSpace(kind)
			if !slices.Contains(validEventWaitKinds, k) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q (allowed: %s).", kind, strings.Join(validEventWaitKinds, "|")), hint)
			}
			if k != "timer" && strings.TrimSpace(refID) == "" {
				return rt.failValidation(fmt.Sprintf("--ref is required for --kind %s.", k), hint)
			}
			if cmd.Flags().Changed("timeout") && (timeoutSec <= 0 || timeoutSec > 7*86400) {
				return rt.failValidation("--timeout must be between 1 and 604800 seconds.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			req := &api.EventWaitCreateRequest{
				WaitKind:   k,
				MatchRefID: strings.TrimSpace(refID),
				WorkItemID: strings.TrimSpace(itemID),
				DeadlineAt: strings.TrimSpace(deadlineAt),
				PromptNote: strings.TrimSpace(note),
			}
			if cmd.Flags().Changed("timeout") {
				tVal := timeoutSec
				req.TimeoutSeconds = &tVal
			}
			resp, err := client.EventWaitCreate(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderEventWaitMutation(rt, resp)
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Wait kind: delegate_settled|mail_reply|approval_resolved|timer|external_event")
	cmd.Flags().StringVar(&refID, "ref", "", "Event reference ID (dispatch_id, msg_id, inbox_item_id, etc.)")
	cmd.Flags().StringVar(&itemID, "item", "", "Optional linked WorkItem ID")
	cmd.Flags().Float64Var(&timeoutSec, "timeout", 0, "Optional deadline timeout in seconds (1-604800)")
	cmd.Flags().StringVar(&deadlineAt, "deadline", "", "Optional explicit ISO-8601 deadline timestamp")
	cmd.Flags().StringVar(&note, "note", "", "Optional prompt note included on wakeup")
	return cmd
}

func newWaitListCmd(rt *cliRuntime) *cobra.Command {
	var (
		kind   string
		refID  string
		itemID string
		state  string
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List persistent event waits for the current Bot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello wait list [--kind ...] [--state active|resolved_by_event|timed_out|cancelled] [--limit 50] --json"
			if kind != "" && !slices.Contains(validEventWaitKinds, kind) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q.", kind), hint)
			}
			if state != "" && !slices.Contains(validEventWaitStates, state) {
				return rt.failValidation(fmt.Sprintf("Invalid --state %q.", state), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.EventWaitList(cmd.Context(), &api.EventWaitListRequest{
				WaitKind:   strings.TrimSpace(kind),
				MatchRefID: strings.TrimSpace(refID),
				WorkItemID: strings.TrimSpace(itemID),
				State:      strings.TrimSpace(state),
				Limit:      limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			resp = ensureSuccessOK(resp)
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			rawItems, _ := resp["items"].([]any)
			if len(rawItems) == 0 {
				return rt.printer().WriteKV([][2]string{{"OK", "true"}, {"COUNT", "0"}})
			}
			rows := make([][]string, 0, len(rawItems))
			for _, entry := range rawItems {
				m, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				rows = append(rows, []string{
					firstNonEmpty(mapString(m, "id"), "-"),
					firstNonEmpty(mapString(m, "wait_kind"), "-"),
					firstNonEmpty(mapString(m, "match_ref_id"), "-"),
					firstNonEmpty(mapString(m, "state"), "-"),
					firstNonEmpty(mapString(m, "deadline_at"), "-"),
					mapString(m, "prompt_note"),
				})
			}
			return rt.printer().WriteTable([]string{"WAIT_ID", "KIND", "REF", "STATE", "DEADLINE", "NOTE"}, rows)
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Filter by wait kind")
	cmd.Flags().StringVar(&refID, "ref", "", "Filter by match reference ID")
	cmd.Flags().StringVar(&itemID, "item", "", "Filter by linked WorkItem ID")
	cmd.Flags().StringVar(&state, "state", "", "Filter by state: active|resolved_by_event|timed_out|cancelled")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum waits to return (1-200)")
	return cmd
}

func newWaitCancelCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <wait_id>",
		Short: "Cancel an active persistent event wait",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello wait cancel <ewait_id> --json"
			waitID := strings.TrimSpace(args[0])
			if waitID == "" {
				return rt.failValidation("wait_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.EventWaitCancel(cmd.Context(), waitID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderEventWaitMutation(rt, resp)
		},
	}
}

func renderEventWaitMutation(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	waitMap, _ := resp["wait"].(map[string]any)
	pairs := make([][2]string, 0, 7)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "WAIT_ID", mapString(waitMap, "id"))
	appendKVIfPresent(&pairs, "KIND", mapString(waitMap, "wait_kind"))
	appendKVIfPresent(&pairs, "REF", mapString(waitMap, "match_ref_id"))
	appendKVIfPresent(&pairs, "STATE", mapString(waitMap, "state"))
	appendKVIfPresent(&pairs, "DEADLINE", mapString(waitMap, "deadline_at"))
	appendKVIfPresent(&pairs, "NOTE", mapString(waitMap, "prompt_note"))
	return p.WriteKV(pairs)
}
