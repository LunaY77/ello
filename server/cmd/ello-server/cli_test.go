package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	collectorlogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	applogger "github.com/LunaY77/ello/server/pkg/logger"
)

func execServerCLI(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := newCLI("0.1.0-test", &stdout, &stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestElloServerCLIVersionMetadata(t *testing.T) {
	meta := buildMeta{
		Version:   "0.2.0-test",
		Commit:    "deadbeef",
		BuildTime: "2026-12-27T00:00:00Z",
	}

	for _, flagArg := range []string{"--version", "-v"} {
		var stdout, stderr bytes.Buffer
		cmd := newCLIWithMeta(meta, &stdout, &stderr)
		cmd.SetArgs([]string{flagArg})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s failed: %v (stderr=%s)", flagArg, err, stderr.String())
		}
		got := stdout.String()
		if !strings.Contains(got, "0.2.0-test") || !strings.Contains(got, "deadbeef") || !strings.Contains(got, "2026-12-27T00:00:00Z") {
			t.Fatalf("unexpected %s output: %q", flagArg, got)
		}
	}

	var plainOut, plainErr bytes.Buffer
	plainCmd := newCLIWithMeta(meta, &plainOut, &plainErr)
	plainCmd.SetArgs([]string{"version"})
	if err := plainCmd.Execute(); err != nil {
		t.Fatalf("version subcommand failed: %v", err)
	}
	if !strings.Contains(plainOut.String(), "ello-server 0.2.0-test") || !strings.Contains(plainOut.String(), "deadbeef") {
		t.Fatalf("unexpected plain version output: %q", plainOut.String())
	}

	var jsonOut, jsonErr bytes.Buffer
	jsonCmd := newCLIWithMeta(meta, &jsonOut, &jsonErr)
	jsonCmd.SetArgs([]string{"version", "--json"})
	if err := jsonCmd.Execute(); err != nil {
		t.Fatalf("version --json failed: %v", err)
	}
	var parsed versionOutput
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("decode version --json: %v (raw=%s)", err, jsonOut.String())
	}
	if !parsed.OK ||
		parsed.Binary != "ello-server" ||
		parsed.Version != "0.2.0-test" ||
		parsed.Commit != "deadbeef" ||
		parsed.BuildTime != "2026-12-27T00:00:00Z" ||
		parsed.OS != runtime.GOOS ||
		parsed.Arch != runtime.GOARCH {
		t.Fatalf("unexpected version --json payload: %+v", parsed)
	}
}

func TestElloServerCLIMigrateAndOfflineDevicesSubcommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	dbPath := filepath.Join(dir, "ello.db")

	out, err := execServerCLI("--db", dbPath, "--data-dir", dir, "--json", "db", "migrate")
	if err != nil {
		t.Fatalf("db migrate failed: %v (out=%s)", err, out)
	}
	var migResp map[string]any
	if err := json.Unmarshal([]byte(out), &migResp); err != nil || migResp["ok"] != true || migResp["foreign_key_check"] != "ok" {
		t.Fatalf("unexpected db migrate JSON: %s (err=%v)", out, err)
	}

	out, err = execServerCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("devices list empty failed: %v", err)
	}
	if !strings.Contains(out, `"items"`) {
		t.Fatalf("unexpected empty devices list JSON: %s", out)
	}

	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.SSEHeartbeatIntervalMS = 50
	cfg.Database.Path = dbPath

	ctx := context.Background()
	rt, err := app.New(ctx, app.Options{
		Config:        cfg,
		DataDir:       dir,
		TokenOverride: "cli-test-admin-token",
		RefusePublic:  true,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	ttl := int32(300)
	hint := "direct"
	codeResp, err := rt.Devices.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{
		Role:          "ui_client",
		TtlSeconds:    &ttl,
		TransportHint: &hint,
	})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsed, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	exResp, err := rt.Devices.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef")),
		DeviceName: "Offline CLI Phone",
		Platform:   "android",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	out, err = execServerCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil {
		t.Fatalf("devices list failed: %v", err)
	}
	if !strings.Contains(out, exResp.GetDeviceId()) || strings.Contains(out, "token_hash") {
		t.Fatalf("unexpected devices list output: %s", out)
	}

	out, err = execServerCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "revoke", "--offline", exResp.GetDeviceId())
	if err != nil {
		t.Fatalf("devices revoke failed: %v (out=%s)", err, out)
	}
	if !strings.Contains(out, `"mode": "offline_db"`) || !strings.Contains(out, `"revoked_at"`) {
		t.Fatalf("unexpected devices revoke JSON: %s", out)
	}

	outActive, err := execServerCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline")
	if err != nil || strings.Contains(outActive, exResp.GetDeviceId()) {
		t.Fatalf("expected active list to exclude revoked device, got: %s (err=%v)", outActive, err)
	}
	outAll, err := execServerCLI("--db", dbPath, "--data-dir", dir, "--json", "devices", "list", "--offline", "--all")
	if err != nil || !strings.Contains(outAll, exResp.GetDeviceId()) {
		t.Fatalf("expected --all list to include revoked device, got: %s (err=%v)", outAll, err)
	}

	if _, err := execServerCLI("--db", dbPath, "--data-dir", dir, "devices", "list", "--offline=false"); err == nil {
		t.Fatal("expected devices list --offline=false to return an explicit error")
	}
	if _, err := execServerCLI("--db", dbPath, "--data-dir", dir, "devices", "revoke", "--offline=false", exResp.GetDeviceId()); err == nil {
		t.Fatal("expected devices revoke --offline=false to return an explicit error")
	}
}

func TestTelemetryExportEmptyAndMissingDBSafeExit(t *testing.T) {
	dir := t.TempDir()
	missingDB := filepath.Join(dir, "missing.db")

	for _, format := range []string{"json", "jsonl", "csv"} {
		out, err := execServerCLI("--db", missingDB, "--data-dir", dir, "telemetry", "export", "--format", format)
		if err != nil {
			t.Fatalf("telemetry export (%s) on missing db failed: %v", format, err)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("telemetry export must stay read-only and never create %s", missingDB)
		}
		switch format {
		case "json":
			var b telemetryExportBundle
			if err := json.Unmarshal([]byte(out), &b); err != nil || !b.OK || b.Summary.RunCount != 0 || b.Summary.ScoreCount != 0 {
				t.Fatalf("unexpected empty json export: %s (err=%v)", out, err)
			}
		case "jsonl":
			if strings.TrimSpace(out) != "" {
				t.Fatalf("expected empty jsonl output, got %q", out)
			}
		case "csv":
			rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
			if err != nil || len(rows) != 1 || rows[0][0] != "record_type" {
				t.Fatalf("expected header-only csv, got %v (err=%v)", rows, err)
			}
		}
	}
}

func seedTelemetryFixture(t *testing.T) (dataDir, dbPath string) {
	t.Helper()
	dataDir = t.TempDir()
	dbPath = filepath.Join(dataDir, "ello.db")
	pair, err := dal.Open(context.Background(), dal.Options{Path: dbPath})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	if err := pair.WriterDB.Create(&model.Bot{
		ID: "bot_1", Name: "developer", Role: "engineer", Icon: "bot", Color: "#000000",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium",
		DefaultPermissionMode: "accept_edits", ComputerTarget: "local", WhoCanAsk: "owner_only",
		AllowedSkillsJSON: "[]", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}",
		Revision: 1, CreatedAt: "2026-12-10T00:00:00.000Z", UpdatedAt: "2026-12-10T00:00:00.000Z",
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterDB.Create(&model.Session{
		ID: "sess_1", SessionKind: "home", BotID: "bot_1", HarnessID: "native",
		Title: "Telemetry", Revision: 1, CreatedAt: "2026-12-10T00:00:00.000Z", UpdatedAt: "2026-12-10T00:00:00.000Z",
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	usage1 := `{"input_tokens":1200,"output_tokens":300,"cache_read_tokens":400,"total_tokens":1500}`
	usage2 := `{"prompt_tokens":500,"completion_tokens":100}`
	errCode := "UPSTREAM_AUTH_FAILED"
	errMsg := "upstream rejected Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload12345.sig67890 with sk-ant-api03-1234567890abcdef1234567890abcdef"
	trace1 := "trace_0001"
	trace2 := "trace_0002"
	runs := []model.Run{
		{
			ID: "run_1", SessionID: "sess_1", BotID: "bot_1", HarnessID: "native",
			Status: "completed", TriggerKind: "user", TraceID: &trace1,
			UsageJSON: &usage1, CostUSDEst: 0.0125, CacheSavingsUSDEst: 0.003,
			CreatedAt: "2026-12-12T10:00:00.000Z",
		},
		{
			ID: "run_2", SessionID: "sess_1", BotID: "bot_1", HarnessID: "native",
			Status: "failed", TriggerKind: "user", TraceID: &trace2,
			UsageJSON: &usage2, CostUSDEst: 0.005, CacheSavingsUSDEst: 0.001,
			ErrorCode: &errCode, ErrorMessage: &errMsg,
			CreatedAt: "2026-12-14T15:30:00.000Z",
		},
	}
	for i := range runs {
		if err := pair.WriterDB.Create(&runs[i]).Error; err != nil {
			t.Fatalf("seed run %d: %v", i, err)
		}
	}

	scoreDir := filepath.Join(dataDir, "observability")
	if err := os.MkdirAll(scoreDir, 0o750); err != nil {
		t.Fatalf("mkdir observability: %v", err)
	}
	scoreJSONL := `{"score_id":"score_1","run_id":"run_1","trace_id":"trace_0001","name":"user_feedback","value":1,"data_type":"NUMERIC","source":"user","comment":"good but hide ghp_0123456789abcdef0123456789abcdef0123","recorded_at":"2026-12-12T11:00:00.000Z"}` + "\n" +
		`{"score_id":"score_2","run_id":"run_2","trace_id":"trace_0002","name":"eval_pass","value":0,"data_type":"BOOLEAN","source":"eval","comment":"failed DSN postgres://admin:supersecret@db.local/app","recorded_at":"2026-12-14T16:00:00.000Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(scoreDir, "run_scores.jsonl"), []byte(scoreJSONL), 0o600); err != nil {
		t.Fatalf("write run_scores.jsonl: %v", err)
	}
	return dataDir, dbPath
}

func TestTelemetryExportFormatsFilteringRedactionAndOutputGuards(t *testing.T) {
	dataDir, dbPath := seedTelemetryFixture(t)

	// 1. Full JSON export + redaction verification
	jsonOut, err := execServerCLI("--db", dbPath, "--data-dir", dataDir, "telemetry", "export", "--format", "json")
	if err != nil {
		t.Fatalf("telemetry export json: %v", err)
	}
	assertNoSecretLeaked(t, jsonOut)
	var bundle telemetryExportBundle
	if err := json.Unmarshal([]byte(jsonOut), &bundle); err != nil {
		t.Fatalf("unmarshal json export: %v", err)
	}
	if bundle.Summary.RunCount != 2 || bundle.Summary.ScoreCount != 2 || bundle.Summary.TotalTokens != 2100 {
		t.Fatalf("unexpected telemetry summary: %+v", bundle.Summary)
	}

	// 2. Time-window filtering (--since / --until)
	filteredOut, err := execServerCLI(
		"--db", dbPath, "--data-dir", dataDir,
		"telemetry", "export", "--format", "json",
		"--since", "2026-12-14", "--until", "2026-12-14",
	)
	if err != nil {
		t.Fatalf("telemetry export filtered: %v", err)
	}
	var filtered telemetryExportBundle
	if err := json.Unmarshal([]byte(filteredOut), &filtered); err != nil {
		t.Fatalf("unmarshal filtered json: %v", err)
	}
	if len(filtered.Runs) != 1 || filtered.Runs[0].ID != "run_2" || len(filtered.Scores) != 1 || filtered.Scores[0].ScoreID != "score_2" {
		t.Fatalf("unexpected filtered records: runs=%+v scores=%+v", filtered.Runs, filtered.Scores)
	}

	// 3. JSONL export to file (including atomic overwrite)
	jsonlPath := filepath.Join(dataDir, "exports", "telemetry.jsonl")
	if _, err := execServerCLI("--db", dbPath, "--data-dir", dataDir, "telemetry", "export", "--format", "jsonl", "--output", jsonlPath); err != nil {
		t.Fatalf("telemetry export jsonl file: %v", err)
	}
	if _, err := execServerCLI("--db", dbPath, "--data-dir", dataDir, "telemetry", "export", "--format", "jsonl", "--output", jsonlPath); err != nil {
		t.Fatalf("telemetry export jsonl overwrite: %v", err)
	}
	jsonlBytes, err := os.ReadFile(jsonlPath)
	if err != nil {
		t.Fatalf("read jsonl export: %v", err)
	}
	assertNoSecretLeaked(t, string(jsonlBytes))
	lines := strings.Split(strings.TrimSpace(string(jsonlBytes)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 jsonl lines (2 runs + 2 scores), got %d", len(lines))
	}

	// 4. CSV export
	csvOut, err := execServerCLI("--db", dbPath, "--data-dir", dataDir, "telemetry", "export", "--format", "csv")
	if err != nil {
		t.Fatalf("telemetry export csv: %v", err)
	}
	assertNoSecretLeaked(t, csvOut)
	csvRows, err := csv.NewReader(strings.NewReader(csvOut)).ReadAll()
	if err != nil || len(csvRows) != 5 {
		t.Fatalf("expected 5 csv rows (header + 4 records), got %d (err=%v)", len(csvRows), err)
	}

	// 5. Invalid format & reversed time window rejected
	if _, err := execServerCLI("--db", dbPath, "telemetry", "export", "--format", "xml"); err == nil {
		t.Fatal("expected unsupported --format to fail")
	}
	if _, err := execServerCLI("--db", dbPath, "telemetry", "export", "--since", "2026-12-15", "--until", "2026-12-10"); err == nil {
		t.Fatal("expected reversed --since/--until window to fail")
	}

	// 6. Path traversal and unsafe output paths rejected
	badOutputs := []string{
		dataDir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "escape.json",
		"../escape.json",
		`\\?\C:\temp\out.json`,
		`C:relative.json`,
		filepath.Join(dataDir, "out.json:stream"),
		filepath.Join(dataDir, "out.json."),
		filepath.Join(dataDir, "NUL"),
		filepath.Join(dataDir, "CON.json"),
	}
	for _, bad := range badOutputs {
		if _, err := execServerCLI("--db", dbPath, "--data-dir", dataDir, "telemetry", "export", "--output", bad); err == nil {
			t.Fatalf("expected unsafe --output %q to be rejected", bad)
		}
	}

	// 7. Symlink output target rejected (when platform permits symlink creation)
	symTarget := filepath.Join(dataDir, "real.json")
	symPath := filepath.Join(dataDir, "link.json")
	if err := os.WriteFile(symTarget, []byte("{}"), 0o600); err == nil {
		if symErr := os.Symlink(symTarget, symPath); symErr == nil {
			if _, err := execServerCLI("--db", dbPath, "--data-dir", dataDir, "telemetry", "export", "--output", symPath); err == nil {
				t.Fatalf("expected symlink --output %q to be rejected on %s", symPath, runtime.GOOS)
			}
		}
	}

	// 8. Input-side UNC, mixed-slash, and '..' traversal on --data-dir / --db rejected
	badInputs := []string{
		`\\127.0.0.1\c$\Windows`,
		`//evil.example/share`,
		`/\evil.example/share`,
		`\??\C:\Windows`,
		dataDir + string(os.PathSeparator) + "sub" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "other",
	}
	for _, bad := range badInputs {
		if _, err := execServerCLI("--data-dir", bad, "telemetry", "export"); err == nil {
			t.Fatalf("expected unsafe --data-dir %q to be rejected", bad)
		}
		if _, err := execServerCLI("--db", bad, "telemetry", "export"); err == nil {
			t.Fatalf("expected unsafe --db %q to be rejected", bad)
		}
	}

	// 9. Symlink parent dir on --data-dir rejected (when platform permits symlink creation)
	symDataDir := filepath.Join(t.TempDir(), "sym_data_dir")
	if symErr := os.Symlink(dataDir, symDataDir); symErr == nil {
		if _, err := execServerCLI("--data-dir", symDataDir, "telemetry", "export"); err == nil {
			t.Fatalf("expected symlink --data-dir %q to be rejected", symDataDir)
		}
	}
}

func assertNoSecretLeaked(t *testing.T, content string) {
	t.Helper()
	for _, secret := range []string{
		"eyJhbGciOiJIUzI1NiJ9.payload12345.sig67890",
		"sk-ant-api03-1234567890abcdef1234567890abcdef",
		"ghp_0123456789abcdef0123456789abcdef0123",
		"supersecret",
	} {
		if strings.Contains(content, secret) {
			t.Fatalf("telemetry export leaked secret %q in:\n%s", secret, content)
		}
	}
	if !strings.Contains(content, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in redacted telemetry export:\n%s", content)
	}
}

func TestInitServeLoggerWiringSlogHlogGormDualFilesAndOTLP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	const (
		otlpToken  = "otlp-live-bearer-secret-9988776655"
		adminToken = "local-admin-secret-token-11223344"
		leakedERT  = "ert_0123456789abcdef0123456789abcdef"
	)

	var (
		mu          sync.Mutex
		otlpAuths   []string
		otlpHeaders []string
		otlpPaths   []string
		otlpReqs    []*collectorlogspb.ExportLogsServiceRequest
	)
	otlpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusInternalServerError)
			return
		}
		reqPB := &collectorlogspb.ExportLogsServiceRequest{}
		if err := proto.Unmarshal(raw, reqPB); err != nil {
			http.Error(w, "invalid protobuf", http.StatusBadRequest)
			return
		}
		mu.Lock()
		otlpPaths = append(otlpPaths, r.URL.Path)
		otlpAuths = append(otlpAuths, r.Header.Get("Authorization"))
		otlpHeaders = append(otlpHeaders, r.Header.Get("X-Ello-Test"))
		otlpReqs = append(otlpReqs, reqPB)
		mu.Unlock()

		respBytes, _ := proto.Marshal(&collectorlogspb.ExportLogsServiceResponse{})
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respBytes)
	}))
	defer otlpSrv.Close()

	dataDir := filepath.Join(home, "ello-home")
	t.Setenv("ELLO_LOG_DIR", "")
	t.Setenv("ELLO_LOG_LEVEL", "info")
	t.Setenv("ELLO_LOG_CONSOLE", "false")
	t.Setenv("ELLO_OTLP_LOGS_ENDPOINT", otlpSrv.URL)
	t.Setenv("ELLO_OTLP_BEARER_TOKEN", otlpToken)
	t.Setenv("ELLO_OTLP_HEADERS", "X-Ello-Test=wired")

	// Offline subcommands must not create logs directory or install global daemon logger.
	offlineDB := filepath.Join(home, "offline", "ello.db")
	if _, err := execServerCLI("--db", offlineDB, "--data-dir", filepath.Join(home, "offline"), "--json", "db", "migrate"); err != nil {
		t.Fatalf("offline db migrate failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "offline", "logs")); !os.IsNotExist(err) {
		t.Fatalf("offline db migrate must not create daemon logs dir, stat err=%v", err)
	}
	if _, installed := applogger.InstalledDefault(); installed {
		t.Fatal("offline db migrate must not install process-wide logger default")
	}

	cfg := app.DefaultConfig()
	cfg.Database.Path = filepath.Join(dataDir, "ello.db")

	var stderrBuf bytes.Buffer
	tokenPath := filepath.Join(dataDir, "api.token")
	handle, err := initServeLogger(context.Background(), cfg, "0.9.9-test", dataDir, tokenPath, adminToken, &stderrBuf)
	if err != nil {
		t.Fatalf("initServeLogger: %v", err)
	}
	if got, ok := applogger.InstalledDefault(); !ok || got != handle.logger {
		t.Fatalf("expected process-wide logger default to be installed")
	}

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	spanCtx, span := tp.Tracer("serve-logger-test").Start(context.Background(), "http.request")
	wantTraceID := span.SpanContext().TraceID().String()

	slog.InfoContext(spanCtx, "slog bridged info with "+adminToken, "request_id", "req_wiring_1")
	slog.ErrorContext(spanCtx, "slog bridged error with "+leakedERT+" and "+otlpToken, "request_id", "req_wiring_1")
	hlog.CtxInfof(spanCtx, "hertz bridged info %s", "ok")
	hlog.CtxErrorf(spanCtx, "hertz bridged error %s", leakedERT)

	// Verify dal.Open picks up the installed global logger automatically for GORM.
	pair, err := dal.Open(spanCtx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	var count int
	_ = pair.WriterDB.WithContext(spanCtx).Raw("SELECT * FROM missing_wiring_table WHERE secret = ?", "bind-secret-do-not-log").Scan(&count).Error
	_ = pair.Close()
	span.End()

	if err := handle.Shutdown(context.Background()); err != nil {
		t.Fatalf("handle.Shutdown: %v", err)
	}
	if _, installed := applogger.InstalledDefault(); installed {
		t.Fatal("expected Shutdown to restore uninstalled global default")
	}
	if stderrBuf.Len() != 0 {
		t.Fatalf("expected zero stderr output with ELLO_LOG_CONSOLE=false, got: %s", stderrBuf.String())
	}

	// Verify dual JSONL files, permissions, redaction, sources, and trace_id.
	logDir := filepath.Join(dataDir, "logs")
	serverLogPath := filepath.Join(logDir, applogger.DefaultServerLogFile)
	errorLogPath := filepath.Join(logDir, applogger.DefaultErrorLogFile)
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(logDir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("logDir mode = %v (err=%v), want 0700", fi, err)
		}
		for _, p := range []string{serverLogPath, errorLogPath} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode = %v (err=%v), want 0600", p, fi, err)
			}
		}
	}

	serverBytes, err := os.ReadFile(serverLogPath)
	if err != nil {
		t.Fatalf("read server log: %v", err)
	}
	errorBytes, err := os.ReadFile(errorLogPath)
	if err != nil {
		t.Fatalf("read error log: %v", err)
	}
	for _, secret := range []string{otlpToken, adminToken, leakedERT, "bind-secret-do-not-log"} {
		if strings.Contains(string(serverBytes), secret) || strings.Contains(string(errorBytes), secret) {
			t.Fatalf("secret %q leaked into JSONL logs", secret)
		}
	}

	sources := map[string]bool{}
	var traceMatches int
	for line := range strings.SplitSeq(strings.TrimSpace(string(serverBytes)), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode server jsonl %q: %v", line, err)
		}
		if src, ok := rec["source"].(string); ok {
			sources[src] = true
		}
		if rec["trace_id"] == wantTraceID {
			traceMatches++
		}
	}
	for _, wantSrc := range []string{"slog", "hertz", "sqlite"} {
		if !sources[wantSrc] {
			t.Fatalf("expected source %q in server jsonl, saw %v", wantSrc, sources)
		}
	}
	if traceMatches < 5 {
		t.Fatalf("expected >=5 records carrying trace_id %s, got %d", wantTraceID, traceMatches)
	}

	errorLines := strings.Split(strings.TrimSpace(string(errorBytes)), "\n")
	if len(errorLines) != 3 {
		t.Fatalf("expected 3 error records (slog + hertz + sqlite) in ello-error.jsonl, got %d:\n%s", len(errorLines), string(errorBytes))
	}
	for _, line := range errorLines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode error jsonl %q: %v", line, err)
		}
		if rec["level"] != "error" {
			t.Fatalf("ello-error.jsonl contained non-error level %v", rec["level"])
		}
	}

	// Verify mock OTLP collector received Bearer auth, custom header, non-empty TraceId, and redacted payloads.
	mu.Lock()
	defer mu.Unlock()
	if len(otlpReqs) == 0 {
		t.Fatal("expected mock OTLP server to receive at least 1 log export batch")
	}
	var otlpTraceMatches int
	for i, reqPB := range otlpReqs {
		if otlpPaths[i] != applogger.DefaultOTLPLogsPath {
			t.Fatalf("OTLP path = %q, want %q", otlpPaths[i], applogger.DefaultOTLPLogsPath)
		}
		if otlpAuths[i] != "Bearer "+otlpToken {
			t.Fatalf("OTLP Authorization = %q, want Bearer <token>", otlpAuths[i])
		}
		if otlpHeaders[i] != "wired" {
			t.Fatalf("OTLP X-Ello-Test = %q, want wired", otlpHeaders[i])
		}
		for _, rl := range reqPB.GetResourceLogs() {
			for _, sl := range rl.GetScopeLogs() {
				for _, lr := range sl.GetLogRecords() {
					if hex.EncodeToString(lr.GetTraceId()) == wantTraceID {
						otlpTraceMatches++
					}
					body := lr.GetBody().GetStringValue()
					for _, secret := range []string{otlpToken, adminToken, leakedERT} {
						if strings.Contains(body, secret) {
							t.Fatalf("OTLP log body leaked secret %q: %q", secret, body)
						}
					}
				}
			}
		}
	}
	if otlpTraceMatches < 5 {
		t.Fatalf("expected >=5 OTLP log records with TraceId %s, got %d", wantTraceID, otlpTraceMatches)
	}

	// Traversal ELLO_LOG_DIR must fail closed.
	t.Setenv("ELLO_LOG_DIR", filepath.Join(home, "sub")+string(filepath.Separator)+".."+string(filepath.Separator)+"escape")
	if _, err := initServeLogger(context.Background(), cfg, "0.9.9-test", dataDir, tokenPath, "", &stderrBuf); err == nil {
		t.Fatal("expected traversal ELLO_LOG_DIR to be rejected by initServeLogger")
	}
}

func TestServeLoggerRedactsColdStartDiskAPITokenAndEndpointlessOTLPSecrets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	const (
		otlpBearer     = "endpointless-otlp-bearer-secret-445566"
		otlpHdrBearer  = "endpointless-header-bearer-778899"
		otlpHdrAPIKey  = "endpointless-header-apikey-112233"
		preseededToken = "preseeded-disk-host-token-without-prefix-998877"
	)

	// Clear all OTLP endpoint vars and ELLO_API_TOKEN so neither --token nor
	// OTLP export is active.
	for _, k := range []string{
		"ELLO_API_TOKEN",
		"ELLO_LOG_DIR",
		"ELLO_OTLP_LOGS_ENDPOINT",
		"ELLO_LOG_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
		"ELLO_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"ELLO_TELEMETRY_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_HEADERS",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("ELLO_LOG_LEVEL", "info")
	t.Setenv("ELLO_LOG_CONSOLE", "false")
	t.Setenv("ELLO_OTLP_BEARER_TOKEN", otlpBearer)
	t.Setenv("ELLO_OTLP_HEADERS", "Authorization=Bearer "+otlpHdrBearer+",X-API-Key="+otlpHdrAPIKey)

	// 1. Cold-start flow: no --token, no ELLO_API_TOKEN, no pre-existing api.token.
	//    app.New generates a fresh 43-char Base64URL host token on disk, and
	//    RegisterTokenFile registers it dynamically into the live redactor.
	coldDir := filepath.Join(home, "cold-start")
	coldTokenPath := filepath.Join(coldDir, "api.token")
	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Server.SSEHeartbeatIntervalMS = 50
	cfg.Database.Path = filepath.Join(coldDir, "ello.db")

	var stderrBuf bytes.Buffer
	ctx := context.Background()
	handle, err := initServeLogger(ctx, cfg, "0.9.9-test", coldDir, coldTokenPath, "", &stderrBuf)
	if err != nil {
		t.Fatalf("initServeLogger (cold start): %v", err)
	}
	if handle.otlpEnabled {
		t.Fatal("expected otlpEnabled=false when no OTLP endpoint env is set")
	}

	rt, err := app.New(ctx, app.Options{
		Config:       cfg,
		DataDir:      coldDir,
		RefusePublic: true,
	})
	if err != nil {
		_ = handle.Shutdown(ctx)
		t.Fatalf("app.New (cold start): %v", err)
	}
	handle.RegisterTokenFile(coldTokenPath)

	rawDiskTok, err := os.ReadFile(coldTokenPath)
	if err != nil {
		_ = rt.Shutdown(ctx)
		_ = handle.Shutdown(ctx)
		t.Fatalf("read generated api.token: %v", err)
	}
	generatedTok := strings.TrimSpace(string(rawDiskTok))
	if len(generatedTok) < 32 {
		_ = rt.Shutdown(ctx)
		_ = handle.Shutdown(ctx)
		t.Fatalf("unexpected short generated api.token length: %d", len(generatedTok))
	}

	slog.InfoContext(ctx, "cold-start token test "+generatedTok+" bearer="+otlpBearer+" hdr="+otlpHdrBearer+" key="+otlpHdrAPIKey)
	if err := rt.Shutdown(ctx); err != nil {
		t.Fatalf("rt.Shutdown: %v", err)
	}
	if err := handle.Shutdown(ctx); err != nil {
		t.Fatalf("handle.Shutdown: %v", err)
	}

	coldLogBytes, err := os.ReadFile(filepath.Join(coldDir, "logs", applogger.DefaultServerLogFile))
	if err != nil {
		t.Fatalf("read cold-start server log: %v", err)
	}
	coldLog := string(coldLogBytes)
	for _, secret := range []string{generatedTok, otlpBearer, otlpHdrBearer, otlpHdrAPIKey} {
		if strings.Contains(coldLog, secret) {
			t.Fatalf("secret %q leaked into cold-start ello-server.jsonl:\n%s", secret, coldLog)
		}
	}
	if !strings.Contains(coldLog, applogger.RedactedPlaceholder) {
		t.Fatalf("expected %s in cold-start ello-server.jsonl:\n%s", applogger.RedactedPlaceholder, coldLog)
	}

	// 2. Warm-start flow: pre-existing disk api.token is pre-registered inside
	//    initServeLogger even before app.New runs.
	warmDir := filepath.Join(home, "warm-start")
	if err := os.MkdirAll(warmDir, 0o700); err != nil {
		t.Fatalf("mkdir warmDir: %v", err)
	}
	warmTokenPath := filepath.Join(warmDir, "api.token")
	if err := os.WriteFile(warmTokenPath, []byte(preseededToken+"\n"), 0o600); err != nil {
		t.Fatalf("seed warm api.token: %v", err)
	}
	warmHandle, err := initServeLogger(ctx, cfg, "0.9.9-test", warmDir, warmTokenPath, "", &stderrBuf)
	if err != nil {
		t.Fatalf("initServeLogger (warm start): %v", err)
	}
	warmHandle.logger.Info(ctx, "early boot message mentioning "+preseededToken)
	if err := warmHandle.Shutdown(ctx); err != nil {
		t.Fatalf("warmHandle.Shutdown: %v", err)
	}
	warmLogBytes, err := os.ReadFile(filepath.Join(warmDir, "logs", applogger.DefaultServerLogFile))
	if err != nil {
		t.Fatalf("read warm-start server log: %v", err)
	}
	if strings.Contains(string(warmLogBytes), preseededToken) || !strings.Contains(string(warmLogBytes), applogger.RedactedPlaceholder) {
		t.Fatalf("expected pre-existing disk api.token to be redacted immediately, got:\n%s", string(warmLogBytes))
	}

	// 3. Confined token-file guards: oversized (>4096 bytes), whitespace/control
	//    invalid contents, and symlinks must be rejected without registering.
	guardDir := filepath.Join(home, "token-guards")
	if err := os.MkdirAll(guardDir, 0o700); err != nil {
		t.Fatalf("mkdir guardDir: %v", err)
	}
	oversizedPrefix := strings.Repeat("A", maxAPITokenFileBytes)
	oversizedPath := filepath.Join(guardDir, "oversized.token")
	if err := os.WriteFile(oversizedPath, []byte(oversizedPrefix+"EXTRA"), 0o600); err != nil {
		t.Fatalf("write oversized.token: %v", err)
	}
	whitespaceToken := "invalid token\twith spaces-123456"
	whitespacePath := filepath.Join(guardDir, "whitespace.token")
	if err := os.WriteFile(whitespacePath, []byte(whitespaceToken+"\n"), 0o600); err != nil {
		t.Fatalf("write whitespace.token: %v", err)
	}
	controlToken := "invalid\x00control-token-123456"
	controlPath := filepath.Join(guardDir, "control.token")
	if err := os.WriteFile(controlPath, []byte(controlToken), 0o600); err != nil {
		t.Fatalf("write control.token: %v", err)
	}

	guardHandle, err := initServeLogger(ctx, cfg, "0.9.9-test", guardDir, oversizedPath, "", &stderrBuf)
	if err != nil {
		t.Fatalf("initServeLogger (guards): %v", err)
	}
	guardHandle.RegisterTokenFile(whitespacePath)
	guardHandle.RegisterTokenFile(controlPath)

	symSecret := "symlinked-token-should-not-register-999999"
	symParentSecret := "symlink-parent-token-should-not-register-888888"
	if runtime.GOOS != "windows" {
		symTarget := filepath.Join(guardDir, "real.token")
		symLink := filepath.Join(guardDir, "link.token")
		if err := os.WriteFile(symTarget, []byte(symSecret+"\n"), 0o600); err != nil {
			t.Fatalf("write real.token: %v", err)
		}
		if err := os.Symlink(symTarget, symLink); err != nil {
			t.Fatalf("symlink link.token: %v", err)
		}
		guardHandle.RegisterTokenFile(symLink)

		realParent := filepath.Join(guardDir, "real-parent")
		if err := os.MkdirAll(realParent, 0o700); err != nil {
			t.Fatalf("mkdir real-parent: %v", err)
		}
		if err := os.WriteFile(filepath.Join(realParent, "api.token"), []byte(symParentSecret+"\n"), 0o600); err != nil {
			t.Fatalf("write real-parent/api.token: %v", err)
		}
		symParent := filepath.Join(guardDir, "sym-parent")
		if err := os.Symlink(realParent, symParent); err != nil {
			t.Fatalf("symlink sym-parent: %v", err)
		}
		guardHandle.RegisterTokenFile(filepath.Join(symParent, "api.token"))
	}

	gotSecrets := guardHandle.secrets.GetSecrets()
	for _, s := range gotSecrets {
		if s == oversizedPrefix || s == whitespaceToken || s == controlToken || s == symSecret || s == symParentSecret {
			_ = guardHandle.Shutdown(ctx)
			t.Fatalf("invalid/confined token file should not have been registered: %q", s)
		}
	}
	if err := guardHandle.Shutdown(ctx); err != nil {
		t.Fatalf("guardHandle.Shutdown: %v", err)
	}
}
