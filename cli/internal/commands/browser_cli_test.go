package commands

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestBrowserCLIFailureEmitsFlatRFC9457AndExit6(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/browser/action":
			_, _ = w.Write([]byte(`{
				"ok": false,
				"browser_tab_id": "btab_1",
				"error_code": "EVAL_ERROR",
				"error_message": "ReferenceError: boom is not defined",
				"effects": {"console_errors": ["ReferenceError: boom is not defined"]}
			}`))
		case "/v1/browser/batch":
			_, _ = w.Write([]byte(`{
				"ok": false,
				"browser_tab_id": "btab_1",
				"completed_steps": 1,
				"results": [
					{"index": 0, "action": "click", "ok": true},
					{"index": 1, "action": "eval", "ok": false, "error_code": "EVAL_ERROR", "error_message": "SyntaxError: unexpected token"}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	stdout, stderr, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_1", "--action", "eval", "--value", "boom()",
	}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRetryable || !exitErr.Reported {
		t.Fatalf("expected ExitError(code=6, Reported=true) for failed browser action, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("expected empty stdout on browser action failure, got %q", stdout)
	}
	if strings.Contains(stderr, `"error_code"`) {
		t.Fatalf("browser failure stderr must not contain top-level error_code: %q", stderr)
	}
	prob := decodeProblemDetail(t, stderr)
	if prob.Code != output.CodeBrowserDriverError || !prob.Retryable || prob.Origin != output.OriginUpstream || !strings.Contains(prob.Detail, "ReferenceError: boom is not defined") {
		t.Fatalf("unexpected failed action ProblemDetail: %+v", prob)
	}
	if prob.Details["dom_reason"] != "EVAL_ERROR" || prob.Details["browser_tab_id"] != "btab_1" {
		t.Fatalf("expected dom_reason and browser_tab_id in details: %+v", prob.Details)
	}

	stdout, stderr, err = runCLI([]string{
		"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","selector":"#a"},{"action":"eval","script":"("}]`,
	}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRetryable {
		t.Fatalf("expected exit 6 for failed browser batch, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("expected empty stdout on browser batch failure, got %q", stdout)
	}
	prob = decodeProblemDetail(t, stderr)
	if prob.Code != output.CodeBrowserDriverError || !prob.Retryable || prob.Details["dom_reason"] != "EVAL_ERROR" || !strings.Contains(prob.Detail, "SyntaxError: unexpected token") {
		t.Fatalf("unexpected failed batch ProblemDetail: %+v", prob)
	}
}

func TestBrowserCLISuccessAlwaysHasTopLevelOKTrue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/browser/profiles":
			_, _ = w.Write([]byte(`{"items":[{"id":"bprof_1","name":"Default","scope_kind":"global","owner_id":"","partition_key":"persist:default"}]}`))
		case "/v1/browser/tabs":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/v1/browser/open":
			_, _ = w.Write([]byte(`{"id":"btab_1","profile_id":"bprof_1","url":"https://example.com"}`))
		case "/v1/browser/snapshot":
			_, _ = w.Write([]byte(`{"browser_tab_id":"btab_1","snapshot":"ok"}`))
		case "/v1/browser/action":
			_, _ = w.Write([]byte(`{"ok":true,"browser_tab_id":"btab_1"}`))
		case "/v1/browser/batch":
			_, _ = w.Write([]byte(`{"ok":true,"completed_steps":1,"results":[{"index":0,"ok":true}]}`))
		case "/v1/browser/close":
			_, _ = w.Write([]byte(`{"browser_tab_id":"btab_1","closed":true}`))
		case "/v1/browser/handoff-resume":
			_, _ = w.Write([]byte(`{"browser_tab_id":"btab_1","handoff_active":false}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)
	bridgeCmds := [][]string{
		{"browser", "profiles"},
		{"browser", "tabs"},
		{"browser", "open", "https://example.com"},
		{"browser", "snapshot", "--tab-id", "btab_1"},
		{"browser", "action", "--tab-id", "btab_1", "--action", "click", "--selector", "#ok"},
		{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","selector":"#ok"}]`},
		{"browser", "close", "--tab-id", "btab_1"},
		{"browser", "handoff-resume", "--tab-id", "btab_1"},
	}
	for _, args := range bridgeCmds {
		out, stderr, err := runCLI(args, nil)
		if err != nil {
			t.Fatalf("%v failed: err=%v stderr=%q", args, err, stderr)
		}
		assertJSONHasOKTrue(t, out)
	}

	setupHostEnv(t, srv.URL)
	out, stderr, err := runCLI([]string{"browser", "profiles"}, nil)
	if err != nil {
		t.Fatalf("standalone browser profiles failed: err=%v stderr=%q", err, stderr)
	}
	assertJSONHasOKTrue(t, out)
}

func TestBrowserActionScreenshotOutWritesDecodedPNGAndValidatesPathSafety(t *testing.T) {
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0xde, 0xad, 0xbe, 0xef,
	}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/browser/action" {
			resp, _ := json.Marshal(map[string]any{
				"ok":             true,
				"browser_tab_id": "btab_shot",
				"output":         dataURI,
			})
			_, _ = w.Write(resp)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	outDir := t.TempDir()
	shotPath := filepath.Join(outDir, "nested", "capture.png")

	stdout, stderr, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_shot", "--action", "screenshot", "--out", shotPath,
	}, nil)
	if err != nil {
		t.Fatalf("browser screenshot --out failed: err=%v stderr=%q", err, stderr)
	}
	if strings.Contains(stdout, "base64,") || strings.Contains(stdout, base64.StdEncoding.EncodeToString(pngBytes)) {
		t.Fatalf("screenshot --out must NOT dump base64 into stdout, got: %s", stdout)
	}
	var compact struct {
		OK        bool   `json:"ok"`
		SavedPath string `json:"saved_path"`
		Bytes     int    `json:"bytes"`
	}
	if decErr := json.Unmarshal([]byte(stdout), &compact); decErr != nil || !compact.OK || compact.Bytes != len(pngBytes) {
		t.Fatalf("unexpected compact screenshot metadata: %+v err=%v (%s)", compact, decErr, stdout)
	}
	written, readErr := os.ReadFile(shotPath)
	if readErr != nil || !bytes.Equal(written, pngBytes) {
		t.Fatalf("written PNG bytes mismatch: err=%v", readErr)
	}
	if runtime.GOOS != "windows" {
		if fi, statErr := os.Stat(shotPath); statErr != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("screenshot file permission mismatch: err=%v", statErr)
		}
	}

	if _, errOut, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_shot", "--action", "click", "--selector", "#btn", "--out", shotPath,
	}, nil); err == nil {
		t.Fatal("expected common.validation_error for --out with non-screenshot action")
	} else if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
		t.Fatalf("expected common.validation_error, got %+v", prob)
	}

	for _, badPath := range []string{
		filepath.Join(outDir, "NUL"),
		filepath.Join(outDir, "CON.png"),
		filepath.Join(outDir, "shot.png:evil"),
	} {
		if _, _, err := runCLI([]string{
			"browser", "action", "--tab-id", "btab_shot", "--action", "screenshot", "--out", badPath,
		}, nil); err == nil {
			t.Fatalf("expected error for unsafe --out path %q", badPath)
		}
	}

	symTarget := filepath.Join(outDir, "real.png")
	symPath := filepath.Join(outDir, "link.png")
	if err := os.WriteFile(symTarget, []byte("existing"), 0o600); err == nil {
		if symErr := os.Symlink(symTarget, symPath); symErr == nil {
			if _, _, err := runCLI([]string{
				"browser", "action", "--tab-id", "btab_shot", "--action", "screenshot", "--out", symPath,
			}, nil); err == nil {
				t.Fatalf("expected symlink --out target %q to be rejected", symPath)
			}
		}
	}
}

func TestBrowserDefaultActiveTabAndFileURLHint(t *testing.T) {
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02, 0x03}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	var (
		gotSnapBody map[string]any
		gotShotBody map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/browser/snapshot":
			_ = json.NewDecoder(r.Body).Decode(&gotSnapBody)
			_, _ = w.Write([]byte(`{"browser_tab_id":"btab_recent","snapshot":"ok"}`))
		case "/v1/browser/action":
			_ = json.NewDecoder(r.Body).Decode(&gotShotBody)
			resp, _ := json.Marshal(map[string]any{
				"ok":             true,
				"browser_tab_id": "btab_recent",
				"output":         dataURI,
			})
			_, _ = w.Write(resp)
		case "/v1/browser/open":
			w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{
				"type": "urn:ello:error:workspace.path_forbidden",
				"title": "Workspace Path Forbidden",
				"status": 403,
				"detail": "Local file:// navigation requires configured workspace roots.",
				"code": "workspace.path_forbidden",
				"origin": "client",
				"retryable": false,
				"hint": "Start a local HTTP server bound to 127.0.0.1 (e.g. python3 -m http.server --bind 127.0.0.1 0) and open http://127.0.0.1:<port>/... instead."
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	snapOut, snapErr, err := runCLI([]string{"browser", "snapshot"}, nil)
	if err != nil || !strings.Contains(snapOut, `"btab_recent"`) {
		t.Fatalf("browser snapshot without --tab-id failed: err=%v stderr=%q out=%s", err, snapErr, snapOut)
	}
	if tabVal, _ := gotSnapBody["browser_tab_id"].(string); tabVal != "" {
		t.Fatalf("expected empty browser_tab_id in snapshot payload, got %+v", gotSnapBody)
	}

	shotPath := filepath.Join(t.TempDir(), "default_tab.png")
	shotOut, shotErr, err := runCLI([]string{"browser", "screenshot", "--out", shotPath}, nil)
	if err != nil || !strings.Contains(shotOut, `"ok":true`) || gotShotBody["action"] != "screenshot" {
		t.Fatalf("unexpected screenshot result: err=%v stderr=%q out=%s req=%+v", err, shotErr, shotOut, gotShotBody)
	}

	if _, _, err := runCLI([]string{"browser", "action", "--action", "screenshot"}, nil); err != nil {
		t.Fatalf("browser action --action screenshot without --tab-id failed: %v", err)
	}
	if _, clickErr, err := runCLI([]string{"browser", "action", "--action", "click", "--selector", "#go"}, nil); err == nil {
		t.Fatal("expected common.validation_error when click omits --tab-id")
	} else if prob := decodeProblemDetail(t, clickErr); prob.Code != output.CodeValidationError {
		t.Fatalf("expected common.validation_error, got %+v", prob)
	}

	// file:// 403 maps to exit 3 and preserves server hint.
	_, fileErrOut, err := runCLI([]string{"browser", "open", "file:///tmp/demo.html"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit 3 for 403 file:// open, got err=%v stderr=%q", err, fileErrOut)
	}
	if prob := decodeProblemDetail(t, fileErrOut); prob.Code != output.CodeWorkspacePathForbidden || !strings.Contains(prob.Hint, "127.0.0.1") {
		t.Fatalf("expected workspace.path_forbidden with hint, got %+v", prob)
	}
}

func TestBrowserActionExtraArgsHandoffEpochAndScreenshotOutFormatIntegrity(t *testing.T) {
	// Build a genuine 4x4 JPEG image and a genuine 4x4 PNG image for format transcoding checks.
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 30, G: 140, B: 220, A: 255})
		}
	}
	var jpegBuf, pngBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}

	var (
		lastActionReq map[string]any
		lastResumeReq map[string]any
		shotPayload   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/browser/action":
			lastActionReq = nil
			_ = json.NewDecoder(r.Body).Decode(&lastActionReq)
			out := "ok"
			if lastActionReq["action"] == "screenshot" {
				out = shotPayload
			}
			resp, _ := json.Marshal(map[string]any{
				"ok":             true,
				"browser_tab_id": "btab_fmt",
				"output":         out,
			})
			_, _ = w.Write(resp)
		case "/v1/browser/handoff-resume":
			lastResumeReq = nil
			_ = json.NewDecoder(r.Body).Decode(&lastResumeReq)
			_, _ = w.Write([]byte(`{"browser_tab_id":"btab_fmt","handoff_active":false}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// 1. scroll --direction & --amount populate extra_args
	if _, stderr, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_fmt", "--action", "scroll", "--direction", "up", "--amount", "650", "--json",
	}, nil); err != nil {
		t.Fatalf("scroll with --direction/--amount failed: err=%v stderr=%q", err, stderr)
	}
	extra, _ := lastActionReq["extra_args"].(map[string]any)
	if extra["direction"] != "up" || extra["amount"] != float64(650) {
		t.Fatalf("expected extra_args={direction:up, amount:650}, got %+v", lastActionReq)
	}

	// Invalid --direction fails validation before HTTP call
	if _, errOut, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_fmt", "--action", "scroll", "--direction", "sideways", "--json",
	}, nil); err == nil || !strings.Contains(errOut, output.CodeValidationError) {
		t.Fatalf("expected common.validation_error for invalid --direction, got err=%v stderr=%q", err, errOut)
	}

	// 2. dialog --prompt-text populates extra_args.prompt_text
	if _, stderr, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_fmt", "--action", "dialog", "--value", "accept", "--prompt-text", "hello-prompt", "--json",
	}, nil); err != nil {
		t.Fatalf("dialog with --prompt-text failed: err=%v stderr=%q", err, stderr)
	}
	extra, _ = lastActionReq["extra_args"].(map[string]any)
	if extra["prompt_text"] != "hello-prompt" {
		t.Fatalf("expected extra_args.prompt_text='hello-prompt', got %+v", lastActionReq)
	}

	// 3. handoff-resume --expected-control-epoch populates expected_control_epoch (including explicit 0)
	if _, stderr, err := runCLI([]string{
		"browser", "handoff-resume", "--tab-id", "btab_fmt", "--action", "completed", "--expected-control-epoch", "3",
	}, nil); err != nil {
		t.Fatalf("handoff-resume with --expected-control-epoch failed: err=%v stderr=%q", err, stderr)
	}
	if lastResumeReq["expected_control_epoch"] != float64(3) {
		t.Fatalf("expected expected_control_epoch=3, got %+v", lastResumeReq)
	}
	if _, stderr, err := runCLI([]string{
		"browser", "handoff-resume", "--tab-id", "btab_fmt", "--action", "completed", "--expected-control-epoch", "0",
	}, nil); err != nil {
		t.Fatalf("handoff-resume with --expected-control-epoch 0 failed: err=%v stderr=%q", err, stderr)
	}
	if v, ok := lastResumeReq["expected_control_epoch"]; !ok || v != float64(0) {
		t.Fatalf("expected explicit expected_control_epoch=0 to be preserved, got %+v", lastResumeReq)
	}

	// 4. --out .png receiving a JPEG data URI MUST transcode to real PNG bytes (never JPEG bytes in .png)
	outDir := t.TempDir()
	pngOut := filepath.Join(outDir, "transcoded.png")
	shotPayload = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBuf.Bytes())
	if _, stderr, err := runCLI([]string{
		"browser", "screenshot", "--tab-id", "btab_fmt", "--selector", "#hero", "--out", pngOut, "--json",
	}, nil); err != nil {
		t.Fatalf("screenshot jpeg->png failed: err=%v stderr=%q", err, stderr)
	}
	if lastActionReq["selector"] != "#hero" {
		t.Fatalf("expected selector '#hero' forwarded, got %+v", lastActionReq)
	}
	writtenPng, err := os.ReadFile(pngOut)
	if err != nil {
		t.Fatalf("read transcoded png: %v", err)
	}
	if !bytes.HasPrefix(writtenPng, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		t.Fatalf("expected genuine PNG magic header, got %x", writtenPng[:min(16, len(writtenPng))])
	}
	if _, err := png.Decode(bytes.NewReader(writtenPng)); err != nil {
		t.Fatalf("transcoded .png is not a valid PNG image: %v", err)
	}

	// 5. --out .jpg receiving a PNG data URI transcodes to genuine JPEG bytes
	jpgOut := filepath.Join(outDir, "transcoded.jpg")
	shotPayload = "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBuf.Bytes())
	if _, stderr, err := runCLI([]string{
		"browser", "screenshot", "--tab-id", "btab_fmt", "--out", jpgOut, "--json",
	}, nil); err != nil {
		t.Fatalf("screenshot png->jpg failed: err=%v stderr=%q", err, stderr)
	}
	writtenJpg, err := os.ReadFile(jpgOut)
	if err != nil {
		t.Fatalf("read transcoded jpg: %v", err)
	}
	if !bytes.HasPrefix(writtenJpg, []byte{0xff, 0xd8, 0xff}) {
		t.Fatalf("expected genuine JPEG magic header, got %x", writtenJpg[:min(16, len(writtenJpg))])
	}
	if _, err := jpeg.Decode(bytes.NewReader(writtenJpg)); err != nil {
		t.Fatalf("transcoded .jpg is not a valid JPEG image: %v", err)
	}

	// 6. Corrupt non-image payload written to .png fails closed
	badPngOut := filepath.Join(outDir, "corrupt.png")
	shotPayload = "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("not-an-image"))
	if _, errOut, err := runCLI([]string{
		"browser", "screenshot", "--tab-id", "btab_fmt", "--out", badPngOut, "--json",
	}, nil); err == nil {
		t.Fatalf("expected common.internal_error for non-image bytes to .png, got nil")
	} else if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeInternalError || prob.Details["reason"] != "invalid_screenshot_data" {
		t.Fatalf("expected common.internal_error (invalid_screenshot_data), got %+v", prob)
	}
}

func TestBrowserOpenFailClosedAndValidationBoundaries(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// 1. `browser open --dry-run` emits exact payload targeting /v1/browser/open
	//    with empty profile_id preserved for server-side default selection and zero HTTP calls.
	setupHostEnv(t, srv.URL)
	dryOut, dryErr, err := runCLI([]string{"browser", "open", "https://example.com", "--dry-run"}, nil)
	if err != nil {
		t.Fatalf("browser open --dry-run failed: err=%v stderr=%q", err, dryErr)
	}
	if !strings.Contains(dryOut, `"/v1/browser/open"`) || !strings.Contains(dryOut, `"profile_id":""`) || !strings.Contains(dryOut, `"is_pinned":false`) {
		t.Fatalf("unexpected browser open --dry-run output: %s", dryOut)
	}

	// 2. Validation boundary guards fail with exit 2 and zero HTTP calls.
	invalidCmds := [][]string{
		{"browser", "open", "https://a.test", "--url", "https://b.test"},
		{"browser", "open", "--url", ""},
		{"browser", "batch", "--tab-id", "btab_1", "--steps-json", ""},
		{"browser", "batch", "--tab-id", "btab_1", "--steps-json", "[]"},
		{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `{"action":"click"}`},
		{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `["not-an-object"]`},
		{"browser", "handoff-resume", "--tab-id", "btab_1", "--expected-control-epoch", "-1"},
		{"browser", "handoff-resume", "--tab-id", "btab_1", "--action", "invalid"},
		{"browser", "action", "--tab-id", "btab_1", "--action", "scroll", "--amount", "0"},
		{"browser", "action", "--tab-id", "btab_1", "--action", "wait", "--ms", "0"},
	}
	for _, argv := range invalidCmds {
		_, vErrOut, vErr := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(vErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, vErr, vErrOut)
		}
		if prob := decodeProblemDetail(t, vErrOut); prob.Code != output.CodeValidationError {
			t.Fatalf("%v: expected common.validation_error, got %+v", argv, prob)
		}
	}
	if hits != 0 {
		t.Fatalf("expected ZERO HTTP calls across dry-run and validation tests, got %d", hits)
	}
}
