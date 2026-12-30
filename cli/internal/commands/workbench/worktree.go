package workbench

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

var (
	validWorktreeLeaseModes      = []string{"exclusive", "shared_readonly"}
	validWorktreeHarnessPolicies = []string{"keep_current", "switch_on_next_turn"}
)

func newWorktreeCmd(rt *clictx.Runtime) *cobra.Command {
	wtCmd := &cobra.Command{
		Use:   "worktree",
		Short: "Inspect, create, hand over, and release Git worktrees",
	}
	wtCmd.AddCommand(
		newWorktreePsCmd(rt),
		newWorktreeListCmd(rt),
		newWorktreeShowCmd(rt),
		newWorktreeCreateCmd(rt),
		newWorktreeReleaseCmd(rt),
		newWorktreeHandoverCmd(rt),
	)
	return wtCmd
}

func newWorktreePsCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		all     bool
		project string
		limit   int32
	)
	const hint = "ello worktree ps [--all] [--project <id|name>] [--limit 20] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "ps",
		Short: "Show active managed worktrees, owners, sessions, and listening ports (SQLite)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.IntRange("--limit", int(limit), 1, 200),
				clictx.NoControl("--project", project),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListWorktreePs(cmd.Context(), &api.ListWorktreePsRequest{
				Project: api.NonEmptyPtr(project),
				All:     all,
				Limit:   api.PositiveInt32Ptr(limit),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().BoolVar(&all, "all", false, "Include inactive worktrees older than 7 days")
	cmd.Flags().StringVar(&project, "project", "", "Filter by project ID or name")
	cmd.Flags().Int32Var(&limit, "limit", 20, "Maximum worktrees to return (1-200)")
	return cmd
}

func newWorktreeShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello worktree show <worktree_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "show <worktree_id>",
		Short: "Inspect a single managed worktree and its lease metadata",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wtID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("worktree_id", wtID)); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			if caller.IsAgentRun {
				psResp, pErr := client.ListWorktreePs(cmd.Context(), &api.ListWorktreePsRequest{All: true, Limit: api.Ptr(int32(200))})
				if pErr != nil {
					return pErr
				}
				for _, item := range psResp.Items {
					if item.WorktreeId == wtID {
						return rt.WriteResult(cmd, item)
					}
				}
				return clictx.NotFoundErr(
					output.CodeNotFound,
					fmt.Sprintf("Worktree %q was not found in caller scope.", wtID),
					hint,
					map[string]any{"entity": "worktree", "worktree_id": wtID},
				)
			}
			resp, err := client.GetWorktree(cmd.Context(), &api.GetWorktreeRequest{Wid: wtID})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
}

func newWorktreeListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		projectRef        string
		hideBotWorkspaces bool
		page              clictx.PaginationFlags
	)
	const hint = "ello worktree list [--project <id|name>] [--hide-bot-workspaces] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List worktrees for a project",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			rules := append(clictx.ValidatePagination(&page, 200),
				clictx.NoControl("--project", projectRef),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedPID, err := clictx.ResolveProjectID3Tier(cmd, rt, client, &caller, projectRef, "ello worktree list")
			if err != nil {
				return err
			}
			resp, err := client.ListProjectWorktrees(cmd.Context(), &api.ListProjectWorktreesRequest{
				Pid:               resolvedPID,
				HideBotWorkspaces: hideBotWorkspaces,
				Cursor:            strings.TrimSpace(page.Cursor),
				Limit:             api.PositiveInt32Ptr(page.Limit),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp, clictx.NextPageOptions("ello worktree list --project "+resolvedPID, api.DerefStr(resp.NextCursor), page.Limit))
		}),
	}
	cmd.Flags().StringVar(&projectRef, "project", "", "Project ID or name (auto-resolved from session -> cwd -> sole authorized project)")
	cmd.Flags().BoolVar(&hideBotWorkspaces, "hide-bot-workspaces", false, "Exclude dedicated Bot workspaces")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum worktrees to return (1-200)")
	return cmd
}

func newWorktreeCreateCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		branch           string
		projectRef       string
		baseRef          string
		baseBranchAlias  string
		displayName      string
		parentWorktreeID string
		leaseMode        string
		acquireLease     bool
		idempotencyKey   string
	)
	const hint = "ello worktree create [--project <id|name>] --branch '<branch>' [--base <ref>] [--lease] [--lease-mode exclusive|shared_readonly] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an isolated Git worktree and optionally acquire an exclusive lease",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			cleanBranch := strings.TrimSpace(branch)
			resolvedBase, err := clictx.ResolveStringAlias(baseRef, baseBranchAlias, "--base", "--base-branch")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.Required("--branch", cleanBranch),
				clictx.NoControl("--branch", cleanBranch),
				clictx.Reject(strings.Contains(cleanBranch, "..") || strings.ContainsAny(cleanBranch, "?#%"), "--branch contains forbidden characters ('..', '?', '#', or '%')."),
				clictx.NoControl("--base", resolvedBase),
				clictx.OptionalResourceID("--project", projectRef),
				clictx.NoControl("--name", displayName),
				clictx.OptionalResourceID("--parent", parentWorktreeID),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.RequiredOneOf("--lease-mode", leaseMode, validWorktreeLeaseModes),
			); err != nil {
				return err
			}

			payload := &api.WorktreeCreateRequest{
				Branch:           cleanBranch,
				BaseBranch:       api.NonEmptyPtr(resolvedBase),
				CreateBranch:     api.Ptr(true),
				DisplayName:      api.NonEmptyPtr(displayName),
				ParentWorktreeId: api.NonEmptyPtr(parentWorktreeID),
				AcquireLease:     api.Ptr(acquireLease),
				LeaseMode:        api.Ptr(leaseMode),
			}
			pidPlaceholder := clictx.FirstNonEmpty(strings.TrimSpace(projectRef), "<resolved_project_id>")
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/projects/" + pidPlaceholder + "/worktrees",
				IdempotencyKey: idempotencyKey,
				Body:           payload,
				Timeout:        60 * time.Second,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				resolvedPID, err := clictx.ResolveProjectID3Tier(cmd, rt, client, &caller, projectRef, "ello worktree create")
				if err != nil {
					return nil, err
				}
				payload.Pid = resolvedPID
				resp, err := client.CreateProjectWorktree(cmd.Context(), payload)
				if err != nil {
					return nil, err
				}
				out := map[string]any{
					"ok":         true,
					"project_id": resolvedPID,
					"worktree":   resp.Worktree,
					"items":      resp.Items,
				}
				if resp.Worktree != nil && resp.Worktree.Id != "" {
					out["id"] = resp.Worktree.Id
					out["worktree_id"] = resp.Worktree.Id
				} else if len(resp.Items) == 1 && resp.Items[0].Id != "" {
					out["id"] = resp.Items[0].Id
					out["worktree_id"] = resp.Items[0].Id
				}
				return out, nil
			})
		}),
	}
	cmd.Flags().StringVar(&branch, "branch", "", "New Git branch name")
	cmd.Flags().StringVar(&projectRef, "project", "", "Project ID or name (auto-resolved from session -> cwd -> sole authorized project)")
	cmd.Flags().StringVar(&baseRef, "base", "", "Base branch or Git ref")
	cmd.Flags().StringVar(&baseBranchAlias, "base-branch", "", "Alias for --base")
	cmd.Flags().StringVar(&displayName, "name", "", "Display name for the worktree")
	cmd.Flags().StringVar(&parentWorktreeID, "parent", "", "Parent worktree ID")
	cmd.Flags().StringVar(&leaseMode, "lease-mode", "exclusive", "Lease mode: exclusive|shared_readonly")
	cmd.Flags().BoolVar(&acquireLease, "lease", true, "Acquire a lease immediately upon creation")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newWorktreeReleaseCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		deleteWorktree bool
		deleteBranch   bool
	)
	const hint = "ello worktree release <worktree_id> [--delete] [--delete-branch] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "release <worktree_id>",
		Short: "Release caller's worktree lease and optionally delete a clean non-primary worktree",
		Long: "Release the active worktree lease.\n" +
			"Without --delete, releases only the lease and preserves the worktree directory and Git branch.\n" +
			"With --delete, also removes the clean non-primary worktree directory (and branch when --delete-branch is set).",
		Args: cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wtID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("worktree_id", wtID)); err != nil {
				return err
			}
			req := &api.ReleaseWorktreeRequest{
				Wid:            wtID,
				DeleteWorktree: deleteWorktree,
				DeleteBranch:   deleteBranch,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPost,
				Path:    "/v1/worktrees/" + wtID + "/release",
				Body:    req,
				Timeout: 30 * time.Second,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.ReleaseWorktree(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().BoolVar(&deleteWorktree, "delete", false, "Delete the clean non-primary worktree directory after releasing the lease")
	cmd.Flags().BoolVar(&deleteBranch, "delete-branch", false, "Also delete the local Git branch when deleting worktree")
	return cmd
}

func newWorktreeHandoverCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		toBot         string
		instruction   string
		harnessPolicy string
		expectedRev   int32
	)
	const hint = "ello worktree handover <worktree_id> --to <bot_name|id> [--instruction '<note>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "handover <worktree_id>",
		Short: "Hand over worktree ownership to another Bot (accepts Bot name or ID)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wtID := strings.TrimSpace(args[0])
			cleanTarget := strings.TrimSpace(toBot)
			if err := clictx.Check(
				clictx.ResourceID("worktree_id", wtID),
				clictx.ResourceID("--to", cleanTarget),
				clictx.TextInput("--instruction", instruction),
				clictx.RequiredOneOf("--harness-policy", harnessPolicy, validWorktreeHarnessPolicies),
				clictx.Reject(cmd.Flags().Changed("expected-revision") && expectedRev < 1, "--expected-revision must be >= 1."),
			); err != nil {
				return err
			}
			req := &api.WorktreeHandoverRequest{
				Wid:           wtID,
				TargetBotId:   cleanTarget,
				Instruction:   api.NonEmptyPtr(instruction),
				HarnessPolicy: api.NonEmptyPtr(harnessPolicy),
			}
			if cmd.Flags().Changed("expected-revision") {
				req.ExpectedRevision = api.Ptr(expectedRev)
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/worktrees/" + wtID + "/handover",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.HandoverWorktree(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&toBot, "to", "", "Target Bot name or ID")
	cmd.Flags().StringVar(&instruction, "instruction", "", "Handover instructions for the target Bot")
	cmd.Flags().StringVar(&harnessPolicy, "harness-policy", "keep_current", "Harness policy: keep_current|switch_on_next_turn")
	cmd.Flags().Int32Var(&expectedRev, "expected-revision", 0, "Optional expected worktree revision (>= 1)")
	return cmd
}
