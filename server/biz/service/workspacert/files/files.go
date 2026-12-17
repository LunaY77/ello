// Package files implements Ello's os.Root-sandboxed workspace file runtime:
// lazy directory tree loading with go-gitignore evaluation, strong-ETag atomic
// file read/write/create/rename/delete, ripgrep + pure-Go fallback search,
// line-level code review comments, and debounced FSWatcher SSE bridging.
package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	ignore "github.com/sabhiram/go-gitignore"
	"gorm.io/gorm"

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

// IgnoreCandidate pairs a slash-separated workspace relative path with its directory flag.
type IgnoreCandidate struct {
	RelPosix string
	IsDir    bool
}

// ---------------------------------------------------------------------------
// Workspace Path Sandbox (delegating syntax & reparse guards to pkg/safefs)
// ---------------------------------------------------------------------------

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
				return ContainedPath{
					RootReal: rootReal,
					Logical:  filepath.Clean(filepath.Join(restLogical...)),
					Resolved: filepath.Clean(filepath.Join(rem...)),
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
			resolvedCur = targetReal
			continue
		}
		if !wsgit.IsWithinRoot(rootReal, stepPath) {
			return ContainedPath{}, errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.").
				WithDetails(map[string]string{"path": rawRelPath})
		}
		resolvedCur = stepPath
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
	parentContained, err := ResolveWorkspacePath(rootReal, parentRel, true)
	if err != nil {
		return LogicalNoFollowTarget{}, err
	}
	leaf := segments[len(segments)-1]
	return LogicalNoFollowTarget{
		RootReal:    rootReal,
		ParentReal:  parentContained.Resolved,
		ParentPosix: parentContained.RelPosix,
		Leaf:        leaf,
		LogicalPath: filepath.Join(parentContained.Resolved, leaf),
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

// ---------------------------------------------------------------------------
// In-Memory .gitignore Evaluator (powered by github.com/sabhiram/go-gitignore)
// ---------------------------------------------------------------------------

// ignoreEvaluator caches parsed root-to-directory .gitignore chains (plus
// .git/info/exclude) for an entire tree or search traversal, eliminating the
// per-directory `git check-ignore` subprocess storm while honoring nested
// negation rules and directory-only patterns.
type ignoreEvaluator struct {
	osRoot       *os.Root
	excludeLines []string
	rawDirLines  map[string][]string
	compiled     map[string]*ignore.GitIgnore
}

func newIgnoreEvaluator(rootReal string) *ignoreEvaluator {
	osRoot, err := os.OpenRoot(rootReal)
	if err != nil {
		return nil
	}
	return &ignoreEvaluator{
		osRoot:       osRoot,
		excludeLines: readGitInfoExcludeLines(rootReal),
		rawDirLines:  make(map[string][]string, 16),
		compiled:     make(map[string]*ignore.GitIgnore, 16),
	}
}

// close releases the underlying os.Root directory handle.
func (e *ignoreEvaluator) close() {
	if e != nil && e.osRoot != nil {
		_ = e.osRoot.Close()
	}
}

// IsIgnored reports whether relPosix (a slash-separated path under rootReal)
// matches any applicable .git/info/exclude or ancestor .gitignore rule.
func (e *ignoreEvaluator) IsIgnored(relPosix string, isDir bool) bool {
	if e == nil || relPosix == "" {
		return false
	}
	parentRel := ""
	if idx := strings.LastIndex(relPosix, "/"); idx >= 0 {
		parentRel = relPosix[:idx]
	}
	matcher := e.matcherForDir(parentRel)
	if matcher == nil {
		return false
	}
	probe := relPosix
	if isDir {
		probe += "/"
	}
	return matcher.MatchesPath(probe)
}

func (e *ignoreEvaluator) matcherForDir(relDir string) *ignore.GitIgnore {
	if m, ok := e.compiled[relDir]; ok {
		return m
	}
	chain := []string{""}
	if relDir != "" {
		prefix := ""
		for _, part := range strings.Split(relDir, "/") {
			if prefix == "" {
				prefix = part
			} else {
				prefix += "/" + part
			}
			chain = append(chain, prefix)
		}
	}
	allLines := make([]string, 0, len(e.excludeLines)+16)
	allLines = append(allLines, e.excludeLines...)
	for _, dir := range chain {
		lines := e.loadDirLines(dir)
		if dir == "" {
			allLines = append(allLines, lines...)
		} else {
			allLines = append(allLines, scopeGitignoreLines(dir, lines)...)
		}
	}
	if len(allLines) == 0 {
		e.compiled[relDir] = nil
		return nil
	}
	m := ignore.CompileIgnoreLines(allLines...)
	e.compiled[relDir] = m
	return m
}

func (e *ignoreEvaluator) loadDirLines(relDir string) []string {
	if cached, ok := e.rawDirLines[relDir]; ok {
		return cached
	}
	fileRel := ".gitignore"
	if relDir != "" {
		fileRel = relDir + "/.gitignore"
	}
	raw, err := e.osRoot.ReadFile(fileRel)
	if err != nil {
		e.rawDirLines[relDir] = nil
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	e.rawDirLines[relDir] = lines
	return lines
}

// scopeGitignoreLines rewrites lines from <dir>/.gitignore into root-relative
// patterns so a single compiled GitIgnore preserves cross-level negation
// semantics (e.g. root `*.log` overridden by `sub/.gitignore` `!keep.log`).
func scopeGitignoreLines(dir string, lines []string) []string {
	out := make([]string, 0, len(lines)*2)
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		negPrefix := ""
		body := line
		if strings.HasPrefix(body, "!") {
			negPrefix = "!"
			body = body[1:]
		}
		if body == "" {
			continue
		}
		bodyWithoutTrailSlash := strings.TrimSuffix(body, "/")
		if strings.HasPrefix(body, "/") || strings.ContainsRune(bodyWithoutTrailSlash, '/') {
			out = append(out, negPrefix+"/"+dir+"/"+strings.TrimPrefix(body, "/"))
			continue
		}
		out = append(out, negPrefix+"/"+dir+"/"+body)
		out = append(out, negPrefix+"/"+dir+"/**/"+body)
	}
	return out
}

// readGitInfoExcludeLines reads `.git/info/exclude` for both regular repos and
// linked git worktrees (where `.git` is a file containing `gitdir: ...`).
func readGitInfoExcludeLines(rootReal string) []string {
	gitDir := resolveGitDirForExclude(rootReal)
	if gitDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(gitDir, "info", "exclude"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
}

func resolveGitDirForExclude(rootReal string) string {
	dotGit := filepath.Join(rootReal, ".git")
	fi, err := os.Lstat(dotGit)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return dotGit
	}
	if !fi.Mode().IsRegular() {
		return ""
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(firstLine), prefix) {
		return ""
	}
	target := strings.TrimSpace(firstLine[len(prefix):])
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(rootReal, target)
	}
	// Linked worktree gitdirs carry a `commondir` pointer to the shared repo
	// metadata directory where `info/exclude` resides.
	if commonRaw, cErr := os.ReadFile(filepath.Join(target, "commondir")); cErr == nil {
		common := strings.TrimSpace(string(commonRaw))
		if common != "" {
			if !filepath.IsAbs(common) {
				common = filepath.Join(target, common)
			}
			return filepath.Clean(common)
		}
	}
	return filepath.Clean(target)
}

// ComputeIgnoredPaths evaluates which candidates are ignored by `.git/info/exclude`
// and local `.gitignore` chains inside rootReal using the in-memory go-gitignore
// evaluator (zero subprocess spawning).
func ComputeIgnoredPaths(
	_ context.Context,
	rootReal string,
	candidates []IgnoreCandidate,
	_ time.Duration,
) map[string]struct{} {
	return MatchLocalGitignore(rootReal, candidates)
}

// MatchLocalGitignore evaluates `.git/info/exclude` and local `.gitignore`
// rule chains inside rootReal via os.Root and go-gitignore.
func MatchLocalGitignore(rootReal string, candidates []IgnoreCandidate) map[string]struct{} {
	ignored := make(map[string]struct{})
	if len(candidates) == 0 {
		return ignored
	}
	eval := newIgnoreEvaluator(rootReal)
	if eval == nil {
		return ignored
	}
	defer eval.close()
	for _, cand := range candidates {
		if eval.IsIgnored(cand.RelPosix, cand.IsDir) {
			ignored[cand.RelPosix] = struct{}{}
		}
	}
	return ignored
}

// ---------------------------------------------------------------------------
// FileService
// ---------------------------------------------------------------------------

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

	contained, err := ResolveWorkspacePath(root, in.Path, true)
	if err != nil {
		return nil, err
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
	rawEntries := scanContainedDirEntries(rootReal, dirPath, baseRel)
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
	hasKids := dirHasVisibleChildren(rootReal, entry, includeIgnored, ignEval)
	return &TreeNode{
		Name:        entry.name,
		Path:        entry.relPosix,
		Kind:        "dir",
		Ignored:     isIgnored,
		HasChildren: hasKids,
		Children:    []*TreeNode{},
	}, nil
}

func dirHasVisibleChildren(rootReal string, entry rawDirEntry, includeIgnored bool, ignEval *ignoreEvaluator) bool {
	kids := scanContainedDirEntries(rootReal, entry.resolvedPath, entry.relPosix)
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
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

// ---------------------------------------------------------------------------
// Directory Create / Rename / Delete
// ---------------------------------------------------------------------------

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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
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

// RenamePath renames or moves a file/directory inside worktreeID.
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
	kind, err := validateRenameEndpoints(osRoot, root, in.SrcPath, srcTarget, dstTarget, srcRel, dstRel, in.Overwrite)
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
	isLink, lErr := safefs.IsSymlinkOrReparsePoint(srcTarget.LogicalPath)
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
	unlock := s.locks.Lock(canonicalLockKey(root, in.Path))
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

// ---------------------------------------------------------------------------
// ETag, Binary Sniffing, and Language Detection
// ---------------------------------------------------------------------------

var filenameLanguageMap = map[string]string{
	"dockerfile":     "dockerfile",
	"makefile":       "makefile",
	"gnumakefile":    "makefile",
	"cmakelists.txt": "cmake",
	"justfile":       "just",
	"gemfile":        "ruby",
	"rakefile":       "ruby",
	"podfile":        "ruby",
	"vagrantfile":    "ruby",
	"jenkinsfile":    "groovy",
	"procfile":       "procfile",
	".gitignore":     "gitignore",
	".dockerignore":  "dockerignore",
	".editorconfig":  "ini",
	".env":           "dotenv",
	".bashrc":        "shell",
	".zshrc":         "shell",
	".profile":       "shell",
	"cargo.lock":     "toml",
	"uv.lock":        "toml",
}

var extensionLanguageMap = map[string]string{
	".py":      "python",
	".pyi":     "python",
	".pyw":     "python",
	".ts":      "typescript",
	".mts":     "typescript",
	".cts":     "typescript",
	".tsx":     "tsx",
	".js":      "javascript",
	".mjs":     "javascript",
	".cjs":     "javascript",
	".jsx":     "jsx",
	".rs":      "rust",
	".go":      "go",
	".java":    "java",
	".kt":      "kotlin",
	".kts":     "kotlin",
	".swift":   "swift",
	".c":       "c",
	".h":       "c",
	".cc":      "cpp",
	".cpp":     "cpp",
	".cxx":     "cpp",
	".hpp":     "cpp",
	".hh":      "cpp",
	".cs":      "csharp",
	".rb":      "ruby",
	".php":     "php",
	".html":    "html",
	".htm":     "html",
	".css":     "css",
	".scss":    "scss",
	".sass":    "sass",
	".less":    "less",
	".json":    "json",
	".jsonc":   "jsonc",
	".jsonl":   "jsonl",
	".yaml":    "yaml",
	".yml":     "yaml",
	".toml":    "toml",
	".xml":     "xml",
	".svg":     "xml",
	".sql":     "sql",
	".graphql": "graphql",
	".gql":     "graphql",
	".md":      "markdown",
	".mdx":     "mdx",
	".rst":     "rst",
	".txt":     "plaintext",
	".sh":      "shell",
	".bash":    "shell",
	".zsh":     "shell",
	".fish":    "fish",
	".ps1":     "powershell",
	".bat":     "batch",
	".cmd":     "batch",
	".ini":     "ini",
	".cfg":     "ini",
	".conf":    "ini",
	".env":     "dotenv",
	".proto":   "protobuf",
	".tf":      "terraform",
	".tfvars":  "terraform",
	".hcl":     "hcl",
	".vue":     "vue",
	".svelte":  "svelte",
	".astro":   "astro",
	".zig":     "zig",
	".ex":      "elixir",
	".exs":     "elixir",
	".erl":     "erlang",
	".hs":      "haskell",
	".lua":     "lua",
	".r":       "r",
	".scala":   "scala",
	".dart":    "dart",
	".pl":      "perl",
	".pm":      "perl",
	".clj":     "clojure",
	".cljs":    "clojure",
	".ml":      "ocaml",
	".mli":     "ocaml",
	".nim":     "nim",
	".nix":     "nix",
	".csv":     "csv",
	".tsv":     "tsv",
	".diff":    "diff",
	".patch":   "diff",
}

// ComputeETag computes Ello's strong file ETag: first 16 hex chars of SHA-256.
func ComputeETag(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// HashReaderETag streams r into SHA-256 and returns the 16-char strong ETag.
func HashReaderETag(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// IsBinarySample sniffs whether sample represents binary data based on NUL
// bytes, incremental UTF-8 validity, and disallowed ASCII control byte ratio.
func IsBinarySample(sample []byte, isPartial bool) bool {
	if len(sample) == 0 {
		return false
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if !isValidUTF8Sample(sample, isPartial) {
		return true
	}
	controlCount := 0
	for _, b := range sample {
		if (b < 32 && !isAllowedControlByte(b)) || b == 127 {
			controlCount++
		}
	}
	return float64(controlCount)/float64(len(sample)) > binaryControlRatioThreshold
}

func isAllowedControlByte(b byte) bool {
	switch b {
	case 8, 9, 10, 12, 13, 27:
		return true
	default:
		return false
	}
}

func isValidUTF8Sample(sample []byte, isPartial bool) bool {
	if utf8.Valid(sample) {
		return true
	}
	if !isPartial {
		return false
	}
	trimMax := min(3, len(sample))
	for trim := 1; trim <= trimMax; trim++ {
		prefix := sample[:len(sample)-trim]
		tail := sample[len(sample)-trim:]
		if utf8.Valid(prefix) && !utf8.FullRune(tail) && isValidUTF8RunePrefix(tail) {
			return true
		}
	}
	return false
}

func isValidUTF8RunePrefix(tail []byte) bool {
	if len(tail) == 0 {
		return false
	}
	lead := tail[0]
	var expected int
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		expected = 2
	case lead >= 0xE0 && lead <= 0xEF:
		expected = 3
	case lead >= 0xF0 && lead <= 0xF4:
		expected = 4
	default:
		return false
	}
	if len(tail) >= expected {
		return false
	}
	for _, b := range tail[1:] {
		if b < 0x80 || b > 0xBF {
			return false
		}
	}
	return true
}

// DetectLanguage infers a syntax-highlighting language identifier from relPath.
func DetectLanguage(relPath string, isBinary bool) string {
	if isBinary {
		return "binary"
	}
	base := path.Base(strings.ReplaceAll(relPath, `\`, "/"))
	lower := strings.ToLower(base)
	if lang, ok := filenameLanguageMap[lower]; ok {
		return lang
	}
	if strings.HasPrefix(lower, ".env.") {
		return "dotenv"
	}
	if strings.HasPrefix(lower, "dockerfile.") {
		return "dockerfile"
	}
	ext := path.Ext(lower)
	if lang, ok := extensionLanguageMap[ext]; ok {
		return lang
	}
	if len(ext) > 1 && len(ext) <= 12 && isASCIIAlnum(ext[1:]) {
		return ext[1:]
	}
	return "plaintext"
}

func isASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return len(s) > 0
}
