package parity_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type manifestDoc struct {
	Items []struct {
		ID       string   `json:"id"`
		Wave     string   `json:"wave"`
		Status   string   `json:"status"`
		TestRefs []string `json:"test_refs"`
	} `json:"items"`
}

// TestParityManifestM1AVerifiedAndAllTestRefsExist mechanically verifies that
// all 345 M1 items (87 M1-A + 258 M1-B) in server/docs/parity-manifest.json
// are parity-verified and every referenced test function (path::TestFuncName)
// exists on disk.
func TestParityManifestM1AVerifiedAndAllTestRefsExist(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(repoRoot, "server", "docs", "parity-manifest.json"))
	if err != nil {
		t.Fatalf("read parity-manifest.json: %v", err)
	}
	var doc manifestDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse parity-manifest.json: %v", err)
	}

	fileCache := make(map[string]string)
	total := 0
	verified := 0
	m1aTotal := 0
	m1aVerified := 0
	m1bTotal := 0
	m1bVerified := 0

	for _, item := range doc.Items {
		total++
		switch item.Wave {
		case "M1-A":
			m1aTotal++
			if item.Status != "parity-verified" {
				t.Errorf("M1-A item %s has status %q, want parity-verified", item.ID, item.Status)
				continue
			}
			m1aVerified++
		case "M1-B":
			m1bTotal++
			if item.Status != "parity-verified" {
				t.Errorf("M1-B item %s has status %q, want parity-verified", item.ID, item.Status)
				continue
			}
			m1bVerified++
		}
		if item.Status != "parity-verified" {
			t.Errorf("item %s (%s) has status %q, want parity-verified", item.ID, item.Wave, item.Status)
			continue
		}
		verified++
		if len(item.TestRefs) == 0 {
			t.Errorf("parity-verified item %s has empty test_refs", item.ID)
			continue
		}
		for _, ref := range item.TestRefs {
			parts := strings.Split(ref, "::")
			if len(parts) != 2 || parts[0] == "" || !strings.HasPrefix(parts[1], "Test") {
				t.Errorf("item %s has malformed test_ref %q (want <file>::<TestFunc>)", item.ID, ref)
				continue
			}
			relPath, fnName := parts[0], parts[1]
			content, ok := fileCache[relPath]
			if !ok {
				b, readErr := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(relPath)))
				if readErr != nil {
					t.Errorf("item %s references missing test file %q: %v", item.ID, relPath, readErr)
					continue
				}
				content = string(b)
				fileCache[relPath] = content
			}
			pattern := regexp.MustCompile(`(?m)^func\s+` + regexp.QuoteMeta(fnName) + `\s*\(`)
			if !pattern.MatchString(content) {
				t.Errorf("item %s references missing test function %s in %s", item.ID, fnName, relPath)
			}
		}
	}

	if total != 515 || verified != 515 {
		t.Fatalf("expected 515/515 items parity-verified (0 pending), got %d/%d", verified, total)
	}
	if m1aTotal != 87 || m1aVerified != 87 {
		t.Fatalf("expected 87/87 M1-A items parity-verified, got %d/%d", m1aVerified, m1aTotal)
	}
	if m1bTotal != 258 || m1bVerified != 258 {
		t.Fatalf("expected 258/258 M1-B items parity-verified, got %d/%d", m1bVerified, m1bTotal)
	}
}
