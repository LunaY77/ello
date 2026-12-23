package commands

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newWhoAmICmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Inspect authenticated Bot identity, active session/worktree, and runtime endpoints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello whoami [--json|--text]"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalWhoAmI(cmd.Context(), &api.InternalWhoAmIRequest{})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			pairs := make([][2]string, 0, 14)
			if resp.Bot != nil {
				pairs = append(pairs,
					[2]string{"BOT_ID", resp.Bot.Id},
					[2]string{"BOT_NAME", resp.Bot.Name},
					[2]string{"BOT_ROLE", resp.Bot.Role},
					[2]string{"DEFAULT_HARNESS", resp.Bot.DefaultHarnessId},
				)
				if resp.Bot.DefaultModel != "" {
					pairs = append(pairs, [2]string{"DEFAULT_MODEL", resp.Bot.DefaultModel})
				}
				if resp.Bot.DefaultPermissionMode != "" {
					pairs = append(pairs, [2]string{"PERMISSION_MODE", resp.Bot.DefaultPermissionMode})
				}
			}
			if resp.Session != nil {
				pairs = append(pairs,
					[2]string{"SESSION_ID", resp.Session.Id},
					[2]string{"SESSION_KIND", resp.Session.Kind},
					[2]string{"SESSION_TITLE", resp.Session.Title},
				)
				if resp.Session.ProjectId != "" {
					pairs = append(pairs, [2]string{"PROJECT_ID", resp.Session.ProjectId})
				}
				if resp.Session.WorktreeId != "" {
					pairs = append(pairs, [2]string{"WORKTREE_ID", resp.Session.WorktreeId})
				}
				if resp.Session.WorktreePath != "" {
					pairs = append(pairs, [2]string{"WORKTREE_PATH", resp.Session.WorktreePath})
				}
				if resp.Session.Branch != "" {
					pairs = append(pairs, [2]string{"BRANCH", resp.Session.Branch})
				}
			}
			pairs = append(pairs, [2]string{"RUN_ID", resp.RunId})
			if resp.SwarmId != "" {
				pairs = append(pairs, [2]string{"SWARM_ID", resp.SwarmId})
			}
			if resp.DispatchId != "" {
				pairs = append(pairs, [2]string{"DISPATCH_ID", resp.DispatchId})
			}
			if resp.ElloUrl != "" {
				pairs = append(pairs, [2]string{"ELLO_URL", resp.ElloUrl})
			}
			if resp.BundledSkillPath != "" {
				pairs = append(pairs, [2]string{"BUNDLED_SKILL_PATH", resp.BundledSkillPath})
			}
			return rt.printer().WriteKV(pairs)
		},
	}
}

func newSessionCmd(rt *cliRuntime) *cobra.Command {
	sessCmd := &cobra.Command{
		Use:     "session",
		Aliases: []string{"sessions"},
		Short:   "Inspect the active Ello session or list control-plane sessions",
	}
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show current session workspace, branch, run state, pending asks, and work item counts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello session show [--json|--text]"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalGetSession(cmd.Context(), &api.InternalGetSessionRequest{})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			pairs := [][2]string{
				{"SESSION_ID", resp.Id},
				{"KIND", resp.SessionKind},
				{"TITLE", resp.Title},
				{"BOT", fmt.Sprintf("%s (%s)", firstNonEmpty(resp.BotName, resp.BotId), resp.BotId)},
				{"HARNESS", resp.HarnessId},
			}
			if resp.ProjectId != "" {
				pairs = append(pairs, [2]string{"PROJECT_ID", resp.ProjectId})
			}
			if resp.WorktreeId != "" {
				pairs = append(pairs, [2]string{"WORKTREE_ID", resp.WorktreeId})
			}
			if resp.WorktreePath != "" {
				pairs = append(pairs, [2]string{"WORKTREE_PATH", resp.WorktreePath})
			}
			if resp.Branch != "" {
				pairs = append(pairs, [2]string{"BRANCH", resp.Branch})
			}
			if resp.ActiveRun != nil {
				pairs = append(pairs, [2]string{"ACTIVE_RUN", fmt.Sprintf("%s (%s)", resp.ActiveRun.Id, resp.ActiveRun.Status)})
			} else {
				pairs = append(pairs, [2]string{"ACTIVE_RUN", "none"})
			}
			pairs = append(pairs,
				[2]string{"QUEUED_COUNT", fmt.Sprintf("%d", resp.QueuedCount)},
				[2]string{"PENDING_INBOX", fmt.Sprintf("%d", resp.PendingInboxCount)},
				[2]string{"PENDING_ASKS", fmt.Sprintf("%d", resp.PendingAskCount)},
				[2]string{"WORK_ITEMS", fmt.Sprintf("%d", resp.WorkItemCount)},
				[2]string{"LATEST_SEQ", fmt.Sprintf("%d", resp.LatestSeq)},
			)
			return rt.printer().WriteKV(pairs)
		},
	}
	sessCmd.AddCommand(showCmd, newSessionListCmd(rt), newSessionDelegationsCmd(rt))
	return sessCmd
}

func newSessionDelegationsCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "delegations [session_id]",
		Short: "List live and recent delegated worker sessions and Swarm tasks for a session",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello session delegations [session_id] [--json|--text]"
			var sessionID string
			if len(args) == 1 {
				sessionID = strings.TrimSpace(args[0])
			}
			if sessionID == "" {
				sessionID = strings.TrimSpace(os.Getenv("ELLO_SESSION_ID"))
			}
			if sessionID == "" {
				if auth, err := loadFallbackRunAuthFile(); err == nil && auth != nil {
					sessionID = strings.TrimSpace(auth.SessionID)
				}
			}
			if sessionID == "" {
				return rt.failValidation("session_id is required (pass <session_id> or run inside an active session with ELLO_SESSION_ID set).", hint)
			}
			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListSessionDelegations(cmd.Context(), &api.ListSessionDelegationsRequest{
				Sid: sessionID,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				activity := firstNonEmpty(item.CurrentActivity, "-")
				branch := firstNonEmpty(item.Branch, "-")
				rows = append(rows, []string{
					item.Id,
					firstNonEmpty(item.SessionId, "-"),
					firstNonEmpty(item.BotName, item.BotId),
					item.Status,
					fmt.Sprintf("%ds", item.ElapsedSeconds),
					fmt.Sprintf("%d", item.SubWorkerCount),
					branch,
					activity,
					item.Title,
				})
			}
			return rt.printer().WriteTable([]string{"ID", "SESSION", "BOT", "STATUS", "ELAPSED", "SUB", "BRANCH", "ACTIVITY", "TITLE"}, rows)
		},
	}
}

func newSessionListCmd(rt *cliRuntime) *cobra.Command {
	var (
		botRef           string
		fromRef          string
		parentSessionID  string
		originWorkflowID string
		live             bool
		q                string
		includeArchived  bool
		limit            int32
		cursor           string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List sessions from the public control-plane with bot, origin, parent, workflow, and live filters",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello session list [--bot <id|name>] [--from <bot id|name>] [--parent-session <sid>] [--workflow <wf_id>] [--live|--live=false] [--q <query>] [--include-archived] [--limit 50] [--cursor <cursor>] [--json|--text]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resolvedBotID, err := resolveSessionFilterBotID(cmd.Context(), client, rt, botRef, "--bot", hint)
			if err != nil {
				return err
			}
			resolvedOriginBotID, err := resolveSessionFilterBotID(cmd.Context(), client, rt, fromRef, "--from", hint)
			if err != nil {
				return err
			}
			var livePtr *bool
			if cmd.Flags().Changed("live") {
				v := live
				livePtr = &v
			}
			resp, err := client.ListSessions(cmd.Context(), &api.ListSessionsRequest{
				BotId:            resolvedBotID,
				OriginBotId:      resolvedOriginBotID,
				ParentSessionId:  strings.TrimSpace(parentSessionID),
				OriginWorkflowId: strings.TrimSpace(originWorkflowID),
				Live:             livePtr,
				Q:                strings.TrimSpace(q),
				IncludeArchived:  includeArchived,
				Limit:            limit,
				Cursor:           strings.TrimSpace(cursor),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				origin := firstNonEmpty(item.OriginBotName, item.OriginBotId, item.OriginWorkflowName, item.OriginWorkflowId)
				if origin == "" {
					origin = "-"
				}
				preview := item.LastMessagePreview
				if preview == "" {
					preview = "-"
				}
				rows = append(rows, []string{
					item.Id,
					item.SessionKind,
					firstNonEmpty(item.BotName, item.BotId),
					origin,
					fmt.Sprintf("%d", item.UnreadCount),
					item.Title,
					preview,
				})
			}
			return rt.printer().WriteTable([]string{"ID", "KIND", "BOT", "ORIGIN", "UNREAD", "TITLE", "PREVIEW"}, rows)
		},
	}
	cmd.Flags().StringVar(&botRef, "bot", "", "Filter by owner Bot ID or name")
	cmd.Flags().StringVar(&fromRef, "from", "", "Filter by originating Bot ID or name (origin_bot_id)")
	cmd.Flags().StringVar(&parentSessionID, "parent-session", "", "Filter by parent session ID (parent_session_id)")
	cmd.Flags().StringVar(&originWorkflowID, "workflow", "", "Filter by originating workflow ID (origin_workflow_id)")
	cmd.Flags().BoolVar(&live, "live", false, "Filter live sessions (--live for true, --live=false for non-live)")
	cmd.Flags().StringVar(&q, "q", "", "Filter sessions by title substring")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "Include archived sessions")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum sessions to return (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	return cmd
}

func resolveSessionFilterBotID(
	ctx context.Context,
	client *api.Client,
	rt *cliRuntime,
	rawRef, flagName, hint string,
) (string, error) {
	cleaned := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawRef), "@"))
	if cleaned == "" {
		return "", nil
	}
	if strings.HasPrefix(cleaned, "bot_") {
		return cleaned, nil
	}
	var cursor string
	for range 20 {
		resp, err := client.ListBots(ctx, &api.ListBotsRequest{
			IncludeArchived: true,
			Cursor:          cursor,
			Limit:           200,
		})
		if err != nil {
			return "", rt.failAPI(err, hint)
		}
		for _, bot := range resp.Items {
			if strings.EqualFold(strings.TrimSpace(bot.Name), cleaned) || bot.Id == cleaned {
				return bot.Id, nil
			}
		}
		if !resp.HasMore || strings.TrimSpace(resp.NextCursor) == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return "", rt.fail(
		"RESOURCE_NOT_FOUND",
		fmt.Sprintf("Bot %q specified by %s was not found.", rawRef, flagName),
		hint,
		1,
		map[string]any{"flag": flagName, "bot": rawRef},
	)
}
