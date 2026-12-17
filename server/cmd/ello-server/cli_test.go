package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
)

func execServerCLI(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := newCLI("0.1.0-test", &stdout, &stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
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
		DefaultPermissionMode: "accept_edits", ComputerTarget: "local", WhoCanAsk: "owner_only", ToolsConfigJSON: "{}",
		AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}",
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
