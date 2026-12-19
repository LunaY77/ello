package commands

import (
	"fmt"
	"slices"
	"strings"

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
	tools      []string
	noWeb      bool
	noBrowser  bool
	noTerminal bool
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
					return rt.printer().WriteJSON(resp)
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
				return rt.printer().WriteJSON(resp)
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
		Short: "Inspect inline Bot creation offer cards",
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
			resp, err := client.InternalGetBotOffer(cmd.Context(), &api.InternalGetBotOfferRequest{
				OfferId: offerID,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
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
		},
	}
	offerCmd.AddCommand(statusCmd)
	return offerCmd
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
	cmd.Flags().StringArrayVar(&opts.tools, "tool", nil, "Explicit tool allowlist entry: web|browser|terminal (repeatable)")
	cmd.Flags().BoolVar(&opts.noWeb, "no-web", false, "Disable web search capability")
	cmd.Flags().BoolVar(&opts.noBrowser, "no-browser", false, "Disable embedded browser capability")
	cmd.Flags().BoolVar(&opts.noTerminal, "no-terminal", false, "Disable terminal command capability")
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
	toolsCfg, err := resolveBotToolsConfig(opts.tools, opts.noWeb, opts.noBrowser, opts.noTerminal)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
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
		ToolsConfig:           toolsCfg,
		ConnectorIDs:          opts.connectors,
	})
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	return rt.printer().WriteKV([][2]string{
		{"OFFER_ID", resp.OfferId},
		{"STATUS", resp.Status},
		{"SESSION_ID", resp.SessionId},
	})
}

func resolveBotToolsConfig(tools []string, noWeb, noBrowser, noTerminal bool) (*api.BotOfferToolsPayload, error) {
	cfg := &api.BotOfferToolsPayload{Web: true, Browser: true, Terminal: true}
	if len(tools) > 0 {
		cfg.Web = false
		cfg.Browser = false
		cfg.Terminal = false
		for _, item := range tools {
			switch strings.ToLower(strings.TrimSpace(item)) {
			case "":
				continue
			case "web":
				cfg.Web = true
			case "browser":
				cfg.Browser = true
			case "terminal":
				cfg.Terminal = true
			default:
				return nil, fmt.Errorf("unsupported --tool value %q (allowed: web, browser, terminal)", item)
			}
		}
	}
	if noWeb {
		cfg.Web = false
	}
	if noBrowser {
		cfg.Browser = false
	}
	if noTerminal {
		cfg.Terminal = false
	}
	return cfg, nil
}
