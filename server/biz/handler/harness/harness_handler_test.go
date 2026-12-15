package harness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	harnesshandler "github.com/LunaY77/ello/server/biz/handler/harness"
	harnessrouter "github.com/LunaY77/ello/server/biz/router/harness"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
)

func setupHarnessTestServer(t *testing.T) *server.Hertz {
	t.Helper()
	prober := func(_ context.Context, binary string) (bool, string) {
		return true, "2.5.0"
	}
	agy := harnesssvc.NewAgyAdapter(harnesssvc.AgyOptions{
		VersionProber: prober,
		QuotaProbeFunc: func(_ context.Context) ([]byte, error) {
			return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Pro","buckets":[{"id":"b1","label":"5h","remainingFraction":0.8,"window":"5h"}]}]}}}`), nil
		},
	})
	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{
		Claude: harnesssvc.NewClaudeAdapter(harnesssvc.ClaudeOptions{VersionProber: prober}),
		Codex:  harnesssvc.NewCodexAdapter(harnesssvc.CodexOptions{VersionProber: prober}),
		AGY:    agy,
	})
	t.Cleanup(func() { _ = reg.Close() })

	harnesshandler.ConfigureDefault(harnesshandler.NewHandler(reg))
	harnessrouter.ConfigureMiddleware(harnessrouter.MiddlewareConfig{})
	h := server.New()
	harnessrouter.Register(h)
	return h
}

func performHarness(h *server.Hertz, method, path string, body any) *ut.ResponseRecorder {
	var bodyOpt *ut.Body
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
	}
	return ut.PerformRequest(h.Engine, method, path, bodyOpt, ut.Header{Key: "Content-Type", Value: "application/json"})
}

// TestAll9HarnessRoutesEndToEnd exercises HTTP-076..084 over Hertz.
func TestAll9HarnessRoutesEndToEnd(t *testing.T) {
	h := setupHarnessTestServer(t)

	// HTTP-076 GET /v1/harnesses (all + filtered + refresh)
	rec := performHarness(h, http.MethodGet, "/v1/harnesses", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses = %d %s", rec.Code, rec.Body.String())
	}
	var listResp harnesssvc.ListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Items) != 4 {
		t.Fatalf("expected 4 harnesses, got %d (err=%v)", len(listResp.Items), err)
	}
	if rec = performHarness(h, http.MethodGet, "/v1/harnesses?harness_id=agy&refresh=true", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses?harness_id=agy = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-084 POST /v1/harnesses/probe
	if rec = performHarness(h, http.MethodPost, "/v1/harnesses/probe", map[string]any{"harness_ids": []string{"native", "agy"}}); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/probe = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-080 GET /v1/harnesses/agy/auth/status
	if rec = performHarness(h, http.MethodGet, "/v1/harnesses/agy/auth/status", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/auth/status = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-079 / 078 / 077 AGY auth login, complete validation, cancel
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/complete", map[string]any{
		"flow_id":     "nonexistent",
		"code_or_url": "abc",
	})
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusConflict {
		t.Fatalf("POST /v1/harnesses/agy/auth/complete without active flow = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/cancel", map[string]any{"flow_id": "none"}); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/auth/cancel = %d %s", rec.Code, rec.Body.String())
	}
	// Login route is reachable (returns 200 or 400/503 if agy binary absent in test env).
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/login", map[string]any{"intent": "sign_in"})
	if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest && rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /v1/harnesses/agy/auth/login unexpected status = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-081 POST /v1/harnesses/agy/circuit-breaker/reset returns HarnessProbeResult
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/circuit-breaker/reset", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/circuit-breaker/reset = %d %s", rec.Code, rec.Body.String())
	}
	var probe harnesssvc.ProbeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &probe); err != nil || probe.HarnessID != "agy" || probe.CircuitBreaker.State != "closed" {
		t.Fatalf("unexpected reset response: %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-082 GET /v1/harnesses/agy/quota & HTTP-083 POST /v1/harnesses/agy/quota/refresh
	if rec = performHarness(h, http.MethodGet, "/v1/harnesses/agy/quota", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/quota = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/quota/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/quota/refresh = %d %s", rec.Code, rec.Body.String())
	}
}
