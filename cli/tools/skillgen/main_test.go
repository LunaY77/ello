package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedSkillgenFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	writeFile("go.work", "go 1.25.0\n")
	writeFile("skills-src/stubs/_shared/cli-resolution.md", "## Shared Rules\n- Use $ELLO_CLI_COMMAND.\n")
	writeFile("skills-src/stubs/ello.md", "---\nname: ello\ndescription: Operate Ello CLI.\n---\n\n# Ello\n\n"+sharedIncludeDirective+"\n")
	writeFile("skills-src/stubs/ello-help.md", "---\nname: ello-help\ndescription: Troubleshoot Ello.\n---\n\n# Ello Help\n\n"+sharedIncludeDirective+"\n")
	writeFile("skills-src/guides/ello.md", "# Ello Guide\n\nUse `ello whoami`.\n")
	writeFile("skills-src/guides/ello-help.md", "# Ello Help Guide\n\nRun `ello doctor --ping`.\n")
	writeFile("skills-src/guides/ello/references/terminal-and-open.md", "# Managed Terminals & Desktop Navigation Reference\n\nUse `ello open url`.\n")

	// Seed matching docs/openapi.json and cli/internal/schemadata/openapi.json.gz.
	openAPI := `{"openapi":"3.1.0","paths":{"/v1/health":{"get":{}}}}`
	writeFile("docs/openapi.json", openAPI+"\n")
	gz, err := deterministicGzip([]byte(openAPI))
	if err != nil {
		t.Fatalf("deterministicGzip: %v", err)
	}
	gzPath := filepath.Join(root, filepath.FromSlash(openAPIGzRelPath))
	if err := os.MkdirAll(filepath.Dir(gzPath), 0o755); err != nil {
		t.Fatalf("mkdir openapi gz dir: %v", err)
	}
	if err := os.WriteFile(gzPath, gz, 0o644); err != nil {
		t.Fatalf("write openapi gz: %v", err)
	}

	// Seed a stray static reference file that --write must remove.
	writeFile("skills/ello/references/stale.md", "stale reference\n")
	writeFile("server/biz/service/session/prompt/bundled/ello/references/stale.md", "stale bundled\n")

	// Seed a historical digest that must be preserved monotonically.
	writeFile(releasedDigestsRelPath, "{\n  \"schema_version\": 1,\n  \"skills\": {\n    \"ello\": [\n      \"0000000000000000000000000000000000000000000000000000000000000001\"\n    ]\n  }\n}\n")
	return root
}

func TestSkillgenWriteIdempotentAndCheckDetectsDrift(t *testing.T) {
	root := seedSkillgenFixture(t)

	// 1. First --write generates all artifacts and removes stale references/.
	var out1 bytes.Buffer
	if err := run([]string{"--write", "--repo-root", root}, &out1, &out1); err != nil {
		t.Fatalf("first --write failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "ello", "references")); !os.IsNotExist(err) {
		t.Fatalf("expected stale skills/ello/references removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "server", "biz", "service", "session", "prompt", "bundled", "ello", "references")); !os.IsNotExist(err) {
		t.Fatalf("expected stale bundled references removed, stat err=%v", err)
	}

	bundle1, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(bundleArchiveRelPath)))
	if err != nil {
		t.Fatalf("read bundle1: %v", err)
	}

	// 2. Second --write must be 100% byte-identical.
	var out2 bytes.Buffer
	if err := run([]string{"--write", "--repo-root", root}, &out2, &out2); err != nil {
		t.Fatalf("second --write failed: %v", err)
	}
	bundle2, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(bundleArchiveRelPath)))
	if err != nil {
		t.Fatalf("read bundle2: %v", err)
	}
	if !bytes.Equal(bundle1, bundle2) {
		t.Fatalf("expected deterministic bundle.json.gz across repeated --write runs")
	}

	// Historical digest preserved alongside newly generated digest.
	rawDigests, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(releasedDigestsRelPath)))
	if err != nil {
		t.Fatalf("read released-digests.json: %v", err)
	}
	var manifest releasedDigestsManifest
	if err := json.Unmarshal(rawDigests, &manifest); err != nil {
		t.Fatalf("parse released-digests.json: %v", err)
	}
	if len(manifest.Skills["ello"]) != 2 || len(manifest.Skills["ello-help"]) != 1 {
		t.Fatalf("unexpected released digests counts: %+v", manifest.Skills)
	}

	// 3. --check passes cleanly.
	var checkOut bytes.Buffer
	if err := run([]string{"--check", "--repo-root", root}, &checkOut, &checkOut); err != nil {
		t.Fatalf("--check failed after --write: %v", err)
	}

	// 4. Mutate a generated stub -> --check must fail naming that exact file.
	stubPath := filepath.Join(root, "skills", "ello", "SKILL.md")
	if err := os.WriteFile(stubPath, []byte("drifted\n"), 0o644); err != nil {
		t.Fatalf("corrupt stub: %v", err)
	}
	if err := run([]string{"--check", "--repo-root", root}, &checkOut, &checkOut); err == nil || !strings.Contains(err.Error(), "skills/ello/SKILL.md") {
		t.Fatalf("expected drift error mentioning skills/ello/SKILL.md, got: %v", err)
	}

	// Restore, then mutate docs/openapi.json -> --check must catch openapi.json.gz drift.
	if err := run([]string{"--write", "--repo-root", root}, &checkOut, &checkOut); err != nil {
		t.Fatalf("restore --write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "openapi.json"), []byte(`{"openapi":"3.1.0","paths":{"/v1/new":{"get":{}}}}`), 0o644); err != nil {
		t.Fatalf("mutate openapi.json: %v", err)
	}
	if err := run([]string{"--check", "--repo-root", root}, &checkOut, &checkOut); err == nil || !strings.Contains(err.Error(), openAPIGzRelPath) {
		t.Fatalf("expected drift error mentioning %s, got: %v", openAPIGzRelPath, err)
	}
}

func TestSkillgenRejectsMissingOrDuplicateSharedInclude(t *testing.T) {
	root := seedSkillgenFixture(t)
	stubSrc := filepath.Join(root, "skills-src", "stubs", "ello.md")

	if err := os.WriteFile(stubSrc, []byte("---\nname: ello\n---\nNo include\n"), 0o644); err != nil {
		t.Fatalf("write stub without include: %v", err)
	}
	var out bytes.Buffer
	if err := run([]string{"--check", "--repo-root", root}, &out, &out); err == nil || !strings.Contains(err.Error(), "exactly once") {
		t.Fatalf("expected error on missing include, got: %v", err)
	}

	dup := "---\nname: ello\n---\n" + sharedIncludeDirective + "\n" + sharedIncludeDirective + "\n"
	if err := os.WriteFile(stubSrc, []byte(dup), 0o644); err != nil {
		t.Fatalf("write stub with duplicate include: %v", err)
	}
	if err := run([]string{"--check", "--repo-root", root}, &out, &out); err == nil || !strings.Contains(err.Error(), "exactly once") {
		t.Fatalf("expected error on duplicate include, got: %v", err)
	}
}
