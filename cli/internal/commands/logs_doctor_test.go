package commands

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/cli/internal/commands/system"
	"github.com/LunaY77/ello/cli/internal/output"
)

func writeGzipFile(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		t.Fatalf("create gzip file %s: %v", path, err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write(data); err != nil {
		_ = gw.Close()
		_ = f.Close()
		t.Fatalf("write gzip payload %s: %v", path, err)
	}
	if err := gw.Close(); err != nil {
		_ = f.Close()
		t.Fatalf("close gzip writer %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close gzip file %s: %v", path, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, perm)
	}
}

func makeJSONLLine(t *testing.T, rec map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal log record: %v", err)
	}
	return string(raw) + "\n"
}

func TestLogsOfflineRotationGzipFiltersAndPagination(t *testing.T) {
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", "http://127.0.0.1:1")

	// 1. Missing logs directory returns clean empty entries list with exit 0.
	emptyOut, emptyErr, err := runCLI([]string{"logs"}, nil)
	if err != nil || emptyErr != "" {
		t.Fatalf("ello logs on empty dir failed: err=%v stderr=%q out=%s", err, emptyErr, emptyOut)
	}
	var emptyResp struct {
		OK           bool             `json:"ok"`
		FilesScanned int              `json:"files_scanned"`
		TotalMatched int              `json:"total_matched"`
		HasMore      bool             `json:"has_more"`
		Entries      []map[string]any `json:"entries"`
	}
	if uErr := json.Unmarshal([]byte(emptyOut), &emptyResp); uErr != nil || !emptyResp.OK || emptyResp.FilesScanned != 0 || emptyResp.Entries == nil || len(emptyResp.Entries) != 0 {
		t.Fatalf("unexpected empty logs response: %+v err=%v raw=%s", emptyResp, uErr, emptyOut)
	}

	// 2. Populate rotated .jsonl.gz, uncompressed rotated .jsonl, active ello-server.jsonl,
	//    and dedicated ello-error.jsonl under ELLO_LOG_DIR.
	logDir := filepath.Join(tmp, "custom-logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir logDir: %v", err)
	}
	t.Setenv("ELLO_LOG_DIR", logDir)

	now := time.Now().UTC()
	tsOld := now.Add(-3 * time.Hour).Format(time.RFC3339Nano)
	tsMid := now.Add(-10 * time.Minute).Format(time.RFC3339Nano)
	tsRecent := now.Add(-2 * time.Minute).Format(time.RFC3339Nano)
	tsNewest := now.Add(-30 * time.Second).Format(time.RFC3339Nano)

	gzContent := makeJSONLLine(t, map[string]any{
		"ts":         tsOld,
		"level":      "debug",
		"msg":        "archived debug line",
		"trace_id":   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"request_id": "req_old",
		"run_id":     "run_1",
		"session_id": "sess_1",
		"event":      "boot.init",
	}) + makeJSONLLine(t, map[string]any{
		"ts":         tsMid,
		"level":      "info",
		"msg":        "archived info line",
		"trace_id":   "4bf92f3577b34da6a3ce929d0e0e4736",
		"request_id": "req_mid",
		"run_id":     "run_2",
		"session_id": "sess_2",
		"event":      "http.request",
	})
	writeGzipFile(t, filepath.Join(logDir, "ello-server-2026-12-26T01-00-00.000.jsonl.gz"), []byte(gzContent), 0o600)

	uncompressedBackup := makeJSONLLine(t, map[string]any{
		"ts":         tsRecent,
		"level":      "warn",
		"msg":        "rotated warn line",
		"trace_id":   "4bf92f3577b34da6a3ce929d0e0e4736",
		"request_id": "req_recent",
		"run_id":     "run_2",
		"session_id": "sess_2",
		"event":      "http.slow",
	})
	if err := os.WriteFile(filepath.Join(logDir, "ello-server-2026-12-26T02-00-00.000.jsonl"), []byte(uncompressedBackup), 0o600); err != nil {
		t.Fatalf("write rotated jsonl: %v", err)
	}

	activeServer := makeJSONLLine(t, map[string]any{
		"ts":         tsNewest,
		"level":      "error",
		"msg":        "active server error",
		"trace_id":   "4bf92f3577b34da6a3ce929d0e0e4736",
		"request_id": "req_newest",
		"run_id":     "run_3",
		"session_id": "sess_2",
		"event":      "http.error",
		"code":       "common.internal_error",
	}) + "{truncated-crash-line\n"
	if err := os.WriteFile(filepath.Join(logDir, "ello-server.jsonl"), []byte(activeServer), 0o600); err != nil {
		t.Fatalf("write active server jsonl: %v", err)
	}

	activeError := makeJSONLLine(t, map[string]any{
		"ts":         tsNewest,
		"level":      "error",
		"msg":        "dedicated error record",
		"trace_id":   "4bf92f3577b34da6a3ce929d0e0e4736",
		"request_id": "req_newest",
		"run_id":     "run_3",
		"session_id": "sess_2",
		"event":      "http.error",
	})
	if err := os.WriteFile(filepath.Join(logDir, "ello-error.jsonl"), []byte(activeError), 0o600); err != nil {
		t.Fatalf("write error jsonl: %v", err)
	}

	// 3. Query across all rotated + active files with --trace alias (case-insensitive) and verify chronological order + corrupt_lines count.
	out, stderr, err := runCLI([]string{"logs", "--trace", "4BF92F3577B34DA6A3CE929D0E0E4736"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("ello logs --trace failed: err=%v stderr=%q out=%s", err, stderr, out)
	}
	var traceResp struct {
		OK           bool             `json:"ok"`
		FilesScanned int              `json:"files_scanned"`
		TotalMatched int              `json:"total_matched"`
		CorruptLines int              `json:"corrupt_lines"`
		Entries      []map[string]any `json:"entries"`
	}
	if uErr := json.Unmarshal([]byte(out), &traceResp); uErr != nil || !traceResp.OK || traceResp.FilesScanned != 3 || traceResp.TotalMatched != 3 || traceResp.CorruptLines != 1 || len(traceResp.Entries) != 3 {
		t.Fatalf("unexpected trace logs response: %+v err=%v raw=%s", traceResp, uErr, out)
	}
	if traceResp.Entries[0]["msg"] != "archived info line" || traceResp.Entries[1]["msg"] != "rotated warn line" || traceResp.Entries[2]["msg"] != "active server error" {
		t.Fatalf("expected chronological entries across gz -> rotated -> active, got %+v", traceResp.Entries)
	}

	// 4. Filter flags: --errors, --request, --run, --session, --level, --event, --since duration & RFC3339, --fields.
	errLogOut, _, err := runCLI([]string{"logs", "--errors", "--request", "req_newest", "--run", "run_3", "--session", "sess_2", "--event", "http.error", "--fields", "level,msg,trace_id"}, nil)
	if err != nil || !strings.Contains(errLogOut, `"dedicated error record"`) || strings.Contains(errLogOut, `"request_id"`) {
		t.Fatalf("ello logs --errors + filters + --fields mismatch: err=%v out=%s", err, errLogOut)
	}

	warnOut, _, err := runCLI([]string{"logs", "--level", "warn", "--since", "30m"}, nil)
	if err != nil || strings.Contains(warnOut, "archived info line") || !strings.Contains(warnOut, "rotated warn line") || !strings.Contains(warnOut, "active server error") {
		t.Fatalf("ello logs --level warn --since 30m mismatch: err=%v out=%s", err, warnOut)
	}

	sinceTS := now.Add(-5 * time.Minute).Format(time.RFC3339)
	sinceOut, _, err := runCLI([]string{"logs", "--since", sinceTS}, nil)
	if err != nil || strings.Contains(sinceOut, "archived info line") || !strings.Contains(sinceOut, "rotated warn line") {
		t.Fatalf("ello logs --since RFC3339 mismatch: err=%v out=%s", err, sinceOut)
	}

	// 5. Validation errors for conflicting --trace/--trace-id, bad --level, bad --since.
	for _, argv := range [][]string{
		{"logs", "--trace-id", "aaa", "--trace", "bbb"},
		{"logs", "--level", "verbose"},
		{"logs", "--since", "not-a-duration"},
		{"logs", "--tail", "0"},
		{"logs", "--cursor", "-1"},
	} {
		_, errOut, runErr := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, runErr, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
			t.Fatalf("%v: expected common.validation_error, got %+v", argv, prob)
		}
	}
}

func TestLogs16KiBTruncationPaginationAndSecurityBoundaries(t *testing.T) {
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	logDir := filepath.Join(tmp, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}

	// Write 60 bulky entries totaling ~30 KiB so default --tail 50 exceeds 16 KiB.
	now := time.Now().UTC()
	var sb strings.Builder
	for i := range 60 {
		sb.WriteString(makeJSONLLine(t, map[string]any{
			"ts":       now.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			"level":    "info",
			"seq":      i,
			"msg":      fmt.Sprintf("entry-%02d-%s", i, strings.Repeat("x", 450)),
			"event":    "bulk.test",
			"run_id":   "run_bulk",
			"trace_id": "11111111111111111111111111111111",
		}))
	}
	if err := os.WriteFile(filepath.Join(logDir, "ello-server.jsonl"), []byte(sb.String()), 0o600); err != nil {
		t.Fatalf("write bulk log: %v", err)
	}

	page1Out, page1Err, err := runCLI([]string{"logs", "--tail", "50"}, nil)
	if err != nil || page1Err != "" {
		t.Fatalf("logs page 1 failed: err=%v stderr=%q", err, page1Err)
	}
	if len(page1Out) > output.MaxOutputBytes {
		t.Fatalf("page 1 exceeded 16 KiB limit: %d bytes", len(page1Out))
	}
	var p1 struct {
		OK            bool             `json:"ok"`
		Truncated     bool             `json:"truncated"`
		HasMore       bool             `json:"has_more"`
		NextCursor    string           `json:"next_cursor"`
		NextCommand   string           `json:"next_command"`
		TotalMatched  int              `json:"total_matched"`
		ReturnedItems int              `json:"returned_items"`
		Entries       []map[string]any `json:"entries"`
	}
	if uErr := json.Unmarshal([]byte(page1Out), &p1); uErr != nil || !p1.OK || !p1.Truncated || !p1.HasMore || p1.NextCursor == "" || p1.TotalMatched != 60 || p1.ReturnedItems != len(p1.Entries) || p1.ReturnedItems == 0 {
		t.Fatalf("unexpected page 1 metadata: %+v err=%v", p1, uErr)
	}
	// Newest entry in page 1 MUST be seq 59 (tail semantics).
	lastSeq, _ := p1.Entries[len(p1.Entries)-1]["seq"].(float64)
	firstSeqP1, _ := p1.Entries[0]["seq"].(float64)
	if int(lastSeq) != 59 {
		t.Fatalf("expected newest entry seq=59 in page 1, got %v", lastSeq)
	}

	// Resume page 2 using next_cursor and verify zero gaps and zero overlaps.
	page2Out, page2Err, err := runCLI([]string{"logs", "--tail", "50", "--cursor", p1.NextCursor}, nil)
	if err != nil || page2Err != "" {
		t.Fatalf("logs page 2 failed: err=%v stderr=%q", err, page2Err)
	}
	if len(page2Out) > output.MaxOutputBytes {
		t.Fatalf("page 2 exceeded 16 KiB limit: %d bytes", len(page2Out))
	}
	var p2 struct {
		Entries []map[string]any `json:"entries"`
	}
	if uErr := json.Unmarshal([]byte(page2Out), &p2); uErr != nil || len(p2.Entries) == 0 {
		t.Fatalf("decode page 2: %v (%s)", uErr, page2Out)
	}
	lastSeqP2, _ := p2.Entries[len(p2.Entries)-1]["seq"].(float64)
	if int(lastSeqP2) != int(firstSeqP1)-1 {
		t.Fatalf("expected page 2 newest seq=%d (contiguous before page 1 oldest %d), got %d", int(firstSeqP1)-1, int(firstSeqP1), int(lastSeqP2))
	}

	// Agent Run Fail-Closed isolation: MUST reject with auth.host_token_required (exit 3) without reading logs.
	t.Setenv("ELLO_RUN_TOKEN", "ert_scoped_logs_block")
	_, agentErrOut, agentErr := runCLI([]string{"logs"}, nil)
	var exitErr *ExitError
	if !errors.As(agentErr, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit 3 in Agent Run for ello logs, got err=%v stderr=%q", agentErr, agentErrOut)
	}
	if prob := decodeProblemDetail(t, agentErrOut); prob.Code != output.CodeAuthHostTokenRequired {
		t.Fatalf("expected auth.host_token_required, got %+v", prob)
	}
	t.Setenv("ELLO_RUN_TOKEN", "")

	// Traversal ELLO_LOG_DIR rejected with exit 2.
	t.Setenv("ELLO_LOG_DIR", tmp+string(filepath.Separator)+".."+string(filepath.Separator)+"escape")
	_, travErrOut, travErr := runCLI([]string{"logs"}, nil)
	exitErr = nil
	if !errors.As(travErr, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit 2 for traversal ELLO_LOG_DIR, got err=%v stderr=%q", travErr, travErrOut)
	}

	// Symlink log file inside logs/ rejected fail-closed on Unix.
	if runtime.GOOS != "windows" {
		symDir := filepath.Join(tmp, "sym-logs")
		if err := os.MkdirAll(symDir, 0o700); err != nil {
			t.Fatalf("mkdir symDir: %v", err)
		}
		secretFile := filepath.Join(tmp, "outside.txt")
		_ = os.WriteFile(secretFile, []byte(`{"ts":"2026-12-26T00:00:00Z","level":"info","msg":"secret"}`+"\n"), 0o600)
		if symErr := os.Symlink(secretFile, filepath.Join(symDir, "ello-server.jsonl")); symErr == nil {
			t.Setenv("ELLO_LOG_DIR", symDir)
			_, symErrOut, runErr := runCLI([]string{"logs"}, nil)
			exitErr = nil
			if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitValidation {
				t.Fatalf("expected exit 2 for symlink log file, got err=%v stderr=%q", runErr, symErrOut)
			}
		}
	}
}

func TestDoctorLogHealthFreshWarnPanicOTLPAndSecurity(t *testing.T) {
	// 1. Fresh directory without logs/ must NOT fail doctor.
	freshTmp := t.TempDir()
	clearAllElloEnv(t, freshTmp)
	t.Setenv("ELLO_LOG_DIR", "")
	t.Setenv("ELLO_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("ELLO_OTLP_BEARER_TOKEN", "")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	out, errOut, err := runCLI([]string{"doctor", "--data-dir", freshTmp}, nil)
	if err != nil {
		t.Fatalf("doctor on fresh dir failed: err=%v stderr=%q out=%s", err, errOut, out)
	}
	var freshDoc system.DoctorReport
	if uErr := json.Unmarshal([]byte(out), &freshDoc); uErr != nil {
		t.Fatalf("decode doctor report: %v (%s)", uErr, out)
	}
	if !freshDoc.OK || freshDoc.LogHealth.Status != "ok" || freshDoc.LogHealth.DirExists || freshDoc.LogHealth.TotalBytes != 0 || freshDoc.LogHealth.OTLP.Configured {
		t.Fatalf("unexpected fresh log_health: %+v", freshDoc.LogHealth)
	}
	foundCheck := false
	for _, c := range freshDoc.Checks {
		if c.Name == "log_health" {
			foundCheck = true
			if !c.OK || c.Status != "ok" {
				t.Fatalf("unexpected fresh log_health check: %+v", c)
			}
		}
	}
	if !foundCheck {
		t.Fatalf("doctor report missing log_health check: %+v", freshDoc.Checks)
	}

	// 2. Populated logs with OTLP env, recent errors + panic, and permissive mode on Unix -> status=warn + hint + zero secret leak.
	logDir := filepath.Join(freshTmp, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	now := time.Now().UTC()
	serverData := makeJSONLLine(t, map[string]any{
		"ts":    now.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		"level": "info",
		"msg":   "healthy server event",
	})
	errorData := makeJSONLLine(t, map[string]any{
		"ts":    now.Add(-20 * time.Minute).Format(time.RFC3339Nano),
		"level": "error",
		"msg":   "stale error outside 10m window",
	}) + makeJSONLLine(t, map[string]any{
		"ts":    now.Add(-2 * time.Minute).Format(time.RFC3339Nano),
		"level": "error",
		"msg":   "recent error inside 10m window",
	}) + makeJSONLLine(t, map[string]any{
		"ts":     now.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		"level":  "error",
		"reason": "panic_recovered",
		"msg":    "http request failed",
	})
	serverLogPath := filepath.Join(logDir, "ello-server.jsonl")
	errorLogPath := filepath.Join(logDir, "ello-error.jsonl")
	if err := os.WriteFile(serverLogPath, []byte(serverData), 0o600); err != nil {
		t.Fatalf("write server log: %v", err)
	}
	if err := os.WriteFile(errorLogPath, []byte(errorData), 0o600); err != nil {
		t.Fatalf("write error log: %v", err)
	}
	if runtime.GOOS != "windows" {
		// Deliberately widen server log permission to 0644 to test permission warning.
		if err := os.Chmod(serverLogPath, 0o644); err != nil {
			t.Fatalf("chmod server log: %v", err)
		}
	}

	const otlpSecret = "super-secret-otlp-bearer-999"
	t.Setenv("ELLO_OTLP_LOGS_ENDPOINT", "https://collector.example:8451/v1/logs")
	t.Setenv("ELLO_OTLP_BEARER_TOKEN", otlpSecret)

	out, errOut, err = runCLI([]string{"doctor", "--data-dir", freshTmp}, nil)
	if err != nil {
		t.Fatalf("doctor with log warnings should still succeed cleanly: err=%v stderr=%q out=%s", err, errOut, out)
	}
	if strings.Contains(out, otlpSecret) {
		t.Fatalf("SECURITY VIOLATION: doctor leaked OTLP bearer token in stdout: %s", out)
	}
	var warnDoc system.DoctorReport
	if uErr := json.Unmarshal([]byte(out), &warnDoc); uErr != nil {
		t.Fatalf("decode warn doctor report: %v (%s)", uErr, out)
	}
	lh := warnDoc.LogHealth
	if lh.Status != "warn" || !lh.DirExists || lh.FileCount != 2 || lh.TotalBytes != int64(len(serverData)+len(errorData)) {
		t.Fatalf("unexpected log_health summary: %+v", lh)
	}
	if !lh.ServerLog.Exists || !lh.ErrorLog.Exists {
		t.Fatalf("expected both server_log and error_log to exist: %+v", lh)
	}
	if lh.RecentErrors10m != 2 || lh.RecentPanics10m != 1 {
		t.Fatalf("expected recent_errors_10m=2 recent_panics_10m=1, got errors=%d panics=%d", lh.RecentErrors10m, lh.RecentPanics10m)
	}
	if !lh.OTLP.Configured || lh.OTLP.Status != "ready" || lh.OTLP.EndpointEnv != "ELLO_OTLP_LOGS_ENDPOINT" || !lh.OTLP.AuthConfigured {
		t.Fatalf("unexpected OTLP readiness: %+v", lh.OTLP)
	}
	if lh.Hint == "" || len(lh.Warnings) == 0 {
		t.Fatalf("expected explicit warnings and hint on panic/permissive logs: %+v", lh)
	}
	if runtime.GOOS != "windows" && lh.ServerLog.ModeOK {
		t.Fatalf("expected server_log.mode_ok=false for 0644 on Unix, got %+v", lh.ServerLog)
	}

	// 3. Agent Run skips host log inspection cleanly.
	t.Setenv("ELLO_RUN_TOKEN", "ert_doc_check")
	t.Setenv("ELLO_URL", "http://127.0.0.1:18421")
	agentOut, _, agentErr := runCLI([]string{"doctor", "--data-dir", freshTmp}, nil)
	if agentErr != nil {
		t.Fatalf("doctor in Agent Run failed: err=%v out=%s", agentErr, agentOut)
	}
	var agentDoc system.DoctorReport
	if uErr := json.Unmarshal([]byte(agentOut), &agentDoc); uErr != nil || agentDoc.LogHealth.Status != "skipped" {
		t.Fatalf("expected log_health.status=skipped in Agent Run, got %+v err=%v", agentDoc.LogHealth, uErr)
	}

	// 3b. Explicit --token ert_* without Agent Run env vars must also skip host
	// log metadata scanning to match ello logs host-restricted boundaries.
	t.Setenv("ELLO_RUN_TOKEN", "")
	t.Setenv("ELLO_URL", "")
	ertOut, _, ertErr := runCLI([]string{"doctor", "--data-dir", freshTmp, "--token", "ert_explicit_scoped_token"}, nil)
	var ertExitErr *ExitError
	if !errors.As(ertErr, &ertExitErr) || ertExitErr.Code != output.ExitRuntime {
		t.Fatalf("expected doctor exit 1 for explicit ert_* host token, got err=%v out=%s", ertErr, ertOut)
	}
	var ertDoc system.DoctorReport
	if uErr := json.Unmarshal([]byte(ertOut), &ertDoc); uErr != nil {
		t.Fatalf("decode explicit ert_* doctor report: %v (%s)", uErr, ertOut)
	}
	if ertDoc.LogHealth.Status != "skipped" || ertDoc.LogHealth.LogDir != "" || ertDoc.LogHealth.DirExists || ertDoc.LogHealth.TotalBytes != 0 {
		t.Fatalf("expected log_health skipped with zero host metadata for explicit --token ert_*, got %+v", ertDoc.LogHealth)
	}

	// 4. Symlink ELLO_LOG_DIR causes doctor log_health to fail closed (exit 1).
	if runtime.GOOS != "windows" {
		t.Setenv("ELLO_RUN_TOKEN", "")
		symLink := filepath.Join(freshTmp, "sym-log-dir")
		if symErr := os.Symlink(logDir, symLink); symErr == nil {
			t.Setenv("ELLO_LOG_DIR", symLink)
			symOut, _, symRunErr := runCLI([]string{"doctor", "--data-dir", freshTmp}, nil)
			var exitErr *ExitError
			if !errors.As(symRunErr, &exitErr) || exitErr.Code != output.ExitRuntime {
				t.Fatalf("expected doctor exit 1 on symlink ELLO_LOG_DIR, got err=%v out=%s", symRunErr, symOut)
			}
			var symDoc system.DoctorReport
			if uErr := json.Unmarshal([]byte(symOut), &symDoc); uErr != nil || symDoc.OK || symDoc.LogHealth.Status != "fail" {
				t.Fatalf("expected doctor ok=false and log_health.status=fail, got %+v err=%v", symDoc, uErr)
			}
		}
	}
}

func TestLogsLimitFlagAliasAndConflictValidation(t *testing.T) {
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	logDir := filepath.Join(tmp, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	now := time.Now().UTC()
	var sb strings.Builder
	for i := range 5 {
		sb.WriteString(makeJSONLLine(t, map[string]any{
			"ts":    now.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			"level": "info",
			"msg":   fmt.Sprintf("line-%d", i),
		}))
	}
	if err := os.WriteFile(filepath.Join(logDir, "ello-server.jsonl"), []byte(sb.String()), 0o600); err != nil {
		t.Fatalf("write server jsonl: %v", err)
	}

	limitOut, limitErr, err := runCLI([]string{"logs", "--limit", "2"}, nil)
	if err != nil || limitErr != "" {
		t.Fatalf("logs --limit 2 failed: err=%v stderr=%q", err, limitErr)
	}
	tailOut, tailErr, err := runCLI([]string{"logs", "--tail", "2"}, nil)
	if err != nil || tailErr != "" {
		t.Fatalf("logs --tail 2 failed: err=%v stderr=%q", err, tailErr)
	}
	if limitOut != tailOut {
		t.Fatalf("--limit 2 and --tail 2 outputs differ:\nlimit=%s\ntail=%s", limitOut, tailOut)
	}
	var resp struct {
		Entries     []map[string]any `json:"entries"`
		HasMore     bool             `json:"has_more"`
		NextCommand string           `json:"next_command"`
	}
	if err := json.Unmarshal([]byte(limitOut), &resp); err != nil {
		t.Fatalf("unmarshal logs response: %v (%s)", err, limitOut)
	}
	if len(resp.Entries) != 2 || !resp.HasMore || !strings.Contains(resp.NextCommand, "--limit 2") {
		t.Fatalf("unexpected --limit 2 response: %+v", resp)
	}

	// Same value on both --limit and --tail succeeds; differing values or out-of-range fail with exit 2.
	if _, _, err := runCLI([]string{"logs", "--limit", "2", "--tail", "2"}, nil); err != nil {
		t.Fatalf("matching --limit and --tail should succeed: %v", err)
	}
	for _, argv := range [][]string{
		{"logs", "--limit", "2", "--tail", "3"},
		{"logs", "--limit", "0"},
		{"logs", "--limit", "1001"},
	} {
		_, errOut, runErr := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, runErr, errOut)
		}
	}
}
