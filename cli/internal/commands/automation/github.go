package automation

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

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
		Short: "Inspect GitHub status, PR snapshots, watches, audit logs, and policy",
	}
	ghCmd.AddCommand(
		newGitHubStatusCmd(rt),
		newGitHubPRViewCmd(rt),
		newGitHubWatchPRCmd(rt),
		newGitHubUnwatchCmd(rt),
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
			client, _, err := rt.V1Client(cmd, hint)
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
			client, _, err := rt.V1Client(cmd, hint)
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

func newGitHubWatchPRCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		bot        string
		itemID     string
		duration   string
		maxFix     int
		fixAttempt int
		host       string
		prompt     string
	)
	const hint = "ello github watch-pr <owner/repo#n> [--bot <bot>] [--item <id>] [--for 2h] [--max-fix 2] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "watch-pr <subject>",
		Short: "Register a one-shot PR watch with bounded auto-fix attempts",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			subject := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.Required("PR subject", subject),
				clictx.NoControl("subject", subject),
				clictx.NoControl("--bot", bot),
				clictx.OptionalResourceID("--item", itemID),
				clictx.NoControl("--host", host),
				clictx.TextInput("--prompt", prompt),
				clictx.IntRange("--max-fix", maxFix, 0, 10),
				clictx.IntRange("--attempt", fixAttempt, 1, 10),
			); err != nil {
				return err
			}
			timeoutSec, err := parseWatchDurationSeconds(duration)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			req := &api.GitHubWatchPRRequest{
				Subject:        subject,
				Bot:            strings.TrimSpace(bot),
				ItemID:         strings.TrimSpace(itemID),
				TimeoutSeconds: timeoutSec,
				MaxFix:         maxFix,
				FixAttempt:     fixAttempt,
				Host:           strings.TrimSpace(host),
				Prompt:         prompt,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/github/watch-pr",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.GitHubWatchPR(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&bot, "bot", "", "Target Bot ID or name to wake")
	cmd.Flags().StringVar(&itemID, "item", "", "Associated WorkItem ID")
	cmd.Flags().StringVar(&duration, "for", "2h", "Fallback watch duration (e.g. 30m, 2h, 1d)")
	cmd.Flags().IntVar(&maxFix, "max-fix", 2, "Maximum automatic fix attempts (0-10)")
	cmd.Flags().IntVar(&fixAttempt, "attempt", 1, "Current fix attempt index (1-10)")
	cmd.Flags().StringVar(&host, "host", "github.com", "GitHub hostname")
	cmd.Flags().StringVar(&prompt, "prompt", "", "Custom wake prompt")
	return cmd
}

func newGitHubUnwatchCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello github unwatch <wait_id> [--dry-run]"
	return &cobra.Command{
		Use:   "unwatch <wait_id>",
		Short: "Cancel an armed PR watch",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			waitID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("wait_id", waitID)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   "/v1/github/watch-pr/" + waitID,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.CancelGitHubWatchPR(cmd.Context(), &api.PublicGitHubCancelWatchPRRequest{WaitId: waitID})
			})
		}),
	}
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
				cleanBot, err = clictx.ResolveBotRef(cmd.Context(), client, cleanBot, "--bot")
				if err != nil {
					return err
				}
			}
			resp, err := client.ListConnectorAuditLogs(cmd.Context(), &api.ListConnectorAuditLogsRequest{
				Kind:    "github",
				BotId:   cleanBot,
				Outcome: normOutcome,
				Cursor:  pag.Cursor,
				Limit:   pag.Limit,
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, resp, clictx.NextPageOptions("ello github audit", resp.NextCursor, pag.Limit))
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
			payload := &api.GitHubPolicyUpdateRequest{
				Mode:          cleanMode,
				AllowedBotIDs: bots,
			}
			return rt.ExecSimpleMutation(cmd, setHint, clictx.MutationSpec{
				Method:      http.MethodPut,
				Path:        "/v1/connectors/github/policy",
				HostOnlyCmd: "ello github policy set",
				Body:        payload,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.UpdateGitHubPolicyExact(cmd.Context(), payload)
			})
		}),
	}
	setCmd.Flags().StringVar(&mode, "mode", "", "Access policy mode: all|allowlist")
	setCmd.Flags().StringArrayVar(&allowBots, "allow-bot", nil, "Authorized Bot ID or name (repeatable or comma-separated)")

	policyCmd.AddCommand(showCmd, setCmd)
	return policyCmd
}

func parseWatchDurationSeconds(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if len(s) < 2 {
		return 0, fmt.Errorf("invalid duration %q (expected e.g. 30s, 30m, 2h, 1d)", raw)
	}
	unit := s[len(s)-1]
	val, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid duration %q (expected positive integer with s/m/h/d unit)", raw)
	}
	var sec int
	switch unit {
	case 's':
		sec = val
	case 'm':
		sec = val * 60
	case 'h':
		sec = val * 3600
	case 'd':
		sec = val * 86400
	default:
		return 0, fmt.Errorf("unsupported duration unit %q in %q (allowed: s, m, h, d)", string(unit), raw)
	}
	if sec < 1 || sec > 7*86400 {
		return 0, fmt.Errorf("duration %q out of bounds (1s to 7d)", raw)
	}
	return sec, nil
}
