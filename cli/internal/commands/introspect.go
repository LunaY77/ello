package commands

import (
	"fmt"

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
				return rt.printer().WriteJSON(resp)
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
		Use:   "session",
		Short: "Inspect the active Ello session summary",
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
				return rt.printer().WriteJSON(resp)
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
	sessCmd.AddCommand(showCmd)
	return sessCmd
}
