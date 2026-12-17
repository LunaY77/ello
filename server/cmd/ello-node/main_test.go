package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestElloNodeCLI_VersionProbeJoinPairStatusAndDoctor(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_HOME", tmp)

	// 1. version command (text and global --json both before and after subcommand).
	var out bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"version"})
	if err := root.Execute(); err != nil {
		t.Fatalf("version failed: %v", err)
	}
	if !strings.Contains(out.String(), "ello-node ") {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	out.Reset()
	root = newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("version --json failed: %v", err)
	}
	var verJSON versionReport
	if err := json.Unmarshal(out.Bytes(), &verJSON); err != nil || verJSON.Name != "ello-node" || verJSON.Version != Version {
		t.Fatalf("unexpected version --json output: %q (err=%v)", out.String(), err)
	}

	// 2. probe command (text, subcommand --json, and root persistent --json).
	out.Reset()
	root = newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"probe"})
	if err := root.Execute(); err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if !strings.Contains(out.String(), "loopback=true") {
		t.Fatalf("unexpected probe output: %q", out.String())
	}

	for _, args := range [][]string{{"probe", "--json"}, {"--json", "probe"}} {
		out.Reset()
		root = newRootCmd()
		root.SetOut(&out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("probe %v failed: %v", args, err)
		}
		var probeJSON probeReport
		if err := json.Unmarshal(out.Bytes(), &probeJSON); err != nil ||
			!probeJSON.OK || !probeJSON.TreeGuardOK || !probeJSON.LoopbackOK || probeJSON.Name != "ello-node" {
			t.Fatalf("unexpected probe %v JSON output: %q (err=%v)", args, out.String(), err)
		}
	}

	// 3. status when unconfigured returns non-zero exitError and configured=false JSON.
	cfgPath := filepath.Join(tmp, "node.json")
	out.Reset()
	root = newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"status", "--config", cfgPath, "--json"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected status error when unconfigured")
	}
	if !strings.Contains(out.String(), `"configured": false`) {
		t.Fatalf("unexpected unconfigured status JSON: %q", out.String())
	}

	// 4. pair alias (and join) against live Ed25519 mock server + health endpoint for doctor.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pub)
	fpSum := sha256.Sum256(pub)
	fp := base64.RawURLEncoding.EncodeToString(fpSum[:8])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			if r.Header.Get("Authorization") != "Bearer ello_dev_cli.topsecret999" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHORIZED"}}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		var req struct {
			Code      string `json:"code"`
			Challenge string `json:"challenge"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		codeHash := sha256.Sum256([]byte(req.Code))
		msg := fmt.Sprintf("pairing_exchange_v1|%s|%s|%s|%s", req.Challenge, "srv_cli", "dev_cli_node", hex.EncodeToString(codeHash[:]))
		sig := ed25519.Sign(priv, []byte(msg))
		_ = json.NewEncoder(w).Encode(struct {
			DeviceID           string   `json:"device_id"`
			DeviceToken        string   `json:"device_token"`
			Role               string   `json:"role"`
			Scopes             []string `json:"scopes"`
			ServerID           string   `json:"server_id"`
			ServerName         string   `json:"server_name"`
			ServerPublicKey    string   `json:"server_public_key"`
			ServerFingerprint  string   `json:"server_fingerprint"`
			ChallengeSignature string   `json:"challenge_signature"`
		}{
			DeviceID:           "dev_cli_node",
			DeviceToken:        "ello_dev_cli.topsecret999",
			Role:               "execution_node",
			Scopes:             []string{"host_bridge"},
			ServerID:           "srv_cli",
			ServerName:         "cli-brain",
			ServerPublicKey:    pubB64,
			ServerFingerprint:  fp,
			ChallengeSignature: base64.RawURLEncoding.EncodeToString(sig),
		})
	}))
	defer srv.Close()

	codeBytes := make([]byte, 16)
	_, _ = rand.Read(codeBytes)
	code := base64.RawURLEncoding.EncodeToString(codeBytes)
	encEnd := base64.RawURLEncoding.EncodeToString([]byte(srv.URL))
	exp := time.Now().UTC().Add(10 * time.Minute).Unix()
	uri := fmt.Sprintf("ello://pair?v=1&e=%s&c=%s&fp=%s&r=n&x=%d", encEnd, code, fp, exp)

	out.Reset()
	root = newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"pair", uri, "--config", cfgPath, "--host-id", "cli-node-1", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("pair failed: %v", err)
	}
	if strings.Contains(out.String(), "topsecret999") {
		t.Fatalf("device token secret leaked in pair output: %q", out.String())
	}

	// 5. status after pairing prints redacted summary without plaintext token.
	out.Reset()
	root = newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"status", "--config", cfgPath, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("status failed: %v", err)
	}
	if !strings.Contains(out.String(), `"host_id": "cli-node-1"`) || strings.Contains(out.String(), "topsecret999") {
		t.Fatalf("unexpected status JSON: %q", out.String())
	}

	// 6. doctor passes against live mock health endpoint.
	out.Reset()
	root = newRootCmd()
	root.SetOut(&out)
	root.SetArgs([]string{"doctor", "--config", cfgPath, "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("doctor failed: %v (output=%s)", err, out.String())
	}
	if !strings.Contains(out.String(), `"ok": true`) {
		t.Fatalf("expected doctor ok=true, got %q", out.String())
	}
}

func TestRunNodeDoctorAuthAndStatusCodes(t *testing.T) {
	const validToken = "ello_dev_doctor.secret123"

	cases := []struct {
		name           string
		statusCode     int
		location       string
		wantOK         bool
		wantReach      string
		wantErrContain string
	}{
		{
			name:       "200_authenticated_ok",
			statusCode: http.StatusOK,
			wantOK:     true,
			wantReach:  "http_200",
		},
		{
			name:           "401_revoked_token_fails",
			statusCode:     http.StatusUnauthorized,
			wantOK:         false,
			wantReach:      "http_401",
			wantErrContain: "401",
		},
		{
			name:           "403_forbidden_role_fails",
			statusCode:     http.StatusForbidden,
			wantOK:         false,
			wantReach:      "http_403",
			wantErrContain: "403",
		},
		{
			name:           "404_missing_route_fails",
			statusCode:     http.StatusNotFound,
			wantOK:         false,
			wantReach:      "http_404",
			wantErrContain: "404",
		},
		{
			name:           "302_redirect_not_followed_and_fails",
			statusCode:     http.StatusFound,
			location:       "https://evil.example/steal",
			wantOK:         false,
			wantReach:      "http_302",
			wantErrContain: "302",
		},
		{
			name:           "503_draining_or_unavailable_fails",
			statusCode:     http.StatusServiceUnavailable,
			wantOK:         false,
			wantReach:      "http_503",
			wantErrContain: "503",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/health" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				gotAuth = r.Header.Get("Authorization")
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				w.WriteHeader(tc.statusCode)
			}))
			defer srv.Close()

			cfgPath := filepath.Join(t.TempDir(), "node.json")
			rawCfg := fmt.Sprintf(`{
				"version": 1,
				"host_id": "node-doctor-test",
				"display_name": "Doctor Test Node",
				"device_id": "dev_doctor_1",
				"device_token": %q,
				"endpoint": %q,
				"server_id": "srv_1",
				"server_public_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				"server_fingerprint": "deadbeef1234",
				"capabilities": ["local_fs"]
			}`, validToken, srv.URL)
			if err := os.WriteFile(cfgPath, []byte(rawCfg), 0o600); err != nil {
				t.Fatalf("write node.json: %v", err)
			}

			report := runNodeDoctor(context.Background(), cfgPath)
			if gotAuth != "Bearer "+validToken {
				t.Fatalf("doctor Authorization header = %q, want %q", gotAuth, "Bearer "+validToken)
			}
			if report.OK != tc.wantOK {
				t.Fatalf("report.OK = %v, want %v (report=%+v)", report.OK, tc.wantOK, report)
			}
			if report.EndpointReach != tc.wantReach {
				t.Fatalf("report.EndpointReach = %q, want %q", report.EndpointReach, tc.wantReach)
			}
			if tc.wantErrContain != "" && !strings.Contains(report.Error, tc.wantErrContain) {
				t.Fatalf("report.Error = %q, want substring %q", report.Error, tc.wantErrContain)
			}
			if tc.wantOK && report.Error != "" {
				t.Fatalf("expected empty error when ok=true, got %q", report.Error)
			}
		})
	}
}

func TestElloNodeCLI_JSONErrorEnvelope(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_HOME", tmp)

	corruptPath := filepath.Join(tmp, "corrupt-node.json")
	if err := os.WriteFile(corruptPath, []byte(`{"host_id":`), 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{name: "unknown subcommand after --json", args: []string{"--json", "unknown-subcmd"}},
		{name: "unknown subcommand before --json", args: []string{"unknown-subcmd", "--json"}},
		{name: "missing join arg with --json", args: []string{"join", "--json"}},
		{name: "invalid capability flag with --json", args: []string{"join", "ello://pair?v=1", "--capability", "bad_cap", "--json"}},
		{name: "corrupt config file on status --json", args: []string{"status", "--config", corruptPath, "--json"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := executeNodeCLI(tc.args, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("expected non-zero exit code for %v", tc.args)
			}
			var report cliErrorReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatalf("expected valid JSON error on stdout for %v, got stdout=%q stderr=%q (err=%v)", tc.args, stdout.String(), stderr.String(), err)
			}
			if report.OK || strings.TrimSpace(report.Error) == "" {
				t.Fatalf("expected ok=false and non-empty error for %v, got %+v", tc.args, report)
			}
		})
	}

	// Verify subcommands that emit their own structured JSON on failure do not emit a duplicate error object.
	missingCfg := filepath.Join(tmp, "missing-node.json")
	for _, args := range [][]string{
		{"status", "--config", missingCfg, "--json"},
		{"doctor", "--config", missingCfg, "--json"},
	} {
		var stdout, stderr bytes.Buffer
		code := executeNodeCLI(args, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("expected non-zero exit code for %v", args)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(stdout.Bytes(), &obj); err != nil {
			t.Fatalf("expected single valid JSON object on stdout for %v, got %q (err=%v)", args, stdout.String(), err)
		}
	}
}
