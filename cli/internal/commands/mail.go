package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

const defaultMailHotWaitSeconds = 120.0

var validMailKinds = []string{"task", "question", "reply", "broadcast", "handoff", "status"}

func newMailCmd(rt *cliRuntime) *cobra.Command {
	mailCmd := &cobra.Command{
		Use:   "mail",
		Short: "Send, ask, read, and reply to persistent peer Bot mailbox messages",
	}
	mailCmd.AddCommand(
		newMailSendCmd(rt),
		newMailAskCmd(rt),
		newMailInboxCmd(rt),
		newMailReplyCmd(rt),
	)
	return mailCmd
}

func newMailSendCmd(rt *cliRuntime) *cobra.Command {
	var (
		to          string
		body        string
		kind        string
		payloadJSON string
		swarmID     string
		threadID    string
		worktreeID  string
		wake        bool
	)
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send a persistent mailbox message to a peer Bot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail send --to '<Bot Name>' --body '<message>' [--kind status|broadcast|handoff] --json"
			if strings.TrimSpace(to) == "" {
				return rt.failValidation("--to is required.", hint)
			}
			if !slices.Contains(validMailKinds, kind) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q.", kind), hint)
			}
			extraPayload, err := parseJSONObjectOption(payloadJSON, "--payload-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.MailSend(cmd.Context(), &api.MailSendRequest{
				To:         strings.TrimSpace(to),
				Body:       body,
				Kind:       kind,
				Payload:    extraPayload,
				SwarmID:    strings.TrimSpace(swarmID),
				ThreadID:   strings.TrimSpace(threadID),
				WorktreeID: strings.TrimSpace(worktreeID),
				WakeTarget: wake,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "message_id", "status")
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "Target Bot name, bot_id, or session_id")
	cmd.Flags().StringVar(&body, "body", "", "Message body text")
	cmd.Flags().StringVar(&kind, "kind", "status", "Message kind: task|question|reply|broadcast|handoff|status")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object metadata payload")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID")
	cmd.Flags().StringVar(&threadID, "thread-id", "", "Optional discussion thread ID")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree scope")
	cmd.Flags().BoolVar(&wake, "wake", true, "Schedule wake-up of target session")
	return cmd
}

func newMailAskCmd(rt *cliRuntime) *cobra.Command {
	var (
		to             string
		question       string
		wait           bool
		timeoutSeconds float64
		payloadJSON    string
		swarmID        string
		threadID       string
		worktreeID     string
	)
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Ask a peer Bot a question with optional hot-path wait",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail ask --to '<Bot Name>' --question '<question>' [--wait] [--timeout 120] --json"
			if strings.TrimSpace(to) == "" || strings.TrimSpace(question) == "" {
				return rt.failValidation("--to and --question are required.", hint)
			}
			if cmd.Flags().Changed("timeout") && (timeoutSeconds <= 0 || timeoutSeconds > 3600) {
				return rt.failValidation("--timeout must be between 1 and 3600 seconds.", hint)
			}
			extraPayload, err := parseJSONObjectOption(payloadJSON, "--payload-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			req := &api.MailAskRequest{
				To:         strings.TrimSpace(to),
				Question:   strings.TrimSpace(question),
				Wait:       wait,
				Payload:    extraPayload,
				SwarmID:    strings.TrimSpace(swarmID),
				ThreadID:   strings.TrimSpace(threadID),
				WorktreeID: strings.TrimSpace(worktreeID),
			}
			if cmd.Flags().Changed("timeout") {
				tVal := timeoutSeconds
				req.TimeoutSeconds = &tVal
			}
			if wait {
				waitWindow := defaultMailHotWaitSeconds
				if cmd.Flags().Changed("timeout") {
					waitWindow = timeoutSeconds
				}
				client = client.WithTimeout(time.Duration(waitWindow*float64(time.Second)) + waitTimeoutBuffer)
			}
			resp, err := client.MailAsk(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "message_id", "status", "reply_body")
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "Target Bot name, bot_id, or session_id")
	cmd.Flags().StringVar(&question, "question", "", "Question to ask the peer Bot")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait for peer reply on the hot path")
	cmd.Flags().Float64Var(&timeoutSeconds, "timeout", defaultMailHotWaitSeconds, "Hot-path wait timeout in seconds (1-3600)")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object context payload")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID")
	cmd.Flags().StringVar(&threadID, "thread-id", "", "Optional discussion thread ID")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree scope")
	return cmd
}

func newMailInboxCmd(rt *cliRuntime) *cobra.Command {
	var (
		swarmID string
		consume bool
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "inbox",
		Short: "Read pending mailbox messages for the current Bot session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail inbox [--swarm-id '<id>'] [--consume] [--limit 50] --json"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.MailInbox(cmd.Context(), &api.MailInboxRequest{
				SwarmID:      strings.TrimSpace(swarmID),
				MarkConsumed: consume,
				Limit:        limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "count")
		},
	}
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID filter")
	cmd.Flags().BoolVar(&consume, "consume", false, "Atomically mark returned messages as consumed")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum messages to return (1-200)")
	return cmd
}

func newMailReplyCmd(rt *cliRuntime) *cobra.Command {
	var (
		toMsg       string
		body        string
		payloadJSON string
		swarmID     string
	)
	cmd := &cobra.Command{
		Use:   "reply",
		Short: "Reply to a mailbox message and resume the waiting peer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail reply --to-msg '<msg_id>' --body '<answer>' --json"
			if strings.TrimSpace(toMsg) == "" || strings.TrimSpace(body) == "" {
				return rt.failValidation("--to-msg and --body are required.", hint)
			}
			extraPayload, err := parseJSONObjectOption(payloadJSON, "--payload-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.MailReply(cmd.Context(), &api.MailReplyRequest{
				ReplyToMsgID: strings.TrimSpace(toMsg),
				Body:         body,
				Payload:      extraPayload,
				SwarmID:      strings.TrimSpace(swarmID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "message_id", "reply_to_msg_id", "status")
		},
	}
	cmd.Flags().StringVar(&toMsg, "to-msg", "", "Original message ID to reply to (bmsg_...)")
	cmd.Flags().StringVar(&body, "body", "", "Reply text")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object payload")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
	return cmd
}
