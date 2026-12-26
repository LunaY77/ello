package files

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Workspace path sandbox helpers delegating syntax and reparse checks to pkg/safefs.
var vcsDirNames = map[string]struct{}{
	".git": {},
	".hg":  {},
	".svn": {},
	".jj":  {},
}

// ContainedPath holds a canonicalized, sandbox-verified workspace path.
type ContainedPath struct {
	RootReal string
	Logical  string
	Resolved string
	RelPosix string
}

// LogicalNoFollowTarget describes a path whose parent chain is strictly
// contained inside RootReal while the leaf symlink/junction is NOT followed.
type LogicalNoFollowTarget struct {
	RootReal    string
	ParentReal  string
	ParentPosix string
	Leaf        string
	LogicalPath string
	RelPosix    string
}

// IsVCSDirName reports whether name matches a forbidden VCS metadata directory.
func IsVCSDirName(name string) bool {
	_, ok := vcsDirNames[strings.ToLower(name)]
	return ok
}

// ContainsVCSSegment reports whether targetReal relative to rootReal contains
// any VCS metadata segment (.git/.hg/.svn/.jj).
func ContainsVCSSegment(rootReal, targetReal string) bool {
	rel, err := filepath.Rel(rootReal, targetReal)
	if err != nil || rel == "." {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if IsVCSDirName(part) {
			return true
		}
	}
	return false
}

// ResolveRootReal canonicalizes root (resolving symlinks and Windows NTFS
// Directory Junctions iteratively) and verifies that it exists as a directory.
func ResolveRootReal(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errno.ResourceNotFound.WithMessage("Worktree root not found.")
	}
	if err := wsgit.RejectNullBytes(root, "worktree_root"); err != nil {
		return "", err
	}
	realRoot, err := wsgit.CanonicalizePath(root)
	if err != nil {
		if errors.Is(err, errno.PathAccessDenied) {
			return "", err
		}
		return "", errno.ResourceNotFound.WithMessage("Worktree root not found.")
	}
	fi, statErr := os.Stat(realRoot)
	if statErr != nil || !fi.IsDir() {
		return "", errno.ResourceNotFound.WithMessage("Worktree root not found.").
			WithDetails(map[string]string{"entity": "worktree_root", "entity_id": root})
	}
	return realRoot, nil
}

// OpenSafeRoot opens Go 1.25 os.Root on a canonicalized directory path so all
// subsequent file I/O enforces kernel-level directory confinement.
func OpenSafeRoot(rootReal string) (*os.Root, error) {
	r, err := os.OpenRoot(rootReal)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errno.ResourceNotFound.WithMessage("Worktree root not found.").
				WithDetails(map[string]string{"entity": "worktree_root", "entity_id": rootReal})
		}
		return nil, errno.PathAccessDenied.WithMessage("Failed to open workspace root.").WithCause(err)
	}
	return r, nil
}

// ValidateWorkspaceRelSegments enforces cross-platform relative path syntax
// rules: forbids NUL bytes, backslashes, leading slashes, Windows extended
// prefixes, UNC, drive-relative paths, NTFS ADS, trailing dots/spaces, Windows
// reserved device names (including "CON .txt"), traversal "..", empty/".", and
// VCS metadata segments.
func ValidateWorkspaceRelSegments(rawPath string, allowRoot bool) ([]string, error) {
	if strings.ContainsRune(rawPath, '\x00') {
		return nil, errno.HardBlockedL3.WithMessage("Workspace path contains a NUL byte.").
			WithDetails(map[string]string{"path": rawPath})
	}
	if safefs.HasExtendedOrNTPrefix(rawPath) || safefs.IsUNCPath(rawPath) {
		return nil, errno.HardBlockedL3.WithMessage("Windows extended prefix or UNC path is forbidden.").
			WithDetails(map[string]string{"path": rawPath})
	}
	if safefs.IsWindowsDriveRelative(rawPath) || safefs.HasNTFSADS(rawPath) {
		return nil, errno.HardBlockedL3.WithMessage("Drive-relative path or NTFS ADS syntax is forbidden.").
			WithDetails(map[string]string{"path": rawPath})
	}
	if strings.ContainsRune(rawPath, '\\') {
		return nil, errno.InvalidWorkspacePath.WithMessage("Backslashes are not allowed.").
			WithDetails(map[string]string{"path": rawPath})
	}
	if strings.HasPrefix(rawPath, "/") {
		return nil, errno.HardBlockedL3.WithMessage("Absolute workspace paths are forbidden.").
			WithDetails(map[string]string{"path": rawPath})
	}
	cleaned := rawPath
	if allowRoot {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	if cleaned == "" || cleaned == "." {
		if allowRoot {
			return nil, nil
		}
		return nil, errno.InvalidWorkspacePath.WithMessage("File path must not be empty.").
			WithDetails(map[string]string{"path": rawPath})
	}
	if strings.HasSuffix(cleaned, "/") {
		return nil, errno.InvalidWorkspacePath.WithMessage("File path must not end with '/'.").
			WithDetails(map[string]string{"path": rawPath})
	}
	segments := strings.Split(cleaned, "/")
	for _, seg := range segments {
		if seg == ".." {
			return nil, errno.HardBlockedL3.WithMessage("Parent directory traversal ('..') is forbidden.").
				WithDetails(map[string]string{"path": rawPath})
		}
		if seg == "" || seg == "." {
			return nil, errno.InvalidWorkspacePath.WithMessage("Path must not contain empty or '.' segments.").
				WithDetails(map[string]string{"path": rawPath})
		}
		if IsVCSDirName(seg) {
			return nil, errno.HardBlockedL3.WithMessage(
				fmt.Sprintf("Access to VCS metadata directory %q is forbidden.", seg),
			).WithDetails(map[string]string{"path": rawPath, "segment": seg})
		}
		if safefs.HasTrailingDotOrSpace(seg) || safefs.IsWindowsReservedDeviceName(seg) || strings.ContainsRune(seg, ':') {
			return nil, errno.HardBlockedL3.WithMessage("Path segment uses forbidden Windows device name, trailing dot/space, or ADS colon.").
				WithDetails(map[string]string{"path": rawPath, "segment": seg})
		}
	}
	return segments, nil
}

// ResolveWorkspacePath resolves rawRelPath inside root while walking every
// ancestor segment with safefs.IsSymlinkOrReparsePoint +
// wsgit.ResolveLinkOrJunctionTarget (fail-closed on escaping, chained, or
// dangling symlinks/NTFS junctions) and rejecting any resolved VCS path.
func ResolveWorkspacePath(root, rawRelPath string, allowRoot bool) (ContainedPath, error) {
	return ResolveWorkspacePathWithElloHome(root, rawRelPath, allowRoot, "")
}

// ResolveWorkspacePathWithElloHome behaves like ResolveWorkspacePath while
// also guarding sensitive control-plane subtrees under explicit elloHome
// (for example a custom --data-dir).
func ResolveWorkspacePathWithElloHome(root, rawRelPath string, allowRoot bool, elloHome string) (ContainedPath, error) {
	rootReal, err := ResolveRootReal(root)
	if err != nil {
		return ContainedPath{}, err
	}
	segments, err := ValidateWorkspaceRelSegments(rawRelPath, allowRoot)
	if err != nil {
		return ContainedPath{}, err
	}
	if len(segments) == 0 {
		return ContainedPath{
			RootReal: rootReal,
			Logical:  rootReal,
			Resolved: rootReal,
			RelPosix: "",
		}, nil
	}
	elloHomes := CollectSensitiveElloHomes(elloHome)
	if IsSensitivePath(strings.Join(segments, "/"), nil) {
		return ContainedPath{}, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
			WithDetails(map[string]string{"path": rawRelPath})
	}
	logical := rootReal
	resolvedCur := rootReal
	for i, seg := range segments {
		logical = filepath.Join(logical, seg)
		stepPath := filepath.Join(resolvedCur, seg)
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(stepPath)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				rem := append([]string{resolvedCur}, segments[i:]...)
				restLogical := append([]string{logical}, segments[i+1:]...)
				resolvedMissing := filepath.Clean(filepath.Join(rem...))
				if IsSensitivePath(resolvedMissing, elloHomes) {
					return ContainedPath{}, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
						WithDetails(map[string]string{"path": rawRelPath})
				}
				return ContainedPath{
					RootReal: rootReal,
					Logical:  filepath.Clean(filepath.Join(restLogical...)),
					Resolved: resolvedMissing,
					RelPosix: strings.Join(segments, "/"),
				}, nil
			}
			return ContainedPath{}, errno.HardBlockedL3.WithMessage("Failed to inspect path component.").
				WithDetails(map[string]string{"path": rawRelPath}).WithCause(lErr)
		}
		if isLink {
			targetReal, rErr := wsgit.ResolveLinkOrJunctionTarget(stepPath)
			if rErr != nil || !wsgit.IsWithinRoot(rootReal, targetReal) {
				return ContainedPath{}, errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.").
					WithDetails(map[string]string{"path": rawRelPath})
			}
			if ContainsVCSSegment(rootReal, targetReal) {
				return ContainedPath{}, errno.HardBlockedL3.WithMessage("Resolved path enters forbidden VCS directory.").
					WithDetails(map[string]string{"path": rawRelPath})
			}
			if IsSensitivePath(targetReal, elloHomes) {
				return ContainedPath{}, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
					WithDetails(map[string]string{"path": rawRelPath})
			}
			resolvedCur = targetReal
			continue
		}
		if !wsgit.IsWithinRoot(rootReal, stepPath) {
			return ContainedPath{}, errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.").
				WithDetails(map[string]string{"path": rawRelPath})
		}
		resolvedCur = stepPath
	}
	if IsSensitivePath(resolvedCur, elloHomes) {
		return ContainedPath{}, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
			WithDetails(map[string]string{"path": rawRelPath})
	}
	return ContainedPath{
		RootReal: rootReal,
		Logical:  logical,
		Resolved: resolvedCur,
		RelPosix: strings.Join(segments, "/"),
	}, nil
}

// ResolveLogicalTargetNoFollowLeaf verifies the parent directory chain is
// contained inside root without following the final leaf symlink/junction.
func ResolveLogicalTargetNoFollowLeaf(root, rawRelPath string) (LogicalNoFollowTarget, error) {
	return ResolveLogicalTargetNoFollowLeafWithElloHome(root, rawRelPath, "")
}

// ResolveLogicalTargetNoFollowLeafWithElloHome verifies parent containment and
// custom ELLO_HOME sensitive-path guards without following the leaf symlink.
func ResolveLogicalTargetNoFollowLeafWithElloHome(root, rawRelPath, elloHome string) (LogicalNoFollowTarget, error) {
	rootReal, err := ResolveRootReal(root)
	if err != nil {
		return LogicalNoFollowTarget{}, err
	}
	segments, err := ValidateWorkspaceRelSegments(rawRelPath, false)
	if err != nil {
		return LogicalNoFollowTarget{}, err
	}
	if len(segments) == 0 {
		return LogicalNoFollowTarget{}, errno.HardBlockedL3.WithMessage(
			"Worktree root path cannot be modified or deleted.",
		).WithDetails(map[string]string{"path": rawRelPath})
	}
	parentRel := strings.Join(segments[:len(segments)-1], "/")
	parentContained, err := ResolveWorkspacePathWithElloHome(rootReal, parentRel, true, elloHome)
	if err != nil {
		return LogicalNoFollowTarget{}, err
	}
	leaf := segments[len(segments)-1]
	logicalPath := filepath.Join(parentContained.Resolved, leaf)
	if IsSensitivePath(logicalPath, CollectSensitiveElloHomes(elloHome)) {
		return LogicalNoFollowTarget{}, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
			WithDetails(map[string]string{"path": rawRelPath})
	}
	return LogicalNoFollowTarget{
		RootReal:    rootReal,
		ParentReal:  parentContained.Resolved,
		ParentPosix: parentContained.RelPosix,
		Leaf:        leaf,
		LogicalPath: logicalPath,
		RelPosix:    strings.Join(segments, "/"),
	}, nil
}

// CanonicalRelFromResolved computes the slash-separated relative path of
// resolved inside rootReal so callers can operate via os.Root on the canonical
// destination.
func CanonicalRelFromResolved(rootReal, resolved string) (string, error) {
	if !wsgit.IsWithinRoot(rootReal, resolved) {
		return "", errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.")
	}
	rel, err := filepath.Rel(rootReal, resolved)
	if err != nil {
		return "", errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.")
	}
	slash := filepath.ToSlash(rel)
	if slash == "." || slash == "" {
		return ".", nil
	}
	if slash == ".." || strings.HasPrefix(slash, "../") {
		return "", errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.")
	}
	return slash, nil
}

// AtomicWriteInRoot writes payload to a freshly created temporary sibling file
// inside root, syncs it, preserves perm, and atomically renames it onto relPath.
func AtomicWriteInRoot(root *os.Root, relPath string, payload []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o644
	}
	tmpName, err := makeTempSiblingRel(relPath)
	if err != nil {
		return err
	}
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return fmt.Errorf("create temp file in root: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpName)
		}
	}()
	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	_ = root.Chmod(tmpName, perm)
	if err := root.Rename(tmpName, relPath); err != nil {
		return fmt.Errorf("atomic rename into %q: %w", relPath, err)
	}
	cleanup = false
	return nil
}

func makeTempSiblingRel(relPath string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate temp suffix: %w", err)
	}
	name := ".ello-tmp-" + hex.EncodeToString(buf[:])
	idx := strings.LastIndex(relPath, "/")
	if idx < 0 {
		return name, nil
	}
	return relPath[:idx+1] + name, nil
}
