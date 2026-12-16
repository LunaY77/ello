package workspacert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// CreateDir safely creates a directory inside worktreeID via os.Root.
func (s *FileService) CreateDir(ctx context.Context, worktreeID string, in CreateDirInput) (*DirectoryCreateResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return s.CreateDirAt(ctx, root, in)
}

// CreateDirAt safely creates a directory inside root via os.Root.
func (s *FileService) CreateDirAt(ctx context.Context, root string, in CreateDirInput) (*DirectoryCreateResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	unlock := s.lockPath(canonicalLockKey(root, in.Path))
	defer unlock()

	contained, err := ResolveWorkspacePath(root, in.Path, false)
	if err != nil {
		return nil, err
	}
	if _, lErr := os.Lstat(contained.Logical); lErr == nil {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Path %q already exists.", contained.RelPosix)).
			WithDetails(map[string]string{"path": contained.RelPosix})
	}

	osRoot, err := OpenSafeRoot(contained.RootReal)
	if err != nil {
		return nil, err
	}
	defer func() { _ = osRoot.Close() }()

	rel, err := CanonicalRelFromResolved(contained.RootReal, contained.Resolved)
	if err != nil {
		return nil, err
	}
	if _, sErr := osRoot.Lstat(rel); sErr == nil {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Path %q already exists.", contained.RelPosix)).
			WithDetails(map[string]string{"path": contained.RelPosix})
	}
	if err := prepareCreateParentInRoot(osRoot, rel, contained.RelPosix, in.Parents); err != nil {
		return nil, err
	}
	if mkErr := osRoot.Mkdir(rel, 0o755); mkErr != nil {
		if errors.Is(mkErr, os.ErrExist) {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Path %q already exists.", contained.RelPosix)).
				WithDetails(map[string]string{"path": contained.RelPosix})
		}
		return nil, errno.InvalidPathKind.WithMessage("Failed to create directory.").WithCause(mkErr)
	}
	return &DirectoryCreateResponse{Path: contained.RelPosix, Kind: "dir"}, nil
}

// RenamePath renames or moves a file/directory/symlink inside worktreeID.
func (s *FileService) RenamePath(ctx context.Context, worktreeID string, in RenamePathInput) (*RenamePathResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return s.RenamePathAt(ctx, root, in)
}

// RenamePathAt performs a bidirectionally verified rename inside root via os.Root.
func (s *FileService) RenamePathAt(ctx context.Context, root string, in RenamePathInput) (*RenamePathResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	unlock := s.lockTwoPaths(canonicalLockKey(root, in.SrcPath), canonicalLockKey(root, in.DstPath))
	defer unlock()

	srcTarget, err := ResolveLogicalTargetNoFollowLeaf(root, in.SrcPath)
	if err != nil {
		return nil, err
	}
	dstTarget, err := ResolveLogicalTargetNoFollowLeaf(root, in.DstPath)
	if err != nil {
		return nil, err
	}
	if srcTarget.RelPosix == dstTarget.RelPosix {
		return nil, errno.InvalidWorkspacePath.WithMessage("Source and destination paths must differ.").
			WithDetails(map[string]string{"path": in.DstPath})
	}
	if strings.HasPrefix(dstTarget.RelPosix, srcTarget.RelPosix+"/") {
		return nil, errno.InvalidWorkspacePath.WithMessage("Cannot move a directory into itself.").
			WithDetails(map[string]string{"path": in.DstPath})
	}

	osRoot, err := OpenSafeRoot(srcTarget.RootReal)
	if err != nil {
		return nil, err
	}
	defer func() { _ = osRoot.Close() }()

	srcRel, err := CanonicalRelFromResolved(srcTarget.RootReal, srcTarget.LogicalPath)
	if err != nil {
		return nil, err
	}
	dstRel, err := CanonicalRelFromResolved(dstTarget.RootReal, dstTarget.LogicalPath)
	if err != nil {
		return nil, err
	}
	kind, err := s.validateRenameEndpoints(osRoot, root, in.SrcPath, srcTarget, dstTarget, srcRel, dstRel, in.Overwrite)
	if err != nil {
		return nil, err
	}
	if err := osRoot.Rename(srcRel, dstRel); err != nil {
		return nil, fmt.Errorf("rename %q -> %q: %w", srcTarget.RelPosix, dstTarget.RelPosix, err)
	}
	return &RenamePathResponse{
		SrcPath: srcTarget.RelPosix,
		DstPath: dstTarget.RelPosix,
		Kind:    kind,
	}, nil
}

func (s *FileService) validateRenameEndpoints(
	osRoot *os.Root,
	root, rawSrc string,
	srcTarget, dstTarget LogicalNoFollowTarget,
	srcRel, dstRel string,
	overwrite bool,
) (string, error) {
	srcInfo, err := osRoot.Lstat(srcRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errno.ResourceNotFound.WithMessage("Source path not found.").
				WithDetails(map[string]string{"entity": "path", "entity_id": srcTarget.RelPosix})
		}
		return "", err
	}
	isLink, lErr := workspace.IsSymlinkOrReparsePoint(srcTarget.LogicalPath)
	if lErr != nil {
		return "", errno.HardBlockedL3.WithMessage("Failed to inspect source path.").
			WithDetails(map[string]string{"path": srcTarget.RelPosix}).WithCause(lErr)
	}
	if isLink {
		return "", errno.HardBlockedL3.WithMessage("Renaming symlinks or NTFS junctions is forbidden.").
			WithDetails(map[string]string{"path": srcTarget.RelPosix})
	}
	if _, cErr := ResolveWorkspacePath(root, rawSrc, false); cErr != nil {
		return "", cErr
	}
	if err := ensureParentDirExistsInRoot(osRoot, dstRel, dstTarget.RelPosix); err != nil {
		return "", err
	}
	if err := validateRenameDestination(osRoot, dstTarget, dstRel, overwrite); err != nil {
		return "", err
	}
	if srcInfo.IsDir() {
		return "dir", nil
	}
	return "file", nil
}

func validateRenameDestination(
	osRoot *os.Root,
	dstTarget LogicalNoFollowTarget,
	dstRel string,
	overwrite bool,
) error {
	dstInfo, dErr := osRoot.Lstat(dstRel)
	if dErr != nil {
		if errors.Is(dErr, os.ErrNotExist) {
			return nil
		}
		return errno.HardBlockedL3.WithMessage("Failed to inspect destination path.").
			WithDetails(map[string]string{"dst_path": dstTarget.RelPosix}).WithCause(dErr)
	}
	dstIsLink, dlErr := workspace.IsSymlinkOrReparsePoint(dstTarget.LogicalPath)
	if dlErr != nil {
		return errno.HardBlockedL3.WithMessage("Failed to inspect destination path.").
			WithDetails(map[string]string{"dst_path": dstTarget.RelPosix}).WithCause(dlErr)
	}
	if dstIsLink {
		return errno.HardBlockedL3.WithMessage(
			fmt.Sprintf("Overwriting symlink or NTFS junction %q is forbidden.", dstTarget.RelPosix),
		).WithDetails(map[string]string{"dst_path": dstTarget.RelPosix})
	}
	if !overwrite {
		return errno.Conflict.WithMessage(fmt.Sprintf("Destination path %q already exists.", dstTarget.RelPosix)).
			WithDetails(map[string]string{"dst_path": dstTarget.RelPosix})
	}
	if dstInfo.IsDir() {
		return errno.Conflict.WithMessage(fmt.Sprintf("Cannot overwrite existing directory %q.", dstTarget.RelPosix)).
			WithDetails(map[string]string{"dst_path": dstTarget.RelPosix})
	}
	return nil
}

// DeletePath safely deletes a file, symlink/junction, or directory inside worktreeID.
func (s *FileService) DeletePath(ctx context.Context, worktreeID string, in DeletePathInput) error {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return err
	}
	return s.DeletePathAt(ctx, root, in)
}

// DeletePathAt deletes a file (with required expected_etag), symlink/NTFS
// junction (removing only the link itself), or directory (requiring recursive
// for non-empty dirs and bounding deleted nodes to MaxDeleteNodes).
func (s *FileService) DeletePathAt(ctx context.Context, root string, in DeletePathInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	unlock := s.lockPath(canonicalLockKey(root, in.Path))
	defer unlock()

	target, err := ResolveLogicalTargetNoFollowLeaf(root, in.Path)
	if err != nil {
		return err
	}
	osRoot, err := OpenSafeRoot(target.RootReal)
	if err != nil {
		return err
	}
	defer func() { _ = osRoot.Close() }()

	rel, err := CanonicalRelFromResolved(target.RootReal, target.LogicalPath)
	if err != nil {
		return err
	}
	lst, err := osRoot.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errno.ResourceNotFound.WithMessage("Path not found.").
				WithDetails(map[string]string{"entity": "path", "entity_id": target.RelPosix})
		}
		return err
	}

	isLink, lErr := workspace.IsSymlinkOrReparsePoint(target.LogicalPath)
	if lErr != nil {
		return errno.HardBlockedL3.WithMessage("Failed to inspect path for deletion.").
			WithDetails(map[string]string{"path": target.RelPosix}).WithCause(lErr)
	}
	if isLink {
		// Remove ONLY the symlink or Windows NTFS Directory Junction itself,
		// never following into external targets.
		return osRoot.Remove(rel)
	}

	if _, cErr := ResolveWorkspacePath(root, in.Path, false); cErr != nil {
		return cErr
	}
	if lst.Mode().IsRegular() {
		return deleteRegularFileInRoot(osRoot, rel, target.RelPosix, in.ExpectedETag)
	}
	if lst.IsDir() {
		maxNodes := in.MaxDeleteNodes
		if maxNodes <= 0 {
			maxNodes = s.cfg.MaxDeleteNodes
		}
		return deleteDirectoryInRoot(osRoot, target.RootReal, rel, target.RelPosix, in.Recursive, maxNodes)
	}
	return errno.InvalidPathKind.WithMessage("Unsupported file kind for deletion.").
		WithDetails(map[string]string{"path": target.RelPosix, "expected": "file_or_dir", "actual": "special"})
}

func deleteRegularFileInRoot(osRoot *os.Root, rel, relPosix string, expectedETag *string) error {
	if expectedETag == nil || strings.TrimSpace(*expectedETag) == "" {
		return errno.InvalidRequest.WithMessage("expected_etag is required when deleting a file.").
			WithDetails(map[string]string{"path": relPosix})
	}
	f, err := osRoot.Open(rel)
	if err != nil {
		return mapFileStatError(err, relPosix)
	}
	currentETag, hErr := HashReaderETag(f)
	_ = f.Close()
	if hErr != nil {
		return fmt.Errorf("hash file for delete %q: %w", relPosix, hErr)
	}
	if currentETag != *expectedETag {
		return errno.EtagConflict.WithDetails(map[string]string{
			"path":          relPosix,
			"expected_etag": *expectedETag,
			"current_etag":  currentETag,
		})
	}
	return osRoot.Remove(rel)
}

func deleteDirectoryInRoot(
	osRoot *os.Root,
	rootReal, rel, relPosix string,
	recursive bool,
	maxNodes int,
) error {
	dirAbs := filepath.Join(rootReal, filepath.FromSlash(rel))
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return err
	}
	if len(entries) > 0 && !recursive {
		return errno.Conflict.WithMessage(
			fmt.Sprintf("Directory %q is not empty; pass recursive=true to delete.", relPosix),
		).WithDetails(map[string]string{"path": relPosix})
	}
	if len(entries) == 0 {
		return osRoot.Remove(rel)
	}
	files, dirs, err := collectDirTreeNoFollow(rootReal, rel, maxNodes)
	if err != nil {
		return err
	}
	for _, fRel := range files {
		if rErr := osRoot.Remove(fRel); rErr != nil {
			return fmt.Errorf("remove file %q: %w", fRel, rErr)
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if rErr := osRoot.Remove(dirs[i]); rErr != nil {
			return fmt.Errorf("remove dir %q: %w", dirs[i], rErr)
		}
	}
	return nil
}

type deleteEntryClass uint8

const (
	deleteEntrySkip deleteEntryClass = iota
	deleteEntryUnlink
	deleteEntryDescendDir
)

func classifyDeleteEntryNoFollow(childAbs, childRel string, entry os.DirEntry) (deleteEntryClass, error) {
	isLink, lErr := workspace.IsSymlinkOrReparsePoint(childAbs)
	if lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			return deleteEntrySkip, nil
		}
		return deleteEntrySkip, errno.HardBlockedL3.WithMessage("Failed to inspect directory entry for deletion.").
			WithDetails(map[string]string{"path": childRel}).WithCause(lErr)
	}
	if isLink {
		// Never descend into symlinks or Windows NTFS junctions; unlink only the entry itself.
		return deleteEntryUnlink, nil
	}
	if entry.IsDir() {
		return deleteEntryDescendDir, nil
	}
	return deleteEntryUnlink, nil
}

func collectDirTreeNoFollow(rootReal, rootRel string, maxNodes int) ([]string, []string, error) {
	files := make([]string, 0, 16)
	dirs := []string{rootRel}
	stack := []string{rootRel}
	totalNodes := 1

	for len(stack) > 0 {
		curRel := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		curAbs := filepath.Join(rootReal, filepath.FromSlash(curRel))
		entries, err := os.ReadDir(curAbs)
		if err != nil {
			return nil, nil, err
		}
		for _, entry := range entries {
			totalNodes++
			if totalNodes > maxNodes {
				return nil, nil, errno.InvalidRequest.WithMessage(
					fmt.Sprintf("Recursive delete exceeds safety limit of %d nodes.", maxNodes),
				).WithDetails(map[string]string{"max_delete_nodes": strconv.Itoa(maxNodes)})
			}
			childRel := curRel + "/" + entry.Name()
			class, cErr := classifyDeleteEntryNoFollow(filepath.Join(curAbs, entry.Name()), childRel, entry)
			if cErr != nil {
				return nil, nil, cErr
			}
			switch class {
			case deleteEntryDescendDir:
				dirs = append(dirs, childRel)
				stack = append(stack, childRel)
			case deleteEntryUnlink:
				files = append(files, childRel)
			}
		}
	}
	return files, dirs, nil
}
