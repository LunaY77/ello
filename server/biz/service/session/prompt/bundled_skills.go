package prompt

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	// FallbackBundledSkillPath is returned by BundledSkillPath when no Ello
	// home directory is configured or when path safety checks reject the home.
	FallbackBundledSkillPath = "skills/ello/SKILL.md"

	bundledEmbedRoot = "bundled"
	bundledDirPerm   = fs.FileMode(0o755)
	bundledFilePerm  = fs.FileMode(0o644)
)

var bundledSkillTopics = []string{"ello", "ello-help"}

//go:embed bundled/ello/SKILL.md bundled/ello-help/SKILL.md
var bundledElloSkillFS embed.FS

// BundledSkillPath returns the canonical absolute path to the materialized
// official Ello CLI skill stub under elloHome, or FallbackBundledSkillPath
// when elloHome is empty or any path component fails safety validation.
func BundledSkillPath(elloHome string) string {
	trimmed := strings.TrimSpace(elloHome)
	if trimmed == "" {
		return FallbackBundledSkillPath
	}
	if err := safefs.ValidateSecretFilePath(trimmed); err != nil {
		return FallbackBundledSkillPath
	}
	absHome, err := filepath.Abs(trimmed)
	if err != nil {
		return FallbackBundledSkillPath
	}
	if err := safefs.AssertSafeParentDirChain(filepath.Dir(absHome)); err != nil {
		return FallbackBundledSkillPath
	}
	fi, statErr := os.Lstat(absHome)
	if statErr == nil {
		if safefs.AssertNotReparseOrSymlink(absHome, fi) != nil || !fi.IsDir() {
			return FallbackBundledSkillPath
		}
		sb, openErr := safefs.Open(absHome)
		if openErr != nil {
			return FallbackBundledSkillPath
		}
		defer func() { _ = sb.Close() }()
		if _, absSkill, resErr := sb.Resolve("skills/ello/SKILL.md", false); resErr == nil {
			return absSkill
		}
		return FallbackBundledSkillPath
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return FallbackBundledSkillPath
	}
	if isLink, rErr := safefs.IsSymlinkOrReparsePoint(absHome); rErr == nil && isLink {
		return FallbackBundledSkillPath
	}
	return filepath.Join(filepath.Clean(absHome), "skills", "ello", "SKILL.md")
}

// EnsureBundledSkills materializes the two minimal generated official skill
// stubs (`skills/ello/SKILL.md` and `skills/ello-help/SKILL.md`) atomically
// under `$ELLO_HOME/skills/` and returns the canonical absolute path to
// `$ELLO_HOME/skills/ello/SKILL.md`.
//
// Security & idempotency invariants:
//   - Confines all directory creation, writes, and stray static reference
//     cleanup inside `$ELLO_HOME` via pkg/safefs (Go 1.25 os.OpenRoot +
//     symlink and Windows NTFS Directory Junction rejection across every path
//     component).
//   - Only touches `$ELLO_HOME/skills/ello/` and `$ELLO_HOME/skills/ello-help/`;
//     user-defined skills under sibling `$ELLO_HOME/skills/<other>/` and
//     sensitive home files (`ello.db`, `api.token`) are never inspected or modified.
//   - Uses 0755 directory permissions and 0644 file permissions via atomic
//     temp-file replacement, skipping files whose on-disk bytes already match
//     the embedded stub so restarts incur zero unnecessary writes.
func EnsureBundledSkills(elloHome string) (string, error) {
	trimmed := strings.TrimSpace(elloHome)
	if trimmed == "" {
		return "", fmt.Errorf("%w: ello home directory must not be empty", safefs.ErrUnsafePath)
	}
	if err := safefs.ValidateSecretFilePath(trimmed); err != nil {
		return "", fmt.Errorf("validate ello home path: %w", err)
	}
	absHome, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve ello home path: %w", err)
	}
	if err := ensureSafeRootDir(absHome); err != nil {
		return "", err
	}

	sb, err := safefs.Open(absHome)
	if err != nil {
		return "", fmt.Errorf("open ello home sandbox: %w", err)
	}
	defer func() { _ = sb.Close() }()

	if err := ensureSafeSubdir(sb, "skills"); err != nil {
		return "", err
	}
	for _, topic := range bundledSkillTopics {
		targetDir := path.Join("skills", topic)
		if err := ensureSafeSubdir(sb, targetDir); err != nil {
			return "", err
		}
		embedPath := path.Join(bundledEmbedRoot, topic, "SKILL.md")
		data, readErr := bundledElloSkillFS.ReadFile(embedPath)
		if readErr != nil {
			return "", fmt.Errorf("read embedded skill %s: %w", embedPath, readErr)
		}
		if err := syncBundledFile(sb, path.Join(targetDir, "SKILL.md"), data); err != nil {
			return "", err
		}
	}

	if err := removeStaleBundledReferences(sb, "skills/ello/references"); err != nil {
		return "", err
	}

	return filepath.Join(sb.RootDir(), "skills", "ello", "SKILL.md"), nil
}

// removeStaleBundledReferences cleans up static markdown files previously
// materialized under `$ELLO_HOME/skills/ello/references` without ever
// traversing symlinks or Windows NTFS Directory Junctions.
func removeStaleBundledReferences(sb *safefs.Sandbox, relSlash string) error {
	_, absDir, err := sb.Resolve(relSlash, false)
	if err != nil {
		return fmt.Errorf("validate stale bundled references dir %q: %w", relSlash, err)
	}
	fi, statErr := os.Lstat(absDir)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lstat stale bundled references dir %q: %w", relSlash, statErr)
	}
	if linkErr := safefs.AssertNotReparseOrSymlink(absDir, fi); linkErr != nil {
		return fmt.Errorf("stale bundled references dir %q: %w", relSlash, linkErr)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: bundled references path %q is not a directory", safefs.ErrUnsafePath, relSlash)
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return fmt.Errorf("read stale bundled references dir %q: %w", relSlash, err)
	}
	for _, entry := range entries {
		childRel := path.Join(relSlash, entry.Name())
		_, childAbs, rErr := sb.Resolve(childRel, false)
		if rErr != nil {
			return fmt.Errorf("validate stale bundled reference %q: %w", childRel, rErr)
		}
		cfi, cErr := os.Lstat(childAbs)
		if cErr != nil {
			return fmt.Errorf("lstat stale bundled reference %q: %w", childRel, cErr)
		}
		if linkErr := safefs.AssertNotReparseOrSymlink(childAbs, cfi); linkErr != nil {
			return fmt.Errorf("stale bundled reference %q: %w", childRel, linkErr)
		}
		if cfi.IsDir() {
			return fmt.Errorf("%w: unexpected subdirectory %q in bundled references", safefs.ErrUnsafePath, childRel)
		}
		if err := sb.OSRoot().Remove(childRel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale bundled reference %q: %w", childRel, err)
		}
	}
	if err := sb.OSRoot().Remove(relSlash); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale bundled references dir %q: %w", relSlash, err)
	}
	return nil
}

func ensureSafeRootDir(absHome string) error {
	// Always validate every existing ancestor before inspecting absHome itself so
	// an existing directory nested under a symlink or NTFS Directory Junction
	// parent can never bypass confinement.
	if err := safefs.AssertSafeParentDirChain(filepath.Dir(absHome)); err != nil {
		return fmt.Errorf("validate ello home parent chain: %w", err)
	}
	fi, err := os.Lstat(absHome)
	if err == nil {
		if linkErr := safefs.AssertNotReparseOrSymlink(absHome, fi); linkErr != nil {
			return fmt.Errorf("ello home must not be a symlink or junction: %w", linkErr)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%w: ello home is not a directory: %s", safefs.ErrUnsafePath, absHome)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat ello home: %w", err)
	}
	if isLink, rErr := safefs.IsSymlinkOrReparsePoint(absHome); rErr == nil && isLink {
		return fmt.Errorf("%w: ello home is a dangling symlink or junction: %s", safefs.ErrUnsafePath, absHome)
	}
	if err := os.MkdirAll(absHome, bundledDirPerm); err != nil {
		return fmt.Errorf("create ello home directory: %w", err)
	}
	return nil
}

func ensureSafeSubdir(sb *safefs.Sandbox, relSlash string) error {
	_, absDir, err := sb.Resolve(relSlash, false)
	if err != nil {
		return fmt.Errorf("validate bundled skill directory %q: %w", relSlash, err)
	}
	fi, statErr := os.Lstat(absDir)
	if statErr == nil {
		if linkErr := safefs.AssertNotReparseOrSymlink(absDir, fi); linkErr != nil {
			return fmt.Errorf("bundled skill directory %q: %w", relSlash, linkErr)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%w: bundled skill path %q is not a directory", safefs.ErrUnsafePath, relSlash)
		}
		return nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("lstat bundled skill directory %q: %w", relSlash, statErr)
	}
	if err := sb.OSRoot().Mkdir(relSlash, bundledDirPerm); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("mkdir bundled skill directory %q: %w", relSlash, err)
	}
	if runtime.GOOS != "windows" {
		if err := sb.OSRoot().Chmod(relSlash, bundledDirPerm); err != nil {
			return fmt.Errorf("chmod bundled skill directory %q: %w", relSlash, err)
		}
	}
	return nil
}

func syncBundledFile(sb *safefs.Sandbox, relSlash string, want []byte) error {
	_, absPath, err := sb.Resolve(relSlash, false)
	if err != nil {
		return fmt.Errorf("validate bundled skill file %q: %w", relSlash, err)
	}
	fi, statErr := os.Lstat(absPath)
	if statErr == nil {
		if regErr := safefs.AssertSafeRegularFile(absPath, fi); regErr != nil {
			return fmt.Errorf("bundled skill file %q: %w", relSlash, regErr)
		}
		existing, readErr := sb.OSRoot().ReadFile(relSlash)
		if readErr == nil && bytes.Equal(existing, want) {
			return nil
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("lstat bundled skill file %q: %w", relSlash, statErr)
	}
	if err := safefs.ReplaceFileAtomic(absPath, want, bundledFilePerm, false); err != nil {
		return fmt.Errorf("write bundled skill file %q: %w", relSlash, err)
	}
	return nil
}
