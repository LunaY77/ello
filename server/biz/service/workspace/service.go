package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultDiscoverMaxDepth = 8
	defaultDiscoverMaxRepos = 200
)

var defaultSkipDirs = map[string]struct{}{
	"node_modules":  {},
	".venv":         {},
	"venv":          {},
	"target":        {},
	".git":          {},
	"__pycache__":   {},
	"dist":          {},
	"build":         {},
	".tox":          {},
	".mypy_cache":   {},
	".pytest_cache": {},
	".ruff_cache":   {},
	".next":         {},
	".nuxt":         {},
	"vendor":        {},
	".cargo":        {},
}

// ChangeEventHook receives committed SQLite Outbox change_events rows for
// realtime fan-out without coupling the workspace domain service to realtime/hub.
type ChangeEventHook func(ev *model.ChangeEvent)

// WorktreeSleepHook is invoked before marking an active worktree sleeping so
// runtime owners can reclaim idle terminals or watchers.
type WorktreeSleepHook func(ctx context.Context, worktreeID string) error

// CommitDraftGenerator is an optional model callback that drafts a Conventional
// Commit message from an isolated untrusted staged-diff prompt.
type CommitDraftGenerator func(ctx context.Context, isolatedPrompt string, hint *string) (string, error)

// ServiceConfig wires DAL, directory browser, Git runner, and optional hooks.
type ServiceConfig struct {
	DB               *dal.DBPair
	Browser          *DirectoryBrowser
	GitRunner        *GitRunner
	WorktreesBaseDir string
	OnChangeEvent    ChangeEventHook
	OnWorktreeSleep  WorktreeSleepHook
	DraftGenerator   CommitDraftGenerator
}

// Service implements Ello's managed Projects, nested Git repositories,
// Worktree lifecycle, 5-dimensional Diff, Hunk patching, Checkpoints, and Git
// write operations.
type Service struct {
	db               *dal.DBPair
	browser          *DirectoryBrowser
	git              *GitRunner
	worktreesBaseDir string
	onChangeEvent    ChangeEventHook
	onWorktreeSleep  WorktreeSleepHook
	draftGenerator   CommitDraftGenerator
}

// NewService constructs a Workspace domain Service.
func NewService(cfg ServiceConfig) *Service {
	runner := cfg.GitRunner
	if runner == nil {
		if cfg.Browser != nil && cfg.Browser.git != nil {
			runner = cfg.Browser.git
		} else {
			runner = NewGitRunner(nil)
		}
	}
	return &Service{
		db:               cfg.DB,
		browser:          cfg.Browser,
		git:              runner,
		worktreesBaseDir: strings.TrimSpace(cfg.WorktreesBaseDir),
		onChangeEvent:    cfg.OnChangeEvent,
		onWorktreeSleep:  cfg.OnWorktreeSleep,
		draftGenerator:   cfg.DraftGenerator,
	}
}

// SQLiteBundle groups the initialized SQLite DBPair, DirectoryBrowser,
// Service, and PrService for standalone wiring.
type SQLiteBundle struct {
	Browser *DirectoryBrowser
	Service *Service
	PRs     *PrService
	db      *dal.DBPair
}

// SQLiteBundleConfig configures OpenSQLiteBundle.
type SQLiteBundleConfig struct {
	DBPath             string
	AllowedBrowseRoots []string
	WorktreesBaseDir   string
	OnOutboxCommit     func(entity, action, entityID string)
}

// OpenSQLiteBundle opens a dual-pool SQLite database and wires DirectoryBrowser,
// Service, and PrService without exposing DAL internals to HTTP handlers.
func OpenSQLiteBundle(ctx context.Context, cfg SQLiteBundleConfig) (*SQLiteBundle, error) {
	pair, err := dal.Open(ctx, dal.Options{Path: cfg.DBPath})
	if err != nil {
		return nil, err
	}
	br, err := NewDirectoryBrowser(DirectoryBrowserConfig{
		AllowedBrowseRoots: cfg.AllowedBrowseRoots,
	})
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	var changeHook ChangeEventHook
	if cfg.OnOutboxCommit != nil {
		changeHook = func(ev *model.ChangeEvent) {
			cfg.OnOutboxCommit(ev.Entity, ev.Action, ev.EntityID)
		}
	}
	svc := NewService(ServiceConfig{
		DB:               pair,
		Browser:          br,
		WorktreesBaseDir: cfg.WorktreesBaseDir,
		OnChangeEvent:    changeHook,
	})
	prs := NewPrService(PrServiceConfig{Workspace: svc})
	return &SQLiteBundle{
		Browser: br,
		Service: svc,
		PRs:     prs,
		db:      pair,
	}, nil
}

// Close stops active clone tasks and closes the underlying SQLite pools.
func (b *SQLiteBundle) Close() error {
	if b == nil {
		return nil
	}
	if b.Browser != nil {
		b.Browser.Close()
	}
	if b.db != nil {
		return b.db.Close()
	}
	return nil
}

// Browser returns the underlying DirectoryBrowser, if configured.
func (s *Service) Browser() *DirectoryBrowser {
	return s.browser
}

// Git returns the underlying GitRunner.
func (s *Service) Git() *GitRunner {
	return s.git
}

func (s *Service) notifyCommittedEvents(events []*model.ChangeEvent) {
	if s.onChangeEvent == nil {
		return
	}
	for _, ev := range events {
		s.onChangeEvent(ev)
	}
}

func (s *Service) requireProjectRow(ctx context.Context, projectID string) (*model.Project, error) {
	p := s.db.ReaderQuery.Project
	row, err := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage("Project not found.").
				WithDetails(map[string]string{"entity": "project", "entity_id": projectID})
		}
		return nil, fmt.Errorf("load project %q: %w", projectID, err)
	}
	return row, nil
}

func (s *Service) requireWorktreeRow(ctx context.Context, worktreeID string) (*model.Worktree, error) {
	w := s.db.ReaderQuery.Worktree
	row, err := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return nil, fmt.Errorf("load worktree %q: %w", worktreeID, err)
	}
	return row, nil
}

func (s *Service) requireActiveBot(ctx context.Context, botID string) (*model.Bot, error) {
	b := s.db.ReaderQuery.Bot
	row, err := b.WithContext(ctx).Where(b.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage("Bot not found.").
				WithDetails(map[string]string{"entity": "bot", "entity_id": botID})
		}
		return nil, fmt.Errorf("load bot %q: %w", botID, err)
	}
	if row.ArchivedAt != nil {
		return nil, errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Target bot '%s' is archived.", botID),
		).WithDetails(map[string]string{"bot_id": botID})
	}
	return row, nil
}

func (s *Service) resolveProjectRepoDir(project *model.Project, repoRelPath string) (string, error) {
	target, err := ResolveContainedPath(project.RootPath, repoRelPath, "repo_path")
	if err != nil {
		return "", err
	}
	isGit, _ := DetectGitMarker(target)
	if !isGit {
		disp := repoRelPath
		if disp == "" {
			disp = "."
		}
		return "", errno.NotAGitRepo.WithMessage(
			fmt.Sprintf("Directory is not a Git repository: %s", disp),
		).WithDetails(map[string]string{"repo_path": repoRelPath})
	}
	return target, nil
}

func (s *Service) resolveWorktreeRepoDir(
	ctx context.Context,
	worktreeID string,
	repoPath *string,
) (repoDir, normRel string, wt *model.Worktree, err error) {
	wt, err = s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return "", "", nil, err
	}
	if repoPath != nil {
		normRel = strings.Trim(strings.ReplaceAll(strings.TrimSpace(*repoPath), `\`, "/"), "/")
	}
	target := wt.Path
	if normRel != "" {
		target, err = ResolveContainedPath(wt.Path, normRel, "repo_path")
		if err != nil {
			return "", "", nil, err
		}
	}
	isGit, _ := DetectGitMarker(target)
	if !isGit {
		disp := normRel
		if disp == "" {
			disp = "."
		}
		return "", "", nil, errno.NotAGitRepo.WithMessage(
			fmt.Sprintf("Worktree path is not a Git repository: %s", disp),
		).WithDetails(map[string]string{"worktree_id": worktreeID, "repo_path": normRel})
	}
	return target, normRel, wt, nil
}

// GetWorktreeRepoContext returns (repoDir, repoRel, branch, remoteURL, provider)
// for collaborative services such as PrService.
func (s *Service) GetWorktreeRepoContext(
	ctx context.Context,
	worktreeID string,
	repoPath *string,
) (repoDir, normRel, branch string, remoteURL, provider *string, err error) {
	repoDir, normRel, _, err = s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return "", "", "", nil, nil, err
	}
	branchRes, _ := s.git.RunGit(ctx, repoDir, []string{"symbolic-ref", "--short", "HEAD"}, nil, DefaultShortGitTimeout, false)
	if branchRes.ReturnCode == 0 {
		branch = strings.TrimSpace(branchRes.StdoutText())
	}
	remoteRes, _ := s.git.RunGit(ctx, repoDir, []string{"remote", "get-url", "origin"}, nil, DefaultShortGitTimeout, false)
	if remoteRes.ReturnCode == 0 {
		if raw := strings.TrimSpace(remoteRes.StdoutText()); raw != "" {
			redacted := RedactURLCredentials(raw)
			remoteURL = &redacted
			provider = DetectGitProvider(redacted)
		}
	}
	return repoDir, normRel, branch, remoteURL, provider, nil
}

func (s *Service) detectDefaultBranch(ctx context.Context, repoReal string, fallback *string) *string {
	sym, _ := s.git.RunGit(ctx, repoReal, []string{"symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, nil, DefaultShortGitTimeout, false)
	if sym.ReturnCode == 0 {
		raw := strings.TrimSpace(sym.StdoutText())
		raw = strings.TrimPrefix(raw, "origin/")
		if raw != "" {
			return &raw
		}
	}
	for _, cand := range []string{"main", "master"} {
		chk, _ := s.git.RunGit(ctx, repoReal, []string{"rev-parse", "--verify", "refs/heads/" + cand}, nil, DefaultShortGitTimeout, false)
		if chk.ReturnCode == 0 {
			c := cand
			return &c
		}
	}
	return fallback
}

func (s *Service) inspectRepo(ctx context.Context, relPath, repoReal string, isWorktree bool) *wsmodel.NestedRepoInfo {
	branchRes, _ := s.git.RunGit(ctx, repoReal, []string{"symbolic-ref", "--short", "HEAD"}, nil, DefaultShortGitTimeout, false)
	branch := ""
	if branchRes.ReturnCode == 0 {
		branch = strings.TrimSpace(branchRes.StdoutText())
	}
	if branch == "" {
		shortRes, _ := s.git.RunGit(ctx, repoReal, []string{"rev-parse", "--short", "HEAD"}, nil, DefaultShortGitTimeout, false)
		if shortRes.ReturnCode == 0 {
			branch = strings.TrimSpace(shortRes.StdoutText())
		}
	}
	var fallback *string
	if branch != "" {
		b := branch
		fallback = &b
	}
	defaultBranch := s.detectDefaultBranch(ctx, repoReal, fallback)

	var remoteURL, provider *string
	remoteRes, _ := s.git.RunGit(ctx, repoReal, []string{"remote", "get-url", "origin"}, nil, DefaultShortGitTimeout, false)
	if remoteRes.ReturnCode == 0 {
		if raw := strings.TrimSpace(remoteRes.StdoutText()); raw != "" {
			redacted := RedactURLCredentials(raw)
			remoteURL = &redacted
			provider = DetectGitProvider(redacted)
		}
	}
	dirtyRes, _ := s.git.RunGit(ctx, repoReal, []string{"status", "--porcelain"}, nil, DefaultShortGitTimeout, false)
	isDirty := dirtyRes.ReturnCode == 0 && strings.TrimSpace(dirtyRes.StdoutText()) != ""

	return &wsmodel.NestedRepoInfo{
		RelPath:       relPath,
		Path:          repoReal,
		Branch:        branch,
		DefaultBranch: defaultBranch,
		RemoteUrl:     remoteURL,
		GitProvider:   provider,
		IsDirty:       isDirty,
		IsWorktree:    isWorktree,
	}
}

type discoveredGitDir struct {
	relPath    string
	realPath   string
	isWorktree bool
}

type discoverDirItem struct {
	realPath string
	relPath  string
	depth    int
}

// DiscoverGitDirs recursively discovers Git repositories under rootReal while
// skipping noisy build/vendor directories and strictly refusing symlinks or
// Windows NTFS Directory Junctions that escape rootReal (or loop via inodes).
func DiscoverGitDirs(rootReal string, maxDepth, maxRepos int) []discoveredGitDir {
	type inodeKey struct {
		dev uint64
		ino uint64
	}
	found := make([]discoveredGitDir, 0, 8)
	visitedInodes := make(map[inodeKey]struct{}, 32)
	visitedPaths := make(map[string]struct{}, 32)
	stack := []discoverDirItem{{realPath: rootReal, relPath: "", depth: 0}}

	for len(stack) > 0 && len(found) < maxRepos {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		fi, err := os.Stat(cur.realPath)
		if err != nil || !fi.IsDir() {
			continue
		}
		if dev, ino, ok := pathInodeKey(fi); ok {
			k := inodeKey{dev: dev, ino: ino}
			if _, seen := visitedInodes[k]; seen {
				continue
			}
			visitedInodes[k] = struct{}{}
		}
		pk := normPathKey(cur.realPath)
		if _, seen := visitedPaths[pk]; seen {
			continue
		}
		visitedPaths[pk] = struct{}{}

		isGit, isWT := DetectGitMarker(cur.realPath)
		if isGit {
			found = append(found, discoveredGitDir{
				relPath:    cur.relPath,
				realPath:   cur.realPath,
				isWorktree: isWT,
			})
		}
		if cur.depth < maxDepth {
			stack = append(stack, scanNestedChildDirs(cur.realPath, cur.relPath, cur.depth, rootReal)...)
		}
	}

	sort.Slice(found, func(i, j int) bool { return found[i].relPath < found[j].relPath })
	return found
}

func scanNestedChildDirs(curReal, curRel string, depth int, rootReal string) []discoverDirItem {
	entries, err := os.ReadDir(curReal)
	if err != nil {
		return nil
	}
	children := make([]discoverDirItem, 0, len(entries))
	for _, entry := range entries {
		if item, ok := resolveNestedChildDir(entry, curReal, curRel, depth, rootReal); ok {
			children = append(children, item)
		}
	}
	sort.Slice(children, func(i, j int) bool { return children[i].relPath > children[j].relPath })
	return children
}

func resolveNestedChildDir(entry os.DirEntry, curReal, curRel string, depth int, rootReal string) (discoverDirItem, bool) {
	name := entry.Name()
	if _, skip := defaultSkipDirs[name]; skip {
		return discoverDirItem{}, false
	}
	fullPath := filepath.Join(curReal, name)
	isLink, lErr := IsSymlinkOrReparsePoint(fullPath)
	if lErr != nil {
		return discoverDirItem{}, false
	}
	rel := name
	if curRel != "" {
		rel = curRel + "/" + name
	}
	if !isLink {
		if !entry.IsDir() {
			return discoverDirItem{}, false
		}
		return discoverDirItem{realPath: fullPath, relPath: rel, depth: depth + 1}, true
	}
	targetClean, rErr := ResolveLinkOrJunctionTarget(fullPath)
	if rErr != nil {
		return discoverDirItem{}, false
	}
	if !IsWithinRoot(rootReal, targetClean) {
		return discoverDirItem{}, false
	}
	fi, sErr := os.Stat(targetClean)
	if sErr != nil || !fi.IsDir() {
		return discoverDirItem{}, false
	}
	return discoverDirItem{realPath: targetClean, relPath: rel, depth: depth + 1}, true
}

// DiscoverNestedRepos discovers all Git repositories under rootPath and probes
// their live branch/remote/dirty metadata with bounded concurrency.
func (s *Service) DiscoverNestedRepos(ctx context.Context, rootPath string) []*wsmodel.NestedRepoInfo {
	rootReal, err := CanonicalizePath(rootPath)
	if err != nil {
		rootReal = rootPath
	}
	candidates := DiscoverGitDirs(rootReal, defaultDiscoverMaxDepth, defaultDiscoverMaxRepos)
	results := make([]*wsmodel.NestedRepoInfo, len(candidates))
	if len(candidates) == 0 {
		return results
	}
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, cand := range candidates {
		wg.Add(1)
		sem <- struct{}{}
		idx, item := i, cand
		gopool.CtxGo(ctx, func() {
			defer func() {
				<-sem
				wg.Done()
			}()
			results[idx] = s.inspectRepo(ctx, item.relPath, item.realPath, item.isWorktree)
		})
	}
	wg.Wait()
	return results
}

func (s *Service) readGitFile(ctx context.Context, repoDir, filename string) (string, bool) {
	res, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--git-dir"}, nil, DefaultShortGitTimeout, false)
	if res.ReturnCode != 0 {
		return "", false
	}
	gitDirRaw := strings.TrimSpace(res.StdoutText())
	gitDir := gitDirRaw
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(repoDir, gitDir)
	}
	target := filepath.Join(gitDir, filename)
	raw, err := os.ReadFile(target)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func (s *Service) checkProjectRevisionConflict(ctx context.Context, tx *query.Query, projectID string, expectedRev int64) error {
	p := tx.Project
	cur, err := p.WithContext(ctx).Select(p.Revision).Where(p.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage("Project not found.").
				WithDetails(map[string]string{"entity": "project", "entity_id": projectID})
		}
		return fmt.Errorf("check project revision %q: %w", projectID, err)
	}
	return errno.RevisionConflict.WithDetails(map[string]string{
		"entity":            "project",
		"entity_id":         projectID,
		"expected_revision": strconv.FormatInt(expectedRev, 10),
		"current_revision":  strconv.FormatInt(cur.Revision, 10),
	})
}

func (s *Service) checkWorktreeRevisionConflict(ctx context.Context, tx *query.Query, worktreeID string, expectedRev int64) error {
	w := tx.Worktree
	cur, err := w.WithContext(ctx).Select(w.Revision).Where(w.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return fmt.Errorf("check worktree revision %q: %w", worktreeID, err)
	}
	return errno.RevisionConflict.WithDetails(map[string]string{
		"entity":            "worktree",
		"entity_id":         worktreeID,
		"expected_revision": strconv.FormatInt(expectedRev, 10),
		"current_revision":  strconv.FormatInt(cur.Revision, 10),
	})
}

// ListProjects returns cursor-paginated managed Projects (HTTP-105).
func (s *Service) ListProjects(
	ctx context.Context,
	includeArchived bool,
	cursor string,
	limit int,
) (*wsmodel.ProjectListResponse, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		return nil, errno.ValidationError.WithMessage("limit must be between 1 and 200.")
	}
	var cursorUpdatedAt, cursorID string
	if cursor != "" {
		parts, err := DecodeCursorParts(cursor, 2)
		if err != nil {
			return nil, err
		}
		cursorUpdatedAt, cursorID = parts[0], parts[1]
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.Project{})
	if !includeArchived {
		db = db.Where("archived_at IS NULL")
	}
	if cursor != "" {
		db = db.Where("(updated_at < ?) OR (updated_at = ? AND id < ?)", cursorUpdatedAt, cursorUpdatedAt, cursorID)
	}
	var rows []model.Project
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]*wsmodel.ProjectInfo, 0, len(rows))
	for i := range rows {
		items = append(items, ProjectRowToInfo(&rows[i]))
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		c := EncodeCursor(last.UpdatedAt, last.ID)
		nextCursor = &c
	}
	return &wsmodel.ProjectListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// RegisterProject registers a local directory as a managed Project, discovers
// nested Git repositories, and atomically creates the primary Worktree plus
// change_events Outbox entries (HTTP-106).
func (s *Service) RegisterProject(
	ctx context.Context,
	rootPath string,
	name, defaultBotID *string,
	hostID string,
) (*wsmodel.ProjectInfo, error) {
	realRoot, err := s.resolveProjectRootForRegister(rootPath)
	if err != nil {
		return nil, err
	}
	p := s.db.ReaderQuery.Project
	if existing, gErr := p.WithContext(ctx).Where(p.RootPath.Eq(realRoot)).First(); gErr == nil && existing != nil {
		return nil, errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Project already registered for path: %s", realRoot),
		).WithDetails(map[string]string{"project_id": existing.ID, "root_path": realRoot})
	}
	if defaultBotID != nil && strings.TrimSpace(*defaultBotID) != "" {
		if _, bErr := s.requireActiveBot(ctx, *defaultBotID); bErr != nil {
			return nil, bErr
		}
	}

	discovered := s.DiscoverNestedRepos(ctx, realRoot)
	var rootRepo *wsmodel.NestedRepoInfo
	nestedRels := make([]string, 0, len(discovered))
	for _, repo := range discovered {
		if repo.RelPath == "" {
			rootRepo = repo
		} else {
			nestedRels = append(nestedRels, repo.RelPath)
		}
	}

	projectName := ""
	if name != nil {
		projectName = strings.TrimSpace(*name)
	}
	if projectName == "" {
		projectName = filepath.Base(realRoot)
		if projectName == "" || projectName == "." || projectName == string(filepath.Separator) {
			projectName = realRoot
		}
	}
	if strings.TrimSpace(hostID) == "" {
		hostID = "local"
	}

	return s.persistRegisteredProject(ctx, realRoot, projectName, hostID, defaultBotID, rootRepo, nestedRels)
}

func (s *Service) resolveProjectRootForRegister(rootPath string) (string, error) {
	if s.browser != nil {
		return s.browser.NormalizeDirPath(rootPath)
	}
	cleaned, err := ValidateAbsolutePathSyntax(rootPath, "root_path")
	if err != nil {
		return "", err
	}
	expanded, err := ExpandHome(cleaned)
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	realRoot, err := CanonicalizePath(expanded)
	if err != nil {
		if errors.Is(err, errno.PathAccessDenied) {
			return "", err
		}
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	fi, statErr := os.Stat(realRoot)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", errno.ResourceNotFound.WithMessage("Directory not found.").
				WithDetails(map[string]string{"entity": "directory", "entity_id": realRoot})
		}
		return "", errno.PathAccessDenied.WithMessage("Directory is not accessible.")
	}
	if !fi.IsDir() {
		return "", errno.InvalidWorkspacePath.WithMessage("Project root_path must be a directory.").
			WithDetails(map[string]string{"path": realRoot})
	}
	return realRoot, nil
}

func (s *Service) persistRegisteredProject(
	ctx context.Context,
	realRoot, projectName, hostID string,
	defaultBotID *string,
	rootRepo *wsmodel.NestedRepoInfo,
	nestedRels []string,
) (*wsmodel.ProjectInfo, error) {
	nestedJSON, err := marshalCompactJSON(nestedRels)
	if err != nil {
		return nil, fmt.Errorf("marshal nested_repos: %w", err)
	}
	pid, err := constants.NewPrefixedID(constants.PrefixProject)
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	wid, err := constants.NewPrefixedID(constants.PrefixWorktree)
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	now := s.db.NowISO()
	rev1 := int64(1)

	projRow := &model.Project{
		ID:              pid,
		Name:            projectName,
		RootPath:        realRoot,
		HostID:          hostID,
		NestedReposJSON: nestedJSON,
		DefaultBotID:    defaultBotID,
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	wtRow := &model.Worktree{
		ID:             wid,
		ProjectID:      pid,
		RepoRelPath:    "",
		Path:           realRoot,
		IsPrimary:      1,
		KanbanStatus:   KanbanStatusInProgress,
		SleepState:     SleepStateActive,
		NotesMD:        "",
		LinkedRefsJSON: "[]",
		Revision:       1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if rootRepo != nil {
		projRow.IsGitRepo = 1
		projRow.DefaultBranch = rootRepo.DefaultBranch
		projRow.RepoRemote = rootRepo.RemoteUrl
		projRow.GitProvider = rootRepo.GitProvider
		wtRow.Branch = rootRepo.Branch
		wtRow.BaseBranch = rootRepo.DefaultBranch
	}

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Project.WithContext(ctx).Create(projRow); err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return nil, errno.WorkspaceConflict.WithMessage("Project already registered for path.").
					WithDetails(map[string]string{"root_path": realRoot})
			}
			return nil, fmt.Errorf("insert project: %w", err)
		}
		if err := tx.Worktree.WithContext(ctx).Create(wtRow); err != nil {
			return nil, fmt.Errorf("insert primary worktree: %w", err)
		}
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionCreated,
				EntityID: pid,
				Scope:    map[string]string{"project_id": pid},
				Revision: &rev1,
				Patch:    map[string]any{"name": projectName, "nested_repos_count": len(nestedRels)},
			},
			{
				Entity:   "worktree",
				Action:   dal.ChangeActionCreated,
				EntityID: wid,
				Scope:    map[string]string{"project_id": pid, "worktree_id": wid},
				Revision: &rev1,
				Patch:    map[string]any{"branch": wtRow.Branch, "is_primary": true},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return ProjectRowToInfo(projRow), nil
}

// GetProject fetches a single managed Project by ID (HTTP-108).
func (s *Service) GetProject(ctx context.Context, projectID string) (*wsmodel.ProjectInfo, error) {
	row, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return ProjectRowToInfo(row), nil
}

// ProjectPatchInput distinguishes omitted fields from explicit null clears.
type ProjectPatchInput struct {
	ExpectedRevision int32
	HasName          bool
	Name             *string
	HasDefaultBotID  bool
	DefaultBotID     *string
	HasDefaultBranch bool
	DefaultBranch    *string
	HasGHAccount     bool
	GHAccount        *wsmodel.GitHubAccountBinding
}

// UpdateProject updates Project metadata using optimistic expected_revision CAS (HTTP-109).
func (s *Service) UpdateProject(ctx context.Context, projectID string, in ProjectPatchInput) (*wsmodel.ProjectInfo, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.HasDefaultBotID && in.DefaultBotID != nil && strings.TrimSpace(*in.DefaultBotID) != "" {
		if _, err := s.requireActiveBot(ctx, *in.DefaultBotID); err != nil {
			return nil, err
		}
	}
	values, patch, err := buildProjectPatchMap(in, s.db.NowISO())
	if err != nil {
		return nil, err
	}

	var updated *model.Project
	expectedRev := int64(in.ExpectedRevision)
	nextRev := expectedRev + 1
	values["revision"] = nextRev

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(expectedRev)).
			Updates(values)
		if uErr != nil {
			return nil, fmt.Errorf("update project %q: %w", projectID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, s.checkProjectRevisionConflict(ctx, tx, projectID, expectedRev)
		}
		row, fErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload project %q: %w", projectID, fErr)
		}
		updated = row
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionUpdated,
				EntityID: projectID,
				Scope:    map[string]string{"project_id": projectID},
				Revision: &row.Revision,
				Patch:    patch,
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return ProjectRowToInfo(updated), nil
}

func buildProjectPatchMap(in ProjectPatchInput, nowISO string) (values, patch map[string]any, err error) {
	values = map[string]any{"updated_at": nowISO}
	patch = make(map[string]any, 4)
	if in.HasName && in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return nil, nil, errno.ValidationError.WithMessage("name must not be blank.")
		}
		values["name"] = trimmed
		patch["name"] = trimmed
	}
	if in.HasDefaultBotID {
		values["default_bot_id"] = in.DefaultBotID
		patch["default_bot_id"] = in.DefaultBotID
	}
	if err := applyProjectDefaultBranchPatch(in, values, patch); err != nil {
		return nil, nil, err
	}
	if err := applyProjectGHAccountPatch(in, values, patch); err != nil {
		return nil, nil, err
	}
	return values, patch, nil
}

func applyProjectDefaultBranchPatch(in ProjectPatchInput, values, patch map[string]any) error {
	if !in.HasDefaultBranch {
		return nil
	}
	if in.DefaultBranch == nil {
		values["default_branch"] = nil
		patch["default_branch"] = nil
		return nil
	}
	safeBranch, err := ValidateGitBranchArg(*in.DefaultBranch, "default_branch")
	if err != nil {
		return err
	}
	values["default_branch"] = &safeBranch
	patch["default_branch"] = &safeBranch
	return nil
}

func applyProjectGHAccountPatch(in ProjectPatchInput, values, patch map[string]any) error {
	if !in.HasGHAccount {
		return nil
	}
	if in.GHAccount == nil {
		values["gh_account_json"] = nil
		patch["gh_account_json"] = nil
		return nil
	}
	if err := validateGHAccountBinding(in.GHAccount); err != nil {
		return err
	}
	encoded, err := marshalCompactJSON(in.GHAccount)
	if err != nil {
		return fmt.Errorf("marshal gh_account: %w", err)
	}
	values["gh_account_json"] = encoded
	patch["gh_account_json"] = encoded
	return nil
}

func validateGHAccountBinding(b *wsmodel.GitHubAccountBinding) error {
	host := strings.TrimSpace(b.Host)
	if host == "" {
		host = "github.com"
	}
	user := strings.TrimSpace(b.User)
	if user == "" || strings.ContainsAny(host+user, " \t\r\n") || len(host) > 255 || len(user) > 128 {
		return errno.ValidationError.WithMessage("GitHub account host and user must be non-blank without whitespace.")
	}
	b.Host = host
	b.User = user
	return nil
}

// DeleteProject unregisters a managed Project without touching disk files (HTTP-107).
func (s *Service) DeleteProject(ctx context.Context, projectID string) error {
	committed, err := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		res, dErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).Delete()
		if dErr != nil {
			return nil, fmt.Errorf("delete project %q: %w", projectID, dErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage("Project not found.").
				WithDetails(map[string]string{"entity": "project", "entity_id": projectID})
		}
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionDeleted,
				EntityID: projectID,
				Scope:    map[string]string{"project_id": projectID},
			},
		}, nil
	})
	if err != nil {
		return err
	}
	s.notifyCommittedEvents(committed)
	return nil
}

// ListProjectRepos returns live metadata for the Project root repo and nested
// child repositories (HTTP-110).
func (s *Service) ListProjectRepos(ctx context.Context, projectID string) (*wsmodel.ProjectReposResponse, error) {
	project, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	relPaths := make([]string, 0, 8)
	if project.IsGitRepo != 0 {
		relPaths = append(relPaths, "")
	}
	relPaths = append(relPaths, DecodeJSONStringSlice(project.NestedReposJSON)...)
	if len(relPaths) == 0 {
		discovered := s.DiscoverNestedRepos(ctx, project.RootPath)
		return &wsmodel.ProjectReposResponse{
			ProjectId: project.ID,
			Revision:  int32(project.Revision),
			Items:     discovered,
		}, nil
	}

	items := make([]*wsmodel.NestedRepoInfo, len(relPaths))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, rel := range relPaths {
		wg.Add(1)
		sem <- struct{}{}
		idx, relPath := i, rel
		gopool.CtxGo(ctx, func() {
			defer func() {
				<-sem
				wg.Done()
			}()
			target, cErr := ResolveContainedPath(project.RootPath, relPath, "repo_path")
			if cErr != nil {
				return
			}
			isGit, isWT := DetectGitMarker(target)
			if !isGit {
				return
			}
			items[idx] = s.inspectRepo(ctx, relPath, target, isWT)
		})
	}
	wg.Wait()

	filtered := make([]*wsmodel.NestedRepoInfo, 0, len(items))
	for _, it := range items {
		if it != nil {
			filtered = append(filtered, it)
		}
	}
	return &wsmodel.ProjectReposResponse{
		ProjectId: project.ID,
		Revision:  int32(project.Revision),
		Items:     filtered,
	}, nil
}

// RescanProjectRepos rescans nested Git repositories and persists updated
// metadata + change_events Outbox atomically (HTTP-111).
func (s *Service) RescanProjectRepos(ctx context.Context, projectID string) (*wsmodel.ProjectReposResponse, error) {
	project, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	discovered := s.DiscoverNestedRepos(ctx, project.RootPath)
	var rootRepo *wsmodel.NestedRepoInfo
	nestedRels := make([]string, 0, len(discovered))
	for _, repo := range discovered {
		if repo.RelPath == "" {
			rootRepo = repo
		} else {
			nestedRels = append(nestedRels, repo.RelPath)
		}
	}
	nestedJSON, err := marshalCompactJSON(nestedRels)
	if err != nil {
		return nil, fmt.Errorf("marshal nested_repos: %w", err)
	}

	isGitVal := int64(0)
	var defBranch, remote, provider *string
	if rootRepo != nil {
		isGitVal = 1
		defBranch = rootRepo.DefaultBranch
		remote = rootRepo.RemoteUrl
		provider = rootRepo.GitProvider
	}
	nextRev := project.Revision + 1
	values := map[string]any{
		"is_git_repo":       isGitVal,
		"nested_repos_json": nestedJSON,
		"default_branch":    defBranch,
		"repo_remote":       remote,
		"git_provider":      provider,
		"revision":          nextRev,
		"updated_at":        s.db.NowISO(),
	}

	var updated *model.Project
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(project.Revision)).
			Updates(values)
		if uErr != nil {
			return nil, fmt.Errorf("rescan project %q: %w", projectID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, s.checkProjectRevisionConflict(ctx, tx, projectID, project.Revision)
		}
		row, fErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload project %q: %w", projectID, fErr)
		}
		updated = row
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionUpdated,
				EntityID: projectID,
				Scope:    map[string]string{"project_id": projectID},
				Revision: &row.Revision,
				Patch:    map[string]any{"nested_repos": nestedRels},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return &wsmodel.ProjectReposResponse{
		ProjectId: updated.ID,
		Revision:  int32(updated.Revision),
		Items:     discovered,
	}, nil
}

// InitProject initializes a new Git repository under parentDir and registers it
// as a managed Project (HTTP-122).
func (s *Service) InitProject(ctx context.Context, req *wsmodel.ProjectInitRequest) (*wsmodel.ProjectInitResponse, error) {
	if s.browser == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Directory browser is not configured.")
	}
	initRes, err := s.browser.InitRepository(
		ctx,
		req.ParentDir,
		req.Name,
		req.DefaultBranch,
		req.CreateGitignore,
		req.GitignoreContent,
		req.CreateReadme,
		req.ReadmeContent,
	)
	if err != nil {
		return nil, err
	}
	projName := initRes.Name
	project, err := s.RegisterProject(ctx, initRes.Path, &projName, req.DefaultBotId, "local")
	if err != nil {
		removeAllWithRetry(initRes.Path)
		return nil, err
	}
	return &wsmodel.ProjectInitResponse{
		Project:      project,
		Branch:       initRes.Branch,
		CreatedFiles: initRes.CreatedFiles,
	}, nil
}

// CloneProject starts an asynchronous git clone job that registers the cloned
// directory as a managed Project upon completion (HTTP-120).
func (s *Service) CloneProject(ctx context.Context, req *wsmodel.ProjectCloneRequest) (*wsmodel.CloneJob, error) {
	if s.browser == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Directory browser is not configured.")
	}
	onCloned := func(cCtx context.Context, clonedPath, clonedName string, botID *string) (string, error) {
		n := clonedName
		info, err := s.RegisterProject(cCtx, clonedPath, &n, botID, "local")
		if err != nil {
			return "", err
		}
		return info.Id, nil
	}
	return s.browser.StartClone(ctx, req.GitUrl, req.ParentDir, req.Name, req.DefaultBotId, onCloned)
}

// GetCloneJob returns the current status snapshot of an async clone job (HTTP-121).
func (s *Service) GetCloneJob(_ context.Context, jobID string) (*wsmodel.CloneJob, error) {
	if s.browser == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Directory browser is not configured.")
	}
	job := s.browser.GetCloneJob(jobID)
	if job == nil {
		return nil, errno.ResourceNotFound.WithMessage("Clone job not found.").
			WithDetails(map[string]string{"entity": "clone_job", "entity_id": jobID})
	}
	return job, nil
}
