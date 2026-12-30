package workbench

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var (
	validMemoryScopes       = []string{"bot", "project"}
	validMemoryTypes        = []string{"user", "feedback", "project", "reference"}
	validMemoryMaintenances = []string{"auto", "manual"}
)

const maxMemoryDescriptionRunes = 120

type memorySearchJSONOutput struct {
	OK    bool                         `json:"ok"`
	Scope string                       `json:"scope"`
	Items []api.PublicMemorySearchItem `json:"items"`
	Hits  []api.PublicMemorySearchHit  `json:"hits"`
}

func newMemoryCmd(rt *clictx.Runtime) *cobra.Command {
	memCmd := &cobra.Command{
		Use:   "memory",
		Short: "List, search, read, write, patch, archive, tidy, rebuild, and delete memory topics",
	}
	memCmd.AddCommand(
		newMemoryListCmd(rt),
		newMemorySearchCmd(rt),
		newMemoryReadCmd(rt),
		newMemoryWriteCmd(rt),
		newMemoryPatchCmd(rt),
		newMemoryArchiveCmd(rt),
		newMemoryRestoreCmd(rt),
		newMemoryTidyCmd(rt),
		newMemoryRebuildCmd(rt),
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
		if target == "" {
			if caller == nil || !caller.IsAgentRun {
				return "", "", clictx.HostIdentityErr("--bot <name>", cmdPrefix+" --bot <name>")
			}
			if err := rt.ResolveCallerIdentity(cmd.Context(), client, caller); err != nil {
				return "", "", err
			}
			return caller.BotID, "", nil
		}
		resolved, err := clictx.ResolveBotExact(cmd.Context(), client, target)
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
		scope           string
		botRef          string
		projectRef      string
		includeArchived bool
		page            clictx.PaginationFlags
	)
	const hint = "ello memory list [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--include-archived] [--limit 50] [--cursor <c>] [--fields <cols>]"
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
			var includeArchPtr *bool
			if includeArchived {
				includeArchPtr = api.Ptr(true)
			}
			var (
				payload    any
				nextCursor string
			)
			if scope == "bot" {
				resp, lErr := client.ListBotMemory(cmd.Context(), &api.ListBotMemoryRequest{
					BotId:           botID,
					Cursor:          strings.TrimSpace(page.Cursor),
					Limit:           api.PositiveInt32Ptr(page.Limit),
					IncludeArchived: includeArchPtr,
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
					ProjectId:       projectID,
					Cursor:          strings.TrimSpace(page.Cursor),
					Limit:           api.PositiveInt32Ptr(page.Limit),
					IncludeArchived: includeArchPtr,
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
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "Include archived and superseded topics")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum topics to return (1-200)")
	return cmd
}

func newMemorySearchCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		query           string
		scope           string
		botRef          string
		projectRef      string
		limit           int32
		includeArchive  bool
		includeSessions bool
	)
	const hint = "ello memory search <query> [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--include-archive] [--include-sessions] [--limit 10] [--fields <cols>]"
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
			if includeArchive {
				req.IncludeArchive = api.Ptr(true)
			}
			if includeSessions {
				req.IncludeSessions = api.Ptr(true)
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
	cmd.Flags().BoolVar(&includeArchive, "include-archive", false, "Include archived and superseded memory topics in search results")
	cmd.Flags().BoolVar(&includeSessions, "include-sessions", false, "Include indexed session dialogue transcripts in bot-scope search results")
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

// extractFrontmatterForWrite splits optional leading YAML frontmatter from
// Markdown content so callers combining --description with frontmatter-bearing
// files still pass clean body text and preserve frontmatter metadata fallbacks.
func extractFrontmatterForWrite(raw string) (body, fmType, fmMaint string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmedLeft := strings.TrimLeft(normalized, "\ufeff")
	if !strings.HasPrefix(trimmedLeft, "---\n") {
		return raw, "", ""
	}
	rest := trimmedLeft[len("---\n"):]
	endIdx := strings.Index(rest, "\n---\n")
	bodyStart := 0
	if endIdx >= 0 {
		bodyStart = endIdx + len("\n---\n")
	} else if strings.HasSuffix(rest, "\n---") {
		endIdx = len(rest) - len("\n---")
		bodyStart = len(rest)
	} else {
		return raw, "", ""
	}
	header := rest[:endIdx]
	for line := range strings.SplitSeq(header, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(key))
		v := strings.Trim(strings.TrimSpace(val), `"'`)
		switch k {
		case "type":
			fmType = v
		case "maintenance":
			fmMaint = v
		}
	}
	return strings.TrimLeft(rest[bodyStart:], "\n"), fmType, fmMaint
}

func newMemoryWriteCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		topic            string
		content          string
		contentFile      string
		fromStdin        bool
		memType          string
		description      string
		maintenance      string
		expectedRevision string
		scope            string
		botRef           string
		projectRef       string
	)
	const hint = "ello memory write <topic> (--content '<md>' | --content-file <path> | --stdin) [--type user|feedback|project|reference] [--description '<summary>'] [--maintenance auto|manual] [--expected-revision '<rev>'] [--scope bot|project] [--dry-run]"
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
			cleanType := strings.ToLower(strings.TrimSpace(memType))
			cleanDesc := strings.TrimSpace(description)
			cleanMaint := strings.ToLower(strings.TrimSpace(maintenance))
			if err := clictx.Check(
				clictx.ResourceID("topic", resolvedTopic),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OneOf("--type", cleanType, validMemoryTypes),
				clictx.OneOf("--maintenance", cleanMaint, validMemoryMaintenances),
				clictx.NoControl("--description", cleanDesc),
				clictx.Reject(utf8.RuneCountInString(cleanDesc) > maxMemoryDescriptionRunes, fmt.Sprintf("--description must be at most %d characters.", maxMemoryDescriptionRunes)),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
				clictx.NoControl("--expected-revision", expectedRevision),
				clictx.Reject(resolvedContent == "", "--content (or --content-file / --stdin) is required."),
				clictx.TextInput("--content", resolvedContent),
			); err != nil {
				return err
			}

			cleanRev := strings.TrimSpace(expectedRevision)
			dryBody := map[string]any{}
			var (
				structuredBody  string
				structuredType  string
				structuredMaint string
			)
			if cleanDesc != "" {
				// Structured PUT path: server requires description + type + body.
				extractedBody, fmType, fmMaint := extractFrontmatterForWrite(resolvedContent)
				structuredBody = strings.TrimSpace(extractedBody)
				if structuredBody == "" {
					return clictx.ValidationErr("--content body must not be empty when --description is set.")
				}
				structuredType = clictx.FirstNonEmpty(cleanType, strings.ToLower(strings.TrimSpace(fmType)))
				if structuredType == "" {
					if scope == "project" {
						structuredType = "project"
					} else {
						structuredType = "reference"
					}
				}
				structuredMaint = clictx.FirstNonEmpty(cleanMaint, strings.ToLower(strings.TrimSpace(fmMaint)))
				dryBody["description"] = cleanDesc
				dryBody["type"] = structuredType
				dryBody["body"] = structuredBody
				if structuredMaint != "" {
					dryBody["maintenance"] = structuredMaint
				}
			} else {
				// Raw content path: preserves server-side YAML frontmatter parsing while forwarding explicit overrides.
				dryBody["content"] = resolvedContent
				if cleanType != "" {
					dryBody["type"] = cleanType
				}
				if cleanMaint != "" {
					dryBody["maintenance"] = cleanMaint
				}
			}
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
					req := &api.PutBotMemoryTopicRequest{
						BotId:            botID,
						Topic:            resolvedTopic,
						ExpectedRevision: api.NonEmptyPtr(cleanRev),
					}
					if cleanDesc != "" {
						req.Description = cleanDesc
						req.Type = structuredType
						req.Body = structuredBody
						req.Maintenance = api.NonEmptyPtr(structuredMaint)
					} else {
						req.Content = api.Ptr(resolvedContent)
						req.Type = cleanType
						req.Maintenance = api.NonEmptyPtr(cleanMaint)
					}
					return client.PutBotMemoryTopic(cmd.Context(), req)
				}
				req := &api.PutProjectMemoryTopicRequest{
					ProjectId:        projectID,
					Topic:            resolvedTopic,
					ExpectedRevision: api.NonEmptyPtr(cleanRev),
				}
				if cleanDesc != "" {
					req.Description = cleanDesc
					req.Type = structuredType
					req.Body = structuredBody
					req.Maintenance = api.NonEmptyPtr(structuredMaint)
				} else {
					req.Content = api.Ptr(resolvedContent)
					req.Type = cleanType
					req.Maintenance = api.NonEmptyPtr(cleanMaint)
				}
				return client.PutProjectMemoryTopic(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Target memory topic name")
	cmd.Flags().StringVarP(&content, "content", "c", "", "Markdown content to write (supports optional YAML frontmatter)")
	cmd.Flags().StringVar(&contentFile, "content-file", "", "Path to a local file containing Markdown content")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "Read Markdown content from standard input")
	cmd.Flags().StringVar(&memType, "type", "", "Optional memory category: user|feedback|project|reference")
	cmd.Flags().StringVar(&description, "description", "", "Optional one-line index summary (1-120 chars)")
	cmd.Flags().StringVar(&maintenance, "maintenance", "", "Optional maintenance policy: auto|manual")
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

func newMemoryPatchCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		topic            string
		oldText          string
		oldTextFile      string
		newText          string
		newTextFile      string
		expectedRevision string
		scope            string
		botRef           string
		projectRef       string
	)
	const hint = "ello memory patch <topic> (--old-text '<str>' | --old-text-file <path>) (--new-text '<str>' | --new-text-file <path>) [--expected-revision '<rev>'] [--scope bot|project] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "patch [topic]",
		Short: "Apply an exact single-occurrence text replacement to a memory topic",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedTopic, err := resolveMemoryTopicArg(cmd, args, topic)
			if err != nil {
				return err
			}
			resolvedOld, _, err := clictx.ResolveTextOrFile(cmd, "old-text", oldText, "old-text-file", oldTextFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			resolvedNew, _, err := clictx.ResolveTextOrFile(cmd, "new-text", newText, "new-text-file", newTextFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("topic", resolvedTopic),
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
				clictx.NoControl("--expected-revision", expectedRevision),
				clictx.Reject(resolvedOld == "", "--old-text (or --old-text-file) is required."),
				clictx.TextInput("--old-text", resolvedOld),
				clictx.TextInput("--new-text", resolvedNew),
			); err != nil {
				return err
			}

			cleanRev := strings.TrimSpace(expectedRevision)
			dryBody := map[string]any{
				"old_text": resolvedOld,
				"new_text": resolvedNew,
			}
			if cleanRev != "" {
				dryBody["expected_revision"] = cleanRev
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   memoryDryRunPath(scope, botRef, projectRef, resolvedTopic) + "/patch",
				Body:   dryBody,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory patch")
				if rErr != nil {
					return nil, rErr
				}
				if scope == "bot" {
					return client.PatchBotMemoryTopic(cmd.Context(), &api.PatchBotMemoryTopicRequest{
						BotId:            botID,
						Topic:            resolvedTopic,
						OldText:          resolvedOld,
						NewText:          resolvedNew,
						ExpectedRevision: api.NonEmptyPtr(cleanRev),
					})
				}
				return client.PatchProjectMemoryTopic(cmd.Context(), &api.PatchProjectMemoryTopicRequest{
					ProjectId:        projectID,
					Topic:            resolvedTopic,
					OldText:          resolvedOld,
					NewText:          resolvedNew,
					ExpectedRevision: api.NonEmptyPtr(cleanRev),
				})
			})
		}),
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Target memory topic name")
	cmd.Flags().StringVar(&oldText, "old-text", "", "Exact substring to replace (must occur once)")
	cmd.Flags().StringVar(&oldTextFile, "old-text-file", "", "Path to a local file containing the exact substring to replace")
	cmd.Flags().StringVar(&newText, "new-text", "", "Replacement text")
	cmd.Flags().StringVar(&newTextFile, "new-text-file", "", "Path to a local file containing replacement text")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	return cmd
}

func newMemoryArchiveCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		topic            string
		supersededBy     string
		reason           string
		expectedRevision string
		scope            string
		botRef           string
		projectRef       string
	)
	const hint = "ello memory archive <topic> [--superseded-by <slug>] [--reason '<text>'] [--expected-revision '<rev>'] [--scope bot|project] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "archive [topic]",
		Short: "Archive or supersede a memory topic into memory/archive/",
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
				clictx.OptionalResourceID("--superseded-by", supersededBy),
				clictx.NoControl("--reason", reason),
				clictx.NoControl("--expected-revision", expectedRevision),
			); err != nil {
				return err
			}

			cleanRev := strings.TrimSpace(expectedRevision)
			cleanSuperseded := strings.TrimSpace(supersededBy)
			cleanReason := strings.TrimSpace(reason)
			dryBody := map[string]any{}
			if cleanRev != "" {
				dryBody["expected_revision"] = cleanRev
			}
			if cleanSuperseded != "" {
				dryBody["superseded_by"] = cleanSuperseded
			}
			if cleanReason != "" {
				dryBody["reason"] = cleanReason
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   memoryDryRunPath(scope, botRef, projectRef, resolvedTopic) + "/archive",
				Body:   dryBody,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory archive")
				if rErr != nil {
					return nil, rErr
				}
				if scope == "bot" {
					return client.ArchiveBotMemoryTopic(cmd.Context(), &api.ArchiveBotMemoryTopicRequest{
						BotId:            botID,
						Topic:            resolvedTopic,
						ExpectedRevision: api.NonEmptyPtr(cleanRev),
						SupersededBy:     api.NonEmptyPtr(cleanSuperseded),
						Reason:           api.NonEmptyPtr(cleanReason),
					})
				}
				return client.ArchiveProjectMemoryTopic(cmd.Context(), &api.ArchiveProjectMemoryTopicRequest{
					ProjectId:        projectID,
					Topic:            resolvedTopic,
					ExpectedRevision: api.NonEmptyPtr(cleanRev),
					SupersededBy:     api.NonEmptyPtr(cleanSuperseded),
					Reason:           api.NonEmptyPtr(cleanReason),
				})
			})
		}),
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Memory topic name to archive")
	cmd.Flags().StringVar(&supersededBy, "superseded-by", "", "Optional replacement topic slug (marks status=superseded)")
	cmd.Flags().StringVar(&reason, "reason", "", "Optional note appended to memory/archive.md")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected revision for optimistic locking")
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	return cmd
}

func newMemoryRestoreCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		topic            string
		expectedRevision string
		botRef           string
	)
	const hint = "ello memory restore <topic> [--bot <name|id>] [--expected-revision '<rev>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "restore [topic]",
		Short: "Restore an archived Bot memory topic back to active status",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedTopic, err := resolveMemoryTopicArg(cmd, args, topic)
			if err != nil {
				return err
			}
			if err := clictx.Check(
				clictx.ResourceID("topic", resolvedTopic),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.NoControl("--expected-revision", expectedRevision),
			); err != nil {
				return err
			}
			cleanRev := strings.TrimSpace(expectedRevision)
			dryBody := map[string]any{}
			if cleanRev != "" {
				dryBody["expected_revision"] = cleanRev
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   memoryDryRunPath("bot", botRef, "", resolvedTopic) + "/restore",
				Body:   dryBody,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, _, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, "bot", botRef, "", "ello memory restore")
				if rErr != nil {
					return nil, rErr
				}
				return client.RestoreBotMemoryTopic(cmd.Context(), &api.RestoreBotMemoryTopicRequest{
					BotId:            botID,
					Topic:            resolvedTopic,
					ExpectedRevision: api.NonEmptyPtr(cleanRev),
				})
			})
		}),
	}
	cmd.Flags().StringVarP(&topic, "topic", "t", "", "Archived Bot memory topic name")
	cmd.Flags().StringVar(&expectedRevision, "expected-revision", "", "Expected revision for optimistic locking")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (outside Agent runs)")
	return cmd
}

func newMemoryTidyCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		botRef    string
		sessionID string
	)
	const hint = "ello memory tidy [--bot <name|id>] [--session <session_id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "tidy",
		Short: "Trigger a snapshot-backed structured memory tidy run for a Bot",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--session", sessionID),
			); err != nil {
				return err
			}
			cleanSession := strings.TrimSpace(sessionID)
			dryBody := map[string]any{}
			if cleanSession != "" {
				dryBody["session_id"] = cleanSession
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPost,
				Path:    fmt.Sprintf("/v1/bots/%s/memory/tidy", clictx.FirstNonEmpty(strings.TrimSpace(botRef), "<bot_id>")),
				Body:    dryBody,
				Timeout: 120 * time.Second,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, _, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, "bot", botRef, "", "ello memory tidy")
				if rErr != nil {
					return nil, rErr
				}
				return client.TriggerBotMemoryTidy(cmd.Context(), &api.TriggerBotMemoryTidyRequest{
					BotId:     botID,
					SessionId: api.NonEmptyPtr(cleanSession),
				})
			})
		}),
	}
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (outside Agent runs)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Optional specific session ID to inspect")
	return cmd
}

func newMemoryRebuildCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		scope      string
		botRef     string
		projectRef string
	)
	const hint = "ello memory rebuild [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "rebuild",
		Short: "Deterministically rebuild SQLite FTS5 derived tables and MEMORY.md from Markdown sources",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.RequiredOneOf("--scope", scope, validMemoryScopes),
				clictx.OptionalResourceID("--bot", botRef),
				clictx.OptionalResourceID("--project", projectRef),
			); err != nil {
				return err
			}
			dryPath := fmt.Sprintf("/v1/bots/%s/memory/rebuild", clictx.FirstNonEmpty(strings.TrimSpace(botRef), "<bot_id>"))
			if scope == "project" {
				dryPath = fmt.Sprintf("/v1/projects/%s/memory/rebuild", clictx.FirstNonEmpty(strings.TrimSpace(projectRef), "<project_id>"))
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPost,
				Path:    dryPath,
				Timeout: 60 * time.Second,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				botID, projectID, rErr := resolveMemoryScopeTarget(cmd, rt, client, &caller, scope, botRef, projectRef, "ello memory rebuild")
				if rErr != nil {
					return nil, rErr
				}
				if scope == "bot" {
					return client.RebuildBotMemory(cmd.Context(), &api.RebuildBotMemoryRequest{
						BotId: botID,
					})
				}
				return client.RebuildProjectMemory(cmd.Context(), &api.RebuildProjectMemoryRequest{
					ProjectId: projectID,
				})
			})
		}),
	}
	cmd.Flags().StringVar(&scope, "scope", "bot", "Memory scope: bot|project")
	cmd.Flags().StringVar(&botRef, "bot", "", "Bot name or ID (for --scope bot outside Agent runs)")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project name or ID (for --scope project)")
	return cmd
}
