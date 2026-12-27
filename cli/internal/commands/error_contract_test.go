package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestCLIAll34CodesAnd7TierExitCodesEndToEnd(t *testing.T) {
	specs := output.AllErrorSpecs()
	if len(specs) != 34 {
		t.Fatalf("expected 34 canonical error specs, got %d", len(specs))
	}

	specsByCode := make(map[string]output.ErrorSpec, len(specs))
	for _, sp := range specs {
		specsByCode[sp.Code] = sp
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := strings.TrimPrefix(r.URL.Path, "/v1/items/")
		sp, ok := specsByCode[code]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
		w.Header().Set("X-Request-ID", "req_"+code)
		w.Header().Set("X-Trace-ID", "4bf92f3577b34da6a3ce929d0e0e4736")
		if sp.HTTPStatus == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "9")
		}
		w.WriteHeader(sp.HTTPStatus)
		body, _ := json.Marshal(map[string]any{
			"type":      output.ErrorTypeURI(sp.Code),
			"title":     sp.Title,
			"status":    sp.HTTPStatus,
			"detail":    "simulated " + sp.Code,
			"instance":  r.URL.Path,
			"code":      sp.Code,
			"origin":    sp.Origin,
			"retryable": sp.Retryable,
			"hint":      "hint for " + sp.Code,
		})
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	setupHostEnv(t, srv.URL)

	for _, sp := range specs {
		t.Run(sp.Code, func(t *testing.T) {
			stdout, stderr, err := runCLI([]string{"items", "show", sp.Code}, nil)
			if stdout != "" {
				t.Fatalf("expected empty stdout on error, got %q", stdout)
			}
			var exitErr *ExitError
			if !errors.As(err, &exitErr) || exitErr.Code != sp.CLIExitCode {
				t.Fatalf("code %s (HTTP %d): expected exit %d, got err=%v stderr=%q", sp.Code, sp.HTTPStatus, sp.CLIExitCode, err, stderr)
			}
			prob := decodeProblemDetail(t, stderr)
			if prob.Code != sp.Code ||
				prob.Title != sp.Title ||
				prob.Status != sp.HTTPStatus ||
				prob.Origin != sp.Origin ||
				prob.Retryable != sp.Retryable ||
				prob.Type != output.ErrorTypeURI(sp.Code) ||
				prob.RequestID != "req_"+sp.Code ||
				prob.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" ||
				prob.Instance != "/v1/items/"+sp.Code {
				t.Fatalf("code %s ProblemDetail mismatch: %+v", sp.Code, prob)
			}
			if sp.HTTPStatus == http.StatusTooManyRequests && (prob.RetryAfterSeconds == nil || *prob.RetryAfterSeconds != 9) {
				t.Fatalf("code %s expected retry_after_seconds=9, got %+v", sp.Code, prob.RetryAfterSeconds)
			}
		})
	}
}

func TestSessionSendStreamFlatRFC9457ErrorAndTraceID(t *testing.T) {
	cases := []struct {
		name      string
		sessionID string
		emitEvent func(w http.ResponseWriter, runID string)
		wantExit  int
		wantCode  string
		wantTrace string
	}{
		{
			name:      "sse event error preserves ProblemDetail and trace_id",
			sessionID: "sess_err_trace",
			emitEvent: func(w http.ResponseWriter, runID string) {
				_, _ = fmt.Fprintf(w, "id: 1\nevent: error\ndata: {\"seq\":1,\"event\":\"error\",\"session_id\":\"sess_err_trace\",\"run_id\":%q,\"payload\":{\"type\":\"urn:ello:error:harness.model_unavailable\",\"title\":\"Model Unavailable\",\"status\":503,\"detail\":\"model overloaded\",\"code\":\"harness.model_unavailable\",\"origin\":\"upstream\",\"retryable\":true,\"retry_after_seconds\":15,\"trace_id\":\"0123456789abcdef0123456789abcdef\",\"request_id\":\"req_sse_1\",\"hint\":\"Switch fallback model\"}}\n\n", runID)
			},
			wantExit:  output.ExitRetryable,
			wantCode:  output.CodeHarnessModelUnavailable,
			wantTrace: "0123456789abcdef0123456789abcdef",
		},
		{
			name:      "sse terminal cancelled maps to session.run_cancelled exit 1",
			sessionID: "sess_cancelled",
			emitEvent: func(w http.ResponseWriter, runID string) {
				_, _ = fmt.Fprintf(w, "id: 1\nevent: run.state\ndata: {\"seq\":1,\"event\":\"run.state\",\"session_id\":\"sess_cancelled\",\"run_id\":%q,\"payload\":{\"status\":\"cancelled\"}}\n\n", runID)
			},
			wantExit: output.ExitRuntime,
			wantCode: output.CodeSessionRunCancelled,
		},
		{
			name:      "sse terminal interrupted maps to common.service_unavailable exit 6",
			sessionID: "sess_interrupted",
			emitEvent: func(w http.ResponseWriter, runID string) {
				_, _ = fmt.Fprintf(w, "id: 1\nevent: run.state\ndata: {\"seq\":1,\"event\":\"run.state\",\"session_id\":\"sess_interrupted\",\"run_id\":%q,\"payload\":{\"status\":\"interrupted\"}}\n\n", runID)
			},
			wantExit: output.ExitRetryable,
			wantCode: output.CodeServiceUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var connected atomic.Bool
			postReceived := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				flusher, _ := w.(http.Flusher)
				switch r.URL.Path {
				case "/v1/sessions/" + tc.sessionID + "/stream":
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = fmt.Fprint(w, ":connected\n")
					if flusher != nil {
						flusher.Flush()
					}
					connected.Store(true)
					select {
					case runID := <-postReceived:
						tc.emitEvent(w, runID)
						if flusher != nil {
							flusher.Flush()
						}
					case <-r.Context().Done():
					}
				case "/v1/sessions/" + tc.sessionID + "/messages":
					postReceived <- "run_sse_test"
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(`{"session_id":"` + tc.sessionID + `","disposition":"started","delivery_mode":"auto","input_id":"in_1","run_id":"run_sse_test"}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			setupHostEnv(t, srv.URL)

			_, stderr, err := runCLI([]string{"session", "send", tc.sessionID, "--body", "go", "--stream", "--timeout", "5"}, nil)
			var exitErr *ExitError
			if !errors.As(err, &exitErr) || exitErr.Code != tc.wantExit {
				t.Fatalf("expected exit %d, got err=%v stderr=%q", tc.wantExit, err, stderr)
			}
			prob := decodeProblemDetail(t, stderr)
			if prob.Code != tc.wantCode {
				t.Fatalf("expected code %s, got %+v", tc.wantCode, prob)
			}
			if tc.wantTrace != "" && prob.TraceID != tc.wantTrace {
				t.Fatalf("expected trace_id %q, got %+v", tc.wantTrace, prob)
			}
		})
	}
}

func TestCLINoUppercaseLocalErrorCodesDrift(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve caller path")
	}
	cliRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))

	// Uppercase error identifiers not permitted outside the 34 domain.reason codes.
	bannedCodes := map[string]struct{}{
		"INVALID_ARGS":               {},
		"INVALID_BASE_URL":           {},
		"INVALID_BRIDGE_URL":         {},
		"VALIDATION_ERROR":           {},
		"AMBIGUOUS_PROJECT":          {},
		"AMBIGUOUS_BROWSER_PROFILE":  {},
		"MISSING_AUTH":               {},
		"AGENT_AUTH_INCOMPLETE":      {},
		"INVALID_AGENT_ENDPOINT":     {},
		"MISSING_BRIDGE_CREDENTIALS": {},
		"MISSING_AGENT_CREDENTIALS":  {},
		"TOKEN_UNAVAILABLE":          {},
		"HOST_TOKEN_REQUIRED":        {},
		"FORBIDDEN":                  {},
		"UNAUTHORIZED":               {},
		"RESOURCE_NOT_FOUND":         {},
		"NO_PROJECTS":                {},
		"SCHEMA_NOT_FOUND":           {},
		"SKILL_NOT_FOUND":            {},
		"REFERENCE_NOT_FOUND":        {},
		"REFERENCE_UNAVAILABLE":      {},
		"NO_BROWSER_PROFILE":         {},
		"CONFIRMATION_REQUIRED":      {},
		"OFFER_REQUIRED":             {},
		"CONNECTION_REFUSED":         {},
		"STREAM_CLOSED":              {},
		"STREAM_RESYNC_REQUIRED":     {},
		"REQUEST_TIMEOUT":            {},
		"STREAM_TIMEOUT":             {},
		"JQ_TIMEOUT":                 {},
		"REQUEST_FAILED":             {},
		"HTTP_ERROR":                 {},
		"INVALID_RESPONSE_JSON":      {},
		"INVALID_ITEM_RESPONSE":      {},
		"INVALID_ATTACHMENT_PAYLOAD": {},
		"INTERNAL_ERROR":             {},
		"WRITE_FAILED":               {},
		"SCHEMA_LOAD_FAILED":         {},
		"SKILLS_LOAD_FAILED":         {},
		"SKILL_BACKUP_FAILED":        {},
		"SKILL_WRITE_FAILED":         {},
		"SKILL_MANIFEST_FAILED":      {},
		"INVALID_SCREENSHOT_DATA":    {},
		"SCREENSHOT_WRITE_FAILED":    {},
		"BROWSER_ACTION_FAILED":      {},
		"BROWSER_BATCH_FAILED":       {},
		"RUN_CANCELLED":              {},
		"SESSION_RUN_ERROR":          {},
		"REVISION_CONFLICT":          {},
		"ETAG_CONFLICT":              {},
		"STALE_DISPATCH":             {},
		"IDEMPOTENCY_CONFLICT":       {},
		"SWARM_SCOPE_FORBIDDEN":      {},
		"INVALID_RUN_TOKEN":          {},
		"MEMORY_NOT_FOUND":           {},
	}

	fset := token.NewFileSet()
	var violations []string

	err := filepath.WalkDir(cliRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "tools" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") || strings.HasSuffix(d.Name(), "_gen.go") {
			return nil
		}
		fileAST, pErr := parser.ParseFile(fset, path, nil, 0)
		if pErr != nil {
			return pErr
		}
		rel, _ := filepath.Rel(cliRoot, path)
		ast.Inspect(fileAST, func(n ast.Node) bool {
			bl, ok := n.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				return true
			}
			val, uErr := strconv.Unquote(bl.Value)
			if uErr != nil {
				return true
			}
			if _, banned := bannedCodes[val]; banned {
				pos := fset.Position(bl.Pos())
				violations = append(violations, fmt.Sprintf("%s:%d uses retired uppercase error code %q", filepath.ToSlash(rel), pos.Line, val))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk cli root: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("found retired uppercase error codes in cli production files:\n%s", strings.Join(violations, "\n"))
	}
}
