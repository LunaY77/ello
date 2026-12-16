package workspacert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// FileServiceConfig configures limits for FileService.
type FileServiceConfig struct {
	MaxFileBytes        int64
	PreviewBytes        int64
	DefaultTreeDepth    int
	MaxTreeDepth        int
	DefaultMaxTreeEntry int
	MaxTreeEntries      int
	MaxDeleteNodes      int
	GitIgnoreTimeout    time.Duration
}

type pathLockEntry struct {
	mu   sync.Mutex
	refs int
}

// FileService implements os.Root-sandboxed lazy directory tree loading,
// strong-ETag atomic file read/write, and safe file/dir CRUD.
type FileService struct {
	db      *dal.DBPair
	cfg     FileServiceConfig
	locksMu sync.Mutex
	locks   map[string]*pathLockEntry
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
		db:    db,
		cfg:   cfg,
		locks: make(map[string]*pathLockEntry),
	}
}

func (s *FileService) lockPath(key string) func() {
	s.locksMu.Lock()
	entry, ok := s.locks[key]
	if !ok {
		entry = &pathLockEntry{}
		s.locks[key] = entry
	}
	entry.refs++
	s.locksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.locksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.locks, key)
		}
		s.locksMu.Unlock()
	}
}

func (s *FileService) lockTwoPaths(k1, k2 string) func() {
	if k1 == k2 {
		return s.lockPath(k1)
	}
	if k1 > k2 {
		k1, k2 = k2, k1
	}
	u1 := s.lockPath(k1)
	u2 := s.lockPath(k2)
	return func() {
		u2()
		u1()
	}
}

func canonicalLockKey(root, rawRel string) string {
	rootReal, err := workspace.CanonicalizePath(root)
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

func (s *FileService) resolveWorktreeRoot(ctx context.Context, worktreeID string) (string, error) {
	if s.db == nil {
		return "", errno.ResourceNotFound.WithMessage("Worktree not found.").
			WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
	}
	w := s.db.ReaderQuery.Worktree
	row, err := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return "", fmt.Errorf("load worktree %q: %w", worktreeID, err)
	}
	return row.Path, nil
}

// GetTree loads a lazy directory tree for worktreeID.
func (s *FileService) GetTree(ctx context.Context, worktreeID string, in GetTreeInput) (*TreeResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	res, err := s.GetTreeAt(ctx, root, in)
	if err != nil {
		return nil, err
	}
	wtID := worktreeID
	res.WorktreeID = &wtID
	return res, nil
}

// GetTreeAt loads a lazy directory tree rooted at root with .gitignore filtering.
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

	contained, err := ResolveWorkspacePath(root, in.Path, true)
	if err != nil {
		return nil, err
	}
	if err := assertDirExistsInRoot(contained); err != nil {
		return nil, err
	}

	state := &treeWalkState{maxEntries: maxEntries}
	visited := map[string]struct{}{contained.Resolved: {}}
	entries, err := s.buildTreeLevel(ctx, contained.RootReal, contained.Resolved, contained.RelPosix, depth, in.IncludeIgnored, state, visited)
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

func scanContainedDirEntries(rootReal, targetDir, baseRel string) []rawDirEntry {
	dirEntries, err := os.ReadDir(targetDir)
	if err != nil {
		return nil
	}
	out := make([]rawDirEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		if entry, ok := buildRawDirEntry(rootReal, targetDir, baseRel, de); ok {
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

func buildRawDirEntry(rootReal, targetDir, baseRel string, de os.DirEntry) (rawDirEntry, bool) {
	name := de.Name()
	if IsVCSDirName(name) {
		return rawDirEntry{}, false
	}
	fullPath := filepath.Join(targetDir, name)
	resolved := fullPath
	isLink, lErr := workspace.IsSymlinkOrReparsePoint(fullPath)
	if lErr != nil {
		return rawDirEntry{}, false
	}
	if isLink {
		target, rErr := workspace.ResolveLinkOrJunctionTarget(fullPath)
		if rErr != nil || !workspace.IsWithinRoot(rootReal, target) || ContainsVCSSegment(rootReal, target) {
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
	state *treeWalkState,
	visited map[string]struct{},
) ([]*TreeNode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rawEntries := scanContainedDirEntries(rootReal, dirPath, baseRel)
	if len(rawEntries) == 0 {
		return []*TreeNode{}, nil
	}
	cands := make([]IgnoreCandidate, 0, len(rawEntries))
	for _, e := range rawEntries {
		cands = append(cands, IgnoreCandidate{RelPosix: e.relPosix, IsDir: e.isDir})
	}
	ignored := ComputeIgnoredPaths(ctx, rootReal, cands, s.cfg.GitIgnoreTimeout)

	nodes := make([]*TreeNode, 0, len(rawEntries))
	for _, entry := range rawEntries {
		_, isIgnored := ignored[entry.relPosix]
		if isIgnored && !includeIgnored {
			continue
		}
		if state.count >= state.maxEntries {
			state.truncated = true
			break
		}
		state.count++
		node, err := s.buildTreeNode(ctx, rootReal, entry, isIgnored, remainingDepth, includeIgnored, state, visited)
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
		kids, err := s.buildTreeLevel(ctx, rootReal, entry.resolvedPath, entry.relPosix, remainingDepth-1, includeIgnored, state, nextVisited)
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
	hasKids := s.dirHasVisibleChildren(ctx, rootReal, entry, includeIgnored)
	return &TreeNode{
		Name:        entry.name,
		Path:        entry.relPosix,
		Kind:        "dir",
		Ignored:     isIgnored,
		HasChildren: hasKids,
		Children:    []*TreeNode{},
	}, nil
}

func (s *FileService) dirHasVisibleChildren(ctx context.Context, rootReal string, entry rawDirEntry, includeIgnored bool) bool {
	kids := scanContainedDirEntries(rootReal, entry.resolvedPath, entry.relPosix)
	if len(kids) == 0 {
		return false
	}
	if includeIgnored {
		return true
	}
	cands := make([]IgnoreCandidate, 0, len(kids))
	for _, k := range kids {
		cands = append(cands, IgnoreCandidate{RelPosix: k.relPosix, IsDir: k.isDir})
	}
	ignored := ComputeIgnoredPaths(ctx, rootReal, cands, s.cfg.GitIgnoreTimeout)
	for _, k := range kids {
		if _, ign := ignored[k.relPosix]; !ign {
			return true
		}
	}
	return false
}
