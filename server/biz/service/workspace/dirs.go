package workspace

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

	"github.com/bytedance/gopkg/util/gopool"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// DefaultMaxListEntries caps immediate subdirectories returned by GET /v1/fs/dirs.
	DefaultMaxListEntries = 500
	// DefaultGitDetectConcurrency bounds parallel .git marker probes during dir listing.
	DefaultGitDetectConcurrency = 32
	// DefaultCloneTimeout caps asynchronous git clone execution duration.
	DefaultCloneTimeout = 300 * time.Second
	// DefaultMaxRetainedCloneJobs bounds in-memory CloneJob history.
	DefaultMaxRetainedCloneJobs = 256
	// maxCloneStderrTailBytes bounds captured stderr tail from git clone.
	maxCloneStderrTailBytes = 8192
)

// OnClonedFunc registers a freshly cloned directory as a managed Project and
// returns its assigned project ID.
type OnClonedFunc func(ctx context.Context, clonedPath, name string, defaultBotID *string) (string, error)

// CloneEventFunc receives lifecycle progress notifications for async clone jobs.
type CloneEventFunc func(eventName string, job *wsmodel.CloneJob)

// DirectoryBrowserConfig configures DirectoryBrowser limits and callbacks.
type DirectoryBrowserConfig struct {
	AllowedBrowseRoots   []string
	MaxEntries           int
	GitDetectConcurrency int
	CloneTimeout         time.Duration
	MaxRetainedJobs      int
	GitRunner            *GitRunner
	OnCloneEvent         CloneEventFunc
}

// DirectoryBrowser provides safe local directory browsing, git init, and
// asynchronous git clone job orchestration within configured browse roots.
type DirectoryBrowser struct {
	allowedRoots         []string
	maxEntries           int
	gitDetectConcurrency int
	cloneTimeout         time.Duration
	maxRetainedJobs      int
	git                  *GitRunner
	onCloneEvent         CloneEventFunc

	mu             sync.Mutex
	jobs           map[string]*wsmodel.CloneJob
	jobOrder       []string
	pendingTargets map[string]struct{}
	activeCancels  map[string]context.CancelFunc
	activeDone     map[string]chan struct{}
}

// NewDirectoryBrowser constructs a DirectoryBrowser with validated defaults.
func NewDirectoryBrowser(cfg DirectoryBrowserConfig) (*DirectoryBrowser, error) {
	roots, err := NormalizeAllowedRoots(cfg.AllowedBrowseRoots)
	if err != nil {
		return nil, err
	}
	maxEntries := cfg.MaxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultMaxListEntries
	}
	detectConc := cfg.GitDetectConcurrency
	if detectConc <= 0 {
		detectConc = DefaultGitDetectConcurrency
	}
	cloneTimeout := cfg.CloneTimeout
	if cloneTimeout <= 0 {
		cloneTimeout = DefaultCloneTimeout
	}
	maxJobs := cfg.MaxRetainedJobs
	if maxJobs <= 0 {
		maxJobs = DefaultMaxRetainedCloneJobs
	}
	runner := cfg.GitRunner
	if runner == nil {
		runner = NewGitRunner(nil)
	}
	return &DirectoryBrowser{
		allowedRoots:         roots,
		maxEntries:           maxEntries,
		gitDetectConcurrency: detectConc,
		cloneTimeout:         cloneTimeout,
		maxRetainedJobs:      maxJobs,
		git:                  runner,
		onCloneEvent:         cfg.OnCloneEvent,
		jobs:                 make(map[string]*wsmodel.CloneJob),
		jobOrder:             make([]string, 0, 16),
		pendingTargets:       make(map[string]struct{}),
		activeCancels:        make(map[string]context.CancelFunc),
		activeDone:           make(map[string]chan struct{}),
	}, nil
}

// AllowedRoots returns a defensive copy of the canonical browse roots.
func (b *DirectoryBrowser) AllowedRoots() []string {
	out := make([]string, len(b.allowedRoots))
	copy(out, b.allowedRoots)
	return out
}

// NormalizeDirPath resolves rawPath within allowed roots and verifies that it
// exists and is a directory.
func (b *DirectoryBrowser) NormalizeDirPath(rawPath string) (string, error) {
	realPath, err := ResolveBrowsePath(rawPath, b.allowedRoots)
	if err != nil {
		return "", err
	}
	fi, statErr := os.Stat(realPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", errno.ResourceNotFound.WithMessage(
				fmt.Sprintf("Directory not found: %s", realPath),
			).WithDetails(map[string]string{"entity": "directory", "entity_id": realPath})
		}
		return "", errno.PathAccessDenied.WithMessage("Directory is not accessible.").WithCause(statErr)
	}
	if !fi.IsDir() {
		return "", errno.InvalidWorkspacePath.WithMessage("Target path is not a directory.").
			WithDetails(map[string]string{"path": realPath})
	}
	return realPath, nil
}

type dirCandidate struct {
	name     string
	realPath string
}

// ListDirs safely enumerates immediate subdirectories under rawPath, filtering
// out symlinks and NTFS Directory Junctions that escape allowed browse roots.
func (b *DirectoryBrowser) ListDirs(
	ctx context.Context,
	rawPath string,
	includeHidden bool,
	limit int,
) (*wsmodel.DirectoryListing, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit < 0 || limit > b.maxEntries {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("limit must be between 1 and %d.", b.maxEntries),
		)
	}
	effectiveLimit := b.maxEntries
	if limit > 0 && limit < effectiveLimit {
		effectiveLimit = limit
	}

	realPath, err := b.NormalizeDirPath(rawPath)
	if err != nil {
		return nil, err
	}

	candidates, err := scanDirCandidates(realPath, b.allowedRoots, includeHidden)
	if err != nil {
		return nil, err
	}

	truncated := len(candidates) > effectiveLimit
	selected := candidates
	if truncated {
		selected = candidates[:effectiveLimit]
	}

	entries := b.inspectCandidates(ctx, selected)
	rawParent := filepath.Dir(realPath)
	var parentPtr *string
	if normPathKey(rawParent) != normPathKey(realPath) && IsWithinRoots(rawParent, b.allowedRoots) {
		p := rawParent
		parentPtr = &p
	}

	return &wsmodel.DirectoryListing{
		Path:      realPath,
		Parent:    parentPtr,
		Entries:   entries,
		Truncated: truncated,
		Roots:     b.navigableRoots(),
	}, nil
}

func scanDirCandidates(realDir string, allowedRoots []string, includeHidden bool) ([]dirCandidate, error) {
	dirEntries, err := os.ReadDir(realDir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, errno.PathAccessDenied.WithMessage("Directory is not readable.").
				WithDetails(map[string]string{"path": realDir})
		}
		return nil, errno.InvalidWorkspacePath.WithMessage(err.Error())
	}

	candidates := make([]dirCandidate, 0, len(dirEntries))
	for _, entry := range dirEntries {
		name := entry.Name()
		if !includeHidden && strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(realDir, name)
		childReal, ok := resolveAllowedChildDir(fullPath, allowedRoots)
		if !ok {
			continue
		}
		candidates = append(candidates, dirCandidate{name: name, realPath: childReal})
	}
	sort.Slice(candidates, func(i, j int) bool {
		li := strings.ToLower(candidates[i].name)
		lj := strings.ToLower(candidates[j].name)
		if li != lj {
			return li < lj
		}
		return candidates[i].name < candidates[j].name
	})
	return candidates, nil
}

// resolveAllowedChildDir checks whether fullPath resolves to a directory inside
// allowedRoots while safely inspecting symlinks and Windows NTFS Directory Junctions.
func resolveAllowedChildDir(fullPath string, allowedRoots []string) (string, bool) {
	realChild, err := CanonicalizePath(fullPath)
	if err != nil {
		return "", false
	}
	fi, sErr := os.Stat(realChild)
	if sErr != nil || !fi.IsDir() {
		return "", false
	}
	if !IsWithinRoots(realChild, allowedRoots) {
		return "", false
	}
	return realChild, true
}

func (b *DirectoryBrowser) inspectCandidates(ctx context.Context, selected []dirCandidate) []*wsmodel.DirectoryEntry {
	entries := make([]*wsmodel.DirectoryEntry, len(selected))
	if len(selected) == 0 {
		return entries
	}
	if len(selected) <= 8 {
		for i, c := range selected {
			entries[i] = inspectSingleDirEntry(c)
		}
		return entries
	}

	sem := make(chan struct{}, b.gitDetectConcurrency)
	var wg sync.WaitGroup
	for i, c := range selected {
		wg.Add(1)
		sem <- struct{}{}
		idx, cand := i, c
		gopool.CtxGo(ctx, func() {
			defer func() {
				<-sem
				wg.Done()
			}()
			entries[idx] = inspectSingleDirEntry(cand)
		})
	}
	wg.Wait()
	return entries
}

func inspectSingleDirEntry(c dirCandidate) *wsmodel.DirectoryEntry {
	readable := isDirReadable(c.realPath)
	var isGit, isWT bool
	if readable {
		isGit, isWT = DetectGitMarker(c.realPath)
	}
	return &wsmodel.DirectoryEntry{
		Name:          c.name,
		Path:          c.realPath,
		IsGitRepo:     isGit,
		IsGitWorktree: isWT,
		Readable:      readable,
	}
}

func (b *DirectoryBrowser) navigableRoots() []string {
	top := make([]string, 0, len(b.allowedRoots))
	for i, cand := range b.allowedRoots {
		containedByOther := false
		for j, other := range b.allowedRoots {
			if i == j {
				continue
			}
			if IsWithinRoot(other, cand) {
				containedByOther = true
				break
			}
		}
		if !containedByOther {
			top = append(top, cand)
		}
	}
	if len(top) == 0 {
		return b.AllowedRoots()
	}
	return top
}

func removeAllWithRetry(targetPath string) {
	for attempt := range 4 {
		if _, err := os.Lstat(targetPath); errors.Is(err, os.ErrNotExist) {
			return
		}
		_ = filepath.WalkDir(targetPath, func(p string, _ os.DirEntry, wErr error) error {
			if wErr == nil {
				clearReadOnlyForRemove(p)
			}
			return nil
		})
		if err := os.RemoveAll(targetPath); err == nil {
			return
		}
		if attempt < 3 {
			time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
		}
	}
}
