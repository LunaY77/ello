package session

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
)

type parsedUsageTokens struct {
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
}

func (t parsedUsageTokens) total() int64 {
	return t.input + t.output + t.cacheRead + t.cacheWrite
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

func (a *bucketAcc) add(run *model.Run, tok parsedUsageTokens) {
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

type usageAccumulators struct {
	total     *bucketAcc
	byBot     map[string]*bucketAcc
	byHarness map[HarnessID]*bucketAcc
	daily     map[string]*dayAcc
	heatmap   map[string]*bucketAcc
}

func accumulateUsageRuns(runs []*model.Run, todayUTC time.Time, windowStartISO, heatmapStartISO string) *usageAccumulators {
	acc := &usageAccumulators{
		total:     newBucketAcc(),
		byBot:     make(map[string]*bucketAcc),
		byHarness: make(map[HarnessID]*bucketAcc),
		daily:     make(map[string]*dayAcc),
		heatmap:   make(map[string]*bucketAcc),
	}
	for _, run := range runs {
		tok := parseRunUsageTokens(run.UsageJSON)
		dayKey := extractUTCDay(run.CreatedAt, todayUTC)
		hid := NormalizeHarnessID(run.HarnessID)
		if run.CreatedAt >= heatmapStartISO {
			getOrCreateBucket(acc.heatmap, dayKey).add(run, tok)
		}
		if run.CreatedAt >= windowStartISO {
			acc.total.add(run, tok)
			getOrCreateBucket(acc.byBot, run.BotID).add(run, tok)
			getOrCreateBucket(acc.byHarness, hid).add(run, tok)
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

func buildUsageByHarness(byHarnessAcc map[HarnessID]*bucketAcc, total *bucketAcc) []UsageByHarnessItem {
	items := make([]UsageByHarnessItem, 0, len(byHarnessAcc))
	totalTokens := total.totalTokens()
	for _, hid := range CanonicalHarnessOrder {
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
