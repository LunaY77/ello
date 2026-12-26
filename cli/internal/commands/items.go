package commands

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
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

func newItemsCmd(rt *cliRuntime) *cobra.Command {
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

func normalizeCSVFlags(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func newItemsListCmd(rt *cliRuntime) *cobra.Command {
	var (
		status       string
		ownerBot     string
		projectID    string
		parentItemID string
		sessionID    string
		rootOnly     bool
		q            string
		cursor       string
		limit        int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List work items visible within the active caller scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello items list [--status in_progress] [--bot <id_or_name>] [--parent <id>] [--session <sid>] [--root-only] [--limit 50] [--cursor <c>] [--fields <cols>]"
			if status != "" && !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateOptionalResourceID(projectID, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(parentItemID, "--parent"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(q, "--q"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedOwner := strings.TrimSpace(ownerBot)
			if !caller.IsAgentRun && resolvedOwner != "" && !strings.HasPrefix(resolvedOwner, "bot_") {
				resolvedOwner, err = resolveSessionFilterBotID(cmd.Context(), client, rt, resolvedOwner, "--bot", hint)
				if err != nil {
					return err
				}
			}

			resp, err := client.ListWorkItems(cmd.Context(), &api.ListWorkItemsRequest{
				Status:       status,
				OwnerBotId:   resolvedOwner,
				ProjectId:    strings.TrimSpace(projectID),
				ParentItemId: strings.TrimSpace(parentItemID),
				SessionId:    strings.TrimSpace(sessionID),
				RootOnly:     rootOnly,
				Q:            q,
				Cursor:       cursor,
				Limit:        limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			items := resp.Items
			if items == nil {
				items = []api.WorkItemView{}
			}
			nextCmd := ""
			if resp.NextCursor != "" {
				nextCmd = fmt.Sprintf("ello items list --limit %d --cursor %s", limit, resp.NextCursor)
			}
			return rt.writeResult(cmd, workItemListJSONOutput{
				Items:      items,
				NextCursor: resp.NextCursor,
				HasMore:    resp.HasMore,
			}, resultOptions{
				NextCursor:  resp.NextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter by work item status")
	cmd.Flags().StringVar(&ownerBot, "bot", "", "Filter by owner Bot ID or name")
	cmd.Flags().StringVar(&projectID, "project", "", "Filter by project ID")
	cmd.Flags().StringVar(&parentItemID, "parent", "", "Filter by parent work item ID")
	cmd.Flags().StringVar(&sessionID, "session", "", "Filter by bound or originating session ID")
	cmd.Flags().BoolVar(&rootOnly, "root-only", false, "List top-level work items only")
	cmd.Flags().StringVar(&q, "q", "", "Keyword search query")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum work items to return (1-200)")
	return cmd
}

func newItemsShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "show <item_id>",
		Short: "Show detailed metadata, links, and dependencies for a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items show <item_id> [--fields <cols>]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItem(cmd.Context(), &api.GetWorkItemRequest{ItemId: itemID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newItemsCreateCmd(rt *cliRuntime) *cobra.Command {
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
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a work item and optionally assign an owner Bot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello items create --title '<title>' [--owner '<Bot Name>'] [--priority p2] [--idempotency-key <k>] [--dry-run]"
			if strings.TrimSpace(title) == "" {
				return rt.failValidation("--title is required.", hint)
			}
			if err := validateNoControlChars(title, "--title"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(description, "--description"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(doneMeans, "--done-means"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validItemPriorities, priority) {
				return rt.failValidation(fmt.Sprintf("Invalid --priority %q (allowed: p0, p1, p2, p3).", priority), hint)
			}
			if status == "needs_you" {
				return rt.fail(
					"INVALID_ARGS",
					"Cannot create a work item directly with --status needs_you; orphan needs_you items without a decision card are not allowed.",
					"Create the work item with --status planned or --status in_progress first, then send an interactive decision card via 'ello ask --question \"...\"'.",
					output.ExitValidation,
					nil,
				)
			}
			if !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			if err := validateOptionalResourceID(parentItemID, "--parent"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectID, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(worktreeID, "--worktree"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(delegationID, "--delegation"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			normalizedDeps := normalizeCSVFlags(dependsOn)
			for _, dep := range normalizedDeps {
				if err := validateResourceID(dep, "--depends-on"); err != nil {
					return rt.failValidation(err.Error(), hint)
				}
			}

			cleanOwner := strings.TrimSpace(owner)
			req := &api.CreateWorkItemRequest{
				Title:            strings.TrimSpace(title),
				Description:      description,
				DoneMeans:        doneMeans,
				OwnerBotId:       cleanOwner,
				Owner:            cleanOwner,
				ParentItemId:     strings.TrimSpace(parentItemID),
				ProjectId:        strings.TrimSpace(projectID),
				WorktreeId:       strings.TrimSpace(worktreeID),
				SwarmTaskId:      strings.TrimSpace(delegationID),
				Priority:         priority,
				Status:           status,
				DependsOnItemIds: normalizedDeps,
			}

			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/items", nil, hdrs, req)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if !caller.IsAgentRun && cleanOwner != "" && !strings.HasPrefix(cleanOwner, "bot_") {
				resolvedOwner, rErr := resolveSessionFilterBotID(cmd.Context(), client, rt, cleanOwner, "--owner", hint)
				if rErr != nil {
					return rErr
				}
				req.OwnerBotId = resolvedOwner
				req.Owner = resolvedOwner
			}

			resp, err := client.WithIdempotencyKey(idempotencyKey).CreateWorkItem(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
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

func resolveItemRevision(rt *cliRuntime, expectedRev int64, fetchRev func() (int64, error), hint string) (int64, error) {
	if expectedRev >= 1 {
		return expectedRev, nil
	}
	rev, err := fetchRev()
	if err != nil {
		return 0, rt.failAPI(err, hint)
	}
	if rev < 1 {
		return 0, rt.fail("INVALID_ITEM_RESPONSE", "Cannot determine current item revision.", hint, output.ExitRuntime, nil)
	}
	return rev, nil
}

func updateWorkItem(
	ctx context.Context,
	cmd *cobra.Command,
	rt *cliRuntime,
	itemID string,
	expectedRev int64,
	status, owner, title, description, doneMeans, waitingNote, priority string,
	force bool,
	forceReason string,
	changedFields []string,
	hint string,
) error {
	if changedFields == nil {
		changedFields = []string{}
	}
	if rt.isAgentRunEnv(cmd) && force {
		return rt.failAuth(
			"HOST_TOKEN_REQUIRED",
			"--force is restricted to host operators and cannot be used in an Agent Run.",
			hint,
			nil,
		)
	}

	bodyMap := buildWorkItemUpdateBodyMap(expectedRev, status, owner, title, description, doneMeans, waitingNote, priority, force, forceReason)
	if rt.isDryRun() {
		return rt.emitDryRun(cmd, "PATCH", "/v1/items/"+itemID, nil, nil, bodyMap)
	}

	client, caller, err := rt.v1Client(cmd, hint)
	if err != nil {
		return err
	}
	cleanOwner := strings.TrimSpace(owner)
	if !caller.IsAgentRun && cleanOwner != "" && !strings.HasPrefix(cleanOwner, "bot_") {
		resolvedOwner, rErr := resolveSessionFilterBotID(ctx, client, rt, cleanOwner, "--owner", hint)
		if rErr != nil {
			return rErr
		}
		cleanOwner = resolvedOwner
		bodyMap["owner_bot_id"] = cleanOwner
		bodyMap["owner"] = cleanOwner
	}

	if caller.IsAgentRun {
		// When --expected-revision is omitted in Agent Run mode, send PATCH without
		// expected_revision so the server performs atomic auto-revision CAS.
		resp, uErr := client.UpdateWorkItemPatch(ctx, itemID, bodyMap)
		if uErr != nil && expectedRev < 1 && isRevisionConflictAPIError(uErr) {
			resp, uErr = client.UpdateWorkItemPatch(ctx, itemID, bodyMap)
		}
		if uErr != nil {
			return rt.failAPI(uErr, hint)
		}
		return rt.writeResult(cmd, workItemUpdateOutput{
			WorkItemView:  resp,
			ChangedFields: changedFields,
		})
	}

	rev, err := resolveItemRevision(rt, expectedRev, func() (int64, error) {
		detail, getErr := client.GetWorkItem(ctx, &api.GetWorkItemRequest{ItemId: itemID})
		if getErr != nil {
			return 0, getErr
		}
		return detail.Revision, nil
	}, hint)
	if err != nil {
		return err
	}
	resp, err := client.UpdateWorkItem(ctx, &api.UpdateWorkItemRequest{
		ItemId:           itemID,
		ExpectedRevision: rev,
		Status:           status,
		OwnerBotId:       cleanOwner,
		Owner:            cleanOwner,
		Title:            title,
		Description:      description,
		DoneMeans:        doneMeans,
		WaitingNote:      waitingNote,
		Priority:         priority,
		Force:            force,
		ForceReason:      strings.TrimSpace(forceReason),
	})
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, workItemUpdateOutput{
		WorkItemView:  resp,
		ChangedFields: changedFields,
	})
}

func buildWorkItemUpdateBodyMap(
	expectedRev int64,
	status, owner, title, description, doneMeans, waitingNote, priority string,
	force bool,
	forceReason string,
) map[string]any {
	body := make(map[string]any)
	if expectedRev >= 1 {
		body["expected_revision"] = expectedRev
	}
	if status != "" {
		body["status"] = status
	}
	if cleanOwner := strings.TrimSpace(owner); cleanOwner != "" {
		body["owner"] = cleanOwner
		body["owner_bot_id"] = cleanOwner
	}
	if title != "" {
		body["title"] = title
	}
	if description != "" {
		body["description"] = description
	}
	if doneMeans != "" {
		body["done_means"] = doneMeans
	}
	if waitingNote != "" {
		body["waiting_note"] = waitingNote
	}
	if priority != "" {
		body["priority"] = priority
	}
	if force {
		body["force"] = true
		if strings.TrimSpace(forceReason) != "" {
			body["force_reason"] = strings.TrimSpace(forceReason)
		}
	}
	return body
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

func newItemsUpdateCmd(rt *cliRuntime) *cobra.Command {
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
	cmd := &cobra.Command{
		Use:   "update <item_id>",
		Short: "Update a work item (auto-resolving current revision if --expected-revision is omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items update <item_id> [--expected-revision <n>] [--status in_progress] [--owner '<Bot Name>'] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if cmd.Flags().Changed("title") && strings.TrimSpace(title) == "" {
				return rt.failValidation("--title must not be empty.", hint)
			}
			if err := validateNoControlChars(title, "--title"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(description, "--description"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(doneMeans, "--done-means"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(waitingNote, "--waiting-note"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if status == "needs_you" {
				return rt.fail(
					"INVALID_ARGS",
					"Cannot transition a work item directly to --status needs_you; orphan needs_you items without a linked decision card are not allowed.",
					"Use 'ello ask --question \"...\"' to attach a pending decision card and transition the item to needs_you.",
					output.ExitValidation,
					nil,
				)
			}
			if status != "" && !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			if priority != "" && !slices.Contains(validItemPriorities, priority) {
				return rt.failValidation(fmt.Sprintf("Invalid --priority %q.", priority), hint)
			}
			changed := collectUpdatedItemFields(cmd)
			return updateWorkItem(cmd.Context(), cmd, rt, itemID, expectedRev, status, owner, title, description, doneMeans, waitingNote, priority, false, "", changed, hint)
		},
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

func newItemsDoneCmd(rt *cliRuntime) *cobra.Command {
	var (
		expectedRev int64
		force       bool
		reason      string
	)
	cmd := &cobra.Command{
		Use:   "done <item_id>",
		Short: "Mark a work item as done (auto-resolving revision if omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items done <item_id> [--expected-revision <n>] [--force --reason '<why>'] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if cmd.Flags().Changed("expected-revision") && expectedRev < 1 {
				return rt.failValidation("--expected-revision must be >= 1.", hint)
			}
			if force && strings.TrimSpace(reason) == "" {
				return rt.failValidation("--reason is required when --force is set.", hint)
			}
			if !force && strings.TrimSpace(reason) != "" {
				return rt.failValidation("--reason can only be used together with --force.", hint)
			}
			if err := validateTextInput(reason, "--reason"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			changed := []string{"status"}
			if force {
				changed = append(changed, "force", "force_reason")
			}
			return updateWorkItem(cmd.Context(), cmd, rt, itemID, expectedRev, "done", "", "", "", "", "", "", force, reason, changed, hint)
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-revision", 0, "Expected revision (auto-fetched if omitted)")
	cmd.Flags().BoolVar(&force, "force", false, "Host operator override for done closing gates (requires --reason)")
	cmd.Flags().StringVar(&reason, "reason", "", "Audit reason recorded when --force is set")
	return cmd
}

func newItemsShareCmd(rt *cliRuntime) *cobra.Command {
	var (
		withBot        string
		toBot          string
		access         string
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:   "share <item_id>",
		Short: "Share a work item with another Bot (read-only by default, or write)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items share <item_id> --with <bot_id_or_name> [--access read|write] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			target, err := resolveStringAlias(withBot, toBot, "--with", "--to")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if target == "" {
				return rt.failValidation("--with is required (target Bot ID or name).", hint)
			}
			if err := validateNoControlChars(target, "--with"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			normAccess := strings.ToLower(strings.TrimSpace(access))
			if normAccess == "" {
				normAccess = "read"
			}
			if !slices.Contains(validItemShareAccess, normAccess) {
				return rt.failValidation(fmt.Sprintf("Invalid --access %q (allowed: read, write).", access), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			req := &api.ShareWorkItemRequest{
				ItemId: itemID,
				With:   target,
				Access: normAccess,
			}
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/items/"+itemID+"/share", nil, hdrs, req)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).ShareWorkItem(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&withBot, "with", "", "Target Bot ID or name to share with")
	cmd.Flags().StringVar(&toBot, "to", "", "Alias for --with")
	cmd.Flags().StringVar(&access, "access", "read", "Access level: read|write")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func isRevisionConflictAPIError(err error) bool {
	var apiErr *transport.APIError
	return errors.As(err, &apiErr) && (apiErr.Code == "REVISION_CONFLICT" || apiErr.StatusCode == 409)
}

func newItemsCommentCmd(rt *cliRuntime) *cobra.Command {
	var (
		body           string
		textAlias      string
		bodyFile       string
		textFileAlias  string
		attachments    []string
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:   "comment <item_id>",
		Short: "Append a comment (up to 16000 characters) to a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items comment <item_id> (--body '...' | --body-file <path>) [--idempotency-key <k>] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			hasBody := cmd.Flags().Changed("body") || cmd.Flags().Changed("text")
			if cmd.Flags().Changed("body") && cmd.Flags().Changed("text") {
				return rt.failValidation("Provide either --body or --text, not both.", hint)
			}
			resolvedFile, fErr := resolveStringAlias(bodyFile, textFileAlias, "--body-file", "--text-file")
			if fErr != nil {
				return rt.failValidation(fErr.Error(), hint)
			}
			hasFile := resolvedFile != ""
			if hasBody && hasFile {
				return rt.failValidation("Provide either --body or --body-file, not both.", hint)
			}

			resolvedBody := body
			if cmd.Flags().Changed("text") {
				resolvedBody = textAlias
			}
			if hasFile {
				raw, err := readSafeRegularFile(resolvedFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --body-file: %v", err), hint)
				}
				resolvedBody = string(raw)
			}
			cleanAtts := normalizeCSVFlags(attachments)
			if strings.TrimSpace(resolvedBody) == "" && len(cleanAtts) == 0 {
				return rt.failValidation("Either --body, --body-file, or --attachment is required.", hint)
			}
			if err := validateTextInput(resolvedBody, "--body"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if gotRunes := utf8.RuneCountInString(resolvedBody); gotRunes > maxItemCommentBodyRunes {
				return rt.failValidation(
					fmt.Sprintf("Comment body exceeds maximum length of %d characters (got %d).", maxItemCommentBodyRunes, gotRunes),
					hint,
				)
			}

			req := &api.AddWorkItemCommentRequest{
				ItemId:      itemID,
				Body:        resolvedBody,
				Attachments: cleanAtts,
			}
			if !rt.isAgentRunEnv(cmd) {
				req.AuthorKind = "user"
			}
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/items/"+itemID+"/comments", nil, hdrs, req)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if caller.IsAgentRun {
				req.AuthorKind = ""
			} else {
				req.AuthorKind = "user"
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).AddWorkItemComment(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "Comment text body")
	cmd.Flags().StringVar(&textAlias, "text", "", "Alias for --body")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the comment text")
	cmd.Flags().StringVar(&textFileAlias, "text-file", "", "Alias for --body-file")
	cmd.Flags().StringArrayVar(&attachments, "attachment", nil, "Attachment URI reference (repeatable)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newItemsProgressCmd(rt *cliRuntime) *cobra.Command {
	var (
		percent   int
		note      string
		textAlias string
	)
	cmd := &cobra.Command{
		Use:   "progress <item_id>",
		Short: "Record a structured progress checkpoint (0-100%) on a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items progress <item_id> --percent <0-100> [--note '...'] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !cmd.Flags().Changed("percent") || percent < 0 || percent > 100 {
				return rt.failValidation("--percent is required and must be an integer between 0 and 100.", hint)
			}
			resolvedNote, nErr := resolveStringAlias(note, textAlias, "--note", "--text")
			if nErr != nil {
				return rt.failValidation(nErr.Error(), hint)
			}
			if err := validateTextInput(resolvedNote, "--note"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			body := fmt.Sprintf("[progress: %d%%]", percent)
			if resolvedNote != "" {
				body = fmt.Sprintf("[progress: %d%%] %s", percent, resolvedNote)
			}
			req := &api.AddWorkItemCommentRequest{
				ItemId: itemID,
				Kind:   "progress",
				Body:   body,
				Progress: &api.WorkItemProgressPayload{
					Percent: int32(percent),
					Note:    resolvedNote,
				},
			}
			if !rt.isAgentRunEnv(cmd) {
				req.AuthorKind = "user"
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/items/"+itemID+"/comments", nil, nil, req)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if caller.IsAgentRun {
				req.AuthorKind = ""
			} else {
				req.AuthorKind = "user"
			}
			resp, err := client.AddWorkItemComment(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			kind := "progress"
			if strings.TrimSpace(resp.Kind) != "" {
				kind = resp.Kind
			}
			out := map[string]any{
				"ok":         true,
				"item_id":    itemID,
				"comment_id": resp.Id,
				"kind":       kind,
				"percent":    percent,
				"body":       body,
				"created_at": resp.CreatedAt,
			}
			if resolvedNote != "" {
				out["note"] = resolvedNote
			}
			return rt.writeResult(cmd, out)
		},
	}
	cmd.Flags().IntVar(&percent, "percent", -1, "Progress percentage (0-100)")
	cmd.Flags().StringVar(&note, "note", "", "Optional progress note")
	cmd.Flags().StringVar(&textAlias, "text", "", "Alias for --note")
	return cmd
}

func newItemsAttachmentCmd(rt *cliRuntime) *cobra.Command {
	attCmd := &cobra.Command{
		Use:   "attachment",
		Short: "Download work item comment attachments safely",
	}
	var outPath string
	getCmd := &cobra.Command{
		Use:   "get <item_id_or_url> [attachment_id]",
		Short: "Download a work item attachment to a local file with strict path guards",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items attachment get <item_id_or_url> [attachment_id] --out <file>"
			itemID, attID, err := parseAttachmentTargetArgs(args)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateResourceID(attID, "attachment_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if strings.TrimSpace(outPath) == "" {
				return rt.failValidation("--out is required.", hint)
			}
			if err := validateLocalFilePath(outPath); err != nil {
				return rt.failValidation(fmt.Sprintf("Invalid --out path: %v", err), hint)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItemAttachmentBase64(cmd.Context(), itemID, attID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			b64 := mapString(resp, "data_base64")
			rawBytes, decErr := base64.StdEncoding.DecodeString(b64)
			if decErr != nil {
				return rt.fail("INVALID_ATTACHMENT_PAYLOAD", fmt.Sprintf("Failed to decode base64 attachment: %v", decErr), hint, output.ExitRuntime, nil)
			}
			writtenPath, wErr := writeSafeLocalFile(outPath, rawBytes)
			if wErr != nil {
				return rt.failValidation(fmt.Sprintf("Failed to write --out file: %v", wErr), hint)
			}
			return rt.writeResult(cmd, map[string]any{
				"ok":            true,
				"item_id":       firstNonEmpty(mapString(resp, "item_id"), itemID),
				"attachment_id": firstNonEmpty(mapString(resp, "attachment_id"), mapString(resp, "filename"), attID),
				"filename":      firstNonEmpty(mapString(resp, "filename"), attID),
				"content_type":  mapString(resp, "content_type"),
				"size_bytes":    len(rawBytes),
				"output_path":   writtenPath,
			})
		},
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
		for i := 0; i < len(parts); i++ {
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

func newItemsUnshareCmd(rt *cliRuntime) *cobra.Command {
	var (
		withBot string
		toBot   string
	)
	cmd := &cobra.Command{
		Use:   "unshare <item_id>",
		Short: "Revoke another Bot's share grant on a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items unshare <item_id> --with <bot_id_or_name> [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			target, err := resolveStringAlias(withBot, toBot, "--with", "--to")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if target == "" {
				return rt.failValidation("--with is required (target Bot ID or name).", hint)
			}
			if err := validateResourceID(target, "--with"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "DELETE", "/v1/items/"+itemID+"/share/"+target, nil, nil, nil)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.UnshareWorkItem(cmd.Context(), &api.UnshareWorkItemRequest{
				ItemId: itemID,
				BotId:  target,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&withBot, "with", "", "Target Bot ID or name to unshare from")
	cmd.Flags().StringVar(&toBot, "to", "", "Alias for --with")
	return cmd
}

func newItemsDeleteCmd(rt *cliRuntime) *cobra.Command {
	var (
		force bool
		yes   bool
	)
	cmd := &cobra.Command{
		Use:   "delete <item_id>",
		Short: "Delete a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items delete <item_id> [--force] [--yes] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isAgentRunEnv(cmd) && force {
				return rt.failAuth(
					"HOST_TOKEN_REQUIRED",
					"--force is restricted to host operators and cannot be used in an Agent Run.",
					hint,
					nil,
				)
			}
			if rt.isDryRun() {
				var q url.Values
				if force {
					q = url.Values{"force": []string{"true"}}
				}
				return rt.emitDryRun(cmd, "DELETE", "/v1/items/"+itemID, q, nil, nil)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if _, err := client.DeleteWorkItem(cmd.Context(), &api.DeleteWorkItemRequest{
				ItemId: itemID,
				Force:  force,
			}); err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, map[string]any{
				"ok":      true,
				"item_id": itemID,
				"deleted": true,
			})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Force delete even with open children/dependents (host operators only)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm non-interactive deletion")
	return cmd
}
