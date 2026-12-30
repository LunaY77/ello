package clictx

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// ExitError carries an explicit 7-tier semantic process exit code for a
// command failure that has already been rendered through output.Printer.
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

// CLIError represents a structured domain or validation error returned by a
// command handler before the central Runtime.Run wrapper formats it into a
// flat RFC 9457 ProblemDetail stderr payload and 7-tier semantic exit code.
type CLIError struct {
	Detail   output.ProblemDetail
	ExitCode int
	Cause    error
}

// Error implements the error interface.
func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail.Code != "" && e.Detail.Detail != "" {
		return fmt.Sprintf("%s: %s", e.Detail.Code, e.Detail.Detail)
	}
	if e.Detail.Detail != "" {
		return e.Detail.Detail
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "command failed"
}

// Unwrap exposes the wrapped cause when present.
func (e *CLIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// apiErrorWrapper explicitly marks an API/transport error for mapping via FailAPI.
type apiErrorWrapper struct {
	err error
}

func (w *apiErrorWrapper) Error() string {
	if w == nil || w.err == nil {
		return ""
	}
	return w.err.Error()
}

func (w *apiErrorWrapper) Unwrap() error {
	if w == nil {
		return nil
	}
	return w.err
}

// ValidationErr creates a common.validation_error mapped to semantic exit code 2.
func ValidationErr(message string) error {
	problem, exitCode := output.NewProblem(output.CodeValidationError, message)
	return &CLIError{
		Detail:   problem,
		ExitCode: exitCode,
	}
}

// InvalidRequestErr creates a common.invalid_request error mapped to semantic exit code 2.
func InvalidRequestErr(message, hint string, details map[string]any) error {
	problem, exitCode := output.NewProblem(output.CodeInvalidRequest, message)
	problem.Hint = hint
	problem.Details = details
	return &CLIError{
		Detail:   problem,
		ExitCode: exitCode,
	}
}

// ValidationCodeErr creates a validation-class canonical error mapped to exit code 2.
func ValidationCodeErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeValidationError
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	return &CLIError{
		Detail:   problem,
		ExitCode: output.ExitValidation,
	}
}

// HostIdentityErr creates a common.validation_error (exit code 2) when a
// command requiring Bot/Session identity is invoked in standalone host mode
// (without ELLO_RUN_TOKEN), emitting the exact copyable flags supported by
// that command.
func HostIdentityErr(missingFlags, example string) error {
	return ValidationCodeErr(
		output.CodeValidationError,
		fmt.Sprintf("Standalone host mode (no ELLO_RUN_TOKEN) requires %s.", missingFlags),
		fmt.Sprintf("Pass %s in standalone host mode, e.g.: %s", missingFlags, example),
		map[string]any{
			"reason":         "missing_host_identity",
			"required_flags": missingFlags,
		},
	)
}

// AuthErr creates an authentication or scope error mapped to semantic exit code 3.
func AuthErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeAuthUnauthenticated
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	problem.NextActions = []output.NextAction{
		{Command: "ello doctor --ping", Description: "Inspect credentials and live server connectivity"},
	}
	return &CLIError{
		Detail:   problem,
		ExitCode: output.ExitAuth,
	}
}

// ForbiddenErr creates an auth.forbidden error mapped to semantic exit code 3.
func ForbiddenErr(message string) error {
	return AuthErr(output.CodeAuthForbidden, message, "", nil)
}

// HostOnlyErr creates an auth.host_token_required error mapped to semantic exit code 3.
func HostOnlyErr(cmdName string) error {
	problem, exitCode := output.NewProblem(
		output.CodeAuthHostTokenRequired,
		fmt.Sprintf("%s requires host control-plane credentials and cannot run with a scoped Agent Run token.", cmdName),
	)
	problem.Guidance = "This command is restricted to host operators. Inside an Agent Run, use scoped commands such as 'ello whoami', 'ello items', 'ello delegate', 'ello terminal', or 'ello approvals'."
	problem.NextActions = []output.NextAction{
		{Command: "ello whoami", Description: "Inspect current Agent Run identity and allowed scopes"},
	}
	return &CLIError{
		Detail:   problem,
		ExitCode: exitCode,
	}
}

// NotFoundErr creates a common.not_found error mapped to semantic exit code 4.
func NotFoundErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeNotFound
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	return &CLIError{
		Detail:   problem,
		ExitCode: output.ExitNotFound,
	}
}

// ConflictErr creates a conflict or missing-confirmation error mapped to exit code 5.
func ConflictErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeConflict
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	return &CLIError{
		Detail:   problem,
		ExitCode: output.ExitConflict,
	}
}

// RetryableErr creates a non-409 retryable fault mapped to semantic exit code 6.
func RetryableErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeUpstreamError
	}
	problem, _ := output.NewProblem(code, message)
	problem.Retryable = true
	problem.Hint = hint
	problem.Details = details
	return &CLIError{
		Detail:   problem,
		ExitCode: output.ExitRetryable,
	}
}

// RuntimeErr creates a non-retryable internal/runtime failure mapped to exit code 1.
func RuntimeErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeInternalError
	}
	problem, _ := output.NewProblem(code, message)
	problem.Retryable = false
	problem.Hint = hint
	problem.Details = details
	return &CLIError{
		Detail:   problem,
		ExitCode: output.ExitRuntime,
	}
}

// DetailErr creates a semantic error from a populated flat RFC 9457 ProblemDetail.
func DetailErr(detail output.ProblemDetail, exitCode int) error {
	return &CLIError{
		Detail:   detail,
		ExitCode: exitCode,
	}
}

// APIErr wraps an API or transport error for centralized mapping in Runtime.Run.
func APIErr(err error) error {
	if err == nil {
		return nil
	}
	return &apiErrorWrapper{err: err}
}

// Run wraps a Cobra RunE command handler so returning any plain Go error
// (validation, semantic CLIError, or transport/API error) is uniformly mapped
// to a flat RFC 9457 stderr payload and 7-tier semantic exit code (0..6).
func (r *Runtime) Run(hint string, fn func(cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		return r.HandleError(fn(cmd, args), hint)
	}
}

// HandleError renders err onto stderr as a flat RFC 9457 ProblemDetail and
// returns an ExitError with Reported=true unless err is nil or already reported.
func (r *Runtime) HandleError(err error, hint string) error {
	if err == nil {
		return nil
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) && exitErr.Reported {
		return err
	}
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		detail := cliErr.Detail
		if strings.TrimSpace(detail.Hint) == "" {
			detail.Hint = hint
		}
		if strings.TrimSpace(detail.Type) == "" && strings.TrimSpace(detail.Code) != "" {
			detail.Type = output.ErrorTypeURI(detail.Code)
		}
		return r.FailDetail(detail, cliErr.ExitCode)
	}
	var apiWrap *apiErrorWrapper
	if errors.As(err, &apiWrap) {
		return r.FailAPI(apiWrap.err, hint)
	}
	return r.FailAPI(err, hint)
}

// FailDetail emits problem to stderr and returns a reported ExitError.
func (r *Runtime) FailDetail(problem output.ProblemDetail, exitCode int) error {
	_ = r.Printer().WriteError(problem)
	return &ExitError{
		Code:     exitCode,
		Err:      fmt.Errorf("%s: %s", problem.Code, problem.Detail),
		Reported: true,
	}
}

// Fail emits a flat RFC 9457 error payload with the given canonical code and exit code.
func (r *Runtime) Fail(code, message, hint string, exitCode int, details map[string]any) error {
	problem, defaultExit := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	if exitCode <= 0 {
		exitCode = defaultExit
	}
	return r.FailDetail(problem, exitCode)
}

// FailValidation emits a common.validation_error payload with exit code 2.
func (r *Runtime) FailValidation(message, hint string) error {
	return r.Fail(output.CodeValidationError, message, hint, output.ExitValidation, nil)
}

// FailAuth emits an authentication/authorization error payload with exit code 3.
func (r *Runtime) FailAuth(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeAuthUnauthenticated
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	problem.NextActions = []output.NextAction{
		{Command: "ello doctor --ping", Description: "Inspect credentials and live server connectivity"},
	}
	return r.FailDetail(problem, output.ExitAuth)
}

// FailHostOnly emits auth.host_token_required with exit code 3.
func (r *Runtime) FailHostOnly(cmdName, hint string) error {
	problem, exitCode := output.NewProblem(
		output.CodeAuthHostTokenRequired,
		fmt.Sprintf("%s requires host control-plane credentials and cannot run with a scoped Agent Run token.", cmdName),
	)
	problem.Hint = hint
	problem.Guidance = "This command is restricted to host operators. Inside an Agent Run, use scoped commands such as 'ello whoami', 'ello items', 'ello delegate', 'ello terminal', or 'ello approvals'."
	problem.NextActions = []output.NextAction{
		{Command: "ello whoami", Description: "Inspect current Agent Run identity and allowed scopes"},
	}
	return r.FailDetail(problem, exitCode)
}

// FailConflict emits a conflict error payload with exit code 5.
func (r *Runtime) FailConflict(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeConflict
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	return r.FailDetail(problem, output.ExitConflict)
}

// FailNotFound emits a missing-resource error payload with exit code 4.
func (r *Runtime) FailNotFound(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = output.CodeNotFound
	}
	problem, _ := output.NewProblem(code, message)
	problem.Hint = hint
	problem.Details = details
	return r.FailDetail(problem, output.ExitNotFound)
}

// FailAPI translates transport/API errors into 7-tier semantic exit codes and
// flat RFC 9457 stderr payloads with actionable next-step guidance.
func (r *Runtime) FailAPI(err error, hint string) error {
	var valErr *transport.InputValidationError
	if errors.As(err, &valErr) {
		return r.FailValidation(valErr.Error(), hint)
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

		var fields []output.FieldError
		if len(apiErr.Fields) > 0 {
			fields = make([]output.FieldError, len(apiErr.Fields))
			for i, f := range apiErr.Fields {
				fields[i] = output.FieldError{
					Path:    f.Path,
					Reason:  f.Reason,
					Message: f.Message,
				}
			}
		}

		inAgentRun := r.IsAgentRunEnv(nil)
		resolvedHint := buildAPIErrorHint(apiErr, hint, inAgentRun)
		exitCode := ClassifyExitCode(apiErr.Code, apiErr.StatusCode, apiErr.Retryable)
		guidance, actions := buildAPIErrorGuidance(apiErr, exitCode, inAgentRun)
		return r.FailDetail(output.ProblemDetail{
			Type:              output.ErrorTypeURI(apiErr.Code),
			Title:             apiErr.Title,
			Status:            apiErr.StatusCode,
			Detail:            apiErr.Message,
			Instance:          apiErr.Instance,
			Code:              apiErr.Code,
			Origin:            apiErr.Origin,
			Retryable:         apiErr.Retryable,
			RetryAfterSeconds: apiErr.RetryAfterSeconds,
			Hint:              resolvedHint,
			RequestID:         apiErr.RequestID,
			TraceID:           apiErr.TraceID,
			Fields:            fields,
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
			details["reason"] = "connection_refused"
			problem, exitCode := output.NewProblem(
				output.CodeServiceUnavailable,
				fmt.Sprintf("Could not connect to %s (%s %s): connection refused.", trErr.Endpoint, trErr.Method, trErr.Path),
			)
			problem.Hint = fmt.Sprintf("Verify ello-server is running, run 'ello doctor --ping', or set ELLO_URL / --base-url. Usage: %s", hint)
			problem.Details = details
			problem.NextActions = actions
			return r.FailDetail(problem, exitCode)
		case "timeout":
			details["reason"] = "request_timeout"
			problem, exitCode := output.NewProblem(
				output.CodeTimeout,
				fmt.Sprintf("Request to %s (%s %s) timed out.", trErr.Endpoint, trErr.Method, trErr.Path),
			)
			problem.Hint = fmt.Sprintf("Check server responsiveness with 'ello doctor --ping' or verify ELLO_URL / --base-url. Usage: %s", hint)
			problem.Details = details
			problem.NextActions = actions
			return r.FailDetail(problem, exitCode)
		default:
			details["reason"] = "request_failed"
			problem, exitCode := output.NewProblem(output.CodeUpstreamError, trErr.Error())
			problem.Hint = fmt.Sprintf("Failed to reach %s. Run 'ello doctor --ping' and verify ELLO_URL / --base-url. Usage: %s", trErr.Endpoint, hint)
			problem.Details = details
			problem.NextActions = actions
			return r.FailDetail(problem, exitCode)
		}
	}

	problem, exitCode := output.NewProblem(output.CodeUpstreamError, err.Error())
	problem.Hint = hint
	problem.Details = map[string]any{"reason": "request_failed"}
	return r.FailDetail(problem, exitCode)
}

// ClassifyExitCode maps a canonical domain.reason code, HTTP status code, and
// retryable flag to the frozen 7-tier CLI exit code table (1..6).
//
// Resolution order:
//  1. Canonical 35-code catalog binding (ensures codes like session.run_cancelled
//     [409 -> 1], connector.auth_error [502 -> 3], and harness.auth_required
//     [502 -> 3] retain their exact domain semantics over raw HTTP status).
//  2. HTTP status code class (400/405/413/415/422 -> 2, 401/403 -> 3, 404 -> 4,
//     409 -> 5, 429/502/503/504 -> 6).
//  3. Any remaining non-409 retryable fault -> ExitRetryable (6).
//  4. Non-retryable fallback -> ExitRuntime (1).
func ClassifyExitCode(code string, status int, retryable bool) int {
	if spec, ok := output.LookupErrorSpec(code); ok {
		return spec.CLIExitCode
	}
	switch status {
	case http.StatusBadRequest,
		http.StatusMethodNotAllowed,
		http.StatusRequestEntityTooLarge,
		http.StatusUnsupportedMediaType,
		http.StatusUnprocessableEntity:
		return output.ExitValidation
	case http.StatusUnauthorized, http.StatusForbidden:
		return output.ExitAuth
	case http.StatusNotFound:
		return output.ExitNotFound
	case http.StatusConflict:
		return output.ExitConflict
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return output.ExitRetryable
	default:
		if retryable {
			return output.ExitRetryable
		}
		return output.ExitRuntime
	}
}

func buildAPIErrorGuidance(apiErr *transport.APIError, exitCode int, inAgentRun bool) (string, []output.NextAction) {
	if apiErr == nil {
		return "", nil
	}
	switch exitCode {
	case output.ExitAuth:
		if apiErr.Code == output.CodeHarnessAuthRequired {
			return "Upstream harness authentication is required. Sign in to the provider or configure a valid API key.", nil
		}
		if apiErr.Code == output.CodeConnectorAuthError {
			return "Upstream connector credentials were rejected. Reconnect or refresh the connector credentials.", nil
		}
		if inAgentRun {
			return "Request denied for the active Agent Run scope. Inspect your allowed scopes with 'ello whoami'.", []output.NextAction{
				{Command: "ello whoami", Description: "Inspect current Agent Run identity and scopes"},
			}
		}
		return "Authentication or authorization failed. Verify credentials with 'ello doctor --ping'.", []output.NextAction{
			{Command: "ello doctor --ping", Description: "Check credentials and endpoint reachability"},
		}
	case output.ExitConflict:
		return "Resource state changed concurrently or conflicted with a safety fence. Re-read the latest resource state before retrying.", nil
	case output.ExitRetryable:
		if apiErr.RetryAfterSeconds != nil && *apiErr.RetryAfterSeconds > 0 {
			return "Transient or rate-limited failure; wait retry_after_seconds before retrying.", nil
		}
		return "Transient upstream or service failure; retry with exponential backoff.", nil
	default:
		return "", nil
	}
}

func buildAPIErrorHint(apiErr *transport.APIError, baseHint string, inAgentRun bool) string {
	if apiErr == nil {
		return baseHint
	}
	srvHint := strings.TrimSpace(apiErr.Hint)
	if srvHint != "" && !isGenericServerCatalogHint(srvHint) {
		return srvHint
	}
	if apiErr.Details != nil {
		if usageHint, ok := apiErr.Details["usage_hint"].(string); ok && strings.TrimSpace(usageHint) != "" {
			return strings.TrimSpace(usageHint)
		}
	}
	if apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden {
		if inAgentRun {
			return fmt.Sprintf("Scoped Agent runs hold least-privilege /v1/ tokens; check allowed scopes with 'ello whoami' or 'ello doctor --ping'. Usage: %s", baseHint)
		}
		if apiErr.StatusCode == http.StatusForbidden && strings.TrimSpace(baseHint) != "" {
			return fmt.Sprintf("Access denied in standalone host mode for %s. Pass explicit identity flags or verify credentials with 'ello doctor --ping'. Usage: %s", FirstNonEmpty(apiErr.Endpoint, "control plane"), baseHint)
		}
		return fmt.Sprintf("Authentication failed for %s. Run 'ello doctor --ping' to inspect token status, or pass --token / set ELLO_API_TOKEN. Usage: %s", FirstNonEmpty(apiErr.Endpoint, "control plane"), baseHint)
	}
	if strings.TrimSpace(baseHint) != "" {
		return strings.TrimSpace(baseHint)
	}
	return srvHint
}

// isGenericServerCatalogHint identifies boilerplate default hints from the
// server error catalog so command-specific CLI usage hints (including exact
// host-mode flags such as --bot or --from-bot) take precedence on 403/422.
func isGenericServerCatalogHint(hint string) bool {
	switch strings.TrimSpace(hint) {
	case "Inspect the invalid fields and fix the request payload before retrying.",
		"Check the request JSON syntax, query parameters, and required headers.",
		"Verify caller role, token scope, and resource ownership.",
		"Provide a valid Bearer token or re-authenticate with the server.":
		return true
	default:
		return false
	}
}
