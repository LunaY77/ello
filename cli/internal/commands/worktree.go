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
			resolvedProjectID := strings.TrimSpace(projectID)
			if rt.hasBridgeConfig(cmd) {
				client, creds, err := rt.bridgeClient(cmd, hint)
				if err != nil {
					return err
				}
				if resolvedProjectID == "" && creds.Headers["X-Ello-Project-Id"] == "" {
					if rt.resolvePublicToken(cmd) == "" {
						// Scoped Agent Run without public credentials: resolve visible
						// projects over the internal bridge (GET /internal/v1/projects)
						// so unbound sessions never fail with 401 MISSING_AUTH.
						return listVisibleWorktreesViaBridge(cmd, rt, client, hideBotWorkspaces, cursor, limit, hint)
					}
					autoID, err := resolveSingleProjectID(cmd, rt, hint)
					if err != nil {
						return err
					}
					resolvedProjectID = autoID
				}
				resp, err := client.InternalListWorktrees(cmd.Context(), &api.InternalListWorktreesRequest{
					ProjectId:         resolvedProjectID,
					HideBotWorkspaces: hideBotWorkspaces,
					Cursor:            cursor,
					Limit:             limit,
				})
				if err != nil {
					return rt.failAPI(err, hint)
				}
				if rt.isJSON() {
					return rt.writeJSONOK(resp)
				}
				return renderMapOrJSON(rt, resp.Data, "project_id", "count")
			}

			if resolvedProjectID == "" {
				autoID, err := resolveSingleProjectID(cmd, rt, hint)
				if err != nil {
					return err
				}
				resolvedProjectID = autoID
			}
			pubClient, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := pubClient.ListProjectWorktrees(cmd.Context(), &api.ListProjectWorktreesRequest{
				Pid:               resolvedProjectID,
				HideBotWorkspaces: hideBotWorkspaces,
				Cursor:            cursor,
				Limit:             limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, wt := range resp.Items {
				rows = append(rows, []string{
					wt.Id,
					wt.Branch,
					fmt.Sprintf("%t", wt.IsPrimary),
					wt.OwnerBotId,
					wt.Path,
				})
			}
			return rt.printer().WriteTable([]string{"ID", "BRANCH", "PRIMARY", "OWNER_BOT_ID", "PATH"}, rows)
		},
	}
	cmd.Flags().StringVar(&projectID, "project", "", "Project ID (defaults to active Run scope or the sole registered project)")
	cmd.Flags().BoolVar(&hideBotWorkspaces, "hide-bot-workspaces", false, "Exclude dedicated Bot workspaces")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum worktrees to return (1-200)")
	return cmd
}

func listVisibleWorktreesViaBridge(
	cmd *cobra.Command,
	rt *cliRuntime,
	client *api.Client,
	hideBotWorkspaces bool,
	cursor string,
	limit int32,
	hint string,
) error {
	projResp, err := client.InternalListProjects(cmd.Context(), &api.InternalListProjectsRequest{Limit: 100})
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if len(projResp.Items) == 0 {
		out := map[string]any{
			"ok": true,
			"data": map[string]any{
				"items":    []any{},
				"projects": []any{},
				"count":    0,
			},
		}
		if rt.isJSON() {
			return rt.printer().WriteJSON(out)
		}
		return rt.printer().WriteKV([][2]string{{"PROJECTS", "0"}, {"WORKTREES", "0"}})
	}
	if len(projResp.Items) == 1 {
		resp, lErr := client.InternalListWorktrees(cmd.Context(), &api.InternalListWorktreesRequest{
			ProjectId:         projResp.Items[0].Id,
			HideBotWorkspaces: hideBotWorkspaces,
			Cursor:            cursor,
			Limit:             limit,
		})
		if lErr != nil {
			return rt.failAPI(lErr, hint)
		}
		if rt.isJSON() {
			return rt.writeJSONOK(resp)
		}
		return renderMapOrJSON(rt, resp.Data, "project_id", "count")
	}

	allItems := make([]any, 0)
	projectSummaries := make([]map[string]string, 0, len(projResp.Items))
	for _, p := range projResp.Items {
		projectSummaries = append(projectSummaries, map[string]string{
			"id":          p.Id,
			"name":        p.Name,
			"root_path":   p.RootPath,
			"access_role": p.AccessRole,
		})
		wtResp, lErr := client.InternalListWorktrees(cmd.Context(), &api.InternalListWorktreesRequest{
			ProjectId:         p.Id,
			HideBotWorkspaces: hideBotWorkspaces,
			Limit:             limit,
		})
		if lErr != nil {
			return rt.failAPI(lErr, hint)
		}
		if items, ok := wtResp.Data["items"].([]any); ok {
			allItems = append(allItems, items...)
		}
	}
	agg := map[string]any{
		"ok": true,
		"data": map[string]any{
			"projects": projectSummaries,
			"items":    allItems,
			"count":    len(allItems),
		},
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(agg)
	}
	return rt.printer().WriteKV([][2]string{
		{"PROJECTS", fmt.Sprintf("%d", len(projectSummaries))},
		{"WORKTREES", fmt.Sprintf("%d", len(allItems))},
	})
}

// resolveSingleProjectID queries GET /v1/projects when --project is omitted
// outside a project-bound run scope. If exactly one project exists it returns
// that project's ID; otherwise it returns a structured error listing available
// project IDs and names.
func resolveSingleProjectID(cmd *cobra.Command, rt *cliRuntime, hint string) (string, error) {
	pubClient, err := rt.publicClient(cmd, hint)
	if err != nil {
		return "", err
	}
	resp, err := pubClient.ListProjects(cmd.Context(), &api.ListProjectsRequest{Limit: 100})
	if err != nil {
		listHint := "Pass --project <project_id> explicitly or check control-plane connectivity with 'ello doctor'."
		if rt.hasBridgeConfig(cmd) && rt.resolvePublicToken(cmd) == "" {
			listHint = "Pass --project <project_id> explicitly (inspect your active scope with 'ello whoami --json'); scoped Agent runs do not hold local_admin credentials for /v1/projects."
		}
		return "", rt.failAPI(err, listHint)
	}
	if len(resp.Items) == 0 {
		return "", rt.fail(
			"NO_PROJECTS",
			"No projects are registered; create a project first or pass --project <project_id>.",
			hint,
			1,
			nil,
		)
	}
	if len(resp.Items) == 1 {
		return resp.Items[0].Id, nil
	}

	labels := make([]string, 0, len(resp.Items))
	details := make([]map[string]string, 0, len(resp.Items))
	for _, p := range resp.Items {
		label := p.Id
		if strings.TrimSpace(p.Name) != "" {
			label = fmt.Sprintf("%s (%s)", p.Id, p.Name)
		}
		labels = append(labels, label)
		details = append(details, map[string]string{
			"id":   p.Id,
			"name": p.Name,
		})
	}
	return "", rt.fail(
		"AMBIGUOUS_PROJECT",
		fmt.Sprintf("Multiple projects exist and no --project was specified; specify --project explicitly. Available projects: %s", strings.Join(labels, ", ")),
		fmt.Sprintf("Pass --project <project_id>, e.g. 'ello worktree list --project %s --json' (available: %s).", resp.Items[0].Id, strings.Join(labels, ", ")),
		2,
		map[string]any{"available_projects": details},
	)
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
		Long: "Create an isolated Git worktree and optionally acquire an exclusive or shared_readonly lease.\n\n" +
			"Project binding: in a project-bound session, --project defaults to the active Run scope. " +
			"In an unbound session (for example, a Bot Home session without a bound project), --project <project_id> is REQUIRED " +
			"(discover project IDs with 'ello worktree list --json' or 'ello whoami --json').",
		Args: cobra.NoArgs,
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
				return rt.writeJSONOK(resp)
			}
			return renderMapOrJSON(rt, resp.Data, "worktree_id", "branch", "path")
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "New Git branch name")
	cmd.Flags().StringVar(&projectID, "project", "", "Project ID (defaults to active project-bound session scope; required when running in an unbound session)")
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
		Short: "Release the caller's worktree lease and optionally delete a clean non-primary worktree",
		Long: "Release the caller's lease on a Git worktree.\n\n" +
			"Deletion semantics:\n" +
			"  - Without --delete: ONLY releases the caller's lease while preserving the worktree directory and Git branch on disk.\n" +
			"  - With --delete: releases the lease AND deletes the clean non-primary worktree directory from disk (add --delete-branch to also delete its local Git branch).",
		Args: cobra.ExactArgs(1),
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
				return rt.writeJSONOK(resp)
			}
			return renderMapOrJSON(rt, resp.Data, "worktree_id", "released", "deleted")
		},
	}
	cmd.Flags().BoolVar(&deleteWorktree, "delete", false, "Delete the clean non-primary worktree directory after releasing the lease (without --delete, only releases the lease and preserves directory and branch)")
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
				return rt.writeJSONOK(resp)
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
