package loop

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

// GuardAction is the enforcement tier returned by LoopGuard.
type GuardAction string

// LoopGuard enforcement tiers: ok (continue), nudge (L1 tail reminder), trip (L2 abort).
const (
	GuardActionOK    GuardAction = "ok"
	GuardActionNudge GuardAction = "nudge"
	GuardActionTrip  GuardAction = "trip"
)

// GuardConfig configures deterministic runaway/deadlock budgets and thresholds.
type GuardConfig struct {
	MaxTurns              int
	MaxTokens             int
	Timeout               time.Duration
	RepeatWarn            int
	RepeatStop            int
	FailWarn              int
	FailStop              int
	PingPongCycles        int
	CompactionMinProgress int
}

// DefaultGuardConfig returns sensible production LoopGuard defaults.
func DefaultGuardConfig() GuardConfig {
	return GuardConfig{
		MaxTurns:              50,
		RepeatWarn:            3,
		RepeatStop:            5,
		FailWarn:              4,
		FailStop:              7,
		PingPongCycles:        3,
		CompactionMinProgress: 3,
	}
}

func (c GuardConfig) withDefaults() GuardConfig {
	def := DefaultGuardConfig()
	if c.RepeatWarn < 2 {
		c.RepeatWarn = def.RepeatWarn
	}
	if c.RepeatStop < 3 {
		c.RepeatStop = def.RepeatStop
	}
	if c.FailWarn < 2 {
		c.FailWarn = def.FailWarn
	}
	if c.FailStop < 3 {
		c.FailStop = def.FailStop
	}
	if c.PingPongCycles < 2 {
		c.PingPongCycles = def.PingPongCycles
	}
	if c.CompactionMinProgress < 1 {
		c.CompactionMinProgress = def.CompactionMinProgress
	}
	return c
}

// GuardVerdict captures one LoopGuard evaluation.
type GuardVerdict struct {
	Action   GuardAction
	Reason   string
	Reminder string
}

// Guard detects identical tool-call repetition, consecutive tool failure
// streaks, A<->B ping-pong cycles, and compaction stalls deterministically.
type Guard struct {
	cfg                   GuardConfig
	lastRoundFP           string
	repeatStreak          int
	failStreak            int
	recentRoundFPs        []string
	pingPongNudged        bool
	roundsSinceCompaction int
	compactionCount       int
}

// NewGuard creates a Guard initialized with cfg.
func NewGuard(cfg GuardConfig) *Guard {
	return &Guard{
		cfg:            cfg.withDefaults(),
		recentRoundFPs: make([]string, 0, 16),
	}
}

// CanonicalCallFingerprint normalizes call into a deterministic string key
// `(name, canonical_json_args)` independent of JSON whitespace or key order.
func CanonicalCallFingerprint(call agent.ToolCall) string {
	var parsed any
	canonical := strings.TrimSpace(call.Arguments)
	if canonical != "" {
		if err := json.Unmarshal([]byte(canonical), &parsed); err == nil {
			if norm, mErr := json.Marshal(parsed); mErr == nil {
				canonical = string(norm)
			}
		}
	}
	return call.Name + ":" + canonical
}

// RecordToolRound evaluates one completed tool round and returns ok/nudge/trip.
func (g *Guard) RecordToolRound(round *tool.Round) GuardVerdict {
	if round == nil {
		return GuardVerdict{Action: GuardActionOK}
	}
	parts := make([]string, len(round.Calls))
	names := make([]string, len(round.Calls))
	for i, c := range round.Calls {
		parts[i] = CanonicalCallFingerprint(c)
		names[i] = c.Name
	}
	roundFP := strings.Join(parts, "|")
	results := round.Results()
	g.roundsSinceCompaction++

	if roundFP == g.lastRoundFP {
		g.repeatStreak++
	} else {
		g.lastRoundFP = roundFP
		g.repeatStreak = 1
	}

	if allFailed(results) {
		g.failStreak++
	} else {
		g.failStreak = 0
	}

	g.recentRoundFPs = append(g.recentRoundFPs, roundFP)
	if len(g.recentRoundFPs) > 16 {
		g.recentRoundFPs = g.recentRoundFPs[len(g.recentRoundFPs)-16:]
	}

	if v := g.checkTrips(names); v.Action != GuardActionOK {
		return v
	}
	return g.checkNudges(names)
}

func (g *Guard) checkTrips(names []string) GuardVerdict {
	if g.repeatStreak >= g.cfg.RepeatStop {
		return GuardVerdict{
			Action:   GuardActionTrip,
			Reason:   "repeated_identical_call",
			Reminder: fmt.Sprintf("LoopGuard tripped: identical tool call (%s) repeated %d times.", strings.Join(names, ", "), g.repeatStreak),
		}
	}
	if g.failStreak >= g.cfg.FailStop {
		return GuardVerdict{
			Action:   GuardActionTrip,
			Reason:   "consecutive_tool_failures",
			Reminder: fmt.Sprintf("LoopGuard tripped: %d consecutive tool rounds all failed.", g.failStreak),
		}
	}
	if g.isPingPong(g.cfg.PingPongCycles + 1) {
		return GuardVerdict{
			Action:   GuardActionTrip,
			Reason:   "pingpong_loop",
			Reminder: "LoopGuard tripped: persistent A<->B ping-pong tool loop did not resolve after reminder.",
		}
	}
	return GuardVerdict{Action: GuardActionOK}
}

func (g *Guard) checkNudges(names []string) GuardVerdict {
	if g.repeatStreak == g.cfg.RepeatWarn {
		return GuardVerdict{
			Action: GuardActionNudge,
			Reason: "repeated_identical_call",
			Reminder: fmt.Sprintf(
				"<system-reminder>\nYou have invoked the exact same tool call (%s) %d times in a row. "+
					"Stop repeating the same call; inspect the output carefully and choose a different approach.\n</system-reminder>",
				strings.Join(names, ", "),
				g.repeatStreak,
			),
		}
	}
	if g.failStreak == g.cfg.FailWarn {
		return GuardVerdict{
			Action: GuardActionNudge,
			Reason: "consecutive_tool_failures",
			Reminder: fmt.Sprintf(
				"<system-reminder>\nThe last %d consecutive tool rounds all failed. "+
					"Pause and diagnose the root cause before running another tool call; do not blindly retry.\n</system-reminder>",
				g.failStreak,
			),
		}
	}
	if g.isPingPong(g.cfg.PingPongCycles) && !g.pingPongNudged {
		g.pingPongNudged = true
		return GuardVerdict{
			Action: GuardActionNudge,
			Reason: "pingpong_loop",
			Reminder: "<system-reminder>\nYou are oscillating in an A<->B tool call cycle without making forward progress. " +
				"Step back, verify your assumptions, and try a genuinely different strategy.\n</system-reminder>",
		}
	}
	return GuardVerdict{Action: GuardActionOK}
}

// RecordCompaction trips if consecutive compactions occur without meaningful tool progress.
func (g *Guard) RecordCompaction() GuardVerdict {
	g.compactionCount++
	if g.compactionCount >= 2 && g.roundsSinceCompaction < g.cfg.CompactionMinProgress {
		return GuardVerdict{
			Action: GuardActionTrip,
			Reason: "compaction_stall",
			Reminder: fmt.Sprintf(
				"LoopGuard tripped: only %d tool round(s) progressed between consecutive compactions (minimum %d).",
				g.roundsSinceCompaction,
				g.cfg.CompactionMinProgress,
			),
		}
	}
	g.roundsSinceCompaction = 0
	return GuardVerdict{Action: GuardActionOK}
}

func (g *Guard) isPingPong(cycles int) bool {
	needed := cycles * 2
	if len(g.recentRoundFPs) < needed {
		return false
	}
	tail := g.recentRoundFPs[len(g.recentRoundFPs)-needed:]
	first, second := tail[0], tail[1]
	if first == second {
		return false
	}
	for i := range needed {
		want := first
		if i%2 == 1 {
			want = second
		}
		if tail[i] != want {
			return false
		}
	}
	return true
}

func allFailed(results []agent.Message) bool {
	if len(results) == 0 {
		return false
	}
	for _, r := range results {
		if r.Outcome != agent.OutcomeFailed {
			return false
		}
	}
	return true
}
