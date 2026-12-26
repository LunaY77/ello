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
	"github.com/LunaY77/ello/cli/internal/transport"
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

// workItemListJSONOutput guarantees `"items": []` is always serialized on empty
// work item list responses (never omitted by generated omitempty struct tags).
type workItemListJSONOutput[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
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

func formatBlockedBy(ids []string) string {
	if len(ids) == 0 {
		return "-"
	}
	return strings.Join(ids, ",")
}

func renderWorkItemMutation(rt *cliRuntime, jsonPayload any, id, status, title string, revision int64, blockedBy []string) error {
	if rt.isJSON() {
		return rt.writeJSONOK(jsonPayload)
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
		return rt.writeJSONOK(jsonPayload)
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

type workItemSourceText struct {
	sessionID string
	nodeID    string
	seq       int64
	runID     string
	reachable bool
}

func formatWorkItemSourceText(src *workItemSourceText) string {
	if src == nil || strings.TrimSpace(src.sessionID) == "" || strings.TrimSpace(src.nodeID) == "" {
		return ""
	}
	base := fmt.Sprintf("%s#%s (seq=%d, reachable=%t", src.sessionID, src.nodeID, src.seq, src.reachable)
	if strings.TrimSpace(src.runID) != "" {
		base += ", run=" + strings.TrimSpace(src.runID)
	}
	return base + ")"
}

func renderWorkItemDetailText(
	rt *cliRuntime,
	id, title, status, priority, owner string,
	revision int64,
	blockedBy []string,
	blocks []string,
	swarmID, waitingNote, waitingSince string,
	source *workItemSourceText,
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
	if len(blocks) > 0 {
		pairs = append(pairs, [2]string{"BLOCKS", strings.Join(blocks, ", ")})
	}
	if strings.TrimSpace(swarmID) != "" {
		pairs = append(pairs, [2]string{"SWARM_ID", strings.TrimSpace(swarmID)})
	}
	if strings.TrimSpace(waitingNote) != "" {
		pairs = append(pairs, [2]string{"WAITING_NOTE", waitingNote})
	}
	if strings.TrimSpace(waitingSince) != "" {
		pairs = append(pairs, [2]string{"WAITING_SINCE", waitingSince})
	}
	if srcText := formatWorkItemSourceText(source); srcText != "" {
		pairs = append(pairs, [2]string{"SOURCE", srcText})
	}
	return rt.printer().WriteKV(pairs)
}

func newItemsListCmd(rt *cliRuntime) *cobra.Command {
	var (
		status       string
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
			const hint = "ello items list [--status in_progress] [--parent <id>] [--session <sid>] [--root-only] [--limit 50] --json"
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
					SessionId:    strings.TrimSpace(sessionID),
					RootOnly:     rootOnly,
					Q:            q,
					Cursor:       cursor,
					Limit:        limit,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					items := resp.Items
					if items == nil {
						items = []api.InternalWorkItemView{}
					}
					return rt.writeJSONOK(workItemListJSONOutput[api.InternalWorkItemView]{
						Items:      items,
						NextCursor: resp.NextCursor,
						HasMore:    resp.HasMore,
					})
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
				SessionId:    strings.TrimSpace(sessionID),
				RootOnly:     rootOnly,
				Q:            q,
				Cursor:       cursor,
				Limit:        limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				items := resp.Items
				if items == nil {
					items = []api.WorkItemView{}
				}
				return rt.writeJSONOK(workItemListJSONOutput[api.WorkItemView]{
					Items:      items,
					NextCursor: resp.NextCursor,
					HasMore:    resp.HasMore,
				})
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
					return rt.writeJSONOK(resp)
				}
				var src *workItemSourceText
				if resp.Source != nil {
					src = &workItemSourceText{
						sessionID: resp.Source.SessionId,
						nodeID:    resp.Source.NodeId,
						seq:       resp.Source.Seq,
						runID:     resp.Source.RunId,
						reachable: resp.Source.Reachable,
					}
				}
				blocks := make([]string, 0, len(resp.Dependents))
				for _, dep := range resp.Dependents {
					blocks = append(blocks, dep.ItemId)
				}
				return renderWorkItemDetailText(rt, resp.Id, resp.Title, resp.Status, resp.Priority, resp.OwnerBotName, resp.Revision, resp.BlockedByItemIds, blocks, resp.SwarmId, resp.WaitingNote, resp.WaitingSince, src)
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
				return rt.writeJSONOK(resp)
			}
			var src *workItemSourceText
			if resp.Source != nil {
				src = &workItemSourceText{
					sessionID: resp.Source.SessionId,
					nodeID:    resp.Source.NodeId,
					seq:       resp.Source.Seq,
					runID:     resp.Source.RunId,
					reachable: resp.Source.Reachable,
				}
			}
			blocks := make([]string, 0, len(resp.Dependents))
			for _, dep := range resp.Dependents {
				blocks = append(blocks, dep.ItemId)
			}
			return renderWorkItemDetailText(rt, resp.Id, resp.Title, resp.Status, resp.Priority, resp.OwnerBotName, resp.Revision, resp.BlockedByItemIds, blocks, resp.SwarmId, resp.WaitingNote, resp.WaitingSince, src)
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
		if err != nil && expectedRev < 1 && isRevisionConflictAPIError(err) {
			// When --expected-revision was omitted and a concurrent edit raced our
			// pre-fetch, delegate atomic CAS retry directly to the server.
			autoBody := buildInternalUpdateBodyMap(status, owner, title, description, doneMeans, waitingNote, priority)
			resp, err = client.InternalUpdateWorkItemAuto(ctx, itemID, autoBody)
		}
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
			if cmd.Flags().Changed("title") && strings.TrimSpace(title) == "" {
				return rt.failValidation("--title must not be empty.", hint)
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
				return rt.writeJSONOK(resp)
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

func isRevisionConflictAPIError(err error) bool {
	var apiErr *transport.APIError
	return errors.As(err, &apiErr) && (apiErr.Code == "REVISION_CONFLICT" || apiErr.StatusCode == 409)
}

func buildInternalUpdateBodyMap(status, owner, title, description, doneMeans, waitingNote, priority string) map[string]any {
	body := make(map[string]any)
	if status != "" {
		body["status"] = status
	}
	if strings.TrimSpace(owner) != "" {
		body["owner"] = strings.TrimSpace(owner)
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
	return body
}

const maxItemCommentBodyRunes = 16000

func newItemsCommentCmd(rt *cliRuntime) *cobra.Command {
	var (
		body        string
		bodyFile    string
		attachments []string
	)
	cmd := &cobra.Command{
		Use:   "comment <item_id>",
		Short: "Append a comment (up to 16000 characters) to a work item without incrementing work_items.revision",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items comment <item_id> (--body '...' | --body-file <path>) [--json|--text]"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			hasBody := cmd.Flags().Changed("body")
			hasFile := strings.TrimSpace(bodyFile) != ""
			if hasBody && hasFile {
				return rt.failValidation("Provide either --body or --body-file, not both.", hint)
			}
			resolvedBody := body
			if hasFile {
				raw, err := readSafeRegularFile(bodyFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --body-file: %v", err), hint)
				}
				resolvedBody = string(raw)
			}
			cleanAtts := normalizeCSVFlags(attachments)
			if strings.TrimSpace(resolvedBody) == "" && len(cleanAtts) == 0 {
				return rt.failValidation("Either --body, --body-file, or --attachment is required.", hint)
			}
			if gotRunes := utf8.RuneCountInString(resolvedBody); gotRunes > maxItemCommentBodyRunes {
				return rt.failValidation(
					fmt.Sprintf("Comment body exceeds maximum length of %d characters (got %d).", maxItemCommentBodyRunes, gotRunes),
					hint,
				)
			}

			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalAddWorkItemComment(cmd.Context(), &api.InternalAddWorkItemCommentRequest{
					ItemId:      itemID,
					Body:        resolvedBody,
					Attachments: cleanAtts,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.writeJSONOK(resp)
				}
				return rt.printer().WriteKV([][2]string{
					{"COMMENT_ID", resp.Id},
					{"ITEM_ID", resp.ItemId},
					{"AUTHOR_KIND", resp.AuthorKind},
					{"CREATED_AT", resp.CreatedAt},
				})
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.AddWorkItemComment(cmd.Context(), &api.AddWorkItemCommentRequest{
				ItemId:      itemID,
				AuthorKind:  "user",
				Body:        resolvedBody,
				Attachments: cleanAtts,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"COMMENT_ID", resp.Id},
				{"ITEM_ID", resp.ItemId},
				{"AUTHOR_KIND", resp.AuthorKind},
				{"CREATED_AT", resp.CreatedAt},
			})
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "Comment text body")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the comment text")
	cmd.Flags().StringArrayVar(&attachments, "attachment", nil, "Attachment URI reference (repeatable)")
	return cmd
}

func newItemsProgressCmd(rt *cliRuntime) *cobra.Command {
	var (
		percent int
		note    string
	)
	cmd := &cobra.Command{
		Use:   "progress <item_id>",
		Short: "Record a structured progress checkpoint (0-100%) on a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items progress <item_id> --percent <0-100> [--note '...'] [--json|--text]"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			if !cmd.Flags().Changed("percent") || percent < 0 || percent > 100 {
				return rt.failValidation("--percent is required and must be an integer between 0 and 100.", hint)
			}
			cleanNote := strings.TrimSpace(note)
			body := fmt.Sprintf("[progress: %d%%]", percent)
			if cleanNote != "" {
				body = fmt.Sprintf("[progress: %d%%] %s", percent, cleanNote)
			}

			var (
				commentID string
				createdAt string
				kind      = "progress"
			)
			if rt.hasBridgeConfig(cmd) {
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalAddWorkItemComment(cmd.Context(), &api.InternalAddWorkItemCommentRequest{
					ItemId: itemID,
					Kind:   "progress",
					Body:   body,
					Progress: &api.InternalWorkItemProgressPayload{
						Percent: int32(percent),
						Note:    cleanNote,
					},
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				commentID = resp.Id
				createdAt = resp.CreatedAt
				if strings.TrimSpace(resp.Kind) != "" {
					kind = resp.Kind
				}
			} else {
				client, err := rt.publicClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.AddWorkItemComment(cmd.Context(), &api.AddWorkItemCommentRequest{
					ItemId:     itemID,
					AuthorKind: "user",
					Kind:       "progress",
					Body:       body,
					Progress: &api.WorkItemProgressPayload{
						Percent: int32(percent),
						Note:    cleanNote,
					},
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				commentID = resp.Id
				createdAt = resp.CreatedAt
				if strings.TrimSpace(resp.Kind) != "" {
					kind = resp.Kind
				}
			}
			if rt.isJSON() {
				out := map[string]any{
					"ok":         true,
					"item_id":    itemID,
					"comment_id": commentID,
					"kind":       kind,
					"percent":    percent,
					"body":       body,
					"created_at": createdAt,
				}
				if cleanNote != "" {
					out["note"] = cleanNote
				}
				return rt.printer().WriteJSON(out)
			}
			pairs := [][2]string{
				{"ITEM_ID", itemID},
				{"COMMENT_ID", commentID},
				{"PROGRESS", fmt.Sprintf("%d%%", percent)},
			}
			if cleanNote != "" {
				pairs = append(pairs, [2]string{"NOTE", cleanNote})
			}
			return rt.printer().WriteKV(pairs)
		},
	}
	cmd.Flags().IntVar(&percent, "percent", -1, "Progress percentage (0-100)")
	cmd.Flags().StringVar(&note, "note", "", "Optional progress note")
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
			const hint = "ello items attachment get <item_id_or_url> [attachment_id] --out <file> [--json|--text]"
			itemID, attID, err := parseAttachmentTargetArgs(args)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if strings.TrimSpace(outPath) == "" {
				return rt.failValidation("--out is required.", hint)
			}
			if err := validateLocalFilePath(outPath); err != nil {
				return rt.failValidation(fmt.Sprintf("Invalid --out path: %v", err), hint)
			}
			var (
				resp map[string]any
				cErr error
			)
			if rt.hasBridgeConfig(cmd) {
				client, _, bErr := rt.bridgeClient(cmd, hint)
				if bErr != nil {
					return bErr
				}
				resp, cErr = client.GetWorkItemAttachmentBase64(cmd.Context(), true, itemID, attID)
			} else {
				client, pErr := rt.publicClient(cmd, hint)
				if pErr != nil {
					return pErr
				}
				resp, cErr = client.GetWorkItemAttachmentBase64(cmd.Context(), false, itemID, attID)
			}
			if cErr != nil {
				return rt.failAPI(cErr, hint)
			}
			b64 := mapString(resp, "data_base64")
			rawBytes, decErr := base64.StdEncoding.DecodeString(b64)
			if decErr != nil {
				return rt.fail("INVALID_ATTACHMENT_PAYLOAD", fmt.Sprintf("Failed to decode base64 attachment: %v", decErr), hint, 1, nil)
			}
			writtenPath, wErr := writeSafeLocalFile(outPath, rawBytes)
			if wErr != nil {
				return rt.failValidation(fmt.Sprintf("Failed to write --out file: %v", wErr), hint)
			}
			out := map[string]any{
				"ok":            true,
				"item_id":       firstNonEmpty(mapString(resp, "item_id"), itemID),
				"attachment_id": firstNonEmpty(mapString(resp, "attachment_id"), mapString(resp, "filename"), attID),
				"filename":      firstNonEmpty(mapString(resp, "filename"), attID),
				"content_type":  mapString(resp, "content_type"),
				"size_bytes":    len(rawBytes),
				"output_path":   writtenPath,
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(out)
			}
			return rt.printer().WriteKV([][2]string{
				{"ITEM_ID", fmt.Sprint(out["item_id"])},
				{"ATTACHMENT_ID", fmt.Sprint(out["attachment_id"])},
				{"CONTENT_TYPE", fmt.Sprint(out["content_type"])},
				{"SIZE_BYTES", fmt.Sprintf("%d", len(rawBytes))},
				{"OUTPUT_PATH", writtenPath},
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
		// Accept:
		//   v1/items/<item_id>/attachments/<attachment_id>
		//   internal/v1/items/<item_id>/attachments/<attachment_id>
		//   items/<item_id>/attachments/<attachment_id>
		//   <item_id>/<attachment_id>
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
	var withBot string
	cmd := &cobra.Command{
		Use:   "unshare <item_id>",
		Short: "Revoke another Bot's share grant on a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items unshare <item_id> --with <bot_id_or_name> [--json|--text]"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			target := strings.TrimSpace(withBot)
			if target == "" {
				return rt.failValidation("--with is required (target Bot ID or name).", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalUnshareWorkItem(cmd.Context(), &api.InternalUnshareWorkItemRequest{
				ItemId: itemID,
				BotId:  target,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"ITEM_ID", resp.ItemId},
				{"BOT_ID", resp.BotId},
				{"UNSHARED", fmt.Sprintf("%t", resp.Unshared)},
			})
		},
	}
	cmd.Flags().StringVar(&withBot, "with", "", "Target Bot ID or name to unshare from")
	return cmd
}

func newItemsDeleteCmd(rt *cliRuntime) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "delete <item_id>",
		Short: "Delete a work item (internal Agent runs may only delete items they own or created)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello items delete <item_id> [--json|--text]"
			itemID := strings.TrimSpace(args[0])
			if itemID == "" {
				return rt.failValidation("item_id must not be empty.", hint)
			}
			if rt.hasBridgeConfig(cmd) {
				if force {
					return rt.failValidation("--force is restricted to human operators on the public control plane.", hint)
				}
				client, _, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				resp, err := client.InternalDeleteWorkItem(cmd.Context(), &api.InternalDeleteWorkItemRequest{
					ItemId: itemID,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.writeJSONOK(resp)
				}
				return rt.printer().WriteKV([][2]string{
					{"ITEM_ID", resp.ItemId},
					{"DELETED", fmt.Sprintf("%t", resp.Deleted)},
				})
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			if _, err := client.DeleteWorkItem(cmd.Context(), &api.DeleteWorkItemRequest{
				ItemId: itemID,
				Force:  force,
			}); err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(map[string]any{
					"ok":      true,
					"item_id": itemID,
					"deleted": true,
				})
			}
			return rt.printer().WriteKV([][2]string{
				{"ITEM_ID", itemID},
				{"DELETED", "true"},
			})
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Force delete even with open children/dependents (host public credentials only)")
	return cmd
}
