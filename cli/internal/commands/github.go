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
		Short: "Inspect GitHub status, PR snapshots, and one-shot PR watches",
	}
	ghCmd.AddCommand(
		newGitHubStatusCmd(rt),
		newGitHubPRViewCmd(rt),
		newGitHubWatchPRCmd(rt),
		newGitHubUnwatchCmd(rt),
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
			const hint = "ello github status [--require-workflow-scope] --json"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubStatus(cmd.Context(), &api.GitHubStatusRequest{
				RequireWorkflowScope: requireWorkflowScope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderGitHubStatusResult(rt, resp)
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
			const hint = "ello github pr-view <owner/repo#n> [--host github.com] [--refresh] --json"
			ref := strings.TrimSpace(args[0])
			if ref == "" {
				return rt.failValidation("PR reference must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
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
			return renderGitHubPRViewResult(rt, resp)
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
			const hint = "ello github watch-pr <owner/repo#n> [--bot <bot>] [--item <id>] [--for 2h] [--max-fix 2] --json"
			subject := strings.TrimSpace(args[0])
			if subject == "" {
				return rt.failValidation("PR subject must not be empty.", hint)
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
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubWatchPR(cmd.Context(), &api.GitHubWatchPRRequest{
				Subject:        subject,
				Bot:            strings.TrimSpace(bot),
				ItemID:         strings.TrimSpace(itemID),
				TimeoutSeconds: timeoutSec,
				MaxFix:         maxFix,
				FixAttempt:     fixAttempt,
				Host:           strings.TrimSpace(host),
				Prompt:         prompt,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderGitHubWatchResult(rt, resp)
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
			const hint = "ello github unwatch <wait_id> --json"
			waitID := strings.TrimSpace(args[0])
			if waitID == "" {
				return rt.failValidation("wait_id must not be empty.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GitHubUnwatch(cmd.Context(), waitID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderGitHubWatchResult(rt, resp)
		},
	}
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

func renderGitHubStatusResult(rt *cliRuntime, resp map[string]any) error {
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 6)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "HOST", resp["host"])
	appendKVIfPresent(&pairs, "ACTIVE_USER", firstNonEmpty(mapString(resp, "active_user"), mapString(resp, "account")))
	appendKVIfPresent(&pairs, "AUTH_MODE", resp["auth_mode"])
	if _, hasWatches := resp["active_watches"]; hasWatches {
		pairs = append(pairs, [2]string{"ACTIVE_WATCHES", fmt.Sprint(resp["active_watches"])})
	}
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderGitHubPRViewResult(rt *cliRuntime, resp map[string]any) error {
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	snap, _ := resp["snapshot"].(map[string]any)
	if snap == nil {
		snap = resp
	}
	pairs := make([][2]string, 0, 8)
	owner := mapString(snap, "owner")
	repo := mapString(snap, "repo")
	num := mapInt(snap, "number")
	if owner != "" && repo != "" && num > 0 {
		pairs = append(pairs, [2]string{"SUBJECT", fmt.Sprintf("%s/%s#%d", owner, repo, num)})
	}
	appendKVIfPresent(&pairs, "STATE", mapString(snap, "state"))
	appendKVIfPresent(&pairs, "MERGEABLE", mapString(snap, "mergeable"))
	appendKVIfPresent(&pairs, "CI_STATUS", mapString(snap, "ci_status"))
	appendKVIfPresent(&pairs, "HEAD_SHA", mapString(snap, "head_sha"))
	appendKVIfPresent(&pairs, "URL", mapString(snap, "url"))
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderGitHubWatchResult(rt *cliRuntime, resp map[string]any) error {
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 8)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "WAIT_ID", firstNonEmpty(mapString(resp, "wait_id"), mapString(resp, "id")))
	appendKVIfPresent(&pairs, "STATE", firstNonEmpty(mapString(resp, "state"), mapString(resp, "status")))
	appendKVIfPresent(&pairs, "SUBJECT", mapString(resp, "subject"))
	appendKVIfPresent(&pairs, "OWNER_BOT_ID", mapString(resp, "owner_bot_id"))
	appendKVIfPresent(&pairs, "DEADLINE_AT", mapString(resp, "deadline_at"))
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}
