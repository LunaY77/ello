//go:build windows

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTelemetryExportRejectsWindowsNTFSJunctionInputsAndOutputs(t *testing.T) {
	realDataDir, realDBPath := seedTelemetryFixture(t)
	base := t.TempDir()

	juncDataDir := filepath.Join(base, "junc_data")
	createTestNTFSJunction(t, juncDataDir, realDataDir)

	// 1. --data-dir pointing to an NTFS junction must be rejected before reading SQLite or run_scores.jsonl.
	if _, err := execServerCLI("--data-dir", juncDataDir, "telemetry", "export"); err == nil {
		t.Fatal("expected telemetry export --data-dir <junction> to be rejected")
	}

	// 2. --db inside an NTFS junction ancestor directory must be rejected.
	if _, err := execServerCLI("--db", filepath.Join(juncDataDir, "ello.db"), "telemetry", "export"); err == nil {
		t.Fatal("expected telemetry export --db <junction>/ello.db to be rejected")
	}

	// 3. --data-dir with an observability/ subdirectory NTFS junction must be rejected.
	hostDir := filepath.Join(base, "host_data")
	if err := os.MkdirAll(hostDir, 0o700); err != nil {
		t.Fatalf("mkdir hostDir: %v", err)
	}
	createTestNTFSJunction(t, filepath.Join(hostDir, "observability"), filepath.Join(realDataDir, "observability"))
	if _, err := execServerCLI("--data-dir", hostDir, "--db", realDBPath, "telemetry", "export"); err == nil {
		t.Fatal("expected telemetry export with junction observability/ subdir to be rejected")
	}

	// 4. --output targeting a path inside an NTFS junction must be rejected.
	outViaJunc := filepath.Join(juncDataDir, "leaked.json")
	if _, err := execServerCLI("--db", realDBPath, "--data-dir", realDataDir, "telemetry", "export", "--output", outViaJunc); err == nil {
		t.Fatal("expected telemetry export --output through NTFS junction to be rejected")
	}
	if _, err := os.Stat(filepath.Join(realDataDir, "leaked.json")); !os.IsNotExist(err) {
		t.Fatalf("telemetry output leaked through NTFS junction (stat err=%v)", err)
	}
}
