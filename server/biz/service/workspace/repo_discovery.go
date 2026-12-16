package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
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

// ListProjectRepos returns live metadata for the Project root repo and nested
// child repositories.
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
// metadata + change_events Outbox atomically.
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
	s.notifyCommittedEvents(committed)
	return &wsmodel.ProjectReposResponse{
		ProjectId: updated.ID,
		Revision:  int32(updated.Revision),
		Items:     discovered,
	}, nil
}
