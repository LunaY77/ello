package pack_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"runtime"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func startPackTestServer(t *testing.T, mount func(h *server.Hertz)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	mount(h)
	go func() { _ = h.Run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	})
	return "http://" + addr
}

func TestStrictBinderAndPackHelpers(t *testing.T) {
	base := startPackTestServer(t, func(h *server.Hertz) {
		h.PATCH("/devices/:device_id", func(_ context.Context, c *app.RequestContext) {
			var req authmodel.RenameDeviceRequest
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]string{"device_id": req.GetDeviceId(), "name": req.GetName()})
		})
		h.PATCH("/settings", func(_ context.Context, c *app.RequestContext) {
			var req authmodel.AppSettingsPatchRequest
			fields, err := pack.BindPatch(c, &req)
			if err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]any{
				"expected_revision": req.GetExpectedRevision(),
				"has_fallback":      fields.Has("fallback_model"),
				"fallback_nil":      req.FallbackModel == nil,
			})
		})
		h.GET("/devices", func(_ context.Context, c *app.RequestContext) {
			var req authmodel.ListDevicesRequest
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]bool{"include_revoked": req.GetIncludeRevoked()})
		})
		h.GET("/changes", func(_ context.Context, c *app.RequestContext) {
			var req authmodel.ListChangesRequest
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]int32{"after": req.GetAfter(), "limit": req.GetLimit()})
		})
		h.POST("/pairing/codes", func(_ context.Context, c *app.RequestContext) {
			var req authmodel.CreatePairingCodeRequest
			fields, err := pack.BindPatch(c, &req)
			if err != nil {
				pack.Error(c, err)
				return
			}
			if fields.Has("ttl_seconds") && req.TtlSeconds == nil {
				pack.Error(c, errno.ValidationError.WithMessage("ttl_seconds must not be null."))
				return
			}
			pack.Created(c, map[string]any{
				"role":        req.GetRole(),
				"has_ttl":     fields.Has("ttl_seconds"),
				"ttl_seconds": req.GetTtlSeconds(),
			})
		})
		h.POST("/created", func(_ context.Context, c *app.RequestContext) {
			pack.Created(c, map[string]string{"ip": pack.ClientIP(c)})
		})
		h.DELETE("/nocontent", func(_ context.Context, c *app.RequestContext) {
			pack.NoContent(c)
		})
	})

	doReq := func(method, path, body string) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = bytes.NewBufferString(body)
		}
		req, err := http.NewRequestWithContext(context.Background(), method, base+path, r)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// Valid RenameDevice binds both path :device_id and JSON body name.
	code, raw := doReq(http.MethodPatch, "/devices/dev_1", `{"name":"Pixel"}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"device_id":"dev_1"`)) || !bytes.Contains(raw, []byte(`"name":"Pixel"`)) {
		t.Fatalf("valid rename = %d %s", code, string(raw))
	}

	// Leaked path param (including case variants), case-variant body keys,
	// unknown field, trailing garbage, and empty body -> 422 VALIDATION_ERROR.
	badBodies := []struct {
		name string
		body string
	}{
		{name: "leaked_path_param", body: `{"device_id":"dev_1","name":"Bad"}`},
		{name: "leaked_path_param_upper", body: `{"DEVICE_ID":"dev_victim","name":"PwnedByCase"}`},
		{name: "leaked_path_param_mixed", body: `{"Device_Id":"dev_victim","name":"PwnedByCase2"}`},
		{name: "body_key_case_variant", body: `{"NAME":"UpperBodyKey"}`},
		{name: "body_key_unicode_fold", body: `{"name":"Ok","de\u0076ice_id":"dev_victim"}`},
		{name: "unknown_field", body: `{"name":"Ok","extra":1}`},
		{name: "trailing_tokens", body: `{"name":"Ok"}{"junk":true}`},
		{name: "empty_body", body: ""},
		{name: "invalid_json", body: `{"name":`},
	}
	for _, tc := range badBodies {
		t.Run(tc.name, func(t *testing.T) {
			st, b := doReq(http.MethodPatch, "/devices/dev_1", tc.body)
			if st != http.StatusUnprocessableEntity {
				t.Fatalf("%s status = %d, want 422 (%s)", tc.name, st, string(b))
			}
			var env errno.Envelope
			if err := json.Unmarshal(b, &env); err != nil || env.Error.Key != errno.ValidationError.Key {
				t.Fatalf("%s expected VALIDATION_ERROR, got %s", tc.name, string(b))
			}
		})
	}

	// Case-variant body key cannot bypass FieldSet.Has null checks on POST /pairing/codes.
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "upper_ttl_null", body: `{"role":"ui_client","TTL_SECONDS":null}`},
		{name: "mixed_ttl_null", body: `{"role":"ui_client","Ttl_Seconds":null}`},
		{name: "unicode_long_s_ttl_null", body: `{"role":"ui_client","ttl_\u017feconds":null}`},
		{name: "lower_ttl_null", body: `{"role":"ui_client","ttl_seconds":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, b := doReq(http.MethodPost, "/pairing/codes", tc.body)
			if st != http.StatusUnprocessableEntity {
				t.Fatalf("%s status = %d, want 422 (%s)", tc.name, st, string(b))
			}
			var env errno.Envelope
			if err := json.Unmarshal(b, &env); err != nil || env.Error.Key != errno.ValidationError.Key {
				t.Fatalf("%s expected VALIDATION_ERROR, got %s", tc.name, string(b))
			}
		})
	}
	code, raw = doReq(http.MethodPost, "/pairing/codes", `{"role":"ui_client","ttl_seconds":300}`)
	if code != http.StatusCreated || !bytes.Contains(raw, []byte(`"has_ttl":true`)) || !bytes.Contains(raw, []byte(`"ttl_seconds":300`)) {
		t.Fatalf("valid pairing code = %d %s", code, string(raw))
	}

	// BindPatch distinguishes explicit null from omitted field.
	code, raw = doReq(http.MethodPatch, "/settings", `{"expected_revision":1,"fallback_model":null}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"has_fallback":true`)) || !bytes.Contains(raw, []byte(`"fallback_nil":true`)) {
		t.Fatalf("patch explicit null = %d %s", code, string(raw))
	}
	code, raw = doReq(http.MethodPatch, "/settings", `{"expected_revision":1}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"has_fallback":false`)) {
		t.Fatalf("patch omitted = %d %s", code, string(raw))
	}

	// Strict query validation: invalid bool and empty/non-int query values -> 422.
	for _, badQuery := range []string{"/devices?include_revoked=notabool", "/changes?limit=abc", "/changes?limit=", "/changes?after="} {
		st, b := doReq(http.MethodGet, badQuery, "")
		if st != http.StatusUnprocessableEntity {
			t.Fatalf("GET %s status = %d, want 422 (%s)", badQuery, st, string(b))
		}
	}
	code, raw = doReq(http.MethodGet, "/devices?include_revoked=true", "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"include_revoked":true`)) {
		t.Fatalf("valid bool query = %d %s", code, string(raw))
	}

	// Created + ClientIP + NoContent.
	code, raw = doReq(http.MethodPost, "/created", "")
	if code != http.StatusCreated || !bytes.Contains(raw, []byte(`"ip":"127.0.0.1"`)) {
		t.Fatalf("created = %d %s", code, string(raw))
	}
	code, _ = doReq(http.MethodDelete, "/nocontent", "")
	if code != http.StatusNoContent {
		t.Fatalf("nocontent = %d, want 204", code)
	}
}

func TestBindOptionalStrictSemantics(t *testing.T) {
	base := startPackTestServer(t, func(h *server.Hertz) {
		h.POST("/worktrees/:wid/git/push", func(_ context.Context, c *app.RequestContext) {
			var req wsmodel.GitPushRequest
			fields, err := pack.BindOptional(c, &req)
			if err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]any{
				"wid":        req.GetWid(),
				"remote":     req.GetRemote(),
				"has_remote": fields.Has("remote"),
			})
		})
	})

	post := func(path, body string) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = bytes.NewBufferString(body)
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, base+path, r)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// Empty body, whitespace-only body, and literal null bind path params without requiring JSON body.
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "empty_body", body: ""},
		{name: "whitespace_body", body: "   \n\t  "},
		{name: "literal_null", body: "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := post("/worktrees/wt_42/git/push", tc.body)
			if code != http.StatusOK || !bytes.Contains(raw, []byte(`"wid":"wt_42"`)) || !bytes.Contains(raw, []byte(`"has_remote":false`)) {
				t.Fatalf("%s = %d %s", tc.name, code, string(raw))
			}
		})
	}

	// Valid JSON body binds both path and body fields and records top-level presence.
	code, raw := post("/worktrees/wt_42/git/push", `{"remote":"upstream"}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"wid":"wt_42"`)) || !bytes.Contains(raw, []byte(`"remote":"upstream"`)) || !bytes.Contains(raw, []byte(`"has_remote":true`)) {
		t.Fatalf("valid optional body = %d %s", code, string(raw))
	}

	// Explicit null field inside object preserves FieldSet presence so handlers can reject blank/null.
	code, raw = post("/worktrees/wt_42/git/push", `{"remote":null}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"has_remote":true`)) || !bytes.Contains(raw, []byte(`"remote":""`)) {
		t.Fatalf("explicit field null = %d %s", code, string(raw))
	}

	// Strict rejection invariants: leaked path param (any case), case-variant body key,
	// unknown field, trailing tokens, and malformed JSON -> 422 VALIDATION_ERROR.
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "leaked_path_exact", body: `{"wid":"evil"}`},
		{name: "leaked_path_upper", body: `{"WID":"evil"}`},
		{name: "leaked_path_mixed", body: `{"Wid":"evil"}`},
		{name: "body_case_variant", body: `{"REMOTE":"origin"}`},
		{name: "unknown_field", body: `{"extra":true}`},
		{name: "trailing_tokens", body: `{"remote":"origin"}{"junk":1}`},
		{name: "malformed_json", body: `{"remote":`},
		{name: "json_array", body: `["origin"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, b := post("/worktrees/wt_42/git/push", tc.body)
			if st != http.StatusUnprocessableEntity {
				t.Fatalf("%s status = %d, want 422 (%s)", tc.name, st, string(b))
			}
			var env errno.Envelope
			if err := json.Unmarshal(b, &env); err != nil || env.Error.Key != errno.ValidationError.Key {
				t.Fatalf("%s expected VALIDATION_ERROR, got %s", tc.name, string(b))
			}
		})
	}
}

func TestFieldSetIsNull(t *testing.T) {
	fs := pack.FieldSet{
		"null_val":   json.RawMessage("null"),
		"spaced_nul": json.RawMessage("  null \n"),
		"empty_str":  json.RawMessage(`""`),
		"non_empty":  json.RawMessage(`"hello"`),
		"zero_int":   json.RawMessage(`0`),
		"false_bool": json.RawMessage(`false`),
	}
	if !fs.IsNull("null_val") || !fs.IsNull("spaced_nul") {
		t.Fatalf("expected IsNull=true for explicit JSON null values")
	}
	for _, key := range []string{"missing", "empty_str", "non_empty", "zero_int", "false_bool"} {
		if fs.IsNull(key) {
			t.Fatalf("expected IsNull(%q)=false", key)
		}
	}
}
