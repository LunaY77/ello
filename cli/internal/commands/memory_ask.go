package commands

import (
	"fmt"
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
		Short: "Search, read, and write scoped Ello memory topics",
	}
	memCmd.AddCommand(
		newMemorySearchCmd(rt),
		newMemoryReadCmd(rt),
		newMemoryWriteCmd(rt),
	)
	return memCmd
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
				return rt.printer().WriteJSON(resp)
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
			const hint = "ello memory read --topic '<topic>' [--scope bot|project|personal] --json"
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
				return rt.printer().WriteJSON(resp)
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
		expectedRevision string
		scope            string
	)
	cmd := &cobra.Command{
		Use:   "write",
		Short: "Write or update a memory topic with optional optimistic locking",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello memory write --topic '<topic>' --content '<markdown>' [--expected-revision '<rev>'] [--scope bot|project|personal] --json"
			if strings.TrimSpace(topic) == "" {
				return rt.failValidation("--topic is required.", hint)
			}
			if content == "" {
				return rt.failValidation("--content is required.", hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project, personal).", scope), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WriteMemory(cmd.Context(), &api.InternalMemoryWriteRequest{
				Topic:            strings.TrimSpace(topic),
				Content:          content,
				ExpectedRevision: strings.TrimSpace(expectedRevision),
				Scope:            scope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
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
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project|personal")
	return cmd
}

type askCmdOpts struct {
	question       string
	options        []string
	recommended    string
	note           string
	wait           bool
	timeoutSeconds float64
}

func newAskCmd(rt *cliRuntime) *cobra.Command {
	opts := &askCmdOpts{timeoutSeconds: 300}
	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Send a structured decision question to the owner inbox or list existing asks",
		Long: "Send a structured decision question card to the owner's Inbox.\n\n" +
			"By default the command returns immediately with status=\"pending\" and the created inbox_item_id.\n" +
			"Pass --wait to block until the owner resolves the card with real-time inline wakeup.\n" +
			"Note: --timeout ONLY takes effect when combined with --wait; without --wait it has no effect.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAskCmd(cmd, rt, opts)
		},
	}
	cmd.Flags().StringVarP(&opts.question, "question", "q", "", "Question to present to the user")
	cmd.Flags().StringArrayVar(&opts.options, "option", nil, "Candidate choice option (repeatable)")
	cmd.Flags().StringVar(&opts.recommended, "recommended", "", "Recommended option matching one of --option")
	cmd.Flags().StringVar(&opts.note, "note", "", "Additional context note")
	cmd.Flags().BoolVar(&opts.wait, "wait", false, "Wait for user resolution with real-time inline wakeup")
	cmd.Flags().Float64Var(&opts.timeoutSeconds, "timeout", 300, "Wait timeout in seconds (1-3600); only takes effect when --wait is set")
	cmd.AddCommand(newAskListCmd(rt))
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
		Short: "List pending or all choice ask cards in the active session/Bot scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello ask list [--state pending|all] [--limit 50] [--json|--text]"
			normState := strings.ToLower(strings.TrimSpace(state))
			if normState == "" {
				normState = "pending"
			}
			if normState != "pending" && normState != "all" {
				return rt.failValidation(fmt.Sprintf("Invalid --state %q (allowed: pending, all).", state), hint)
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
				return rt.printer().WriteJSON(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, it := range resp.Items {
				choice := it.Choice
				if choice == "" {
					choice = "-"
				}
				rec := it.Recommended
				if rec == "" {
					rec = "-"
				}
				rows = append(rows, []string{it.InboxItemId, it.State, rec, choice, it.Question})
			}
			return rt.printer().WriteTable([]string{"INBOX_ITEM_ID", "STATE", "RECOMMENDED", "CHOICE", "QUESTION"}, rows)
		},
	}
	cmd.Flags().StringVar(&state, "state", "pending", "Filter by ask state: pending|all")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum ask items to return (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	return cmd
}

func runAskCmd(cmd *cobra.Command, rt *cliRuntime, opts *askCmdOpts) error {
	const hint = "ello ask --question '<question>' [--option '<A>' --option '<B>'] [--recommended '<A>'] [--wait] [--timeout 300] --json"
	timeoutChanged := cmd.Flags().Changed("timeout")
	if err := validateAskOpts(opts, timeoutChanged); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	req := &api.AskUserRequest{
		Question:    strings.TrimSpace(opts.question),
		Options:     opts.options,
		Recommended: opts.recommended,
		Note:        opts.note,
		Wait:        opts.wait,
	}
	if timeoutChanged {
		req.TimeoutSeconds = opts.timeoutSeconds
	}
	if opts.wait {
		waitCap := 300.0
		if timeoutChanged {
			waitCap = opts.timeoutSeconds
		}
		client = client.WithTimeout(time.Duration(waitCap*float64(time.Second)) + waitTimeoutBuffer)
	}
	resp, err := client.AskUser(cmd.Context(), req)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	return rt.printer().WriteKV([][2]string{
		{"INBOX_ITEM_ID", resp.InboxItemId},
		{"STATUS", resp.Status},
		{"CHOICE", resp.Choice},
	})
}

func validateAskOpts(opts *askCmdOpts, timeoutChanged bool) error {
	if strings.TrimSpace(opts.question) == "" {
		return fmt.Errorf("--question is required")
	}
	if opts.recommended != "" && len(opts.options) > 0 && !slices.Contains(opts.options, opts.recommended) {
		return fmt.Errorf("--recommended must match one of the provided --option values")
	}
	if timeoutChanged && (opts.timeoutSeconds <= 0 || opts.timeoutSeconds > 3600) {
		return fmt.Errorf("--timeout must be between 1 and 3600 seconds")
	}
	return nil
}
