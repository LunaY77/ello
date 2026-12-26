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
	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	connmodel "github.com/LunaY77/ello/server/biz/model/public/connector"
	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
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

	// Syntax/framing errors -> 400 common.invalid_request; schema/field errors -> 422 common.validation_error.
	badBodies := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
		wantPath   string
	}{
		{name: "leaked_path_param", body: `{"device_id":"dev_1","name":"Bad"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/device_id"},
		{name: "leaked_path_param_upper", body: `{"DEVICE_ID":"dev_victim","name":"PwnedByCase"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/DEVICE_ID"},
		{name: "leaked_path_param_mixed", body: `{"Device_Id":"dev_victim","name":"PwnedByCase2"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/Device_Id"},
		{name: "body_key_case_variant", body: `{"NAME":"UpperBodyKey"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/NAME"},
		{name: "body_key_unicode_fold", body: `{"name":"Ok","de\u0076ice_id":"dev_victim"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/device_id"},
		{name: "unknown_field", body: `{"name":"Ok","extra":1}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/extra"},
		{name: "wrong_field_type", body: `{"name":123}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code, wantPath: "/name"},
		{name: "trailing_tokens", body: `{"name":"Ok"}{"junk":true}`, wantStatus: http.StatusBadRequest, wantCode: errno.InvalidRequest.Code},
		{name: "empty_body", body: "", wantStatus: http.StatusBadRequest, wantCode: errno.InvalidRequest.Code},
		{name: "invalid_json", body: `{"name":`, wantStatus: http.StatusBadRequest, wantCode: errno.InvalidRequest.Code},
	}
	for _, tc := range badBodies {
		t.Run(tc.name, func(t *testing.T) {
			st, b := doReq(http.MethodPatch, "/devices/dev_1", tc.body)
			if st != tc.wantStatus {
				t.Fatalf("%s status = %d, want %d (%s)", tc.name, st, tc.wantStatus, string(b))
			}
			var pd errno.ProblemDetail
			if err := json.Unmarshal(b, &pd); err != nil || pd.Code != tc.wantCode {
				t.Fatalf("%s expected %s, got %s", tc.name, tc.wantCode, string(b))
			}
			if bytes.Contains(b, []byte("Go struct field")) || bytes.Contains(b, []byte("RenameDeviceRequest")) {
				t.Fatalf("%s leaked Go struct type name: %s", tc.name, string(b))
			}
			if tc.wantPath != "" && (len(pd.Fields) == 0 || pd.Fields[0].Path != tc.wantPath) {
				t.Fatalf("%s expected fields[0].path=%q, got %+v", tc.name, tc.wantPath, pd.Fields)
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
			var pd errno.ProblemDetail
			if err := json.Unmarshal(b, &pd); err != nil || pd.Code != errno.ValidationError.Code {
				t.Fatalf("%s expected common.validation_error, got %s", tc.name, string(b))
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

	// Strict rejection invariants: field/schema violations -> 422 common.validation_error;
	// malformed/non-object/trailing JSON -> 400 common.invalid_request.
	for _, tc := range []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "leaked_path_exact", body: `{"wid":"evil"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code},
		{name: "leaked_path_upper", body: `{"WID":"evil"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code},
		{name: "leaked_path_mixed", body: `{"Wid":"evil"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code},
		{name: "body_case_variant", body: `{"REMOTE":"origin"}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code},
		{name: "unknown_field", body: `{"extra":true}`, wantStatus: http.StatusUnprocessableEntity, wantCode: errno.ValidationError.Code},
		{name: "trailing_tokens", body: `{"remote":"origin"}{"junk":1}`, wantStatus: http.StatusBadRequest, wantCode: errno.InvalidRequest.Code},
		{name: "malformed_json", body: `{"remote":`, wantStatus: http.StatusBadRequest, wantCode: errno.InvalidRequest.Code},
		{name: "json_array", body: `["origin"]`, wantStatus: http.StatusBadRequest, wantCode: errno.InvalidRequest.Code},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, b := post("/worktrees/wt_42/git/push", tc.body)
			if st != tc.wantStatus {
				t.Fatalf("%s status = %d, want %d (%s)", tc.name, st, tc.wantStatus, string(b))
			}
			var pd errno.ProblemDetail
			if err := json.Unmarshal(b, &pd); err != nil || pd.Code != tc.wantCode {
				t.Fatalf("%s expected %s, got %s", tc.name, tc.wantCode, string(b))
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

type noHeaderTagQueryReq struct {
	Host   string `query:"host" json:"host"`
	Origin string `query:"origin" json:"origin"`
	Accept string `query:"accept" json:"accept"`
	Range  string `query:"range" json:"range"`
}

type embeddedHeaderCarrier struct {
	IdempotencyKey string `header:"Idempotency-Key" json:"idempotency_key"`
}

type embeddedHeaderReq struct {
	embeddedHeaderCarrier
	Host string `query:"host" json:"host"`
}

func TestHeaderBindingIsolation(t *testing.T) {
	base := startPackTestServer(t, func(h *server.Hertz) {
		h.GET("/v1/github/pr", func(_ context.Context, c *app.RequestContext) {
			var req connmodel.PublicGitHubPRRequest
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]any{
				"ref":     req.GetRef(),
				"host":    req.GetHost(),
				"refresh": req.GetRefresh(),
			})
		})
		h.GET("/no-header-bind", func(_ context.Context, c *app.RequestContext) {
			var req noHeaderTagQueryReq
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, req)
		})
		h.POST("/no-header-optional", func(_ context.Context, c *app.RequestContext) {
			var req noHeaderTagQueryReq
			if _, err := pack.BindOptional(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, req)
		})
		h.GET("/items/:item_id/attachments/:filename", func(_ context.Context, c *app.RequestContext) {
			var req botmodel.GetWorkItemAttachmentRequest
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]string{
				"item_id":  req.GetItemId(),
				"filename": req.GetFilename(),
				"range":    req.GetRange(),
			})
		})
		h.POST("/embedded-header", func(_ context.Context, c *app.RequestContext) {
			var req embeddedHeaderReq
			if _, err := pack.BindOptional(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]string{
				"idempotency_key": req.IdempotencyKey,
				"host":            req.Host,
			})
		})
	})

	doReq := func(method, path string, headers map[string]string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), method, base+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// 1. GetGitHubPRRequest: HTTP Host header (127.0.0.1:<port>) must NOT overwrite query:"host".
	st, raw := doReq(http.MethodGet, "/v1/github/pr?ref=LunaY77/ello%23354", nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/github/pr = %d %s", st, string(raw))
	}
	var prOut struct {
		Ref  string `json:"ref"`
		Host string `json:"host"`
	}
	if err := json.Unmarshal(raw, &prOut); err != nil {
		t.Fatalf("unmarshal prOut: %v", err)
	}
	if prOut.Ref != "LunaY77/ello#354" || prOut.Host != "" {
		t.Fatalf("expected ref=LunaY77/ello#354 and empty host (unpolluted by HTTP Host header), got %+v", prOut)
	}

	st, raw = doReq(http.MethodGet, "/v1/github/pr?ref=LunaY77/ello%23354&host=github.example.com", nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/github/pr with explicit host = %d %s", st, string(raw))
	}
	if err := json.Unmarshal(raw, &prOut); err != nil {
		t.Fatalf("unmarshal explicit host prOut: %v", err)
	}
	if prOut.Host != "github.example.com" {
		t.Fatalf("expected explicit query host=github.example.com, got %q", prOut.Host)
	}

	// 2. Host, Origin, Accept, Range headers must NOT pollute structs without header tags
	//    across both Bind and BindOptional.
	pollutingHeaders := map[string]string{
		"Origin": "https://evil.example.com",
		"Accept": "application/xml",
		"Range":  "bytes=0-99",
	}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/no-header-bind"},
		{method: http.MethodPost, path: "/no-header-optional"},
	} {
		t.Run(tc.method+"_"+tc.path, func(t *testing.T) {
			code, body := doReq(tc.method, tc.path, pollutingHeaders)
			if code != http.StatusOK {
				t.Fatalf("%s %s = %d %s", tc.method, tc.path, code, string(body))
			}
			var got noHeaderTagQueryReq
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("unmarshal noHeaderTagQueryReq: %v", err)
			}
			if got.Host != "" || got.Origin != "" || got.Accept != "" || got.Range != "" {
				t.Fatalf("HTTP headers polluted struct without header tags: %+v", got)
			}
		})
	}

	// 3. Explicit header tags (both direct and embedded) MUST still bind properly.
	st, raw = doReq(http.MethodGet, "/items/item_1/attachments/report.png", map[string]string{
		"Range": "bytes=0-127",
	})
	if st != http.StatusOK || !bytes.Contains(raw, []byte(`"range":"bytes=0-127"`)) {
		t.Fatalf("explicit Range header binding failed: %d %s", st, string(raw))
	}

	st, raw = doReq(http.MethodPost, "/embedded-header?host=ghe.corp", map[string]string{
		"Idempotency-Key": "idem_embed_1",
	})
	if st != http.StatusOK || !bytes.Contains(raw, []byte(`"idempotency_key":"idem_embed_1"`)) {
		t.Fatalf("embedded header binding failed: %d %s", st, string(raw))
	}
}

func TestAllOptionalProtoBodyAllowsEmptyBody(t *testing.T) {
	base := startPackTestServer(t, func(h *server.Hertz) {
		h.POST("/sessions/:sid/queue/:qid/promote", func(_ context.Context, c *app.RequestContext) {
			var req sessionmodel.PromoteSessionQueueItemRequest
			if err := pack.Bind(c, &req); err != nil {
				pack.Error(c, err)
				return
			}
			pack.OK(c, map[string]any{
				"sid":                  req.GetSid(),
				"qid":                  req.GetQid(),
				"interrupt":            req.GetInterrupt(),
				"interrupt_active_run": req.GetInterruptActiveRun(),
			})
		})
	})

	doPost := func(path, body string) (int, []byte) {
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

	// Empty body succeeds when every body field is proto3 optional.
	code, raw := doPost("/sessions/sess_1/queue/q_1/promote?interrupt=true", "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"sid":"sess_1"`)) || !bytes.Contains(raw, []byte(`"interrupt":true`)) || !bytes.Contains(raw, []byte(`"interrupt_active_run":false`)) {
		t.Fatalf("empty optional body failed: %d %s", code, string(raw))
	}
	// Explicit JSON body still binds and rejects unknown fields / null.
	code, raw = doPost("/sessions/sess_1/queue/q_1/promote", `{"interrupt_active_run":true}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"interrupt_active_run":true`)) {
		t.Fatalf("explicit optional body failed: %d %s", code, string(raw))
	}
	code, raw = doPost("/sessions/sess_1/queue/q_1/promote", `{"unknown":true}`)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown field expected 422, got %d %s", code, string(raw))
	}
	code, raw = doPost("/sessions/sess_1/queue/q_1/promote", `null`)
	if code != http.StatusBadRequest {
		t.Fatalf("literal null body expected 400, got %d %s", code, string(raw))
	}
}
