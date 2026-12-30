package workbench

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var validOpenBotTabs = []string{"chats", "items", "about"}

func newOpenCmd(rt *clictx.Runtime) *cobra.Command {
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

func newOpenFileCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		line       int32
		worktreeID string
		focus      bool
	)
	const hint = "ello open file <path>[:line] [--line <n>] [--worktree <wid>] [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "file <path>[:line]",
		Short: "Open a file at an optional line in the desktop workbench",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			filePath, resolvedLine, err := parsePathAndLine(args[0], line, cmd.Flags().Changed("line"))
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				func() error { return validateOpenPath(filePath, "path") },
				clictx.OptionalResourceID("--worktree", worktreeID),
			); err != nil {
				return err
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "file",
				FilePath:   api.NonEmptyPtr(filePath),
				WorktreeId: api.NonEmptyPtr(worktreeID),
				Line:       api.PositiveInt32Ptr(resolvedLine),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().Int32Var(&line, "line", 0, "1-based line number to jump to")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Worktree ID owning the file")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenURLCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		worktreeID string
		focus      bool
	)
	const hint = "ello open url <url|local.html> [--worktree <wid>] [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "url <url|local.html>",
		Short: "Open an HTTP(S) URL or local .html preview in the desktop workbench",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(args[0])
			if err := clictx.Check(
				func() error { return validateOpenURLTarget(target) },
				clictx.OptionalResourceID("--worktree", worktreeID),
			); err != nil {
				return err
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "url",
				Url:        api.NonEmptyPtr(target),
				WorktreeId: api.NonEmptyPtr(worktreeID),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID for relative local .html previews")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenSessionCmd(rt *clictx.Runtime) *cobra.Command {
	var focus bool
	const hint = "ello open session <session_id> [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "session <session_id>",
		Short: "Navigate desktop UI to a session",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			sid := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("session_id", sid)); err != nil {
				return err
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "session",
				TargetId:   api.Ptr(sid),
				SessionId:  api.Ptr(sid),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenItemCmd(rt *clictx.Runtime) *cobra.Command {
	var focus bool
	const hint = "ello open item <item_id> [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "item <item_id>",
		Short: "Navigate desktop UI to a work item",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			itemID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("item_id", itemID)); err != nil {
				return err
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "work_item",
				TargetId:   api.Ptr(itemID),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenDiffCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		worktreeID string
		line       int32
		focus      bool
	)
	const hint = "ello open diff [path[:line]] [--worktree <wid>] [--line <n>] [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "diff [path]",
		Short: "Navigate desktop UI to a worktree or file diff view",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if err := clictx.Check(clictx.OptionalResourceID("--worktree", worktreeID)); err != nil {
				return err
			}
			var (
				filePath     string
				resolvedLine int32
			)
			if len(args) == 1 {
				var err error
				filePath, resolvedLine, err = parsePathAndLine(args[0], line, cmd.Flags().Changed("line"))
				if err != nil {
					return clictx.ValidationErr(err.Error())
				}
				if err := validateOpenPath(filePath, "path"); err != nil {
					return clictx.ValidationErr(err.Error())
				}
			} else if cmd.Flags().Changed("line") {
				if line < 1 {
					return clictx.ValidationErr("--line must be >= 1.")
				}
				resolvedLine = line
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "diff",
				FilePath:   api.NonEmptyPtr(filePath),
				WorktreeId: api.NonEmptyPtr(worktreeID),
				Line:       api.PositiveInt32Ptr(resolvedLine),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Worktree ID to inspect")
	cmd.Flags().Int32Var(&line, "line", 0, "Optional 1-based line number")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenBotCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tab   string
		focus bool
	)
	const hint = "ello open bot <name|id> [--tab chats|items|about] [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "bot <name|id>",
		Short: "Navigate desktop UI to a Bot view",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			botRef := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(args[0]), "@"))
			cleanTab := strings.ToLower(strings.TrimSpace(tab))
			if err := clictx.Check(
				clictx.ResourceID("bot", botRef),
				clictx.OneOf("--tab", cleanTab, validOpenBotTabs),
			); err != nil {
				return err
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "bot",
				TargetId:   api.Ptr(botRef),
				BotId:      api.Ptr(botRef),
				Tab:        api.NonEmptyPtr(cleanTab),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().StringVar(&tab, "tab", "", "Bot tab to open: chats|items|about")
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func newOpenTerminalCmd(rt *clictx.Runtime) *cobra.Command {
	var focus bool
	const hint = "ello open terminal <terminal_id> [--focus] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "terminal <terminal_id>",
		Short: "Navigate desktop UI to a managed terminal pane",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			tid := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("terminal_id", tid)); err != nil {
				return err
			}
			return executeOpenFocus(cmd, rt, &api.WorkbenchFocusRequest{
				TargetType: "terminal",
				TargetId:   api.Ptr(tid),
				Focus:      api.Ptr(focus),
			}, focus, hint)
		}),
	}
	cmd.Flags().BoolVar(&focus, "focus", false, "Request desktop window focus (loopback host admin only)")
	return cmd
}

func executeOpenFocus(
	cmd *cobra.Command,
	rt *clictx.Runtime,
	req *api.WorkbenchFocusRequest,
	requestedFocus bool,
	hint string,
) error {
	return rt.ExecMutation(cmd, hint, clictx.MutationSpec{
		Method: http.MethodPost,
		Path:   "/v1/workbench/focus",
		Body:   req,
	}, func(client *api.Client, caller clictx.CallerContext) (any, clictx.ResultOptions, error) {
		resp, err := client.FocusWorkbench(cmd.Context(), req)
		if err != nil {
			return nil, clictx.ResultOptions{}, err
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
		return resp, clictx.ResultOptions{Guidance: strings.Join(guidanceParts, " ")}, nil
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
	if err := clictx.ValidateNoControlChars(trimmed, fieldName); err != nil {
		return err
	}
	if strings.ContainsAny(trimmed, "?#") {
		return fmt.Errorf("%s must not contain '?' or '#'", fieldName)
	}
	for _, prefix := range []string{"worktree:", "bot_workspace:", "item_artifacts:", "session_scratch:"} {
		if strings.HasPrefix(trimmed, prefix) {
			rest := strings.TrimPrefix(trimmed, prefix)
			scopeID, relPath, ok := strings.Cut(rest, "/")
			if !ok || strings.TrimSpace(scopeID) == "" || strings.TrimSpace(relPath) == "" {
				return fmt.Errorf("invalid scoped %s %q", fieldName, rawPath)
			}
			if err := clictx.ValidateResourceID(scopeID, fieldName+" scope id"); err != nil {
				return err
			}
			return clictx.ValidateLocalFilePath(relPath)
		}
	}
	return clictx.ValidateLocalFilePath(trimmed)
}

func validateOpenURLTarget(target string) error {
	if target == "" {
		return errors.New("url must not be empty")
	}
	if err := clictx.ValidateNoControlChars(target, "url"); err != nil {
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
			return errors.New("file:// URL must not contain traversal or double-encoded sequences; run 'ello terminal stage --ready-port <port>' to serve a local HTTP preview")
		}
		ext := strings.ToLower(filepath.Ext(u.Path))
		if ext != ".html" && ext != ".htm" {
			return errors.New("local file:// previews only permit .html or .htm files; run 'ello terminal stage --ready-port <port>' to serve a local HTTP preview")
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
		return errors.New("local file previews only permit .html or .htm files; run 'ello terminal stage --ready-port <port>' to serve a local HTTP preview")
	}
	return nil
}
