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
		itemID      string
		sessionID   string
		newSession  bool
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
		Short: "Send a point-to-point mailbox message to a peer Bot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail send --to 'bot:<name>' --body '<message>' [--kind status|broadcast|handoff|task|question] [--item '<wi_id>'] [--session '<sid>'] [--new-session] --json"
			if strings.TrimSpace(to) == "" && strings.TrimSpace(sessionID) == "" {
				return rt.failValidation("--to or --session is required.", hint)
			}
			if !slices.Contains(validMailKinds, kind) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q (allowed: status|broadcast|handoff|task|question).", kind), hint)
			}
			if kind == "status" && newSession {
				return rt.failValidation("Cannot combine --kind status with --new-session; status updates never wake or open peer sessions.", hint)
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
				ItemID:     strings.TrimSpace(itemID),
				SessionID:  strings.TrimSpace(sessionID),
				NewSession: newSession,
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
			return renderMailSendResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "Target Bot name, bot:<name>, bot_id, or session_id")
	cmd.Flags().StringVar(&itemID, "item", "", "Optional WorkItem ID (routes to item session, or logs status comment without waking)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Optional explicit target session ID")
	cmd.Flags().BoolVar(&newSession, "new-session", false, "Open a fresh target session on the peer Bot (forbidden with --kind status)")
	cmd.Flags().StringVar(&body, "body", "", "Message body text")
	cmd.Flags().StringVar(&kind, "kind", "status", "Message kind: status|broadcast|handoff|task|question")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object metadata payload")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	cmd.Flags().StringVar(&threadID, "thread-id", "", "Optional discussion thread ID")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree scope")
	cmd.Flags().BoolVar(&wake, "wake", true, "Schedule wake-up of target session")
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
		swarmID        string
		threadID       string
		worktreeID     string
	)
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Ask a peer Bot a question with optional hot-path wait and instant early exit",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail ask --to 'bot:<name>' --question '<question>' [--item '<wi_id>'] [--session '<sid>'] [--new-session] [--wait] [--timeout 180] --json"
			if (strings.TrimSpace(to) == "" && strings.TrimSpace(sessionID) == "") || strings.TrimSpace(question) == "" {
				return rt.failValidation("--to (or --session) and --question are required.", hint)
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
				ItemID:     strings.TrimSpace(itemID),
				SessionID:  strings.TrimSpace(sessionID),
				NewSession: newSession,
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
			return renderMailAskResult(rt, resp)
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
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	cmd.Flags().StringVar(&threadID, "thread-id", "", "Optional discussion thread ID")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree scope")
	return cmd
}

func newMailInboxCmd(rt *cliRuntime) *cobra.Command {
	var (
		swarmID       string
		consume       bool
		markConsumed  bool
		includeQueued bool
		limit         int
	)
	cmd := &cobra.Command{
		Use:   "inbox",
		Short: "Read pending and queued mailbox messages for the current Bot session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello mail inbox [--swarm-id '<id>'] [--consume|--mark-consumed] [--include-queued=true|false] [--limit 50] --json"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			incQueued := includeQueued
			resp, err := client.MailInbox(cmd.Context(), &api.MailInboxRequest{
				SwarmID:       strings.TrimSpace(swarmID),
				MarkConsumed:  consume || markConsumed,
				IncludeQueued: &incQueued,
				Limit:         limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMailInboxResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID filter")
	cmd.Flags().BoolVar(&consume, "consume", false, "Atomically mark returned messages as consumed")
	cmd.Flags().BoolVar(&markConsumed, "mark-consumed", false, "Atomically mark returned messages as consumed (alias for --consume)")
	cmd.Flags().BoolVar(&includeQueued, "include-queued", true, "Include messages currently queued for a busy session")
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
			return renderMailReplyResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&toMsg, "to-msg", "", "Original message ID to reply to (bmsg_...)")
	cmd.Flags().StringVar(&body, "body", "", "Reply text")
	cmd.Flags().StringVar(&payloadJSON, "payload-json", "", "Optional JSON object payload")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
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

func renderMailSendResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 10)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	msgID := firstNonEmpty(mapString(resp, "message_id"), nestedMapString(resp, "message", "id"))
	if msgID != "" {
		pairs = append(pairs, [2]string{"MESSAGE_ID", msgID})
	}
	if swarmID := nestedMapString(resp, "message", "swarm_id"); swarmID != "" {
		pairs = append(pairs, [2]string{"SWARM_ID", swarmID})
	}
	status := firstNonEmpty(mapString(resp, "status"), nestedMapString(resp, "message", "status"))
	if status != "" {
		pairs = append(pairs, [2]string{"STATUS", status})
	}
	appendKVIfPresent(&pairs, "DELIVERY_DISPOSITION", resp["delivery_disposition"])
	if v, ok := resp["recorded"].(bool); ok {
		pairs = append(pairs, [2]string{"RECORDED", fmt.Sprint(v)})
	}
	if v, ok := resp["delivered"].(bool); ok {
		pairs = append(pairs, [2]string{"DELIVERED", fmt.Sprint(v)})
	}
	appendKVIfPresent(&pairs, "WORK_ITEM_ID", resp["work_item_id"])
	appendKVIfPresent(&pairs, "COMMENT_ID", resp["comment_id"])
	appendKVIfPresent(&pairs, "USAGE_HINT", resp["usage_hint"])
	if v, ok := resp["created_session"].(bool); ok {
		pairs = append(pairs, [2]string{"CREATED_SESSION", fmt.Sprint(v)})
	}
	appendKVIfPresent(&pairs, "RESOLVED_TO_SESSION_ID", resp["resolved_to_session_id"])
	appendKVIfPresent(&pairs, "ROUTING_NOTE", resp["routing_note"])
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderMailAskResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 12)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	msgID := firstNonEmpty(mapString(resp, "message_id"), nestedMapString(resp, "message", "id"))
	if msgID != "" {
		pairs = append(pairs, [2]string{"MESSAGE_ID", msgID})
	}
	appendKVIfPresent(&pairs, "STATUS", resp["status"])
	appendKVIfPresent(&pairs, "WAKE_MODE", resp["wake_mode"])
	appendKVIfPresent(&pairs, "USAGE_HINT", resp["usage_hint"])
	if replyBody := firstNonEmpty(mapString(resp, "reply_body"), nestedReplyBody(resp)); replyBody != "" {
		pairs = append(pairs, [2]string{"REPLY_BODY", replyBody})
	}
	appendKVIfPresent(&pairs, "TARGET_STATE", resp["target_state"])
	appendKVIfPresent(&pairs, "TARGET_ACTIVE_RUN_ID", resp["target_active_run_id"])
	appendKVIfPresent(&pairs, "TARGET_RUN_STATUS", resp["target_run_status"])
	appendKVIfPresent(&pairs, "TARGET_LAST_SUMMARY", resp["target_last_summary"])
	if cnt := mapInt(resp, "target_pending_approval_count"); cnt > 0 {
		pairs = append(pairs, [2]string{"TARGET_PENDING_APPROVAL_COUNT", fmt.Sprintf("%d", cnt)})
	}
	if summary := formatPendingApprovalsSummary(resp["target_pending_approvals"]); summary != "" {
		pairs = append(pairs, [2]string{"TARGET_PENDING_APPROVALS", summary})
	}
	appendKVIfPresent(&pairs, "TARGET_LAST_ACTIVITY_AT", resp["target_last_activity_at"])
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderMailInboxResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	rawItems, _ := resp["items"].([]any)
	if len(rawItems) == 0 {
		pairs := [][2]string{
			{"OK", fmt.Sprint(resp["ok"])},
			{"COUNT", "0"},
		}
		return p.WriteKV(pairs)
	}
	headers := []string{"MESSAGE_ID", "KIND", "DELIVERY_STATE", "FROM_BOT_ID", "SWARM_ID", "BODY"}
	rows := make([][]string, 0, len(rawItems))
	for _, entry := range rawItems {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		body := ""
		if payload, ok := item["payload"].(map[string]any); ok {
			body = firstNonEmpty(mapString(payload, "body"), mapString(payload, "question"), mapString(payload, "title"))
		}
		state := firstNonEmpty(mapString(item, "delivery_state"), mapString(item, "status"), "-")
		if reason := mapString(item, "queued_reason"); reason != "" {
			state = fmt.Sprintf("%s (%s)", state, reason)
		}
		rows = append(rows, []string{
			firstNonEmpty(mapString(item, "id"), "-"),
			firstNonEmpty(mapString(item, "kind"), "-"),
			state,
			firstNonEmpty(mapString(item, "from_bot_id"), "-"),
			firstNonEmpty(mapString(item, "swarm_id"), "-"),
			body,
		})
	}
	if len(rows) == 0 {
		return p.WriteKV([][2]string{{"OK", fmt.Sprint(resp["ok"])}, {"COUNT", "0"}})
	}
	return p.WriteTable(headers, rows)
}

func renderMailReplyResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 8)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "MESSAGE_ID", firstNonEmpty(mapString(resp, "message_id"), nestedMapString(resp, "message", "id")))
	appendKVIfPresent(&pairs, "REPLY_TO_MSG_ID", firstNonEmpty(mapString(resp, "reply_to_msg_id"), nestedMapString(resp, "message", "reply_to_msg_id")))
	appendKVIfPresent(&pairs, "SWARM_ID", nestedMapString(resp, "message", "swarm_id"))
	appendKVIfPresent(&pairs, "STATUS", firstNonEmpty(mapString(resp, "status"), nestedMapString(resp, "message", "status")))
	appendKVIfPresent(&pairs, "WOKE_SESSION_ID", resp["woke_session_id"])
	appendKVIfPresent(&pairs, "WOKE_RUN_ID", resp["woke_run_id"])
	appendKVIfPresent(&pairs, "DELIVERY_DISPOSITION", resp["delivery_disposition"])
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func appendKVIfPresent(pairs *[][2]string, key string, val any) {
	if val == nil {
		return
	}
	if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
		return
	}
	*pairs = append(*pairs, [2]string{key, fmt.Sprint(val)})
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

func nestedReplyBody(resp map[string]any) string {
	replyMap, ok := resp["reply"].(map[string]any)
	if !ok {
		return ""
	}
	if payload, ok := replyMap["payload"].(map[string]any); ok {
		if b := mapString(payload, "body"); b != "" {
			return b
		}
	}
	return mapString(replyMap, "id")
}

func mapInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return 0
	}
}

func formatPendingApprovalsSummary(raw any) string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	parts := make([]string, 0, min(len(items), 3))
	for i, it := range items {
		if i >= 3 {
			parts = append(parts, fmt.Sprintf("+%d more", len(items)-3))
			break
		}
		obj, ok := it.(map[string]any)
		if !ok {
			continue
		}
		kind := mapString(obj, "kind")
		title := mapString(obj, "title")
		summary := mapString(obj, "summary")
		id := mapString(obj, "id")
		var base string
		switch {
		case kind != "" && title != "":
			base = fmt.Sprintf("%s: %s", kind, title)
		case title != "":
			base = title
		case kind != "":
			base = kind
		default:
			base = id
		}
		if summary != "" && !strings.EqualFold(summary, title) {
			if base != "" {
				base = fmt.Sprintf("%s - %s", base, summary)
			} else {
				base = summary
			}
		}
		if base != "" {
			parts = append(parts, base)
		}
	}
	return strings.Join(parts, "; ")
}
