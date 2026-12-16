package workspacert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// ReadFile safely reads a single file inside worktreeID via os.Root.
func (s *FileService) ReadFile(ctx context.Context, worktreeID string, in ReadFileInput) (*FileContentResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return s.ReadFileAt(ctx, root, in)
}

// ReadFileAt reads a single file inside root via Go 1.25 os.Root with binary
// sniffing, UTF-8 verification, 2MB size guard, and strong ETag computation.
func (s *FileService) ReadFileAt(ctx context.Context, root string, in ReadFileInput) (*FileContentResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	contained, err := ResolveWorkspacePath(root, in.Path, false)
	if err != nil {
		return nil, err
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
	fi, statErr := osRoot.Stat(rel)
	if statErr != nil {
		return nil, mapFileStatError(statErr, contained.RelPosix)
	}
	if err := validateRegularFileKind(fi, contained.RelPosix); err != nil {
		return nil, err
	}
	if fi.Size() > s.cfg.MaxFileBytes {
		if !in.AllowTruncated {
			return nil, fileTooLargeErr(contained.RelPosix, fi.Size(), s.cfg.MaxFileBytes)
		}
		return s.readTruncatedPreview(osRoot, rel, contained.RelPosix, fi.Size())
	}
	return s.readBoundedFile(osRoot, rel, contained.RelPosix)
}

func mapFileStatError(err error, relPosix string) error {
	if errors.Is(err, os.ErrNotExist) {
		return errno.ResourceNotFound.WithMessage("File not found.").
			WithDetails(map[string]string{"entity": "file", "entity_id": relPosix})
	}
	return errno.InvalidWorkspacePath.WithMessage(err.Error()).WithDetails(map[string]string{"path": relPosix})
}

func validateRegularFileKind(fi os.FileInfo, relPosix string) error {
	if fi.IsDir() {
		return errno.InvalidPathKind.WithMessage("Expected a regular file, got a directory.").
			WithDetails(map[string]string{"path": relPosix, "expected": "file", "actual": "dir"})
	}
	if !fi.Mode().IsRegular() {
		return errno.InvalidPathKind.WithMessage("Expected a regular file, got a special file.").
			WithDetails(map[string]string{"path": relPosix, "expected": "file", "actual": "special"})
	}
	return nil
}

func fileTooLargeErr(relPosix string, sizeBytes, maxBytes int64) error {
	return errno.FileTooLarge.WithMessage(
		fmt.Sprintf("File %q (%d bytes) exceeds maximum limit (%d bytes).", relPosix, sizeBytes, maxBytes),
	).WithDetails(map[string]string{
		"path":       relPosix,
		"size_bytes": strconv.FormatInt(sizeBytes, 10),
		"max_bytes":  strconv.FormatInt(maxBytes, 10),
	})
}

func (s *FileService) readTruncatedPreview(osRoot *os.Root, rel, relPosix string, sizeBytes int64) (*FileContentResponse, error) {
	f, err := osRoot.Open(rel)
	if err != nil {
		return nil, mapFileStatError(err, relPosix)
	}
	defer func() { _ = f.Close() }()

	previewRaw, err := io.ReadAll(io.LimitReader(f, s.cfg.PreviewBytes))
	if err != nil {
		return nil, fmt.Errorf("read file preview %q: %w", relPosix, err)
	}
	sample := previewRaw
	if len(sample) > BinarySniffBytes {
		sample = sample[:BinarySniffBytes]
	}
	isBin := IsBinarySample(sample, true)
	var content *string
	if !isBin {
		str := strings.ToValidUTF8(string(previewRaw), "\uFFFD")
		content = &str
	}
	return &FileContentResponse{
		Path:      relPosix,
		Language:  DetectLanguage(relPosix, isBin),
		ETag:      "",
		SizeBytes: sizeBytes,
		IsBinary:  isBin,
		Truncated: true,
		Content:   content,
	}, nil
}

func (s *FileService) readBoundedFile(osRoot *os.Root, rel, relPosix string) (*FileContentResponse, error) {
	f, err := osRoot.Open(rel)
	if err != nil {
		return nil, mapFileStatError(err, relPosix)
	}
	defer func() { _ = f.Close() }()

	rawBytes, err := io.ReadAll(io.LimitReader(f, s.cfg.MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read file %q: %w", relPosix, err)
	}
	if int64(len(rawBytes)) > s.cfg.MaxFileBytes {
		return nil, fileTooLargeErr(relPosix, int64(len(rawBytes)), s.cfg.MaxFileBytes)
	}

	etag := ComputeETag(rawBytes)
	sample := rawBytes
	isPartial := false
	if len(sample) > BinarySniffBytes {
		sample = sample[:BinarySniffBytes]
		isPartial = true
	}
	isBin := IsBinarySample(sample, isPartial)
	var content *string
	if !isBin {
		if !utf8.Valid(rawBytes) {
			isBin = true
		} else {
			str := string(rawBytes)
			content = &str
		}
	}
	return &FileContentResponse{
		Path:      relPosix,
		Language:  DetectLanguage(relPosix, isBin),
		ETag:      etag,
		SizeBytes: int64(len(rawBytes)),
		IsBinary:  isBin,
		Truncated: false,
		Content:   content,
	}, nil
}

// WriteFile verifies expected_etag and atomically writes content via os.Root.
func (s *FileService) WriteFile(ctx context.Context, worktreeID string, in WriteFileInput) (*FileContentResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return s.WriteFileAt(ctx, root, in)
}

// WriteFileAt verifies expected_etag and atomically replaces a file inside root.
func (s *FileService) WriteFileAt(ctx context.Context, root string, in WriteFileInput) (*FileContentResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	unlock := s.lockPath(canonicalLockKey(root, in.Path))
	defer unlock()

	contained, err := ResolveWorkspacePath(root, in.Path, false)
	if err != nil {
		return nil, err
	}
	payload := []byte(in.Content)
	if int64(len(payload)) > s.cfg.MaxFileBytes {
		return nil, fileTooLargeErr(contained.RelPosix, int64(len(payload)), s.cfg.MaxFileBytes)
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
	perm, err := s.checkWriteTargetETag(osRoot, rel, contained.RelPosix, in.ExpectedETag)
	if err != nil {
		return nil, err
	}
	if err := AtomicWriteInRoot(osRoot, rel, payload, perm); err != nil {
		return nil, fmt.Errorf("atomic write %q: %w", contained.RelPosix, err)
	}
	text := in.Content
	return &FileContentResponse{
		Path:      contained.RelPosix,
		Language:  DetectLanguage(contained.RelPosix, false),
		ETag:      ComputeETag(payload),
		SizeBytes: int64(len(payload)),
		IsBinary:  false,
		Truncated: false,
		Content:   &text,
	}, nil
}

func (s *FileService) checkWriteTargetETag(
	osRoot *os.Root,
	rel, relPosix, expectedETag string,
) (os.FileMode, error) {
	fi, statErr := osRoot.Stat(rel)
	if statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return 0, mapFileStatError(statErr, relPosix)
		}
		if expectedETag != "" {
			return 0, errno.ResourceNotFound.WithMessage("File not found.").
				WithDetails(map[string]string{"entity": "file", "entity_id": relPosix})
		}
		if err := ensureParentDirExistsInRoot(osRoot, rel, relPosix); err != nil {
			return 0, err
		}
		return 0o644, nil
	}
	if err := validateRegularFileKind(fi, relPosix); err != nil {
		return 0, err
	}
	f, err := osRoot.Open(rel)
	if err != nil {
		return 0, mapFileStatError(err, relPosix)
	}
	currentETag, hErr := HashReaderETag(f)
	_ = f.Close()
	if hErr != nil {
		return 0, fmt.Errorf("hash existing file %q: %w", relPosix, hErr)
	}
	if currentETag != expectedETag {
		return 0, errno.EtagConflict.WithDetails(map[string]string{
			"path":          relPosix,
			"expected_etag": expectedETag,
			"current_etag":  currentETag,
		})
	}
	return fi.Mode().Perm(), nil
}

func ensureParentDirExistsInRoot(osRoot *os.Root, rel, relPosix string) error {
	idx := strings.LastIndex(rel, "/")
	if idx < 0 {
		return nil
	}
	parentRel := rel[:idx]
	pfi, err := osRoot.Stat(parentRel)
	if err != nil {
		return errno.ResourceNotFound.WithMessage("Parent directory not found.").
			WithDetails(map[string]string{"entity": "directory", "entity_id": parentPosixOf(relPosix)})
	}
	if !pfi.IsDir() {
		return errno.InvalidPathKind.WithMessage("Parent path is not a directory.").
			WithDetails(map[string]string{"path": relPosix, "expected": "dir", "actual": "file"})
	}
	return nil
}

func parentPosixOf(relPosix string) string {
	if idx := strings.LastIndex(relPosix, "/"); idx >= 0 {
		return relPosix[:idx]
	}
	return ""
}

// CreateFile safely creates a new file inside worktreeID via os.Root.
func (s *FileService) CreateFile(ctx context.Context, worktreeID string, in CreateFileInput) (*FileContentResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return s.CreateFileAt(ctx, root, in)
}

// CreateFileAt safely creates a new file inside root, failing with 409 Conflict
// if the target already exists.
func (s *FileService) CreateFileAt(ctx context.Context, root string, in CreateFileInput) (*FileContentResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	unlock := s.lockPath(canonicalLockKey(root, in.Path))
	defer unlock()

	contained, err := ResolveWorkspacePath(root, in.Path, false)
	if err != nil {
		return nil, err
	}
	payload := []byte(in.Content)
	if int64(len(payload)) > s.cfg.MaxFileBytes {
		return nil, fileTooLargeErr(contained.RelPosix, int64(len(payload)), s.cfg.MaxFileBytes)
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
	if err := prepareCreateParentInRoot(osRoot, rel, contained.RelPosix, in.CreateParents); err != nil {
		return nil, err
	}
	if err := AtomicWriteInRoot(osRoot, rel, payload, 0o644); err != nil {
		return nil, fmt.Errorf("create file %q: %w", contained.RelPosix, err)
	}
	text := in.Content
	return &FileContentResponse{
		Path:      contained.RelPosix,
		Language:  DetectLanguage(contained.RelPosix, false),
		ETag:      ComputeETag(payload),
		SizeBytes: int64(len(payload)),
		IsBinary:  false,
		Truncated: false,
		Content:   &text,
	}, nil
}

func prepareCreateParentInRoot(osRoot *os.Root, rel, relPosix string, createParents bool) error {
	idx := strings.LastIndex(rel, "/")
	if idx < 0 {
		return nil
	}
	parentRel := rel[:idx]
	pfi, err := osRoot.Stat(parentRel)
	if err == nil {
		if !pfi.IsDir() {
			return errno.InvalidPathKind.WithMessage("Parent path is not a directory.").
				WithDetails(map[string]string{"path": relPosix, "expected": "dir", "actual": "file"})
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return errno.InvalidPathKind.WithMessage("Parent path is not a directory.").
			WithDetails(map[string]string{"path": relPosix, "expected": "dir", "actual": "file"})
	}
	if !createParents {
		return errno.ResourceNotFound.WithMessage("Parent directory not found.").
			WithDetails(map[string]string{"entity": "directory", "entity_id": parentPosixOf(relPosix)})
	}
	if mkErr := osRoot.MkdirAll(parentRel, 0o755); mkErr != nil {
		return errno.InvalidPathKind.WithMessage("Failed to create parent directories.").WithCause(mkErr)
	}
	return nil
}
