package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newBrowserCmd(rt *cliRuntime) *cobra.Command {
	browserCmd := &cobra.Command{
		Use:   "browser",
		Short: "Control managed browser tabs, snapshots, actions, and handoffs",
	}
	browserCmd.AddCommand(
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
		Use:   "open",
		Short: "Open a new controlled browser tab",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello browser open --profile-id '<pid>' --url 'https://...' [--title '<title>'] --json"
			if strings.TrimSpace(profileID) == "" {
				return rt.failValidation("--profile-id is required.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.BrowserOpen(cmd.Context(), &api.BrowserOpenRequest{
				ProfileID:      strings.TrimSpace(profileID),
				URL:            strings.TrimSpace(targetURL),
				Title:          title,
				IsPinned:       pinned,
				ComputerTarget: strings.TrimSpace(computerTarget),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "browser_tab_id", "url", "title")
		},
	}
	cmd.Flags().StringVar(&profileID, "profile-id", "", "Browser profile ID")
	cmd.Flags().StringVar(&targetURL, "url", "about:blank", "Initial URL to open")
	cmd.Flags().StringVar(&title, "title", "", "Optional tab title")
	cmd.Flags().BoolVar(&pinned, "pinned", false, "Pin the opened tab")
	cmd.Flags().StringVar(&computerTarget, "computer-target", "", "Optional target host policy")
	return cmd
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
		tabID      string
		action     string
		targetURL  string
		ref        string
		selector   string
		value      string
		secretRef  string
		key        string
		expectURL  string
		timeoutMS  int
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
			client, _, err := rt.bridgeClient(cmd, hint)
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
			client, _, err := rt.bridgeClient(cmd, hint)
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
