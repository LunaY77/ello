package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	usageHeatmapDays = 44 * 7
	usdRoundFactor   = 1_000_000.0
	pctRoundFactor   = 100.0
)

// UsageOptions configures a UsageService instance.
type UsageOptions struct {
	DB               *dal.DBPair
	Gate             *ConcurrencyGate
	AgyQuotaProvider func() *QuotaSnapshotForUsage
	Clock            func() time.Time
}

// UsageService aggregates FinOps token, cost, cache-savings, daily series,
// 44x7 heatmap, streak, and concurrency/quota limit snapshots for GET /v1/usage.
type UsageService struct {
	db               *dal.DBPair
	gate             *ConcurrencyGate
	agyQuotaProvider func() *QuotaSnapshotForUsage
	clock            func() time.Time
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
	return &UsageService{
		db:               opts.DB,
		gate:             opts.Gate,
		agyQuotaProvider: opts.AgyQuotaProvider,
		clock:            clk,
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
	if q.Harness != "" && !IsValidHarnessID(string(q.Harness)) {
		return nil, errno.InvalidParameter.WithMessage(fmt.Sprintf("Unsupported harness filter %q.", q.Harness))
	}

	nowDT := u.clock().UTC()
	windowStartISO := dal.FormatISO(nowDT.Add(-delta))
	windowEndISO := dal.FormatISO(nowDT)

	todayUTC := time.Date(nowDT.Year(), nowDT.Month(), nowDT.Day(), 0, 0, 0, 0, time.UTC)
	heatmapStart := todayUTC.AddDate(0, 0, -(usageHeatmapDays - 1))
	heatmapStartISO := dal.FormatISO(heatmapStart)
	querySince := min(windowStartISO, heatmapStartISO)

	runs, botsByID, err := u.loadRunsAndBots(ctx, querySince, windowEndISO, q.BotID, q.Harness)
	if err != nil {
		return nil, err
	}

	acc := accumulateUsageRuns(runs, todayUTC, windowStartISO, heatmapStartISO)
	heatmapDays, activeDays, streak := buildUsageHeatmap(heatmapStart, todayUTC, acc.heatmap)
	var botFilter *string
	if q.BotID != "" {
		b := q.BotID
		botFilter = &b
	}
	var harnessFilter *HarnessID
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
		DailySeries:        buildUsageDailySeries(todayUTC, seriesDays, acc.daily),
		HeatmapDays:        heatmapDays,
		ActiveDays:         activeDays,
		CurrentStreak:      streak,
		Limits:             u.buildUsageLimits(),
	}, nil
}

func (u *UsageService) loadRunsAndBots(
	ctx context.Context,
	sinceISO, untilISO, botID string,
	harness HarnessID,
) ([]*model.Run, map[string]*model.Bot, error) {
	r := u.db.ReaderQuery.Run
	rq := r.WithContext(ctx).Where(r.CreatedAt.Gte(sinceISO), r.CreatedAt.Lte(untilISO))
	if botID != "" {
		rq = rq.Where(r.BotID.Eq(botID))
	}
	if harness != "" {
		rq = rq.Where(r.HarnessID.Eq(string(harness)))
	}
	runs, err := rq.Order(r.CreatedAt.Asc(), r.ID.Asc()).Find()
	if err != nil {
		return nil, nil, fmt.Errorf("query runs for usage: %w", err)
	}
	bots, err := u.db.ReaderQuery.Bot.WithContext(ctx).Find()
	if err != nil {
		return nil, nil, fmt.Errorf("query bots for usage: %w", err)
	}
	byID := make(map[string]*model.Bot, len(bots))
	for _, b := range bots {
		byID[b.ID] = b
	}
	return runs, byID, nil
}

func (u *UsageService) buildUsageLimits() []UsageLimitItem {
	policy := DefaultConcurrencyPolicy()
	var snap *ConcurrencySnapshot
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
	for _, hid := range CanonicalHarnessOrder {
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
	if u.agyQuotaProvider != nil {
		if qSnap := u.agyQuotaProvider(); qSnap != nil {
			for _, b := range qSnap.Buckets {
				agy := HarnessAgy
				items = append(items, UsageLimitItem{
					ID:          "agy:" + b.ID,
					Harness:     &agy,
					Label:       b.Group + " · " + b.Label,
					Used:        b.UsedPercent,
					Limit:       100,
					UsedPercent: float64(b.UsedPercent),
					Unit:        "quota_percent",
					ResetsAt:    cloneStringPtr(b.ResetsAt),
				})
			}
		}
	}
	return items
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
		return 0, 0, errno.InvalidParameter.WithMessage(fmt.Sprintf("Unsupported usage window %q.", w))
	}
}

type storedUsagePayload struct {
	InputTokens      json.RawMessage `json:"input_tokens"`
	PromptTokens     json.RawMessage `json:"prompt_tokens"`
	OutputTokens     json.RawMessage `json:"output_tokens"`
	CompletionTokens json.RawMessage `json:"completion_tokens"`
	CacheReadTokens  json.RawMessage `json:"cache_read_tokens"`
	CacheWriteTokens json.RawMessage `json:"cache_write_tokens"`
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
	return parsedUsageTokens{
		input:      inp,
		output:     out,
		cacheRead:  parseNonNegJSONInt64(payload.CacheReadTokens),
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
