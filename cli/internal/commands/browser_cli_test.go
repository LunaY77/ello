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

func TestBrowserCLIFailureExitsNonZeroWithTopLevelOKFalse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/v1/browser/action":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"action": "action",
				"data": {
					"ok": false,
					"browser_tab_id": "btab_1",
					"error_code": "EVAL_ERROR",
					"error_message": "ReferenceError: boom is not defined",
					"effects": {"console_errors": ["ReferenceError: boom is not defined"]}
				}
			}`))
		case "/internal/v1/browser/batch":
			_, _ = w.Write([]byte(`{
				"ok": true,
				"action": "batch",
				"data": {
					"ok": false,
					"browser_tab_id": "btab_1",
					"completed_steps": 1,
					"results": [
						{"index": 0, "action": "click", "ok": true},
						{"index": 1, "action": "eval", "ok": false, "error_code": "EVAL_ERROR", "error_message": "SyntaxError: unexpected token"}
					]
				}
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
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRuntime || !exitErr.Reported {
		t.Fatalf("expected ExitError(code=1, Reported=true) for failed browser action, got err=%v stderr=%q", err, stderr)
	}
	var actionEnv struct {
		OK        bool           `json:"ok"`
		ErrorCode string         `json:"error_code"`
		Message   string         `json:"message"`
		Action    string         `json:"action"`
		Data      map[string]any `json:"data"`
	}
	if decErr := json.Unmarshal([]byte(stdout), &actionEnv); decErr != nil {
		t.Fatalf("decode failed action JSON: %v\nstdout=%q", decErr, stdout)
	}
	if actionEnv.OK || actionEnv.ErrorCode != "EVAL_ERROR" || !strings.Contains(actionEnv.Message, "ReferenceError: boom is not defined") || actionEnv.Action != "action" {
		t.Fatalf("unexpected failed action envelope: %+v", actionEnv)
	}

	stdout, stderr, err = runCLI([]string{
		"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","selector":"#a"},{"action":"eval","script":"("}]`,
	}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRuntime {
		t.Fatalf("expected exit 1 for failed browser batch, got err=%v stderr=%q", err, stderr)
	}
	var batchEnv struct {
		OK        bool   `json:"ok"`
		ErrorCode string `json:"error_code"`
		Message   string `json:"message"`
		Action    string `json:"action"`
	}
	if decErr := json.Unmarshal([]byte(stdout), &batchEnv); decErr != nil {
		t.Fatalf("decode failed batch JSON: %v\nstdout=%q", decErr, stdout)
	}
	if batchEnv.OK || batchEnv.ErrorCode != "EVAL_ERROR" || !strings.Contains(batchEnv.Message, "SyntaxError: unexpected token") || batchEnv.Action != "batch" {
		t.Fatalf("unexpected failed batch envelope: %+v", batchEnv)
	}
}

func TestBrowserCLISuccessAlwaysHasTopLevelOKTrue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/browser/profiles":
			_, _ = w.Write([]byte(`{"items":[{"id":"bprof_1","name":"Default","scope_kind":"global","owner_id":"","partition_key":"persist:default"}]}`))
		case "/internal/v1/browser/profiles":
			_, _ = w.Write([]byte(`{"action":"profiles","data":{"items":[{"id":"bprof_1","name":"Default","scope_kind":"global","owner_id":"","partition_key":"persist:default"}]}}`))
		case "/internal/v1/browser/tabs":
			_, _ = w.Write([]byte(`{"action":"tabs","data":{"items":[]}}`))
		case "/internal/v1/browser/open":
			_, _ = w.Write([]byte(`{"action":"open","data":{"browser_tab_id":"btab_1"}}`))
		case "/internal/v1/browser/snapshot":
			_, _ = w.Write([]byte(`{"action":"snapshot","data":{"browser_tab_id":"btab_1","snapshot_text":"ok"}}`))
		case "/internal/v1/browser/action":
			_, _ = w.Write([]byte(`{"action":"action","data":{"ok":true,"browser_tab_id":"btab_1"}}`))
		case "/internal/v1/browser/batch":
			_, _ = w.Write([]byte(`{"action":"batch","data":{"ok":true,"completed_steps":1,"steps":[{"index":0,"ok":true}]}}`))
		case "/internal/v1/browser/close":
			_, _ = w.Write([]byte(`{"action":"close","data":{"closed":true}}`))
		case "/internal/v1/browser/handoff_resume":
			_, _ = w.Write([]byte(`{"action":"handoff_resume","data":{"handoff_active":false}}`))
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
		if r.URL.Path == "/internal/v1/browser/action" {
			resp, _ := json.Marshal(map[string]any{
				"ok":     true,
				"action": "action",
				"data": map[string]any{
					"ok":             true,
					"browser_tab_id": "btab_shot",
					"output":         dataURI,
				},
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
		t.Fatal("expected VALIDATION_ERROR for --out with non-screenshot action")
	} else if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "VALIDATION_ERROR" {
		t.Fatalf("expected VALIDATION_ERROR, got %+v", env)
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
		case "/internal/v1/browser/snapshot":
			_ = json.NewDecoder(r.Body).Decode(&gotSnapBody)
			_, _ = w.Write([]byte(`{"ok":true,"action":"snapshot","data":{"browser_tab_id":"btab_recent","snapshot":"ok"}}`))
		case "/internal/v1/browser/action":
			_ = json.NewDecoder(r.Body).Decode(&gotShotBody)
			resp, _ := json.Marshal(map[string]any{
				"ok":     true,
				"action": "action",
				"data": map[string]any{
					"ok":             true,
					"browser_tab_id": "btab_recent",
					"output":         dataURI,
				},
			})
			_, _ = w.Write(resp)
		case "/internal/v1/browser/open":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{
				"ok": false,
				"error_code": "PATH_ACCESS_DENIED",
				"message": "Local file:// navigation requires configured workspace roots.",
				"details": {
					"usage_hint": "Start a local HTTP server bound to 127.0.0.1 (e.g. python3 -m http.server --bind 127.0.0.1 0) and open http://127.0.0.1:<port>/... instead."
				}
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
		t.Fatal("expected VALIDATION_ERROR when click omits --tab-id")
	} else if env := decodeErrorEnvelope(t, clickErr); env.Error.Code != "VALIDATION_ERROR" {
		t.Fatalf("expected VALIDATION_ERROR, got %+v", env)
	}

	// file:// 403 maps to exit 3 and preserves server hint.
	_, fileErrOut, err := runCLI([]string{"browser", "open", "file:///tmp/demo.html"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit 3 for 403 file:// open, got err=%v stderr=%q", err, fileErrOut)
	}
	if env := decodeErrorEnvelope(t, fileErrOut); env.Error.Code != "PATH_ACCESS_DENIED" {
		t.Fatalf("expected PATH_ACCESS_DENIED, got %+v", env)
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
		case "/internal/v1/browser/action":
			lastActionReq = nil
			_ = json.NewDecoder(r.Body).Decode(&lastActionReq)
			out := "ok"
			if lastActionReq["action"] == "screenshot" {
				out = shotPayload
			}
			resp, _ := json.Marshal(map[string]any{
				"ok":     true,
				"action": "action",
				"data": map[string]any{
					"ok":             true,
					"browser_tab_id": "btab_fmt",
					"output":         out,
				},
			})
			_, _ = w.Write(resp)
		case "/internal/v1/browser/handoff_resume":
			lastResumeReq = nil
			_ = json.NewDecoder(r.Body).Decode(&lastResumeReq)
			_, _ = w.Write([]byte(`{"ok":true,"action":"handoff_resume","data":{"handoff_active":false}}`))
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
	}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR for invalid --direction, got err=%v stderr=%q", err, errOut)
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
	}, nil); err == nil || !strings.Contains(errOut, "INVALID_SCREENSHOT_DATA") {
		t.Fatalf("expected INVALID_SCREENSHOT_DATA for non-image bytes to .png, got err=%v stderr=%q", err, errOut)
	}
}

func TestBrowserOpenFailClosedAndValidationBoundaries(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// 1. Standalone host `browser open` without bridge credentials fails closed (exit 3)
	//    with zero HTTP calls (never probing /v1/browser/profiles).
	setupHostEnv(t, srv.URL)
	_, errOut, err := runCLI([]string{"browser", "open", "https://example.com"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("standalone browser open: expected exit 3, got err=%v stderr=%q", err, errOut)
	}
	if env := decodeErrorEnvelope(t, errOut); env.Error.Code != "MISSING_BRIDGE_CREDENTIALS" {
		t.Fatalf("expected MISSING_BRIDGE_CREDENTIALS, got %+v", env)
	}

	// 2. `browser open --dry-run` emits exact payload targeting /internal/v1/browser/open
	//    with empty profile_id preserved for bridge-side default selection and zero HTTP calls.
	dryOut, dryErr, err := runCLI([]string{"browser", "open", "https://example.com", "--dry-run"}, nil)
	if err != nil {
		t.Fatalf("browser open --dry-run failed: err=%v stderr=%q", err, dryErr)
	}
	if !strings.Contains(dryOut, `"/internal/v1/browser/open"`) || !strings.Contains(dryOut, `"profile_id":""`) || !strings.Contains(dryOut, `"is_pinned":false`) {
		t.Fatalf("unexpected browser open --dry-run output: %s", dryOut)
	}

	// 3. Validation boundary guards fail with exit 2 and zero HTTP calls.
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
		exitErr = nil
		if !errors.As(vErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, vErr, vErrOut)
		}
		if env := decodeErrorEnvelope(t, vErrOut); env.Error.Code != "VALIDATION_ERROR" {
			t.Fatalf("%v: expected VALIDATION_ERROR, got %+v", argv, env)
		}
	}
	if hits != 0 {
		t.Fatalf("expected ZERO HTTP calls across fail-closed, dry-run, and validation tests, got %d", hits)
	}
}
