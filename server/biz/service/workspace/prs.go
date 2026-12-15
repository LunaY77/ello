package workspace

import (
	"context"
	"encoding/json"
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
// graceful degradation (HTTP-187).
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

func firstNonBlank(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func parseGHPRListOutput(stdout string) *wsmodel.PrListResult {
	rawOut := strings.TrimSpace(stdout)
	if rawOut == "" {
		rawOut = "[]"
	}
	var rawItems []map[string]any
	if err := json.Unmarshal([]byte(rawOut), &rawItems); err != nil {
		return unavailablePRResult("offline")
	}
	items := make([]*wsmodel.PrItem, 0, len(rawItems))
	for _, raw := range rawItems {
		if parsed := parseGHPRItem(raw); parsed != nil {
			items = append(items, parsed)
		}
	}
	return &wsmodel.PrListResult{
		Available: true,
		Items:     items,
		Cached:    false,
	}
}

func classifyGHError(stderr string) string {
	lower := strings.ToLower(stderr)
	authTokens := []string{
		"not logged into",
		"gh auth login",
		"authentication",
		"bad credentials",
		"no oauth token",
		"http 401",
		"http 403",
		"token",
		"unauthorized",
	}
	for _, tok := range authTokens {
		if strings.Contains(lower, tok) {
			return "gh_not_authenticated"
		}
	}
	unsupportedTokens := []string{
		"none of the git remotes",
		"not a git repository",
		"could not determine base repository",
		"unsupported",
		"no git remotes",
	}
	for _, tok := range unsupportedTokens {
		if strings.Contains(lower, tok) {
			return "unsupported_provider"
		}
	}
	return "offline"
}

func parseGHPRItem(raw map[string]any) *wsmodel.PrItem {
	numFloat, ok := raw["number"].(float64)
	if !ok || int32(numFloat) < 1 {
		return nil
	}
	urlStr, ok := raw["url"].(string)
	if !ok || strings.TrimSpace(urlStr) == "" {
		return nil
	}
	title, _ := raw["title"].(string)
	state, _ := raw["state"].(string)
	isDraft, _ := raw["isDraft"].(bool)
	headBranch, _ := raw["headRefName"].(string)
	baseBranch, _ := raw["baseRefName"].(string)
	updatedRaw, _ := raw["updatedAt"].(string)

	return &wsmodel.PrItem{
		Number:            int32(numFloat),
		Title:             title,
		Status:            normalizePRStatus(state, isDraft),
		Url:               strings.TrimSpace(urlStr),
		HeadBranch:        headBranch,
		BaseBranch:        baseBranch,
		UpdatedAt:         NormalizeUTCISO(updatedRaw),
		Checks:            parseGHChecks(raw["statusCheckRollup"]),
		Mergeable:         parseGHMergeable(raw["mergeable"]),
		UnresolvedThreads: parseGHUnresolvedThreads(raw["reviewThreads"]),
	}
}

func normalizePRStatus(state string, isDraft bool) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "MERGED":
		return "merged"
	case "CLOSED":
		return "closed"
	default:
		if isDraft {
			return "draft"
		}
		return "open"
	}
}

func parseGHChecks(raw any) []*wsmodel.PrCheckItem {
	list, ok := raw.([]any)
	if !ok {
		return make([]*wsmodel.PrCheckItem, 0)
	}
	out := make([]*wsmodel.PrCheckItem, 0, len(list))
	for _, elem := range list {
		m, isMap := elem.(map[string]any)
		if !isMap {
			continue
		}
		name := firstNonEmptyStr(m, "name", "context", "workflowName")
		if name == "" {
			name = "check"
		}
		var urlPtr *string
		if u := firstNonEmptyStr(m, "detailsUrl", "targetUrl"); u != "" {
			urlPtr = &u
		}
		out = append(out, &wsmodel.PrCheckItem{
			Name:   name,
			Status: normalizeGHCheckStatus(m),
			Url:    urlPtr,
		})
	}
	return out
}

func firstNonEmptyStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func normalizeGHCheckStatus(m map[string]any) string {
	conclusion := strings.ToUpper(firstNonEmptyStr(m, "conclusion"))
	state := strings.ToUpper(firstNonEmptyStr(m, "state"))
	status := strings.ToUpper(firstNonEmptyStr(m, "status"))

	terminal := conclusion
	if terminal == "" {
		terminal = state
	}
	switch terminal {
	case "SUCCESS", "PASS":
		return "passed"
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "FAIL":
		return "failed"
	case "SKIPPED":
		return "skipped"
	case "NEUTRAL", "STALE":
		return "neutral"
	case "CANCELLED":
		return "cancelled"
	default:
		if status == "COMPLETED" {
			return "passed"
		}
		return "pending"
	}
}

func parseGHMergeable(raw any) string {
	if b, ok := raw.(bool); ok {
		if b {
			return "mergeable"
		}
		return "conflicted"
	}
	if s, ok := raw.(string); ok {
		switch strings.ToUpper(strings.TrimSpace(s)) {
		case "MERGEABLE":
			return "mergeable"
		case "CONFLICTING", "DIRTY":
			return "conflicted"
		}
	}
	return "unknown"
}

func parseGHUnresolvedThreads(raw any) int32 {
	if f, ok := raw.(float64); ok && f > 0 {
		return int32(f)
	}
	countNodes := func(nodes []any) int32 {
		var count int32
		for _, item := range nodes {
			if m, ok := item.(map[string]any); ok {
				if resolved, _ := m["isResolved"].(bool); !resolved {
					count++
				}
			}
		}
		return count
	}
	if list, ok := raw.([]any); ok {
		return countNodes(list)
	}
	if m, ok := raw.(map[string]any); ok {
		if nodes, ok := m["nodes"].([]any); ok {
			return countNodes(nodes)
		}
	}
	return 0
}
