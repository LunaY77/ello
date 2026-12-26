package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap/zapcore"
)

func readJSONLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return parseJSONLines(t, raw)
}

func parseJSONLines(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	out := make([]map[string]any, 0, len(lines))
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal line %d (%q): %v", i+1, line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestDualFileTeeSplitAndPermissions(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	logDir := filepath.Join(tmp, "logs")

	// Pre-create permissive directory and file on Unix to verify tightening.
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir pre-existing dir: %v", err)
	}
	serverPath := filepath.Join(logDir, DefaultServerLogFile)
	errorPath := filepath.Join(logDir, DefaultErrorLogFile)
	if err := os.WriteFile(serverPath, nil, 0o644); err != nil {
		t.Fatalf("seed permissive server log: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(logDir, 0o755); err != nil {
			t.Fatalf("chmod dir: %v", err)
		}
		if err := os.Chmod(serverPath, 0o644); err != nil {
			t.Fatalf("chmod server log: %v", err)
		}
	}

	l, err := New(Config{
		LogDir: logDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		if sErr := l.Shutdown(context.Background()); sErr != nil {
			t.Errorf("Shutdown: %v", sErr)
		}
	}()

	ctx := With(context.Background(), "bot_id", "bot_1", "session_id", "sess_1")
	l.Debug(ctx, "ignored debug event")
	l.Info(ctx, "server started", "port", 18421)
	l.Warn(ctx, "slow worker", "attempts", 2)
	l.WarnErr(ctx, "retryable failure", errors.New("temporary io error"), "attempt", 1)
	l.Error(ctx, "fatal request failure", "status", 500)
	l.ErrorErr(ctx, "unhandled panic recovered", errors.New("boom"), "request_id", "req_9")
	l.Infof(ctx, "formatted info %d", 42)
	l.Warnf(ctx, "formatted warn %s", "quota")
	l.Errorf(ctx, "formatted error %s", "disk")

	if err := l.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(logDir)
		if err != nil {
			t.Fatalf("stat logDir: %v", err)
		}
		if got := dirInfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("logDir mode = %#o, want 0700", got)
		}
		for _, p := range []string{serverPath, errorPath} {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatalf("stat %s: %v", p, err)
			}
			if got := fi.Mode().Perm(); got != 0o600 {
				t.Fatalf("%s mode = %#o, want 0600", p, got)
			}
		}
	}

	serverRecs := readJSONLines(t, serverPath)
	if len(serverRecs) != 8 {
		t.Fatalf("server log count = %d, want 8 (INFO+ only); records=%v", len(serverRecs), serverRecs)
	}
	for _, rec := range serverRecs {
		if rec["level"] == "debug" {
			t.Fatalf("unexpected debug record in server log: %v", rec)
		}
		if rec["bot_id"] != "bot_1" || rec["session_id"] != "sess_1" {
			t.Fatalf("missing ctx fields in server log: %v", rec)
		}
		if _, ok := rec["ts"].(string); !ok {
			t.Fatalf("missing ts in server log: %v", rec)
		}
		caller, _ := rec["caller"].(string)
		if !strings.Contains(caller, "logger_test.go:") {
			t.Fatalf("caller = %q, want logger_test.go:<line>", caller)
		}
	}

	errorRecs := readJSONLines(t, errorPath)
	if len(errorRecs) != 3 {
		t.Fatalf("error log count = %d, want 3 (ERROR+ only); records=%v", len(errorRecs), errorRecs)
	}
	for _, rec := range errorRecs {
		if rec["level"] != "error" {
			t.Fatalf("non-error level %q leaked into error log: %v", rec["level"], rec)
		}
	}
	if errorRecs[1]["error"] != "boom" {
		t.Fatalf("error field = %v, want boom", errorRecs[1]["error"])
	}
}

func TestRotationPreserves0600PermissionsAndCompression(t *testing.T) {
	t.Parallel()

	logDir := filepath.Join(t.TempDir(), "rot")
	l, err := New(Config{
		LogDir: logDir,
		ServerFile: RotationConfig{
			MaxSizeMB:  1,
			MaxBackups: 2,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	l.Info(context.Background(), "before rotation", "seq", 1)
	if len(l.lifecycle.sinks) == 0 {
		t.Fatalf("expected active rotating sinks")
	}
	if err := l.lifecycle.sinks[0].Rotate(); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	l.Info(context.Background(), "after rotation", "seq", 2)

	if err := l.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// Calling Shutdown a second time must be idempotent.
	if err := l.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}

	// Wait with a bounded condition poll for lumberjack's background millRun()
	// goroutine to finish compressing the rotated backup into .jsonl.gz and
	// removing the uncompressed backup so t.TempDir() cleanup never races.
	var compressedBackups []string
	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		entries, err := os.ReadDir(logDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		compressedBackups = compressedBackups[:0]
		hasUncompressedBackup := false
		for _, e := range entries {
			name := e.Name()
			if name == DefaultServerLogFile || name == DefaultErrorLogFile {
				continue
			}
			if !strings.HasPrefix(name, "ello-server-") {
				continue
			}
			if strings.HasSuffix(name, ".jsonl.gz") {
				compressedBackups = append(compressedBackups, name)
			} else if strings.HasSuffix(name, ".jsonl") {
				hasUncompressedBackup = true
			}
		}
		if len(compressedBackups) > 0 && !hasUncompressedBackup {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for compressed backup in %s (compressed=%v, uncompressedStillPresent=%v)", logDir, compressedBackups, hasUncompressedBackup)
		}
		<-ticker.C
	}

	if runtime.GOOS != "windows" {
		activePath := filepath.Join(logDir, DefaultServerLogFile)
		fi, err := os.Stat(activePath)
		if err != nil {
			t.Fatalf("stat active after rotation: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("active file mode after rotation = %#o, want 0600", got)
		}
		for _, name := range compressedBackups {
			fi, err := os.Stat(filepath.Join(logDir, name))
			if err != nil {
				t.Fatalf("stat rotated archive %s: %v", name, err)
			}
			if got := fi.Mode().Perm(); got != 0o600 {
				t.Fatalf("rotated archive %s mode = %#o, want 0600", name, got)
			}
		}
	}
}

func TestConsoleFormatsAndDynamicLevel(t *testing.T) {
	t.Parallel()

	var jsonBuf bytes.Buffer
	l, err := New(Config{
		Level:         "warn",
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &jsonBuf,
	})
	if err != nil {
		t.Fatalf("New json console: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	ctx := context.Background()
	l.Info(ctx, "suppressed at warn")
	l.Warn(ctx, "visible at warn", "k", "v")
	if l.Level() != zapcore.WarnLevel {
		t.Fatalf("Level() = %v, want warn", l.Level())
	}

	l.SetLevel(zapcore.DebugLevel)
	l.Debug(ctx, "visible after dynamic level change")
	l.Debugf(ctx, "formatted debug %s", "ok")

	recs := parseJSONLines(t, jsonBuf.Bytes())
	if len(recs) != 3 {
		t.Fatalf("got %d console records, want 3: %v", len(recs), recs)
	}
	if recs[0]["msg"] != "visible at warn" || recs[1]["msg"] != "visible after dynamic level change" || recs[2]["msg"] != "formatted debug ok" {
		t.Fatalf("unexpected console records: %v", recs)
	}

	var textBuf bytes.Buffer
	textLogger, err := New(Config{
		Console:       true,
		ConsoleFormat: ConsoleFormatConsole,
		ConsoleWriter: &textBuf,
	})
	if err != nil {
		t.Fatalf("New text console: %v", err)
	}
	defer func() { _ = textLogger.Shutdown(context.Background()) }()
	textLogger.Info(ctx, "human console line", "component", "bootstrap")
	if !strings.Contains(textBuf.String(), "human console line") {
		t.Fatalf("text console output missing message: %q", textBuf.String())
	}
}

func TestWithFieldsNamedAndInvalidConfig(t *testing.T) {
	t.Parallel()

	if _, err := New(Config{Level: "not-a-level"}); err == nil {
		t.Fatalf("expected error for invalid log level")
	}
	if _, err := New(Config{Console: true, ConsoleFormat: "xml"}); err == nil {
		t.Fatalf("expected error for unsupported console format")
	}

	var buf bytes.Buffer
	root, err := New(Config{
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = root.Shutdown(context.Background()) }()

	child := root.Named("scheduler").WithFields("component", "runner")
	child.Info(context.Background(), "turn started", "turn", 1)

	// Derived logger Shutdown must not shut down the parent's sinks.
	if err := child.Shutdown(context.Background()); err != nil {
		t.Fatalf("child Shutdown: %v", err)
	}
	root.Info(context.Background(), "parent still active")

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2", len(recs))
	}
	if recs[0]["logger"] != "scheduler" || recs[0]["component"] != "runner" {
		t.Fatalf("unexpected child record: %v", recs[0])
	}
	if recs[1]["msg"] != "parent still active" {
		t.Fatalf("unexpected parent record: %v", recs[1])
	}
}

func TestDefaultLoggerConcurrencyAndPackageHelpers(t *testing.T) {
	// Not parallel because this test swaps the process-wide default logger.
	orig := Default()
	defer SetDefault(orig)

	var buf bytes.Buffer
	l, err := New(Config{
		Level:         "debug",
		Console:       true,
		ConsoleFormat: ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	SetDefault(l)

	ctx := With(context.Background(), "tenant", "local")
	Info(ctx, "pkg info", "a", 1)
	Warn(ctx, "pkg warn")
	Error(ctx, "pkg error")
	Debug(ctx, "pkg debug")
	WarnErr(ctx, "pkg warn err", errors.New("warn-e"))
	ErrorErr(ctx, "pkg err", errors.New("err-e"))
	Debugf(ctx, "pkg debugf %d", 1)
	Infof(ctx, "pkg infof %d", 2)
	Warnf(ctx, "pkg warnf %d", 3)
	Errorf(ctx, "pkg errorf %d", 4)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				Info(ctx, "concurrent pkg info")
			}
		}()
	}
	wg.Wait()

	if err := Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	recs := parseJSONLines(t, buf.Bytes())
	if len(recs) != 90 {
		t.Fatalf("got %d records, want 90", len(recs))
	}
	caller, _ := recs[0]["caller"].(string)
	if !strings.Contains(caller, "logger_test.go:") {
		t.Fatalf("package helper caller = %q, want logger_test.go:<line>", caller)
	}
}

func TestRejectSymlinkLogDir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privilege on Windows")
	}

	tmp := t.TempDir()
	realDir := filepath.Join(tmp, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatalf("mkdir real: %v", err)
	}
	linkDir := filepath.Join(tmp, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, err := New(Config{LogDir: linkDir}); err == nil {
		t.Fatalf("expected symlink log directory to be rejected")
	}
}

func TestInstalledDefaultLifecycle(t *testing.T) {
	prev, hadPrev := InstalledDefault()
	t.Cleanup(func() {
		if hadPrev {
			SetDefault(prev)
		} else {
			SetDefault(nil)
		}
	})

	SetDefault(nil)
	if got, ok := InstalledDefault(); ok || got != nil {
		t.Fatalf("InstalledDefault() after nil reset = (%v, %t), want (nil, false)", got, ok)
	}

	l, err := New(Config{Level: "info"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Shutdown(context.Background()) }()

	SetDefault(l)
	if got, ok := InstalledDefault(); !ok || got != l {
		t.Fatalf("InstalledDefault() after SetDefault = (%v, %t), want (%v, true)", got, ok, l)
	}

	SetDefault(nil)
	if got, ok := InstalledDefault(); ok || got != nil {
		t.Fatalf("InstalledDefault() after second reset = (%v, %t), want (nil, false)", got, ok)
	}
}
