package commands

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newOpenCmd(rt *cliRuntime) *cobra.Command {
	openCmd := &cobra.Command{
		Use:   "open",
		Short: "Navigate desktop UI to a file, URL, session, or item",
	}
	openCmd.AddCommand(
		newOpenFileCmd(rt),
		newOpenURLCmd(rt),
		newOpenSessionCmd(rt),
		newOpenItemCmd(rt),
		newOpenDiffCmd(rt),
		newOpenBotCmd(rt),
		newOpenTerminalCmd(rt),
	)
	return openCmd
}

func newOpenFileCmd(rt *cliRuntime) *cobra.Command {
	var (
		line       int32
		worktreeID string
		focus      bool
	)
	cmd := &cobra.Command{
		Use:   "file <path>[:line]",
		Short: "Open a file at an optional line in the desktop workbench",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open file <path>[:line] [--line <n>] [--worktree <wid>] [--focus] [--dry-run]"
			filePath, resolvedLine, err := parsePathAndLine(args[0], line, cmd.Flags().Changed("line"))
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOpenPath(filePath, "path"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(worktreeID, "--worktree"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "file",
				FilePath:   filePath,
				WorktreeId: strings.TrimSpace(worktreeID),
				Line:       resolvedLine,
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().Int32Var(&line, "line", 0, "1-based line number to jump to")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Worktree ID owning the file")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenURLCmd(rt *cliRuntime) *cobra.Command {
	var (
		worktreeID string
		focus      bool
	)
	cmd := &cobra.Command{
		Use:   "url <url|local.html>",
		Short: "Open an HTTP(S) URL or local .html preview in the desktop workbench",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open url <url|local.html> [--worktree <wid>] [--focus] [--dry-run]"
			target := strings.TrimSpace(args[0])
			if err := validateOpenURLTarget(target); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(worktreeID, "--worktree"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "url",
				Url:        target,
				WorktreeId: strings.TrimSpace(worktreeID),
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID for relative local .html previews")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenSessionCmd(rt *cliRuntime) *cobra.Command {
	var focus bool
	cmd := &cobra.Command{
		Use:   "session <session_id>",
		Short: "Navigate desktop UI to a session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open session <session_id> [--focus] [--dry-run]"
			sid := strings.TrimSpace(args[0])
			if err := validateResourceID(sid, "session_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "session",
				TargetId:   sid,
				SessionId:  sid,
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenItemCmd(rt *cliRuntime) *cobra.Command {
	var focus bool
	cmd := &cobra.Command{
		Use:   "item <item_id>",
		Short: "Navigate desktop UI to a work item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open item <item_id> [--focus] [--dry-run]"
			itemID := strings.TrimSpace(args[0])
			if err := validateResourceID(itemID, "item_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "work_item",
				TargetId:   itemID,
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenDiffCmd(rt *cliRuntime) *cobra.Command {
	var (
		worktreeID string
		line       int32
		focus      bool
	)
	cmd := &cobra.Command{
		Use:   "diff [path]",
		Short: "Navigate desktop UI to a worktree or file diff view",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open diff [path[:line]] [--worktree <wid>] [--line <n>] [--focus] [--dry-run]"
			if err := validateOptionalResourceID(worktreeID, "--worktree"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			var (
				filePath     string
				resolvedLine int32
			)
			if len(args) == 1 {
				var err error
				filePath, resolvedLine, err = parsePathAndLine(args[0], line, cmd.Flags().Changed("line"))
				if err != nil {
					return rt.failValidation(err.Error(), hint)
				}
				if err := validateOpenPath(filePath, "path"); err != nil {
					return rt.failValidation(err.Error(), hint)
				}
			} else if cmd.Flags().Changed("line") {
				if line < 1 {
					return rt.failValidation("--line must be >= 1.", hint)
				}
				resolvedLine = line
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "diff",
				FilePath:   filePath,
				WorktreeId: strings.TrimSpace(worktreeID),
				Line:       resolvedLine,
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Worktree ID to inspect")
	cmd.Flags().Int32Var(&line, "line", 0, "Optional 1-based line number")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenBotCmd(rt *cliRuntime) *cobra.Command {
	var (
		tab   string
		focus bool
	)
	cmd := &cobra.Command{
		Use:   "bot <name|id>",
		Short: "Navigate desktop UI to a Bot view",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open bot <name|id> [--tab chats|items|about] [--focus] [--dry-run]"
			botRef := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(args[0]), "@"))
			if err := validateResourceID(botRef, "bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanTab := strings.ToLower(strings.TrimSpace(tab))
			if cleanTab != "" && cleanTab != "chats" && cleanTab != "items" && cleanTab != "about" {
				return rt.failValidation(fmt.Sprintf("Invalid --tab %q (allowed: chats, items, about).", tab), hint)
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "bot",
				TargetId:   botRef,
				BotId:      botRef,
				Tab:        cleanTab,
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().StringVar(&tab, "tab", "", "Bot tab to open: chats|items|about")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenTerminalCmd(rt *cliRuntime) *cobra.Command {
	var focus bool
	cmd := &cobra.Command{
		Use:   "terminal <terminal_id>",
		Short: "Navigate desktop UI to a managed terminal pane",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello open terminal <terminal_id> [--focus] [--dry-run]"
			tid := strings.TrimSpace(args[0])
			if err := validateResourceID(tid, "terminal_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			req := &api.WorkbenchFocusRequest{
				TargetType: "terminal",
				TargetId:   tid,
				Focus:      focus,
			}
			return executeOpenFocus(cmd, rt, req, focus, hint)
		},
	}
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func executeOpenFocus(
	cmd *cobra.Command,
	rt *cliRuntime,
	req *api.WorkbenchFocusRequest,
	requestedFocus bool,
	hint string,
) error {
	if rt.isDryRun() {
		return rt.emitDryRun(cmd, "POST", "/v1/workbench/focus", nil, nil, req)
	}
	client, caller, err := rt.v1Client(cmd, hint)
	if err != nil {
		return err
	}
	resp, err := client.FocusWorkbench(cmd.Context(), req)
	if err != nil {
		return rt.failAPI(err, hint)
	}

	var guidanceParts []string
	if resp.AckStatus == "no_gui_connected" {
		guidanceParts = append(guidanceParts, "No desktop GUI client is currently connected; navigation completed without blocking or launching Electron.")
	}
	if requestedFocus && !resp.Focus {
		if caller.IsAgentRun {
			guidanceParts = append(guidanceParts, "Agent Run callers cannot steal desktop window focus; server enforced focus=false.")
		} else {
			guidanceParts = append(guidanceParts, "Desktop window focus was enforced as focus=false by server anti-hijack policy.")
		}
	}
	return rt.writeResult(cmd, resp, resultOptions{
		Guidance: strings.Join(guidanceParts, " "),
	})
}

// parsePathAndLine splits an optional trailing ":<line>" suffix while preserving
// Windows drive prefixes such as "C:\dir\file.go" or "C:/dir/file.go:42".
func parsePathAndLine(raw string, flagLine int32, flagLineSet bool) (string, int32, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0, errors.New("path must not be empty")
	}
	if flagLineSet && flagLine < 1 {
		return "", 0, errors.New("--line must be >= 1")
	}

	var parsedLine int32
	hasSuffixLine := false
	if idx := strings.LastIndexByte(trimmed, ':'); idx > 1 {
		suffix := trimmed[idx+1:]
		if suffix != "" && isAllASCIIUint(suffix) {
			n, err := strconv.ParseInt(suffix, 10, 32)
			if err != nil || n < 1 {
				return "", 0, fmt.Errorf("invalid line number %q in %q", suffix, raw)
			}
			parsedLine = int32(n)
			hasSuffixLine = true
			trimmed = trimmed[:idx]
		}
	}

	if hasSuffixLine && flagLineSet && parsedLine != flagLine {
		return "", 0, fmt.Errorf("conflicting line numbers: path suffix :%d vs --line %d", parsedLine, flagLine)
	}
	if flagLineSet {
		return trimmed, flagLine, nil
	}
	return trimmed, parsedLine, nil
}

func isAllASCIIUint(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func validateOpenPath(rawPath, fieldName string) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return fmt.Errorf("%s must not be empty", fieldName)
	}
	if err := validateNoControlChars(trimmed, fieldName); err != nil {
		return err
	}
	if strings.ContainsAny(trimmed, "?#") {
		return fmt.Errorf("%s must not contain '?' or '#'", fieldName)
	}
	// Allow explicit file-scope prefixes such as worktree:<id>/rel/path,
	// bot_workspace:<id>/rel/path, item_artifacts:<id>/rel/path, session_scratch:<id>/rel/path.
	for _, prefix := range []string{"worktree:", "bot_workspace:", "item_artifacts:", "session_scratch:"} {
		if strings.HasPrefix(trimmed, prefix) {
			rest := strings.TrimPrefix(trimmed, prefix)
			scopeID, relPath, ok := strings.Cut(rest, "/")
			if !ok || strings.TrimSpace(scopeID) == "" || strings.TrimSpace(relPath) == "" {
				return fmt.Errorf("invalid scoped %s %q", fieldName, rawPath)
			}
			if err := validateResourceID(scopeID, fieldName+" scope id"); err != nil {
				return err
			}
			return validateLocalFilePath(relPath)
		}
	}
	return validateLocalFilePath(trimmed)
}

func validateOpenURLTarget(target string) error {
	if target == "" {
		return errors.New("url must not be empty")
	}
	if err := validateNoControlChars(target, "url"); err != nil {
		return err
	}
	lower := strings.ToLower(target)
	for _, blocked := range []string{"javascript:", "data:", "vbscript:", "blob:", "about:"} {
		if strings.HasPrefix(lower, blocked) {
			return fmt.Errorf("URL scheme %q is forbidden", strings.TrimSuffix(blocked, ":"))
		}
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(target)
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return fmt.Errorf("invalid HTTP(S) URL %q", target)
		}
		return nil
	}
	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(target)
		if err != nil {
			return fmt.Errorf("invalid file:// URL %q", target)
		}
		if strings.Contains(u.Path, "..") || strings.Contains(strings.ToLower(target), "%25") {
			return errors.New("file:// URL must not contain traversal or double-encoded sequences")
		}
		ext := strings.ToLower(filepath.Ext(u.Path))
		if ext != ".html" && ext != ".htm" {
			return errors.New("local file:// previews only permit .html or .htm files")
		}
		return nil
	}
	isWinDrive := len(target) >= 2 && ((target[0] >= 'a' && target[0] <= 'z') || (target[0] >= 'A' && target[0] <= 'Z')) && target[1] == ':'
	if idx := strings.Index(target, "://"); idx > 0 && !isWinDrive {
		return fmt.Errorf("unsupported URL scheme %q (expected http, https, or local .html path)", target[:idx])
	}
	if err := validateOpenPath(target, "url"); err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(target))
	if ext != ".html" && ext != ".htm" {
		return errors.New("local file previews only permit .html or .htm files")
	}
	return nil
}
