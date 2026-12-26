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
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

type diagnosticCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type doctorCredentialsReport struct {
	Source    string `json:"source"`
	Present   bool   `json:"present"`
	TokenPath string `json:"token_path,omitempty"`
	Boundary  string `json:"boundary"`
}

type doctorServerReport struct {
	Checked   bool   `json:"checked"`
	Reachable bool   `json:"reachable"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

type doctorReport struct {
	OK            bool                    `json:"ok"`
	Mode          string                  `json:"mode"`
	DataDir       string                  `json:"data_dir"`
	BaseURL       string                  `json:"base_url"`
	LocalEndpoint bool                    `json:"local_endpoint"`
	Discovery     discoveryInfo           `json:"discovery"`
	Credentials   doctorCredentialsReport `json:"credentials"`
	Server        doctorServerReport      `json:"server"`
	Checks        []diagnosticCheck       `json:"checks"`
}

func newTokenCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: "Print local host control-plane Bearer token (host-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello token [--data-dir <dir>]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello token", hint)
			}
			tok, tokPath, err := rt.readLocalToken()
			if err != nil {
				return rt.failAuth(
					"TOKEN_UNAVAILABLE",
					err.Error(),
					fmt.Sprintf("Start ello-server first to generate api.token, or pass --data-dir. Usage: %s", hint),
					map[string]any{"token_path": tokPath},
				)
			}
			return rt.writeResult(cmd, map[string]any{
				"ok":    true,
				"token": tok,
				"path":  tokPath,
			})
		},
	}
}

func newDoctorCmd(rt *cliRuntime) *cobra.Command {
	var ping bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Validate data dir, server discovery, credentials, and connectivity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDoctor(cmd, rt, ping)
		},
	}
	cmd.Flags().BoolVar(&ping, "ping", false, "Probe control-plane /healthz reachability")
	return cmd
}

func runDoctor(cmd *cobra.Command, rt *cliRuntime, ping bool) error {
	report := collectDoctorReport(cmd.Context(), cmd, rt, ping)
	if err := rt.writeResult(cmd, report); err != nil {
		return err
	}
	if !report.OK {
		return &ExitError{Code: output.ExitRuntime, Err: errors.New("doctor checks failed"), Reported: true}
	}
	return nil
}

func collectDoctorReport(ctx context.Context, cmd *cobra.Command, rt *cliRuntime, ping bool) doctorReport {
	dataDir := rt.dataDir()
	baseURL := rt.controlPlaneURL(cmd)
	explicitToken := rt.resolvePublicToken(cmd)
	inAgentRun := rt.isAgentRunEnv(cmd)

	mode := "host"
	if inAgentRun {
		mode = "agent_run"
	}

	checks := make([]diagnosticCheck, 0, 6)
	dataCheck := checkDataDirStatus(dataDir)
	checks = append(checks, dataCheck)

	endpointCheck := diagnosticCheck{Name: "endpoint", OK: true, Detail: baseURL}
	if err := transport.ValidateBaseURL(baseURL, (!inAgentRun && explicitToken != "") || inAgentRun, inAgentRun); err != nil {
		endpointCheck.OK = false
		endpointCheck.Detail = err.Error()
	}
	if internalURL := rt.resolveBridgeURL(cmd); internalURL != "" {
		if err := transport.ValidateBaseURL(internalURL, true, true); err != nil {
			endpointCheck.OK = false
			endpointCheck.Detail = fmt.Sprintf("invalid internal url %q: %v", internalURL, err)
		} else if inAgentRun && !rt.hasExplicitControlPlaneURL(cmd) {
			baseURL = internalURL
			endpointCheck.Detail = baseURL
		}
	}
	checks = append(checks, endpointCheck)

	disc := rt.inspectLiveServerDiscovery()
	discCheck := buildDiscoveryCheck(disc)
	checks = append(checks, discCheck)

	credsReport, credCheck := evaluateDoctorCredentials(cmd, rt, baseURL, explicitToken, inAgentRun)
	checks = append(checks, credCheck)

	srvReport := doctorServerReport{Checked: false}
	if ping {
		srvReport, checks = probeDoctorServerHealth(ctx, baseURL, checks)
	}

	allOK := true
	for _, c := range checks {
		if !c.OK {
			allOK = false
			break
		}
	}

	// Report git availability as an advisory check without failing control-plane
	// health in minimal PATH environments.
	if gitPath, err := exec.LookPath("git"); err != nil {
		checks = append(checks, diagnosticCheck{Name: "git", OK: false, Detail: "git not found in PATH (advisory)"})
	} else {
		checks = append(checks, diagnosticCheck{Name: "git", OK: true, Detail: gitPath})
	}
	return doctorReport{
		OK:            allOK,
		Mode:          mode,
		DataDir:       dataDir,
		BaseURL:       baseURL,
		LocalEndpoint: transport.IsLocalEndpoint(baseURL),
		Discovery:     disc,
		Credentials:   credsReport,
		Server:        srvReport,
		Checks:        checks,
	}
}

func buildDiscoveryCheck(disc discoveryInfo) diagnosticCheck {
	if disc.Error != "" {
		return diagnosticCheck{Name: "discovery", OK: false, Detail: disc.Error}
	}
	if !disc.Found {
		return diagnosticCheck{Name: "discovery", OK: true, Detail: "server.json not present (" + disc.Path + ")"}
	}
	if disc.Alive {
		return diagnosticCheck{Name: "discovery", OK: true, Detail: fmt.Sprintf("live pid=%d url=%s", disc.PID, disc.URL)}
	}
	return diagnosticCheck{Name: "discovery", OK: true, Detail: fmt.Sprintf("stale server.json pid=%d (process not running)", disc.PID)}
}

func evaluateDoctorCredentials(cmd *cobra.Command, rt *cliRuntime, baseURL, explicitToken string, inAgentRun bool) (doctorCredentialsReport, diagnosticCheck) {
	if inAgentRun {
		creds, err := rt.resolveBridgeCredentials(cmd)
		if err != nil {
			return doctorCredentialsReport{
				Source:   "agent_run_token",
				Present:  false,
				Boundary: "scoped_agent_run_fail_closed",
			}, diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}
		}
		if creds.Token == "" {
			return doctorCredentialsReport{
				Source:   "agent_run_token",
				Present:  false,
				Boundary: "scoped_agent_run_fail_closed",
			}, diagnosticCheck{Name: "credentials", OK: false, Detail: "agent run env detected without ELLO_RUN_TOKEN (fail-closed; will not read host api.token)"}
		}
		if creds.URL != "" {
			if err := transport.ValidateBaseURL(creds.URL, true, true); err != nil {
				return doctorCredentialsReport{
					Source:   "agent_run_token",
					Present:  true,
					Boundary: "scoped_agent_run_fail_closed",
				}, diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}
			}
		}
		return doctorCredentialsReport{
			Source:   "agent_run_token",
			Present:  true,
			Boundary: "scoped_agent_run_fail_closed",
		}, diagnosticCheck{Name: "credentials", OK: true, Detail: "scoped agent run token present (fail-closed)"}
	}

	if explicitToken != "" {
		if isAgentRunToken(explicitToken) {
			return doctorCredentialsReport{
				Source:   "explicit_token",
				Present:  true,
				Boundary: "host_token_required",
			}, diagnosticCheck{Name: "credentials", OK: false, Detail: "scoped agent run token (ert_*) cannot be used as a host bearer token"}
		}
		return doctorCredentialsReport{
			Source:   "explicit_token",
			Present:  true,
			Boundary: "same_os_uid_local_trust",
		}, diagnosticCheck{Name: "credentials", OK: true, Detail: "explicit bearer token provided"}
	}

	if !transport.IsLocalEndpoint(baseURL) {
		return doctorCredentialsReport{
			Source:   "none",
			Present:  false,
			Boundary: "remote_explicit_token_required",
		}, diagnosticCheck{
			Name:   "credentials",
			OK:     false,
			Detail: fmt.Sprintf("remote endpoint %s requires explicit --token or ELLO_API_TOKEN (local api.token is only used for loopback/UDS endpoints)", baseURL),
		}
	}

	tokCheck, tokPath, present := checkLocalTokenStatus(rt)
	source := "none"
	if present {
		source = "local_api_token"
	}
	return doctorCredentialsReport{
		Source:    source,
		Present:   present,
		TokenPath: tokPath,
		Boundary:  "same_os_uid_local_trust",
	}, tokCheck
}

func probeDoctorServerHealth(ctx context.Context, baseURL string, checks []diagnosticCheck) (doctorServerReport, []diagnosticCheck) {
	srvReport := doctorServerReport{Checked: true}
	tr, err := transport.NewClient(transport.Config{BaseURL: baseURL})
	if err != nil {
		srvReport.Error = err.Error()
		checks = append(checks, diagnosticCheck{Name: "server", OK: false, Detail: err.Error()})
		return srvReport, checks
	}
	hz, err := api.NewClient(tr).Healthz(ctx)
	if err != nil {
		srvReport.Error = err.Error()
		checks = append(checks, diagnosticCheck{Name: "server", OK: false, Detail: "unreachable: " + err.Error()})
		return srvReport, checks
	}
	srvReport.Reachable = hz.OK
	srvReport.Version = hz.Version
	checks = append(checks, diagnosticCheck{Name: "server", OK: hz.OK, Detail: fmt.Sprintf("version=%s", hz.Version)})
	return srvReport, checks
}

func checkDataDirStatus(dataDir string) diagnosticCheck {
	absDir, err := assertSafeLocalDir(dataDir, false)
	if err != nil {
		return diagnosticCheck{Name: "data_dir", OK: false, Detail: err.Error()}
	}
	return diagnosticCheck{Name: "data_dir", OK: true, Detail: absDir}
}

func checkLocalTokenStatus(rt *cliRuntime) (diagnosticCheck, string, bool) {
	tokPath, err := rt.resolveTokenPath()
	if err != nil {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, "", false
	}
	if err := validateLocalFilePath(tokPath); err != nil {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, tokPath, false
	}
	absTok, err := filepath.Abs(tokPath)
	if err != nil {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, tokPath, false
	}
	if err := assertSafeParentDirs(filepath.Dir(absTok)); err != nil {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, absTok, false
	}
	fi, err := os.Lstat(absTok)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return diagnosticCheck{Name: "credentials", OK: true, Detail: "api.token not created yet (" + absTok + ")"}, absTok, false
		}
		return diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, absTok, false
	}
	if err := assertNotReparseOrSymlink(absTok, fi); err != nil {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, absTok, false
	}
	if !fi.Mode().IsRegular() {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: "path is not a regular file: " + absTok}, absTok, false
	}
	raw, readErr := readSafeRegularFile(absTok, maxLocalFileBytes)
	if readErr != nil {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: readErr.Error()}, absTok, false
	}
	if strings.TrimSpace(string(raw)) == "" {
		return diagnosticCheck{Name: "credentials", OK: false, Detail: "api.token file is empty: " + absTok}, absTok, false
	}
	ok, detail := checkTokenPermissions(fi)
	return diagnosticCheck{Name: "credentials", OK: ok, Detail: detail + " (" + absTok + ")"}, absTok, true
}

func newDevicesCmd(rt *cliRuntime) *cobra.Command {
	devicesCmd := &cobra.Command{
		Use:   "devices",
		Short: "Inspect and revoke paired devices (host-only)",
	}

	var includeRevoked bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List paired devices",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello devices list [--all] [--fields <cols>]"
			client, err := rt.requireHostV1Client(cmd, "ello devices list", hint)
			if err != nil {
				return err
			}
			resp, err := client.ListDevices(cmd.Context(), &api.ListDevicesRequest{
				IncludeRevoked: includeRevoked,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Items == nil {
				resp.Items = []api.DeviceView{}
			}
			return rt.writeResult(cmd, resp)
		},
	}
	listCmd.Flags().BoolVar(&includeRevoked, "all", false, "Include revoked devices")
	listCmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked devices")

	revokeCmd := &cobra.Command{
		Use:   "revoke <device_id>",
		Short: "Revoke a paired device",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello devices revoke <device_id> [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello devices revoke", hint)
			}
			deviceID := strings.TrimSpace(args[0])
			if err := validateResourceID(deviceID, "device_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "DELETE", "/v1/devices/"+deviceID, nil, nil, nil)
			}
			client, err := rt.requireHostV1Client(cmd, "ello devices revoke", hint)
			if err != nil {
				return err
			}
			if _, err := client.RevokeDevice(cmd.Context(), &api.RevokeDeviceRequest{DeviceId: deviceID}); err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, map[string]any{
				"ok":        true,
				"mode":      "live_api",
				"device_id": deviceID,
				"revoked":   true,
			})
		},
	}

	devicesCmd.AddCommand(listCmd, revokeCmd)
	return devicesCmd
}
