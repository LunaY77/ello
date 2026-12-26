package collab

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

var (
	validItemPriorities  = []string{"p0", "p1", "p2", "p3"}
	validItemStatuses    = []string{"planned", "in_progress", "needs_you", "waiting", "done", "cancelled"}
	validItemShareAccess = []string{"read", "write"}
)

const maxItemCommentBodyRunes = 16000

type workItemUpdateOutput struct {
	*api.WorkItemView
	ChangedFields []string `json:"changed_fields"`
}

// workItemListJSONOutput guarantees `"items": []` and `"has_more": false` are
// always serialized on empty work item list responses.
type workItemListJSONOutput struct {
	Items      []api.WorkItemView `json:"items"`
	NextCursor string             `json:"next_cursor,omitempty"`
	HasMore    bool               `json:"has_more"`
}

func newItemsCmd(rt *clictx.Runtime) *cobra.Command {
	itemsCmd := &cobra.Command{
		Use:   "items",
		Short: "Manage flat cross-Bot work items and shared item artifacts",
	}
	itemsCmd.AddCommand(
		newItemsListCmd(rt),
		newItemsShowCmd(rt),
		newItemsCreateCmd(rt),
		newItemsUpdateCmd(rt),
		newItemsDoneCmd(rt),
		newItemsCommentCmd(rt),
		newItemsProgressCmd(rt),
		newItemsAttachmentCmd(rt),
		newItemsArtifactsCmd(rt),
		newItemsShareCmd(rt),
		newItemsUnshareCmd(rt),
		newItemsDeleteCmd(rt),
	)
	return itemsCmd
}

func newItemsListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		status       string
		ownerBot     string
		projectID    string
		parentItemID string
		sessionID    string
		rootOnly     bool
		q            string
		page         clictx.PaginationFlags
	)
	const hint = "ello items list [--status in_progress] [--bot <id_or_name>] [--parent <id>] [--session <sid>] [--root-only] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List work items visible within the active caller scope",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			rules := append(clictx.ValidatePagination(&page, 200),
				clictx.OneOf("--status", status, validItemStatuses),
				clictx.OptionalResourceID("--project", projectID),
				clictx.OptionalResourceID("--parent", parentItemID),
				clictx.OptionalResourceID("--session", sessionID),
				clictx.NoControl("--q", q),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedOwner := strings.TrimSpace(ownerBot)
			if !caller.IsAgentRun && resolvedOwner != "" && !strings.HasPrefix(resolvedOwner, "bot_") {
				resolvedOwner, err = clictx.ResolveBotRef(cmd.Context(), client, resolvedOwner, "--bot")
				if err != nil {
					return err
				}
			}
			resp, err := client.ListWorkItems(cmd.Context(), &api.ListWorkItemsRequest{
				Status:       status,
				OwnerBotId:   resolvedOwner,
				ProjectId:    strings.TrimSpace(projectID),
				ParentItemId: strings.TrimSpace(parentItemID),
				SessionId:    api.NonEmptyPtr(sessionID),
				RootOnly:     rootOnly,
				Q:            q,
				Cursor:       page.Cursor,
				Limit:        api.PositiveInt32Ptr(page.Limit),
			})
			if err != nil {
				return err
			}
			items := resp.Items
			if items == nil {
				items = []api.WorkItemView{}
			}
			nextCur := api.DerefStr(resp.NextCursor)
			return rt.WriteResult(cmd, workItemListJSONOutput{
				Items:      items,
				NextCursor: nextCur,
				HasMore:    resp.HasMore,
			}, clictx.NextPageOptions("ello items list", nextCur, page.Limit))
		}),
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter by work item status")
	cmd.Flags().StringVar(&ownerBot, "bot", "", "Filter by owner Bot ID or name")
	cmd.Flags().StringVar(&projectID, "project", "", "Filter by project ID")
	cmd.Flags().StringVar(&parentItemID, "parent", "", "Filter by parent work item ID")
	cmd.Flags().StringVar(&sessionID, "session", "", "Filter by bound or originating session ID")
	cmd.Flags().BoolVar(&rootOnly, "root-only", false, "List top-level work items only")
	cmd.Flags().StringVar(&q, "q", "", "Keyword search query")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum work items to return (1-200)")
	return cmd
}

func newItemsShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello items show <item_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "show <item_id>",
		Short: "Show detailed metadata, links, and dependencies for a work item",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("item_id", itemID)); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItem(cmd.Context(), &api.GetWorkItemRequest{ItemId: itemID})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
}

func newItemsCreateCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		title          string
		description    string
		doneMeans      string
		owner          string
		parentItemID   string
		projectID      string
		worktreeID     string
		delegationID   string
		priority       string
		status         string
		dependsOn      []string
		idempotencyKey string
	)
	const hint = "ello items create --title '<title>' [--owner '<Bot Name>'] [--priority p2] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a work item and optionally assign an owner Bot",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if status == "needs_you" {
				return clictx.InvalidRequestErr(
					"Cannot create a work item directly with --status needs_you; orphan needs_you items without a decision card are not allowed.",
					"Create the work item with --status planned or --status in_progress first, then send an interactive decision card via 'ello ask --question \"...\"'.",
					map[string]any{"reason": "invalid_args"},
				)
			}
			normalizedDeps := clictx.NormalizeCSVFlags(dependsOn)
			rules := []clictx.Rule{
				clictx.Required("--title", title),
				clictx.NoControl("--title", title),
				clictx.TextInput("--description", description),
				clictx.TextInput("--done-means", doneMeans),
				clictx.RequiredOneOf("--priority", priority, validItemPriorities),
				clictx.RequiredOneOf("--status", status, validItemStatuses),
				clictx.OptionalResourceID("--parent", parentItemID),
				clictx.OptionalResourceID("--project", projectID),
				clictx.OptionalResourceID("--worktree", worktreeID),
				clictx.OptionalResourceID("--delegation", delegationID),
				clictx.IdempotencyKey(idempotencyKey),
			}
			for _, dep := range normalizedDeps {
				rules = append(rules, clictx.ResourceID("--depends-on", dep))
			}
			if err := clictx.Check(rules...); err != nil {
				return err
			}

			cleanOwner := strings.TrimSpace(owner)
			req := &api.CreateWorkItemRequest{
				Title:            strings.TrimSpace(title),
				Description:      description,
				DoneMeans:        doneMeans,
				OwnerBotId:       cleanOwner,
				Owner:            api.NonEmptyPtr(cleanOwner),
				ParentItemId:     api.NonEmptyPtr(parentItemID),
				ProjectId:        api.NonEmptyPtr(projectID),
				WorktreeId:       api.NonEmptyPtr(worktreeID),
				SwarmTaskId:      api.NonEmptyPtr(delegationID),
				Priority:         priority,
				Status:           status,
				DependsOnItemIds: normalizedDeps,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/items",
				IdempotencyKey: idempotencyKey,
				Body:           req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if !caller.IsAgentRun && cleanOwner != "" && !strings.HasPrefix(cleanOwner, "bot_") {
					resolvedOwner, err := clictx.ResolveBotRef(cmd.Context(), client, cleanOwner, "--owner")
					if err != nil {
						return nil, err
					}
					req.OwnerBotId = resolvedOwner
					req.Owner = api.Ptr(resolvedOwner)
				}
				return client.CreateWorkItem(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&title, "title", "", "Work item title")
	cmd.Flags().StringVar(&description, "description", "", "Work item description")
	cmd.Flags().StringVar(&doneMeans, "done-means", "", "Completion criteria")
	cmd.Flags().StringVar(&owner, "owner", "", "Owner Bot ID or name")
	cmd.Flags().StringVar(&parentItemID, "parent", "", "Parent work item ID")
	cmd.Flags().StringVar(&projectID, "project", "", "Associated project ID")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Associated worktree ID")
	cmd.Flags().StringVar(&delegationID, "delegation", "", "Associated delegation ID")
	cmd.Flags().StringVar(&priority, "priority", "p2", "Priority: p0|p1|p2|p3")
	cmd.Flags().StringVar(&status, "status", "planned", "Initial status: planned|in_progress|waiting|done|cancelled")
	cmd.Flags().StringArrayVar(&dependsOn, "depends-on", nil, "Prerequisite work item ID (repeatable)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

type workItemUpdateSpec struct {
	itemID        string
	expectedRev   int64
	status        string
	owner         string
	title         string
	description   string
	doneMeans     string
	waitingNote   string
	priority      string
	force         bool
	forceReason   string
	changedFields []string
}

func updateWorkItem(ctx context.Context, cmd *cobra.Command, rt *clictx.Runtime, spec workItemUpdateSpec, hint string) error {
	changed := spec.changedFields
	if changed == nil {
		changed = []string{}
	}
	if rt.IsAgentRunEnv(cmd) && spec.force {
		return clictx.AuthErr(
			output.CodeAuthHostTokenRequired,
			"--force is restricted to host operators and cannot be used in an Agent Run.",
			hint,
			nil,
		)
	}

	cleanOwner := strings.TrimSpace(spec.owner)
	req := &api.UpdateWorkItemRequest{
		ItemId:           spec.itemID,
		ExpectedRevision: spec.expectedRev,
		Status:           api.NonEmptyPtr(spec.status),
		OwnerBotId:       api.NonEmptyPtr(cleanOwner),
		Owner:            api.NonEmptyPtr(cleanOwner),
		Title:            api.NonEmptyPtr(spec.title),
		Description:      api.NonEmptyPtr(spec.description),
		DoneMeans:        api.NonEmptyPtr(spec.doneMeans),
		WaitingNote:      api.NonEmptyPtr(spec.waitingNote),
		Priority:         api.NonEmptyPtr(spec.priority),
		ForceReason:      api.NonEmptyPtr(spec.forceReason),
	}
	if spec.force {
		req.Force = api.Ptr(true)
	}
	if req.ExpectedRevision < 1 {
		req.ExpectedRevision = 0
	}

	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method: http.MethodPatch,
		Path:   "/v1/items/" + spec.itemID,
		Body:   req,
	}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
		if !caller.IsAgentRun && cleanOwner != "" && !strings.HasPrefix(cleanOwner, "bot_") {
			resolvedOwner, err := clictx.ResolveBotRef(ctx, client, cleanOwner, "--owner")
			if err != nil {
				return nil, err
			}
			req.OwnerBotId = api.Ptr(resolvedOwner)
			req.Owner = api.Ptr(resolvedOwner)
		}

		if caller.IsAgentRun {
			// When --expected-revision is omitted in Agent Run mode, ExpectedRevision=0
			// is omitted on the wire so the server runs atomic auto-revision CAS.
			resp, err := client.UpdateWorkItem(ctx, req)
			if err != nil && spec.expectedRev < 1 && isRevisionConflictAPIError(err) {
				resp, err = client.UpdateWorkItem(ctx, req)
			}
			if err != nil {
				return nil, err
			}
			return workItemUpdateOutput{WorkItemView: resp, ChangedFields: changed}, nil
		}

		if req.ExpectedRevision < 1 {
			detail, err := client.GetWorkItem(ctx, &api.GetWorkItemRequest{ItemId: spec.itemID})
			if err != nil {
				return nil, err
			}
			if detail.Revision < 1 {
				return nil, clictx.RetryableErr(
					output.CodeUpstreamError,
					"Cannot determine current item revision.",
					hint,
					map[string]any{"reason": "invalid_item_response"},
				)
			}
			req.ExpectedRevision = detail.Revision
		}
		resp, err := client.UpdateWorkItem(ctx, req)
		if err != nil {
			return nil, err
		}
		return workItemUpdateOutput{WorkItemView: resp, ChangedFields: changed}, nil
	})
}

func collectUpdatedItemFields(cmd *cobra.Command) []string {
	flagMap := [][2]string{
		{"status", "status"},
		{"owner", "owner"},
		{"title", "title"},
		{"description", "description"},
		{"done-means", "done_means"},
		{"waiting-note", "waiting_note"},
		{"priority", "priority"},
	}
	changed := make([]string, 0, len(flagMap))
	for _, pair := range flagMap {
		if cmd.Flags().Changed(pair[0]) {
			changed = append(changed, pair[1])
		}
	}
	return changed
}

func newItemsUpdateCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		expectedRev int64
		status      string
		owner       string
		title       string
		description string
		doneMeans   string
		waitingNote string
		priority    string
	)
	const hint = "ello items update <item_id> [--expected-revision <n>] [--status in_progress] [--owner '<Bot Name>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "update <item_id>",
		Short: "Update a work item (auto-resolving current revision if --expected-revision is omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			if status == "needs_you" {
				return clictx.InvalidRequestErr(
					"Cannot transition a work item directly to --status needs_you; orphan needs_you items without a linked decision card are not allowed.",
					"Use 'ello ask --question \"...\"' to attach a pending decision card and transition the item to needs_you.",
					map[string]any{"reason": "invalid_args"},
				)
			}
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.When(cmd.Flags().Changed("title"), clictx.Required("--title", title)),
				clictx.NoControl("--title", title),
				clictx.TextInput("--description", description),
				clictx.TextInput("--done-means", doneMeans),
				clictx.TextInput("--waiting-note", waitingNote),
				clictx.OneOf("--status", status, validItemStatuses),
				clictx.OneOf("--priority", priority, validItemPriorities),
			); err != nil {
				return err
			}
			return updateWorkItem(cmd.Context(), cmd, rt, workItemUpdateSpec{
				itemID:        itemID,
				expectedRev:   expectedRev,
				status:        status,
				owner:         owner,
				title:         title,
				description:   description,
				doneMeans:     doneMeans,
				waitingNote:   waitingNote,
				priority:      priority,
				changedFields: collectUpdatedItemFields(cmd),
			}, hint)
		}),
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-revision", 0, "Optional expected revision for optimistic lock (auto-fetched if omitted or <= 0)")
	cmd.Flags().StringVar(&status, "status", "", "Target work item status (planned|in_progress|waiting|done|cancelled)")
	cmd.Flags().StringVar(&owner, "owner", "", "New owner Bot ID or name")
	cmd.Flags().StringVar(&title, "title", "", "New work item title")
	cmd.Flags().StringVar(&description, "description", "", "New work item description")
	cmd.Flags().StringVar(&doneMeans, "done-means", "", "New completion criteria")
	cmd.Flags().StringVar(&waitingNote, "waiting-note", "", "Waiting reason note")
	cmd.Flags().StringVar(&priority, "priority", "", "New priority: p0|p1|p2|p3")
	return cmd
}

func newItemsDoneCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		expectedRev int64
		force       bool
		reason      string
	)
	const hint = "ello items done <item_id> [--expected-revision <n>] [--force --reason '<why>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "done <item_id>",
		Short: "Mark a work item as done (auto-resolving revision if omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.Reject(cmd.Flags().Changed("expected-revision") && expectedRev < 1, "--expected-revision must be >= 1."),
				clictx.Reject(force && strings.TrimSpace(reason) == "", "--reason is required when --force is set."),
				clictx.Reject(!force && strings.TrimSpace(reason) != "", "--reason can only be used together with --force."),
				clictx.TextInput("--reason", reason),
			); err != nil {
				return err
			}
			changed := []string{"status"}
			if force {
				changed = append(changed, "force", "force_reason")
			}
			return updateWorkItem(cmd.Context(), cmd, rt, workItemUpdateSpec{
				itemID:        itemID,
				expectedRev:   expectedRev,
				status:        "done",
				force:         force,
				forceReason:   reason,
				changedFields: changed,
			}, hint)
		}),
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-revision", 0, "Expected revision (auto-fetched if omitted)")
	cmd.Flags().BoolVar(&force, "force", false, "Host operator override for done closing gates (requires --reason)")
	cmd.Flags().StringVar(&reason, "reason", "", "Audit reason recorded when --force is set")
	return cmd
}

func newItemsShareCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		withBot        string
		toBot          string
		access         string
		idempotencyKey string
	)
	const hint = "ello items share <item_id> --with <bot_id_or_name> [--access read|write] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "share <item_id>",
		Short: "Share a work item with another Bot (read-only by default, or write)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			target, err := clictx.ResolveStringAlias(withBot, toBot, "--with", "--to")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			normAccess := clictx.FirstNonEmpty(strings.ToLower(strings.TrimSpace(access)), "read")
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.Required("--with", target),
				clictx.NoControl("--with", target),
				clictx.RequiredOneOf("--access", normAccess, validItemShareAccess),
				clictx.IdempotencyKey(idempotencyKey),
			); err != nil {
				return err
			}
			req := &api.ShareWorkItemRequest{ItemId: itemID, With: target, Access: normAccess}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/items/" + itemID + "/share",
				IdempotencyKey: idempotencyKey,
				Body:           req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.ShareWorkItem(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&withBot, "with", "", "Target Bot ID or name to share with")
	cmd.Flags().StringVar(&toBot, "to", "", "Alias for --with")
	cmd.Flags().StringVar(&access, "access", "read", "Access level: read|write")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func isRevisionConflictAPIError(err error) bool {
	var apiErr *transport.APIError
	return errors.As(err, &apiErr) && (apiErr.Code == output.CodeRevisionConflict || apiErr.StatusCode == http.StatusConflict)
}

func newItemsCommentCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		body           string
		textAlias      string
		bodyFile       string
		textFileAlias  string
		attachments    []string
		idempotencyKey string
	)
	const hint = "ello items comment <item_id> (--body '...' | --body-file <path>) [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "comment <item_id>",
		Short: "Append a comment (up to 16000 characters) to a work item",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			hasBody := cmd.Flags().Changed("body") || cmd.Flags().Changed("text")
			resolvedFile, fErr := clictx.ResolveStringAlias(bodyFile, textFileAlias, "--body-file", "--text-file")
			if fErr != nil {
				return clictx.ValidationErr(fErr.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.Reject(cmd.Flags().Changed("body") && cmd.Flags().Changed("text"), "Provide either --body or --text, not both."),
				clictx.Reject(hasBody && resolvedFile != "", "Provide either --body or --body-file, not both."),
			); err != nil {
				return err
			}

			resolvedBody := body
			if cmd.Flags().Changed("text") {
				resolvedBody = textAlias
			}
			if resolvedFile != "" {
				raw, err := clictx.ReadSafeRegularFile(resolvedFile, clictx.MaxLocalFileBytes)
				if err != nil {
					return clictx.ValidationErr(fmt.Sprintf("Failed to read --body-file: %v", err))
				}
				resolvedBody = string(raw)
			}
			cleanAtts := clictx.NormalizeCSVFlags(attachments)
			if err := clictx.Check(
				clictx.Reject(strings.TrimSpace(resolvedBody) == "" && len(cleanAtts) == 0, "Either --body, --body-file, or --attachment is required."),
				clictx.TextInput("--body", resolvedBody),
				clictx.MaxRunes("Comment body", resolvedBody, maxItemCommentBodyRunes),
			); err != nil {
				return err
			}

			req := &api.AddWorkItemCommentRequest{
				ItemId:      itemID,
				Body:        resolvedBody,
				Attachments: cleanAtts,
			}
			if !rt.IsAgentRunEnv(cmd) {
				req.AuthorKind = "user"
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/items/" + itemID + "/comments",
				IdempotencyKey: idempotencyKey,
				Body:           req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if caller.IsAgentRun {
					req.AuthorKind = ""
				} else {
					req.AuthorKind = "user"
				}
				return client.AddWorkItemComment(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&body, "body", "", "Comment text body")
	cmd.Flags().StringVar(&textAlias, "text", "", "Alias for --body")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the comment text")
	cmd.Flags().StringVar(&textFileAlias, "text-file", "", "Alias for --body-file")
	cmd.Flags().StringArrayVar(&attachments, "attachment", nil, "Attachment URI reference (repeatable)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newItemsProgressCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		percent   int
		note      string
		textAlias string
	)
	const hint = "ello items progress <item_id> --percent <0-100> [--note '...'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "progress <item_id>",
		Short: "Record a structured progress checkpoint (0-100%) on a work item",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			resolvedNote, nErr := clictx.ResolveStringAlias(note, textAlias, "--note", "--text")
			if nErr != nil {
				return clictx.ValidationErr(nErr.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.Reject(!cmd.Flags().Changed("percent") || percent < 0 || percent > 100, "--percent is required and must be an integer between 0 and 100."),
				clictx.TextInput("--note", resolvedNote),
			); err != nil {
				return err
			}

			body := fmt.Sprintf("[progress: %d%%]", percent)
			if resolvedNote != "" {
				body = fmt.Sprintf("[progress: %d%%] %s", percent, resolvedNote)
			}
			req := &api.AddWorkItemCommentRequest{
				ItemId: itemID,
				Kind:   api.Ptr("progress"),
				Body:   body,
				Progress: &api.WorkItemProgressPayload{
					Percent: int32(percent),
					Note:    resolvedNote,
				},
			}
			if !rt.IsAgentRunEnv(cmd) {
				req.AuthorKind = "user"
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/items/" + itemID + "/comments",
				Body:   req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if caller.IsAgentRun {
					req.AuthorKind = ""
				} else {
					req.AuthorKind = "user"
				}
				resp, err := client.AddWorkItemComment(cmd.Context(), req)
				if err != nil {
					return nil, err
				}
				out := map[string]any{
					"ok":         true,
					"item_id":    itemID,
					"comment_id": resp.Id,
					"kind":       clictx.FirstNonEmpty(api.DerefStr(resp.Kind), "progress"),
					"percent":    percent,
					"body":       body,
					"created_at": resp.CreatedAt,
				}
				if resolvedNote != "" {
					out["note"] = resolvedNote
				}
				return out, nil
			})
		}),
	}
	cmd.Flags().IntVar(&percent, "percent", -1, "Progress percentage (0-100)")
	cmd.Flags().StringVar(&note, "note", "", "Optional progress note")
	cmd.Flags().StringVar(&textAlias, "text", "", "Alias for --note")
	return cmd
}

func newItemsAttachmentCmd(rt *clictx.Runtime) *cobra.Command {
	attCmd := &cobra.Command{
		Use:   "attachment",
		Short: "Download work item comment attachments safely",
	}
	var outPath string
	const hint = "ello items attachment get <item_id_or_url> [attachment_id] --out <file>"
	getCmd := &cobra.Command{
		Use:   "get <item_id_or_url> [attachment_id]",
		Short: "Download a work item attachment to a local file with strict path guards",
		Args:  cobra.RangeArgs(1, 2),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID, attID, err := parseAttachmentTargetArgs(args)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.ResourceID("attachment_id", attID),
				clictx.Required("--out", outPath),
				clictx.SafePath("--out", outPath),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItemAttachmentBase64(cmd.Context(), itemID, attID)
			if err != nil {
				return err
			}
			rawBytes, decErr := base64.StdEncoding.DecodeString(clictx.MapString(resp, "data_base64"))
			if decErr != nil {
				return clictx.RetryableErr(
					output.CodeUpstreamError,
					fmt.Sprintf("Failed to decode base64 attachment: %v", decErr),
					hint,
					map[string]any{"reason": "invalid_attachment_payload"},
				)
			}
			writtenPath, wErr := clictx.WriteSafeLocalFile(outPath, rawBytes)
			if wErr != nil {
				return clictx.ValidationErr(fmt.Sprintf("Failed to write --out file: %v", wErr))
			}
			return rt.WriteResult(cmd, map[string]any{
				"ok":            true,
				"item_id":       clictx.FirstNonEmpty(clictx.MapString(resp, "item_id"), itemID),
				"attachment_id": clictx.FirstNonEmpty(clictx.MapString(resp, "attachment_id"), clictx.MapString(resp, "filename"), attID),
				"filename":      clictx.FirstNonEmpty(clictx.MapString(resp, "filename"), attID),
				"content_type":  clictx.MapString(resp, "content_type"),
				"size_bytes":    len(rawBytes),
				"output_path":   writtenPath,
			})
		}),
	}
	getCmd.Flags().StringVarP(&outPath, "out", "o", "", "Destination local file path")
	attCmd.AddCommand(getCmd)
	return attCmd
}

func parseAttachmentTargetArgs(args []string) (itemID, attachmentID string, err error) {
	if len(args) == 2 {
		itemID = strings.TrimSpace(args[0])
		attachmentID = strings.TrimSpace(args[1])
	} else {
		raw := strings.TrimSpace(args[0])
		pathStr := raw
		if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
			u, uErr := url.Parse(raw)
			if uErr != nil {
				return "", "", fmt.Errorf("invalid attachment URL %q: %w", raw, uErr)
			}
			pathStr = u.Path
		}
		pathStr = strings.TrimPrefix(pathStr, "/")
		parts := strings.Split(pathStr, "/")
		for i := range len(parts) {
			if parts[i] == "items" && i+3 < len(parts) && parts[i+2] == "attachments" && i+3 == len(parts)-1 {
				itemID = strings.TrimSpace(parts[i+1])
				attachmentID = strings.TrimSpace(parts[i+3])
				break
			}
		}
		if itemID == "" && len(parts) == 2 {
			itemID = strings.TrimSpace(parts[0])
			attachmentID = strings.TrimSpace(parts[1])
		}
	}
	if itemID == "" || attachmentID == "" {
		return "", "", fmt.Errorf("expected <item_id> <attachment_id> or attachment URI /v1/items/<item_id>/attachments/<attachment_id>")
	}
	if strings.ContainsAny(itemID, "/\\") || itemID == "." || itemID == ".." {
		return "", "", fmt.Errorf("invalid item_id %q", itemID)
	}
	if strings.ContainsAny(attachmentID, "/\\") || attachmentID == "." || attachmentID == ".." {
		return "", "", fmt.Errorf("invalid attachment_id %q", attachmentID)
	}
	return itemID, attachmentID, nil
}

func newItemsUnshareCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		withBot string
		toBot   string
	)
	const hint = "ello items unshare <item_id> --with <bot_id_or_name> [--dry-run]"
	cmd := &cobra.Command{
		Use:   "unshare <item_id>",
		Short: "Revoke another Bot's share grant on a work item",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			target, err := clictx.ResolveStringAlias(withBot, toBot, "--with", "--to")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("item_id", itemID),
				clictx.ResourceID("--with", target),
			); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   "/v1/items/" + itemID + "/share/" + target,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.UnshareWorkItem(cmd.Context(), &api.UnshareWorkItemRequest{
					ItemId: itemID,
					BotId:  target,
				})
			})
		}),
	}
	cmd.Flags().StringVar(&withBot, "with", "", "Target Bot ID or name to unshare from")
	cmd.Flags().StringVar(&toBot, "to", "", "Alias for --with")
	return cmd
}

func newItemsDeleteCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		force bool
		yes   bool
	)
	const hint = "ello items delete <item_id> [--force] [--yes] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "delete <item_id>",
		Short: "Delete a work item",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("item_id", itemID)); err != nil {
				return err
			}
			if rt.IsAgentRunEnv(cmd) && force {
				return clictx.AuthErr(
					output.CodeAuthHostTokenRequired,
					"--force is restricted to host operators and cannot be used in an Agent Run.",
					hint,
					nil,
				)
			}
			var q url.Values
			if force {
				q = url.Values{"force": []string{"true"}}
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   "/v1/items/" + itemID,
				Query:  q,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				if _, err := client.DeleteWorkItem(cmd.Context(), &api.DeleteWorkItemRequest{
					ItemId: itemID,
					Force:  force,
				}); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "item_id": itemID, "deleted": true}, nil
			})
		}),
	}
	cmd.Flags().BoolVar(&force, "force", false, "Force delete even with open children/dependents (host operators only)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm non-interactive deletion")
	return cmd
}
