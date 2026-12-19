package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/transport"
)

type diagnosticCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func newTokenCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: "Print the local control-plane API Bearer token",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			const hint = "ello token [--data-dir <dir>] [--json|--text]"
			tok, tokPath, err := rt.readLocalToken()
			if err != nil {
				return rt.fail("TOKEN_UNAVAILABLE", err.Error(), hint, 1, nil)
			}
			p := rt.printer()
			if rt.isJSON() {
				return p.WriteJSON(map[string]any{
					"ok":    true,
					"token": tok,
					"path":  tokPath,
				})
			}
			return p.WriteLine(tok)
		},
	}
}

func newConfigCmd(rt *cliRuntime) *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "Validate CLI and control-plane endpoint configuration",
	}
	var ping bool
	checkCmd := &cobra.Command{
		Use:   "check",
		Short: "Validate endpoint safety, token presence, and optional server reachability",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runConfigCheck(cmd, rt, ping)
		},
	}
	checkCmd.Flags().BoolVar(&ping, "ping", false, "Probe control-plane /healthz reachability")
	cfgCmd.AddCommand(checkCmd)
	return cfgCmd
}

func runConfigCheck(cmd *cobra.Command, rt *cliRuntime, ping bool) error {
	const hint = "ello config check [--base-url <url>] [--internal-url <url>] [--data-dir <dir>] [--ping] [--json|--text]"
	baseURL := rt.controlPlaneURL(cmd)
	token := rt.resolvePublicToken(cmd)
	if err := transport.ValidateBaseURL(baseURL, token != "", false); err != nil {
		return rt.fail("INVALID_CONFIG", err.Error(), hint, 1, nil)
	}
	if err := validateConfigInternalBridge(cmd, rt); err != nil {
		return rt.fail("INVALID_CONFIG", err.Error(), hint, 1, nil)
	}
	dataDir := rt.dataDir()
	if _, err := assertSafeLocalDir(dataDir, false); err != nil {
		return rt.fail("INVALID_CONFIG", err.Error(), hint, 1, nil)
	}
	var (
		tokPath      string
		tokenPresent bool
	)
	if rt.hasBridgeConfig(cmd) && token == "" {
		creds, _ := rt.resolveBridgeCredentials(cmd)
		tokenPresent = creds.Token != ""
	} else {
		var tokErr error
		_, tokPath, tokErr = rt.readLocalToken()
		if tokErr != nil && !errors.Is(tokErr, os.ErrNotExist) {
			return rt.fail("INVALID_CONFIG", tokErr.Error(), hint, 1, nil)
		}
		tokenPresent = token != "" || tokErr == nil
	}

	result := map[string]any{
		"ok":             true,
		"base_url":       baseURL,
		"local_endpoint": transport.IsLocalEndpoint(baseURL),
		"data_dir":       dataDir,
		"token_path":     tokPath,
		"token_present":  tokenPresent,
	}
	if ping {
		client, err := rt.publicClient(cmd, hint)
		if err != nil {
			return err
		}
		hz, err := client.Healthz(cmd.Context())
		if err != nil {
			return rt.failAPI(err, hint)
		}
		result["server_reachable"] = hz.OK
		result["server_version"] = hz.Version
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(result)
	}
	rows := [][2]string{
		{"BASE_URL", baseURL},
		{"DATA_DIR", dataDir},
		{"TOKEN_PRESENT", fmt.Sprintf("%t", tokenPresent)},
	}
	if ver, ok := result["server_version"].(string); ok && ver != "" {
		rows = append(rows, [2]string{"SERVER_VERSION", ver})
	}
	return rt.printer().WriteKV(rows)
}

func validateConfigInternalBridge(cmd *cobra.Command, rt *cliRuntime) error {
	intURL := rt.resolveBridgeURL(cmd)
	if intURL == "" {
		if authPath := strings.TrimSpace(os.Getenv("ELLO_RUN_AUTH_FILE")); authPath != "" {
			loaded, err := loadRunAuthFile(authPath)
			if err != nil {
				return err
			}
			intURL = firstNonEmpty(loaded.InternalURL, loaded.BridgeURL)
		}
	}
	if intURL == "" {
		return nil
	}
	return transport.ValidateBaseURL(intURL, true, true)
}

func newDoctorCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Run local CLI, credential, endpoint, and toolchain diagnostics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDoctor(cmd, rt)
		},
	}
}

func runDoctor(cmd *cobra.Command, rt *cliRuntime) error {
	checks := collectDoctorChecks(cmd.Context(), cmd, rt)
	allOK := true
	for _, c := range checks {
		if !c.OK {
			allOK = false
			break
		}
	}
	if rt.isJSON() {
		if err := rt.printer().WriteJSON(map[string]any{
			"ok":     allOK,
			"checks": checks,
		}); err != nil {
			return err
		}
	} else {
		rows := make([][]string, 0, len(checks))
		for _, c := range checks {
			status := "OK"
			if !c.OK {
				status = "FAIL"
			}
			rows = append(rows, []string{status, c.Name, c.Detail})
		}
		if err := rt.printer().WriteTable([]string{"STATUS", "CHECK", "DETAIL"}, rows); err != nil {
			return err
		}
	}
	if !allOK {
		return &ExitError{Code: 1, Err: fmt.Errorf("doctor checks failed"), Reported: true}
	}
	return nil
}

func collectDoctorChecks(ctx context.Context, cmd *cobra.Command, rt *cliRuntime) []diagnosticCheck {
	checks := make([]diagnosticCheck, 0, 6)
	checks = append(checks, checkDataDirStatus(rt.dataDir()))

	baseURL := rt.controlPlaneURL(cmd)
	token := rt.resolvePublicToken(cmd)
	if err := transport.ValidateBaseURL(baseURL, token != "", false); err != nil {
		checks = append(checks, diagnosticCheck{Name: "endpoint", OK: false, Detail: err.Error()})
	} else {
		checks = append(checks, diagnosticCheck{Name: "endpoint", OK: true, Detail: baseURL})
	}

	if rt.hasBridgeConfig(cmd) && token == "" {
		checks = append(checks, diagnosticCheck{
			Name:   "token",
			OK:     true,
			Detail: "bridge_run_token (scoped agent run)",
		})
	} else {
		checks = append(checks, checkLocalTokenStatus(rt))
	}
	checks = append(checks, checkServerHealth(ctx, baseURL))
	checks = append(checks, checkInternalBridgeEnv(cmd, rt))

	gitPath, err := exec.LookPath("git")
	if err != nil {
		checks = append(checks, diagnosticCheck{Name: "git", OK: false, Detail: "git not found in PATH"})
	} else {
		checks = append(checks, diagnosticCheck{Name: "git", OK: true, Detail: gitPath})
	}
	return checks
}

func checkDataDirStatus(dataDir string) diagnosticCheck {
	absDir, err := assertSafeLocalDir(dataDir, true)
	if err != nil {
		return diagnosticCheck{Name: "data_dir", OK: false, Detail: err.Error()}
	}
	return diagnosticCheck{Name: "data_dir", OK: true, Detail: absDir}
}

func checkLocalTokenStatus(rt *cliRuntime) diagnosticCheck {
	tokPath, err := rt.resolveTokenPath()
	if err != nil {
		return diagnosticCheck{Name: "token", OK: false, Detail: err.Error()}
	}
	if err := validateLocalFilePath(tokPath); err != nil {
		return diagnosticCheck{Name: "token", OK: false, Detail: err.Error()}
	}
	absTok, err := filepath.Abs(tokPath)
	if err != nil {
		return diagnosticCheck{Name: "token", OK: false, Detail: err.Error()}
	}
	if err := assertSafeParentDirs(filepath.Dir(absTok)); err != nil {
		return diagnosticCheck{Name: "token", OK: false, Detail: err.Error()}
	}
	fi, err := os.Lstat(absTok)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return diagnosticCheck{Name: "token", OK: true, Detail: "not created yet (" + absTok + ")"}
		}
		return diagnosticCheck{Name: "token", OK: false, Detail: err.Error()}
	}
	if err := assertNotReparseOrSymlink(absTok, fi); err != nil {
		return diagnosticCheck{Name: "token", OK: false, Detail: err.Error()}
	}
	if !fi.Mode().IsRegular() {
		return diagnosticCheck{Name: "token", OK: false, Detail: "path is not a regular file: " + absTok}
	}
	ok, detail := checkTokenPermissions(fi)
	return diagnosticCheck{Name: "token", OK: ok, Detail: detail + " (" + absTok + ")"}
}

func checkServerHealth(ctx context.Context, baseURL string) diagnosticCheck {
	tr, err := transport.NewClient(transport.Config{BaseURL: baseURL})
	if err != nil {
		return diagnosticCheck{Name: "server", OK: false, Detail: err.Error()}
	}
	hz, err := api.NewClient(tr).Healthz(ctx)
	if err != nil {
		return diagnosticCheck{Name: "server", OK: false, Detail: "unreachable: " + err.Error()}
	}
	return diagnosticCheck{Name: "server", OK: hz.OK, Detail: fmt.Sprintf("version=%s", hz.Version)}
}

func checkInternalBridgeEnv(cmd *cobra.Command, rt *cliRuntime) diagnosticCheck {
	creds, err := rt.resolveBridgeCredentials(cmd)
	if err != nil {
		return diagnosticCheck{Name: "internal_bridge", OK: false, Detail: err.Error()}
	}
	if creds.URL == "" {
		return diagnosticCheck{Name: "internal_bridge", OK: true, Detail: "not configured in current shell"}
	}
	if err := transport.ValidateBaseURL(creds.URL, true, true); err != nil {
		return diagnosticCheck{Name: "internal_bridge", OK: false, Detail: err.Error()}
	}
	if creds.Token == "" {
		return diagnosticCheck{Name: "internal_bridge", OK: false, Detail: "missing ELLO_RUN_TOKEN for " + creds.URL}
	}
	return diagnosticCheck{Name: "internal_bridge", OK: true, Detail: creds.URL}
}

func newDevicesCmd(rt *cliRuntime) *cobra.Command {
	devicesCmd := &cobra.Command{
		Use:   "devices",
		Short: "Inspect and revoke paired devices via the control-plane API",
	}

	var includeRevoked bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List paired devices from the running control-plane API",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello devices list [--all] [--json|--text] (for offline SQLite use 'ello-server devices list --offline')"
			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.ListDevices(cmd.Context(), &api.ListDevicesRequest{
				IncludeRevoked: includeRevoked,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			rows := make([][]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				status := "offline"
				if item.RevokedAt != "" {
					status = "revoked"
				} else if item.Online {
					status = "online"
				}
				rows = append(rows, []string{item.Id, item.Role, item.Platform, status, item.Name, item.HostId})
			}
			return rt.printer().WriteTable([]string{"ID", "ROLE", "PLATFORM", "STATUS", "NAME", "HOST"}, rows)
		},
	}
	listCmd.Flags().BoolVar(&includeRevoked, "all", false, "Include revoked devices")
	listCmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked devices")

	revokeCmd := &cobra.Command{
		Use:   "revoke <device_id>",
		Short: "Revoke a paired device via the running control-plane API",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello devices revoke <device_id> [--json|--text] (for offline SQLite use 'ello-server devices revoke --offline <device_id>')"
			deviceID := strings.TrimSpace(args[0])
			if deviceID == "" {
				return rt.failValidation("device_id must not be empty.", hint)
			}
			client, err := rt.publicClient(cmd, hint)
			if err != nil {
				return err
			}
			if _, err := client.RevokeDevice(cmd.Context(), &api.RevokeDeviceRequest{DeviceId: deviceID}); err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(map[string]any{
					"ok":        true,
					"mode":      "live_api",
					"device_id": deviceID,
					"revoked":   true,
				})
			}
			return rt.printer().WriteLine(fmt.Sprintf("Revoked device %s (live_api)", deviceID))
		},
	}

	devicesCmd.AddCommand(listCmd, revokeCmd)
	return devicesCmd
}
