package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

const defaultMailHotWaitSeconds = 180.0

var validMailKinds = []string{"status", "broadcast", "handoff", "task", "question"}

func newMailCmd(rt *cliRuntime) *cobra.Command {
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

func newMailSendCmd(rt *cliRuntime) *cobra.Command {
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
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send a point-to-point mailbox message to a peer Bot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail send --to '<bot_name>' (--body '<msg>' | --body-file <path>) [--kind status|broadcast|handoff|task|question] [--item '<wi_id>'] [--session '<sid>'] [--new-session] [--idempotency-key <k>] [--dry-run]"
			if strings.TrimSpace(to) == "" && strings.TrimSpace(sessionID) == "" {
				return rt.failValidation("--to or --session is required.", hint)
			}
			if err := validateNoControlChars(to, "--to"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(itemID, "--item"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(worktreeID, "--worktree-id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validMailKinds, kind) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q (allowed: status|broadcast|handoff|task|question).", kind), hint)
			}
			if kind == "status" && newSession {
				return rt.failValidation("Cannot combine --kind status with --new-session; status updates never wake or open peer sessions.", hint)
			}
			hasBody := cmd.Flags().Changed("body")
			hasFile := strings.TrimSpace(bodyFile) != ""
			if hasBody && hasFile {
				return rt.failValidation("Provide either --body or --body-file, not both.", hint)
			}
			resolvedBody := body
			if hasFile {
				raw, err := readSafeRegularFile(bodyFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --body-file: %v", err), hint)
				}
				resolvedBody = string(raw)
			}
			if err := validateTextInput(resolvedBody, "--body"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			extraPayload, err := parseJSONObjectOption(payloadJSON, "--payload-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.MailSendRequest{
				FromBotID:     strings.TrimSpace(fromBotID),
				FromSessionID: strings.TrimSpace(fromSessionID),
				To:            strings.TrimSpace(to),
				ItemID:        strings.TrimSpace(itemID),
				SessionID:     strings.TrimSpace(sessionID),
				NewSession:    newSession,
				Body:          resolvedBody,
				Kind:          kind,
				Payload:       extraPayload,
				ThreadID:      strings.TrimSpace(threadID),
				WorktreeID:    strings.TrimSpace(worktreeID),
				WakeTarget:    wake,
			}
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/mail/send", nil, hdrs, req)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).MailSend(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp))
		},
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

func newMailAskCmd(rt *cliRuntime) *cobra.Command {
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
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Ask a peer Bot a question with optional hot-path wait",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail ask --to '<bot_name>' --question '<question>' [--item '<wi_id>'] [--session '<sid>'] [--wait] [--timeout 180] [--dry-run]"
			if (strings.TrimSpace(to) == "" && strings.TrimSpace(sessionID) == "") || strings.TrimSpace(question) == "" {
				return rt.failValidation("--to (or --session) and --question are required.", hint)
			}
			if err := validateNoControlChars(to, "--to"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(question, "--question"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(itemID, "--item"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if cmd.Flags().Changed("timeout") && (timeoutSeconds <= 0 || timeoutSeconds > 3600) {
				return rt.failValidation("--timeout must be between 1 and 3600 seconds.", hint)
			}
			extraPayload, err := parseJSONObjectOption(payloadJSON, "--payload-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.MailAskRequest{
				FromBotID:     strings.TrimSpace(fromBotID),
				FromSessionID: strings.TrimSpace(fromSessionID),
				To:            strings.TrimSpace(to),
				ItemID:        strings.TrimSpace(itemID),
				SessionID:     strings.TrimSpace(sessionID),
				NewSession:    newSession,
				Question:      strings.TrimSpace(question),
				Wait:          wait,
				Payload:       extraPayload,
				ThreadID:      strings.TrimSpace(threadID),
				WorktreeID:    strings.TrimSpace(worktreeID),
			}
			if cmd.Flags().Changed("timeout") {
				tVal := timeoutSeconds
				req.TimeoutSeconds = &tVal
			}
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/mail/ask", nil, hdrs, req)
			}
			var timeout time.Duration
			if wait {
				waitWindow := defaultMailHotWaitSeconds
				if cmd.Flags().Changed("timeout") {
					waitWindow = timeoutSeconds
				}
				timeout = time.Duration(waitWindow*float64(time.Second)) + waitTimeoutBuffer
			}
			client, _, err := rt.v1ClientWithTimeout(cmd, hint, timeout)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).MailAsk(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			opts := resultOptions{}
			if !wait {
				opts.Guidance = "Question sent to peer Bot. End this turn to wait for event wakeup on reply."
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp), opts)
		},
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

func newMailInboxCmd(rt *cliRuntime) *cobra.Command {
	var (
		consume       bool
		markConsumed  bool
		includeQueued bool
		limit         int
		botID         string
		sessionID     string
	)
	cmd := &cobra.Command{
		Use:   "inbox",
		Short: "Read pending and queued mailbox messages for the active session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail inbox [--consume] [--include-queued=true|false] [--limit 50] [--fields <cols>]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			incQueued := includeQueued
			resp, err := client.MailInbox(cmd.Context(), &api.MailInboxRequest{
				BotID:         strings.TrimSpace(botID),
				SessionID:     strings.TrimSpace(sessionID),
				MarkConsumed:  consume || markConsumed,
				IncludeQueued: &incQueued,
				Limit:         limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp))
		},
	}
	cmd.Flags().BoolVar(&consume, "consume", false, "Atomically mark returned messages as consumed")
	cmd.Flags().BoolVar(&markConsumed, "mark-consumed", false, "Alias for --consume")
	cmd.Flags().BoolVar(&includeQueued, "include-queued", true, "Include messages currently queued for a busy session")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum messages to return (1-200)")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	return cmd
}

func newMailReplyCmd(rt *cliRuntime) *cobra.Command {
	var (
		toMsg          string
		body           string
		bodyFile       string
		payloadJSON    string
		fromBotID      string
		fromSessionID  string
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:   "reply [msg_id]",
		Short: "Reply to a mailbox message and resume the waiting peer",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello mail reply <msg_id> (--body '<answer>' | --body-file <path>) [--idempotency-key <k>] [--dry-run]"
			posID := ""
			if len(args) == 1 {
				posID = strings.TrimSpace(args[0])
			}
			flagID := strings.TrimSpace(toMsg)
			if posID != "" && flagID != "" && posID != flagID {
				return rt.failValidation("Specify either positional <msg_id> or --to-msg, not conflicting values.", hint)
			}
			resolvedMsgID := firstNonEmpty(posID, flagID)
			if err := validateResourceID(resolvedMsgID, "msg_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			hasBody := cmd.Flags().Changed("body")
			hasFile := strings.TrimSpace(bodyFile) != ""
			if hasBody && hasFile {
				return rt.failValidation("Provide either --body or --body-file, not both.", hint)
			}
			resolvedBody := body
			if hasFile {
				raw, err := readSafeRegularFile(bodyFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --body-file: %v", err), hint)
				}
				resolvedBody = string(raw)
			}
			if strings.TrimSpace(resolvedBody) == "" {
				return rt.failValidation("Either --body or --body-file is required.", hint)
			}
			if err := validateTextInput(resolvedBody, "--body"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			extraPayload, err := parseJSONObjectOption(payloadJSON, "--payload-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.MailReplyRequest{
				FromBotID:     strings.TrimSpace(fromBotID),
				FromSessionID: strings.TrimSpace(fromSessionID),
				ReplyToMsgID:  resolvedMsgID,
				Body:          resolvedBody,
				Payload:       extraPayload,
			}
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/mail/reply", nil, hdrs, req)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).MailReply(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, ensureSuccessOK(resp))
		},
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

func ensureSuccessOK(resp map[string]any) map[string]any {
	if resp == nil {
		return map[string]any{"ok": true}
	}
	if _, exists := resp["ok"]; !exists {
		out := make(map[string]any, len(resp)+1)
		for k, v := range resp {
			out[k] = v
		}
		out["ok"] = true
		return out
	}
	return resp
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func nestedMapString(m map[string]any, parentKey, childKey string) string {
	if m == nil {
		return ""
	}
	sub, ok := m[parentKey].(map[string]any)
	if !ok {
		return ""
	}
	return mapString(sub, childKey)
}
