package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validWorktreeLeaseModes      = []string{"exclusive", "shared_readonly"}
	validWorktreeHarnessPolicies = []string{"keep_current", "switch_on_next_turn"}
)

func newWorktreeCmd(rt *cliRuntime) *cobra.Command {
	wtCmd := &cobra.Command{
		Use:   "worktree",
		Short: "Manage isolated Git worktrees, leases, and Bot handovers",
	}
	wtCmd.AddCommand(
		newWorktreeListCmd(rt),
		newWorktreeCreateCmd(rt),
		newWorktreeReleaseCmd(rt),
		newWorktreeHandoverCmd(rt),
	)
	return wtCmd
}

func newWorktreeListCmd(rt *cliRuntime) *cobra.Command {
	var (
		projectID         string
		hideBotWorkspaces bool
		cursor            string
		limit             int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List project worktrees and active lease ownership",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello worktree list [--project <id>] [--hide-bot-workspaces] [--limit 50] --json"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalListWorktrees(cmd.Context(), &api.InternalListWorktreesRequest{
				ProjectId:         strings.TrimSpace(projectID),
				HideBotWorkspaces: hideBotWorkspaces,
				Cursor:            cursor,
				Limit:             limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return renderMapOrJSON(rt, resp.Data, "project_id", "count")
		},
	}
	cmd.Flags().StringVar(&projectID, "project", "", "Project ID (defaults to active Run scope)")
	cmd.Flags().BoolVar(&hideBotWorkspaces, "hide-bot-workspaces", false, "Exclude dedicated Bot workspaces")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum worktrees to return (1-200)")
	return cmd
}

func newWorktreeCreateCmd(rt *cliRuntime) *cobra.Command {
	var (
		branch           string
		projectID        string
		baseBranch       string
		displayName      string
		parentWorktreeID string
		leaseMode        string
		acquireLease     bool
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an isolated Git worktree and optionally acquire an exclusive lease",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello worktree create --branch '<branch>' [--project <id>] [--lease-mode exclusive|shared_readonly] --json"
			if strings.TrimSpace(branch) == "" {
				return rt.failValidation("--branch is required.", hint)
			}
			if !slices.Contains(validWorktreeLeaseModes, leaseMode) {
				return rt.failValidation(fmt.Sprintf("Invalid --lease-mode %q (allowed: exclusive, shared_readonly).", leaseMode), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			acq := acquireLease
			resp, err := client.CreateWorktreeWithOptions(cmd.Context(), &api.WorktreeCreatePayload{
				ProjectID:        strings.TrimSpace(projectID),
				Branch:           strings.TrimSpace(branch),
				BaseBranch:       strings.TrimSpace(baseBranch),
				DisplayName:      displayName,
				ParentWorktreeID: strings.TrimSpace(parentWorktreeID),
				AcquireLease:     &acq,
				LeaseMode:        leaseMode,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return renderMapOrJSON(rt, resp.Data, "worktree_id", "branch", "path")
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "New Git branch name")
	cmd.Flags().StringVar(&projectID, "project", "", "Project ID (defaults to active Run scope)")
	cmd.Flags().StringVar(&baseBranch, "base-branch", "", "Base branch or Git ref")
	cmd.Flags().StringVar(&displayName, "name", "", "Display name for the worktree")
	cmd.Flags().StringVar(&parentWorktreeID, "parent", "", "Parent worktree ID")
	cmd.Flags().StringVar(&leaseMode, "lease-mode", "exclusive", "Lease mode: exclusive|shared_readonly")
	cmd.Flags().BoolVar(&acquireLease, "lease", true, "Acquire a lease immediately upon creation")
	return cmd
}

func newWorktreeReleaseCmd(rt *cliRuntime) *cobra.Command {
	var (
		deleteWorktree bool
		deleteBranch   bool
	)
	cmd := &cobra.Command{
		Use:   "release <worktree_id>",
		Short: "Release the caller's worktree lease and optionally remove a clean non-primary worktree",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello worktree release <worktree_id> [--delete] [--delete-branch] --json"
			wtID := strings.TrimSpace(args[0])
			if wtID == "" {
				return rt.failValidation("worktree_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalReleaseWorktree(cmd.Context(), &api.InternalReleaseWorktreeRequest{
				WorktreeId:     wtID,
				DeleteWorktree: deleteWorktree,
				DeleteBranch:   deleteBranch,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return renderMapOrJSON(rt, resp.Data, "worktree_id", "released", "deleted")
		},
	}
	cmd.Flags().BoolVar(&deleteWorktree, "delete", false, "Delete the non-primary worktree after releasing lease")
	cmd.Flags().BoolVar(&deleteBranch, "delete-branch", false, "Also delete the local Git branch when deleting worktree")
	return cmd
}

func newWorktreeHandoverCmd(rt *cliRuntime) *cobra.Command {
	var (
		toBot         string
		instruction   string
		harnessPolicy string
		expectedRev   int32
	)
	cmd := &cobra.Command{
		Use:   "handover <worktree_id>",
		Short: "Hand over worktree ownership to another Bot without interrupting active runs",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello worktree handover <worktree_id> --to <bot_id> [--instruction '<note>'] --json"
			wtID := strings.TrimSpace(args[0])
			if wtID == "" {
				return rt.failValidation("worktree_id must not be empty.", hint)
			}
			if strings.TrimSpace(toBot) == "" {
				return rt.failValidation("--to is required.", hint)
			}
			if !slices.Contains(validWorktreeHarnessPolicies, harnessPolicy) {
				return rt.failValidation(fmt.Sprintf("Invalid --harness-policy %q (allowed: keep_current, switch_on_next_turn).", harnessPolicy), hint)
			}
			if cmd.Flags().Changed("expected-revision") && expectedRev < 1 {
				return rt.failValidation("--expected-revision must be >= 1.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalHandoverWorktree(cmd.Context(), &api.InternalHandoverWorktreeRequest{
				WorktreeId:       wtID,
				TargetBotId:      strings.TrimSpace(toBot),
				Instruction:      instruction,
				HarnessPolicy:    harnessPolicy,
				ExpectedRevision: expectedRev,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return renderMapOrJSON(rt, resp.Data, "worktree_id", "target_bot_id", "status")
		},
	}
	cmd.Flags().StringVar(&toBot, "to", "", "Target Bot ID")
	cmd.Flags().StringVar(&instruction, "instruction", "", "Handover instructions for the target Bot")
	cmd.Flags().StringVar(&harnessPolicy, "harness-policy", "keep_current", "Harness policy: keep_current|switch_on_next_turn")
	cmd.Flags().Int32Var(&expectedRev, "expected-revision", 0, "Optional expected worktree revision (>= 1)")
	return cmd
}
