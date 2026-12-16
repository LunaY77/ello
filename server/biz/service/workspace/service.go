package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
		return nil, errno.ResourceNotFound.WithMessage("Clone job not found.").
			WithDetails(map[string]string{"entity": "clone_job", "entity_id": jobID})
	}
	return job, nil
}
