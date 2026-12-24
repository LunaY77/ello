package commands

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// browserApprovalWaitTimeout reserves a 5-minute interactive approval window
// on internal browser action/batch requests so human review of browser_write
// cards does not trigger premature 30s client timeouts.
const (
	browserApprovalWaitTimeout = 5 * time.Minute
	browserBatchDefaultStepMS  = 15000
	browserBatchMaxActionWait  = 10 * time.Minute
)

func newBrowserCmd(rt *cliRuntime) *cobra.Command {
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

type internalBrowserProfileView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ScopeKind    string `json:"scope_kind"`
	OwnerID      string `json:"owner_id,omitempty"`
	PartitionKey string `json:"partition_key"`
}

type internalBrowserProfilesEnvelope struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	Data   struct {
		Items []internalBrowserProfileView `json:"items"`
	} `json:"data"`
}

func newBrowserProfilesCmd(rt *cliRuntime) *cobra.Command {
	var scopeKind string
	cmd := &cobra.Command{
		Use:   "profiles",
		Short: "List available managed browser profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser profiles [--scope-kind global|bot|project] [--json|--text]"
			trimmedScope := strings.TrimSpace(scopeKind)
			if rt.hasBridgeConfig(cmd) {
				return runBridgeBrowserProfiles(cmd, rt, trimmedScope, hint)
			}

			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListBrowserProfiles(cmd.Context(), &api.ListBrowserProfilesRequest{
				ScopeKind: trimmedScope,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				items := resp.Items
				if items == nil {
					items = []api.BrowserProfileView{}
				}
				return rt.printer().WriteJSON(map[string]any{
					"ok":    true,
					"items": items,
				})
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, p := range resp.Items {
				rows = append(rows, []string{p.Id, p.Name, p.ScopeKind, p.OwnerId, p.PartitionKey})
			}
			return rt.printer().WriteTable([]string{"ID", "NAME", "SCOPE_KIND", "OWNER_ID", "PARTITION_KEY"}, rows)
		},
	}
	cmd.Flags().StringVar(&scopeKind, "scope-kind", "", "Optional profile scope filter: global|bot|project")
	return cmd
}

// runBridgeBrowserProfiles queries the read-only POST /internal/v1/browser/profiles
// bridge action so scoped Agent runs can discover safe profile metadata without
// requiring local_admin public control-plane credentials.
func runBridgeBrowserProfiles(cmd *cobra.Command, rt *cliRuntime, scopeKind, hint string) error {
	_, creds, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	tr, err := transport.NewClient(transport.Config{
		BaseURL:      creds.URL,
		Token:        creds.Token,
		Headers:      creds.Headers,
		RequireLocal: true,
	})
	if err != nil {
		return rt.fail("INVALID_BRIDGE_URL", err.Error(), hint, 1, nil)
	}
	var envelope internalBrowserProfilesEnvelope
	payload := &api.InternalBrowserProfilesPayload{ScopeKind: scopeKind}
	if err := tr.DoJSON(cmd.Context(), http.MethodPost, "/internal/v1/browser/profiles", nil, payload, &envelope); err != nil {
		return rt.failAPI(err, hint)
	}
	if envelope.Data.Items == nil {
		envelope.Data.Items = []internalBrowserProfileView{}
	}
	envelope.OK = true
	if rt.isJSON() {
		return rt.printer().WriteJSON(envelope)
	}
	rows := make([][]string, 0, len(envelope.Data.Items))
	for _, p := range envelope.Data.Items {
		rows = append(rows, []string{p.ID, p.Name, p.ScopeKind, p.OwnerID, p.PartitionKey})
	}
	return rt.printer().WriteTable([]string{"ID", "NAME", "SCOPE_KIND", "OWNER_ID", "PARTITION_KEY"}, rows)
}

func newBrowserTabsCmd(rt *cliRuntime) *cobra.Command {
	var (
		sessionID string
		projectID string
	)
	cmd := &cobra.Command{
		Use:   "tabs",
		Short: "List browser tabs bound to the current session or project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser tabs [--session-id '<sid>'] [--project-id '<pid>'] --json"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserTabs(cmd.Context(), &api.BrowserTabsRequest{
				SessionID: strings.TrimSpace(sessionID),
				ProjectID: strings.TrimSpace(projectID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "count")
		},
	}
	cmd.Flags().StringVar(&sessionID, "session-id", "", "Filter tabs by session ID")
	cmd.Flags().StringVar(&projectID, "project-id", "", "Filter tabs by project ID")
	return cmd
}

func newBrowserOpenCmd(rt *cliRuntime) *cobra.Command {
	var (
		profileID      string
		targetURL      string
		title          string
		pinned         bool
		computerTarget string
	)
	cmd := &cobra.Command{
		Use:   "open [url]",
		Short: "Open a new controlled browser tab (auto-selecting profile if omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello browser open [url] [--url 'https://...'] [--profile-id '<pid>'] [--title '<title>'] --json"
			if len(args) == 1 && cmd.Flags().Changed("url") {
				return rt.failValidation("Provide either positional <url> or --url, not both.", hint)
			}
			resolvedURL := strings.TrimSpace(targetURL)
			if len(args) == 1 {
				resolvedURL = strings.TrimSpace(args[0])
			}
			if resolvedURL == "" {
				return rt.failValidation("Target URL must not be empty.", hint)
			}
			resolvedProfileID := strings.TrimSpace(profileID)
			if resolvedProfileID == "" && !rt.hasBridgeConfig(cmd) {
				autoID, err := resolveDefaultBrowserProfileID(cmd, rt, hint)
				if err != nil {
					return err
				}
				resolvedProfileID = autoID
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserOpen(cmd.Context(), &api.BrowserOpenRequest{
				ProfileID:      resolvedProfileID,
				URL:            resolvedURL,
				Title:          title,
				IsPinned:       pinned,
				ComputerTarget: strings.TrimSpace(computerTarget),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderBrowserOpenResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&profileID, "profile-id", "", "Browser profile ID (auto-selected when a single or unique global/default profile exists)")
	cmd.Flags().StringVar(&targetURL, "url", "about:blank", "Initial URL to open (also accepted as positional <url>)")
	cmd.Flags().StringVar(&title, "title", "", "Optional tab title")
	cmd.Flags().BoolVar(&pinned, "pinned", false, "Pin the opened tab")
	cmd.Flags().StringVar(&computerTarget, "computer-target", "", "Optional target host policy")
	return cmd
}

func renderBrowserOpenResult(rt *cliRuntime, resp map[string]any) error {
	if resp == nil {
		resp = map[string]any{}
	}
	resp["ok"] = true
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 5)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	if tabID := firstNonEmpty(mapString(resp, "browser_tab_id"), nestedMapString(resp, "data", "browser_tab_id")); tabID != "" {
		pairs = append(pairs, [2]string{"BROWSER_TAB_ID", tabID})
	}
	if pid := firstNonEmpty(mapString(resp, "profile_id"), nestedMapString(resp, "data", "profile_id")); pid != "" {
		pairs = append(pairs, [2]string{"PROFILE_ID", pid})
	}
	if u := firstNonEmpty(mapString(resp, "url"), nestedMapString(resp, "data", "url")); u != "" {
		pairs = append(pairs, [2]string{"URL", u})
	}
	if t := firstNonEmpty(mapString(resp, "title"), nestedMapString(resp, "data", "title")); t != "" {
		pairs = append(pairs, [2]string{"TITLE", t})
	}
	if len(pairs) == 0 {
		return rt.printer().WriteJSON(resp)
	}
	return rt.printer().WriteKV(pairs)
}

// resolveDefaultBrowserProfileID queries GET /v1/browser/profiles to pick an
// unambiguous browser profile when --profile-id is omitted. It selects the
// sole profile, or the unique global profile, or the unique "default"-named
// profile; otherwise it fails with a structured listing of available IDs.
func resolveDefaultBrowserProfileID(cmd *cobra.Command, rt *cliRuntime, hint string) (string, error) {
	pubClient, err := rt.publicClient(cmd, hint)
	if err != nil {
		return "", err
	}
	resp, err := pubClient.ListBrowserProfiles(cmd.Context(), &api.ListBrowserProfilesRequest{})
	if err != nil {
		profileHint := "Pass --profile-id '<pid>' explicitly or check control-plane connectivity with 'ello doctor'."
		if rt.hasBridgeConfig(cmd) && rt.resolvePublicToken(cmd) == "" {
			profileHint = "Pass --profile-id '<pid>' explicitly (scoped Agent runs do not hold local_admin credentials for automatic profile lookup), or use 'ello space browser open <url> --json'."
		}
		return "", rt.failAPI(err, profileHint)
	}
	if len(resp.Items) == 0 {
		return "", rt.fail(
			"NO_BROWSER_PROFILE",
			"No managed browser profiles exist; create one first or pass --profile-id.",
			"Run 'ello browser profiles --json' after creating a profile, or pass --profile-id '<pid>'.",
			1,
			nil,
		)
	}
	if len(resp.Items) == 1 {
		return resp.Items[0].Id, nil
	}

	var globals []api.BrowserProfileView
	for _, p := range resp.Items {
		if strings.EqualFold(strings.TrimSpace(p.ScopeKind), "global") {
			globals = append(globals, p)
		}
	}
	if len(globals) == 1 {
		return globals[0].Id, nil
	}

	var defaults []api.BrowserProfileView
	for _, p := range resp.Items {
		if strings.EqualFold(strings.TrimSpace(p.Name), "default") || strings.EqualFold(strings.TrimSpace(p.Id), "default") {
			defaults = append(defaults, p)
		}
	}
	if len(defaults) == 1 {
		return defaults[0].Id, nil
	}

	ids := make([]string, 0, len(resp.Items))
	labels := make([]string, 0, len(resp.Items))
	for _, p := range resp.Items {
		ids = append(ids, p.Id)
		label := p.Id
		if p.Name != "" || p.ScopeKind != "" {
			label = fmt.Sprintf("%s (%s, %s)", p.Id, p.Name, p.ScopeKind)
		}
		labels = append(labels, label)
	}
	return "", rt.fail(
		"AMBIGUOUS_BROWSER_PROFILE",
		fmt.Sprintf("Multiple browser profiles exist and no unique default/global profile could be selected; specify --profile-id explicitly. Available profiles: %s", strings.Join(labels, ", ")),
		fmt.Sprintf("Pass --profile-id <id> (available: %s) or inspect with 'ello browser profiles --json'.", strings.Join(ids, ", ")),
		2,
		map[string]any{"available_profile_ids": ids},
	)
}

func newBrowserSnapshotCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID           string
		delta           bool
		interactiveOnly bool
		compact         bool
		selector        string
	)
	cmd := &cobra.Command{
		Use:   "snapshot",
		Short: "Capture a DOM/accessibility snapshot of a browser tab (defaults to the current session's latest active tab)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser snapshot [--tab-id 'btab_...'] [--delta=true|false] [--selector '<css>'] --json"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserSnapshot(cmd.Context(), &api.BrowserSnapshotRequest{
				BrowserTabID:    strings.TrimSpace(tabID),
				Delta:           delta,
				InteractiveOnly: interactiveOnly,
				Compact:         compact,
				Selector:        selector,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "url", "title")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...); defaults to the current session's most recently active open tab")
	cmd.Flags().BoolVar(&delta, "delta", true, "Emit incremental delta snapshot")
	cmd.Flags().BoolVar(&interactiveOnly, "interactive-only", true, "Include interactive element references only")
	cmd.Flags().BoolVar(&compact, "compact", true, "Collapse empty container nodes")
	cmd.Flags().StringVar(&selector, "selector", "", "Optional CSS selector scope")
	return cmd
}

func newBrowserScreenshotCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID     string
		selector  string
		expectURL string
		outPath   string
		timeoutMS int
	)
	cmd := &cobra.Command{
		Use:   "screenshot",
		Short: "Capture a screenshot of a browser tab (defaults to the current session's latest active tab)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser screenshot [--tab-id 'btab_...'] [--out '<file.png>'] [--selector '<css>'] --json"
			trimmedOut := strings.TrimSpace(outPath)
			if trimmedOut != "" {
				if err := validateLocalFilePath(trimmedOut); err != nil {
					return rt.failValidation(fmt.Sprintf("Invalid --out path: %v", err), hint)
				}
			}
			if timeoutMS < 100 || timeoutMS > 120000 {
				return rt.failValidation("--timeout-ms must be between 100 and 120000.", hint)
			}
			req := &api.BrowserActionRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Action:       "screenshot",
				Selector:     selector,
				ExpectURL:    strings.TrimSpace(expectURL),
				TimeoutMS:    timeoutMS,
			}
			actionTimeout := time.Duration(timeoutMS) * time.Millisecond
			client, _, err := rt.bridgeClientWithTimeout(cmd, hint, browserApprovalWaitTimeout+actionTimeout+waitTimeoutBuffer)
			if err != nil {
				return err
			}
			resp, err := client.BrowserAction(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if failed, errCode, errMsg := inspectBrowserActionFailure(resp); failed {
				return renderBrowserFailureResult(rt, resp, errCode, errMsg)
			}
			if trimmedOut != "" {
				return writeBrowserScreenshotOut(rt, resp, trimmedOut, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "action", "status", "url")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...); defaults to the current session's most recently active open tab")
	cmd.Flags().StringVar(&selector, "selector", "", "Optional CSS selector scope")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
	cmd.Flags().StringVar(&outPath, "out", "", "Write decoded screenshot bytes directly to file and print compact metadata")
	cmd.Flags().IntVar(&timeoutMS, "timeout-ms", 15000, "Action timeout in milliseconds (100-120000)")
	return cmd
}

func newBrowserActionCmd(rt *cliRuntime) *cobra.Command {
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
	cmd := &cobra.Command{
		Use:   "action",
		Short: "Execute a single controlled browser action",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser action [--tab-id 'btab_...'] --action click|fill|goto|scroll|dialog|upload|screenshot|... [--ref '@e1'] [--selector '<css>'] [--value '<text>'] [--direction up|down|left|right] [--amount 400] [--out '<file>'] --json"
			trimmedAction := strings.TrimSpace(action)
			if trimmedAction == "" {
				return rt.failValidation("--action is required.", hint)
			}
			allowDefaultTab := strings.EqualFold(trimmedAction, "screenshot") || strings.EqualFold(trimmedAction, "snapshot")
			if strings.TrimSpace(tabID) == "" && !allowDefaultTab {
				return rt.failValidation("--tab-id is required.", hint)
			}
			trimmedOut := strings.TrimSpace(outPath)
			if trimmedOut != "" {
				if !strings.EqualFold(trimmedAction, "screenshot") {
					return rt.failValidation("--out is only supported when --action is screenshot.", hint)
				}
				if err := validateLocalFilePath(trimmedOut); err != nil {
					return rt.failValidation(fmt.Sprintf("Invalid --out path: %v", err), hint)
				}
			}
			if timeoutMS < 100 || timeoutMS > 120000 {
				return rt.failValidation("--timeout-ms must be between 100 and 120000.", hint)
			}
			var extra *api.BrowserActionExtraArgs
			ensureExtra := func() *api.BrowserActionExtraArgs {
				if extra == nil {
					extra = &api.BrowserActionExtraArgs{}
				}
				return extra
			}
			if cmd.Flags().Changed("direction") {
				normDir := strings.ToLower(strings.TrimSpace(direction))
				switch normDir {
				case "up", "down", "left", "right":
					ensureExtra().Direction = normDir
				default:
					return rt.failValidation(fmt.Sprintf("Invalid --direction %q (allowed: up, down, left, right).", direction), hint)
				}
			}
			if cmd.Flags().Changed("amount") {
				if amount <= 0 || amount > 100000 {
					return rt.failValidation("--amount must be between 1 and 100000 pixels.", hint)
				}
				ensureExtra().Amount = int32(amount)
			}
			if cmd.Flags().Changed("ms") {
				if waitMS <= 0 || waitMS > 120000 {
					return rt.failValidation("--ms must be between 1 and 120000 milliseconds.", hint)
				}
				ensureExtra().Ms = int32(waitMS)
			}
			if cmd.Flags().Changed("prompt-text") {
				ensureExtra().PromptText = promptText
			}

			req := &api.BrowserActionRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Action:       trimmedAction,
				URL:          strings.TrimSpace(targetURL),
				Ref:          strings.TrimSpace(ref),
				Selector:     selector,
				Key:          key,
				ExpectURL:    strings.TrimSpace(expectURL),
				TimeoutMS:    timeoutMS,
				ExtraArgs:    extra,
			}
			if cmd.Flags().Changed("value") {
				v := value
				req.Value = &v
			}
			if strings.TrimSpace(secretRef) != "" {
				req.SecretRef = &api.BrowserSecretRef{SecretRef: strings.TrimSpace(secretRef)}
			}
			actionTimeout := time.Duration(timeoutMS) * time.Millisecond
			client, _, err := rt.bridgeClientWithTimeout(cmd, hint, browserApprovalWaitTimeout+actionTimeout+waitTimeoutBuffer)
			if err != nil {
				return err
			}
			resp, err := client.BrowserAction(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if failed, errCode, errMsg := inspectBrowserActionFailure(resp); failed {
				return renderBrowserFailureResult(rt, resp, errCode, errMsg)
			}
			if trimmedOut != "" {
				return writeBrowserScreenshotOut(rt, resp, trimmedOut, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "action", "status", "url")
		},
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

func newBrowserBatchCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID     string
		stepsJSON string
		bail      bool
		expectURL string
	)
	cmd := &cobra.Command{
		Use:   "batch",
		Short: "Execute a batch of sequential browser actions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = `ello browser batch --tab-id 'btab_...' --steps-json '[{"action":"click","ref":"@e1"}]' [--bail=true|false] --json`
			if strings.TrimSpace(tabID) == "" {
				return rt.failValidation("--tab-id is required.", hint)
			}
			stepsRaw, err := parseBrowserStepsJSON(stepsJSON)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			batchTimeout := browserApprovalWaitTimeout + estimateBatchExecutionTimeout(stepsRaw) + waitTimeoutBuffer
			client, _, err := rt.bridgeClientWithTimeout(cmd, hint, batchTimeout)
			if err != nil {
				return err
			}
			resp, err := client.BrowserBatch(cmd.Context(), &api.BrowserBatchRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Steps:        stepsRaw,
				Bail:         bail,
				ExpectURL:    strings.TrimSpace(expectURL),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if failed, errCode, errMsg := inspectBrowserBatchFailure(resp); failed {
				return renderBrowserFailureResult(rt, resp, errCode, errMsg)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "completed_steps")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&stepsJSON, "steps-json", "", "JSON array of browser action step objects")
	cmd.Flags().BoolVar(&bail, "bail", true, "Abort remaining steps on first failure")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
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
	errCode := firstNonEmpty(
		mapString(data, "error_code"),
		mapString(resp, "error_code"),
		"BROWSER_ACTION_FAILED",
	)
	errMsg := firstNonEmpty(
		mapString(data, "error_message"),
		mapString(data, "message"),
		mapString(resp, "error_message"),
		mapString(resp, "message"),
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
	if data != nil {
		var rawSteps []any
		if results, ok := data["results"].([]any); ok {
			rawSteps = results
		} else if steps, ok := data["steps"].([]any); ok {
			rawSteps = steps
		}
		for _, rawStep := range rawSteps {
			stepMap, ok := rawStep.(map[string]any)
			if !ok {
				continue
			}
			if sOK, hasOK := stepMap["ok"].(bool); hasOK && !sOK {
				stepFailed = true
				stepCode = firstNonEmpty(stepCode, mapString(stepMap, "error_code"))
				stepMsg = firstNonEmpty(stepMsg, mapString(stepMap, "error_message"), mapString(stepMap, "message"))
				break
			}
		}
	}
	if !topFailed && !dataFailed && !stepFailed {
		return false, "", ""
	}
	errCode := firstNonEmpty(
		mapString(data, "error_code"),
		stepCode,
		mapString(resp, "error_code"),
		"BROWSER_BATCH_FAILED",
	)
	errMsg := firstNonEmpty(
		mapString(data, "error_message"),
		stepMsg,
		mapString(data, "message"),
		mapString(resp, "error_message"),
		mapString(resp, "message"),
		"Browser batch failed.",
	)
	return true, errCode, errMsg
}

func renderBrowserFailureResult(rt *cliRuntime, resp map[string]any, errCode, errMsg string) error {
	out := make(map[string]any, len(resp)+3)
	for k, v := range resp {
		out[k] = v
	}
	out["ok"] = false
	out["error_code"] = errCode
	out["message"] = errMsg
	if rt.isJSON() {
		if err := rt.printer().WriteJSON(out); err != nil {
			return err
		}
	} else {
		pairs := [][2]string{
			{"OK", "false"},
			{"ERROR_CODE", errCode},
			{"MESSAGE", errMsg},
		}
		if tabID := firstNonEmpty(mapString(out, "browser_tab_id"), nestedMapString(out, "data", "browser_tab_id")); tabID != "" {
			pairs = append(pairs, [2]string{"BROWSER_TAB_ID", tabID})
		}
		if err := rt.printer().WriteKV(pairs); err != nil {
			return err
		}
	}
	return &ExitError{
		Code:     1,
		Err:      fmt.Errorf("%s: %s", errCode, errMsg),
		Reported: true,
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

func writeBrowserScreenshotOut(rt *cliRuntime, resp map[string]any, outPath, hint string) error {
	rawOutput := firstNonEmpty(
		nestedMapString(resp, "data", "output"),
		mapString(resp, "output"),
	)
	decoded, err := decodeScreenshotBase64(rawOutput)
	if err != nil {
		return rt.fail("INVALID_SCREENSHOT_DATA", err.Error(), hint, 1, nil)
	}
	encoded, format, err := encodeScreenshotForTargetPath(outPath, decoded)
	if err != nil {
		return rt.fail("INVALID_SCREENSHOT_DATA", err.Error(), hint, 1, nil)
	}
	savedPath, err := writeSafeScreenshotFile(outPath, encoded)
	if err != nil {
		return rt.fail("SCREENSHOT_WRITE_FAILED", err.Error(), hint, 1, nil)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(map[string]any{
			"ok":         true,
			"saved_path": savedPath,
			"bytes":      len(encoded),
			"format":     format,
		})
	}
	return rt.printer().WriteKV([][2]string{
		{"OK", "true"},
		{"SAVED_PATH", savedPath},
		{"BYTES", strconv.Itoa(len(encoded))},
		{"FORMAT", format},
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
		meta := strings.ToLower(trimmed[:idx])
		if !strings.Contains(meta, ";base64") {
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

func writeSafeScreenshotFile(path string, data []byte) (string, error) {
	if err := validateLocalFilePath(path); err != nil {
		return "", err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve output path: %w", err)
	}
	parentDir := filepath.Dir(absPath)
	if err := assertSafeParentDirs(parentDir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return "", fmt.Errorf("create output directory: %w", err)
	}
	if err := assertSafeParentDirs(parentDir); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(absPath); err == nil {
		if err := assertNotReparseOrSymlink(absPath, fi); err != nil {
			return "", err
		}
		if fi.IsDir() {
			return "", fmt.Errorf("output path is a directory: %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	tmpFile, err := os.CreateTemp(parentDir, ".ello-shot-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp screenshot file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("write screenshot bytes: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("close screenshot file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return "", fmt.Errorf("chmod screenshot file: %w", err)
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		return "", fmt.Errorf("commit screenshot file: %w", err)
	}
	cleanupTmp = false
	return absPath, nil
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

func newBrowserCloseCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID string
		force bool
	)
	cmd := &cobra.Command{
		Use:   "close",
		Short: "Close a managed browser tab",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser close --tab-id 'btab_...' [--force] --json"
			if strings.TrimSpace(tabID) == "" {
				return rt.failValidation("--tab-id is required.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserClose(cmd.Context(), &api.BrowserCloseRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Force:        force,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "closed")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().BoolVar(&force, "force", false, "Request forced close subject to server ownership policy")
	return cmd
}

func newBrowserHandoffResumeCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID                string
		action               string
		note                 string
		expectedControlEpoch int64
	)
	cmd := &cobra.Command{
		Use:   "handoff-resume",
		Short: "Resume a browser tab after human intervention completes or cancels",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser handoff-resume --tab-id 'btab_...' [--action completed|cancel] [--note '<note>'] [--expected-control-epoch <n>] --json"
			if strings.TrimSpace(tabID) == "" {
				return rt.failValidation("--tab-id is required.", hint)
			}
			if action != "completed" && action != "cancel" {
				return rt.failValidation(fmt.Sprintf("Invalid --action %q (allowed: completed, cancel).", action), hint)
			}
			req := &api.BrowserHandoffResumeRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Action:       action,
				Note:         note,
			}
			if cmd.Flags().Changed("expected-control-epoch") {
				if expectedControlEpoch < 0 {
					return rt.failValidation("--expected-control-epoch must be >= 0.", hint)
				}
				epoch := expectedControlEpoch
				req.ExpectedControlEpoch = &epoch
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserHandoffResume(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp == nil {
				resp = map[string]any{}
			}
			resp["ok"] = true
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "status", "action")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&action, "action", "completed", "Resume decision: completed|cancel")
	cmd.Flags().StringVar(&note, "note", "", "Optional handoff note")
	cmd.Flags().Int64Var(&expectedControlEpoch, "expected-control-epoch", 0, "Optional expected control_epoch guard for optimistic handoff resume")
	return cmd
}
