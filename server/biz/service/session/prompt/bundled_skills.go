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
	// FallbackBundledSkillPath is injected into the Tools prompt layer when no
	// Ello home directory is configured.
	FallbackBundledSkillPath = "skills/ello/SKILL.md"

	bundledEmbedRoot  = "bundled/ello"
	bundledTargetRoot = "skills/ello"
	bundledDirPerm    = fs.FileMode(0o755)
	bundledFilePerm   = fs.FileMode(0o644)
)

//go:embed bundled/ello
var bundledElloSkillFS embed.FS

// BundledSkillPath returns the canonical absolute path to the materialized
// official Ello CLI skill document under elloHome, or FallbackBundledSkillPath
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
		if _, absSkill, resErr := sb.Resolve(path.Join(bundledTargetRoot, "SKILL.md"), false); resErr == nil {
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

// EnsureBundledSkills materializes the embedded official Ello skill bundle
// (`SKILL.md` and `references/*.md`) atomically into `$ELLO_HOME/skills/ello/`
// and returns the canonical absolute path to `$ELLO_HOME/skills/ello/SKILL.md`.
//
// Security & idempotency invariants:
//   - Confines all directory creation and writes inside `$ELLO_HOME` via
//     pkg/safefs (Go 1.25 os.OpenRoot + symlink and Windows NTFS Directory
//     Junction rejection across every path component).
//   - Only touches files under `$ELLO_HOME/skills/ello/`; user-defined skills
//     under sibling `$ELLO_HOME/skills/<other>/` directories and sensitive home
//     files (`ello.db`, `api.token`) are never inspected or modified.
//   - Uses 0755 directory permissions and 0644 file permissions via atomic
//     temp-file replacement, skipping files whose on-disk bytes already match
//     the embedded payload so restarts incur zero unnecessary writes.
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
	if err := ensureSafeSubdir(sb, bundledTargetRoot); err != nil {
		return "", err
	}

	if err := fs.WalkDir(bundledElloSkillFS, bundledEmbedRoot, func(embedPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel := strings.TrimPrefix(embedPath, bundledEmbedRoot)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			return nil
		}
		targetRel := path.Join(bundledTargetRoot, rel)
		if d.IsDir() {
			return ensureSafeSubdir(sb, targetRel)
		}
		data, err := bundledElloSkillFS.ReadFile(embedPath)
		if err != nil {
			return fmt.Errorf("read embedded skill %s: %w", embedPath, err)
		}
		return syncBundledFile(sb, targetRel, data)
	}); err != nil {
		return "", err
	}

	return filepath.Join(sb.RootDir(), "skills", "ello", "SKILL.md"), nil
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
