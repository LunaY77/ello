package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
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
	soulFile   string
	avatar     string
	harness    string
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
		Short: "List, create, delete Bots and inspect or propose SOUL.md edits",
	}
	botCmd.AddCommand(
		newBotListCmd(rt),
		newBotCreateCmd(rt),
		newBotSoulCmd(rt),
		newBotDeleteCmd(rt),
	)
	return botCmd
}

func newBotListCmd(rt *cliRuntime) *cobra.Command {
	var (
		folderID string
		cursor   string
		limit    int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Bots visible in caller scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot list [--folder-id <id>] [--limit 50] [--cursor <c>] [--fields <cols>]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateOptionalResourceID(folderID, "--folder-id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListBots(cmd.Context(), &api.ListBotsRequest{
				FolderId: strings.TrimSpace(folderID),
				Cursor:   strings.TrimSpace(cursor),
				Limit:    limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Items == nil {
				resp.Items = []api.BotView{}
			}
			nextCmd := ""
			if resp.NextCursor != "" {
				nextCmd = fmt.Sprintf("ello bot list --limit %d --cursor %s", limit, resp.NextCursor)
			}
			return rt.writeResult(cmd, resp, resultOptions{
				NextCursor:  resp.NextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&folderID, "folder-id", "", "Filter by folder ID")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum number of Bots to return (1-200)")
	return cmd
}

func newBotSoulCmd(rt *cliRuntime) *cobra.Command {
	soulCmd := &cobra.Command{
		Use:   "soul",
		Short: "Read SOUL.md or propose a diff edit for owner approval",
	}

	var botRef string
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Read a Bot's SOUL.md document and SHA-256 digest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot soul show [--bot <name|id>] [--fields <cols>]"
			if err := validateNoControlChars(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			target := strings.TrimSpace(botRef)
			if target == "" {
				if caller.IsAgentRun {
					if err := rt.resolveCallerIdentity(cmd.Context(), client, &caller); err != nil {
						return rt.failAPI(err, hint)
					}
					target = caller.BotID
				}
			}
			if target == "" {
				return rt.failValidation("--bot <name|id> is required outside an active Agent Run.", hint)
			}
			botID, err := resolveSessionFilterBotID(cmd.Context(), client, rt, target, "--bot", hint)
			if err != nil {
				return err
			}
			resp, err := client.GetBotSoul(cmd.Context(), &api.GetBotSoulRequest{BotId: botID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	showCmd.Flags().StringVar(&botRef, "bot", "", "Target Bot name or ID (defaults to active Bot inside Agent runs)")

	var (
		content        string
		contentFile    string
		reason         string
		wait           bool
		timeoutSeconds float64
	)
	proposeCmd := &cobra.Command{
		Use:   "propose-edit",
		Short: "Propose a SOUL.md diff edit for owner approval (Agent Run)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello bot soul propose-edit (--content '...' | --content-file <path>) [--reason '...'] [--wait] [--timeout 300] [--dry-run]"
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
			if err := validateTextInput(proposed, "--content"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(reason, "--reason"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			timeoutChanged := cmd.Flags().Changed("timeout")
			if timeoutChanged && (timeoutSeconds <= 0 || timeoutSeconds > 3600) {
				return rt.failValidation("--timeout must be between 1 and 3600 seconds.", hint)
			}
			req := &api.InternalProposeSoulPayload{
				ProposedContent: proposed,
				Reason:          strings.TrimSpace(reason),
				Wait:            wait,
			}
			if timeoutChanged {
				ts := timeoutSeconds
				req.TimeoutSeconds = &ts
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/internal/v1/bots/soul/propose", nil, nil, req)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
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
			opts := resultOptions{}
			if mapString(resp, "status") == "pending" {
				id := mapString(resp, "inbox_item_id")
				opts.Guidance = "SOUL.md edit proposal submitted for human review. Present the approval item clearly to the owner and end this turn to wait for wakeup."
				if id != "" {
					opts.NextActions = []output.NextAction{
						{Command: "ello approvals show " + id, Description: "Inspect approval card status"},
						{Command: "ello approvals cancel " + id, Description: "Cancel pending SOUL.md proposal"},
					}
				}
			}
			return rt.writeResult(cmd, resp, opts)
		},
	}
	proposeCmd.Flags().StringVar(&content, "content", "", "Proposed full SOUL.md content")
	proposeCmd.Flags().StringVar(&contentFile, "content-file", "", "Path to a local file containing proposed SOUL.md content")
	proposeCmd.Flags().StringVar(&reason, "reason", "", "Reason for proposing this SOUL.md change")
	proposeCmd.Flags().BoolVar(&wait, "wait", false, "Wait for owner approval or rejection")
	proposeCmd.Flags().Float64Var(&timeoutSeconds, "timeout", 300, "Wait timeout in seconds (1-3600); only used with --wait")

	soulCmd.AddCommand(showCmd, proposeCmd)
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
		Short: "Archive or delete a Bot (host-only; requires --yes)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello bot delete <id_or_name> --yes [--mode archive|hard] [--reassign-to <bot>] [--allow-orphan-archive] [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello bot delete", hint)
			}
			target := strings.TrimSpace(args[0])
			if target == "" {
				return rt.failValidation("Bot ID or name must not be empty.", hint)
			}
			if err := validateNoControlChars(target, "id_or_name"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if strings.Contains(target, "..") || strings.ContainsAny(target, "?#%\\/") {
				return rt.failValidation("Bot ID or name contains forbidden path characters.", hint)
			}
			cleanMode := strings.ToLower(strings.TrimSpace(mode))
			if cleanMode != "" && cleanMode != "archive" && cleanMode != "hard" {
				return rt.failValidation(fmt.Sprintf("Invalid --mode %q (allowed: archive, hard).", mode), hint)
			}
			if !yes {
				return rt.failConflict(
					"CONFIRMATION_REQUIRED",
					"Bot deletion requires explicit --yes confirmation.",
					hint,
					map[string]any{"required_flag": "--yes", "target": target},
				)
			}
			if rt.isDryRun() {
				body := map[string]any{"mode": cleanMode}
				if strings.TrimSpace(reassignTo) != "" {
					body["reassign_to_bot_id"] = strings.TrimSpace(reassignTo)
				}
				if allowOrphanArchive {
					body["allow_orphan_archive"] = true
				}
				return rt.emitDryRun(cmd, "DELETE", "/v1/bots/"+target, nil, nil, body)
			}
			client, err := rt.requireHostV1Client(cmd, "ello bot delete", hint)
			if err != nil {
				return err
			}
			botID, err := resolvePublicBotID(cmd, client, target)
			if err != nil {
				return rt.failNotFound("RESOURCE_NOT_FOUND", err.Error(), hint, map[string]any{"target": target})
			}
			reassignID := ""
			if strings.TrimSpace(reassignTo) != "" {
				reassignID, err = resolvePublicBotID(cmd, client, strings.TrimSpace(reassignTo))
				if err != nil {
					return rt.failNotFound("RESOURCE_NOT_FOUND", err.Error(), hint, map[string]any{"reassign_to": reassignTo})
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
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm Bot deletion (required)")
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
		Short: "Create a Bot directly on host, or propose via --offer in Agent runs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBotCreate(cmd, rt, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.offer, "offer", false, "Submit an inline approval offer card (required inside Agent runs)")
	cmd.Flags().StringVar(&opts.name, "name", "", "Unique Bot name without @ prefix")
	cmd.Flags().StringVar(&opts.role, "role", "", "One-line Bot responsibility summary")
	cmd.Flags().StringVar(&opts.soul, "soul", "", "Initial SOUL.md instructions")
	cmd.Flags().StringVar(&opts.soulFile, "soul-file", "", "Path to a local file containing initial SOUL.md")
	cmd.Flags().StringVar(&opts.avatar, "avatar", "", "Preset avatar reference (e.g. preset:shiba)")
	cmd.Flags().StringVar(&opts.harness, "harness", "", "Execution harness: native|claude|codex|agy")
	cmd.Flags().StringVar(&opts.engine, "engine", "", "Alias for --harness")
	cmd.Flags().StringVar(&opts.model, "model", "", "Default model identifier")
	cmd.Flags().StringVar(&opts.effort, "effort", opts.effort, "Reasoning effort: low|medium|high|xhigh|max")
	cmd.Flags().BoolVar(&opts.fast, "fast", false, "Enable fast mode by default")
	cmd.Flags().StringVar(&opts.perm, "perm", opts.perm, "Permission mode: inherit|ask|accept_edits|smart_auto|full_access")
	cmd.Flags().StringArrayVar(&opts.projects, "project", nil, "Associated project ID (repeatable)")
	cmd.Flags().StringArrayVar(&opts.connectors, "connector", nil, "Authorized connector ID (repeatable)")
	return cmd
}

func runBotCreate(cmd *cobra.Command, rt *cliRuntime, opts *botCreateOptions) error {
	const hint = "ello bot create --name '<name>' [--role '<role>'] [--harness native|claude|codex|agy] [--model '<id>'] [--soul-file <path>] [--offer] [--dry-run]"
	inAgentRun := rt.isAgentRunEnv(cmd)

	if inAgentRun && !opts.offer {
		return rt.failConflict(
			"OFFER_REQUIRED",
			"Direct bot creation is not permitted inside an Agent Run. Pass --offer to propose a Bot for human approval.",
			"ello bot create --offer --name '<name>' [--role '<role>'] [--harness native|claude|codex|agy]",
			map[string]any{"required_flag": "--offer"},
		)
	}
	if !inAgentRun && !opts.offer && rt.isHostRestricted(cmd) {
		return rt.failHostOnly("ello bot create", hint)
	}
	if !inAgentRun && opts.offer {
		return rt.failValidation("--offer requires an active Agent Run session; omit --offer on host to create directly via POST /v1/bots.", hint)
	}

	name := strings.TrimSpace(opts.name)
	if name == "" {
		return rt.failValidation("Option '--name' is required and must not be empty.", hint)
	}
	if strings.HasPrefix(name, "@") {
		return rt.failValidation("Bot --name must not include an '@' prefix.", hint)
	}
	if err := validateNoControlChars(name, "--name"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateNoControlChars(opts.role, "--role"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}

	h1 := strings.TrimSpace(opts.harness)
	h2 := strings.TrimSpace(opts.engine)
	if h1 != "" && h2 != "" && h1 != h2 {
		return rt.failValidation("Specify either --harness or --engine, not conflicting values.", hint)
	}
	resolvedHarness := firstNonEmpty(h1, h2)
	if resolvedHarness != "" && !slices.Contains(validBotEngines, resolvedHarness) {
		return rt.failValidation(fmt.Sprintf("Invalid --harness %q (allowed: native, claude, codex, agy).", resolvedHarness), hint)
	}
	if !slices.Contains(validBotEfforts, opts.effort) {
		return rt.failValidation(fmt.Sprintf("Invalid --effort %q.", opts.effort), hint)
	}
	if !slices.Contains(validBotPerms, opts.perm) {
		return rt.failValidation(fmt.Sprintf("Invalid --perm %q.", opts.perm), hint)
	}

	hasSoul := cmd.Flags().Changed("soul")
	hasSoulFile := strings.TrimSpace(opts.soulFile) != ""
	if hasSoul && hasSoulFile {
		return rt.failValidation("Provide either --soul or --soul-file, not both.", hint)
	}
	resolvedSoul := opts.soul
	if hasSoulFile {
		raw, err := readSafeRegularFile(opts.soulFile, maxLocalFileBytes)
		if err != nil {
			return rt.failValidation(fmt.Sprintf("Failed to read --soul-file: %v", err), hint)
		}
		resolvedSoul = string(raw)
	}
	if err := validateTextInput(resolvedSoul, "--soul"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}

	if inAgentRun {
		payload := &api.BotOfferPayload{
			Name:                  name,
			Role:                  opts.role,
			AvatarRef:             strings.TrimSpace(opts.avatar),
			InitialSoul:           resolvedSoul,
			DefaultHarnessID:      resolvedHarness,
			DefaultModel:          strings.TrimSpace(opts.model),
			DefaultEffort:         opts.effort,
			DefaultFast:           opts.fast,
			DefaultPermissionMode: opts.perm,
			ProjectIDs:            opts.projects,
			ConnectorIDs:          opts.connectors,
		}
		if rt.isDryRun() {
			return rt.emitDryRun(cmd, "POST", "/internal/v1/bots/offer", nil, nil, payload)
		}
		client, _, err := rt.bridgeClient(cmd, hint)
		if err != nil {
			return err
		}
		resp, err := client.SubmitBotOffer(cmd.Context(), payload)
		if err != nil {
			return rt.failAPI(err, hint)
		}
		return rt.writeResult(cmd, resp, resultOptions{
			Guidance: "Bot creation offer submitted for human approval. Present the approval item clearly to the owner and end this turn to wait for wakeup.",
			NextActions: []output.NextAction{
				{Command: "ello approvals show " + resp.OfferId, Description: "Inspect Bot creation offer status"},
				{Command: "ello approvals cancel " + resp.OfferId, Description: "Cancel pending Bot offer"},
			},
		})
	}

	createReq := &api.CreateBotRequest{
		Name:                  name,
		Role:                  opts.role,
		AvatarRef:             strings.TrimSpace(opts.avatar),
		DefaultHarnessId:      resolvedHarness,
		DefaultModel:          strings.TrimSpace(opts.model),
		DefaultEffort:         opts.effort,
		DefaultFast:           opts.fast,
		DefaultPermissionMode: opts.perm,
		ProjectIds:            opts.projects,
		InitialSoul:           resolvedSoul,
	}
	if rt.isDryRun() {
		return rt.emitDryRun(cmd, "POST", "/v1/bots", nil, nil, createReq)
	}
	client, err := rt.requireHostV1Client(cmd, "ello bot create", hint)
	if err != nil {
		return err
	}
	resp, err := client.CreateBot(cmd.Context(), createReq)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, resp)
}
