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
	repoSkillDir := filepath.Join(repoRoot, "skills", "ello")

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
		t.Fatalf("walk repo skills/ello: %v", err)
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
		t.Fatalf("walk embedded bundled/ello: %v", err)
	}

	if len(repoFiles) == 0 {
		t.Fatalf("expected non-empty repo skills/ello directory at %s", repoSkillDir)
	}
	if len(repoFiles) != len(embedFiles) {
		t.Fatalf("file count mismatch between repo skills/ello (%d: %v) and embedded bundled/ello (%d: %v)",
			len(repoFiles), sortedKeys(repoFiles), len(embedFiles), sortedKeys(embedFiles))
	}
	for rel, want := range repoFiles {
		got, exists := embedFiles[rel]
		if !exists {
			t.Fatalf("embedded bundled/ello missing file %q", rel)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("embedded bundled/ello/%s drifted from repo skills/ello/%s (%d vs %d bytes)",
				rel, rel, len(got), len(want))
		}
	}
}

func TestEnsureBundledSkillsMaterializesIdempotentlyAndPreservesUserSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Seed a user custom skill and sensitive home files that must never be touched.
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

	// Verify every embedded file was materialized with exact bytes and expected permissions.
	if err := fs.WalkDir(bundledElloSkillFS, bundledEmbedRoot, func(embedPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(embedPath, bundledEmbedRoot), "/")
		if rel == "" {
			return nil
		}
		diskPath := filepath.Join(filepath.Dir(gotPath), filepath.FromSlash(rel))
		fi, statErr := os.Lstat(diskPath)
		if statErr != nil {
			t.Fatalf("missing materialized %s: %v", diskPath, statErr)
		}
		if d.IsDir() {
			if !fi.IsDir() {
				t.Fatalf("expected directory at %s", diskPath)
			}
			if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
				t.Fatalf("dir %s mode = %o, want 0755", diskPath, fi.Mode().Perm())
			}
			return nil
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
			t.Fatalf("file %s mode = %o, want 0644", diskPath, fi.Mode().Perm())
		}
		wantBytes, readErr := bundledElloSkillFS.ReadFile(embedPath)
		if readErr != nil {
			t.Fatalf("read embed %s: %v", embedPath, readErr)
		}
		gotBytes, diskErr := os.ReadFile(diskPath)
		if diskErr != nil {
			t.Fatalf("read disk %s: %v", diskPath, diskErr)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("materialized %s content mismatch", rel)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk embedded: %v", err)
	}

	// Idempotency check: set mtime in the past and verify a second call skips writes.
	past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	refPath := filepath.Join(filepath.Dir(gotPath), "references", "bots-and-items.md")
	if err := os.Chtimes(gotPath, past, past); err != nil {
		t.Fatalf("chtimes SKILL.md: %v", err)
	}
	if err := os.Chtimes(refPath, past, past); err != nil {
		t.Fatalf("chtimes ref: %v", err)
	}
	if _, err := EnsureBundledSkills(home); err != nil {
		t.Fatalf("second EnsureBundledSkills: %v", err)
	}
	fi1, err := os.Stat(gotPath)
	if err != nil {
		t.Fatalf("stat SKILL.md: %v", err)
	}
	if !fi1.ModTime().Equal(past) {
		t.Fatalf("expected idempotent skip to preserve SKILL.md mtime %v, got %v", past, fi1.ModTime())
	}
	fi2, err := os.Stat(refPath)
	if err != nil {
		t.Fatalf("stat ref: %v", err)
	}
	if !fi2.ModTime().Equal(past) {
		t.Fatalf("expected idempotent skip to preserve reference mtime %v, got %v", past, fi2.ModTime())
	}

	// Stale content check: overwrite SKILL.md with outdated text and verify atomic refresh.
	if err := os.WriteFile(gotPath, []byte("outdated skill"), 0o644); err != nil {
		t.Fatalf("write stale SKILL.md: %v", err)
	}
	if _, err := EnsureBundledSkills(home); err != nil {
		t.Fatalf("refresh EnsureBundledSkills: %v", err)
	}
	wantSkill, err := bundledElloSkillFS.ReadFile(path.Join(bundledEmbedRoot, "SKILL.md"))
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

	// Case 3: symlinked ELLO_HOME itself must be rejected.
	home3Parent := t.TempDir()
	symlinkedHome := filepath.Join(home3Parent, "home-link")
	if err := os.Symlink(outsideDir, symlinkedHome); err != nil {
		t.Fatalf("symlink ELLO_HOME: %v", err)
	}
	if _, err := EnsureBundledSkills(symlinkedHome); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("symlinked ELLO_HOME = %v, want ErrUnsafePath", err)
	}

	// Case 4: existing ELLO_HOME nested under a symlinked parent directory must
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
	wantFallbackFooter := "- Full CLI reference & multi-step recipes: read `" + FallbackBundledSkillPath + "` (or run `ello <command> --help`)."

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
			if !strings.HasSuffix(toolsLayer.Content, wantFallbackFooter) {
				t.Fatalf("expected fail-closed tools footer %q, got:\n%s", wantFallbackFooter, toolsLayer.Content)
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

func TestAssemblerToolsLayerInjectsBundledSkillPathAndAlignedCommands(t *testing.T) {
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

	wantFooter := "- Full CLI reference & multi-step recipes: read `" + materializedPath + "` (or run `ello <command> --help`)."
	if !strings.HasSuffix(toolsLayer.Content, wantFooter) {
		t.Fatalf("tools layer must end with %q, got:\n%s", wantFooter, toolsLayer.Content)
	}
	if _, err := os.ReadFile(materializedPath); err != nil {
		t.Fatalf("materialized skill path %q is not readable: %v", materializedPath, err)
	}

	for _, wantCmd := range []string{
		"`ello whoami`",
		"`ello session show`",
		"`ello bot offer status <offer_id>`",
		"`ello items share <id> --with <bot> [--access read|write]`",
		"`ello ask list [--state pending|all]`",
		"`ello memory write --topic '<topic>' --content '...'`",
		"`ello mail send --to <bot|session> --kind <task|handoff|status|question> --body '...'`",
		"`--to <self>`",
		"`ello mail reply --to-msg <msg_id> --body '...'`",
		"`ello worktree release <id>`",
	} {
		if !strings.Contains(toolsLayer.Content, wantCmd) {
			t.Fatalf("tools layer missing aligned CLI reference %s:\n%s", wantCmd, toolsLayer.Content)
		}
	}

	// Unconfigured ElloHome falls back cleanly to relative skills/ello/SKILL.md.
	fallbackAsm := NewAssembler(Options{})
	fallbackRes, err := fallbackAsm.Assemble(context.Background(), Input{
		BotID:     "bot_01FALLBACK",
		BotName:   "Fallback Bot",
		SessionID: "sess_01FALLBACK",
	})
	if err != nil {
		t.Fatalf("Assemble(fallback): %v", err)
	}
	wantFallbackFooter := "- Full CLI reference & multi-step recipes: read `skills/ello/SKILL.md` (or run `ello <command> --help`)."
	if !strings.Contains(fallbackRes.FullText, wantFallbackFooter) {
		t.Fatalf("expected fallback skill path %q in prompt:\n%s", wantFallbackFooter, fallbackRes.FullText)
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
