package commands

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
)

var validMemoryScopes = []string{"bot", "project"}

func newMemoryCmd(rt *cliRuntime) *cobra.Command {
	memCmd := &cobra.Command{
		Use:   "memory",
		Short: "List, search, read, write, and delete bot or project memory topics",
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

func resolveMemoryScopeTarget(
	cmd *cobra.Command,
	rt *cliRuntime,
	client *api.Client,
	caller *callerContext,
	scope, botRef, projectRef, cmdPrefix, hint string,
) (botID, projectID string, err error) {
	if scope == "bot" {
		target := strings.TrimSpace(botRef)
		if target == "" && caller != nil && caller.IsAgentRun {
			if err := rt.resolveCallerIdentity(cmd.Context(), client, caller); err != nil {
				return "", "", rt.failAPI(err, hint)
			}
			target = caller.BotID
		}
		if target == "" {
			return "", "", rt.failValidation("--bot <name|id> is required for --scope bot outside an active Agent Run.", hint)
		}
		resolved, err := resolveSessionFilterBotID(cmd.Context(), client, rt, target, "--bot", hint)
		if err != nil {
			return "", "", err
		}
		return resolved, "", nil
	}
	resolvedPID, err := resolveProjectID3Tier(cmd, rt, client, caller, projectRef, cmdPrefix, hint)
	if err != nil {
		return "", "", err
	}
	return "", resolvedPID, nil
}

func newMemoryListCmd(rt *cliRuntime) *cobra.Command {
	var (
		scope      string
		botRef     string
		projectRef string
		cursor     string
		limit      int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List memory topics within bot or project scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello memory list [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--limit 50] [--cursor <c>] [--fields <cols>]"
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project).", scope), hint)
			}
			if err := validateOptionalResourceID(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory list", hint)
			if err != nil {
				return err
			}
			var (
				payload    any
				nextCursor string
			)
			if scope == "bot" {
				resp, lErr := client.ListBotMemory(cmd.Context(), &api.ListBotMemoryRequest{
					BotId:  botID,
					Cursor: strings.TrimSpace(cursor),
					Limit:  limit,
				})
				if lErr != nil {
					return rt.failAPI(lErr, hint)
				}
				if resp.Items == nil {
					resp.Items = []api.MemoryTopicItem{}
				}
				payload = resp
				nextCursor = resp.NextCursor
			} else {
				resp, lErr := client.ListProjectMemory(cmd.Context(), &api.ListProjectMemoryRequest{
					ProjectId: projectID,
					Cursor:    strings.TrimSpace(cursor),
					Limit:     limit,
				})
				if lErr != nil {
					return rt.failAPI(lErr, hint)
				}
				if resp.Items == nil {
					resp.Items = []api.MemoryTopicItem{}
				}
				payload = resp
				nextCursor = resp.NextCursor
			}
			nextCmd := ""
			if nextCursor != "" {
				nextCmd = fmt.Sprintf("ello memory list --scope %s --limit %d --cursor %s", scope, limit, nextCursor)
			}
			return rt.writeResult(cmd, payload, resultOptions{
				NextCursor:  nextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum topics to return (1-200)")
	return cmd
}

func newMemorySearchCmd(rt *cliRuntime) *cobra.Command {
	var (
		query      string
		scope      string
		botRef     string
		projectRef string
		limit      int32
	)
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search memory entries within bot or project scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory search <query> [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--limit 10] [--fields <cols>]"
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
			if err := validateNoControlChars(resolvedQuery, "query"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project).", scope), hint)
			}
			if err := validateOptionalResourceID(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if limit < 1 || limit > 50 {
				return rt.failValidation("--limit must be between 1 and 50.", hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			req := &api.PublicMemorySearchRequest{
				Query: resolvedQuery,
				Scope: scope,
				Limit: limit,
			}
			if !caller.IsAgentRun {
				botID, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory search", hint)
				if rErr != nil {
					return rErr
				}
				req.BotId = botID
				req.ProjectId = projectID
			} else if scope == "project" && strings.TrimSpace(projectRef) != "" {
				_, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, "project", "", projectRef, "ello memory search", hint)
				if rErr != nil {
					return rErr
				}
				req.ProjectId = projectID
			}
			resp, err := client.SearchPublicMemoryRaw(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "Search keywords")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	cmd.Flags().Int32Var(&limit, "limit", 10, "Maximum results to return (1-50)")
	return cmd
}

func newMemoryReadCmd(rt *cliRuntime) *cobra.Command {
	var (
		topic      string
		scope      string
		botRef     string
		projectRef string
	)
	cmd := &cobra.Command{
		Use:   "read [topic]",
		Short: "Read a memory topic and its revision",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory read <topic> [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--fields <cols>]"
			if len(args) == 1 && cmd.Flags().Changed("topic") {
				return rt.failValidation("Provide either positional topic or --topic, not both.", hint)
			}
			resolvedTopic := strings.TrimSpace(topic)
			if len(args) == 1 {
				resolvedTopic = strings.TrimSpace(args[0])
			}
			if err := validateResourceID(resolvedTopic, "topic"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project).", scope), hint)
			}
			if err := validateOptionalResourceID(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory read", hint)
			if err != nil {
				return err
			}
			var resp *api.MemoryTopicDetail
			if scope == "bot" {
				resp, err = client.GetBotMemoryTopic(cmd.Context(), &api.GetBotMemoryTopicRequest{
					BotId: botID,
					Topic: resolvedTopic,
				})
			} else {
				resp, err = client.GetProjectMemoryTopic(cmd.Context(), &api.GetProjectMemoryTopicRequest{
					ProjectId: projectID,
					Topic:     resolvedTopic,
				})
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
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
		botRef           string
		projectRef       string
	)
	cmd := &cobra.Command{
		Use:   "write [topic]",
		Short: "Write or update a memory topic in bot or project scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory write <topic> (--content '<md>' | --content-file <path> | --stdin) [--expected-revision '<rev>'] [--scope bot|project] [--dry-run]"
			if len(args) == 1 && cmd.Flags().Changed("topic") {
				return rt.failValidation("Provide either positional topic or --topic, not both.", hint)
			}
			resolvedTopic := strings.TrimSpace(topic)
			if len(args) == 1 {
				resolvedTopic = strings.TrimSpace(args[0])
			}
			if err := validateResourceID(resolvedTopic, "topic"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project).", scope), hint)
			}
			if err := validateOptionalResourceID(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(expectedRevision, "--expected-revision"); err != nil {
				return rt.failValidation(err.Error(), hint)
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
			if err := validateTextInput(resolvedContent, "--content"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanRev := strings.TrimSpace(expectedRevision)
			if rt.isDryRun() {
				body := map[string]any{"content": resolvedContent}
				if cleanRev != "" {
					body["expected_revision"] = cleanRev
				}
				var path string
				if scope == "bot" {
					path = fmt.Sprintf("/v1/bots/%s/memory/%s", firstNonEmpty(strings.TrimSpace(botRef), "<bot_id>"), resolvedTopic)
				} else {
					path = fmt.Sprintf("/v1/projects/%s/memory/%s", firstNonEmpty(strings.TrimSpace(projectRef), "<project_id>"), resolvedTopic)
				}
				return rt.emitDryRun(cmd, "PUT", path, nil, nil, body)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory write", hint)
			if err != nil {
				return err
			}
			var resp *api.MemoryTopicDetail
			if scope == "bot" {
				resp, err = client.PutBotMemoryTopic(cmd.Context(), &api.PutBotMemoryTopicRequest{
					BotId:            botID,
					Topic:            resolvedTopic,
					Content:          resolvedContent,
					ExpectedRevision: cleanRev,
				})
			} else {
				resp, err = client.PutProjectMemoryTopic(cmd.Context(), &api.PutProjectMemoryTopicRequest{
					ProjectId:        projectID,
					Topic:            resolvedTopic,
					Content:          resolvedContent,
					ExpectedRevision: cleanRev,
				})
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Target memory topic name")
	cmd.Flags().StringVarP(&content, "content", "c", "", "Markdown content to write")
	cmd.Flags().StringVar(&contentFile, "content-file", "", "Path to a local file containing Markdown content")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "Read Markdown content from standard input")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	return cmd
}

func newMemoryDeleteCmd(rt *cliRuntime) *cobra.Command {
	var (
		topic            string
		expectedRevision string
		scope            string
		botRef           string
		projectRef       string
	)
	cmd := &cobra.Command{
		Use:   "delete [topic]",
		Short: "Delete a memory topic within bot or project scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello memory delete <topic> [--scope bot|project] [--expected-revision <rev>] [--dry-run]"
			if len(args) == 1 && cmd.Flags().Changed("topic") {
				return rt.failValidation("Provide either positional topic or --topic, not both.", hint)
			}
			resolvedTopic := strings.TrimSpace(topic)
			if len(args) == 1 {
				resolvedTopic = strings.TrimSpace(args[0])
			}
			if err := validateResourceID(resolvedTopic, "topic"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validMemoryScopes, scope) {
				return rt.failValidation(fmt.Sprintf("Invalid --scope %q (allowed: bot, project).", scope), hint)
			}
			if err := validateOptionalResourceID(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(expectedRevision, "--expected-revision"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanRev := strings.TrimSpace(expectedRevision)
			if rt.isDryRun() {
				var path string
				if scope == "bot" {
					path = fmt.Sprintf("/v1/bots/%s/memory/%s", firstNonEmpty(strings.TrimSpace(botRef), "<bot_id>"), resolvedTopic)
				} else {
					path = fmt.Sprintf("/v1/projects/%s/memory/%s", firstNonEmpty(strings.TrimSpace(projectRef), "<project_id>"), resolvedTopic)
				}
				return rt.emitDryRun(cmd, "DELETE", path, nil, nil, nil)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory delete", hint)
			if err != nil {
				return err
			}
			// Standalone host operators require expected_revision on DELETE; auto-fetch if omitted.
			if !caller.IsAgentRun && cleanRev == "" {
				var detail *api.MemoryTopicDetail
				if scope == "bot" {
					detail, err = client.GetBotMemoryTopic(cmd.Context(), &api.GetBotMemoryTopicRequest{BotId: botID, Topic: resolvedTopic})
				} else {
					detail, err = client.GetProjectMemoryTopic(cmd.Context(), &api.GetProjectMemoryTopicRequest{ProjectId: projectID, Topic: resolvedTopic})
				}
				if err != nil {
					return rt.failAPI(err, hint)
				}
				cleanRev = strings.TrimSpace(detail.Revision)
			}
			if scope == "bot" {
				_, err = client.DeleteBotMemoryTopic(cmd.Context(), &api.DeleteBotMemoryTopicRequest{
					BotId:            botID,
					Topic:            resolvedTopic,
					ExpectedRevision: cleanRev,
				})
			} else {
				_, err = client.DeleteProjectMemoryTopic(cmd.Context(), &api.DeleteProjectMemoryTopicRequest{
					ProjectId:        projectID,
					Topic:            resolvedTopic,
					ExpectedRevision: cleanRev,
				})
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, map[string]any{
				"ok":      true,
				"topic":   resolvedTopic,
				"scope":   scope,
				"deleted": true,
			})
		},
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Optional expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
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
		Short: "Send a Needs You decision card bound to a work item (Agent Run)",
		Args:  cobra.NoArgs,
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
	cmd.Flags().BoolVar(&opts.cancelOnTimeout, "cancel-on-timeout", false, "Automatically cancel the pending ask card if --wait times out")
	return cmd
}

const askWaitTimeoutBuffer = 120 * time.Second

func runAskCmd(cmd *cobra.Command, rt *cliRuntime, opts *askCmdOpts) error {
	const hint = "ello ask [--item <item_id>] --question '<question>' [--option '<A>' --option '<B>'] [--multi] [--recommended '<A|1>'] [--wait] [--timeout 300] [--cancel-on-timeout] [--dry-run]"
	timeoutChanged := cmd.Flags().Changed("timeout")
	if err := validateOptionalResourceID(opts.itemID, "--item"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateTextInput(opts.question, "--question"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateTextInput(opts.note, "--note"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateAskOpts(opts, timeoutChanged); err != nil {
		return rt.failValidation(err.Error(), hint)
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
		waitCap := 300.0
		if timeoutChanged {
			waitCap = opts.timeoutSeconds
		}
		req.TimeoutSeconds = waitCap
	} else if timeoutChanged {
		req.TimeoutSeconds = opts.timeoutSeconds
	}
	if rt.isDryRun() {
		return rt.emitDryRun(cmd, "POST", "/internal/v1/ask", nil, nil, req)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	if opts.wait {
		client = client.WithTimeout(time.Duration(req.TimeoutSeconds*float64(time.Second)) + askWaitTimeoutBuffer)
	}
	resp, err := client.AskUserRaw(cmd.Context(), req)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	resOpts := resultOptions{}
	if mapString(resp, "status") == "pending" {
		id := mapString(resp, "inbox_item_id")
		resOpts.Guidance = "Decision card submitted for human approval. Present the approval item clearly to the owner and end this turn to wait for wakeup."
		if id != "" {
			resOpts.NextActions = []output.NextAction{
				{Command: "ello approvals show " + id, Description: "Inspect decision card status"},
				{Command: "ello approvals cancel " + id, Description: "Cancel pending decision card"},
			}
		}
	}
	return rt.writeResult(cmd, resp, resOpts)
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
