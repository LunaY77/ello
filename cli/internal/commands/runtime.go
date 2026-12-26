package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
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

const (
	defaultControlPlaneURL = "http://127.0.0.1:18421"
	maxLocalFileBytes      = 256 * 1024
	maxHandoffFileBytes    = 4096
	waitTimeoutBuffer      = 15 * time.Second
)

// ExitError carries an explicit semantic process exit code for a command
// failure that has already been rendered through output.Printer.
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
	Fields        string
	DryRun        bool
	JSONMode      bool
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
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	DispatchID string
}

// callerContext summarizes the resolved authentication identity for unified /v1/ requests.
type callerContext struct {
	IsAgentRun bool
	BaseURL    string
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	DispatchID string
}

// resultOptions customizes output projection, 16 KiB truncation hints, and
// caller-aware inline guidance.
type resultOptions struct {
	NextCursor  string
	NextCommand string
	Guidance    string
	NextActions []output.NextAction
	MaxBytes    int
}

type cliRuntime struct {
	out    io.Writer
	errOut io.Writer
	flags  *GlobalFlags
}

func (r *cliRuntime) printer() *output.Printer {
	return output.NewPrinter(r.out, r.errOut)
}

func (r *cliRuntime) isDryRun() bool {
	return r.flags != nil && r.flags.DryRun
}

// writeResult guarantees top-level `"ok": true` (unless `"ok"` is already set),
// injects optional guidance/next_actions, applies global `--fields` projection,
// enforces the 16 KiB truncation budget, and writes compact single-line JSON.
func (r *cliRuntime) writeResult(cmd *cobra.Command, payload any, opts ...resultOptions) error {
	var opt resultOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	var fields []string
	if r.flags != nil && strings.TrimSpace(r.flags.Fields) != "" {
		parsed, err := output.ParseFields(r.flags.Fields)
		if err != nil {
			return r.failValidation(err.Error(), "Pass comma-separated field paths such as --fields id,title,owner.name")
		}
		fields = parsed
	}

	enriched := enrichJSONObject(payload, opt)

	if len(fields) > 0 {
		projected, err := output.ProjectFields(enriched, fields)
		if err != nil {
			return r.failValidation(err.Error(), "Verify --fields syntax (comma-separated dot paths).")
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
		return r.printer().WriteJSON(enriched)
	}
	return r.printer().WriteJSON(bounded)
}

func enrichJSONObject(payload any, opt resultOptions) any {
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

// emitDryRun validates locally and prints the planned HTTP request JSON without
// dialing the network or performing any side effects.
func (r *cliRuntime) emitDryRun(cmd *cobra.Command, method, reqPath string, query url.Values, headers map[string]string, body any) error {
	if err := validateDryRunPath(reqPath); err != nil {
		return r.failValidation(err.Error(), "Check command arguments.")
	}
	reqObj := map[string]any{
		"method": method,
		"path":   reqPath,
	}
	if len(query) > 0 {
		qMap := make(map[string]string, len(query))
		for k, vals := range query {
			if err := validateNoControlChars(k, "query key"); err != nil {
				return r.failValidation(err.Error(), "Check command arguments.")
			}
			if len(vals) > 0 {
				if err := validateNoControlChars(vals[0], "query."+k); err != nil {
					return r.failValidation(err.Error(), "Check command arguments.")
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
			if err := validateNoControlChars(k, "header"); err != nil {
				return r.failValidation(err.Error(), "Check command arguments.")
			}
			if err := validateNoControlChars(v, "header."+k); err != nil {
				return r.failValidation(err.Error(), "Check command arguments.")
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
	return r.writeResult(cmd, map[string]any{
		"ok":      true,
		"dry_run": true,
		"request": reqObj,
	})
}

// isAgentRunEnv reports whether ANY Agent Run environment marker or bridge
// flag is present. Fail-Closed invariant: whenever this returns true, the CLI
// MUST NEVER fall back to reading host `$ELLO_DATA_DIR/api.token` from disk or
// allow host-only commands to run.
func (r *cliRuntime) isAgentRunEnv(cmd *cobra.Command) bool {
	if cmd != nil && (cmd.Flags().Changed("internal-url") || cmd.Flags().Changed("internal-token")) {
		return true
	}
	if strings.TrimSpace(r.flags.InternalURL) != "" || strings.TrimSpace(r.flags.InternalToken) != "" {
		return true
	}
	for _, key := range []string{
		"ELLO_RUN_TOKEN",
		"ELLO_AGENT_RUN_TOKEN",
		"ELLO_INTERNAL_TOKEN",
		"ELLO_BRIDGE_TOKEN",
		"ELLO_INTERNAL_URL",
		"ELLO_BRIDGE_URL",
		"ELLO_SESSION_ID",
		"ELLO_BOT_ID",
		"ELLO_RUN_ID",
		"ELLO_DISPATCH_ID",
		"ELLO_SWARM_ID",
		"ELLO_RUN_AUTH_FILE",
		"ELLO_ACP_SESSION_ENV_DIR",
	} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

// isAgentRunToken reports whether tok uses the scoped Agent Run token prefix.
func isAgentRunToken(tok string) bool {
	return strings.HasPrefix(strings.TrimSpace(tok), "ert_")
}

// isHostRestricted reports whether the caller is inside an Agent Run
// environment or supplied a scoped ert_* token via host credential flags.
// Host-only commands MUST reject with HOST_TOKEN_REQUIRED (exit 3) whenever
// this returns true, regardless of --token or --dry-run flags.
func (r *cliRuntime) isHostRestricted(cmd *cobra.Command) bool {
	return r.isAgentRunEnv(cmd) || isAgentRunToken(r.resolvePublicToken(cmd))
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

func (r *cliRuntime) failDetail(detail output.ErrorDetail, exitCode int) error {
	_ = r.printer().WriteError(detail)
	return &ExitError{
		Code:     exitCode,
		Err:      fmt.Errorf("%s: %s", detail.Code, detail.Message),
		Reported: true,
	}
}

func (r *cliRuntime) fail(code, message, hint string, exitCode int, details map[string]any) error {
	return r.failDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}, exitCode)
}

func (r *cliRuntime) failValidation(message, hint string) error {
	return r.fail("VALIDATION_ERROR", message, hint, output.ExitValidation, nil)
}

func (r *cliRuntime) failAuth(code, message, hint string, details map[string]any) error {
	return r.failDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
		NextActions: []output.NextAction{
			{Command: "ello doctor --ping", Description: "Inspect credentials and live server connectivity"},
		},
	}, output.ExitAuth)
}

func (r *cliRuntime) failHostOnly(cmdName, hint string) error {
	return r.failDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI("HOST_TOKEN_REQUIRED"),
		Code:      "HOST_TOKEN_REQUIRED",
		Message:   fmt.Sprintf("%s requires host control-plane credentials and cannot run with a scoped Agent Run token.", cmdName),
		Hint:      hint,
		Retryable: false,
		Guidance:  "This command is restricted to host operators. Inside an Agent Run, use scoped commands such as 'ello whoami', 'ello items', 'ello delegate', 'ello terminal', or 'ello approvals'.",
		NextActions: []output.NextAction{
			{Command: "ello whoami", Description: "Inspect current Agent Run identity and allowed scopes"},
		},
	}, output.ExitAuth)
}

func (r *cliRuntime) failConflict(code, message, hint string, details map[string]any) error {
	return r.failDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}, output.ExitConflict)
}

func (r *cliRuntime) failNotFound(code, message, hint string, details map[string]any) error {
	return r.failDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}, output.ExitNotFound)
}

func (r *cliRuntime) failAPI(err error, hint string) error {
	var valErr *transport.InputValidationError
	if errors.As(err, &valErr) {
		return r.failValidation(valErr.Error(), hint)
	}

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
		inAgentRun := r.isAgentRunEnv(nil)
		resolvedHint := buildAPIErrorHint(apiErr, hint, inAgentRun)
		exitCode := classifyAPIExitCode(apiErr)
		guidance, actions := buildAPIErrorGuidance(apiErr, inAgentRun)
		return r.failDetail(output.ErrorDetail{
			Type:              output.ErrorTypeURI(apiErr.Code),
			Code:              apiErr.Code,
			Message:           apiErr.Message,
			Hint:              resolvedHint,
			Retryable:         apiErr.Retryable,
			RetryAfterSeconds: apiErr.RetryAfterSeconds,
			Details:           details,
			Guidance:          guidance,
			NextActions:       actions,
		}, exitCode)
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
		actions := []output.NextAction{
			{Command: "ello doctor --ping", Description: "Diagnose live server discovery and reachability"},
		}
		switch trErr.Kind {
		case "connection_refused":
			return r.failDetail(output.ErrorDetail{
				Type:        output.ErrorTypeURI("CONNECTION_REFUSED"),
				Code:        "CONNECTION_REFUSED",
				Message:     fmt.Sprintf("Could not connect to %s (%s %s): connection refused.", trErr.Endpoint, trErr.Method, trErr.Path),
				Hint:        fmt.Sprintf("Verify ello-server is running, run 'ello doctor --ping', or set ELLO_URL / --base-url. Usage: %s", hint),
				Retryable:   true,
				Details:     details,
				NextActions: actions,
			}, output.ExitRuntime)
		case "timeout":
			return r.failDetail(output.ErrorDetail{
				Type:        output.ErrorTypeURI("REQUEST_TIMEOUT"),
				Code:        "REQUEST_TIMEOUT",
				Message:     fmt.Sprintf("Request to %s (%s %s) timed out.", trErr.Endpoint, trErr.Method, trErr.Path),
				Hint:        fmt.Sprintf("Check server responsiveness with 'ello doctor --ping' or verify ELLO_URL / --base-url. Usage: %s", hint),
				Retryable:   true,
				Details:     details,
				NextActions: actions,
			}, output.ExitRuntime)
		default:
			return r.failDetail(output.ErrorDetail{
				Type:        output.ErrorTypeURI("REQUEST_FAILED"),
				Code:        "REQUEST_FAILED",
				Message:     trErr.Error(),
				Hint:        fmt.Sprintf("Failed to reach %s. Run 'ello doctor --ping' and verify ELLO_URL / --base-url. Usage: %s", trErr.Endpoint, hint),
				Retryable:   true,
				Details:     details,
				NextActions: actions,
			}, output.ExitRuntime)
		}
	}
	return r.fail("REQUEST_FAILED", err.Error(), hint, output.ExitRuntime, nil)
}

func classifyAPIExitCode(apiErr *transport.APIError) int {
	if apiErr == nil {
		return output.ExitRuntime
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType:
		return output.ExitValidation
	case http.StatusUnauthorized, http.StatusForbidden:
		return output.ExitAuth
	case http.StatusNotFound:
		return output.ExitNotFound
	case http.StatusConflict:
		return output.ExitConflict
	default:
		switch apiErr.Code {
		case "HOST_TOKEN_REQUIRED", "MISSING_AUTH", "UNAUTHORIZED", "FORBIDDEN", "INVALID_RUN_TOKEN", "SWARM_SCOPE_FORBIDDEN":
			return output.ExitAuth
		case "RESOURCE_NOT_FOUND", "MEMORY_NOT_FOUND":
			return output.ExitNotFound
		case "REVISION_CONFLICT", "ETAG_CONFLICT", "CONFLICT", "STALE_DISPATCH", "IDEMPOTENCY_CONFLICT":
			return output.ExitConflict
		case "VALIDATION_ERROR", "INVALID_REQUEST", "INVALID_ARGS":
			return output.ExitValidation
		default:
			return output.ExitRuntime
		}
	}
}

func buildAPIErrorGuidance(apiErr *transport.APIError, inAgentRun bool) (string, []output.NextAction) {
	if apiErr == nil {
		return "", nil
	}
	switch apiErr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		if inAgentRun {
			return "Request denied for the active Agent Run scope. Inspect your allowed scopes with 'ello whoami'.", []output.NextAction{
				{Command: "ello whoami", Description: "Inspect current Agent Run identity and scopes"},
			}
		}
		return "Authentication or authorization failed. Verify credentials with 'ello doctor --ping'.", []output.NextAction{
			{Command: "ello doctor --ping", Description: "Check credentials and endpoint reachability"},
		}
	case http.StatusConflict:
		return "Resource state changed concurrently or conflicted with a safety fence. Re-read the latest resource state before retrying.", nil
	default:
		return "", nil
	}
}

func buildAPIErrorHint(apiErr *transport.APIError, baseHint string, inAgentRun bool) string {
	if apiErr == nil {
		return baseHint
	}
	if apiErr.Code == "INVALID_RUN_TOKEN" {
		return fmt.Sprintf("Verify ELLO_RUN_TOKEN with 'ello doctor --ping' or re-run inside an active Ello Agent run. Usage: %s", baseHint)
	}
	if apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden {
		if inAgentRun {
			return fmt.Sprintf("Scoped Agent runs hold least-privilege /v1/ tokens; check allowed scopes with 'ello whoami' or 'ello doctor --ping'. Usage: %s", baseHint)
		}
		return fmt.Sprintf("Authentication failed for %s. Run 'ello doctor --ping' to inspect token status, or pass --token / set ELLO_API_TOKEN. Usage: %s", firstNonEmpty(apiErr.Endpoint, "control plane"), baseHint)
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

type discoveryInfo struct {
	Found bool   `json:"found"`
	Path  string `json:"path"`
	URL   string `json:"url,omitempty"`
	PID   int    `json:"pid,omitempty"`
	Alive bool   `json:"alive"`
	Error string `json:"error,omitempty"`
}

func (r *cliRuntime) inspectLiveServerDiscovery() discoveryInfo {
	absDir, err := assertSafeLocalDir(r.dataDir(), true)
	if err != nil {
		return discoveryInfo{Found: false, Path: filepath.Join(r.dataDir(), "run", "server.json")}
	}
	discPath := filepath.Join(absDir, "run", "server.json")
	info := discoveryInfo{Path: discPath}
	raw, err := readSafeRegularFile(discPath, maxLocalFileBytes)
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
		info.Alive = isProcessAlive(payload.PID)
	}
	return info
}

// readLiveServerDiscoveryURL reads $ELLO_DATA_DIR/run/server.json if it is a
// safe regular file pointing to a valid loopback endpoint owned by a live PID.
func (r *cliRuntime) readLiveServerDiscoveryURL() string {
	info := r.inspectLiveServerDiscovery()
	if info.Found && info.Alive && info.Error == "" {
		return info.URL
	}
	return ""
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

// resolvePublicToken lazily resolves the explicit host control-plane bearer
// token with --token taking precedence over ELLO_TOKEN / ELLO_API_TOKEN.
func (r *cliRuntime) resolvePublicToken(cmd *cobra.Command) string {
	if cmd != nil && cmd.Flags().Changed("token") {
		return strings.TrimSpace(r.flags.Token)
	}
	if envTok := firstEnv("ELLO_TOKEN", "ELLO_API_TOKEN"); envTok != "" {
		return envTok
	}
	return strings.TrimSpace(r.flags.Token)
}

// v1Client constructs the unified /v1/ API client with strict Fail-Closed
// credential boundaries:
//   - Explicit --token / ELLO_API_TOKEN runs in host operator mode.
//   - Any Agent Run marker (ELLO_RUN_TOKEN, ELLO_INTERNAL_URL, ELLO_SESSION_ID,
//     ELLO_BOT_ID, ELLO_RUN_ID, ELLO_RUN_AUTH_FILE, ACP session env) enters
//     scoped Agent Run mode using the ert_ run token against loopback /v1/,
//     NEVER falling back to host disk api.token (exit 3 if incomplete).
//   - Standalone host shells auto-discover $ELLO_DATA_DIR/run/server.json and
//     load local api.token for loopback/UDS endpoints (exit 3 if missing).
func (r *cliRuntime) v1Client(cmd *cobra.Command, hint string) (*api.Client, callerContext, error) {
	return r.v1ClientWithTimeout(cmd, hint, 0)
}

func (r *cliRuntime) hasExplicitControlPlaneURL(cmd *cobra.Command) bool {
	if cmd != nil && cmd.Flags().Changed("base-url") {
		return true
	}
	if strings.TrimSpace(r.flags.URL) != "" {
		return true
	}
	if firstEnv("ELLO_URL", "ELLO_BASE_URL") != "" {
		return true
	}
	return r.readLiveServerDiscoveryURL() != ""
}

func (r *cliRuntime) v1ClientWithTimeout(cmd *cobra.Command, hint string, timeout time.Duration) (*api.Client, callerContext, error) {
	baseURL := r.controlPlaneURL(cmd)
	if err := validateNoControlChars(baseURL, "--base-url"); err != nil {
		return nil, callerContext{}, r.failValidation(err.Error(), hint)
	}

	if r.isAgentRunEnv(cmd) {
		creds, err := r.resolveBridgeCredentials(cmd)
		if err != nil {
			return nil, callerContext{}, r.failAuth(
				"AGENT_AUTH_INCOMPLETE",
				fmt.Sprintf("Incomplete Agent Run credentials: %v", err),
				fmt.Sprintf("Agent Run environments never fall back to host api.token. Verify ELLO_RUN_TOKEN or run 'ello doctor --ping'. Usage: %s", hint),
				map[string]any{"required_env": []string{"ELLO_RUN_TOKEN", "ELLO_URL"}},
			)
		}
		if creds.Token == "" {
			return nil, callerContext{}, r.failAuth(
				"MISSING_AUTH",
				"Agent Run environment detected (e.g. ELLO_SESSION_ID / ELLO_BOT_ID / ELLO_INTERNAL_URL) without ELLO_RUN_TOKEN; refusing to read host api.token.",
				fmt.Sprintf("Provide a valid ELLO_RUN_TOKEN (ert_*) inside an active Agent Run, or clear Agent Run env vars for standalone host usage. Usage: %s", hint),
				map[string]any{"missing": "ELLO_RUN_TOKEN", "fail_closed": true},
			)
		}
		targetURL := baseURL
		if (cmd != nil && cmd.Flags().Changed("internal-url")) || (!r.hasExplicitControlPlaneURL(cmd) && creds.URL != "") {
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
			return nil, callerContext{}, r.failAuth(
				"INVALID_AGENT_ENDPOINT",
				err.Error(),
				fmt.Sprintf("Agent Run tokens (ert_*) are restricted to local loopback HTTP or UDS endpoints. Usage: %s", hint),
				nil,
			)
		}
		return api.NewClient(tr), callerContext{
			IsAgentRun: true,
			BaseURL:    targetURL,
			RunID:      creds.RunID,
			SessionID:  creds.SessionID,
			BotID:      creds.BotID,
			ProjectID:  creds.ProjectID,
			DispatchID: creds.DispatchID,
		}, nil
	}

	explicitToken := r.resolvePublicToken(cmd)
	if explicitToken != "" {
		if isAgentRunToken(explicitToken) {
			return nil, callerContext{}, r.failAuth(
				"HOST_TOKEN_REQUIRED",
				"Scoped Agent Run tokens (ert_*) cannot be used as host control-plane tokens.",
				fmt.Sprintf("Pass a host operator token via --token / ELLO_API_TOKEN, or set ELLO_RUN_TOKEN for Agent Run commands. Usage: %s", hint),
				map[string]any{"token_prefix": "ert_"},
			)
		}
		tr, err := transport.NewClient(transport.Config{
			BaseURL: baseURL,
			Token:   explicitToken,
			Timeout: timeout,
		})
		if err != nil {
			return nil, callerContext{}, r.fail("INVALID_BASE_URL", err.Error(), hint, output.ExitValidation, nil)
		}
		return api.NewClient(tr), callerContext{IsAgentRun: false, BaseURL: baseURL}, nil
	}

	// Standalone host mode: load local api.token for loopback/UDS targets.
	var token string
	if transport.IsLocalEndpoint(baseURL) {
		diskTok, tokPath, err := r.readLocalToken()
		if err != nil {
			return nil, callerContext{}, r.failAuth(
				"MISSING_AUTH",
				fmt.Sprintf("Local control-plane token unavailable at %s: %v", tokPath, err),
				fmt.Sprintf("Start ello-server first, or pass --token / set ELLO_API_TOKEN. Usage: %s", hint),
				map[string]any{"token_path": tokPath},
			)
		}
		token = diskTok
	} else {
		return nil, callerContext{}, r.failAuth(
			"MISSING_AUTH",
			fmt.Sprintf("Remote control-plane endpoint %s requires explicit --token or ELLO_API_TOKEN.", baseURL),
			fmt.Sprintf("Pass --token <bearer> or set ELLO_API_TOKEN. Usage: %s", hint),
			map[string]any{"endpoint": baseURL},
		)
	}

	tr, err := transport.NewClient(transport.Config{
		BaseURL: baseURL,
		Token:   token,
		Timeout: timeout,
	})
	if err != nil {
		return nil, callerContext{}, r.fail("INVALID_BASE_URL", err.Error(), hint, output.ExitValidation, nil)
	}
	return api.NewClient(tr), callerContext{IsAgentRun: false, BaseURL: baseURL}, nil
}

// requireHostV1Client enforces that a host-only control-plane command cannot
// run inside an Agent Run environment or with an ert_* Agent Run token.
func (r *cliRuntime) requireHostV1Client(cmd *cobra.Command, cmdName, hint string) (*api.Client, error) {
	if r.isHostRestricted(cmd) {
		return nil, r.failHostOnly(cmdName, hint)
	}
	client, _, err := r.v1Client(cmd, hint)
	return client, err
}

// resolveCallerIdentity fills missing BotID / SessionID / ProjectID from
// GET /v1/whoami when running inside an Agent Run where only ELLO_RUN_TOKEN
// is exported.
func (r *cliRuntime) resolveCallerIdentity(ctx context.Context, client *api.Client, caller *callerContext) error {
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
			caller.ProjectID = strings.TrimSpace(who.Session.ProjectId)
		}
	}
	if caller.DispatchID == "" {
		caller.DispatchID = strings.TrimSpace(who.DispatchId)
	}
	if caller.RunID == "" {
		caller.RunID = strings.TrimSpace(who.RunId)
	}
	return nil
}

func (r *cliRuntime) resolveBridgeCredentials(cmd *cobra.Command) (bridgeCredentials, error) {
	creds := bridgeCredentials{
		URL:     r.resolveBridgeURL(cmd),
		Token:   r.resolveBridgeToken(cmd),
		Headers: make(map[string]string, 8),
	}

	var fallbackAuth *runAuthFilePayload
	if creds.URL == "" || creds.Token == "" || strings.TrimSpace(os.Getenv("ELLO_BOT_ID")) == "" || strings.TrimSpace(os.Getenv("ELLO_SESSION_ID")) == "" {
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
	return firstNonEmpty(
		firstEnv("ELLO_INTERNAL_TOKEN", "ELLO_RUN_TOKEN", "ELLO_BRIDGE_TOKEN", "ELLO_AGENT_RUN_TOKEN"),
		r.flags.InternalToken,
	)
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

// bridgeClient constructs a client targeting the local Internal Agent Bridge.
// Used exclusively for routes that remain on the internal bridge (`ask`,
// `bot create --offer`, `bot soul propose-edit`, and `browser` actions).
func (r *cliRuntime) bridgeClient(cmd *cobra.Command, hint string) (*api.Client, bridgeCredentials, error) {
	creds, err := r.resolveBridgeCredentials(cmd)
	if err != nil {
		return nil, bridgeCredentials{}, r.failAuth(
			"MISSING_BRIDGE_CREDENTIALS",
			err.Error(),
			fmt.Sprintf("Run 'ello doctor --ping' to inspect bridge environment variables (ELLO_INTERNAL_URL, ELLO_RUN_TOKEN). Usage: %s", hint),
			map[string]any{"required_env": []string{"ELLO_INTERNAL_URL", "ELLO_RUN_TOKEN"}},
		)
	}
	if creds.URL == "" {
		return nil, bridgeCredentials{}, r.failAuth(
			"MISSING_BRIDGE_CREDENTIALS",
			"ELLO_INTERNAL_URL is not configured in the current run environment.",
			fmt.Sprintf("This command requires an active Ello Agent Run bridge. Run 'ello doctor --ping' or pass --internal-url / set ELLO_INTERNAL_URL. Usage: %s", hint),
			map[string]any{"missing": "ELLO_INTERNAL_URL"},
		)
	}
	if creds.Token == "" {
		return nil, bridgeCredentials{}, r.failAuth(
			"MISSING_BRIDGE_CREDENTIALS",
			"ELLO_RUN_TOKEN is not configured in the current run environment.",
			fmt.Sprintf("This command requires an active Ello Agent Run token. Run 'ello doctor --ping' or pass --internal-token / set ELLO_RUN_TOKEN. Usage: %s", hint),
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
		return nil, bridgeCredentials{}, r.fail("INVALID_BRIDGE_URL", err.Error(), hint, output.ExitValidation, nil)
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
