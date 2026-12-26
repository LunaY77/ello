package commands

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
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
