package pack_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type validatedPackReq struct {
	Limit *int32 `query:"limit" json:"limit,omitempty" vd:"@:$==nil || ($>=1 && $<=50); msg:'limit must be between 1 and 50.'"`
	Name  string `json:"name,omitempty" vd:"@:len($)>0; msg:'name is required.'"`
}

func TestRunHandlerAdapters(t *testing.T) {
	base := startPackTestServer(t, func(h *server.Hertz) {
		h.GET("/json", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSON(ctx, c, func(_ context.Context, _ *app.RequestContext, req *authmodel.ListDevicesRequest) (map[string]bool, error) {
				if req.GetIncludeRevoked() {
					return nil, errno.AuthForbidden.WithMessage("revoked listing denied")
				}
				return map[string]bool{"include_revoked": req.GetIncludeRevoked()}, nil
			})
		})
		h.POST("/created", func(ctx context.Context, c *app.RequestContext) {
			pack.RunCreated(ctx, c, func(_ context.Context, _ *app.RequestContext, req *authmodel.RenameDeviceRequest) (map[string]string, error) {
				if req.GetName() == "conflict" {
					return nil, errno.Conflict.WithMessage("duplicate device name")
				}
				return map[string]string{"name": req.GetName()}, nil
			})
		})
		h.PATCH("/patch", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSONPatch(ctx, c, func(_ context.Context, _ *app.RequestContext, req *authmodel.AppSettingsPatchRequest, fields pack.FieldSet) (map[string]any, error) {
				if fields.IsNull("expected_revision") {
					return nil, errno.ValidationError.WithMessage("expected_revision cannot be null.")
				}
				return map[string]any{
					"expected_revision": req.GetExpectedRevision(),
					"has_fallback":      fields.Has("fallback_model"),
					"is_fallback_null":  fields.IsNull("fallback_model"),
				}, nil
			})
		})
		h.POST("/optional/:wid", func(ctx context.Context, c *app.RequestContext) {
			pack.RunOptional(ctx, c, func(_ context.Context, _ *app.RequestContext, req *wsmodel.GitPushRequest, fields pack.FieldSet) (map[string]any, error) {
				if req.GetWid() == "missing" {
					return nil, errno.NotFound.WithMessage("worktree not found")
				}
				return map[string]any{
					"wid":        req.GetWid(),
					"remote":     req.GetRemote(),
					"has_remote": fields.Has("remote"),
				}, nil
			})
		})
		h.DELETE("/void/:device_id", func(ctx context.Context, c *app.RequestContext) {
			pack.RunVoid(ctx, c, func(_ context.Context, _ *app.RequestContext, req *authmodel.RevokeDeviceRequest) error {
				if req.GetDeviceId() == "bad" {
					return errno.NotFound.WithMessage("device not found")
				}
				return nil
			})
		})
		h.GET("/nobody", func(ctx context.Context, c *app.RequestContext) {
			pack.RunNoBody(ctx, c, func(_ context.Context, c *app.RequestContext) (map[string]string, error) {
				if string(c.QueryArgs().Peek("fail")) == "1" {
					return nil, errno.ServiceUnavailable.WithMessage("temporarily unavailable")
				}
				return map[string]string{"status": "ok"}, nil
			})
		})
		h.POST("/validated", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSON(ctx, c, func(_ context.Context, _ *app.RequestContext, req *validatedPackReq) (map[string]any, error) {
				var lim int32 = 10
				if req.Limit != nil {
					lim = *req.Limit
				}
				return map[string]any{"name": req.Name, "limit": lim}, nil
			})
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

	assertErr := func(t *testing.T, status int, raw []byte, wantStatus int, wantCode string) errno.ProblemDetail {
		t.Helper()
		if status != wantStatus {
			t.Fatalf("status = %d, want %d (%s)", status, wantStatus, string(raw))
		}
		var pd errno.ProblemDetail
		if err := json.Unmarshal(raw, &pd); err != nil || pd.Code != wantCode {
			t.Fatalf("expected error code %s, got %s", wantCode, string(raw))
		}
		return pd
	}

	t.Run("RunJSON", func(t *testing.T) {
		st, raw := doReq(http.MethodGet, "/json?include_revoked=false", "")
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"include_revoked":false`)) {
			t.Fatalf("GET /json = %d %s", st, string(raw))
		}
		st, raw = doReq(http.MethodGet, "/json?include_revoked=notabool", "")
		assertErr(t, st, raw, http.StatusUnprocessableEntity, errno.ValidationError.Code)
		st, raw = doReq(http.MethodGet, "/json?include_revoked=true", "")
		assertErr(t, st, raw, http.StatusForbidden, errno.AuthForbidden.Code)
	})

	t.Run("RunCreated", func(t *testing.T) {
		st, raw := doReq(http.MethodPost, "/created", `{"name":"MacBook"}`)
		if st != http.StatusCreated || !bytes.Contains(raw, []byte(`"name":"MacBook"`)) {
			t.Fatalf("POST /created = %d %s", st, string(raw))
		}
		st, raw = doReq(http.MethodPost, "/created", `{"unknown":1}`)
		assertErr(t, st, raw, http.StatusUnprocessableEntity, errno.ValidationError.Code)
		st, raw = doReq(http.MethodPost, "/created", `{"name":"conflict"}`)
		assertErr(t, st, raw, http.StatusConflict, errno.Conflict.Code)
	})

	t.Run("RunJSONPatch", func(t *testing.T) {
		st, raw := doReq(http.MethodPatch, "/patch", `{"expected_revision":2,"fallback_model":null}`)
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"has_fallback":true`)) || !bytes.Contains(raw, []byte(`"is_fallback_null":true`)) {
			t.Fatalf("PATCH /patch = %d %s", st, string(raw))
		}
		st, raw = doReq(http.MethodPatch, "/patch", `{"expected_revision":null}`)
		assertErr(t, st, raw, http.StatusUnprocessableEntity, errno.ValidationError.Code)
	})

	t.Run("RunOptional", func(t *testing.T) {
		st, raw := doReq(http.MethodPost, "/optional/wt_1", "")
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"wid":"wt_1"`)) || !bytes.Contains(raw, []byte(`"has_remote":false`)) {
			t.Fatalf("POST /optional empty = %d %s", st, string(raw))
		}
		st, raw = doReq(http.MethodPost, "/optional/wt_1", `{"remote":"upstream"}`)
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"remote":"upstream"`)) || !bytes.Contains(raw, []byte(`"has_remote":true`)) {
			t.Fatalf("POST /optional body = %d %s", st, string(raw))
		}
		st, raw = doReq(http.MethodPost, "/optional/missing", "")
		assertErr(t, st, raw, http.StatusNotFound, errno.NotFound.Code)
		st, raw = doReq(http.MethodPost, "/optional/wt_1", `{"extra":1}`)
		assertErr(t, st, raw, http.StatusUnprocessableEntity, errno.ValidationError.Code)
	})

	t.Run("RunVoid", func(t *testing.T) {
		st, _ := doReq(http.MethodDelete, "/void/dev_1", "")
		if st != http.StatusNoContent {
			t.Fatalf("DELETE /void/dev_1 = %d, want 204", st)
		}
		st, raw := doReq(http.MethodDelete, "/void/bad", "")
		assertErr(t, st, raw, http.StatusNotFound, errno.NotFound.Code)
	})

	t.Run("RunNoBody", func(t *testing.T) {
		st, raw := doReq(http.MethodGet, "/nobody", "")
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"status":"ok"`)) {
			t.Fatalf("GET /nobody = %d %s", st, string(raw))
		}
		st, raw = doReq(http.MethodGet, "/nobody?fail=1", "")
		assertErr(t, st, raw, http.StatusServiceUnavailable, errno.ServiceUnavailable.Code)
	})

	t.Run("DeclarativeVDValidation", func(t *testing.T) {
		// Omitted pointer passes $==nil, valid name passes len($)>0.
		st, raw := doReq(http.MethodPost, "/validated", `{"name":"alpha"}`)
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"limit":10`)) {
			t.Fatalf("valid omitted limit = %d %s", st, string(raw))
		}
		// In-range pointer passes.
		st, raw = doReq(http.MethodPost, "/validated?limit=50", `{"name":"alpha"}`)
		if st != http.StatusOK || !bytes.Contains(raw, []byte(`"limit":50`)) {
			t.Fatalf("valid limit=50 = %d %s", st, string(raw))
		}
		// Out-of-range pointer fails with custom vd msg as 422 common.validation_error with RFC 6901 field pointer.
		for _, q := range []string{"?limit=0", "?limit=-5", "?limit=51"} {
			st, raw = doReq(http.MethodPost, "/validated"+q, `{"name":"alpha"}`)
			pd := assertErr(t, st, raw, http.StatusUnprocessableEntity, errno.ValidationError.Code)
			if !strings.Contains(pd.Detail, "limit must be between 1 and 50.") {
				t.Fatalf("expected custom vd message for %s, got %s", q, string(raw))
			}
			if len(pd.Fields) != 1 || pd.Fields[0].Path != "/limit" {
				t.Fatalf("expected fields[0].path=/limit for %s, got %+v", q, pd.Fields)
			}
		}
		// Empty name fails with custom vd msg as 422 common.validation_error with /name pointer.
		st, raw = doReq(http.MethodPost, "/validated", `{"name":""}`)
		pd := assertErr(t, st, raw, http.StatusUnprocessableEntity, errno.ValidationError.Code)
		if !strings.Contains(pd.Detail, "name is required.") || len(pd.Fields) != 1 || pd.Fields[0].Path != "/name" {
			t.Fatalf("expected custom vd message and /name field for blank name, got %+v (%s)", pd, string(raw))
		}
	})
}

func TestGeneratedProtoVDValidation(t *testing.T) {
	base := startPackTestServer(t, func(h *server.Hertz) {
		h.POST("/memory/search", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSON(ctx, c, func(_ context.Context, _ *app.RequestContext, req *botmodel.PublicMemorySearchRequest) (map[string]any, error) {
				return map[string]any{"query": req.GetQuery(), "limit": req.GetLimit()}, nil
			})
		})
		h.POST("/items/:item_id/share", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSON(ctx, c, func(_ context.Context, _ *app.RequestContext, req *botmodel.ShareWorkItemRequest) (map[string]string, error) {
				return map[string]string{"with": req.GetWith()}, nil
			})
		})
		h.GET("/items", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSON(ctx, c, func(_ context.Context, _ *app.RequestContext, req *botmodel.ListWorkItemsRequest) (map[string]any, error) {
				return map[string]any{"q": req.GetQ(), "limit": req.GetLimit()}, nil
			})
		})
		h.POST("/inbox/:item_id/resolve", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSONPatch(ctx, c, func(_ context.Context, _ *app.RequestContext, req *botmodel.ResolveInboxItemRequest, _ pack.FieldSet) (map[string]string, error) {
				return map[string]string{"decided_via": req.GetDecidedVia()}, nil
			})
		})
		h.POST("/delegate/status", func(ctx context.Context, c *app.RequestContext) {
			pack.RunOptional(ctx, c, func(_ context.Context, _ *app.RequestContext, req *orchmodel.DelegationStatusRequest, _ pack.FieldSet) (map[string]any, error) {
				return map[string]any{"status": req.GetStatus(), "limit": req.GetLimit()}, nil
			})
		})
		h.POST("/delegate/wait", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSONPatch(ctx, c, func(_ context.Context, _ *app.RequestContext, req *orchmodel.WaitDelegationRequest, _ pack.FieldSet) (map[string]any, error) {
				return map[string]any{"task_id": req.GetTaskId(), "timeout_seconds": req.GetTimeoutSeconds()}, nil
			})
		})
		h.POST("/delegate/done", func(ctx context.Context, c *app.RequestContext) {
			pack.RunJSONPatch(ctx, c, func(_ context.Context, _ *app.RequestContext, req *orchmodel.CompleteDelegationRequest, _ pack.FieldSet) (map[string]string, error) {
				return map[string]string{"status": req.GetStatus()}, nil
			})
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

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantSubstr string
	}{
		{"memory_search_default_limit", http.MethodPost, "/memory/search", `{"query":"hi"}`, http.StatusOK, `"query":"hi"`},
		{"memory_search_limit_min", http.MethodPost, "/memory/search", `{"query":"hi","limit":1}`, http.StatusOK, `"limit":1`},
		{"memory_search_limit_max", http.MethodPost, "/memory/search", `{"query":"hi","limit":50}`, http.StatusOK, `"limit":50`},
		{"memory_search_limit_zero", http.MethodPost, "/memory/search", `{"query":"hi","limit":0}`, http.StatusUnprocessableEntity, "limit must be an integer between 1 and 50."},
		{"memory_search_limit_over", http.MethodPost, "/memory/search", `{"query":"hi","limit":51}`, http.StatusUnprocessableEntity, "limit must be an integer between 1 and 50."},
		{"share_with_valid", http.MethodPost, "/items/it_1/share", `{"with":"bot_2"}`, http.StatusOK, `"with":"bot_2"`},
		{"share_with_empty", http.MethodPost, "/items/it_1/share", `{"with":""}`, http.StatusUnprocessableEntity, "with (target bot ID or name) is required."},
		{"share_with_whitespace", http.MethodPost, "/items/it_1/share", `{"with":"   \t "}`, http.StatusUnprocessableEntity, "with (target bot ID or name) is required."},
		{"items_q_256_runes", http.MethodGet, "/items?q=" + strings.Repeat("测", 256), "", http.StatusOK, ""},
		{"items_q_257_runes", http.MethodGet, "/items?q=" + strings.Repeat("测", 257), "", http.StatusUnprocessableEntity, "q must be <= 256 characters."},
		{"inbox_decided_via_nil", http.MethodPost, "/inbox/in_1/resolve", `{"kind":"cmd"}`, http.StatusOK, ""},
		{"inbox_decided_via_valid", http.MethodPost, "/inbox/in_1/resolve", `{"kind":"cmd","decided_via":"cli"}`, http.StatusOK, `"decided_via":"cli"`},
		{"inbox_decided_via_invalid", http.MethodPost, "/inbox/in_1/resolve", `{"kind":"cmd","decided_via":"unknown"}`, http.StatusUnprocessableEntity, "Invalid decided_via."},
		{"delegate_status_empty_body", http.MethodPost, "/delegate/status", "", http.StatusOK, ""},
		{"delegate_status_valid", http.MethodPost, "/delegate/status", `{"status":" running ","limit":200}`, http.StatusOK, `"limit":200`},
		{"delegate_status_blank", http.MethodPost, "/delegate/status", `{"status":"   "}`, http.StatusOK, ""},
		{"delegate_status_invalid", http.MethodPost, "/delegate/status", `{"status":"bogus"}`, http.StatusUnprocessableEntity, "Invalid task status."},
		{"delegate_wait_valid", http.MethodPost, "/delegate/wait", `{"task_id":"tsk_1","timeout_seconds":0.5}`, http.StatusOK, `"task_id":"tsk_1"`},
		{"delegate_wait_blank_task", http.MethodPost, "/delegate/wait", `{"task_id":"  "}`, http.StatusUnprocessableEntity, "task_id is required."},
		{"delegate_wait_timeout_zero", http.MethodPost, "/delegate/wait", `{"task_id":"tsk_1","timeout_seconds":0}`, http.StatusUnprocessableEntity, "timeout_seconds must be > 0 and <= 3600."},
		{"delegate_wait_timeout_over", http.MethodPost, "/delegate/wait", `{"task_id":"tsk_1","timeout_seconds":3601}`, http.StatusUnprocessableEntity, "timeout_seconds must be > 0 and <= 3600."},
		{"delegate_done_empty_status", http.MethodPost, "/delegate/done", `{"task_id":"tsk_1"}`, http.StatusOK, ""},
		{"delegate_done_valid_status", http.MethodPost, "/delegate/done", `{"task_id":"tsk_1","status":"completed"}`, http.StatusOK, `"status":"completed"`},
		{"delegate_done_invalid_status", http.MethodPost, "/delegate/done", `{"task_id":"tsk_1","status":"cancelled"}`, http.StatusUnprocessableEntity, "status must be one of running, blocked, completed, or failed."},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, raw := doReq(tc.method, tc.path, tc.body)
			if st != tc.wantStatus {
				t.Fatalf("%s = HTTP %d, want %d (%s)", tc.name, st, tc.wantStatus, string(raw))
			}
			if tc.wantStatus == http.StatusUnprocessableEntity {
				var pd errno.ProblemDetail
				if err := json.Unmarshal(raw, &pd); err != nil || pd.Code != errno.ValidationError.Code {
					t.Fatalf("%s expected common.validation_error, got %s", tc.name, string(raw))
				}
				if tc.wantSubstr != "" && !strings.Contains(pd.Detail, tc.wantSubstr) {
					t.Fatalf("%s detail %q missing %q", tc.name, pd.Detail, tc.wantSubstr)
				}
				return
			}
			if tc.wantSubstr != "" && !bytes.Contains(raw, []byte(tc.wantSubstr)) {
				t.Fatalf("%s response %s missing %q", tc.name, string(raw), tc.wantSubstr)
			}
		})
	}
}
