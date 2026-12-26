package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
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
	maxCloneStderrTailBytes     = 8192
)

var (
	allowedCloneSchemes = map[string]struct{}{
		"https": {}, "http": {}, "ssh": {}, "git": {}, "file": {},
	}
	scpCloneURLRe   = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*@[A-Za-z0-9._][A-Za-z0-9._-]*:[A-Za-z0-9._/~-]+$`)
	cloneProgressRe = regexp.MustCompile(`(?i)(Counting objects|Compressing objects|Receiving objects|Resolving deltas|Updating files):\s+(\d{1,3})%`)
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
	GitRunner            *wsgit.Runner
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
	git                  *wsgit.Runner
	onCloneEvent         CloneEventFunc

	mu             sync.Mutex
	jobs           map[string]*wsmodel.CloneJob
	jobOrder       []string
	pendingTargets map[string]struct{}
	activeCancels  map[string]context.CancelFunc
	activeDone     map[string]chan struct{}
}

// GitInitOutcome captures the result of initializing a new local Git repository.
type GitInitOutcome struct {
	Path         string
	Name         string
	Branch       string
	CreatedFiles []string
}

// DefaultBrowseRoots returns the default allowed local browse roots ($HOME plus
// mounted Windows drives or POSIX volume mounts).
func DefaultBrowseRoots() []string {
	roots := make([]string, 0, 8)
	seen := make(map[string]struct{}, 8)
	if home, err := os.UserHomeDir(); err == nil {
		appendUniqueRoot(&roots, seen, home)
	}
	for _, r := range enumeratePlatformRoots() {
		appendUniqueRoot(&roots, seen, r)
	}
	return roots
}

// NormalizeAllowedRoots canonicalizes and deduplicates an allowed root slice.
// When roots is nil, DefaultBrowseRoots is returned.
func NormalizeAllowedRoots(roots []string) ([]string, error) {
	if roots == nil {
		return DefaultBrowseRoots(), nil
	}
	out := make([]string, 0, len(roots))
	seen := make(map[string]struct{}, len(roots))
	for _, raw := range roots {
		if err := wsgit.RejectNullBytes(raw, "allowed_browse_root"); err != nil {
			return nil, err
		}
		appendUniqueRoot(&out, seen, raw)
	}
	return out, nil
}

func appendUniqueRoot(roots *[]string, seen map[string]struct{}, candidate string) {
	if strings.TrimSpace(candidate) == "" {
		return
	}
	expanded, err := wsgit.ExpandHome(candidate)
	if err != nil {
		return
	}
	realPath, err := wsgit.CanonicalizePath(expanded)
	if err != nil || realPath == "" {
		return
	}
	key := wsgit.NormPathKey(realPath)
	if _, exists := seen[key]; exists {
		return
	}
	seen[key] = struct{}{}
	*roots = append(*roots, realPath)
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
		runner = wsgit.NewRunner(nil)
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
	realPath, err := wsgit.ResolveBrowsePath(rawPath, b.allowedRoots)
	if err != nil {
		return "", err
	}
	fi, statErr := os.Stat(realPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", errno.NotFound.WithMessage(
				fmt.Sprintf("Directory not found: %s", realPath),
			).WithDetails(map[string]string{"entity": "directory", "entity_id": realPath})
		}
		return "", errno.WorkspacePathForbidden.WithMessage("Directory is not accessible.").WithCause(statErr)
	}
	if !fi.IsDir() {
		return "", errno.WorkspaceInvalidPath.WithMessage("Target path is not a directory.").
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
	if wsgit.NormPathKey(rawParent) != wsgit.NormPathKey(realPath) && wsgit.IsWithinRoots(rawParent, b.allowedRoots) {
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
			return nil, errno.WorkspacePathForbidden.WithMessage("Directory is not readable.").
				WithDetails(map[string]string{"path": realDir})
		}
		return nil, errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}

	candidates := make([]dirCandidate, 0, len(dirEntries))
	for _, entry := range dirEntries {
		name := entry.Name()
		if !includeHidden && strings.HasPrefix(name, ".") {
			continue
		}
		realChild, cErr := wsgit.CanonicalizePath(filepath.Join(realDir, name))
		if cErr != nil {
			continue
		}
		fi, sErr := os.Stat(realChild)
		if sErr != nil || !fi.IsDir() || !wsgit.IsWithinRoots(realChild, allowedRoots) {
			continue
		}
		candidates = append(candidates, dirCandidate{name: name, realPath: realChild})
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
		isGit, isWT = wsgit.DetectGitMarker(c.realPath)
	}
	return &wsmodel.DirectoryEntry{
		Name:          c.name,
		Path:          c.realPath,
		IsGitRepo:     isGit,
		IsGitWorktree: isWT,
		Readable:      readable,
	}
}

func isDirReadable(dirPath string) bool {
	f, err := os.Open(dirPath)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func (b *DirectoryBrowser) navigableRoots() []string {
	top := make([]string, 0, len(b.allowedRoots))
	for i, cand := range b.allowedRoots {
		containedByOther := false
		for j, other := range b.allowedRoots {
			if i == j {
				continue
			}
			if wsgit.IsWithinRoot(other, cand) {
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

// --- Repository Initialization ---

// InitRepository creates a new directory under parentDir, runs git init, and
// optionally writes .gitignore and README.md inside an os.Root sandbox.
func (b *DirectoryBrowser) InitRepository(
	ctx context.Context,
	parentDir, name, defaultBranch string,
	createGitignore bool,
	gitignoreContent *string,
	createReadme bool,
	readmeContent *string,
) (*GitInitOutcome, error) {
	parentReal, err := b.NormalizeDirPath(parentDir)
	if err != nil {
		return nil, err
	}
	safeName, err := wsgit.ValidateSingleName(name, "name")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	safeBranch, err := wsgit.ValidateGitRefArg(defaultBranch, "default_branch")
	if err != nil {
		return nil, err
	}

	targetReal, err := b.prepareInitDir(parentReal, safeName)
	if err != nil {
		return nil, err
	}

	createdFiles, initErr := b.runGitInitAndSeed(
		ctx, targetReal, safeName, safeBranch,
		createGitignore, gitignoreContent, createReadme, readmeContent,
	)
	if initErr != nil {
		removeAllWithRetry(targetReal)
		return nil, initErr
	}
	return &GitInitOutcome{
		Path:         targetReal,
		Name:         safeName,
		Branch:       safeBranch,
		CreatedFiles: createdFiles,
	}, nil
}

func (b *DirectoryBrowser) prepareInitDir(parentReal, safeName string) (string, error) {
	targetJoined := filepath.Join(parentReal, safeName)
	if _, lErr := os.Lstat(targetJoined); lErr == nil {
		return "", errno.Conflict.WithMessage(
			fmt.Sprintf("Target directory already exists: %s", safeName),
		).WithDetails(map[string]string{"path": targetJoined})
	}
	targetReal, err := wsgit.CanonicalizePath(targetJoined)
	if err != nil || !wsgit.IsWithinRoots(targetReal, b.allowedRoots) {
		return "", errno.WorkspacePathForbidden.WithMessage("Target directory is outside allowed browse roots.").
			WithDetails(map[string]string{"path": targetJoined})
	}
	if err := os.Mkdir(targetJoined, 0o755); err != nil {
		return "", errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}
	finalReal, err := wsgit.CanonicalizePath(targetJoined)
	if err != nil || !wsgit.IsWithinRoots(finalReal, b.allowedRoots) {
		removeAllWithRetry(targetJoined)
		return "", errno.WorkspacePathForbidden.WithMessage("Target directory is outside allowed browse roots.").
			WithDetails(map[string]string{"path": targetJoined})
	}
	return finalReal, nil
}

func (b *DirectoryBrowser) runGitInitAndSeed(
	ctx context.Context,
	targetReal, safeName, safeBranch string,
	createGitignore bool,
	gitignoreContent *string,
	createReadme bool,
	readmeContent *string,
) ([]string, error) {
	res, err := b.git.RunGit(ctx, targetReal, []string{"init", "-b", safeBranch}, nil, wsgit.DefaultGitTimeout, false)
	if err != nil {
		return nil, err
	}
	if res.ReturnCode != 0 {
		if _, err := b.git.RunGit(ctx, targetReal, []string{"init"}, nil, wsgit.DefaultGitTimeout, true); err != nil {
			return nil, err
		}
		if _, err := b.git.RunGit(ctx, targetReal, []string{"symbolic-ref", "HEAD", "refs/heads/" + safeBranch}, nil, 15*time.Second, true); err != nil {
			return nil, err
		}
	}
	return writeInitFilesSandboxed(targetReal, safeName, createGitignore, gitignoreContent, createReadme, readmeContent)
}

func writeInitFilesSandboxed(
	targetDir, name string,
	createGitignore bool,
	gitignoreContent *string,
	createReadme bool,
	readmeContent *string,
) ([]string, error) {
	created := make([]string, 0, 2)
	if !createGitignore && !createReadme {
		return created, nil
	}
	root, err := wsgit.OpenDirRoot(targetDir)
	if err != nil {
		return nil, fmt.Errorf("open init target root: %w", err)
	}
	defer func() { _ = root.Close() }()

	if createGitignore {
		body := "__pycache__/\n.venv/\nnode_modules/\ndist/\nbuild/\n.env\n.DS_Store\n"
		if gitignoreContent != nil {
			body = *gitignoreContent
		}
		if err := writeFileInRoot(root, ".gitignore", body); err != nil {
			return nil, err
		}
		created = append(created, ".gitignore")
	}
	if createReadme {
		body := fmt.Sprintf("# %s\n", name)
		if readmeContent != nil {
			body = *readmeContent
		}
		if err := writeFileInRoot(root, "README.md", body); err != nil {
			return nil, err
		}
		created = append(created, "README.md")
	}
	return created, nil
}

func writeFileInRoot(root *os.Root, relPath, body string) error {
	f, err := root.Create(relPath)
	if err != nil {
		return fmt.Errorf("create %s: %w", relPath, err)
	}
	if _, err := io.WriteString(f, body); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", relPath, err)
	}
	return f.Close()
}

// --- Async Git Clone Orchestration & URL Validation ---

func cloneJobCopy(src *wsmodel.CloneJob) *wsmodel.CloneJob {
	if src == nil {
		return nil
	}
	return &wsmodel.CloneJob{
		JobId:        src.JobId,
		GitUrl:       src.GitUrl,
		TargetPath:   src.TargetPath,
		Name:         src.Name,
		DefaultBotId: src.DefaultBotId,
		Status:       src.Status,
		Stage:        src.Stage,
		ProgressPct:  src.ProgressPct,
		ProjectId:    src.ProjectId,
		ErrorCode:    src.ErrorCode,
		ErrorMessage: src.ErrorMessage,
		CreatedAt:    src.CreatedAt,
		UpdatedAt:    src.UpdatedAt,
	}
}

// GetCloneJob returns a defensive copy of a clone job by ID, or nil if unknown.
func (b *DirectoryBrowser) GetCloneJob(jobID string) *wsmodel.CloneJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	job, ok := b.jobs[jobID]
	if !ok {
		return nil
	}
	return cloneJobCopy(job)
}

// WaitCloneJob waits until an active clone job finishes or ctx expires.
func (b *DirectoryBrowser) WaitCloneJob(ctx context.Context, jobID string) (*wsmodel.CloneJob, error) {
	b.mu.Lock()
	doneCh := b.activeDone[jobID]
	b.mu.Unlock()

	if doneCh != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	job := b.GetCloneJob(jobID)
	if job == nil {
		return nil, errno.NotFound.WithMessage("Clone job not found.").
			WithDetails(map[string]string{"entity": "clone_job", "entity_id": jobID})
	}
	return job, nil
}

// Close cancels all running async clone tasks and waits for cleanup.
func (b *DirectoryBrowser) Close() {
	b.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(b.activeCancels))
	dones := make([]chan struct{}, 0, len(b.activeDone))
	for _, fn := range b.activeCancels {
		cancels = append(cancels, fn)
	}
	for _, ch := range b.activeDone {
		dones = append(dones, ch)
	}
	b.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	for _, ch := range dones {
		<-ch
	}
}

// StartClone validates clone inputs and dispatches an async `git clone --progress --`
// worker via gopool.CtxGo with TreeGuard protection.
func (b *DirectoryBrowser) StartClone(
	ctx context.Context,
	gitURL, parentDir string,
	name, defaultBotID *string,
	onCloned OnClonedFunc,
) (*wsmodel.CloneJob, error) {
	parentReal, err := b.NormalizeDirPath(parentDir)
	if err != nil {
		return nil, err
	}
	execURL, redactedURL, err := ValidateCloneURL(gitURL, b.allowedRoots)
	if err != nil {
		return nil, err
	}
	var safeName string
	if name != nil && strings.TrimSpace(*name) != "" {
		safeName, err = wsgit.ValidateSingleName(*name, "name")
	} else {
		safeName, err = DeriveRepoNameFromURL(execURL)
	}
	if err != nil {
		return nil, err
	}

	targetJoined := filepath.Join(parentReal, safeName)
	if _, lErr := os.Lstat(targetJoined); lErr == nil {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Target clone directory already exists: %s", safeName),
		).WithDetails(map[string]string{"path": targetJoined})
	}
	targetReal, err := wsgit.CanonicalizePath(targetJoined)
	if err != nil || !wsgit.IsWithinRoots(targetReal, b.allowedRoots) {
		return nil, errno.WorkspacePathForbidden.WithMessage("Target clone path is outside allowed browse roots.").
			WithDetails(map[string]string{"path": targetJoined})
	}

	jobID, err := constants.NewPrefixedID("clone_")
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	now := wsgit.FormatUTCNow()
	pct0 := int32(0)
	job := &wsmodel.CloneJob{
		JobId:        jobID,
		GitUrl:       redactedURL,
		TargetPath:   targetReal,
		Name:         safeName,
		DefaultBotId: defaultBotID,
		Status:       "queued",
		Stage:        "queued",
		ProgressPct:  &pct0,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	taskCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	doneCh := make(chan struct{})
	targetKey := wsgit.NormPathKey(targetReal)

	b.mu.Lock()
	if _, dup := b.pendingTargets[targetKey]; dup {
		b.mu.Unlock()
		cancel()
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Another clone job is already targeting: %s", safeName),
		).WithDetails(map[string]string{"path": targetReal})
	}
	b.pendingTargets[targetKey] = struct{}{}
	b.activeCancels[jobID] = cancel
	b.activeDone[jobID] = doneCh
	b.storeJobLocked(job)
	b.mu.Unlock()

	gopool.CtxGo(taskCtx, func() {
		defer func() {
			cancel()
			b.mu.Lock()
			delete(b.pendingTargets, targetKey)
			delete(b.activeCancels, jobID)
			delete(b.activeDone, jobID)
			b.evictTerminalJobsLocked()
			b.mu.Unlock()
			close(doneCh)
		}()
		b.runCloneTask(taskCtx, jobID, execURL, targetJoined, safeName, defaultBotID, onCloned)
	})

	return cloneJobCopy(job), nil
}

func (b *DirectoryBrowser) storeJobLocked(job *wsmodel.CloneJob) {
	if _, exists := b.jobs[job.JobId]; !exists {
		b.jobOrder = append(b.jobOrder, job.JobId)
	}
	b.jobs[job.JobId] = cloneJobCopy(job)
	b.evictTerminalJobsLocked()
}

func (b *DirectoryBrowser) evictTerminalJobsLocked() {
	if len(b.jobs) <= b.maxRetainedJobs {
		return
	}
	kept := make([]string, 0, len(b.jobOrder))
	for _, id := range b.jobOrder {
		if len(b.jobs) > b.maxRetainedJobs && !b.isJobActiveLocked(id) {
			delete(b.jobs, id)
			continue
		}
		kept = append(kept, id)
	}
	b.jobOrder = kept
}

func (b *DirectoryBrowser) isJobActiveLocked(jobID string) bool {
	if _, active := b.activeCancels[jobID]; active {
		return true
	}
	oldJob := b.jobs[jobID]
	return oldJob != nil && (oldJob.Status == "queued" || oldJob.Status == "running")
}

func (b *DirectoryBrowser) updateJob(jobID string, mutate func(j *wsmodel.CloneJob), eventName string) *wsmodel.CloneJob {
	b.mu.Lock()
	cur, ok := b.jobs[jobID]
	if !ok {
		b.mu.Unlock()
		return nil
	}
	updated := cloneJobCopy(cur)
	mutate(updated)
	updated.UpdatedAt = wsgit.FormatUTCNow()
	b.storeJobLocked(updated)
	b.mu.Unlock()

	if eventName != "" && b.onCloneEvent != nil {
		b.onCloneEvent(eventName, cloneJobCopy(updated))
	}
	return updated
}

func (b *DirectoryBrowser) runCloneTask(
	ctx context.Context,
	jobID, execURL, targetPath, safeName string,
	defaultBotID *string,
	onCloned OnClonedFunc,
) {
	pct0 := int32(0)
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.Status = "running"
		j.Stage = "cloning"
		j.ProgressPct = &pct0
	}, "project.clone_progress")

	if _, lErr := os.Lstat(targetPath); lErr == nil {
		b.recordCloneFailure(jobID, "clone_failed", fmt.Sprintf("Target path already exists: %s", safeName))
		return
	}

	runCtx, cancel := context.WithTimeout(ctx, b.cloneTimeout)
	defer cancel()

	stderrText, exitCode, runErr := b.execCloneProcess(runCtx, jobID, execURL, targetPath)
	if runErr != nil {
		removeAllWithRetry(targetPath)
		switch {
		case errors.Is(runCtx.Err(), context.DeadlineExceeded):
			b.recordCloneFailure(jobID, "timeout", fmt.Sprintf("Git clone timed out after %.0fs.", b.cloneTimeout.Seconds()))
		case errors.Is(ctx.Err(), context.Canceled):
			b.recordCloneCancelled(jobID)
		default:
			b.recordCloneFailure(jobID, "clone_failed", runErr.Error())
		}
		return
	}
	if exitCode != 0 {
		removeAllWithRetry(targetPath)
		reason, msg := ClassifyCloneError(stderrText)
		b.recordCloneFailure(jobID, reason, msg)
		return
	}

	b.finalizeCloneSuccess(ctx, jobID, targetPath, safeName, defaultBotID, onCloned)
}

func (b *DirectoryBrowser) execCloneProcess(
	runCtx context.Context,
	jobID, execURL, targetPath string,
) (stderrText string, exitCode int, err error) {
	cmd := exec.CommandContext(runCtx, "git", "clone", "--progress", "--", execURL, targetPath)
	cmd.Env = wsgit.BuildSafeSubprocessEnv(nil)

	stderrPipe, pipeErr := cmd.StderrPipe()
	if pipeErr != nil {
		return "", -1, pipeErr
	}
	guard, guardErr := proc.NewTreeGuard()
	if guardErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if startErr := cmd.Start(); startErr != nil {
		return "", -1, startErr
	}
	if guardErr == nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
		stopWatch := context.AfterFunc(runCtx, func() {
			_ = guard.Close()
		})
		defer stopWatch()
	}

	stderrText = b.consumeCloneStderr(jobID, stderrPipe)
	waitErr := cmd.Wait()
	if runCtx.Err() != nil {
		return stderrText, -1, runCtx.Err()
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return stderrText, exitErr.ExitCode(), nil
		}
		return stderrText, -1, waitErr
	}
	return stderrText, 0, nil
}

func (b *DirectoryBrowser) consumeCloneStderr(jobID string, r io.Reader) string {
	var tail bytes.Buffer
	reader := bufio.NewReader(r)
	var lastStage string
	lastPct := int32(-1)

	for {
		chunk, err := readCloneLine(reader)
		if len(chunk) > 0 {
			appendBoundedTail(&tail, chunk, maxCloneStderrTailBytes)
			if stage, pct, ok := ParseCloneProgressLine(string(chunk)); ok {
				if stage != lastStage || pct != lastPct {
					lastStage, lastPct = stage, pct
					p := pct
					b.updateJob(jobID, func(j *wsmodel.CloneJob) {
						j.Stage = stage
						j.ProgressPct = &p
					}, "project.clone_progress")
				}
			}
		}
		if err != nil {
			break
		}
	}
	return tail.String()
}

func readCloneLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		ch, err := r.ReadByte()
		if err != nil {
			return buf, err
		}
		if ch == '\r' || ch == '\n' {
			return buf, nil
		}
		buf = append(buf, ch)
		if len(buf) >= 2048 {
			return buf, nil
		}
	}
}

func appendBoundedTail(buf *bytes.Buffer, chunk []byte, maxBytes int) {
	buf.Write(chunk)
	buf.WriteByte('\n')
	if buf.Len() > maxBytes {
		trimmed := append([]byte(nil), buf.Bytes()[buf.Len()-maxBytes:]...)
		buf.Reset()
		buf.Write(trimmed)
	}
}

func (b *DirectoryBrowser) finalizeCloneSuccess(
	ctx context.Context,
	jobID, targetPath, safeName string,
	defaultBotID *string,
	onCloned OnClonedFunc,
) {
	realCloned, err := wsgit.CanonicalizePath(targetPath)
	if err != nil {
		realCloned = targetPath
	}
	var projectID *string
	if onCloned != nil {
		pct95 := int32(95)
		b.updateJob(jobID, func(j *wsmodel.CloneJob) {
			j.Stage = "registering"
			j.ProgressPct = &pct95
		}, "project.clone_progress")
		pid, regErr := onCloned(ctx, realCloned, safeName, defaultBotID)
		if regErr != nil {
			removeAllWithRetry(realCloned)
			b.recordCloneFailure(jobID, "clone_failed", regErr.Error())
			return
		}
		if pid != "" {
			projectID = &pid
		}
	}
	pct100 := int32(100)
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.TargetPath = realCloned
		j.Status = "completed"
		j.Stage = "completed"
		j.ProgressPct = &pct100
		j.ProjectId = projectID
	}, "project.clone_completed")
}

func (b *DirectoryBrowser) recordCloneFailure(jobID, reason, message string) {
	r, m := reason, wsgit.RedactURLCredentialsInText(message)
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.Status = "failed"
		j.Stage = "failed"
		j.ErrorCode = &r
		j.ErrorMessage = &m
	}, "project.clone_failed")
}

func (b *DirectoryBrowser) recordCloneCancelled(jobID string) {
	r := "clone_failed"
	m := "Clone job was cancelled."
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.Status = "cancelled"
		j.Stage = "cancelled"
		j.ErrorCode = &r
		j.ErrorMessage = &m
	}, "")
}

// ValidateCloneURL validates a Git clone source URL, blocking option injection,
// ext::/fd:: transports, remote file:// hosts, double-decoded file:// traversal,
// and local sources outside allowedRoots.
func ValidateCloneURL(rawURL string, allowedRoots []string) (execURL, redactedURL string, err error) {
	if err := wsgit.RejectNullBytes(rawURL, "git_url"); err != nil {
		return "", "", err
	}
	cleaned := strings.TrimSpace(rawURL)
	lower := strings.ToLower(cleaned)
	if strings.HasPrefix(lower, "ext::") || strings.HasPrefix(lower, "fd::") {
		return "", "", errno.WorkspacePathForbidden.WithMessage("Unsupported or unsafe Git transport protocol.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	if cleaned == "" || strings.HasPrefix(cleaned, "-") || strings.ContainsAny(cleaned, " \t\r\n") {
		return "", "", errno.WorkspaceInvalidPath.WithMessage(
			"git_url must be non-empty without whitespace or leading '-'.",
		).WithDetails(map[string]string{"field": "git_url"})
	}
	if strings.Contains(cleaned, "://") {
		return validateSchemeCloneURL(cleaned, allowedRoots)
	}
	if scpCloneURLRe.MatchString(cleaned) {
		return cleaned, cleaned, nil
	}
	if strings.HasPrefix(cleaned, "~") || filepath.IsAbs(cleaned) {
		localReal, err := wsgit.ResolveBrowsePath(cleaned, allowedRoots)
		if err != nil {
			return "", "", err
		}
		return localReal, localReal, nil
	}
	return "", "", errno.WorkspaceInvalidPath.WithMessage("Unsupported git_url format.").
		WithDetails(map[string]string{"field": "git_url"})
}

func validateSchemeCloneURL(cleaned string, allowedRoots []string) (string, string, error) {
	parsed, err := url.Parse(cleaned)
	if err != nil {
		return "", "", errno.WorkspaceInvalidPath.WithMessage("Invalid git_url syntax.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	scheme := strings.ToLower(parsed.Scheme)
	if _, ok := allowedCloneSchemes[scheme]; !ok {
		return "", "", errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Unsupported git_url scheme: %s.", scheme),
		).WithDetails(map[string]string{"field": "git_url", "scheme": scheme})
	}
	if scheme == "file" {
		localPath, fErr := FileCloneURLToLocalPath(cleaned)
		if fErr != nil {
			return "", "", fErr
		}
		localReal, cErr := wsgit.CanonicalizePath(localPath)
		if cErr != nil || !wsgit.IsWithinRoots(localReal, allowedRoots) {
			return "", "", errno.WorkspacePathForbidden.WithMessage(
				"Local file:// clone source is outside allowed browse roots.",
			).WithDetails(map[string]string{"field": "git_url"})
		}
		return localReal, localReal, nil
	}
	host := parsed.Hostname()
	if host == "" {
		return "", "", errno.WorkspaceInvalidPath.WithMessage("git_url is missing a host.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	if strings.HasPrefix(host, "-") {
		return "", "", errno.WorkspaceInvalidPath.WithMessage("git_url host must not start with '-'.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	if parsed.User != nil && strings.HasPrefix(parsed.User.Username(), "-") {
		return "", "", errno.WorkspaceInvalidPath.WithMessage("git_url username must not start with '-'.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	return cleaned, wsgit.RedactURLCredentials(cleaned), nil
}

// FileCloneURLToLocalPath performs a single-pass percent-decode of a local
// file:// URL to a native filesystem path (never double-decoding %252e%252e),
// rejecting remote SMB hosts, drive-relative paths, NUL bytes, and NTFS ADS.
func FileCloneURLToLocalPath(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "file") {
		return "", errno.WorkspaceInvalidPath.WithMessage("Unsupported file clone URL scheme.").
			WithDetails(map[string]string{"field": "git_url"})
	}
	host := parsed.Host
	decodedPath, err := url.PathUnescape(parsed.EscapedPath())
	if err != nil {
		return "", errno.WorkspaceInvalidPath.WithMessage("Malformed percent-encoding in file:// URL.").
			WithDetails(map[string]string{"field": "git_url"})
	}

	var localPath string
	if runtime.GOOS == "windows" && len(host) == 2 && safefs.IsASCIIAlpha(host[0]) && host[1] == ':' {
		localPath = filepath.FromSlash(host + decodedPath)
	} else {
		if host != "" && !strings.EqualFold(host, "localhost") {
			return "", errno.WorkspacePathForbidden.WithMessage(
				fmt.Sprintf("Remote host in file:// clone URL is forbidden: %q", host),
			).WithDetails(map[string]string{"field": "git_url"})
		}
		if runtime.GOOS == "windows" && len(decodedPath) >= 3 &&
			decodedPath[0] == '/' && safefs.IsASCIIAlpha(decodedPath[1]) && decodedPath[2] == ':' {
			localPath = filepath.FromSlash(decodedPath[1:])
		} else {
			localPath = filepath.FromSlash(decodedPath)
		}
	}

	if strings.ContainsRune(localPath, '\x00') ||
		wsgit.HasWindowsExtendedPrefix(localPath) ||
		wsgit.IsWindowsUNCPath(localPath) ||
		wsgit.IsWindowsDriveRelative(localPath) ||
		wsgit.IsWindowsRootRelative(localPath) ||
		wsgit.HasNTFSADSSyntax(localPath) {
		return "", errno.WorkspacePathForbidden.WithMessage(
			"Local file:// clone source resolves to an unsafe or non-absolute path.",
		).WithDetails(map[string]string{"field": "git_url"})
	}
	if err := wsgit.CheckPathSegmentsSafety(localPath, "git_url"); err != nil {
		return "", err
	}
	return localPath, nil
}

// DeriveRepoNameFromURL extracts a clean default repository directory name from gitURL.
func DeriveRepoNameFromURL(gitURL string) (string, error) {
	trimmed := strings.TrimRight(gitURL, `/\`)
	var pathPart string
	switch {
	case strings.Contains(trimmed, "://"):
		if parsed, err := url.Parse(trimmed); err == nil {
			pathPart = strings.TrimRight(parsed.Path, "/")
		} else {
			pathPart = trimmed
		}
	case strings.ContainsRune(trimmed, ':') && !filepath.IsAbs(trimmed):
		idx := strings.LastIndexByte(trimmed, ':')
		pathPart = strings.TrimRight(trimmed[idx+1:], `/\`)
	default:
		pathPart = trimmed
	}
	norm := strings.ReplaceAll(pathPart, `\`, "/")
	leaf := norm
	if slash := strings.LastIndexByte(norm, '/'); slash >= 0 {
		leaf = norm[slash+1:]
	}
	leaf = strings.TrimSuffix(leaf, ".git")
	return wsgit.ValidateSingleName(leaf, "name")
}

// ParseCloneProgressLine extracts (stage, percentage) from a git clone stderr line.
func ParseCloneProgressLine(line string) (string, int32, bool) {
	m := cloneProgressRe.FindStringSubmatch(line)
	if len(m) < 3 {
		return "", 0, false
	}
	pctVal, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, false
	}
	pct := int32(min(100, max(0, pctVal)))
	switch strings.ToLower(m[1]) {
	case "counting objects":
		return "counting", pct, true
	case "compressing objects":
		return "compressing", pct, true
	case "receiving objects":
		return "receiving", pct, true
	case "resolving deltas":
		return "resolving", pct, true
	case "updating files":
		return "updating", pct, true
	default:
		return "cloning", pct, true
	}
}

// ClassifyCloneError maps git clone stderr into a stable CloneJob error_code and redacted summary.
func ClassifyCloneError(stderrText string) (reason, summary string) {
	_, gitReason := wsgit.ClassifyGitError(stderrText)
	rawLines := strings.Split(strings.ReplaceAll(stderrText, "\r", "\n"), "\n")
	summary = "Git clone failed."
	for i := len(rawLines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(rawLines[i]); trimmed != "" {
			summary = trimmed
			break
		}
	}
	summary = wsgit.RedactURLCredentialsInText(summary)
	if len(summary) > 300 {
		summary = summary[:297] + "..."
	}
	switch gitReason {
	case "git_auth_failed":
		return "auth_failed", summary
	case "git_repo_not_found":
		return "not_found", summary
	case "git_network_error":
		return "network_error", summary
	default:
		return "clone_failed", summary
	}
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
