package codex

import (
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
)

func TestFormatCodexTurnPromptFallbackAndDeltaHandoff(t *testing.T) {
	cases := []struct {
		name               string
		handoff            string
		fallback           string
		useFallback        bool
		wantContains       []string
		wantAbsent         []string
		wantOrderFirst     string
		wantOrderSecond    string
		wantMaxOccurrences map[string]int
	}{
		{
			name:            "fallback preserves pre-rewind history and appends distinct delta handoff",
			handoff:         "[Side-chat merged] Use MaxRetries=5",
			fallback:        "## Handoff Pack\nPre-rewind summary",
			useFallback:     true,
			wantContains:    []string{"Pre-rewind summary", "Use MaxRetries=5", "Continue task"},
			wantOrderFirst:  "Pre-rewind summary",
			wantOrderSecond: "Use MaxRetries=5",
		},
		{
			name:               "fallback deduplicates delta already contained inside fallback summary",
			handoff:            "[Side-chat merged] Use MaxRetries=5",
			fallback:           "## Handoff Pack\n[Side-chat merged] Use MaxRetries=5\nOlder turn",
			useFallback:        true,
			wantContains:       []string{"Older turn", "Use MaxRetries=5"},
			wantMaxOccurrences: map[string]int{"Use MaxRetries=5": 1},
		},
		{
			name:               "fallback deduplicates when delta already embeds full fallback",
			handoff:            "Prefix\n## Handoff Pack\nPre-rewind summary",
			fallback:           "## Handoff Pack\nPre-rewind summary",
			useFallback:        true,
			wantContains:       []string{"Prefix", "Pre-rewind summary"},
			wantMaxOccurrences: map[string]int{"Pre-rewind summary": 1},
		},
		{
			name:         "resumed thread without fallback keeps only incremental delta handoff",
			handoff:      "[Side-chat merged] Delta only",
			fallback:     "## Handoff Pack\nShould not be injected on successful rollback",
			useFallback:  false,
			wantContains: []string{"Delta only", "Continue task"},
			wantAbsent:   []string{"Should not be injected"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatCodexTurnPrompt(
				core.RunRequest{
					HandoffMarkdown:         tc.handoff,
					FallbackHandoffMarkdown: tc.fallback,
					Inputs:                  []scheduler.RunInputItem{{Text: "Continue task"}},
				},
				tc.useFallback,
				tc.useFallback,
				nil,
			)
			for _, sub := range tc.wantContains {
				if !strings.Contains(got, sub) {
					t.Fatalf("prompt missing %q:\n%s", sub, got)
				}
			}
			for _, sub := range tc.wantAbsent {
				if strings.Contains(got, sub) {
					t.Fatalf("prompt unexpectedly contains %q:\n%s", sub, got)
				}
			}
			if tc.wantOrderFirst != "" && tc.wantOrderSecond != "" {
				i1 := strings.Index(got, tc.wantOrderFirst)
				i2 := strings.Index(got, tc.wantOrderSecond)
				if i1 < 0 || i2 < 0 || i1 >= i2 {
					t.Fatalf("expected %q before %q in:\n%s", tc.wantOrderFirst, tc.wantOrderSecond, got)
				}
			}
			for sub, maxCount := range tc.wantMaxOccurrences {
				if c := strings.Count(got, sub); c > maxCount {
					t.Fatalf("expected at most %d occurrence(s) of %q, got %d:\n%s", maxCount, sub, c, got)
				}
			}
		})
	}
}
