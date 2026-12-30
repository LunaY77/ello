package system

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

const (
	defaultServerLogPrefix   = "ello-server"
	defaultErrorLogPrefix    = "ello-error"
	defaultServerLogFile     = "ello-server.jsonl"
	defaultErrorLogFile      = "ello-error.jsonl"
	defaultLogsTail          = 50
	maxLogsTail              = 1000
	maxLogLineBytes          = 2 * 1024 * 1024
	maxGzipDecompressedBytes = 128 * 1024 * 1024
	logReadBufSize           = 64 * 1024
)

type logQueryOptions struct {
	errorsOnly bool
	traceID    string
	traceAlias string
	requestID  string
	runID      string
	sessionID  string
	level      string
	event      string
	since      string
	limit      int
	tail       int
	cursor     string
}

type logFilter struct {
	traceID   string
	requestID string
	runID     string
	sessionID string
	minLevel  int
	hasLevel  bool
	event     string
	since     *time.Time
}

type logScanResult struct {
	entries      []map[string]any
	filesScanned int
	corruptLines int
	warnings     []string
}

func newLogsCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &logQueryOptions{
		limit: defaultLogsTail,
		tail:  defaultLogsTail,
	}
	const hint = "ello logs [--errors] [--trace-id <id>] [--request <id>] [--run <id>] [--session <id>] [--level debug|info|warn|error] [--event <name>] [--since 15m|RFC3339] [--limit 50] [--cursor <offset>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Query local offline server and error JSONL logs (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runLogsCmd(cmd, rt, opts, time.Now().UTC())
		}),
	}
	cmd.Flags().BoolVar(&opts.errorsOnly, "errors", false, "Read dedicated error log stream (ello-error.jsonl and rotated archives)")
	cmd.Flags().StringVar(&opts.traceID, "trace-id", "", "Filter entries by OpenTelemetry trace_id")
	cmd.Flags().StringVar(&opts.traceAlias, "trace", "", "Alias for --trace-id")
	cmd.Flags().StringVar(&opts.requestID, "request", "", "Filter entries by request_id")
	cmd.Flags().StringVar(&opts.runID, "run", "", "Filter entries by run_id")
	cmd.Flags().StringVar(&opts.sessionID, "session", "", "Filter entries by session_id")
	cmd.Flags().StringVar(&opts.level, "level", "", "Minimum log level filter: debug|info|warn|error")
	cmd.Flags().StringVar(&opts.event, "event", "", "Filter entries by structured event name")
	cmd.Flags().StringVar(&opts.since, "since", "", "Include entries at or after relative duration (e.g. 15m, 2h) or RFC3339 timestamp")
	cmd.Flags().IntVar(&opts.limit, "limit", defaultLogsTail, "Maximum number of newest matching entries to return (1-1000)")
	cmd.Flags().IntVar(&opts.tail, "tail", defaultLogsTail, "Alias for --limit (1-1000)")
	cmd.Flags().StringVar(&opts.cursor, "cursor", "", "Offset from the newest matching entry for backward pagination")
	return cmd
}

func resolveLogsLimit(cmd *cobra.Command, opts *logQueryOptions) (int, string, error) {
	limitChanged := cmd != nil && cmd.Flags().Changed("limit")
	tailChanged := cmd != nil && cmd.Flags().Changed("tail")
	if limitChanged && tailChanged && opts.limit != opts.tail {
		return 0, "--limit", errors.New("specify either --limit or --tail, not conflicting values")
	}
	if tailChanged && !limitChanged {
		return opts.tail, "--tail", nil
	}
	return opts.limit, "--limit", nil
}

func runLogsCmd(cmd *cobra.Command, rt *clictx.Runtime, opts *logQueryOptions, now time.Time) error {
	if rt.IsHostRestricted(cmd) {
		return clictx.HostOnlyErr("ello logs")
	}

	resolvedTrace, err := clictx.ResolveStringAlias(opts.traceID, opts.traceAlias, "--trace-id", "--trace")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	resolvedLimit, limitFlagName, err := resolveLogsLimit(cmd, opts)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	if err := clictx.Check(
		clictx.NoControl("--trace-id", resolvedTrace),
		clictx.NoControl("--request", opts.requestID),
		clictx.NoControl("--run", opts.runID),
		clictx.NoControl("--session", opts.sessionID),
		clictx.NoControl("--level", opts.level),
		clictx.NoControl("--event", opts.event),
		clictx.NoControl("--since", opts.since),
		clictx.NoControl("--cursor", opts.cursor),
		clictx.IntRange(limitFlagName, resolvedLimit, 1, maxLogsTail),
	); err != nil {
		return err
	}
	effectiveOpts := *opts
	effectiveOpts.limit = resolvedLimit
	effectiveOpts.tail = resolvedLimit
	opts = &effectiveOpts

	var parsedFields []string
	if rt.Flags() != nil && strings.TrimSpace(rt.Flags().Fields) != "" {
		parsedFields, err = output.ParseFields(rt.Flags().Fields)
		if err != nil {
			return clictx.ValidationErr(err.Error())
		}
	}

	filter, err := buildLogFilter(resolvedTrace, opts, now)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	cursorOffset, err := parseLogCursor(opts.cursor)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	rawLogDir := resolveLogDir(rt.DataDir())
	absLogDir, err := clictx.AssertSafeLocalDir(rawLogDir, false)
	if err != nil {
		return clictx.ValidationErr(fmt.Sprintf("unsafe log directory %q: %v", rawLogDir, err))
	}

	streamPrefix := defaultServerLogPrefix
	if opts.errorsOnly {
		streamPrefix = defaultErrorLogPrefix
	}

	files, dirExists, err := discoverStreamLogFiles(absLogDir, streamPrefix)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	if !dirExists || len(files) == 0 {
		return rt.WriteResult(cmd, map[string]any{
			"ok":             true,
			"log_dir":        absLogDir,
			"stream":         streamPrefix,
			"files_scanned":  0,
			"total_matched":  0,
			"returned_items": 0,
			"has_more":       false,
			"truncated":      false,
			"entries":        []map[string]any{},
		})
	}

	scan := scanLogFiles(files, filter)

	totalMatched := len(scan.entries)
	end := totalMatched - cursorOffset
	if end < 0 {
		end = 0
	}
	start := end - opts.tail
	if start < 0 {
		start = 0
	}
	window := scan.entries[start:end]

	selected, truncated := packLogWindowToBudget(absLogDir, streamPrefix, scan, window, start, cursorOffset, opts, resolvedTrace, parsedFields, output.MaxOutputBytes)
	hasMore := start > 0 || truncated
	nextCursor := ""
	nextCommand := ""
	if hasMore {
		advance := len(selected)
		if advance == 0 && len(window) > 0 {
			advance = 1
		}
		nextCursor = strconv.Itoa(cursorOffset + advance)
		nextCommand = buildLogsNextCommand(opts, resolvedTrace, nextCursor)
	}

	payload := buildLogsPayload(absLogDir, streamPrefix, scan, selected, totalMatched, hasMore, truncated, nextCursor, nextCommand)
	return rt.WriteResult(cmd, payload, clictx.ResultOptions{
		NextCursor:  nextCursor,
		NextCommand: nextCommand,
	})
}

func resolveLogDir(dataDir string) string {
	if envDir := strings.TrimSpace(os.Getenv("ELLO_LOG_DIR")); envDir != "" {
		return envDir
	}
	return filepath.Join(dataDir, "logs")
}

func buildLogFilter(traceID string, opts *logQueryOptions, now time.Time) (logFilter, error) {
	f := logFilter{
		traceID:   strings.TrimSpace(traceID),
		requestID: strings.TrimSpace(opts.requestID),
		runID:     strings.TrimSpace(opts.runID),
		sessionID: strings.TrimSpace(opts.sessionID),
		event:     strings.TrimSpace(opts.event),
	}
	if lvl := strings.TrimSpace(opts.level); lvl != "" {
		rank, ok := parseFilterLogLevel(lvl)
		if !ok {
			return logFilter{}, fmt.Errorf("invalid --level %q (allowed: debug, info, warn, error)", opts.level)
		}
		f.minLevel = rank
		f.hasLevel = true
	}
	if sinceRaw := strings.TrimSpace(opts.since); sinceRaw != "" {
		cutoff, err := parseSinceCutoff(sinceRaw, now)
		if err != nil {
			return logFilter{}, err
		}
		f.since = &cutoff
	}
	return f, nil
}

func parseFilterLogLevel(raw string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return 0, true
	case "info":
		return 1, true
	case "warn":
		return 2, true
	case "error":
		return 3, true
	default:
		return 0, false
	}
}

func recordLogLevelRank(raw string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return 0, true
	case "info":
		return 1, true
	case "warn", "warning":
		return 2, true
	case "error":
		return 3, true
	case "dpanic":
		return 4, true
	case "panic":
		return 5, true
	case "fatal":
		return 6, true
	default:
		return 0, false
	}
}

func parseSinceCutoff(raw string, now time.Time) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if dur, err := time.ParseDuration(trimmed); err == nil {
		if dur <= 0 {
			return time.Time{}, fmt.Errorf("--since duration %q must be positive", raw)
		}
		return now.UTC().Add(-dur), nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts.UTC(), nil
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since %q (expected Go duration such as 15m/2h or RFC3339 timestamp)", raw)
}

func parseLogCursor(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid --cursor %q (expected non-negative integer offset)", raw)
	}
	return n, nil
}

// discoverStreamLogFiles returns chronological file paths (rotated archives
// oldest-to-newest followed by the active .jsonl file) after validating every
// matched entry against symlinks, NTFS junctions, and non-regular file types.
func discoverStreamLogFiles(absLogDir, prefix string) ([]string, bool, error) {
	fi, err := os.Lstat(absLogDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("inspect log directory %q: %w", absLogDir, err)
	}
	if err := clictx.AssertNotReparseOrSymlink(absLogDir, fi); err != nil {
		return nil, false, err
	}
	if !fi.IsDir() {
		return nil, false, fmt.Errorf("log directory path is not a directory: %s", absLogDir)
	}

	dirEntries, err := os.ReadDir(absLogDir)
	if err != nil {
		return nil, true, fmt.Errorf("read log directory %q: %w", absLogDir, err)
	}

	activeName := prefix + ".jsonl"
	backupPrefix := prefix + "-"
	var (
		backups   []string
		hasActive bool
	)
	for _, entry := range dirEntries {
		name := entry.Name()
		isActive := name == activeName
		isBackup := strings.HasPrefix(name, backupPrefix) && (strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.gz"))
		if !isActive && !isBackup {
			continue
		}
		fullPath := filepath.Join(absLogDir, name)
		stat, statErr := os.Lstat(fullPath)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			return nil, true, fmt.Errorf("inspect log file %q: %w", fullPath, statErr)
		}
		if err := clictx.AssertNotReparseOrSymlink(fullPath, stat); err != nil {
			return nil, true, fmt.Errorf("unsafe log file %q: %w", fullPath, err)
		}
		if !stat.Mode().IsRegular() {
			return nil, true, fmt.Errorf("log file is not a regular file: %s", fullPath)
		}
		if isActive {
			hasActive = true
		} else {
			backups = append(backups, fullPath)
		}
	}

	sort.Strings(backups)
	files := make([]string, 0, len(backups)+1)
	files = append(files, backups...)
	if hasActive {
		files = append(files, filepath.Join(absLogDir, activeName))
	}
	return files, true, nil
}

func scanLogFiles(files []string, filter logFilter) logScanResult {
	res := logScanResult{
		entries: make([]map[string]any, 0, 64),
	}
	for _, path := range files {
		corrupt, warn := scanSingleLogFile(path, func(rec map[string]any) {
			if matchesLogFilter(rec, filter) {
				res.entries = append(res.entries, rec)
			}
		})
		res.filesScanned++
		res.corruptLines += corrupt
		if warn != "" {
			res.warnings = append(res.warnings, warn)
		}
	}
	return res
}

// boundedGzipReader caps decompressed bytes delivered to the JSONL scanner at
// limit and probes one extra byte past limit (reading at most limit+1 bytes
// total via io.LimitReader) so exact-fit archives pass cleanly while oversized
// archives surface an explicit truncation warning instead of silent EOF.
type boundedGzipReader struct {
	limited   io.Reader
	limit     int64
	delivered int64
	truncated bool
}

func newBoundedGzipReader(r io.Reader, limit int64) *boundedGzipReader {
	return &boundedGzipReader{
		limited: io.LimitReader(r, limit+1),
		limit:   limit,
	}
}

func (b *boundedGzipReader) Read(p []byte) (int, error) {
	if b.truncated {
		return 0, io.EOF
	}
	remaining := b.limit - b.delivered
	if remaining <= 0 {
		var probe [1]byte
		n, err := io.ReadFull(b.limited, probe[:])
		if n > 0 {
			b.truncated = true
			return 0, io.EOF
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := b.limited.Read(p)
	b.delivered += int64(n)
	return n, err
}

func scanSingleLogFile(path string, onRecord func(map[string]any)) (corruptLines int, warning string) {
	return scanSingleLogFileWithGzipLimit(path, maxGzipDecompressedBytes, onRecord)
}

func scanSingleLogFileWithGzipLimit(path string, maxGzipBytes int64, onRecord func(map[string]any)) (corruptLines int, warning string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Sprintf("open %s: %v", filepath.Base(path), err)
	}
	defer func() {
		_ = f.Close()
	}()

	var (
		reader    io.Reader = f
		gzBounded *boundedGzipReader
	)
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gz, gzErr := gzip.NewReader(f)
		if gzErr != nil {
			return 0, fmt.Sprintf("open gzip archive %s: %v", filepath.Base(path), gzErr)
		}
		defer func() {
			_ = gz.Close()
		}()
		gzBounded = newBoundedGzipReader(gz, maxGzipBytes)
		reader = gzBounded
	}

	br := bufio.NewReaderSize(reader, logReadBufSize)
	for {
		line, readErr := readBoundedLogLine(br, maxLogLineBytes)
		if len(line) > 0 {
			rec, ok := decodeJSONLogLine(line)
			if !ok {
				corruptLines++
			} else if onRecord != nil {
				onRecord(rec)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return corruptLines, fmt.Sprintf("read %s: %v", filepath.Base(path), readErr)
		}
	}
	if gzBounded != nil && gzBounded.truncated {
		return corruptLines, fmt.Sprintf("gzip archive %s exceeded %d-byte decompression limit; truncated", filepath.Base(path), maxGzipBytes)
	}
	return corruptLines, ""
}

func readBoundedLogLine(br *bufio.Reader, maxBytes int) ([]byte, error) {
	var (
		buf      []byte
		overflow bool
	)
	for {
		frag, err := br.ReadSlice('\n')
		if !overflow {
			if len(buf)+len(frag) > maxBytes {
				overflow = true
				buf = nil
			} else if len(frag) > 0 {
				buf = append(buf, frag...)
			}
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if overflow {
				return []byte("{invalid-oversized-line"), io.EOF
			}
			return bytes.TrimSpace(buf), io.EOF
		}
		return nil, err
	}
	if overflow {
		return []byte("{invalid-oversized-line"), nil
	}
	return bytes.TrimSpace(buf), nil
}

func decodeJSONLogLine(line []byte) (map[string]any, bool) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var rec map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&rec); err != nil || rec == nil {
		return nil, false
	}
	return rec, true
}

func matchesLogFilter(rec map[string]any, f logFilter) bool {
	if f.hasLevel {
		rank, ok := recordLogLevelRank(clictx.MapString(rec, "level"))
		if !ok || rank < f.minLevel {
			return false
		}
	}
	if f.traceID != "" && !strings.EqualFold(clictx.MapString(rec, "trace_id"), f.traceID) {
		return false
	}
	if f.requestID != "" && clictx.MapString(rec, "request_id") != f.requestID {
		return false
	}
	if f.runID != "" && clictx.MapString(rec, "run_id") != f.runID {
		return false
	}
	if f.sessionID != "" && clictx.MapString(rec, "session_id") != f.sessionID {
		return false
	}
	if f.event != "" && clictx.MapString(rec, "event") != f.event {
		return false
	}
	if f.since != nil {
		ts, ok := parseLogRecordTime(rec)
		if !ok || ts.Before(*f.since) {
			return false
		}
	}
	return true
}

func parseLogRecordTime(rec map[string]any) (time.Time, bool) {
	raw := clictx.FirstNonEmpty(clictx.MapString(rec, "ts"), clictx.MapString(rec, "time"))
	if raw == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts.UTC(), true
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts.UTC(), true
	}
	return time.Time{}, false
}

// packLogWindowToBudget keeps the newest chronological suffix of window that
// fits inside maxBytes (after optional --fields projection) so tail pagination
// always returns the freshest matching records with an exact next_cursor.
func packLogWindowToBudget(
	logDir, stream string,
	scan logScanResult,
	window []map[string]any,
	windowStart, cursorOffset int,
	opts *logQueryOptions,
	traceID string,
	fields []string,
	maxBytes int,
) ([]map[string]any, bool) {
	if len(window) == 0 {
		return []map[string]any{}, false
	}
	totalMatched := len(scan.entries)
	fits := func(count int, truncated bool) bool {
		subset := window[len(window)-count:]
		hasMore := windowStart > 0 || truncated
		nextCur := ""
		nextCmd := ""
		if hasMore {
			nextCur = strconv.Itoa(cursorOffset + count)
			nextCmd = buildLogsNextCommand(opts, traceID, nextCur)
		}
		payload := buildLogsPayload(logDir, stream, scan, subset, totalMatched, hasMore, truncated, nextCur, nextCmd)
		candidate := any(payload)
		if len(fields) > 0 {
			projected, err := output.ProjectFields(payload, fields)
			if err == nil {
				candidate = projected
			}
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(candidate); err != nil {
			return false
		}
		return buf.Len() <= maxBytes
	}

	if fits(len(window), false) {
		return window, false
	}

	lo, hi, best := 1, len(window), 0
	for lo <= hi {
		mid := (lo + hi) / 2
		if fits(mid, true) {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best == 0 {
		// Keep the single newest entry and let output.TruncateToBudget shrink
		// any oversized field safely within 16 KiB.
		return window[len(window)-1:], true
	}
	return window[len(window)-best:], true
}

func buildLogsPayload(
	logDir, stream string,
	scan logScanResult,
	entries []map[string]any,
	totalMatched int,
	hasMore, truncated bool,
	nextCursor, nextCommand string,
) map[string]any {
	if entries == nil {
		entries = []map[string]any{}
	}
	out := map[string]any{
		"ok":             true,
		"log_dir":        logDir,
		"stream":         stream,
		"files_scanned":  scan.filesScanned,
		"total_matched":  totalMatched,
		"returned_items": len(entries),
		"has_more":       hasMore,
		"truncated":      truncated,
		"entries":        entries,
	}
	if nextCursor != "" {
		out["next_cursor"] = nextCursor
	}
	if nextCommand != "" {
		out["next_command"] = nextCommand
	}
	if scan.corruptLines > 0 {
		out["corrupt_lines"] = scan.corruptLines
	}
	if len(scan.warnings) > 0 {
		out["warnings"] = scan.warnings
	}
	return out
}

func buildLogsNextCommand(opts *logQueryOptions, traceID, nextCursor string) string {
	parts := []string{"ello logs"}
	if opts.errorsOnly {
		parts = append(parts, "--errors")
	}
	if traceID != "" {
		parts = append(parts, "--trace-id", traceID)
	}
	if req := strings.TrimSpace(opts.requestID); req != "" {
		parts = append(parts, "--request", req)
	}
	if runID := strings.TrimSpace(opts.runID); runID != "" {
		parts = append(parts, "--run", runID)
	}
	if sid := strings.TrimSpace(opts.sessionID); sid != "" {
		parts = append(parts, "--session", sid)
	}
	if lvl := strings.TrimSpace(opts.level); lvl != "" {
		parts = append(parts, "--level", lvl)
	}
	if ev := strings.TrimSpace(opts.event); ev != "" {
		parts = append(parts, "--event", ev)
	}
	if since := strings.TrimSpace(opts.since); since != "" {
		parts = append(parts, "--since", since)
	}
	parts = append(parts, "--limit", strconv.Itoa(opts.limit), "--cursor", nextCursor)
	return strings.Join(parts, " ")
}
