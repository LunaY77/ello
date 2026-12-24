package loop

import (
	"testing"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

func makeSettledRound(call agent.ToolCall, res agent.Message) *tool.Round {
	round := tool.NewRound([]agent.ToolCall{call})
	round.Settle(call, res)
	return round
}

func TestDefaultGuardConfig(t *testing.T) {
	t.Parallel()
	cfg := DefaultGuardConfig()
	if cfg.MaxTurns != 200 {
		t.Fatalf("DefaultGuardConfig().MaxTurns = %d, want 200", cfg.MaxTurns)
	}
	if cfg.RepeatStop != 8 {
		t.Fatalf("DefaultGuardConfig().RepeatStop = %d, want 8", cfg.RepeatStop)
	}
	if cfg.CompactionMinProgress != 3 {
		t.Fatalf("DefaultGuardConfig().CompactionMinProgress = %d, want 3", cfg.CompactionMinProgress)
	}

	resolved := (GuardConfig{}).withDefaults()
	if resolved != cfg {
		t.Fatalf("zero GuardConfig.withDefaults() = %+v, want %+v", resolved, cfg)
	}
	custom := (GuardConfig{MaxTurns: 350, RepeatStop: 6, CompactionMinProgress: 2}).withDefaults()
	if custom.MaxTurns != 350 || custom.RepeatStop != 6 || custom.CompactionMinProgress != 2 {
		t.Fatalf("custom GuardConfig.withDefaults() = %+v, want preserved overrides", custom)
	}
}

func TestGuardRecordToolRoundTable(t *testing.T) {
	t.Parallel()

	type step struct {
		name     string
		args     string
		outcome  agent.ToolOutcome
		output   string
		exitCode int
	}

	tests := []struct {
		name       string
		repeatStop int
		steps      []step
		wantTripAt int // 1-indexed step where trip occurs; 0 means never trips
	}{
		{
			name:       "ten consecutive different failing calls never trip",
			repeatStop: 6,
			steps: func() []step {
				out := make([]step, 10)
				for i := range out {
					out[i] = step{
						name:    "bash",
						args:    `{"command":"go test ./pkg` + string(rune('a'+i)) + `"}`,
						outcome: agent.OutcomeFailed,
						output:  "compile error",
					}
				}
				return out
			}(),
			wantTripAt: 0,
		},
		{
			name:       "same call with different failing outputs never trips",
			repeatStop: 4,
			steps: []step{
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestA"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestB"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestC"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestD"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestE"},
			},
			wantTripAt: 0,
		},
		{
			name:       "identical successful calls never trip",
			repeatStop: 3,
			steps: []step{
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
			},
			wantTripAt: 0,
		},
		{
			name:       "alternating A B tool failures never trip",
			repeatStop: 3,
			steps: []step{
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeFailed, output: "mismatch"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "fail"},
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeFailed, output: "mismatch"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "fail"},
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeFailed, output: "mismatch"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "fail"},
			},
			wantTripAt: 0,
		},
		{
			name:       "identical call with canonical JSON equivalence and identical failure trips",
			repeatStop: 3,
			steps: []step{
				{name: "edit", args: `{"b":2, "a":1}`, outcome: agent.OutcomeFailed, output: "old_string not found"},
				{name: "edit", args: `{"a":1,"b":2}`, outcome: agent.OutcomeFailed, output: "  old_string not found\n"},
				{name: "edit", args: `{"a": 1, "b": 2}`, outcome: agent.OutcomeFailed, output: "old_string not found"},
			},
			wantTripAt: 3,
		},
		{
			name:       "identical bash non-zero exit code with identical output trips",
			repeatStop: 3,
			steps: []step{
				{name: "bash", args: `{"command":"go build ./..."}`, outcome: agent.OutcomeSuccess, exitCode: 1, output: "undefined: foo"},
				{name: "bash", args: `{"command":"go build ./..."}`, outcome: agent.OutcomeSuccess, exitCode: 1, output: "undefined: foo"},
				{name: "bash", args: `{"command":"go build ./..."}`, outcome: agent.OutcomeSuccess, exitCode: 1, output: "undefined: foo"},
			},
			wantTripAt: 3,
		},
		{
			name:       "identical schema validation retry error trips at RepeatStop",
			repeatStop: 3,
			steps: []step{
				{name: "edit", args: `{}`, outcome: agent.OutcomeRetry, output: "missing required field: path"},
				{name: "edit", args: `{}`, outcome: agent.OutcomeRetry, output: "missing required field: path"},
				{name: "edit", args: `{}`, outcome: agent.OutcomeRetry, output: "missing required field: path"},
			},
			wantTripAt: 3,
		},
		{
			name:       "intervening success resets identical failure streak",
			repeatStop: 3,
			steps: []step{
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "ok"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
			},
			wantTripAt: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := NewGuard(GuardConfig{RepeatStop: tc.repeatStop})
			trippedAt := 0
			for i, s := range tc.steps {
				var meta map[string]any
				if s.exitCode != 0 {
					meta = map[string]any{"exit_code": s.exitCode}
				}
				call := agent.ToolCall{ID: "call", Name: s.name, Arguments: s.args}
				msg := agent.NewToolMessage(call.ID, s.name, s.output, s.outcome, meta)
				v := g.RecordToolRound(makeSettledRound(call, msg))
				if v.Action == GuardActionTrip {
					trippedAt = i + 1
					if v.Reason != "repeated_identical_failure" {
						t.Fatalf("step %d: got trip reason %q, want repeated_identical_failure", i+1, v.Reason)
					}
					break
				}
			}
			if trippedAt != tc.wantTripAt {
				t.Fatalf("trippedAt = %d, want %d", trippedAt, tc.wantTripAt)
			}
		})
	}
}

func TestGuardRecordCompactionStallAndProgress(t *testing.T) {
	t.Parallel()

	g := NewGuard(GuardConfig{CompactionMinProgress: 3})
	// First compaction is always allowed.
	if v := g.RecordCompaction(); v.Action != GuardActionOK {
		t.Fatalf("first compaction unexpectedly tripped: %+v", v)
	}

	// Only 2 tool rounds of progress before a second compaction trips stall guard.
	okCall := agent.ToolCall{ID: "c1", Name: "read", Arguments: `{}`}
	okMsg := agent.NewToolMessage("c1", "read", "ok", agent.OutcomeSuccess, nil)
	g.RecordToolRound(makeSettledRound(okCall, okMsg))
	g.RecordToolRound(makeSettledRound(okCall, okMsg))

	v := g.RecordCompaction()
	if v.Action != GuardActionTrip || v.Reason != "compaction_stall" {
		t.Fatalf("expected compaction_stall trip after 2 rounds, got %+v", v)
	}

	// Sufficient tool progress between compactions succeeds without tripping.
	g2 := NewGuard(GuardConfig{CompactionMinProgress: 3})
	if v := g2.RecordCompaction(); v.Action != GuardActionOK {
		t.Fatalf("first compaction tripped: %+v", v)
	}
	for range 3 {
		g2.RecordToolRound(makeSettledRound(okCall, okMsg))
	}
	if v := g2.RecordCompaction(); v.Action != GuardActionOK {
		t.Fatalf("second compaction after 3 tool rounds should succeed, got %+v", v)
	}
}
