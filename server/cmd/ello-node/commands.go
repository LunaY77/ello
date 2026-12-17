package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

func newJoinCmd(asJSON *bool) *cobra.Command {
	var (
		name       string
		hostID     string
		caps       []string
		configPath string
	)
	cmd := &cobra.Command{
		Use:     "join <pairing-uri>",
		Aliases: []string{"pair"},
		Short:   "Pair this node with a control plane using an execution-node pairing URI",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			resolvedCfg, err := resolveConfigPathArg(configPath)
			if err != nil {
				return err
			}
			parsedCaps, err := parseCapabilityFlags(caps)
			if err != nil {
				return err
			}
			nodeCfg, err := hostbridge.JoinNode(cmd.Context(), hostbridge.JoinNodeOptions{
				PairingURI:   args[0],
				ConfigPath:   resolvedCfg,
				DeviceName:   name,
				HostID:       hostID,
				Capabilities: parsedCaps,
			})
			if err != nil {
				return err
			}
			if asJSON != nil && *asJSON {
				return writeIndentedJSON(cmd, nodeCfg.RedactedSummary(resolvedCfg))
			}
			_, _ = fmt.Fprintf(
				cmd.OutOrStdout(),
				"paired host_id=%s device_id=%s server=%s fp=%s capabilities=%s\n",
				nodeCfg.HostID,
				nodeCfg.DeviceID,
				nodeCfg.ServerID,
				nodeCfg.ServerFingerprint,
				joinCapabilities(nodeCfg.Capabilities),
			)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Node display name (defaults to local hostname)")
	cmd.Flags().StringVar(&hostID, "host-id", "", "Optional custom stable host_id")
	cmd.Flags().StringSliceVarP(&caps, "capability", "c", nil, "Enabled capabilities (e.g. linux_shell,local_git,local_fs,docker_ops)")
	cmd.Flags().StringVar(&configPath, "config", "", "Path to node.json (defaults to $ELLO_HOME/node.json)")
	return cmd
}

func newStartCmd() *cobra.Command {
	var (
		configPath        string
		caps              []string
		heartbeatInterval time.Duration
		cwd               string
	)
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the execution node and connect to the control plane HostBridge",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if heartbeatInterval < time.Second || heartbeatInterval > 60*time.Second {
				return errors.New("heartbeat-interval must be between 1s and 60s")
			}
			resolvedCfg, err := resolveConfigPathArg(configPath)
			if err != nil {
				return err
			}
			nodeCfg, err := hostbridge.LoadNodeConfig(resolvedCfg)
			if err != nil {
				return err
			}
			if overrideCaps, parseErr := parseCapabilityFlags(caps); parseErr != nil {
				return parseErr
			} else if len(overrideCaps) > 0 {
				nodeCfg.Capabilities = overrideCaps
			}

			workspaceRoot := ""
			if strings.TrimSpace(cwd) != "" {
				validated, valErr := hostbridge.ValidateFSPath(cwd, "")
				if valErr != nil {
					return valErr
				}
				workspaceRoot = validated
			}

			ledgerPath := filepath.Join(filepath.Dir(resolvedCfg), "node-jobs.json")
			agent := hostbridge.NewNodeAgent(hostbridge.NodeAgentOptions{
				Config:            nodeCfg,
				HeartbeatInterval: heartbeatInterval,
				WorkspaceRoot:     workspaceRoot,
				LedgerPath:        ledgerPath,
				ShellVersion:      Version,
			})

			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			exitCode, runErr := agent.Run(runCtx)
			if exitCode != 0 {
				msg := fmt.Sprintf("node stopped due to control plane rejection (close=%d): %s", agent.FatalCloseCode(), agent.RevokedReason())
				if runErr != nil {
					msg = fmt.Sprintf("%s (%v)", msg, runErr)
				}
				return &exitError{code: exitCode, err: errors.New(msg)}
			}
			return runErr
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "Path to node.json (defaults to $ELLO_HOME/node.json)")
	cmd.Flags().StringSliceVarP(&caps, "capability", "c", nil, "Override advertised capabilities for this run")
	cmd.Flags().DurationVar(&heartbeatInterval, "heartbeat-interval", hostbridge.DefaultHeartbeatInterval, "Interval between host.heartbeat frames (1s..60s)")
	cmd.Flags().StringVar(&cwd, "cwd", "", "Optional workspace root confining local_fs and subprocess cwd")
	return cmd
}

func newStatusCmd(asJSON *bool) *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Display redacted local execution node status",
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolvedCfg, err := resolveConfigPathArg(configPath)
			if err != nil {
				return err
			}
			nodeCfg, err := hostbridge.LoadNodeConfig(resolvedCfg)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					if asJSON != nil && *asJSON {
						_ = writeIndentedJSON(cmd, hostbridge.NodeConfigSummary{
							Configured: false,
							ConfigPath: resolvedCfg,
						})
						return &exitError{code: 1, jsonEmitted: true}
					}
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "execution node is not configured (%s not found)\n", resolvedCfg)
					return &exitError{code: 1}
				}
				return err
			}
			summary := nodeCfg.RedactedSummary(resolvedCfg)
			if asJSON != nil && *asJSON {
				return writeIndentedJSON(cmd, summary)
			}
			printNodeStatusText(cmd, summary)
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "Path to node.json (defaults to $ELLO_HOME/node.json)")
	return cmd
}

type doctorReport struct {
	OK            bool   `json:"ok"`
	ConfigPath    string `json:"config_path"`
	Configured    bool   `json:"configured"`
	TreeGuardOK   bool   `json:"tree_guard_ok"`
	LoopbackOK    bool   `json:"loopback_ok"`
	Endpoint      string `json:"endpoint,omitempty"`
	EndpointReach string `json:"endpoint_reach,omitempty"`
	Error         string `json:"error,omitempty"`
}

func newDoctorCmd(asJSON *bool) *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose node config safety, process-tree guard, and control-plane reachability",
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolvedCfg, err := resolveConfigPathArg(configPath)
			if err != nil {
				return err
			}
			report := runNodeDoctor(cmd.Context(), resolvedCfg)
			if asJSON != nil && *asJSON {
				if wErr := writeIndentedJSON(cmd, report); wErr != nil {
					return wErr
				}
			} else {
				_, _ = fmt.Fprintf(
					cmd.OutOrStdout(),
					"ok=%v configured=%v tree_guard=%v loopback=%v reach=%s\n",
					report.OK,
					report.Configured,
					report.TreeGuardOK,
					report.LoopbackOK,
					report.EndpointReach,
				)
			}
			if !report.OK {
				return &exitError{code: 1, err: errors.New(report.Error), jsonEmitted: asJSON != nil && *asJSON}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "Path to node.json (defaults to $ELLO_HOME/node.json)")
	return cmd
}

type probeReport struct {
	OK          bool   `json:"ok"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	TreeGuardOK bool   `json:"tree_guard_ok"`
	LoopbackOK  bool   `json:"loopback_ok"`
	Error       string `json:"error,omitempty"`
}

func newProbeCmd(asJSON *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "probe",
		Short: "Verify local process-tree guard and network boundary primitives",
		RunE: func(cmd *cobra.Command, _ []string) error {
			report := probeReport{
				Name:       "ello-node",
				Version:    Version,
				LoopbackOK: netguard.IsLoopback(netip.MustParseAddr("127.0.0.1")),
			}
			guard, err := proc.NewTreeGuard()
			if err != nil {
				report.Error = err.Error()
				if asJSON != nil && *asJSON {
					_ = writeIndentedJSON(cmd, report)
					return &exitError{code: 1, err: err, jsonEmitted: true}
				}
				return err
			}
			defer func() {
				_ = guard.CloseWithoutKill()
			}()
			report.TreeGuardOK = true
			report.OK = report.TreeGuardOK && report.LoopbackOK
			if asJSON != nil && *asJSON {
				return writeIndentedJSON(cmd, report)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "ello-node probe ok (loopback=%v)\n", report.LoopbackOK)
			return nil
		},
	}
}

func runNodeDoctor(ctx context.Context, configPath string) doctorReport {
	report := doctorReport{
		ConfigPath: configPath,
		LoopbackOK: netguard.IsLoopback(netip.MustParseAddr("127.0.0.1")),
	}
	if guard, err := proc.NewTreeGuard(); err == nil {
		report.TreeGuardOK = true
		_ = guard.CloseWithoutKill()
	} else {
		report.Error = err.Error()
		return report
	}

	cfg, err := hostbridge.LoadNodeConfig(configPath)
	if err != nil {
		report.Error = err.Error()
		return report
	}
	report.Configured = true
	report.Endpoint = cfg.Endpoint

	token := strings.TrimSpace(cfg.DeviceToken)
	if token == "" {
		report.EndpointReach = "missing_token"
		report.Error = "node config is missing device_token"
		return report
	}

	// Verify both control-plane reachability and real node-token authentication
	// against the protected /v1/health endpoint. Redirects are disabled so the
	// Bearer token can never be forwarded to a third-party Location target.
	healthURL := strings.TrimRight(cfg.Endpoint, "/") + "/v1/health"
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, healthURL, nil)
	if reqErr != nil {
		report.EndpointReach = "invalid_url"
		report.Error = reqErr.Error()
		return report
	}
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, doErr := client.Do(req)
	if doErr != nil {
		report.EndpointReach = "unreachable"
		report.Error = doErr.Error()
		return report
	}
	_ = resp.Body.Close()

	report.EndpointReach = fmt.Sprintf("http_%d", resp.StatusCode)
	switch resp.StatusCode {
	case http.StatusOK:
		report.OK = report.TreeGuardOK && report.LoopbackOK
	case http.StatusUnauthorized, http.StatusForbidden:
		report.OK = false
		report.Error = fmt.Sprintf("control plane rejected node token with HTTP %d (revoked or unauthorized)", resp.StatusCode)
	default:
		report.OK = false
		report.Error = fmt.Sprintf("control plane health check returned HTTP %d", resp.StatusCode)
	}
	return report
}

func resolveConfigPathArg(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return hostbridge.ResolveDefaultNodeConfigPath()
	}
	if err := hostbridge.ValidatePathSyntax(raw); err != nil {
		return "", err
	}
	absPath, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	cleanPath := filepath.Clean(absPath)
	if err := hostbridge.AssertNoReparseChain(cleanPath, ""); err != nil {
		return "", err
	}
	return cleanPath, nil
}

func parseCapabilityFlags(rawFlags []string) ([]hostbridge.Capability, error) {
	if len(rawFlags) == 0 {
		return nil, nil
	}
	seen := make(map[hostbridge.Capability]struct{}, len(rawFlags))
	out := make([]hostbridge.Capability, 0, len(rawFlags))
	for _, item := range rawFlags {
		for _, part := range strings.Split(item, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			capVal := hostbridge.Capability(trimmed)
			if !hostbridge.IsValidCapability(capVal) {
				return nil, fmt.Errorf("unsupported host capability %q", trimmed)
			}
			if _, dup := seen[capVal]; dup {
				continue
			}
			seen[capVal] = struct{}{}
			out = append(out, capVal)
		}
	}
	return out, nil
}

func joinCapabilities(caps []hostbridge.Capability) string {
	parts := make([]string, len(caps))
	for i, c := range caps {
		parts[i] = string(c)
	}
	return strings.Join(parts, ",")
}

func writeIndentedJSON(cmd *cobra.Command, v any) error {
	return writeIndentedJSONWriter(cmd.OutOrStdout(), v)
}

func writeIndentedJSONWriter(w io.Writer, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(raw))
	return err
}

func printNodeStatusText(cmd *cobra.Command, s hostbridge.NodeConfigSummary) {
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "host_id:            %s\n", s.HostID)
	_, _ = fmt.Fprintf(out, "display_name:       %s\n", s.DisplayName)
	_, _ = fmt.Fprintf(out, "device_id:          %s\n", s.DeviceID)
	_, _ = fmt.Fprintf(out, "token:              %s\n", s.DeviceTokenPreview)
	_, _ = fmt.Fprintf(out, "endpoint:           %s\n", s.Endpoint)
	_, _ = fmt.Fprintf(out, "server_id:          %s\n", s.ServerID)
	_, _ = fmt.Fprintf(out, "server_fingerprint: %s\n", s.ServerFingerprint)
	_, _ = fmt.Fprintf(out, "transport:          %s\n", s.Transport)
	_, _ = fmt.Fprintf(out, "capabilities:       %s\n", joinCapabilities(s.Capabilities))
	_, _ = fmt.Fprintf(out, "config_path:        %s\n", s.ConfigPath)
}
