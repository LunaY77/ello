package errno

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type catalogSnapshotRow struct {
	Code        string
	Owner       Domain
	HTTPStatus  int
	Origin      Origin
	Retryable   bool
	CLIExitCode int
	Title       string
}

func TestCatalogGoldenSnapshot35Codes(t *testing.T) {
	want := []catalogSnapshotRow{
		{"common.invalid_request", DomainCommon, 400, OriginClient, false, 2, "Invalid Request"},
		{"common.validation_error", DomainCommon, 422, OriginClient, false, 2, "Validation Error"},
		{"common.policy_blocked", DomainCommon, 403, OriginClient, false, 3, "Policy Blocked"},
		{"common.not_found", DomainCommon, 404, OriginClient, false, 4, "Not Found"},
		{"common.method_not_allowed", DomainCommon, 405, OriginClient, false, 2, "Method Not Allowed"},
		{"common.conflict", DomainCommon, 409, OriginClient, false, 5, "Conflict"},
		{"common.revision_conflict", DomainCommon, 409, OriginClient, true, 5, "Revision Conflict"},
		{"common.resource_busy", DomainCommon, 409, OriginClient, true, 5, "Resource Busy"},
		{"common.idempotency_conflict", DomainCommon, 409, OriginClient, false, 5, "Idempotency Conflict"},
		{"common.payload_too_large", DomainCommon, 413, OriginClient, false, 2, "Payload Too Large"},
		{"common.unsupported_media", DomainCommon, 415, OriginClient, false, 2, "Unsupported Media Type"},
		{"common.rate_limited", DomainCommon, 429, OriginClient, true, 6, "Rate Limited"},
		{"common.upstream_rate_limited", DomainCommon, 429, OriginUpstream, true, 6, "Upstream Rate Limited"},
		{"common.internal_error", DomainCommon, 500, OriginSystem, false, 1, "Internal Server Error"},
		{"common.upstream_error", DomainCommon, 502, OriginUpstream, true, 6, "Upstream Error"},
		{"common.service_unavailable", DomainCommon, 503, OriginSystem, true, 6, "Service Unavailable"},
		{"common.timeout", DomainCommon, 504, OriginSystem, true, 6, "Timeout"},
		{"auth.unauthenticated", DomainAuth, 401, OriginClient, false, 3, "Unauthenticated"},
		{"auth.pairing_invalid", DomainAuth, 401, OriginClient, false, 3, "Invalid Pairing Code"},
		{"auth.forbidden", DomainAuth, 403, OriginClient, false, 3, "Forbidden"},
		{"auth.host_token_required", DomainAuth, 403, OriginClient, false, 3, "Host Token Required"},
		{"workspace.invalid_path", DomainWorkspace, 400, OriginClient, false, 2, "Invalid Workspace Path"},
		{"workspace.path_forbidden", DomainWorkspace, 403, OriginClient, false, 3, "Workspace Path Forbidden"},
		{"workspace.git_error", DomainWorkspace, 400, OriginClient, false, 2, "Git Error"},
		{"session.run_cancelled", DomainSession, 409, OriginClient, false, 1, "Run Cancelled"},
		{"session.stop_unknown", DomainSession, 503, OriginSystem, true, 6, "Stop Status Unknown"},
		{"collab.already_resolved", DomainCollab, 409, OriginClient, false, 5, "Already Resolved"},
		{"browser.driver_error", DomainBrowser, 502, OriginUpstream, true, 6, "Browser Driver Error"},
		{"connector.auth_error", DomainConnector, 502, OriginUpstream, false, 3, "Connector Auth Error"},
		{"harness.auth_required", DomainHarness, 502, OriginUpstream, false, 3, "Harness Auth Required"},
		{"harness.model_unavailable", DomainHarness, 503, OriginUpstream, true, 6, "Model Unavailable"},
		{"harness.policy_violation", DomainHarness, 403, OriginUpstream, false, 3, "Provider Policy Violation"},
		{"harness.context_overflow", DomainHarness, 422, OriginClient, false, 2, "Context Overflow"},
		{"harness.execution_error", DomainHarness, 502, OriginUpstream, true, 6, "Harness Execution Error"},
		{"host.unavailable", DomainHost, 503, OriginUpstream, true, 6, "Host Unavailable"},
	}

	got := All()
	if len(got) != len(want) {
		t.Fatalf("All() len = %d, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Code != w.Code || g.Owner != w.Owner || g.HTTPStatus != w.HTTPStatus ||
			g.Origin != w.Origin || g.Retryable != w.Retryable || g.CLIExitCode != w.CLIExitCode ||
			g.Title != w.Title {
			t.Fatalf("catalog[%d] = %+v, want %+v", i, g, w)
		}
		looked, ok := Lookup(w.Code)
		if !ok || looked.Code != w.Code || looked.HTTPStatus != w.HTTPStatus {
			t.Fatalf("Lookup(%q) = (%+v, %v), want registered entry", w.Code, looked, ok)
		}
	}
}

func TestValidateRegistryRejectsInvalidEntries(t *testing.T) {
	badCases := []struct {
		name string
		spec Spec
	}{
		{
			name: "unregistered",
			spec: Spec{Code: "common.fake", Owner: DomainCommon, HTTPStatus: 400, Origin: OriginClient, CLIExitCode: 2, Title: "Fake", DefaultDetail: "d", defaultCategory: CategoryValidation},
		},
		{
			name: "uppercase_code",
			spec: Spec{Code: "COMMON.BAD", Owner: DomainCommon, HTTPStatus: 400, Origin: OriginClient, CLIExitCode: 2, Title: "Bad", DefaultDetail: "d", defaultCategory: CategoryValidation, registered: true},
		},
		{
			name: "owner_mismatch",
			spec: Spec{Code: "auth.bad", Owner: DomainCommon, HTTPStatus: 401, Origin: OriginClient, CLIExitCode: 3, Title: "Bad", DefaultDetail: "d", defaultCategory: CategoryAuth, registered: true},
		},
		{
			name: "429_not_retryable",
			spec: Spec{Code: "common.bad_429", Owner: DomainCommon, HTTPStatus: 429, Origin: OriginClient, Retryable: false, CLIExitCode: 6, Title: "Bad", DefaultDetail: "d", defaultCategory: CategoryPolicy, registered: true},
		},
		{
			name: "400_retryable",
			spec: Spec{Code: "common.bad_400", Owner: DomainCommon, HTTPStatus: 400, Origin: OriginClient, Retryable: true, CLIExitCode: 2, Title: "Bad", DefaultDetail: "d", defaultCategory: CategoryValidation, registered: true},
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateRegistry([]Spec{tc.spec}); err == nil {
				t.Fatalf("expected validateRegistry to fail for %s", tc.name)
			}
		})
	}
}

func TestErrorsIsAsUnwrapAndUnregisteredFailClosed(t *testing.T) {
	cause := errors.New("sqlite busy")
	wrapped := NotFound.
		WithMessage("Bot not found.").
		WithDetails(map[string]string{"entity": "bot", "entity_id": "bot_1"}).
		WithCause(cause)

	if !errors.Is(wrapped, NotFound) {
		t.Fatal("expected errors.Is(wrapped, NotFound) = true")
	}
	if !errors.Is(wrapped, cause) {
		t.Fatal("expected errors.Is(wrapped, cause) = true")
	}
	if errors.Is(wrapped, Conflict) {
		t.Fatal("expected errors.Is(wrapped, Conflict) = false")
	}

	var target *Error
	if !errors.As(NotFound, &target) || target.Code() != NotFound.Code {
		t.Fatalf("errors.As(Spec, &*Error) failed: %+v", target)
	}

	// Unregistered literal fails closed to common.internal_error.
	forged := Spec{Code: "common.shadow", Owner: DomainCommon, HTTPStatus: http.StatusBadRequest}
	resolved := FromError(forged)
	if resolved.Code() != InternalError.Code || resolved.HTTPStatus() != http.StatusInternalServerError {
		t.Fatalf("forged spec must fail closed to common.internal_error, got %+v", resolved)
	}
}

func TestRetryAfterHeaderAndProblemDetail(t *testing.T) {
	cases := []struct {
		name    string
		err     *Error
		wantHdr string
		wantSet bool
	}{
		{
			name:    "rate_limited_ms_detail",
			err:     RateLimited.WithDetails(map[string]string{"retry_after_ms": "1501"}),
			wantHdr: "2",
			wantSet: true,
		},
		{
			name:    "upstream_rate_limited_seconds_detail",
			err:     UpstreamRateLimited.WithDetails(map[string]string{"retry_after_seconds": "42", "provider": "github"}),
			wantHdr: "42",
			wantSet: true,
		},
		{
			name:    "service_unavailable_explicit_retry_after",
			err:     ServiceUnavailable.WithRetryAfter(15),
			wantHdr: "15",
			wantSet: true,
		},
		{
			name:    "duration_rounding",
			err:     UpstreamRateLimited.WithRetryAfterDuration(1500 * time.Millisecond),
			wantHdr: "2",
			wantSet: true,
		},
		{
			name:    "conflict_ignores_detail_retry_after",
			err:     Conflict.WithDetails(map[string]string{"retry_after_seconds": "10"}),
			wantHdr: "",
			wantSet: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.err.RetryAfterHeader()
			if ok != tc.wantSet || got != tc.wantHdr {
				t.Fatalf("RetryAfterHeader() = (%q, %v), want (%q, %v)", got, ok, tc.wantHdr, tc.wantSet)
			}
			pd := tc.err.ToProblemDetail("/v1/test", "req_1", "4bf92f3577b34da6a3ce929d0e0e4736")
			if tc.wantSet {
				if pd.RetryAfterSeconds == nil {
					t.Fatal("expected retry_after_seconds in ProblemDetail")
				}
			} else if pd.RetryAfterSeconds != nil {
				t.Fatalf("expected nil retry_after_seconds, got %d", *pd.RetryAfterSeconds)
			}
		})
	}
}

func TestStackCapture5xxOnlyAndProblemDetailLeakGuard(t *testing.T) {
	err4xx := ValidationError.WithMessage("invalid name")
	if stack := err4xx.FormatStack(); stack != "" {
		t.Fatalf("4xx error must not capture stacktrace, got: %s", stack)
	}

	secretCause := errors.New("SELECT * FROM devices WHERE token = 'Bearer sk-super-secret-token-999'")
	err5xx := InternalError.
		WithCause(secretCause).
		WithDiag(Diagnosis{
			Category: CategoryStorage,
			Stage:    StageDALTx,
			Reason:   "sqlite_corrupt",
			Op:       "devices.Lookup",
			Provider: "sqlite",
		})
	if stack := err5xx.FormatStack(); stack == "" || !strings.Contains(stack, "TestStackCapture5xxOnlyAndProblemDetailLeakGuard") {
		t.Fatalf("5xx error must capture caller stacktrace, got: %q", stack)
	}

	pd := err5xx.ToProblemDetail("/v1/devices", "req_99", "4bf92f3577b34da6a3ce929d0e0e4736")
	rawBytes, err := json.Marshal(pd)
	if err != nil {
		t.Fatalf("json.Marshal(ProblemDetail): %v", err)
	}
	wire := string(rawBytes)

	// Retryable MUST always serialize even when false.
	if !strings.Contains(wire, `"retryable":false`) {
		t.Fatalf("expected explicit retryable:false in JSON, got %s", wire)
	}
	if !strings.Contains(wire, `"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`) {
		t.Fatalf("expected trace_id in JSON, got %s", wire)
	}

	forbiddenSubstrings := []string{
		"SELECT * FROM",
		"sk-super-secret-token-999",
		"Bearer",
		"sqlite_corrupt",
		"dal_tx",
		"devices.Lookup",
		"TestStackCapture5xxOnly",
		"errno_test.go",
	}
	for _, needle := range forbiddenSubstrings {
		if strings.Contains(wire, needle) {
			t.Fatalf("ProblemDetail leaked sensitive/internal text %q in wire JSON: %s", needle, wire)
		}
	}
}

func TestProjectFallbackAndUnknownErrorSanitization(t *testing.T) {
	known := Project("harness.context_overflow", "Context limit reached.")
	if known.Code != "harness.context_overflow" || known.Status != 422 || known.Origin != OriginClient || known.Retryable {
		t.Fatalf("unexpected known projection: %+v", known)
	}

	unknown := Project("unknown.UNREGISTERED_CODE", "")
	if unknown.Code != InternalError.Code || unknown.Status != 500 || unknown.Origin != OriginSystem || unknown.Retryable {
		t.Fatalf("unknown code must project to common.internal_error, got %+v", unknown)
	}

	raw := FromError(errors.New("raw db error with password=secret"))
	if raw.Code() != InternalError.Code || raw.Detail() != InternalError.DefaultDetail {
		t.Fatalf("FromError must sanitize raw error detail, got %+v", raw)
	}
	if raw.Unwrap() == nil {
		t.Fatal("FromError must retain raw error as internal cause for server logs")
	}
}
