package prompt

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func TestBundledElloSkillMatchesRepoSource(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	repoRoot := findRepoRoot(t, filepath.Dir(thisFile))
	repoSkillDir := filepath.Join(repoRoot, "skills")

	repoFiles := make(map[string][]byte)
	if err := filepath.WalkDir(repoSkillDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(repoSkillDir, p)
		if rErr != nil {
			return rErr
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		repoFiles[filepath.ToSlash(rel)] = data
		return nil
	}); err != nil {
		t.Fatalf("walk repo skills/: %v", err)
	}

	embedFiles := make(map[string][]byte)
	if err := fs.WalkDir(bundledElloSkillFS, bundledEmbedRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, bundledEmbedRoot), "/")
		data, readErr := bundledElloSkillFS.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		embedFiles[rel] = data
		return nil
	}); err != nil {
		t.Fatalf("walk embedded bundled/: %v", err)
	}

	if len(repoFiles) != 2 {
		t.Fatalf("expected exactly 2 minimal stubs under skills/ (ello/SKILL.md & ello-help/SKILL.md), got %d: %v",
			len(repoFiles), sortedKeys(repoFiles))
	}
	if len(repoFiles) != len(embedFiles) {
		t.Fatalf("file count mismatch between repo skills/ (%d: %v) and embedded bundled/ (%d: %v)",
			len(repoFiles), sortedKeys(repoFiles), len(embedFiles), sortedKeys(embedFiles))
	}
	for rel, want := range repoFiles {
		got, exists := embedFiles[rel]
		if !exists {
			t.Fatalf("embedded bundled/ missing file %q", rel)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("embedded bundled/%s drifted from repo skills/%s (%d vs %d bytes)",
				rel, rel, len(got), len(want))
		}
	}
}

func TestEnsureBundledSkillsMaterializesIdempotentlyAndCleansStaleRefs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Seed a user custom skill, sensitive home file, and stale references/ dir.
	customSkillPath := filepath.Join(home, "skills", "custom-user", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(customSkillPath), 0o755); err != nil {
		t.Fatalf("mkdir custom skill dir: %v", err)
	}
	customContent := []byte("# Custom User Skill\nKeep intact.\n")
	if err := os.WriteFile(customSkillPath, customContent, 0o600); err != nil {
		t.Fatalf("write custom skill: %v", err)
	}
	tokenPath := filepath.Join(home, "api.token")
	tokenContent := []byte("secret-api-token-untouched")
	if err := os.WriteFile(tokenPath, tokenContent, 0o600); err != nil {
		t.Fatalf("write api.token: %v", err)
	}
	staleRefsDir := filepath.Join(home, "skills", "ello", "references")
	if err := os.MkdirAll(staleRefsDir, 0o755); err != nil {
		t.Fatalf("mkdir stale refs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staleRefsDir, "stale.md"), []byte("stale\n"), 0o644); err != nil {
		t.Fatalf("write stale ref: %v", err)
	}

	gotPath, err := EnsureBundledSkills(home)
	if err != nil {
		t.Fatalf("EnsureBundledSkills: %v", err)
	}
	wantPath := BundledSkillPath(home)
	if gotPath != wantPath {
		t.Fatalf("EnsureBundledSkills path = %q, want %q", gotPath, wantPath)
	}
	if !filepath.IsAbs(gotPath) {
		t.Fatalf("expected absolute skill path, got %q", gotPath)
	}

	// Verify stale references/ directory was removed cleanly.
	if _, statErr := os.Lstat(staleRefsDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected stale references/ dir removed, stat err=%v", statErr)
	}

	// Verify both minimal stubs were materialized with exact bytes and expected permissions.
	helpPath := filepath.Join(home, "skills", "ello-help", "SKILL.md")
	for _, pair := range [][2]string{
		{path.Join(bundledEmbedRoot, "ello", "SKILL.md"), gotPath},
		{path.Join(bundledEmbedRoot, "ello-help", "SKILL.md"), helpPath},
	} {
		fi, statErr := os.Lstat(pair[1])
		if statErr != nil {
			t.Fatalf("missing materialized %s: %v", pair[1], statErr)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
			t.Fatalf("file %s mode = %o, want 0644", pair[1], fi.Mode().Perm())
		}
		wantBytes, readErr := bundledElloSkillFS.ReadFile(pair[0])
		if readErr != nil {
			t.Fatalf("read embed %s: %v", pair[0], readErr)
		}
		gotBytes, diskErr := os.ReadFile(pair[1])
		if diskErr != nil {
			t.Fatalf("read disk %s: %v", pair[1], diskErr)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("materialized %s content mismatch", pair[1])
		}
	}

	// Idempotency check: set mtime in the past and verify a second call skips writes.
	past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(gotPath, past, past); err != nil {
		t.Fatalf("chtimes ello/SKILL.md: %v", err)
	}
	if err := os.Chtimes(helpPath, past, past); err != nil {
		t.Fatalf("chtimes ello-help/SKILL.md: %v", err)
	}
	if _, err := EnsureBundledSkills(home); err != nil {
		t.Fatalf("second EnsureBundledSkills: %v", err)
	}
	fi1, err := os.Stat(gotPath)
	if err != nil {
		t.Fatalf("stat ello/SKILL.md: %v", err)
	}
	if !fi1.ModTime().Equal(past) {
		t.Fatalf("expected idempotent skip to preserve ello/SKILL.md mtime %v, got %v", past, fi1.ModTime())
	}
	fi2, err := os.Stat(helpPath)
	if err != nil {
		t.Fatalf("stat ello-help/SKILL.md: %v", err)
	}
	if !fi2.ModTime().Equal(past) {
		t.Fatalf("expected idempotent skip to preserve ello-help/SKILL.md mtime %v, got %v", past, fi2.ModTime())
	}

	// Stale content check: overwrite SKILL.md with outdated text and verify atomic refresh.
	if err := os.WriteFile(gotPath, []byte("outdated skill"), 0o644); err != nil {
		t.Fatalf("write stale SKILL.md: %v", err)
	}
	if _, err := EnsureBundledSkills(home); err != nil {
		t.Fatalf("refresh EnsureBundledSkills: %v", err)
	}
	wantSkill, err := bundledElloSkillFS.ReadFile(path.Join(bundledEmbedRoot, "ello", "SKILL.md"))
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}
	gotSkill, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("read refreshed SKILL.md: %v", err)
	}
	if !bytes.Equal(gotSkill, wantSkill) {
		t.Fatalf("expected stale SKILL.md to be atomically refreshed")
	}

	// Verify user custom skill and api.token were untouched.
	gotCustom, err := os.ReadFile(customSkillPath)
	if err != nil || !bytes.Equal(gotCustom, customContent) {
		t.Fatalf("custom user skill was altered: err=%v content=%q", err, string(gotCustom))
	}
	gotToken, err := os.ReadFile(tokenPath)
	if err != nil || !bytes.Equal(gotToken, tokenContent) {
		t.Fatalf("api.token was altered: err=%v", err)
	}
}

func TestEnsureBundledSkillsRejectsUnsafePathsAndSymlinks(t *testing.T) {
	for _, badHome := range []string{"", "   ", `\\?\C:\ello`, `C:relative`, `ello::$DATA`, "CON"} {
		if _, err := EnsureBundledSkills(badHome); !errors.Is(err, safefs.ErrUnsafePath) {
			t.Fatalf("EnsureBundledSkills(%q) = %v, want ErrUnsafePath", badHome, err)
		}
	}

	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "protected.txt")
	const protectedContent = "DO-NOT-OVERWRITE"
	if err := os.WriteFile(outsideFile, []byte(protectedContent), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	// Case 1: symlinked skills/ directory must be rejected.
	home1 := t.TempDir()
	t.Setenv("HOME", home1)
	t.Setenv("USERPROFILE", home1)
	if err := os.Symlink(outsideDir, filepath.Join(home1, "skills")); err != nil {
		t.Skipf("symlink not permitted in test environment: %v", err)
	}
	if _, err := EnsureBundledSkills(home1); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("symlinked skills/ = %v, want ErrUnsafePath", err)
	}

	// Case 2: symlinked skills/ello/SKILL.md target must be rejected without touching outsideFile.
	home2 := t.TempDir()
	elloSkillDir := filepath.Join(home2, "skills", "ello")
	if err := os.MkdirAll(elloSkillDir, 0o755); err != nil {
		t.Fatalf("mkdir skills/ello: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(elloSkillDir, "SKILL.md")); err != nil {
		t.Fatalf("symlink SKILL.md: %v", err)
	}
	if _, err := EnsureBundledSkills(home2); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("symlinked SKILL.md = %v, want ErrUnsafePath", err)
	}
	after, err := os.ReadFile(outsideFile)
	if err != nil || string(after) != protectedContent {
		t.Fatalf("outsideFile was modified through symlink: err=%v content=%q", err, string(after))
	}

	// Case 3: symlinked skills/ello/references must be rejected without touching outsideDir.
	home2b := t.TempDir()
	elloDir2b := filepath.Join(home2b, "skills", "ello")
	if err := os.MkdirAll(elloDir2b, 0o755); err != nil {
		t.Fatalf("mkdir skills/ello: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(elloDir2b, "references")); err != nil {
		t.Fatalf("symlink references: %v", err)
	}
	if _, err := EnsureBundledSkills(home2b); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("symlinked references/ = %v, want ErrUnsafePath", err)
	}
	if afterRef, rErr := os.ReadFile(outsideFile); rErr != nil || string(afterRef) != protectedContent {
		t.Fatalf("outsideFile touched through symlinked references/: err=%v", rErr)
	}

	// Case 4: symlinked ELLO_HOME itself must be rejected.
	home3Parent := t.TempDir()
	symlinkedHome := filepath.Join(home3Parent, "home-link")
	if err := os.Symlink(outsideDir, symlinkedHome); err != nil {
		t.Fatalf("symlink ELLO_HOME: %v", err)
	}
	if _, err := EnsureBundledSkills(symlinkedHome); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("symlinked ELLO_HOME = %v, want ErrUnsafePath", err)
	}

	// Case 5: existing ELLO_HOME nested under a symlinked parent directory must
	// be rejected before os.Lstat can traverse through the ancestor symlink.
	outsideExistingHome := filepath.Join(outsideDir, "existing-ello-home")
	if err := os.MkdirAll(outsideExistingHome, 0o755); err != nil {
		t.Fatalf("mkdir outside existing home: %v", err)
	}
	linkParentBase := t.TempDir()
	linkParent := filepath.Join(linkParentBase, "link-parent")
	if err := os.Symlink(outsideDir, linkParent); err != nil {
		t.Fatalf("symlink parent dir: %v", err)
	}
	nestedExistingHome := filepath.Join(linkParent, "existing-ello-home")
	if _, err := EnsureBundledSkills(nestedExistingHome); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("existing ELLO_HOME under symlinked parent = %v, want ErrUnsafePath", err)
	}
	if _, statErr := os.Lstat(filepath.Join(outsideExistingHome, "skills")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected zero writes under outsideExistingHome/skills, stat err=%v", statErr)
	}
	if got := BundledSkillPath(nestedExistingHome); got != FallbackBundledSkillPath {
		t.Fatalf("BundledSkillPath(existing under symlink parent) = %q, want %q", got, FallbackBundledSkillPath)
	}
}

func TestAssemblerFailClosedWhenBundledSkillsRejected(t *testing.T) {
	home := setupTestElloHome(t, "bot_01POISON", "", "# Poison Test Bot\n", "")
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "poisoned.md")
	const outsideContent = "UNTRUSTED-EXTERNAL-FILE"
	if err := os.WriteFile(outsideFile, []byte(outsideContent), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	skillDir := filepath.Join(home, "skills", "ello")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skills/ello: %v", err)
	}
	poisonedLink := filepath.Join(skillDir, "SKILL.md")
	if err := os.Symlink(outsideFile, poisonedLink); err != nil {
		t.Skipf("symlink not permitted in test environment: %v", err)
	}

	if _, err := EnsureBundledSkills(home); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("EnsureBundledSkills(poisoned) = %v, want ErrUnsafePath", err)
	}

	for _, tc := range []struct {
		name string
		opts Options
	}{
		{
			name: "explicit_wire_fallback",
			opts: Options{ElloHome: home, BundledSkillPath: FallbackBundledSkillPath},
		},
		{
			name: "implicit_assembler_defense_in_depth",
			opts: Options{ElloHome: home},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asm := NewAssembler(tc.opts)
			res, err := asm.Assemble(context.Background(), Input{
				BotID:       "bot_01POISON",
				BotName:     "Poison Test Bot",
				SessionID:   "sess_01POISON",
				SessionKind: "home",
				HarnessID:   sse.HarnessAgy,
			})
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			var toolsLayer *Layer
			for i := range res.Layers {
				if res.Layers[i].Category == CategoryTools {
					toolsLayer = &res.Layers[i]
					break
				}
			}
			if toolsLayer == nil {
				t.Fatalf("tools layer missing")
			}
			if !strings.Contains(toolsLayer.Content, "ello skills get ello") {
				t.Fatalf("tools layer must direct to live 'ello skills get ello', got:\n%s", toolsLayer.Content)
			}
			if strings.Contains(toolsLayer.Content, home) || strings.Contains(toolsLayer.Content, poisonedLink) {
				t.Fatalf("tools layer leaked rejected poisoned skill path:\n%s", toolsLayer.Content)
			}
			if toolsLayer.SourcePath != "" {
				t.Fatalf("expected empty SourcePath on fallback, got %q", toolsLayer.SourcePath)
			}
		})
	}
}

func TestAssemblerToolsLayerSlimTokenBudgetAndLiveSkillRouting(t *testing.T) {
	home := setupTestElloHome(t, "bot_01SKILL", "", "# Clean Bot\n", "")
	materializedPath, err := EnsureBundledSkills(home)
	if err != nil {
		t.Fatalf("EnsureBundledSkills: %v", err)
	}

	asm := NewAssembler(Options{
		ElloHome:         home,
		BundledSkillPath: materializedPath,
	})
	res, err := asm.Assemble(context.Background(), Input{
		BotID:       "bot_01SKILL",
		BotName:     "Clean Bot",
		SessionID:   "sess_01CLEAN",
		SessionKind: "home",
		HarnessID:   sse.HarnessAgy,
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}

	var toolsLayer *Layer
	for i := range res.Layers {
		if res.Layers[i].Category == CategoryTools {
			toolsLayer = &res.Layers[i]
			break
		}
	}
	if toolsLayer == nil {
		t.Fatalf("tools layer missing")
	}

	// Verify slim token budget (~350 tokens target, >= 45% smaller than ~735 tokens).
	if toolsLayer.TokenEstimate > 380 {
		t.Fatalf("tools layer token estimate = %d, want <= 380 tokens:\n%s", toolsLayer.TokenEstimate, toolsLayer.Content)
	}
	if toolsLayer.SourcePath != materializedPath {
		t.Fatalf("tools SourcePath = %q, want %q", toolsLayer.SourcePath, materializedPath)
	}
	if strings.Contains(toolsLayer.Content, materializedPath) {
		t.Fatalf("tools layer should route via 'ello skills get ello' instead of reading %q directly:\n%s", materializedPath, toolsLayer.Content)
	}
	if _, err := os.ReadFile(materializedPath); err != nil {
		t.Fatalf("materialized skill path %q is not readable: %v", materializedPath, err)
	}

	for _, wantCmd := range []string{
		"ello skills get ello",
		"ello schema [query]",
		"ello whoami",
		"ello bot list",
		"ello bot create --offer",
		"ello items",
		"ello approvals",
		"ello delegate",
		"ello terminal",
	} {
		if !strings.Contains(toolsLayer.Content, wantCmd) {
			t.Fatalf("tools layer missing aligned CLI reference %q:\n%s", wantCmd, toolsLayer.Content)
		}
	}
	for _, forbidden := range []string{"ello swarm", "ello space", "ello config"} {
		if strings.Contains(toolsLayer.Content, forbidden) {
			t.Fatalf("tools layer contains obsolete command %q:\n%s", forbidden, toolsLayer.Content)
		}
	}
}

func findRepoRoot(t *testing.T, startDir string) string {
	t.Helper()
	cur := startDir
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.work")); err == nil {
			if _, sErr := os.Stat(filepath.Join(cur, "skills", "ello", "SKILL.md")); sErr == nil {
				return cur
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("could not locate repository root from %s", startDir)
		}
		cur = parent
	}
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
