package system

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeGzipFixture(t *testing.T, path, content string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write([]byte(content)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write gzip fixture: %v", err)
	}
}

func TestScanSingleLogFileWithGzipLimitWarnsOnTruncationAndPassesExactFit(t *testing.T) {
	dir := t.TempDir()
	line1 := `{"ts":"2026-12-26T10:00:00Z","level":"info","msg":"first"}` + "\n"
	line2 := `{"ts":"2026-12-26T10:00:01Z","level":"error","msg":"second-entry-beyond-limit"}` + "\n"

	exactPath := filepath.Join(dir, "ello-server-2026-12-26T10-00-00.000.jsonl.gz")
	writeGzipFixture(t, exactPath, line1)

	var exactCount int
	corrupt, warn := scanSingleLogFileWithGzipLimit(exactPath, int64(len(line1)), func(_ map[string]any) {
		exactCount++
	})
	if corrupt != 0 || warn != "" || exactCount != 1 {
		t.Fatalf("exact-fit gzip archive expected 1 entry and zero warning, got count=%d corrupt=%d warn=%q", exactCount, corrupt, warn)
	}

	oversizedPath := filepath.Join(dir, "ello-server-2026-12-26T10-00-02.000.jsonl.gz")
	writeGzipFixture(t, oversizedPath, line1+line2)

	var gotMsgs []string
	_, truncWarn := scanSingleLogFileWithGzipLimit(oversizedPath, int64(len(line1)), func(rec map[string]any) {
		if msg, _ := rec["msg"].(string); msg != "" {
			gotMsgs = append(gotMsgs, msg)
		}
	})
	if len(gotMsgs) != 1 || gotMsgs[0] != "first" {
		t.Fatalf("oversized gzip archive expected only bounded first entry, got %v", gotMsgs)
	}
	if !strings.Contains(truncWarn, "decompression limit") || !strings.Contains(truncWarn, "truncated") {
		t.Fatalf("expected explicit gzip truncation warning, got %q", truncWarn)
	}
}
