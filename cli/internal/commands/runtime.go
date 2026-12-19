package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	Token         string
	InternalURL   string
	InternalToken string
	DataDir       string
	JSONMode      bool
	TextMode      bool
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
		return r.fail(apiErr.Code, apiErr.Message, hint, 1, apiErr.Details)
	}
	return r.fail("REQUEST_FAILED", err.Error(), hint, 1, nil)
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
	if envURL := firstEnv("ELLO_URL", "ELLO_BASE_URL"); envURL != "" {
		return envURL
	}
	if strings.TrimSpace(r.flags.BaseURL) != "" {
		return strings.TrimSpace(r.flags.BaseURL)
	}
	return defaultControlPlaneURL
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
// or run auth file is configured in the current invocation.
func (r *cliRuntime) hasBridgeConfig(cmd *cobra.Command) bool {
	if r.resolveBridgeURL(cmd) != "" || r.resolveBridgeToken(cmd) != "" {
		return true
	}
	return strings.TrimSpace(os.Getenv("ELLO_RUN_AUTH_FILE")) != ""
}

func (r *cliRuntime) publicClient(cmd *cobra.Command, hint string) (*api.Client, error) {
	baseURL := r.controlPlaneURL(cmd)
	token := r.resolvePublicToken(cmd)
	// Only auto-load local api.token for loopback or unix socket targets so
	// local admin credentials are never sent to remote hosts automatically.
	if token == "" && transport.IsLocalEndpoint(baseURL) {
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
		if authPath := strings.TrimSpace(os.Getenv("ELLO_RUN_AUTH_FILE")); authPath != "" {
			loaded, err := loadRunAuthFile(authPath)
			if err != nil {
				return bridgeCredentials{}, err
			}
			fallbackAuth = loaded
		}
	}
	applyFallbackBridgeAuth(&creds, fallbackAuth, cmd, r.flags)
	populateScopeHeaders(&creds, fallbackAuth)
	return creds, nil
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
	dispatchID := strings.TrimSpace(os.Getenv("ELLO_DISPATCH_ID"))
	traceparent := strings.TrimSpace(os.Getenv("TRACEPARENT"))
	tracestate := strings.TrimSpace(os.Getenv("TRACESTATE"))
	if auth != nil {
		runID = firstNonEmpty(runID, auth.RunID)
		sessionID = firstNonEmpty(sessionID, auth.SessionID)
		botID = firstNonEmpty(botID, auth.BotID)
		projectID = firstNonEmpty(projectID, auth.ProjectID)
		dispatchID = firstNonEmpty(dispatchID, auth.DispatchID)
		traceparent = firstNonEmpty(traceparent, auth.Traceparent)
		tracestate = firstNonEmpty(tracestate, auth.Tracestate)
	}
	setHeaderIfPresent(creds.Headers, "X-Ello-Run-Id", runID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Session-Id", sessionID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Bot-Id", botID)
	setHeaderIfPresent(creds.Headers, "X-Ello-Project-Id", projectID)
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

func (r *cliRuntime) bridgeClient(cmd *cobra.Command, hint string) (*api.Client, bridgeCredentials, error) {
	creds, err := r.resolveBridgeCredentials(cmd)
	if err != nil {
		return nil, bridgeCredentials{}, r.fail("MISSING_BRIDGE_CREDENTIALS", err.Error(), hint, 1, nil)
	}
	if creds.URL == "" {
		return nil, bridgeCredentials{}, r.fail(
			"MISSING_BRIDGE_CREDENTIALS",
			"ELLO_INTERNAL_URL is not configured in the current run environment.",
			hint,
			1,
			nil,
		)
	}
	if creds.Token == "" {
		return nil, bridgeCredentials{}, r.fail(
			"MISSING_BRIDGE_CREDENTIALS",
			"ELLO_INTERNAL_TOKEN or ELLO_RUN_TOKEN is not configured in the current run environment.",
			hint,
			1,
			nil,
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
