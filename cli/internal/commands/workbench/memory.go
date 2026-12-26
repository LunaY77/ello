package workbench

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var validMemoryScopes = []string{"bot", "project"}

type memorySearchJSONOutput struct {
	OK    bool                         `json:"ok"`
	Scope string                       `json:"scope"`
	Items []api.PublicMemorySearchItem `json:"items"`
	Hits  []api.PublicMemorySearchHit  `json:"hits"`
}

func newMemoryCmd(rt *clictx.Runtime) *cobra.Command {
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
	rt *clictx.Runtime,
	client *api.Client,
	caller *clictx.CallerContext,
	scope, botRef, projectRef, cmdPrefix string,
) (botID, projectID string, err error) {
	if scope == "bot" {
		target := strings.TrimSpace(botRef)
		if target == "" && caller != nil && caller.IsAgentRun {
			if err := rt.ResolveCallerIdentity(cmd.Context(), client, caller); err != nil {
				return "", "", err
			}
			target = caller.BotID
		}
		if target == "" {
			return "", "", clictx.ValidationErr("--bot <name|id> is required for --scope bot outside an active Agent Run.")
		}
		resolved, err := clictx.ResolveBotRef(cmd.Context(), client, target, "--bot")
		if err != nil {
			return "", "", err
		}
		return resolved, "", nil
	}
	resolvedPID, err := clictx.ResolveProjectID3Tier(cmd, rt, client, caller, projectRef, cmdPrefix)
	if err != nil {
		return "", "", err
	}
	return "", resolvedPID, nil
}

func resolveMemoryTopicArg(cmd *cobra.Command, args []string, topicFlag string) (string, error) {
	if len(args) == 1 && cmd.Flags().Changed("topic") {
		return "", clictx.ValidationErr("Provide either positional topic or --topic, not both.")
	}
	resolved := strings.TrimSpace(topicFlag)
	if len(args) == 1 {
		resolved = strings.TrimSpace(args[0])
	}
	return resolved, nil
}

func memoryDryRunPath(scope, botRef, projectRef, topic string) string {
	if scope == "bot" {
		return fmt.Sprintf("/v1/bots/%s/memory/%s", clictx.FirstNonEmpty(strings.TrimSpace(botRef), "<bot_id>"), topic)
	}
	return fmt.Sprintf("/v1/projects/%s/memory/%s", clictx.FirstNonEmpty(strings.TrimSpace(projectRef), "<project_id>"), topic)
}

func newMemoryListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		scope      string
		botRef     string
		projectRef string
		page       clictx.PaginationFlags
	)
	const hint = "ello memory list [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List memory topics within bot or project scope",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			rules := append(clictx.ValidatePagination(&page, 200),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory list")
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
					Cursor: strings.TrimSpace(page.Cursor),
					Limit:  api.PositiveInt32Ptr(page.Limit),
				})
				if lErr != nil {
					return lErr
				}
				if resp.Items == nil {
					resp.Items = []api.MemoryTopicItem{}
				}
				payload = resp
				nextCursor = api.DerefStr(resp.NextCursor)
			} else {
				resp, lErr := client.ListProjectMemory(cmd.Context(), &api.ListProjectMemoryRequest{
					ProjectId: projectID,
					Cursor:    strings.TrimSpace(page.Cursor),
					Limit:     api.PositiveInt32Ptr(page.Limit),
				})
				if lErr != nil {
					return lErr
				}
				if resp.Items == nil {
					resp.Items = []api.MemoryTopicItem{}
				}
				payload = resp
				nextCursor = api.DerefStr(resp.NextCursor)
			}
			return rt.WriteResult(cmd, payload, clictx.NextPageOptions("ello memory list --scope "+scope, nextCursor, page.Limit))
		}),
	}
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum topics to return (1-200)")
	return cmd
}

func newMemorySearchCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		query      string
		scope      string
		botRef     string
		projectRef string
		limit      int32
	)
	const hint = "ello memory search <query> [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--limit 10] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search memory entries within bot or project scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedQuery := strings.TrimSpace(query)
			if len(args) == 1 {
				resolvedQuery = strings.TrimSpace(args[0])
			}
			if err := clictx.Check(
				clictx.Reject(len(args) == 1 && cmd.Flags().Changed("query"), "Provide either positional query or --query, not both."),
				clictx.Required("query", resolvedQuery),
				clictx.NoControl("query", resolvedQuery),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
				clictx.IntRange("--limit", int(limit), 1, 50),
			); err != nil {
				return err
			}

			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			req := &api.PublicMemorySearchRequest{
				Query: resolvedQuery,
				Scope: scope,
				Limit: api.PositiveInt32Ptr(limit),
			}
			if !caller.IsAgentRun {
				botID, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory search")
				if rErr != nil {
					return rErr
				}
				req.BotId = api.NonEmptyPtr(botID)
				req.ProjectId = api.NonEmptyPtr(projectID)
			} else if scope == "project" && strings.TrimSpace(projectRef) != "" {
				_, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, "project", "", projectRef, "ello memory search")
				if rErr != nil {
					return rErr
				}
				req.ProjectId = api.NonEmptyPtr(projectID)
			}
			resp, err := client.SearchPublicMemory(cmd.Context(), req)
			if err != nil {
				return err
			}
			items := resp.Items
			if items == nil {
				items = []api.PublicMemorySearchItem{}
			}
			hits := resp.Hits
			if hits == nil {
				hits = []api.PublicMemorySearchHit{}
			}
			return rt.WriteResult(cmd, memorySearchJSONOutput{
				OK:    true,
				Scope: resp.Scope,
				Items: items,
				Hits:  hits,
			})
		}),
	}
	cmd.Flags().StringVarP(&query, "query", "q", "", "Search keywords")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	cmd.Flags().Int32Var(&limit, "limit", 10, "Maximum results to return (1-50)")
	return cmd
}

func newMemoryReadCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		topic      string
		scope      string
		botRef     string
		projectRef string
	)
	const hint = "ello memory read <topic> [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "read [topic]",
		Short: "Read a memory topic and its revision",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedTopic, err := resolveMemoryTopicArg(cmd, args, topic)
			if err != nil {
				return err
			}
			if err := clictx.Check(
				clictx.ResourceID("topic", resolvedTopic),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
			); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory read")
			if err != nil {
				return err
			}
			var resp *api.MemoryTopicDetail
			if scope == "bot" {
				resp, err = client.GetBotMemoryTopic(cmd.Context(), &api.GetBotMemoryTopicRequest{BotId: botID, Topic: resolvedTopic})
			} else {
				resp, err = client.GetProjectMemoryTopic(cmd.Context(), &api.GetProjectMemoryTopicRequest{ProjectId: projectID, Topic: resolvedTopic})
			}
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	return cmd
}

func newMemoryWriteCmd(rt *clictx.Runtime) *cobra.Command {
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
	const hint = "ello memory write <topic> (--content '<md>' | --content-file <path> | --stdin) [--expected-revision '<rev>'] [--scope bot|project] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "write [topic]",
		Short: "Write or update a memory topic in bot or project scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedTopic, err := resolveMemoryTopicArg(cmd, args, topic)
			if err != nil {
				return err
			}
			resolvedContent, _, err := clictx.ResolveTextFileOrStdin(cmd, "content", content, "content-file", contentFile, fromStdin, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("topic", resolvedTopic),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
				clictx.NoControl("--expected-revision", expectedRevision),
				clictx.Reject(resolvedContent == "", "--content (or --content-file / --stdin) is required."),
				clictx.TextInput("--content", resolvedContent),
			); err != nil {
				return err
			}

			cleanRev := strings.TrimSpace(expectedRevision)
			dryBody := map[string]any{"content": resolvedContent}
			if cleanRev != "" {
				dryBody["expected_revision"] = cleanRev
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPut,
				Path:   memoryDryRunPath(scope, botRef, projectRef, resolvedTopic),
				Body:   dryBody,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory write")
				if err != nil {
					return nil, err
				}
				if scope == "bot" {
					return client.PutBotMemoryTopic(cmd.Context(), &api.PutBotMemoryTopicRequest{
						BotId:            botID,
						Topic:            resolvedTopic,
						Content:          api.Ptr(resolvedContent),
						ExpectedRevision: api.NonEmptyPtr(cleanRev),
					})
				}
				return client.PutProjectMemoryTopic(cmd.Context(), &api.PutProjectMemoryTopicRequest{
					ProjectId:        projectID,
					Topic:            resolvedTopic,
					Content:          api.Ptr(resolvedContent),
					ExpectedRevision: api.NonEmptyPtr(cleanRev),
				})
			})
		}),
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

func newMemoryDeleteCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		topic            string
		expectedRevision string
		scope            string
		botRef           string
		projectRef       string
	)
	const hint = "ello memory delete <topic> [--scope bot|project] [--expected-revision <rev>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "delete [topic]",
		Short: "Delete a memory topic within bot or project scope",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedTopic, err := resolveMemoryTopicArg(cmd, args, topic)
			if err != nil {
				return err
			}
			if err := clictx.Check(
				clictx.ResourceID("topic", resolvedTopic),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
				clictx.NoControl("--expected-revision", expectedRevision),
			); err != nil {
				return err
			}
			cleanRev := strings.TrimSpace(expectedRevision)
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   memoryDryRunPath(scope, botRef, projectRef, resolvedTopic),
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, projectID, err := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory delete")
				if err != nil {
					return nil, err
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
						return nil, err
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
					return nil, err
				}
				return map[string]any{"ok": true, "topic": resolvedTopic, "scope": scope, "deleted": true}, nil
			})
		}),
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Optional expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	return cmd
}
