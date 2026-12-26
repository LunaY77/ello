package errno

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

var (
	codeFormatPattern = regexp.MustCompile(`^[a-z]+\.[a-z0-9_]+$`)

	allRegisteredSpecs []Spec
	registryByCode     map[string]Spec
)

func register(spec Spec) Spec {
	spec.registered = true
	allRegisteredSpecs = append(allRegisteredSpecs, spec)
	return spec
}

// Canonical 35-code Ello control-plane error catalog.
var (
	// Common domain (17 codes): constructible across all backend packages.
	InvalidRequest = register(Spec{
		Code:            "common.invalid_request",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusBadRequest,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Invalid Request",
		DefaultDetail:   "The request could not be parsed or is malformed.",
		DefaultHint:     "Check the request JSON syntax, query parameters, and required headers.",
		defaultCategory: CategoryValidation,
	})
	ValidationError = register(Spec{
		Code:            "common.validation_error",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusUnprocessableEntity,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Validation Error",
		DefaultDetail:   "Request validation failed.",
		DefaultHint:     "Inspect the invalid fields and fix the request payload before retrying.",
		defaultCategory: CategoryValidation,
	})
	PolicyBlocked = register(Spec{
		Code:            "common.policy_blocked",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusForbidden,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Policy Blocked",
		DefaultDetail:   "Operation is blocked by a non-bypassable security guardrail.",
		DefaultHint:     "This operation violates a hard security policy and cannot be retried automatically.",
		defaultCategory: CategoryPolicy,
	})
	NotFound = register(Spec{
		Code:            "common.not_found",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusNotFound,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     4,
		Title:           "Not Found",
		DefaultDetail:   "Requested resource was not found.",
		DefaultHint:     "Verify the resource identifier exists before retrying.",
		defaultCategory: CategoryValidation,
	})
	MethodNotAllowed = register(Spec{
		Code:            "common.method_not_allowed",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusMethodNotAllowed,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Method Not Allowed",
		DefaultDetail:   "HTTP method is not allowed for this route.",
		DefaultHint:     "Use the HTTP method declared in the API schema for this path.",
		defaultCategory: CategoryValidation,
	})
	Conflict = register(Spec{
		Code:            "common.conflict",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusConflict,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     5,
		Title:           "Conflict",
		DefaultDetail:   "Resource state conflict prevents completing this operation.",
		DefaultHint:     "Resolve the conflicting resource state or preconditions before retrying.",
		defaultCategory: CategoryConflict,
	})
	RevisionConflict = register(Spec{
		Code:            "common.revision_conflict",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusConflict,
		Origin:          OriginClient,
		Retryable:       true,
		CLIExitCode:     5,
		Title:           "Revision Conflict",
		DefaultDetail:   "Resource was modified concurrently; refresh and retry.",
		DefaultHint:     "Fetch the latest resource snapshot and replay the update with the current revision.",
		defaultCategory: CategoryConflict,
	})
	ResourceBusy = register(Spec{
		Code:            "common.resource_busy",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusConflict,
		Origin:          OriginClient,
		Retryable:       true,
		CLIExitCode:     5,
		Title:           "Resource Busy",
		DefaultDetail:   "Target resource is currently busy with an active operation.",
		DefaultHint:     "Wait for the active operation to finish or cancel it before retrying.",
		defaultCategory: CategoryConflict,
	})
	IdempotencyConflict = register(Spec{
		Code:            "common.idempotency_conflict",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusConflict,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     5,
		Title:           "Idempotency Conflict",
		DefaultDetail:   "Idempotency-Key was reused with conflicting request parameters.",
		DefaultHint:     "Generate a new Idempotency-Key for a different request payload.",
		defaultCategory: CategoryConflict,
	})
	PayloadTooLarge = register(Spec{
		Code:            "common.payload_too_large",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusRequestEntityTooLarge,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Payload Too Large",
		DefaultDetail:   "Request or artifact payload exceeds the allowed size limit.",
		DefaultHint:     "Reduce the request or attachment size within the allowed limit.",
		defaultCategory: CategoryValidation,
	})
	UnsupportedMedia = register(Spec{
		Code:            "common.unsupported_media",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusUnsupportedMediaType,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Unsupported Media Type",
		DefaultDetail:   "Unsupported Content-Type or media format.",
		DefaultHint:     "Send a supported media type as documented in the API schema.",
		defaultCategory: CategoryValidation,
	})
	RateLimited = register(Spec{
		Code:            "common.rate_limited",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusTooManyRequests,
		Origin:          OriginClient,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Rate Limited",
		DefaultDetail:   "Too many requests; retry after the backoff interval.",
		DefaultHint:     "Wait for the Retry-After interval before sending another request.",
		defaultCategory: CategoryPolicy,
	})
	UpstreamRateLimited = register(Spec{
		Code:            "common.upstream_rate_limited",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusTooManyRequests,
		Origin:          OriginUpstream,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Upstream Rate Limited",
		DefaultDetail:   "Upstream provider rate limit or quota has been reached.",
		DefaultHint:     "Wait for the Retry-After interval or switch to an alternative provider or model.",
		defaultCategory: CategoryUpstream,
	})
	InternalError = register(Spec{
		Code:            "common.internal_error",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusInternalServerError,
		Origin:          OriginSystem,
		Retryable:       false,
		CLIExitCode:     1,
		Title:           "Internal Server Error",
		DefaultDetail:   "Internal server error.",
		DefaultHint:     "Inspect server diagnostics using the request_id or trace_id.",
		defaultCategory: CategoryInternal,
	})
	UpstreamError = register(Spec{
		Code:            "common.upstream_error",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusBadGateway,
		Origin:          OriginUpstream,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Upstream Error",
		DefaultDetail:   "An upstream service or remote endpoint returned an error.",
		DefaultHint:     "Verify upstream network connectivity and retry with backoff.",
		defaultCategory: CategoryUpstream,
	})
	ServiceUnavailable = register(Spec{
		Code:            "common.service_unavailable",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusServiceUnavailable,
		Origin:          OriginSystem,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Service Unavailable",
		DefaultDetail:   "Control-plane service is temporarily unavailable.",
		DefaultHint:     "Retry shortly once the daemon or subsystem is ready.",
		defaultCategory: CategoryRuntime,
	})
	Timeout = register(Spec{
		Code:            "common.timeout",
		Owner:           DomainCommon,
		HTTPStatus:      http.StatusGatewayTimeout,
		Origin:          OriginSystem,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Timeout",
		DefaultDetail:   "Operation timed out before completing.",
		DefaultHint:     "Retry the operation or narrow the query scope.",
		defaultCategory: CategoryRuntime,
	})

	// Auth domain (4 codes).
	AuthUnauthenticated = register(Spec{
		Code:            "auth.unauthenticated",
		Owner:           DomainAuth,
		HTTPStatus:      http.StatusUnauthorized,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Unauthenticated",
		DefaultDetail:   "Authentication credentials are missing, invalid, expired, or revoked.",
		DefaultHint:     "Provide a valid Bearer token or re-authenticate with the server.",
		defaultCategory: CategoryAuth,
	})
	AuthPairingInvalid = register(Spec{
		Code:            "auth.pairing_invalid",
		Owner:           DomainAuth,
		HTTPStatus:      http.StatusUnauthorized,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Invalid Pairing Code",
		DefaultDetail:   "Pairing code is invalid, expired, or has already been consumed.",
		DefaultHint:     "Generate a fresh pairing code on the host and retry pairing.",
		defaultCategory: CategoryAuth,
	})
	AuthForbidden = register(Spec{
		Code:            "auth.forbidden",
		Owner:           DomainAuth,
		HTTPStatus:      http.StatusForbidden,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Forbidden",
		DefaultDetail:   "Caller is not authorized to perform this operation.",
		DefaultHint:     "Verify caller role, token scope, and resource ownership.",
		defaultCategory: CategoryAuth,
	})
	AuthHostTokenRequired = register(Spec{
		Code:            "auth.host_token_required",
		Owner:           DomainAuth,
		HTTPStatus:      http.StatusForbidden,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Host Token Required",
		DefaultDetail:   "This endpoint requires host-level credentials and cannot be invoked with an agent run token.",
		DefaultHint:     "Execute this action from a host admin or paired UI client context.",
		defaultCategory: CategoryAuth,
	})

	// Workspace domain (3 codes).
	WorkspaceInvalidPath = register(Spec{
		Code:            "workspace.invalid_path",
		Owner:           DomainWorkspace,
		HTTPStatus:      http.StatusBadRequest,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Invalid Workspace Path",
		DefaultDetail:   "Workspace path syntax is invalid, contains forbidden symlinks, or mismatches expected kind.",
		DefaultHint:     "Supply a clean relative or workspace-local path without traversal or symlinks.",
		defaultCategory: CategoryValidation,
	})
	WorkspacePathForbidden = register(Spec{
		Code:            "workspace.path_forbidden",
		Owner:           DomainWorkspace,
		HTTPStatus:      http.StatusForbidden,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Workspace Path Forbidden",
		DefaultDetail:   "Target path escapes the allowed workspace sandbox boundary.",
		DefaultHint:     "Keep file operations inside the bound workspace or authorized project roots.",
		defaultCategory: CategoryPolicy,
	})
	WorkspaceGitError = register(Spec{
		Code:            "workspace.git_error",
		Owner:           DomainWorkspace,
		HTTPStatus:      http.StatusBadRequest,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Git Error",
		DefaultDetail:   "Local Git repository precondition or reference error.",
		DefaultHint:     "Verify the target path is a valid Git repository with valid refs and commits.",
		defaultCategory: CategoryRuntime,
	})

	// Session domain (2 codes).
	SessionRunCancelled = register(Spec{
		Code:            "session.run_cancelled",
		Owner:           DomainSession,
		HTTPStatus:      http.StatusConflict,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     1,
		Title:           "Run Cancelled",
		DefaultDetail:   "Session run or tool execution was cancelled.",
		DefaultHint:     "Start a new turn or resume the session if you want to continue.",
		defaultCategory: CategoryRuntime,
	})
	SessionStopUnknown = register(Spec{
		Code:            "session.stop_unknown",
		Owner:           DomainSession,
		HTTPStatus:      http.StatusServiceUnavailable,
		Origin:          OriginSystem,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Stop Status Unknown",
		DefaultDetail:   "Cancellation was sent, but subprocess termination could not be confirmed.",
		DefaultHint:     "Retry stop or inspect active processes before reusing the workspace lease.",
		defaultCategory: CategoryRuntime,
	})

	// Collab domain (1 code).
	CollabAlreadyResolved = register(Spec{
		Code:            "collab.already_resolved",
		Owner:           DomainCollab,
		HTTPStatus:      http.StatusConflict,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     5,
		Title:           "Already Resolved",
		DefaultDetail:   "This approval or decision item has already been resolved.",
		DefaultHint:     "Refresh the collaboration item to view the recorded decision.",
		defaultCategory: CategoryConflict,
	})

	// Browser domain (1 code).
	BrowserDriverError = register(Spec{
		Code:            "browser.driver_error",
		Owner:           DomainBrowser,
		HTTPStatus:      http.StatusBadGateway,
		Origin:          OriginUpstream,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Browser Driver Error",
		DefaultDetail:   "Managed browser driver or DOM action failed.",
		DefaultHint:     "Capture a fresh page snapshot and verify the target element before retrying.",
		defaultCategory: CategoryUpstream,
	})

	// Connector domain (1 code).
	ConnectorAuthError = register(Spec{
		Code:            "connector.auth_error",
		Owner:           DomainConnector,
		HTTPStatus:      http.StatusBadGateway,
		Origin:          OriginUpstream,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Connector Auth Error",
		DefaultDetail:   "External connector or Git remote rejected the configured credentials.",
		DefaultHint:     "Reconnect or refresh the upstream connector credentials in settings.",
		defaultCategory: CategoryUpstream,
	})

	// Harness domain (5 codes).
	HarnessAuthRequired = register(Spec{
		Code:            "harness.auth_required",
		Owner:           DomainHarness,
		HTTPStatus:      http.StatusBadGateway,
		Origin:          OriginUpstream,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Harness Auth Required",
		DefaultDetail:   "Upstream model or harness engine requires authentication.",
		DefaultHint:     "Sign in to the harness provider or configure a valid API key.",
		defaultCategory: CategoryUpstream,
	})
	HarnessModelUnavailable = register(Spec{
		Code:            "harness.model_unavailable",
		Owner:           DomainHarness,
		HTTPStatus:      http.StatusServiceUnavailable,
		Origin:          OriginUpstream,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Model Unavailable",
		DefaultDetail:   "Selected model is temporarily unavailable or overloaded.",
		DefaultHint:     "Retry with backoff or switch to a fallback model.",
		defaultCategory: CategoryUpstream,
	})
	HarnessPolicyViolation = register(Spec{
		Code:            "harness.policy_violation",
		Owner:           DomainHarness,
		HTTPStatus:      http.StatusForbidden,
		Origin:          OriginUpstream,
		Retryable:       false,
		CLIExitCode:     3,
		Title:           "Provider Policy Violation",
		DefaultDetail:   "Request was blocked by upstream provider terms of service or safety policy.",
		DefaultHint:     "Review provider usage policy or adjust the request before trying again.",
		defaultCategory: CategoryPolicy,
	})
	HarnessContextOverflow = register(Spec{
		Code:            "harness.context_overflow",
		Owner:           DomainHarness,
		HTTPStatus:      http.StatusUnprocessableEntity,
		Origin:          OriginClient,
		Retryable:       false,
		CLIExitCode:     2,
		Title:           "Context Overflow",
		DefaultDetail:   "Conversation context exceeds the selected model window.",
		DefaultHint:     "Run /compact to compress history or start a new session.",
		defaultCategory: CategoryValidation,
	})
	HarnessExecutionError = register(Spec{
		Code:            "harness.execution_error",
		Owner:           DomainHarness,
		HTTPStatus:      http.StatusBadGateway,
		Origin:          OriginUpstream,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Harness Execution Error",
		DefaultDetail:   "Harness engine subprocess or upstream model execution failed.",
		DefaultHint:     "Retry the turn or inspect server diagnostics with the trace_id.",
		defaultCategory: CategoryUpstream,
	})

	// Host domain (1 code).
	HostUnavailable = register(Spec{
		Code:            "host.unavailable",
		Owner:           DomainHost,
		HTTPStatus:      http.StatusServiceUnavailable,
		Origin:          OriginUpstream,
		Retryable:       true,
		CLIExitCode:     6,
		Title:           "Host Unavailable",
		DefaultDetail:   "Target execution host is offline or disconnected.",
		DefaultHint:     "Confirm the desktop or remote execution host is online and connected.",
		defaultCategory: CategoryUpstream,
	})
)

func init() {
	if err := validateRegistry(allRegisteredSpecs); err != nil {
		panic("errno registry invariant violation: " + err.Error())
	}
	registryByCode = make(map[string]Spec, len(allRegisteredSpecs))
	for _, spec := range allRegisteredSpecs {
		registryByCode[spec.Code] = spec
	}
}

func validateRegistry(specs []Spec) error {
	if len(specs) == 0 {
		return fmt.Errorf("registry is empty")
	}
	seen := make(map[string]struct{}, len(specs))
	for _, s := range specs {
		if !s.registered {
			return fmt.Errorf("spec %q is not marked registered", s.Code)
		}
		if !codeFormatPattern.MatchString(s.Code) {
			return fmt.Errorf("code %q does not match ^[a-z]+\\.[a-z0-9_]+$", s.Code)
		}
		prefix, _, _ := strings.Cut(s.Code, ".")
		if Domain(prefix) != s.Owner {
			return fmt.Errorf("code %q prefix %q does not match owner %q", s.Code, prefix, s.Owner)
		}
		if _, dup := seen[s.Code]; dup {
			return fmt.Errorf("duplicate code %q", s.Code)
		}
		seen[s.Code] = struct{}{}

		if err := validateSpecContract(s); err != nil {
			return err
		}
	}
	return nil
}

func validateSpecContract(s Spec) error {
	if s.HTTPStatus < http.StatusBadRequest || s.HTTPStatus > 599 {
		return fmt.Errorf("code %q has invalid HTTP status %d", s.Code, s.HTTPStatus)
	}
	switch s.Origin {
	case OriginClient, OriginSystem, OriginUpstream:
	default:
		return fmt.Errorf("code %q has invalid origin %q", s.Code, s.Origin)
	}
	if s.CLIExitCode < 1 || s.CLIExitCode > 6 {
		return fmt.Errorf("code %q has invalid CLI exit code %d", s.Code, s.CLIExitCode)
	}
	if strings.TrimSpace(s.Title) == "" {
		return fmt.Errorf("code %q has empty title", s.Code)
	}
	if strings.TrimSpace(s.DefaultDetail) == "" {
		return fmt.Errorf("code %q has empty default detail", s.Code)
	}
	if s.defaultCategory == "" {
		return fmt.Errorf("code %q has empty default category", s.Code)
	}
	if s.HTTPStatus == http.StatusTooManyRequests && !s.Retryable {
		return fmt.Errorf("code %q with HTTP 429 must be retryable", s.Code)
	}
	switch s.HTTPStatus {
	case http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusMethodNotAllowed,
		http.StatusRequestEntityTooLarge,
		http.StatusUnsupportedMediaType,
		http.StatusUnprocessableEntity:
		if s.Retryable {
			return fmt.Errorf("code %q with HTTP %d must not be retryable", s.Code, s.HTTPStatus)
		}
	}
	return nil
}

// Lookup resolves a registered Spec by its stable domain.reason code.
func Lookup(code string) (Spec, bool) {
	s, ok := registryByCode[code]
	return s, ok
}

// All returns a defensive copy of all 35 registered control-plane Specs in
// canonical catalog order.
func All() []Spec {
	out := make([]Spec, len(allRegisteredSpecs))
	copy(out, allRegisteredSpecs)
	return out
}
