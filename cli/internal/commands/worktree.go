package commands

import (
	"fmt"
	"os"
	"path/filepath"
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

func newWorktreePsCmd(rt *cliRuntime) *cobra.Command {
	var (
		all     bool
		project string
		limit   int32
	)
	cmd := &cobra.Command{
		Use:   "ps",
		Short: "Show active managed worktrees, owners, sessions, and listening ports (SQLite)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello worktree ps [--all] [--project <id|name>] [--limit 20] [--fields <cols>]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(project, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListWorktreePs(cmd.Context(), &api.ListWorktreePsRequest{
				Project: strings.TrimSpace(project),
				All:     all,
				Limit:   limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Items == nil {
				resp.Items = []api.WorktreePsItemView{}
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Include inactive worktrees older than 7 days")
	cmd.Flags().StringVar(&project, "project", "", "Filter by project ID or name")
	cmd.Flags().Int32Var(&limit, "limit", 20, "Maximum worktrees to return (1-200)")
	return cmd
}

func newWorktreeShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "show <worktree_id>",
		Short: "Inspect a single managed worktree and its lease metadata",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello worktree show <worktree_id> [--fields <cols>]"
			wtID := strings.TrimSpace(args[0])
			if err := validateResourceID(wtID, "worktree_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if caller.IsAgentRun {
				psResp, pErr := client.ListWorktreePs(cmd.Context(), &api.ListWorktreePsRequest{
					All:   true,
					Limit: 200,
				})
				if pErr != nil {
					return rt.failAPI(pErr, hint)
				}
				for _, item := range psResp.Items {
					if item.WorktreeId == wtID {
						return rt.writeResult(cmd, item)
					}
				}
				return rt.failNotFound("RESOURCE_NOT_FOUND", fmt.Sprintf("Worktree %q was not found in caller scope.", wtID), hint, map[string]any{"worktree_id": wtID})
			}
			resp, err := client.GetWorktree(cmd.Context(), &api.GetWorktreeRequest{Wid: wtID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newWorktreeListCmd(rt *cliRuntime) *cobra.Command {
	var (
		projectRef        string
		hideBotWorkspaces bool
		cursor            string
		limit             int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List worktrees for a project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello worktree list [--project <id|name>] [--hide-bot-workspaces] [--limit 50] [--cursor <c>] [--fields <cols>]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedPID, err := resolveProjectID3Tier(cmd, rt, client, &caller, projectRef, "ello worktree list", hint)
			if err != nil {
				return err
			}
			resp, err := client.ListProjectWorktrees(cmd.Context(), &api.ListProjectWorktreesRequest{
				Pid:               resolvedPID,
				HideBotWorkspaces: hideBotWorkspaces,
				Cursor:            strings.TrimSpace(cursor),
				Limit:             limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Items == nil {
				resp.Items = []api.WorktreeInfo{}
			}
			nextCmd := ""
			if resp.NextCursor != "" {
				nextCmd = fmt.Sprintf("ello worktree list --project %s --limit %d --cursor %s", resolvedPID, limit, resp.NextCursor)
			}
			return rt.writeResult(cmd, resp, resultOptions{
				NextCursor:  resp.NextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&projectRef, "project", "", "Project ID or name (auto-resolved from session -> cwd -> sole authorized project)")
	cmd.Flags().BoolVar(&hideBotWorkspaces, "hide-bot-workspaces", false, "Exclude dedicated Bot workspaces")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum worktrees to return (1-200)")
	return cmd
}

// resolveProjectID3Tier resolves a project ID from an explicit `--project`
// value (ID or case-insensitive name), or when omitted follows the strict
// 3-tier priority:
//  1. Active session bound project (ELLO_PROJECT_ID / run auth / GET /v1/whoami)
//  2. Current working directory matching a registered project root_path
//  3. Sole visible/authorized project
//
// When multiple candidate projects exist without an unambiguous match, it
// returns semantic exit code 2 (AMBIGUOUS_PROJECT) listing all project names.
func resolveProjectID3Tier(
	cmd *cobra.Command,
	rt *cliRuntime,
	client *api.Client,
	caller *callerContext,
	explicitRef string,
	cmdPrefix string,
	hint string,
) (string, error) {
	cleaned := strings.TrimSpace(explicitRef)
	if cleaned != "" {
		if strings.HasPrefix(cleaned, "proj_") {
			if err := validateResourceID(cleaned, "--project"); err != nil {
				return "", rt.failValidation(err.Error(), hint)
			}
			return cleaned, nil
		}
		projects, err := fetchAllVisibleProjects(cmd, client)
		if err != nil {
			return "", rt.failAPI(err, hint)
		}
		var matches []api.ProjectInfo
		for _, p := range projects {
			if p.Id == cleaned || strings.EqualFold(strings.TrimSpace(p.Name), cleaned) {
				matches = append(matches, p)
			}
		}
		if len(matches) == 1 {
			return matches[0].Id, nil
		}
		if len(matches) > 1 {
			return "", failAmbiguousProjects(rt, cmdPrefix, matches)
		}
		return "", rt.failNotFound("RESOURCE_NOT_FOUND", fmt.Sprintf("Project %q was not found.", explicitRef), hint, map[string]any{"project": explicitRef})
	}

	// Tier 1: Active session bound project.
	if caller != nil && caller.IsAgentRun {
		if caller.ProjectID == "" {
			_ = rt.resolveCallerIdentity(cmd.Context(), client, caller)
		}
		if strings.TrimSpace(caller.ProjectID) != "" {
			return strings.TrimSpace(caller.ProjectID), nil
		}
	}

	// Tier 2 & 3: Fetch visible/registered projects via unified GET /v1/projects.
	projects, err := fetchAllVisibleProjects(cmd, client)
	if err != nil {
		return "", rt.failAPI(err, hint)
	}
	if len(projects) == 0 {
		return "", rt.failNotFound(
			"NO_PROJECTS",
			"No projects are registered or authorized in the current scope.",
			hint,
			nil,
		)
	}

	// Tier 2: Current working directory matches a registered project root_path.
	if matched, ok := matchProjectByCWD(projects); ok {
		return matched.Id, nil
	}

	// Tier 3: Sole authorized/registered project.
	if len(projects) == 1 {
		return projects[0].Id, nil
	}

	return "", failAmbiguousProjects(rt, cmdPrefix, projects)
}

func fetchAllVisibleProjects(cmd *cobra.Command, client *api.Client) ([]api.ProjectInfo, error) {
	var (
		all    []api.ProjectInfo
		cursor string
	)
	for range 20 {
		page, err := client.ListProjects(cmd.Context(), &api.ListProjectsRequest{
			Cursor: cursor,
			Limit:  100,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if !page.HasMore || strings.TrimSpace(page.NextCursor) == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func matchProjectByCWD(projects []api.ProjectInfo) (api.ProjectInfo, bool) {
	cwd, err := os.Getwd()
	if err != nil || strings.TrimSpace(cwd) == "" {
		return api.ProjectInfo{}, false
	}
	normCWD := normalizeRealPath(cwd)

	var (
		best    api.ProjectInfo
		bestLen = -1
		tied    bool
	)
	for _, p := range projects {
		root := strings.TrimSpace(p.RootPath)
		if root == "" {
			continue
		}
		normRoot := normalizeRealPath(root)
		if isPathWithinRoot(normCWD, normRoot) {
			if len(normRoot) > bestLen {
				best = p
				bestLen = len(normRoot)
				tied = false
			} else if len(normRoot) == bestLen {
				tied = true
			}
		}
	}
	if bestLen >= 0 && !tied {
		return best, true
	}
	return api.ProjectInfo{}, false
}

func normalizeRealPath(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func isPathWithinRoot(target, root string) bool {
	if target == root {
		return true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func failAmbiguousProjects(rt *cliRuntime, cmdPrefix string, projects []api.ProjectInfo) error {
	names := make([]string, 0, len(projects))
	details := make([]map[string]string, 0, len(projects))
	for _, p := range projects {
		label := p.Name
		if strings.TrimSpace(label) == "" {
			label = p.Id
		} else {
			label = fmt.Sprintf("%s (%s)", p.Name, p.Id)
		}
		names = append(names, label)
		details = append(details, map[string]string{
			"id":        p.Id,
			"name":      p.Name,
			"root_path": p.RootPath,
		})
	}
	exampleRef := projects[0].Name
	if strings.TrimSpace(exampleRef) == "" {
		exampleRef = projects[0].Id
	}
	return rt.fail(
		"AMBIGUOUS_PROJECT",
		fmt.Sprintf("Multiple projects match; specify --project explicitly. Available projects: %s", strings.Join(names, ", ")),
		fmt.Sprintf("Pass --project <name|id>, e.g. '%s --project %s' (available: %s).", cmdPrefix, exampleRef, strings.Join(names, ", ")),
		2,
		map[string]any{"available_projects": details},
	)
}

func newWorktreeCreateCmd(rt *cliRuntime) *cobra.Command {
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
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an isolated Git worktree and optionally acquire an exclusive lease",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello worktree create [--project <id|name>] --branch '<branch>' [--base <ref>] [--lease] [--lease-mode exclusive|shared_readonly] [--dry-run]"
			cleanBranch := strings.TrimSpace(branch)
			if cleanBranch == "" {
				return rt.failValidation("--branch is required.", hint)
			}
			if err := validateNoControlChars(cleanBranch, "--branch"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if strings.Contains(cleanBranch, "..") || strings.ContainsAny(cleanBranch, "?#%") {
				return rt.failValidation("--branch contains forbidden characters ('..', '?', '#', or '%').", hint)
			}
			resolvedBase, err := resolveStringAlias(baseRef, baseBranchAlias, "--base", "--base-branch")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(resolvedBase, "--base"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectRef, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(displayName, "--name"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(parentWorktreeID, "--parent"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validWorktreeLeaseModes, leaseMode) {
				return rt.failValidation(fmt.Sprintf("Invalid --lease-mode %q (allowed: exclusive, shared_readonly).", leaseMode), hint)
			}

			createBranch := true
			acq := acquireLease
			payload := &api.ProjectWorktreeCreatePayload{
				Branch:           cleanBranch,
				BaseBranch:       resolvedBase,
				CreateBranch:     &createBranch,
				DisplayName:      strings.TrimSpace(displayName),
				ParentWorktreeID: strings.TrimSpace(parentWorktreeID),
				AcquireLease:     &acq,
				LeaseMode:        leaseMode,
			}
			if rt.isDryRun() {
				pidPlaceholder := firstNonEmpty(strings.TrimSpace(projectRef), "<resolved_project_id>")
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/projects/"+pidPlaceholder+"/worktrees", nil, hdrs, payload)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedPID, err := resolveProjectID3Tier(cmd, rt, client, &caller, projectRef, "ello worktree create", hint)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).CreateProjectWorktreeWithOptions(cmd.Context(), resolvedPID, payload)
			if err != nil {
				return rt.failAPI(err, hint)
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
			return rt.writeResult(cmd, out)
		},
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

func newWorktreeReleaseCmd(rt *cliRuntime) *cobra.Command {
	var (
		deleteWorktree bool
		deleteBranch   bool
	)
	cmd := &cobra.Command{
		Use:   "release <worktree_id>",
		Short: "Release caller's worktree lease and optionally delete a clean non-primary worktree",
		Long: "Release the active worktree lease.\n" +
			"Without --delete, releases only the lease and preserves the worktree directory and Git branch.\n" +
			"With --delete, also removes the clean non-primary worktree directory (and branch when --delete-branch is set).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello worktree release <worktree_id> [--delete] [--delete-branch] [--dry-run]"
			wtID := strings.TrimSpace(args[0])
			if err := validateResourceID(wtID, "worktree_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.ReleaseWorktreeRequest{
				Wid:            wtID,
				DeleteWorktree: deleteWorktree,
				DeleteBranch:   deleteBranch,
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/worktrees/"+wtID+"/release", nil, nil, req)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ReleaseWorktree(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().BoolVar(&deleteWorktree, "delete", false, "Delete the clean non-primary worktree directory after releasing the lease")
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
		Short: "Hand over worktree ownership to another Bot (accepts Bot name or ID)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello worktree handover <worktree_id> --to <bot_name|id> [--instruction '<note>'] [--dry-run]"
			wtID := strings.TrimSpace(args[0])
			if err := validateResourceID(wtID, "worktree_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanTarget := strings.TrimSpace(toBot)
			if cleanTarget == "" {
				return rt.failValidation("--to is required (target Bot name or ID).", hint)
			}
			if err := validateResourceID(cleanTarget, "--to"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(instruction, "--instruction"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if !slices.Contains(validWorktreeHarnessPolicies, harnessPolicy) {
				return rt.failValidation(fmt.Sprintf("Invalid --harness-policy %q (allowed: keep_current, switch_on_next_turn).", harnessPolicy), hint)
			}
			if cmd.Flags().Changed("expected-revision") && expectedRev < 1 {
				return rt.failValidation("--expected-revision must be >= 1.", hint)
			}
			req := &api.WorktreeHandoverRequest{
				Wid:              wtID,
				TargetBotId:      cleanTarget,
				Instruction:      instruction,
				HarnessPolicy:    harnessPolicy,
				ExpectedRevision: expectedRev,
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/worktrees/"+wtID+"/handover", nil, nil, req)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.HandoverWorktree(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&toBot, "to", "", "Target Bot name or ID")
	cmd.Flags().StringVar(&instruction, "instruction", "", "Handover instructions for the target Bot")
	cmd.Flags().StringVar(&harnessPolicy, "harness-policy", "keep_current", "Harness policy: keep_current|switch_on_next_turn")
	cmd.Flags().Int32Var(&expectedRev, "expected-revision", 0, "Optional expected worktree revision (>= 1)")
	return cmd
}
