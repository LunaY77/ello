package app_test

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/middleware"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

func openAdapterTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "adapters.db")
	pair, err := dal.Open(context.Background(), dal.Options{
		Path:               dbPath,
		ReaderMaxOpenConns: 4,
		BusyTimeoutMS:      5000,
	})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair
}

func TestIdempotencyStoreAdapterSQLitePersistence(t *testing.T) {
	ctx := context.Background()
	pair := openAdapterTestDB(t)
	store := app.NewIdempotencyStoreAdapter(pair, time.Hour)

	rec := middleware.IdempotencyRecord{
		Key:         "idem-key-1",
		Method:      http.MethodPatch,
		Route:       "/v1/settings",
		BodySHA256:  middleware.CanonicalBodySHA256([]byte(`{"expected_revision":1,"keep_awake":true}`)),
		StatusCode:  http.StatusOK,
		ContentType: "application/json; charset=utf-8",
		Response:    []byte(`{"revision":2,"keep_awake":true}`),
	}
	if err := store.Save(ctx, rec); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, found, err := store.Get(ctx, "idem-key-1")
	if err != nil || !found || got == nil {
		t.Fatalf("Get = (%+v, %v, %v)", got, found, err)
	}
	if got.StatusCode != rec.StatusCode || got.ContentType != rec.ContentType || string(got.Response) != string(rec.Response) {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", got, rec)
	}
}

func TestBootstrapAdaptersAndInternalBridgeLoopbackGuard(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// 1. Unit-verify BootstrapObservabilityAdapter reflects active exporter + health counters.
	langfuseBase := "https://langfuse.example.com"
	health := tracer.NewExportHealth(nil, nil)
	health.RecordSuccess(7)
	health.RecordFailure(2, "exporter timeout")
	obsSvc := harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{
		Health: health,
		StateProvider: func() tracer.StateSnapshot {
			return tracer.StateSnapshot{
				Exporter:           tracer.ExporterLangfuse,
				ContentPolicy:      tracer.ContentPolicyFull,
				LangfuseConfigured: true,
				LangfuseBaseURL:    &langfuseBase,
			}
		},
	})
	obsSummary := (&app.BootstrapObservabilityAdapter{Observability: obsSvc}).ObservabilitySummary()
	if obsSummary == nil || !obsSummary.GetEnabled() || obsSummary.GetExporter() != "langfuse" ||
		obsSummary.GetContentPolicy() != "full" || !obsSummary.GetLangfuseConfigured() ||
		obsSummary.GetLangfuseBaseUrl() != langfuseBase ||
		obsSummary.GetTraceUrlTemplate() != langfuseBase+"/trace/{trace_id}" ||
		obsSummary.GetExportedSpans() != 7 || obsSummary.GetFailedExports() != 1 {
		t.Fatalf("unexpected BootstrapObservabilityAdapter summary: %+v", obsSummary)
	}

	// 2. Full app.New wires real BootstrapService harnesses (all 4 canonical engines)
	//    and real observability summary.
	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(tmp, "bootstrap.db")
	rt, err := app.New(ctx, app.Options{
		Config:       cfg,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	boot, err := rt.Bootstrap.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("GetBootstrap: %v", err)
	}
	if len(boot.GetHarnesses()) != 4 {
		t.Fatalf("expected 4 wired harnesses in bootstrap response, got %d (%+v)", len(boot.GetHarnesses()), boot.GetHarnesses())
	}
	seenHarnesses := make(map[string]bool, 4)
	for _, h := range boot.GetHarnesses() {
		seenHarnesses[h.GetHarnessId()] = true
	}
	for _, expected := range []string{"native", "claude", "codex", "agy"} {
		if !seenHarnesses[expected] {
			t.Fatalf("missing expected harness %q in bootstrap response: %+v", expected, boot.GetHarnesses())
		}
	}
	if boot.GetObservability() == nil || boot.GetObservability().GetExporter() == "" || boot.GetObservability().GetContentPolicy() == "" {
		t.Fatalf("expected populated observability summary in bootstrap response, got %+v", boot.GetObservability())
	}

	// 3. InternalHertz MUST enforce BindLoopback and reject LAN and Tailscale peers with 403.
	for _, tc := range []struct {
		name     string
		remoteIP string
		wantCode int
	}{
		{name: "lan_peer_rejected", remoteIP: "192.168.1.50", wantCode: http.StatusForbidden},
		{name: "tailscale_peer_rejected", remoteIP: "100.64.1.10", wantCode: http.StatusForbidden},
		{name: "public_peer_rejected", remoteIP: "203.0.113.10", wantCode: http.StatusForbidden},
		{name: "loopback_reaches_auth_gate", remoteIP: "127.0.0.1", wantCode: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rc := hertzapp.NewContext(0)
			rc.Request.SetMethod(consts.MethodGet)
			rc.Request.SetRequestURI("/internal/v1/items")
			rc.SetConn(stubRemoteAddrConn{addr: &net.TCPAddr{IP: net.ParseIP(tc.remoteIP), Port: 54321}})
			rt.InternalHertz.ServeHTTP(ctx, rc)
			if got := rc.Response.StatusCode(); got != tc.wantCode {
				t.Fatalf("InternalHertz from %s status = %d, want %d (body=%s)", tc.remoteIP, got, tc.wantCode, string(rc.Response.Body()))
			}
		})
	}
}

type stubRemoteAddrConn struct {
	network.Conn
	addr net.Addr
}

func (c stubRemoteAddrConn) RemoteAddr() net.Addr { return c.addr }
