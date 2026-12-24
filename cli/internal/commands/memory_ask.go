package commands

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var validMemoryScopes = []string{"bot", "project", "personal"}

func newMemoryCmd(rt *cliRuntime) *cobra.Command {
	memCmd := &cobra.Command{
		Use:   "memory",
		Short: "List, search, read, write, and delete scoped Ello memory topics",
	}
	memCmd.AddCommand(
		newMemoryListCmd(rt),
		newMemorySearchCmd(rt),
		newMemoryReadCmd(rt),
		newMemoryWriteCmd(rt),
		newMemoryDeleteCmd(rt),
	)
	return memCmd
}

func newMemoryListCmd(rt *cliRuntime) *cobra.Command {
	var (
		scope  string
		cursor string
		limit  int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List memory topics within a scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello memory list [--scope bot|project] [--limit 50] [--cursor <cursor>] --json"
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project, personal).", scope), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListMemory(cmd.Context(), &api.InternalMemoryListRequest{
				Scope:  scope,
				Cursor: cursor,
				Limit:  limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, it := range resp.Items {
				rows = append(rows, []string{it.Topic, it.Scope, it.Revision, firstNonEmpty(it.Description, "-")})
			}
			return rt.printer().WriteTable([]string{"TOPIC", "SCOPE", "REVISION", "DESCRIPTION"}, rows)
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum topics to return (1-200)")
	return cmd
}

func newMemoryDeleteCmd(rt *cliRuntime) *cobra.Command {
	var (
		topic            string
		expectedRevision string
		scope            string
	)
	cmd := &cobra.Command{
		Use:   "delete [topic]",
		Short: "Delete a memory topic within a scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory delete <topic> [--scope bot|project] [--expected-revision <rev>] --json"
			if len(args) == 1 && cmd.Flags().Changed("topic") {
				return rt.failValidation("Provide either positional topic or --topic, not both.", hint)
			}
			resolvedTopic := strings.TrimSpace(topic)
			if len(args) == 1 {
				resolvedTopic = strings.TrimSpace(args[0])
			}
			if resolvedTopic == "" {
				return rt.failValidation("Topic must not be empty.", hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project, personal).", scope), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.DeleteMemory(cmd.Context(), &api.InternalMemoryDeleteRequest{
				Topic:            resolvedTopic,
				ExpectedRevision: strings.TrimSpace(expectedRevision),
				Scope:            scope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"TOPIC", resp.Topic},
				{"SCOPE", resp.Scope},
				{"DELETED", fmt.Sprintf("%t", resp.Deleted)},
			})
		},
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Optional expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	return cmd
}

func newMemorySearchCmd(rt *cliRuntime) *cobra.Command {
	var (
		query string
		scope string
		limit int32
	)
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search memory entries within a scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory search --query '<keywords>' [--scope bot|project|personal] [--limit 10] --json"
			if len(args) == 1 && cmd.Flags().Changed("query") {
				return rt.failValidation("Provide either positional query or --query, not both.", hint)
			}
			resolvedQuery := strings.TrimSpace(query)
			if len(args) == 1 {
				resolvedQuery = strings.TrimSpace(args[0])
			}
			if resolvedQuery == "" {
				return rt.failValidation("Search query must not be empty.", hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project, personal).", scope), hint)
			}
			if limit < 1 || limit > 50 {
				return rt.failValidation("--limit must be between 1 and 50.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.SearchMemoryRaw(cmd.Context(), &api.MemorySearchRequest{
				Query: resolvedQuery,
				Scope: scope,
				Limit: limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return renderMemorySearchTable(rt, resp)
		},
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "Search keywords")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project|personal")
	cmd.Flags().Int32Var(&limit, "limit", 10, "Maximum results to return (1-50)")
	return cmd
}

func renderMemorySearchTable(rt *cliRuntime, resp map[string]any) error {
	rawItems, _ := resp["items"].([]any)
	rows := make([][]string, 0, len(rawItems))
	for _, entry := range rawItems {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		topic := mapStringField(item, "topic")
		itemScope := mapStringField(item, "scope")
		rev := mapStringField(item, "revision")
		summary := formatMemorySearchSummary(item)
		rows = append(rows, []string{topic, itemScope, rev, summary})
	}
	return rt.printer().WriteTable([]string{"TOPIC", "SCOPE", "REVISION", "SNIPPET"}, rows)
}

func formatMemorySearchSummary(item map[string]any) string {
	snippet := firstNonEmpty(
		mapStringField(item, "snippet"),
		mapStringField(item, "excerpt"),
		mapStringField(item, "match_snippet"),
		mapStringField(item, "content"),
		mapStringField(item, "body"),
	)
	desc := mapStringField(item, "description")
	summary := snippet
	if desc != "" && snippet != "" && !strings.EqualFold(desc, snippet) {
		summary = desc + " | " + snippet
	} else if summary == "" {
		summary = desc
	}
	if summary == "" {
		return "-"
	}
	return strings.Join(strings.Fields(summary), " ")
}

func mapStringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return strings.TrimSpace(s)
}

func newMemoryReadCmd(rt *cliRuntime) *cobra.Command {
	var (
		topic string
		scope string
	)
	cmd := &cobra.Command{
		Use:   "read [topic]",
		Short: "Read a memory topic and its revision",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory read <topic> [--scope bot|project|personal] --json (or --topic '<topic>')"
			if len(args) == 1 && cmd.Flags().Changed("topic") {
				return rt.failValidation("Provide either positional topic or --topic, not both.", hint)
			}
			resolvedTopic := strings.TrimSpace(topic)
			if len(args) == 1 {
				resolvedTopic = strings.TrimSpace(args[0])
			}
			if resolvedTopic == "" {
				return rt.failValidation("Topic must not be empty.", hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project, personal).", scope), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ReadMemory(cmd.Context(), &api.InternalMemoryReadRequest{
				Topic: resolvedTopic,
				Scope: scope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"TOPIC", resp.Topic},
				{"SCOPE", resp.Scope},
				{"REVISION", resp.Data["revision"]},
				{"CONTENT", firstNonEmpty(resp.Data["body"], resp.Data["content"])},
			})
		},
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project|personal")
	return cmd
}

func newMemoryWriteCmd(rt *cliRuntime) *cobra.Command {
	var (
		topic            string
		content          string
		contentFile      string
		fromStdin        bool
		expectedRevision string
		scope            string
	)
	cmd := &cobra.Command{
		Use:   "write [topic]",
		Short: "Write or update a memory topic (auto-retrying revision when --expected-revision is omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory write --topic '<topic>' (--content '<md>' | --content-file <path> | --stdin) [--expected-revision '<rev>'] [--scope bot|project] --json"
			if len(args) == 1 && cmd.Flags().Changed("topic") {
				return rt.failValidation("Provide either positional topic or --topic, not both.", hint)
			}
			resolvedTopic := strings.TrimSpace(topic)
			if len(args) == 1 {
				resolvedTopic = strings.TrimSpace(args[0])
			}
			if resolvedTopic == "" {
				return rt.failValidation("--topic is required.", hint)
			}
			sources := 0
			if cmd.Flags().Changed("content") {
				sources++
			}
			if strings.TrimSpace(contentFile) != "" {
				sources++
			}
			if fromStdin {
				sources++
			}
			if sources > 1 {
				return rt.failValidation("Provide at most one of --content, --content-file, or --stdin.", hint)
			}
			resolvedContent := content
			switch {
			case strings.TrimSpace(contentFile) != "":
				raw, err := readSafeRegularFile(contentFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --content-file: %v", err), hint)
				}
				resolvedContent = string(raw)
			case fromStdin:
				raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxLocalFileBytes+1))
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --stdin: %v", err), hint)
				}
				if int64(len(raw)) > maxLocalFileBytes {
					return rt.failValidation(fmt.Sprintf("stdin content exceeds %d byte limit.", maxLocalFileBytes), hint)
				}
				resolvedContent = string(raw)
			}
			if resolvedContent == "" {
				return rt.failValidation("--content (or --content-file / --stdin) is required.", hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project, personal).", scope), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WriteMemory(cmd.Context(), &api.InternalMemoryWriteRequest{
				Topic:            resolvedTopic,
				Content:          resolvedContent,
				ExpectedRevision: strings.TrimSpace(expectedRevision),
				Scope:            scope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"TOPIC", resp.Topic},
				{"SCOPE", resp.Scope},
				{"REVISION", resp.Data["revision"]},
			})
		},
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Target memory topic name")
	cmd.Flags().StringVarP(&content, "content", "c", "", "Markdown content to write")
	cmd.Flags().StringVar(&contentFile, "content-file", "", "Path to a local file containing Markdown content")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "Read Markdown content from standard input")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project|personal")
	return cmd
}

type askCmdOpts struct {
	itemID          string
	question        string
	options         []string
	recommended     string
	note            string
	multi           bool
	wait            bool
	timeoutSeconds  float64
	cancelOnTimeout bool
}

func newAskCmd(rt *cliRuntime) *cobra.Command {
	opts := &askCmdOpts{timeoutSeconds: 300}
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Send a structured Needs you question bound to a work item or list existing asks",
		Long: "Send a structured Needs you decision question on an existing work item (--item) or auto-create one.\n\n" +
			"By default the command returns immediately with status=\"pending\", work_item_id, comment_id, and inbox_item_id.\n" +
			"Pass --multi with at least 2 --option flags to allow multiple selections.\n" +
			"Pass --wait to block until the owner answers the question with real-time inline wakeup (default timeout: 300s).\n" +
			"Omit --option to ask an open-ended free-text/attachment question.\n" +
			"Note: --timeout and --cancel-on-timeout ONLY take effect when combined with --wait.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAskCmd(cmd, rt, opts)
		},
	}
	cmd.Flags().StringVar(&opts.itemID, "item", "", "Target work item ID (auto-creates a work item when omitted)")
	cmd.Flags().StringVarP(&opts.question, "question", "q", "", "Question to present to the user")
	cmd.Flags().StringArrayVar(&opts.options, "option", nil, "Candidate choice option, optionally 'label | description' (repeatable)")
	cmd.Flags().StringVar(&opts.recommended, "recommended", "", "Recommended option label or 1-based option number")
	cmd.Flags().StringVar(&opts.note, "note", "", "Additional background context note")
	cmd.Flags().BoolVar(&opts.multi, "multi", false, "Allow selecting multiple options (requires at least 2 --option values)")
	cmd.Flags().BoolVar(&opts.wait, "wait", false, "Wait for user resolution with real-time inline wakeup")
	cmd.Flags().Float64Var(&opts.timeoutSeconds, "timeout", 300, "Wait timeout in seconds (1-3600); only takes effect when --wait is set")
	cmd.Flags().BoolVar(&opts.cancelOnTimeout, "cancel-on-timeout", false, "Automatically cancel the pending ask card if --wait times out (only takes effect when --wait is set)")
	cmd.AddCommand(newAskListCmd(rt), newAskCancelCmd(rt))
	return cmd
}

func newAskCancelCmd(rt *cliRuntime) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "cancel <inbox_item_id>",
		Short: "Cancel a pending Needs you ask card created by the caller Bot",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello ask cancel <inbox_item_id> [--reason '...'] [--json|--text]"
			inboxID := strings.TrimSpace(args[0])
			if inboxID == "" {
				return rt.failValidation("inbox_item_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalCancelAsk(cmd.Context(), &api.InternalCancelAskRequest{
				InboxItemId: inboxID,
				Reason:      strings.TrimSpace(reason),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			pairs := [][2]string{
				{"INBOX_ITEM_ID", resp.InboxItemId},
				{"STATE", resp.State},
			}
			if resp.WorkItemId != "" {
				pairs = append(pairs, [2]string{"WORK_ITEM_ID", resp.WorkItemId})
			}
			if resp.Reason != "" {
				pairs = append(pairs, [2]string{"REASON", resp.Reason})
			}
			return rt.printer().WriteKV(pairs)
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Optional cancellation reason")
	return cmd
}

func newAskListCmd(rt *cliRuntime) *cobra.Command {
	var (
		state  string
		limit  int32
		cursor string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List pending, resolved, approved, rejected, cancelled, ignored, superseded, expired, or all choice ask cards in scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello ask list [--state pending|resolved|approved|rejected|cancelled|ignored|superseded|expired|all] [--cursor <cursor>] [--limit 50] [--json|--text]"
			normState := strings.ToLower(strings.TrimSpace(state))
			if normState == "" {
				normState = "pending"
			}
			switch normState {
			case "pending", "resolved", "approved", "rejected", "cancelled", "ignored", "superseded", "expired", "all":
			default:
				return rt.failValidation(fmt.Sprintf("Invalid --state %q (allowed: pending, resolved, approved, rejected, cancelled, ignored, superseded, expired, all).", state), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalListAsks(cmd.Context(), &api.InternalListAsksRequest{
				State:  normState,
				Limit:  limit,
				Cursor: cursor,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				items := resp.Items
				if items == nil {
					items = []api.InternalAskItemView{}
				}
				return rt.writeJSONOK(struct {
					Items      []api.InternalAskItemView `json:"items"`
					NextCursor string                    `json:"next_cursor,omitempty"`
					HasMore    bool                      `json:"has_more"`
				}{
					Items:      items,
					NextCursor: resp.NextCursor,
					HasMore:    resp.HasMore,
				})
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, it := range resp.Items {
				wiID := it.WorkItemId
				if wiID == "" {
					wiID = "-"
				}
				choice := it.Choice
				if choice == "" {
					choice = firstNonEmpty(it.ReplyText, "-")
				}
				rec := it.Recommended
				if rec == "" {
					rec = "-"
				}
				rows = append(rows, []string{it.InboxItemId, wiID, it.State, rec, choice, it.Question})
			}
			return rt.printer().WriteTable([]string{"INBOX_ITEM_ID", "WORK_ITEM_ID", "STATE", "RECOMMENDED", "CHOICE", "QUESTION"}, rows)
		},
	}
	cmd.Flags().StringVar(&state, "state", "pending", "Filter by ask state: pending|resolved|approved|rejected|cancelled|ignored|superseded|expired|all")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum ask items to return (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	return cmd
}

// askWaitTimeoutBuffer provides generous headroom above the server-side ask
// wait deadline so ReacquireSlot can wait for a concurrency slot to free up
// and still return HTTP 200 status="timeout" without client transport timeout.
const askWaitTimeoutBuffer = 120 * time.Second

func runAskCmd(cmd *cobra.Command, rt *cliRuntime, opts *askCmdOpts) error {
	const hint = "ello ask [--item <item_id>] --question '<question>' [--option '<A>' --option '<B>'] [--multi] [--recommended '<A|1>'] [--wait] [--timeout 300] [--cancel-on-timeout] --json"
	timeoutChanged := cmd.Flags().Changed("timeout")
	if err := validateAskOpts(opts, timeoutChanged); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	req := &api.AskUserRequest{
		ItemId:          strings.TrimSpace(opts.itemID),
		Question:        strings.TrimSpace(opts.question),
		Options:         opts.options,
		Recommended:     strings.TrimSpace(opts.recommended),
		Note:            opts.note,
		MultiSelect:     opts.multi,
		Wait:            opts.wait,
		CancelOnTimeout: opts.cancelOnTimeout,
	}
	if opts.wait {
		// Always transmit an explicit positive timeout_seconds whenever --wait
		// is enabled so the server enforces the same deadline as waitCap
		// instead of waiting indefinitely until the client transport times out.
		waitCap := 300.0
		if timeoutChanged {
			waitCap = opts.timeoutSeconds
		}
		req.TimeoutSeconds = waitCap
		client = client.WithTimeout(time.Duration(waitCap*float64(time.Second)) + askWaitTimeoutBuffer)
	} else if timeoutChanged {
		req.TimeoutSeconds = opts.timeoutSeconds
	}
	resp, err := client.AskUserRaw(cmd.Context(), req)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.writeJSONOK(resp)
	}
	pairs := [][2]string{
		{"WORK_ITEM_ID", mapString(resp, "work_item_id")},
		{"COMMENT_ID", mapString(resp, "comment_id")},
		{"INBOX_ITEM_ID", mapString(resp, "inbox_item_id")},
		{"STATUS", mapString(resp, "status")},
	}
	if cancelled, ok := resp["cancelled"].(bool); ok && cancelled {
		pairs = append(pairs, [2]string{"CANCELLED", "true"})
	}
	if choice := mapString(resp, "choice"); choice != "" {
		pairs = append(pairs, [2]string{"CHOICE", choice})
	}
	if reply := mapString(resp, "reply_text"); reply != "" {
		pairs = append(pairs, [2]string{"REPLY_TEXT", reply})
	}
	return rt.printer().WriteKV(pairs)
}

func matchesAskRecommended(rec string, options []string) bool {
	trimmedRec := strings.TrimSpace(rec)
	for i, raw := range options {
		trimmedOpt := strings.TrimSpace(raw)
		label := trimmedOpt
		if left, _, ok := strings.Cut(trimmedOpt, " | "); ok && strings.TrimSpace(left) != "" {
			label = strings.TrimSpace(left)
		}
		if trimmedRec == trimmedOpt ||
			trimmedRec == label ||
			trimmedRec == fmt.Sprintf("%d", i+1) ||
			trimmedRec == fmt.Sprintf("opt_%d", i+1) {
			return true
		}
	}
	return false
}

func validateAskOpts(opts *askCmdOpts, timeoutChanged bool) error {
	if strings.TrimSpace(opts.question) == "" {
		return fmt.Errorf("--question is required")
	}
	if len(opts.options) > 0 {
		if len(opts.options) < 2 {
			return fmt.Errorf("at least 2 --option values are required when --option is specified")
		}
		seen := make(map[string]struct{}, len(opts.options))
		for _, raw := range opts.options {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return fmt.Errorf("--option must not contain empty labels")
			}
			label := trimmed
			if left, _, ok := strings.Cut(trimmed, " | "); ok {
				label = strings.TrimSpace(left)
			}
			if label == "" {
				return fmt.Errorf("--option label must not be empty")
			}
			norm := strings.ToLower(label)
			if _, dup := seen[norm]; dup {
				return fmt.Errorf("duplicate --option label %q", label)
			}
			seen[norm] = struct{}{}
		}
	}
	if opts.multi && len(opts.options) < 2 {
		return fmt.Errorf("--multi requires at least 2 --option values")
	}
	if strings.TrimSpace(opts.recommended) != "" {
		if len(opts.options) == 0 {
			return fmt.Errorf("--recommended cannot be specified when no --option values are provided")
		}
		if !matchesAskRecommended(opts.recommended, opts.options) {
			return fmt.Errorf("--recommended must match one of the provided --option values or its 1-based index")
		}
	}
	if timeoutChanged && (opts.timeoutSeconds <= 0 || opts.timeoutSeconds > 3600) {
		return fmt.Errorf("--timeout must be between 1 and 3600 seconds")
	}
	return nil
}
