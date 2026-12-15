package skill

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte(body), 0o644); err != nil {
		t.Fatalf("write skill %s: %v", name, err)
	}
}

func TestSkillDiscoveryPrecedenceAndWhitelist(t *testing.T) {
	t.Parallel()
	userDir := t.TempDir()
	projectDir := t.TempDir()

	writeSkill(t, userDir, "alpha", "---\nname: alpha\ndescription: User alpha\n---\nUser body")
	writeSkill(t, userDir, "beta", "---\nname: beta\ndescription: User beta\n---\nBeta body")
	writeSkill(t, projectDir, "alpha", "---\nname: alpha\ndescription: Project alpha\n---\nProject body")
	writeSkill(t, projectDir, "broken", "---\nname: wrong-name\ndescription: Bad\n---\nBody")

	loader := NewLoader([]SourceDir{
		{Level: LevelUser, Dir: userDir},
		{Level: LevelProject, Dir: projectDir},
	}, nil)

	listed, err := loader.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(listed.Skills) != 2 {
		t.Fatalf("expected 2 valid skills, got %+v", listed.Skills)
	}
	if listed.Skills[0].Name != "alpha" || listed.Skills[0].Level != LevelProject {
		t.Fatalf("expected project alpha to override user alpha, got %+v", listed.Skills[0])
	}
	if len(listed.Problems) != 1 || !strings.Contains(listed.Problems[0].Message, "does not match directory") {
		t.Fatalf("expected 1 problem for mismatched name, got %+v", listed.Problems)
	}

	loaded, prob, err := loader.Load(context.Background(), "/alpha")
	if err != nil || prob != nil || loaded == nil || loaded.Body != "Project body" {
		t.Fatalf("expected loaded project alpha, got loaded=%+v prob=%+v err=%v", loaded, prob, err)
	}

	// Whitelist enforcement.
	restricted := NewLoader([]SourceDir{{Level: LevelUser, Dir: userDir}}, []string{"beta"})
	if got, _, _ := restricted.Load(context.Background(), "alpha"); got != nil {
		t.Fatal("expected alpha to be blocked by allowlist")
	}
	if got, _, _ := restricted.Load(context.Background(), "beta"); got == nil {
		t.Fatal("expected beta to be allowed")
	}
}

func TestSkillRejectsSymlinkOrWindowsJunctionAndDanglingJunction(t *testing.T) {
	t.Parallel()
	skillsRoot := t.TempDir()
	outside := t.TempDir()
	writeSkill(t, outside, "evil", "---\nname: evil\ndescription: Escaped\n---\nSecret")

	linkDir := filepath.Join(skillsRoot, "evil")
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd.exe", "/C", "mklink", "/J", linkDir, filepath.Join(outside, "evil"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, out)
		}
	} else {
		if err := os.Symlink(filepath.Join(outside, "evil"), linkDir); err != nil {
			t.Fatalf("symlink failed: %v", err)
		}
	}

	loader := NewLoader([]SourceDir{{Level: LevelProject, Dir: skillsRoot}}, nil)
	loaded, prob, err := loader.Load(context.Background(), "evil")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loaded != nil || prob == nil {
		t.Fatalf("expected symlink/junction skill to be rejected fail-closed, got loaded=%+v prob=%+v", loaded, prob)
	}

	// Remove target so the link/junction becomes dangling and verify fail-closed.
	if err := os.RemoveAll(filepath.Join(outside, "evil")); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	loadedDangling, probDangling, err := loader.Load(context.Background(), "evil")
	if err != nil {
		t.Fatalf("unexpected error on dangling link: %v", err)
	}
	if loadedDangling != nil || probDangling == nil {
		t.Fatalf("expected dangling junction/symlink to fail closed, got loaded=%+v prob=%+v", loadedDangling, probDangling)
	}
}
