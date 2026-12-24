package skills_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/skills"
)

func writeSkillDoc(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	doc := "---\nname: " + name + "\ndescription: " + description + "\n---\n# " + name + "\nBody\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(doc), 0o600); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
}

func TestSkillServiceRespectsConfiguredDataDirAndFallsBackToHomeEllo(t *testing.T) {
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "user-home")
	customDataDir := filepath.Join(tmp, "custom-ello-home")
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)

	writeSkillDoc(t, filepath.Join(userHome, ".ello", "skills"), "default-home-skill", "From default ~/.ello/skills")
	writeSkillDoc(t, filepath.Join(userHome, ".claude", "skills"), "shared-skill", "From ~/.claude/skills")
	writeSkillDoc(t, filepath.Join(customDataDir, "skills"), "isolated-skill", "From custom dataDir/skills")
	writeSkillDoc(t, filepath.Join(customDataDir, "skills"), "shared-skill", "From custom dataDir/skills override")

	// 1. Explicit DataDir scans <DataDir>/skills first and does not leak ~/.ello/skills.
	customSvc := skills.NewSkillService(skills.SkillServiceOptions{DataDir: customDataDir})
	resp, err := customSvc.ListSkills(context.Background(), skills.SkillListQuery{})
	if err != nil {
		t.Fatalf("ListSkills(customDataDir): %v", err)
	}
	wantCustomRoot := filepath.Join(customDataDir, "skills")
	if len(resp.RootsScanned) == 0 || resp.RootsScanned[0] != wantCustomRoot {
		t.Fatalf("expected first scanned root %q, got %+v", wantCustomRoot, resp.RootsScanned)
	}
	byName := make(map[string]skills.SkillDescriptor, len(resp.Items))
	for _, it := range resp.Items {
		byName[it.Name] = it
	}
	if _, ok := byName["isolated-skill"]; !ok {
		t.Fatalf("expected isolated-skill from custom dataDir, got %+v", resp.Items)
	}
	if _, leaked := byName["default-home-skill"]; leaked {
		t.Fatalf("custom DataDir unexpectedly scanned ~/.ello/skills: %+v", resp.Items)
	}
	if shared, ok := byName["shared-skill"]; !ok || shared.Summary != "From custom dataDir/skills override" {
		t.Fatalf("expected <DataDir>/skills to win over ~/.claude/skills on same-tier collision, got %+v", shared)
	}

	// 2. Empty DataDir falls back to ~/.ello/skills.
	defaultSvc := skills.NewSkillService(skills.SkillServiceOptions{})
	defaultResp, err := defaultSvc.ListSkills(context.Background(), skills.SkillListQuery{})
	if err != nil {
		t.Fatalf("ListSkills(default): %v", err)
	}
	wantDefaultRoot := filepath.Join(userHome, ".ello", "skills")
	if len(defaultResp.RootsScanned) == 0 || defaultResp.RootsScanned[0] != wantDefaultRoot {
		t.Fatalf("expected fallback root %q, got %+v", wantDefaultRoot, defaultResp.RootsScanned)
	}
	foundHome := false
	for _, it := range defaultResp.Items {
		if it.Name == "default-home-skill" {
			foundHome = true
		}
	}
	if !foundHome {
		t.Fatalf("expected default-home-skill when DataDir is empty, got %+v", defaultResp.Items)
	}
}
