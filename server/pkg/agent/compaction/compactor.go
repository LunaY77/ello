package compaction

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	// MaxAutoFailures disables automatic compaction after 3 consecutive auto failures.
	MaxAutoFailures = 3
	// MaxOutputReserve caps output token reservation when computing auto thresholds.
	MaxOutputReserve = 32000
	// DefaultCompactBufferTokens leaves headroom below context_window before compacting.
	DefaultCompactBufferTokens = 20000
	// DefaultKeepRecentTokens preserves recent verbatim history after compaction.
	DefaultKeepRecentTokens = 20000
	// DefaultPruneKeepRecentTokens preserves recent unpruned tool outputs.
	DefaultPruneKeepRecentTokens = 40000
	// DefaultPruneMinTokens batches pruning to avoid breaking KV cache on small drops.
	DefaultPruneMinTokens = 20000
)

// SummaryInstruction is the structured checkpoint summarization prompt aligned
// with Ello's 9-section handoff format.
const SummaryInstruction = `Your task is to create a checkpoint summary of the conversation so far. It will replace the earlier history, so another assistant can continue the work without losing anything important.
Do not call any tools. Respond with the summary only, in the language the user has been using.

If the conversation begins with a previous summary, update it: keep every point that still holds, add what happened since, and correct anything that changed. Do not drop the original goal or any user requirement.

Use exactly these sections:

## Goal
## User Requirements
## Progress
### Done
### In Progress
### Blocked
## Key Decisions
## Dead Ends (Ruled Out Hypotheses)
## Last Verification State
## Errors and Fixes
## Next Steps
## Critical Context

Keep it dense and factual. Target at most 2,000 words.`

// Trigger identifies what initiated a compaction cycle.
type Trigger string

// Compaction trigger kinds.
const (
	TriggerAuto     Trigger = "auto"
	TriggerReactive Trigger = "reactive"
	TriggerManual   Trigger = "manual"
)

// Policy configures automatic pruning and summary compaction thresholds.
type Policy struct {
	CompactBufferTokens  int
	KeepRecentTokens     int
	MaxContextTokens     int
	PruneToolOutput      bool
	PruneKeepRecentToken int
	PruneMinTokens       int
}

// DefaultPolicy returns production KV-cache-friendly compaction defaults.
func DefaultPolicy() Policy {
	return Policy{
		CompactBufferTokens:  DefaultCompactBufferTokens,
		KeepRecentTokens:     DefaultKeepRecentTokens,
		PruneToolOutput:      true,
		PruneKeepRecentToken: DefaultPruneKeepRecentTokens,
		PruneMinTokens:       DefaultPruneMinTokens,
	}
}

// Threshold computes the token count above which automatic pruning/compaction
// activates, returning 0 when contextWindow is unknown (<= 0).
func (p Policy) Threshold(contextWindow, maxOutputTokens int) int {
	if contextWindow <= 0 {
		return 0
	}
	window := contextWindow
	if p.MaxContextTokens > 0 && p.MaxContextTokens < window {
		window = p.MaxContextTokens
	}
	reserve := maxOutputTokens
	if reserve <= 0 || reserve > MaxOutputReserve {
		reserve = MaxOutputReserve
	}
	t := window - reserve - p.CompactBufferTokens
	if t <= 0 {
		return max(1, window/2)
	}
	return t
}

// Summarizer generates a summary assistant message from the given context slice.
type Summarizer func(ctx context.Context, messages []agent.Message) (agent.Message, error)

// CompactResult describes the outcome of a pruning or compaction action.
type CompactResult struct {
	Action       string // "none", "pruned", "compacted"
	TokensBefore int
	TokensAfter  int
	PrunedCount  int
	Checkpoint   *Checkpoint
}

// Compactor manages prefix-preserving pruning watermarks, checkpoints,
// WorkingLedger state, and structured summary compaction with Map-Reduce fallback.
type Compactor struct {
	policy       Policy
	threshold    int
	cwd          string
	ledger       *WorkingLedger
	checkpoint   *Checkpoint
	prunedBefore int
	autoFailures int
}

// NewCompactor constructs a Compactor with policy, token threshold, optional cwd, and ledger.
func NewCompactor(policy Policy, threshold int, cwd string, ledger *WorkingLedger) *Compactor {
	if ledger == nil {
		ledger = NewWorkingLedger(nil, nil)
	}
	return &Compactor{
		policy:    policy,
		threshold: threshold,
		cwd:       cwd,
		ledger:    ledger,
	}
}

// Ledger returns the attached deterministic WorkingLedger.
func (c *Compactor) Ledger() *WorkingLedger {
	return c.ledger
}

// Checkpoint returns the latest active Checkpoint, or nil if none has been recorded.
func (c *Compactor) Checkpoint() *Checkpoint {
	return c.checkpoint
}

// PrunedBefore returns the current history index watermark before which tool outputs are pruned.
func (c *Compactor) PrunedBefore() int {
	return c.prunedBefore
}

// Disabled reports whether automatic compaction was circuit-broken after consecutive failures.
func (c *Compactor) Disabled() bool {
	return c.autoFailures >= MaxAutoFailures
}

// Retarget updates the auto-compaction threshold after a model change.
func (c *Compactor) Retarget(threshold int) {
	c.threshold = threshold
}

// BuildView constructs the prompt-cache-stable message view from full history:
// system messages + optional Checkpoint summary + history[firstKept:] with
// indices < prunedBefore deterministically pruned.
func (c *Compactor) BuildView(system []agent.Message, history []agent.Message) []agent.Message {
	return c.buildViewRange(system, history, len(history))
}

func (c *Compactor) buildViewRange(system []agent.Message, history []agent.Message, end int) []agent.Message {
	end = min(end, len(history))
	firstKept := 0
	if c.checkpoint != nil {
		firstKept = min(c.checkpoint.FirstKept, end)
	}
	out := make([]agent.Message, 0, len(system)+1+max(0, end-firstKept))
	out = append(out, system...)
	if c.checkpoint != nil {
		out = append(out, agent.NewUserMessage(c.checkpoint.Render()))
	}
	for i := firstKept; i < end; i++ {
		if i < c.prunedBefore {
			out = append(out, PruneMessage(history[i]))
		} else {
			out = append(out, history[i])
		}
	}
	return out
}

// MaybeCompact applies the dual-watermark KV-cache policy: do nothing below
// threshold; above threshold try batched pruning first; if still above threshold
// invoke structured compaction.
func (c *Compactor) MaybeCompact(
	ctx context.Context,
	system []agent.Message,
	history []agent.Message,
	tools []agent.ToolDefinition,
	summarize Summarizer,
) (CompactResult, error) {
	if c.Disabled() || c.threshold <= 0 {
		return CompactResult{Action: "none"}, nil
	}
	used := EstimateMessages(c.BuildView(system, history), tools, 1.0)
	if used <= c.threshold {
		return CompactResult{Action: "none", TokensBefore: used, TokensAfter: used}, nil
	}
	if c.policy.PruneToolOutput {
		if prunedRes, ok := c.tryBatchPrune(history, used); ok {
			if prunedRes.TokensAfter <= c.threshold {
				return prunedRes, nil
			}
			used = prunedRes.TokensAfter
		}
	}
	res, err := c.Compact(ctx, TriggerAuto, system, history, tools, summarize, "")
	if err != nil {
		return CompactResult{Action: "none", TokensBefore: used, TokensAfter: used}, err
	}
	return res, nil
}

func (c *Compactor) tryBatchPrune(history []agent.Message, used int) (CompactResult, bool) {
	start := 0
	if c.checkpoint != nil {
		start = c.checkpoint.FirstKept
	}
	mark := ChoosePruneMark(history, start, c.policy.PruneKeepRecentToken)
	if mark <= c.prunedBefore {
		return CompactResult{}, false
	}
	saved := PruneSavings(history, start, c.prunedBefore, mark)
	if saved <= 0 || saved < c.policy.PruneMinTokens {
		return CompactResult{}, false
	}
	count := NewlyPruned(history, start, c.prunedBefore, mark)
	c.prunedBefore = mark
	return CompactResult{
		Action:       "pruned",
		TokensBefore: used,
		TokensAfter:  max(0, used-saved),
		PrunedCount:  count,
	}, true
}

// Compact summarizes history[firstKept:cut], refreshes WorkingLedger git state,
// records a new Checkpoint, and falls back to Map-Reduce on context overflow.
func (c *Compactor) Compact(
	ctx context.Context,
	trigger Trigger,
	system []agent.Message,
	history []agent.Message,
	tools []agent.ToolDefinition,
	summarize Summarizer,
	extraInstructions string,
) (CompactResult, error) {
	if summarize == nil {
		return CompactResult{}, agent.NewError(agent.ErrKindCompaction, "summarizer callback is nil")
	}
	firstKept := 0
	if c.checkpoint != nil {
		firstKept = c.checkpoint.FirstKept
	}
	cut, ok := ChooseCut(history, firstKept, c.policy.KeepRecentTokens)
	if !ok {
		return CompactResult{}, agent.NewError(agent.ErrKindCompaction, "nothing to compact")
	}
	tokensBefore := EstimateMessages(c.BuildView(system, history), tools, 1.0)
	c.ledger.RefreshGit(ctx, c.cwd)

	summaryMsg, usageTotals, err := c.summarizeWithFallback(ctx, system, history, firstKept, cut, summarize, extraInstructions)
	if err != nil {
		if trigger == TriggerAuto {
			c.autoFailures++
		}
		return CompactResult{}, err
	}
	summaryText := strings.TrimSpace(summaryMsg.Text())
	if summaryText == "" {
		if trigger == TriggerAuto {
			c.autoFailures++
		}
		return CompactResult{}, agent.NewError(agent.ErrKindCompaction, "model returned an empty summary")
	}

	var firstNodeID string
	if cut < len(history) {
		firstNodeID = history[cut].ID
	}
	cp := Checkpoint{
		Summary:         summaryText,
		FirstKept:       cut,
		FirstKeptNodeID: firstNodeID,
		ReadFiles:       c.ledger.ReadFiles(),
		ModifiedFiles:   c.ledger.ModifiedFiles(),
		TokensBefore:    tokensBefore,
		Usage:           usageTotals,
		GitHeadSHA:      c.ledger.GitHeadSHA(),
		LedgerSnapshot:  c.ledger.Render(),
	}
	c.checkpoint = &cp
	if c.prunedBefore < cut {
		c.prunedBefore = cut
	}
	c.autoFailures = 0
	tokensAfter := EstimateMessages(c.BuildView(system, history), tools, 1.0)
	return CompactResult{
		Action:       "compacted",
		TokensBefore: tokensBefore,
		TokensAfter:  tokensAfter,
		Checkpoint:   &cp,
	}, nil
}

func (c *Compactor) summarizeWithFallback(
	ctx context.Context,
	system, history []agent.Message,
	firstKept, cut int,
	summarize Summarizer,
	extraInstructions string,
) (agent.Message, agent.UsageTotals, error) {
	prompt := SummaryInstruction
	if trimmed := strings.TrimSpace(extraInstructions); trimmed != "" {
		prompt += "\n\nAdditional focus from the user: " + trimmed
	}
	built := c.buildViewRange(system, history, cut)
	input := append(built, agent.NewUserMessage(prompt))
	resp, err := summarize(ctx, input)
	if err == nil {
		totals := agent.UsageTotals{}.Add(resp.Usage, 1, 0)
		return resp, totals, nil
	}
	if !agent.IsKind(err, agent.ErrKindContextOverflow) {
		return agent.Message{}, agent.UsageTotals{}, err
	}
	return c.mapReduceSummarize(ctx, system, history, firstKept, cut, prompt, summarize)
}

func (c *Compactor) mapReduceSummarize(
	ctx context.Context,
	system, history []agent.Message,
	firstKept, cut int,
	prompt string,
	summarize Summarizer,
) (agent.Message, agent.UsageTotals, error) {
	mid, ok := FindSplitBoundary(history, firstKept, cut)
	if !ok {
		return agent.Message{}, agent.UsageTotals{}, agent.NewError(
			agent.ErrKindContextOverflow,
			"no valid tool-pair split boundary available for Map-Reduce compaction",
		)
	}
	firstInput := append(c.buildViewRange(system, history, mid), agent.NewUserMessage(prompt))
	firstResp, err := summarize(ctx, firstInput)
	if err != nil {
		return agent.Message{}, agent.UsageTotals{}, err
	}
	totals := agent.UsageTotals{}.Add(firstResp.Usage, 1, 0)
	firstText := strings.TrimSpace(firstResp.Text())
	if firstText == "" {
		return agent.Message{}, totals, agent.NewError(agent.ErrKindCompaction, "map-reduce first chunk returned empty summary")
	}

	reduceInput := make([]agent.Message, 0, len(system)+2+(cut-mid))
	reduceInput = append(reduceInput, system...)
	reduceInput = append(reduceInput, agent.NewUserMessage("Intermediate summary of earlier portion:\n\n"+firstText))
	for i := mid; i < cut; i++ {
		if i < c.prunedBefore {
			reduceInput = append(reduceInput, PruneMessage(history[i]))
		} else {
			reduceInput = append(reduceInput, history[i])
		}
	}
	reduceInput = append(reduceInput, agent.NewUserMessage(prompt))
	finalResp, err := summarize(ctx, reduceInput)
	if err != nil {
		return agent.Message{}, totals, err
	}
	totals = totals.Add(finalResp.Usage, 1, 0)
	return finalResp, totals, nil
}

// ChooseCut selects a safe compaction boundary preserving roughly keepRecentTokens
// at the tail without ever splitting a pending tool call from its tool result.
func ChooseCut(history []agent.Message, firstKept, keepRecentTokens int) (int, bool) {
	if firstKept < 0 {
		firstKept = 0
	}
	if firstKept >= len(history) {
		return 0, false
	}
	candidate := len(history)
	kept := 0
	for candidate > firstKept && kept < keepRecentTokens {
		candidate--
		kept += EstimateMessages(history[candidate:candidate+1], nil, 1.0)
	}
	pending := make(map[string]struct{}, 8)
	lastBefore := -1
	firstAfter := -1
	for idx, msg := range history {
		if idx > firstKept && isBoundaryAt(history, idx, pending) {
			if idx <= candidate {
				lastBefore = idx
			} else if firstAfter == -1 {
				firstAfter = idx
			}
		}
		advancePending(pending, msg)
	}
	if lastBefore != -1 {
		return lastBefore, true
	}
	if firstAfter != -1 {
		return firstAfter, true
	}
	return 0, false
}

// IsCutPoint reports whether index is a valid tool-pair-safe compaction boundary.
func IsCutPoint(history []agent.Message, index int) bool {
	if index < 0 || index >= len(history) {
		return false
	}
	pending := make(map[string]struct{}, 8)
	for i := 0; i < index; i++ {
		advancePending(pending, history[i])
	}
	return isBoundaryAt(history, index, pending)
}

// FindSplitBoundary picks a tool-pair-safe midpoint inside (start, end) for Map-Reduce.
func FindSplitBoundary(history []agent.Message, start, end int) (int, bool) {
	if end-start < 2 {
		return 0, false
	}
	target := start + (end-start)/2
	pending := make(map[string]struct{}, 8)
	for i := 0; i < start; i++ {
		advancePending(pending, history[i])
	}
	best := -1
	bestDist := end - start
	for idx := start; idx < end; idx++ {
		if idx > start && isBoundaryAt(history, idx, pending) {
			dist := idx - target
			if dist < 0 {
				dist = -dist
			}
			if dist < bestDist {
				best = idx
				bestDist = dist
			}
		}
		advancePending(pending, history[idx])
	}
	if best == -1 {
		return 0, false
	}
	return best, true
}

func isBoundaryAt(history []agent.Message, index int, pending map[string]struct{}) bool {
	if index >= len(history) {
		return false
	}
	item := history[index]
	if item.Role == agent.RoleUser {
		return len(pending) == 0
	}
	if item.Role != agent.RoleAssistant {
		return false
	}
	if item.ResponseID != "" && index > 0 && history[index-1].ResponseID == item.ResponseID {
		return false
	}
	return len(pending) == 0
}

func advancePending(pending map[string]struct{}, msg agent.Message) {
	for _, tc := range msg.ToolCalls {
		if tc.ID != "" {
			pending[tc.ID] = struct{}{}
		}
	}
	if msg.Role == agent.RoleTool && msg.ToolCallID != "" {
		delete(pending, msg.ToolCallID)
	}
}
