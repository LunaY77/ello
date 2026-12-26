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

// CLIError represents a structured domain or validation error returned by a
// command handler before the central Runtime.Run wrapper formats it into an
// RFC 7807 stderr envelope and semantic exit code.
type CLIError struct {
	Detail   output.ErrorDetail
	ExitCode int
	Cause    error
}

// Error implements the error interface.
func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail.Code != "" && e.Detail.Message != "" {
		return fmt.Sprintf("%s: %s", e.Detail.Code, e.Detail.Message)
	}
	if e.Detail.Message != "" {
		return e.Detail.Message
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

// ValidationErr creates a VALIDATION_ERROR mapped to semantic exit code 2.
func ValidationErr(message string) error {
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:    output.ErrorTypeURI("VALIDATION_ERROR"),
			Code:    "VALIDATION_ERROR",
			Message: message,
		},
		ExitCode: output.ExitValidation,
	}
}

// ValidationCodeErr creates a custom-code validation error mapped to exit code 2.
func ValidationCodeErr(code, message, hint string, details map[string]any) error {
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:    output.ErrorTypeURI(code),
			Code:    code,
			Message: message,
			Hint:    hint,
			Details: details,
		},
		ExitCode: output.ExitValidation,
	}
}

// AuthErr creates an authentication or scope error mapped to semantic exit code 3.
func AuthErr(code, message, hint string, details map[string]any) error {
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:    output.ErrorTypeURI(code),
			Code:    code,
			Message: message,
			Hint:    hint,
			Details: details,
			NextActions: []output.NextAction{
				{Command: "ello doctor --ping", Description: "Inspect credentials and live server connectivity"},
			},
		},
		ExitCode: output.ExitAuth,
	}
}

// ForbiddenErr creates a FORBIDDEN error mapped to semantic exit code 3.
func ForbiddenErr(message string) error {
	return AuthErr("FORBIDDEN", message, "", nil)
}

// HostOnlyErr creates a HOST_TOKEN_REQUIRED error mapped to semantic exit code 3.
func HostOnlyErr(cmdName string) error {
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:     output.ErrorTypeURI("HOST_TOKEN_REQUIRED"),
			Code:     "HOST_TOKEN_REQUIRED",
			Message:  fmt.Sprintf("%s requires host control-plane credentials and cannot run with a scoped Agent Run token.", cmdName),
			Guidance: "This command is restricted to host operators. Inside an Agent Run, use scoped commands such as 'ello whoami', 'ello items', 'ello delegate', 'ello terminal', or 'ello approvals'.",
			NextActions: []output.NextAction{
				{Command: "ello whoami", Description: "Inspect current Agent Run identity and allowed scopes"},
			},
		},
		ExitCode: output.ExitAuth,
	}
}

// NotFoundErr creates a missing-resource error mapped to semantic exit code 4.
func NotFoundErr(code, message, hint string, details map[string]any) error {
	if strings.TrimSpace(code) == "" {
		code = "RESOURCE_NOT_FOUND"
	}
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:    output.ErrorTypeURI(code),
			Code:    code,
			Message: message,
			Hint:    hint,
			Details: details,
		},
		ExitCode: output.ExitNotFound,
	}
}

// ConflictErr creates a conflict or missing-confirmation error mapped to exit code 5.
func ConflictErr(code, message, hint string, details map[string]any) error {
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:    output.ErrorTypeURI(code),
			Code:    code,
			Message: message,
			Hint:    hint,
			Details: details,
		},
		ExitCode: output.ExitConflict,
	}
}

// RuntimeErr creates a runtime failure mapped to semantic exit code 1.
func RuntimeErr(code, message, hint string, details map[string]any) error {
	return &CLIError{
		Detail: output.ErrorDetail{
			Type:    output.ErrorTypeURI(code),
			Code:    code,
			Message: message,
			Hint:    hint,
			Details: details,
		},
		ExitCode: output.ExitRuntime,
	}
}

// DetailErr creates a semantic error from a fully populated RFC 7807 detail.
func DetailErr(detail output.ErrorDetail, exitCode int) error {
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
// to an RFC 7807 stderr envelope and semantic exit code 0..5.
func (r *Runtime) Run(hint string, fn func(cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		return r.HandleError(fn(cmd, args), hint)
	}
}

// HandleError renders err onto stderr as an RFC 7807 envelope and returns an
// ExitError with Reported=true unless err is nil or already reported.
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

// FailDetail emits detail to stderr and returns a reported ExitError.
func (r *Runtime) FailDetail(detail output.ErrorDetail, exitCode int) error {
	_ = r.Printer().WriteError(detail)
	return &ExitError{
		Code:     exitCode,
		Err:      fmt.Errorf("%s: %s", detail.Code, detail.Message),
		Reported: true,
	}
}

// Fail emits an RFC 7807 error envelope with the given code and exit code.
func (r *Runtime) Fail(code, message, hint string, exitCode int, details map[string]any) error {
	return r.FailDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}, exitCode)
}

// FailValidation emits a VALIDATION_ERROR envelope with exit code 2.
func (r *Runtime) FailValidation(message, hint string) error {
	return r.Fail("VALIDATION_ERROR", message, hint, output.ExitValidation, nil)
}

// FailAuth emits an authentication/authorization error envelope with exit code 3.
func (r *Runtime) FailAuth(code, message, hint string, details map[string]any) error {
	return r.FailDetail(output.ErrorDetail{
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

// FailHostOnly emits HOST_TOKEN_REQUIRED with exit code 3.
func (r *Runtime) FailHostOnly(cmdName, hint string) error {
	return r.FailDetail(output.ErrorDetail{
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

// FailConflict emits a conflict error envelope with exit code 5.
func (r *Runtime) FailConflict(code, message, hint string, details map[string]any) error {
	return r.FailDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}, output.ExitConflict)
}

// FailNotFound emits a missing-resource error envelope with exit code 4.
func (r *Runtime) FailNotFound(code, message, hint string, details map[string]any) error {
	return r.FailDetail(output.ErrorDetail{
		Type:      output.ErrorTypeURI(code),
		Code:      code,
		Message:   message,
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}, output.ExitNotFound)
}

// FailAPI translates transport/API errors into semantic exit codes and RFC 7807
// stderr envelopes with actionable next-step hints.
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
		inAgentRun := r.IsAgentRunEnv(nil)
		resolvedHint := buildAPIErrorHint(apiErr, hint, inAgentRun)
		exitCode := classifyAPIExitCode(apiErr)
		guidance, actions := buildAPIErrorGuidance(apiErr, inAgentRun)
		return r.FailDetail(output.ErrorDetail{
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
			return r.FailDetail(output.ErrorDetail{
				Type:        output.ErrorTypeURI("CONNECTION_REFUSED"),
				Code:        "CONNECTION_REFUSED",
				Message:     fmt.Sprintf("Could not connect to %s (%s %s): connection refused.", trErr.Endpoint, trErr.Method, trErr.Path),
				Hint:        fmt.Sprintf("Verify ello-server is running, run 'ello doctor --ping', or set ELLO_URL / --base-url. Usage: %s", hint),
				Retryable:   true,
				Details:     details,
				NextActions: actions,
			}, output.ExitRuntime)
		case "timeout":
			return r.FailDetail(output.ErrorDetail{
				Type:        output.ErrorTypeURI("REQUEST_TIMEOUT"),
				Code:        "REQUEST_TIMEOUT",
				Message:     fmt.Sprintf("Request to %s (%s %s) timed out.", trErr.Endpoint, trErr.Method, trErr.Path),
				Hint:        fmt.Sprintf("Check server responsiveness with 'ello doctor --ping' or verify ELLO_URL / --base-url. Usage: %s", hint),
				Retryable:   true,
				Details:     details,
				NextActions: actions,
			}, output.ExitRuntime)
		default:
			return r.FailDetail(output.ErrorDetail{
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
	return r.Fail("REQUEST_FAILED", err.Error(), hint, output.ExitRuntime, nil)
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
		case "HOST_TOKEN_REQUIRED", "MISSING_AUTH", "UNAUTHORIZED", "FORBIDDEN", "INVALID_RUN_TOKEN", "SWARM_SCOPE_FORBIDDEN",
			"auth.unauthenticated", "auth.pairing_invalid", "auth.forbidden", "auth.host_token_required",
			"workspace.path_forbidden", "common.policy_blocked", "connector.auth_error", "harness.auth_required", "harness.policy_violation":
			return output.ExitAuth
		case "RESOURCE_NOT_FOUND", "MEMORY_NOT_FOUND", "common.not_found":
			return output.ExitNotFound
		case "REVISION_CONFLICT", "ETAG_CONFLICT", "CONFLICT", "STALE_DISPATCH", "IDEMPOTENCY_CONFLICT",
			"common.conflict", "common.revision_conflict", "common.resource_busy", "common.idempotency_conflict", "collab.already_resolved":
			return output.ExitConflict
		case "VALIDATION_ERROR", "INVALID_REQUEST", "INVALID_ARGS",
			"common.invalid_request", "common.validation_error", "common.method_not_allowed",
			"common.payload_too_large", "common.unsupported_media", "workspace.invalid_path",
			"workspace.git_error", "harness.context_overflow":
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
		return fmt.Sprintf("Authentication failed for %s. Run 'ello doctor --ping' to inspect token status, or pass --token / set ELLO_API_TOKEN. Usage: %s", FirstNonEmpty(apiErr.Endpoint, "control plane"), baseHint)
	}
	if apiErr.Details != nil {
		if srvHint, ok := apiErr.Details["usage_hint"].(string); ok && strings.TrimSpace(srvHint) != "" {
			return strings.TrimSpace(srvHint)
		}
	}
	return baseHint
}
