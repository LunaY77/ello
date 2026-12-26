// Package files implements Ello's os.Root-sandboxed workspace file runtime:
// lazy directory tree loading with go-gitignore evaluation, strong-ETag atomic
// file read/write/create/rename/delete, ripgrep + pure-Go fallback search,
// line-level code review comments, and debounced FSWatcher SSE bridging.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Default limits and protocol constants aligned with Ello OpenAPI contracts.
const (
	DefaultMaxFileBytes     = 2 * 1024 * 1024
	DefaultPreviewBytes     = 64 * 1024
	DefaultTreeDepth        = 2
	MaxTreeDepth            = 10
	DefaultMaxTreeEntries   = 1000
	MaxTreeEntries          = 5000
	MaxDeleteNodes          = 2000
	DefaultGitIgnoreTimeout = 10 * time.Second
	BinarySniffBytes        = 8192

	binaryControlRatioThreshold = 0.30
)

// ChangeEventHook receives committed SQLite change_events rows for fan-out.
type ChangeEventHook func(ev *model.ChangeEvent)

// GlobalEventPublisher publishes control-plane delta events (e.g. fs.changed,
// git.status_dirty, code_comment updates) to GlobalEventBus.
type GlobalEventPublisher interface {
	PublishNamed(
		eventName string,
		entity string,
		entityID string,
		op string,
		revision *int64,
		payload any,
		scope map[string]string,
		explicitSeq int64,
	)
}

// TreeNode represents a single lazy-loaded directory tree node.
type TreeNode struct {
	Name        string      `json:"name"`
	Path        string      `json:"path"`
	Kind        string      `json:"kind"`
	SizeBytes   *int64      `json:"size_bytes"`
	Language    *string     `json:"language"`
	Ignored     bool        `json:"ignored"`
	HasChildren bool        `json:"has_children"`
	Children    []*TreeNode `json:"children"`
}

// TreeResponse is the response DTO for GET /v1/worktrees/{worktree_id}/tree.
type TreeResponse struct {
	WorktreeID     *string     `json:"worktree_id,omitempty"`
	Path           string      `json:"path"`
	Depth          int         `json:"depth"`
	IncludeIgnored bool        `json:"include_ignored"`
	Truncated      bool        `json:"truncated"`
	Entries        []*TreeNode `json:"entries"`
}

// FileContentResponse is the response DTO for file read/write/create operations.
type FileContentResponse struct {
	Path      string  `json:"path"`
	Language  string  `json:"language"`
	ETag      string  `json:"etag"`
	SizeBytes int64   `json:"size_bytes"`
	IsBinary  bool    `json:"is_binary"`
	Truncated bool    `json:"truncated"`
	Content   *string `json:"content"`
	RootKind  string  `json:"root_kind,omitempty"`
	RootID    string  `json:"root_id,omitempty"`
}

// DirectoryCreateResponse is the response DTO for POST /v1/worktrees/{id}/dirs.
type DirectoryCreateResponse struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// RenamePathResponse is the response DTO for POST /v1/worktrees/{id}/files/rename.
type RenamePathResponse struct {
	SrcPath string `json:"src_path"`
	DstPath string `json:"dst_path"`
	Kind    string `json:"kind"`
}

// GetTreeInput configures a lazy directory tree query.
type GetTreeInput struct {
	Path           string
	Depth          int
	IncludeIgnored bool
	MaxEntries     int
}

// ReadFileInput configures a sandboxed single-file read.
type ReadFileInput struct {
	Path           string
	AllowTruncated bool
}

// WriteFileInput configures an ETag-guarded atomic file write.
type WriteFileInput struct {
	Path         string
	Content      string
	ExpectedETag string
}

// CreateFileInput configures a sandboxed new-file creation.
type CreateFileInput struct {
	Path          string
	Content       string
	CreateParents bool
}

// CreateDirInput configures a sandboxed directory creation.
type CreateDirInput struct {
	Path    string
	Parents bool
}

// RenamePathInput configures a sandboxed rename/move operation.
type RenamePathInput struct {
	SrcPath   string
	DstPath   string
	Overwrite bool
}

// DeletePathInput configures a sandboxed file, symlink/junction, or directory delete.
type DeletePathInput struct {
	Path           string
	Recursive      bool
	ExpectedETag   *string
	MaxDeleteNodes int
}

// FileServiceConfig configures limits and managed ELLO_HOME resolution for FileService.
type FileServiceConfig struct {
	ElloHome            string
	MaxFileBytes        int64
	PreviewBytes        int64
	DefaultTreeDepth    int
	MaxTreeDepth        int
	DefaultMaxTreeEntry int
	MaxTreeEntries      int
	MaxDeleteNodes      int
	GitIgnoreTimeout    time.Duration
}

// FileService implements os.Root-sandboxed lazy directory tree loading,
// strong-ETag atomic file read/write, and safe file/dir CRUD with leak-free
// per-path serialization via pkg/keylock.
type FileService struct {
	db    *dal.DBPair
	cfg   FileServiceConfig
	locks keylock.Map[string]
}

// NewFileService creates a FileService with safe production defaults.
func NewFileService(db *dal.DBPair, cfg FileServiceConfig) *FileService {
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = DefaultMaxFileBytes
	}
	if cfg.PreviewBytes <= 0 {
		cfg.PreviewBytes = DefaultPreviewBytes
	}
	if cfg.DefaultTreeDepth <= 0 {
		cfg.DefaultTreeDepth = DefaultTreeDepth
	}
	if cfg.MaxTreeDepth <= 0 {
		cfg.MaxTreeDepth = MaxTreeDepth
	}
	if cfg.DefaultMaxTreeEntry <= 0 {
		cfg.DefaultMaxTreeEntry = DefaultMaxTreeEntries
	}
	if cfg.MaxTreeEntries <= 0 {
		cfg.MaxTreeEntries = MaxTreeEntries
	}
	if cfg.MaxDeleteNodes <= 0 {
		cfg.MaxDeleteNodes = MaxDeleteNodes
	}
	if cfg.GitIgnoreTimeout <= 0 {
		cfg.GitIgnoreTimeout = DefaultGitIgnoreTimeout
	}
	return &FileService{
		db:  db,
		cfg: cfg,
	}
}

func (s *FileService) lockTwoPaths(k1, k2 string) func() {
	if k1 == k2 {
		return s.locks.Lock(k1)
	}
	if k1 > k2 {
		k1, k2 = k2, k1
	}
	u1 := s.locks.Lock(k1)
	u2 := s.locks.Lock(k2)
	return func() {
		u2()
		u1()
	}
}

func canonicalLockKey(root, rawRel string) string {
	rootReal, err := wsgit.CanonicalizePath(root)
	if err != nil {
		rootReal = filepath.Clean(root)
	}
	norm := strings.ReplaceAll(strings.TrimSpace(rawRel), `\`, "/")
	parts := make([]string, 0, 8)
	for _, p := range strings.Split(norm, "/") {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	return rootReal + "::" + strings.Join(parts, "/")
}

func (s *FileService) resolveScope(ctx context.Context, worktreeID string) (resolvedFileScope, error) {
	return resolveFileScopeDirs(ctx, s.db, s.cfg.ElloHome, worktreeID)
}

func (s *FileService) resolveWritableWorktreeRoot(ctx context.Context, worktreeID string) (string, error) {
	scope, err := s.resolveScope(ctx, worktreeID)
	if err != nil {
		return "", err
	}
	if scope.ReadOnly || len(scope.Dirs) == 0 {
		return "", errno.Forbidden.WithMessage("Virtual file scope roots are read-only.")
	}
	return scope.Dirs[0], nil
}

func (s *FileService) sensitiveElloHomes() []string {
	return CollectSensitiveElloHomes(s.cfg.ElloHome)
}

// GetTree loads a lazy directory tree for worktreeID or a virtual file scope root
// (worktree:<id>, bot_workspace:<id>/botws_<id>, item_artifacts:<id>/item_<id>,
// or session_scratch:<id>/scratch_<id>).
func (s *FileService) GetTree(ctx context.Context, worktreeID string, in GetTreeInput) (*TreeResponse, error) {
	scope, err := s.resolveScope(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	wtID := worktreeID
	if !scope.ReadOnly {
		res, gErr := s.GetTreeAt(ctx, scope.Dirs[0], in)
		if gErr != nil {
			return nil, gErr
		}
		res.WorktreeID = &wtID
		return res, nil
	}

	var (
		merged    *TreeResponse
		seenPaths = make(map[string]struct{}, 32)
		lastErr   error
	)
	for _, dir := range scope.Dirs {
		if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		res, gErr := s.GetTreeAt(ctx, dir, in)
		if gErr != nil {
			if !errors.Is(gErr, errno.ResourceNotFound) {
				return nil, gErr
			}
			lastErr = gErr
			continue
		}
		if merged == nil {
			merged = res
			for _, node := range res.Entries {
				seenPaths[node.Path] = struct{}{}
			}
			continue
		}
		for _, node := range res.Entries {
			if _, exists := seenPaths[node.Path]; exists {
				continue
			}
			seenPaths[node.Path] = struct{}{}
			merged.Entries = append(merged.Entries, node)
		}
		merged.Truncated = merged.Truncated || res.Truncated
	}
	if merged != nil {
		merged.WorktreeID = &wtID
		return merged, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	if strings.TrimSpace(in.Path) != "" && strings.TrimSpace(in.Path) != "." {
		return nil, errno.ResourceNotFound.WithMessage("Directory not found.").
			WithDetails(map[string]string{"entity": "directory", "entity_id": in.Path})
	}
	depth := in.Depth
	if depth == 0 {
		depth = s.cfg.DefaultTreeDepth
	}
	return &TreeResponse{
		WorktreeID:     &wtID,
		Path:           "",
		Depth:          depth,
		IncludeIgnored: in.IncludeIgnored,
		Truncated:      false,
		Entries:        []*TreeNode{},
	}, nil
}

// GetTreeAt loads a lazy directory tree rooted at root using a single cached
// in-memory .gitignore evaluator for the entire traversal.
func (s *FileService) GetTreeAt(ctx context.Context, root string, in GetTreeInput) (*TreeResponse, error) {
	depth := in.Depth
	if depth == 0 {
		depth = s.cfg.DefaultTreeDepth
	}
	if depth < 1 || depth > s.cfg.MaxTreeDepth {
		return nil, errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("depth must be between 1 and %d.", s.cfg.MaxTreeDepth),
		).WithDetails(map[string]string{"path": in.Path})
	}
	maxEntries := in.MaxEntries
	if maxEntries == 0 {
		maxEntries = s.cfg.DefaultMaxTreeEntry
	}
	if maxEntries < 1 || maxEntries > s.cfg.MaxTreeEntries {
		return nil, errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("max_entries must be between 1 and %d.", s.cfg.MaxTreeEntries),
		).WithDetails(map[string]string{"path": in.Path})
	}

	contained, err := ResolveWorkspacePathWithElloHome(root, in.Path, true, s.cfg.ElloHome)
	if err != nil {
		return nil, err
	}
	if IsSensitivePath(contained.Resolved, s.sensitiveElloHomes()) {
		return nil, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
			WithDetails(map[string]string{"path": in.Path})
	}
	if err := assertDirExistsInRoot(contained); err != nil {
		return nil, err
	}

	ignEval := newIgnoreEvaluator(contained.RootReal)
	defer ignEval.close()

	state := &treeWalkState{maxEntries: maxEntries}
	visited := map[string]struct{}{contained.Resolved: {}}
	entries, err := s.buildTreeLevel(ctx, contained.RootReal, contained.Resolved, contained.RelPosix, depth, in.IncludeIgnored, ignEval, state, visited)
	if err != nil {
		return nil, err
	}
	return &TreeResponse{
		Path:           contained.RelPosix,
		Depth:          depth,
		IncludeIgnored: in.IncludeIgnored,
		Truncated:      state.truncated,
		Entries:        entries,
	}, nil
}

func assertDirExistsInRoot(contained ContainedPath) error {
	osRoot, err := OpenSafeRoot(contained.RootReal)
	if err != nil {
		return err
	}
	defer func() { _ = osRoot.Close() }()

	rel, err := CanonicalRelFromResolved(contained.RootReal, contained.Resolved)
	if err != nil {
		return err
	}
	fi, statErr := osRoot.Stat(rel)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			disp := contained.RelPosix
			if disp == "" {
				disp = "."
			}
			return errno.ResourceNotFound.WithMessage("Directory not found.").
				WithDetails(map[string]string{"entity": "directory", "entity_id": disp})
		}
		return errno.InvalidWorkspacePath.WithMessage(statErr.Error())
	}
	if !fi.IsDir() {
		disp := contained.RelPosix
		if disp == "" {
			disp = "."
		}
		return errno.InvalidPathKind.WithMessage("Expected a directory path.").
			WithDetails(map[string]string{"path": disp, "expected": "dir", "actual": "file"})
	}
	return nil
}

type treeWalkState struct {
	count      int
	maxEntries int
	truncated  bool
}

type rawDirEntry struct {
	name         string
	relPosix     string
	resolvedPath string
	isDir        bool
	sizeBytes    int64
}

func scanContainedDirEntries(rootReal, targetDir, baseRel string, elloHomes []string) []rawDirEntry {
	dirEntries, err := os.ReadDir(targetDir)
	if err != nil {
		return nil
	}
	out := make([]rawDirEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		if entry, ok := buildRawDirEntry(rootReal, targetDir, baseRel, de, elloHomes); ok {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].isDir != out[j].isDir {
			return out[i].isDir
		}
		li, lj := strings.ToLower(out[i].name), strings.ToLower(out[j].name)
		if li != lj {
			return li < lj
		}
		return out[i].name < out[j].name
	})
	return out
}

func buildRawDirEntry(rootReal, targetDir, baseRel string, de os.DirEntry, elloHomes []string) (rawDirEntry, bool) {
	name := de.Name()
	if IsVCSDirName(name) {
		return rawDirEntry{}, false
	}
	fullPath := filepath.Join(targetDir, name)
	resolved := fullPath
	isLink, lErr := safefs.IsSymlinkOrReparsePoint(fullPath)
	if lErr != nil {
		return rawDirEntry{}, false
	}
	if isLink {
		target, rErr := wsgit.ResolveLinkOrJunctionTarget(fullPath)
		if rErr != nil || !wsgit.IsWithinRoot(rootReal, target) || ContainsVCSSegment(rootReal, target) {
			return rawDirEntry{}, false
		}
		resolved = target
	}
	fi, sErr := os.Stat(resolved)
	if sErr != nil {
		return rawDirEntry{}, false
	}
	isDir := fi.IsDir()
	if !isDir && !fi.Mode().IsRegular() {
		return rawDirEntry{}, false
	}
	relPosix := name
	if baseRel != "" {
		relPosix = baseRel + "/" + name
	}
	if IsSensitivePath(relPosix, nil) || IsSensitivePath(resolved, elloHomes) {
		return rawDirEntry{}, false
	}
	return rawDirEntry{
		name:         name,
		relPosix:     relPosix,
		resolvedPath: resolved,
		isDir:        isDir,
		sizeBytes:    fi.Size(),
	}, true
}

func (s *FileService) buildTreeLevel(
	ctx context.Context,
	rootReal, dirPath, baseRel string,
	remainingDepth int,
	includeIgnored bool,
	ignEval *ignoreEvaluator,
	state *treeWalkState,
	visited map[string]struct{},
) ([]*TreeNode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rawEntries := scanContainedDirEntries(rootReal, dirPath, baseRel, s.sensitiveElloHomes())
	if len(rawEntries) == 0 {
		return []*TreeNode{}, nil
	}

	nodes := make([]*TreeNode, 0, len(rawEntries))
	for _, entry := range rawEntries {
		isIgnored := ignEval.IsIgnored(entry.relPosix, entry.isDir)
		if isIgnored && !includeIgnored {
			continue
		}
		if state.count >= state.maxEntries {
			state.truncated = true
			break
		}
		state.count++
		node, err := s.buildTreeNode(ctx, rootReal, entry, isIgnored, remainingDepth, includeIgnored, ignEval, state, visited)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func (s *FileService) buildTreeNode(
	ctx context.Context,
	rootReal string,
	entry rawDirEntry,
	isIgnored bool,
	remainingDepth int,
	includeIgnored bool,
	ignEval *ignoreEvaluator,
	state *treeWalkState,
	visited map[string]struct{},
) (*TreeNode, error) {
	if !entry.isDir {
		sz := entry.sizeBytes
		lang := DetectLanguage(entry.relPosix, false)
		return &TreeNode{
			Name:        entry.name,
			Path:        entry.relPosix,
			Kind:        "file",
			SizeBytes:   &sz,
			Language:    &lang,
			Ignored:     isIgnored,
			HasChildren: false,
			Children:    []*TreeNode{},
		}, nil
	}
	if _, seen := visited[entry.resolvedPath]; seen {
		return &TreeNode{
			Name:        entry.name,
			Path:        entry.relPosix,
			Kind:        "dir",
			Ignored:     isIgnored,
			HasChildren: false,
			Children:    []*TreeNode{},
		}, nil
	}
	if remainingDepth > 1 {
		nextVisited := make(map[string]struct{}, len(visited)+1)
		for k := range visited {
			nextVisited[k] = struct{}{}
		}
		nextVisited[entry.resolvedPath] = struct{}{}
		kids, err := s.buildTreeLevel(ctx, rootReal, entry.resolvedPath, entry.relPosix, remainingDepth-1, includeIgnored, ignEval, state, nextVisited)
		if err != nil {
			return nil, err
		}
		return &TreeNode{
			Name:        entry.name,
			Path:        entry.relPosix,
			Kind:        "dir",
			Ignored:     isIgnored,
			HasChildren: len(kids) > 0,
			Children:    kids,
		}, nil
	}
	hasKids := dirHasVisibleChildren(rootReal, entry, includeIgnored, ignEval, s.sensitiveElloHomes())
	return &TreeNode{
		Name:        entry.name,
		Path:        entry.relPosix,
		Kind:        "dir",
		Ignored:     isIgnored,
		HasChildren: hasKids,
		Children:    []*TreeNode{},
	}, nil
}

func dirHasVisibleChildren(rootReal string, entry rawDirEntry, includeIgnored bool, ignEval *ignoreEvaluator, elloHomes []string) bool {
	kids := scanContainedDirEntries(rootReal, entry.resolvedPath, entry.relPosix, elloHomes)
	if len(kids) == 0 {
		return false
	}
	if includeIgnored {
		return true
	}
	for _, k := range kids {
		if !ignEval.IsIgnored(k.relPosix, k.isDir) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// File Read / Write / Create
// ---------------------------------------------------------------------------

// ReadFile safely reads a single file inside worktreeID or an explicit managed
// file scope root (worktree:<id>, bot_workspace:<id>/botws_<id>,
// item_artifacts:<id>/item_<id>, or session_scratch:<id>/scratch_<id>).
func (s *FileService) ReadFile(ctx context.Context, worktreeID string, in ReadFileInput) (*FileContentResponse, error) {
	effectiveScopeID := worktreeID
	effectivePath := in.Path
	if explicitRoot, explicitRel, hasExplicit, parseErr := ParseExplicitScopedFilePath(in.Path); hasExplicit {
		if parseErr != nil {
			return nil, parseErr
		}
		effectiveScopeID = explicitRoot.CanonicalPrefix()
		effectivePath = explicitRel
	}
	scope, err := s.resolveScope(ctx, effectiveScopeID)
	if err != nil {
		return nil, err
	}
	readIn := ReadFileInput{
		Path:           effectivePath,
		AllowTruncated: in.AllowTruncated,
	}
	var lastNotFound error
	for _, dir := range scope.Dirs {
		if scope.ReadOnly {
			if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
				lastNotFound = errno.ResourceNotFound.WithMessage("File not found.").
					WithDetails(map[string]string{"entity": "file", "entity_id": effectivePath})
				continue
			}
		}
		res, rErr := s.ReadFileAt(ctx, dir, readIn)
		if rErr == nil {
			res.RootKind = string(scope.Root.Kind)
			res.RootID = scope.Root.ID
			return res, nil
		}
		if !errors.Is(rErr, errno.ResourceNotFound) {
			return nil, rErr
		}
		lastNotFound = rErr
	}
	if lastNotFound != nil {
		return nil, lastNotFound
	}
	return nil, errno.ResourceNotFound.WithMessage("File not found.").
		WithDetails(map[string]string{"entity": "file", "entity_id": effectivePath})
}

// ReadFileAt reads a single file inside root via Go 1.25 os.Root with binary
// sniffing, UTF-8 verification, 2MB size guard, and strong ETag computation.
func (s *FileService) ReadFileAt(ctx context.Context, root string, in ReadFileInput) (*FileContentResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	contained, err := ResolveWorkspacePathWithElloHome(root, in.Path, false, s.cfg.ElloHome)
	if err != nil {
		return nil, err
	}
	if IsSensitivePath(in.Path, nil) || IsSensitivePath(contained.Resolved, s.sensitiveElloHomes()) {
		return nil, errno.HardBlockedL3.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.").
			WithDetails(map[string]string{"path": in.Path})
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
	root, err := s.resolveWritableWorktreeRoot(ctx, worktreeID)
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
	defer unlock()

	contained, err := ResolveWorkspacePathWithElloHome(root, in.Path, false, s.cfg.ElloHome)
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
	perm, err := checkWriteTargetETag(osRoot, rel, contained.RelPosix, in.ExpectedETag)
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

func checkWriteTargetETag(osRoot *os.Root, rel, relPosix, expectedETag string) (os.FileMode, error) {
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
	root, err := s.resolveWritableWorktreeRoot(ctx, worktreeID)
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
	defer unlock()

	contained, err := ResolveWorkspacePathWithElloHome(root, in.Path, false, s.cfg.ElloHome)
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

// ---------------------------------------------------------------------------
// Directory Create / Rename / Delete
// ---------------------------------------------------------------------------

// CreateDir safely creates a directory inside worktreeID via os.Root.
func (s *FileService) CreateDir(ctx context.Context, worktreeID string, in CreateDirInput) (*DirectoryCreateResponse, error) {
	root, err := s.resolveWritableWorktreeRoot(ctx, worktreeID)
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
	defer unlock()

	contained, err := ResolveWorkspacePathWithElloHome(root, in.Path, false, s.cfg.ElloHome)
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

// RenamePath renames or moves a file/directory inside worktreeID.
func (s *FileService) RenamePath(ctx context.Context, worktreeID string, in RenamePathInput) (*RenamePathResponse, error) {
	root, err := s.resolveWritableWorktreeRoot(ctx, worktreeID)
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

	srcTarget, err := ResolveLogicalTargetNoFollowLeafWithElloHome(root, in.SrcPath, s.cfg.ElloHome)
	if err != nil {
		return nil, err
	}
	dstTarget, err := ResolveLogicalTargetNoFollowLeafWithElloHome(root, in.DstPath, s.cfg.ElloHome)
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
	kind, err := validateRenameEndpoints(osRoot, root, in.SrcPath, s.cfg.ElloHome, srcTarget, dstTarget, srcRel, dstRel, in.Overwrite)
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

func validateRenameEndpoints(
	osRoot *os.Root,
	root, rawSrc, elloHome string,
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
	isLink, lErr := safefs.IsSymlinkOrReparsePoint(srcTarget.LogicalPath)
	if lErr != nil {
		return "", errno.HardBlockedL3.WithMessage("Failed to inspect source path.").
			WithDetails(map[string]string{"path": srcTarget.RelPosix}).WithCause(lErr)
	}
	if isLink {
		return "", errno.HardBlockedL3.WithMessage("Renaming symlinks or NTFS junctions is forbidden.").
			WithDetails(map[string]string{"path": srcTarget.RelPosix})
	}
	if _, cErr := ResolveWorkspacePathWithElloHome(root, rawSrc, false, elloHome); cErr != nil {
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
	dstIsLink, dlErr := safefs.IsSymlinkOrReparsePoint(dstTarget.LogicalPath)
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
	root, err := s.resolveWritableWorktreeRoot(ctx, worktreeID)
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
	defer unlock()

	target, err := ResolveLogicalTargetNoFollowLeafWithElloHome(root, in.Path, s.cfg.ElloHome)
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

	isLink, lErr := safefs.IsSymlinkOrReparsePoint(target.LogicalPath)
	if lErr != nil {
		return errno.HardBlockedL3.WithMessage("Failed to inspect path for deletion.").
			WithDetails(map[string]string{"path": target.RelPosix}).WithCause(lErr)
	}
	if isLink {
		// Remove ONLY the symlink or Windows NTFS Directory Junction itself,
		// never following into external targets.
		return osRoot.Remove(rel)
	}

	if _, cErr := ResolveWorkspacePathWithElloHome(root, in.Path, false, s.cfg.ElloHome); cErr != nil {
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
	isLink, lErr := safefs.IsSymlinkOrReparsePoint(childAbs)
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
