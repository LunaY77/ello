package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	usageHeatmapDays      = 44 * 7
	usdRoundFactor        = 1_000_000.0
	pctRoundFactor        = 100.0
	defaultUsageQuotaTTL  = 60 * time.Second
	defaultUsageQuotaWait = 150 * time.Millisecond
	usageLookupBatchSize  = 500
)

// UsageOptions configures a UsageService instance.
type UsageOptions struct {
	DB               *dal.DBPair
	Gate             *scheduler.ConcurrencyGate
	AgyQuotaProvider func() *QuotaSnapshotForUsage
	Clock            func() time.Time
	QuotaWaitBudget  time.Duration
	QuotaCacheTTL    time.Duration
}

// UsageService aggregates FinOps token, cost, cache-savings, daily series,
// 44x7 heatmap, streak, and concurrency/quota limit snapshots for GET /v1/usage.
type UsageService struct {
	db               *dal.DBPair
	gate             *scheduler.ConcurrencyGate
	agyQuotaProvider func() *QuotaSnapshotForUsage
	clock            func() time.Time

	quotaWaitBudget time.Duration
	quotaCacheTTL   time.Duration
	quotaMu         sync.Mutex
	quotaCached     *QuotaSnapshotForUsage
	quotaHasCache   bool
	quotaCachedAt   time.Time
	quotaRefreshing bool
	quotaDoneCh     chan struct{}
}

// NewUsageService constructs a UsageService backed by db's lock-free ReaderDB.
func NewUsageService(opts UsageOptions) *UsageService {
	clk := opts.Clock
	if clk == nil {
		if opts.DB != nil {
			clk = opts.DB.Now
		} else {
			clk = func() time.Time { return time.Now().UTC() }
		}
	}
	waitBudget := opts.QuotaWaitBudget
	if waitBudget <= 0 {
		waitBudget = defaultUsageQuotaWait
	}
	cacheTTL := opts.QuotaCacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultUsageQuotaTTL
	}
	return &UsageService{
		db:               opts.DB,
		gate:             opts.Gate,
		agyQuotaProvider: opts.AgyQuotaProvider,
		clock:            clk,
		quotaWaitBudget:  waitBudget,
		quotaCacheTTL:    cacheTTL,
	}
}

// GetUsage computes the FinOps UsageReportResponse for GET /v1/usage.
func (u *UsageService) GetUsage(ctx context.Context, q UsageQuery) (*UsageReportResponse, error) {
	window := q.Window
	if window == "" {
		window = UsageWindow30d
	}
	delta, seriesDays, err := resolveUsageWindow(window)
	if err != nil {
		return nil, err
	}
	if q.Harness != "" && !sse.IsValidHarnessID(string(q.Harness)) {
		return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Unsupported harness filter %q.", q.Harness))
	}

	nowDT := u.clock().UTC()
	windowStartISO := dal.FormatISO(nowDT.Add(-delta))
	windowEndISO := dal.FormatISO(nowDT)

	todayUTC := time.Date(nowDT.Year(), nowDT.Month(), nowDT.Day(), 0, 0, 0, 0, time.UTC)
	heatmapStart := todayUTC.AddDate(0, 0, -(usageHeatmapDays - 1))
	heatmapStartISO := dal.FormatISO(heatmapStart)
	querySince := min(windowStartISO, heatmapStartISO)

	runs, err := u.loadUsageRunRows(ctx, querySince, windowEndISO, q.BotID, q.Harness)
	if err != nil {
		return nil, err
	}

	parsedTokens := make([]parsedUsageTokens, len(runs))
	windowBotSet := make(map[string]struct{})
	missingModelSessSet := make(map[string]struct{})
	for i := range runs {
		tok := parseRunUsageTokens(runs[i].UsageJSON)
		parsedTokens[i] = tok
		if runs[i].CreatedAt >= windowStartISO {
			if runs[i].BotID != "" {
				windowBotSet[runs[i].BotID] = struct{}{}
			}
			if tok.model == "" && runs[i].SessionID != "" {
				missingModelSessSet[runs[i].SessionID] = struct{}{}
			}
		}
	}

	botsByID, err := u.loadUsageBots(ctx, windowBotSet)
	if err != nil {
		return nil, err
	}
	sessionsByID, err := u.loadUsageSessionOverrides(ctx, missingModelSessSet)
	if err != nil {
		return nil, err
	}

	acc := accumulateUsageRuns(runs, parsedTokens, botsByID, sessionsByID, todayUTC, windowStartISO, heatmapStartISO)
	heatmapDays, activeDays, streak := buildUsageHeatmap(heatmapStart, todayUTC, acc.heatmap)
	var botFilter *string
	if q.BotID != "" {
		b := q.BotID
		botFilter = &b
	}
	var harnessFilter *sse.HarnessID
	if q.Harness != "" {
		h := q.Harness
		harnessFilter = &h
	}

	return &UsageReportResponse{
		Window:             window,
		WindowStart:        windowStartISO,
		WindowEnd:          windowEndISO,
		BotID:              botFilter,
		Harness:            harnessFilter,
		CostUSDEst:         roundTo6(acc.total.costUSD),
		CacheSavingsUSDEst: roundTo6(acc.total.cacheSavingsUSD),
		InputTokens:        acc.total.inputTokens,
		OutputTokens:       acc.total.outputTokens,
		CacheReadTokens:    acc.total.cacheRead,
		CacheWriteTokens:   acc.total.cacheWrite,
		TotalTokens:        acc.total.totalTokens(),
		RunCount:           acc.total.runCount,
		SessionCount:       int64(len(acc.total.sessions)),
		ByBot:              buildUsageByBot(acc.byBot, botsByID),
		ByHarness:          buildUsageByHarness(acc.byHarness, acc.total),
		ByModel:            buildUsageByModel(acc.byModel),
		DailySeries:        buildUsageDailySeries(todayUTC, seriesDays, acc.daily),
		HeatmapDays:        heatmapDays,
		ActiveDays:         activeDays,
		CurrentStreak:      streak,
		Limits:             u.buildUsageLimits(ctx),
	}, nil
}

// usageRunRow is the minimal column projection read from runs for FinOps
// aggregation so SQLite skips unused text/metadata columns and avoids temp
// B-tree sorting on the 308-day scan.
type usageRunRow struct {
	SessionID          string  `gorm:"column:session_id"`
	BotID              string  `gorm:"column:bot_id"`
	HarnessID          string  `gorm:"column:harness_id"`
	UsageJSON          *string `gorm:"column:usage_json"`
	CostUSDEst         float64 `gorm:"column:cost_usd_est"`
	CacheSavingsUSDEst float64 `gorm:"column:cache_savings_usd_est"`
	CreatedAt          string  `gorm:"column:created_at"`
}

func (u *UsageService) loadUsageRunRows(
	ctx context.Context,
	sinceISO, untilISO, botID string,
	harness sse.HarnessID,
) ([]usageRunRow, error) {
	q := u.db.ReaderDB.WithContext(ctx).
		Table("runs").
		Select("session_id, bot_id, harness_id, usage_json, cost_usd_est, cache_savings_usd_est, created_at").
		Where("created_at >= ? AND created_at <= ?", sinceISO, untilISO)
	if botID != "" {
		q = q.Where("bot_id = ?", botID)
	}
	if harness != "" {
		q = q.Where("harness_id = ?", string(harness))
	}
	var rows []usageRunRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("query runs for usage: %w", err)
	}
	return rows, nil
}

func (u *UsageService) loadUsageBots(ctx context.Context, botIDSet map[string]struct{}) (map[string]*model.Bot, error) {
	byID := make(map[string]*model.Bot, len(botIDSet))
	if len(botIDSet) == 0 {
		return byID, nil
	}
	botIDs := make([]string, 0, len(botIDSet))
	for id := range botIDSet {
		botIDs = append(botIDs, id)
	}
	bq := u.db.ReaderQuery.Bot
	for start := 0; start < len(botIDs); start += usageLookupBatchSize {
		end := min(start+usageLookupBatchSize, len(botIDs))
		bots, err := bq.WithContext(ctx).
			Select(bq.ID, bq.Name, bq.DefaultModel).
			Where(bq.ID.In(botIDs[start:end]...)).
			Find()
		if err != nil {
			return nil, fmt.Errorf("query bots for usage: %w", err)
		}
		for _, b := range bots {
			byID[b.ID] = b
		}
	}
	return byID, nil
}

func (u *UsageService) loadUsageSessionOverrides(ctx context.Context, sessIDSet map[string]struct{}) (map[string]*model.Session, error) {
	sessionsByID := make(map[string]*model.Session, len(sessIDSet))
	if len(sessIDSet) == 0 {
		return sessionsByID, nil
	}
	sessIDs := make([]string, 0, len(sessIDSet))
	for id := range sessIDSet {
		sessIDs = append(sessIDs, id)
	}
	sq := u.db.ReaderQuery.Session
	for start := 0; start < len(sessIDs); start += usageLookupBatchSize {
		end := min(start+usageLookupBatchSize, len(sessIDs))
		sessRows, sErr := sq.WithContext(ctx).
			Select(sq.ID, sq.ModelOverride).
			Where(sq.ID.In(sessIDs[start:end]...)).
			Find()
		if sErr != nil {
			return nil, fmt.Errorf("query sessions for usage: %w", sErr)
		}
		for _, s := range sessRows {
			sessionsByID[s.ID] = s
		}
	}
	return sessionsByID, nil
}

func (u *UsageService) buildUsageLimits(ctx context.Context) []UsageLimitItem {
	policy := scheduler.DefaultConcurrencyPolicy()
	var snap *scheduler.ConcurrencySnapshot
	if u.gate != nil {
		policy = u.gate.Policy()
		s := u.gate.Snapshot()
		snap = &s
	}
	globalUsed := 0
	if snap != nil {
		globalUsed = snap.ActiveGlobal
	}
	items := []UsageLimitItem{{
		ID:          "global_runs",
		Label:       "Global concurrent runs",
		Used:        globalUsed,
		Limit:       policy.MaxGlobalRuns,
		UsedPercent: roundTo2(min(100.0, float64(globalUsed)/float64(policy.MaxGlobalRuns)*100.0)),
		Unit:        "concurrent_runs",
	}}
	for _, hid := range sse.CanonicalHarnessOrder {
		limit := policy.LimitForHarness(hid)
		used := 0
		if snap != nil {
			used = snap.ActiveByHarness[hid]
		}
		hCopy := hid
		items = append(items, UsageLimitItem{
			ID:          "harness_" + string(hid),
			Harness:     &hCopy,
			Label:       string(hid) + " concurrent runs",
			Used:        used,
			Limit:       limit,
			UsedPercent: roundTo2(min(100.0, float64(used)/float64(limit)*100.0)),
			Unit:        "concurrent_runs",
		})
	}
	if qSnap := u.resolveAgyQuotaSnapshot(ctx); qSnap != nil {
		for _, b := range qSnap.Buckets {
			agy := sse.HarnessAgy
			items = append(items, UsageLimitItem{
				ID:          "agy:" + b.ID,
				Harness:     &agy,
				Label:       b.Group + " · " + b.Label,
				Used:        b.UsedPercent,
				Limit:       100,
				UsedPercent: float64(b.UsedPercent),
				Unit:        "quota_percent",
				ResetsAt:    sse.CloneStringPtr(b.ResetsAt),
			})
		}
	}
	return items
}

// resolveAgyQuotaSnapshot returns a cached AGY quota snapshot without allowing
// a cold external CLI probe to stall GET /v1/usage beyond quotaWaitBudget.
// Stale snapshots return immediately while a single-flight gopool.CtxGo worker
// refreshes the cache in the background.
func (u *UsageService) resolveAgyQuotaSnapshot(ctx context.Context) *QuotaSnapshotForUsage {
	if u.agyQuotaProvider == nil {
		return nil
	}
	now := u.clock()
	u.quotaMu.Lock()
	if u.quotaHasCache && now.Sub(u.quotaCachedAt) < u.quotaCacheTTL {
		cached := u.quotaCached
		u.quotaMu.Unlock()
		return cached
	}
	hadStale := u.quotaHasCache
	stale := u.quotaCached
	var doneCh chan struct{}
	if u.quotaRefreshing {
		doneCh = u.quotaDoneCh
	} else {
		u.quotaRefreshing = true
		doneCh = make(chan struct{})
		u.quotaDoneCh = doneCh
		provider := u.agyQuotaProvider
		gopool.CtxGo(context.WithoutCancel(ctx), func() {
			var (
				fresh     *QuotaSnapshotForUsage
				completed bool
			)
			defer func() {
				refreshedAt := u.clock()
				u.quotaMu.Lock()
				if completed {
					if fresh != nil || !u.quotaHasCache {
						u.quotaCached = fresh
					}
					u.quotaHasCache = true
					u.quotaCachedAt = refreshedAt
				}
				u.quotaRefreshing = false
				ch := u.quotaDoneCh
				u.quotaDoneCh = nil
				u.quotaMu.Unlock()
				if ch != nil {
					close(ch)
				}
			}()
			fresh = provider()
			completed = true
		})
	}
	u.quotaMu.Unlock()

	if hadStale {
		return stale
	}
	timer := time.NewTimer(u.quotaWaitBudget)
	defer timer.Stop()
	select {
	case <-doneCh:
		u.quotaMu.Lock()
		fresh := u.quotaCached
		u.quotaMu.Unlock()
		return fresh
	case <-ctx.Done():
		return nil
	case <-timer.C:
		return nil
	}
}

func resolveUsageWindow(w UsageWindow) (time.Duration, int, error) {
	switch w {
	case UsageWindow24h:
		return 24 * time.Hour, 1, nil
	case UsageWindow7d:
		return 7 * 24 * time.Hour, 7, nil
	case UsageWindow30d:
		return 30 * 24 * time.Hour, 30, nil
	case UsageWindow90d:
		return 90 * 24 * time.Hour, 90, nil
	default:
		return 0, 0, errno.InvalidRequest.WithMessage(fmt.Sprintf("Unsupported usage window %q.", w))
	}
}

type storedUsagePayload struct {
	Model            string          `json:"model"`
	ModelID          string          `json:"model_id"`
	InputTokens      json.RawMessage `json:"input_tokens"`
	PromptTokens     json.RawMessage `json:"prompt_tokens"`
	OutputTokens     json.RawMessage `json:"output_tokens"`
	CompletionTokens json.RawMessage `json:"completion_tokens"`
	CacheReadTokens  json.RawMessage `json:"cache_read_tokens"`
	CachedTokens     json.RawMessage `json:"cached_tokens"`
	CacheWriteTokens json.RawMessage `json:"cache_write_tokens"`
}

type parsedUsageTokens struct {
	model      string
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
}

func (t parsedUsageTokens) total() int64 {
	return t.input + t.output + t.cacheRead + t.cacheWrite
}

func parseRunUsageTokens(usageJSON *string) parsedUsageTokens {
	if usageJSON == nil || strings.TrimSpace(*usageJSON) == "" {
		return parsedUsageTokens{}
	}
	raw := bytes.TrimSpace([]byte(*usageJSON))
	if len(raw) == 0 || raw[0] != '{' {
		return parsedUsageTokens{}
	}
	var payload storedUsagePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return parsedUsageTokens{}
	}
	inp := parseNonNegJSONInt64(payload.InputTokens)
	if isMissingOrNullJSON(payload.InputTokens) {
		inp = parseNonNegJSONInt64(payload.PromptTokens)
	}
	out := parseNonNegJSONInt64(payload.OutputTokens)
	if isMissingOrNullJSON(payload.OutputTokens) {
		out = parseNonNegJSONInt64(payload.CompletionTokens)
	}
	cacheRead := parseNonNegJSONInt64(payload.CacheReadTokens)
	if isMissingOrNullJSON(payload.CacheReadTokens) {
		cacheRead = parseNonNegJSONInt64(payload.CachedTokens)
	}
	modelName := strings.TrimSpace(payload.Model)
	if modelName == "" {
		modelName = strings.TrimSpace(payload.ModelID)
	}
	return parsedUsageTokens{
		model:      modelName,
		input:      inp,
		output:     out,
		cacheRead:  cacheRead,
		cacheWrite: parseNonNegJSONInt64(payload.CacheWriteTokens),
	}
}

func isMissingOrNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func parseNonNegJSONInt64(raw json.RawMessage) int64 {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	if first := trimmed[0]; (first < '0' || first > '9') && first != '-' {
		return 0
	}
	var i int64
	if err := json.Unmarshal(trimmed, &i); err == nil {
		return max(int64(0), i)
	}
	var u uint64
	if err := json.Unmarshal(trimmed, &u); err == nil {
		if u > math.MaxInt64 {
			return math.MaxInt64
		}
		return int64(u)
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 {
		if f >= float64(math.MaxInt64) {
			return math.MaxInt64
		}
		return int64(f)
	}
	return 0
}

type bucketAcc struct {
	runCount        int64
	sessions        map[string]struct{}
	costUSD         float64
	cacheSavingsUSD float64
	inputTokens     int64
	outputTokens    int64
	cacheRead       int64
	cacheWrite      int64
}

func newBucketAcc() *bucketAcc {
	return &bucketAcc{sessions: make(map[string]struct{})}
}

func (a *bucketAcc) add(run usageRunRow, tok parsedUsageTokens) {
	a.runCount++
	a.sessions[run.SessionID] = struct{}{}
	if run.CostUSDEst > 0 {
		a.costUSD += run.CostUSDEst
	}
	if run.CacheSavingsUSDEst > 0 {
		a.cacheSavingsUSD += run.CacheSavingsUSDEst
	}
	a.inputTokens += tok.input
	a.outputTokens += tok.output
	a.cacheRead += tok.cacheRead
	a.cacheWrite += tok.cacheWrite
}

func (a *bucketAcc) totalTokens() int64 {
	return a.inputTokens + a.outputTokens + a.cacheRead + a.cacheWrite
}

type dayAcc struct {
	bucket          *bucketAcc
	costByHarness   map[string]float64
	tokensByHarness map[string]int64
}

func newDayAcc() *dayAcc {
	return &dayAcc{
		bucket:          newBucketAcc(),
		costByHarness:   make(map[string]float64),
		tokensByHarness: make(map[string]int64),
	}
}

type modelBucketKey struct {
	model   string
	harness sse.HarnessID
}

type usageAccumulators struct {
	total     *bucketAcc
	byBot     map[string]*bucketAcc
	byHarness map[sse.HarnessID]*bucketAcc
	byModel   map[modelBucketKey]*bucketAcc
	daily     map[string]*dayAcc
	heatmap   map[string]*bucketAcc
}

func accumulateUsageRuns(
	runs []usageRunRow,
	parsedTokens []parsedUsageTokens,
	botsByID map[string]*model.Bot,
	sessionsByID map[string]*model.Session,
	todayUTC time.Time,
	windowStartISO, heatmapStartISO string,
) *usageAccumulators {
	acc := &usageAccumulators{
		total:     newBucketAcc(),
		byBot:     make(map[string]*bucketAcc),
		byHarness: make(map[sse.HarnessID]*bucketAcc),
		byModel:   make(map[modelBucketKey]*bucketAcc),
		daily:     make(map[string]*dayAcc),
		heatmap:   make(map[string]*bucketAcc),
	}
	for i, run := range runs {
		tok := parsedTokens[i]
		dayKey := extractUTCDay(run.CreatedAt, todayUTC)
		if run.CreatedAt >= heatmapStartISO {
			getOrCreateBucket(acc.heatmap, dayKey).add(run, tok)
		}
		if run.CreatedAt >= windowStartISO {
			hid := sse.NormalizeHarnessID(run.HarnessID)
			acc.total.add(run, tok)
			getOrCreateBucket(acc.byBot, run.BotID).add(run, tok)
			getOrCreateBucket(acc.byHarness, hid).add(run, tok)
			modelName := resolveRunModelName(tok, run, sessionsByID, botsByID)
			getOrCreateBucket(acc.byModel, modelBucketKey{model: modelName, harness: hid}).add(run, tok)
			dAcc, ok := acc.daily[dayKey]
			if !ok {
				dAcc = newDayAcc()
				acc.daily[dayKey] = dAcc
			}
			dAcc.bucket.add(run, tok)
			if run.CostUSDEst > 0 {
				dAcc.costByHarness[string(hid)] += run.CostUSDEst
			}
			dAcc.tokensByHarness[string(hid)] += tok.total()
		}
	}
	return acc
}

// resolveRunModelName determines the effective model identifier for a run,
// preferring the exact model persisted inside usage_json and falling back to
// the session's model_override, the Bot's default_model, or "default".
func resolveRunModelName(
	tok parsedUsageTokens,
	run usageRunRow,
	sessionsByID map[string]*model.Session,
	botsByID map[string]*model.Bot,
) string {
	if tok.model != "" {
		return tok.model
	}
	if sess := sessionsByID[run.SessionID]; sess != nil && sess.ModelOverride != nil {
		if m := strings.TrimSpace(*sess.ModelOverride); m != "" {
			return m
		}
	}
	if bot := botsByID[run.BotID]; bot != nil && bot.DefaultModel != nil {
		if m := strings.TrimSpace(*bot.DefaultModel); m != "" {
			return m
		}
	}
	return "default"
}

func getOrCreateBucket[K comparable](m map[K]*bucketAcc, key K) *bucketAcc {
	if b, ok := m[key]; ok {
		return b
	}
	b := newBucketAcc()
	m[key] = b
	return b
}

func extractUTCDay(isoTS string, fallback time.Time) string {
	if len(isoTS) >= 10 && isoTS[4] == '-' && isoTS[7] == '-' {
		return isoTS[:10]
	}
	if parsed, err := dal.ParseISO(isoTS); err == nil {
		return parsed.UTC().Format("2006-01-02")
	}
	return fallback.Format("2006-01-02")
}

func buildUsageByBot(byBotAcc map[string]*bucketAcc, botsByID map[string]*model.Bot) []UsageByBotItem {
	items := make([]UsageByBotItem, 0, len(byBotAcc))
	for bid, acc := range byBotAcc {
		name := bid
		if b := botsByID[bid]; b != nil {
			name = b.Name
		}
		items = append(items, UsageByBotItem{
			BotID:              bid,
			BotName:            name,
			RunCount:           acc.runCount,
			SessionCount:       int64(len(acc.sessions)),
			CostUSDEst:         roundTo6(acc.costUSD),
			CacheSavingsUSDEst: roundTo6(acc.cacheSavingsUSD),
			InputTokens:        acc.inputTokens,
			OutputTokens:       acc.outputTokens,
			CacheReadTokens:    acc.cacheRead,
			CacheWriteTokens:   acc.cacheWrite,
			TotalTokens:        acc.totalTokens(),
		})
	}
	slices.SortFunc(items, func(a, b UsageByBotItem) int {
		if a.CostUSDEst != b.CostUSDEst {
			if a.CostUSDEst > b.CostUSDEst {
				return -1
			}
			return 1
		}
		if a.TotalTokens != b.TotalTokens {
			if a.TotalTokens > b.TotalTokens {
				return -1
			}
			return 1
		}
		return strings.Compare(a.BotID, b.BotID)
	})
	return items
}

func buildUsageByHarness(byHarnessAcc map[sse.HarnessID]*bucketAcc, total *bucketAcc) []UsageByHarnessItem {
	items := make([]UsageByHarnessItem, 0, len(byHarnessAcc))
	totalTokens := total.totalTokens()
	for _, hid := range sse.CanonicalHarnessOrder {
		acc, ok := byHarnessAcc[hid]
		if !ok {
			continue
		}
		costShare := 0.0
		if total.costUSD > 0 {
			costShare = min(1.0, max(0.0, roundTo6(acc.costUSD/total.costUSD)))
		}
		tokenShare := 0.0
		if totalTokens > 0 {
			tokenShare = min(1.0, max(0.0, roundTo6(float64(acc.totalTokens())/float64(totalTokens))))
		}
		items = append(items, UsageByHarnessItem{
			Harness:            hid,
			RunCount:           acc.runCount,
			SessionCount:       int64(len(acc.sessions)),
			CostUSDEst:         roundTo6(acc.costUSD),
			CacheSavingsUSDEst: roundTo6(acc.cacheSavingsUSD),
			CostShare:          costShare,
			InputTokens:        acc.inputTokens,
			OutputTokens:       acc.outputTokens,
			CacheReadTokens:    acc.cacheRead,
			CacheWriteTokens:   acc.cacheWrite,
			TotalTokens:        acc.totalTokens(),
			TokenShare:         tokenShare,
		})
	}
	slices.SortFunc(items, func(a, b UsageByHarnessItem) int {
		if a.CostUSDEst != b.CostUSDEst {
			if a.CostUSDEst > b.CostUSDEst {
				return -1
			}
			return 1
		}
		if a.TotalTokens != b.TotalTokens {
			if a.TotalTokens > b.TotalTokens {
				return -1
			}
			return 1
		}
		return strings.Compare(string(a.Harness), string(b.Harness))
	})
	return items
}

func buildUsageByModel(byModelAcc map[modelBucketKey]*bucketAcc) []UsageByModelItem {
	items := make([]UsageByModelItem, 0, len(byModelAcc))
	for key, acc := range byModelAcc {
		items = append(items, UsageByModelItem{
			Model:              key.model,
			Harness:            key.harness,
			RunCount:           acc.runCount,
			SessionCount:       int64(len(acc.sessions)),
			InputTokens:        acc.inputTokens,
			OutputTokens:       acc.outputTokens,
			CachedTokens:       acc.cacheRead + acc.cacheWrite,
			CacheReadTokens:    acc.cacheRead,
			CacheWriteTokens:   acc.cacheWrite,
			TotalTokens:        acc.totalTokens(),
			CostUSDEst:         roundTo6(acc.costUSD),
			CacheSavingsUSDEst: roundTo6(acc.cacheSavingsUSD),
		})
	}
	slices.SortFunc(items, func(a, b UsageByModelItem) int {
		if a.CostUSDEst != b.CostUSDEst {
			if a.CostUSDEst > b.CostUSDEst {
				return -1
			}
			return 1
		}
		if a.TotalTokens != b.TotalTokens {
			if a.TotalTokens > b.TotalTokens {
				return -1
			}
			return 1
		}
		if a.RunCount != b.RunCount {
			if a.RunCount > b.RunCount {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Model, b.Model); c != 0 {
			return c
		}
		return strings.Compare(string(a.Harness), string(b.Harness))
	})
	return items
}

func buildUsageDailySeries(todayUTC time.Time, numDays int, dailyMap map[string]*dayAcc) []UsageDailyPoint {
	startDay := todayUTC.AddDate(0, 0, -(numDays - 1))
	out := make([]UsageDailyPoint, 0, numDays)
	for offset := 0; offset < numDays; offset++ {
		dayStr := startDay.AddDate(0, 0, offset).Format("2006-01-02")
		acc, ok := dailyMap[dayStr]
		if !ok {
			out = append(out, UsageDailyPoint{
				Date:            dayStr,
				CostByHarness:   map[string]float64{},
				TokensByHarness: map[string]int64{},
			})
			continue
		}
		costs := make(map[string]float64, len(acc.costByHarness))
		for k, v := range acc.costByHarness {
			costs[k] = roundTo6(v)
		}
		toks := make(map[string]int64, len(acc.tokensByHarness))
		for k, v := range acc.tokensByHarness {
			toks[k] = v
		}
		out = append(out, UsageDailyPoint{
			Date:               dayStr,
			RunCount:           acc.bucket.runCount,
			SessionCount:       int64(len(acc.bucket.sessions)),
			CostUSDEst:         roundTo6(acc.bucket.costUSD),
			CacheSavingsUSDEst: roundTo6(acc.bucket.cacheSavingsUSD),
			InputTokens:        acc.bucket.inputTokens,
			OutputTokens:       acc.bucket.outputTokens,
			CacheReadTokens:    acc.bucket.cacheRead,
			CacheWriteTokens:   acc.bucket.cacheWrite,
			TotalTokens:        acc.bucket.totalTokens(),
			CostByHarness:      costs,
			TokensByHarness:    toks,
		})
	}
	return out
}

func buildUsageHeatmap(startDate, endDate time.Time, heatmapMap map[string]*bucketAcc) ([]UsageHeatmapDay, int, int) {
	var maxTokens, maxRuns int64
	for _, acc := range heatmapMap {
		if t := acc.totalTokens(); t > maxTokens {
			maxTokens = t
		}
		if acc.runCount > maxRuns {
			maxRuns = acc.runCount
		}
	}
	totalDays := int(endDate.Sub(startDate).Hours()/24) + 1
	days := make([]UsageHeatmapDay, 0, totalDays)
	activeDays := 0
	for offset := 0; offset < totalDays; offset++ {
		dayStr := startDate.AddDate(0, 0, offset).Format("2006-01-02")
		acc, ok := heatmapMap[dayStr]
		if !ok || acc.runCount == 0 {
			days = append(days, UsageHeatmapDay{Date: dayStr, Level: 0})
			continue
		}
		activeDays++
		metric := acc.runCount
		ceiling := maxRuns
		if maxTokens > 0 {
			metric = acc.totalTokens()
			ceiling = maxTokens
		}
		days = append(days, UsageHeatmapDay{
			Date:         dayStr,
			RunCount:     acc.runCount,
			SessionCount: int64(len(acc.sessions)),
			TotalTokens:  acc.totalTokens(),
			CostUSDEst:   roundTo6(acc.costUSD),
			Level:        heatmapLevel(metric, ceiling),
		})
	}
	streak := computeStreak(days)
	return days, activeDays, streak
}

func heatmapLevel(val, maxVal int64) int {
	if val <= 0 || maxVal <= 0 {
		return 0
	}
	ratio := float64(val) / float64(maxVal)
	switch {
	case ratio <= 0.25:
		return 1
	case ratio <= 0.50:
		return 2
	case ratio <= 0.75:
		return 3
	default:
		return 4
	}
}

func computeStreak(days []UsageHeatmapDay) int {
	streak := 0
	for i := len(days) - 1; i >= 0; i-- {
		if days[i].RunCount > 0 {
			streak++
		} else if i == len(days)-1 {
			continue
		} else {
			break
		}
	}
	return streak
}

func roundTo6(v float64) float64 {
	return math.Round(v*usdRoundFactor) / usdRoundFactor
}

func roundTo2(v float64) float64 {
	return math.Round(v*pctRoundFactor) / pctRoundFactor
}
