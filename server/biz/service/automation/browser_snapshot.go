package automation

import (
	"container/list"
	"math"
	"regexp"
	"strings"
	"sync"
)

// FixedPasswordMask replaces variable-length bullet runs and password field
// readbacks with a constant 8-bullet mask to prevent password length leaks.
const FixedPasswordMask = "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022"

var (
	bulletRunRe         = regexp.MustCompile(`[•●]{3,}`)
	refTokenRe          = regexp.MustCompile(`(?:\[ref=[A-Za-z0-9_-]+\]|@e\d+)`)
	unstableLocRe       = regexp.MustCompile(`\s+loc=(?:ambiguous|unstable)\b`)
	emptyContainerRe    = regexp.MustCompile(`(?i)^\s*-?\s*(?:generic|container|group|none|presentation|text)\s*(?:""|'')?\s*$`)
	passwordTextboxRe   = regexp.MustCompile(`(?i)(textbox\s+["'][^"']*(?:password|passcode|secret|pin|token|api\s*key)[^"']*["'][^:\n]*:\s*)(.+)$`)
	defaultMaxTabs      = 256
	defaultMaxChars     = 6000
	defaultMaxLineChars = 200
	defaultMaxDeltaFrac = 0.65
)

// SnapshotDiff captures the result of compacting and optionally diffing a page
// accessibility snapshot against the previous baseline for a tab.
type SnapshotDiff struct {
	Text            string
	IsDelta         bool
	ChangedLines    int
	FullCharCount   int
	OutputCharCount int
	SavingsRatio    float64
	PreservedRefs   []string
}

// NormalizePasswordMasks normalizes bullet sequences and password textbox
// readback lines to the constant FixedPasswordMask.
func NormalizePasswordMasks(text string) string {
	if text == "" {
		return ""
	}
	masked := bulletRunRe.ReplaceAllString(text, FixedPasswordMask)
	lines := strings.Split(masked, "\n")
	for i, line := range lines {
		loc := passwordTextboxRe.FindStringSubmatchIndex(line)
		if len(loc) < 6 {
			continue
		}
		val := strings.TrimSpace(line[loc[4]:loc[5]])
		if val != "" && val != "[REDACTED]" && val != FixedPasswordMask {
			lines[i] = line[:loc[4]] + FixedPasswordMask
		}
	}
	return strings.Join(lines, "\n")
}

// CompactSnapshotText removes empty anonymous containers and unstable locators,
// normalizes password masks, truncates long lines while preserving interactive
// ref tokens ([ref=eN] / @eN), and caps total output length.
func CompactSnapshotText(raw string, maxChars, maxLineChars int) (string, []string) {
	if strings.TrimSpace(raw) == "" {
		return "", []string{}
	}
	if maxChars <= 0 {
		maxChars = defaultMaxChars
	}
	if maxLineChars <= 0 {
		maxLineChars = defaultMaxLineChars
	}

	cleaned := NormalizePasswordMasks(raw)
	lines := strings.Split(cleaned, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		noLoc := strings.TrimRight(unstableLocRe.ReplaceAllString(line, ""), " \t\r")
		if emptyContainerRe.MatchString(noLoc) && !refTokenRe.MatchString(noLoc) {
			continue
		}
		kept = append(kept, truncateLinePreservingRefs(noLoc, maxLineChars))
	}

	joined := strings.Join(kept, "\n")
	if len([]rune(joined)) > maxChars {
		const marker = "\n... [truncated]"
		runes := []rune(joined)
		cut := max(0, maxChars-len([]rune(marker)))
		joined = strings.TrimRight(string(runes[:cut]), " \t\r\n") + marker
	}
	refs := uniqueMatches(refTokenRe.FindAllString(joined, -1))
	return joined, refs
}

func truncateLinePreservingRefs(line string, maxLineChars int) string {
	runes := []rune(line)
	if len(runes) <= maxLineChars {
		return line
	}
	refs := uniqueMatches(refTokenRe.FindAllString(line, -1))
	suffix := ""
	if len(refs) > 0 {
		suffix = " " + strings.Join(refs, " ")
	}
	budget := max(16, maxLineChars-len([]rune(suffix))-1)
	if budget > len(runes) {
		budget = len(runes)
	}
	head := strings.TrimRight(string(runes[:budget]), " \t")
	if suffix != "" {
		for _, ref := range refs {
			if strings.Contains(head, ref) {
				suffix = strings.ReplaceAll(suffix, " "+ref, "")
			}
		}
		suffix = strings.TrimRight(suffix, " ")
	}
	return head + "\u2026" + suffix
}

func uniqueMatches(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

type baselineEntry struct {
	tabID string
	text  string
}

// SnapshotDeltaTracker maintains bounded LRU snapshot baselines per
// browser_tab_id and emits compact line-level deltas when economical.
type SnapshotDeltaTracker struct {
	mu            sync.Mutex
	maxTabs       int
	maxChars      int
	maxLineChars  int
	maxDeltaRatio float64
	order         *list.List
	entries       map[string]*list.Element
}

// NewSnapshotDeltaTracker constructs a SnapshotDeltaTracker with bounded memory.
func NewSnapshotDeltaTracker(maxTabs, maxChars, maxLineChars int, maxDeltaRatio float64) *SnapshotDeltaTracker {
	if maxTabs < 1 {
		maxTabs = defaultMaxTabs
	}
	if maxChars < 1 {
		maxChars = defaultMaxChars
	}
	if maxLineChars < 1 {
		maxLineChars = defaultMaxLineChars
	}
	if maxDeltaRatio <= 0 || maxDeltaRatio > 1 {
		maxDeltaRatio = defaultMaxDeltaFrac
	}
	return &SnapshotDeltaTracker{
		maxTabs:       maxTabs,
		maxChars:      maxChars,
		maxLineChars:  maxLineChars,
		maxDeltaRatio: maxDeltaRatio,
		order:         list.New(),
		entries:       make(map[string]*list.Element, min(maxTabs, 32)),
	}
}

// TrackedTabCount returns the number of tabs currently cached in the tracker.
func (t *SnapshotDeltaTracker) TrackedTabCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

// Clear evicts any cached baseline for browserTabID.
func (t *SnapshotDeltaTracker) Clear(browserTabID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if elem, ok := t.entries[browserTabID]; ok {
		t.order.Remove(elem)
		delete(t.entries, browserTabID)
	}
}

// ComputeDelta compacts currentSnapshot and computes a line-level delta against
// the tab's prior baseline when delta is true and the delta is smaller than the
// configured threshold.
func (t *SnapshotDeltaTracker) ComputeDelta(browserTabID, currentSnapshot string, delta bool) SnapshotDiff {
	compacted, fullRefs := CompactSnapshotText(currentSnapshot, t.maxChars, t.maxLineChars)
	fullLen := len([]rune(compacted))

	t.mu.Lock()
	var prev string
	hasPrev := false
	if elem, ok := t.entries[browserTabID]; ok {
		prev = elem.Value.(*baselineEntry).text
		hasPrev = true
	}
	t.storeBaselineLocked(browserTabID, compacted)
	t.mu.Unlock()

	if !delta || !hasPrev {
		changed := 0
		if compacted != "" {
			changed = len(strings.Split(compacted, "\n"))
		}
		return SnapshotDiff{
			Text:            compacted,
			IsDelta:         false,
			ChangedLines:    changed,
			FullCharCount:   fullLen,
			OutputCharCount: fullLen,
			SavingsRatio:    0,
			PreservedRefs:   fullRefs,
		}
	}

	if prev == compacted {
		const unchanged = "[delta: no changes]"
		outLen := len([]rune(unchanged))
		return SnapshotDiff{
			Text:            unchanged,
			IsDelta:         true,
			ChangedLines:    0,
			FullCharCount:   fullLen,
			OutputCharCount: outLen,
			SavingsRatio:    calcSavingsRatio(fullLen, outLen),
			PreservedRefs:   []string{},
		}
	}

	deltaText, changed := buildLineDelta(strings.Split(prev, "\n"), strings.Split(compacted, "\n"))
	deltaLen := len([]rune(deltaText))
	if fullLen > 0 && deltaLen >= int(float64(fullLen)*t.maxDeltaRatio) {
		return SnapshotDiff{
			Text:            compacted,
			IsDelta:         false,
			ChangedLines:    changed,
			FullCharCount:   fullLen,
			OutputCharCount: fullLen,
			SavingsRatio:    0,
			PreservedRefs:   fullRefs,
		}
	}

	return SnapshotDiff{
		Text:            deltaText,
		IsDelta:         true,
		ChangedLines:    changed,
		FullCharCount:   fullLen,
		OutputCharCount: deltaLen,
		SavingsRatio:    calcSavingsRatio(fullLen, deltaLen),
		PreservedRefs:   uniqueMatches(refTokenRe.FindAllString(deltaText, -1)),
	}
}

func (t *SnapshotDeltaTracker) storeBaselineLocked(tabID, text string) {
	if elem, ok := t.entries[tabID]; ok {
		elem.Value.(*baselineEntry).text = text
		t.order.MoveToBack(elem)
		return
	}
	elem := t.order.PushBack(&baselineEntry{tabID: tabID, text: text})
	t.entries[tabID] = elem
	for len(t.entries) > t.maxTabs {
		oldest := t.order.Front()
		if oldest == nil {
			break
		}
		entry := oldest.Value.(*baselineEntry)
		t.order.Remove(oldest)
		delete(t.entries, entry.tabID)
	}
}

func calcSavingsRatio(fullLen, outLen int) float64 {
	if fullLen <= 0 {
		return 0
	}
	ratio := 1.0 - float64(outLen)/float64(fullLen)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	return math.Round(ratio*10000) / 10000
}

func buildLineDelta(prevLines, currLines []string) (string, int) {
	prevCount := make(map[string]int, len(prevLines))
	for _, line := range prevLines {
		prevCount[line]++
	}
	currCount := make(map[string]int, len(currLines))
	for _, line := range currLines {
		currCount[line]++
	}

	out := make([]string, 0, len(prevLines)+len(currLines)+1)
	out = append(out, "[delta]")
	changed := 0

	remCurr := make(map[string]int, len(currCount))
	for k, v := range currCount {
		remCurr[k] = v
	}
	for _, line := range prevLines {
		if remCurr[line] > 0 {
			remCurr[line]--
			continue
		}
		out = append(out, "- "+line)
		changed++
	}

	remPrev := make(map[string]int, len(prevCount))
	for k, v := range prevCount {
		remPrev[k] = v
	}
	for _, line := range currLines {
		if remPrev[line] > 0 {
			remPrev[line]--
			continue
		}
		out = append(out, "+ "+line)
		changed++
	}
	return strings.Join(out, "\n"), changed
}
