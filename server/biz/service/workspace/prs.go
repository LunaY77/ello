package workspace

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// DefaultPRCacheTTL is the 60s per-worktree PR lookup cache window.
	DefaultPRCacheTTL = 60 * time.Second
	// DefaultPRMaxCacheEntries caps cached PR query entries.
	DefaultPRMaxCacheEntries = 256
	// DefaultGHTimeout caps `gh pr list` subprocess execution.
	DefaultGHTimeout = 15 * time.Second
	ghPRJSONFields   = "number,title,state,isDraft,url,headRefName,baseRefName,updatedAt,statusCheckRollup,mergeable,reviewThreads"
)

type prCacheKey struct {
	worktreeID string
	repoRel    string
}

type prCacheEntry struct {
	result    *wsmodel.PrListResult
	expiresAt time.Time
}

// PrServiceConfig configures PrService caching, timeouts, and clock injection.
type PrServiceConfig struct {
	Workspace       *Service
	CacheTTL        time.Duration
	MaxCacheEntries int
	Timeout         time.Duration
	Now             func() time.Time
}

// PrService queries GitHub Pull Requests and CI checks associated with a
// Worktree branch using a 60s per-worktree TTL cache and full graceful
// degradation (never returns HTTP 500 on missing/unauthenticated/offline `gh`).
type PrService struct {
	ws              *Service
	cacheTTL        time.Duration
	maxCacheEntries int
	timeout         time.Duration
	now             func() time.Time

	cacheMu    sync.Mutex
	cache      map[prCacheKey]prCacheEntry
	cacheOrder []prCacheKey

	lockMu   sync.Mutex
	keyLocks map[prCacheKey]*repoLockEntry
}

// NewPrService constructs a PrService backed by cfg.Workspace.
func NewPrService(cfg PrServiceConfig) *PrService {
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = DefaultPRCacheTTL
	}
	maxEntries := cfg.MaxCacheEntries
	if maxEntries <= 0 {
		maxEntries = DefaultPRMaxCacheEntries
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultGHTimeout
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &PrService{
		ws:              cfg.Workspace,
		cacheTTL:        ttl,
		maxCacheEntries: maxEntries,
		timeout:         timeout,
		now:             nowFn,
		cache:           make(map[prCacheKey]prCacheEntry),
		cacheOrder:      make([]prCacheKey, 0, 16),
		keyLocks:        make(map[prCacheKey]*repoLockEntry),
	}
}

func (p *PrService) lockKey(key prCacheKey) func() {
	p.lockMu.Lock()
	entry, ok := p.keyLocks[key]
	if !ok {
		entry = &repoLockEntry{}
		p.keyLocks[key] = entry
	}
	entry.refs++
	p.lockMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		p.lockMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(p.keyLocks, key)
		}
		p.lockMu.Unlock()
	}
}

func clonePRListResult(src *wsmodel.PrListResult, cached bool) *wsmodel.PrListResult {
	items := make([]*wsmodel.PrItem, len(src.Items))
	for i, it := range src.Items {
		checks := make([]*wsmodel.PrCheckItem, len(it.Checks))
		for j, ch := range it.Checks {
			checks[j] = &wsmodel.PrCheckItem{
				Name:   ch.Name,
				Status: ch.Status,
				Url:    ch.Url,
			}
		}
		items[i] = &wsmodel.PrItem{
			Number:            it.Number,
			Title:             it.Title,
			Status:            it.Status,
			Url:               it.Url,
			HeadBranch:        it.HeadBranch,
			BaseBranch:        it.BaseBranch,
			UpdatedAt:         it.UpdatedAt,
			Checks:            checks,
			Mergeable:         it.Mergeable,
			UnresolvedThreads: it.UnresolvedThreads,
		}
	}
	return &wsmodel.PrListResult{
		Available: src.Available,
		Reason:    src.Reason,
		Items:     items,
		Cached:    cached,
	}
}

func (p *PrService) readCache(key prCacheKey) (*wsmodel.PrListResult, bool) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	entry, ok := p.cache[key]
	if !ok {
		return nil, false
	}
	if !p.now().Before(entry.expiresAt) {
		delete(p.cache, key)
		return nil, false
	}
	return clonePRListResult(entry.result, true), true
}

func (p *PrService) writeCache(key prCacheKey, res *wsmodel.PrListResult) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	if _, exists := p.cache[key]; !exists {
		p.cacheOrder = append(p.cacheOrder, key)
	}
	p.cache[key] = prCacheEntry{
		result:    clonePRListResult(res, false),
		expiresAt: p.now().Add(p.cacheTTL),
	}
	for len(p.cache) > p.maxCacheEntries && len(p.cacheOrder) > 0 {
		oldest := p.cacheOrder[0]
		p.cacheOrder = p.cacheOrder[1:]
		delete(p.cache, oldest)
	}
}

// Invalidate evicts cached PR entries for worktreeID.
func (p *PrService) Invalidate(worktreeID string) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	for k := range p.cache {
		if k.worktreeID == worktreeID {
			delete(p.cache, k)
		}
	}
}

// ListPRs queries PRs and CI checks for a Worktree branch with 60s caching and
// graceful degradation.
func (p *PrService) ListPRs(
	ctx context.Context,
	worktreeID string,
	repoPath *string,
	refresh bool,
) (*wsmodel.PrListResult, error) {
	normRel := ""
	if repoPath != nil {
		normRel = strings.Trim(strings.ReplaceAll(strings.TrimSpace(*repoPath), `\`, "/"), "/")
	}
	key := prCacheKey{worktreeID: worktreeID, repoRel: normRel}
	if !refresh {
		if cached, ok := p.readCache(key); ok {
			return cached, nil
		}
	}

	unlock := p.lockKey(key)
	defer unlock()
	if !refresh {
		if cached, ok := p.readCache(key); ok {
			return cached, nil
		}
	}

	res, err := p.fetchPRs(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	p.writeCache(key, res)
	return res, nil
}

func unavailablePRResult(reason string) *wsmodel.PrListResult {
	r := reason
	return &wsmodel.PrListResult{
		Available: false,
		Reason:    &r,
		Items:     make([]*wsmodel.PrItem, 0),
		Cached:    false,
	}
}

func (p *PrService) fetchPRs(ctx context.Context, worktreeID string, repoPath *string) (*wsmodel.PrListResult, error) {
	repoDir, _, branch, _, provider, err := p.ws.GetWorktreeRepoContext(ctx, worktreeID, repoPath)
	if err != nil {
		var appErr errno.ErrNo
		if errors.As(err, &appErr) && appErr.Key == errno.NotAGitRepo.Key {
			return unavailablePRResult("unsupported_provider"), nil
		}
		return nil, err
	}
	if provider == nil || *provider != "github" {
		return unavailablePRResult("unsupported_provider"), nil
	}

	argv := buildGHPRListArgs(branch)
	res, runErr := p.ws.git.RunRaw(ctx, argv, repoDir, nil, nil, p.timeout)
	if runErr != nil {
		return classifyGHRunError(runErr), nil
	}
	if res.ReturnCode != 0 {
		return unavailablePRResult(classifyGHError(firstNonBlank(res.StderrText(), res.StdoutText()))), nil
	}
	return parseGHPRListOutput(res.StdoutText()), nil
}

func buildGHPRListArgs(branch string) []string {
	argv := []string{"gh", "pr", "list", "--state", "all", "--limit", "20"}
	if branch != "" {
		if safeBranch, err := ValidateGitRefArg(branch, "branch"); err == nil {
			argv = append(argv, "--head", safeBranch)
		}
	}
	return append(argv, "--json", ghPRJSONFields)
}

func classifyGHRunError(runErr error) *wsmodel.PrListResult {
	if errors.Is(runErr, context.DeadlineExceeded) {
		return unavailablePRResult("offline")
	}
	var execErr *exec.Error
	if errors.As(runErr, &execErr) {
		return unavailablePRResult("gh_not_authenticated")
	}
	return unavailablePRResult("gh_not_authenticated")
}
