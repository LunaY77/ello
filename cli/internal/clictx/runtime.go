// Package clictx provides the shared runtime, semantic error/exit-code
// mapping, composable input validation, mutation execution helpers, local
// filesystem path guards, and SSE formatting primitives used across all ello
// CLI command subpackages.
package clictx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// Shared runtime constants for local control-plane discovery and file limits.
const (
	DefaultControlPlaneURL = "http://127.0.0.1:18421"
	TargetPeerHeader       = "X-Ello-Target-Peer"
	MaxLocalFileBytes      = 256 * 1024
	WaitTimeoutBuffer      = 15 * time.Second
)

// GlobalFlags holds persistent CLI flags shared across all ello subcommands.
type GlobalFlags struct {
	BaseURL  string
	URL      string
	Token    string
	RunToken string
	DataDir  string
	Target   string
	Fields   string
	DryRun   bool
	JSONMode bool
}

type serverDiscoveryPayload struct {
	URL       string `json:"url"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

type runAuthFilePayload struct {
	URL         string `json:"url"`
	RunToken    string `json:"run_token"`
	Token       string `json:"token"`
	RunID       string `json:"run_id"`
	SessionID   string `json:"session_id"`
	BotID       string `json:"bot_id"`
	ProjectID   string `json:"project_id"`
	SwarmID     string `json:"swarm_id"`
	DispatchID  string `json:"dispatch_id"`
	Traceparent string `json:"traceparent"`
	Tracestate  string `json:"tracestate"`
}

// AgentCredentials captures resolved loopback control-plane URL, scoped run
// token, and scope-propagation headers for Agent Run invocations.
type AgentCredentials struct {
	URL        string
	Token      string
	Headers    map[string]string
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	DispatchID string
}

// CallerContext summarizes the resolved authentication identity for /v1/ calls.
type CallerContext struct {
	IsAgentRun bool
	BaseURL    string
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	DispatchID string
}

// DiscoveryInfo describes the live server discovery file ($ELLO_DATA_DIR/run/server.json).
type DiscoveryInfo struct {
	Found bool   `json:"found"`
	Path  string `json:"path"`
	URL   string `json:"url,omitempty"`
	PID   int    `json:"pid,omitempty"`
	Alive bool   `json:"alive"`
	Error string `json:"error,omitempty"`
}

// ResultOptions customizes output field projection, 16 KiB truncation hints,
// and caller-aware inline guidance.
type ResultOptions struct {
	NextCursor  string
	NextCommand string
	Guidance    string
	NextActions []output.NextAction
	MaxBytes    int
}

// Runtime owns I/O streams, global flags, Fail-Closed Agent Run detection,
// local control-plane discovery, API client construction, and structured JSON
// output rendering.
type Runtime struct {
	out     io.Writer
	errOut  io.Writer
	flags   *GlobalFlags
	version string
}

// NewRuntime constructs a Runtime bound to explicit I/O streams, flags, and
// CLI version string.
func NewRuntime(out, errOut io.Writer, flags *GlobalFlags, version string) *Runtime {
	return &Runtime{
		out:     out,
		errOut:  errOut,
		flags:   flags,
		version: version,
	}
}

// Out returns the stdout writer bound to this runtime.
func (r *Runtime) Out() io.Writer {
	return r.out
}

// ErrOut returns the stderr writer bound to this runtime.
func (r *Runtime) ErrOut() io.Writer {
	return r.errOut
}

// Flags returns the persistent global flags bound to this runtime.
func (r *Runtime) Flags() *GlobalFlags {
	return r.flags
}

// Version returns the CLI binary version metadata string.
func (r *Runtime) Version() string {
	return r.version
}

// Printer constructs an output.Printer targeting the runtime's streams.
func (r *Runtime) Printer() *output.Printer {
	return output.NewPrinter(r.out, r.errOut)
}

// IsDryRun reports whether global --dry-run is active.
func (r *Runtime) IsDryRun() bool {
	return r.flags != nil && r.flags.DryRun
}

// WriteResult guarantees top-level `"ok": true` (unless `"ok"` is already set),
// injects optional guidance/next_actions, applies global `--fields` projection,
// enforces the 16 KiB truncation budget, and writes compact single-line JSON.
func (r *Runtime) WriteResult(_ *cobra.Command, payload any, opts ...ResultOptions) error {
	var opt ResultOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	var fields []string
	if r.flags != nil && strings.TrimSpace(r.flags.Fields) != "" {
		parsed, err := output.ParseFields(r.flags.Fields)
		if err != nil {
			return r.FailValidation(err.Error(), "Pass comma-separated field paths such as --fields id,title,owner.name")
		}
		fields = parsed
	}

	enriched := enrichJSONObject(payload, opt)

	if len(fields) > 0 {
		projected, err := output.ProjectFields(enriched, fields)
		if err != nil {
			return r.FailValidation(err.Error(), "Verify --fields syntax (comma-separated dot paths).")
		}
		enriched = projected
	}

	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = output.MaxOutputBytes
	}
	bounded, err := output.TruncateToBudget(enriched, output.TruncateOptions{
		MaxBytes:    maxBytes,
		NextCursor:  opt.NextCursor,
		NextCommand: opt.NextCommand,
		Guidance:    opt.Guidance,
	})
	if err != nil {
		return r.Printer().WriteJSON(enriched)
	}
	return r.Printer().WriteJSON(bounded)
}

func enrichJSONObject(payload any, opt ResultOptions) any {
	raw, err := json.Marshal(payload)
	if err != nil {
		return payload
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return payload
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return payload
	}
	if _, exists := obj["ok"]; !exists {
		obj["ok"] = true
	}
	if strings.TrimSpace(opt.Guidance) != "" {
		if _, exists := obj["guidance"]; !exists {
			obj["guidance"] = strings.TrimSpace(opt.Guidance)
		}
	}
	if len(opt.NextActions) > 0 {
		if _, exists := obj["next_actions"]; !exists {
			obj["next_actions"] = opt.NextActions
		}
	}
	return obj
}

// EmitDryRun validates locally and prints the planned HTTP request JSON without
// dialing the network or performing any side effects.
func (r *Runtime) EmitDryRun(cmd *cobra.Command, method, reqPath string, query url.Values, headers map[string]string, body any) error {
	if err := ValidateDryRunPath(reqPath); err != nil {
		return r.FailValidation(err.Error(), "Check command arguments.")
	}
	reqObj := map[string]any{
		"method": method,
		"path":   reqPath,
	}
	if len(query) > 0 {
		qMap := make(map[string]string, len(query))
		for k, vals := range query {
			if err := ValidateNoControlChars(k, "query key"); err != nil {
				return r.FailValidation(err.Error(), "Check command arguments.")
			}
			if len(vals) > 0 {
				if err := ValidateNoControlChars(vals[0], "query."+k); err != nil {
					return r.FailValidation(err.Error(), "Check command arguments.")
				}
				qMap[k] = vals[0]
			}
		}
		reqObj["query"] = qMap
	}
	if len(headers) > 0 {
		safeHeaders := make(map[string]string, len(headers))
		for k, v := range headers {
			if strings.EqualFold(k, "Authorization") {
				continue
			}
			if err := ValidateNoControlChars(k, "header"); err != nil {
				return r.FailValidation(err.Error(), "Check command arguments.")
			}
			if err := ValidateNoControlChars(v, "header."+k); err != nil {
				return r.FailValidation(err.Error(), "Check command arguments.")
			}
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				safeHeaders[k] = v
			}
		}
		if len(safeHeaders) > 0 {
			reqObj["headers"] = safeHeaders
		}
	}
	if body != nil {
		reqObj["body"] = body
	}
	return r.WriteResult(cmd, map[string]any{
		"ok":      true,
		"dry_run": true,
		"request": reqObj,
	})
}

// agentRunEnvMarkers lists environment variables that indicate an active
// scoped Agent Run. Presence of any marker activates Fail-Closed isolation.
var agentRunEnvMarkers = []string{
	"ELLO_RUN_TOKEN",
	"ELLO_AGENT_RUN_TOKEN",
	"ELLO_SESSION_ID",
	"ELLO_BOT_ID",
	"ELLO_RUN_ID",
	"ELLO_DISPATCH_ID",
	"ELLO_SWARM_ID",
	"ELLO_RUN_AUTH_FILE",
	"ELLO_ACP_SESSION_ENV_DIR",
}

// IsAgentRunEnv reports whether ANY Agent Run environment marker or --run-token
// flag is present. Fail-Closed invariant: whenever this returns true, the CLI
// MUST NEVER fall back to reading host `$ELLO_DATA_DIR/api.token` from disk or
// allow host-only commands to run.
func (r *Runtime) IsAgentRunEnv(cmd *cobra.Command) bool {
	if cmd != nil && cmd.Flags().Changed("run-token") {
		return true
	}
	if r.flags != nil && strings.TrimSpace(r.flags.RunToken) != "" {
		return true
	}
	for _, key := range agentRunEnvMarkers {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

// IsAgentRunToken reports whether tok uses the scoped Agent Run token prefix.
func IsAgentRunToken(tok string) bool {
	return strings.HasPrefix(strings.TrimSpace(tok), "ert_")
}

// TargetPeer returns the trimmed global --target peer selector, if set.
func (r *Runtime) TargetPeer() string {
	if r == nil || r.flags == nil {
		return ""
	}
	return strings.TrimSpace(r.flags.Target)
}

// FailAgentTargetPeer blocks Agent Runs from passing global --target <peer>
// and guides them to use --on <peer> on mail/delegate commands so local
// tracking and automatic wakeup correlation remain intact.
func (r *Runtime) FailAgentTargetPeer(targetPeer, hint string) error {
	problem, exitCode := output.NewProblem(
		output.CodeAuthHostTokenRequired,
		fmt.Sprintf("Global --target %q is restricted to host operators; Agent runs must use --on %q on 'ello mail' or 'ello delegate' so local tracking and automatic wakeups remain linked.", targetPeer, targetPeer),
	)
	problem.Hint = hint
	problem.Guidance = fmt.Sprintf(
		"Do not use global '--target %s' inside an Agent Run. Use '--on %s' on 'ello mail send|ask' or 'ello delegate start|followup|cancel|status', or run 'ello bot list --all-peers' to discover remote Bots.",
		targetPeer, targetPeer,
	)
	problem.Details = map[string]any{
		"reason":      "agent_target_peer_forbidden",
		"target_peer": targetPeer,
		"use_flag":    "--on " + targetPeer,
	}
	problem.NextActions = []output.NextAction{
		{Command: fmt.Sprintf("ello delegate start --on %s --to <bot> --title '<title>'", targetPeer), Description: "Start a tracked cross-peer delegation on the target server"},
		{Command: fmt.Sprintf("ello mail send --on %s --to <bot> --kind handoff --body '<message>'", targetPeer), Description: "Send a tracked cross-peer mail message"},
		{Command: "ello bot list --all-peers", Description: "List local and paired-server Bots with freshness"},
	}
	return r.FailDetail(problem, exitCode)
}

// IsHostRestricted reports whether the caller is inside an Agent Run
// environment or supplied a scoped ert_* token via host credential flags.
// Host-only commands MUST reject with HOST_TOKEN_REQUIRED (exit 3) whenever
// this returns true, regardless of --token or --dry-run flags.
func (r *Runtime) IsHostRestricted(cmd *cobra.Command) bool {
	return r.IsAgentRunEnv(cmd) || IsAgentRunToken(r.ResolvePublicToken(cmd))
}

// DataDir resolves the local Ello data directory from --data-dir, ELLO_DATA_DIR,
// ELLO_HOME, or ~/.ello.
func (r *Runtime) DataDir() string {
	if r.flags != nil {
		if dir := strings.TrimSpace(r.flags.DataDir); dir != "" {
			return dir
		}
	}
	if dir := firstEnv("ELLO_DATA_DIR", "ELLO_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "./data"
	}
	return filepath.Join(home, ".ello")
}

// ControlPlaneURL resolves the target control-plane endpoint URL using explicit
// flags, ELLO_URL/ELLO_BASE_URL, live server.json discovery, or the loopback
// default.
func (r *Runtime) ControlPlaneURL(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("base-url") {
		return strings.TrimSpace(r.flags.BaseURL)
	}
	if r.flags != nil {
		if explicitURL := strings.TrimSpace(r.flags.URL); explicitURL != "" {
			return explicitURL
		}
	}
	if envURL := firstEnv("ELLO_URL", "ELLO_BASE_URL"); envURL != "" {
		return envURL
	}
	if discovered := r.readLiveServerDiscoveryURL(); discovered != "" {
		return discovered
	}
	if r.flags != nil && strings.TrimSpace(r.flags.BaseURL) != "" {
		return strings.TrimSpace(r.flags.BaseURL)
	}
	return DefaultControlPlaneURL
}

// HasExplicitControlPlaneURL reports whether the control-plane URL came from a
// flag, environment variable, or live server.json rather than the hardcoded default.
func (r *Runtime) HasExplicitControlPlaneURL(cmd *cobra.Command) bool {
	if cmd != nil && cmd.Flags().Changed("base-url") {
		return true
	}
	if r.flags != nil && strings.TrimSpace(r.flags.URL) != "" {
		return true
	}
	if firstEnv("ELLO_URL", "ELLO_BASE_URL") != "" {
		return true
	}
	return r.readLiveServerDiscoveryURL() != ""
}

// InspectLiveServerDiscovery safely reads and validates $ELLO_DATA_DIR/run/server.json.
func (r *Runtime) InspectLiveServerDiscovery() DiscoveryInfo {
	absDir, err := AssertSafeLocalDir(r.DataDir(), true)
	if err != nil {
		return DiscoveryInfo{Found: false, Path: filepath.Join(r.DataDir(), "run", "server.json")}
	}
	discPath := filepath.Join(absDir, "run", "server.json")
	info := DiscoveryInfo{Path: discPath}
	raw, err := ReadSafeRegularFile(discPath, MaxLocalFileBytes)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			info.Error = err.Error()
		}
		return info
	}
	info.Found = true
	var payload serverDiscoveryPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		info.Error = fmt.Sprintf("invalid server.json: %v", err)
		return info
	}
	info.PID = payload.PID
	candidate := strings.TrimSpace(payload.URL)
	if candidate == "" && payload.Port > 0 && payload.Port <= 65535 {
		host := strings.TrimSpace(payload.Host)
		switch host {
		case "", "0.0.0.0":
			host = "127.0.0.1"
		case "::":
			host = "::1"
		}
		candidate = "http://" + net.JoinHostPort(host, strconv.Itoa(payload.Port))
	}
	if candidate == "" {
		info.Error = "server.json missing url"
		return info
	}
	if err := transport.ValidateBaseURL(candidate, false, true); err != nil {
		info.Error = fmt.Sprintf("unsafe discovery url: %v", err)
		return info
	}
	info.URL = candidate
	if payload.PID > 0 {
		info.Alive = IsProcessAlive(payload.PID)
	}
	return info
}

func (r *Runtime) readLiveServerDiscoveryURL() string {
	info := r.InspectLiveServerDiscovery()
	if info.Found && info.Alive && info.Error == "" {
		return info.URL
	}
	return ""
}

// ResolveTokenPath returns the safe local path to the host api.token file.
func (r *Runtime) ResolveTokenPath() (string, error) {
	dir := r.DataDir()
	absDir, err := AssertSafeLocalDir(dir, false)
	if err != nil {
		return "", err
	}
	candidates := []string{
		filepath.Join(absDir, "api.token"),
		filepath.Join(absDir, "run", "api.token"),
	}
	for _, cand := range candidates {
		if _, err := os.Lstat(cand); err == nil {
			return cand, nil
		}
	}
	return candidates[0], nil
}

// ReadLocalToken reads the host bearer token from disk after verifying path safety.
func (r *Runtime) ReadLocalToken() (string, string, error) {
	tokPath, err := r.ResolveTokenPath()
	if err != nil {
		return "", "", err
	}
	raw, err := ReadSafeRegularFile(tokPath, MaxLocalFileBytes)
	if err != nil {
		return "", tokPath, err
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", tokPath, fmt.Errorf("api.token file %q is empty", tokPath)
	}
	return tok, tokPath, nil
}

// ResolvePublicToken lazily resolves the explicit host control-plane bearer
// token with --token taking precedence over ELLO_TOKEN / ELLO_API_TOKEN.
func (r *Runtime) ResolvePublicToken(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("token") {
		return strings.TrimSpace(r.flags.Token)
	}
	if envTok := firstEnv("ELLO_TOKEN", "ELLO_API_TOKEN"); envTok != "" {
		return envTok
	}
	if r.flags != nil {
		return strings.TrimSpace(r.flags.Token)
	}
	return ""
}

// V1Client constructs the unified /v1/ API client with strict Fail-Closed
// credential boundaries.
func (r *Runtime) V1Client(cmd *cobra.Command, hint string) (*api.Client, CallerContext, error) {
	return r.V1ClientWithTimeout(cmd, hint, 0)
}

// V1ClientWithTimeout constructs the unified /v1/ API client with an explicit
// request timeout and strict Fail-Closed credential boundaries:
//   - Any Agent Run marker enters scoped Agent Run mode using the ert_* run
//     token against loopback /v1/, NEVER falling back to host disk api.token.
//   - Explicit --token / ELLO_API_TOKEN runs in host operator mode (rejecting ert_*).
//   - Standalone host shells load local api.token for loopback/UDS targets.
func (r *Runtime) V1ClientWithTimeout(cmd *cobra.Command, hint string, timeout time.Duration) (*api.Client, CallerContext, error) {
	baseURL := r.ControlPlaneURL(cmd)
	if err := ValidateNoControlChars(baseURL, "--base-url"); err != nil {
		return nil, CallerContext{}, r.FailValidation(err.Error(), hint)
	}
	targetPeer := r.TargetPeer()
	if targetPeer != "" {
		if err := ValidateNoControlChars(targetPeer, "--target"); err != nil {
			return nil, CallerContext{}, r.FailValidation(err.Error(), hint)
		}
		if r.IsHostRestricted(cmd) {
			return nil, CallerContext{}, r.FailAgentTargetPeer(targetPeer, hint)
		}
	}
	var targetHeaders map[string]string
	if targetPeer != "" {
		targetHeaders = map[string]string{TargetPeerHeader: targetPeer}
	}

	if r.IsAgentRunEnv(cmd) {
		creds, err := r.ResolveAgentCredentials(cmd)
		if err != nil {
			return nil, CallerContext{}, r.FailAuth(
				output.CodeAuthUnauthenticated,
				fmt.Sprintf("Incomplete Agent Run credentials: %v", err),
				fmt.Sprintf("Agent Run environments never fall back to host api.token. Verify ELLO_RUN_TOKEN or run 'ello doctor --ping'. Usage: %s", hint),
				map[string]any{"reason": "agent_auth_incomplete", "required_env": []string{"ELLO_RUN_TOKEN", "ELLO_URL"}},
			)
		}
		if creds.Token == "" {
			return nil, CallerContext{}, r.FailAuth(
				output.CodeAuthUnauthenticated,
				"Agent Run environment detected (e.g. ELLO_SESSION_ID / ELLO_BOT_ID / ELLO_RUN_ID) without ELLO_RUN_TOKEN; refusing to read host api.token.",
				fmt.Sprintf("Provide a valid ELLO_RUN_TOKEN (ert_*) inside an active Agent Run, or clear Agent Run env vars for standalone host usage. Usage: %s", hint),
				map[string]any{"reason": "missing_auth", "missing": "ELLO_RUN_TOKEN", "fail_closed": true},
			)
		}
		targetURL := baseURL
		if !r.HasExplicitControlPlaneURL(cmd) && creds.URL != "" {
			targetURL = creds.URL
		}
		tr, err := transport.NewClient(transport.Config{
			BaseURL:      targetURL,
			Token:        creds.Token,
			Headers:      creds.Headers,
			Timeout:      timeout,
			RequireLocal: true,
		})
		if err != nil {
			return nil, CallerContext{}, r.FailAuth(
				output.CodeAuthUnauthenticated,
				err.Error(),
				fmt.Sprintf("Agent Run tokens (ert_*) are restricted to local loopback HTTP or UDS endpoints. Usage: %s", hint),
				map[string]any{"reason": "invalid_agent_endpoint"},
			)
		}
		return api.NewClient(tr), CallerContext{
			IsAgentRun: true,
			BaseURL:    targetURL,
			RunID:      creds.RunID,
			SessionID:  creds.SessionID,
			BotID:      creds.BotID,
			ProjectID:  creds.ProjectID,
			DispatchID: creds.DispatchID,
		}, nil
	}

	explicitToken := r.ResolvePublicToken(cmd)
	if explicitToken != "" {
		if IsAgentRunToken(explicitToken) {
			return nil, CallerContext{}, r.FailAuth(
				output.CodeAuthHostTokenRequired,
				"Scoped Agent Run tokens (ert_*) cannot be used as host control-plane tokens.",
				fmt.Sprintf("Pass a host operator token via --token / ELLO_API_TOKEN, or set ELLO_RUN_TOKEN for Agent Run commands. Usage: %s", hint),
				map[string]any{"token_prefix": "ert_"},
			)
		}
		tr, err := transport.NewClient(transport.Config{
			BaseURL: baseURL,
			Token:   explicitToken,
			Headers: targetHeaders,
			Timeout: timeout,
		})
		if err != nil {
			return nil, CallerContext{}, r.Fail(output.CodeInvalidRequest, err.Error(), hint, output.ExitValidation, map[string]any{"reason": "invalid_base_url"})
		}
		return api.NewClient(tr), CallerContext{IsAgentRun: false, BaseURL: baseURL}, nil
	}

	var token string
	if transport.IsLocalEndpoint(baseURL) {
		diskTok, tokPath, err := r.ReadLocalToken()
		if err != nil {
			return nil, CallerContext{}, r.FailAuth(
				output.CodeAuthUnauthenticated,
				fmt.Sprintf("Local control-plane token unavailable at %s: %v", tokPath, err),
				fmt.Sprintf("Start ello-server first, or pass --token / set ELLO_API_TOKEN. Usage: %s", hint),
				map[string]any{"reason": "missing_auth", "token_path": tokPath},
			)
		}
		token = diskTok
	} else {
		return nil, CallerContext{}, r.FailAuth(
			output.CodeAuthUnauthenticated,
			fmt.Sprintf("Remote control-plane endpoint %s requires explicit --token or ELLO_API_TOKEN.", baseURL),
			fmt.Sprintf("Pass --token <bearer> or set ELLO_API_TOKEN. Usage: %s", hint),
			map[string]any{"reason": "missing_auth", "endpoint": baseURL},
		)
	}

	tr, err := transport.NewClient(transport.Config{
		BaseURL: baseURL,
		Token:   token,
		Headers: targetHeaders,
		Timeout: timeout,
	})
	if err != nil {
		return nil, CallerContext{}, r.Fail(output.CodeInvalidRequest, err.Error(), hint, output.ExitValidation, map[string]any{"reason": "invalid_base_url"})
	}
	return api.NewClient(tr), CallerContext{IsAgentRun: false, BaseURL: baseURL}, nil
}

// RequireHostV1Client enforces that a host-only control-plane command cannot
// run inside an Agent Run environment or with an ert_* Agent Run token.
func (r *Runtime) RequireHostV1Client(cmd *cobra.Command, cmdName, hint string) (*api.Client, error) {
	if r.IsHostRestricted(cmd) {
		return nil, r.FailHostOnly(cmdName, hint)
	}
	client, _, err := r.V1Client(cmd, hint)
	return client, err
}

// ResolveCallerIdentity fills missing BotID / SessionID / ProjectID from
// GET /v1/whoami when running inside an Agent Run where only ELLO_RUN_TOKEN
// is exported.
func (r *Runtime) ResolveCallerIdentity(ctx context.Context, client *api.Client, caller *CallerContext) error {
	if caller == nil || !caller.IsAgentRun {
		return nil
	}
	if caller.BotID != "" && caller.SessionID != "" {
		return nil
	}
	who, err := client.GetWhoAmIAlias(ctx, &api.GetWhoAmIRequest{})
	if err != nil {
		return err
	}
	if who.Bot != nil && caller.BotID == "" {
		caller.BotID = strings.TrimSpace(who.Bot.Id)
	}
	if who.Session != nil {
		if caller.SessionID == "" {
			caller.SessionID = strings.TrimSpace(who.Session.Id)
		}
		if caller.ProjectID == "" {
			caller.ProjectID = strings.TrimSpace(api.DerefStr(who.Session.ProjectId))
		}
	}
	if caller.DispatchID == "" {
		caller.DispatchID = strings.TrimSpace(api.DerefStr(who.DispatchId))
	}
	if caller.RunID == "" {
		caller.RunID = strings.TrimSpace(api.DerefStr(who.RunId))
	}
	return nil
}

func (r *Runtime) resolveAgentRunToken(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("run-token") {
		return strings.TrimSpace(r.flags.RunToken)
	}
	var flagVal string
	if r.flags != nil {
		flagVal = r.flags.RunToken
	}
	return FirstNonEmpty(
		firstEnv("ELLO_RUN_TOKEN", "ELLO_AGENT_RUN_TOKEN"),
		flagVal,
	)
}

// ResolveAgentCredentials resolves Agent Run credentials and scope headers
// from flags, environment variables, ELLO_RUN_AUTH_FILE, or ACP session auth files.
func (r *Runtime) ResolveAgentCredentials(cmd *cobra.Command) (AgentCredentials, error) {
	creds := AgentCredentials{
		Token:   r.resolveAgentRunToken(cmd),
		Headers: make(map[string]string, 8),
	}

	var fallbackAuth *runAuthFilePayload
	if creds.Token == "" || !r.HasExplicitControlPlaneURL(cmd) || strings.TrimSpace(os.Getenv("ELLO_BOT_ID")) == "" || strings.TrimSpace(os.Getenv("ELLO_SESSION_ID")) == "" {
		loaded, err := loadFallbackRunAuthFile()
		if err != nil {
			return AgentCredentials{}, err
		}
		fallbackAuth = loaded
	}
	applyFallbackAgentAuth(&creds, fallbackAuth)
	populateScopeHeaders(&creds, fallbackAuth)
	return creds, nil
}

// RequireAgentV1Client constructs a unified /v1/ client that requires an active
// Agent Run token (ELLO_RUN_TOKEN / --run-token / ACP auth file) and fails with
// exit code 3 when invoked outside an Agent Run.
func (r *Runtime) RequireAgentV1Client(cmd *cobra.Command, hint string) (*api.Client, CallerContext, error) {
	return r.RequireAgentV1ClientWithTimeout(cmd, hint, 0)
}

// RequireAgentV1ClientWithTimeout constructs a unified /v1/ client with an
// explicit timeout requiring an active Agent Run token.
func (r *Runtime) RequireAgentV1ClientWithTimeout(cmd *cobra.Command, hint string, timeout time.Duration) (*api.Client, CallerContext, error) {
	if !r.IsAgentRunEnv(cmd) {
		return nil, CallerContext{}, r.FailAuth(
			output.CodeAuthUnauthenticated,
			"ELLO_RUN_TOKEN is not configured in the current environment.",
			fmt.Sprintf("This command requires an active Ello Agent Run token. Run 'ello doctor --ping' or pass --run-token / set ELLO_RUN_TOKEN. Usage: %s", hint),
			map[string]any{"reason": "missing_agent_credentials", "missing": "ELLO_RUN_TOKEN"},
		)
	}
	return r.V1ClientWithTimeout(cmd, hint, timeout)
}

func loadFallbackRunAuthFile() (*runAuthFilePayload, error) {
	if authPath := strings.TrimSpace(os.Getenv("ELLO_RUN_AUTH_FILE")); authPath != "" {
		return loadRunAuthFile(authPath)
	}
	acpPath, err := resolveACPSessionAuthPath()
	if err != nil {
		return nil, err
	}
	if acpPath == "" {
		return nil, nil
	}
	return loadACPSessionAuthFile(acpPath)
}

func resolveACPSessionAuthPath() (string, error) {
	dir := strings.TrimSpace(os.Getenv("ELLO_ACP_SESSION_ENV_DIR"))
	convID := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID"))
	if dir == "" || convID == "" {
		return "", nil
	}
	if err := validateACPSessionSegment(convID); err != nil {
		return "", err
	}
	absDir, err := AssertSafeLocalDir(dir, false)
	if err != nil {
		return "", fmt.Errorf("invalid ELLO_ACP_SESSION_ENV_DIR: %w", err)
	}
	return filepath.Join(absDir, convID+".json"), nil
}

func validateACPSessionSegment(convID string) error {
	if convID == "" || len(convID) > 128 || convID == "." || convID == ".." || strings.HasSuffix(convID, ".") {
		return fmt.Errorf("invalid ANTIGRAVITY_CONVERSATION_ID %q", convID)
	}
	for i := range len(convID) {
		b := convID[i]
		ok := (b >= 'A' && b <= 'Z') ||
			(b >= 'a' && b <= 'z') ||
			(b >= '0' && b <= '9') ||
			b == '.' || b == '_' || b == '-'
		if !ok {
			return fmt.Errorf("invalid ANTIGRAVITY_CONVERSATION_ID %q: disallowed character", convID)
		}
	}
	if IsReservedWindowsName(convID) {
		return fmt.Errorf("invalid ANTIGRAVITY_CONVERSATION_ID %q: reserved device name", convID)
	}
	return nil
}

func loadACPSessionAuthFile(path string) (*runAuthFilePayload, error) {
	raw, err := ReadSafeRegularFile(path, MaxLocalFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read ACP session auth file: %w", err)
	}
	var payload runAuthFilePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse ACP session auth file JSON: %w", err)
	}
	return &payload, nil
}

func loadRunAuthFile(path string) (*runAuthFilePayload, error) {
	raw, err := ReadSafeRegularFile(path, MaxLocalFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read ELLO_RUN_AUTH_FILE: %w", err)
	}
	var payload runAuthFilePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse ELLO_RUN_AUTH_FILE JSON: %w", err)
	}
	return &payload, nil
}

func applyFallbackAgentAuth(creds *AgentCredentials, auth *runAuthFilePayload) {
	if auth != nil {
		if creds.URL == "" {
			creds.URL = strings.TrimSpace(auth.URL)
		}
		if creds.Token == "" {
			creds.Token = FirstNonEmpty(auth.RunToken, auth.Token)
		}
	}
}

func populateScopeHeaders(creds *AgentCredentials, auth *runAuthFilePayload) {
	runID := strings.TrimSpace(os.Getenv("ELLO_RUN_ID"))
	sessionID := strings.TrimSpace(os.Getenv("ELLO_SESSION_ID"))
	botID := strings.TrimSpace(os.Getenv("ELLO_BOT_ID"))
	projectID := strings.TrimSpace(os.Getenv("ELLO_PROJECT_ID"))
	swarmID := strings.TrimSpace(os.Getenv("ELLO_SWARM_ID"))
	dispatchID := strings.TrimSpace(os.Getenv("ELLO_DISPATCH_ID"))
	traceparent := strings.TrimSpace(os.Getenv("TRACEPARENT"))
	tracestate := strings.TrimSpace(os.Getenv("TRACESTATE"))
	if auth != nil {
		runID = FirstNonEmpty(runID, auth.RunID)
		sessionID = FirstNonEmpty(sessionID, auth.SessionID)
		botID = FirstNonEmpty(botID, auth.BotID)
		projectID = FirstNonEmpty(projectID, auth.ProjectID)
		swarmID = FirstNonEmpty(swarmID, auth.SwarmID)
		dispatchID = FirstNonEmpty(dispatchID, auth.DispatchID)
		traceparent = FirstNonEmpty(traceparent, auth.Traceparent)
		tracestate = FirstNonEmpty(tracestate, auth.Tracestate)
	}
	setHeaderIfPresent(creds.Headers, "X-Ello-Run-Id", runID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Session-Id", sessionID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Bot-Id", botID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Project-Id", projectID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Swarm-Id", swarmID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Dispatch-Id", dispatchID)
	setHeaderIfPresent(creds.Headers, "traceparent", traceparent)
	setHeaderIfPresent(creds.Headers, "tracestate", tracestate)
	creds.RunID = runID
	creds.SessionID = sessionID
	creds.BotID = botID
	creds.ProjectID = projectID
	creds.DispatchID = dispatchID
}

func setHeaderIfPresent(dst map[string]string, key, val string) {
	if strings.TrimSpace(val) != "" {
		dst[key] = strings.TrimSpace(val)
	}
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}
