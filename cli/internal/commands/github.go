package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newGitHubCmd(rt *cliRuntime) *cobra.Command {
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

func newGitHubStatusCmd(rt *cliRuntime) *cobra.Command {
	var requireWorkflowScope bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check local gh authentication, scopes, and quota headroom",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello github status [--require-workflow-scope] [--fields <cols>]"
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubStatus(cmd.Context(), &api.GitHubStatusRequest{
				RequireWorkflowScope: requireWorkflowScope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().BoolVar(&requireWorkflowScope, "require-workflow-scope", false, "Require GitHub workflow scope check")
	return cmd
}

func newGitHubPRViewCmd(rt *cliRuntime) *cobra.Command {
	var (
		host    string
		refresh bool
	)
	cmd := &cobra.Command{
		Use:   "pr-view <ref>",
		Short: "Inspect a pull request snapshot using conditional ETag caching",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello github pr-view <owner/repo#n> [--host github.com] [--refresh] [--fields <cols>]"
			ref := strings.TrimSpace(args[0])
			if ref == "" {
				return rt.failValidation("PR reference must not be empty.", hint)
			}
			if err := validateNoControlChars(ref, "ref"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(host, "--host"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubPRView(cmd.Context(), &api.GitHubPRViewRequest{
				Ref:     ref,
				Host:    strings.TrimSpace(host),
				Refresh: refresh,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&host, "host", "github.com", "GitHub hostname")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "Bypass ETag cache and force refresh")
	return cmd
}

func newGitHubWatchPRCmd(rt *cliRuntime) *cobra.Command {
	var (
		bot        string
		itemID     string
		duration   string
		maxFix     int
		fixAttempt int
		host       string
		prompt     string
	)
	cmd := &cobra.Command{
		Use:   "watch-pr <subject>",
		Short: "Register a one-shot PR watch with bounded auto-fix attempts",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello github watch-pr <owner/repo#n> [--bot <bot>] [--item <id>] [--for 2h] [--max-fix 2] [--dry-run]"
			subject := strings.TrimSpace(args[0])
			if subject == "" {
				return rt.failValidation("PR subject must not be empty.", hint)
			}
			if err := validateNoControlChars(subject, "subject"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(bot, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(itemID, "--item"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(host, "--host"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(prompt, "--prompt"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			timeoutSec, err := parseWatchDurationSeconds(duration)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if maxFix < 0 || maxFix > 10 {
				return rt.failValidation("--max-fix must be between 0 and 10.", hint)
			}
			if fixAttempt < 1 || fixAttempt > 10 {
				return rt.failValidation("--attempt must be between 1 and 10.", hint)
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
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/github/watch-pr", nil, nil, req)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubWatchPR(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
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

func newGitHubUnwatchCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "unwatch <wait_id>",
		Short: "Cancel an armed PR watch",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello github unwatch <wait_id> [--dry-run]"
			waitID := strings.TrimSpace(args[0])
			if err := validateResourceID(waitID, "wait_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "DELETE", "/v1/github/watch-pr/"+waitID, nil, nil, nil)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubUnwatch(cmd.Context(), waitID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newGitHubAuditCmd(rt *cliRuntime) *cobra.Command {
	var (
		outcome string
		botRef  string
		cursor  string
		limit   int32
	)
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Query GitHub invocation audit logs (self-scoped in Agent runs, global on host)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello github audit [--outcome allowed|denied|error] [--bot <id_or_name>] [--limit 50] [--cursor <c>] [--fields <cols>]"
			normOutcome := strings.ToLower(strings.TrimSpace(outcome))
			if normOutcome != "" && normOutcome != "allowed" && normOutcome != "denied" && normOutcome != "error" {
				return rt.failValidation(fmt.Sprintf("Invalid --outcome %q (allowed: allowed, denied, error).", outcome), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			cleanBot := strings.TrimSpace(botRef)
			if caller.IsAgentRun && cleanBot != "" {
				return rt.failValidation("--bot filter is only available on host; Agent runs automatically query their own audit logs.", hint)
			}
			if !caller.IsAgentRun && cleanBot != "" && !strings.HasPrefix(cleanBot, "bot_") {
				cleanBot, err = resolveSessionFilterBotID(cmd.Context(), client, rt, cleanBot, "--bot", hint)
				if err != nil {
					return err
				}
			}

			resp, err := client.ListConnectorAuditLogsRaw(cmd.Context(), "github", "", cleanBot, normOutcome, cursor, limit)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			if _, ok := resp["items"]; !ok || resp["items"] == nil {
				resp["items"] = []any{}
			}
			nextCursor := mapString(resp, "next_cursor")
			nextCmd := ""
			if nextCursor != "" {
				nextCmd = fmt.Sprintf("ello github audit --limit %d --cursor %s", limit, nextCursor)
			}
			return rt.writeResult(cmd, resp, resultOptions{
				NextCursor:  nextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&outcome, "outcome", "", "Filter by outcome: allowed|denied|error")
	cmd.Flags().StringVar(&botRef, "bot", "", "Filter by Bot ID or name (host only)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum audit entries to return (1-200)")
	return cmd
}

func newGitHubPolicyCmd(rt *cliRuntime) *cobra.Command {
	policyCmd := &cobra.Command{
		Use:   "policy",
		Short: "Inspect or update per-Bot GitHub credential access policy (host-only)",
	}
	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show the active per-Bot GitHub access policy (host-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello github policy show [--fields <cols>]"
			client, err := rt.requireHostV1Client(cmd, "ello github policy show", hint)
			if err != nil {
				return err
			}
			resp, err := client.GetGitHubPolicyRaw(cmd.Context())
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}

	var (
		mode      string
		allowBots []string
	)
	setCmd := &cobra.Command{
		Use:   "set",
		Short: "Update per-Bot GitHub access policy (host-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello github policy set --mode all|allowlist [--allow-bot <id_or_name>...] [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello github policy set", hint)
			}
			cleanMode := strings.ToLower(strings.TrimSpace(mode))
			if cleanMode != "all" && cleanMode != "allowlist" {
				return rt.failValidation(fmt.Sprintf("Invalid --mode %q (allowed: all, allowlist).", mode), hint)
			}
			bots := normalizeCSVFlags(allowBots)
			for _, b := range bots {
				if err := validateNoControlChars(b, "--allow-bot"); err != nil {
					return rt.failValidation(err.Error(), hint)
				}
			}
			payload := &api.UpdateGitHubPolicyPayload{
				Mode:          cleanMode,
				AllowedBotIDs: bots,
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "PUT", "/v1/connectors/github/policy", nil, nil, payload)
			}
			client, err := rt.requireHostV1Client(cmd, "ello github policy set", hint)
			if err != nil {
				return err
			}
			resp, err := client.UpdateGitHubPolicyRaw(cmd.Context(), payload)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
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
