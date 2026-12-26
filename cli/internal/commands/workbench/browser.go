package workbench

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

// browserApprovalWaitTimeout reserves a 5-minute interactive approval window
// on internal browser action/batch requests so human review of browser_write
// cards does not trigger premature 30s client timeouts.
const (
	browserApprovalWaitTimeout = 5 * time.Minute
	browserBatchDefaultStepMS  = 15000
	browserBatchMaxActionWait  = 10 * time.Minute
)

func newBrowserCmd(rt *clictx.Runtime) *cobra.Command {
	browserCmd := &cobra.Command{
		Use:   "browser",
		Short: "Control managed browser profiles, tabs, snapshots, actions, and handoffs",
	}
	browserCmd.AddCommand(
		newBrowserProfilesCmd(rt),
		newBrowserTabsCmd(rt),
		newBrowserOpenCmd(rt),
		newBrowserSnapshotCmd(rt),
		newBrowserScreenshotCmd(rt),
		newBrowserActionCmd(rt),
		newBrowserBatchCmd(rt),
		newBrowserCloseCmd(rt),
		newBrowserHandoffResumeCmd(rt),
	)
	return browserCmd
}

func newBrowserProfilesCmd(rt *clictx.Runtime) *cobra.Command {
	var scopeKind string
	const hint = "ello browser profiles [--scope-kind global|bot|project] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "profiles",
		Short: "List available managed browser profiles",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			trimmedScope := strings.TrimSpace(scopeKind)
			if err := clictx.Check(clictx.NoControl("--scope-kind", trimmedScope)); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListBrowserProfiles(cmd.Context(), &api.ListBrowserProfilesRequest{ScopeKind: api.NonEmptyPtr(trimmedScope)})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, map[string]any{"ok": true, "items": resp.Items})
		}),
	}
	cmd.Flags().StringVar(&scopeKind, "scope-kind", "", "Optional profile scope filter: global|bot|project")
	return cmd
}

func newBrowserTabsCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		sessionID string
		projectID string
	)
	const hint = "ello browser tabs [--session-id '<sid>'] [--project-id '<pid>'] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "tabs",
		Short: "List browser tabs bound to the current session or project",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.OptionalResourceID("--session-id", sessionID),
				clictx.OptionalResourceID("--project-id", projectID),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListBrowserTabs(cmd.Context(), &api.ListBrowserTabsRequest{
				SessionId: api.NonEmptyPtr(sessionID),
				ProjectId: api.NonEmptyPtr(projectID),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, map[string]any{"ok": true, "items": resp.Items})
		}),
	}
	cmd.Flags().StringVar(&sessionID, "session-id", "", "Filter tabs by session ID")
	cmd.Flags().StringVar(&projectID, "project-id", "", "Filter tabs by project ID")
	return cmd
}

func newBrowserOpenCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		profileID      string
		targetURL      string
		title          string
		pinned         bool
		computerTarget string
	)
	const hint = "ello browser open [url] [--url 'https://...'] [--profile-id '<pid>'] [--title '<title>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "open [url]",
		Short: "Open a new controlled browser tab (auto-selecting profile if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			resolvedURL := strings.TrimSpace(targetURL)
			if len(args) == 1 {
				resolvedURL = strings.TrimSpace(args[0])
			}
			if err := clictx.Check(
				clictx.Reject(len(args) == 1 && cmd.Flags().Changed("url"), "Provide either positional <url> or --url, not both."),
				clictx.Required("url", resolvedURL),
				clictx.NoControl("url", resolvedURL),
				clictx.OptionalResourceID("--profile-id", profileID),
				clictx.NoControl("--title", title),
			); err != nil {
				return err
			}

			req := &api.OpenBrowserTabRequest{
				ProfileId:      strings.TrimSpace(profileID),
				Url:            resolvedURL,
				Title:          title,
				IsPinned:       pinned,
				ComputerTarget: api.NonEmptyPtr(computerTarget),
			}
			if rt.IsDryRun() {
				return rt.EmitDryRun(cmd, http.MethodPost, "/v1/browser/open", nil, nil, req)
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserPost(cmd.Context(), "open", req)
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, clictx.EnsureSuccessOK(resp))
		}),
	}
	cmd.Flags().StringVar(&profileID, "profile-id", "", "Browser profile ID (auto-selected by the server when omitted)")
	cmd.Flags().StringVar(&targetURL, "url", "about:blank", "Initial URL to open (also accepted as positional <url>)")
	cmd.Flags().StringVar(&title, "title", "", "Optional tab title")
	cmd.Flags().BoolVar(&pinned, "pinned", false, "Pin the opened tab")
	cmd.Flags().StringVar(&computerTarget, "computer-target", "", "Optional target host policy")
	return cmd
}

func newBrowserSnapshotCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tabID           string
		delta           bool
		interactiveOnly bool
		compact         bool
		selector        string
	)
	const hint = "ello browser snapshot [--tab-id 'btab_...'] [--delta=true|false] [--selector '<css>'] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Capture a DOM/accessibility snapshot of a browser tab",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(clictx.OptionalResourceID("--tab-id", tabID)); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserPost(cmd.Context(), "snapshot", &api.CaptureBrowserSnapshotRequest{
				BrowserTabId:    strings.TrimSpace(tabID),
				Delta:           api.Ptr(delta),
				InteractiveOnly: api.Ptr(interactiveOnly),
				Compact:         api.Ptr(compact),
				Selector:        api.NonEmptyPtr(selector),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, clictx.EnsureSuccessOK(resp))
		}),
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...); defaults to current session's latest active open tab")
	cmd.Flags().BoolVar(&delta, "delta", true, "Emit incremental delta snapshot")
	cmd.Flags().BoolVar(&interactiveOnly, "interactive-only", true, "Include interactive element references only")
	cmd.Flags().BoolVar(&compact, "compact", true, "Collapse empty container nodes")
	cmd.Flags().StringVar(&selector, "selector", "", "Optional CSS selector scope")
	return cmd
}

func newBrowserScreenshotCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tabID     string
		selector  string
		expectURL string
		outPath   string
		timeoutMS int
	)
	const hint = "ello browser screenshot [--tab-id 'btab_...'] [--out '<file.png>'] [--selector '<css>']"
	cmd := &cobra.Command{
		Use:   "screenshot",
		Short: "Capture a screenshot of a browser tab",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			trimmedOut := strings.TrimSpace(outPath)
			if err := clictx.Check(
				clictx.OptionalResourceID("--tab-id", tabID),
				clictx.SafePath("--out", trimmedOut),
				clictx.IntRange("--timeout-ms", timeoutMS, 100, 120000),
			); err != nil {
				return err
			}
			req := &api.RunBrowserActionRequest{
				BrowserTabId: strings.TrimSpace(tabID),
				Action:       "screenshot",
				Selector:     api.NonEmptyPtr(selector),
				ExpectUrl:    api.NonEmptyPtr(expectURL),
				TimeoutMs:    int32(timeoutMS),
			}
			actionTimeout := time.Duration(timeoutMS) * time.Millisecond
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, browserApprovalWaitTimeout+actionTimeout+clictx.WaitTimeoutBuffer)
			if err != nil {
				return err
			}
			resp, err := client.BrowserPost(cmd.Context(), "action", req)
			if err != nil {
				return err
			}
			if failed, errCode, errMsg := inspectBrowserActionFailure(resp); failed {
				return renderBrowserFailureResult(rt, resp, errCode, errMsg, hint)
			}
			if trimmedOut != "" {
				return writeBrowserScreenshotOut(cmd, rt, resp, trimmedOut, hint)
			}
			return rt.WriteResult(cmd, clictx.EnsureSuccessOK(resp))
		}),
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...); defaults to current session's latest active open tab")
	cmd.Flags().StringVar(&selector, "selector", "", "Optional CSS selector scope")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
	cmd.Flags().StringVar(&outPath, "out", "", "Write decoded screenshot bytes directly to file and print compact metadata")
	cmd.Flags().IntVar(&timeoutMS, "timeout-ms", 15000, "Action timeout in milliseconds (100-120000)")
	return cmd
}

func newBrowserActionCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tabID      string
		action     string
		targetURL  string
		ref        string
		selector   string
		value      string
		secretRef  string
		key        string
		direction  string
		amount     int
		waitMS     int
		promptText string
		expectURL  string
		outPath    string
		timeoutMS  int
	)
	const hint = "ello browser action [--tab-id 'btab_...'] --action click|fill|goto|scroll|dialog|upload|screenshot|... [--ref '@e1'] [--selector '<css>'] [--value '<text>'] [--direction up|down|left|right] [--amount 400] [--out '<file>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "action",
		Short: "Execute a single controlled browser action",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			trimmedAction := strings.TrimSpace(action)
			allowDefaultTab := strings.EqualFold(trimmedAction, "screenshot") || strings.EqualFold(trimmedAction, "snapshot")
			trimmedOut := strings.TrimSpace(outPath)
			normDir := strings.ToLower(strings.TrimSpace(direction))
			if err := clictx.Check(
				clictx.Required("--action", trimmedAction),
				clictx.NoControl("--action", trimmedAction),
				clictx.OptionalResourceID("--tab-id", tabID),
				clictx.Reject(strings.TrimSpace(tabID) == "" && !allowDefaultTab, "--tab-id is required."),
				clictx.Reject(trimmedOut != "" && !strings.EqualFold(trimmedAction, "screenshot"), "--out is only supported when --action is screenshot."),
				clictx.SafePath("--out", trimmedOut),
				clictx.IntRange("--timeout-ms", timeoutMS, 100, 120000),
				clictx.When(cmd.Flags().Changed("direction"), clictx.RequiredOneOf("--direction", normDir, []string{"up", "down", "left", "right"})),
				clictx.When(cmd.Flags().Changed("amount"), clictx.IntRange("--amount", amount, 1, 100000)),
				clictx.When(cmd.Flags().Changed("ms"), clictx.IntRange("--ms", waitMS, 1, 120000)),
				clictx.When(cmd.Flags().Changed("prompt-text"), clictx.TextInput("--prompt-text", promptText)),
			); err != nil {
				return err
			}

			var extra *api.BrowserActionExtraArgs
			ensureExtra := func() *api.BrowserActionExtraArgs {
				if extra == nil {
					extra = &api.BrowserActionExtraArgs{}
				}
				return extra
			}
			if cmd.Flags().Changed("direction") {
				ensureExtra().Direction = normDir
			}
			if cmd.Flags().Changed("amount") {
				ensureExtra().Amount = int32(amount)
			}
			if cmd.Flags().Changed("ms") {
				ensureExtra().Ms = int32(waitMS)
			}
			if cmd.Flags().Changed("prompt-text") {
				ensureExtra().PromptText = promptText
			}

			req := &api.RunBrowserActionRequest{
				BrowserTabId: strings.TrimSpace(tabID),
				Action:       trimmedAction,
				Url:          api.NonEmptyPtr(targetURL),
				Ref:          api.NonEmptyPtr(ref),
				Selector:     api.NonEmptyPtr(selector),
				Key:          api.NonEmptyPtr(key),
				ExpectUrl:    api.NonEmptyPtr(expectURL),
				TimeoutMs:    int32(timeoutMS),
				ExtraArgs:    extra,
			}
			if cmd.Flags().Changed("value") {
				req.Value = api.Ptr(value)
			}
			if strings.TrimSpace(secretRef) != "" {
				req.SecretRef = &api.BrowserSecretRefPayload{SecretRef: strings.TrimSpace(secretRef)}
			}
			if rt.IsDryRun() {
				return rt.EmitDryRun(cmd, http.MethodPost, "/v1/browser/action", nil, nil, req)
			}

			actionTimeout := time.Duration(timeoutMS) * time.Millisecond
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, browserApprovalWaitTimeout+actionTimeout+clictx.WaitTimeoutBuffer)
			if err != nil {
				return err
			}
			resp, err := client.BrowserPost(cmd.Context(), "action", req)
			if err != nil {
				return err
			}
			if failed, errCode, errMsg := inspectBrowserActionFailure(resp); failed {
				return renderBrowserFailureResult(rt, resp, errCode, errMsg, hint)
			}
			if trimmedOut != "" {
				return writeBrowserScreenshotOut(cmd, rt, resp, trimmedOut, hint)
			}
			return rt.WriteResult(cmd, clictx.EnsureSuccessOK(resp))
		}),
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&action, "action", "", "Browser action: goto|click|hover|fill|type|select|press|scroll|dialog|upload|wait|eval|read|screenshot|snapshot")
	cmd.Flags().StringVar(&targetURL, "url", "", "Navigation URL for goto")
	cmd.Flags().StringVar(&ref, "ref", "", "Snapshot element ref (e.g. @e1)")
	cmd.Flags().StringVar(&selector, "selector", "", "CSS selector")
	cmd.Flags().StringVar(&value, "value", "", "Text value for fill/type/select/eval/dialog/upload/scroll")
	cmd.Flags().StringVar(&secretRef, "secret-ref", "", "Credential handle for fill/type")
	cmd.Flags().StringVar(&key, "key", "", "Key name for press action")
	cmd.Flags().StringVar(&direction, "direction", "", "Scroll direction for scroll action: up|down|left|right")
	cmd.Flags().IntVar(&amount, "amount", 0, "Scroll distance in pixels for scroll action")
	cmd.Flags().IntVar(&waitMS, "ms", 0, "Wait duration in milliseconds for wait action")
	cmd.Flags().StringVar(&promptText, "prompt-text", "", "Prompt response text for dialog accept action")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
	cmd.Flags().StringVar(&outPath, "out", "", "Write decoded screenshot bytes directly to file and print compact metadata")
	cmd.Flags().IntVar(&timeoutMS, "timeout-ms", 15000, "Action timeout in milliseconds (100-120000)")
	return cmd
}

func newBrowserBatchCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tabID     string
		stepsJSON string
		bail      bool
		expectURL string
	)
	const hint = `ello browser batch --tab-id 'btab_...' --steps-json '[{"action":"click","ref":"@e1"}]' [--bail=true|false] [--dry-run]`
	cmd := &cobra.Command{
		Use:   "batch",
		Short: "Execute a batch of sequential browser actions",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			stepsRaw, err := parseBrowserStepsJSON(stepsJSON)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(clictx.ResourceID("--tab-id", tabID)); err != nil {
				return err
			}
			req := &api.BrowserBatchRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Steps:        stepsRaw,
				Bail:         bail,
				ExpectURL:    strings.TrimSpace(expectURL),
			}
			if rt.IsDryRun() {
				return rt.EmitDryRun(cmd, http.MethodPost, "/v1/browser/batch", nil, nil, req)
			}

			batchTimeout := browserApprovalWaitTimeout + estimateBatchExecutionTimeout(stepsRaw) + clictx.WaitTimeoutBuffer
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, batchTimeout)
			if err != nil {
				return err
			}
			resp, err := client.BrowserPost(cmd.Context(), "batch", req)
			if err != nil {
				return err
			}
			if failed, errCode, errMsg := inspectBrowserBatchFailure(resp); failed {
				return renderBrowserFailureResult(rt, resp, errCode, errMsg, hint)
			}
			return rt.WriteResult(cmd, clictx.EnsureSuccessOK(resp))
		}),
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&stepsJSON, "steps-json", "", "JSON array of browser action step objects")
	cmd.Flags().BoolVar(&bail, "bail", true, "Abort remaining steps on first failure")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
	return cmd
}

func newBrowserCloseCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tabID string
		force bool
	)
	const hint = "ello browser close --tab-id 'btab_...' [--force] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "close",
		Short: "Close a managed browser tab",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(clictx.ResourceID("--tab-id", tabID)); err != nil {
				return err
			}
			req := &api.CloseBrowserTabRequest{
				BrowserTabId: strings.TrimSpace(tabID),
				Force:        force,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/browser/close",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				resp, err := client.BrowserPost(cmd.Context(), "close", req)
				if err != nil {
					return nil, err
				}
				return clictx.EnsureSuccessOK(resp), nil
			})
		}),
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().BoolVar(&force, "force", false, "Request forced close subject to server ownership policy")
	return cmd
}

func newBrowserHandoffResumeCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		tabID                string
		action               string
		note                 string
		expectedControlEpoch int64
	)
	const hint = "ello browser handoff-resume --tab-id 'btab_...' [--action completed|cancel] [--note '<note>'] [--expected-control-epoch <n>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "handoff-resume",
		Short: "Resume a browser tab after human intervention completes or cancels",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.ResourceID("--tab-id", tabID),
				clictx.RequiredOneOf("--action", action, []string{"completed", "cancel"}),
				clictx.TextInput("--note", note),
				clictx.Reject(cmd.Flags().Changed("expected-control-epoch") && expectedControlEpoch < 0, "--expected-control-epoch must be >= 0."),
			); err != nil {
				return err
			}
			req := &api.ResumeBrowserHandoffRequest{
				BrowserTabId: strings.TrimSpace(tabID),
				Action:       action,
				Note:         api.NonEmptyPtr(note),
			}
			if cmd.Flags().Changed("expected-control-epoch") {
				req.ExpectedControlEpoch = api.Ptr(expectedControlEpoch)
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/browser/handoff-resume",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				resp, err := client.BrowserPost(cmd.Context(), "handoff-resume", req)
				if err != nil {
					return nil, err
				}
				return clictx.EnsureSuccessOK(resp), nil
			})
		}),
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&action, "action", "completed", "Resume decision: completed|cancel")
	cmd.Flags().StringVar(&note, "note", "", "Optional handoff note")
	cmd.Flags().Int64Var(&expectedControlEpoch, "expected-control-epoch", 0, "Optional expected control_epoch guard for optimistic handoff resume")
	return cmd
}

func inspectBrowserActionFailure(resp map[string]any) (bool, string, string) {
	if resp == nil {
		return false, "", ""
	}
	data, _ := resp["data"].(map[string]any)
	topFailed := false
	if v, ok := resp["ok"].(bool); ok && !v {
		topFailed = true
	}
	dataFailed := false
	if data != nil {
		if v, ok := data["ok"].(bool); ok && !v {
			dataFailed = true
		}
	}
	if !topFailed && !dataFailed {
		return false, "", ""
	}
	errCode := clictx.FirstNonEmpty(clictx.MapString(data, "code"), clictx.MapString(data, "error_code"), clictx.MapString(resp, "code"), clictx.MapString(resp, "error_code"))
	errMsg := clictx.FirstNonEmpty(
		clictx.MapString(data, "detail"),
		clictx.MapString(data, "error_message"),
		clictx.MapString(data, "message"),
		clictx.MapString(resp, "detail"),
		clictx.MapString(resp, "error_message"),
		clictx.MapString(resp, "message"),
		"Browser action failed.",
	)
	return true, errCode, errMsg
}

func inspectBrowserBatchFailure(resp map[string]any) (bool, string, string) {
	if resp == nil {
		return false, "", ""
	}
	data, _ := resp["data"].(map[string]any)
	topFailed := false
	if v, ok := resp["ok"].(bool); ok && !v {
		topFailed = true
	}
	dataFailed := false
	if data != nil {
		if v, ok := data["ok"].(bool); ok && !v {
			dataFailed = true
		}
	}
	var stepCode, stepMsg string
	stepFailed := false
	stepContainer := data
	if stepContainer == nil {
		stepContainer = resp
	}
	if stepContainer != nil {
		var rawSteps []any
		if results, ok := stepContainer["results"].([]any); ok {
			rawSteps = results
		} else if steps, ok := stepContainer["steps"].([]any); ok {
			rawSteps = steps
		}
		for _, rawStep := range rawSteps {
			stepMap, ok := rawStep.(map[string]any)
			if !ok {
				continue
			}
			if sOK, hasOK := stepMap["ok"].(bool); hasOK && !sOK {
				stepFailed = true
				stepCode = clictx.FirstNonEmpty(stepCode, clictx.MapString(stepMap, "code"), clictx.MapString(stepMap, "error_code"))
				stepMsg = clictx.FirstNonEmpty(stepMsg, clictx.MapString(stepMap, "detail"), clictx.MapString(stepMap, "error_message"), clictx.MapString(stepMap, "message"))
				break
			}
		}
	}
	if !topFailed && !dataFailed && !stepFailed {
		return false, "", ""
	}
	errCode := clictx.FirstNonEmpty(clictx.MapString(data, "code"), clictx.MapString(data, "error_code"), stepCode, clictx.MapString(resp, "code"), clictx.MapString(resp, "error_code"))
	errMsg := clictx.FirstNonEmpty(
		clictx.MapString(data, "detail"),
		clictx.MapString(data, "error_message"),
		stepMsg,
		clictx.MapString(data, "message"),
		clictx.MapString(resp, "detail"),
		clictx.MapString(resp, "error_message"),
		clictx.MapString(resp, "message"),
		"Browser batch failed.",
	)
	return true, errCode, errMsg
}

// renderBrowserFailureResult translates failed browser action/batch payloads
// into a standard flat RFC 9457 ProblemDetail on stderr with a 7-tier exit code,
// preserving structured DOM diagnostics (dom_reason, effects, results, approval
// card metadata) inside details instead of emitting a non-standard stdout error.
func renderBrowserFailureResult(rt *clictx.Runtime, resp map[string]any, rawCode, errMsg, hint string) error {
	canonicalCode, reasonKey, reasonVal := classifyBrowserFailureCode(rawCode)
	problem, exitCode := output.NewProblem(canonicalCode, errMsg)
	if hint != "" {
		problem.Hint = hint
	}
	details := make(map[string]any, len(resp)+2)
	for k, v := range resp {
		switch k {
		case "ok", "error_code", "error_message", "message", "code", "detail", "type", "title", "status", "origin", "retryable":
			continue
		default:
			details[k] = v
		}
	}
	if reasonKey != "" && reasonVal != "" {
		details[reasonKey] = reasonVal
	}
	if len(details) > 0 {
		problem.Details = details
	}
	return rt.FailDetail(problem, exitCode)
}

func classifyBrowserFailureCode(rawCode string) (canonicalCode, detailKey, detailVal string) {
	trimmed := strings.TrimSpace(rawCode)
	if _, known := output.LookupErrorSpec(trimmed); known {
		return trimmed, "", ""
	}
	switch strings.ToUpper(trimmed) {
	case "PERMISSION_DENIED":
		return output.CodeAuthForbidden, "reason", "permission_denied"
	case "APPROVAL_REQUIRED":
		return output.CodeConflict, "reason", "approval_required"
	case "":
		return output.CodeBrowserDriverError, "", ""
	default:
		return output.CodeBrowserDriverError, "dom_reason", trimmed
	}
}

var (
	pngMagicBytes  = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	jpegMagicBytes = []byte{0xff, 0xd8, 0xff}
)

func isPNGBytes(data []byte) bool {
	return len(data) >= len(pngMagicBytes) && bytes.Equal(data[:len(pngMagicBytes)], pngMagicBytes)
}

func isJPEGBytes(data []byte) bool {
	return len(data) >= len(jpegMagicBytes) && bytes.Equal(data[:len(jpegMagicBytes)], jpegMagicBytes)
}

// encodeScreenshotForTargetPath ensures the bytes written to --out strictly
// match the requested file extension: a .png destination always receives real
// PNG bytes (transcoding JPEG payloads via stdlib image/jpeg + image/png when
// the desktop bridge fell back to JPEG), and .jpg/.jpeg always receives real
// JPEG bytes. Corrupt or unrecognized payloads fail closed.
func encodeScreenshotForTargetPath(outPath string, decoded []byte) ([]byte, string, error) {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(outPath)))
	switch ext {
	case ".png":
		if isPNGBytes(decoded) {
			return decoded, "png", nil
		}
		if isJPEGBytes(decoded) {
			img, err := jpeg.Decode(bytes.NewReader(decoded))
			if err != nil {
				return nil, "", fmt.Errorf("decode JPEG screenshot for PNG conversion: %w", err)
			}
			var out bytes.Buffer
			if err := png.Encode(&out, img); err != nil {
				return nil, "", fmt.Errorf("encode screenshot as PNG: %w", err)
			}
			return out.Bytes(), "png", nil
		}
		return nil, "", errors.New("screenshot payload is neither PNG nor JPEG and cannot be written as .png")
	case ".jpg", ".jpeg":
		if isJPEGBytes(decoded) {
			return decoded, "jpeg", nil
		}
		if isPNGBytes(decoded) {
			img, err := png.Decode(bytes.NewReader(decoded))
			if err != nil {
				return nil, "", fmt.Errorf("decode PNG screenshot for JPEG conversion: %w", err)
			}
			var out bytes.Buffer
			if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
				return nil, "", fmt.Errorf("encode screenshot as JPEG: %w", err)
			}
			return out.Bytes(), "jpeg", nil
		}
		return nil, "", errors.New("screenshot payload is neither PNG nor JPEG and cannot be written as JPEG")
	default:
		if isPNGBytes(decoded) {
			return decoded, "png", nil
		}
		if isJPEGBytes(decoded) {
			return decoded, "jpeg", nil
		}
		return decoded, "raw", nil
	}
}

func writeBrowserScreenshotOut(cmd *cobra.Command, rt *clictx.Runtime, resp map[string]any, outPath, hint string) error {
	rawOutput := clictx.FirstNonEmpty(
		clictx.NestedMapString(resp, "data", "output"),
		clictx.MapString(resp, "output"),
	)
	decoded, err := decodeScreenshotBase64(rawOutput)
	if err != nil {
		return clictx.RuntimeErr(
			output.CodeInternalError,
			err.Error(),
			hint,
			map[string]any{"reason": "invalid_screenshot_data"},
		)
	}
	encoded, format, err := encodeScreenshotForTargetPath(outPath, decoded)
	if err != nil {
		return clictx.RuntimeErr(
			output.CodeInternalError,
			err.Error(),
			hint,
			map[string]any{"reason": "invalid_screenshot_data"},
		)
	}
	savedPath, err := clictx.WriteSafeLocalFileMode(outPath, encoded, 0o600)
	if err != nil {
		return clictx.RuntimeErr(
			output.CodeInternalError,
			err.Error(),
			hint,
			map[string]any{"reason": "screenshot_write_failed"},
		)
	}
	return rt.WriteResult(cmd, map[string]any{
		"ok":         true,
		"saved_path": savedPath,
		"bytes":      len(encoded),
		"format":     format,
	})
}

func decodeScreenshotBase64(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("screenshot response contained empty output")
	}
	payload := trimmed
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		idx := strings.Index(trimmed, ",")
		if idx < 0 {
			return nil, errors.New("malformed screenshot data URI")
		}
		if !strings.Contains(strings.ToLower(trimmed[:idx]), ";base64") {
			return nil, errors.New("screenshot data URI is not base64 encoded")
		}
		payload = strings.TrimSpace(trimmed[idx+1:])
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return nil, fmt.Errorf("decode screenshot base64: %w", err)
		}
	}
	if len(decoded) == 0 {
		return nil, errors.New("decoded screenshot payload is empty")
	}
	return decoded, nil
}

func parseBrowserStepsJSON(raw string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("--steps-json is required")
	}
	var steps []map[string]any
	if err := json.Unmarshal([]byte(trimmed), &steps); err != nil {
		return nil, fmt.Errorf("--steps-json must be a valid JSON array of action objects: %w", err)
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("--steps-json must contain at least one action object")
	}
	return json.RawMessage(bytes.TrimSpace([]byte(trimmed))), nil
}

func estimateBatchExecutionTimeout(stepsRaw json.RawMessage) time.Duration {
	var steps []struct {
		TimeoutMS int `json:"timeout_ms"`
	}
	if err := json.Unmarshal(stepsRaw, &steps); err != nil || len(steps) == 0 {
		return time.Duration(browserBatchDefaultStepMS) * time.Millisecond
	}
	var totalMS int64
	for _, st := range steps {
		ms := st.TimeoutMS
		if ms <= 0 {
			ms = browserBatchDefaultStepMS
		}
		totalMS += int64(ms)
	}
	dur := time.Duration(totalMS) * time.Millisecond
	if dur > browserBatchMaxActionWait {
		return browserBatchMaxActionWait
	}
	return dur
}
