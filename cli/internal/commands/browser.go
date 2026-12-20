package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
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
				return rt.printer().WriteJSON(resp)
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
		Short: "Capture a DOM/accessibility snapshot of a browser tab",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser snapshot --tab-id 'btab_...' [--delta=true|false] [--selector '<css>'] --json"
			if strings.TrimSpace(tabID) == "" {
				return rt.failValidation("--tab-id is required.", hint)
			}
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
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "url", "title")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().BoolVar(&delta, "delta", true, "Emit incremental delta snapshot")
	cmd.Flags().BoolVar(&interactiveOnly, "interactive-only", true, "Include interactive element references only")
	cmd.Flags().BoolVar(&compact, "compact", true, "Collapse empty container nodes")
	cmd.Flags().StringVar(&selector, "selector", "", "Optional CSS selector scope")
	return cmd
}

func newBrowserActionCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID     string
		action    string
		targetURL string
		ref       string
		selector  string
		value     string
		secretRef string
		key       string
		expectURL string
		timeoutMS int
	)
	cmd := &cobra.Command{
		Use:   "action",
		Short: "Execute a single controlled browser action",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser action --tab-id 'btab_...' --action click|fill|goto|... [--ref '@e1'] [--selector '<css>'] [--value '<text>'] --json"
			if strings.TrimSpace(tabID) == "" {
				return rt.failValidation("--tab-id is required.", hint)
			}
			if strings.TrimSpace(action) == "" {
				return rt.failValidation("--action is required.", hint)
			}
			if timeoutMS < 100 || timeoutMS > 120000 {
				return rt.failValidation("--timeout-ms must be between 100 and 120000.", hint)
			}
			req := &api.BrowserActionRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Action:       strings.TrimSpace(action),
				URL:          strings.TrimSpace(targetURL),
				Ref:          strings.TrimSpace(ref),
				Selector:     selector,
				Key:          key,
				ExpectURL:    strings.TrimSpace(expectURL),
				TimeoutMS:    timeoutMS,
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
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "action", "status", "url")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&action, "action", "", "Browser action: goto|click|fill|type|press|scroll|...")
	cmd.Flags().StringVar(&targetURL, "url", "", "Navigation URL for goto")
	cmd.Flags().StringVar(&ref, "ref", "", "Snapshot element ref (e.g. @e1)")
	cmd.Flags().StringVar(&selector, "selector", "", "CSS selector")
	cmd.Flags().StringVar(&value, "value", "", "Text value for fill/type")
	cmd.Flags().StringVar(&secretRef, "secret-ref", "", "Credential handle for fill/type")
	cmd.Flags().StringVar(&key, "key", "", "Key name for press action")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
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
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "completed_steps")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&stepsJSON, "steps-json", "", "JSON array of browser action step objects")
	cmd.Flags().BoolVar(&bail, "bail", true, "Abort remaining steps on first failure")
	cmd.Flags().StringVar(&expectURL, "expect-url", "", "Expected current URL guard")
	return cmd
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
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "closed")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().BoolVar(&force, "force", false, "Request forced close subject to server ownership policy")
	return cmd
}

func newBrowserHandoffResumeCmd(rt *cliRuntime) *cobra.Command {
	var (
		tabID  string
		action string
		note   string
	)
	cmd := &cobra.Command{
		Use:   "handoff-resume",
		Short: "Resume a browser tab after human intervention completes or cancels",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser handoff-resume --tab-id 'btab_...' [--action completed|cancel] [--note '<note>'] --json"
			if strings.TrimSpace(tabID) == "" {
				return rt.failValidation("--tab-id is required.", hint)
			}
			if action != "completed" && action != "cancel" {
				return rt.failValidation(fmt.Sprintf("Invalid --action %q (allowed: completed, cancel).", action), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserHandoffResume(cmd.Context(), &api.BrowserHandoffResumeRequest{
				BrowserTabID: strings.TrimSpace(tabID),
				Action:       action,
				Note:         note,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "status", "action")
		},
	}
	cmd.Flags().StringVar(&tabID, "tab-id", "", "Unified browser tab ID (btab_...)")
	cmd.Flags().StringVar(&action, "action", "completed", "Resume decision: completed|cancel")
	cmd.Flags().StringVar(&note, "note", "", "Optional handoff note")
	return cmd
}
