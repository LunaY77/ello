package output

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Canonical error origin values matching server RFC 9457 ProblemDetail contracts.
const (
	OriginClient   = "client"
	OriginSystem   = "system"
	OriginUpstream = "upstream"
)

// Canonical 35-code Ello control-plane error identifiers (domain.reason).
const (
	CodeInvalidRequest      = "common.invalid_request"
	CodeValidationError     = "common.validation_error"
	CodePolicyBlocked       = "common.policy_blocked"
	CodeNotFound            = "common.not_found"
	CodeMethodNotAllowed    = "common.method_not_allowed"
	CodeConflict            = "common.conflict"
	CodeRevisionConflict    = "common.revision_conflict"
	CodeResourceBusy        = "common.resource_busy"
	CodeIdempotencyConflict = "common.idempotency_conflict"
	CodePayloadTooLarge     = "common.payload_too_large"
	CodeUnsupportedMedia    = "common.unsupported_media"
	CodeRateLimited         = "common.rate_limited"
	CodeUpstreamRateLimited = "common.upstream_rate_limited"
	CodeInternalError       = "common.internal_error"
	CodeUpstreamError       = "common.upstream_error"
	CodeServiceUnavailable  = "common.service_unavailable"
	CodeTimeout             = "common.timeout"

	CodeAuthUnauthenticated   = "auth.unauthenticated"
	CodeAuthPairingInvalid    = "auth.pairing_invalid"
	CodeAuthForbidden         = "auth.forbidden"
	CodeAuthHostTokenRequired = "auth.host_token_required"

	CodeWorkspaceInvalidPath   = "workspace.invalid_path"
	CodeWorkspacePathForbidden = "workspace.path_forbidden"
	CodeWorkspaceGitError      = "workspace.git_error"

	CodeSessionRunCancelled = "session.run_cancelled"
	CodeSessionStopUnknown  = "session.stop_unknown"

	CodeCollabAlreadyResolved = "collab.already_resolved"

	CodeBrowserDriverError = "browser.driver_error"

	CodeConnectorAuthError = "connector.auth_error"

	CodeHarnessAuthRequired     = "harness.auth_required"
	CodeHarnessModelUnavailable = "harness.model_unavailable"
	CodeHarnessPolicyViolation  = "harness.policy_violation"
	CodeHarnessContextOverflow  = "harness.context_overflow"
	CodeHarnessExecutionError   = "harness.execution_error"

	CodeHostUnavailable = "host.unavailable"
)

// ErrorSpec binds one canonical domain.reason error code to its immutable
// RFC 9457 metadata and 7-tier CLI exit code.
type ErrorSpec struct {
	Code        string
	Title       string
	HTTPStatus  int
	Origin      string
	Retryable   bool
	CLIExitCode int
}

var (
	codePattern  = regexp.MustCompile(`^[a-z]+\.[a-z0-9_]+$`)
	errorCatalog = []ErrorSpec{
		{Code: CodeInvalidRequest, Title: "Invalid Request", HTTPStatus: http.StatusBadRequest, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodeValidationError, Title: "Validation Error", HTTPStatus: http.StatusUnprocessableEntity, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodePolicyBlocked, Title: "Policy Blocked", HTTPStatus: http.StatusForbidden, Origin: OriginClient, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeNotFound, Title: "Not Found", HTTPStatus: http.StatusNotFound, Origin: OriginClient, Retryable: false, CLIExitCode: ExitNotFound},
		{Code: CodeMethodNotAllowed, Title: "Method Not Allowed", HTTPStatus: http.StatusMethodNotAllowed, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodeConflict, Title: "Conflict", HTTPStatus: http.StatusConflict, Origin: OriginClient, Retryable: false, CLIExitCode: ExitConflict},
		{Code: CodeRevisionConflict, Title: "Revision Conflict", HTTPStatus: http.StatusConflict, Origin: OriginClient, Retryable: true, CLIExitCode: ExitConflict},
		{Code: CodeResourceBusy, Title: "Resource Busy", HTTPStatus: http.StatusConflict, Origin: OriginClient, Retryable: true, CLIExitCode: ExitConflict},
		{Code: CodeIdempotencyConflict, Title: "Idempotency Conflict", HTTPStatus: http.StatusConflict, Origin: OriginClient, Retryable: false, CLIExitCode: ExitConflict},
		{Code: CodePayloadTooLarge, Title: "Payload Too Large", HTTPStatus: http.StatusRequestEntityTooLarge, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodeUnsupportedMedia, Title: "Unsupported Media Type", HTTPStatus: http.StatusUnsupportedMediaType, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodeRateLimited, Title: "Rate Limited", HTTPStatus: http.StatusTooManyRequests, Origin: OriginClient, Retryable: true, CLIExitCode: ExitRetryable},
		{Code: CodeUpstreamRateLimited, Title: "Upstream Rate Limited", HTTPStatus: http.StatusTooManyRequests, Origin: OriginUpstream, Retryable: true, CLIExitCode: ExitRetryable},
		{Code: CodeInternalError, Title: "Internal Server Error", HTTPStatus: http.StatusInternalServerError, Origin: OriginSystem, Retryable: false, CLIExitCode: ExitRuntime},
		{Code: CodeUpstreamError, Title: "Upstream Error", HTTPStatus: http.StatusBadGateway, Origin: OriginUpstream, Retryable: true, CLIExitCode: ExitRetryable},
		{Code: CodeServiceUnavailable, Title: "Service Unavailable", HTTPStatus: http.StatusServiceUnavailable, Origin: OriginSystem, Retryable: true, CLIExitCode: ExitRetryable},
		{Code: CodeTimeout, Title: "Timeout", HTTPStatus: http.StatusGatewayTimeout, Origin: OriginSystem, Retryable: true, CLIExitCode: ExitRetryable},

		{Code: CodeAuthUnauthenticated, Title: "Unauthenticated", HTTPStatus: http.StatusUnauthorized, Origin: OriginClient, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeAuthPairingInvalid, Title: "Invalid Pairing Code", HTTPStatus: http.StatusUnauthorized, Origin: OriginClient, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeAuthForbidden, Title: "Forbidden", HTTPStatus: http.StatusForbidden, Origin: OriginClient, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeAuthHostTokenRequired, Title: "Host Token Required", HTTPStatus: http.StatusForbidden, Origin: OriginClient, Retryable: false, CLIExitCode: ExitAuth},

		{Code: CodeWorkspaceInvalidPath, Title: "Invalid Workspace Path", HTTPStatus: http.StatusBadRequest, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodeWorkspacePathForbidden, Title: "Workspace Path Forbidden", HTTPStatus: http.StatusForbidden, Origin: OriginClient, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeWorkspaceGitError, Title: "Git Error", HTTPStatus: http.StatusBadRequest, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},

		{Code: CodeSessionRunCancelled, Title: "Run Cancelled", HTTPStatus: http.StatusConflict, Origin: OriginClient, Retryable: false, CLIExitCode: ExitRuntime},
		{Code: CodeSessionStopUnknown, Title: "Stop Status Unknown", HTTPStatus: http.StatusServiceUnavailable, Origin: OriginSystem, Retryable: true, CLIExitCode: ExitRetryable},

		{Code: CodeCollabAlreadyResolved, Title: "Already Resolved", HTTPStatus: http.StatusConflict, Origin: OriginClient, Retryable: false, CLIExitCode: ExitConflict},

		{Code: CodeBrowserDriverError, Title: "Browser Driver Error", HTTPStatus: http.StatusBadGateway, Origin: OriginUpstream, Retryable: true, CLIExitCode: ExitRetryable},

		{Code: CodeConnectorAuthError, Title: "Connector Auth Error", HTTPStatus: http.StatusBadGateway, Origin: OriginUpstream, Retryable: false, CLIExitCode: ExitAuth},

		{Code: CodeHarnessAuthRequired, Title: "Harness Auth Required", HTTPStatus: http.StatusBadGateway, Origin: OriginUpstream, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeHarnessModelUnavailable, Title: "Model Unavailable", HTTPStatus: http.StatusServiceUnavailable, Origin: OriginUpstream, Retryable: true, CLIExitCode: ExitRetryable},
		{Code: CodeHarnessPolicyViolation, Title: "Provider Policy Violation", HTTPStatus: http.StatusForbidden, Origin: OriginUpstream, Retryable: false, CLIExitCode: ExitAuth},
		{Code: CodeHarnessContextOverflow, Title: "Context Overflow", HTTPStatus: http.StatusUnprocessableEntity, Origin: OriginClient, Retryable: false, CLIExitCode: ExitValidation},
		{Code: CodeHarnessExecutionError, Title: "Harness Execution Error", HTTPStatus: http.StatusBadGateway, Origin: OriginUpstream, Retryable: true, CLIExitCode: ExitRetryable},

		{Code: CodeHostUnavailable, Title: "Host Unavailable", HTTPStatus: http.StatusServiceUnavailable, Origin: OriginUpstream, Retryable: true, CLIExitCode: ExitRetryable},
	}
	errorCatalogByCode map[string]ErrorSpec
)

func init() {
	errorCatalogByCode = make(map[string]ErrorSpec, len(errorCatalog))
	for _, spec := range errorCatalog {
		if !codePattern.MatchString(spec.Code) {
			panic(fmt.Sprintf("invalid CLI error code format %q", spec.Code))
		}
		if _, dup := errorCatalogByCode[spec.Code]; dup {
			panic(fmt.Sprintf("duplicate CLI error code %q", spec.Code))
		}
		if spec.CLIExitCode < ExitRuntime || spec.CLIExitCode > ExitRetryable {
			panic(fmt.Sprintf("invalid CLI exit code %d for %q", spec.CLIExitCode, spec.Code))
		}
		errorCatalogByCode[spec.Code] = spec
	}
}

// LookupErrorSpec resolves a registered CLI ErrorSpec by its domain.reason code.
func LookupErrorSpec(code string) (ErrorSpec, bool) {
	spec, ok := errorCatalogByCode[strings.TrimSpace(code)]
	return spec, ok
}

// AllErrorSpecs returns a defensive copy of all 35 canonical error specs.
func AllErrorSpecs() []ErrorSpec {
	out := make([]ErrorSpec, len(errorCatalog))
	copy(out, errorCatalog)
	return out
}

// NewProblem constructs a catalog-aligned flat RFC 9457 ProblemDetail for code
// and returns the bound semantic CLI exit code. Unknown codes fall back safely
// to common.internal_error (exit 1).
func NewProblem(code, detail string) (ProblemDetail, int) {
	spec, ok := LookupErrorSpec(code)
	if !ok {
		spec = errorCatalogByCode[CodeInternalError]
	}
	msg := strings.TrimSpace(detail)
	if msg == "" {
		msg = spec.Title
	}
	return ProblemDetail{
		Type:      ErrorTypeURI(spec.Code),
		Title:     spec.Title,
		Status:    spec.HTTPStatus,
		Detail:    msg,
		Code:      spec.Code,
		Origin:    spec.Origin,
		Retryable: spec.Retryable,
	}, spec.CLIExitCode
}
