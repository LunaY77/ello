package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validEventWaitKinds  = []string{"delegate_settled", "mail_reply", "timer", "external_event"}
	validEventWaitStates = []string{"active", "resolved_by_event", "timed_out", "cancelled"}
)

func newWaitCmd(rt *cliRuntime) *cobra.Command {
	waitCmd := &cobra.Command{
		Use:   "wait",
		Short: "Create, list, and cancel persistent event or deadline waits",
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
		kind           string
		refID          string
		itemID         string
		timeoutSec     float64
		deadlineAt     string
		note           string
		botID          string
		sessionID      string
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Arm a persistent SQLite event or deadline wait and end the turn without polling",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello wait create --kind delegate_settled|mail_reply|timer|external_event [--ref '<id>'] [--timeout 600] [--note '<note>'] [--dry-run]"
			k := strings.TrimSpace(kind)
			if !slices.Contains(validEventWaitKinds, k) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q (allowed: %s).", kind, strings.Join(validEventWaitKinds, "|")), hint)
			}
			if k != "timer" && strings.TrimSpace(refID) == "" {
				return rt.failValidation(fmt.Sprintf("--ref is required for --kind %s.", k), hint)
			}
			if err := validateNoControlChars(refID, "--ref"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(itemID, "--item"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(note, "--note"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if cmd.Flags().Changed("timeout") && (timeoutSec <= 0 || timeoutSec > 7*86400) {
				return rt.failValidation("--timeout must be between 1 and 604800 seconds.", hint)
			}
			req := &api.EventWaitCreateRequest{
				BotID:      strings.TrimSpace(botID),
				SessionID:  strings.TrimSpace(sessionID),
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
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/waits", nil, hdrs, req)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).EventWaitCreate(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp), resultOptions{
				Guidance: "Persistent wait registered. End this turn now and let Ello wake you when the event fires or deadline expires.",
			})
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Wait kind: delegate_settled|mail_reply|timer|external_event")
	cmd.Flags().StringVar(&refID, "ref", "", "Event reference ID (dispatch_id, msg_id, event_name, etc.)")
	cmd.Flags().StringVar(&itemID, "item", "", "Optional linked WorkItem ID")
	cmd.Flags().Float64Var(&timeoutSec, "timeout", 0, "Optional deadline timeout in seconds (1-604800)")
	cmd.Flags().StringVar(&deadlineAt, "deadline", "", "Optional explicit ISO-8601 deadline timestamp")
	cmd.Flags().StringVar(&note, "note", "", "Optional prompt note included on wakeup")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newWaitListCmd(rt *cliRuntime) *cobra.Command {
	var (
		kind   string
		refID  string
		itemID string
		state  string
		botID  string
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List persistent event waits",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello wait list [--kind ...] [--state active|resolved_by_event|timed_out|cancelled] [--limit 50] [--fields <cols>]"
			if kind != "" && !slices.Contains(validEventWaitKinds, kind) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q.", kind), hint)
			}
			if state != "" && !slices.Contains(validEventWaitStates, state) {
				return rt.failValidation(fmt.Sprintf("Invalid --state %q.", state), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateOptionalResourceID(itemID, "--item"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.EventWaitList(cmd.Context(), &api.EventWaitListRequest{
				BotID:      strings.TrimSpace(botID),
				WaitKind:   strings.TrimSpace(kind),
				MatchRefID: strings.TrimSpace(refID),
				WorkItemID: strings.TrimSpace(itemID),
				State:      strings.TrimSpace(state),
				Limit:      limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp))
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Filter by wait kind")
	cmd.Flags().StringVar(&refID, "ref", "", "Filter by match reference ID")
	cmd.Flags().StringVar(&itemID, "item", "", "Filter by linked WorkItem ID")
	cmd.Flags().StringVar(&state, "state", "", "Filter by state: active|resolved_by_event|timed_out|cancelled")
	cmd.Flags().StringVar(&botID, "bot", "", "Filter by Bot ID (standalone host mode)")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum waits to return (1-200)")
	return cmd
}

func newWaitCancelCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <wait_id>",
		Short: "Cancel an active persistent event wait",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello wait cancel <wait_id> [--dry-run]"
			waitID := strings.TrimSpace(args[0])
			if err := validateResourceID(waitID, "wait_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/waits/"+waitID+"/cancel", nil, nil, map[string]any{})
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.EventWaitCancel(cmd.Context(), waitID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp))
		},
	}
}
