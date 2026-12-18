package agy

import (
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

func TestSelectACPPermissionOutcome(t *testing.T) {
	t.Parallel()

	realAgyOptions := []acpPermissionOption{
		{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
		{OptionID: "deny", Name: "Deny", Kind: "reject_once"},
	}
	uuidOptions := []acpPermissionOption{
		{OptionID: "opt-uuid-reject-1", Name: "Reject Once", Kind: "reject_once"},
		{OptionID: "opt-uuid-allow-once", Name: "Allow Once", Kind: "allow_once"},
		{OptionID: "opt-uuid-allow-always", Name: "Always Allow", Kind: "allow_always"},
	}
	hyphenOptions := []acpPermissionOption{
		{OptionID: "allow-once", Name: "Allow Once", Kind: "allow_once"},
		{OptionID: "allow-always", Name: "Allow Always", Kind: "allow_always"},
		{OptionID: "reject-once", Name: "Reject Once", Kind: "reject_once"},
	}
	snakeOptions := []acpPermissionOption{
		{OptionIDSnake: "allow_once", Name: "Allow Once", Kind: "allow_once"},
		{OptionIDSnake: "allow_always", Name: "Allow Always", Kind: "allow_always"},
	}

	cases := []struct {
		name     string
		decision core.ApprovalDecision
		options  []acpPermissionOption
		want     acpPermissionOutcome
	}{
		{
			name:     "real agy approve picks allow",
			decision: core.ApprovalDecision{Approved: true},
			options:  realAgyOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow"},
		},
		{
			name:     "real agy deny picks deny",
			decision: core.ApprovalDecision{Approved: false, Reason: "denied"},
			options:  realAgyOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "deny"},
		},
		{
			name:     "uuid approve once picks allow_once uuid",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "once"},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-allow-once"},
		},
		{
			name:     "uuid approve session scope picks allow_always uuid",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "session"},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-allow-always"},
		},
		{
			name:     "uuid approve project scope picks allow_always uuid",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "project"},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-allow-always"},
		},
		{
			name:     "uuid deny picks reject_once uuid",
			decision: core.ApprovalDecision{Approved: false},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-reject-1"},
		},
		{
			name:     "hyphenated optionId approve once",
			decision: core.ApprovalDecision{Approved: true},
			options:  hyphenOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow-once"},
		},
		{
			name:     "snake_case option_id approve session",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "session"},
			options:  snakeOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow_always"},
		},
		{
			name:     "approve falls back to allow_once when options empty",
			decision: core.ApprovalDecision{Approved: true},
			options:  nil,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
		},
		{
			name:     "deny falls back to cancelled when options empty",
			decision: core.ApprovalDecision{Approved: false},
			options:  nil,
			want:     acpPermissionOutcome{Outcome: "cancelled"},
		},
		{
			name:     "deny falls back to cancelled when no reject option advertised",
			decision: core.ApprovalDecision{Approved: false},
			options:  snakeOptions,
			want:     acpPermissionOutcome{Outcome: "cancelled"},
		},
		{
			name:     "approve with session scope degrades to allow_once if allow_always absent",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "session"},
			options:  realAgyOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow"},
		},
		{
			name:     "approve fallback does not misclassify Disallow option as allow",
			decision: core.ApprovalDecision{Approved: true},
			options: []acpPermissionOption{
				{OptionID: "opt_disallow", Name: "Disallow"},
				{OptionID: "opt_yes", Name: "Allow this run"},
			},
			want: acpPermissionOutcome{Outcome: "selected", OptionID: "opt_yes"},
		},
		{
			name:     "approve fallback ignores lone Disallow option and defaults to allow_once",
			decision: core.ApprovalDecision{Approved: true},
			options: []acpPermissionOption{
				{OptionID: "opt_disallow", Name: "Disallow"},
			},
			want: acpPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := selectACPPermissionOutcome(tc.decision, tc.options)
			if got != tc.want {
				t.Fatalf("selectACPPermissionOutcome(%+v) = %+v, want %+v", tc.decision, got, tc.want)
			}
		})
	}
}
