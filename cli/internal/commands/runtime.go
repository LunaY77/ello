package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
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

const (
	defaultControlPlaneURL = "http://127.0.0.1:18421"
	maxLocalFileBytes      = 256 * 1024
	maxHandoffFileBytes    = 4096
	waitTimeoutBuffer      = 15 * time.Second
)

// ExitError carries an explicit process exit code for a command failure that
// has already been rendered through output.Printer.
type ExitError struct {
	Code     int
	Err      error
	Reported bool
}

// Error implements the error interface.
func (e *ExitError) Error() string {
	if e == nil || e.Err == nil {
		return "command failed"
	}
	return e.Err.Error()
}

// Unwrap exposes the underlying error for errors.Is/errors.As.
func (e *ExitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// GlobalFlags holds CLI flags shared across all ello subcommands.
type GlobalFlags struct {
	BaseURL       string
	URL           string
	Token         string
	InternalURL   string
	InternalToken string
	DataDir       string
	JSONMode      bool
	TextMode      bool
}

type serverDiscoveryPayload struct {
	URL       string `json:"url"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

type runAuthFilePayload struct {
	BridgeURL   string `json:"bridge_url"`
	InternalURL string `json:"internal_url"`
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

type bridgeCredentials struct {
	URL        string
	Token      string
	Headers    map[string]string
	DispatchID string
}

type cliRuntime struct {
	out    io.Writer
	errOut io.Writer
	flags  *GlobalFlags
}

func (r *cliRuntime) isJSON() bool {
	if r.flags.TextMode {
		return false
	}
	return r.flags.JSONMode
}

func (r *cliRuntime) printer() *output.Printer {
	return output.NewPrinter(r.out, r.errOut, r.isJSON(), output.DetectTTY(r.out))
}

// writeJSONOK emits payload as JSON while guaranteeing a top-level `"ok": true`
// boolean field on object responses that do not already declare `"ok"`.
func (r *cliRuntime) writeJSONOK(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return r.printer().WriteJSON(payload)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return r.printer().WriteJSON(payload)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return r.printer().WriteJSON(payload)
	}
	if _, exists := obj["ok"]; !exists {
		obj["ok"] = json.RawMessage("true")
	}
	return r.printer().WriteJSON(obj)
}

// isScopedAgentRunWithoutPublicToken reports whether the CLI is running inside
// a scoped Agent Run bridge without explicit host public credentials.
func (r *cliRuntime) isScopedAgentRunWithoutPublicToken(cmd *cobra.Command) bool {
	return r.hasBridgeConfig(cmd) && r.resolvePublicToken(cmd) == ""
}

// writeSafeLocalFile writes data atomically to path after validating path
// safety (no traversal, NUL, UNC/device prefixes, ADS, or reserved Windows
// device names) and verifying that neither parent directories nor an existing
// target file is a symlink or NTFS junction.
func writeSafeLocalFile(path string, data []byte) (string, error) {
	if err := validateLocalFilePath(path); err != nil {
		return "", err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve output path: %w", err)
	}
	parent := filepath.Dir(absPath)
	if err := assertSafeParentDirs(parent); err != nil {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("create output parent directory: %w", err)
	}
	if err := assertSafeParentDirs(parent); err != nil {
		return "", err
	}
	if fi, statErr := os.Lstat(absPath); statErr == nil {
		if err := assertNotReparseOrSymlink(absPath, fi); err != nil {
			return "", err
		}
		if fi.IsDir() {
			return "", fmt.Errorf("output path is a directory: %s", path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	tmpFile, err := os.CreateTemp(parent, ".ello-dl-*")
	if err != nil {
		return "", fmt.Errorf("create temporary output file: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("write output file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close output file: %w", err)
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("finalize output file: %w", err)
	}
	return absPath, nil
}

func (r *cliRuntime) fail(code, message, hint string, exitCode int, details map[string]any) error {
	_ = r.printer().WriteErrorWithDetails(code, message, hint, details)
	return &ExitError{
		Code:     exitCode,
		Err:      fmt.Errorf("%s: %s", code, message),
		Reported: true,
	}
}

func (r *cliRuntime) failValidation(message, hint string) error {
	return r.fail("VALIDATION_ERROR", message, hint, 2, nil)
}

func (r *cliRuntime) failAPI(err error, hint string) error {
	var apiErr *transport.APIError
	if errors.As(err, &apiErr) {
		details := make(map[string]any, len(apiErr.Details)+1)
		maps.Copy(details, apiErr.Details)
		if apiErr.Endpoint != "" {
			if _, exists := details["endpoint"]; !exists {
				details["endpoint"] = apiErr.Endpoint
			}
		}
		if len(details) == 0 {
			details = nil
		}
		resolvedHint := buildAPIErrorHint(apiErr, hint, r.hasBridgeConfig(nil))
		return r.fail(apiErr.Code, apiErr.Message, resolvedHint, 1, details)
	}
	var trErr *transport.RequestError
	if errors.As(err, &trErr) {
		details := map[string]any{
			"endpoint": trErr.Endpoint,
			"method":   trErr.Method,
			"path":     trErr.Path,
		}
		if trErr.Err != nil {
			details["cause"] = trErr.Err.Error()
		}
		switch trErr.Kind {
		case "connection_refused":
			return r.fail(
				"CONNECTION_REFUSED",
				fmt.Sprintf("Could not connect to %s (%s %s): connection refused.", trErr.Endpoint, trErr.Method, trErr.Path),
				fmt.Sprintf("Verify ello-server is running, run 'ello doctor' to check live endpoint discovery, or set ELLO_URL / --base-url. Usage: %s", hint),
				1,
				details,
			)
		case "timeout":
			return r.fail(
				"REQUEST_TIMEOUT",
				fmt.Sprintf("Request to %s (%s %s) timed out.", trErr.Endpoint, trErr.Method, trErr.Path),
				fmt.Sprintf("Check server responsiveness with 'ello doctor' or verify ELLO_URL / --base-url. Usage: %s", hint),
				1,
				details,
			)
		default:
			return r.fail(
				"REQUEST_FAILED",
				trErr.Error(),
				fmt.Sprintf("Failed to reach %s. Run 'ello doctor' and verify ELLO_URL / --base-url. Usage: %s", trErr.Endpoint, hint),
				1,
				details,
			)
		}
	}
	return r.fail("REQUEST_FAILED", err.Error(), hint, 1, nil)
}

func buildAPIErrorHint(apiErr *transport.APIError, baseHint string, inBridgeRun bool) string {
	if apiErr == nil {
		return baseHint
	}
	if apiErr.Code == "INVALID_RUN_TOKEN" {
		return fmt.Sprintf("Verify ELLO_RUN_TOKEN and ELLO_INTERNAL_URL with 'ello doctor' or re-run inside an active Ello Agent run. Usage: %s", baseHint)
	}
	if apiErr.StatusCode == http.StatusUnauthorized {
		if inBridgeRun {
			return fmt.Sprintf("Scoped Agent runs do not hold local_admin credentials for public control-plane routes; prefer internal bridge commands (e.g. 'ello whoami', 'ello bot list', 'ello items ...', 'ello workflow ...') or check 'ello doctor'. Usage: %s", baseHint)
		}
		return fmt.Sprintf("Authentication failed for %s. Run 'ello doctor' to inspect token status, or pass --token / set ELLO_API_TOKEN. Usage: %s", firstNonEmpty(apiErr.Endpoint, "control plane"), baseHint)
	}
	if apiErr.Details != nil {
		if srvHint, ok := apiErr.Details["usage_hint"].(string); ok && strings.TrimSpace(srvHint) != "" {
			return strings.TrimSpace(srvHint)
		}
	}
	return baseHint
}

func (r *cliRuntime) dataDir() string {
	if dir := strings.TrimSpace(r.flags.DataDir); dir != "" {
		return dir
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

func (r *cliRuntime) controlPlaneURL(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("base-url") {
		return strings.TrimSpace(r.flags.BaseURL)
	}
	if explicitURL := strings.TrimSpace(r.flags.URL); explicitURL != "" {
		return explicitURL
	}
	if envURL := firstEnv("ELLO_URL", "ELLO_BASE_URL"); envURL != "" {
		return envURL
	}
	if discovered := r.readLiveServerDiscoveryURL(); discovered != "" {
		return discovered
	}
	if strings.TrimSpace(r.flags.BaseURL) != "" {
		return strings.TrimSpace(r.flags.BaseURL)
	}
	return defaultControlPlaneURL
}

// readLiveServerDiscoveryURL reads $ELLO_DATA_DIR/run/server.json (defaulting
// to $ELLO_HOME/run/server.json or ~/.ello/run/server.json) if it is a safe
// regular file pointing to a valid loopback endpoint owned by a live PID.
func (r *cliRuntime) readLiveServerDiscoveryURL() string {
	absDir, err := assertSafeLocalDir(r.dataDir(), true)
	if err != nil {
		return ""
	}
	discPath := filepath.Join(absDir, "run", "server.json")
	raw, err := readSafeRegularFile(discPath, maxLocalFileBytes)
	if err != nil {
		return ""
	}
	var info serverDiscoveryPayload
	if err := json.Unmarshal(raw, &info); err != nil {
		return ""
	}
	if info.PID <= 0 {
		return ""
	}
	candidate := strings.TrimSpace(info.URL)
	if candidate == "" && info.Port > 0 && info.Port <= 65535 {
		host := strings.TrimSpace(info.Host)
		switch host {
		case "", "0.0.0.0":
			host = "127.0.0.1"
		case "::":
			host = "::1"
		}
		candidate = "http://" + net.JoinHostPort(host, strconv.Itoa(info.Port))
	}
	if candidate == "" {
		return ""
	}
	if err := transport.ValidateBaseURL(candidate, false, true); err != nil {
		return ""
	}
	if !isProcessAlive(info.PID) {
		return ""
	}
	return candidate
}

func (r *cliRuntime) resolveTokenPath() (string, error) {
	dir := r.dataDir()
	absDir, err := assertSafeLocalDir(dir, false)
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

func (r *cliRuntime) readLocalToken() (string, string, error) {
	tokPath, err := r.resolveTokenPath()
	if err != nil {
		return "", "", err
	}
	raw, err := readSafeRegularFile(tokPath, maxLocalFileBytes)
	if err != nil {
		return "", tokPath, err
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", tokPath, fmt.Errorf("api.token file %q is empty", tokPath)
	}
	return tok, tokPath, nil
}

// resolvePublicToken lazily resolves the control-plane bearer token with
// explicit --token flag taking precedence over ELLO_TOKEN / ELLO_API_TOKEN.
func (r *cliRuntime) resolvePublicToken(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("token") {
		return strings.TrimSpace(r.flags.Token)
	}
	if envTok := firstEnv("ELLO_TOKEN", "ELLO_API_TOKEN"); envTok != "" {
		return envTok
	}
	return strings.TrimSpace(r.flags.Token)
}

// hasBridgeConfig reports whether any Internal Agent Bridge endpoint, token,
// explicit run auth file, or shared ACP session auth env directory is
// configured in the current invocation.
func (r *cliRuntime) hasBridgeConfig(cmd *cobra.Command) bool {
	if r.resolveBridgeURL(cmd) != "" || r.resolveBridgeToken(cmd) != "" {
		return true
	}
	if strings.TrimSpace(os.Getenv("ELLO_RUN_AUTH_FILE")) != "" {
		return true
	}
	return strings.TrimSpace(os.Getenv("ELLO_ACP_SESSION_ENV_DIR")) != "" &&
		strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")) != ""
}

func (r *cliRuntime) publicClient(cmd *cobra.Command, hint string) (*api.Client, error) {
	baseURL := r.controlPlaneURL(cmd)
	token := r.resolvePublicToken(cmd)
	// Security invariant: only auto-load local api.token for loopback/UDS
	// targets in standalone human sessions. When running inside an Agent Run
	// (bridge config present) without an explicit --token or ELLO_API_TOKEN,
	// NEVER read local_admin api.token from disk.
	if token == "" && !r.hasBridgeConfig(cmd) && transport.IsLocalEndpoint(baseURL) {
		if diskTok, _, err := r.readLocalToken(); err == nil {
			token = diskTok
		}
	}
	tr, err := transport.NewClient(transport.Config{
		BaseURL: baseURL,
		Token:   token,
	})
	if err != nil {
		return nil, r.fail("INVALID_BASE_URL", err.Error(), hint, 1, nil)
	}
	return api.NewClient(tr), nil
}

func (r *cliRuntime) resolveBridgeCredentials(cmd *cobra.Command) (bridgeCredentials, error) {
	creds := bridgeCredentials{
		URL:     r.resolveBridgeURL(cmd),
		Token:   r.resolveBridgeToken(cmd),
		Headers: make(map[string]string, 7),
	}

	var fallbackAuth *runAuthFilePayload
	if creds.URL == "" || creds.Token == "" {
		loaded, err := loadFallbackRunAuthFile()
		if err != nil {
			return bridgeCredentials{}, err
		}
		fallbackAuth = loaded
	}
	applyFallbackBridgeAuth(&creds, fallbackAuth, cmd, r.flags)
	populateScopeHeaders(&creds, fallbackAuth)
	return creds, nil
}

// loadFallbackRunAuthFile loads scoped bridge credentials from ELLO_RUN_AUTH_FILE
// when set, or falls back to `$ELLO_ACP_SESSION_ENV_DIR/<ANTIGRAVITY_CONVERSATION_ID>.json`
// for long-lived shared `agy acp` sessions.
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

// resolveACPSessionAuthPath constructs the validated regular file path
// `$ELLO_ACP_SESSION_ENV_DIR/<ANTIGRAVITY_CONVERSATION_ID>.json`, rejecting any
// path traversal, separator, trailing dot, or reserved Windows device name.
func resolveACPSessionAuthPath() (string, error) {
	dir := strings.TrimSpace(os.Getenv("ELLO_ACP_SESSION_ENV_DIR"))
	convID := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID"))
	if dir == "" || convID == "" {
		return "", nil
	}
	if err := validateACPSessionSegment(convID); err != nil {
		return "", err
	}
	absDir, err := assertSafeLocalDir(dir, false)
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
	if isReservedWindowsName(convID) {
		return fmt.Errorf("invalid ANTIGRAVITY_CONVERSATION_ID %q: reserved device name", convID)
	}
	return nil
}

func loadACPSessionAuthFile(path string) (*runAuthFilePayload, error) {
	raw, err := readSafeRegularFile(path, maxLocalFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read ACP session auth file: %w", err)
	}
	var payload runAuthFilePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse ACP session auth file JSON: %w", err)
	}
	return &payload, nil
}

func (r *cliRuntime) resolveBridgeURL(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("internal-url") {
		return strings.TrimSpace(r.flags.InternalURL)
	}
	return firstNonEmpty(firstEnv("ELLO_INTERNAL_URL", "ELLO_BRIDGE_URL"), r.flags.InternalURL)
}

func (r *cliRuntime) resolveBridgeToken(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("internal-token") {
		return strings.TrimSpace(r.flags.InternalToken)
	}
	return firstNonEmpty(firstEnv("ELLO_INTERNAL_TOKEN", "ELLO_RUN_TOKEN"), r.flags.InternalToken)
}

func applyFallbackBridgeAuth(creds *bridgeCredentials, auth *runAuthFilePayload, cmd *cobra.Command, flags *GlobalFlags) {
	if auth != nil {
		if creds.URL == "" {
			creds.URL = firstNonEmpty(auth.InternalURL, auth.BridgeURL)
		}
		if creds.Token == "" {
			creds.Token = firstNonEmpty(auth.RunToken, auth.Token)
		}
	}
	if creds.URL == "" && cmd != nil && cmd.Flags().Changed("base-url") {
		creds.URL = strings.TrimSpace(flags.BaseURL)
	}
	if creds.Token == "" && cmd != nil && cmd.Flags().Changed("token") {
		creds.Token = strings.TrimSpace(flags.Token)
	}
}

func populateScopeHeaders(creds *bridgeCredentials, auth *runAuthFilePayload) {
	runID := strings.TrimSpace(os.Getenv("ELLO_RUN_ID"))
	sessionID := strings.TrimSpace(os.Getenv("ELLO_SESSION_ID"))
	botID := strings.TrimSpace(os.Getenv("ELLO_BOT_ID"))
	projectID := strings.TrimSpace(os.Getenv("ELLO_PROJECT_ID"))
	swarmID := strings.TrimSpace(os.Getenv("ELLO_SWARM_ID"))
	dispatchID := strings.TrimSpace(os.Getenv("ELLO_DISPATCH_ID"))
	traceparent := strings.TrimSpace(os.Getenv("TRACEPARENT"))
	tracestate := strings.TrimSpace(os.Getenv("TRACESTATE"))
	if auth != nil {
		runID = firstNonEmpty(runID, auth.RunID)
		sessionID = firstNonEmpty(sessionID, auth.SessionID)
		botID = firstNonEmpty(botID, auth.BotID)
		projectID = firstNonEmpty(projectID, auth.ProjectID)
		swarmID = firstNonEmpty(swarmID, auth.SwarmID)
		dispatchID = firstNonEmpty(dispatchID, auth.DispatchID)
		traceparent = firstNonEmpty(traceparent, auth.Traceparent)
		tracestate = firstNonEmpty(tracestate, auth.Tracestate)
	}
	setHeaderIfPresent(creds.Headers, "X-Ello-Run-Id", runID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Session-Id", sessionID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Bot-Id", botID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Project-Id", projectID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Swarm-Id", swarmID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Dispatch-Id", dispatchID)
	setHeaderIfPresent(creds.Headers, "traceparent", traceparent)
	setHeaderIfPresent(creds.Headers, "tracestate", tracestate)
	creds.DispatchID = dispatchID
}

func setHeaderIfPresent(dst map[string]string, key, val string) {
	if strings.TrimSpace(val) != "" {
		dst[key] = strings.TrimSpace(val)
	}
}

func (r *cliRuntime) bridgeClientWithTimeout(cmd *cobra.Command, hint string, timeout time.Duration) (*api.Client, bridgeCredentials, error) {
	client, creds, err := r.bridgeClient(cmd, hint)
	if err != nil {
		return nil, bridgeCredentials{}, err
	}
	if timeout > 0 {
		client = client.WithTimeout(timeout)
	}
	return client, creds, nil
}

func (r *cliRuntime) bridgeClient(cmd *cobra.Command, hint string) (*api.Client, bridgeCredentials, error) {
	creds, err := r.resolveBridgeCredentials(cmd)
	if err != nil {
		return nil, bridgeCredentials{}, r.fail(
			"MISSING_BRIDGE_CREDENTIALS",
			err.Error(),
			fmt.Sprintf("Run 'ello doctor' to inspect bridge environment variables (ELLO_INTERNAL_URL, ELLO_RUN_TOKEN). Usage: %s", hint),
			1,
			map[string]any{"required_env": []string{"ELLO_INTERNAL_URL", "ELLO_RUN_TOKEN"}},
		)
	}
	if creds.URL == "" {
		return nil, bridgeCredentials{}, r.fail(
			"MISSING_BRIDGE_CREDENTIALS",
			"ELLO_INTERNAL_URL is not configured in the current run environment.",
			fmt.Sprintf("This command requires an active Ello Agent Run bridge. Run 'ello doctor' or pass --internal-url / set ELLO_INTERNAL_URL. Usage: %s", hint),
			1,
			map[string]any{"missing": "ELLO_INTERNAL_URL"},
		)
	}
	if creds.Token == "" {
		return nil, bridgeCredentials{}, r.fail(
			"MISSING_BRIDGE_CREDENTIALS",
			"ELLO_INTERNAL_TOKEN or ELLO_RUN_TOKEN is not configured in the current run environment.",
			fmt.Sprintf("This command requires an active Ello Agent Run token. Run 'ello doctor' or pass --internal-token / set ELLO_RUN_TOKEN. Usage: %s", hint),
			1,
			map[string]any{"missing": "ELLO_RUN_TOKEN", "endpoint": creds.URL},
		)
	}
	tr, err := transport.NewClient(transport.Config{
		BaseURL:      creds.URL,
		Token:        creds.Token,
		Headers:      creds.Headers,
		RequireLocal: true,
	})
	if err != nil {
		return nil, bridgeCredentials{}, r.fail("INVALID_BRIDGE_URL", err.Error(), hint, 1, nil)
	}
	return api.NewClient(tr), creds, nil
}

func loadRunAuthFile(path string) (*runAuthFilePayload, error) {
	raw, err := readSafeRegularFile(path, maxLocalFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read ELLO_RUN_AUTH_FILE: %w", err)
	}
	var payload runAuthFilePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse ELLO_RUN_AUTH_FILE JSON: %w", err)
	}
	return &payload, nil
}

func parseJSONObjectOption(raw, flagName string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s must decode to a JSON object", flagName)
	}
	return json.RawMessage(bytes.TrimSpace([]byte(trimmed))), nil
}

func renderMapOrJSON(r *cliRuntime, data map[string]any, keys ...string) error {
	p := r.printer()
	if r.isJSON() {
		return p.WriteJSON(data)
	}
	pairs := make([][2]string, 0, len(keys))
	for _, k := range keys {
		if v, ok := data[k]; ok && v != nil {
			pairs = append(pairs, [2]string{strings.ToUpper(k), fmt.Sprint(v)})
		}
	}
	if len(pairs) == 0 {
		return p.WriteJSON(data)
	}
	return p.WriteKV(pairs)
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
