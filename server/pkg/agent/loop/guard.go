package loop

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

// Default Guard thresholds balancing long-horizon task freedom with hard
// runaway and deadlock protection.
const (
	DefaultMaxTurns              = 200
	DefaultRepeatStop            = 8
	DefaultCompactionMinProgress = 3
)

// GuardAction is the enforcement verdict returned by Guard.
type GuardAction string

// Guard enforcement actions: ok (continue) and trip (abort run immediately).
const (
	GuardActionOK   GuardAction = "ok"
	GuardActionTrip GuardAction = "trip"
)

// GuardConfig configures physical run budgets and deadlock circuit-breaker
// thresholds. Zero or out-of-range values fall back to DefaultGuardConfig().
type GuardConfig struct {
	// MaxTurns caps the total number of model turns in a single run.
	// Defaults to DefaultMaxTurns (200) when <= 0.
	MaxTurns int
	// MaxTokens caps cumulative input+output tokens for a single run (0 disables).
	MaxTokens int
	// Timeout caps total wall-clock duration for a single run (0 disables).
	Timeout time.Duration
	// RepeatStop trips the guard when the exact same canonical tool-call batch
	// produces the exact same failing output for this many consecutive rounds.
	// Defaults to DefaultRepeatStop (8) when < 2.
	RepeatStop int
	// CompactionMinProgress requires at least this many tool rounds between
	// consecutive context compactions before tripping on a compaction stall.
	// Defaults to DefaultCompactionMinProgress (3) when < 1.
	CompactionMinProgress int
}

// DefaultGuardConfig returns the default production Guard configuration.
func DefaultGuardConfig() GuardConfig {
	return GuardConfig{
		MaxTurns:              DefaultMaxTurns,
		RepeatStop:            DefaultRepeatStop,
		CompactionMinProgress: DefaultCompactionMinProgress,
	}
}

func (c GuardConfig) withDefaults() GuardConfig {
	def := DefaultGuardConfig()
	if c.MaxTurns <= 0 {
		c.MaxTurns = def.MaxTurns
	}
	if c.RepeatStop < 2 {
		c.RepeatStop = def.RepeatStop
	}
	if c.CompactionMinProgress < 1 {
		c.CompactionMinProgress = def.CompactionMinProgress
	}
	return c
}

// GuardVerdict captures one Guard evaluation. When Action is GuardActionTrip,
// Reason holds a machine-readable code and Message describes the abort cause.
type GuardVerdict struct {
	Action  GuardAction
	Reason  string
	Message string
}

// Guard enforces deterministic deadlock circuit breakers for a single run:
//   - repeated identical failing tool rounds (same canonical calls + same failing outputs),
//   - compaction stalls (consecutive compactions with fewer than CompactionMinProgress tool rounds).
//
// Guard never mutates conversation history or injects reminder messages.
type Guard struct {
	cfg                   GuardConfig
	hasFailureFP          bool
	lastFailureFP         [32]byte
	repeatFailStreak      int
	roundsSinceCompaction int
	compactionCount       int
}

// NewGuard creates a Guard initialized with cfg.
func NewGuard(cfg GuardConfig) *Guard {
	return &Guard{
		cfg: cfg.withDefaults(),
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

// RecordToolRound evaluates one completed tool round. It advances compaction
// progress tracking and trips only when RepeatStop consecutive rounds invoke
// the exact same canonical tool calls and produce the exact same failing output.
func (g *Guard) RecordToolRound(round *tool.Round) GuardVerdict {
	if round == nil || len(round.Calls) == 0 {
		return GuardVerdict{Action: GuardActionOK}
	}
	results := round.Results()
	g.roundsSinceCompaction++

	if len(results) != len(round.Calls) || !allToolFailures(results) {
		g.resetFailureStreak()
		return GuardVerdict{Action: GuardActionOK}
	}

	fp := failureRoundFingerprint(round.Calls, results)
	if g.hasFailureFP && fp == g.lastFailureFP {
		g.repeatFailStreak++
	} else {
		g.hasFailureFP = true
		g.lastFailureFP = fp
		g.repeatFailStreak = 1
	}

	if g.repeatFailStreak >= g.cfg.RepeatStop {
		names := make([]string, len(round.Calls))
		for i, c := range round.Calls {
			names[i] = c.Name
		}
		return GuardVerdict{
			Action: GuardActionTrip,
			Reason: "repeated_identical_failure",
			Message: fmt.Sprintf(
				"loop guard tripped: identical failing tool call (%s) repeated %d times",
				strings.Join(names, ", "),
				g.repeatFailStreak,
			),
		}
	}
	return GuardVerdict{Action: GuardActionOK}
}

// RecordCompaction trips if consecutive compactions occur without meaningful
// tool progress between them.
func (g *Guard) RecordCompaction() GuardVerdict {
	g.compactionCount++
	if g.compactionCount >= 2 && g.roundsSinceCompaction < g.cfg.CompactionMinProgress {
		return GuardVerdict{
			Action: GuardActionTrip,
			Reason: "compaction_stall",
			Message: fmt.Sprintf(
				"loop guard tripped: only %d tool round(s) progressed between consecutive compactions (minimum %d)",
				g.roundsSinceCompaction,
				g.cfg.CompactionMinProgress,
			),
		}
	}
	g.roundsSinceCompaction = 0
	return GuardVerdict{Action: GuardActionOK}
}

func (g *Guard) resetFailureStreak() {
	g.hasFailureFP = false
	g.lastFailureFP = [32]byte{}
	g.repeatFailStreak = 0
}

func failureRoundFingerprint(calls []agent.ToolCall, results []agent.Message) [32]byte {
	h := sha256.New()
	var lenBuf [8]byte
	for i, call := range calls {
		res := results[i]
		writeHashField(h, &lenBuf, CanonicalCallFingerprint(call))
		writeHashField(h, &lenBuf, string(res.Outcome))
		if code, ok := nonZeroExitCode(res.Metadata); ok {
			writeHashField(h, &lenBuf, code)
		} else {
			writeHashField(h, &lenBuf, "")
		}
		writeHashField(h, &lenBuf, strings.TrimSpace(res.Text()))
	}
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func writeHashField(h hash.Hash, lenBuf *[8]byte, value string) {
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(value)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(value))
}

func allToolFailures(results []agent.Message) bool {
	if len(results) == 0 {
		return false
	}
	for _, r := range results {
		if !isToolFailure(r) {
			return false
		}
	}
	return true
}

func isToolFailure(msg agent.Message) bool {
	if msg.Outcome == agent.OutcomeFailed || msg.Outcome == agent.OutcomeRetry {
		return true
	}
	_, nonZero := nonZeroExitCode(msg.Metadata)
	return nonZero
}

// nonZeroExitCode extracts a canonical non-zero exit code string from tool
// metadata. Pointer types (such as *int from BashOutputTool) are nil-checked
// so a typed-nil exit_code representing a running background task never panics
// or counts as a failure.
func nonZeroExitCode(meta map[string]any) (string, bool) {
	if len(meta) == 0 {
		return "", false
	}
	raw, ok := meta["exit_code"]
	if !ok || raw == nil {
		return "", false
	}
	switch v := raw.(type) {
	case int:
		if v == 0 {
			return "", false
		}
		return strconv.Itoa(v), true
	case *int:
		if v == nil || *v == 0 {
			return "", false
		}
		return strconv.Itoa(*v), true
	case int32:
		if v == 0 {
			return "", false
		}
		return strconv.FormatInt(int64(v), 10), true
	case *int32:
		if v == nil || *v == 0 {
			return "", false
		}
		return strconv.FormatInt(int64(*v), 10), true
	case int64:
		if v == 0 {
			return "", false
		}
		return strconv.FormatInt(v, 10), true
	case *int64:
		if v == nil || *v == 0 {
			return "", false
		}
		return strconv.FormatInt(*v, 10), true
	case uint:
		if v == 0 {
			return "", false
		}
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		if v == 0 {
			return "", false
		}
		return strconv.FormatUint(v, 10), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v == 0 {
			return "", false
		}
		return strconv.FormatFloat(v, 'f', 0, 64), true
	case json.Number:
		if n, err := v.Int64(); err == nil {
			if n == 0 {
				return "", false
			}
			return strconv.FormatInt(n, 10), true
		}
		if f, err := v.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f && f != 0 {
			return strconv.FormatFloat(f, 'f', 0, 64), true
		}
		return "", false
	default:
		return "", false
	}
}
