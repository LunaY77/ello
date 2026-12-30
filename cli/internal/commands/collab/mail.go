package collab

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

const defaultMailHotWaitSeconds = 180.0

var validMailKinds = []string{"status", "broadcast", "handoff", "task", "question"}

func newMailCmd(rt *clictx.Runtime) *cobra.Command {
	mailCmd := &cobra.Command{
		Use:   "mail",
		Short: "Send, ask, read, and reply to peer Bot mailbox messages",
	}
	mailCmd.AddCommand(
		newMailSendCmd(rt),
		newMailAskCmd(rt),
		newMailInboxCmd(rt),
		newMailReplyCmd(rt),
	)
	return mailCmd
}

func newMailSendCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		to             string
		itemID         string
		sessionID      string
		newSession     bool
		body           string
		bodyFile       string
		kind           string
		payloadJSON    string
		threadID       string
		worktreeID     string
		wake           bool
		fromBotID      string
		fromSessionID  string
		idempotencyKey string
	)
	const hint = "ello mail send --to '<bot_name>' (--body '<msg>' | --body-file <path>) [--from-bot <name> --from-session <session_id>] [--kind status|broadcast|handoff|task|question] [--item '<wi_id>'] [--session '<sid>'] [--new-session] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send a point-to-point mailbox message to a peer Bot",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			resolvedBody, _, err := clictx.ResolveTextOrFile(cmd, "body", body, "body-file", bodyFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			extraPayload, err := clictx.ParseJSONObject(payloadJSON, "--payload-json")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.Reject(strings.TrimSpace(to) == "" && strings.TrimSpace(sessionID) == "", "--to or --session is required."),
				clictx.NoControl("--to", to),
				clictx.NoControl("--from-bot", fromBotID),
				clictx.OptionalResourceID("--from-session", fromSessionID),
				clictx.OptionalResourceID("--item", itemID),
				clictx.OptionalResourceID("--session", sessionID),
				clictx.OptionalResourceID("--worktree-id", worktreeID),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.RequiredOneOf("--kind", kind, validMailKinds),
				clictx.Reject(kind == "status" && newSession, "Cannot combine --kind status with --new-session; status updates never wake or open peer sessions."),
				clictx.TextInput("--body", resolvedBody),
			); err != nil {
				return err
			}

			req := &api.SendBotMailRequest{
				FromBotId:     api.NonEmptyPtr(fromBotID),
				FromSessionId: api.NonEmptyPtr(fromSessionID),
				To:            strings.TrimSpace(to),
				ItemId:        api.NonEmptyPtr(itemID),
				SessionId:     api.NonEmptyPtr(sessionID),
				NewSession:    newSession,
				Body:          resolvedBody,
				Kind:          kind,
				Payload:       extraPayload,
				ThreadId:      api.NonEmptyPtr(threadID),
				WorktreeId:    api.NonEmptyPtr(worktreeID),
				WakeTarget:    api.Ptr(wake),
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/mail/send",
				IdempotencyKey: idempotencyKey,
				Body:           req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if !caller.IsAgentRun && (strings.TrimSpace(fromBotID) == "" || strings.TrimSpace(fromSessionID) == "") {
					return nil, clictx.HostIdentityErr(
						"--from-bot <name> --from-session <session_id>",
						"ello mail send --from-bot <name> --from-session <session_id> --to '<bot_name>' --body '<msg>'",
					)
				}
				if resolvedBotID, rErr := resolveCollabHostBotID(cmd, client, caller, fromBotID); rErr != nil {
					return nil, rErr
				} else if resolvedBotID != "" {
					req.FromBotId = api.Ptr(resolvedBotID)
				}
				return client.SendBotMail(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&to, "to", "", "Target Bot name, bot:<name>, bot_id, or session_id")
	cmd.Flags().StringVar(&itemID, "item", "", "Optional WorkItem ID")
	cmd.Flags().StringVar(&sessionID, "session", "", "Optional explicit target session ID")
	cmd.Flags().BoolVar(&newSession, "new-session", false, "Open a fresh target session on the peer Bot")
	cmd.Flags().StringVar(&body, "body", "", "Message body text")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the message body")
	cmd.Flags().StringVar(&kind, "kind", "status", "Message kind: status|broadcast|handoff|task|question")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object metadata payload")
	cmd.Flags().StringVar(&threadID, "thread-id", "", "Optional discussion thread ID")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree scope")
	cmd.Flags().BoolVar(&wake, "wake", true, "Schedule wake-up of target session")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newMailAskCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		to             string
		itemID         string
		sessionID      string
		newSession     bool
		question       string
		wait           bool
		timeoutSeconds float64
		payloadJSON    string
		threadID       string
		worktreeID     string
		fromBotID      string
		fromSessionID  string
		idempotencyKey string
	)
	const hint = "ello mail ask --to '<bot_name>' --question '<question>' [--from-bot <name> --from-session <session_id>] [--item '<wi_id>'] [--session '<sid>'] [--wait] [--timeout 180] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Ask a peer Bot a question with optional hot-path wait",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			extraPayload, err := clictx.ParseJSONObject(payloadJSON, "--payload-json")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			timeoutChanged := cmd.Flags().Changed("timeout")
			if err := clictx.Check(
				clictx.Reject((strings.TrimSpace(to) == "" && strings.TrimSpace(sessionID) == "") || strings.TrimSpace(question) == "", "--to (or --session) and --question are required."),
				clictx.NoControl("--to", to),
				clictx.NoControl("--from-bot", fromBotID),
				clictx.OptionalResourceID("--from-session", fromSessionID),
				clictx.TextInput("--question", question),
				clictx.OptionalResourceID("--item", itemID),
				clictx.OptionalResourceID("--session", sessionID),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.When(timeoutChanged, clictx.FloatPositiveRange("--timeout", timeoutSeconds, 3600, "seconds")),
			); err != nil {
				return err
			}

			req := &api.AskBotMailRequest{
				FromBotId:     api.NonEmptyPtr(fromBotID),
				FromSessionId: api.NonEmptyPtr(fromSessionID),
				To:            strings.TrimSpace(to),
				ItemId:        api.NonEmptyPtr(itemID),
				SessionId:     api.NonEmptyPtr(sessionID),
				NewSession:    newSession,
				Question:      strings.TrimSpace(question),
				Wait:          wait,
				Payload:       extraPayload,
				ThreadId:      api.NonEmptyPtr(threadID),
				WorktreeId:    api.NonEmptyPtr(worktreeID),
			}
			if timeoutChanged {
				req.TimeoutSeconds = api.Ptr(timeoutSeconds)
			}
			var httpTimeout time.Duration
			if wait {
				waitWindow := defaultMailHotWaitSeconds
				if timeoutChanged {
					waitWindow = timeoutSeconds
				}
				httpTimeout = time.Duration(waitWindow*float64(time.Second)) + clictx.WaitTimeoutBuffer
			}
			return rt.ExecMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/mail/ask",
				IdempotencyKey: idempotencyKey,
				Body:           req,
				Timeout:        httpTimeout,
			}, func(client *api.Client, caller clictx.CallerContext) (any, clictx.ResultOptions, error) {
				if !caller.IsAgentRun && (strings.TrimSpace(fromBotID) == "" || strings.TrimSpace(fromSessionID) == "") {
					return nil, clictx.ResultOptions{}, clictx.HostIdentityErr(
						"--from-bot <name> --from-session <session_id>",
						"ello mail ask --from-bot <name> --from-session <session_id> --to '<bot_name>' --question '<question>'",
					)
				}
				if resolvedBotID, rErr := resolveCollabHostBotID(cmd, client, caller, fromBotID); rErr != nil {
					return nil, clictx.ResultOptions{}, rErr
				} else if resolvedBotID != "" {
					req.FromBotId = api.Ptr(resolvedBotID)
				}
				resp, callErr := client.AskBotMail(cmd.Context(), req)
				if callErr != nil {
					return nil, clictx.ResultOptions{}, callErr
				}
				opts := clictx.ResultOptions{}
				if !wait {
					opts.Guidance = "Question sent to peer Bot. End this turn to wait for event wakeup on reply."
				}
				return resp, opts, nil
			})
		}),
	}
	cmd.Flags().StringVar(&to, "to", "", "Target Bot name, bot:<name>, bot_id, or session_id")
	cmd.Flags().StringVar(&itemID, "item", "", "Optional WorkItem ID for target session routing")
	cmd.Flags().StringVar(&sessionID, "session", "", "Optional explicit target session ID")
	cmd.Flags().BoolVar(&newSession, "new-session", false, "Open a fresh target session on the peer Bot")
	cmd.Flags().StringVar(&question, "question", "", "Question to ask the peer Bot")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait for peer reply on the hot path")
	cmd.Flags().Float64Var(&timeoutSeconds, "timeout", defaultMailHotWaitSeconds, "Hot-path wait timeout in seconds (1-3600)")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object context payload")
	cmd.Flags().StringVar(&threadID, "thread-id", "", "Optional discussion thread ID")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree scope")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newMailInboxCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		consume       bool
		markConsumed  bool
		includeQueued bool
		limit         int32
		botID         string
		sessionID     string
	)
	const hint = "ello mail inbox [--bot <name> --session <session_id>] [--consume] [--include-queued=true|false] [--limit 50] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "inbox",
		Short: "Read pending and queued mailbox messages for the active session",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.IntRange("--limit", int(limit), 1, 200),
				clictx.NoControl("--bot", botID),
				clictx.OptionalResourceID("--session", sessionID),
			); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			if !caller.IsAgentRun && (strings.TrimSpace(botID) == "" || strings.TrimSpace(sessionID) == "") {
				return clictx.HostIdentityErr(
					"--bot <name> --session <session_id>",
					"ello mail inbox --bot <name> --session <session_id>",
				)
			}
			resolvedBotID, rErr := resolveCollabHostBotID(cmd, client, caller, botID)
			if rErr != nil {
				return rErr
			}
			resp, err := client.ListBotMailInbox(cmd.Context(), &api.ListBotMailInboxRequest{
				BotId:         api.NonEmptyPtr(resolvedBotID),
				SessionId:     api.NonEmptyPtr(sessionID),
				MarkConsumed:  consume || markConsumed,
				IncludeQueued: api.Ptr(includeQueued),
				Limit:         api.PositiveInt32Ptr(limit),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().BoolVar(&consume, "consume", false, "Atomically mark returned messages as consumed")
	cmd.Flags().BoolVar(&markConsumed, "mark-consumed", false, "Alias for --consume")
	cmd.Flags().BoolVar(&includeQueued, "include-queued", true, "Include messages currently queued for a busy session")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum messages to return (1-200)")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	return cmd
}

func newMailReplyCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		toMsg          string
		body           string
		bodyFile       string
		payloadJSON    string
		fromBotID      string
		fromSessionID  string
		idempotencyKey string
	)
	const hint = "ello mail reply <msg_id> (--body '<answer>' | --body-file <path>) [--from-bot <name> --from-session <session_id>] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "reply [msg_id]",
		Short: "Reply to a mailbox message and resume the waiting peer",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			posID := ""
			if len(args) == 1 {
				posID = strings.TrimSpace(args[0])
			}
			resolvedMsgID, err := clictx.ResolveStringAlias(posID, toMsg, "<msg_id>", "--to-msg")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			resolvedBody, _, err := clictx.ResolveTextOrFile(cmd, "body", body, "body-file", bodyFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			extraPayload, err := clictx.ParseJSONObject(payloadJSON, "--payload-json")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("msg_id", resolvedMsgID),
				clictx.NoControl("--from-bot", fromBotID),
				clictx.OptionalResourceID("--from-session", fromSessionID),
				clictx.Required("--body", resolvedBody),
				clictx.TextInput("--body", resolvedBody),
				clictx.IdempotencyKey(idempotencyKey),
			); err != nil {
				return err
			}

			req := &api.ReplyBotMailRequest{
				FromBotId:     api.NonEmptyPtr(fromBotID),
				FromSessionId: api.NonEmptyPtr(fromSessionID),
				ReplyToMsgId:  resolvedMsgID,
				Body:          resolvedBody,
				Payload:       extraPayload,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/mail/reply",
				IdempotencyKey: idempotencyKey,
				Body:           req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if !caller.IsAgentRun && (strings.TrimSpace(fromBotID) == "" || strings.TrimSpace(fromSessionID) == "") {
					return nil, clictx.HostIdentityErr(
						"--from-bot <name> --from-session <session_id>",
						fmt.Sprintf("ello mail reply %s --from-bot <name> --from-session <session_id> --body '<answer>'", resolvedMsgID),
					)
				}
				if resolvedBotID, rErr := resolveCollabHostBotID(cmd, client, caller, fromBotID); rErr != nil {
					return nil, rErr
				} else if resolvedBotID != "" {
					req.FromBotId = api.Ptr(resolvedBotID)
				}
				return client.ReplyBotMail(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&toMsg, "to-msg", "", "Original message ID to reply to (alias for positional <msg_id>)")
	cmd.Flags().StringVar(&body, "body", "", "Reply text")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the reply text")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object payload")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}
