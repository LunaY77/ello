// Package workspace implements Ello's managed Projects, nested Git repository
// discovery, local directory browsing, async Git clone orchestration, and
// Worktree lifecycle. Git status/diff/mutation primitives live in workspace/git
// and Pull Request queries live in workspace/prs.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsprs "github.com/LunaY77/ello/server/biz/service/workspace/prs"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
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

// ServiceConfig wires DAL, directory browser, Git runner, and optional hooks.
type ServiceConfig struct {
	DB               *dal.DBPair
	Browser          *DirectoryBrowser
	GitRunner        *wsgit.Runner
	WorktreesBaseDir string
	OnChangeEvent    ChangeEventHook
	OnWorktreeSleep  WorktreeSleepHook
	DraftGenerator   wsgit.CommitDraftGenerator
}

// Service implements Ello's managed Projects, nested Git repositories,
// Worktree lifecycle, and embedded Git operations (status, 5-dimensional diff,
// hunk patching, checkpoints, commit/merge/push).
type Service struct {
	*wsgit.Operations

	db               *dal.DBPair
	browser          *DirectoryBrowser
	git              *wsgit.Runner
	worktreesBaseDir string
	onChangeEvent    ChangeEventHook
	onWorktreeSleep  WorktreeSleepHook
}

var (
	_ wsgit.WorktreeResolver    = (*Service)(nil)
	_ wsprs.RepoContextProvider = (*Service)(nil)
)

// NewService constructs a Workspace domain Service.
func NewService(cfg ServiceConfig) *Service {
	runner := cfg.GitRunner
	if runner == nil {
		if cfg.Browser != nil && cfg.Browser.git != nil {
			runner = cfg.Browser.git
		} else {
			runner = wsgit.NewRunner(nil)
		}
	}
	svc := &Service{
		db:               cfg.DB,
		browser:          cfg.Browser,
		git:              runner,
		worktreesBaseDir: strings.TrimSpace(cfg.WorktreesBaseDir),
		onChangeEvent:    cfg.OnChangeEvent,
		onWorktreeSleep:  cfg.OnWorktreeSleep,
	}
	svc.Operations = wsgit.NewOperations(wsgit.OperationsConfig{
		DB:             cfg.DB,
		Runner:         runner,
		Resolver:       svc,
		DraftGenerator: cfg.DraftGenerator,
	})
	return svc
}

// SQLiteBundle groups the initialized SQLite DBPair, DirectoryBrowser,
// Service, and PrService for standalone wiring.
type SQLiteBundle struct {
	Browser *DirectoryBrowser
	Service *Service
	PRs     *wsprs.Service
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
	prSvc := wsprs.NewService(wsprs.Config{Workspace: svc})
	return &SQLiteBundle{
		Browser: br,
		Service: svc,
		PRs:     prSvc,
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

// Git returns the underlying Git subprocess runner.
func (s *Service) Git() *wsgit.Runner {
	return s.git
}

// GitOps returns the embedded Git Operations service.
func (s *Service) GitOps() *wsgit.Operations {
	return s.Operations
}

// NotifyCommittedEvents forwards committed Outbox change events to the configured hook.
func (s *Service) NotifyCommittedEvents(events []*model.ChangeEvent) {
	if s.onChangeEvent == nil {
		return
	}
	for _, ev := range events {
		s.onChangeEvent(ev)
	}
}

// RequireProject loads a managed Project row or returns ResourceNotFound.
func (s *Service) RequireProject(ctx context.Context, projectID string) (*model.Project, error) {
	p := s.db.ReaderQuery.Project
	row, err := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage("Project not found.").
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
			return nil, errno.NotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return nil, fmt.Errorf("load worktree %q: %w", worktreeID, err)
	}
	return row, nil
}

func (s *Service) requireActiveBot(ctx context.Context, botRef string) (*model.Bot, error) {
	trimmed := strings.TrimSpace(botRef)
	b := s.db.ReaderQuery.Bot
	row, err := b.WithContext(ctx).Where(b.ID.Eq(trimmed)).First()
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("load bot %q: %w", trimmed, err)
		}
		nameKey := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "@")))
		if nameKey == "" {
			return nil, errno.NotFound.WithMessage("Bot not found.").
				WithDetails(map[string]string{"entity": "bot", "entity_id": trimmed})
		}
		row, err = b.WithContext(ctx).Where(b.NameKey.Eq(nameKey), b.ArchivedAt.IsNull()).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				archived, aErr := b.WithContext(ctx).Where(b.NameKey.Eq(nameKey)).First()
				if aErr == nil && archived != nil && archived.ArchivedAt != nil {
					return nil, errno.Conflict.WithMessage(
						fmt.Sprintf("Target bot '%s' is archived.", archived.ID),
					).WithDetails(map[string]string{"bot_id": archived.ID})
				}
				return nil, errno.NotFound.WithMessage("Bot not found.").
					WithDetails(map[string]string{"entity": "bot", "entity_id": trimmed})
			}
			return nil, fmt.Errorf("load bot by name %q: %w", trimmed, err)
		}
	}
	if row.ArchivedAt != nil {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Target bot '%s' is archived.", row.ID),
		).WithDetails(map[string]string{"bot_id": row.ID})
	}
	return row, nil
}

func (s *Service) resolveProjectRepoDir(project *model.Project, repoRelPath string) (string, error) {
	target, err := wsgit.ResolveContainedPath(project.RootPath, repoRelPath, "repo_path")
	if err != nil {
		return "", err
	}
	isGit, _ := wsgit.DetectGitMarker(target)
	if !isGit {
		disp := repoRelPath
		if disp == "" {
			disp = "."
		}
		return "", errno.WorkspaceGitError.WithMessage(
			fmt.Sprintf("Directory is not a Git repository: %s", disp),
		).WithDetails(map[string]string{"repo_path": repoRelPath})
	}
	return target, nil
}

// ResolveWorktreeRepoDir resolves the canonical repository directory inside a
// worktree (optionally targeting a nested sub-repo) and verifies its .git marker.
func (s *Service) ResolveWorktreeRepoDir(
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
		target, err = wsgit.ResolveContainedPath(wt.Path, normRel, "repo_path")
		if err != nil {
			return "", "", nil, err
		}
	}
	isGit, _ := wsgit.DetectGitMarker(target)
	if !isGit {
		disp := normRel
		if disp == "" {
			disp = "."
		}
		return "", "", nil, errno.WorkspaceGitError.WithMessage(
			fmt.Sprintf("Worktree path is not a Git repository: %s", disp),
		).WithDetails(map[string]string{"worktree_id": worktreeID, "repo_path": normRel})
	}
	return target, normRel, wt, nil
}

// GetWorktreeRepoContext returns (repoDir, repoRel, branch, remoteURL, provider)
// for collaborative services such as workspace/prs.
func (s *Service) GetWorktreeRepoContext(
	ctx context.Context,
	worktreeID string,
	repoPath *string,
) (repoDir, normRel, branch string, remoteURL, provider *string, err error) {
	repoDir, normRel, _, err = s.ResolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return "", "", "", nil, nil, err
	}
	branchRes, bErr := s.git.RunGit(ctx, repoDir, []string{"symbolic-ref", "--short", "HEAD"}, nil, wsgit.DefaultShortGitTimeout, false)
	if bErr != nil {
		return "", "", "", nil, nil, bErr
	}
	if branchRes.ReturnCode == 0 {
		branch = strings.TrimSpace(branchRes.StdoutText())
	}
	remoteRes, rErr := s.git.RunGit(ctx, repoDir, []string{"remote", "get-url", "origin"}, nil, wsgit.DefaultShortGitTimeout, false)
	if rErr != nil {
		return "", "", "", nil, nil, rErr
	}
	if remoteRes.ReturnCode == 0 {
		if raw := strings.TrimSpace(remoteRes.StdoutText()); raw != "" {
			redacted := wsgit.RedactURLCredentials(raw)
			remoteURL = &redacted
			provider = wsgit.DetectGitProvider(redacted)
		}
	}
	return repoDir, normRel, branch, remoteURL, provider, nil
}

// GetWorktreeGHAccount returns the optional GitHub account/host binding stored
// on the parent project of worktreeID so PR lookups inject GH_HOST properly.
func (s *Service) GetWorktreeGHAccount(ctx context.Context, worktreeID string) (*wsmodel.GitHubAccountBinding, error) {
	wt, err := s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	project, err := s.RequireProject(ctx, wt.ProjectID)
	if err != nil {
		return nil, err
	}
	return DecodeGitHubAccountBinding(project.GHAccountJSON), nil
}

func (s *Service) checkProjectRevisionConflict(ctx context.Context, tx *query.Query, projectID string, expectedRev int64) error {
	p := tx.Project
	cur, err := p.WithContext(ctx).Select(p.Revision).Where(p.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage("Project not found.").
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
			return errno.NotFound.WithMessage("Worktree not found.").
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

// --- Projects CRUD, Init, Clone, and Nested Repo Discovery ---

// InitProject initializes a new Git repository under parentDir and registers it
// as a managed Project.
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
// directory as a managed Project upon completion.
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

// GetCloneJob returns the current status snapshot of an async clone job.
func (s *Service) GetCloneJob(_ context.Context, jobID string) (*wsmodel.CloneJob, error) {
	if s.browser == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Directory browser is not configured.")
	}
	job := s.browser.GetCloneJob(jobID)
	if job == nil {
		return nil, errno.NotFound.WithMessage("Clone job not found.").
			WithDetails(map[string]string{"entity": "clone_job", "entity_id": jobID})
	}
	return job, nil
}

// ListProjects returns cursor-paginated managed Projects.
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
		parts, err := wsgit.DecodeCursorParts(cursor, 2)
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
		c := wsgit.EncodeCursor(last.UpdatedAt, last.ID)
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
// change_events Outbox entries.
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
	if existing, gErr := p.WithContext(ctx).Where(p.RootPath.Eq(realRoot), p.ArchivedAt.IsNull()).First(); gErr == nil && existing != nil {
		return nil, errno.Conflict.WithMessage(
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
	cleaned, err := wsgit.ValidateAbsolutePathSyntax(rootPath, "root_path")
	if err != nil {
		return "", err
	}
	expanded, err := wsgit.ExpandHome(cleaned)
	if err != nil {
		return "", errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}
	realRoot, err := wsgit.CanonicalizePath(expanded)
	if err != nil {
		if errors.Is(err, errno.WorkspacePathForbidden) {
			return "", err
		}
		return "", errno.WorkspaceInvalidPath.WithMessage(err.Error())
	}
	fi, statErr := os.Stat(realRoot)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", errno.NotFound.WithMessage("Directory not found.").
				WithDetails(map[string]string{"entity": "directory", "entity_id": realRoot})
		}
		return "", errno.WorkspacePathForbidden.WithMessage("Directory is not accessible.")
	}
	if !fi.IsDir() {
		return "", errno.WorkspaceInvalidPath.WithMessage("Project root_path must be a directory.").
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
				return nil, errno.Conflict.WithMessage("Project already registered for path.").
					WithDetails(map[string]string{"root_path": realRoot})
			}
			return nil, fmt.Errorf("insert project: %w", err)
		}
		if err := tx.Worktree.WithContext(ctx).Create(wtRow); err != nil {
			if isWorktreePathConflictError(err) {
				return nil, errno.Conflict.WithMessage("Worktree path already exists in project.").
					WithDetails(map[string]string{"project_id": pid, "path": wtRow.Path})
			}
			return nil, fmt.Errorf("insert primary worktree: %w", err)
		}
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionCreated,
				EntityID: pid,
				Scope:    map[string]string{"project_id": pid},
				Revision: &rev1,
				Patch:    projectCreatedPatch{Name: projectName, NestedReposCount: len(nestedRels)},
			},
			{
				Entity:   "worktree",
				Action:   dal.ChangeActionCreated,
				EntityID: wid,
				Scope:    map[string]string{"project_id": pid, "worktree_id": wid},
				Revision: &rev1,
				Patch:    worktreePrimaryCreatedPatch{Branch: wtRow.Branch, IsPrimary: true},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.NotifyCommittedEvents(committed)
	return ProjectRowToInfo(projRow), nil
}

// GetProject fetches a single managed Project by ID.
func (s *Service) GetProject(ctx context.Context, projectID string) (*wsmodel.ProjectInfo, error) {
	row, err := s.RequireProject(ctx, projectID)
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

// UpdateProject updates Project metadata using optimistic expected_revision CAS.
func (s *Service) UpdateProject(ctx context.Context, projectID string, in ProjectPatchInput) (*wsmodel.ProjectInfo, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.HasDefaultBotID && in.DefaultBotID != nil && strings.TrimSpace(*in.DefaultBotID) != "" {
		if _, err := s.requireActiveBot(ctx, *in.DefaultBotID); err != nil {
			return nil, err
		}
	}
	patch, err := prepareProjectUpdatePatch(in)
	if err != nil {
		return nil, err
	}

	var updated *model.Project
	expectedRev := int64(in.ExpectedRevision)
	nextRev := expectedRev + 1
	nowISO := s.db.NowISO()

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		assigns := buildProjectPatchAssigns(tx, patch, nowISO, nextRev)
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(expectedRev)).
			UpdateSimple(assigns...)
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
	s.NotifyCommittedEvents(committed)
	return ProjectRowToInfo(updated), nil
}

func prepareProjectUpdatePatch(in ProjectPatchInput) (projectUpdatePatch, error) {
	var patch projectUpdatePatch
	if in.HasName && in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return patch, errno.ValidationError.WithMessage("name must not be blank.")
		}
		patch.hasName = true
		patch.name = trimmed
	}
	if in.HasDefaultBotID {
		patch.hasDefaultBotID = true
		patch.defaultBotID = in.DefaultBotID
	}
	if in.HasDefaultBranch {
		patch.hasDefaultBranch = true
		if in.DefaultBranch != nil {
			safeBranch, err := wsgit.ValidateGitBranchArg(*in.DefaultBranch, "default_branch")
			if err != nil {
				return patch, err
			}
			patch.defaultBranch = &safeBranch
		}
	}
	if in.HasGHAccount {
		patch.hasGHAccountJSON = true
		if in.GHAccount != nil {
			if err := validateGHAccountBinding(in.GHAccount); err != nil {
				return patch, err
			}
			encoded, err := marshalCompactJSON(in.GHAccount)
			if err != nil {
				return patch, fmt.Errorf("marshal gh_account: %w", err)
			}
			patch.ghAccountJSON = &encoded
		}
	}
	return patch, nil
}

func buildProjectPatchAssigns(tx *query.Query, patch projectUpdatePatch, nowISO string, nextRev int64) []field.AssignExpr {
	p := tx.Project
	assigns := []field.AssignExpr{
		p.UpdatedAt.Value(nowISO),
		p.Revision.Value(nextRev),
	}
	if patch.hasName {
		assigns = append(assigns, p.Name.Value(patch.name))
	}
	if patch.hasDefaultBotID {
		assigns = append(assigns, nullableStringAssign(p.DefaultBotID, patch.defaultBotID))
	}
	if patch.hasDefaultBranch {
		assigns = append(assigns, nullableStringAssign(p.DefaultBranch, patch.defaultBranch))
	}
	if patch.hasGHAccountJSON {
		assigns = append(assigns, nullableStringAssign(p.GHAccountJSON, patch.ghAccountJSON))
	}
	return assigns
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

// ArchiveProject soft-archives a managed Project so its root_path becomes
// available for active re-registration while preserving historical records.
func (s *Service) ArchiveProject(ctx context.Context, projectID string, expectedRev *int64) (*wsmodel.ProjectInfo, error) {
	nowISO := s.db.NowISO()
	var archived *model.Project
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		existing, err := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage("Project not found.").
					WithDetails(map[string]string{"entity": "project", "entity_id": projectID})
			}
			return nil, fmt.Errorf("load project %q for archive: %w", projectID, err)
		}
		targetRev := existing.Revision
		if expectedRev != nil {
			targetRev = *expectedRev
			if existing.Revision != targetRev {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Project %q revision conflict.", projectID))
			}
		}
		archivedAt := nowISO
		if existing.ArchivedAt != nil {
			archivedAt = *existing.ArchivedAt
		}
		nextRev := targetRev + 1
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(targetRev)).
			UpdateSimple(
				p.ArchivedAt.Value(archivedAt),
				p.Revision.Value(nextRev),
				p.UpdatedAt.Value(nowISO),
			)
		if uErr != nil {
			return nil, fmt.Errorf("archive project %q: %w", projectID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on project %q.", projectID))
		}
		row, fErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload archived project %q: %w", projectID, fErr)
		}
		archived = row
		return []dal.OutboxEvent{{
			Entity:   "project",
			Action:   dal.ChangeActionStateChanged,
			EntityID: projectID,
			Scope:    map[string]string{"project_id": projectID},
			Revision: &row.Revision,
			Patch:    projectArchivedPatch{ArchivedAt: archivedAt},
		}}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.NotifyCommittedEvents(committed)
	return ProjectRowToInfo(archived), nil
}

// UnarchiveProject restores an archived Project to active status. When another
// active Project already owns the same root_path, UnarchiveProject returns
// errno.Conflict without mutating the archived Project.
func (s *Service) UnarchiveProject(ctx context.Context, projectID string, expectedRev *int64) (*wsmodel.ProjectInfo, error) {
	nowISO := s.db.NowISO()
	var restored *model.Project
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		existing, err := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage("Project not found.").
					WithDetails(map[string]string{"entity": "project", "entity_id": projectID})
			}
			return nil, fmt.Errorf("load project %q for unarchive: %w", projectID, err)
		}
		targetRev := existing.Revision
		if expectedRev != nil {
			targetRev = *expectedRev
			if existing.Revision != targetRev {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Project %q revision conflict.", projectID))
			}
		}
		if existing.ArchivedAt == nil {
			restored = existing
			return nil, nil
		}
		conflict, cErr := p.WithContext(ctx).
			Where(p.RootPath.Eq(existing.RootPath), p.ArchivedAt.IsNull(), p.ID.Neq(existing.ID)).
			First()
		if cErr == nil && conflict != nil {
			return nil, errno.Conflict.WithMessage(
				fmt.Sprintf("Project already registered for path: %s", existing.RootPath),
			).WithDetails(map[string]string{"project_id": conflict.ID, "root_path": existing.RootPath})
		}
		if cErr != nil && !errors.Is(cErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("check active project root_path collision: %w", cErr)
		}
		nextRev := targetRev + 1
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(targetRev)).
			UpdateSimple(
				p.ArchivedAt.Null(),
				p.Revision.Value(nextRev),
				p.UpdatedAt.Value(nowISO),
			)
		if uErr != nil {
			if errors.Is(uErr, gorm.ErrDuplicatedKey) || strings.Contains(strings.ToLower(uErr.Error()), "projects.root_path") {
				return nil, errno.Conflict.WithMessage(
					fmt.Sprintf("Project already registered for path: %s", existing.RootPath),
				).WithDetails(map[string]string{"root_path": existing.RootPath})
			}
			return nil, fmt.Errorf("unarchive project %q: %w", projectID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on project %q.", projectID))
		}
		row, fErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload unarchived project %q: %w", projectID, fErr)
		}
		restored = row
		return []dal.OutboxEvent{{
			Entity:   "project",
			Action:   dal.ChangeActionStateChanged,
			EntityID: projectID,
			Scope:    map[string]string{"project_id": projectID},
			Revision: &row.Revision,
			Patch:    projectUnarchivedPatch{ArchivedAt: nil},
		}}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.NotifyCommittedEvents(committed)
	return ProjectRowToInfo(restored), nil
}

// DeleteProject unregisters a managed Project without touching disk files.
func (s *Service) DeleteProject(ctx context.Context, projectID string) error {
	committed, err := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		res, dErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).Delete()
		if dErr != nil {
			return nil, fmt.Errorf("delete project %q: %w", projectID, dErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.NotFound.WithMessage("Project not found.").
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
	s.NotifyCommittedEvents(committed)
	return nil
}

// --- Nested Git Repository Discovery ---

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

// DetectDefaultBranch probes origin/HEAD and standard local branch names to
// determine a repository's default branch.
func (s *Service) DetectDefaultBranch(ctx context.Context, repoReal string, fallback *string) *string {
	sym, err := s.git.RunGit(ctx, repoReal, []string{"symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, nil, wsgit.DefaultShortGitTimeout, false)
	if err == nil && sym.ReturnCode == 0 {
		raw := strings.TrimPrefix(strings.TrimSpace(sym.StdoutText()), "origin/")
		if raw != "" {
			return &raw
		}
	}
	for _, cand := range []string{"main", "master"} {
		chk, cErr := s.git.RunGit(ctx, repoReal, []string{"rev-parse", "--verify", "refs/heads/" + cand}, nil, wsgit.DefaultShortGitTimeout, false)
		if cErr == nil && chk.ReturnCode == 0 {
			c := cand
			return &c
		}
	}
	return fallback
}

func (s *Service) inspectRepo(ctx context.Context, relPath, repoReal string, isWorktree bool) *wsmodel.NestedRepoInfo {
	branchRes, bErr := s.git.RunGit(ctx, repoReal, []string{"symbolic-ref", "--short", "HEAD"}, nil, wsgit.DefaultShortGitTimeout, false)
	branch := ""
	if bErr == nil && branchRes.ReturnCode == 0 {
		branch = strings.TrimSpace(branchRes.StdoutText())
	}
	if branch == "" {
		shortRes, sErr := s.git.RunGit(ctx, repoReal, []string{"rev-parse", "--short", "HEAD"}, nil, wsgit.DefaultShortGitTimeout, false)
		if sErr == nil && shortRes.ReturnCode == 0 {
			branch = strings.TrimSpace(shortRes.StdoutText())
		}
	}
	var fallback *string
	if branch != "" {
		b := branch
		fallback = &b
	}
	defaultBranch := s.DetectDefaultBranch(ctx, repoReal, fallback)

	var remoteURL, provider *string
	remoteRes, rErr := s.git.RunGit(ctx, repoReal, []string{"remote", "get-url", "origin"}, nil, wsgit.DefaultShortGitTimeout, false)
	if rErr == nil && remoteRes.ReturnCode == 0 {
		if raw := strings.TrimSpace(remoteRes.StdoutText()); raw != "" {
			redacted := wsgit.RedactURLCredentials(raw)
			remoteURL = &redacted
			provider = wsgit.DetectGitProvider(redacted)
		}
	}
	dirtyRes, dErr := s.git.RunGit(ctx, repoReal, []string{"status", "--porcelain"}, nil, wsgit.DefaultShortGitTimeout, false)
	if dErr != nil {
		slog.Warn("git status probe failed during repo inspection", "repo", repoReal, "err", dErr)
	}
	isDirty := dErr == nil && dirtyRes.ReturnCode == 0 && strings.TrimSpace(dirtyRes.StdoutText()) != ""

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

// DiscoverGitDirs recursively discovers Git repositories under rootReal while
// skipping build/vendor directories and strictly refusing symlinks or Windows
// NTFS Directory Junctions that escape rootReal or form directory cycles.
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
		pk := wsgit.NormPathKey(cur.realPath)
		if _, seen := visitedPaths[pk]; seen {
			continue
		}
		visitedPaths[pk] = struct{}{}

		if isGit, isWT := wsgit.DetectGitMarker(cur.realPath); isGit {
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
		name := entry.Name()
		if _, skip := defaultSkipDirs[name]; skip {
			continue
		}
		fullPath := filepath.Join(curReal, name)
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(fullPath)
		if lErr != nil {
			continue
		}
		rel := name
		if curRel != "" {
			rel = curRel + "/" + name
		}
		if !isLink {
			if entry.IsDir() {
				children = append(children, discoverDirItem{realPath: fullPath, relPath: rel, depth: depth + 1})
			}
			continue
		}
		targetClean, rErr := wsgit.ResolveLinkOrJunctionTarget(fullPath)
		if rErr != nil || !wsgit.IsWithinRoot(rootReal, targetClean) {
			continue
		}
		if fi, sErr := os.Stat(targetClean); sErr == nil && fi.IsDir() {
			children = append(children, discoverDirItem{realPath: targetClean, relPath: rel, depth: depth + 1})
		}
	}
	sort.Slice(children, func(i, j int) bool { return children[i].relPath > children[j].relPath })
	return children
}

// DiscoverNestedRepos discovers all Git repositories under rootPath and probes
// their live branch/remote/dirty metadata with bounded concurrency.
func (s *Service) DiscoverNestedRepos(ctx context.Context, rootPath string) []*wsmodel.NestedRepoInfo {
	rootReal, err := wsgit.CanonicalizePath(rootPath)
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

// ListProjectRepos returns live metadata for the Project root repo and nested
// child repositories.
func (s *Service) ListProjectRepos(ctx context.Context, projectID string) (*wsmodel.ProjectReposResponse, error) {
	project, err := s.RequireProject(ctx, projectID)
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
			target, cErr := wsgit.ResolveContainedPath(project.RootPath, relPath, "repo_path")
			if cErr != nil {
				return
			}
			isGit, isWT := wsgit.DetectGitMarker(target)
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
// metadata + change_events Outbox atomically.
func (s *Service) RescanProjectRepos(ctx context.Context, projectID string) (*wsmodel.ProjectReposResponse, error) {
	project, err := s.RequireProject(ctx, projectID)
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
	nowISO := s.db.NowISO()

	var updated *model.Project
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(project.Revision)).
			UpdateSimple(
				p.IsGitRepo.Value(isGitVal),
				p.NestedReposJSON.Value(nestedJSON),
				nullableStringAssign(p.DefaultBranch, defBranch),
				nullableStringAssign(p.RepoRemote, remote),
				nullableStringAssign(p.GitProvider, provider),
				p.Revision.Value(nextRev),
				p.UpdatedAt.Value(nowISO),
			)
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
				Patch:    projectRescanPatch{NestedRepos: nestedRels},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.NotifyCommittedEvents(committed)
	return &wsmodel.ProjectReposResponse{
		ProjectId: updated.ID,
		Revision:  int32(updated.Revision),
		Items:     discovered,
	}, nil
}
