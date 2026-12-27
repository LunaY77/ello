package system

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// DiagnosticCheck records one individual health check in DoctorReport.
type DiagnosticCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Status string `json:"status,omitempty"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// DoctorCredentialsReport summarizes credential discovery and trust boundary state.
type DoctorCredentialsReport struct {
	Source    string `json:"source"`
	Present   bool   `json:"present"`
	TokenPath string `json:"token_path,omitempty"`
	Boundary  string `json:"boundary"`
}

// DoctorServerReport captures optional /healthz probe results in DoctorReport.
type DoctorServerReport struct {
	Checked   bool   `json:"checked"`
	Reachable bool   `json:"reachable"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

// DoctorReport is the structured JSON payload emitted by `ello doctor`.
type DoctorReport struct {
	OK            bool                    `json:"ok"`
	Mode          string                  `json:"mode"`
	DataDir       string                  `json:"data_dir"`
	BaseURL       string                  `json:"base_url"`
	LocalEndpoint bool                    `json:"local_endpoint"`
	Discovery     clictx.DiscoveryInfo    `json:"discovery"`
	Credentials   DoctorCredentialsReport `json:"credentials"`
	Server        DoctorServerReport      `json:"server"`
	LogHealth     DoctorLogHealthReport   `json:"log_health"`
	Checks        []DiagnosticCheck       `json:"checks"`
}

func newVersionCmd(rt *clictx.Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print CLI version metadata",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return rt.WriteResult(cmd, map[string]any{
				"ok":         true,
				"binary":     "ello",
				"version":    rt.Version(),
				"commit":     rt.Commit(),
				"build_time": rt.BuildTime(),
				"os":         runtime.GOOS,
				"arch":       runtime.GOARCH,
			})
		},
	}
}

func newWhoAmICmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello whoami [--fields <cols>]"
	return &cobra.Command{
		Use:   "whoami",
		Short: "Inspect caller identity, scopes, and active session",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWhoAmIAlias(cmd.Context(), &api.GetWhoAmIRequest{})
			if err != nil {
				return clictx.APIErr(err)
			}
			if resp.Scopes == nil {
				resp.Scopes = []string{}
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
}

func newTokenCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello token [--data-dir <dir>]"
	return &cobra.Command{
		Use:   "token",
		Short: "Print local host control-plane Bearer token (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello token")
			}
			tok, tokPath, err := rt.ReadLocalToken()
			if err != nil {
				return clictx.AuthErr(
					output.CodeAuthUnauthenticated,
					err.Error(),
					fmt.Sprintf("Start ello-server first to generate api.token, or pass --data-dir. Usage: %s", hint),
					map[string]any{"reason": "token_unavailable", "token_path": tokPath},
				)
			}
			return rt.WriteResult(cmd, map[string]any{
				"ok":    true,
				"token": tok,
				"path":  tokPath,
			})
		}),
	}
}

func newDoctorCmd(rt *clictx.Runtime) *cobra.Command {
	var ping bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Validate data dir, server discovery, credentials, and connectivity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			report := collectDoctorReport(cmd.Context(), cmd, rt, ping)
			if err := rt.WriteResult(cmd, report); err != nil {
				return err
			}
			if !report.OK {
				return &clictx.ExitError{Code: output.ExitRuntime, Err: errors.New("doctor checks failed"), Reported: true}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&ping, "ping", false, "Probe control-plane /healthz reachability")
	return cmd
}

func collectDoctorReport(ctx context.Context, cmd *cobra.Command, rt *clictx.Runtime, ping bool) DoctorReport {
	dataDir := rt.DataDir()
	baseURL := rt.ControlPlaneURL(cmd)
	explicitToken := rt.ResolvePublicToken(cmd)
	inAgentRun := rt.IsAgentRunEnv(cmd)

	mode := "host"
	if inAgentRun {
		mode = "agent_run"
	}

	checks := make([]DiagnosticCheck, 0, 7)
	checks = append(checks, checkDataDirStatus(dataDir))

	endpointCheck := DiagnosticCheck{Name: "endpoint", OK: true, Detail: baseURL}
	if err := transport.ValidateBaseURL(baseURL, (!inAgentRun && explicitToken != "") || inAgentRun, inAgentRun); err != nil {
		endpointCheck.OK = false
		endpointCheck.Detail = err.Error()
	}
	checks = append(checks, endpointCheck)

	disc := rt.InspectLiveServerDiscovery()
	checks = append(checks, buildDiscoveryCheck(disc))

	credsReport, credCheck := evaluateDoctorCredentials(cmd, rt, baseURL, explicitToken, inAgentRun)
	checks = append(checks, credCheck)

	logHealthReport, logHealthCheck := evaluateDoctorLogHealth(dataDir, rt.IsHostRestricted(cmd), time.Now().UTC())
	checks = append(checks, logHealthCheck)

	srvReport := DoctorServerReport{Checked: false}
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
		checks = append(checks, DiagnosticCheck{Name: "git", OK: false, Detail: "git not found in PATH (advisory)"})
	} else {
		checks = append(checks, DiagnosticCheck{Name: "git", OK: true, Detail: gitPath})
	}
	return DoctorReport{
		OK:            allOK,
		Mode:          mode,
		DataDir:       dataDir,
		BaseURL:       baseURL,
		LocalEndpoint: transport.IsLocalEndpoint(baseURL),
		Discovery:     disc,
		Credentials:   credsReport,
		Server:        srvReport,
		LogHealth:     logHealthReport,
		Checks:        checks,
	}
}

func buildDiscoveryCheck(disc clictx.DiscoveryInfo) DiagnosticCheck {
	if disc.Error != "" {
		return DiagnosticCheck{Name: "discovery", OK: false, Detail: disc.Error}
	}
	if !disc.Found {
		return DiagnosticCheck{Name: "discovery", OK: true, Detail: "server.json not present (" + disc.Path + ")"}
	}
	if disc.Alive {
		return DiagnosticCheck{Name: "discovery", OK: true, Detail: fmt.Sprintf("live pid=%d url=%s", disc.PID, disc.URL)}
	}
	return DiagnosticCheck{Name: "discovery", OK: true, Detail: fmt.Sprintf("stale server.json pid=%d (process not running)", disc.PID)}
}

func evaluateDoctorCredentials(cmd *cobra.Command, rt *clictx.Runtime, baseURL, explicitToken string, inAgentRun bool) (DoctorCredentialsReport, DiagnosticCheck) {
	if inAgentRun {
		creds, err := rt.ResolveAgentCredentials(cmd)
		if err != nil {
			return DoctorCredentialsReport{
				Source:   "agent_run_token",
				Present:  false,
				Boundary: "scoped_agent_run_fail_closed",
			}, DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}
		}
		if creds.Token == "" {
			return DoctorCredentialsReport{
				Source:   "agent_run_token",
				Present:  false,
				Boundary: "scoped_agent_run_fail_closed",
			}, DiagnosticCheck{Name: "credentials", OK: false, Detail: "agent run env detected without ELLO_RUN_TOKEN (fail-closed; will not read host api.token)"}
		}
		if creds.URL != "" {
			if err := transport.ValidateBaseURL(creds.URL, true, true); err != nil {
				return DoctorCredentialsReport{
					Source:   "agent_run_token",
					Present:  true,
					Boundary: "scoped_agent_run_fail_closed",
				}, DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}
			}
		}
		return DoctorCredentialsReport{
			Source:   "agent_run_token",
			Present:  true,
			Boundary: "scoped_agent_run_fail_closed",
		}, DiagnosticCheck{Name: "credentials", OK: true, Detail: "scoped agent run token present (fail-closed)"}
	}

	if explicitToken != "" {
		if clictx.IsAgentRunToken(explicitToken) {
			return DoctorCredentialsReport{
				Source:   "explicit_token",
				Present:  true,
				Boundary: "host_token_required",
			}, DiagnosticCheck{Name: "credentials", OK: false, Detail: "scoped agent run token (ert_*) cannot be used as a host bearer token"}
		}
		return DoctorCredentialsReport{
			Source:   "explicit_token",
			Present:  true,
			Boundary: "same_os_uid_local_trust",
		}, DiagnosticCheck{Name: "credentials", OK: true, Detail: "explicit bearer token provided"}
	}

	if !transport.IsLocalEndpoint(baseURL) {
		return DoctorCredentialsReport{
			Source:   "none",
			Present:  false,
			Boundary: "remote_explicit_token_required",
		}, DiagnosticCheck{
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
	return DoctorCredentialsReport{
		Source:    source,
		Present:   present,
		TokenPath: tokPath,
		Boundary:  "same_os_uid_local_trust",
	}, tokCheck
}

func probeDoctorServerHealth(ctx context.Context, baseURL string, checks []DiagnosticCheck) (DoctorServerReport, []DiagnosticCheck) {
	srvReport := DoctorServerReport{Checked: true}
	tr, err := transport.NewClient(transport.Config{BaseURL: baseURL})
	if err != nil {
		srvReport.Error = err.Error()
		checks = append(checks, DiagnosticCheck{Name: "server", OK: false, Detail: err.Error()})
		return srvReport, checks
	}
	hz, err := api.NewClient(tr).Healthz(ctx)
	if err != nil {
		srvReport.Error = err.Error()
		checks = append(checks, DiagnosticCheck{Name: "server", OK: false, Detail: "unreachable: " + err.Error()})
		return srvReport, checks
	}
	srvReport.Reachable = hz.OK
	srvReport.Version = hz.Version
	checks = append(checks, DiagnosticCheck{Name: "server", OK: hz.OK, Detail: fmt.Sprintf("version=%s", hz.Version)})
	return srvReport, checks
}

func checkDataDirStatus(dataDir string) DiagnosticCheck {
	absDir, err := clictx.AssertSafeLocalDir(dataDir, false)
	if err != nil {
		return DiagnosticCheck{Name: "data_dir", OK: false, Detail: err.Error()}
	}
	return DiagnosticCheck{Name: "data_dir", OK: true, Detail: absDir}
}

func checkLocalTokenStatus(rt *clictx.Runtime) (DiagnosticCheck, string, bool) {
	tokPath, err := rt.ResolveTokenPath()
	if err != nil {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, "", false
	}
	if err := clictx.ValidateLocalFilePath(tokPath); err != nil {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, tokPath, false
	}
	absTok, err := filepath.Abs(tokPath)
	if err != nil {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, tokPath, false
	}
	if err := clictx.AssertSafeParentDirs(filepath.Dir(absTok)); err != nil {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, absTok, false
	}
	fi, err := os.Lstat(absTok)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DiagnosticCheck{Name: "credentials", OK: true, Detail: "api.token not created yet (" + absTok + ")"}, absTok, false
		}
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, absTok, false
	}
	if err := clictx.AssertNotReparseOrSymlink(absTok, fi); err != nil {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: err.Error()}, absTok, false
	}
	if !fi.Mode().IsRegular() {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: "path is not a regular file: " + absTok}, absTok, false
	}
	raw, readErr := clictx.ReadSafeRegularFile(absTok, clictx.MaxLocalFileBytes)
	if readErr != nil {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: readErr.Error()}, absTok, false
	}
	if strings.TrimSpace(string(raw)) == "" {
		return DiagnosticCheck{Name: "credentials", OK: false, Detail: "api.token file is empty: " + absTok}, absTok, false
	}
	ok, detail := clictx.CheckTokenPermissions(fi)
	return DiagnosticCheck{Name: "credentials", OK: ok, Detail: detail + " (" + absTok + ")"}, absTok, true
}

func newDevicesCmd(rt *clictx.Runtime) *cobra.Command {
	devicesCmd := &cobra.Command{
		Use:   "devices",
		Short: "Inspect and revoke paired devices (host-only)",
	}

	var includeRevoked bool
	const listHint = "ello devices list [--all] [--fields <cols>]"
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List paired devices",
		Args:  cobra.NoArgs,
		RunE: rt.Run(listHint, func(cmd *cobra.Command, _ []string) error {
			client, err := rt.RequireHostV1Client(cmd, "ello devices list", listHint)
			if err != nil {
				return err
			}
			resp, err := client.ListDevices(cmd.Context(), &api.ListDevicesRequest{
				IncludeRevoked: includeRevoked,
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			if resp.Items == nil {
				resp.Items = []api.DeviceView{}
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	listCmd.Flags().BoolVar(&includeRevoked, "all", false, "Include revoked devices")
	listCmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked devices")

	const revokeHint = "ello devices revoke <device_id> [--dry-run]"
	revokeCmd := &cobra.Command{
		Use:   "revoke <device_id>",
		Short: "Revoke a paired device",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(revokeHint, func(cmd *cobra.Command, args []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello devices revoke")
			}
			deviceID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("device_id", deviceID)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, revokeHint, clictx.MutationSpec{
				Method:      http.MethodDelete,
				Path:        "/v1/devices/" + deviceID,
				HostOnlyCmd: "ello devices revoke",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				if _, err := client.RevokeDevice(cmd.Context(), &api.RevokeDeviceRequest{DeviceId: deviceID}); err != nil {
					return nil, err
				}
				return map[string]any{
					"ok":        true,
					"mode":      "live_api",
					"device_id": deviceID,
					"revoked":   true,
				}, nil
			})
		}),
	}

	devicesCmd.AddCommand(listCmd, revokeCmd)
	return devicesCmd
}
