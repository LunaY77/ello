package automation

import (
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var (
	validGitHubAuditOutcomes = []string{"allowed", "denied", "error"}
	validGitHubPolicyModes   = []string{"all", "allowlist"}
)

func newGitHubCmd(rt *clictx.Runtime) *cobra.Command {
	ghCmd := &cobra.Command{
		Use:   "github",
		Short: "Inspect GitHub status, PR snapshots, audit logs, and policy",
	}
	ghCmd.AddCommand(
		newGitHubStatusCmd(rt),
		newGitHubPRViewCmd(rt),
		newGitHubAuditCmd(rt),
		newGitHubPolicyCmd(rt),
	)
	return ghCmd
}

func newGitHubStatusCmd(rt *clictx.Runtime) *cobra.Command {
	var requireWorkflowScope bool
	const hint = "ello github status [--require-workflow-scope] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check local gh authentication, scopes, and quota headroom",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, 20*time.Second)
			if err != nil {
				return err
			}
			resp, err := client.GetGitHubStatus(cmd.Context(), &api.PublicGitHubStatusRequest{
				RequireWorkflowScope: requireWorkflowScope,
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().BoolVar(&requireWorkflowScope, "require-workflow-scope", false, "Require GitHub workflow scope check")
	return cmd
}

func newGitHubPRViewCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		host    string
		refresh bool
	)
	const hint = "ello github pr-view <owner/repo#n> [--host github.com] [--refresh] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "pr-view <ref>",
		Short: "Inspect a pull request snapshot using conditional ETag caching",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			ref := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.Required("PR reference", ref),
				clictx.NoControl("ref", ref),
				clictx.NoControl("--host", host),
			); err != nil {
				return err
			}
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, 20*time.Second)
			if err != nil {
				return err
			}
			resp, err := client.GetGitHubPR(cmd.Context(), &api.PublicGitHubPRRequest{
				Ref:     ref,
				Host:    strings.TrimSpace(host),
				Refresh: refresh,
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&host, "host", "github.com", "GitHub hostname")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "Bypass ETag cache and force refresh")
	return cmd
}

func newGitHubAuditCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		outcome string
		botRef  string
		pag     clictx.PaginationFlags
	)
	const hint = "ello github audit [--outcome allowed|denied|error] [--bot <id_or_name>] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Query GitHub invocation audit logs (self-scoped in Agent runs, global on host)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			normOutcome := strings.ToLower(strings.TrimSpace(outcome))
			rules := append(clictx.ValidatePagination(&pag, 200),
				clictx.OneOf("--outcome", normOutcome, validGitHubAuditOutcomes),
				clictx.NoControl("--bot", botRef),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			cleanBot := strings.TrimSpace(botRef)
			if caller.IsAgentRun && cleanBot != "" {
				return clictx.ValidationErr("--bot filter is only available on host; Agent runs automatically query their own audit logs.")
			}
			if !caller.IsAgentRun && cleanBot != "" {
				cleanBot, err = clictx.ResolveBotExact(cmd.Context(), client, cleanBot)
				if err != nil {
					return err
				}
			}
			resp, err := client.ListConnectorAuditLogs(cmd.Context(), &api.ListConnectorAuditLogsRequest{
				Kind:    "github",
				BotId:   cleanBot,
				Outcome: normOutcome,
				Cursor:  pag.Cursor,
				Limit:   api.PositiveInt32Ptr(pag.Limit),
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, resp, clictx.NextPageOptions("ello github audit", api.DerefStr(resp.NextCursor), pag.Limit))
		}),
	}
	cmd.Flags().StringVar(&outcome, "outcome", "", "Filter by outcome: allowed|denied|error")
	cmd.Flags().StringVar(&botRef, "bot", "", "Filter by Bot ID or name (host only)")
	clictx.BindPaginationFlags(cmd, &pag, 50, "Maximum audit entries to return (1-200)")
	return cmd
}

func newGitHubPolicyCmd(rt *clictx.Runtime) *cobra.Command {
	policyCmd := &cobra.Command{
		Use:   "policy",
		Short: "Inspect or update per-Bot GitHub credential access policy (host-only)",
	}
	const showHint = "ello github policy show [--fields <cols>]"
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show the active per-Bot GitHub access policy (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(showHint, func(cmd *cobra.Command, _ []string) error {
			client, err := rt.RequireHostV1Client(cmd, "ello github policy show", showHint)
			if err != nil {
				return err
			}
			resp, err := client.GetGitHubPolicy(cmd.Context(), &api.GetGitHubPolicyRequest{})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, resp)
		}),
	}

	var (
		mode      string
		allowBots []string
	)
	const setHint = "ello github policy set --mode all|allowlist [--allow-bot <id_or_name>...] [--dry-run]"
	setCmd := &cobra.Command{
		Use:   "set",
		Short: "Update per-Bot GitHub access policy (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(setHint, func(cmd *cobra.Command, _ []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello github policy set")
			}
			cleanMode := strings.ToLower(strings.TrimSpace(mode))
			bots := clictx.NormalizeCSVFlags(allowBots)
			if bots == nil {
				bots = []string{}
			}
			rules := []clictx.Rule{clictx.RequiredOneOf("--mode", cleanMode, validGitHubPolicyModes)}
			for _, b := range bots {
				rules = append(rules, clictx.NoControl("--allow-bot", b))
			}
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			payload := &api.UpdateGitHubPolicyRequest{
				Mode:          cleanMode,
				AllowedBotIds: bots,
			}
			return rt.ExecSimpleMutation(cmd, setHint, clictx.MutationSpec{
				Method:      http.MethodPut,
				Path:        "/v1/connectors/github/policy",
				HostOnlyCmd: "ello github policy set",
				Body:        payload,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.UpdateGitHubPolicy(cmd.Context(), payload)
			})
		}),
	}
	setCmd.Flags().StringVar(&mode, "mode", "", "Access policy mode: all|allowlist")
	setCmd.Flags().StringArrayVar(&allowBots, "allow-bot", nil, "Authorized Bot ID or name (repeatable or comma-separated)")

	policyCmd.AddCommand(showCmd, setCmd)
	return policyCmd
}
