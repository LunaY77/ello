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

	// 1. action returning data.ok=false must exit non-zero and set top-level ok=false + error_code + message.
	stdout, stderr, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_1", "--action", "eval", "--value", "boom()", "--json",
	}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code == 0 {
		t.Fatalf("expected non-zero ExitError for failed browser action, got err=%v stderr=%q", err, stderr)
	}
	if !exitErr.Reported {
		t.Fatalf("expected Reported=true so CLI does not double-print error, got %+v", exitErr)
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

	// 2. batch with a failed step must ALSO exit non-zero and surface step error_code & message at top level.
	stdout, stderr, err = runCLI([]string{
		"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","selector":"#a"},{"action":"eval","script":"("}]`, "--json",
	}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code == 0 {
		t.Fatalf("expected non-zero ExitError for failed browser batch, got err=%v stderr=%q", err, stderr)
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

	// Bridge mode: every successful subcommand must guarantee top-level "ok": true.
	setupBridgeEnv(t, srv.URL)
	bridgeCmds := [][]string{
		{"browser", "profiles", "--json"},
		{"browser", "tabs", "--json"},
		{"browser", "open", "https://example.com", "--json"},
		{"browser", "snapshot", "--tab-id", "btab_1", "--json"},
		{"browser", "action", "--tab-id", "btab_1", "--action", "click", "--selector", "#ok", "--json"},
		{"browser", "batch", "--tab-id", "btab_1", "--steps-json", `[{"action":"click","selector":"#ok"}]`, "--json"},
		{"browser", "close", "--tab-id", "btab_1", "--json"},
		{"browser", "handoff-resume", "--tab-id", "btab_1", "--json"},
	}
	for _, args := range bridgeCmds {
		out, stderr, err := runCLI(args, nil)
		if err != nil {
			t.Fatalf("%v failed: err=%v stderr=%q", args, err, stderr)
		}
		var env map[string]any
		if decErr := json.Unmarshal([]byte(out), &env); decErr != nil {
			t.Fatalf("%v invalid JSON: %v (%q)", args, decErr, out)
		}
		if okVal, _ := env["ok"].(bool); !okVal {
			t.Fatalf("%v missing top-level ok=true: %s", args, out)
		}
	}

	// Standalone mode profiles also guarantees top-level "ok": true.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_INTERNAL_URL", "")
	t.Setenv("ELLO_INTERNAL_TOKEN", "")
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_RUN_AUTH_FILE", "")
	t.Setenv("ELLO_RUN_ID", "")
	t.Setenv("ELLO_BOT_ID", "")
	t.Setenv("ELLO_SESSION_ID", "")
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_TOKEN", "tok_test")

	out, stderr, err := runCLI([]string{"browser", "profiles", "--json"}, nil)
	if err != nil {
		t.Fatalf("standalone browser profiles failed: err=%v stderr=%q", err, stderr)
	}
	var standaloneEnv map[string]any
	if decErr := json.Unmarshal([]byte(out), &standaloneEnv); decErr != nil || standaloneEnv["ok"] != true {
		t.Fatalf("standalone browser profiles missing ok=true: %s (err=%v)", out, decErr)
	}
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
		"browser", "action", "--tab-id", "btab_shot", "--action", "screenshot", "--out", shotPath, "--json",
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
	if decErr := json.Unmarshal([]byte(stdout), &compact); decErr != nil {
		t.Fatalf("decode compact screenshot metadata: %v (%s)", decErr, stdout)
	}
	if !compact.OK || compact.Bytes != len(pngBytes) || compact.SavedPath == "" {
		t.Fatalf("unexpected compact screenshot metadata: %+v", compact)
	}
	written, readErr := os.ReadFile(shotPath)
	if readErr != nil {
		t.Fatalf("read written screenshot: %v", readErr)
	}
	if !bytes.Equal(written, pngBytes) {
		t.Fatalf("written PNG bytes mismatch: got %x, want %x", written, pngBytes)
	}
	if runtime.GOOS != "windows" {
		if fi, statErr := os.Stat(shotPath); statErr != nil {
			t.Fatalf("stat written screenshot: %v", statErr)
		} else if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("screenshot file permission = %04o, want 0600", perm)
		}
	}

	// --out with non-screenshot action must be rejected before HTTP call.
	if _, errOut, err := runCLI([]string{
		"browser", "action", "--tab-id", "btab_shot", "--action", "click", "--selector", "#btn", "--out", shotPath,
	}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR for --out with non-screenshot action, got err=%v stderr=%q", err, errOut)
	}

	// Unsafe path inputs (reserved Windows device name / ADS / traversal) must be rejected.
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

	// Symlink target must be rejected cleanly (skip symlink assertion only if OS denies symlink).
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
				"message": "Local file:// navigation requires configured workspace roots. Start a local HTTP server bound to 127.0.0.1 (e.g. python3 -m http.server --bind 127.0.0.1 0) and open http://127.0.0.1:<port>/... instead, or run inside a project worktree session.",
				"details": {
					"usage_hint": "Start a local HTTP server bound to 127.0.0.1 (e.g. python3 -m http.server --bind 127.0.0.1 0) and open http://127.0.0.1:<port>/... instead, or run inside a project worktree session."
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	// 1. snapshot omitting --tab-id calls bridge with omitted/empty browser_tab_id and succeeds.
	snapOut, snapErr, err := runCLI([]string{"browser", "snapshot", "--json"}, nil)
	if err != nil {
		t.Fatalf("browser snapshot without --tab-id failed: err=%v stderr=%q", err, snapErr)
	}
	if !strings.Contains(snapOut, `"btab_recent"`) {
		t.Fatalf("expected btab_recent in snapshot output:\n%s", snapOut)
	}
	if tabVal, _ := gotSnapBody["browser_tab_id"].(string); tabVal != "" {
		t.Fatalf("expected empty browser_tab_id in snapshot payload, got %+v", gotSnapBody)
	}

	// 2. screenshot subcommand omitting --tab-id with --out saves PNG cleanly.
	shotPath := filepath.Join(t.TempDir(), "default_tab.png")
	shotOut, shotErr, err := runCLI([]string{"browser", "screenshot", "--out", shotPath, "--json"}, nil)
	if err != nil {
		t.Fatalf("browser screenshot without --tab-id failed: err=%v stderr=%q", err, shotErr)
	}
	if !strings.Contains(shotOut, `"ok": true`) || gotShotBody["action"] != "screenshot" {
		t.Fatalf("unexpected screenshot result: out=%s req=%+v", shotOut, gotShotBody)
	}

	// 3. browser action --action screenshot omitting --tab-id also succeeds, while click still requires --tab-id.
	if _, _, err := runCLI([]string{"browser", "action", "--action", "screenshot", "--json"}, nil); err != nil {
		t.Fatalf("browser action --action screenshot without --tab-id failed: %v", err)
	}
	if _, clickErr, err := runCLI([]string{"browser", "action", "--action", "click", "--selector", "#go", "--json"}, nil); err == nil || !strings.Contains(clickErr, "VALIDATION_ERROR") {
		t.Fatalf("expected VALIDATION_ERROR when click omits --tab-id, got err=%v stderr=%q", err, clickErr)
	}

	// 4. file:// error surfaces server-provided 127.0.0.1 HTTP server alternative in top-level usage_hint.
	_, fileErrOut, err := runCLI([]string{"browser", "open", "file:///tmp/demo.html", "--json"}, nil)
	if err == nil {
		t.Fatal("expected error for file:// open")
	}
	var env struct {
		ErrorCode string `json:"error_code"`
		Message   string `json:"message"`
		UsageHint string `json:"usage_hint"`
	}
	if decErr := json.Unmarshal([]byte(fileErrOut), &env); decErr != nil {
		t.Fatalf("decode file:// error JSON: %v (%q)", decErr, fileErrOut)
	}
	if env.ErrorCode != "PATH_ACCESS_DENIED" || !strings.Contains(env.UsageHint, "127.0.0.1") || !strings.Contains(env.UsageHint, "http.server") {
		t.Fatalf("expected 127.0.0.1 HTTP alternative in usage_hint, got %+v", env)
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

	// 3. handoff-resume --expected-control-epoch populates expected_control_epoch
	if _, stderr, err := runCLI([]string{
		"browser", "handoff-resume", "--tab-id", "btab_fmt", "--action", "completed", "--expected-control-epoch", "3", "--json",
	}, nil); err != nil {
		t.Fatalf("handoff-resume with --expected-control-epoch failed: err=%v stderr=%q", err, stderr)
	}
	if lastResumeReq["expected_control_epoch"] != float64(3) {
		t.Fatalf("expected expected_control_epoch=3, got %+v", lastResumeReq)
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
