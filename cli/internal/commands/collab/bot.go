package collab

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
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

func newBotCmd(rt *clictx.Runtime) *cobra.Command {
	botCmd := &cobra.Command{
		Use:     "bot",
		Aliases: []string{"bots"},
		Short:   "List, create, delete Bots and inspect or propose SOUL.md edits",
	}
	botCmd.AddCommand(
		newBotListCmd(rt),
		newBotCreateCmd(rt),
		newBotSoulCmd(rt),
		newBotDeleteCmd(rt),
	)
	return botCmd
}

func newBotListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		folderID       string
		allPeers       bool
		includeOffline bool
		page           clictx.PaginationFlags
	)
	const hint = "ello bot list [--all-peers] [--include-offline=true|false] [--folder-id <id>] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Bots visible in caller scope (or across all paired servers with --all-peers)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			rules := append(clictx.ValidatePagination(&page, 200),
				clictx.OptionalResourceID("--folder-id", folderID),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			if allPeers {
				resp, err := client.ListPeerBots(cmd.Context(), &api.ListPeerBotsRequest{
					IncludeOffline: includeOffline,
				})
				if err != nil {
					return err
				}
				if resp.Items == nil {
					resp.Items = []api.AggregatedPeerBotView{}
				}
				return rt.WriteResult(cmd, resp)
			}
			resp, err := client.ListBots(cmd.Context(), &api.ListBotsRequest{
				FolderId: strings.TrimSpace(folderID),
				Cursor:   strings.TrimSpace(page.Cursor),
				Limit:    api.PositiveInt32Ptr(page.Limit),
			})
			if err != nil {
				return err
			}
			if resp.Items == nil {
				resp.Items = []api.BotView{}
			}
			return rt.WriteResult(cmd, resp, clictx.NextPageOptions("ello bot list", api.DerefStr(resp.NextCursor), page.Limit))
		}),
	}
	cmd.Flags().BoolVar(&allPeers, "all-peers", false, "Aggregate local Bots with Bots on all paired servers (with freshness)")
	cmd.Flags().BoolVar(&includeOffline, "include-offline", true, "Include cached Bots from currently offline paired servers when --all-peers is set")
	cmd.Flags().StringVar(&folderID, "folder-id", "", "Filter by folder ID")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum number of Bots to return (1-200)")
	return cmd
}

func newBotSoulCmd(rt *clictx.Runtime) *cobra.Command {
	soulCmd := &cobra.Command{
		Use:   "soul",
		Short: "Read SOUL.md or propose a diff edit for owner approval",
	}

	var botRef string
	const showHint = "ello bot soul show [--bot <name|id>] [--fields <cols>]"
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Read a Bot's SOUL.md document and SHA-256 digest",
		Args:  cobra.NoArgs,
		RunE: rt.Run(showHint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(clictx.NoControl("--bot", botRef)); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, showHint)
			if err != nil {
				return err
			}
			target := strings.TrimSpace(botRef)
			var botID string
			if target == "" {
				if !caller.IsAgentRun {
					return clictx.ValidationErr("--bot <name|id> is required outside an active Agent Run.")
				}
				if err := rt.ResolveCallerIdentity(cmd.Context(), client, &caller); err != nil {
					return err
				}
				botID = caller.BotID
			} else {
				botID, err = clictx.ResolveBotExact(cmd.Context(), client, target)
				if err != nil {
					return err
				}
			}
			resp, err := client.GetBotSoul(cmd.Context(), &api.GetBotSoulRequest{BotId: botID})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	showCmd.Flags().StringVar(&botRef, "bot", "", "Target Bot name or ID (defaults to active Bot inside Agent runs)")

	var (
		content          string
		contentFile      string
		reason           string
		expectedRevision string
		wait             bool
		timeoutSeconds   float64
	)
	const proposeHint = "ello bot soul propose-edit (--content '...' | --content-file <path>) [--expected-revision '<rev>'] [--reason '...'] [--wait] [--timeout 300] [--dry-run]"
	proposeCmd := &cobra.Command{
		Use:   "propose-edit",
		Short: "Propose a SOUL.md diff edit for owner approval (Agent Run)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(proposeHint, func(cmd *cobra.Command, _ []string) error {
			proposed, provided, err := clictx.ResolveTextOrFile(cmd, "content", content, "content-file", contentFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			timeoutChanged := cmd.Flags().Changed("timeout")
			revChanged := cmd.Flags().Changed("expected-revision")
			if err := clictx.Check(
				clictx.Reject(!provided, "Either --content or --content-file is required."),
				clictx.Required("--content", proposed),
				clictx.TextInput("--content", proposed),
				clictx.When(revChanged, clictx.Required("--expected-revision", expectedRevision)),
				clictx.NoControl("--expected-revision", expectedRevision),
				clictx.TextInput("--reason", reason),
				clictx.When(timeoutChanged, clictx.FloatPositiveRange("--timeout", timeoutSeconds, 3600, "seconds")),
			); err != nil {
				return err
			}

			req := &api.ProposeBotSoulEditRequest{
				ProposedContent:  proposed,
				Reason:           api.NonEmptyPtr(reason),
				ExpectedRevision: api.NonEmptyPtr(expectedRevision),
				Wait:             wait,
			}
			if timeoutChanged {
				req.TimeoutSeconds = api.Ptr(timeoutSeconds)
			}
			var httpTimeout time.Duration
			if wait {
				waitCap := 300.0
				if timeoutChanged {
					waitCap = timeoutSeconds
				}
				httpTimeout = time.Duration(waitCap*float64(time.Second)) + clictx.WaitTimeoutBuffer
			}
			return rt.ExecMutation(cmd, proposeHint, clictx.MutationSpec{
				Method:    http.MethodPost,
				Path:      "/v1/bots/soul/propose",
				Body:      req,
				AgentOnly: true,
				Timeout:   httpTimeout,
			}, func(client *api.Client, _ clictx.CallerContext) (any, clictx.ResultOptions, error) {
				resp, callErr := client.ProposeBotSoulEdit(cmd.Context(), req)
				if callErr != nil {
					return nil, clictx.ResultOptions{}, callErr
				}
				opts := clictx.ResultOptions{}
				if strings.TrimSpace(resp.Status) == "pending" {
					opts.Guidance = "SOUL.md edit proposal submitted for human review. Present the approval item clearly to the owner and end this turn to wait for wakeup."
					if inboxID := strings.TrimSpace(resp.InboxItemId); inboxID != "" {
						opts.NextActions = []output.NextAction{
							{Command: "ello approvals show " + inboxID, Description: "Inspect approval card status"},
							{Command: "ello bot soul cancel " + inboxID, Description: "Cancel pending SOUL.md proposal"},
						}
					}
				}
				return resp, opts, nil
			})
		}),
	}
	proposeCmd.Flags().StringVar(&content, "content", "", "Proposed full SOUL.md content")
	proposeCmd.Flags().StringVar(&contentFile, "content-file", "", "Path to a local file containing proposed SOUL.md content")
	proposeCmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected SOUL.md revision or SHA-256 for optimistic locking")
	proposeCmd.Flags().StringVar(&reason, "reason", "", "Reason for proposing this SOUL.md change")
	proposeCmd.Flags().BoolVar(&wait, "wait", false, "Wait for owner approval or rejection")
	proposeCmd.Flags().Float64Var(&timeoutSeconds, "timeout", 300, "Wait timeout in seconds (1-3600); only used with --wait")

	var cancelReason string
	const cancelHint = "ello bot soul cancel <inbox_item_id> [--reason '...'] [--dry-run]"
	cancelCmd := &cobra.Command{
		Use:   "cancel <inbox_item_id>",
		Short: "Cancel a pending SOUL.md diff edit proposal created by the caller Bot (Agent Run)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(cancelHint, func(cmd *cobra.Command, args []string) error {
			inboxID := strings.TrimSpace(args[0])
			cleanReason := strings.TrimSpace(cancelReason)
			if err := clictx.Check(
				clictx.ResourceID("inbox_item_id", inboxID),
				clictx.TextInput("--reason", cancelReason),
			); err != nil {
				return err
			}
			dryBody := map[string]any{}
			if cleanReason != "" {
				dryBody["reason"] = cleanReason
			}
			return rt.ExecSimpleMutation(cmd, cancelHint, clictx.MutationSpec{
				Method:    http.MethodPost,
				Path:      "/v1/bots/soul/proposals/" + inboxID + "/cancel",
				Body:      dryBody,
				AgentOnly: true,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.CancelBotSoulEdit(cmd.Context(), &api.CancelBotSoulEditRequest{
					InboxItemId: inboxID,
					Reason:      api.NonEmptyPtr(cleanReason),
				})
			})
		}),
	}
	cancelCmd.Flags().StringVar(&cancelReason, "reason", "", "Optional cancellation reason")

	soulCmd.AddCommand(showCmd, proposeCmd, cancelCmd)
	return soulCmd
}

func newBotDeleteCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		yes                bool
		mode               string
		reassignTo         string
		allowOrphanArchive bool
	)
	const hint = "ello bot delete <id_or_name> --yes [--mode archive|hard] [--reassign-to <bot>] [--allow-orphan-archive] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "delete <id_or_name>",
		Short: "Archive or delete a Bot (host-only; requires --yes)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello bot delete")
			}
			target := strings.TrimSpace(args[0])
			cleanMode := strings.ToLower(strings.TrimSpace(mode))
			if err := clictx.Check(
				clictx.ResourceID("id_or_name", target),
				clictx.OneOf("--mode", cleanMode, []string{"archive", "hard"}),
			); err != nil {
				return err
			}
			if !yes {
				return clictx.ConflictErr(
					output.CodeConflict,
					"Bot deletion requires explicit --yes confirmation.",
					hint,
					map[string]any{"reason": "confirmation_required", "required_flag": "--yes", "target": target},
				)
			}
			dryBody := map[string]any{"mode": cleanMode}
			if strings.TrimSpace(reassignTo) != "" {
				dryBody["reassign_to_bot_id"] = strings.TrimSpace(reassignTo)
			}
			if allowOrphanArchive {
				dryBody["allow_orphan_archive"] = true
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:      http.MethodDelete,
				Path:        "/v1/bots/" + target,
				Body:        dryBody,
				HostOnlyCmd: "ello bot delete",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				botID, err := clictx.ResolveBotExact(cmd.Context(), client, target)
				if err != nil {
					return nil, err
				}
				reassignID := ""
				if strings.TrimSpace(reassignTo) != "" {
					reassignID, err = clictx.ResolveBotExact(cmd.Context(), client, strings.TrimSpace(reassignTo))
					if err != nil {
						var cliErr *clictx.CLIError
						if errors.As(err, &cliErr) && cliErr.Detail.Code == output.CodeNotFound {
							return nil, clictx.NotFoundErr(output.CodeNotFound, cliErr.Detail.Detail, hint, map[string]any{"entity": "bot", "reassign_to": reassignTo})
						}
						return nil, err
					}
				}
				return client.DeleteBot(cmd.Context(), &api.DeleteBotRequest{
					BotId:              botID,
					Mode:               cleanMode,
					ReassignToBotId:    reassignID,
					AllowOrphanArchive: allowOrphanArchive,
				})
			})
		}),
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm Bot deletion (required)")
	cmd.Flags().StringVar(&mode, "mode", "archive", "Deletion mode: archive|hard")
	cmd.Flags().StringVar(&reassignTo, "reassign-to", "", "Target Bot ID or name for hard-delete reassignment")
	cmd.Flags().BoolVar(&allowOrphanArchive, "allow-orphan-archive", false, "Allow archiving orphaned sessions during hard delete")
	return cmd
}

func newBotCreateCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &botCreateOptions{
		effort: "medium",
		perm:   "accept_edits",
	}
	const hint = "ello bot create --name '<name>' [--role '<role>'] [--harness native|claude|codex|agy] [--model '<id>'] [--soul-file <path>] [--offer] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a Bot directly on host, or propose via --offer in Agent runs",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runBotCreate(cmd, rt, opts, hint)
		}),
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

func runBotCreate(cmd *cobra.Command, rt *clictx.Runtime, opts *botCreateOptions, hint string) error {
	inAgentRun := rt.IsAgentRunEnv(cmd)
	if inAgentRun && !opts.offer {
		return clictx.ConflictErr(
			output.CodeConflict,
			"Direct bot creation is not permitted inside an Agent Run. Pass --offer to propose a Bot for human approval.",
			"ello bot create --offer --name '<name>' [--role '<role>'] [--harness native|claude|codex|agy]",
			map[string]any{"reason": "offer_required", "required_flag": "--offer"},
		)
	}
	if !inAgentRun && !opts.offer && rt.IsHostRestricted(cmd) {
		return clictx.HostOnlyErr("ello bot create")
	}

	resolvedHarness, err := clictx.ResolveStringAlias(opts.harness, opts.engine, "--harness", "--engine")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	resolvedSoul, _, err := clictx.ResolveTextOrFile(cmd, "soul", opts.soul, "soul-file", opts.soulFile, clictx.MaxLocalFileBytes)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	name := strings.TrimSpace(opts.name)
	if err := clictx.Check(
		clictx.Reject(!inAgentRun && opts.offer, "--offer requires an active Agent Run session; omit --offer on host to create directly via POST /v1/bots."),
		clictx.Required("--name", name),
		clictx.Reject(strings.HasPrefix(name, "@"), "Bot --name must not include an '@' prefix."),
		clictx.NoControl("--name", name),
		clictx.NoControl("--role", opts.role),
		clictx.OneOf("--harness", resolvedHarness, validBotEngines),
		clictx.RequiredOneOf("--effort", opts.effort, validBotEfforts),
		clictx.RequiredOneOf("--perm", opts.perm, validBotPerms),
		clictx.TextInput("--soul", resolvedSoul),
	); err != nil {
		return err
	}

	if inAgentRun {
		payload := &api.CreateBotOfferRequest{
			Name:                  name,
			Role:                  opts.role,
			AvatarRef:             api.NonEmptyPtr(opts.avatar),
			InitialSoul:           resolvedSoul,
			DefaultHarnessId:      api.NonEmptyPtr(resolvedHarness),
			DefaultModel:          api.NonEmptyPtr(opts.model),
			DefaultEffort:         opts.effort,
			DefaultFast:           opts.fast,
			DefaultPermissionMode: opts.perm,
			ProjectIds:            opts.projects,
			ConnectorIds:          opts.connectors,
		}
		return rt.ExecMutation(cmd, hint, clictx.MutationSpec{
			Method:    http.MethodPost,
			Path:      "/v1/bots/offer",
			Body:      payload,
			AgentOnly: true,
		}, func(client *api.Client, _ clictx.CallerContext) (any, clictx.ResultOptions, error) {
			resp, callErr := client.CreateBotOffer(cmd.Context(), payload)
			if callErr != nil {
				return nil, clictx.ResultOptions{}, callErr
			}
			return resp, clictx.ResultOptions{
				Guidance: "Bot creation offer submitted for human approval. Present the approval item clearly to the owner and end this turn to wait for wakeup.",
				NextActions: []output.NextAction{
					{Command: "ello approvals show " + resp.OfferId, Description: "Inspect Bot creation offer status"},
					{Command: "ello approvals cancel " + resp.OfferId, Description: "Cancel pending Bot offer"},
				},
			}, nil
		})
	}

	createReq := &api.CreateBotRequest{
		Name:                  name,
		Role:                  opts.role,
		AvatarRef:             api.NonEmptyPtr(opts.avatar),
		DefaultHarnessId:      resolvedHarness,
		DefaultModel:          api.NonEmptyPtr(opts.model),
		DefaultEffort:         opts.effort,
		DefaultFast:           opts.fast,
		DefaultPermissionMode: opts.perm,
		ProjectIds:            opts.projects,
		InitialSoul:           api.NonEmptyPtr(resolvedSoul),
	}
	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method:      http.MethodPost,
		Path:        "/v1/bots",
		Body:        createReq,
		HostOnlyCmd: "ello bot create",
	}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
		return client.CreateBot(cmd.Context(), createReq)
	})
}
