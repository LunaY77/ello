package collab

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var (
	validEventWaitKinds  = []string{"delegate_settled", "mail_reply", "timer", "external_event"}
	validEventWaitStates = []string{"active", "resolved_by_event", "timed_out", "cancelled"}
)

func newWaitCmd(rt *clictx.Runtime) *cobra.Command {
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

func newWaitCreateCmd(rt *clictx.Runtime) *cobra.Command {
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
	const hint = "ello wait create --kind delegate_settled|mail_reply|timer|external_event [--ref '<id>'] [--timeout 600] [--note '<note>'] [--bot <name> --session <session_id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Arm a persistent SQLite event or deadline wait and end the turn without polling",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			k := strings.TrimSpace(kind)
			if err := clictx.Check(
				clictx.RequiredOneOf("--kind", k, validEventWaitKinds),
				clictx.Reject(k != "timer" && strings.TrimSpace(refID) == "", fmt.Sprintf("--ref is required for --kind %s.", k)),
				clictx.NoControl("--ref", refID),
				clictx.NoControl("--bot", botID),
				clictx.OptionalResourceID("--item", itemID),
				clictx.OptionalResourceID("--session", sessionID),
				clictx.TextInput("--note", note),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.When(cmd.Flags().Changed("timeout"), clictx.FloatPositiveRange("--timeout", timeoutSec, 7*86400, "seconds")),
			); err != nil {
				return err
			}
			req := &api.CreateEventWaitRequest{
				BotId:      api.NonEmptyPtr(botID),
				SessionId:  api.NonEmptyPtr(sessionID),
				WaitKind:   k,
				MatchRefId: api.NonEmptyPtr(refID),
				WorkItemId: api.NonEmptyPtr(itemID),
				DeadlineAt: api.NonEmptyPtr(deadlineAt),
				PromptNote: api.NonEmptyPtr(note),
			}
			if cmd.Flags().Changed("timeout") {
				req.TimeoutSeconds = api.Ptr(timeoutSec)
			}
			return rt.ExecMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/waits",
				IdempotencyKey: idempotencyKey,
				Body:           req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, clictx.ResultOptions, error) {
				if !caller.IsAgentRun && (strings.TrimSpace(botID) == "" || strings.TrimSpace(sessionID) == "") {
					return nil, clictx.ResultOptions{}, clictx.HostIdentityErr(
						"--bot <name> --session <session_id>",
						"ello wait create --bot <name> --session <session_id> --kind timer --timeout 600",
					)
				}
				if resolvedBotID, rErr := resolveCollabHostBotID(cmd, client, caller, botID); rErr != nil {
					return nil, clictx.ResultOptions{}, rErr
				} else if resolvedBotID != "" {
					req.BotId = api.Ptr(resolvedBotID)
				}
				resp, err := client.CreateEventWait(cmd.Context(), req)
				if err != nil {
					return nil, clictx.ResultOptions{}, err
				}
				return resp, clictx.ResultOptions{
					Guidance: "Persistent wait registered. End this turn now and let Ello wake you when the event fires or deadline expires.",
				}, nil
			})
		}),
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

func newWaitListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		kind   string
		refID  string
		itemID string
		state  string
		botID  string
		limit  int32
	)
	const hint = "ello wait list [--kind ...] [--state active|resolved_by_event|timed_out|cancelled] [--limit 50] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List persistent event waits",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.OneOf("--kind", kind, validEventWaitKinds),
				clictx.OneOf("--state", state, validEventWaitStates),
				clictx.IntRange("--limit", int(limit), 1, 200),
				clictx.NoControl("--bot", botID),
				clictx.OptionalResourceID("--item", itemID),
			); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedBotID, rErr := resolveCollabHostBotID(cmd, client, caller, botID)
			if rErr != nil {
				return rErr
			}
			resp, err := client.ListEventWaits(cmd.Context(), &api.ListEventWaitsRequest{
				BotId:      api.NonEmptyPtr(resolvedBotID),
				WaitKind:   api.NonEmptyPtr(kind),
				MatchRefId: api.NonEmptyPtr(refID),
				WorkItemId: api.NonEmptyPtr(itemID),
				State:      api.NonEmptyPtr(state),
				Limit:      api.PositiveInt32Ptr(limit),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Filter by wait kind")
	cmd.Flags().StringVar(&refID, "ref", "", "Filter by match reference ID")
	cmd.Flags().StringVar(&itemID, "item", "", "Filter by linked WorkItem ID")
	cmd.Flags().StringVar(&state, "state", "", "Filter by state: active|resolved_by_event|timed_out|cancelled")
	cmd.Flags().StringVar(&botID, "bot", "", "Filter by Bot ID (standalone host mode)")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum waits to return (1-200)")
	return cmd
}

func newWaitCancelCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello wait cancel <wait_id> [--dry-run]"
	return &cobra.Command{
		Use:   "cancel <wait_id>",
		Short: "Cancel an active persistent event wait",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			waitID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("wait_id", waitID)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/waits/" + waitID + "/cancel",
				Body:   map[string]any{},
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.CancelEventWait(cmd.Context(), &api.CancelEventWaitRequest{WaitId: waitID})
			})
		}),
	}
}
