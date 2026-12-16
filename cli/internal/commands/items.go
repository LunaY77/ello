package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validItemPriorities = []string{"p0", "p1", "p2", "p3"}
	validItemStatuses   = []string{"planned", "in_progress", "needs_you", "waiting", "done", "cancelled"}
)

func newItemsCmd(rt *cliRuntime) *cobra.Command {
	itemsCmd := &cobra.Command{
		Use:   "items",
		Short: "Manage cross-Bot work items (list/show/create/update/done)",
	}
	itemsCmd.AddCommand(
		newItemsListCmd(rt),
		newItemsShowCmd(rt),
		newItemsCreateCmd(rt),
		newItemsUpdateCmd(rt),
		newItemsDoneCmd(rt),
	)
	return itemsCmd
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
				rows = append(rows, []string{it.Id, it.Status, it.Priority, it.OwnerBotName, it.Title})
			}
			return rt.printer().WriteTable([]string{"ID", "STATUS", "PRIORITY", "OWNER", "TITLE"}, rows)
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
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalGetWorkItem(cmd.Context(), &api.InternalGetWorkItemRequest{
				ItemId: itemID,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ID", resp.Id},
				{"TITLE", resp.Title},
				{"STATUS", resp.Status},
				{"PRIORITY", resp.Priority},
				{"OWNER", resp.OwnerBotName},
				{"REVISION", fmt.Sprintf("%d", resp.Revision)},
			})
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
			if !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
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
				DependsOnItemIds: dependsOn,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ID", resp.Id},
				{"STATUS", resp.Status},
				{"TITLE", resp.Title},
				{"REVISION", fmt.Sprintf("%d", resp.Revision)},
			})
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
	cmd.Flags().StringVar(&status, "status", "planned", "Initial status")
	cmd.Flags().StringArrayVar(&dependsOn, "depends-on", nil, "Prerequisite work item ID (repeatable)")
	return cmd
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
		Short: "Update a work item under optimistic locking",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items update <item_id> --expected-revision <n> [--status in_progress] [--owner '<Bot Name>'] --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			if expectedRev < 1 {
				return rt.failValidation("--expected-revision must be >= 1.", hint)
			}
			if status != "" && !slices.Contains(validItemStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			if priority != "" && !slices.Contains(validItemPriorities, priority) {
				return rt.failValidation(fmt.Sprintf("Invalid --priority %q.", priority), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalUpdateWorkItem(cmd.Context(), &api.InternalUpdateWorkItemRequest{
				ItemId:           itemID,
				ExpectedRevision: expectedRev,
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
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ID", resp.Id},
				{"STATUS", resp.Status},
				{"REVISION", fmt.Sprintf("%d", resp.Revision)},
			})
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-revision", 0, "Expected revision number for optimistic lock")
	cmd.Flags().StringVar(&status, "status", "", "Target work item status")
	cmd.Flags().StringVar(&owner, "owner", "", "New owner Bot ID or name")
	cmd.Flags().StringVar(&title, "title", "", "New work item title")
	cmd.Flags().StringVar(&description, "description", "", "New work item description")
	cmd.Flags().StringVar(&doneMeans, "done-means", "", "New completion criteria")
	cmd.Flags().StringVar(&waitingNote, "waiting-note", "", "Waiting reason note")
	cmd.Flags().StringVar(&priority, "priority", "", "New priority: p0|p1|p2|p3")
	return cmd
}

func newItemsDoneCmd(rt *cliRuntime) *cobra.Command {
	var expectedRev int64
	cmd := &cobra.Command{
		Use:   "done <item_id>",
		Short: "Mark a work item as done (auto-resolving revision if omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items done <item_id> [--expected-revision <n>] --json"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			rev := expectedRev
			if !cmd.Flags().Changed("expected-revision") {
				detail, err := client.InternalGetWorkItem(cmd.Context(), &api.InternalGetWorkItemRequest{
					ItemId: itemID,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if detail.Revision < 1 {
					return rt.fail("INVALID_ITEM_RESPONSE", "Cannot determine current item revision.", hint, 1, nil)
				}
				rev = detail.Revision
			} else if rev < 1 {
				return rt.failValidation("--expected-revision must be >= 1.", hint)
			}
			resp, err := client.InternalUpdateWorkItem(cmd.Context(), &api.InternalUpdateWorkItemRequest{
				ItemId:           itemID,
				ExpectedRevision: rev,
				Status:           "done",
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ID", resp.Id},
				{"STATUS", resp.Status},
				{"REVISION", fmt.Sprintf("%d", resp.Revision)},
			})
		},
	}
	cmd.Flags().Int64Var(&expectedRev, "expected-revision", 0, "Expected revision (auto-fetched if omitted)")
	return cmd
}
