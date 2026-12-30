package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/itchyny/gojq"
	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

const (
	maxAPIInputFileBytes = 2 * 1024 * 1024
	jqEvalTimeout        = 5 * time.Second
	maxJQOutputValues    = 10000
)

var allowedAPIMethods = map[string]struct{}{
	http.MethodGet:    {},
	http.MethodPost:   {},
	http.MethodPut:    {},
	http.MethodPatch:  {},
	http.MethodDelete: {},
	http.MethodHead:   {},
}

// forbiddenAPIHeaders blocks caller-supplied headers that could spoof internal
// scope metadata, hijack bearer auth, or smuggle framing/proxy headers.
var forbiddenAPIHeaders = map[string]struct{}{
	"authorization":       {},
	"proxy-authorization": {},
	"cookie":              {},
	"host":                {},
	"content-length":      {},
	"transfer-encoding":   {},
	"x-forwarded-for":     {},
	"x-real-ip":           {},
	"forwarded":           {},
}

func newAPICmd(rt *clictx.Runtime) *cobra.Command {
	var (
		queryFlags     []string
		headerFlags    []string
		dataRaw        string
		inputFile      string
		jqExpr         string
		idempotencyKey string
		timeoutSecs    float64
	)
	const hint = "ello api <GET|POST|PUT|PATCH|DELETE|HEAD> </v1/...> [-q k=v] [-H k:v] [-d '{...}' | --input-file <path>] [--jq '<expr>' | --fields <cols>] [--timeout <sec>] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "api <METHOD> <PATH>",
		Short: "Invoke any public /v1/ endpoint with optional --jq filtering",
		Args:  cobra.ExactArgs(2),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			method := strings.ToUpper(strings.TrimSpace(args[0]))
			if _, ok := allowedAPIMethods[method]; !ok {
				return clictx.ValidationErr(fmt.Sprintf("Unsupported HTTP method %q (allowed: GET, POST, PUT, PATCH, DELETE, HEAD).", args[0]))
			}
			reqPath := strings.TrimSpace(args[1])
			hasData := cmd.Flags().Changed("data")
			hasInputFile := strings.TrimSpace(inputFile) != ""
			trimmedJQ := strings.TrimSpace(jqExpr)

			if err := clictx.Check(
				func() error { return validatePublicAPIPath(reqPath) },
				clictx.IdempotencyKey(idempotencyKey),
				clictx.When(cmd.Flags().Changed("timeout"), clictx.FloatPositiveRange("--timeout", timeoutSecs, 3600, "seconds")),
				clictx.Reject(hasData && hasInputFile, "Specify either --data (-d) or --input-file, not both."),
				clictx.Reject(trimmedJQ != "" && rt.Flags() != nil && strings.TrimSpace(rt.Flags().Fields) != "", "--jq and --fields are mutually exclusive; specify only one."),
			); err != nil {
				return err
			}

			queryValues, err := parseAPIQueryFlags(queryFlags)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			customHeaders, err := parseAPIHeaderFlags(headerFlags)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}

			// Compile --jq BEFORE --dry-run and BEFORE any network call so syntax
			// errors always fail fast with exit code 2.
			var jqCode *gojq.Code
			if trimmedJQ != "" {
				jqCode, err = compileJQExpression(trimmedJQ)
				if err != nil {
					return clictx.ValidationErr(err.Error())
				}
			}

			var bodyVal any
			if hasData || hasInputFile {
				if method == http.MethodGet || method == http.MethodHead {
					return clictx.ValidationErr(fmt.Sprintf("%s requests must not include a JSON request body.", method))
				}
				bodyVal, err = loadAPIJSONBody(dataRaw, inputFile, hasInputFile)
				if err != nil {
					return clictx.ValidationErr(err.Error())
				}
			}

			customHeaders, err = mergeAPIIdempotencyHeader(customHeaders, idempotencyKey)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}

			if rt.IsDryRun() {
				return rt.EmitDryRun(cmd, method, reqPath, queryValues, customHeaders, bodyVal)
			}

			var httpTimeout time.Duration
			if cmd.Flags().Changed("timeout") && timeoutSecs > 0 {
				httpTimeout = time.Duration(timeoutSecs * float64(time.Second))
			}
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, httpTimeout)
			if err != nil {
				return err
			}
			for k, v := range customHeaders {
				client = client.WithHeader(k, v)
			}

			rawResp, err := client.DoRawJSON(cmd.Context(), method, reqPath, queryValues, bodyVal)
			if err != nil {
				return clictx.APIErr(err)
			}

			if jqCode != nil {
				return emitJQFilteredResult(cmd.Context(), rt, jqCode, rawResp, hint)
			}

			if len(bytes.TrimSpace(rawResp)) == 0 {
				return rt.WriteResult(cmd, map[string]any{"ok": true})
			}
			var decoded any
			dec := json.NewDecoder(bytes.NewReader(rawResp))
			dec.UseNumber()
			if err := dec.Decode(&decoded); err != nil {
				return clictx.RetryableErr(
					output.CodeUpstreamError,
					fmt.Sprintf("Failed to decode response JSON: %v", err),
					hint,
					map[string]any{"reason": "invalid_response_json"},
				)
			}
			return rt.WriteResult(cmd, decoded)
		}),
	}

	cmd.Flags().StringArrayVarP(&queryFlags, "query", "q", nil, "Query parameter in key=value form (repeatable)")
	cmd.Flags().StringArrayVarP(&headerFlags, "header", "H", nil, "Additional HTTP header in key:value form (repeatable)")
	cmd.Flags().StringVarP(&dataRaw, "data", "d", "", "JSON request body")
	cmd.Flags().StringVar(&inputFile, "input-file", "", "Path to a local JSON file used as request body")
	cmd.Flags().StringVar(&jqExpr, "jq", "", "Pure-Go gojq filter expression (mutually exclusive with --fields)")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	cmd.Flags().Float64Var(&timeoutSecs, "timeout", 0, "Optional HTTP request timeout in seconds (defaults to 8s)")
	return cmd
}

func validatePublicAPIPath(reqPath string) error {
	if reqPath == "" {
		return errors.New("API path must not be empty")
	}
	if err := clictx.ValidateNoControlChars(reqPath, "path"); err != nil {
		return err
	}
	if strings.Contains(reqPath, "://") || strings.HasPrefix(reqPath, "//") {
		return fmt.Errorf("API path %q must be a relative /v1/... route, not an external URL", reqPath)
	}
	if strings.ContainsAny(reqPath, "?#\\") {
		return errors.New("API path must not contain '?', '#', or '\\'; pass query parameters via -q/--query")
	}
	if !strings.HasPrefix(reqPath, "/v1/") || len(reqPath) <= len("/v1/") {
		return fmt.Errorf("API path %q must target a public /v1/... endpoint", reqPath)
	}
	lowerRaw := strings.ToLower(reqPath)
	if strings.Contains(lowerRaw, "/internal/") || strings.HasSuffix(lowerRaw, "/internal") {
		return fmt.Errorf("API path %q is forbidden; /internal/ routes are not accessible via 'ello api'", reqPath)
	}
	for _, seg := range strings.Split(reqPath[1:], "/") {
		if seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return fmt.Errorf("API path %q must not contain traversal segments ('..')", reqPath)
		}
		decoded, err := url.PathUnescape(seg)
		if err != nil {
			return fmt.Errorf("API path %q has invalid percent-encoding: %w", reqPath, err)
		}
		if strings.ContainsRune(decoded, '%') {
			return fmt.Errorf("API path %q must not contain double-encoded percent sequences", reqPath)
		}
		if decoded == "." || decoded == ".." || strings.Contains(decoded, "..") ||
			strings.ContainsAny(decoded, "/\\?#") || hasASCIIControl(decoded) {
			return fmt.Errorf("API path %q contains forbidden encoded characters", reqPath)
		}
		if strings.EqualFold(decoded, "internal") {
			return fmt.Errorf("API path %q is forbidden; /internal/ routes are not accessible via 'ello api'", reqPath)
		}
	}
	return nil
}

func hasASCIIControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func parseAPIQueryFlags(rawFlags []string) (url.Values, error) {
	if len(rawFlags) == 0 {
		return nil, nil
	}
	vals := make(url.Values, len(rawFlags))
	for _, item := range rawFlags {
		if err := clictx.ValidateNoControlChars(item, "--query"); err != nil {
			return nil, err
		}
		k, v, ok := strings.Cut(item, "=")
		key := strings.TrimSpace(k)
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid --query %q (expected key=value)", item)
		}
		vals.Add(key, v)
	}
	return vals, nil
}

func parseAPIHeaderFlags(rawFlags []string) (map[string]string, error) {
	if len(rawFlags) == 0 {
		return nil, nil
	}
	hdrs := make(map[string]string, len(rawFlags))
	lowerIndex := make(map[string]string, len(rawFlags))
	for _, item := range rawFlags {
		if err := clictx.ValidateNoControlChars(item, "--header"); err != nil {
			return nil, err
		}
		k, v, ok := strings.Cut(item, ":")
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid --header %q (expected Key: Value)", item)
		}
		lowerKey := strings.ToLower(key)
		if _, blocked := forbiddenAPIHeaders[lowerKey]; blocked || strings.HasPrefix(lowerKey, "x-ello-") {
			return nil, fmt.Errorf("header %q is forbidden for security and scope isolation", key)
		}
		if prevKey, dup := lowerIndex[lowerKey]; dup {
			if lowerKey == "idempotency-key" && hdrs[prevKey] != val {
				return nil, fmt.Errorf("conflicting Idempotency-Key values supplied via --header (%q vs %q)", hdrs[prevKey], val)
			}
			delete(hdrs, prevKey)
		}
		canonicalKey := key
		if lowerKey == "idempotency-key" {
			canonicalKey = "Idempotency-Key"
		}
		lowerIndex[lowerKey] = canonicalKey
		hdrs[canonicalKey] = val
	}
	return hdrs, nil
}

func mergeAPIIdempotencyHeader(customHeaders map[string]string, idempotencyKey string) (map[string]string, error) {
	trimmed := strings.TrimSpace(idempotencyKey)
	if trimmed == "" {
		return customHeaders, nil
	}
	if customHeaders == nil {
		return map[string]string{"Idempotency-Key": trimmed}, nil
	}
	for k, v := range customHeaders {
		if !strings.EqualFold(k, "Idempotency-Key") {
			continue
		}
		if strings.TrimSpace(v) != trimmed {
			return nil, fmt.Errorf(
				"conflicting Idempotency-Key values between --header (%q) and --idempotency-key (%q)",
				v, trimmed,
			)
		}
		delete(customHeaders, k)
	}
	customHeaders["Idempotency-Key"] = trimmed
	return customHeaders, nil
}

func loadAPIJSONBody(dataRaw, inputFile string, hasInputFile bool) (any, error) {
	var raw []byte
	if hasInputFile {
		loaded, err := clictx.ReadSafeRegularFile(inputFile, maxAPIInputFileBytes)
		if err != nil {
			return nil, fmt.Errorf("failed to read --input-file: %w", err)
		}
		raw = loaded
	} else {
		raw = []byte(dataRaw)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("JSON request body must not be empty")
	}
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("invalid JSON request body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err == nil {
		return nil, errors.New("JSON request body must contain a single JSON value")
	}
	return decoded, nil
}

func compileJQExpression(expr string) (*gojq.Code, error) {
	if err := clictx.ValidateNoControlChars(expr, "--jq"); err != nil {
		return nil, err
	}
	q, err := gojq.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid --jq expression: %w", err)
	}
	code, err := gojq.Compile(q)
	if err != nil {
		return nil, fmt.Errorf("compile --jq expression: %w", err)
	}
	return code, nil
}

func emitJQFilteredResult(ctx context.Context, rt *clictx.Runtime, code *gojq.Code, rawResp json.RawMessage, hint string) error {
	// gojq requires standard Go JSON types (float64/bool/string/[]any/map[string]any/nil);
	// json.Number is rejected by gojq, so decode with standard json.Unmarshal.
	var input any
	if len(bytes.TrimSpace(rawResp)) == 0 {
		input = map[string]any{"ok": true}
	} else if err := json.Unmarshal(rawResp, &input); err != nil {
		return clictx.RetryableErr(
			output.CodeUpstreamError,
			fmt.Sprintf("Failed to decode response JSON for --jq: %v", err),
			hint,
			map[string]any{"reason": "invalid_response_json"},
		)
	}

	jqCtx, cancel := context.WithTimeout(ctx, jqEvalTimeout)
	defer cancel()

	iter := code.RunWithContext(jqCtx, input)
	results := make([]any, 0, 1)
	for {
		val, ok := iter.Next()
		if !ok {
			break
		}
		if err, isErr := val.(error); isErr {
			var haltErr *gojq.HaltError
			if errors.As(err, &haltErr) && haltErr.Value() == nil {
				break
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(jqCtx.Err(), context.DeadlineExceeded) {
				return clictx.RetryableErr(
					output.CodeTimeout,
					"The --jq expression timed out.",
					hint,
					map[string]any{"reason": "jq_timeout"},
				)
			}
			return clictx.ValidationErr(fmt.Sprintf("Failed to evaluate --jq expression: %v", err))
		}
		results = append(results, val)
		if len(results) > maxJQOutputValues {
			return clictx.ValidationErr(fmt.Sprintf("The --jq expression produced more than %d values; narrow your filter.", maxJQOutputValues))
		}
	}

	var outVal any
	switch len(results) {
	case 0:
		outVal = nil
	case 1:
		outVal = results[0]
	default:
		outVal = results
	}

	if err := validateJSONFiniteNumbers(outVal); err != nil {
		return clictx.ValidationErr(err.Error())
	}

	bounded, err := output.TruncateToBudget(outVal, output.TruncateOptions{
		MaxBytes: output.MaxOutputBytes,
		Guidance: "Filtered --jq output exceeded 16 KiB limit and was safely truncated. Narrow the --jq selector.",
	})
	if err != nil {
		return clictx.ValidationErr(fmt.Sprintf("Failed to serialize --jq output as JSON: %v", err))
	}
	if err := rt.Printer().WriteJSON(bounded); err != nil {
		return clictx.ValidationErr(fmt.Sprintf("Failed to encode --jq output as JSON: %v", err))
	}
	return nil
}

// validateJSONFiniteNumbers rejects non-finite floating-point values (NaN and ±Inf)
// produced by gojq expressions before JSON encoding, mapping them cleanly to exit 2.
func validateJSONFiniteNumbers(v any) error {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return errors.New("the --jq expression produced a non-finite number (NaN or Inf) that cannot be encoded as JSON")
		}
	case []any:
		for _, elem := range tv {
			if err := validateJSONFiniteNumbers(elem); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, elem := range tv {
			if err := validateJSONFiniteNumbers(elem); err != nil {
				return err
			}
		}
	}
	return nil
}
