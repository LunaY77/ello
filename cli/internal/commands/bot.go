package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validBotEngines = []string{"native", "claude", "codex", "agy"}
	validBotEfforts = []string{"low", "medium", "high", "xhigh", "max"}
	validBotPerms   = []string{"inherit", "ask", "accept_edits", "smart_auto", "full_access"}
)

type botCreateOptions struct {
	offer      bool
	name       string
	role       string
	soul       string
	avatar     string
	engine     string
	model      string
	effort     string
	fast       bool
	perm       string
	projects   []string
	connectors []string
}

func newBotCmd(rt *cliRuntime) *cobra.Command {
	botCmd := &cobra.Command{
		Use:   "bot",
		Short: "List control-plane Bots, propose a new Bot via --offer, or inspect offer status",
	}
	botCmd.AddCommand(
		newBotListCmd(rt),
		newBotCreateCmd(rt),
		newBotOfferCmd(rt),
		newBotSoulCmd(rt),
		newBotDeleteCmd(rt),
	)
	return botCmd
}

func newBotListCmd(rt *cliRuntime) *cobra.Command {
	var (
		folderID string
		limit    int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Bots (uses read-only internal bridge in Agent runs, public API in standalone shells)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot list [--folder-id <id>] [--limit 50] [--json|--text]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalListBots(cmd.Context(), &api.InternalListBotsRequest{
					FolderId: strings.TrimSpace(folderID),
					Limit:    limit,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.writeJSONOK(resp)
				}
				rows := make([][]string, 0, len(resp.Items))
				for _, item := range resp.Items {
					rows = append(rows, []string{item.Id, item.Name, item.Role})
				}
				return rt.printer().WriteTable([]string{"ID", "NAME", "ROLE"}, rows)
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListBots(cmd.Context(), &api.ListBotsRequest{
				FolderId: strings.TrimSpace(folderID),
				Limit:    limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				rows = append(rows, []string{item.Id, item.Name, item.Role})
			}
			return rt.printer().WriteTable([]string{"ID", "NAME", "ROLE"}, rows)
		},
	}
	cmd.Flags().StringVar(&folderID, "folder-id", "", "Filter by folder ID")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum number of bots to return")
	return cmd
}

func newBotOfferCmd(rt *cliRuntime) *cobra.Command {
	offerCmd := &cobra.Command{
		Use:   "offer",
		Short: "Inspect, list, or cancel inline Bot creation offer cards",
	}
	statusCmd := &cobra.Command{
		Use:   "status <offer_id>",
		Short: "Query the status and created Bot metadata of a Bot creation offer",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello bot offer status <offer_id> [--json|--text]"
			offerID := strings.TrimSpace(args[0])
			if offerID == "" {
				return rt.failValidation("offer_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetBotOfferExact(cmd.Context(), offerID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return renderBotOfferStatusText(rt, resp)
		},
	}

	var (
		listStatus string
		listLimit  int32
	)
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List inline Bot creation offers in the active session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot offer list [--status pending|created|rejected|dismissed|cancelled|expired|superseded|all] [--limit 50] [--json|--text]"
			norm := strings.ToLower(strings.TrimSpace(listStatus))
			switch norm {
			case "", "all", "pending", "created", "accepted", "approved", "rejected", "dismissed", "cancelled", "expired", "superseded":
			default:
				return rt.failValidation(fmt.Sprintf("Invalid --status %q (allowed: pending, created, rejected, dismissed, cancelled, expired, superseded, all).", listStatus), hint)
			}
			if listLimit < 1 || listLimit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListBotOffersExact(cmd.Context(), norm, listLimit)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, it := range resp.Items {
				name := "-"
				if it.Proposal != nil && it.Proposal.Name != "" {
					name = it.Proposal.Name
				}
				rows = append(rows, []string{it.OfferId, it.Status, name, firstNonEmpty(it.CreatedBotId, "-"), it.OfferedAt})
			}
			return rt.printer().WriteTable([]string{"OFFER_ID", "STATUS", "PROPOSED_NAME", "CREATED_BOT_ID", "OFFERED_AT"}, rows)
		},
	}
	listCmd.Flags().StringVar(&listStatus, "status", "", "Filter by status: pending|created|dismissed|cancelled|all")
	listCmd.Flags().Int32Var(&listLimit, "limit", 50, "Maximum offers to return (1-200)")

	var cancelReason string
	cancelCmd := &cobra.Command{
		Use:   "cancel <offer_id>",
		Short: "Cancel a pending inline Bot creation offer",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello bot offer cancel <offer_id> [--reason '...'] [--json|--text]"
			offerID := strings.TrimSpace(args[0])
			if offerID == "" {
				return rt.failValidation("offer_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.CancelBotOfferExact(cmd.Context(), offerID, strings.TrimSpace(cancelReason))
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return renderBotOfferStatusText(rt, resp)
		},
	}
	cancelCmd.Flags().StringVar(&cancelReason, "reason", "", "Optional cancellation reason")

	offerCmd.AddCommand(statusCmd, listCmd, cancelCmd)
	return offerCmd
}

func renderBotOfferStatusText(rt *cliRuntime, resp *api.BotOfferStatusExactResponse) error {
	pairs := [][2]string{
		{"OFFER_ID", resp.OfferId},
		{"STATUS", resp.Status},
		{"SESSION_ID", resp.SessionId},
		{"PROPOSER", firstNonEmpty(resp.ProposerBotName, resp.ProposerBotId)},
	}
	if resp.Proposal != nil && resp.Proposal.Name != "" {
		pairs = append(pairs, [2]string{"PROPOSED_NAME", resp.Proposal.Name})
	}
	if resp.CreatedBotId != "" {
		pairs = append(pairs, [2]string{"CREATED_BOT_ID", resp.CreatedBotId})
	}
	if resp.CreatedBotName != "" {
		pairs = append(pairs, [2]string{"CREATED_BOT_NAME", resp.CreatedBotName})
	}
	if resp.OfferedAt != "" {
		pairs = append(pairs, [2]string{"OFFERED_AT", resp.OfferedAt})
	}
	if resp.ResolvedAt != "" {
		pairs = append(pairs, [2]string{"RESOLVED_AT", resp.ResolvedAt})
	}
	return rt.printer().WriteKV(pairs)
}

func newBotSoulCmd(rt *cliRuntime) *cobra.Command {
	soulCmd := &cobra.Command{
		Use:   "soul",
		Short: "View the current Bot's SOUL.md or propose a diff edit for owner approval",
	}
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Read the current Bot's SOUL.md content and SHA-256 digest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot soul show [--json|--text]"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalGetBotSoulRaw(cmd.Context())
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"BOT_ID", mapString(resp, "bot_id")},
				{"BOT_NAME", mapString(resp, "bot_name")},
				{"SHA256", mapString(resp, "sha256")},
				{"UPDATED_AT", mapString(resp, "updated_at")},
				{"CONTENT", mapString(resp, "content")},
			})
		},
	}

	var (
		content          string
		contentFile      string
		reason           string
		expectedRevision string
		wait             bool
		timeoutSeconds   float64
	)
	proposeCmd := &cobra.Command{
		Use:   "propose-edit",
		Short: "Propose a SOUL.md diff edit for owner approval",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot soul propose-edit (--content '...' | --content-file <path>) [--expected-revision '<rev>'] [--reason '...'] [--wait] [--timeout 300] [--json|--text]"
			hasContent := cmd.Flags().Changed("content")
			hasFile := strings.TrimSpace(contentFile) != ""
			if hasContent && hasFile {
				return rt.failValidation("Provide either --content or --content-file, not both.", hint)
			}
			if !hasContent && !hasFile {
				return rt.failValidation("Either --content or --content-file is required.", hint)
			}
			proposed := content
			if hasFile {
				raw, err := readSafeRegularFile(contentFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --content-file: %v", err), hint)
				}
				proposed = string(raw)
			}
			if strings.TrimSpace(proposed) == "" {
				return rt.failValidation("Proposed SOUL.md content must not be empty.", hint)
			}
			if cmd.Flags().Changed("expected-revision") && strings.TrimSpace(expectedRevision) == "" {
				return rt.failValidation("--expected-revision must not be empty when provided.", hint)
			}
			timeoutChanged := cmd.Flags().Changed("timeout")
			if timeoutChanged && (timeoutSeconds <= 0 || timeoutSeconds > 3600) {
				return rt.failValidation("--timeout must be between 1 and 3600 seconds.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			req := &api.InternalProposeSoulPayload{
				ProposedContent:  proposed,
				Reason:           strings.TrimSpace(reason),
				ExpectedRevision: strings.TrimSpace(expectedRevision),
				Wait:             wait,
			}
			if timeoutChanged {
				ts := timeoutSeconds
				req.TimeoutSeconds = &ts
			}
			if wait {
				waitCap := 300.0
				if timeoutChanged {
					waitCap = timeoutSeconds
				}
				client = client.WithTimeout(time.Duration(waitCap*float64(time.Second)) + waitTimeoutBuffer)
			}
			resp, err := client.InternalProposeBotSoulEditRaw(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"INBOX_ITEM_ID", mapString(resp, "inbox_item_id")},
				{"STATUS", mapString(resp, "status")},
				{"ADDED_LINES", fmt.Sprint(resp["added_lines"])},
				{"REMOVED_LINES", fmt.Sprint(resp["removed_lines"])},
				{"DIFF", mapString(resp, "unified_diff")},
			})
		},
	}
	proposeCmd.Flags().StringVar(&content, "content", "", "Proposed full SOUL.md content")
	proposeCmd.Flags().StringVar(&contentFile, "content-file", "", "Path to a local file containing proposed SOUL.md content")
	proposeCmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected SOUL.md revision or SHA-256 for optimistic locking")
	proposeCmd.Flags().StringVar(&reason, "reason", "", "Reason for proposing this SOUL.md change")
	proposeCmd.Flags().BoolVar(&wait, "wait", false, "Wait for owner approval or rejection")
	proposeCmd.Flags().Float64Var(&timeoutSeconds, "timeout", 300, "Wait timeout in seconds (1-3600); only used with --wait")

	var cancelSoulReason string
	cancelSoulCmd := &cobra.Command{
		Use:   "cancel <inbox_item_id>",
		Short: "Cancel a pending SOUL.md diff edit proposal created by the caller Bot",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello bot soul cancel <inbox_item_id> [--reason '...'] [--json|--text]"
			inboxID := strings.TrimSpace(args[0])
			if inboxID == "" {
				return rt.failValidation("inbox_item_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalCancelBotSoulEdit(cmd.Context(), &api.InternalCancelBotSoulEditRequest{
				InboxItemId: inboxID,
				Reason:      strings.TrimSpace(cancelSoulReason),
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
				{"BOT_ID", resp.BotId},
			}
			if resp.Reason != "" {
				pairs = append(pairs, [2]string{"REASON", resp.Reason})
			}
			if resp.ResolvedAt != "" {
				pairs = append(pairs, [2]string{"RESOLVED_AT", resp.ResolvedAt})
			}
			return rt.printer().WriteKV(pairs)
		},
	}
	cancelSoulCmd.Flags().StringVar(&cancelSoulReason, "reason", "", "Optional cancellation reason")

	soulCmd.AddCommand(showCmd, proposeCmd, cancelSoulCmd)
	return soulCmd
}

func newBotDeleteCmd(rt *cliRuntime) *cobra.Command {
	var (
		yes                bool
		mode               string
		reassignTo         string
		allowOrphanArchive bool
	)
	cmd := &cobra.Command{
		Use:   "delete <id_or_name>",
		Short: "Archive or delete a Bot (host public credentials only; requires --yes)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello bot delete <id_or_name> --yes [--mode archive|hard] [--reassign-to <bot>] [--allow-orphan-archive] [--json|--text]"
			if rt.isScopedAgentRunWithoutPublicToken(cmd) {
				return rt.fail(
					"HOST_TOKEN_REQUIRED",
					"ello bot delete requires host public control-plane credentials and cannot be invoked with an internal Agent Run token.",
					hint,
					1,
					nil,
				)
			}
			if !yes {
				return rt.failValidation("Pass --yes to confirm Bot deletion.", hint)
			}
			target := strings.TrimSpace(args[0])
			if target == "" {
				return rt.failValidation("Bot ID or name must not be empty.", hint)
			}
			cleanMode := strings.ToLower(strings.TrimSpace(mode))
			if cleanMode != "" && cleanMode != "archive" && cleanMode != "hard" {
				return rt.failValidation(fmt.Sprintf("Invalid --mode %q (allowed: archive, hard).", mode), hint)
			}
			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			botID, err := resolvePublicBotID(cmd, client, target)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			reassignID := ""
			if strings.TrimSpace(reassignTo) != "" {
				reassignID, err = resolvePublicBotID(cmd, client, strings.TrimSpace(reassignTo))
				if err != nil {
					return rt.failAPI(err, hint)
				}
			}
			resp, err := client.DeleteBot(cmd.Context(), &api.DeleteBotRequest{
				BotId:              botID,
				Mode:               cleanMode,
				ReassignToBotId:    reassignID,
				AllowOrphanArchive: allowOrphanArchive,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"BOT_ID", resp.BotId},
				{"MODE", resp.Mode},
				{"HARD_DELETED", fmt.Sprintf("%t", resp.HardDeleted)},
				{"BOT_ARCHIVED", fmt.Sprintf("%t", resp.BotArchived)},
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm Bot deletion")
	cmd.Flags().StringVar(&mode, "mode", "archive", "Deletion mode: archive|hard")
	cmd.Flags().StringVar(&reassignTo, "reassign-to", "", "Target Bot ID or name for hard-delete reassignment")
	cmd.Flags().BoolVar(&allowOrphanArchive, "allow-orphan-archive", false, "Allow archiving orphaned sessions during hard delete")
	return cmd
}

func resolvePublicBotID(cmd *cobra.Command, client *api.Client, idOrName string) (string, error) {
	cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(idOrName), "@"))
	if cleaned == "" {
		return "", fmt.Errorf("bot %q was not found", idOrName)
	}
	const maxPages = 50
	var (
		cursor    string
		nameMatch string
	)
	for range maxPages {
		page, err := client.ListBots(cmd.Context(), &api.ListBotsRequest{
			IncludeArchived: true,
			Cursor:          cursor,
			Limit:           200,
		})
		if err != nil {
			return "", err
		}
		for _, b := range page.Items {
			if b.Id == cleaned {
				return b.Id, nil
			}
			if nameMatch == "" && strings.EqualFold(b.Name, cleaned) {
				nameMatch = b.Id
			}
		}
		if !page.HasMore || strings.TrimSpace(page.NextCursor) == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	if nameMatch != "" {
		return nameMatch, nil
	}
	return "", fmt.Errorf("bot %q was not found", idOrName)
}

func newBotCreateCmd(rt *cliRuntime) *cobra.Command {
	opts := &botCreateOptions{
		effort: "medium",
		perm:   "accept_edits",
	}
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Propose a new Bot creation card in the active session (requires --offer)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBotCreate(cmd, rt, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.offer, "offer", false, "Emit a user-confirmation Bot creation offer card (required)")
	cmd.Flags().StringVar(&opts.name, "name", "", "Proposed unique Bot name without @ prefix")
	cmd.Flags().StringVar(&opts.role, "role", "", "One-line Bot responsibility summary")
	cmd.Flags().StringVar(&opts.soul, "soul", "", "Initial SOUL.md instructions")
	cmd.Flags().StringVar(&opts.avatar, "avatar", "", "Preset avatar reference (e.g. preset:shiba)")
	cmd.Flags().StringVar(&opts.engine, "engine", "", "Execution engine: native|claude|codex|agy")
	cmd.Flags().StringVar(&opts.model, "model", "", "Default model identifier")
	cmd.Flags().StringVar(&opts.effort, "effort", opts.effort, "Reasoning effort: low|medium|high|xhigh|max")
	cmd.Flags().BoolVar(&opts.fast, "fast", false, "Enable fast mode by default")
	cmd.Flags().StringVar(&opts.perm, "perm", opts.perm, "Permission mode: inherit|ask|accept_edits|smart_auto|full_access")
	cmd.Flags().StringArrayVar(&opts.projects, "project", nil, "Associated project ID or name (repeatable)")
	cmd.Flags().StringArrayVar(&opts.connectors, "connector", nil, "Authorized connector ID (repeatable)")
	return cmd
}

func runBotCreate(cmd *cobra.Command, rt *cliRuntime, opts *botCreateOptions) error {
	const hint = "ello bot create --offer --name '<name>' [--role '<role>'] [--engine native|claude|codex|agy] [--perm accept_edits] --json"
	if !opts.offer {
		return rt.fail(
			"OFFER_REQUIRED",
			"Direct bot creation is not permitted from CLI. Pass --offer to propose a bot for user confirmation.",
			hint,
			2,
			nil,
		)
	}
	name := strings.TrimSpace(opts.name)
	if name == "" {
		return rt.failValidation("Option '--name' is required and must not be empty.", hint)
	}
	if strings.HasPrefix(name, "@") {
		return rt.failValidation("Bot --name must not include an '@' prefix.", hint)
	}
	if opts.engine != "" && !slices.Contains(validBotEngines, opts.engine) {
		return rt.failValidation(fmt.Sprintf("Invalid --engine %q.", opts.engine), hint)
	}
	if !slices.Contains(validBotEfforts, opts.effort) {
		return rt.failValidation(fmt.Sprintf("Invalid --effort %q.", opts.effort), hint)
	}
	if !slices.Contains(validBotPerms, opts.perm) {
		return rt.failValidation(fmt.Sprintf("Invalid --perm %q.", opts.perm), hint)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	resp, err := client.SubmitBotOffer(cmd.Context(), &api.BotOfferPayload{
		Name:                  name,
		Role:                  opts.role,
		AvatarRef:             strings.TrimSpace(opts.avatar),
		InitialSoul:           opts.soul,
		DefaultHarnessID:      strings.TrimSpace(opts.engine),
		DefaultModel:          strings.TrimSpace(opts.model),
		DefaultEffort:         opts.effort,
		DefaultFast:           opts.fast,
		DefaultPermissionMode: opts.perm,
		ProjectIDs:            opts.projects,
		ConnectorIDs:          opts.connectors,
	})
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.writeJSONOK(resp)
	}
	return rt.printer().WriteKV([][2]string{
		{"OFFER_ID", resp.OfferId},
		{"STATUS", resp.Status},
		{"SESSION_ID", resp.SessionId},
	})
}
