package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/spf13/cobra"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	telemetrySchemaVersion = "telemetry.export.v1"
	maxScoreAuditLineBytes = 1024 * 1024
)

type telemetryExportOptions struct {
	format, output, since, until string
}

type telemetryUsage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type telemetryRunRecord struct {
	RecordType         string         `json:"record_type"`
	ID                 string         `json:"id"`
	SessionID          string         `json:"session_id"`
	BotID              string         `json:"bot_id"`
	HarnessID          string         `json:"harness_id"`
	Status             string         `json:"status"`
	TriggerKind        string         `json:"trigger_kind"`
	TraceID            string         `json:"trace_id,omitempty"`
	SwarmID            string         `json:"swarm_id,omitempty"`
	Usage              telemetryUsage `json:"usage"`
	CostUSDEst         float64        `json:"cost_usd_est"`
	CacheSavingsUSDEst float64        `json:"cache_savings_usd_est"`
	ErrorCode          string         `json:"error_code,omitempty"`
	ErrorMessage       string         `json:"error_message,omitempty"`
	CreatedAt          string         `json:"created_at"`
}

type telemetryScoreRecord struct {
	RecordType string `json:"record_type"`
	ScoreID    string `json:"score_id"`
	RunID      string `json:"run_id,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	TraceID    string `json:"trace_id,omitempty"`
	Name       string `json:"name"`
	Value      string `json:"value"`
	DataType   string `json:"data_type"`
	Source     string `json:"source"`
	Comment    string `json:"comment,omitempty"`
	RecordedAt string `json:"recorded_at"`
}

type telemetryExportSummary struct {
	RunCount                int     `json:"run_count"`
	ScoreCount              int     `json:"score_count"`
	TotalInputTokens        int64   `json:"total_input_tokens"`
	TotalOutputTokens       int64   `json:"total_output_tokens"`
	TotalTokens             int64   `json:"total_tokens"`
	TotalCostUSDEst         float64 `json:"total_cost_usd_est"`
	TotalCacheSavingsUSDEst float64 `json:"total_cache_savings_usd_est"`
}

type telemetryExportBundle struct {
	OK            bool                   `json:"ok"`
	SchemaVersion string                 `json:"schema_version"`
	ExportedAt    string                 `json:"exported_at"`
	DatabasePath  string                 `json:"database_path"`
	Since         string                 `json:"since,omitempty"`
	Until         string                 `json:"until,omitempty"`
	Summary       telemetryExportSummary `json:"summary"`
	Runs          []telemetryRunRecord   `json:"runs"`
	Scores        []telemetryScoreRecord `json:"scores"`
}

type timeWindow struct{ since, until *time.Time }

func (w timeWindow) matches(raw string) bool {
	if w.since == nil && w.until == nil {
		return true
	}
	ts, err := dal.ParseISO(strings.TrimSpace(raw))
	return err == nil && (w.since == nil || !ts.Before(*w.since)) && (w.until == nil || !ts.After(*w.until))
}

func newTelemetryCmd(gopts *globalCLIOptions, stdout io.Writer) *cobra.Command {
	telCmd := &cobra.Command{Use: "telemetry", Short: "Direct read-only SQLite telemetry export commands"}
	topts := &telemetryExportOptions{format: "json"}
	exportCmd := &cobra.Command{
		Use:   "export",
		Short: "Export redacted Run, Usage, Cost, and Score telemetry from local SQLite",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTelemetryExport(cmd.Context(), cmd, gopts, topts, stdout)
		},
	}
	exportCmd.Flags().StringVar(&topts.format, "format", "json", "Export format: json|jsonl|csv")
	exportCmd.Flags().StringVar(&topts.output, "output", "-", "Output file path, or '-' for stdout")
	exportCmd.Flags().StringVar(&topts.since, "since", "", "Include records at or after RFC3339 or YYYY-MM-DD")
	exportCmd.Flags().StringVar(&topts.until, "until", "", "Include records at or before RFC3339 or YYYY-MM-DD")
	telCmd.AddCommand(exportCmd)
	return telCmd
}

func runTelemetryExport(ctx context.Context, cmd *cobra.Command, gopts *globalCLIOptions, topts *telemetryExportOptions, stdout io.Writer) error {
	format := strings.ToLower(strings.TrimSpace(topts.format))
	if format != "json" && format != "jsonl" && format != "csv" {
		return fmt.Errorf("unsupported telemetry export --format %q (expected json, jsonl, or csv)", topts.format)
	}
	window, err := parseTelemetryWindow(topts.since, topts.until)
	if err != nil {
		return err
	}
	cfg, err := loadCLIConfig(cmd, gopts)
	if err != nil {
		return err
	}
	dataDir, _, _ := ResolvePaths(Options{Config: cfg, DataDir: gopts.dataDir})
	bundle, err := collectTelemetryBundle(ctx, cfg.Database.Path, dataDir, window, topts.since, topts.until)
	if err != nil {
		return err
	}
	encoded, err := encodeTelemetryBundle(bundle, format)
	if err != nil {
		return err
	}
	return writeTelemetryOutput(topts.output, encoded, stdout)
}

func parseTelemetryWindow(sinceRaw, untilRaw string) (timeWindow, error) {
	var w timeWindow
	for _, s := range []struct {
		flag, raw string
		eod       bool
		dst       **time.Time
	}{{"--since", strings.TrimSpace(sinceRaw), false, &w.since}, {"--until", strings.TrimSpace(untilRaw), true, &w.until}} {
		if s.raw == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, s.raw); err == nil {
			u := t.UTC()
			*s.dst = &u
			continue
		}
		d, err := time.Parse("2006-01-02", s.raw)
		if err != nil {
			return timeWindow{}, fmt.Errorf("invalid %s %q: expected RFC3339 timestamp or YYYY-MM-DD date", s.flag, s.raw)
		}
		u := d.UTC()
		if s.eod {
			u = u.Add(24*time.Hour - time.Nanosecond)
		}
		*s.dst = &u
	}
	if w.since != nil && w.until != nil && w.since.After(*w.until) {
		return timeWindow{}, errors.New("--since must not be after --until")
	}
	return w, nil
}

func collectTelemetryBundle(ctx context.Context, dbPath, dataDir string, window timeWindow, sinceRaw, untilRaw string) (*telemetryExportBundle, error) {
	redactor := eventbus.NewSecretRedactor()
	bundle := &telemetryExportBundle{
		OK: true, SchemaVersion: telemetrySchemaVersion, ExportedAt: dal.FormatISO(time.Now().UTC()),
		DatabasePath: dbPath, Since: strings.TrimSpace(sinceRaw), Until: strings.TrimSpace(untilRaw),
		Runs: make([]telemetryRunRecord, 0), Scores: make([]telemetryScoreRecord, 0),
	}
	if err := readTelemetrySQLite(ctx, dbPath, window, redactor, bundle); err != nil {
		return nil, err
	}
	if err := readLocalScoreAudit(filepath.Join(dataDir, "observability", "run_scores.jsonl"), window, redactor, bundle); err != nil {
		return nil, err
	}
	bundle.Summary = telemetryExportSummary{RunCount: len(bundle.Runs), ScoreCount: len(bundle.Scores)}
	for _, r := range bundle.Runs {
		bundle.Summary.TotalInputTokens += r.Usage.InputTokens
		bundle.Summary.TotalOutputTokens += r.Usage.OutputTokens
		bundle.Summary.TotalTokens += r.Usage.TotalTokens
		bundle.Summary.TotalCostUSDEst += r.CostUSDEst
		bundle.Summary.TotalCacheSavingsUSDEst += r.CacheSavingsUSDEst
	}
	return bundle, nil
}

func statSafeExistingRegularFile(path string) (os.FileInfo, bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("stat %q: %w", path, err)
	}
	if err := assertSafeTokenRegularFile(path, fi); err != nil {
		return nil, false, err
	}
	return fi, true, nil
}

func readTelemetrySQLite(ctx context.Context, dbPath string, window timeWindow, redactor *eventbus.SecretRedactor, bundle *telemetryExportBundle) error {
	if dbPath == "" || dbPath == ":memory:" {
		return nil
	}
	fi, exists, err := statSafeExistingRegularFile(dbPath)
	if err != nil || !exists || fi.Size() == 0 {
		return err
	}
	params := url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "busy_timeout(5000)"}}
	escaped := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(dbPath))
	db, err := gorm.Open(gormlite.Open("file:"+escaped+"?"+params.Encode()), &gorm.Config{
		TranslateError: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return fmt.Errorf("open read-only sqlite %q: %w", dbPath, err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("unwrap read-only sqlite handle: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer func() { _ = sqlDB.Close() }()

	if err := queryTelemetryRuns(ctx, db, window, redactor, bundle); err != nil {
		return err
	}
	return queryReceiptScores(ctx, db, window, redactor, bundle)
}

func tableExists(ctx context.Context, db *gorm.DB, name string) bool {
	var count int64
	return db.WithContext(ctx).Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&count).Error == nil && count > 0
}

func queryTelemetryRuns(ctx context.Context, db *gorm.DB, window timeWindow, redactor *eventbus.SecretRedactor, bundle *telemetryExportBundle) error {
	if !tableExists(ctx, db, "runs") {
		return nil
	}
	var rows []model.Run
	if err := db.WithContext(ctx).Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return fmt.Errorf("query runs telemetry: %w", err)
	}
	for _, row := range rows {
		if !window.matches(row.CreatedAt) {
			continue
		}
		bundle.Runs = append(bundle.Runs, telemetryRunRecord{
			RecordType: "run", ID: row.ID, SessionID: row.SessionID, BotID: row.BotID,
			HarnessID: row.HarnessID, Status: row.Status, TriggerKind: row.TriggerKind,
			TraceID: redactOptional(redactor, row.TraceID), SwarmID: redactOptional(redactor, row.SwarmID),
			Usage: parseTelemetryUsage(row.UsageJSON), CostUSDEst: row.CostUSDEst,
			CacheSavingsUSDEst: row.CacheSavingsUSDEst, ErrorCode: redactOptional(redactor, row.ErrorCode),
			ErrorMessage: redactOptional(redactor, row.ErrorMessage), CreatedAt: row.CreatedAt,
		})
	}
	return nil
}

func queryReceiptScores(ctx context.Context, db *gorm.DB, window timeWindow, redactor *eventbus.SecretRedactor, bundle *telemetryExportBundle) error {
	if !tableExists(ctx, db, "verification_receipts") {
		return nil
	}
	var rows []model.VerificationReceipt
	if err := db.WithContext(ctx).Order("verified_at ASC, id ASC").Find(&rows).Error; err != nil {
		return fmt.Errorf("query verification receipt scores: %w", err)
	}
	for _, row := range rows {
		if !window.matches(row.VerifiedAt) {
			continue
		}
		val := fmt.Sprintf("exit_code=%d", row.ExitCode)
		if row.ReviewVerdict != nil && strings.TrimSpace(*row.ReviewVerdict) != "" {
			val = redactor.RedactText(*row.ReviewVerdict)
		}
		bundle.Scores = append(bundle.Scores, telemetryScoreRecord{
			RecordType: "score", ScoreID: row.ID, TaskID: row.TaskID, Name: "verification_receipt",
			Value: val, DataType: "CATEGORICAL", Source: "verifier",
			Comment: redactOptional(redactor, row.ReviewNotes), RecordedAt: row.VerifiedAt,
		})
	}
	return nil
}

type rawScoreAuditLine struct {
	ScoreID    string  `json:"score_id"`
	RunID      string  `json:"run_id"`
	TraceID    string  `json:"trace_id"`
	Name       string  `json:"name"`
	Value      any     `json:"value"`
	DataType   string  `json:"data_type"`
	Source     string  `json:"source"`
	Comment    *string `json:"comment"`
	RecordedAt string  `json:"recorded_at"`
}

func readLocalScoreAudit(auditPath string, window timeWindow, redactor *eventbus.SecretRedactor, bundle *telemetryExportBundle) error {
	_, exists, err := statSafeExistingRegularFile(auditPath)
	if err != nil || !exists {
		return err
	}
	f, err := os.Open(auditPath)
	if err != nil {
		return fmt.Errorf("open score audit file %q: %w", auditPath, err)
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), maxScoreAuditLineBytes)
	for sc.Scan() {
		var raw rawScoreAuditLine
		if json.Unmarshal(bytes.TrimSpace(sc.Bytes()), &raw) != nil || !window.matches(raw.RecordedAt) {
			continue
		}
		bundle.Scores = append(bundle.Scores, telemetryScoreRecord{
			RecordType: "score", ScoreID: redactor.RedactText(raw.ScoreID), RunID: redactor.RedactText(raw.RunID),
			TraceID: redactor.RedactText(raw.TraceID), Name: redactor.RedactText(raw.Name),
			Value: redactor.RedactText(fmt.Sprint(raw.Value)), DataType: raw.DataType,
			Source: redactor.RedactText(raw.Source), Comment: redactOptional(redactor, raw.Comment), RecordedAt: raw.RecordedAt,
		})
	}
	return sc.Err()
}

func parseTelemetryUsage(raw *string) telemetryUsage {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return telemetryUsage{}
	}
	var p struct {
		telemetryUsage
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	}
	if json.Unmarshal([]byte(*raw), &p) != nil {
		return telemetryUsage{}
	}
	p.InputTokens = max(p.InputTokens, p.PromptTokens)
	p.OutputTokens = max(p.OutputTokens, p.CompletionTokens)
	if p.TotalTokens == 0 {
		p.TotalTokens = p.InputTokens + p.OutputTokens
	}
	return p.telemetryUsage
}

func encodeTelemetryBundle(bundle *telemetryExportBundle, format string) ([]byte, error) {
	if format == "csv" {
		return encodeTelemetryCSV(bundle)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if format == "json" {
		enc.SetIndent("", "  ")
		return encodeBuf(&buf, enc.Encode(bundle))
	}
	for _, rec := range bundle.Runs {
		if err := enc.Encode(rec); err != nil {
			return nil, err
		}
	}
	for _, rec := range bundle.Scores {
		if err := enc.Encode(rec); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func encodeBuf(buf *bytes.Buffer, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeTelemetryCSV(bundle *telemetryExportBundle) ([]byte, error) {
	var buf bytes.Buffer
	rows := make([][]string, 0, 1+len(bundle.Runs)+len(bundle.Scores))
	rows = append(rows, []string{
		"record_type", "id", "run_id", "session_id", "bot_id", "harness_id", "status",
		"input_tokens", "output_tokens", "total_tokens", "cost_usd_est", "cache_savings_usd_est",
		"score_name", "score_value", "score_source", "trace_id", "swarm_id", "error_code", "detail", "timestamp",
	})
	for _, r := range bundle.Runs {
		rows = append(rows, []string{
			r.RecordType, r.ID, r.ID, r.SessionID, r.BotID, r.HarnessID, r.Status,
			strconv.FormatInt(r.Usage.InputTokens, 10), strconv.FormatInt(r.Usage.OutputTokens, 10),
			strconv.FormatInt(r.Usage.TotalTokens, 10), strconv.FormatFloat(r.CostUSDEst, 'f', 6, 64),
			strconv.FormatFloat(r.CacheSavingsUSDEst, 'f', 6, 64), "", "", "",
			r.TraceID, r.SwarmID, r.ErrorCode, r.ErrorMessage, r.CreatedAt,
		})
	}
	for _, s := range bundle.Scores {
		rows = append(rows, []string{
			s.RecordType, s.ScoreID, s.RunID, "", "", "", "", "", "", "", "", "",
			s.Name, s.Value, s.Source, s.TraceID, "", "", s.Comment, s.RecordedAt,
		})
	}
	return encodeBuf(&buf, csv.NewWriter(&buf).WriteAll(rows))
}

func writeTelemetryOutput(outputPath string, data []byte, stdout io.Writer) error {
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" || trimmed == "-" {
		_, err := stdout.Write(data)
		return err
	}
	absPath, parent, err := prepareSafeTelemetryOutputPath(trimmed)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".telemetry-export-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary export file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit telemetry export file: %w", err)
	}
	return nil
}

func prepareSafeTelemetryOutputPath(path string) (string, string, error) {
	if strings.ContainsRune(path, '\x00') || (runtime.GOOS == "windows" && strings.HasPrefix(path, `\\`)) {
		return "", "", fmt.Errorf("invalid telemetry output path: %s", path)
	}
	if err := validateSecretFilePath(path); err != nil {
		return "", "", fmt.Errorf("invalid telemetry output path: %w", err)
	}
	for _, seg := range strings.FieldsFunc(strings.TrimPrefix(path, filepath.VolumeName(path)), func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", "", fmt.Errorf("path traversal segment '..' is forbidden in telemetry output path: %s", path)
		}
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", "", fmt.Errorf("resolve output path: %w", err)
	}
	parent := filepath.Dir(absPath)
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return "", "", fmt.Errorf("unsafe telemetry output directory: %w", err)
	}
	if fi, statErr := os.Lstat(absPath); statErr == nil {
		if err := assertNotTokenReparseOrSymlink(absPath, fi); err != nil {
			return "", "", fmt.Errorf("unsafe telemetry output file: %w", err)
		}
		if fi.IsDir() {
			return "", "", fmt.Errorf("telemetry output path is a directory: %s", path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", "", fmt.Errorf("lstat telemetry output path: %w", statErr)
	}
	return absPath, parent, os.MkdirAll(parent, 0o750)
}

func redactOptional(redactor *eventbus.SecretRedactor, ptr *string) string {
	if ptr == nil || *ptr == "" {
		return ""
	}
	return redactor.RedactText(*ptr)
}
