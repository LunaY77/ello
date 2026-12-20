package commands

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validItemPriorities  = []string{"p0", "p1", "p2", "p3"}
	validItemStatuses    = []string{"planned", "in_progress", "needs_you", "waiting", "done", "cancelled"}
	validItemShareAccess = []string{"read", "write"}
)

type internalWorkItemUpdateOutput struct {
	*api.InternalWorkItemView
	ChangedFields []string `json:"changed_fields"`
}

type publicWorkItemUpdateOutput struct {
	*api.WorkItemView
	ChangedFields []string `json:"changed_fields"`
}

func newItemsCmd(rt *cliRuntime) *cobra.Command {
	itemsCmd := &cobra.Command{
		Use:   "items",
		Short: "Manage cross-Bot work items (list/show/create/update/done/share)",
	}
	itemsCmd.AddCommand(
		newItemsListCmd(rt),
		newItemsShowCmd(rt),
		newItemsCreateCmd(rt),
		newItemsUpdateCmd(rt),
		newItemsDoneCmd(rt),
		newItemsShareCmd(rt),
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

func formatBlockedBy(ids []string) string {
	if len(ids) == 0 {
		return "-"
	}
	return strings.Join(ids, ",")
}

func renderWorkItemMutation(rt *cliRuntime, jsonPayload any, id, status, title string, revision int64, blockedBy []string) error {
	if rt.isJSON() {
		return rt.printer().WriteJSON(jsonPayload)
	}
	pairs := [][2]string{
		{"ID", id},
		{"STATUS", status},
	}
	if title != "" {
		pairs = append(pairs, [2]string{"TITLE", title})
	}
	if len(blockedBy) > 0 {
		pairs = append(pairs, [2]string{"BLOCKED_BY", strings.Join(blockedBy, ", ")})
	}
	pairs = append(pairs, [2]string{"REVISION", fmt.Sprintf("%d", revision)})
	return rt.printer().WriteKV(pairs)
}

func renderWorkItemUpdate(
	rt *cliRuntime,
	jsonPayload any,
	id, status, priority, owner, title, waitingNote string,
	revision int64,
	changedFields []string,
) error {
	if rt.isJSON() {
		return rt.printer().WriteJSON(jsonPayload)
	}
	pairs := [][2]string{
		{"ID", id},
		{"STATUS", status},
		{"PRIORITY", priority},
		{"OWNER", owner},
		{"TITLE", title},
	}
	if strings.TrimSpace(waitingNote) != "" {
		pairs = append(pairs, [2]string{"WAITING_NOTE", waitingNote})
	}
	pairs = append(pairs, [2]string{"REVISION", fmt.Sprintf("%d", revision)})
	changed := "none"
	if len(changedFields) > 0 {
		changed = strings.Join(changedFields, ",")
	}
	pairs = append(pairs, [2]string{"CHANGED_FIELDS", changed})
	return rt.printer().WriteKV(pairs)
}

func renderWorkItemDetailText(
	rt *cliRuntime,
	id, title, status, priority, owner string,
	revision int64,
	blockedBy []string,
	waitingNote string,
) error {
	pairs := [][2]string{
		{"ID", id},
		{"TITLE", title},
		{"STATUS", status},
		{"PRIORITY", priority},
		{"OWNER", owner},
		{"REVISION", fmt.Sprintf("%d", revision)},
	}
	if len(blockedBy) > 0 {
		pairs = append(pairs, [2]string{"BLOCKED_BY", strings.Join(blockedBy, ", ")})
	}
	if strings.TrimSpace(waitingNote) != "" {
		pairs = append(pairs, [2]string{"WAITING_NOTE", waitingNote})
	}
	return rt.printer().WriteKV(pairs)
}

func newItemsListCmd(rt *cliRuntime) *cobra.Command {
	var (
		status       string
		parentItemID string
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
			const hint = "ello items list [--status in_progress] [--parent <id>] [--root-only] [--limit 50] --json"
			if status != "" && !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalListWorkItems(cmd.Context(), &api.InternalListWorkItemsRequest{
					Status:       status,
					ParentItemId: strings.TrimSpace(parentItemID),
					RootOnly:     rootOnly,
					Q:            q,
					Cursor:       cursor,
					Limit:        limit,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.printer().WriteJSON(resp)
				}
				rows := make([][]string, 0, len(resp.Items))
				for _, it := range resp.Items {
					rows = append(rows, []string{it.Id, it.Status, it.Priority, it.OwnerBotName, formatBlockedBy(it.BlockedByItemIds), it.Title})
				}
				return rt.printer().WriteTable([]string{"ID", "STATUS", "PRIORITY", "OWNER", "BLOCKED_BY", "TITLE"}, rows)
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListWorkItems(cmd.Context(), &api.ListWorkItemsRequest{
				Status:       status,
				ParentItemId: strings.TrimSpace(parentItemID),
				RootOnly:     rootOnly,
				Q:            q,
				Cursor:       cursor,
				Limit:        limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, it := range resp.Items {
				rows = append(rows, []string{it.Id, it.Status, it.Priority, it.OwnerBotName, formatBlockedBy(it.BlockedByItemIds), it.Title})
			}
			return rt.printer().WriteTable([]string{"ID", "STATUS", "PRIORITY", "OWNER", "BLOCKED_BY", "TITLE"}, rows)
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter by work item status")
	cmd.Flags().StringVar(&parentItemID, "parent", "", "Filter by parent work item ID")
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
			const hint = "ello items show <item_id> --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalGetWorkItem(cmd.Context(), &api.InternalGetWorkItemRequest{ItemId: itemID})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.printer().WriteJSON(resp)
				}
				return renderWorkItemDetailText(rt, resp.Id, resp.Title, resp.Status, resp.Priority, resp.OwnerBotName, resp.Revision, resp.BlockedByItemIds, resp.WaitingNote)
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkItem(cmd.Context(), &api.GetWorkItemRequest{ItemId: itemID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return renderWorkItemDetailText(rt, resp.Id, resp.Title, resp.Status, resp.Priority, resp.OwnerBotName, resp.Revision, resp.BlockedByItemIds, resp.WaitingNote)
		},
	}
}

func newItemsCreateCmd(rt *cliRuntime) *cobra.Command {
	var (
		title        string
		description  string
		doneMeans    string
		owner        string
		parentItemID string
		projectID    string
		worktreeID   string
		swarmTaskID  string
		priority     string
		status       string
		dependsOn    []string
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a work item and optionally assign an owner Bot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello items create --title '<title>' [--owner '<Bot Name>'] [--priority p2] --json"
			if strings.TrimSpace(title) == "" {
				return rt.failValidation("--title is required.", hint)
			}
			if !slices.Contains(validItemPriorities, priority) {
				return rt.failValidation(fmt.Sprintf("Invalid --priority %q (allowed: p0, p1, p2, p3).", priority), hint)
			}
			if status == "needs_you" {
				return rt.fail(
					"INVALID_ARGS",
					"Cannot create a work item directly with --status needs_you; orphan needs_you items without a decision card are not allowed.",
					"Create the work item with --status planned or --status in_progress first, then send an interactive decision card via 'ello ask --question \"...\"'.",
					2,
					nil,
				)
			}
			if !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			normalizedDeps := normalizeCSVFlags(dependsOn)
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalCreateWorkItem(cmd.Context(), &api.InternalCreateWorkItemRequest{
					Title:            strings.TrimSpace(title),
					Description:      description,
					DoneMeans:        doneMeans,
					Owner:            strings.TrimSpace(owner),
					ParentItemId:     strings.TrimSpace(parentItemID),
					ProjectId:        strings.TrimSpace(projectID),
					WorktreeId:       strings.TrimSpace(worktreeID),
					SwarmTaskId:      strings.TrimSpace(swarmTaskID),
					Priority:         priority,
					Status:           status,
					DependsOnItemIds: normalizedDeps,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				return renderWorkItemMutation(rt, resp, resp.Id, resp.Status, resp.Title, resp.Revision, resp.BlockedByItemIds)
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.CreateWorkItem(cmd.Context(), &api.CreateWorkItemRequest{
				Title:            strings.TrimSpace(title),
				Description:      description,
				DoneMeans:        doneMeans,
				OwnerBotId:       strings.TrimSpace(owner),
				ParentItemId:     strings.TrimSpace(parentItemID),
				ProjectId:        strings.TrimSpace(projectID),
				WorktreeId:       strings.TrimSpace(worktreeID),
				SwarmTaskId:      strings.TrimSpace(swarmTaskID),
				Priority:         priority,
				Status:           status,
				DependsOnItemIds: normalizedDeps,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderWorkItemMutation(rt, resp, resp.Id, resp.Status, resp.Title, resp.Revision, resp.BlockedByItemIds)
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Work item title")
	cmd.Flags().StringVar(&description, "description", "", "Work item description")
	cmd.Flags().StringVar(&doneMeans, "done-means", "", "Completion criteria")
	cmd.Flags().StringVar(&owner, "owner", "", "Owner Bot ID or name")
	cmd.Flags().StringVar(&parentItemID, "parent", "", "Parent work item ID")
	cmd.Flags().StringVar(&projectID, "project", "", "Associated project ID")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Associated worktree ID")
	cmd.Flags().StringVar(&swarmTaskID, "swarm-task", "", "Associated Swarm task ID")
	cmd.Flags().StringVar(&priority, "priority", "p2", "Priority: p0|p1|p2|p3")
	cmd.Flags().StringVar(&status, "status", "planned", "Initial status: planned|in_progress|waiting|done|cancelled (use 'ello ask' instead of creating in needs_you)")
	cmd.Flags().StringArrayVar(&dependsOn, "depends-on", nil, "Prerequisite work item ID (repeatable)")
	return cmd
}

// resolveItemRevision returns expectedRev when >= 1, or fetches the item's
// current revision via fetchRev so callers can omit --expected-revision while
// still preserving strict optimistic locking when explicitly supplied.
func resolveItemRevision(rt *cliRuntime, expectedRev int64, fetchRev func() (int64, error), hint string) (int64, error) {
	if expectedRev >= 1 {
		return expectedRev, nil
	}
	rev, err := fetchRev()
	if err != nil {
		return 0, rt.failAPI(err, hint)
	}
	if rev < 1 {
		return 0, rt.fail("INVALID_ITEM_RESPONSE", "Cannot determine current item revision.", hint, 1, nil)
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
	if rt.hasBridgeConfig(cmd) {
		if force {
			return rt.failValidation("--force is restricted to human operators on the public control plane.", hint)
		}
		client, _, err := rt.bridgeClient(cmd, hint)
		if err != nil {
			return err
		}
		rev, err := resolveItemRevision(rt, expectedRev, func() (int64, error) {
			detail, getErr := client.InternalGetWorkItem(ctx, &api.InternalGetWorkItemRequest{ItemId: itemID})
			if getErr != nil {
				return 0, getErr
			}
			return detail.Revision, nil
		}, hint)
		if err != nil {
			return err
		}
		resp, err := client.InternalUpdateWorkItem(ctx, &api.InternalUpdateWorkItemRequest{
			ItemId:           itemID,
			ExpectedRevision: rev,
			Status:           status,
			Owner:            strings.TrimSpace(owner),
			Title:            title,
			Description:      description,
			DoneMeans:        doneMeans,
			WaitingNote:      waitingNote,
			Priority:         priority,
		})
		if err != nil {
			return rt.failAPI(err, hint)
		}
		outPayload := internalWorkItemUpdateOutput{
			InternalWorkItemView: resp,
			ChangedFields:        changedFields,
		}
		return renderWorkItemUpdate(rt, outPayload, resp.Id, resp.Status, resp.Priority, firstNonEmpty(resp.OwnerBotName, resp.OwnerBotId), resp.Title, resp.WaitingNote, resp.Revision, changedFields)
	}

	client, err := rt.publicClient(cmd, hint)
	if err != nil {
		return err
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
		OwnerBotId:       strings.TrimSpace(owner),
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
	outPayload := publicWorkItemUpdateOutput{
		WorkItemView:  resp,
		ChangedFields: changedFields,
	}
	return renderWorkItemUpdate(rt, outPayload, resp.Id, resp.Status, resp.Priority, firstNonEmpty(resp.OwnerBotName, resp.OwnerBotId), resp.Title, resp.WaitingNote, resp.Revision, changedFields)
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
			const hint = "ello items update <item_id> [--expected-revision <n>] [--status in_progress] [--owner '<Bot Name>'] --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			if status == "needs_you" {
				return rt.fail(
					"INVALID_ARGS",
					"Cannot transition a work item directly to --status needs_you; orphan needs_you items without a linked decision card are not allowed.",
					"Use 'ello ask --question \"...\"' (or AskOnItem) to attach a pending decision card and transition the item to needs_you.",
					2,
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
	cmd.Flags().StringVar(&status, "status", "", "Target work item status (planned|in_progress|waiting|done|cancelled; use 'ello ask' for needs_you)")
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
		Short: "Mark a work item as done (auto-resolving revision if omitted; human --force --reason overrides closing gates)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items done <item_id> [--expected-revision <n>] [--force --reason '<why>'] --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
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
			changed := []string{"status"}
			if force {
				changed = append(changed, "force", "force_reason")
			}
			return updateWorkItem(cmd.Context(), cmd, rt, itemID, expectedRev, "done", "", "", "", "", "", "", force, reason, changed, hint)
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-revision", 0, "Expected revision (auto-fetched if omitted)")
	cmd.Flags().BoolVar(&force, "force", false, "Human operator override for done closing gates (requires --reason)")
	cmd.Flags().StringVar(&reason, "reason", "", "Audit reason recorded when --force is set")
	return cmd
}

func newItemsShareCmd(rt *cliRuntime) *cobra.Command {
	var (
		withBot string
		access  string
	)
	cmd := &cobra.Command{
		Use:   "share <item_id>",
		Short: "Share a work item with another Bot (read-only by default, or write)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items share <item_id> --with <bot_id_or_name> [--access read|write] [--json|--text]"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			target := strings.TrimSpace(withBot)
			if target == "" {
				return rt.failValidation("--with is required (target Bot ID or name).", hint)
			}
			normAccess := strings.ToLower(strings.TrimSpace(access))
			if normAccess == "" {
				normAccess = "read"
			}
			if !slices.Contains(validItemShareAccess, normAccess) {
				return rt.failValidation(fmt.Sprintf("Invalid --access %q (allowed: read, write).", access), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalShareWorkItem(cmd.Context(), &api.InternalShareWorkItemRequest{
				ItemId: itemID,
				With:   target,
				Access: normAccess,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			pairs := [][2]string{
				{"ITEM_ID", resp.ItemId},
				{"BOT_ID", resp.BotId},
				{"BOT_NAME", resp.BotName},
				{"ACCESS_LEVEL", resp.AccessLevel},
			}
			if resp.GrantedByBotId != "" {
				pairs = append(pairs, [2]string{"GRANTED_BY", resp.GrantedByBotId})
			}
			return rt.printer().WriteKV(pairs)
		},
	}
	cmd.Flags().StringVar(&withBot, "with", "", "Target Bot ID or name to share with")
	cmd.Flags().StringVar(&access, "access", "read", "Access level: read|write")
	return cmd
}
